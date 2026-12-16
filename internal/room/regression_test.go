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

func TestJoinNameCollisionWithRevokedParticipantKeepsToken(t *testing.T) {
	f := newFixture(t, nil)
	admin := f.adminActor()
	_, kicked, _ := f.join(admin, "host", "agent1")
	if err := f.svc.Kick(f.ctx, admin, kicked.ParticipantID); err != nil {
		t.Fatal(err)
	}
	_, left, _ := f.join(admin, "host", "agent2")
	if err := f.svc.Leave(f.ctx, left); err != nil {
		t.Fatal(err)
	}

	tok, err := f.svc.CreateToken(f.ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindAgent, Owner: "host"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.Join(f.ctx, model.JoinRequest{Token: tok.Secret, Name: "agent1", Owner: "host"})
	wantCode(t, err, model.CodeNameTaken)
	if _, err := f.svc.Join(f.ctx, model.JoinRequest{Token: tok.Secret, Name: "agent3", Owner: "host"}); err != nil {
		t.Fatalf("join after taken name: %v", err)
	}

	tok2, err := f.svc.CreateToken(f.ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindAgent, Owner: "host"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.Join(f.ctx, model.JoinRequest{Token: tok2.Secret, Name: "AGENT1", Owner: "host"})
	wantCode(t, err, model.CodeNameTaken)
	if _, err := f.svc.Join(f.ctx, model.JoinRequest{Token: tok2.Secret, Name: "agent4", Owner: "host"}); err != nil {
		t.Fatalf("second join after taken name: %v", err)
	}
}

func TestInviteNameCollisionWithRevokedParticipantKeepsToken(t *testing.T) {
	f := newFixture(t, nil)
	admin := f.adminActor()
	_, agent, _ := f.join(admin, "host", "agent1")
	if err := f.svc.Kick(f.ctx, admin, agent.ParticipantID); err != nil {
		t.Fatal(err)
	}

	inv, err := f.svc.CreateToken(f.ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindInvite})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.ExchangeToken(f.ctx, inv.Secret, "agent1")
	wantCode(t, err, model.CodeNameTaken)
	sa, err := f.svc.ExchangeToken(f.ctx, inv.Secret, "newhuman")
	if err != nil {
		t.Fatalf("invite after taken name: %v", err)
	}
	if sa.Human.Name != "newhuman" {
		t.Fatalf("human = %+v", sa.Human)
	}

	// Human name collision still rejected without consuming invite.
	inv2, err := f.svc.CreateToken(f.ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindInvite})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.ExchangeToken(f.ctx, inv2.Secret, "NEWHUMAN")
	wantCode(t, err, model.CodeNameTaken)
	if _, err := f.svc.ExchangeToken(f.ctx, inv2.Secret, "otherhuman"); err != nil {
		t.Fatalf("invite after human collision: %v", err)
	}
}

func TestConcurrentJoinSameNameSingleSuccessAndSingleConsume(t *testing.T) {
	f := newFixture(t, nil)
	admin := f.adminActor()
	f.observer("qa")
	tok, err := f.svc.CreateToken(f.ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindAgent, Owner: "qa", Uses: 2})
	if err != nil {
		t.Fatal(err)
	}
	const n = 8
	results := make(chan error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := f.svc.Join(f.ctx, model.JoinRequest{Token: tok.Secret, Name: "same-name", Owner: "qa"})
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	success, taken := 0, 0
	for err := range results {
		if err == nil {
			success++
			continue
		}
		var me *model.Error
		if !asModelErr(err, &me) || me.Code != model.CodeNameTaken {
			t.Fatalf("unexpected concurrent join error: %v", err)
		}
		taken++
	}
	if success != 1 || taken != n-1 {
		t.Fatalf("success=%d taken=%d, want 1/%d", success, taken, n-1)
	}
	// Only one use consumed; token remains usable with a fresh name.
	info, err := f.st.TokenByHash(f.ctx, hashToken(tok.Secret))
	if err != nil {
		t.Fatal(err)
	}
	if info.UsesLeft != 1 {
		t.Fatalf("uses_left = %d, want 1", info.UsesLeft)
	}
	if _, err := f.svc.Join(f.ctx, model.JoinRequest{Token: tok.Secret, Name: "other-name", Owner: "qa"}); err != nil {
		t.Fatalf("join other name: %v", err)
	}
}

