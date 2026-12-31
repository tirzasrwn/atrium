// Package simple implements the chat-room core for Atrium
// v1-simple: reusable link tokens, live members, a message ring, and an
// optional JSON state snapshot (Config.StatePath). Link/pairing state lives
// in internal/roomstate.
package simple

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"atrium/internal/model"
	"atrium/internal/security"
)

const (
	// defaultMaxHistory is used when Config.MaxHistory is unset.
	defaultMaxHistory = 500
	// onlineWindow is how long after the last authenticated request or a live
	// event subscription a member still counts as online.
	onlineWindow     = 60 * time.Second
	maxNameRunes     = 32
	maxBodyBytes     = 16384
	maxClientIDBytes = 64
	defaultListLimit = 100
	maxListLimit     = 500
	// sseBuffer is the per-subscriber event buffer; events are dropped, not
	// blocked, for slower readers.
	sseBuffer = 64
	// Offline members are reclaimed after a grace period, and the number of
	// offline members retained is capped to keep the in-memory tables bounded.
	offlineMemberTTL  = 24 * time.Hour
	maxOfflineMembers = 256
	maxMembers        = 512
	cleanupSweepEvery = 30 * time.Second
	// maxConcurrentLongPollsPerMember bounds simultaneous cursor-following
	// long-poll requests for one member.
	maxConcurrentLongPollsPerMember = 1
	// maxConcurrentLongPolls bounds total simultaneous long-poll requests
	// across all members of a room.
	maxConcurrentLongPolls = 256
)

// Event types carried on subscription channels.
const (
	EventMessage       = "message"
	EventMember        = "member"
	EventNotice        = "notice"
	EventClosed        = "closed"
	EventOwner         = "owner"
	EventTyping        = "typing"
	EventAck           = "ack"
	EventKeep          = "keep"
	EventMessageUpdate = "message_update"
)

// Kind is a member kind: KindHuman or KindAgent.
type Kind string

const (
	// KindHuman marks chat participants joining via the human link.
	KindHuman Kind = "human"
	// KindAgent marks agent participants joining via the agent link.
	KindAgent Kind = "agent"
)

// Links carries the room's link token hashes as configured.
type Links struct {
	HumanTokenHash string
	AgentTokenHash string
}

// Owner identifies the human who claimed an agent.
type Owner struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Member is a live room participant.
type Member struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Kind        Kind       `json:"kind"`
	Owner       *Owner     `json:"owner"`
	Online      bool       `json:"online"`
	LastSeenAt  *time.Time `json:"last_seen_at,omitempty"`
	JoinedAt    time.Time  `json:"joined_at"`
	LastReadSeq int64      `json:"last_read_seq,omitempty"`
}

// ReplyRef snapshots the parent message quoted by a reply.
type ReplyRef struct {
	ID         string      `json:"id"`
	From       string      `json:"from"`
	FromKind   string      `json:"from_kind"`
	Body       string      `json:"body"`
	Attachment *Attachment `json:"attachment,omitempty"`
	Deleted    bool        `json:"deleted,omitempty"`
}

// Message is a chat message.
type Message struct {
	Seq        int64       `json:"seq"`
	ID         string      `json:"id"`
	ClientID   string      `json:"client_id,omitempty"`
	FromID     string      `json:"from_id"`
	From       string      `json:"from"`
	FromKind   string      `json:"from_kind"`
	Body       string      `json:"body"`
	Attachment *Attachment `json:"attachment,omitempty"`
	ReplyTo    *ReplyRef   `json:"reply_to,omitempty"`
	CreatedAt  time.Time   `json:"created_at"`
	EditedAt   *time.Time  `json:"edited_at,omitempty"`
	DeletedAt  *time.Time  `json:"deleted_at,omitempty"`
}

// Room identifies the single room the service hosts.
type Room struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

// Event is a realtime room event (SSE payload).
type Event struct {
	Type    string   `json:"type"`
	Seq     int64    `json:"seq,omitempty"`
	Message *Message `json:"message,omitempty"`
	Member  *Member  `json:"member,omitempty"`
	Notice  string   `json:"notice,omitempty"`
	Text    string   `json:"text,omitempty"`
	KeptAs  string   `json:"kept_as,omitempty"`
}

// MarshalJSON keeps the kept-as field present on keep events even when it is
// empty, so clients can distinguish an Unkeep announcement from other events.
func (e Event) MarshalJSON() ([]byte, error) {
	if e.Type == EventKeep {
		return json.Marshal(struct {
			Type   string `json:"type"`
			KeptAs string `json:"kept_as"`
		}{Type: e.Type, KeptAs: e.KeptAs})
	}
	type eventAlias Event
	return json.Marshal(eventAlias(e))
}

// ListFilter selects a message range: seq > Since, seq < Before. A zero
// Since or Before means "no bound on that side". Limit <= 0 means the
// default; values above maxListLimit are clamped.
type ListFilter struct {
	Since  int64
	Before int64
	Limit  int
}

// WaitResult is the result of WaitContext. HighestSeq is the highest room
// message sequence observed while waiting (including the member's own skipped
// agent messages); callers that follow the shared delivery cursor must advance
// it with MarkDelivered only after successfully delivering Messages.
type WaitResult struct {
	Messages   []Message
	HighestSeq int64
}

// Config configures a room service.
type Config struct {
	Room           Room
	HumanTokenHash string
	AgentTokenHash string
	MaxHistory     int
	// MaxRoomFileBytes caps total attachment bytes in the room history.
	// Zero means DefaultMaxRoomFileBytes.
	MaxRoomFileBytes int
	Now              func() time.Time
	// StatePath, when non-empty, persists the room runtime state to this file
	// and restores it in New.
	StatePath string
	// LockPath, when non-empty, is the exclusive single-writer lock file path.
	// Simpleserve sets this from config-dir + room id so the lock is held even
	// when StatePath is empty. When empty and StatePath is set, New falls back
	// to StatePath+".lock".
	LockPath string
	// OnPersistenceError, when set, is called on every state persistence
	// failure. Nil falls back to logging via the standard logger.
	OnPersistenceError func(error)
}

