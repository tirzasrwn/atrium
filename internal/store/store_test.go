package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"atrium/internal/model"
)

func openTest(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "atrium.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st, path
}

func mustNoErr(t *testing.T, err error, what string) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

func TestEnsureRoomSettingsAndRestartPersistence(t *testing.T) {
	ctx := context.Background()
	st, path := openTest(t)

	room, err := st.EnsureRoom(ctx, "host")
	mustNoErr(t, err, "EnsureRoom")
	if room.ID == "" || room.Status != model.RoomStatusActive || room.HostName != "host" || room.CreatedAt.IsZero() {
		t.Fatalf("unexpected room: %+v", room)
	}
	again, err := st.EnsureRoom(ctx, "host")
	mustNoErr(t, err, "EnsureRoom again")
	if again.ID != room.ID {
		t.Fatalf("EnsureRoom changed id: %q != %q", again.ID, room.ID)
	}
	room, err = st.SetRoomStatus(ctx, model.RoomStatusPaused)
	mustNoErr(t, err, "SetRoomStatus")
	if room.Status != model.RoomStatusPaused {
		t.Fatalf("status = %q", room.Status)
	}
	mustNoErr(t, st.SetSetting(ctx, SettingAdminTokenHash, "hash-123"), "SetSetting")
	if _, err := st.GetSetting(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing setting err = %v", err)
	}

	mustNoErr(t, st.Close(), "Close")
	st, err = Open(path)
	mustNoErr(t, err, "Open restart")
	t.Cleanup(func() { _ = st.Close() })

	got, err := st.Room(ctx)
	mustNoErr(t, err, "Room after restart")
	if got.ID != room.ID || got.Status != model.RoomStatusPaused || got.HostName != "host" || !got.CreatedAt.Equal(room.CreatedAt) {
		t.Fatalf("room after restart = %+v, want %+v", got, room)
	}
	gotHash, err := st.GetSetting(ctx, SettingAdminTokenHash)
	mustNoErr(t, err, "GetSetting")
	if gotHash != "hash-123" {
		t.Fatalf("setting = %q", gotHash)
	}
}

func TestNameUniquenessCaseInsensitiveAcrossHumansAndParticipants(t *testing.T) {
	ctx := context.Background()
	st, _ := openTest(t)
	_, err := st.EnsureRoom(ctx, "host")
	mustNoErr(t, err, "EnsureRoom")

	host, err := st.UpsertHostHuman(ctx, "Host")
	mustNoErr(t, err, "UpsertHostHuman")
	if host.Role != model.RoleHost || host.Name != "Host" || host.Agents == nil {
		t.Fatalf("host = %+v", host)
	}
	hostAgain, err := st.UpsertHostHuman(ctx, "host")
	mustNoErr(t, err, "UpsertHostHuman same name")
	if hostAgain.ID != host.ID {
		t.Fatalf("host changed id")
	}

	alice, err := st.CreateHuman(ctx, "Alice", model.RoleObserver)
	mustNoErr(t, err, "CreateHuman")
	if alice.Role != model.RoleObserver {
		t.Fatalf("alice = %+v", alice)
	}
	if _, err := st.CreateHuman(ctx, "alice", model.RoleObserver); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("duplicate human err = %v", err)
	}
	if _, err := st.CreateHuman(ctx, "HOST", model.RoleObserver); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("duplicate host human err = %v", err)
	}
	if _, err := st.CreateParticipant(ctx, "alice", alice.ID, "tok-a"); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("participant taking human name err = %v", err)
	}

	p, err := st.CreateParticipant(ctx, "Agent-A", alice.ID, "tok-1")
	mustNoErr(t, err, "CreateParticipant")
	if p.Owner != "Alice" || p.Name != "Agent-A" || p.Muted || p.Online {
		t.Fatalf("participant = %+v", p)
	}
	if _, err := st.CreateParticipant(ctx, "agent-a", alice.ID, "tok-2"); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("duplicate participant err = %v", err)
	}
	if _, err := st.CreateParticipant(ctx, "host", alice.ID, "tok-3"); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("participant taking host name err = %v", err)
	}
	if _, err := st.CreateHuman(ctx, "AGENT-A", model.RoleObserver); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("human taking participant name err = %v", err)
	}
	if _, err := st.CreateParticipant(ctx, "Agent-B", "missing-human", "tok-4"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing owner err = %v", err)
	}

	byName, err := st.GetHumanByName(ctx, "aLiCe", time.Now())
	mustNoErr(t, err, "GetHumanByName")
	if byName.ID != alice.ID || len(byName.Agents) != 1 || byName.Agents[0] != "Agent-A" {
		t.Fatalf("human by name = %+v", byName)
	}
	humans, err := st.Humans(ctx, time.Now())
	mustNoErr(t, err, "Humans")
	if len(humans) != 2 {
		t.Fatalf("humans len = %d", len(humans))
	}
	if humans[0].ID != host.ID || humans[1].ID != alice.ID {
		t.Fatalf("human order = %+v", humans)
	}
}

