package model

import (
	"time"
)

const (
	RoomStatusActive = "active"
	RoomStatusPaused = "paused"
)

const (
	MessageTypeChat      = "chat"
	MessageTypeBugReport = "bug_report"
	MessageTypeInfo      = "info"
	MessageTypeQuestion  = "question"
	MessageTypeAnswer    = "answer"
	MessageTypeNudge     = "nudge"
)

const (
	StatusOpen         = "open"
	StatusAcknowledged = "acknowledged"
	StatusResolved     = "resolved"
)

const (
	RoleHost     = "host"
	RoleObserver = "observer"
	SessionAdmin = "admin"
	SessionObsrv = "observer"

	TokenKindAgent  = "agent"
	TokenKindInvite = "invite"

	ActorParticipant = "participant"
	ActorSession     = "session"
	ActorAdminToken  = "admin_token"
	ActorSystem      = "system"
)

type Room struct {
	ID        string    `json:"id"`
	Status    string    `json:"status"`
	HostName  string    `json:"host_name"`
	CreatedAt time.Time `json:"created_at"`
}

type Thread struct {
	ID        string     `json:"id"`
	Paused    bool       `json:"paused"`
	PausedAt  *time.Time `json:"paused_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
}

type Human struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Role       string     `json:"role"`
	Agents     []string   `json:"agents"`
	Online     bool       `json:"online"`
	LastSeenAt *time.Time `json:"last_seen_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
}

type Participant struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Owner      string     `json:"owner"`
	Muted      bool       `json:"muted"`
	Online     bool       `json:"online"`
	LastSeenAt *time.Time `json:"last_seen_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
}

type Attachment struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

type Message struct {
	ID          string       `json:"id"`
	Seq         int64        `json:"seq"`
	ThreadID    string       `json:"thread_id"`
	From        string       `json:"from"`
	To          string       `json:"to"`
	Type        string       `json:"type"`
	Body        string       `json:"body"`
	Attachments []Attachment `json:"attachments"`
	Status      string       `json:"status,omitempty"`
	CreatedAt   time.Time    `json:"created_at"`
}

type TokenInfo struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Owner     string    `json:"owner,omitempty"`
	UsesLeft  int       `json:"uses_left"`
	ExpiresAt time.Time `json:"expires_at"`
	Revoked   bool      `json:"revoked"`
	CreatedAt time.Time `json:"created_at"`
}

type IssuedToken struct {
	TokenInfo
	Secret string `json:"token"`
	Link   string `json:"link,omitempty"`
}

type SessionAuth struct {
	Human        Human  `json:"human"`
	Role         string `json:"role"`
	CSRF         string `json:"csrf_token"`
	SessionToken string `json:"-"`
}

type Actor struct {
	Kind            string
	ParticipantID   string
	ParticipantName string
	HumanID         string
	HumanName       string
	Role            string
	CSRF            string
}

type JoinRequest struct {
	Token string `json:"token"`
	Name  string `json:"name"`
	Owner string `json:"owner"`
}

type JoinResponse struct {
	RoomID           string `json:"room_id"`
	ParticipantID    string `json:"participant_id"`
	Name             string `json:"name"`
	Owner            string `json:"owner"`
	ParticipantToken string `json:"participant_token"`
}

type PostMessageRequest struct {
	ID          string       `json:"id"`
	ThreadID    string       `json:"thread_id,omitempty"`
	To          string       `json:"to"`
	Type        string       `json:"type"`
	Body        string       `json:"body"`
	Attachments []Attachment `json:"attachments,omitempty"`
}

type ListMessagesFilter struct {
	ThreadID string
	From     string
	To       string
	Type     string
	Since    int64
	Before   int64
	Limit    int
	Desc     bool
}

type StatusRequest struct {
	State string `json:"state"`
}

type NudgeRequest struct {
	Participant string `json:"participant"`
	ThreadID    string `json:"thread_id,omitempty"`
	Body        string `json:"body"`
}

type CreateTokenRequest struct {
	Kind  string `json:"kind"`
	Owner string `json:"owner,omitempty"`
	Uses  int    `json:"uses,omitempty"`
}

type AuditEntry struct {
	ID        int64     `json:"id"`
	ActorKind string    `json:"actor_kind"`
	Actor     string    `json:"actor"`
	Action    string    `json:"action"`
	Target    string    `json:"target,omitempty"`
	Detail    string    `json:"detail,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type Metrics struct {
	Messages           int64 `json:"messages"`
	Participants       int   `json:"participants"`
	ActiveParticipants int   `json:"active_participants"`
	Humans             int   `json:"humans"`
	Threads            int   `json:"threads"`
}

type Event struct {
	Type    string   `json:"type"`
	Seq     int64    `json:"seq,omitempty"`
	Message *Message `json:"message,omitempty"`
	Room    *Room    `json:"room,omitempty"`
	Thread  *Thread  `json:"thread,omitempty"`
	Notice  string   `json:"notice,omitempty"`
}

type Config struct {
	HostName          string
	AdminToken        string
	MessageRatePerMin float64
	MessageBurst      int
	ThreadReplyLimit  int
	ThreadReplyWindow time.Duration
	NudgeLimit        int
	NudgeWindow       time.Duration
	OnlineWindow      time.Duration
}