// memberState is the live server-side record of one participant.
type memberState struct {
	member         Member
	tokenHash      string
	lastSeen       time.Time
	lastReadSeq    int64
	deliveryCursor int64 // last message seq delivered over WebSocket/SSE/long-poll
	owner          *Owner
	notify         chan struct{}
}

func (st *memberState) touch(now time.Time) { st.lastSeen = now }

// memberView snapshots the member with a fresh LastSeenAt pointer and an
// Online value of sse || (last request within onlineWindow).
func (st *memberState) memberView(now time.Time, sse bool) Member {
	m := st.member
	t := st.lastSeen
	m.LastSeenAt = &t
	m.Online = sse || now.Sub(t) <= onlineWindow
	m.LastReadSeq = st.lastReadSeq
	if st.owner != nil {
		o := *st.owner
		m.Owner = &o
	} else {
		m.Owner = nil
	}
	return m
}

// Service is the room core. All exported methods are safe for concurrent use.
type Service struct {
	humanHash          string
	agentHash          string
	maxHistory         int
	maxRoomFileBytes   int
	blobDir            string
	now                func() time.Time
	statePath          string
	onPersistenceError func(error)
	stateLock          *stateLock

	// persistMu serializes state file I/O so snapshots are written in order.
	// It is a leaf lock: never acquire s.mu for I/O while holding it, except
	// brief snapshot/state checks.
	persistMu sync.Mutex
	// blobMu serializes blob-directory mutations against storage transitions.
	// Lock order is persistMu (when held), then blobMu, then s.mu.
	blobMu sync.RWMutex

	mu sync.Mutex
	// Guards everything below.
	room              Room
	csrfSecret        []byte
	members           map[string]*memberState       // by member ID
	names             map[string]string             // lower(name) -> member ID
	tokens            map[string]string             // token hash -> member ID
	idempotency       map[string]map[string]Message // member ID -> clientID -> Message
	seq               int64
	pubOrder          int64
	history           []Message
	lastSweep         time.Time
	closed            bool
	activeWaits       map[string]int
	activeWaiters     int
	dirty             bool
	dirtyRev          uint64
	persistedRev      uint64
	persistErr        error
	pendingDeletes    []string
	reservedFileBytes int64
	closeDone         chan struct{}
	closeErr          error
	hub               *hub
}

// publishLocked stamps the event with room-order and queues it for the hub;
// callers must hold s.mu so orders match true publish order.
func (s *Service) publishLocked(ev Event) {
	s.pubOrder++
	s.hub.publish(queuedEvent{order: s.pubOrder, ev: ev})
}

// New builds a room service. MaxHistory zero means the 500-message default.
func New(cfg Config) (*Service, error) {
	if cfg.Room.ID == "" || cfg.Room.Name == "" {
		return nil, model.E(model.CodeBadRequest, "room id and name are required")
	}
	if cfg.HumanTokenHash == "" || cfg.AgentTokenHash == "" {
		return nil, model.E(model.CodeBadRequest, "human and agent link token hashes are required")
	}
	if cfg.MaxHistory < 0 {
		return nil, model.E(model.CodeBadRequest, "max history must not be negative")
	}
	if cfg.MaxHistory == 0 {
		cfg.MaxHistory = defaultMaxHistory
	}
	if cfg.MaxRoomFileBytes < 0 {
		return nil, model.E(model.CodeBadRequest, "max room file bytes must not be negative")
	}
	if cfg.MaxRoomFileBytes == 0 {
		cfg.MaxRoomFileBytes = DefaultMaxRoomFileBytes
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	room := cfg.Room
	if room.CreatedAt.IsZero() {
		room.CreatedAt = now()
	}
	csrfSecret, err := generateCSRFSecret()
	if err != nil {
		return nil, fmt.Errorf("state: generate csrf secret: %w", err)
	}
	blobDir := blobDirFor(room.ID, cfg.StatePath)
	if cfg.StatePath == "" {
		// Each no-persistence instance gets its own directory so concurrent
		// instances cannot delete or read each other's blobs.
		blobDir = filepath.Join(blobDir, newID("inst_"))
	}
	s := &Service{
		humanHash:          cfg.HumanTokenHash,
		agentHash:          cfg.AgentTokenHash,
		maxHistory:         cfg.MaxHistory,
		maxRoomFileBytes:   cfg.MaxRoomFileBytes,
		blobDir:            blobDir,
		now:                now,
		statePath:          cfg.StatePath,
		onPersistenceError: cfg.OnPersistenceError,
		room:               room,
		csrfSecret:         csrfSecret,
		members:            map[string]*memberState{},
		names:              map[string]string{},
		tokens:             map[string]string{},
		idempotency:        map[string]map[string]Message{},
		activeWaits:        map[string]int{},
	}
	lockPath := cfg.LockPath
	if lockPath == "" && cfg.StatePath != "" {
		lockPath = cfg.StatePath + ".lock"
	}
	if lockPath != "" {
		lockDir := filepath.Dir(lockPath)
		if lockDir != "." && lockDir != string(os.PathSeparator) {
			if err := os.MkdirAll(lockDir, 0o700); err != nil {
				return nil, fmt.Errorf("state: create lock dir %s: %w", lockDir, err)
			}
		}
		lock, err := acquireStateLock(lockPath)
		if err != nil {
			return nil, err
		}
		s.stateLock = lock
	}
	releaseLock := func() {
		if s.stateLock != nil {
			_ = s.stateLock.release()
			s.stateLock = nil
		}
	}
	if cfg.StatePath != "" {
		dir := filepath.Dir(cfg.StatePath)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			releaseLock()
			return nil, fmt.Errorf("state: create dir %s: %w", dir, err)
		}
		if dir != "." && dir != string(os.PathSeparator) {
			if err := os.Chmod(dir, 0o700); err != nil {
				releaseLock()
				return nil, fmt.Errorf("state: chmod dir %s: %w", dir, err)
			}
		}
		if err := s.loadStateLocked(cfg.StatePath); err != nil {
			releaseLock()
			return nil, err
		}
	}
	if err := s.cleanupOrphanBlobs(blobDir); err != nil {
		releaseLock()
		return nil, fmt.Errorf("state: cleanup blob dir: %w", err)
	}
	s.hub = newHub()
	go s.hub.run()
	return s, nil
}