func TestSessionsTouchAndRevoke(t *testing.T) {
	ctx := context.Background()
	st, _ := openTest(t)
	_, err := st.EnsureRoom(ctx, "host")
	mustNoErr(t, err, "EnsureRoom")
	human, err := st.CreateHuman(ctx, "Alice", model.RoleObserver)
	mustNoErr(t, err, "CreateHuman")

	s1, err := st.CreateSession(ctx, human.ID, model.SessionObsrv, "hash-s1", "csrf-1")
	mustNoErr(t, err, "CreateSession 1")
	if s1.HumanID != human.ID || s1.Role != model.SessionObsrv || s1.CSRF != "csrf-1" || s1.RevokedAt != nil || s1.LastSeenAt == nil {
		t.Fatalf("session = %+v", s1)
	}
	if _, err := st.CreateSession(ctx, "missing", model.SessionObsrv, "hash-x", "csrf-x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("session missing human err = %v", err)
	}

	before := time.Now().Add(-time.Minute)
	h, err := st.GetHumanByID(ctx, human.ID, before)
	mustNoErr(t, err, "GetHumanByID")
	if !h.Online || h.LastSeenAt == nil {
		t.Fatalf("human should be online from fresh session: %+v", h)
	}
	future := time.Now().Add(time.Hour)
	h, err = st.GetHumanByID(ctx, human.ID, future)
	mustNoErr(t, err, "GetHumanByID future")
	if h.Online {
		t.Fatalf("human should be offline before session activity: %+v", h)
	}

	touchAt := time.Now().Add(2 * time.Hour)
	mustNoErr(t, st.TouchSession(ctx, "hash-s1", touchAt), "TouchSession")
	got, err := st.SessionByHash(ctx, "hash-s1")
	mustNoErr(t, err, "SessionByHash")
	if got.LastSeenAt == nil || got.LastSeenAt.Sub(touchAt).Abs() > time.Millisecond {
		t.Fatalf("touched last_seen = %v, want %v", got.LastSeenAt, touchAt)
	}

	s2, err := st.CreateSession(ctx, human.ID, model.SessionAdmin, "hash-s2", "csrf-2")
	mustNoErr(t, err, "CreateSession 2")
	if s2.Role != model.SessionAdmin {
		t.Fatalf("s2 role = %q", s2.Role)
	}
	mustNoErr(t, st.RevokeSessionsForHuman(ctx, human.ID), "RevokeSessionsForHuman")
	for _, hash := range []string{"hash-s1", "hash-s2"} {
		s, err := st.SessionByHash(ctx, hash)
		mustNoErr(t, err, "SessionByHash revoked")
		if s.RevokedAt == nil {
			t.Fatalf("session %s not revoked: %+v", hash, s)
		}
		if err := st.TouchSession(ctx, hash, time.Now()); !errors.Is(err, ErrNotFound) {
			t.Fatalf("TouchSession revoked err = %v", err)
		}
	}
	h, err = st.GetHumanByID(ctx, human.ID, before)
	mustNoErr(t, err, "GetHumanByID after revoke")
	if h.Online {
		t.Fatalf("human online after all revoked: %+v", h)
	}
	if _, err := st.SessionByHash(ctx, "no-such"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing session err = %v", err)
	}
}

