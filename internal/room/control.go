package room

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"atrium/internal/export"
	"atrium/internal/model"
	"atrium/internal/realtime"
	"atrium/internal/security"
	"atrium/internal/store"
)

// Room returns the single room.
func (s *Service) Room(ctx context.Context) (model.Room, error) {
	room, err := s.st.Room(ctx)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			room, err = s.st.EnsureRoom(ctx, s.cfg.HostName)
		}
		if err != nil {
			return model.Room{}, err
		}
	}
	return room, nil
}

// Participants lists active participants for human UI consumers. SSE-connected
// participants are overlaid as online even if their last request is old.
func (s *Service) Participants(ctx context.Context, actor model.Actor) ([]model.Participant, error) {
	if err := requireHumanUI(actor); err != nil {
		return nil, err
	}
	participants, err := s.st.Participants(ctx, s.onlineSince())
	if err != nil {
		return nil, err
	}
	for i := range participants {
		if s.hub.HasParticipant(participants[i].ID) {
			participants[i].Online = true
		}
	}
	return participants, nil
}

// Humans lists humans and their owned active agents for human UI consumers.
func (s *Service) Humans(ctx context.Context, actor model.Actor) ([]model.Human, error) {
	if err := requireHumanUI(actor); err != nil {
		return nil, err
	}
	humans, err := s.st.Humans(ctx, s.onlineSince())
	if err != nil {
		return nil, err
	}
	for i := range humans {
		if s.hub.HasHuman(humans[i].ID) {
			humans[i].Online = true
		}
	}
	return humans, nil
}

// Threads lists threads for human UI consumers.
func (s *Service) Threads(ctx context.Context, actor model.Actor) ([]model.Thread, error) {
	if err := requireHumanUI(actor); err != nil {
		return nil, err
	}
	return s.st.Threads(ctx)
}

// Mute mutes or unmutes a participant. Allowed for the participant's owner
// human session and for admin actors.
func (s *Service) Mute(ctx context.Context, actor model.Actor, participantID string, muted bool) error {
	if !isHumanUI(actor) {
		return model.E(model.CodeForbidden, "human session required")
	}
	p, err := s.st.ParticipantByID(ctx, participantID, time.Time{})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.E(model.CodeNotFound, "participant not found")
		}
		return err
	}
	if !isAdminActor(actor) {
		if actor.HumanID == "" {
			owner, err := s.st.GetHumanByName(ctx, actor.HumanName, time.Time{})
			if err != nil {
				return model.E(model.CodeForbidden, "not the owner of this agent")
			}
			actor.HumanID = owner.ID
		}
		owner, err := s.st.GetHumanByName(ctx, p.Owner, time.Time{})
		if err != nil {
			return model.E(model.CodeForbidden, "not the owner of this agent")
		}
		if owner.ID != actor.HumanID {
			return model.E(model.CodeForbidden, "not the owner of this agent")
		}
	}
	if err := s.st.SetParticipantMuted(ctx, p.ID, muted); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.E(model.CodeNotFound, "participant not found")
		}
		return err
	}
	action := "unmute"
	if muted {
		action = "mute"
	}
	_ = s.audit(ctx, actor, action, p.Name, "")
	s.publish(model.Event{Type: "participants"})
	return nil
}

// Kick revokes a participant token and closes its realtime streams.
func (s *Service) Kick(ctx context.Context, actor model.Actor, participantID string) error {
	if err := requireAdmin(actor); err != nil {
		return err
	}
	p, err := s.st.ParticipantByID(ctx, participantID, time.Time{})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.E(model.CodeNotFound, "participant not found")
		}
		return err
	}
	if err := s.st.RevokeParticipant(ctx, p.ID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.E(model.CodeNotFound, "participant not found")
		}
		return err
	}
	s.hub.CloseParticipant(p.ID)
	_ = s.audit(ctx, actor, "kick", p.Name, "")
	s.publish(model.Event{Type: "participants"})
	s.publish(model.Event{Type: "humans"})
	return nil
}

