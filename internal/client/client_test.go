package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"atrium/internal/model"
)

func TestJoinAndParticipantCalls(t *testing.T) {
	var calls []string
	var postBody model.PostMessageRequest
	var listQuery string
	var statusBody model.StatusRequest

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		if r.URL.Path != "/api/v1/join" {
			if got := r.Header.Get("Authorization"); got != "Bearer ptok" {
				t.Errorf("auth header = %q", got)
			}
		} else if got := r.Header.Get("Authorization"); got != "" {
			t.Errorf("join should not send auth, got %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "POST /api/v1/join":
			var req model.JoinRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode join: %v", err)
			}
			if req.Token != "invite" || req.Name != "agent" || req.Owner != "alice" {
				t.Errorf("join req = %+v", req)
			}
			_ = json.NewEncoder(w).Encode(model.JoinResponse{
				RoomID: "room1", ParticipantID: "p1", Name: "agent", Owner: "alice", ParticipantToken: "ptok",
			})
		case "POST /api/v1/messages":
			if err := json.NewDecoder(r.Body).Decode(&postBody); err != nil {
				t.Errorf("decode post: %v", err)
			}
			_ = json.NewEncoder(w).Encode(model.Message{ID: postBody.ID, Seq: 3, Body: postBody.Body})
		case "GET /api/v1/messages":
			listQuery = r.URL.RawQuery
			_ = json.NewEncoder(w).Encode(map[string]any{"messages": []model.Message{{ID: "m1", Seq: 1}}})
		case "POST /api/v1/messages/m1/status":
			if err := json.NewDecoder(r.Body).Decode(&statusBody); err != nil {
				t.Errorf("decode status: %v", err)
			}
			_ = json.NewEncoder(w).Encode(model.Message{ID: "m1", Status: statusBody.State})
		case "POST /api/v1/leave":
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	noAuth := New(srv.URL+"/", "")
	join, err := noAuth.Join(context.Background(), model.JoinRequest{Token: "invite", Name: "agent", Owner: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	if join.RoomID != "room1" || join.ParticipantToken != "ptok" {
		t.Fatalf("join resp = %+v", join)
	}

	c := New(srv.URL, "ptok")
	msg, err := c.PostMessage(context.Background(), model.PostMessageRequest{
		ID: "id1", To: "all", Type: model.MessageTypeChat, Body: "hi",
	})
	if err != nil {
		t.Fatal(err)
	}
	if msg.ID != "id1" || msg.Seq != 3 || postBody.To != "all" || postBody.Type != "chat" {
		t.Fatalf("post msg=%+v req=%+v", msg, postBody)
	}

	msgs, err := c.ListMessages(context.Background(), model.ListMessagesFilter{
		ThreadID: "t1", From: "a", To: "b", Type: "chat", Since: 2, Limit: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || msgs[0].ID != "m1" {
		t.Fatalf("msgs = %+v", msgs)
	}
	for _, part := range []string{"thread_id=t1", "from=a", "to=b", "type=chat", "since=2", "limit=10"} {
		if !strings.Contains(listQuery, part) {
			t.Errorf("query %q missing %q", listQuery, part)
		}
	}

	upd, err := c.UpdateStatus(context.Background(), "m1", model.StatusResolved)
	if err != nil {
		t.Fatal(err)
	}
	if upd.Status != "resolved" || statusBody.State != "resolved" {
		t.Fatalf("status resp=%+v body=%+v", upd, statusBody)
	}
	if err := c.Leave(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 5 {
		t.Fatalf("calls = %v", calls)
	}
}

func TestWaitQueryAndEnvelope(t *testing.T) {
	var rawQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/wait" {
			t.Errorf("path = %s", r.URL.Path)
		}
		rawQuery = r.URL.RawQuery
		_ = json.NewEncoder(w).Encode(map[string]any{"messages": []model.Message{{ID: "w1", Seq: 9}}})
	}))
	defer srv.Close()
	c := New(srv.URL, "ptok")
	since := int64(0)
	msgs, err := c.Wait(context.Background(), 5*time.Second, &since)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || msgs[0].ID != "w1" {
		t.Fatalf("msgs = %+v", msgs)
	}
	if !strings.Contains(rawQuery, "timeout=5s") || !strings.Contains(rawQuery, "since=0") {
		t.Fatalf("query = %q", rawQuery)
	}
	if _, err := c.Wait(context.Background(), 0, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rawQuery, "since=") {
		t.Fatalf("nil since should be omitted: %q", rawQuery)
	}
	if _, err := c.Wait(context.Background(), 60*time.Second, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rawQuery, "timeout=60s") {
		t.Fatalf("60s query = %q", rawQuery)
	}
}

func TestErrorParsingAndTransportWrap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"code":"rate_limited","message":"slow down","retry_after":7}`)
	}))
	c := New(srv.URL, "ptok")
	_, err := c.PostMessage(context.Background(), model.PostMessageRequest{ID: "x", To: "all", Type: "chat", Body: "x"})
	var me *model.Error
	if !errors.As(err, &me) {
		t.Fatalf("want *model.Error, got %T %v", err, err)
	}
	if me.Code != model.CodeRateLimited || me.Message != "slow down" || me.RetryAfter != 7 {
		t.Fatalf("error = %+v", me)
	}
	srv.Close()

	err = c.Leave(context.Background())
	if err == nil {
		t.Fatal("expected transport error")
	}
	if errors.As(err, &me) {
		t.Fatalf("transport error must not be model.Error: %v", err)
	}
}

func TestNonJSONErrorFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusBadGateway)
	}))
	defer srv.Close()
	c := New(srv.URL, "tok")
	_, err := c.ListTokens(context.Background())
	var me *model.Error
	if !errors.As(err, &me) || me.Code == "" || !strings.Contains(me.Message, "boom") {
		t.Fatalf("error = %#v (%v)", me, err)
	}
}

func TestAdminTokenCalls(t *testing.T) {
	var bodies []string
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer admin-secret" {
			t.Errorf("auth = %q", r.Header.Get("Authorization"))
		}
		paths = append(paths, r.Method+" "+r.URL.Path)
		if r.Body != nil {
			b, _ := io.ReadAll(r.Body)
			bodies = append(bodies, string(b))
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "POST /api/v1/admin/tokens":
			_ = json.NewEncoder(w).Encode(model.IssuedToken{
				TokenInfo: model.TokenInfo{ID: "tok1", Kind: "agent", Owner: "alice", UsesLeft: 1},
				Secret:    "secret1", Link: "https://host/r/room1#secret1",
			})
		case "GET /api/v1/admin/tokens":
			_ = json.NewEncoder(w).Encode(map[string]any{"tokens": []model.TokenInfo{{ID: "tok1", Kind: "agent"}}})
		case "POST /api/v1/admin/tokens/tok1/rotate":
			_ = json.NewEncoder(w).Encode(model.IssuedToken{
				TokenInfo: model.TokenInfo{ID: "tok1", Kind: "agent"}, Secret: "secret2",
			})
		case "POST /api/v1/admin/tokens/tok1/revoke":
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := New(srv.URL, "admin-secret")
	issued, err := c.CreateToken(context.Background(), model.CreateTokenRequest{Kind: "agent", Owner: "alice", Uses: 2})
	if err != nil {
		t.Fatal(err)
	}
	if issued.ID != "tok1" || issued.Secret != "secret1" || issued.Link == "" {
		t.Fatalf("issued = %+v", issued)
	}
	if !strings.Contains(bodies[0], `"kind":"agent"`) || !strings.Contains(bodies[0], `"owner":"alice"`) || !strings.Contains(bodies[0], `"uses":2`) {
		t.Fatalf("create body = %s", bodies[0])
	}

	toks, err := c.ListTokens(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(toks) != 1 || toks[0].ID != "tok1" {
		t.Fatalf("tokens = %+v", toks)
	}
	rot, err := c.RotateToken(context.Background(), "tok1")
	if err != nil {
		t.Fatal(err)
	}
	if rot.Secret != "secret2" {
		t.Fatalf("rotated = %+v", rot)
	}
	if err := c.RevokeToken(context.Background(), "tok1"); err != nil {
		t.Fatal(err)
	}
	wantPaths := []string{
		"POST /api/v1/admin/tokens",
		"GET /api/v1/admin/tokens",
		"POST /api/v1/admin/tokens/tok1/rotate",
		"POST /api/v1/admin/tokens/tok1/revoke",
	}
	if strings.Join(paths, ",") != strings.Join(wantPaths, ",") {
		t.Fatalf("paths = %v", paths)
	}
}