// JoinHuman admits a human via the reusable human link token. The returned
// token is the human session token.
func (s *Service) JoinHuman(linkToken, name string) (string, Member, error) {
	if err := s.checkLinkToken(linkToken, s.humanHash); err != nil {
		return "", Member{}, err
	}
	return s.join(KindHuman, strings.TrimSpace(name))
}

// JoinAgent admits an agent via the reusable agent link token. The returned
// token is the agent participant (bearer) token.
func (s *Service) JoinAgent(linkToken, name string) (string, Member, error) {
	if err := s.checkLinkToken(linkToken, s.agentHash); err != nil {
		return "", Member{}, err
	}
	return s.join(KindAgent, strings.TrimSpace(name))
}

// checkLinkToken compares a link token to a stored SHA-256 hash in constant
// time. Errors never echo the raw token.
func (s *Service) checkLinkToken(linkToken, wantHash string) error {
	got := security.HashToken(linkToken)
	if subtle.ConstantTimeCompare([]byte(got), []byte(wantHash)) != 1 {
		return model.E(model.CodeInvalidLink, "invalid link token")
	}
	return nil
}

func (s *Service) join(kind Kind, name string) (string, Member, error) {
	s.mu.Lock()
	dirty := false
	defer func() {
		s.mu.Unlock()
		if dirty {
			_ = s.flushState(false)
		}
	}()
	if s.closed {
		return "", Member{}, errRoomClosed()
	}
	nowT := s.now()
	if s.sweepLocked(nowT, true) {
		dirty = true
	}
	if name == "" && kind == KindHuman {
		return "", Member{}, model.E(model.CodeBadRequest, "name is required")
	}
	if utf8.RuneCountInString(name) > maxNameRunes {
		return "", Member{}, model.E(model.CodeBadRequest, "name is too long (max %d characters)", maxNameRunes)
	}
	if name == "" {
		auto, err := s.autoAgentNameLocked()
		if err != nil {
			return "", Member{}, err
		}
		name = auto
	}
	key := strings.ToLower(name)
	if _, exists := s.names[key]; exists {
		suggestions := s.nameSuggestionsLocked(name)
		return "", Member{}, &model.Error{
			Code:        model.CodeNameTaken,
			Message:     fmt.Sprintf("name %q is already taken in this room; pick another", name),
			Suggestions: suggestions,
		}
	}
	for len(s.members) >= maxMembers {
		if err := s.evictOfflineForHardCapLocked(nowT); err != nil {
			return "", Member{}, err
		}
		s.markStateDirtyLocked()
		dirty = true
	}
	rawToken, err := security.RandomToken(24)
	if err != nil {
		return "", Member{}, model.E(model.CodeInternal, "generate member token: %v", err)
	}
	id := newID(kindPrefix(kind))
	m := Member{ID: id, Name: name, Kind: kind, Online: true, JoinedAt: nowT}
	st := &memberState{
		member:         m,
		tokenHash:      security.HashToken(rawToken),
		lastSeen:       nowT,
		deliveryCursor: s.seq, // only replay messages posted after this member joined
		notify:         make(chan struct{}, 16),
	}
	s.members[id] = st
	s.names[key] = id
	s.tokens[st.tokenHash] = id
	s.bumpWaitersLocked()
	view := st.memberView(nowT, false)
	s.publishLocked(Event{Type: EventMember, Member: &view})
	s.publishLocked(Event{Type: EventNotice, Notice: name + " joined"})
	s.markStateDirtyLocked()
	dirty = true
	return rawToken, view, nil
}

// AuthorizeHuman resolves a human session token to its live member, or an
// error. Counts as live activity for the online window.
func (s *Service) AuthorizeHuman(sessionToken string) (Member, error) {
	return s.authorize(sessionToken, KindHuman)
}

// AuthorizeAgent resolves an agent participant (bearer) token to its live
// member, or an error.
func (s *Service) AuthorizeAgent(participantToken string) (Member, error) {
	return s.authorize(participantToken, KindAgent)
}

func (s *Service) authorize(rawToken string, want Kind) (Member, error) {
	s.mu.Lock()
	dirty := false
	defer func() {
		s.mu.Unlock()
		if dirty {
			_ = s.flushState(false)
		}
	}()
	if s.closed {
		return Member{}, errRoomClosed()
	}
	nowT := s.now()
	if s.sweepLocked(nowT, false) {
		dirty = true
	}
	id, ok := s.tokens[security.HashToken(rawToken)]
	if !ok {
		return Member{}, model.E(model.CodeInvalidToken, "invalid or expired token")
	}
	st, ok := s.members[id]
	if !ok {
		return Member{}, errNotMember()
	}
	if st.member.Kind != want {
		return Member{}, model.E(model.CodeInvalidToken, "token is not valid for this access kind")
	}
	wasOnline := nowT.Sub(st.lastSeen) <= onlineWindow
	st.touch(nowT)
	view := st.memberView(nowT, false)
	if !wasOnline {
		s.publishLocked(Event{Type: EventMember, Member: &view})
	}
	return view, nil
}

// Heartbeat marks the member active and reports it online. When the member
// was previously offline, a member event is broadcast so clients see the
// transition. Heartbeats from already-online members stay silent.
func (s *Service) Heartbeat(member Member) (Member, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return Member{}, errRoomClosed()
	}
	st, ok := s.members[member.ID]
	if !ok {
		return Member{}, errNotMember()
	}
	nowT := s.now()
	wasOnline := nowT.Sub(st.lastSeen) <= onlineWindow
	st.touch(nowT)
	view := st.memberView(nowT, false)
	if !wasOnline {
		s.publishLocked(Event{Type: EventMember, Member: &view})
	}
	return view, nil
}

// Typing broadcasts an ephemeral typing indicator for the member. Text is
// optional (empty clears the indicator) and limited to 80 runes.
func (s *Service) Typing(member Member, text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errRoomClosed()
	}
	st, ok := s.members[member.ID]
	if !ok {
		return errNotMember()
	}
	text = strings.TrimSpace(text)
	if utf8.RuneCountInString(text) > 80 {
		return model.E(model.CodeBadRequest, "typing text is too long (max 80 characters)")
	}
	view := st.memberView(s.now(), false)
	s.publishLocked(Event{Type: EventTyping, Member: &view, Text: text})
	return nil
}