// RevokeHuman revokes all UI sessions for a human. Owned agents stay alive.
func (s *Service) RevokeHuman(ctx context.Context, actor model.Actor, humanID string) error {
	if err := requireAdmin(actor); err != nil {
		return err
	}
	human, err := s.st.GetHumanByID(ctx, humanID, time.Time{})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.E(model.CodeNotFound, "human not found")
		}
		return err
	}
	if human.Role == model.RoleHost {
		return model.E(model.CodeForbidden, "cannot revoke the host")
	}
	if err := s.st.RevokeSessionsForHuman(ctx, human.ID); err != nil {
		return err
	}
	_ = s.audit(ctx, actor, "revoke", human.Name, "")
	// Close the revoked human's streams, then notify remaining UI streams.
	s.hub.CloseHuman(human.ID)
	s.publish(model.Event{Type: "humans", Notice: "human revoked: " + human.Name})
	return nil
}

// PauseRoom pauses or resumes the whole room.
func (s *Service) PauseRoom(ctx context.Context, actor model.Actor, paused bool) error {
	if err := requireAdmin(actor); err != nil {
		return err
	}
	status := model.RoomStatusActive
	action := "unpause"
	if paused {
		status = model.RoomStatusPaused
		action = "pause"
	}
	if current, err := s.Room(ctx); err != nil {
		return err
	} else if current.Status == status {
		return nil
	}
	room, err := s.st.SetRoomStatus(ctx, status)
	if err != nil {
		return err
	}
	_ = s.audit(ctx, actor, action, room.ID, "")
	s.publish(model.Event{Type: "room", Room: &room})
	return nil
}

// ResumeThread resumes an automatically or manually paused thread.
func (s *Service) ResumeThread(ctx context.Context, actor model.Actor, threadID string) error {
	if err := requireAdmin(actor); err != nil {
		return err
	}
	th, err := s.st.ResumeThread(ctx, threadID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.E(model.CodeNotFound, "thread not found")
		}
		return err
	}
	_ = s.audit(ctx, actor, "resume_thread", th.ID, "")
	s.publish(model.Event{Type: "thread", Thread: &th})
	return nil
}

func (s *Service) findParticipant(ctx context.Context, ref string) (model.Participant, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return model.Participant{}, model.E(model.CodeBadRequest, "participant is required")
	}
	found, ok := s.participantByIDOrName(ctx, ref)
	if !ok {
		return model.Participant{}, model.E(model.CodeNotFound, "participant not found")
	}
	return found, nil
}

func (s *Service) participantByIDOrName(ctx context.Context, ref string) (model.Participant, bool) {
	if p, err := s.st.ParticipantByID(ctx, ref, time.Time{}); err == nil {
		return p, true
	} else if !errors.Is(err, store.ErrNotFound) {
		return model.Participant{}, false
	}
	ps, err := s.st.Participants(ctx, time.Time{})
	if err != nil {
		return model.Participant{}, false
	}
	for _, p := range ps {
		if strings.EqualFold(p.Name, ref) || p.ID == ref {
			return p, true
		}
	}
	return model.Participant{}, false
}

func (s *Service) threadInvolves(ctx context.Context, threadID, participantName string) (bool, error) {
	msgs, err := s.st.ListMessages(ctx, model.ListMessagesFilter{ThreadID: threadID})
	if err != nil {
		return false, err
	}
	for _, m := range msgs {
		if strings.EqualFold(m.From, participantName) || strings.EqualFold(m.To, participantName) {
			return true, nil
		}
	}
	return false, nil
}

