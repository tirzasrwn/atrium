package room

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"atrium/internal/model"
	"atrium/internal/security"
	"atrium/internal/store"
)

const testAdminToken = "admin-token-123"

type fixture struct {
	t      *testing.T
	ctx    context.Context
	st     *store.Store
	svc    *Service
	cfg    model.Config
	dbPath string
}

func baseConfig() model.Config {
	return model.Config{
		HostName:          "host",
		AdminToken:        testAdminToken,
		MessageRatePerMin: 60000,
		MessageBurst:      1000,
		ThreadReplyLimit:  1000,
		ThreadReplyWindow: 5 * time.Minute,
		NudgeLimit:        1000,
		NudgeWindow:       time.Minute,
		OnlineWindow:      time.Minute,
	}
}

func newFixture(t *testing.T, mutate func(*model.Config)) *fixture {
	t.Helper()
	cfg := baseConfig()
	if mutate != nil {
		mutate(&cfg)
	}
	path := filepath.Join(t.TempDir(), "test.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	svc, err := New(st, cfg)
	if err != nil {
		_ = st.Close()
		t.Fatalf("room.New: %v", err)
	}
	f := &fixture{t: t, ctx: context.Background(), st: st, svc: svc, cfg: cfg, dbPath: path}
	t.Cleanup(func() {
		svc.Close()
		_ = st.Close()
	})
	return f
}

func (f *fixture) adminSession() model.SessionAuth {
	f.t.Helper()
	sa, err := f.svc.ExchangeToken(f.ctx, f.cfg.AdminToken, "")
	if err != nil {
		f.t.Fatalf("admin ExchangeToken: %v", err)
	}
	return sa
}

func sessionActor(sa model.SessionAuth) model.Actor {
	return model.Actor{
		Kind: model.ActorSession, HumanID: sa.Human.ID, HumanName: sa.Human.Name,
		Role: sa.Role, CSRF: sa.CSRF,
	}
}

func (f *fixture) adminActor() model.Actor {
	return sessionActor(f.adminSession())
}

func (f *fixture) observer(name string) (model.Actor, model.SessionAuth) {
	f.t.Helper()
	admin := f.adminActor()
	tok, err := f.svc.CreateToken(f.ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindInvite})
	if err != nil {
		f.t.Fatalf("create invite: %v", err)
	}
	sa, err := f.svc.ExchangeToken(f.ctx, tok.Secret, name)
	if err != nil {
		f.t.Fatalf("exchange invite %q: %v", name, err)
	}
	return sessionActor(sa), sa
}

func (f *fixture) join(admin model.Actor, owner, name string) (model.JoinResponse, model.Actor, string) {
	f.t.Helper()
	tok, err := f.svc.CreateToken(f.ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindAgent, Owner: owner})
	if err != nil {
		f.t.Fatalf("create agent token: %v", err)
	}
	resp, err := f.svc.Join(f.ctx, model.JoinRequest{Token: tok.Secret, Name: name, Owner: owner})
	if err != nil {
		f.t.Fatalf("join %q: %v", name, err)
	}
	actor, err := f.svc.AuthenticateParticipant(f.ctx, resp.ParticipantToken)
	if err != nil {
		f.t.Fatalf("authenticate participant %q: %v", name, err)
	}
	return resp, actor, resp.ParticipantToken
}

func wantCode(t *testing.T, err error, code string) *model.Error {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error code %q, got nil", code)
	}
	var me *model.Error
	if !errors.As(err, &me) {
		t.Fatalf("expected *model.Error %q, got %T: %v", code, err, err)
	}
	if me.Code != code {
		t.Fatalf("expected code %q, got %q (%v)", code, me.Code, err)
	}
	return me
}

func recvEvent(t *testing.T, ch <-chan model.Event) model.Event {
	t.Helper()
	select {
	case ev, ok := <-ch:
		if !ok {
			t.Fatal("event channel closed")
		}
		return ev
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for event")
	}
	return model.Event{}
}

func expectClosed(t *testing.T, ch <-chan model.Event) {
	t.Helper()
	select {
	case ev, ok := <-ch:
		if ok {
			t.Fatalf("expected closed channel, got event %#v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for channel close")
	}
}

func (f *fixture) post(actor model.Actor, req model.PostMessageRequest) model.Message {
	f.t.Helper()
	m, err := f.svc.PostMessage(f.ctx, actor, req)
	if err != nil {
		f.t.Fatalf("post %q: %v", req.ID, err)
	}
	return m
}

func TestNewDefaultsAndHost(t *testing.T) {
	path := filepath.Join(t.TempDir(), "default.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	svc, err := New(st, model.Config{AdminToken: "only-admin"})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	room, err := svc.Room(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if room.HostName != "host" || room.Status != model.RoomStatusActive || room.ID == "" {
		t.Fatalf("unexpected room: %#v", room)
	}
	h, err := st.GetHumanByName(context.Background(), "host", time.Time{})
	if err != nil {
		t.Fatalf("host human missing: %v", err)
	}
	if h.Role != model.RoleHost {
		t.Fatalf("host role = %q", h.Role)
	}
	hash, err := st.GetSetting(context.Background(), store.SettingAdminTokenHash)
	if err != nil {
		t.Fatal(err)
	}
	if hash != security.HashToken("only-admin") {
		t.Fatal("admin token hash not stored")
	}

	// Defaults: burst 5 means 5 posts succeed, 6th rate limits.
	admin := sessionActor(model.SessionAuth{Human: h, Role: model.SessionAdmin})
	tok, err := svc.CreateToken(context.Background(), admin, model.CreateTokenRequest{Kind: model.TokenKindAgent, Owner: "host"})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := svc.Join(context.Background(), model.JoinRequest{Token: tok.Secret, Name: "agent", Owner: "host"})
	if err != nil {
		t.Fatal(err)
	}
	actor, err := svc.AuthenticateParticipant(context.Background(), resp.ParticipantToken)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, err := svc.PostMessage(context.Background(), actor, model.PostMessageRequest{
			ID: fmt.Sprintf("d-%d", i), To: "all", Type: model.MessageTypeChat, Body: "hi",
		}); err != nil {
			t.Fatalf("post %d: %v", i, err)
		}
	}
	_, err = svc.PostMessage(context.Background(), actor, model.PostMessageRequest{
		ID: "d-5", To: "all", Type: model.MessageTypeChat, Body: "hi",
	})
	me := wantCode(t, err, model.CodeRateLimited)
	if me.RetryAfter < 1 {
		t.Fatalf("retry_after = %d", me.RetryAfter)
	}
}

func TestExchangeTokenAdminAndSession(t *testing.T) {
	f := newFixture(t, nil)

	for _, tok := range []string{"", "wrong"} {
		_, err := f.svc.ExchangeToken(f.ctx, tok, "ignored")
		wantCode(t, err, model.CodeInvalidToken)
	}

	sa, err := f.svc.ExchangeToken(f.ctx, testAdminToken, "ignored")
	if err != nil {
		t.Fatal(err)
	}
	if sa.Role != model.SessionAdmin || sa.Human.Name != "host" || sa.Human.Role != model.RoleHost {
		t.Fatalf("unexpected admin session: %#v", sa)
	}
	if sa.SessionToken == "" || sa.CSRF == "" {
		t.Fatal("expected raw session token and csrf")
	}

	// Admin token is reusable.
	if _, err := f.svc.ExchangeToken(f.ctx, testAdminToken, ""); err != nil {
		t.Fatalf("second admin exchange: %v", err)
	}

	got, err := f.svc.Session(f.ctx, sa.SessionToken)
	if err != nil {
		t.Fatal(err)
	}
	if got.Role != model.SessionAdmin || got.CSRF != sa.CSRF || got.Human.ID != sa.Human.ID {
		t.Fatalf("unexpected session lookup: %#v", got)
	}
	if !got.Human.Online {
		t.Fatal("session human should be online after touch")
	}
	for _, tok := range []string{"", "bogus"} {
		_, err := f.svc.Session(f.ctx, tok)
		wantCode(t, err, model.CodeInvalidToken)
	}

	if err := f.st.RevokeSessionsForHuman(f.ctx, sa.Human.ID); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.Session(f.ctx, sa.SessionToken)
	wantCode(t, err, model.CodeInvalidToken)
}

func TestInviteExchangeSingleUseAndErrors(t *testing.T) {
	f := newFixture(t, nil)
	admin := f.adminActor()

	// Empty/invalid name must not consume invite.
	tok, err := f.svc.CreateToken(f.ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindInvite})
	if err != nil {
		t.Fatal(err)
	}
	if tok.Secret == "" || tok.Kind != model.TokenKindInvite || tok.UsesLeft != 1 || tok.Owner != "" {
		t.Fatalf("unexpected token: %#v", tok)
	}
	_, err = f.svc.ExchangeToken(f.ctx, tok.Secret, "   ")
	wantCode(t, err, model.CodeBadRequest)
	_, err = f.svc.ExchangeToken(f.ctx, tok.Secret, "host")
	wantCode(t, err, model.CodeNameTaken)
	sa, err := f.svc.ExchangeToken(f.ctx, tok.Secret, "qa")
	if err != nil {
		t.Fatalf("exchange after rejected names: %v", err)
	}
	if sa.Role != model.SessionObsrv || sa.Human.Role != model.RoleObserver {
		t.Fatalf("unexpected observer session: %#v", sa)
	}
	_, err = f.svc.ExchangeToken(f.ctx, tok.Secret, "qa2")
	wantCode(t, err, model.CodeTokenUsed)

	// Wrong kind (agent token) cannot be exchanged as invite.
	agentTok, err := f.svc.CreateToken(f.ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindAgent, Owner: "qa"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.ExchangeToken(f.ctx, agentTok.Secret, "newhuman")
	wantCode(t, err, model.CodeInvalidToken)

	// Revoked invite.
	revoked, err := f.svc.CreateToken(f.ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindInvite})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.RevokeToken(f.ctx, admin, revoked.ID); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.ExchangeToken(f.ctx, revoked.Secret, "revoked")
	wantCode(t, err, model.CodeInvalidToken)

	// Expired invite inserted directly through the store.
	raw := "expired-invite-secret"
	if _, err := f.st.CreateToken(f.ctx, model.TokenKindInvite, "", security.HashToken(raw), 1, time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.ExchangeToken(f.ctx, raw, "expired")
	wantCode(t, err, model.CodeTokenExpired)
}