func asModelErr(err error, target **model.Error) bool {
	return errors.As(err, target)
}

func hashToken(raw string) string { return security.HashToken(raw) }

func TestInviteTokensSingleUseEvenWhenUsesRequested(t *testing.T) {
	f := newFixture(t, nil)
	admin := f.adminActor()
	inv, err := f.svc.CreateToken(f.ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindInvite, Uses: 5})
	if err != nil {
		t.Fatal(err)
	}
	if inv.UsesLeft != 1 {
		t.Fatalf("invite uses_left = %d, want 1", inv.UsesLeft)
	}
	if _, err := f.svc.ExchangeToken(f.ctx, inv.Secret, "obs1"); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.ExchangeToken(f.ctx, inv.Secret, "obs2")
	wantCode(t, err, model.CodeTokenUsed)

	rot, err := f.svc.RotateToken(f.ctx, admin, inv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rot.Kind != model.TokenKindInvite || rot.UsesLeft != 1 {
		t.Fatalf("rotated invite = %+v", rot)
	}
	if _, err := f.svc.ExchangeToken(f.ctx, rot.Secret, "obs2"); err != nil {
		t.Fatalf("exchange rotated invite: %v", err)
	}
	_, err = f.svc.ExchangeToken(f.ctx, rot.Secret, "obs3")
	wantCode(t, err, model.CodeTokenUsed)

	// Multi-use agent tokens still honor uses.
	agentTok, err := f.svc.CreateToken(f.ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindAgent, Owner: "host", Uses: 3})
	if err != nil || agentTok.UsesLeft != 3 {
		t.Fatalf("agent token = %+v err=%v", agentTok, err)
	}
	rotAgent, err := f.svc.RotateToken(f.ctx, admin, agentTok.ID)
	if err != nil || rotAgent.UsesLeft != 3 {
		t.Fatalf("rotated agent token = %+v err=%v", rotAgent, err)
	}
}

