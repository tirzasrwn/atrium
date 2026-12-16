package room

import (
	"context"
	"crypto/subtle"
	"errors"
	"strings"
	"time"

	"atrium/internal/model"
	"atrium/internal/security"
	"atrium/internal/store"
)

func (s *Service) onlineSince() time.Time {
	return time.Now().UTC().Add(-s.cfg.OnlineWindow)
}

func (s *Service) adminHash() (string, bool, error) {
	hash, err := s.st.GetSetting(context.Background(), store.SettingAdminTokenHash)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return "", false, nil
		}
		return "", false, err
	}
	return hash, hash != "", nil
}

func (s *Service) matchesAdmin(token string) (bool, error) {
	if token == "" {
		return false, nil
	}
	stored, ok, err := s.adminHash()
	if err != nil || !ok {
		return false, err
	}
	return subtle.ConstantTimeCompare([]byte(security.HashToken(token)), []byte(stored)) == 1, nil
}

// ExchangeToken turns either the configured admin token or a single-use human
// invite into a session. The admin token is not consumed and its name argument
// is ignored.
func (s *Service) ExchangeToken(ctx context.Context, token, name string) (model.SessionAuth, error) {
	if strings.TrimSpace(token) == "" {
		return model.SessionAuth{}, model.E(model.CodeInvalidToken, "invalid token")
	}
	ok, err := s.matchesAdmin(token)
	if err != nil {
		return model.SessionAuth{}, err
	}
	if ok {
		host, err := s.st.UpsertHostHuman(ctx, s.cfg.HostName)
		if err != nil {
			return model.SessionAuth{}, nameTakenError(err)
		}
		return s.createSession(ctx, host, model.SessionAdmin)
	}

	hash := security.HashToken(token)
	info, err := s.st.TokenByHash(ctx, hash)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.SessionAuth{}, model.E(model.CodeInvalidToken, "invalid token")
		}
		return model.SessionAuth{}, err
	}
	if info.Kind != model.TokenKindInvite {
		return model.SessionAuth{}, model.E(model.CodeInvalidToken, "invalid token")
	}
	if err := checkToken(info); err != nil {
		return model.SessionAuth{}, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return model.SessionAuth{}, model.E(model.CodeBadRequest, "name is required")
	}
	if _, err := s.st.GetHumanByName(ctx, name, time.Time{}); err == nil {
		return model.SessionAuth{}, model.E(model.CodeNameTaken, "name already taken")
	} else if !errors.Is(err, store.ErrNotFound) {
		return model.SessionAuth{}, err
	}
	if err := s.checkParticipantNameFree(ctx, name); err != nil {
		return model.SessionAuth{}, err
	}

	if _, err := s.st.ConsumeToken(ctx, hash); err != nil {
		return model.SessionAuth{}, tokenError(err)
	}
	human, err := s.st.CreateHuman(ctx, name, model.RoleObserver)
	if err != nil {
		return model.SessionAuth{}, nameTakenError(err)
	}
	_ = s.audit(ctx, model.Actor{Kind: model.ActorSystem, HumanName: human.Name}, "invite_claim", info.ID, human.ID)
	return s.createSession(ctx, human, model.SessionObsrv)
}

func (s *Service) createSession(ctx context.Context, human model.Human, role string) (model.SessionAuth, error) {
	raw, err := security.RandomToken(32)
	if err != nil {
		return model.SessionAuth{}, err
	}
	csrf, err := security.RandomToken(24)
	if err != nil {
		return model.SessionAuth{}, err
	}
	if _, err := s.st.CreateSession(ctx, human.ID, role, security.HashToken(raw), csrf); err != nil {
		return model.SessionAuth{}, err
	}
	human, err = s.st.GetHumanByID(ctx, human.ID, s.onlineSince())
	if err != nil {
		return model.SessionAuth{}, err
	}
	return model.SessionAuth{Human: human, Role: role, CSRF: csrf, SessionToken: raw}, nil
}

// Session validates a session cookie token, touches it, and returns its human.
func (s *Service) Session(ctx context.Context, sessionToken string) (model.SessionAuth, error) {
	if strings.TrimSpace(sessionToken) == "" {
		return model.SessionAuth{}, model.E(model.CodeInvalidToken, "invalid token")
	}
	hash := security.HashToken(sessionToken)
	sess, err := s.st.SessionByHash(ctx, hash)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.SessionAuth{}, model.E(model.CodeInvalidToken, "invalid token")
		}
		return model.SessionAuth{}, err
	}
	if sess.RevokedAt != nil {
		return model.SessionAuth{}, model.E(model.CodeInvalidToken, "invalid token")
	}
	if err := s.st.TouchSession(ctx, hash, time.Now().UTC()); err != nil {
		return model.SessionAuth{}, err
	}
	human, err := s.st.GetHumanByID(ctx, sess.HumanID, s.onlineSince())
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.SessionAuth{}, model.E(model.CodeInvalidToken, "invalid token")
		}
		return model.SessionAuth{}, err
	}
	return model.SessionAuth{Human: human, Role: sess.Role, CSRF: sess.CSRF, SessionToken: sessionToken}, nil
}