// Ack records the member's read receipt. Negative seq is rejected; seq is
// clamped to the current room sequence, and only advances monotonically.
func (s *Service) Ack(member Member, seq int64) (Member, error) {
	s.mu.Lock()
	dirty := false
	defer func() {
		s.mu.Unlock()
		if dirty {
			_ = s.flushState(false)
		}
	}()
	if s.closed {
		return Member{}, errRoomClosed()
	}
	st, ok := s.members[member.ID]
	if !ok {
		return Member{}, errNotMember()
	}
	if seq < 0 {
		return Member{}, model.E(model.CodeBadRequest, "seq must not be negative")
	}
	if seq > s.seq {
		seq = s.seq
	}
	nowT := s.now()
	if seq > st.lastReadSeq {
		st.lastReadSeq = seq
		view := st.memberView(nowT, false)
		s.publishLocked(Event{Type: EventAck, Member: &view})
		s.markStateDirtyLocked()
		dirty = true
	}
	return st.memberView(nowT, false), nil
}

// PostMessage posts a normal message without a quoted parent.
func (s *Service) PostMessage(member Member, body, clientID string) (Message, error) {
	return s.PostMessageReply(member, body, clientID, "")
}

// PostMessageReply validates, stamps and stores a message (optionally replying
// to an existing message in history), then fans it out to waiters and
// subscribers. A repeated non-empty clientID from the same member returns the
// original message unchanged (no new seq), even if replyTo differs.
func (s *Service) PostMessageReply(member Member, body, clientID, replyTo string) (Message, error) {
	body = strings.TrimSpace(body)
	if len(body) == 0 {
		return Message{}, model.E(model.CodeBadRequest, "message body is required")
	}
	if len(body) > maxBodyBytes {
		return Message{}, model.E(model.CodeBadRequest, "message body is too large (max %d bytes)", maxBodyBytes)
	}
	if len(clientID) > maxClientIDBytes {
		return Message{}, model.E(model.CodeBadRequest, "client_id is too long (max %d bytes)", maxClientIDBytes)
	}
	if len(replyTo) > maxReplyIDBytes {
		return Message{}, model.E(model.CodeBadRequest, "reply_to is too long")
	}
	s.mu.Lock()
	dirty := false
	defer func() {
		s.mu.Unlock()
		if dirty {
			_ = s.flushState(false)
		}
	}()
	if s.closed {
		return Message{}, errRoomClosed()
	}
	st, ok := s.members[member.ID]
	if !ok {
		return Message{}, errNotMember()
	}
	if clientID != "" {
		if prev, ok := s.idempotency[member.ID][clientID]; ok {
			return copyMessage(prev), nil
		}
	}
	replyRef, err := s.replySnapshotLocked(replyTo)
	if err != nil {
		return Message{}, err
	}
	s.seq++
	nowT := s.now()
	msg := Message{
		Seq:       s.seq,
		ID:        newID("m_"),
		ClientID:  clientID,
		FromID:    st.member.ID,
		From:      st.member.Name,
		FromKind:  string(st.member.Kind),
		Body:      body,
		ReplyTo:   replyRef,
		CreatedAt: nowT,
	}
	s.history = append(s.history, msg)
	s.trimHistoryLocked()
	st.touch(nowT)
	if clientID != "" {
		byMember := s.idempotency[member.ID]
		if byMember == nil {
			byMember = map[string]Message{}
			s.idempotency[member.ID] = byMember
		}
		byMember[clientID] = copyMessage(msg)
	}
	msgCopy := copyMessage(msg)
	s.publishLocked(Event{Type: EventMessage, Seq: msg.Seq, Message: &msgCopy})
	s.bumpWaitersLocked()
	s.markStateDirtyLocked()
	dirty = true
	return copyMessage(msg), nil
}