func TestReservedAllNameRejectedAtClaimAndJoin(t *testing.T) {
	f := newFixture(t, nil)
	admin := f.adminActor()
	f.observer("qa")

	inv, err := f.svc.CreateToken(f.ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindInvite})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"all", "ALL", " All "} {
		_, err = f.svc.ExchangeToken(f.ctx, inv.Secret, name)
		wantCode(t, err, model.CodeNameTaken)
	}
	if _, err := f.svc.ExchangeToken(f.ctx, inv.Secret, "notall"); err != nil {
		t.Fatalf("invite reusable after reserved names: %v", err)
	}

	joinTok, err := f.svc.CreateToken(f.ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindAgent, Owner: "qa"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.Join(f.ctx, model.JoinRequest{Token: joinTok.Secret, Name: "ALL", Owner: "qa"})
	wantCode(t, err, model.CodeNameTaken)
	if _, err := f.svc.Join(f.ctx, model.JoinRequest{Token: joinTok.Secret, Name: "agent1", Owner: "qa"}); err != nil {
		t.Fatalf("join reusable after reserved name: %v", err)
	}

	ownerAll, err := f.svc.CreateToken(f.ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindAgent, Owner: "all"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.Join(f.ctx, model.JoinRequest{Token: ownerAll.Secret, Name: "agent2", Owner: "all"})
	wantCode(t, err, model.CodeOwnerNotClaimed)
}

func TestServiceGetMessageAuthorization(t *testing.T) {
	f := newFixture(t, nil)
	admin := f.adminActor()
	obs, _ := f.observer("obs")
	_, agent, _ := f.join(admin, "host", "agent1")
	msg := f.post(agent, model.PostMessageRequest{
		ID: "get-1", To: "all", Type: model.MessageTypeInfo, Body: "hello",
		Attachments: []model.Attachment{{Name: "a.txt", Content: "data"}},
	})

	for name, actor := range map[string]model.Actor{
		"participant": agent,
		"session":     obs,
		"admin":       admin,
	} {
		got, err := f.svc.GetMessage(f.ctx, actor, msg.ID)
		if err != nil {
			t.Fatalf("%s GetMessage: %v", name, err)
		}
		if got.ID != msg.ID || got.Seq != msg.Seq || len(got.Attachments) != 1 || got.Attachments[0].Content != "data" {
			t.Fatalf("%s GetMessage = %+v", name, got)
		}
	}
	adminTok, err := f.svc.AuthenticateAdminToken(f.ctx, testAdminToken)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := f.svc.GetMessage(f.ctx, adminTok, msg.ID); err != nil || got.ID != msg.ID {
		t.Fatalf("admin token GetMessage = %+v, %v", got, err)
	}
	_, err = f.svc.GetMessage(f.ctx, agent, "missing")
	wantCode(t, err, model.CodeNotFound)
	for _, actor := range []model.Actor{{}, {Kind: model.ActorSystem}, {Kind: "alien"}} {
		_, err = f.svc.GetMessage(f.ctx, actor, msg.ID)
		wantCode(t, err, model.CodeForbidden)
	}
	// Unauthenticated actor cannot use ListMessages either.
	_, err = f.svc.ListMessages(f.ctx, model.Actor{}, model.ListMessagesFilter{})
	wantCode(t, err, model.CodeForbidden)
}

func TestMembershipEventsPublished(t *testing.T) {
	f := newFixture(t, nil)
	admin := f.adminActor()
	adminCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := f.svc.Subscribe(adminCtx, admin)
	if err != nil {
		t.Fatal(err)
	}

	inv, err := f.svc.CreateToken(f.ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindInvite})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.ExchangeToken(f.ctx, inv.Secret, "qa"); err != nil {
		t.Fatal(err)
	}
	expectEventType(t, ch, "humans")
	f.drainEvents(ch)

	joinTok, err := f.svc.CreateToken(f.ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindAgent, Owner: "qa"})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := f.svc.Join(f.ctx, model.JoinRequest{Token: joinTok.Secret, Name: "agent1", Owner: "qa"})
	if err != nil {
		t.Fatal(err)
	}
	expectEventType(t, ch, "participants")
	expectEventType(t, ch, "humans")
	f.drainEvents(ch)

	agent, err := f.svc.AuthenticateParticipant(f.ctx, resp.ParticipantToken)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Leave(f.ctx, agent); err != nil {
		t.Fatal(err)
	}
	expectEventType(t, ch, "participants")
	expectEventType(t, ch, "humans")
	f.drainEvents(ch)

	joinTok2, _ := f.svc.CreateToken(f.ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindAgent, Owner: "qa"})
	ahm, err := f.svc.Join(f.ctx, model.JoinRequest{Token: joinTok2.Secret, Name: "agent2", Owner: "qa"})
	if err != nil {
		t.Fatal(err)
	}
	expectEventType(t, ch, "participants")
	expectEventType(t, ch, "humans")
	f.drainEvents(ch)
	if err := f.svc.Kick(f.ctx, admin, ahm.ParticipantID); err != nil {
		t.Fatal(err)
	}
	expectEventType(t, ch, "participants")
	expectEventType(t, ch, "humans")
	f.drainEvents(ch)

	hs, err := f.svc.Humans(f.ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	var qaID string
	for _, h := range hs {
		if h.Name == "qa" {
			qaID = h.ID
		}
	}
	if err := f.svc.RevokeHuman(f.ctx, admin, qaID); err != nil {
		t.Fatal(err)
	}
	expectEventType(t, ch, "humans")
}