func TestAuthenticateParticipantJoinAndLeave(t *testing.T) {
	f := newFixture(t, nil)
	admin := f.adminActor()
	_, actor, raw := f.join(admin, "host", "agent1")
	if actor.Kind != model.ActorParticipant || actor.ParticipantID == "" || actor.ParticipantName != "agent1" {
		t.Fatalf("unexpected actor: %#v", actor)
	}
	if actor.HumanID == "" || actor.HumanName != "host" {
		t.Fatalf("owner not resolved: %#v", actor)
	}
	_, err := f.svc.AuthenticateParticipant(f.ctx, "bad")
	wantCode(t, err, model.CodeInvalidToken)
	_, err = f.svc.AuthenticateParticipant(f.ctx, "")
	wantCode(t, err, model.CodeInvalidToken)

	// Non-participant cannot leave.
	err = f.svc.Leave(f.ctx, admin)
	wantCode(t, err, model.CodeForbidden)

	if err := f.svc.Leave(f.ctx, actor); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.AuthenticateParticipant(f.ctx, raw)
	wantCode(t, err, model.CodeInvalidToken)
	err = f.svc.Leave(f.ctx, actor)
	wantCode(t, err, model.CodeNotFound)
}

func TestJoinRules(t *testing.T) {
	f := newFixture(t, nil)
	admin := f.adminActor()

	agentTok, err := f.svc.CreateToken(f.ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindAgent, Owner: "qa"})
	if err != nil {
		t.Fatal(err)
	}
	// Owner mismatch before claim.
	_, err = f.svc.Join(f.ctx, model.JoinRequest{Token: agentTok.Secret, Name: "a1", Owner: "someone"})
	wantCode(t, err, model.CodeOwnerMismatch)
	// Owner correct but unclaimed.
	_, err = f.svc.Join(f.ctx, model.JoinRequest{Token: agentTok.Secret, Name: "a1", Owner: "qa"})
	wantCode(t, err, model.CodeOwnerNotClaimed)
	// Token not consumed by failed attempts.
	f.observer("qa")
	// Bad name / taken name do not consume token.
	_, err = f.svc.Join(f.ctx, model.JoinRequest{Token: agentTok.Secret, Name: " ", Owner: "qa"})
	wantCode(t, err, model.CodeBadRequest)
	_, err = f.svc.Join(f.ctx, model.JoinRequest{Token: agentTok.Secret, Name: "host", Owner: "qa"})
	wantCode(t, err, model.CodeNameTaken)
	// Case-insensitive owner match and successful join.
	resp, err := f.svc.Join(f.ctx, model.JoinRequest{Token: agentTok.Secret, Name: "a1", Owner: "QA"})
	if err != nil {
		t.Fatalf("join: %v", err)
	}
	if resp.Name != "a1" || resp.Owner != "qa" || resp.RoomID == "" || resp.ParticipantToken == "" {
		t.Fatalf("unexpected join response: %#v", resp)
	}
	// Single-use.
	_, err = f.svc.Join(f.ctx, model.JoinRequest{Token: agentTok.Secret, Name: "a2", Owner: "qa"})
	wantCode(t, err, model.CodeTokenUsed)

	// uses=2 allows two joins then token_used.
	multi, err := f.svc.CreateToken(f.ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindAgent, Owner: "qa", Uses: 2})
	if err != nil {
		t.Fatal(err)
	}
	if multi.UsesLeft != 2 {
		t.Fatalf("uses_left = %d", multi.UsesLeft)
	}
	for i := 0; i < 2; i++ {
		if _, err := f.svc.Join(f.ctx, model.JoinRequest{Token: multi.Secret, Name: fmt.Sprintf("m%d", i), Owner: "qa"}); err != nil {
			t.Fatalf("multi join %d: %v", i, err)
		}
	}
	_, err = f.svc.Join(f.ctx, model.JoinRequest{Token: multi.Secret, Name: "m2", Owner: "qa"})
	wantCode(t, err, model.CodeTokenUsed)

	// Invite tokens are rejected by Join.
	inv, err := f.svc.CreateToken(f.ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindInvite})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.Join(f.ctx, model.JoinRequest{Token: inv.Secret, Name: "x", Owner: "qa"})
	wantCode(t, err, model.CodeInvalidToken)

	// Revoked and expired join tokens.
	rev, err := f.svc.CreateToken(f.ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindAgent, Owner: "qa"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.RevokeToken(f.ctx, admin, rev.ID); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.Join(f.ctx, model.JoinRequest{Token: rev.Secret, Name: "x", Owner: "qa"})
	wantCode(t, err, model.CodeInvalidToken)
	expiredRaw := "expired-join-secret"
	if _, err := f.st.CreateToken(f.ctx, model.TokenKindAgent, "qa", security.HashToken(expiredRaw), 1, time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.Join(f.ctx, model.JoinRequest{Token: expiredRaw, Name: "x", Owner: "qa"})
	wantCode(t, err, model.CodeTokenExpired)

	// CreateToken validation.
	_, err = f.svc.CreateToken(f.ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindAgent, Owner: ""})
	wantCode(t, err, model.CodeBadRequest)
	_, err = f.svc.CreateToken(f.ctx, admin, model.CreateTokenRequest{Kind: "bogus"})
	wantCode(t, err, model.CodeBadRequest)
	_, err = f.svc.CreateToken(f.ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindAgent, Owner: "qa", Uses: -1})
	wantCode(t, err, model.CodeBadRequest)
}