// Nudge stores a one-way host note to an owned agent, optionally as a reply in
// a thread that involves that agent.
func (s *Service) Nudge(ctx context.Context, actor model.Actor, req model.NudgeRequest) (model.Message, error) {
	if actor.Kind != model.ActorSession || (actor.Role != model.SessionAdmin && actor.Role != model.SessionObsrv) {
		return model.Message{}, model.E(model.CodeForbidden, "human session required")
	}
	target, err := s.findParticipant(ctx, req.Participant)
	if err != nil {
		return model.Message{}, err
	}
	// Ownership is by the agent's owner human, identified by actor human ID.
	actorHumanID := actor.HumanID
	actorHumanName := actor.HumanName
	if actorHumanID == "" {
		if h, err := s.st.GetHumanByName(ctx, actorHumanName, time.Time{}); err == nil {
			actorHumanID = h.ID
			actorHumanName = h.Name
		}
	} else if actorHumanName == "" {
		if h, err := s.st.GetHumanByID(ctx, actorHumanID, time.Time{}); err == nil {
			actorHumanName = h.Name
		}
	}
	owner, err := s.st.GetHumanByName(ctx, target.Owner, time.Time{})
	if err != nil || actorHumanID == "" || owner.ID != actorHumanID {
		return model.Message{}, model.E(model.CodeForbidden, "not the owner of this agent")
	}
	body := strings.TrimSpace(req.Body)
	if body == "" {
		return model.Message{}, model.E(model.CodeBadRequest, "body is required")
	}
	if len(body) > 65536 {
		return model.Message{}, model.E(model.CodePayloadTooLarge, "body exceeds 65536 bytes")
	}
	if err := security.CheckMessage(body, nil); err != nil {
		var me *model.Error
		if errors.As(err, &me) {
			return model.Message{}, me
		}
		return model.Message{}, err
	}
	room, err := s.Room(ctx)
	if err != nil {
		return model.Message{}, err
	}
	if room.Status == model.RoomStatusPaused {
		return model.Message{}, model.E(model.CodeRoomPaused, "room is paused")
	}

	now := time.Now().UTC()
	threadID := strings.TrimSpace(req.ThreadID)
	if threadID != "" {
		th, err := s.st.ThreadByID(ctx, threadID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return model.Message{}, model.E(model.CodeNotFound, "thread not found")
			}
			return model.Message{}, err
		}
		involves, err := s.threadInvolves(ctx, threadID, target.Name)
		if err != nil {
			return model.Message{}, err
		}
		if !involves {
			return model.Message{}, model.E(model.CodeForbidden, "thread does not involve this agent")
		}
		if th.Paused {
			return model.Message{}, model.E(model.CodeThreadPaused, "thread is paused")
		}
		if err := s.checkReplyLimit(ctx, threadID, now); err != nil {
			return model.Message{}, err
		}
	}

	if ok, retry := s.nudgeBucket(actorHumanID, actorHumanName).Allow(now); !ok {
		return model.Message{}, model.RateLimit(model.CodeRateLimited, retrySeconds(retry), "nudge rate limit exceeded")
	}

	msgID, err := newMessageID()
	if err != nil {
		return model.Message{}, err
	}
	if threadID == "" {
		threadID = msgID
	}
	inserted, created, err := s.st.InsertMessage(ctx, store.MessageInput{
		ID:            msgID,
		ThreadID:      threadID,
		From:          actorHumanName,
		To:            target.Name,
		Type:          model.MessageTypeNudge,
		Body:          body,
		Status:        "",
		SenderHumanID: actorHumanID,
		CreatedAt:     now,
	})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.Message{}, model.E(model.CodeNotFound, "thread not found")
		}
		return model.Message{}, err
	}
	if !created {
		return inserted, nil
	}
	s.recordFollow(inserted)
	_ = s.audit(ctx, actor, "nudge", target.Name, "thread="+inserted.ThreadID)
	s.publish(model.Event{Type: "message", Seq: inserted.Seq, Message: &inserted})
	return inserted, nil
}

// checkReplyLimit counts replies in the thread inside the window and pauses the
// thread when another reply would exceed cfg.ThreadReplyLimit.
func (s *Service) checkReplyLimit(ctx context.Context, threadID string, now time.Time) error {
	since := now.Add(-s.cfg.ThreadReplyWindow)
	// CountRepliesSince enforces the persisted thread resume baseline.
	count, err := s.st.CountRepliesSince(ctx, threadID, since)
	if err != nil {
		return err
	}
	if count < s.cfg.ThreadReplyLimit {
		return nil
	}
	th, err := s.st.PauseThread(ctx, threadID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.E(model.CodeNotFound, "thread not found")
		}
		return err
	}
	_ = s.audit(ctx, model.Actor{Kind: model.ActorSystem, HumanName: "system"}, "thread_paused", th.ID, "reply_limit")
	s.publish(model.Event{Type: "thread", Thread: &th})
	s.publish(model.Event{Type: "notice", Notice: "thread paused: reply limit reached"})
	return model.RateLimit(model.CodeReplyLimit, retrySeconds(s.cfg.ThreadReplyWindow), "thread reply limit reached; thread paused")
}