func TestTokensLifecycleSingleUseExpiryRevokeRotate(t *testing.T) {
	ctx := context.Background()
	st, _ := openTest(t)
	future := time.Now().Add(time.Hour)

	tok, err := st.CreateToken(ctx, model.TokenKindAgent, "Alice", "hash-t1", 1, future)
	mustNoErr(t, err, "CreateToken")
	if tok.ID == "" || tok.Kind != model.TokenKindAgent || tok.Owner != "Alice" || tok.UsesLeft != 1 || tok.Revoked || tok.ExpiresAt.IsZero() {
		t.Fatalf("token = %+v", tok)
	}
	if got, err := st.TokenByID(ctx, tok.ID); err != nil || got.ID != tok.ID || got.UsesLeft != 1 {
		t.Fatalf("TokenByID = %+v, %v", got, err)
	}
	if got, err := st.TokenByHash(ctx, "hash-t1"); err != nil || got.ID != tok.ID {
		t.Fatalf("TokenByHash = %+v, %v", got, err)
	}
	if _, err := st.TokenByHash(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing token err = %v", err)
	}

	consumed, err := st.ConsumeToken(ctx, "hash-t1")
	mustNoErr(t, err, "ConsumeToken")
	if consumed.UsesLeft != 0 {
		t.Fatalf("consumed uses = %d", consumed.UsesLeft)
	}
	if _, err := st.ConsumeToken(ctx, "hash-t1"); !errors.Is(err, ErrTokenUsed) {
		t.Fatalf("second consume err = %v", err)
	}

	expired, err := st.CreateToken(ctx, model.TokenKindAgent, "Alice", "hash-exp", 1, time.Now().Add(-time.Second))
	mustNoErr(t, err, "CreateToken expired")
	if _, err := st.ConsumeToken(ctx, "hash-exp"); !errors.Is(err, ErrTokenExpired) {
		t.Fatalf("expired consume err = %v", err)
	}
	_ = expired

	rev, err := st.CreateToken(ctx, model.TokenKindInvite, "", "hash-rev", 1, future)
	mustNoErr(t, err, "CreateToken revoked")
	mustNoErr(t, st.RevokeToken(ctx, rev.ID), "RevokeToken")
	if _, err := st.ConsumeToken(ctx, "hash-rev"); !errors.Is(err, ErrTokenRevoked) {
		t.Fatalf("revoked consume err = %v", err)
	}
	if err := st.RevokeToken(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoke missing err = %v", err)
	}

	all, err := st.ListTokens(ctx)
	mustNoErr(t, err, "ListTokens")
	if len(all) != 3 {
		t.Fatalf("tokens len = %d", len(all))
	}

	old, err := st.CreateToken(ctx, model.TokenKindInvite, "", "hash-old", 1, future)
	mustNoErr(t, err, "CreateToken old")
	rot, err := st.RotateToken(ctx, old.ID, "hash-new", 2, future.Add(time.Hour))
	mustNoErr(t, err, "RotateToken")
	if rot.ID == old.ID || rot.Kind != old.Kind || rot.Owner != old.Owner || rot.UsesLeft != 2 || rot.Revoked {
		t.Fatalf("rotated token = %+v", rot)
	}
	oldInfo, err := st.TokenByID(ctx, old.ID)
	mustNoErr(t, err, "old TokenByID")
	if !oldInfo.Revoked {
		t.Fatalf("old token not revoked: %+v", oldInfo)
	}
	if _, err := st.ConsumeToken(ctx, "hash-old"); !errors.Is(err, ErrTokenRevoked) {
		t.Fatalf("rotate did not disable old token: %v", err)
	}
	if got, err := st.TokenByHash(ctx, "hash-new"); err != nil || got.ID != rot.ID {
		t.Fatalf("new token lookup = %+v, %v", got, err)
	}
	if _, err := st.RotateToken(ctx, "missing", "hash-nope", 1, future); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rotate missing err = %v", err)
	}
	if _, err := st.RotateToken(ctx, old.ID, "hash-nope", 1, future); !errors.Is(err, ErrTokenRevoked) {
		t.Fatalf("rotate revoked err = %v", err)
	}
	atomicOld, err := st.CreateToken(ctx, model.TokenKindInvite, "", "hash-atomic", 1, future)
	mustNoErr(t, err, "CreateToken atomic old")
	if _, err := st.RotateToken(ctx, atomicOld.ID, "hash-t1", 1, future); err == nil {
		t.Fatal("rotate with duplicate hash succeeded")
	}
	stillActive, err := st.TokenByID(ctx, atomicOld.ID)
	mustNoErr(t, err, "atomic old TokenByID")
	if stillActive.Revoked {
		t.Fatalf("failed rotate revoked old token: %+v", stillActive)
	}
	if _, err := st.ConsumeToken(ctx, "hash-atomic"); err != nil {
		t.Fatalf("consume after failed rotate: %v", err)
	}
}

func TestConsumeTokenSingleUseConcurrent(t *testing.T) {
	ctx := context.Background()
	st, _ := openTest(t)
	_, err := st.CreateToken(ctx, model.TokenKindAgent, "owner", "race-hash", 1, time.Now().Add(time.Hour))
	mustNoErr(t, err, "CreateToken")

	var wg sync.WaitGroup
	var mu sync.Mutex
	success, used := 0, 0
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := st.ConsumeToken(ctx, "race-hash")
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				success++
			case errors.Is(err, ErrTokenUsed):
				used++
			default:
				t.Errorf("unexpected consume err: %v", err)
			}
		}()
	}
	wg.Wait()
	if success != 1 || used != 11 {
		t.Fatalf("success=%d used=%d", success, used)
	}
}

func TestParticipantsTouchMuteCursorRevoke(t *testing.T) {
	ctx := context.Background()
	st, _ := openTest(t)
	_, err := st.EnsureRoom(ctx, "host")
	mustNoErr(t, err, "EnsureRoom")
	alice, err := st.CreateHuman(ctx, "Alice", model.RoleObserver)
	mustNoErr(t, err, "CreateHuman")
	p, err := st.CreateParticipant(ctx, "Agent-A", alice.ID, "ptok-hash")
	mustNoErr(t, err, "CreateParticipant")

	got, err := st.ParticipantByTokenHash(ctx, "ptok-hash", time.Now())
	mustNoErr(t, err, "ParticipantByTokenHash")
	if got.ID != p.ID || got.Owner != "Alice" || got.Online {
		t.Fatalf("participant = %+v", got)
	}
	before := time.Now().Add(-time.Minute)
	seen := time.Now().Add(time.Minute)
	mustNoErr(t, st.TouchParticipant(ctx, p.ID, seen), "TouchParticipant")
	got, err = st.ParticipantByID(ctx, p.ID, before)
	mustNoErr(t, err, "ParticipantByID")
	if !got.Online || got.LastSeenAt == nil || got.LastSeenAt.Sub(seen).Abs() > time.Millisecond {
		t.Fatalf("touched participant = %+v", got)
	}
	list, err := st.Participants(ctx, time.Now().Add(time.Hour))
	mustNoErr(t, err, "Participants")
	if len(list) != 1 || list[0].Online {
		t.Fatalf("participants = %+v", list)
	}
	mustNoErr(t, st.SetParticipantMuted(ctx, p.ID, true), "SetParticipantMuted true")
	got, err = st.ParticipantByID(ctx, p.ID, before)
	mustNoErr(t, err, "ParticipantByID muted")
	if !got.Muted {
		t.Fatalf("not muted: %+v", got)
	}
	mustNoErr(t, st.SetParticipantMuted(ctx, p.ID, false), "SetParticipantMuted false")

	cursor, err := st.GetParticipantCursor(ctx, p.ID)
	mustNoErr(t, err, "GetParticipantCursor")
	if cursor != 0 {
		t.Fatalf("initial cursor = %d", cursor)
	}
	cursor, err = st.SetParticipantCursorIf(ctx, p.ID, 5)
	mustNoErr(t, err, "cursor 5")
	if cursor != 5 {
		t.Fatalf("cursor = %d, want 5", cursor)
	}
	cursor, err = st.SetParticipantCursorIf(ctx, p.ID, 3)
	mustNoErr(t, err, "cursor 3")
	if cursor != 5 {
		t.Fatalf("cursor went backwards: %d", cursor)
	}
	cursor, err = st.SetParticipantCursorIf(ctx, p.ID, 7)
	mustNoErr(t, err, "cursor 7")
	if cursor != 7 {
		t.Fatalf("cursor = %d, want 7", cursor)
	}

	mustNoErr(t, st.RevokeParticipant(ctx, p.ID), "RevokeParticipant")
	if _, err := st.ParticipantByID(ctx, p.ID, before); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoked by id err = %v", err)
	}
	if _, err := st.ParticipantByTokenHash(ctx, "ptok-hash", before); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoked by token err = %v", err)
	}
	if err := st.TouchParticipant(ctx, p.ID, time.Now()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("touch revoked err = %v", err)
	}
	if _, err := st.SetParticipantCursorIf(ctx, p.ID, 9); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cursor revoked err = %v", err)
	}
	if err := st.SetParticipantMuted(ctx, p.ID, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("mute revoked err = %v", err)
	}
	list, err = st.Participants(ctx, before)
	mustNoErr(t, err, "Participants after revoke")
	if len(list) != 0 {
		t.Fatalf("revoked participant listed: %+v", list)
	}
}

