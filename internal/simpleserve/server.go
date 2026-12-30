// Package simpleserve wires the v1-simple chat room: stable link tokens from
// room.json, runtime state persisted under --state-dir (default /tmp/atrium),
// HTTP/SSE server, and tunnel helpers (cloudflared default, tunnelmole).
package simpleserve

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"atrium/assets"
	"atrium/internal/roomstate"
	"atrium/internal/security"
	"atrium/internal/simple"
	"atrium/internal/simplehttp"
	"atrium/internal/tunnel"
)

// Run implements `atr serve`; it blocks until SIGINT/SIGTERM or a fatal error.
func Run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("atr serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	addr := fs.String("addr", "127.0.0.1:8787", "listen address")
	configDir := fs.String("config-dir", "", "config dir (default $ATR_CONFIG_DIR or ~/.config/atrium)")
	roomName := fs.String("room-name", "", "room name to resume/create (empty starts a new random room)")
	maxHistory := fs.Int("max-history", 500, "message history size (10..1000)")
	stateDir := fs.String("state-dir", "/tmp/atrium", "runtime state dir (default /tmp/atrium; empty disables persistence)")
	tunnelFlag := fs.String("tunnel", "", "expose the room through a tunnel helper: cloudflared (default), tunnelmole, or pinggy")
	publicURL := fs.String("public-url", "", "public base URL (overrides --tunnel)")
	listenOnly := fs.Bool("local", false, "serve on localhost even if --tunnel is set (diagnostic)")
	if err := fs.Parse(normalizeTunnelArgs(args)); err != nil {
		return 2
	}
	tunnelName := strings.ToLower(strings.TrimSpace(*tunnelFlag))
	if tunnelName == "true" {
		tunnelName = "cloudflared"
	}
	if tunnelName == "false" {
		tunnelName = ""
	}
	if *listenOnly {
		tunnelName = ""
		*publicURL = ""
	}
	if *maxHistory < 10 {
		*maxHistory = 10
	}
	if *maxHistory > 1000 {
		*maxHistory = 1000
	}

	if *configDir == "" {
		*configDir = os.Getenv("ATR_CONFIG_DIR")
	}
	if *configDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			fmt.Fprintf(stderr, "atr serve: resolve home: %v\n", err)
			return 1
		}
		*configDir = filepath.Join(home, ".config", "atrium")
	}
	if err := os.MkdirAll(*configDir, 0o700); err != nil {
		fmt.Fprintf(stderr, "atr serve: create config dir: %v\n", err)
		return 1
	}
	_ = os.Chmod(*configDir, 0o700)

	roomFile, err := resolveRoom(*configDir, strings.TrimSpace(*roomName))
	if err != nil {
		fmt.Fprintf(stderr, "atr serve: %v\n", err)
		return 1
	}

	svcCfg := simple.Config{
		Room: simple.Room{
			ID:        roomFile.RoomID,
			Name:      roomFile.RoomName,
			CreatedAt: roomFile.CreatedAt,
		},
		HumanTokenHash: security.HashToken(roomFile.HumanToken),
		AgentTokenHash: security.HashToken(roomFile.AgentToken),
		MaxHistory:     *maxHistory,
		StatePath:      stateFilePath(*stateDir, roomFile.RoomID),
	}
	svc, err := simple.New(svcCfg)
	if err != nil {
		fmt.Fprintf(stderr, "atr serve: %v\n", err)
		return 1
	}

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		fmt.Fprintf(stderr, "atr serve: listen %s: %v\n", *addr, err)
		return 1
	}
	actualAddr := ln.Addr().String()
	localURL := "http://" + displayHostPort(actualAddr)

	baseURL := newBaseURL(localURL)
	if *publicURL != "" {
		baseURL.set(strings.TrimRight(*publicURL, "/"))
	}

	srv := &http.Server{
		Handler: simplehttp.New(simplehttp.Config{
			BaseURL:    baseURL.get,
			ListenAddr: actualAddr,
			SkillMD:    assets.Skill(),
		}, svc).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- srv.Serve(ln)
	}()

	var tunnelStop func()
	if tunnelName != "" && *publicURL == "" {
		pub, stopFn, err := tunnel.Start(ctx, tunnelName, localURL)
		if err != nil {
			fmt.Fprintf(stderr, "atr serve: tunnel %s failed: %v\n", tunnelName, err)
			fmt.Fprintln(stderr, "atr serve: continuing locally; fix the helper or pass --public-url https://<host> to bring your own tunnel")
		} else {
			tunnelStop = stopFn
			baseURL.set(pub)
			fmt.Fprintf(stdout, "Tunnel: %s (%s)\n", pub, tunnelName)
		}
	}

	base := baseURL.get()
	fmt.Fprintln(stdout, "Atrium is running")
	fmt.Fprintf(stdout, "Local URL: %s\n", localURL)
	fmt.Fprintf(stdout, "Public URL: %s\n", base)
	fmt.Fprintf(stdout, "Room: %s (%s)\n", roomFile.RoomName, roomFile.RoomID)
	fmt.Fprintf(stdout, "Human link: %s/chat#%s\n", base, roomFile.HumanToken)
	fmt.Fprintf(stdout, "Agent link: %s/agent#%s\n", base, roomFile.AgentToken)
	fmt.Fprintf(stdout, "Config dir: %s\n", *configDir)
	if svcCfg.StatePath != "" {
		fmt.Fprintf(stdout, "State file: %s (survives restart when this room is resumed)\n", svcCfg.StatePath)
	} else {
		fmt.Fprintln(stdout, "State persistence disabled (--state-dir is empty); history clears on restart.")
	}
	fmt.Fprintf(stdout, "Resume this room later with: atr serve --room-name %s\n", roomFile.RoomName)

	var exitCode int
	select {
	case <-ctx.Done():
	case err := <-serveErr:
		if err != nil && err != http.ErrServerClosed {
			fmt.Fprintf(stderr, "atr serve: %v\n", err)
			exitCode = 1
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = srv.Shutdown(shutdownCtx)
	cancel()
	svc.Close()
	if tunnelStop != nil {
		tunnelStop()
	}
	return exitCode
}

// normalizeTunnelArgs rewrites the optional-value --tunnel flag so that
// `--tunnel` alone selects cloudflared, while `--tunnel <helper>` selects that
// helper. Go's flag package cannot express an optional string value directly.
func normalizeTunnelArgs(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--tunnel" || a == "-tunnel" {
			if i+1 < len(args) && isTunnelProvider(args[i+1]) {
				out = append(out, "--tunnel="+args[i+1])
				i++
			} else {
				out = append(out, "--tunnel=cloudflared")
			}
			continue
		}
		out = append(out, a)
	}
	return out
}

