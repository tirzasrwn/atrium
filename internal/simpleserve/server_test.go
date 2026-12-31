package simpleserve

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"atrium/internal/roomstate"
)

func TestNormalizeTunnelArgs(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{"bare tunnel defaults to tailscale", []string{"--tunnel"}, []string{"--tunnel=tailscale"}},
		{"explicit tailscale", []string{"--tunnel", "tailscale"}, []string{"--tunnel=tailscale"}},
		{"explicit cloudflared", []string{"--tunnel", "cloudflared"}, []string{"--tunnel=cloudflared"}},
		{"removed helper passed through", []string{"--tunnel", "pinggy"}, []string{"--tunnel=pinggy"}},
		{"tunnel before another flag", []string{"--tunnel", "--addr", "127.0.0.1:9000"}, []string{"--tunnel=tailscale", "--addr", "127.0.0.1:9000"}},
		{"already assigned", []string{"--tunnel=tailscale"}, []string{"--tunnel=tailscale"}},
		{"no tunnel", []string{"--addr", "127.0.0.1:9000"}, []string{"--addr", "127.0.0.1:9000"}},
	}
	for _, tc := range cases {
		got := normalizeTunnelArgs(tc.in)
		if strings.Join(got, " ") != strings.Join(tc.want, " ") {
			t.Fatalf("%s: normalizeTunnelArgs(%v) = %v, want %v", tc.name, tc.in, got, tc.want)
		}
	}
}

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

func TestResolveRoomSkipsCorruptUnrelatedFile(t *testing.T) {
	dir := t.TempDir()
	rooms := filepath.Join(dir, "rooms")
	valid := &roomstate.File{
		RoomID: "room_valid0001", RoomName: "good-room", HumanToken: "h", AgentToken: "a",
		CreatedAt: time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC),
	}
	if err := roomstate.Save(filepath.Join(rooms, valid.RoomID+".json"), valid); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rooms, "room_bad.json"), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := resolveRoom(dir, "good-room")
	if err != nil {
		t.Fatalf("corrupt unrelated room file blocked resume: %v", err)
	}
	if got.RoomID != valid.RoomID {
		t.Fatalf("resolved room = %+v, want %+v", got, valid)
	}
}

func TestResolveRoomReportsCorruptRequestedRoom(t *testing.T) {
	dir := t.TempDir()
	rooms := filepath.Join(dir, "rooms")
	if err := os.MkdirAll(rooms, 0o700); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(rooms, "room_bad.json")
	if err := os.WriteFile(bad, []byte(`{"room_name":"wanted", "room_id":`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveRoom(dir, "wanted"); err == nil || !strings.Contains(err.Error(), "room_bad.json") {
		t.Fatalf("corrupt requested room error = %v, want error naming room_bad.json", err)
	}
}

func TestResolveRoomCorruptLegacyDoesNotBlockNewRoom(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "room.json"), []byte(`{"room_name":"old",`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := resolveRoom(dir, "brand-new"); err != nil || got == nil || got.RoomName != "brand-new" {
		t.Fatalf("resolveRoom with corrupt legacy = %+v, %v; want new room", got, err)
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
