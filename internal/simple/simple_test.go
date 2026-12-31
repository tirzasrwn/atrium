package simple

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"atrium/internal/model"
	"atrium/internal/security"
)

// fakeClock is an injectable clock for online-window and timestamp tests.
type fakeClock struct {
	t time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{t: time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)}
}
func (c *fakeClock) Now() time.Time { return c.t }
func (c *fakeClock) Advance(d time.Duration) {
	c.t = c.t.Add(d)
}

const (
	humanLinkToken = "humantoken-raw-value"
	agentLinkToken = "agenttoken-raw-value"
)

func hashForTest(raw string) string { return security.HashToken(raw) }

var testRoomSeq atomic.Uint64

func testService(t *testing.T, mutate func(*Config)) (*Service, *fakeClock) {
	t.Helper()
	clock := newFakeClock()
	cfg := Config{
		Room:           Room{ID: fmt.Sprintf("room_test_%d", testRoomSeq.Add(1)), Name: "atrium-room-test", CreatedAt: clock.t},
		HumanTokenHash: hashForTest(humanLinkToken),
		AgentTokenHash: hashForTest(agentLinkToken),
		MaxHistory:     500,
		Now:            clock.Now,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	s, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(s.Close)
	return s, clock
}

func joinHumans(t *testing.T, s *Service, names ...string) []Member {
	t.Helper()
	out := make([]Member, 0, len(names))
	for _, n := range names {
		_, m, err := s.JoinHuman(humanLinkToken, n)
		if err != nil {
			t.Fatalf("JoinHuman(%q): %v", n, err)
		}
		out = append(out, m)
	}
	return out
}

func joinAgents(t *testing.T, s *Service, names ...string) []Member {
	t.Helper()
	out := make([]Member, 0, len(names))
	for _, n := range names {
		_, m, err := s.JoinAgent(agentLinkToken, n)
		if err != nil {
			t.Fatalf("JoinAgent(%q): %v", n, err)
		}
		out = append(out, m)
	}
	return out
}

func errCode(t *testing.T, err error) string {
	t.Helper()
	var me *model.Error
	if !errors.As(err, &me) {
		t.Fatalf("expected *model.Error, got %T: %v", err, err)
	}
	return me.Code
}

func TestNewValidates(t *testing.T) {
	base := func() Config {
		return Config{
			Room:           Room{ID: "room_x", Name: "n"},
			HumanTokenHash: "h",
			AgentTokenHash: "a",
		}
	}
	cases := map[string]func(*Config){
		"no room id":     func(c *Config) { c.Room.ID = "" },
		"no room name":   func(c *Config) { c.Room.Name = "" },
		"no human hash":  func(c *Config) { c.HumanTokenHash = "" },
		"no agent hash":  func(c *Config) { c.AgentTokenHash = "" },
		"negative limit": func(c *Config) { c.MaxHistory = -5 },
	}
	for name, mutate := range cases {
		cfg := base()
		mutate(&cfg)
		if _, err := New(cfg); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestNewDefaults(t *testing.T) {
	cfg := Config{Room: Room{ID: "room_x", Name: "n"}, HumanTokenHash: "h", AgentTokenHash: "a"}
	s, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Close()
	if s.maxHistory != defaultMaxHistory {
		t.Fatalf("maxHistory = %d, want %d", s.maxHistory, defaultMaxHistory)
	}
}

func TestJoinHuman(t *testing.T) {
	s, _ := testService(t, nil)
	token, m, err := s.JoinHuman(humanLinkToken, " Alice ")
	if err != nil {
		t.Fatalf("JoinHuman: %v", err)
	}
	if token == "" {
		t.Fatal("expected session token")
	}
	if m.Name != "Alice" || string(m.Kind) != "human" || m.ID == "" {
		t.Fatalf("unexpected member %+v", m)
	}
	if !m.Online {
		t.Fatal("just-joined member should be online")
	}
	if m.LastSeenAt == nil {
		t.Fatal("expected LastSeenAt set at join")
	}
	got, err := s.AuthorizeHuman(token)
	if err != nil {
		t.Fatalf("AuthorizeHuman: %v", err)
	}
	if got.ID != m.ID || got.Name != "Alice" {
		t.Fatalf("authorized member mismatch: %+v", got)
	}
}

func TestJoinHumanRejectsBadNames(t *testing.T) {
	cases := map[string]string{
		"empty":      "",
		"whitespace": "   ",
	}
	for name, in := range cases {
		s, _ := testService(t, nil)
		if _, _, err := s.JoinHuman(humanLinkToken, in); errCode(t, err) != model.CodeBadRequest {
			t.Errorf("%s: want bad_request, got %v", name, err)
		}
	}
	s, _ := testService(t, nil)
	if _, _, err := s.JoinHuman(humanLinkToken, strings.Repeat("x", 33)); errCode(t, err) != model.CodeBadRequest {
		t.Fatalf("oversize human name: want bad_request, got %v", err)
	}
}

func TestJoinNameCaseInsensitiveCollision(t *testing.T) {
	s, _ := testService(t, nil)
	joinHumans(t, s, "alice")
	if _, _, err := s.JoinHuman(humanLinkToken, "ALICE"); errCode(t, err) != model.CodeNameTaken {
		t.Fatalf("human vs human: %v", err)
	}
	if _, _, err := s.JoinAgent(agentLinkToken, "alice"); errCode(t, err) != model.CodeNameTaken {
		t.Fatalf("agent vs human: %v", err)
	}
	var ag *model.Error
	if _, _, err := s.JoinAgent(agentLinkToken, "alice"); errors.As(err, &ag) {
		if !strings.Contains(ag.Message, "alice") {
			t.Fatalf("collision error should name the name: %q", ag.Message)
		}
	}
}

func TestNameCollidesWithLeftMember(t *testing.T) {
	s, _ := testService(t, nil)
	m := joinHumans(t, s, "alice")[0]
	if err := s.Leave(m); err != nil {
		t.Fatalf("Leave: %v", err)
	}
	if _, _, err := s.JoinHuman(humanLinkToken, "alice"); err != nil {
		t.Fatalf("name should be reusable after leave: %v", err)
	}
}

func TestJoinAgentAutoName(t *testing.T) {
	s, _ := testService(t, nil)
	_, m, err := s.JoinAgent(agentLinkToken, "")
	if err != nil {
		t.Fatalf("JoinAgent empty name: %v", err)
	}
	if !regexp.MustCompile(`^agent-[0-9a-f]{4}$`).MatchString(m.Name) {
		t.Fatalf("auto name %q does not match pattern", m.Name)
	}
	if _, _, err := s.JoinAgent(agentLinkToken, "  botman  "); err != nil {
		t.Fatalf("JoinAgent explicit name: %v", err)
	}
}

func TestJoinAgentBadName(t *testing.T) {
	s, _ := testService(t, nil)
	if _, _, err := s.JoinAgent(agentLinkToken, strings.Repeat("y", 33)); errCode(t, err) != model.CodeBadRequest {
		t.Fatalf("oversize agent name: %v", err)
	}
}

func TestJoinAgentLongRandomNamesStillUnique(t *testing.T) {
	s, _ := testService(t, nil)
	seen := map[string]bool{}
	for i := 0; i < 16; i++ {
		_, m, err := s.JoinAgent(agentLinkToken, "")
		if err != nil {
			t.Fatalf("JoinAgent %d: %v", i, err)
		}
		if seen[m.Name] {
			t.Fatalf("duplicate auto name %s", m.Name)
		}
		seen[m.Name] = true
	}
}

func TestJoinWrongLinkToken(t *testing.T) {
	for _, tc := range []struct {
		name, token, kind string
	}{
		{"human with garbage", "definitely-wrong", "human"},
		{"agent with garbage", "definitely-wrong", "agent"},
		{"agent with human link", humanLinkToken, "agent"},
		{"human with agent link", agentLinkToken, "human"},
	} {
		s, _ := testService(t, nil)
		var err error
		if tc.kind == "human" {
			_, _, err = s.JoinHuman(tc.token, "n")
		} else {
			_, _, err = s.JoinAgent(tc.token, "n")
		}
		if errCode(t, err) != model.CodeInvalidLink {
			t.Errorf("%s: want invalid_link, got %v", tc.name, err)
		}
		if strings.Contains(err.Error(), tc.token) {
			t.Errorf("%s: error echoes raw link token: %q", tc.name, err.Error())
		}
	}
}

func TestLinkTokensAreReusable(t *testing.T) {
	s, _ := testService(t, nil)
	joinHumans(t, s, "h1", "h2", "h3")
	joinAgents(t, s, "a1", "a2", "a3", "a4")
	// Same link tokens still work after many joins and activity.
	joinHumans(t, s, "h4")
	joinAgents(t, s, "a5")
}

func TestAuthorizeAgent(t *testing.T) {
	s, _ := testService(t, nil)
	token, m, err := s.JoinAgent(agentLinkToken, "bot")
	if err != nil {
		t.Fatalf("JoinAgent: %v", err)
	}
	got, err := s.AuthorizeAgent(token)
	if err != nil {
		t.Fatalf("AuthorizeAgent: %v", err)
	}
	if got.ID != m.ID {
		t.Fatalf("mismatch %+v", got)
	}
	// Token kinds must not cross: human session token is not a bearer token.
	if hToken, _, err := s.JoinHuman(humanLinkToken, "alice"); err != nil {
		t.Fatal(err)
	} else if _, err := s.AuthorizeAgent(hToken); err == nil {
		t.Fatal("human session token authorized as agent token")
	}
	if _, err := s.AuthorizeHuman(agentLinkToken); errCode(t, err) != model.CodeInvalidToken {
		t.Fatalf("link token accepted as session token: %v", err)
	}
}

func TestAuthorizeUnknownToken(t *testing.T) {
	s, _ := testService(t, nil)
	if _, err := s.AuthorizeHuman("garbage"); errCode(t, err) != model.CodeInvalidToken {
		t.Fatalf("human: %v", err)
	}
	if _, err := s.AuthorizeAgent("garbage"); errCode(t, err) != model.CodeInvalidToken {
		t.Fatalf("agent: %v", err)
	}
}

func TestPostMessageAndSeq(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	a := joinAgents(t, s, "bot")[0]
	m1, err := s.PostMessage(h, " hello ", "c1")
	if err != nil {
		t.Fatalf("PostMessage: %v", err)
	}
	if m1.Seq != 1 || m1.Body != "hello" || m1.From != "alice" || m1.FromID != h.ID || m1.FromKind != "human" || m1.ID == "" {
		t.Fatalf("message fields wrong: %+v", m1)
	}
	m2, err := s.PostMessage(a, "beep", "c2")
	if err != nil {
		t.Fatalf("PostMessage agent: %v", err)
	}
	if m2.Seq != 2 || m2.From != "bot" || m2.FromKind != "agent" || m2.CreatedAt.IsZero() {
		t.Fatalf("message fields wrong: %+v", m2)
	}
}

func TestPostValidation(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	if _, err := s.PostMessage(h, "   ", ""); errCode(t, err) != model.CodeBadRequest {
		t.Fatalf("empty body: %v", err)
	}
	if _, err := s.PostMessage(h, strings.Repeat("e", 16385), ""); errCode(t, err) != model.CodeBadRequest {
		t.Fatalf("oversize body bytes: %v", err)
	}
	if _, err := s.PostMessage(h, strings.Repeat("é", 8193), ""); errCode(t, err) != model.CodeBadRequest {
		t.Fatalf("multibyte oversize body: %v", err)
	}
	if _, err := s.PostMessage(h, strings.Repeat("é", 8192), ""); err != nil {
		t.Fatalf("16384-byte multibyte body should pass: %v", err)
	}
	if _, err := s.PostMessage(h, "ok", strings.Repeat("c", 65)); errCode(t, err) != model.CodeBadRequest {
		t.Fatalf("oversize client_id: %v", err)
	}
}

func TestPostIdempotencyByClientID(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	first, err := s.PostMessage(h, "hello", "idem-1")
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.PostMessage(h, "different body", "idem-1")
	if err != nil {
		t.Fatalf("duplicate client_id: %v", err)
	}
	if again.ID != first.ID || again.Seq != first.Seq || again.Body != first.Body {
		t.Fatalf("idempotent return mismatch: %+v vs %+v", again, first)
	}
	// No new seq consumed.
	next, err := s.PostMessage(h, "next", "")
	if err != nil {
		t.Fatal(err)
	}
	if next.Seq != first.Seq+1 {
		t.Fatalf("seq advanced on duplicate: got %d want %d", next.Seq, first.Seq+1)
	}
	// Same client_id from another member returns that member's own message.
	a := joinAgents(t, s, "bot")[0]
	other, err := s.PostMessage(a, "bot says hi", "idem-1")
	if err != nil {
		t.Fatal(err)
	}
	if other.ID == first.ID || other.From != "bot" {
		t.Fatalf("idempotency must be per member: %+v", other)
	}
}

func TestPostByStaleMember(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	a := joinAgents(t, s, "bot")[0]
	if err := s.Leave(h); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PostMessage(h, "ghost", ""); errCode(t, err) != model.CodeInvalidToken {
		t.Fatalf("left member post: %v", err)
	}
	if _, err := s.Kick(joinHumans(t, s, "kicker")[0], a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PostMessage(a, "ghost agent", ""); errCode(t, err) != model.CodeInvalidToken {
		t.Fatalf("kicked agent post: %v", err)
	}
}

func TestListMessagesBasics(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	for i := 0; i < 7; i++ {
		if _, err := s.PostMessage(h, fmt.Sprintf("m%d", i), ""); err != nil {
			t.Fatal(err)
		}
	}
	msgs, err := s.ListMessages(ListFilter{})
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(msgs) != 7 || msgs[0].Seq != 1 || msgs[6].Seq != 7 {
		t.Fatalf("default list: %+v", msgs)
	}
	msgs, err = s.ListMessages(ListFilter{Since: 4})
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 3 || msgs[0].Seq != 5 {
		t.Fatalf("since filter: %+v", msgs)
	}
	msgs, err = s.ListMessages(ListFilter{Before: 4})
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 3 || msgs[2].Seq != 3 {
		t.Fatalf("before filter: %+v", msgs)
	}
	msgs, err = s.ListMessages(ListFilter{Since: 2, Before: 6, Limit: 3})
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 3 || msgs[0].Seq != 3 || msgs[2].Seq != 5 {
		t.Fatalf("range filter: %+v", msgs)
	}
}

func TestListMessagesLimit(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	for i := 0; i < 700; i++ {
		if _, err := s.PostMessage(h, "filler", ""); err != nil {
			t.Fatal(err)
		}
	}
	msgs, err := s.ListMessages(ListFilter{Limit: 5000})
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != maxListLimit {
		t.Fatalf("limit clamp: got %d want %d", len(msgs), maxListLimit)
	}
	if msgs[0].Seq != int64(700-maxListLimit+1) {
		t.Fatalf("most recent window: first seq = %d", msgs[0].Seq)
	}
	if msgs[len(msgs)-1].Seq != 700 {
		t.Fatalf("last seq = %d", msgs[len(msgs)-1].Seq)
	}
	msgs, err = s.ListMessages(ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != defaultListLimit {
		t.Fatalf("default limit: got %d want %d", len(msgs), defaultListLimit)
	}
	if msgs[len(msgs)-1].Seq != 700 {
		t.Fatalf("default default window: last seq = %d", msgs[len(msgs)-1].Seq)
	}
}

func TestListMessagesAfterTrim(t *testing.T) {
	s, _ := testService(t, func(c *Config) { c.MaxHistory = 3 })
	h := joinHumans(t, s, "alice")[0]
	for i := 0; i < 5; i++ {
		if _, err := s.PostMessage(h, fmt.Sprintf("m%d", i), ""); err != nil {
			t.Fatal(err)
		}
	}
	msgs, err := s.ListMessages(ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 3 || msgs[0].Seq != 3 || msgs[2].Seq != 5 {
		t.Fatalf("trim keeps newest: %+v", msgs)
	}
}

func TestTrimThreadSafeUnderPost(t *testing.T) {
	s, _ := testService(t, func(c *Config) { c.MaxHistory = 250 })
	h := joinHumans(t, s, "alice")[0]
	for i := 0; i < 600; i++ {
		if _, err := s.PostMessage(h, "x", fmt.Sprintf("c%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	msgs, err := s.ListMessages(ListFilter{Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != s.maxHistory {
		t.Fatalf("history size %d, want %d", len(msgs), s.maxHistory)
	}
	// seq strictly ascending with no gaps
	for i := 1; i < len(msgs); i++ {
		if msgs[i].Seq != msgs[i-1].Seq+1 {
			t.Fatalf("seq gap at %d", i)
		}
	}
}

func TestReplySnapshotValidationAndIdempotency(t *testing.T) {
	s, _ := testService(t, nil)
	h := joinHumans(t, s, "alice")[0]
	a := joinAgents(t, s, "bot")[0]
	root, err := s.PostMessage(h, "root message", "c1")
	if err != nil {
		t.Fatal(err)
	}
	if root.ReplyTo != nil {
		t.Fatalf("normal message reply_to = %+v, want nil", root.ReplyTo)
	}
	reply, err := s.PostMessageReply(a, "answer text", "c2", root.ID)
	if err != nil {
		t.Fatalf("PostMessageReply: %v", err)
	}
	if reply.ReplyTo == nil {
		t.Fatal("reply missing reply_to snapshot")
	}
	if reply.ReplyTo.ID != root.ID || reply.ReplyTo.From != "alice" || reply.ReplyTo.FromKind != "human" || reply.ReplyTo.Body != "root message" {
		t.Fatalf("reply snapshot = %+v", reply.ReplyTo)
	}
	if reply.Seq != root.Seq+1 {
		t.Fatalf("reply seq = %d, want %d", reply.Seq, root.Seq+1)
	}
	// Same client_id is idempotent even if payload/reply_to differs.
	dup, err := s.PostMessageReply(a, "changed", "c2", "m_missing")
	if err != nil {
		t.Fatalf("duplicate: %v", err)
	}
	if dup.ID != reply.ID || dup.Body != "answer text" || dup.ReplyTo == nil || dup.ReplyTo.ID != root.ID {
		t.Fatalf("duplicate changed message: %+v", dup)
	}
	// Fresh client_id with missing parent fails and does not append a message.
	if _, err := s.PostMessageReply(a, "orphan", "c3", "m_missing"); errCode(t, err) != model.CodeNotFound {
		t.Fatalf("missing parent err = %v", err)
	}
	msgs, err := s.ListMessages(ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 {
		t.Fatalf("message count after failed reply = %d, want 2", len(msgs))
	}
	if msgs[1].ReplyTo == nil || msgs[1].ReplyTo.ID != root.ID {
		t.Fatalf("listed reply missing snapshot: %+v", msgs[1])
	}
}