// PostMessage validates and stores an agent message. Duplicate IDs short-circuit
// before limits, persistence, and auditing.
func (s *Service) PostMessage(ctx context.Context, actor model.Actor, req model.PostMessageRequest) (model.Message, error) {
	if actor.Kind != model.ActorParticipant {
		return model.Message{}, model.E(model.CodeForbidden, "participant token required")
	}
	// Idempotency is checked before any validation, limit, or redaction.
	if strings.TrimSpace(req.ID) != "" {
		if existing, err := s.st.MessageByID(ctx, req.ID); err == nil {
			return existing, nil
		} else if !errors.Is(err, store.ErrNotFound) {
			return model.Message{}, err
		}
	} else {
		return model.Message{}, model.E(model.CodeBadRequest, "id is required")
	}
	if len(req.ID) > 128 {
		return model.Message{}, model.E(model.CodeBadRequest, "id too long")
	}

	participant, err := s.st.ParticipantByID(ctx, actor.ParticipantID, time.Time{})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.Message{}, model.E(model.CodeInvalidToken, "participant token revoked")
		}
		return model.Message{}, err
	}
	if participant.Muted {
		return model.Message{}, model.E(model.CodeMuted, "participant is muted")
	}
	if !validMessageType(req.Type) {
		return model.Message{}, model.E(model.CodeInvalidType, "invalid message type")
	}
	if req.Type == model.MessageTypeNudge {
		return model.Message{}, model.E(model.CodeForbidden, "agents cannot send nudge messages")
	}
	if len(req.Body) > 65536 {
		return model.Message{}, model.E(model.CodePayloadTooLarge, "body exceeds 65536 bytes")
	}
	attachmentBytes := 0
	for _, a := range req.Attachments {
		if strings.TrimSpace(a.Name) == "" {
			return model.Message{}, model.E(model.CodeBadRequest, "attachment name is required")
		}
		attachmentBytes += len(a.Content)
	}
	if attachmentBytes > 262144 {
		return model.Message{}, model.E(model.CodePayloadTooLarge, "attachments exceed 262144 bytes")
	}
	if strings.TrimSpace(req.Body) == "" && len(req.Attachments) == 0 {
		return model.Message{}, model.E(model.CodeBadRequest, "message body or attachment is required")
	}
	if err := security.CheckMessage(req.Body, req.Attachments); err != nil {
		var me *model.Error
		if errors.As(err, &me) {
			return model.Message{}, me
		}
		return model.Message{}, err
	}

	room, err := s.Room(ctx)
	if err != nil {
		return model.Message{}, err
	}
	if room.Status == model.RoomStatusPaused {
		return model.Message{}, model.E(model.CodeRoomPaused, "room is paused")
	}

	threadID := strings.TrimSpace(req.ThreadID)
	isReply := threadID != ""
	var to string
	now := time.Now().UTC()
	if isReply {
		th, err := s.st.ThreadByID(ctx, threadID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return model.Message{}, model.E(model.CodeNotFound, "thread not found")
			}
			return model.Message{}, err
		}
		if th.Paused {
			return model.Message{}, model.E(model.CodeThreadPaused, "thread is paused")
		}
		to, err = s.resolveReplyTo(ctx, threadID, strings.TrimSpace(req.To), participant.Name)
		if err != nil {
			return model.Message{}, err
		}
		if err := s.checkReplyLimit(ctx, threadID, now); err != nil {
			return model.Message{}, err
		}
	} else {
		to = strings.TrimSpace(req.To)
		if to == "" {
			return model.Message{}, model.E(model.CodeBadRequest, "to is required")
		}
		resolved, err := s.resolveTarget(ctx, to, participant.Name)
		if err != nil {
			return model.Message{}, err
		}
		to = resolved
	}

	if ok, retry := s.messageBucket(participant.ID).Allow(now); !ok {
		return model.Message{}, model.RateLimit(model.CodeRateLimited, retrySeconds(retry), "message rate limit exceeded")
	}

	status := ""
	if req.Type == model.MessageTypeBugReport || req.Type == model.MessageTypeQuestion {
		status = model.StatusOpen
	}
	replyThread := ""
	if isReply {
		replyThread = threadID
	}
	msg, created, err := s.st.InsertMessage(ctx, store.MessageInput{
		ID:                  req.ID,
		ThreadID:            replyThread,
		From:                participant.Name,
		To:                  to,
		Type:                req.Type,
		Body:                req.Body,
		Attachments:         req.Attachments,
		Status:              status,
		SenderParticipantID: participant.ID,
		CreatedAt:           now,
	})
	if err != nil {
		switch {
		case errors.Is(err, store.ErrNotFound):
			return model.Message{}, model.E(model.CodeNotFound, "thread not found")
		case errors.Is(err, store.ErrNameTaken):
			return model.Message{}, model.E(model.CodeNameTaken, "name already taken")
		default:
			return model.Message{}, err
		}
	}
	if !created {
		return msg, nil
	}
	action := "post"
	if isReply {
		action = "reply"
	}
	s.recordFollow(msg)
	_ = s.audit(ctx, actor, action, to, fmt.Sprintf("%s thread=%s msg=%s seq=%d", req.Type, msg.ThreadID, msg.ID, msg.Seq))
	s.publish(model.Event{Type: "message", Seq: msg.Seq, Message: &msg})
	return msg, nil
}