func TestMessagesIdempotencySeqFiltersThreadsAndReplies(t *testing.T) {
	ctx := context.Background()
	st, _ := openTest(t)
	_, err := st.EnsureRoom(ctx, "host")
	mustNoErr(t, err, "EnsureRoom")
	alice, err := st.CreateHuman(ctx, "Alice", model.RoleObserver)
	mustNoErr(t, err, "CreateHuman")
	pa, err := st.CreateParticipant(ctx, "Agent-A", alice.ID, "tok-a")
	mustNoErr(t, err, "CreateParticipant A")
	pb, err := st.CreateParticipant(ctx, "Agent-B", alice.ID, "tok-b")
	mustNoErr(t, err, "CreateParticipant B")

	t0 := time.Now().UTC().Truncate(time.Second)
	root, created, err := st.InsertMessage(ctx, MessageInput{
		ID: "m1", From: "Agent-A", To: "Agent-B", Type: model.MessageTypeBugReport,
		Body: "bug body", Status: model.StatusOpen,
		Attachments:         []model.Attachment{{Name: "log.txt", Content: "line"}},
		SenderParticipantID: pa.ID, CreatedAt: t0,
	})
	mustNoErr(t, err, "InsertMessage root")
	if !created || root.Seq != 1 || root.ThreadID != "m1" || root.Body != "bug body" ||
		len(root.Attachments) != 1 || root.Attachments[0].Content != "line" || root.Status != model.StatusOpen {
		t.Fatalf("root = %+v created=%v", root, created)
	}

	dup, created, err := st.InsertMessage(ctx, MessageInput{
		ID: "m1", From: "Agent-A", To: "Agent-B", Type: model.MessageTypeChat,
		Body: "changed", CreatedAt: t0.Add(time.Minute),
	})
	mustNoErr(t, err, "InsertMessage duplicate")
	if created || dup.Seq != 1 || dup.Body != "bug body" || dup.Type != model.MessageTypeBugReport || !dup.CreatedAt.Equal(root.CreatedAt) {
		t.Fatalf("duplicate = %+v created=%v", dup, created)
	}

	reply1, created, err := st.InsertMessage(ctx, MessageInput{
		ID: "m2", ThreadID: "m1", From: "Agent-B", To: "Agent-A", Type: model.MessageTypeAnswer,
		Body: "answer", SenderParticipantID: pb.ID, CreatedAt: t0.Add(time.Minute),
	})
	mustNoErr(t, err, "InsertMessage reply1")
	if !created || reply1.Seq != 2 || reply1.ThreadID != "m1" {
		t.Fatalf("reply1 = %+v created=%v", reply1, created)
	}
	reply2, created, err := st.InsertMessage(ctx, MessageInput{
		ID: "m3", ThreadID: "m1", From: "Agent-A", To: "Agent-B", Type: model.MessageTypeChat,
		Body: "follow up", SenderParticipantID: pa.ID, CreatedAt: t0.Add(2 * time.Minute),
	})
	mustNoErr(t, err, "InsertMessage reply2")
	if !created || reply2.Seq != 3 {
		t.Fatalf("reply2 = %+v created=%v", reply2, created)
	}
	root2, created, err := st.InsertMessage(ctx, MessageInput{
		ID: "m4", From: "Agent-A", To: "all", Type: model.MessageTypeInfo,
		Body: "info", SenderParticipantID: pa.ID, CreatedAt: t0.Add(3 * time.Minute),
	})
	mustNoErr(t, err, "InsertMessage root2")
	if !created || root2.Seq != 4 || root2.ThreadID != "m4" || root2.Attachments == nil || len(root2.Attachments) != 0 {
		t.Fatalf("root2 = %+v created=%v", root2, created)
	}
	if _, _, err := st.InsertMessage(ctx, MessageInput{
		ID: "m5", ThreadID: "missing-thread", From: "Agent-A", To: "all", Type: model.MessageTypeChat, Body: "x",
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("reply missing thread err = %v", err)
	}

	gotID, err := st.MessageByID(ctx, "m1")
	mustNoErr(t, err, "MessageByID")
	if gotID.Seq != 1 || gotID.Attachments[0].Name != "log.txt" {
		t.Fatalf("MessageByID = %+v", gotID)
	}
	gotSeq, err := st.MessageBySeq(ctx, 3)
	mustNoErr(t, err, "MessageBySeq")
	if gotSeq.ID != "m3" {
		t.Fatalf("MessageBySeq = %+v", gotSeq)
	}
	if _, err := st.MessageByID(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing message err = %v", err)
	}
	if _, err := st.MessageBySeq(ctx, 99); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing seq err = %v", err)
	}

	all, err := st.ListMessages(ctx, model.ListMessagesFilter{})
	mustNoErr(t, err, "ListMessages all")
	assertSeqOrder(t, all, []int64{1, 2, 3, 4})
	threadMsgs, err := st.ListMessages(ctx, model.ListMessagesFilter{ThreadID: "m1"})
	mustNoErr(t, err, "ListMessages thread")
	assertSeqOrder(t, threadMsgs, []int64{1, 2, 3})
	byFrom, err := st.ListMessages(ctx, model.ListMessagesFilter{From: "Agent-B"})
	mustNoErr(t, err, "ListMessages from")
	assertSeqOrder(t, byFrom, []int64{2})
	byTo, err := st.ListMessages(ctx, model.ListMessagesFilter{To: "all"})
	mustNoErr(t, err, "ListMessages to")
	assertSeqOrder(t, byTo, []int64{4})
	byType, err := st.ListMessages(ctx, model.ListMessagesFilter{Type: model.MessageTypeAnswer})
	mustNoErr(t, err, "ListMessages type")
	assertSeqOrder(t, byType, []int64{2})
	since, err := st.ListMessages(ctx, model.ListMessagesFilter{Since: 1})
	mustNoErr(t, err, "ListMessages since")
	assertSeqOrder(t, since, []int64{2, 3, 4})
	limited, err := st.ListMessages(ctx, model.ListMessagesFilter{Limit: 2})
	mustNoErr(t, err, "ListMessages limit")
	assertSeqOrder(t, limited, []int64{1, 2})
	combo, err := st.ListMessages(ctx, model.ListMessagesFilter{ThreadID: "m1", Since: 1, Limit: 1})
	mustNoErr(t, err, "ListMessages combo")
	assertSeqOrder(t, combo, []int64{2})

	threads, err := st.Threads(ctx)
	mustNoErr(t, err, "Threads")
	if len(threads) != 2 || threads[0].ID != "m1" || threads[1].ID != "m4" || threads[0].Paused {
		t.Fatalf("threads = %+v", threads)
	}
	th, err := st.PauseThread(ctx, "m1")
	mustNoErr(t, err, "PauseThread")
	if !th.Paused || th.PausedAt == nil {
		t.Fatalf("paused thread = %+v", th)
	}
	gotThread, err := st.ThreadByID(ctx, "m1")
	mustNoErr(t, err, "ThreadByID")
	if !gotThread.Paused || gotThread.PausedAt == nil {
		t.Fatalf("ThreadByID = %+v", gotThread)
	}
	th, err = st.ResumeThread(ctx, "m1")
	mustNoErr(t, err, "ResumeThread")
	if th.Paused || th.PausedAt != nil {
		t.Fatalf("resumed thread = %+v", th)
	}
	if _, err := st.PauseThread(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("pause missing err = %v", err)
	}
	if _, err := st.ResumeThread(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("resume missing err = %v", err)
	}
	if _, err := st.ThreadByID(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("thread by missing err = %v", err)
	}

	// t0 root, reply1 at +1m, reply2 at +2m
	count, err := st.CountRepliesSince(ctx, "m1", t0.Add(90*time.Second))
	mustNoErr(t, err, "CountRepliesSince 90s")
	if count != 1 {
		t.Fatalf("replies since 90s = %d, want 1", count)
	}
	count, err = st.CountRepliesSince(ctx, "m1", t0.Add(-time.Minute))
	mustNoErr(t, err, "CountRepliesSince all")
	if count != 2 {
		t.Fatalf("replies all = %d, want 2 (root excluded)", count)
	}

	updated, err := st.UpdateMessageStatus(ctx, "m1", model.StatusAcknowledged)
	mustNoErr(t, err, "UpdateMessageStatus")
	if updated.Status != model.StatusAcknowledged || updated.ID != "m1" {
		t.Fatalf("updated = %+v", updated)
	}
	if _, err := st.UpdateMessageStatus(ctx, "missing", model.StatusResolved); !errors.Is(err, ErrNotFound) {
		t.Fatalf("status missing err = %v", err)
	}
}

