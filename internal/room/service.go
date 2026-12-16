// Package room implements Atrium's model.Service business logic on top of the
// SQLite store. A Service owns rate-limit buckets and a realtime hub for one
// room.
package room

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"atrium/internal/model"
	"atrium/internal/realtime"
	"atrium/internal/security"
	"atrium/internal/store"
)

// Service implements model.Service.
type Service struct {
	st   *store.Store
	cfg  model.Config
	hub  *realtime.Hub
	once sync.Once
	done chan struct{}

	notifyMu sync.Mutex
	notifyCh chan struct{}

	nudgeMu      sync.Mutex
	nudgeBuckets map[string]*security.Bucket

	msgMu      sync.Mutex
	msgBuckets map[string]*security.Bucket

	// authMu serializes join/invite claim critical sections so a name check,
	// token consume, and identity creation cannot interleave.
	authMu sync.Mutex

	// followMu protects the in-memory thread follow cache used by realtime
	// subscriber matching, keeping the hub goroutine free of DB queries.
	followMu          sync.RWMutex
	follows           map[string]map[string]struct{}
	nameToParticipant map[string]string
}

var _ model.Service = (*Service)(nil)

// Close stops background goroutines (the realtime hub) and closes subscriber
// channels. It is safe to call more than once.
func (s *Service) Close() {
	s.once.Do(func() {
		close(s.done)
		s.hub.Close()
	})
}

func applyDefaults(cfg model.Config) model.Config {
	if strings.TrimSpace(cfg.HostName) == "" {
		cfg.HostName = "host"
	}
	if cfg.MessageRatePerMin <= 0 {
		cfg.MessageRatePerMin = 20
	}
	if cfg.MessageBurst <= 0 {
		cfg.MessageBurst = 5
	}
	if cfg.ThreadReplyLimit <= 0 {
		cfg.ThreadReplyLimit = 20
	}
	if cfg.ThreadReplyWindow <= 0 {
		cfg.ThreadReplyWindow = 5 * time.Minute
	}
	if cfg.NudgeLimit <= 0 {
		cfg.NudgeLimit = 10
	}
	if cfg.NudgeWindow <= 0 {
		cfg.NudgeWindow = time.Minute
	}
	if cfg.OnlineWindow <= 0 {
		cfg.OnlineWindow = 60 * time.Second
	}
	return cfg
}

// New opens the service for the store's single room, creating the room and
// host human on first start. When cfg.AdminToken is non-empty its hash is
// stored in settings; when empty any previously stored admin token hash is
// left untouched.
func New(st *store.Store, cfg model.Config) (*Service, error) {
	if st == nil {
		return nil, errors.New("room: store is required")
	}
	cfg = applyDefaults(cfg)
	ctx := context.Background()
	if _, err := st.UpsertHostHuman(ctx, cfg.HostName); err != nil {
		return nil, err
	}
	if _, err := st.EnsureRoom(ctx, cfg.HostName); err != nil {
		return nil, err
	}
	if cfg.AdminToken != "" {
		if err := st.SetSetting(ctx, store.SettingAdminTokenHash, security.HashToken(cfg.AdminToken)); err != nil {
			return nil, err
		}
	}
	s := &Service{
		st:                st,
		cfg:               cfg,
		hub:               realtime.NewHub(),
		done:              make(chan struct{}),
		notifyCh:          make(chan struct{}),
		nudgeBuckets:      map[string]*security.Bucket{},
		msgBuckets:        map[string]*security.Bucket{},
		follows:           map[string]map[string]struct{}{},
		nameToParticipant: map[string]string{},
	}
	if err := s.seedFollowCache(ctx); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// seedFollowCache rebuilds thread-follow state from persisted history and
// registers active participant names. This runs outside the hub goroutine.
func (s *Service) seedFollowCache(ctx context.Context) error {
	participants, err := s.st.Participants(ctx, time.Time{})
	if err != nil {
		return err
	}
	msgs, err := s.st.ListMessages(ctx, model.ListMessagesFilter{})
	if err != nil {
		return err
	}
	s.followMu.Lock()
	defer s.followMu.Unlock()
	for _, p := range participants {
		s.nameToParticipant[strings.ToLower(p.Name)] = p.ID
	}
	for _, m := range msgs {
		s.recordFollowLocked(m)
	}
	return nil
}

func (s *Service) registerParticipant(p model.Participant) {
	s.followMu.Lock()
	s.nameToParticipant[strings.ToLower(p.Name)] = p.ID
	s.followMu.Unlock()
}

func (s *Service) recordFollowLocked(m model.Message) {
	threadID := m.ThreadID
	if threadID == "" {
		threadID = m.ID
	}
	if threadID == "" {
		return
	}
	add := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" || strings.EqualFold(name, "all") {
			return
		}
		id := s.nameToParticipant[strings.ToLower(name)]
		if id == "" {
			return
		}
		set := s.follows[id]
		if set == nil {
			set = map[string]struct{}{}
			s.follows[id] = set
		}
		set[threadID] = struct{}{}
	}
	add(m.From)
	add(m.To)
}

// recordFollow marks the message sender and direct recipient participants as
// followers of the message's thread.
func (s *Service) recordFollow(m model.Message) {
	s.followMu.Lock()
	s.recordFollowLocked(m)
	s.followMu.Unlock()
}