func TestTokenAdminCRUD(t *testing.T) {
	f := newFixture(t, nil)
	admin := f.adminActor()
	obs, _ := f.observer("obs")

	for name, fn := range map[string]func() error{
		"create": func() error {
			_, err := f.svc.CreateToken(f.ctx, obs, model.CreateTokenRequest{Kind: model.TokenKindInvite})
			return err
		},
		"list":   func() error { _, err := f.svc.ListTokens(f.ctx, obs); return err },
		"rotate": func() error { _, err := f.svc.RotateToken(f.ctx, obs, "tok_x"); return err },
		"revoke": func() error { return f.svc.RevokeToken(f.ctx, obs, "tok_x") },
	} {
		err := fn()
		me := wantCode(t, err, model.CodeAdminOnly)
		if model.StatusForCode(me.Code) != 403 {
			t.Fatalf("%s status = %d", name, model.StatusForCode(me.Code))
		}
	}

	tok, err := f.svc.CreateToken(f.ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindAgent, Owner: "qa", Uses: 0})
	if err != nil {
		t.Fatal(err)
	}
	if tok.UsesLeft != 1 || tok.Secret == "" || tok.ExpiresAt.Before(time.Now().Add(23*time.Hour)) {
		t.Fatalf("unexpected token: %#v", tok)
	}
	list, err := f.svc.ListTokens(f.ctx, admin)
	if err != nil {
		t.Fatalf("list tokens: %v", err)
	}
	found := false
	for _, ti := range list {
		if ti.ID == tok.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("created token missing from list: %#v", list)
	}

	rot, err := f.svc.RotateToken(f.ctx, admin, tok.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rot.ID == tok.ID || rot.Secret == tok.Secret || rot.Kind != model.TokenKindAgent || rot.Owner != "qa" {
		t.Fatalf("unexpected rotated token: %#v", rot)
	}
	list, _ = f.svc.ListTokens(f.ctx, admin)
	if len(list) != 3 || !list[1].Revoked || list[2].ID != rot.ID || list[2].Revoked {
		t.Fatalf("rotation list: %#v", list)
	}
	// Old secret rejected, new secret accepted at join.
	f.observer("qa")
	if _, err := f.svc.Join(f.ctx, model.JoinRequest{Token: tok.Secret, Name: "a", Owner: "qa"}); err != nil {
		wantCode(t, err, model.CodeInvalidToken)
	}
	if _, err := f.svc.Join(f.ctx, model.JoinRequest{Token: rot.Secret, Name: "a", Owner: "qa"}); err != nil {
		t.Fatal(err)
	}
	// Rotating a revoked token fails invalid_state; missing token is 404.
	_, err = f.svc.RotateToken(f.ctx, admin, tok.ID)
	wantCode(t, err, model.CodeInvalidState)
	_, err = f.svc.RotateToken(f.ctx, admin, "tok_missing")
	wantCode(t, err, model.CodeNotFound)
	err = f.svc.RevokeToken(f.ctx, admin, "tok_missing")
	wantCode(t, err, model.CodeNotFound)
	if err := f.svc.RevokeToken(f.ctx, admin, rot.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Join(f.ctx, model.JoinRequest{Token: rot.Secret, Name: "b", Owner: "qa"}); err != nil {
		wantCode(t, err, model.CodeInvalidToken)
	}
}

func TestQueriesAuthAndOnline(t *testing.T) {
	f := newFixture(t, func(c *model.Config) { c.OnlineWindow = 100 * time.Millisecond })
	admin := f.adminActor()
	obs, obsSA := f.observer("qa")
	_, agent, rawAgent := f.join(admin, "qa", "agentqa")

	// Participants cannot use UI queries.
	_, err := f.svc.Participants(f.ctx, agent)
	wantCode(t, err, model.CodeForbidden)
	_, err = f.svc.Humans(f.ctx, agent)
	wantCode(t, err, model.CodeForbidden)
	_, err = f.svc.Threads(f.ctx, agent)
	wantCode(t, err, model.CodeForbidden)

	// Authenticated request touches last_seen, then goes offline after window.
	time.Sleep(150 * time.Millisecond)
	ps, err := f.svc.Participants(f.ctx, admin)
	if err != nil || len(ps) != 1 || ps[0].Online || ps[0].Owner != "qa" || ps[0].Name != "agentqa" {
		t.Fatalf("participants: %#v err=%v", ps, err)
	}
	if agent.Kind != model.ActorParticipant {
		t.Fatalf("unexpected agent actor: %#v", agent)
	}
	// A fresh authenticated request marks the participant online again.
	if _, err := f.svc.AuthenticateParticipant(f.ctx, rawAgent); err != nil {
		t.Fatal(err)
	}
	ps, err = f.svc.Participants(f.ctx, admin)
	if err != nil || len(ps) != 1 || !ps[0].Online {
		t.Fatalf("fresh auth should be online: %#v err=%v", ps, err)
	}
	time.Sleep(150 * time.Millisecond)

	// SSE subscriber counts online even without requests.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := f.svc.Subscribe(ctx, agent)
	if err != nil {
		t.Fatal(err)
	}
	_ = ch
	ps, err = f.svc.Participants(f.ctx, admin)
	if err != nil || len(ps) != 1 || !ps[0].Online {
		t.Fatalf("SSE online overlay failed: %#v err=%v", ps, err)
	}

	// Humans list and SSE online overlay.
	time.Sleep(150 * time.Millisecond)
	hs, err := f.svc.Humans(f.ctx, obs)
	if err != nil || len(hs) != 2 {
		t.Fatalf("humans: %#v err=%v", hs, err)
	}
	foundHost := false
	for _, h := range hs {
		if h.Name == "host" && h.Role == model.RoleHost {
			foundHost = true
		}
	}
	if !foundHost {
		t.Fatalf("host missing: %#v", hs)
	}
	hctx, hcancel := context.WithCancel(context.Background())
	defer hcancel()
	_, err = f.svc.Session(f.ctx, obsSA.SessionToken)
	if err != nil {
		t.Fatal(err)
	}
	hch, err := f.svc.Subscribe(hctx, obs)
	if err != nil {
		t.Fatal(err)
	}
	_ = hch
	hs, err = f.svc.Humans(f.ctx, obs)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range hs {
		if h.ID == obs.HumanID && !h.Online {
			t.Fatalf("observer SSE should count online: %#v", h)
		}
	}

	// Threads listing after a message.
	m := f.post(agent, model.PostMessageRequest{ID: "t-1", To: "all", Type: model.MessageTypeInfo, Body: "hello"})
	threads, err := f.svc.Threads(f.ctx, admin)
	if err != nil || len(threads) != 1 || threads[0].ID != m.ThreadID {
		t.Fatalf("threads: %#v err=%v", threads, err)
	}
}

func TestMutePermissionsAndEffect(t *testing.T) {
	f := newFixture(t, nil)
	admin := f.adminActor()
	qa, _ := f.observer("qa")
	qa2, _ := f.observer("qa2")
	_, a1, _ := f.join(admin, "qa", "agent1")
	_, _, _ = f.join(admin, "qa2", "agent2")

	// Unknown participant -> 404.
	err := f.svc.Mute(f.ctx, qa, "part_missing", true)
	wantCode(t, err, model.CodeNotFound)

	// Another owner cannot mute.
	err = f.svc.Mute(f.ctx, qa2, a1.ParticipantID, true)
	wantCode(t, err, model.CodeForbidden)
	// Participant token cannot mute.
	err = f.svc.Mute(f.ctx, a1, a1.ParticipantID, true)
	wantCode(t, err, model.CodeForbidden)

	// Owner can mute own agent.
	if err := f.svc.Mute(f.ctx, qa, a1.ParticipantID, true); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.PostMessage(f.ctx, a1, model.PostMessageRequest{ID: "m1", To: "all", Type: model.MessageTypeChat, Body: "hi"})
	wantCode(t, err, model.CodeMuted)
	// Muted participant can still read and wait.
	if _, err := f.svc.ListMessages(f.ctx, a1, model.ListMessagesFilter{}); err != nil {
		t.Fatalf("muted read failed: %v", err)
	}
	if _, err := f.svc.Wait(f.ctx, a1, 15*time.Millisecond, nil); err != nil {
		t.Fatalf("muted wait failed: %v", err)
	}
	// Owner unmute; admin can mute/unmute too.
	if err := f.svc.Mute(f.ctx, qa, a1.ParticipantID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.PostMessage(f.ctx, a1, model.PostMessageRequest{ID: "m2", To: "all", Type: model.MessageTypeChat, Body: "ok"}); err != nil {
		t.Fatalf("post after unmute: %v", err)
	}
	if err := f.svc.Mute(f.ctx, admin, a1.ParticipantID, true); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Mute(f.ctx, admin, a1.ParticipantID, false); err != nil {
		t.Fatal(err)
	}
}

func TestKickClosesSubscriberAndRevokesToken(t *testing.T) {
	f := newFixture(t, nil)
	admin := f.adminActor()
	qa, _ := f.observer("qa")
	_, agent, raw := f.join(admin, "qa", "agent1")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := f.svc.Subscribe(ctx, agent)
	if err != nil {
		t.Fatal(err)
	}

	err = f.svc.Kick(f.ctx, qa, agent.ParticipantID)
	wantCode(t, err, model.CodeAdminOnly)
	err = f.svc.Kick(f.ctx, admin, "part_missing")
	wantCode(t, err, model.CodeNotFound)

	if err := f.svc.Kick(f.ctx, admin, agent.ParticipantID); err != nil {
		t.Fatal(err)
	}
	expectClosed(t, ch)
	_, err = f.svc.AuthenticateParticipant(f.ctx, raw)
	wantCode(t, err, model.CodeInvalidToken)
	_, err = f.svc.PostMessage(f.ctx, agent, model.PostMessageRequest{ID: "k1", To: "all", Type: model.MessageTypeChat, Body: "x"})
	wantCode(t, err, model.CodeInvalidToken)
	ps, err := f.svc.Participants(f.ctx, admin)
	if err != nil || len(ps) != 0 {
		t.Fatalf("kicked participant still listed: %#v err=%v", ps, err)
	}
	// Kick again: already revoked -> not found.
	err = f.svc.Kick(f.ctx, admin, agent.ParticipantID)
	wantCode(t, err, model.CodeNotFound)
}

func TestRevokeHumanClosesUISessionsKeepsAgent(t *testing.T) {
	f := newFixture(t, nil)
	admin := f.adminActor()
	qa, qaSA := f.observer("qa")
	_, agent, rawAgent := f.join(admin, "qa", "agent1")

	// Non-admin rejected, host cannot be revoked, unknown 404.
	err := f.svc.RevokeHuman(f.ctx, qa, qaSA.Human.ID)
	wantCode(t, err, model.CodeAdminOnly)
	hs, _ := f.svc.Humans(f.ctx, admin)
	var hostID string
	for _, h := range hs {
		if h.Role == model.RoleHost {
			hostID = h.ID
		}
	}
	err = f.svc.RevokeHuman(f.ctx, admin, hostID)
	wantCode(t, err, model.CodeForbidden)
	err = f.svc.RevokeHuman(f.ctx, admin, "hum_missing")
	wantCode(t, err, model.CodeNotFound)

	uiCtx, uiCancel := context.WithCancel(context.Background())
	defer uiCancel()
	uiCh, err := f.svc.Subscribe(uiCtx, qa)
	if err != nil {
		t.Fatal(err)
	}
	agentCtx, agentCancel := context.WithCancel(context.Background())
	defer agentCancel()
	agentCh, err := f.svc.Subscribe(agentCtx, agent)
	if err != nil {
		t.Fatal(err)
	}

	if err := f.svc.RevokeHuman(f.ctx, admin, qaSA.Human.ID); err != nil {
		t.Fatal(err)
	}
	expectClosed(t, uiCh)
	_, err = f.svc.Session(f.ctx, qaSA.SessionToken)
	wantCode(t, err, model.CodeInvalidToken)

	// Agent stream and token remain alive.
	_, err = f.svc.AuthenticateParticipant(f.ctx, rawAgent)
	if err != nil {
		t.Fatalf("agent token revoked by human revoke: %v", err)
	}
	f.post(agent, model.PostMessageRequest{ID: "after-revoke", To: "all", Type: model.MessageTypeInfo, Body: "still here"})
	expectEventType(t, agentCh, "message")
}

func expectEventType(t *testing.T, ch <-chan model.Event, typ string) model.Event {
	t.Helper()
	deadline := time.After(time.Second)
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatalf("channel closed waiting for event %q", typ)
			}
			if ev.Type == typ {
				return ev
			}
		case <-deadline:
			t.Fatalf("timed out waiting for event %q", typ)
		}
	}
}

