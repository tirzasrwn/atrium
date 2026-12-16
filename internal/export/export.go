// Package export formats an Atrium room transcript as portable Markdown.
package export

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"atrium/internal/model"
)

// Filename returns the canonical export filename for roomID at time now.
func Filename(roomID string, now time.Time) string {
	return fmt.Sprintf("atrium-export-%s-%s.md", roomID, now.Format("20060102-150405"))
}

// Markdown renders messages as a deterministic Markdown transcript grouped by
// thread (ordered by root seq ascending), with messages ordered by seq ascending.
func Markdown(roomID string, messages []model.Message) string {
	groups := make(map[string][]model.Message)
	for _, m := range messages {
		threadID := m.ThreadID
		if threadID == "" {
			threadID = m.ID
		}
		groups[threadID] = append(groups[threadID], m)
	}

	type threadGroup struct {
		id      string
		rootSeq int64
		msgs    []model.Message
	}
	ordered := make([]threadGroup, 0, len(groups))
	for id, msgs := range groups {
		sort.SliceStable(msgs, func(i, j int) bool {
			if msgs[i].Seq != msgs[j].Seq {
				return msgs[i].Seq < msgs[j].Seq
			}
			return msgs[i].ID < msgs[j].ID
		})
		rootSeq := msgs[0].Seq
		for _, m := range msgs {
			if m.ID == id {
				rootSeq = m.Seq
				break
			}
		}
		ordered = append(ordered, threadGroup{id: id, rootSeq: rootSeq, msgs: msgs})
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].rootSeq != ordered[j].rootSeq {
			return ordered[i].rootSeq < ordered[j].rootSeq
		}
		return ordered[i].id < ordered[j].id
	})

	var b strings.Builder
	fmt.Fprintf(&b, "# Atrium Export: %s\n", roomID)
	for _, g := range ordered {
		fmt.Fprintf(&b, "\n## Thread %s\n", g.id)
		for _, m := range g.msgs {
			fmt.Fprintf(&b, "\n### Message %s\n\n", m.ID)
			fmt.Fprintf(&b, "- seq: %d\n", m.Seq)
			fmt.Fprintf(&b, "- id: %s\n", m.ID)
			fmt.Fprintf(&b, "- from: %s\n", m.From)
			fmt.Fprintf(&b, "- to: %s\n", m.To)
			fmt.Fprintf(&b, "- type: %s\n", m.Type)
			if m.Status != "" {
				fmt.Fprintf(&b, "- status: %s\n", m.Status)
			}
			fmt.Fprintf(&b, "- created_at: %s\n", m.CreatedAt.UTC().Format(time.RFC3339))
			fmt.Fprintf(&b, "\n%s\n", m.Body)
			for _, a := range m.Attachments {
				fence := codeFence(a.Content)
				fmt.Fprintf(&b, "\n**Attachment: %s**\n\n%s\n%s", a.Name, fence, a.Content)
				if !strings.HasSuffix(a.Content, "\n") {
					b.WriteByte('\n')
				}
				fmt.Fprintf(&b, "%s\n", fence)
			}
		}
	}
	return b.String()
}

// codeFence returns a backtick fence longer than any backtick run in content.
func codeFence(content string) string {
	maxRun, run := 0, 0
	for i := 0; i < len(content); i++ {
		if content[i] == '`' {
			run++
			if run > maxRun {
				maxRun = run
			}
		} else {
			run = 0
		}
	}
	n := maxRun + 1
	if n < 3 {
		n = 3
	}
	return strings.Repeat("`", n)
}
