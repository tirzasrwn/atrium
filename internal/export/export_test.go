package export

import (
	"strings"
	"testing"
	"time"

	"atrium/internal/model"
)

func msg(id string, seq int64, thread, from, to, typ, body string) model.Message {
	return model.Message{
		ID:        id,
		Seq:       seq,
		ThreadID:  thread,
		From:      from,
		To:        to,
		Type:      typ,
		Body:      body,
		CreatedAt: time.Date(2026, 12, 16, 10, 20, 30, 0, time.UTC),
	}
}

func TestMarkdownGroupingOrderingDeterministic(t *testing.T) {
	t1 := time.Date(2026, 12, 16, 10, 20, 30, 0, time.UTC)
	t2 := time.Date(2026, 12, 16, 10, 21, 0, 0, time.UTC)
	messages := []model.Message{
		{ID: "root-b", Seq: 5, ThreadID: "", From: "bob", To: "all", Type: "chat", Body: "thread B root", CreatedAt: t2},
		{ID: "reply-a2", Seq: 3, ThreadID: "root-a", From: "alice", To: "bob", Type: "answer", Body: "reply 3", Status: "resolved", CreatedAt: t1},
		{ID: "root-a", Seq: 1, ThreadID: "", From: "alice", To: "all", Type: "question", Body: "thread A root", Status: "open", CreatedAt: t1},
		{ID: "reply-a1", Seq: 2, ThreadID: "root-a", From: "bob", To: "alice", Type: "answer", Body: "reply 2", CreatedAt: t1},
		{ID: "reply-b1", Seq: 6, ThreadID: "root-b", From: "bob", To: "all", Type: "info", Body: "reply 6", CreatedAt: t2},
	}
	original := append([]model.Message(nil), messages...)

	got := Markdown("room-42", messages)
	for i := range messages {
		if messages[i].ID != original[i].ID {
			t.Fatal("Markdown mutated input slice")
		}
	}
	if again := Markdown("room-42", messages); again != got {
		t.Fatal("Markdown output not deterministic")
	}
	// reversed input should sort identically
	rev := make([]model.Message, len(messages))
	for i := range messages {
		rev[len(messages)-1-i] = messages[i]
	}
	if reversed := Markdown("room-42", rev); reversed != got {
		t.Fatal("Markdown output depends on input order")
	}

	for _, want := range []string{
		"room-42",
		"seq: 1", "id: root-a", "from: alice", "to: all", "type: question", "status: open",
		"created_at: 2026-12-16T10:20:30Z",
		"thread A root", "reply 2", "reply 3", "status: resolved",
		"thread B root", "reply 6",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("output missing %q:\n%s", want, got)
		}
	}
	order := []string{"id: root-a", "id: reply-a1", "id: reply-a2", "id: root-b", "id: reply-b1"}
	last := -1
	for _, marker := range order {
		idx := strings.Index(got, marker)
		if idx < 0 {
			t.Fatalf("missing marker %q", marker)
		}
		if idx <= last {
			t.Fatalf("marker %q out of order (idx=%d last=%d)\n%s", marker, idx, last, got)
		}
		last = idx
	}
}

func TestMarkdownStatusOmittedWhenEmpty(t *testing.T) {
	m := msg("m1", 1, "", "alice", "all", "chat", "hello")
	got := Markdown("r1", []model.Message{m})
	if strings.Contains(got, "status:") {
		t.Fatalf("status should be omitted when empty:\n%s", got)
	}
}

func TestMarkdownAttachmentsFence(t *testing.T) {
	content := "line one\n```\ninner fence\n````\nlast"
	m := msg("m1", 1, "", "alice", "all", "bug_report", "see attachment")
	m.Attachments = []model.Attachment{{Name: "trace.log", Content: content}}
	got := Markdown("r1", []model.Message{m})
	if !strings.Contains(got, "trace.log") {
		t.Fatalf("attachment name missing:\n%s", got)
	}
	if !strings.Contains(got, content) {
		t.Fatalf("attachment content missing:\n%s", got)
	}
	// longest backtick run in content is 4, so fence must be at least 5.
	fence := strings.Repeat("`", 5)
	if !strings.Contains(got, fence) {
		t.Fatalf("expected fence of at least 5 backticks:\n%s", got)
	}
	// opening and closing fences should both be present.
	if strings.Count(got, "\n"+fence+"\n") < 2 {
		t.Fatalf("expected opening and closing fence lines:\n%s", got)
	}
}

func TestMarkdownAttachmentWithNoBackticksUsesThree(t *testing.T) {
	m := msg("m1", 1, "", "alice", "all", "chat", "body")
	m.Attachments = []model.Attachment{{Name: "a.txt", Content: "plain"}}
	got := Markdown("r1", []model.Message{m})
	if strings.Count(got, "\n```\n") < 2 {
		t.Fatalf("expected 3-backtick fences:\n%s", got)
	}
}

func TestMarkdownRootThreadIDSameAsID(t *testing.T) {
	root := msg("root-1", 1, "root-1", "alice", "all", "chat", "root")
	reply := msg("reply-1", 2, "root-1", "bob", "alice", "chat", "reply")
	got := Markdown("r1", []model.Message{reply, root})
	if strings.Index(got, "id: root-1") > strings.Index(got, "id: reply-1") {
		t.Fatalf("root should come before reply:\n%s", got)
	}
}

func TestFilename(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	got := Filename("room-abc", now)
	want := "atrium-export-room-abc-20260102-030405.md"
	if got != want {
		t.Fatalf("Filename = %q, want %q", got, want)
	}
	now2 := time.Date(2026, 12, 16, 23, 59, 58, 999, time.UTC)
	if got := Filename("x", now2); got != "atrium-export-x-20261216-235958.md" {
		t.Fatalf("Filename truncation = %q", got)
	}
}
