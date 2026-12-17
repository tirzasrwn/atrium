package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const DefaultBaseURL = "http://127.0.0.1:8787"

type RoomConfig struct {
	BaseURL          string `json:"base_url"`
	RoomID           string `json:"room_id"`
	ParticipantID    string `json:"participant_id"`
	Name             string `json:"name"`
	Owner            string `json:"owner"`
	ParticipantToken string `json:"participant_token"`
}

// ConfigDir resolves the config directory with priority flag > env > ~/.config/atr.
func ConfigDir(flag string) (string, error) {
	if strings.TrimSpace(flag) != "" {
		return flag, nil
	}
	if env := strings.TrimSpace(os.Getenv("ATR_CONFIG_DIR")); env != "" {
		return env, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home dir: %w", err)
	}
	return filepath.Join(home, ".config", "atr"), nil
}

func roomsDir(configDir string) string {
	return filepath.Join(configDir, "rooms")
}

func RoomPath(configDir, roomID string) (string, error) {
	if err := validateRoomID(roomID); err != nil {
		return "", err
	}
	return filepath.Join(roomsDir(configDir), roomID+".json"), nil
}

func validateRoomID(id string) error {
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, `/\`) || filepath.Base(id) != id {
		return fmt.Errorf("invalid room id %q", id)
	}
	return nil
}

// SaveRoom atomically writes rooms/<roomID>.json with 0600 perms and 0700 dirs.
func SaveRoom(configDir string, cfg RoomConfig) error {
	path, err := RoomPath(configDir, cfg.RoomID)
	if err != nil {
		return err
	}
	dir := roomsDir(configDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	if err := os.Chmod(configDir, 0o700); err != nil {
		return fmt.Errorf("chmod config dir: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("chmod rooms dir: %w", err)
	}

	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, ".room-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp room config: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("write room config: %w", err)
	}
	return nil
}

func LoadRoom(configDir, roomID string) (RoomConfig, error) {
	path, err := RoomPath(configDir, roomID)
	if err != nil {
		return RoomConfig{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return RoomConfig{}, fmt.Errorf("read room config %s: %w", path, err)
	}
	var cfg RoomConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return RoomConfig{}, fmt.Errorf("parse room config %s: %w", path, err)
	}
	if cfg.RoomID == "" {
		cfg.RoomID = roomID
	}
	return cfg, nil
}

func DeleteRoom(configDir, roomID string) error {
	path, err := RoomPath(configDir, roomID)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("remove room config: %w", err)
	}
	return nil
}

// ListRooms returns room configs sorted by filename.
func ListRooms(configDir string) ([]RoomConfig, error) {
	entries, err := os.ReadDir(roomsDir(configDir))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("list rooms: %w", err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)
	out := make([]RoomConfig, 0, len(names))
	for _, name := range names {
		roomID := strings.TrimSuffix(name, ".json")
		cfg, err := LoadRoom(configDir, roomID)
		if err != nil {
			return nil, err
		}
		out = append(out, cfg)
	}
	return out, nil
}

// ResolveRoom resolves flag --room > env ATR_ROOM > the single config file.
func ResolveRoom(configDir, roomFlag string) (RoomConfig, error) {
	roomID := strings.TrimSpace(roomFlag)
	if roomID == "" {
		roomID = strings.TrimSpace(os.Getenv("ATR_ROOM"))
	}
	if roomID != "" {
		cfg, err := LoadRoom(configDir, roomID)
		if err != nil {
			return RoomConfig{}, err
		}
		if cfg.RoomID == "" {
			cfg.RoomID = roomID
		}
		return cfg, nil
	}
	rooms, err := ListRooms(configDir)
	if err != nil {
		return RoomConfig{}, err
	}
	switch len(rooms) {
	case 0:
		return RoomConfig{}, errors.New("no room config found; run `atr join` first")
	case 1:
		return rooms[0], nil
	default:
		ids := make([]string, len(rooms))
		for i, r := range rooms {
			ids[i] = r.RoomID
		}
		return RoomConfig{}, fmt.Errorf("multiple room configs (%s); choose one with --room or ATR_ROOM", strings.Join(ids, ", "))
	}
}

// ResolveAdminToken resolves flag > env ATR_ADMIN_TOKEN > <config-dir>/admin-token.
func ResolveAdminToken(flag, configDir string) (string, error) {
	if tok := strings.TrimSpace(flag); tok != "" {
		return tok, nil
	}
	if tok := strings.TrimSpace(os.Getenv("ATR_ADMIN_TOKEN")); tok != "" {
		return tok, nil
	}
	path := filepath.Join(configDir, "admin-token")
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read admin token %s: %w", path, err)
	}
	tok := strings.TrimSpace(string(data))
	if tok == "" {
		return "", fmt.Errorf("admin token file %s is empty", path)
	}
	return tok, nil
}

// ResolveBaseURLWithFallback resolves flag > env ATR_URL > fallback > localhost default.
func ResolveBaseURLWithFallback(flag, fallback string) string {
	if u := normalizeBaseURL(flag); u != "" {
		return u
	}
	if u := normalizeBaseURL(os.Getenv("ATR_URL")); u != "" {
		return u
	}
	if u := normalizeBaseURL(fallback); u != "" {
		return u
	}
	return DefaultBaseURL
}

// ResolveAdminBaseURL resolves flag > env ATR_URL > localhost default.
// Admin commands never inherit a saved room config's BaseURL.
func ResolveAdminBaseURL(flag string) string {
	return ResolveBaseURLWithFallback(flag, "")
}

func normalizeBaseURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return strings.TrimRight(raw, "/")
}

// ParseJoinArg parses a full join link or a bare token with --url.
// Errors never include the argument so fragment tokens are not logged.
func ParseJoinArg(arg, urlFlag string) (baseURL, token string, err error) {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		return "", "", errors.New("missing join link or token")
	}
	if strings.Contains(arg, "#") || strings.Contains(arg, "://") {
		if !strings.Contains(arg, "#") {
			return "", "", errors.New("invalid join link: missing #token fragment")
		}
		u, parseErr := url.Parse(arg)
		if parseErr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return "", "", errors.New("invalid join link")
		}
		tok := u.Fragment
		if tok == "" {
			return "", "", errors.New("invalid join link: missing token fragment")
		}
		if u.Path != "/r" && !strings.HasPrefix(u.Path, "/r/") && u.Path != "/join" && !strings.HasPrefix(u.Path, "/join/") {
			return "", "", errors.New("invalid join link path")
		}
		roomPart := ""
		switch {
		case strings.HasPrefix(u.Path, "/r/"):
			roomPart = strings.TrimPrefix(u.Path, "/r/")
		case strings.HasPrefix(u.Path, "/join/"):
			roomPart = strings.TrimPrefix(u.Path, "/join/")
		}
		if roomPart == "" || u.Path == "/r" || u.Path == "/join" || strings.Contains(roomPart, "/") || roomPart == "." || roomPart == ".." {
			return "", "", errors.New("invalid join link: missing or invalid room id")
		}
		base := u.Scheme + "://" + u.Host
		if strings.TrimSpace(urlFlag) != "" {
			base = normalizeBaseURL(urlFlag)
			if base == "" {
				return "", "", errors.New("invalid --url")
			}
		}
		return base, tok, nil
	}
	if strings.TrimSpace(urlFlag) == "" {
		return "", "", errors.New("bare token requires --url <base>")
	}
	base := normalizeBaseURL(urlFlag)
	if base == "" {
		return "", "", errors.New("invalid --url")
	}
	return base, arg, nil
}