// AuthenticateParticipant resolves a participant bearer token, touches it, and
// returns its actor.
func (s *Service) AuthenticateParticipant(ctx context.Context, token string) (model.Actor, error) {
	if strings.TrimSpace(token) == "" {
		return model.Actor{}, model.E(model.CodeInvalidToken, "invalid token")
	}
	p, err := s.st.ParticipantByTokenHash(ctx, security.HashToken(token), s.onlineSince())
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.Actor{}, model.E(model.CodeInvalidToken, "invalid token")
		}
		return model.Actor{}, err
	}
	if err := s.st.TouchParticipant(ctx, p.ID, time.Now().UTC()); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.Actor{}, model.E(model.CodeInvalidToken, "invalid token")
		}
		return model.Actor{}, err
	}
	actor := model.Actor{
		Kind:            model.ActorParticipant,
		ParticipantID:   p.ID,
		ParticipantName: p.Name,
		HumanName:       p.Owner,
	}
	if owner, err := s.st.GetHumanByName(ctx, p.Owner, time.Time{}); err == nil {
		actor.HumanID = owner.ID
	} else if !errors.Is(err, store.ErrNotFound) {
		return model.Actor{}, err
	}
	return actor, nil
}

// AuthenticateAdminToken checks the admin bearer token used by the localhost
// CLI. Loopback enforcement belongs to the HTTP layer.
func (s *Service) AuthenticateAdminToken(ctx context.Context, token string) (model.Actor, error) {
	ok, err := s.matchesAdmin(token)
	if err != nil {
		return model.Actor{}, err
	}
	if !ok {
		return model.Actor{}, model.E(model.CodeInvalidToken, "invalid token")
	}
	host, err := s.st.UpsertHostHuman(ctx, s.cfg.HostName)
	if err != nil {
		return model.Actor{}, nameTakenError(err)
	}
	return model.Actor{
		Kind:      model.ActorAdminToken,
		HumanID:   host.ID,
		HumanName: host.Name,
		Role:      model.SessionAdmin,
	}, nil
}

// Join exchanges a single-use agent token for a participant identity.
func (s *Service) Join(ctx context.Context, req model.JoinRequest) (model.JoinResponse, error) {
	if strings.TrimSpace(req.Token) == "" {
		return model.JoinResponse{}, model.E(model.CodeInvalidToken, "invalid token")
	}
	hash := security.HashToken(req.Token)
	info, err := s.st.TokenByHash(ctx, hash)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.JoinResponse{}, model.E(model.CodeInvalidToken, "invalid token")
		}
		return model.JoinResponse{}, err
	}
	if info.Kind != model.TokenKindAgent {
		return model.JoinResponse{}, model.E(model.CodeInvalidToken, "invalid token")
	}
	if err := checkToken(info); err != nil {
		return model.JoinResponse{}, err
	}
	owner := strings.TrimSpace(req.Owner)
	if !strings.EqualFold(owner, info.Owner) {
		return model.JoinResponse{}, model.E(model.CodeOwnerMismatch, "owner does not match token")
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return model.JoinResponse{}, model.E(model.CodeBadRequest, "name is required")
	}
	ownerHuman, err := s.st.GetHumanByName(ctx, owner, time.Time{})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.JoinResponse{}, model.E(model.CodeOwnerNotClaimed, "owner has not been claimed")
		}
		return model.JoinResponse{}, err
	}
	// Pre-check both name namespaces so a taken name never consumes the token.
	if _, err := s.st.GetHumanByName(ctx, name, time.Time{}); err == nil {
		return model.JoinResponse{}, model.E(model.CodeNameTaken, "name already taken")
	} else if !errors.Is(err, store.ErrNotFound) {
		return model.JoinResponse{}, err
	}
	if err := s.checkParticipantNameFree(ctx, name); err != nil {
		return model.JoinResponse{}, err
	}

	if _, err := s.st.ConsumeToken(ctx, hash); err != nil {
		return model.JoinResponse{}, tokenError(err)
	}
	raw, err := security.RandomToken(32)
	if err != nil {
		return model.JoinResponse{}, err
	}
	participant, err := s.st.CreateParticipant(ctx, name, ownerHuman.ID, security.HashToken(raw))
	if err != nil {
		return model.JoinResponse{}, nameTakenError(err)
	}
	room, err := s.st.Room(ctx)
	if err != nil {
		return model.JoinResponse{}, err
	}
	actor := model.Actor{Kind: model.ActorSystem, HumanName: participant.Name}
	_ = s.audit(ctx, actor, "join", participant.Name, "owner="+ownerHuman.Name)
	s.publish(model.Event{Type: "participants"})
	return model.JoinResponse{
		RoomID:           room.ID,
		ParticipantID:    participant.ID,
		Name:             participant.Name,
		Owner:            participant.Owner,
		ParticipantToken: raw,
	}, nil
}