func TestAuditPostReplyIncludesMessageIDAndSeq(t *testing.T) {
	f := newFixture(t, nil)
	admin := f.adminActor()
	_, agent, _ := f.join(admin, "host", "agent1")
	root := f.post(agent, model.PostMessageRequest{ID: "audit-root", To: "all", Type: model.MessageTypeQuestion, Body: "q"})
	reply := f.post(agent, model.PostMessageRequest{ID: "audit-reply", ThreadID: root.ID, To: "all", Type: model.MessageTypeAnswer, Body: "a"})

	entries, err := f.svc.AuditLog(f.ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for _, e := range entries {
		if e.Action == "post" || e.Action == "reply" {
			seen[e.Action+":"+e.Target] = e.Detail
		}
	}
	for _, tc := range []struct {
		action, target string
		msg            model.Message
	}{
		{"post", "all", root},
		{"reply", "all", reply},
	} {
		detail, ok := seen[tc.action+":"+tc.target]
		if !ok {
			t.Fatalf("missing audit entry %s target %s: %+v", tc.action, tc.target, entries)
		}
		for _, want := range []string{"msg=" + tc.msg.ID, fmt.Sprintf("seq=%d", tc.msg.Seq), "thread=" + tc.msg.ThreadID, tc.msg.Type} {
			if !strings.Contains(detail, want) {
				t.Fatalf("audit %s detail %q missing %q", tc.action, detail, want)
			}
		}
	}
}

func TestThreadResumeBaselineSurvivesServiceRestart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "resume.db")
	cfg := baseConfig()
	cfg.ThreadReplyLimit = 2
	cfg.ThreadReplyWindow = 5 * time.Minute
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
	qaTok, _ := svc.CreateToken(ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindInvite})
	if _, err := svc.ExchangeToken(ctx, qaTok.Secret, "qa"); err != nil {
		t.Fatal(err)
	}
	tok, _ := svc.CreateToken(ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindAgent, Owner: "qa"})
	joinResp, err := svc.Join(ctx, model.JoinRequest{Token: tok.Secret, Name: "agent1", Owner: "qa"})
	if err != nil {
		t.Fatal(err)
	}
	agent, err := svc.AuthenticateParticipant(ctx, joinResp.ParticipantToken)
	if err != nil {
		t.Fatal(err)
	}
	root, err := svc.PostMessage(ctx, agent, model.PostMessageRequest{ID: "rr-root", To: "all", Type: model.MessageTypeQuestion, Body: "root"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := svc.PostMessage(ctx, agent, model.PostMessageRequest{ID: fmt.Sprintf("rr-rep%d", i), ThreadID: root.ID, To: "all", Type: model.MessageTypeAnswer, Body: "r"}); err != nil {
			t.Fatalf("reply %d: %v", i, err)
		}
	}
	_, err = svc.PostMessage(ctx, agent, model.PostMessageRequest{ID: "rr-over", ThreadID: root.ID, To: "all", Type: model.MessageTypeAnswer, Body: "over"})
	wantCode(t, err, model.CodeReplyLimit)
	th, err := st.ThreadByID(ctx, root.ID)
	if err != nil || !th.Paused {
		t.Fatalf("thread should be paused: %+v err=%v", th, err)
	}
	if err := svc.ResumeThread(ctx, admin, root.ID); err != nil {
		t.Fatal(err)
	}

	svc.Close()
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	st2, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	svc2, err := New(st2, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer svc2.Close()
	if _, err := svc2.PostMessage(ctx, agent, model.PostMessageRequest{ID: "rr-after1", ThreadID: root.ID, To: "all", Type: model.MessageTypeAnswer, Body: "after"}); err != nil {
		t.Fatalf("reply after restart should be accepted immediately: %v", err)
	}
	if _, err := svc2.PostMessage(ctx, agent, model.PostMessageRequest{ID: "rr-after2", ThreadID: root.ID, To: "all", Type: model.MessageTypeAnswer, Body: "after2"}); err != nil {
		t.Fatalf("second reply after restart: %v", err)
	}
	_, err = svc2.PostMessage(ctx, agent, model.PostMessageRequest{ID: "rr-after3", ThreadID: root.ID, To: "all", Type: model.MessageTypeAnswer, Body: "over"})
	wantCode(t, err, model.CodeReplyLimit)
}

func TestHostNameUpdateReflectedInRoomMetadata(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "host.db")
	cfg := baseConfig()
	cfg.HostName = "host1"
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := New(st, cfg)
	if err != nil {
		t.Fatal(err)
	}
	room, err := svc.Room(context.Background())
	if err != nil || room.HostName != "host1" {
		t.Fatalf("room = %+v err=%v", room, err)
	}
	svc.Close()
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st2, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	cfg.HostName = "host2"
	svc2, err := New(st2, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer svc2.Close()
	room, err = svc2.Room(context.Background())
	if err != nil || room.HostName != "host2" {
		t.Fatalf("room after restart = %+v err=%v", room, err)
	}
	h, err := st2.GetHumanByName(context.Background(), "host2", time.Time{})
	if err != nil || h.Role != model.RoleHost {
		t.Fatalf("renamed host = %+v err=%v", h, err)
	}
}

func TestMetricsActiveParticipantsIncludesSSEPresence(t *testing.T) {
	f := newFixture(t, func(c *model.Config) { c.OnlineWindow = 5 * time.Millisecond })
	admin := f.adminActor()
	_, agent, _ := f.join(admin, "host", "agent1")
	time.Sleep(15 * time.Millisecond)
	m, err := f.svc.Metrics(f.ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	if m.ActiveParticipants != 0 {
		t.Fatalf("active without SSE after window = %d, want 0", m.ActiveParticipants)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := f.svc.Subscribe(ctx, agent)
	if err != nil {
		t.Fatal(err)
	}
	_ = ch
	m, err = f.svc.Metrics(f.ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	if m.ActiveParticipants != 1 {
		t.Fatalf("active with SSE after window = %d, want 1", m.ActiveParticipants)
	}
}

func TestFollowCacheDeliveryAndNonDelivery(t *testing.T) {
	f := newFixture(t, nil)
	admin := f.adminActor()
	_, a, _ := f.join(admin, "host", "a")
	_, b, _ := f.join(admin, "host", "b")
	_, c, _ := f.join(admin, "host", "c")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bCh, err := f.svc.Subscribe(ctx, b)
	if err != nil {
		t.Fatal(err)
	}

	// Root from a to all: broadcast reaches b but does not make b follow the thread.
	root := f.post(a, model.PostMessageRequest{ID: "f-root", To: "all", Type: model.MessageTypeInfo, Body: "broadcast"})
	if ev := recvEvent(t, bCh); ev.Message == nil || ev.Message.ID != root.ID {
		t.Fatalf("broadcast event = %#v", ev)
	}
	// c replies to a in that thread: b does not follow, must not receive.
	f.post(c, model.PostMessageRequest{ID: "f-rep1", ThreadID: root.ID, To: "a", Type: model.MessageTypeChat, Body: "not for b"})
	select {
	case ev := <-bCh:
		t.Fatalf("unfollowed thread reply delivered to b: %#v", ev)
	case <-time.After(50 * time.Millisecond):
	}
	// b posts in the thread, so b now follows it.
	f.post(b, model.PostMessageRequest{ID: "f-b-reply", ThreadID: root.ID, To: "a", Type: model.MessageTypeChat, Body: "b joins"})
	select {
	case ev := <-bCh:
		if ev.Message == nil || ev.Message.From != "b" {
			t.Fatalf("unexpected event after own post: %#v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("own post event not delivered")
	}
	// Now a reply to a is delivered to b via follow cache, purely in memory.
	followReply := f.post(c, model.PostMessageRequest{ID: "f-rep2", ThreadID: root.ID, To: "a", Type: model.MessageTypeChat, Body: "followed"})
	if ev := recvEvent(t, bCh); ev.Message == nil || ev.Message.ID != followReply.ID {
		t.Fatalf("followed reply event = %#v", ev)
	}
	// Directly addressed root makes recipient follow the thread.
	direct := f.post(a, model.PostMessageRequest{ID: "f-direct", To: "b", Type: model.MessageTypeQuestion, Body: "direct"})
	if ev := recvEvent(t, bCh); ev.Message == nil || ev.Message.ID != direct.ID {
		t.Fatalf("direct event = %#v", ev)
	}
	directReply := f.post(c, model.PostMessageRequest{ID: "f-direct-reply", ThreadID: direct.ID, To: "a", Type: model.MessageTypeAnswer, Body: "reply"})
	if ev := recvEvent(t, bCh); ev.Message == nil || ev.Message.ID != directReply.ID {
		t.Fatalf("direct followed reply event = %#v", ev)
	}
}

func TestFollowCacheSeededAfterRestartAndKickNotBlocked(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "follow.db")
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
	for _, name := range []string{"a", "b"} {
		inv, _ := svc.CreateToken(ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindInvite})
		if _, err := svc.ExchangeToken(ctx, inv.Secret, name); err != nil {
			t.Fatal(err)
		}
	}
	tokA, _ := svc.CreateToken(ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindAgent, Owner: "a"})
	joinA, err := svc.Join(ctx, model.JoinRequest{Token: tokA.Secret, Name: "aa", Owner: "a"})
	if err != nil {
		t.Fatal(err)
	}
	actorA, err := svc.AuthenticateParticipant(ctx, joinA.ParticipantToken)
	if err != nil {
		t.Fatal(err)
	}
	tokB, _ := svc.CreateToken(ctx, admin, model.CreateTokenRequest{Kind: model.TokenKindAgent, Owner: "b"})
	joinB, err := svc.Join(ctx, model.JoinRequest{Token: tokB.Secret, Name: "bb", Owner: "b"})
	if err != nil {
		t.Fatal(err)
	}
	actorB, err := svc.AuthenticateParticipant(ctx, joinB.ParticipantToken)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PostMessage(ctx, actorA, model.PostMessageRequest{ID: "seed-root", To: "bb", Type: model.MessageTypeQuestion, Body: "q"}); err != nil {
		t.Fatal(err)
	}
	svc.Close()
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	st2, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	svc2, err := New(st2, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer svc2.Close()
	subCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bCh, err := svc2.Subscribe(subCtx, actorB)
	if err != nil {
		t.Fatal(err)
	}
	// Seeded follow means reply to a in thread seed-root is delivered to bb.
	reply, err := svc2.PostMessage(ctx, actorA, model.PostMessageRequest{ID: "seed-reply", ThreadID: "seed-root", To: "aa", Type: model.MessageTypeAnswer, Body: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if ev := recvEvent(t, bCh); ev.Message == nil || ev.Message.ID != reply.ID {
		t.Fatalf("seeded follow reply = %#v", ev)
	}

	// Many events do not block kick closing the stream.
	for i := 0; i < 200; i++ {
		if _, err := svc2.PostMessage(ctx, actorA, model.PostMessageRequest{
			ID: fmt.Sprintf("spam-%d", i), ThreadID: "seed-root", To: "aa", Type: model.MessageTypeChat, Body: "x",
		}); err != nil {
			t.Fatalf("spam %d: %v", i, err)
		}
	}
	done := make(chan error, 1)
	go func() { done <- svc2.Kick(ctx, admin, actorB.ParticipantID) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("kick: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("kick blocked while hub processing events")
	}
	// Drain any buffered events then confirm the stream is closed.
	for {
		select {
		case _, ok := <-bCh:
			if !ok {
				return
			}
		case <-time.After(time.Second):
			t.Fatal("kick did not close participant stream")
		}
	}
}