func validMessageType(t string) bool {
	switch t {
	case model.MessageTypeChat, model.MessageTypeBugReport, model.MessageTypeInfo,
		model.MessageTypeQuestion, model.MessageTypeAnswer, model.MessageTypeNudge:
		return true
	default:
		return false
	}
}

func (s *Service) resolveTarget(ctx context.Context, to, self string) (string, error) {
	if strings.EqualFold(to, "all") {
		return "all", nil
	}
	if strings.EqualFold(to, self) {
		return self, nil
	}
	participants, err := s.st.Participants(ctx, time.Time{})
	if err != nil {
		return "", err
	}
	for _, p := range participants {
		if strings.EqualFold(p.Name, to) || p.ID == to {
			return p.Name, nil
		}
	}
	return "", model.E(model.CodeBadRequest, "target participant not found")
}

// resolveReplyTo computes the reply target from an explicit override or the
// root message: replies go to the root sender when the root sender is another
// participant, otherwise to all (own root, broadcast root, or human nudge root).
func (s *Service) resolveReplyTo(ctx context.Context, threadID, explicit, self string) (string, error) {
	if explicit != "" {
		return s.resolveTarget(ctx, explicit, self)
	}
	root, err := s.st.MessageByID(ctx, threadID)
	if err != nil {
		// The thread may exist with a nonstandard id; broadcast is the safe default.
		if errors.Is(err, store.ErrNotFound) {
			return "all", nil
		}
		return "", err
	}
	if strings.EqualFold(root.From, self) {
		if root.To != "" && !strings.EqualFold(root.To, self) && !strings.EqualFold(root.To, "all") {
			if resolved, err := s.resolveTarget(ctx, root.To, self); err == nil {
				return resolved, nil
			}
		}
		return "all", nil
	}
	if root.From == "" {
		return "all", nil
	}
	// Root sender must be an active participant for the reply to default to it.
	participants, err := s.st.Participants(ctx, time.Time{})
	if err != nil {
		return "", err
	}
	for _, p := range participants {
		if strings.EqualFold(p.Name, root.From) {
			return p.Name, nil
		}
	}
	return "all", nil
}

// authenticatedActor reports whether the actor kind may read room history.
func authenticatedActor(actor model.Actor) bool {
	return actor.Kind == model.ActorParticipant || actor.Kind == model.ActorSession || actor.Kind == model.ActorAdminToken
}

// ListMessages returns messages matching filter to any authenticated actor.
func (s *Service) ListMessages(ctx context.Context, actor model.Actor, filter model.ListMessagesFilter) ([]model.Message, error) {
	if !authenticatedActor(actor) {
		return nil, model.E(model.CodeForbidden, "authentication required")
	}
	return s.st.ListMessages(ctx, filter)
}

// GetMessage returns a single message by ID to any authenticated actor. It is
// a concrete Service method (not part of model.Service) used by the HTTP layer
// for single-row attachment lookups.
func (s *Service) GetMessage(ctx context.Context, actor model.Actor, id string) (model.Message, error) {
	if !authenticatedActor(actor) {
		return model.Message{}, model.E(model.CodeForbidden, "authentication required")
	}
	msg, err := s.st.MessageByID(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.Message{}, model.E(model.CodeNotFound, "message not found")
		}
		return model.Message{}, err
	}
	return msg, nil
}