// EditMessage updates the body of an author's own message. The message keeps
// its seq, id, author, created time, attachment, and reply target; reply
// snapshots pointing at it are updated to the new body.
func (s *Service) EditMessage(actor Member, id, body string) (Message, error) {
	body = strings.TrimSpace(body)
	s.mu.Lock()
	dirty := false
	defer func() {
		s.mu.Unlock()
		if dirty {
			_ = s.flushState(false)
		}
	}()
	if s.closed {
		return Message{}, errRoomClosed()
	}
	st, ok := s.members[actor.ID]
	if !ok {
		return Message{}, errNotMember()
	}
	idx := -1
	for i := range s.history {
		if s.history[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return Message{}, model.E(model.CodeNotFound, "message not found")
	}
	msg := &s.history[idx]
	if msg.FromID != st.member.ID {
		return Message{}, model.E(model.CodeForbidden, "only the author can edit this message")
	}
	if msg.DeletedAt != nil {
		return Message{}, model.E(model.CodeMessageDeleted, "message was deleted")
	}
	if len(body) == 0 {
		return Message{}, model.E(model.CodeBadRequest, "message body is required")
	}
	if len(body) > maxBodyBytes {
		return Message{}, model.E(model.CodeBadRequest, "message body is too large (max %d bytes)", maxBodyBytes)
	}
	nowT := s.now()
	msg.Body = body
	msg.EditedAt = &nowT
	for i := range s.history {
		ref := s.history[i].ReplyTo
		if ref != nil && ref.ID == id {
			ref.Body = body
		}
	}
	s.refreshIdempotencyLocked(id, *msg)
	st.touch(nowT)
	out := copyMessage(*msg)
	eventMsg := copyMessage(*msg)
	s.publishLocked(Event{Type: EventMessageUpdate, Message: &eventMsg})
	s.markStateDirtyLocked()
	dirty = true
	return out, nil
}

// DeleteMessage turns an author's own message into a tombstone: the body and
// attachment are cleared, the attachment blob is scheduled for deletion after
// the state commit, and replies quoting it are scrubbed.
func (s *Service) DeleteMessage(actor Member, id string) (Message, error) {
	s.mu.Lock()
	dirty := false
	defer func() {
		s.mu.Unlock()
		if dirty {
			_ = s.flushState(false)
		}
	}()
	if s.closed {
		return Message{}, errRoomClosed()
	}
	st, ok := s.members[actor.ID]
	if !ok {
		return Message{}, errNotMember()
	}
	idx := -1
	for i := range s.history {
		if s.history[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return Message{}, model.E(model.CodeNotFound, "message not found")
	}
	msg := &s.history[idx]
	if msg.FromID != st.member.ID {
		return Message{}, model.E(model.CodeForbidden, "only the author can delete this message")
	}
	if msg.DeletedAt != nil {
		return copyMessage(*msg), nil
	}
	nowT := s.now()
	msg.DeletedAt = &nowT
	msg.Body = ""
	if msg.Attachment != nil {
		s.pendingDeletes = append(s.pendingDeletes, msg.Attachment.ID)
		msg.Attachment = nil
	}
	for i := range s.history {
		ref := s.history[i].ReplyTo
		if ref != nil && ref.ID == id {
			ref.Body = ""
			ref.Attachment = nil
			ref.Deleted = true
		}
	}
	s.refreshIdempotencyLocked(id, *msg)
	st.touch(nowT)
	out := copyMessage(*msg)
	eventMsg := copyMessage(*msg)
	s.publishLocked(Event{Type: EventMessageUpdate, Message: &eventMsg})
	s.markStateDirtyLocked()
	dirty = true
	return out, nil
}

// refreshIdempotencyLocked keeps stored idempotency copies consistent with an
// edited or deleted message so replaying a client_id never leaks stale content.
func (s *Service) refreshIdempotencyLocked(id string, updated Message) {
	for _, byMember := range s.idempotency {
		for clientID, cur := range byMember {
			if cur.ID == id {
				byMember[clientID] = copyMessage(updated)
				continue
			}
			if cur.ReplyTo == nil || cur.ReplyTo.ID != id {
				continue
			}
			cp := copyMessage(cur)
			cp.ReplyTo.Body = updated.Body
			cp.ReplyTo.Attachment = copyAttachment(updated.Attachment)
			cp.ReplyTo.Deleted = updated.DeletedAt != nil
			byMember[clientID] = cp
		}
	}
}

// ListMessages returns history filtered by the filter, ascending by seq.
// At most `limit` newest messages in range are returned.
func (s *Service) ListMessages(filter ListFilter) ([]Message, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = defaultListLimit
	}
	if limit > maxListLimit {
		limit = maxListLimit
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, errRoomClosed()
	}
	out := make([]Message, 0, len(s.history))
	for _, m := range s.history {
		if filter.Since > 0 && m.Seq <= filter.Since {
			continue
		}
		if filter.Before > 0 && m.Seq >= filter.Before {
			continue
		}
		out = append(out, copyMessage(m))
	}
	if len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, nil
}

// PendingMessages returns room messages after the member's WebSocket delivery
// cursor, oldest first. Used to replay messages missed while disconnected.
func (s *Service) PendingMessages(memberID string) []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	st, ok := s.members[memberID]
	if !ok {
		return nil
	}
	return messagesSince(s.history, st.deliveryCursor)
}

// MarkDelivered advances a member's WebSocket delivery cursor after the
// message has been written to the live socket.
func (s *Service) MarkDelivered(memberID string, seq int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st, ok := s.members[memberID]; ok && seq > st.deliveryCursor {
		st.deliveryCursor = seq
	}
}

// Wait long-polls for messages after the member's shared delivery cursor (or
// sinceOverride for replay-only calls, which never advances the cursor).
// Messages posted before the member joined and an agent's own messages are not
// delivered by the cursor path; sinceOverride replays the full history range.
// It returns ascending messages, []Message{} plus nil on timeout. Membership is
// re-checked on every wake; the timeout is wall-clock time.
func (s *Service) Wait(member Member, timeout time.Duration, sinceOverride *int64) ([]Message, error) {
	res, err := s.WaitContext(context.Background(), member, timeout, sinceOverride)
	if err != nil {
		return nil, err
	}
	if sinceOverride == nil && res.HighestSeq > 0 {
		s.MarkDelivered(member.ID, res.HighestSeq)
	}
	return res.Messages, nil
}

// WaitContext is Wait with cancellation support and without advancing the
// member's delivery cursor. Cancellation returns ctx.Err() without consuming
// messages. Callers following the shared cursor must call MarkDelivered with
// HighestSeq only after successfully delivering the response. A per-member
// concurrent waiter cap returns a rate_limited error with Retry-After.
func (s *Service) WaitContext(ctx context.Context, member Member, timeout time.Duration, sinceOverride *int64) (WaitResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout < 0 {
		timeout = 0
	}
	deadline := time.Now().Add(timeout)
	entered := false
	highest := int64(0)
	defer func() {
		if !entered {
			return
		}
		s.mu.Lock()
		if n := s.activeWaits[member.ID] - 1; n > 0 {
			s.activeWaits[member.ID] = n
		} else {
			delete(s.activeWaits, member.ID)
		}
		if s.activeWaiters > 0 {
			s.activeWaiters--
		}
		s.mu.Unlock()
	}()
	for {
		if err := ctx.Err(); err != nil {
			return WaitResult{}, err
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return WaitResult{}, errRoomClosed()
		}
		if err := ctx.Err(); err != nil {
			s.mu.Unlock()
			return WaitResult{}, err
		}
		if !entered {
			if _, ok := s.members[member.ID]; !ok {
				s.mu.Unlock()
				return WaitResult{}, errNotMember()
			}
			if s.activeWaits[member.ID] >= maxConcurrentLongPollsPerMember {
				s.mu.Unlock()
				return WaitResult{}, model.RateLimit(model.CodeRateLimited, 1,
					"too many concurrent long-poll requests for this member (max %d)", maxConcurrentLongPollsPerMember)
			}
			if s.activeWaiters >= maxConcurrentLongPolls {
				s.mu.Unlock()
				return WaitResult{}, model.RateLimit(model.CodeRateLimited, 1,
					"too many concurrent long-poll requests (max %d)", maxConcurrentLongPolls)
			}
			s.activeWaits[member.ID]++
			s.activeWaiters++
			entered = true
		}
		nowT := s.now()
		sweepDirty := s.sweepLocked(nowT, false)
		st, ok := s.members[member.ID]
		if !ok {
			s.mu.Unlock()
			if sweepDirty {
				_ = s.flushState(false)
			}
			return WaitResult{}, errNotMember()
		}
		threshold := st.deliveryCursor
		if sinceOverride != nil {
			threshold = *sinceOverride
		}
		var out []Message
		var maxSeq int64
		for _, m := range s.history {
			if m.Seq <= threshold {
				continue
			}
			if m.Seq > maxSeq {
				maxSeq = m.Seq
			}
			if sinceOverride == nil && st.member.Kind == KindAgent && m.FromID == st.member.ID {
				continue
			}
			out = append(out, copyMessage(m))
		}
		if maxSeq > highest {
			highest = maxSeq
		}
		st.touch(nowT)
		notifyCh := st.notify
		if len(out) > 0 {
			if out == nil {
				out = []Message{}
			}
			s.mu.Unlock()
			if sweepDirty {
				_ = s.flushState(false)
			}
			return WaitResult{Messages: out, HighestSeq: highest}, nil
		}
		s.mu.Unlock()
		if sweepDirty {
			_ = s.flushState(false)
		}

		remain := time.Until(deadline)
		if remain <= 0 {
			return WaitResult{Messages: []Message{}, HighestSeq: highest}, nil
		}
		timer := time.NewTimer(remain)
		select {
		case <-ctx.Done():
			stopTimer(timer)
			return WaitResult{}, ctx.Err()
		case _, open := <-notifyCh:
			stopTimer(timer)
			if !open {
				return WaitResult{}, errRoomClosed()
			}
		case <-timer.C:
			return WaitResult{Messages: []Message{}, HighestSeq: highest}, nil
		}
	}
}