func isTunnelProvider(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "cloudflared", "tunnelmole", "pinggy", "tailscale", "ngrok":
		return true
	}
	return false
}

// Skill prints the embedded agent skill document; `atr skill`.
func Skill(stdout io.Writer) int {
	_, err := io.WriteString(stdout, assets.Skill())
	if err != nil {
		return 1
	}
	if !strings.HasSuffix(assets.Skill(), "\n") {
		_, _ = io.WriteString(stdout, "\n")
	}
	return 0
}

// resolveRoom returns the room config for a requested name, or creates a new
// room when the name is empty (random new room every start) or not found.
// Room configs live in <config-dir>/rooms/<room-id>.json; a legacy
// <config-dir>/room.json is still read when its name matches.
func resolveRoom(configDir, requestedName string) (*roomstate.File, error) {
	roomsDir := filepath.Join(configDir, "rooms")
	if requestedName != "" {
		if file, err := findRoomByName(roomsDir, requestedName); err != nil {
			return nil, err
		} else if file != nil {
			return file, nil
		}
		legacyPath := filepath.Join(configDir, "room.json")
		if file, ok, err := roomstate.Load(legacyPath); err != nil {
			return nil, fmt.Errorf("load legacy room state: %w", err)
		} else if ok && file.RoomName == requestedName {
			if err := saveRoomFile(roomsDir, file); err != nil {
				return nil, fmt.Errorf("migrate legacy room state: %w", err)
			}
			return file, nil
		}
		return newRoomFile(requestedName, roomsDir)
	}
	for attempt := 0; attempt < 16; attempt++ {
		name, err := randomRoomName()
		if err != nil {
			return nil, fmt.Errorf("generate room name: %w", err)
		}
		existing, err := findRoomByName(roomsDir, name)
		if err != nil {
			return nil, err
		}
		if existing != nil {
			continue
		}
		return newRoomFile(name, roomsDir)
	}
	return nil, fmt.Errorf("generate unique room name failed")
}

func findRoomByName(roomsDir, name string) (*roomstate.File, error) {
	entries, err := os.ReadDir(roomsDir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read rooms dir: %w", err)
	}
	var found *roomstate.File
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		file, ok, err := roomstate.Load(filepath.Join(roomsDir, entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("load room %s: %w", entry.Name(), err)
		}
		if !ok || file.RoomName != name {
			continue
		}
		if found != nil && found.RoomID != file.RoomID {
			return nil, fmt.Errorf("duplicate room name %q", name)
		}
		found = file
	}
	return found, nil
}

func newRoomFile(roomName, roomsDir string) (*roomstate.File, error) {
	idBytes, err := security.RandomToken(6)
	if err != nil {
		return nil, fmt.Errorf("generate room id: %w", err)
	}
	humanToken, err := security.RandomToken(18)
	if err != nil {
		return nil, fmt.Errorf("generate human link token: %w", err)
	}
	agentToken, err := security.RandomToken(18)
	if err != nil {
		return nil, fmt.Errorf("generate agent link token: %w", err)
	}
	file := &roomstate.File{
		RoomID:     "room_" + idBytes,
		RoomName:   roomName,
		HumanToken: humanToken,
		AgentToken: agentToken,
		CreatedAt:  time.Now().UTC(),
	}
	if err := saveRoomFile(roomsDir, file); err != nil {
		return nil, fmt.Errorf("save room state: %w", err)
	}
	return file, nil
}

func saveRoomFile(roomsDir string, file *roomstate.File) error {
	return roomstate.Save(filepath.Join(roomsDir, file.RoomID+".json"), file)
}

func randomRoomName() (string, error) {
	buf := make([]byte, 2)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "atrium-room-" + hex.EncodeToString(buf), nil
}

func stateFilePath(stateDir, roomID string) string {
	if strings.TrimSpace(stateDir) == "" {
		return ""
	}
	return filepath.Join(stateDir, roomID+".json")
}

func displayHostPort(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

// baseURL keeps a dynamic public/local base URL for HTML/Link building; it is
// updated when a tunnel reports its URL.
type baseURLHolder struct {
	mu   sync.RWMutex
	base string
}

func newBaseURL(initial string) *baseURLHolder {
	b := &baseURLHolder{}
	b.set(initial)
	return b
}

func (b *baseURLHolder) set(v string) {
	b.mu.Lock()
	b.base = strings.TrimRight(v, "/")
	b.mu.Unlock()
}

func (b *baseURLHolder) get() string {
	b.mu.RLock()
	v := b.base
	b.mu.RUnlock()
	return v
}