func assertSeqOrder(t *testing.T, msgs []model.Message, want []int64) {
	t.Helper()
	if len(msgs) != len(want) {
		t.Fatalf("got %d messages, want %d: %+v", len(msgs), len(want), msgs)
	}
	for i, w := range want {
		if msgs[i].Seq != w {
			t.Fatalf("msg[%d].Seq = %d, want %d", i, msgs[i].Seq, w)
		}
	}
}

func TestOpenConfiguresPragmasAndMigrations(t *testing.T) {
	st, _ := openTest(t)
	var foreignKeys int
	mustNoErr(t, st.db.QueryRow(`PRAGMA foreign_keys`).Scan(&foreignKeys), "PRAGMA foreign_keys")
	if foreignKeys != 1 {
		t.Fatalf("foreign_keys = %d, want 1", foreignKeys)
	}
	var journalMode string
	mustNoErr(t, st.db.QueryRow(`PRAGMA journal_mode`).Scan(&journalMode), "PRAGMA journal_mode")
	if journalMode != "wal" {
		t.Fatalf("journal_mode = %q, want wal", journalMode)
	}
	var busyTimeout int
	mustNoErr(t, st.db.QueryRow(`PRAGMA busy_timeout`).Scan(&busyTimeout), "PRAGMA busy_timeout")
	if busyTimeout != 5000 {
		t.Fatalf("busy_timeout = %d, want 5000", busyTimeout)
	}
	if stats := st.db.Stats(); stats.MaxOpenConnections != 1 {
		t.Fatalf("MaxOpenConnections = %d, want 1", stats.MaxOpenConnections)
	}
	var count int
	mustNoErr(t, st.db.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&count), "schema_migrations count")
	if count != 2 {
		t.Fatalf("migration count = %d, want 2", count)
	}
	var version string
	mustNoErr(t, st.db.QueryRow(`SELECT version FROM schema_migrations ORDER BY version LIMIT 1`).Scan(&version), "schema_migrations")
	if version != "0001_init.sql" {
		t.Fatalf("migration version = %q", version)
	}
}

