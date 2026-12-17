package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigDirPrecedence(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ATR_CONFIG_DIR", filepath.Join(home, "env-cfg"))

	got, err := ConfigDir(filepath.Join(home, "flag-cfg"))
	if err != nil {
		t.Fatal(err)
	}
	if got != filepath.Join(home, "flag-cfg") {
		t.Fatalf("flag dir = %q", got)
	}

	got, err = ConfigDir("")
	if err != nil {
		t.Fatal(err)
	}
	if got != filepath.Join(home, "env-cfg") {
		t.Fatalf("env dir = %q", got)
	}

	t.Setenv("ATR_CONFIG_DIR", "")
	got, err = ConfigDir("")
	if err != nil {
		t.Fatal(err)
	}
	if got != filepath.Join(home, ".config", "atr") {
		t.Fatalf("default dir = %q", got)
	}
}

func TestParseJoinArg(t *testing.T) {
	base, token, err := ParseJoinArg("https://atrium.example:8443/r/room-1#sec%2Bret", "")
	if err != nil {
		t.Fatal(err)
	}
	if base != "https://atrium.example:8443" || token != "sec+ret" {
		t.Fatalf("got base=%q token=%q", base, token)
	}

	base, token, err = ParseJoinArg("https://atrium.example:8443/join/room-1#sec%2Bret", "")
	if err != nil {
		t.Fatal(err)
	}
	if base != "https://atrium.example:8443" || token != "sec+ret" {
		t.Fatalf("join path: got base=%q token=%q", base, token)
	}

	base, token, err = ParseJoinArg("bare-token", "http://127.0.0.1:8787/")
	if err != nil {
		t.Fatal(err)
	}
	if base != "http://127.0.0.1:8787" || token != "bare-token" {
		t.Fatalf("got base=%q token=%q", base, token)
	}

	if _, _, err := ParseJoinArg("bare-token", ""); err == nil {
		t.Fatal("bare token without --url must fail")
	}
	if _, _, err := ParseJoinArg("https://host/r/room-1", ""); err == nil {
		t.Fatal("link without fragment must fail")
	}
	if _, _, err := ParseJoinArg("https://host/join/room-1#tok", ""); err != nil {
		t.Fatalf("join path link must work: %v", err)
	}
	if _, _, err := ParseJoinArg("https://host/join/#tok", ""); err == nil {
		t.Fatal("join path without room id must fail")
	}
	if _, _, err := ParseJoinArg("https://host/join/room/extra#tok", ""); err == nil {
		t.Fatal("join path with extra segment must fail")
	}
	if _, _, err := ParseJoinArg("https://host/r/room/extra#tok", ""); err == nil {
		t.Fatal("observer path with extra segment must fail")
	}
	if _, _, err := ParseJoinArg("ftp://host/r/room-1#tok", ""); err == nil {
		t.Fatal("non-http link must fail")
	}
	_, _, err = ParseJoinArg("https://host/#super-secret-token", "")
	if err == nil || strings.Contains(err.Error(), "super-secret-token") {
		t.Fatalf("error must not leak fragment token: %v", err)
	}
}

func TestSaveLoadRoomPermsAndRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cfg")
	want := RoomConfig{
		BaseURL:          "https://example.test",
		RoomID:           "room-abc",
		ParticipantID:    "p-1",
		Name:             "agent-one",
		Owner:            "alice",
		ParticipantToken: "ptoken",
	}
	if err := SaveRoom(dir, want); err != nil {
		t.Fatal(err)
	}

	for _, p := range []string{dir, filepath.Join(dir, "rooms")} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o700 {
			t.Fatalf("%s perms = %o, want 700", p, fi.Mode().Perm())
		}
	}
	roomFile := filepath.Join(dir, "rooms", "room-abc.json")
	fi, err := os.Stat(roomFile)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("room file perms = %o, want 600", fi.Mode().Perm())
	}

	got, err := LoadRoom(dir, "room-abc")
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("loaded %+v, want %+v", got, want)
	}

	// Reject path traversal room IDs.
	if err := SaveRoom(dir, RoomConfig{RoomID: "../evil"}); err == nil {
		t.Fatal("bad room id must fail")
	}
}

func TestResolveRoom(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ATR_ROOM", "")

	if _, err := ResolveRoom(dir, ""); err == nil {
		t.Fatal("no room configs must fail")
	}

	r1 := RoomConfig{BaseURL: "http://a", RoomID: "r1", ParticipantToken: "t1"}
	r2 := RoomConfig{BaseURL: "http://b", RoomID: "r2", ParticipantToken: "t2"}
	if err := SaveRoom(dir, r1); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveRoom(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.RoomID != "r1" {
		t.Fatalf("got %q", got.RoomID)
	}

	if err := SaveRoom(dir, r2); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveRoom(dir, ""); err == nil {
		t.Fatal("multiple rooms without flag must fail")
	}
	got, err = ResolveRoom(dir, "r2")
	if err != nil {
		t.Fatal(err)
	}
	if got.RoomID != "r2" {
		t.Fatalf("flag got %q", got.RoomID)
	}

	t.Setenv("ATR_ROOM", "r1")
	got, err = ResolveRoom(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.RoomID != "r1" {
		t.Fatalf("env got %q", got.RoomID)
	}
}

func TestResolveAdminToken(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ATR_ADMIN_TOKEN", "")

	if _, err := ResolveAdminToken("", dir); err == nil {
		t.Fatal("missing admin token must fail")
	}
	if err := os.WriteFile(filepath.Join(dir, "admin-token"), []byte(" file-token \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveAdminToken("", dir)
	if err != nil {
		t.Fatal(err)
	}
	if got != "file-token" {
		t.Fatalf("file token = %q", got)
	}
	t.Setenv("ATR_ADMIN_TOKEN", "env-token")
	got, err = ResolveAdminToken("", dir)
	if err != nil || got != "env-token" {
		t.Fatalf("env token = %q, %v", got, err)
	}
	got, err = ResolveAdminToken("flag-token", dir)
	if err != nil || got != "flag-token" {
		t.Fatalf("flag token = %q, %v", got, err)
	}
}

func TestResolveAdminBaseURL(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ATR_URL", "")
	if err := SaveRoom(dir, RoomConfig{RoomID: "r1", BaseURL: "https://room.example/"}); err != nil {
		t.Fatal(err)
	}

	if got := ResolveAdminBaseURL(""); got != DefaultBaseURL {
		t.Fatalf("default = %q", got)
	}
	t.Setenv("ATR_URL", "http://env.example/")
	if got := ResolveAdminBaseURL(""); got != "http://env.example" {
		t.Fatalf("env = %q", got)
	}
	if got := ResolveAdminBaseURL("http://flag.example/"); got != "http://flag.example" {
		t.Fatalf("flag = %q", got)
	}
}