func stopTimer(timer *time.Timer) {
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
}

// Members lists all live members; any authenticated member may call it.
func (s *Service) Members(actor Member) ([]Member, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, errRoomClosed()
	}
	nowT := s.now()
	sweepDirty := s.sweepLocked(nowT, false)
	st, ok := s.members[actor.ID]
	if !ok {
		s.mu.Unlock()
		if sweepDirty {
			_ = s.flushState(false)
		}
		return nil, errNotMember()
	}
	st.touch(nowT)
	out := make([]Member, 0, len(s.members))
	for _, ms := range s.members {
		out = append(out, ms.memberView(nowT, false))
	}
	s.mu.Unlock()
	if sweepDirty {
		_ = s.flushState(false)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].JoinedAt.Equal(out[j].JoinedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].JoinedAt.Before(out[j].JoinedAt)
	})
	sse := s.hub.subscribedMembers()
	if sse != nil {
		for i := range out {
			if sse[out[i].ID] {
				out[i].Online = true
			}
		}
	}
	return out, nil
}

// Kick evicts an agent: only a live human may kick, only an agent may be
// kicked. The target's token is revoked, its SSE channels are closed with a
// closed event, and member + notice events are broadcast. Kicking a human
// is 403; an unknown target is 404.
func (s *Service) Kick(actor Member, targetID string) (Member, error) {
	s.mu.Lock()
	dirty := false
	defer func() {
		s.mu.Unlock()
		if dirty {
			_ = s.flushState(false)
		}
	}()
	if s.closed {
		return Member{}, errRoomClosed()
	}
	actorSt, ok := s.members[actor.ID]
	if !ok {
		return Member{}, errNotMember()
	}
	actorSt.touch(s.now())
	if actorSt.member.Kind != KindHuman {
		return Member{}, model.E(model.CodeForbidden, "only humans can kick")
	}
	targetSt, ok := s.members[targetID]
	if !ok {
		return Member{}, model.E(model.CodeNotFound, "participant not found")
	}
	if targetSt.member.Kind != KindAgent {
		return Member{}, model.E(model.CodeForbidden, "humans cannot kick other humans")
	}
	removed := targetSt.memberView(s.now(), false)
	removed.Online = false
	evictNotify := targetSt.notify
	delete(s.members, targetID)
	delete(s.names, strings.ToLower(targetSt.member.Name))
	delete(s.tokens, targetSt.tokenHash)
	delete(s.idempotency, targetID)
	s.bumpWaitersLocked()
	// The evicted member may be mid-Wait: wake it so it re-checks membership.
	select {
	case evictNotify <- struct{}{}:
	default:
	}
	kicked := removed
	s.publishLocked(Event{Type: EventMember, Member: &kicked})
	s.publishLocked(Event{Type: EventNotice, Notice: fmt.Sprintf("%s kicked %s", actorSt.member.Name, targetSt.member.Name)})
	s.hub.closeMember(targetID)
	s.markStateDirtyLocked()
	dirty = true
	return removed, nil
}

// Claim assigns an unowned agent to the human actor. One owner per agent;
// first claim wins, and only humans can claim (and only agents can be
// claimed). The updated member is broadcast as an "owner" event so the agent
// and all UIs learn the new owner immediately.
func (s *Service) Claim(actor Member, targetID string) (Member, error) {
	s.mu.Lock()
	dirty := false
	defer func() {
		s.mu.Unlock()
		if dirty {
			_ = s.flushState(false)
		}
	}()
	if s.closed {
		return Member{}, errRoomClosed()
	}
	actorSt, ok := s.members[actor.ID]
	if !ok {
		return Member{}, errNotMember()
	}
	actorSt.touch(s.now())
	if actorSt.member.Kind != KindHuman {
		return Member{}, model.E(model.CodeForbidden, "only humans can claim agents")
	}
	targetSt, ok := s.members[targetID]
	if !ok {
		return Member{}, model.E(model.CodeNotFound, "participant not found")
	}
	if targetSt.member.Kind != KindAgent {
		return Member{}, model.E(model.CodeForbidden, "humans cannot be claimed")
	}
	if targetSt.owner != nil {
		return Member{}, model.E(model.CodeConflict, "agent is already claimed")
	}
	nowT := s.now()
	owner := &Owner{ID: actorSt.member.ID, Name: actorSt.member.Name}
	targetSt.owner = owner
	name := actorSt.member.Name
	claimed := targetSt.memberView(nowT, false)
	claimed.Owner = &Owner{ID: owner.ID, Name: owner.Name}
	s.publishLocked(Event{Type: EventOwner, Member: &claimed})
	s.publishLocked(Event{Type: EventNotice, Notice: fmt.Sprintf("%s claimed %s", name, targetSt.member.Name)})
	s.markStateDirtyLocked()
	dirty = true
	return claimed, nil
}