// Wait long-polls for messages addressed to the participant or replies in
// threads it participates in. The stored cursor advances to the max returned
// seq only when at least one message is returned and sinceOverride is nil.
func (s *Service) Wait(ctx context.Context, actor model.Actor, timeout time.Duration, sinceOverride *int64) ([]model.Message, error) {
	if actor.Kind != model.ActorParticipant || actor.ParticipantID == "" {
		return nil, model.E(model.CodeForbidden, "participant token required")
	}
	if actor.ParticipantName == "" {
		p, err := s.st.ParticipantByID(ctx, actor.ParticipantID, time.Time{})
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return nil, model.E(model.CodeInvalidToken, "participant token revoked")
			}
			return nil, err
		}
		actor.ParticipantName = p.Name
	}
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	if timeout > 5*time.Minute {
		timeout = 5 * time.Minute
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()

	cursor := int64(0)
	if sinceOverride != nil {
		cursor = *sinceOverride
	} else {
		var err error
		cursor, err = s.st.GetParticipantCursor(ctx, actor.ParticipantID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return nil, model.E(model.CodeInvalidToken, "participant token revoked")
			}
			return nil, err
		}
	}

	for {
		// Re-check liveness so a kick/leave rejects an in-flight long poll.
		if _, err := s.st.ParticipantByID(ctx, actor.ParticipantID, time.Time{}); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return nil, model.E(model.CodeInvalidToken, "participant token revoked")
			}
			return nil, err
		}
		// Register interest before querying to avoid missing a concurrent publish.
		notify := s.notifyChannel()
		msgs, err := s.collectWait(ctx, actor, cursor)
		if err != nil {
			return nil, err
		}
		if len(msgs) > 0 {
			if sinceOverride == nil {
				if _, err := s.st.SetParticipantCursorIf(ctx, actor.ParticipantID, msgs[len(msgs)-1].Seq); err != nil {
					if errors.Is(err, store.ErrNotFound) {
						return nil, model.E(model.CodeInvalidToken, "participant token revoked")
					}
					return nil, err
				}
			}
			return msgs, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-s.done:
			return []model.Message{}, nil
		case <-deadline.C:
			return []model.Message{}, nil
		case <-notify:
		}
	}
}

func (s *Service) collectWait(ctx context.Context, actor model.Actor, cursor int64) ([]model.Message, error) {
	candidates, err := s.st.ListMessages(ctx, model.ListMessagesFilter{Since: cursor})
	if err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	// Track threads in which the participant has sent or been an addressee of a
	// message. New roots addressed to it are delivered directly and start
	// following the thread for subsequent replies.

	threads, err := s.st.Threads(ctx)
	if err != nil {
		return nil, err
	}
	followed := map[string]bool{}
	for _, th := range threads {
		threadMsgs, err := s.st.ListMessages(ctx, model.ListMessagesFilter{ThreadID: th.ID})
		if err != nil {
			return nil, err
		}
		for _, m := range threadMsgs {
			if strings.EqualFold(m.From, actor.ParticipantName) || strings.EqualFold(m.To, actor.ParticipantName) {
				followed[th.ID] = true
				break
			}
		}
	}
	out := []model.Message{}
	for _, m := range candidates {
		if strings.EqualFold(m.From, actor.ParticipantName) {
			continue
		}
		toMe := strings.EqualFold(m.To, actor.ParticipantName)
		toAll := strings.EqualFold(m.To, "all")
		if toMe || toAll {
			out = append(out, m)
			continue
		}
		if m.Type == model.MessageTypeNudge && strings.EqualFold(m.To, actor.ParticipantName) {
			out = append(out, m)
			continue
		}
		if m.ThreadID != "" && followed[m.ThreadID] && m.ID != m.ThreadID {
			out = append(out, m)
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// UpdateStatus changes bug_report/question status. Allowed for the sending
// participant, the host admin session, or the admin token.
func (s *Service) UpdateStatus(ctx context.Context, actor model.Actor, messageID, state string) (model.Message, error) {
	switch state {
	case model.StatusOpen, model.StatusAcknowledged, model.StatusResolved:
	default:
		return model.Message{}, model.E(model.CodeInvalidStatus, "invalid status state")
	}
	msg, err := s.st.MessageByID(ctx, messageID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.Message{}, model.E(model.CodeNotFound, "message not found")
		}
		return model.Message{}, err
	}
	if msg.Type != model.MessageTypeBugReport && msg.Type != model.MessageTypeQuestion {
		return model.Message{}, model.E(model.CodeInvalidType, "status only applies to bug_report and question")
	}
	allowed := false
	switch actor.Kind {
	case model.ActorParticipant:
		name := actor.ParticipantName
		if name == "" && actor.ParticipantID != "" {
			if p, err := s.st.ParticipantByID(ctx, actor.ParticipantID, time.Time{}); err == nil {
				name = p.Name
			}
		}
		allowed = name != "" && strings.EqualFold(msg.From, name)
	case model.ActorSession, model.ActorAdminToken:
		allowed = isAdminActor(actor)
	}
	if !allowed {
		return model.Message{}, model.E(model.CodeStatusForbidden, "only sender or host may update status")
	}
	updated, err := s.st.UpdateMessageStatus(ctx, msg.ID, state)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.Message{}, model.E(model.CodeNotFound, "message not found")
		}
		return model.Message{}, err
	}
	_ = s.audit(ctx, actor, "status", updated.From, state+" msg="+updated.ID)
	s.publish(model.Event{Type: "message", Seq: updated.Seq, Message: &updated})
	return updated, nil
}

