// Package simpleserve wires the v1-simple chat room: stable link tokens from
// room.json, runtime state persisted under --state-dir (default /tmp/atrium),
// HTTP/SSE server, and cloudflared tunnel.
package simpleserve

import (
	"context"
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
	roomName := fs.String("room-name", "atrium-room", "visible room name")
	maxHistory := fs.Int("max-history", 500, "message history size (10..1000)")
	stateDir := fs.String("state-dir", "/tmp/atrium", "runtime state dir (default /tmp/atrium; empty disables persistence)")
	tunnelFlag := fs.Bool("tunnel", false, "expose the room through cloudflared")
	publicURL := fs.String("public-url", "", "public base URL (overrides --tunnel)")
	listenOnly := fs.Bool("local", false, "serve on localhost even if --tunnel is set (diagnostic)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *listenOnly {
		*tunnelFlag = false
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

	roomFile, err := loadOrCreateRoom(*configDir, *roomName)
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
	if *tunnelFlag && *publicURL == "" {
		name, ok := tunnel.Detect()
		if !ok || name != "cloudflared" {
			fmt.Fprintln(stderr, "atr serve: cloudflared not found. Install cloudflared from https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/ or pass --public-url https://<host> to bring your own tunnel")
		} else {
			pub, stopFn, err := tunnel.Start(ctx, name, localURL)
			if err != nil {
				fmt.Fprintf(stderr, "atr serve: tunnel %s failed: %v\n", name, err)
			} else {
				tunnelStop = stopFn
				baseURL.set(pub)
				fmt.Fprintf(stdout, "Tunnel: %s (%s)\n", pub, name)
			}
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
		fmt.Fprintf(stdout, "State file: %s (survives restart; /tmp clears on reboot)\n", svcCfg.StatePath)
	} else {
		fmt.Fprintln(stdout, "State persistence disabled (--state-dir is empty); history clears on restart.")
	}
	fmt.Fprintln(stdout, "Links stay the same across restarts.")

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

// roomFile path is `<config-dir>/room.json`; one room per config dir.
func loadOrCreateRoom(configDir, roomName string) (*roomstate.File, error) {
	path := filepath.Join(configDir, "room.json")
	file, ok, err := roomstate.Load(path)
	if err != nil {
		return nil, fmt.Errorf("load room state: %w", err)
	}
	if ok {
		if file.RoomName != roomName {
			// Keep existing room name to avoid silent room identity changes.
			roomName = file.RoomName
		}
		file.RoomName = roomName
		return file, nil
	}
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
	file = &roomstate.File{
		RoomID:     "room_" + idBytes,
		RoomName:   roomName,
		HumanToken: humanToken,
		AgentToken: agentToken,
		CreatedAt:  time.Now().UTC(),
	}
	if err := roomstate.Save(path, file); err != nil {
		return nil, fmt.Errorf("save room state: %w", err)
	}
	return file, nil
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