func TestAuditAndMetrics(t *testing.T) {
	ctx := context.Background()
	st, path := openTest(t)
	_, err := st.EnsureRoom(ctx, "host")
	mustNoErr(t, err, "EnsureRoom")
	host, err := st.UpsertHostHuman(ctx, "host")
	mustNoErr(t, err, "UpsertHostHuman")
	_, err = st.CreateSession(ctx, host.ID, model.SessionAdmin, "admin-hash", "csrf-admin")
	mustNoErr(t, err, "CreateSession")

	a1, err := st.InsertAudit(ctx, model.AuditEntry{ActorKind: model.ActorAdminToken, Actor: "host", Action: "room.pause", Target: "room"})
	mustNoErr(t, err, "InsertAudit 1")
	if a1.ID == 0 || a1.CreatedAt.IsZero() {
		t.Fatalf("audit = %+v", a1)
	}
	a2, err := st.InsertAudit(ctx, model.AuditEntry{ActorKind: model.ActorSystem, Actor: "system", Action: "thread.paused", Detail: "limit"})
	mustNoErr(t, err, "InsertAudit 2")
	if a2.ID <= a1.ID {
		t.Fatalf("audit ids not increasing: %d, %d", a1.ID, a2.ID)
	}
	audit, err := st.AuditLog(ctx)
	mustNoErr(t, err, "AuditLog")
	if len(audit) != 2 || audit[0].Action != "room.pause" || audit[1].Detail != "limit" {
		t.Fatalf("audit log = %+v", audit)
	}

	alice, err := st.CreateHuman(ctx, "Alice", model.RoleObserver)
	mustNoErr(t, err, "CreateHuman")
	p, err := st.CreateParticipant(ctx, "Agent-A", alice.ID, "ptok")
	mustNoErr(t, err, "CreateParticipant")
	mustNoErr(t, st.TouchParticipant(ctx, p.ID, time.Now()), "TouchParticipant")
	_, _, err = st.InsertMessage(ctx, MessageInput{ID: "m1", From: "Agent-A", To: "all", Type: model.MessageTypeChat, Body: "hi"})
	mustNoErr(t, err, "InsertMessage")

	m, err := st.Metrics(ctx, time.Now().Add(-time.Minute))
	mustNoErr(t, err, "Metrics")
	if m.Messages != 1 || m.Participants != 1 || m.ActiveParticipants != 1 || m.Humans != 2 || m.Threads != 1 {
		t.Fatalf("metrics = %+v", m)
	}
	m, err = st.Metrics(ctx, time.Now().Add(time.Hour))
	mustNoErr(t, err, "Metrics future")
	if m.ActiveParticipants != 0 {
		t.Fatalf("future active = %d", m.ActiveParticipants)
	}
	mustNoErr(t, st.RevokeParticipant(ctx, p.ID), "RevokeParticipant")
	m, err = st.Metrics(ctx, time.Now().Add(-time.Minute))
	mustNoErr(t, err, "Metrics after revoke")
	if m.Participants != 0 || m.ActiveParticipants != 0 {
		t.Fatalf("metrics after revoke = %+v", m)
	}

	mustNoErr(t, st.Close(), "Close")
	st, err = Open(path)
	mustNoErr(t, err, "Open restart")
	t.Cleanup(func() { _ = st.Close() })
	audit, err = st.AuditLog(ctx)
	mustNoErr(t, err, "AuditLog restart")
	if len(audit) != 2 || audit[0].Action != "room.pause" {
		t.Fatalf("audit after restart = %+v", audit)
	}
	m, err = st.Metrics(ctx, time.Now().Add(-time.Minute))
	mustNoErr(t, err, "Metrics restart")
	if m.Messages != 1 || m.Participants != 0 || m.Humans != 2 || m.Threads != 1 {
		t.Fatalf("metrics after restart = %+v", m)
	}
}