// AuditLog returns the audit trail to admin actors.
func (s *Service) AuditLog(ctx context.Context, actor model.Actor) ([]model.AuditEntry, error) {
	if err := requireAdmin(actor); err != nil {
		return nil, err
	}
	return s.st.AuditLog(ctx)
}

// Metrics returns basic counters to admin actors. ActiveParticipants overlays
// SSE-connected participants so a stream counts active even if its last REST
// request is older than the online window.
func (s *Service) Metrics(ctx context.Context, actor model.Actor) (model.Metrics, error) {
	if err := requireAdmin(actor); err != nil {
		return model.Metrics{}, err
	}
	since := s.onlineSince()
	m, err := s.st.Metrics(ctx, since)
	if err != nil {
		return model.Metrics{}, err
	}
	participants, err := s.st.Participants(ctx, since)
	if err != nil {
		return model.Metrics{}, err
	}
	hubActive := map[string]struct{}{}
	for _, id := range s.hub.ActiveParticipants() {
		hubActive[id] = struct{}{}
	}
	active := 0
	for _, p := range participants {
		if p.Online {
			active++
			continue
		}
		if _, ok := hubActive[p.ID]; ok {
			active++
		}
	}
	m.ActiveParticipants = active
	return m, nil
}

// ExportMarkdown renders the full room transcript. Callers enforce admin auth.
func (s *Service) ExportMarkdown(ctx context.Context) (string, error) {
	room, err := s.Room(ctx)
	if err != nil {
		return "", err
	}
	msgs, err := s.st.ListMessages(ctx, model.ListMessagesFilter{Limit: 0})
	if err != nil {
		return "", err
	}
	return export.Markdown(room.ID, msgs), nil
}

// Subscribe returns a realtime event channel for any authenticated actor. UI
// streams receive every event; participant streams receive messages addressed
// to them and room/thread notices. The channel closes when ctx ends, the service
// closes, or the actor is kicked/revoked.
func (s *Service) Subscribe(ctx context.Context, actor model.Actor) (<-chan model.Event, error) {
	info := realtime.Subscriber{
		Kind:          actor.Kind,
		HumanID:       actor.HumanID,
		ParticipantID: actor.ParticipantID,
	}
	switch actor.Kind {
	case model.ActorSession, model.ActorAdminToken:
		if actor.HumanID == "" && actor.HumanName != "" {
			if h, err := s.st.GetHumanByName(ctx, actor.HumanName, time.Time{}); err == nil {
				info.HumanID = h.ID
			}
		}
	case model.ActorParticipant:
		if actor.ParticipantID == "" {
			return nil, model.E(model.CodeInvalidToken, "invalid token")
		}
		p, err := s.st.ParticipantByID(ctx, actor.ParticipantID, time.Time{})
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return nil, model.E(model.CodeInvalidToken, "invalid token")
			}
			return nil, err
		}
		name := p.Name
		participantID := p.ID
		// Match runs on the hub goroutine and must stay pure in-memory: direct
		// address checks plus the Service follow cache, never store queries.
		info.Match = func(ev model.Event) bool {
			if ev.Type == "message" && ev.Message != nil {
				m := ev.Message
				if strings.EqualFold(m.To, name) || strings.EqualFold(m.To, "all") || strings.EqualFold(m.From, name) {
					return true
				}
				if m.ThreadID != "" && m.ID != m.ThreadID && s.isFollowing(participantID, m.ThreadID) {
					return true
				}
				return false
			}
			return true
		}
	default:
		return nil, model.E(model.CodeForbidden, "invalid actor")
	}
	return s.hub.Subscribe(ctx, info), nil
}
