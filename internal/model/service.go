package model

import (
	"context"
	"time"
)

// Service is the shared contract implemented by internal/room and consumed by
// internal/httpapi (and, through the HTTP client, by the CLI).
type Service interface {
	Room(ctx context.Context) (Room, error)
	ExchangeToken(ctx context.Context, token, name string) (SessionAuth, error)
	Session(ctx context.Context, sessionToken string) (SessionAuth, error)
	AuthenticateParticipant(ctx context.Context, token string) (Actor, error)
	AuthenticateAdminToken(ctx context.Context, token string) (Actor, error)
	Join(ctx context.Context, req JoinRequest) (JoinResponse, error)
	Leave(ctx context.Context, actor Actor) error

	CreateToken(ctx context.Context, actor Actor, req CreateTokenRequest) (IssuedToken, error)
	RotateToken(ctx context.Context, actor Actor, tokenID string) (IssuedToken, error)
	RevokeToken(ctx context.Context, actor Actor, tokenID string) error
	ListTokens(ctx context.Context, actor Actor) ([]TokenInfo, error)

	Participants(ctx context.Context, actor Actor) ([]Participant, error)
	Humans(ctx context.Context, actor Actor) ([]Human, error)
	Threads(ctx context.Context, actor Actor) ([]Thread, error)
	Mute(ctx context.Context, actor Actor, participantID string, muted bool) error
	Kick(ctx context.Context, actor Actor, participantID string) error
	RevokeHuman(ctx context.Context, actor Actor, humanID string) error
	PauseRoom(ctx context.Context, actor Actor, paused bool) error
	ResumeThread(ctx context.Context, actor Actor, threadID string) error
	Nudge(ctx context.Context, actor Actor, req NudgeRequest) (Message, error)

	PostMessage(ctx context.Context, actor Actor, req PostMessageRequest) (Message, error)
	ListMessages(ctx context.Context, actor Actor, filter ListMessagesFilter) ([]Message, error)
	Wait(ctx context.Context, actor Actor, timeout time.Duration, sinceOverride *int64) ([]Message, error)
	UpdateStatus(ctx context.Context, actor Actor, messageID, state string) (Message, error)

	AuditLog(ctx context.Context, actor Actor) ([]AuditEntry, error)
	Metrics(ctx context.Context, actor Actor) (Metrics, error)
	ExportMarkdown(ctx context.Context) (string, error)
	Subscribe(ctx context.Context, actor Actor) (<-chan Event, error)
}