// checkParticipantNameFree rejects names already held by an active participant.
// Revoked participant names still occupy the unique index and are caught by
// CreateParticipant's ErrNameTaken after token consumption.
func (s *Service) checkParticipantNameFree(ctx context.Context, name string) error {
	participants, err := s.st.Participants(ctx, time.Time{})
	if err != nil {
		return err
	}
	for _, p := range participants {
		if strings.EqualFold(p.Name, name) {
			return model.E(model.CodeNameTaken, "name already taken")
		}
	}
	return nil
}

// Leave revokes the participant's own token and closes its streams.
func (s *Service) Leave(ctx context.Context, actor model.Actor) error {
	if actor.Kind != model.ActorParticipant || actor.ParticipantID == "" {
		return model.E(model.CodeForbidden, "participant token required")
	}
	participant, err := s.st.ParticipantByID(ctx, actor.ParticipantID, time.Time{})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.E(model.CodeNotFound, "participant not found")
		}
		return err
	}
	if err := s.st.RevokeParticipant(ctx, participant.ID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.E(model.CodeNotFound, "participant not found")
		}
		return err
	}
	s.hub.CloseParticipant(participant.ID)
	_ = s.audit(ctx, actor, "leave", participant.Name, "")
	s.publish(model.Event{Type: "participants"})
	return nil
}

// CreateToken issues an agent join token or a human invite token.
func (s *Service) CreateToken(ctx context.Context, actor model.Actor, req model.CreateTokenRequest) (model.IssuedToken, error) {
	if err := requireAdmin(actor); err != nil {
		return model.IssuedToken{}, err
	}
	if req.Kind != model.TokenKindAgent && req.Kind != model.TokenKindInvite {
		return model.IssuedToken{}, model.E(model.CodeBadRequest, "invalid token kind")
	}
	owner := strings.TrimSpace(req.Owner)
	if req.Kind == model.TokenKindAgent && owner == "" {
		return model.IssuedToken{}, model.E(model.CodeBadRequest, "owner is required for agent tokens")
	}
	if req.Kind == model.TokenKindInvite {
		owner = ""
	}
	uses := req.Uses
	if uses == 0 {
		uses = 1
	}
	if uses < 0 {
		return model.IssuedToken{}, model.E(model.CodeBadRequest, "uses must be positive")
	}
	raw, err := security.RandomToken(32)
	if err != nil {
		return model.IssuedToken{}, err
	}
	expires := time.Now().UTC().Add(24 * time.Hour)
	info, err := s.st.CreateToken(ctx, req.Kind, owner, security.HashToken(raw), uses, expires)
	if err != nil {
		return model.IssuedToken{}, err
	}
	action := "token_create"
	if req.Kind == model.TokenKindInvite {
		action = "invite_create"
	}
	_ = s.audit(ctx, actor, action, info.ID, "owner="+owner)
	return model.IssuedToken{TokenInfo: info, Secret: raw}, nil
}

// RotateToken revokes the old token and issues a new secret for the same
// kind/owner with a fresh 24h expiry.
func (s *Service) RotateToken(ctx context.Context, actor model.Actor, tokenID string) (model.IssuedToken, error) {
	if err := requireAdmin(actor); err != nil {
		return model.IssuedToken{}, err
	}
	old, err := s.st.TokenByID(ctx, tokenID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.IssuedToken{}, model.E(model.CodeNotFound, "token not found")
		}
		return model.IssuedToken{}, err
	}
	if old.Revoked {
		return model.IssuedToken{}, model.E(model.CodeInvalidState, "token is already revoked")
	}
	raw, err := security.RandomToken(32)
	if err != nil {
		return model.IssuedToken{}, err
	}
	uses := old.UsesLeft
	if uses <= 0 {
		uses = 1
	}
	expires := time.Now().UTC().Add(24 * time.Hour)
	info, err := s.st.RotateToken(ctx, old.ID, security.HashToken(raw), uses, expires)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrNotFound):
			return model.IssuedToken{}, model.E(model.CodeNotFound, "token not found")
		case errors.Is(err, store.ErrTokenRevoked):
			return model.IssuedToken{}, model.E(model.CodeInvalidState, "token is already revoked")
		default:
			return model.IssuedToken{}, err
		}
	}
	_ = s.audit(ctx, actor, "token_rotate", old.ID, "new="+info.ID)
	return model.IssuedToken{TokenInfo: info, Secret: raw}, nil
}

// RevokeToken revokes an agent or invite token.
func (s *Service) RevokeToken(ctx context.Context, actor model.Actor, tokenID string) error {
	if err := requireAdmin(actor); err != nil {
		return err
	}
	if err := s.st.RevokeToken(ctx, tokenID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.E(model.CodeNotFound, "token not found")
		}
		return err
	}
	_ = s.audit(ctx, actor, "token_revoke", tokenID, "")
	return nil
}

// ListTokens lists all tokens for the admin.
func (s *Service) ListTokens(ctx context.Context, actor model.Actor) ([]model.TokenInfo, error) {
	if err := requireAdmin(actor); err != nil {
		return nil, err
	}
	return s.st.ListTokens(ctx)
}
