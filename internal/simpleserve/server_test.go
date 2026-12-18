package simpleserve

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"atrium/internal/roomstate"
)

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

func TestResolveRoomDefaultCreatesNewEachTime(t *testing.T) {
	dir := t.TempDir()
	first, err := resolveRoom(dir, "")
	if err != nil {
		t.Fatalf("first resolve: %v", err)
	}
	second, err := resolveRoom(dir, "")
	if err != nil {
		t.Fatalf("second resolve: %v", err)
	}
	if first.RoomID == second.RoomID || first.HumanToken == second.HumanToken || first.AgentToken == second.AgentToken {
		t.Fatalf("default starts must create distinct rooms/links: %+v %+v", first, second)
	}
	if !strings.HasPrefix(first.RoomName, "atrium-room-") || !strings.HasPrefix(second.RoomName, "atrium-room-") {
		t.Fatalf("default room names should be random atrium-room-<hex>: %q %q", first.RoomName, second.RoomName)
	}
	if first.RoomName == second.RoomName {
		t.Fatalf("default random room names collided: %q", first.RoomName)
	}
	if _, err := os.Stat(filepath.Join(dir, "rooms", first.RoomID+".json")); err != nil {
		t.Fatalf("first room config not saved: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "rooms", second.RoomID+".json")); err != nil {
		t.Fatalf("second room config not saved: %v", err)
	}
}

func TestResolveRoomNamedResumesSameRoom(t *testing.T) {
	dir := t.TempDir()
	first, err := resolveRoom(dir, "room-a")
	if err != nil {
		t.Fatalf("create room-a: %v", err)
	}
	again, err := resolveRoom(dir, "room-a")
	if err != nil {
		t.Fatalf("resume room-a: %v", err)
	}
	if *again != *first {
		t.Fatalf("named room did not resume: got %+v want %+v", again, first)
	}
	other, err := resolveRoom(dir, "room-b")
	if err != nil {
		t.Fatalf("create room-b: %v", err)
	}
	if other.RoomID == first.RoomID || other.HumanToken == first.HumanToken || other.AgentToken == first.AgentToken {
		t.Fatalf("different named rooms should have distinct ids/links")
	}
}

func TestResolveRoomLegacyRoomJSON(t *testing.T) {
	dir := t.TempDir()
	legacy := &roomstate.File{
		RoomID:     "room_legacy0001",
		RoomName:   "legacy-room",
		HumanToken: "legacy-human",
		AgentToken: "legacy-agent",
		CreatedAt:  time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC),
	}
	if err := roomstate.Save(filepath.Join(dir, "room.json"), legacy); err != nil {
		t.Fatal(err)
	}
	got, err := resolveRoom(dir, "legacy-room")
	if err != nil {
		t.Fatalf("resolve legacy: %v", err)
	}
	if *got != *legacy {
		t.Fatalf("legacy room mismatch: got %+v want %+v", got, legacy)
	}
	if _, err := os.Stat(filepath.Join(dir, "rooms", legacy.RoomID+".json")); err != nil {
		t.Fatalf("legacy room not migrated: %v", err)
	}
}
