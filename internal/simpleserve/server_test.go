package simpleserve

import "testing"

func TestStateFilePath(t *testing.T) {
	if got := stateFilePath("/tmp/atrium", "room_abc"); got != "/tmp/atrium/room_abc.json" {
		t.Fatalf("stateFilePath = %q", got)
	}
	if got := stateFilePath("", "room_abc"); got != "" {
		t.Fatalf("empty state dir should disable persistence, got %q", got)
	}
	if got := stateFilePath("   ", "room_abc"); got != "" {
		t.Fatalf("blank state dir should disable persistence, got %q", got)
	}
}