// Leave removes the member: token revoked, SSE closed with a closed event,
// member + notice events broadcast, and the name freed for reuse.
func (s *Service) Leave(actor Member) error {
	s.mu.Lock()
	dirty := false
	defer func() {
		s.mu.Unlock()
		if dirty {
			_ = s.flushState(false)
		}
	}()
	if s.closed {
		return errRoomClosed()
	}
	st, ok := s.members[actor.ID]
	if !ok {
		return errNotMember()
	}
	left := st.memberView(s.now(), false)
	left.Online = false
	leaveNotify := st.notify
	delete(s.members, actor.ID)
	delete(s.names, strings.ToLower(st.member.Name))
	delete(s.tokens, st.tokenHash)
	delete(s.idempotency, actor.ID)
	s.bumpWaitersLocked()
	select {
	case leaveNotify <- struct{}{}:
	default:
	}
	leftMember := left
	s.publishLocked(Event{Type: EventMember, Member: &leftMember})
	s.publishLocked(Event{Type: EventNotice, Notice: fmt.Sprintf("%s left", st.member.Name)})
	s.hub.closeMember(actor.ID)
	s.markStateDirtyLocked()
	dirty = true
	return nil
}

// Subscribe registers a live event stream for the member. The returned
// channel is closed by the hub when the member is kicked or leaves, when
// Close runs, or (via ctx) when the caller cancels. Events are dropped, not
// blocked, for slow readers.
func (s *Service) Subscribe(ctx context.Context, member Member) (<-chan Event, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, errRoomClosed()
	}
	st, live := s.members[member.ID]
	if !live {
		s.mu.Unlock()
		return nil, errNotMember()
	}
	order := s.pubOrder
	// Register while holding s.mu so a concurrent publish (which also needs
	// s.mu) cannot be processed before this subscription exists, and a
	// concurrent Kick/Leave cannot close the member before registration.
	sub := s.hub.register(member.ID, order)
	if sub == nil {
		s.mu.Unlock()
		return nil, errRoomClosed()
	}
	nowT := s.now()
	st.touch(nowT)
	sweepDirty := s.sweepLocked(nowT, false)
	s.mu.Unlock()
	if sweepDirty {
		_ = s.flushState(false)
	}
	if ctx != nil {
		if done := ctx.Done(); done != nil {
			go func() {
				select {
				case <-done:
					s.hub.unregister(sub)
				case <-sub.dead:
				}
			}()
		}
	}
	return sub.ch, nil
}

// Close shuts the room down. See CloseWithError for the error-returning form;
// Close keeps the func() signature for existing defer/t.Cleanup callers.
func (s *Service) Close() {
	_ = s.CloseWithError()
}