func TestMessageSeqPersistsAcrossRestart(t *testing.T) {
	ctx := context.Background()
	st, path := openTest(t)
	room, err := st.EnsureRoom(ctx, "host")
	mustNoErr(t, err, "EnsureRoom")
	_, created, err := st.InsertMessage(ctx, MessageInput{ID: "a", From: "h", To: "all", Type: model.MessageTypeChat, Body: "one"})
	mustNoErr(t, err, "insert a")
	if !created {
		t.Fatal("a not created")
	}
	mustNoErr(t, st.Close(), "Close")
	st, err = Open(path)
	mustNoErr(t, err, "Open restart")
	t.Cleanup(func() { _ = st.Close() })
	gotRoom, err := st.EnsureRoom(ctx, "host")
	mustNoErr(t, err, "EnsureRoom restart")
	if gotRoom.ID != room.ID {
		t.Fatalf("room id changed: %q != %q", gotRoom.ID, room.ID)
	}
	dup, created, err := st.InsertMessage(ctx, MessageInput{ID: "a", From: "h", To: "all", Type: model.MessageTypeChat, Body: "dup"})
	mustNoErr(t, err, "insert a restart")
	if created || dup.Seq != 1 || dup.Body != "one" {
		t.Fatalf("dup after restart = %+v created=%v", dup, created)
	}
	next, created, err := st.InsertMessage(ctx, MessageInput{ID: "b", From: "h", To: "all", Type: model.MessageTypeChat, Body: "two"})
	mustNoErr(t, err, "insert b restart")
	if !created || next.Seq != 2 {
		t.Fatalf("next seq = %+v created=%v", next, created)
	}
}

func TestListMessagesDescOrderWithFiltersSinceAndLimit(t *testing.T) {
	ctx := context.Background()
	st, _ := openTest(t)
	_, err := st.EnsureRoom(ctx, "host")
	mustNoErr(t, err, "EnsureRoom")
	t0 := time.Now().UTC()
	for i := 1; i <= 4; i++ {
		threadID := ""
		if i == 2 || i == 3 {
			threadID = "desc-1"
		}
		_, _, err := st.InsertMessage(ctx, MessageInput{
			ID: fmt.Sprintf("desc-%d", i), ThreadID: threadID, From: "a", To: "all",
			Type: model.MessageTypeChat, Body: "m", CreatedAt: t0.Add(time.Duration(i) * time.Second),
		})
		mustNoErr(t, err, fmt.Sprintf("InsertMessage %d", i))
	}
	desc, err := st.ListMessages(ctx, model.ListMessagesFilter{Desc: true})
	mustNoErr(t, err, "ListMessages desc")
	assertSeqOrder(t, desc, []int64{4, 3, 2, 1})
	descSince, err := st.ListMessages(ctx, model.ListMessagesFilter{Desc: true, Since: 2})
	mustNoErr(t, err, "ListMessages desc since")
	assertSeqOrder(t, descSince, []int64{4, 3})
	descBefore, err := st.ListMessages(ctx, model.ListMessagesFilter{Desc: true, Before: 3, Limit: 2})
	mustNoErr(t, err, "ListMessages desc before limit")
	assertSeqOrder(t, descBefore, []int64{2, 1})
	descWindow, err := st.ListMessages(ctx, model.ListMessagesFilter{Desc: true, Since: 1, Before: 4})
	mustNoErr(t, err, "ListMessages desc before window")
	assertSeqOrder(t, descWindow, []int64{3, 2})
	descLimit, err := st.ListMessages(ctx, model.ListMessagesFilter{Desc: true, Limit: 2})
	mustNoErr(t, err, "ListMessages desc limit")
	assertSeqOrder(t, descLimit, []int64{4, 3})
	descThread, err := st.ListMessages(ctx, model.ListMessagesFilter{Desc: true, ThreadID: "desc-1"})
	mustNoErr(t, err, "ListMessages desc thread")
	assertSeqOrder(t, descThread, []int64{3, 2, 1})
	asc, err := st.ListMessages(ctx, model.ListMessagesFilter{Limit: 2})
	mustNoErr(t, err, "ListMessages asc default")
	assertSeqOrder(t, asc, []int64{1, 2})
}