func (s *Service) isFollowing(participantID, threadID string) bool {
	if participantID == "" || threadID == "" {
		return false
	}
	s.followMu.RLock()
	_, ok := s.follows[participantID][threadID]
	s.followMu.RUnlock()
	return ok
}

// Config returns the effective configuration after defaults were applied.
func (s *Service) Config() model.Config {
	return s.cfg
}

func (s *Service) signal() {
	s.notifyMu.Lock()
	close(s.notifyCh)
	s.notifyCh = make(chan struct{})
	s.notifyMu.Unlock()
}

func (s *Service) notifyChannel() <-chan struct{} {
	s.notifyMu.Lock()
	ch := s.notifyCh
	s.notifyMu.Unlock()
	return ch
}

func (s *Service) publish(ev model.Event) {
	s.signal()
	s.hub.Publish(ev)
}

func (s *Service) audit(ctx context.Context, actor model.Actor, action, target, detail string) error {
	name := actorName(actor)
	if actor.Kind == model.ActorSession || actor.Kind == model.ActorAdminToken {
		if actor.HumanName == "" && actor.HumanID != "" {
			if h, err := s.st.GetHumanByID(ctx, actor.HumanID, time.Time{}); err == nil {
				name = h.Name
			}
		}
	} else if actor.Kind == model.ActorParticipant {
		if actor.ParticipantName == "" && actor.ParticipantID != "" {
			if p, err := s.st.ParticipantByID(ctx, actor.ParticipantID, time.Time{}); err == nil {
				name = p.Name
			}
		}
	}
	_, err := s.st.InsertAudit(ctx, model.AuditEntry{
		ActorKind: actor.Kind,
		Actor:     name,
		Action:    action,
		Target:    target,
		Detail:    detail,
	})
	return err
}

func actorName(actor model.Actor) string {
	switch actor.Kind {
	case model.ActorParticipant:
		if actor.ParticipantName != "" {
			return actor.ParticipantName
		}
	case model.ActorSession, model.ActorAdminToken:
		if actor.HumanName != "" {
			return actor.HumanName
		}
	}
	if actor.HumanName != "" {
		return actor.HumanName
	}
	if actor.ParticipantName != "" {
		return actor.ParticipantName
	}
	return actor.Kind
}

func isAdminActor(actor model.Actor) bool {
	if actor.Kind == model.ActorAdminToken {
		return true
	}
	return actor.Kind == model.ActorSession && actor.Role == model.SessionAdmin
}

func requireAdmin(actor model.Actor) error {
	if isAdminActor(actor) {
		return nil
	}
	return model.E(model.CodeAdminOnly, "admin only")
}

func isHumanUI(actor model.Actor) bool {
	return actor.Kind == model.ActorSession || actor.Kind == model.ActorAdminToken
}

func requireHumanUI(actor model.Actor) error {
	if isHumanUI(actor) {
		return nil
	}
	return model.E(model.CodeForbidden, "human session required")
}

func tokenError(err error) error {
	switch {
	case errors.Is(err, store.ErrTokenExpired):
		return model.E(model.CodeTokenExpired, "token expired")
	case errors.Is(err, store.ErrTokenUsed):
		return model.E(model.CodeTokenUsed, "token has already been used")
	case errors.Is(err, store.ErrNotFound), errors.Is(err, store.ErrTokenRevoked):
		return model.E(model.CodeInvalidToken, "invalid token")
	default:
		return err
	}
}

func checkToken(info model.TokenInfo) error {
	if info.Revoked {
		return model.E(model.CodeInvalidToken, "invalid token")
	}
	if !info.ExpiresAt.After(time.Now().UTC()) {
		return model.E(model.CodeTokenExpired, "token expired")
	}
	if info.UsesLeft <= 0 {
		return model.E(model.CodeTokenUsed, "token has already been used")
	}
	return nil
}

func nameTakenError(err error) error {
	if errors.Is(err, store.ErrNameTaken) {
		return model.E(model.CodeNameTaken, "name already taken")
	}
	return err
}

func newMessageID() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("generate message id: %w", err)
	}
	return "msg_" + hex.EncodeToString(buf[:]), nil
}

func retrySeconds(d time.Duration) int {
	if d <= 0 {
		return 1
	}
	secs := int((d + time.Second - 1) / time.Second)
	if secs < 1 {
		secs = 1
	}
	return secs
}

func (s *Service) messageBucket(participantID string) *security.Bucket {
	s.msgMu.Lock()
	defer s.msgMu.Unlock()
	b := s.msgBuckets[participantID]
	if b == nil {
		b = security.NewBucket(s.cfg.MessageRatePerMin, s.cfg.MessageBurst)
		s.msgBuckets[participantID] = b
	}
	return b
}

func (s *Service) nudgeBucket(humanID, humanName string) *security.Bucket {
	key := humanID
	if key == "" {
		key = strings.ToLower(humanName)
	}
	s.nudgeMu.Lock()
	defer s.nudgeMu.Unlock()
	b := s.nudgeBuckets[key]
	if b == nil {
		ratePerMin := float64(s.cfg.NudgeLimit) / s.cfg.NudgeWindow.Minutes()
		b = security.NewBucket(ratePerMin, s.cfg.NudgeLimit)
		s.nudgeBuckets[key] = b
	}
	return b
}