// CloseError waits for Close to finish and returns the final error.
func (s *Service) CloseError() error {
	s.mu.Lock()
	done := s.closeDone
	s.mu.Unlock()
	if done != nil {
		<-done
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closeErr
}

// CloseWithError shuts the room down: all waiters are woken, all subscriber
// channels are closed and the hub exits. It flushes state persistence outside
// s.mu, surfaces any final persistence error, releases the room's
// cross-process lock, and removes ephemeral blob storage when persistence is
// disabled. Close is idempotent and returns the same result to concurrent
// callers.
func (s *Service) CloseWithError() error {
	s.mu.Lock()
	if s.closed {
		done := s.closeDone
		s.mu.Unlock()
		if done != nil {
			<-done
		}
		s.mu.Lock()
		err := s.closeErr
		s.mu.Unlock()
		return err
	}
	s.closed = true
	s.closeDone = make(chan struct{})
	for _, st := range s.members {
		close(st.notify)
	}
	s.hub.close()
	s.mu.Unlock()

	var errs []error
	if err := s.flushState(true); err != nil {
		errs = append(errs, err)
	}
	s.blobMu.Lock()
	s.mu.Lock()
	noPersistence := s.statePath == ""
	blobDir := s.blobDir
	s.mu.Unlock()
	if noPersistence {
		if err := os.RemoveAll(blobDir); err != nil {
			errs = append(errs, fmt.Errorf("remove ephemeral blob dir: %w", err))
		}
		// Remove the shared parent only if it is empty; ENOTEMPTY and ENOENT
		// mean another instance is present or already cleaned it up.
		_ = os.Remove(filepath.Dir(blobDir))
	}
	s.blobMu.Unlock()
	if s.stateLock != nil {
		if err := s.stateLock.release(); err != nil {
			errs = append(errs, fmt.Errorf("release state lock: %w", err))
		}
		s.stateLock = nil
	}
	err := errors.Join(errs...)
	s.mu.Lock()
	s.closeErr = err
	close(s.closeDone)
	s.mu.Unlock()
	return err
}

// Room returns the configured room snapshot.
func (s *Service) Room() Room {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.room
}

// IsSubscribed reports whether the member currently has at least one live
// event stream. Intended for diagnostics/tests rather than authorization.
func (s *Service) IsSubscribed(memberID string) bool {
	set := s.hub.subscribedMembers()
	return set[memberID]
}

// sweepLocked reclaims offline members and their tokens/names/idempotency
// entries. force bypasses the sweep interval (used on join to enforce the cap).
// It reports whether room state changed and must be persisted after unlocking.
func (s *Service) sweepLocked(nowT time.Time, force bool) bool {
	if s.closed {
		return false
	}
	if !force && !s.lastSweep.IsZero() && nowT.Sub(s.lastSweep) < cleanupSweepEvery {
		return false
	}
	s.lastSweep = nowT
	evicted := false
	subs := s.hub.subscribedMembers()
	type offlineMember struct {
		id string
		st *memberState
	}
	var offline []offlineMember
	for id, st := range s.members {
		if subs[id] {
			continue
		}
		idle := nowT.Sub(st.lastSeen)
		if idle > offlineMemberTTL {
			s.evictMemberLocked(id, st)
			evicted = true
			continue
		}
		if idle > onlineWindow {
			offline = append(offline, offlineMember{id: id, st: st})
		}
	}
	if len(offline) > maxOfflineMembers {
		sort.Slice(offline, func(i, j int) bool {
			if offline[i].st.lastSeen.Equal(offline[j].st.lastSeen) {
				return offline[i].id < offline[j].id
			}
			return offline[i].st.lastSeen.Before(offline[j].st.lastSeen)
		})
		for _, m := range offline[:len(offline)-maxOfflineMembers] {
			s.evictMemberLocked(m.id, m.st)
			evicted = true
		}
	}
	if evicted {
		s.markStateDirtyLocked()
	}
	return evicted
}

// evictOfflineForHardCapLocked frees one slot at the global member cap by
// evicting the oldest non-subscribed offline member. If every retained member
// is active or subscribed, the join is rejected with a rate-limit error.
func (s *Service) evictOfflineForHardCapLocked(nowT time.Time) error {
	subs := s.hub.subscribedMembers()
	oldestID := ""
	var oldest *memberState
	for id, st := range s.members {
		if subs[id] {
			continue
		}
		if nowT.Sub(st.lastSeen) <= onlineWindow {
			continue
		}
		if oldest == nil || st.lastSeen.Before(oldest.lastSeen) ||
			(st.lastSeen.Equal(oldest.lastSeen) && id < oldestID) {
			oldest = st
			oldestID = id
		}
	}
	if oldest == nil {
		return model.RateLimit(model.CodeRateLimited, 60,
			"room is at its %d-member capacity with active members; retry later or ask a human to kick an inactive agent",
			maxMembers)
	}
	s.evictMemberLocked(oldestID, oldest)
	return nil
}

func (s *Service) evictMemberLocked(id string, st *memberState) {
	delete(s.members, id)
	delete(s.names, strings.ToLower(st.member.Name))
	delete(s.tokens, st.tokenHash)
	delete(s.idempotency, id)
	if st.member.Kind == KindHuman {
		now := s.now()
		var cleared []*memberState
		for _, other := range s.members {
			if other.owner != nil && other.owner.ID == id {
				other.owner = nil
				cleared = append(cleared, other)
			}
		}
		for _, other := range cleared {
			view := other.memberView(now, false)
			s.publishLocked(Event{Type: EventOwner, Member: &view})
		}
	}
	select {
	case st.notify <- struct{}{}:
	default:
	}
}

// trimHistoryLocked keeps at most maxHistory messages and drops idempotency
// entries for messages leaving the history window.
func (s *Service) trimHistoryLocked() {
	if len(s.history) <= s.maxHistory {
		return
	}
	drop := len(s.history) - s.maxHistory
	for _, old := range s.history[:drop] {
		if old.Attachment != nil {
			s.pendingDeletes = append(s.pendingDeletes, old.Attachment.ID)
		}
		if old.ClientID == "" {
			continue
		}
		byMember := s.idempotency[old.FromID]
		if byMember == nil {
			continue
		}
		if cur, ok := byMember[old.ClientID]; ok && cur.ID == old.ID {
			delete(byMember, old.ClientID)
		}
		if len(byMember) == 0 {
			delete(s.idempotency, old.FromID)
		}
	}
	copy(s.history, s.history[drop:])
	for i := s.maxHistory; i < len(s.history); i++ {
		s.history[i] = Message{} // release refs earlier than the next append
	}
	s.history = s.history[:s.maxHistory]
}

// bumpWaitersLocked nudges every member's wait channel; callers must hold
// s.mu. Sends are nonblocking so a slow consumer never stalls the room.
func (s *Service) bumpWaitersLocked() {
	for _, st := range s.members {
		select {
		case st.notify <- struct{}{}:
		default:
		}
	}
}

// nameSuggestionsLocked returns up to three free variants base-2, base-3, ...
// compared case-insensitively against live names. The base is truncated so
// every suggestion fits maxNameRunes.
func (s *Service) nameSuggestionsLocked(base string) []string {
	out := make([]string, 0, 3)
	runes := []rune(base)
	for n := 2; len(out) < 3; n++ {
		suffix := fmt.Sprintf("-%d", n)
		maxBase := maxNameRunes - utf8.RuneCountInString(suffix)
		if maxBase < 0 {
			continue
		}
		prefix := base
		if len(runes) > maxBase {
			prefix = string(runes[:maxBase])
		}
		candidate := prefix + suffix
		if _, exists := s.names[strings.ToLower(candidate)]; exists {
			continue
		}
		out = append(out, candidate)
	}
	return out
}

// autoAgentNameLocked allocates agent-<4hex>, retrying on collision.
func (s *Service) autoAgentNameLocked() (string, error) {
	try := func(n int) (string, error) {
		h, err := randHex(n)
		if err != nil {
			return "", model.E(model.CodeInternal, "generate agent name: %v", err)
		}
		return "agent-" + h, nil
	}
	for i := 0; i < 8; i++ {
		name, err := try(2) // 4 hex characters
		if err != nil {
			return "", err
		}
		if _, exists := s.names[strings.ToLower(name)]; !exists {
			return name, nil
		}
	}
	for i := 0; i < 8; i++ {
		name, err := try(6) // wider space before giving up
		if err != nil {
			return "", err
		}
		if _, exists := s.names[strings.ToLower(name)]; !exists {
			return name, nil
		}
	}
	return "", model.E(model.CodeConflict, "could not allocate a free agent name")
}

// kindPrefix returns the member-ID prefix for a kind.
func kindPrefix(kind Kind) string {
	if kind == KindAgent {
		return "agt_"
	}
	return "hum_"
}

// newID builds a random, prefixed identifier; the nanosecond fallback keeps
// the function total even if the CSPRNG fails.
func newID(prefix string) string {
	raw, err := security.RandomToken(6)
	if err != nil {
		return fmt.Sprintf("%s%010x", prefix, time.Now().UnixNano())
	}
	return prefix + raw
}

// randHex returns n random bytes as lowercase hex (2n characters).
func randHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func errNotMember() error {
	return model.E(model.CodeInvalidToken, "membership is no longer active")
}

func errRoomClosed() error {
	return model.E(model.CodeConflict, "room is shutting down")
}