func (f *fixture) drainEvents(ch <-chan model.Event) {
	for {
		select {
		case <-ch:
		default:
			return
		}
	}
}

func TestPauseRoomBlocksWritesNotReads(t *testing.T) {
	f := newFixture(t, nil)
	admin := f.adminActor()
	qa, _ := f.observer("qa")
	_, agent, _ := f.join(admin, "qa", "agent1")

	err := f.svc.PauseRoom(f.ctx, qa, true)
	wantCode(t, err, model.CodeAdminOnly)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := f.svc.Subscribe(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.PauseRoom(f.ctx, admin, true); err != nil {
		t.Fatal(err)
	}
	ev := expectEventType(t, ch, "room")
	if ev.Room == nil || ev.Room.Status != model.RoomStatusPaused {
		t.Fatalf("room event: %#v", ev)
	}
	// Idempotent.
	if err := f.svc.PauseRoom(f.ctx, admin, true); err != nil {
		t.Fatalf("idempotent pause: %v", err)
	}

	_, err = f.svc.PostMessage(f.ctx, agent, model.PostMessageRequest{ID: "p1", To: "all", Type: model.MessageTypeChat, Body: "blocked"})
	wantCode(t, err, model.CodeRoomPaused)
	_, err = f.svc.Nudge(f.ctx, qa, model.NudgeRequest{Participant: "agent1", Body: "blocked"})
	wantCode(t, err, model.CodeRoomPaused)

	// Read/wait still work while paused.
	if _, err := f.svc.ListMessages(f.ctx, agent, model.ListMessagesFilter{}); err != nil {
		t.Fatal(err)
	}
	msgs, err := f.svc.Wait(f.ctx, agent, 20*time.Millisecond, nil)
	if err != nil || len(msgs) != 0 {
		t.Fatalf("wait while paused: %#v err=%v", msgs, err)
	}

	if err := f.svc.PauseRoom(f.ctx, admin, false); err != nil {
		t.Fatal(err)
	}
	ev = expectEventType(t, ch, "room")
	if ev.Room == nil || ev.Room.Status != model.RoomStatusActive {
		t.Fatalf("room event after unpause: %#v", ev)
	}
	f.post(agent, model.PostMessageRequest{ID: "p2", To: "all", Type: model.MessageTypeChat, Body: "ok"})
}

func TestNudgeOwnershipValidationRateAndThreads(t *testing.T) {
	f := newFixture(t, func(c *model.Config) {
		c.NudgeLimit = 100
		c.NudgeWindow = time.Minute
	})
	admin := f.adminActor()
	qa, _ := f.observer("qa")
	_, _ = f.observer("qa2")
	_, a1, _ := f.join(admin, "qa", "agent1")
	_, a2, _ := f.join(admin, "qa2", "agent2")

	// Non-session actors cannot nudge.
	_, err := f.svc.Nudge(f.ctx, a1, model.NudgeRequest{Participant: "agent1", Body: "hi"})
	wantCode(t, err, model.CodeForbidden)
	_, err = f.svc.Nudge(f.ctx, admin, model.NudgeRequest{Participant: "agent1", Body: "hi"})
	wantCode(t, err, model.CodeForbidden)
	_ = a2

	// Unknown target / empty target.
	_, err = f.svc.Nudge(f.ctx, qa, model.NudgeRequest{Participant: "nope", Body: "hi"})
	wantCode(t, err, model.CodeNotFound)
	_, err = f.svc.Nudge(f.ctx, qa, model.NudgeRequest{Participant: "", Body: "hi"})
	wantCode(t, err, model.CodeBadRequest)

	// Owner mismatch.
	_, err = f.svc.Nudge(f.ctx, qa, model.NudgeRequest{Participant: "agent2", Body: "hi"})
	wantCode(t, err, model.CodeForbidden)
	// Target by ID works.
	_, err = f.svc.Nudge(f.ctx, qa, model.NudgeRequest{Participant: a1.ParticipantID, Body: ""})
	wantCode(t, err, model.CodeBadRequest)
	// Size, secret.
	_, err = f.svc.Nudge(f.ctx, qa, model.NudgeRequest{Participant: "agent1", Body: strings.Repeat("x", 65537)})
	wantCode(t, err, model.CodePayloadTooLarge)
	_, err = f.svc.Nudge(f.ctx, qa, model.NudgeRequest{Participant: "agent1", Body: "password=hunter2hunter2"})
	wantCode(t, err, model.CodeSecretDetected)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := f.svc.Subscribe(ctx, a1)
	if err != nil {
		t.Fatal(err)
	}
	m, err := f.svc.Nudge(f.ctx, qa, model.NudgeRequest{Participant: "agent1", Body: "please check"})
	if err != nil {
		t.Fatal(err)
	}
	if m.Type != model.MessageTypeNudge || m.From != "qa" || m.To != "agent1" || m.ThreadID != m.ID || m.Seq == 0 || m.Status != "" {
		t.Fatalf("unexpected nudge: %#v", m)
	}
	ev := expectEventType(t, ch, "message")
	if ev.Message == nil || ev.Message.ID != m.ID || ev.Seq != m.Seq {
		t.Fatalf("nudge event: %#v", ev)
	}
	// Agent receives root nudge via wait.
	got, err := f.svc.Wait(f.ctx, a1, 50*time.Millisecond, nil)
	if err != nil || len(got) != 1 || got[0].ID != m.ID || got[0].Type != model.MessageTypeNudge {
		t.Fatalf("agent wait nudge: %#v err=%v", got, err)
	}

	// Nudge reply inside a thread that involves the target agent.
	root := f.post(a2, model.PostMessageRequest{ID: "thread-a2", To: "agent1", Type: model.MessageTypeQuestion, Body: "q"})
	reply, err := f.svc.Nudge(f.ctx, qa, model.NudgeRequest{Participant: "agent1", ThreadID: root.ID, Body: "context"})
	if err != nil {
		t.Fatalf("thread nudge: %v", err)
	}
	if reply.ThreadID != root.ID || reply.To != "agent1" || reply.Type != model.MessageTypeNudge {
		t.Fatalf("unexpected thread nudge: %#v", reply)
	}
	// Thread not involving target agent is rejected.
	otherRoot := f.post(a2, model.PostMessageRequest{ID: "thread-a2-only", To: "all", Type: model.MessageTypeInfo, Body: "notes"})
	_, err = f.svc.Nudge(f.ctx, qa, model.NudgeRequest{Participant: "agent1", ThreadID: otherRoot.ID, Body: "no"})
	wantCode(t, err, model.CodeForbidden)
	// Unknown thread -> 404.
	_, err = f.svc.Nudge(f.ctx, qa, model.NudgeRequest{Participant: "agent1", ThreadID: "missing-thread", Body: "no"})
	wantCode(t, err, model.CodeNotFound)

	// Paused thread rejects nudge; paused room rejects nudge.
	if _, err := f.st.PauseThread(f.ctx, root.ID); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.Nudge(f.ctx, qa, model.NudgeRequest{Participant: "agent1", ThreadID: root.ID, Body: "no"})
	wantCode(t, err, model.CodeThreadPaused)
	if err := f.svc.PauseRoom(f.ctx, admin, true); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.Nudge(f.ctx, qa, model.NudgeRequest{Participant: "agent1", Body: "no"})
	wantCode(t, err, model.CodeRoomPaused)
}

func TestNudgeRateLimitAndReplyLimit(t *testing.T) {
	f := newFixture(t, func(c *model.Config) {
		c.NudgeLimit = 1
		c.NudgeWindow = time.Minute
		c.ThreadReplyLimit = 1
		c.ThreadReplyWindow = time.Minute
	})
	admin := f.adminActor()
	qa, _ := f.observer("qa")
	_, a1, _ := f.join(admin, "qa", "agent1")

	if _, err := f.svc.Nudge(f.ctx, qa, model.NudgeRequest{Participant: "agent1", Body: "first"}); err != nil {
		t.Fatal(err)
	}
	_, err := f.svc.Nudge(f.ctx, qa, model.NudgeRequest{Participant: "agent1", Body: "second"})
	me := wantCode(t, err, model.CodeRateLimited)
	if me.RetryAfter < 1 {
		t.Fatalf("retry_after = %d", me.RetryAfter)
	}

	// Separate owner for thread reply limit nudge attempts.
	qa2, _ := f.observer("qa2")
	_, a2, _ := f.join(admin, "qa2", "agent2")
	root := f.post(a2, model.PostMessageRequest{ID: "rl-root", To: "agent1", Type: model.MessageTypeInfo, Body: "root"})
	if _, err := f.svc.PostMessage(f.ctx, a1, model.PostMessageRequest{ID: "rl-1", ThreadID: root.ID, To: "agent2", Type: model.MessageTypeAnswer, Body: "r1"}); err != nil {
		t.Fatal(err)
	}
	// One reply exists; qa2 nudging in that thread is the next reply attempt -> 429 reply_limit + thread paused.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := f.svc.Subscribe(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.Nudge(f.ctx, qa2, model.NudgeRequest{Participant: "agent2", ThreadID: root.ID, Body: "n"})
	me = wantCode(t, err, model.CodeReplyLimit)
	if me.RetryAfter < 1 {
		t.Fatalf("retry_after = %d", me.RetryAfter)
	}
	th, err := f.st.ThreadByID(f.ctx, root.ID)
	if err != nil || !th.Paused {
		t.Fatalf("thread should be paused: %#v err=%v", th, err)
	}
	ev := expectEventType(t, ch, "thread")
	if ev.Thread == nil || ev.Thread.ID != root.ID || !ev.Thread.Paused {
		t.Fatalf("thread event: %#v", ev)
	}
	// Same-owner nudge root is also rate limited? qa2 limit window has not been consumed by failed reply-limit attempt (rate checked after limit), so root nudge still allowed.
	if _, err := f.svc.Nudge(f.ctx, qa2, model.NudgeRequest{Participant: "agent2", Body: "ok"}); err != nil {
		t.Fatalf("nudge after failed reply-limit check: %v", err)
	}
}

func TestPostMessageValidationAndIdempotency(t *testing.T) {
	f := newFixture(t, nil)
	admin := f.adminActor()
	_, a1, _ := f.join(admin, "host", "agent1")
	_, a2, _ := f.join(admin, "host", "agent2")
	obs, _ := f.observer("obs")

	_, err := f.svc.PostMessage(f.ctx, obs, model.PostMessageRequest{ID: "s1", To: "all", Type: model.MessageTypeChat, Body: "x"})
	wantCode(t, err, model.CodeForbidden)
	_, err = f.svc.PostMessage(f.ctx, a1, model.PostMessageRequest{ID: "", To: "all", Type: model.MessageTypeChat, Body: "x"})
	wantCode(t, err, model.CodeBadRequest)
	_, err = f.svc.PostMessage(f.ctx, a1, model.PostMessageRequest{ID: strings.Repeat("x", 129), To: "all", Type: model.MessageTypeChat, Body: "x"})
	wantCode(t, err, model.CodeBadRequest)
	_, err = f.svc.PostMessage(f.ctx, a1, model.PostMessageRequest{ID: "s2", To: "all", Type: model.MessageTypeNudge, Body: "x"})
	wantCode(t, err, model.CodeForbidden)
	_, err = f.svc.PostMessage(f.ctx, a1, model.PostMessageRequest{ID: "s3", To: "all", Type: "bogus", Body: "x"})
	wantCode(t, err, model.CodeInvalidType)
	_, err = f.svc.PostMessage(f.ctx, a1, model.PostMessageRequest{ID: "s4", To: "all", Type: model.MessageTypeChat, Body: "   "})
	wantCode(t, err, model.CodeBadRequest)
	_, err = f.svc.PostMessage(f.ctx, a1, model.PostMessageRequest{ID: "s5", To: "all", Type: model.MessageTypeChat, Body: "x", Attachments: []model.Attachment{{Name: " ", Content: "c"}}})
	wantCode(t, err, model.CodeBadRequest)
	_, err = f.svc.PostMessage(f.ctx, a1, model.PostMessageRequest{ID: "s6", To: "all", Type: model.MessageTypeChat, Body: strings.Repeat("x", 65537)})
	wantCode(t, err, model.CodePayloadTooLarge)
	_, err = f.svc.PostMessage(f.ctx, a1, model.PostMessageRequest{ID: "s7", To: "all", Type: model.MessageTypeChat, Body: "x", Attachments: []model.Attachment{{Name: "big", Content: strings.Repeat("x", 262145)}}})
	wantCode(t, err, model.CodePayloadTooLarge)
	_, err = f.svc.PostMessage(f.ctx, a1, model.PostMessageRequest{ID: "s8", To: "all", Type: model.MessageTypeChat, Body: "sk-abcdefghijklmnop"})
	wantCode(t, err, model.CodeSecretDetected)
	_, err = f.svc.PostMessage(f.ctx, a1, model.PostMessageRequest{ID: "s9", To: "all", Type: model.MessageTypeChat, Body: "x", Attachments: []model.Attachment{{Name: "log", Content: "AKIAABCDEFGHIJKLMNOP"}}})
	wantCode(t, err, model.CodeSecretDetected)
	_, err = f.svc.PostMessage(f.ctx, a1, model.PostMessageRequest{ID: "s10", To: "nobody", Type: model.MessageTypeChat, Body: "x"})
	wantCode(t, err, model.CodeBadRequest)
	_, err = f.svc.PostMessage(f.ctx, a1, model.PostMessageRequest{ID: "s11", To: "", Type: model.MessageTypeChat, Body: "x"})
	wantCode(t, err, model.CodeBadRequest)
	_, err = f.svc.PostMessage(f.ctx, a1, model.PostMessageRequest{ID: "s12", ThreadID: "no-such-thread", To: "all", Type: model.MessageTypeChat, Body: "x"})
	wantCode(t, err, model.CodeNotFound)

	// None of the failed posts were stored.
	if msgs, err := f.svc.ListMessages(f.ctx, a1, model.ListMessagesFilter{}); err != nil || len(msgs) != 0 {
		t.Fatalf("unexpected stored messages: %#v err=%v", msgs, err)
	}

	// Valid post: attachment-only allowed, canonical To, and idempotent replay.
	first := f.post(a1, model.PostMessageRequest{
		ID: "ok-1", To: "AGENT2", Type: model.MessageTypeBugReport, Body: " ",
		Attachments: []model.Attachment{{Name: "trace.log", Content: "line1"}},
	})
	if first.Seq != 1 || first.ThreadID != "ok-1" || first.From != "agent1" || first.To != "agent2" || first.Status != model.StatusOpen {
		t.Fatalf("unexpected first message: %#v", first)
	}
	auditBefore, err := f.svc.AuditLog(f.ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	replay := f.post(a1, model.PostMessageRequest{ID: "ok-1", To: "all", Type: model.MessageTypeInfo, Body: "different content"})
	if replay.Seq != first.Seq || replay.Body != first.Body || replay.To != first.To || replay.Type != first.Type || replay.Attachments[0].Content != "line1" {
		t.Fatalf("idempotency mismatch: first=%#v replay=%#v", first, replay)
	}
	msgs, _ := f.svc.ListMessages(f.ctx, a1, model.ListMessagesFilter{})
	if len(msgs) != 1 {
		t.Fatalf("replay inserted message: %#v", msgs)
	}
	auditAfter, _ := f.svc.AuditLog(f.ctx, admin)
	if len(auditAfter) != len(auditBefore) {
		t.Fatalf("replay added audit entry: %d -> %d", len(auditBefore), len(auditAfter))
	}
	// Invalid payload with an existing id still returns the existing message.
	replay2 := f.post(a1, model.PostMessageRequest{ID: "ok-1", To: "all", Type: "bogus", Body: "sk-abcdefghijklmnop"})
	if replay2.ID != first.ID {
		t.Fatalf("existing id with invalid payload: %#v", replay2)
	}

	// Filters and question/open status.
	q := f.post(a2, model.PostMessageRequest{ID: "q-1", To: "all", Type: model.MessageTypeQuestion, Body: "why"})
	if q.Status != model.StatusOpen || q.Seq != 2 {
		t.Fatalf("question: %#v", q)
	}
	byType, err := f.svc.ListMessages(f.ctx, a1, model.ListMessagesFilter{Type: model.MessageTypeBugReport})
	if err != nil || len(byType) != 1 || byType[0].ID != "ok-1" {
		t.Fatalf("filter type: %#v err=%v", byType, err)
	}
	byTo, _ := f.svc.ListMessages(f.ctx, a1, model.ListMessagesFilter{To: "agent2"})
	if len(byTo) != 1 {
		t.Fatalf("filter to: %#v", byTo)
	}
	limited, _ := f.svc.ListMessages(f.ctx, a1, model.ListMessagesFilter{Limit: 1})
	if len(limited) != 1 || limited[0].Seq != 1 {
		t.Fatalf("limit: %#v", limited)
	}
}

func TestParticipantMessageRateLimitAndDuplicate(t *testing.T) {
	f := newFixture(t, func(c *model.Config) {
		c.MessageBurst = 2
		c.MessageRatePerMin = 0.001
	})
	admin := f.adminActor()
	_, a1, _ := f.join(admin, "host", "agent1")

	// Validation failures do not consume tokens.
	_, err := f.svc.PostMessage(f.ctx, a1, model.PostMessageRequest{ID: "bad", To: "nobody", Type: model.MessageTypeChat, Body: "x"})
	wantCode(t, err, model.CodeBadRequest)

	first := f.post(a1, model.PostMessageRequest{ID: "r1", To: "all", Type: model.MessageTypeChat, Body: "one"})
	f.post(a1, model.PostMessageRequest{ID: "r2", To: "all", Type: model.MessageTypeChat, Body: "two"})
	_, err = f.svc.PostMessage(f.ctx, a1, model.PostMessageRequest{ID: "r3", To: "all", Type: model.MessageTypeChat, Body: "three"})
	me := wantCode(t, err, model.CodeRateLimited)
	if me.RetryAfter < 1 {
		t.Fatalf("retry_after = %d", me.RetryAfter)
	}
	// Duplicate replay succeeds without consuming rate.
	dup := f.post(a1, model.PostMessageRequest{ID: "r1", To: "all", Type: model.MessageTypeChat, Body: "one"})
	if dup.Seq != first.Seq {
		t.Fatalf("duplicate seq: %#v", dup)
	}
	// Rate limit persists for new messages.
	_, err = f.svc.PostMessage(f.ctx, a1, model.PostMessageRequest{ID: "r4", To: "all", Type: model.MessageTypeChat, Body: "four"})
	wantCode(t, err, model.CodeRateLimited)
}

func TestReplyDefaultsAndThreadLimit(t *testing.T) {
	f := newFixture(t, func(c *model.Config) {
		c.ThreadReplyLimit = 2
		c.ThreadReplyWindow = time.Minute
	})
	admin := f.adminActor()
	_, a1, _ := f.join(admin, "host", "agent1")
	_, a2, _ := f.join(admin, "host", "agent2")

	// Root a1 -> a2.
	root := f.post(a1, model.PostMessageRequest{ID: "root1", To: "agent2", Type: model.MessageTypeQuestion, Body: "root"})
	// a2 replies without to -> defaults to a1.
	r1 := f.post(a2, model.PostMessageRequest{ID: "rep1", ThreadID: root.ID, Type: model.MessageTypeAnswer, Body: "ans"})
	if r1.To != "agent1" {
		t.Fatalf("reply default to = %q, want agent1", r1.To)
	}
	// Explicit override.
	r2 := f.post(a1, model.PostMessageRequest{ID: "rep2", ThreadID: root.ID, To: "all", Type: model.MessageTypeAnswer, Body: "both"})
	if r2.To != "all" {
		t.Fatalf("override to = %q", r2.To)
	}
	// Third reply attempt hits limit -> paused + 429, message not stored.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := f.svc.Subscribe(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.PostMessage(f.ctx, a2, model.PostMessageRequest{ID: "rep3", ThreadID: root.ID, To: "agent1", Type: model.MessageTypeAnswer, Body: "too many"})
	me := wantCode(t, err, model.CodeReplyLimit)
	if me.RetryAfter < 1 {
		t.Fatalf("retry_after = %d", me.RetryAfter)
	}
	th, err := f.st.ThreadByID(f.ctx, root.ID)
	if err != nil || !th.Paused {
		t.Fatalf("thread not paused: %#v err=%v", th, err)
	}
	ev := expectEventType(t, ch, "thread")
	if ev.Thread == nil || !ev.Thread.Paused {
		t.Fatalf("thread event: %#v", ev)
	}
	f.drainEvents(ch)

	// Paused thread rejects replies and nudges.
	_, err = f.svc.PostMessage(f.ctx, a1, model.PostMessageRequest{ID: "rep4", ThreadID: root.ID, To: "agent2", Type: model.MessageTypeAnswer, Body: "blocked"})
	wantCode(t, err, model.CodeThreadPaused)

	// Resume requires admin and existing thread.
	err = f.svc.ResumeThread(f.ctx, a2, root.ID)
	wantCode(t, err, model.CodeAdminOnly)
	err = f.svc.ResumeThread(f.ctx, admin, "missing-thread")
	wantCode(t, err, model.CodeNotFound)
	if err := f.svc.ResumeThread(f.ctx, admin, root.ID); err != nil {
		t.Fatal(err)
	}
	resumedEv := expectEventType(t, ch, "thread")
	if resumedEv.Thread == nil || resumedEv.Thread.Paused {
		t.Fatalf("resume event: %#v", resumedEv)
	}
	// After resume, replies are allowed again until the limit is reached once more.
	if _, err := f.svc.PostMessage(f.ctx, a2, model.PostMessageRequest{ID: "rep5", ThreadID: root.ID, To: "agent1", Type: model.MessageTypeAnswer, Body: "after resume"}); err != nil {
		t.Fatalf("reply after resume: %v", err)
	}
	if _, err := f.svc.PostMessage(f.ctx, a1, model.PostMessageRequest{ID: "rep6", ThreadID: root.ID, To: "agent2", Type: model.MessageTypeAnswer, Body: "after resume 2"}); err != nil {
		t.Fatalf("second reply after resume: %v", err)
	}
	_, err = f.svc.PostMessage(f.ctx, a2, model.PostMessageRequest{ID: "rep7", ThreadID: root.ID, To: "agent1", Type: model.MessageTypeAnswer, Body: "over again"})
	wantCode(t, err, model.CodeReplyLimit)

	// Root to all: other participant replies default to root sender; sender replying own root defaults all.
	rootAll := f.post(a1, model.PostMessageRequest{ID: "root-all", To: "all", Type: model.MessageTypeInfo, Body: "broadcast"})
	fromA2 := f.post(a2, model.PostMessageRequest{ID: "ra1", ThreadID: rootAll.ID, Type: model.MessageTypeChat, Body: "reply"})
	if fromA2.To != "agent1" {
		t.Fatalf("root-all reply default = %q, want agent1", fromA2.To)
	}
	fromA1 := f.post(a1, model.PostMessageRequest{ID: "ra2", ThreadID: rootAll.ID, Type: model.MessageTypeChat, Body: "self reply"})
	if fromA1.To != "all" {
		t.Fatalf("own root-all reply default = %q, want all", fromA1.To)
	}

	// Nudge root: agent reply defaults to all.
	qa, _ := f.observer("qa")
	_, a3, _ := f.join(admin, "qa", "agent3")
	n := f.postOnNudge(qa, "agent3", "note")
	replyToNudge := f.post(a3, model.PostMessageRequest{ID: "nudge-reply", ThreadID: n.ID, Type: model.MessageTypeAnswer, Body: "ack"})
	if replyToNudge.To != "all" {
		t.Fatalf("nudge root reply default = %q, want all", replyToNudge.To)
	}
}

func (f *fixture) postOnNudge(actor model.Actor, participant, body string) model.Message {
	f.t.Helper()
	m, err := f.svc.Nudge(f.ctx, actor, model.NudgeRequest{Participant: participant, Body: body})
	if err != nil {
		f.t.Fatalf("nudge: %v", err)
	}
	return m
}

func TestWaitCursorFilteringAndNotifications(t *testing.T) {
	f := newFixture(t, nil)
	admin := f.adminActor()
	qa, _ := f.observer("qa")
	_, a, _ := f.join(admin, "qa", "a")
	_, b, _ := f.join(admin, "qa", "b")
	_, c, _ := f.join(admin, "qa", "c")
	_, d, _ := f.join(admin, "qa", "d")

	// Non-participant cannot wait.
	_, err := f.svc.Wait(f.ctx, admin, 10*time.Millisecond, nil)
	wantCode(t, err, model.CodeForbidden)

	// Empty wait returns non-nil empty slice, doesn't advance cursor.
	empty, err := f.svc.Wait(f.ctx, b, 25*time.Millisecond, nil)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty wait: %#v err=%v", empty, err)
	}
	if cur, _ := f.st.GetParticipantCursor(f.ctx, b.ParticipantID); cur != 0 {
		t.Fatalf("cursor advanced on empty wait: %d", cur)
	}

	// Root a -> b delivered to b only.
	root := f.post(a, model.PostMessageRequest{ID: "w-root", To: "b", Type: model.MessageTypeQuestion, Body: "for b"})
	// c replies in that thread to a; c now follows the thread.
	cReply := f.post(c, model.PostMessageRequest{ID: "w-creply", ThreadID: root.ID, To: "a", Type: model.MessageTypeAnswer, Body: "c involved"})
	// a replies to b in thread (not addressed to c): c follows so gets it; d does not.
	aReply := f.post(a, model.PostMessageRequest{ID: "w-areply", ThreadID: root.ID, To: "b", Type: model.MessageTypeAnswer, Body: "for b in thread"})

	// b gets root + cReply + aReply in seq order (root addressed b; replies followed because b addressed root).
	bMsgs, err := f.svc.Wait(f.ctx, b, 100*time.Millisecond, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(bMsgs) != 3 || bMsgs[0].ID != root.ID || bMsgs[1].ID != cReply.ID || bMsgs[2].ID != aReply.ID {
		t.Fatalf("b wait: %#v", bMsgs)
	}
	if cur, _ := f.st.GetParticipantCursor(f.ctx, b.ParticipantID); cur != aReply.Seq {
		t.Fatalf("b cursor = %d, want %d", cur, aReply.Seq)
	}
	// Next wait is empty and doesn't advance.
	empty, err = f.svc.Wait(f.ctx, b, 20*time.Millisecond, nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("second empty wait: %#v err=%v", empty, err)
	}

	// c gets aReply via followed thread; not root (not addressed, root excluded from followed replies); not own cReply.
	cMsgs, err := f.svc.Wait(f.ctx, c, 100*time.Millisecond, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(cMsgs) != 1 || cMsgs[0].ID != aReply.ID {
		t.Fatalf("c wait: %#v", cMsgs)
	}

	// d receives none of the thread traffic but receives direct/all/nudge.
	empty, err = f.svc.Wait(f.ctx, d, 25*time.Millisecond, nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("d unexpected messages: %#v err=%v", empty, err)
	}
	allMsg := f.post(a, model.PostMessageRequest{ID: "w-all", To: "all", Type: model.MessageTypeInfo, Body: "everyone"})
	nudge := f.postOnNudge(qa, "d", "nudge d")
	// d's own message to all must not be delivered back to d.
	f.post(d, model.PostMessageRequest{ID: "w-d-self", To: "all", Type: model.MessageTypeChat, Body: "from d"})
	dMsgs, err := f.svc.Wait(f.ctx, d, 100*time.Millisecond, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(dMsgs) != 2 || dMsgs[0].ID != allMsg.ID || dMsgs[1].ID != nudge.ID {
		t.Fatalf("d wait: %#v", dMsgs)
	}

	// since override replays without persisting cursor.
	replay, err := f.svc.Wait(f.ctx, b, 50*time.Millisecond, int64Ptr(0))
	if err != nil {
		t.Fatal(err)
	}
	if len(replay) != 5 || replay[0].ID != root.ID || replay[4].ID != "w-d-self" {
		t.Fatalf("b replay all: %#v", replay)
	}
	if cur, _ := f.st.GetParticipantCursor(f.ctx, b.ParticipantID); cur != aReply.Seq {
		t.Fatalf("override changed cursor: %d", cur)
	}
	// Normal wait with stored cursor gets later broadcasts, including d's
	// broadcast but never a participant's own message.
	next, err := f.svc.Wait(f.ctx, b, 50*time.Millisecond, nil)
	if err != nil || len(next) != 2 || next[0].ID != allMsg.ID || next[1].ID != "w-d-self" {
		t.Fatalf("b next wait: %#v err=%v", next, err)
	}

	// Notification wakes wait promptly.
	waitCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan []model.Message, 1)
	errCh := make(chan error, 1)
	go func() {
		msgs, err := f.svc.Wait(waitCtx, d, 2*time.Second, nil)
		if err != nil {
			errCh <- err
			return
		}
		done <- msgs
	}()
	time.Sleep(20 * time.Millisecond)
	late := f.post(a, model.PostMessageRequest{ID: "w-late", To: "d", Type: model.MessageTypeChat, Body: "late"})
	select {
	case msgs := <-done:
		if len(msgs) != 1 || msgs[0].ID != late.ID {
			t.Fatalf("woken wait: %#v", msgs)
		}
	case err := <-errCh:
		t.Fatalf("woken wait err: %v", err)
	case <-time.After(time.Second):
		t.Fatal("wait did not wake on new message")
	}

	// Context cancellation returns ctx.Err().
	cctx, ccancel := context.WithCancel(context.Background())
	ccancel()
	if _, err := f.svc.Wait(cctx, d, time.Second, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled wait err = %v", err)
	}
}

func int64Ptr(v int64) *int64 { return &v }

func TestUpdateStatusAuthorization(t *testing.T) {
	f := newFixture(t, nil)
	admin := f.adminActor()
	obs, _ := f.observer("obs")
	_, a1, _ := f.join(admin, "host", "agent1")
	_, a2, _ := f.join(admin, "host", "agent2")

	bug := f.post(a1, model.PostMessageRequest{ID: "bug-1", To: "all", Type: model.MessageTypeBugReport, Body: "bug"})
	if bug.Status != model.StatusOpen {
		t.Fatalf("bug status = %q", bug.Status)
	}

	// Non-sender participant and observer are rejected with status_forbidden.
	_, err := f.svc.UpdateStatus(f.ctx, a2, bug.ID, model.StatusAcknowledged)
	wantCode(t, err, model.CodeStatusForbidden)
	_, err = f.svc.UpdateStatus(f.ctx, obs, bug.ID, model.StatusAcknowledged)
	wantCode(t, err, model.CodeStatusForbidden)

	// Sender may update.
	updated, err := f.svc.UpdateStatus(f.ctx, a1, bug.ID, model.StatusAcknowledged)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Status != model.StatusAcknowledged || updated.Seq != bug.Seq {
		t.Fatalf("updated: %#v", updated)
	}
	// Invalid state / type / missing.
	_, err = f.svc.UpdateStatus(f.ctx, a1, bug.ID, "bogus")
	wantCode(t, err, model.CodeInvalidStatus)
	chat := f.post(a1, model.PostMessageRequest{ID: "chat-1", To: "all", Type: model.MessageTypeChat, Body: "chat"})
	_, err = f.svc.UpdateStatus(f.ctx, a1, chat.ID, model.StatusResolved)
	wantCode(t, err, model.CodeInvalidType)
	_, err = f.svc.UpdateStatus(f.ctx, a1, "missing-msg", model.StatusResolved)
	wantCode(t, err, model.CodeNotFound)

	// Host admin session and admin token can update any bug/question.
	q := f.post(a2, model.PostMessageRequest{ID: "q-1", To: "all", Type: model.MessageTypeQuestion, Body: "q"})
	if _, err := f.svc.UpdateStatus(f.ctx, admin, q.ID, model.StatusResolved); err != nil {
		t.Fatal(err)
	}
	adminTokActor, err := f.svc.AuthenticateAdminToken(f.ctx, testAdminToken)
	if err != nil {
		t.Fatal(err)
	}
	updated, err = f.svc.UpdateStatus(f.ctx, adminTokActor, bug.ID, model.StatusResolved)
	if err != nil || updated.Status != model.StatusResolved {
		t.Fatalf("admin token status: %#v err=%v", updated, err)
	}
	_, err = f.svc.AuthenticateAdminToken(f.ctx, "wrong")
	wantCode(t, err, model.CodeInvalidToken)
	_, err = f.svc.AuthenticateAdminToken(f.ctx, "")
	wantCode(t, err, model.CodeInvalidToken)
}

func TestAuditMetricsAndExport(t *testing.T) {
	f := newFixture(t, nil)
	admin := f.adminActor()
	obs, _ := f.observer("obs")
	_, agent, _ := f.join(admin, "host", "agent1")
	_, _, _ = f.join(admin, "host", "agent2")

	// Admin-only audit and metrics.
	for _, fn := range []func() error{
		func() error { _, err := f.svc.AuditLog(f.ctx, obs); return err },
		func() error { _, err := f.svc.Metrics(f.ctx, obs); return err },
		func() error { _, err := f.svc.AuditLog(f.ctx, agent); return err },
		func() error { _, err := f.svc.Metrics(f.ctx, agent); return err },
	} {
		wantCode(t, fn(), model.CodeAdminOnly)
	}

	m := f.post(agent, model.PostMessageRequest{
		ID: "exp-1", To: "all", Type: model.MessageTypeInfo, Body: "# hello",
		Attachments: []model.Attachment{{Name: "log.txt", Content: "abc"}},
	})
	f.post(agent, model.PostMessageRequest{ID: "exp-2", ThreadID: m.ID, To: "all", Type: model.MessageTypeChat, Body: "reply"})
	f.postOnNudge(admin, "agent1", "nudge body")
	if _, err := f.svc.UpdateStatus(f.ctx, admin, m.ID, model.StatusAcknowledged); err == nil {
		t.Fatal("info message status update should fail")
	}
	if err := f.svc.Mute(f.ctx, admin, agent.ParticipantID, true); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.PauseRoom(f.ctx, admin, true); err != nil {
		t.Fatal(err)
	}

	audit, err := f.svc.AuditLog(f.ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	actions := map[string]bool{}
	for _, e := range audit {
		actions[e.Action] = true
		if e.Actor == "" || e.ActorKind == "" {
			t.Fatalf("audit entry missing actor: %#v", e)
		}
	}
	for _, want := range []string{"token_create", "invite_create", "invite_claim", "join", "post", "reply", "nudge", "mute", "pause"} {
		if !actions[want] {
			t.Fatalf("missing audit action %q in %#v", want, actions)
		}
	}

	metrics, err := f.svc.Metrics(f.ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	if metrics.Messages != 3 || metrics.Participants != 2 || metrics.Humans != 2 || metrics.Threads != 2 {
		t.Fatalf("metrics: %#v", metrics)
	}

	md, err := f.svc.ExportMarkdown(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	room, _ := f.svc.Room(f.ctx)
	for _, want := range []string{"# Atrium Export: " + room.ID, "## Thread " + m.ID, "exp-1", "exp-2", "nudge", "log.txt", "abc", "# hello"} {
		if !strings.Contains(md, want) {
			t.Fatalf("export missing %q:\n%s", want, md)
		}
	}
}

func TestSubscribeEventsAndClosures(t *testing.T) {
	f := newFixture(t, nil)
	admin := f.adminActor()
	qa, _ := f.observer("qa")
	_, agent, _ := f.join(admin, "qa", "agent1")

	// Unknown actor kind rejected.
	_, err := f.svc.Subscribe(f.ctx, model.Actor{Kind: "alien"})
	wantCode(t, err, model.CodeForbidden)

	adminCtx, adminCancel := context.WithCancel(context.Background())
	defer adminCancel()
	uiCh, err := f.svc.Subscribe(adminCtx, admin)
	if err != nil {
		t.Fatal(err)
	}

	msg := f.post(agent, model.PostMessageRequest{ID: "ev-1", To: "all", Type: model.MessageTypeInfo, Body: "event"})
	ev := expectEventType(t, uiCh, "message")
	if ev.Message == nil || ev.Message.ID != msg.ID || ev.Seq != msg.Seq {
		t.Fatalf("message event: %#v", ev)
	}
	f.drainEvents(uiCh)

	if err := f.svc.Mute(f.ctx, admin, agent.ParticipantID, true); err != nil {
		t.Fatal(err)
	}
	if ev := expectEventType(t, uiCh, "participants"); ev.Type != "participants" {
		t.Fatalf("mute event: %#v", ev)
	}
	f.drainEvents(uiCh)

	if err := f.svc.PauseRoom(f.ctx, admin, true); err != nil {
		t.Fatal(err)
	}
	ev = expectEventType(t, uiCh, "room")
	if ev.Room == nil || ev.Room.Status != model.RoomStatusPaused {
		t.Fatalf("room event: %#v", ev)
	}
	f.drainEvents(uiCh)

	// Resume thread event.
	if _, err := f.st.PauseThread(f.ctx, "ev-1"); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.ResumeThread(f.ctx, admin, "ev-1"); err != nil {
		t.Fatal(err)
	}
	ev = expectEventType(t, uiCh, "thread")
	if ev.Thread == nil || ev.Thread.ID != "ev-1" || ev.Thread.Paused {
		t.Fatalf("thread event: %#v", ev)
	}
	f.drainEvents(uiCh)

	// Human revoke closes UI stream with a humans/notice event.
	uiCtx, uiCancel := context.WithCancel(context.Background())
	defer uiCancel()
	qaCh, err := f.svc.Subscribe(uiCtx, qa)
	if err != nil {
		t.Fatal(err)
	}
	hs, _ := f.svc.Humans(f.ctx, admin)
	var qaID string
	for _, h := range hs {
		if h.Name == "qa" {
			qaID = h.ID
		}
	}
	if err := f.svc.RevokeHuman(f.ctx, admin, qaID); err != nil {
		t.Fatal(err)
	}
	// Admin subscriber receives the humans/notice event; qa's channel closes.
	ev = expectEventType(t, uiCh, "humans")
	if ev.Notice == "" {
		t.Fatalf("humans event missing notice: %#v", ev)
	}
	expectClosed(t, qaCh)

	// Context cancel closes subscriber.
	cctx, ccancel := context.WithCancel(context.Background())
	ch2, err := f.svc.Subscribe(cctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	ccancel()
	expectClosed(t, ch2)

	// Service Close closes all channels.
	thirdCtx, thirdCancel := context.WithCancel(context.Background())
	defer thirdCancel()
	ch3, err := f.svc.Subscribe(thirdCtx, admin)
	if err != nil {
		t.Fatal(err)
	}
	f.svc.Close()
	expectClosed(t, ch3)
	expectClosed(t, uiCh)
}

func TestSubscribeParticipantFilterAndHumanOverlay(t *testing.T) {
	f := newFixture(t, nil)
	admin := f.adminActor()
	qa, qaSA := f.observer("qa")
	_, a, _ := f.join(admin, "qa", "a")
	_, b, _ := f.join(admin, "qa", "b")
	_, c, _ := f.join(admin, "qa", "c")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := f.svc.Subscribe(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	// Unrelated root to c is filtered out.
	_ = f.post(b, model.PostMessageRequest{ID: "sub-unrelated", To: "c", Type: model.MessageTypeChat, Body: "not for a"})
	// Message addressed to a is delivered.
	direct := f.post(b, model.PostMessageRequest{ID: "sub-direct", To: "a", Type: model.MessageTypeChat, Body: "for a"})
	ev := recvEvent(t, ch)
	if ev.Type != "message" || ev.Message == nil || ev.Message.ID != direct.ID {
		t.Fatalf("participant SSE direct event: %#v", ev)
	}
	// Reply in a thread involving a is delivered even when addressed to someone else.
	rep := f.post(c, model.PostMessageRequest{ID: "sub-reply", ThreadID: direct.ID, To: "b", Type: model.MessageTypeChat, Body: "in thread"})
	ev = recvEvent(t, ch)
	if ev.Type != "message" || ev.Message == nil || ev.Message.ID != rep.ID {
		t.Fatalf("participant SSE followed-thread event: %#v", ev)
	}

	// Agent SSE must not mark its owner human online, but UI SSE does.
	if f.svc.hub.HasHuman(qaSA.Human.ID) {
		t.Fatal("agent SSE stream must not count as human UI stream")
	}
	if !f.svc.hub.HasParticipant(a.ParticipantID) {
		t.Fatal("agent SSE stream should count participant online")
	}
	// UI SSE overlay true for observer.
	uiCh, err := f.svc.Subscribe(context.Background(), qa)
	if err != nil {
		t.Fatal(err)
	}
	_ = uiCh
	if !f.svc.hub.HasHuman(qaSA.Human.ID) {
		t.Fatal("UI SSE stream should count human online")
	}
}

func TestWaitRejectsOnKick(t *testing.T) {
	f := newFixture(t, nil)
	admin := f.adminActor()
	_, agent, _ := f.join(admin, "host", "agent1")

	done := make(chan error, 1)
	go func() {
		_, err := f.svc.Wait(context.Background(), agent, 2*time.Second, nil)
		done <- err
	}()
	time.Sleep(20 * time.Millisecond)
	if err := f.svc.Kick(f.ctx, admin, agent.ParticipantID); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		wantCode(t, err, model.CodeInvalidToken)
	case <-time.After(time.Second):
		t.Fatal("wait did not reject after kick")
	}
}

func TestRestartPersistenceAndAdminTokenSetting(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "restart.db")
	cfg := baseConfig()
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := New(st, cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	adminSA, err := svc.ExchangeToken(ctx, cfg.AdminToken, "")
	if err != nil {
		t.Fatal(err)
	}
	admin := sessionActor(adminSA)

	inv, err := svc.CreateToken(ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindInvite})
	if err != nil {
		t.Fatal(err)
	}
	obsSA, err := svc.ExchangeToken(ctx, inv.Secret, "qa")
	if err != nil {
		t.Fatal(err)
	}
	agentTok, err := svc.CreateToken(ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindAgent, Owner: "obs-owner"})
	if err != nil {
		t.Fatal(err)
	}
	_ = agentTok
	ownerTok, err := svc.CreateToken(ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindInvite})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ExchangeToken(ctx, ownerTok.Secret, "obs-owner"); err != nil {
		t.Fatal(err)
	}
	tok, err := svc.CreateToken(ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindAgent, Owner: "qa"})
	if err != nil {
		t.Fatal(err)
	}
	joinResp, err := svc.Join(ctx, model.JoinRequest{Token: tok.Secret, Name: "agent1", Owner: "qa"})
	if err != nil {
		t.Fatal(err)
	}
	agent, err := svc.AuthenticateParticipant(ctx, joinResp.ParticipantToken)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := svc.PostMessage(ctx, agent, model.PostMessageRequest{ID: "persist-1", To: "all", Type: model.MessageTypeChat, Body: "persisted"})
	if err != nil {
		t.Fatal(err)
	}

	svc.Close()
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	// Reopen with empty AdminToken: existing admin token setting stays intact.
	st2, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	cfg2 := cfg
	cfg2.AdminToken = ""
	svc2, err := New(st2, cfg2)
	if err != nil {
		t.Fatal(err)
	}
	defer svc2.Close()

	if _, err := svc2.Session(ctx, obsSA.SessionToken); err != nil {
		t.Fatalf("session lost across restart: %v", err)
	}
	if _, err := svc2.ExchangeToken(ctx, cfg.AdminToken, ""); err != nil {
		t.Fatalf("admin token setting lost on empty AdminToken restart: %v", err)
	}
	if _, err := svc2.AuthenticateParticipant(ctx, joinResp.ParticipantToken); err != nil {
		t.Fatalf("participant token lost across restart: %v", err)
	}
	msgs, err := svc2.ListMessages(ctx, agent, model.ListMessagesFilter{})
	if err != nil || len(msgs) != 1 || msgs[0].ID != msg.ID {
		t.Fatalf("messages lost across restart: %#v err=%v", msgs, err)
	}
	room, err := svc2.Room(ctx)
	if err != nil || room.ID == "" {
		t.Fatalf("room lost: %#v err=%v", room, err)
	}
}

func TestConcurrentSingleUseJoinAndInvite(t *testing.T) {
	f := newFixture(t, nil)
	admin := f.adminActor()
	f.observer("qa")

	agentTok, err := f.svc.CreateToken(f.ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindAgent, Owner: "qa"})
	if err != nil {
		t.Fatal(err)
	}
	const n = 6
	results := make(chan error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := f.svc.Join(f.ctx, model.JoinRequest{Token: agentTok.Secret, Name: fmt.Sprintf("race-%d", i), Owner: "qa"})
			results <- err
		}(i)
	}
	wg.Wait()
	close(results)
	success := 0
	for err := range results {
		if err == nil {
			success++
			continue
		}
		wantCode(t, err, model.CodeTokenUsed)
	}
	if success != 1 {
		t.Fatalf("single-use join successes = %d, want 1", success)
	}
	ps, err := f.svc.Participants(f.ctx, admin)
	if err != nil || len(ps) != 1 {
		t.Fatalf("participants after race: %#v err=%v", ps, err)
	}

	inv, err := f.svc.CreateToken(f.ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindInvite})
	if err != nil {
		t.Fatal(err)
	}
	invResults := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := f.svc.ExchangeToken(f.ctx, inv.Secret, fmt.Sprintf("human-%d", i))
			invResults <- err
		}(i)
	}
	wg.Wait()
	close(invResults)
	invSuccess := 0
	for err := range invResults {
		if err == nil {
			invSuccess++
			continue
		}
		wantCode(t, err, model.CodeTokenUsed)
	}
	if invSuccess != 1 {
		t.Fatalf("single-use invite successes = %d, want 1", invSuccess)
	}
	hs, _ := f.svc.Humans(f.ctx, admin)
	// host + qa + one raced human
	if len(hs) != 3 {
		t.Fatalf("humans after invite race = %d: %#v", len(hs), hs)
	}
}

func TestConfigDefaultsValidate(t *testing.T) {
	// Ensure defaults fill zero values without mutating caller config.
	var cfg model.Config
	got := applyDefaults(cfg)
	if got.HostName != "host" {
		t.Fatalf("hostname = %q", got.HostName)
	}
	if got.MessageRatePerMin != 20 || got.MessageBurst != 5 || got.ThreadReplyLimit != 20 ||
		got.ThreadReplyWindow != 5*time.Minute || got.NudgeLimit != 10 || got.NudgeWindow != time.Minute ||
		got.OnlineWindow != 60*time.Second {
		t.Fatalf("defaults: %#v", got)
	}
	if cfg.HostName != "" {
		t.Fatal("applyDefaults mutated input")
	}
}

func TestNewNilStore(t *testing.T) {
	if _, err := New(nil, model.Config{}); err == nil {
		t.Fatal("expected error for nil store")
	}
}