func TestNameTakenIncludesRevokedAndReservesAll(t *testing.T) {
	ctx := context.Background()
	st, _ := openTest(t)
	_, err := st.EnsureRoom(ctx, "host")
	mustNoErr(t, err, "EnsureRoom")
	_, err = st.UpsertHostHuman(ctx, "host")
	mustNoErr(t, err, "UpsertHostHuman")
	alice, err := st.CreateHuman(ctx, "Alice", model.RoleObserver)
	mustNoErr(t, err, "CreateHuman")
	agent, err := st.CreateParticipant(ctx, "Agent-A", alice.ID, "tok-a")
	mustNoErr(t, err, "CreateParticipant")
	mustNoErr(t, st.RevokeParticipant(ctx, agent.ID), "RevokeParticipant")

	for _, name := range []string{"alice", "HOST", "agent-a", "AGENT-A", "all", "ALL", " all "} {
		taken, err := st.NameTaken(ctx, name)
		mustNoErr(t, err, "NameTaken "+name)
		if !taken {
			t.Fatalf("NameTaken(%q) = false, want true", name)
		}
	}
	taken, err := st.NameTaken(ctx, "nobody")
	mustNoErr(t, err, "NameTaken nobody")
	if taken {
		t.Fatal("NameTaken(nobody) = true")
	}
	if _, err := st.CreateHuman(ctx, "all", model.RoleObserver); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("CreateHuman all err = %v", err)
	}
	if _, err := st.CreateParticipant(ctx, "ALL", alice.ID, "tok-all"); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("CreateParticipant all err = %v", err)
	}
	if _, err := st.UpsertHostHuman(ctx, "ALl"); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("UpsertHostHuman all err = %v", err)
	}
}

func TestResumeThreadBaselinePersistsAcrossRestart(t *testing.T) {
	ctx := context.Background()
	st, path := openTest(t)
	_, err := st.EnsureRoom(ctx, "host")
	mustNoErr(t, err, "EnsureRoom")
	t0 := time.Now().UTC()
	_, _, err = st.InsertMessage(ctx, MessageInput{
		ID: "rb-root", From: "a", To: "b", Type: model.MessageTypeQuestion, Body: "root",
		CreatedAt: t0.Add(-2 * time.Minute),
	})
	mustNoErr(t, err, "InsertMessage root")
	_, _, err = st.InsertMessage(ctx, MessageInput{
		ID: "rb-old", ThreadID: "rb-root", From: "b", To: "a", Type: model.MessageTypeAnswer, Body: "old",
		CreatedAt: t0.Add(-time.Minute),
	})
	mustNoErr(t, err, "InsertMessage old reply")
	count, err := st.CountRepliesSince(ctx, "rb-root", t0.Add(-time.Hour))
	mustNoErr(t, err, "CountRepliesSince before resume")
	if count != 1 {
		t.Fatalf("replies before resume = %d, want 1", count)
	}
	if _, err := st.PauseThread(ctx, "rb-root"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResumeThread(ctx, "rb-root"); err != nil {
		t.Fatal(err)
	}
	count, err = st.CountRepliesSince(ctx, "rb-root", t0.Add(-time.Hour))
	mustNoErr(t, err, "CountRepliesSince after resume")
	if count != 0 {
		t.Fatalf("replies after resume = %d, want 0 (old replies excluded by baseline)", count)
	}
	_, _, err = st.InsertMessage(ctx, MessageInput{
		ID: "rb-new", ThreadID: "rb-root", From: "b", To: "a", Type: model.MessageTypeAnswer, Body: "new",
		CreatedAt: time.Now().Add(time.Second),
	})
	mustNoErr(t, err, "InsertMessage new reply")
	count, err = st.CountRepliesSince(ctx, "rb-root", t0.Add(-time.Hour))
	mustNoErr(t, err, "CountRepliesSince new reply")
	if count != 1 {
		t.Fatalf("replies after new reply = %d, want 1", count)
	}

	mustNoErr(t, st.Close(), "Close")
	st, err = Open(path)
	mustNoErr(t, err, "Open restart")
	t.Cleanup(func() { _ = st.Close() })
	count, err = st.CountRepliesSince(ctx, "rb-root", t0.Add(-time.Hour))
	mustNoErr(t, err, "CountRepliesSince after restart")
	if count != 1 {
		t.Fatalf("replies after restart = %d, want 1 (baseline persisted)", count)
	}
}

func TestUpsertHostHumanUpdatesRoomHostName(t *testing.T) {
	ctx := context.Background()
	st, path := openTest(t)
	room, err := st.EnsureRoom(ctx, "host")
	mustNoErr(t, err, "EnsureRoom")
	if _, err := st.UpsertHostHuman(ctx, "host"); err != nil {
		t.Fatal(err)
	}
	renamed, err := st.UpsertHostHuman(ctx, "newhost")
	mustNoErr(t, err, "UpsertHostHuman rename")
	if renamed.Name != "newhost" || renamed.Role != model.RoleHost {
		t.Fatalf("renamed host = %+v", renamed)
	}
	got, err := st.Room(ctx)
	mustNoErr(t, err, "Room")
	if got.ID != room.ID || got.HostName != "newhost" {
		t.Fatalf("room after host rename = %+v, want host_name newhost", got)
	}
	again, err := st.EnsureRoom(ctx, "newhost")
	mustNoErr(t, err, "EnsureRoom newhost")
	if again.ID != room.ID || again.HostName != "newhost" {
		t.Fatalf("EnsureRoom newhost = %+v", again)
	}
	mustNoErr(t, st.Close(), "Close")
	st, err = Open(path)
	mustNoErr(t, err, "Open restart")
	t.Cleanup(func() { _ = st.Close() })
	got, err = st.Room(ctx)
	mustNoErr(t, err, "Room restart")
	if got.HostName != "newhost" {
		t.Fatalf("room host_name after restart = %q", got.HostName)
	}
	ensured, err := st.EnsureRoom(ctx, "changed")
	mustNoErr(t, err, "EnsureRoom changed")
	if ensured.HostName != "changed" {
		t.Fatalf("EnsureRoom changed host_name = %q", ensured.HostName)
	}
}
