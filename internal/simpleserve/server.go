// Package simpleserve wires the v1-simple chat room: stable link tokens from
// room.json, runtime state persisted under --state-dir (default /tmp/atrium),
// HTTP/SSE server, and tunnel helpers (tailscale default, cloudflared).
package simpleserve

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"atrium/assets"
	"atrium/internal/chats"
	"atrium/internal/keep"
	"atrium/internal/roomstate"
	"atrium/internal/security"
	"atrium/internal/simple"
	"atrium/internal/simplehttp"
	"atrium/internal/tunnel"
)

// Run implements `atr serve`; it blocks until SIGINT/SIGTERM or a fatal error.
func Run(args []string, stdout, stderr io.Writer) int {
	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	return run(ctx, args, stdout, stderr)
}

// run is Run with an injectable cancellation context (used by tests and Run).
func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("atr serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		w := fs.Output()
		fmt.Fprintln(w, "Usage: atr serve [flags]")
		fmt.Fprintln(w, "Start the Atrium chat room server. Flags:")
		fs.VisitAll(func(f *flag.Flag) {
			def := f.DefValue
			if def == "" {
				def = "empty"
			}
			fmt.Fprintf(w, "  --%s\n        %s (default %s)\n", f.Name, f.Usage, def)
		})
	}
	addr := fs.String("addr", "127.0.0.1:8787", "listen address (host:port); defaults to localhost only")
	configDir := fs.String("config-dir", "", "config directory for room link files (default $ATR_CONFIG_DIR or ~/.config/atrium)")
	roomName := fs.String("room-name", "", "room name to resume or create; empty starts a new random room each run (mutually exclusive with --chat)")
	chatSlugFlag := fs.String("chat", "", "kept chat slug to open from the user data directory (mutually exclusive with --room-name)")
	maxHistory := fs.Int("max-history", 500, "message history ring size, clamped to 10..1000")
	stateDir := fs.String("state-dir", "/tmp/atrium", "runtime state directory (default /tmp/atrium; empty string disables persistence and uses an ephemeral blob dir)")
	tunnelFlag := fs.String("tunnel", "", "expose the room through a tunnel helper: tailscale (default when flag is given without a value) or cloudflared")
	publicURL := fs.String("public-url", "", "own public base URL, bare https://host[:port] origin (no path/query/fragment/userinfo); overrides --tunnel")
	listenOnly := fs.Bool("local", false, "disable tunneling and --public-url even if passed; serve on the local listener only (diagnostic)")
	if err := fs.Parse(normalizeTunnelArgs(args)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	tunnelName := strings.ToLower(strings.TrimSpace(*tunnelFlag))
	if tunnelName == "true" {
		tunnelName = "tailscale"
	}
	if tunnelName == "false" {
		tunnelName = ""
	}
	if *listenOnly {
		tunnelName = ""
		*publicURL = ""
	}
	if strings.TrimSpace(*publicURL) != "" {
		normalized, err := tunnel.NormalizePublicURL(*publicURL)
		if err != nil {
			fmt.Fprintf(stderr, "atr serve: invalid --public-url: %v\n", err)
			return 2
		}
		*publicURL = normalized
	}
	if *maxHistory < 10 {
		*maxHistory = 10
	}
	if *maxHistory > 1000 {
		*maxHistory = 1000
	}
	chatSupplied := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "chat" {
			chatSupplied = true
		}
	})
	chatSlug := strings.TrimSpace(*chatSlugFlag)
	if chatSupplied && chatSlug == "" {
		fmt.Fprintln(stderr, "atr serve: --chat requires a non-empty chat name")
		return 2
	}
	if chatSlug != "" && strings.TrimSpace(*roomName) != "" {
		fmt.Fprintln(stderr, "atr serve: --chat and --room-name are mutually exclusive; pick one")
		return 2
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

	var roomFile *roomstate.File
	var keptChatDir string
	var chatRoot string
	keptStart := chatSlug != ""
	if keptStart {
		root, rootErr := chats.DefaultRoot()
		if rootErr != nil {
			fmt.Fprintf(stderr, "atr serve: resolve kept chats root: %v\n", rootErr)
			return 1
		}
		chatRoot = root
		if !chats.ValidName(chatSlug) {
			fmt.Fprintf(stderr, "atr serve: chat not found: invalid chat name %q\n", chatSlug)
			return 1
		}
		keptChatDir = chats.Dir(chatRoot, chatSlug)
		info, statErr := os.Lstat(keptChatDir)
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				fmt.Fprintf(stderr, "atr serve: chat not found: %s (%s)\n", chatSlug, keptChatDir)
			} else {
				fmt.Fprintf(stderr, "atr serve: stat kept chat %s: %v\n", keptChatDir, statErr)
			}
			return 1
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			fmt.Fprintf(stderr, "atr serve: kept chat %s is malformed: not a directory\n", keptChatDir)
			return 1
		}
		file, ok, loadErr := roomstate.Load(filepath.Join(keptChatDir, "room.json"))
		if loadErr != nil {
			fmt.Fprintf(stderr, "atr serve: kept chat %s is malformed: %v\n", keptChatDir, loadErr)
			return 1
		}
		if !ok {
			fmt.Fprintf(stderr, "atr serve: kept chat %s is malformed: missing room.json\n", keptChatDir)
			return 1
		}
		stateInfo, stateErr := os.Lstat(filepath.Join(keptChatDir, "state.json"))
		if stateErr != nil {
			fmt.Fprintf(stderr, "atr serve: kept chat %s is malformed: missing state.json: %v\n", keptChatDir, stateErr)
			return 1
		}
		if stateInfo.Mode()&os.ModeSymlink != 0 || !stateInfo.Mode().IsRegular() {
			fmt.Fprintf(stderr, "atr serve: kept chat %s is malformed: state.json is not a regular file\n", keptChatDir)
			return 1
		}
		roomFile = file
	} else {
		if root, rootErr := chats.DefaultRoot(); rootErr == nil {
			chatRoot = root
		}
		resolved, resolveErr := resolveRoom(*configDir, strings.TrimSpace(*roomName))
		if resolveErr != nil {
			fmt.Fprintf(stderr, "atr serve: %v\n", resolveErr)
			return 1
		}
		roomFile = resolved
	}

	statePath := stateFilePath(*stateDir, roomFile.RoomID)
	if keptStart {
		statePath = filepath.Join(keptChatDir, "state.json")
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
		StatePath:      statePath,
		LockPath:       roomLockPath(*configDir, roomFile.RoomID),
		OnPersistenceError: func(err error) {
			fmt.Fprintf(stderr, "atr serve: WARNING: state persistence error: %v\n", err)
		},
	}
	svc, err := simple.New(svcCfg)
	if err != nil {
		fmt.Fprintf(stderr, "atr serve: %v\n", err)
		return 1
	}
	// GC only after the current room holds its exclusive lock and loaded state,
	// so another starting/resumed room cannot be deleted before it locks.
	gcRoomArtifacts(*configDir, *stateDir, roomFile.RoomID, time.Now())

	keepMgr := &keep.Manager{
		Svc:            svc,
		Root:           chatRoot,
		ConfigDir:      *configDir,
		StateDir:       *stateDir,
		RoomFile:       roomFile,
		RoomConfigPath: filepath.Join(*configDir, "rooms", roomFile.RoomID+".json"),
	}
	if keptStart {
		keepMgr.SetKeptAs(chatSlug)
	}

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		fmt.Fprintf(stderr, "atr serve: listen %s: %v\n", *addr, err)
		if closeErr := svc.CloseWithError(); closeErr != nil {
			fmt.Fprintf(stderr, "atr serve: close service: %v\n", closeErr)
		}
		return 1
	}
	actualAddr := ln.Addr().String()
	localURL := "http://" + displayHostPort(actualAddr)

	baseURL := newBaseURL(localURL)
	if *publicURL != "" {
		baseURL.set(strings.TrimRight(*publicURL, "/"))
	}

	srv := newHTTPServer(simplehttp.New(simplehttp.Config{
		BaseURL:    baseURL.get,
		ListenAddr: actualAddr,
		SkillMD:    assets.Skill(),
		CSRFSecret: svc.CSRFSecret(),
		Keep:       keepMgr,
	}, svc).Handler())

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- srv.Serve(ln)
	}()

	var tunnelStop func()
	var shuttingDown atomic.Bool
	if tunnelName != "" && *publicURL == "" {
		proc, err := tunnel.StartProcess(ctx, tunnelName, localURL)
		if err != nil {
			fmt.Fprintf(stderr, "atr serve: tunnel %s failed: %v\n", tunnelName, err)
			fmt.Fprintln(stderr, "atr serve: continuing locally; fix the helper or pass --public-url https://<host> to bring your own tunnel")
		} else if err := baseURL.setPublic(proc.URL); err != nil {
			proc.Stop()
			fmt.Fprintf(stderr, "atr serve: tunnel %s returned invalid URL %q: %v\n", tunnelName, proc.URL, err)
		} else {
			tunnelStop = proc.Stop
			fmt.Fprintf(stdout, "Tunnel: %s (%s)\n", proc.URL, tunnelName)
			go func() {
				select {
				case <-proc.Done():
					if shuttingDown.Load() || ctx.Err() != nil {
						return
					}
					baseURL.set(localURL)
					if exitErr := proc.WaitErr(); exitErr != nil {
						fmt.Fprintf(stderr, "atr serve: tunnel %s exited unexpectedly: %v; continuing locally at %s\n", tunnelName, exitErr, localURL)
					} else {
						fmt.Fprintf(stderr, "atr serve: tunnel %s exited unexpectedly; continuing locally at %s\n", tunnelName, localURL)
					}
				case <-ctx.Done():
				}
			}()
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
	if keptStart {
		fmt.Fprintf(stdout, "Chat dir: %s\n", keptChatDir)
	} else if svcCfg.StatePath != "" {
		fmt.Fprintf(stdout, "State file: %s (survives restart when this room is resumed)\n", svcCfg.StatePath)
	} else {
		fmt.Fprintln(stdout, statePersistenceDisabledMessage)
	}
	if keptStart {
		fmt.Fprintf(stdout, "Resume this kept chat later with: atr serve --chat %s\n", chatSlug)
	} else {
		fmt.Fprintf(stdout, "Resume this room later with: atr serve --room-name %s\n", roomFile.RoomName)
	}

	var exitCode int
	select {
	case <-ctx.Done():
	case err := <-serveErr:
		if err != nil && err != http.ErrServerClosed {
			fmt.Fprintf(stderr, "atr serve: %v\n", err)
			exitCode = 1
		}
	}

	shuttingDown.Store(true)
	if err := svc.CloseWithError(); err != nil {
		fmt.Fprintf(stderr, "atr serve: close service: %v\n", err)
		if exitCode == 0 {
			exitCode = 1
		}
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := srv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		if errors.Is(err, context.DeadlineExceeded) {
			fmt.Fprintln(stderr, "atr serve: shutdown timed out waiting for active connections")
		} else {
			fmt.Fprintf(stderr, "atr serve: shutdown: %v\n", err)
		}
		if exitCode == 0 {
			exitCode = 1
		}
	}
	cancel()
	if tunnelStop != nil {
		tunnelStop()
	}
	return exitCode
}

func newHTTPServer(handler http.Handler) *http.Server {
	return &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
}

// normalizeTunnelArgs rewrites the optional-value --tunnel flag so that
// `--tunnel` alone selects tailscale, while `--tunnel <helper>` selects that
// helper. Go's flag package cannot express an optional string value directly.
func normalizeTunnelArgs(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--tunnel" || a == "-tunnel" {
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				out = append(out, "--tunnel="+args[i+1])
				i++
			} else {
				out = append(out, "--tunnel=tailscale")
			}
			continue
		}
		out = append(out, a)
	}
	return out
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

// Chats implements `atr chats`: it lists kept chats from the user data
// directory, one per line, without taking any room lock.
func Chats(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("atr chats", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "Usage: atr chats")
		fmt.Fprintln(fs.Output(), "List kept chats: slug, message count, and last saved time.")
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintln(stderr, "atr chats: unexpected arguments")
		return 2
	}
	root, err := chats.DefaultRoot()
	if err != nil {
		fmt.Fprintf(stderr, "atr chats: resolve chats root: %v\n", err)
		return 1
	}
	infos, warnings, err := chats.ListWithWarnings(root)
	if err != nil {
		fmt.Fprintf(stderr, "atr chats: list kept chats: %v\n", err)
		return 1
	}
	for _, warning := range warnings {
		fmt.Fprintf(stderr, "atr chats: warning: %s\n", warning)
	}
	if len(infos) == 0 {
		fmt.Fprintln(stdout, "No kept chats.")
		return 0
	}
	for _, info := range infos {
		fmt.Fprintf(stdout, "%s\t%d messages\t%s\n", info.Name, info.Messages, info.Updated.Format(time.RFC3339))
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
			if corruptRoomName(legacyPath) == requestedName {
				return nil, fmt.Errorf("load legacy room state: %w", err)
			}
			log.Printf("atrium: skipping corrupt legacy room file %s: %v", legacyPath, err)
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
		path := filepath.Join(roomsDir, entry.Name())
		file, ok, err := roomstate.Load(path)
		if err != nil {
			if corruptRoomName(path) == name {
				return nil, fmt.Errorf("load room %s: %w", entry.Name(), err)
			}
			log.Printf("atrium: skipping corrupt room file %s: %v", path, err)
			continue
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

var roomNamePattern = regexp.MustCompile(`"room_name"\s*:\s*"((?:[^"\\]|\\.)*)"`)

// corruptRoomName makes a best-effort attempt to recover the room name from
// an unreadable/corrupt room file so only the matching room reports the error.
func corruptRoomName(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	m := roomNamePattern.FindSubmatch(data)
	if len(m) < 2 {
		return ""
	}
	var name string
	if err := json.Unmarshal([]byte(`"`+string(m[1])+`"`), &name); err != nil {
		return ""
	}
	return name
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

const statePersistenceDisabledMessage = "State persistence disabled (--state-dir is empty); runtime state and history stay in memory, and temporary attachment blobs are cleaned on shutdown."

func stateFilePath(stateDir, roomID string) string {
	if strings.TrimSpace(stateDir) == "" {
		return ""
	}
	return filepath.Join(stateDir, roomID+".json")
}

// roomLockPath is the exclusive single-writer lock identity for a room under
// the config directory. It is independent of --state-dir so --state-dir ""
// instances are still serialized.
func roomLockPath(configDir, roomID string) string {
	return filepath.Join(configDir, "rooms", roomID+".lock")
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

func (b *baseURLHolder) setPublic(raw string) error {
	normalized, err := tunnel.NormalizePublicURL(raw)
	if err != nil {
		return err
	}
	b.set(normalized)
	return nil
}

func (b *baseURLHolder) get() string {
	b.mu.RLock()
	v := b.base
	b.mu.RUnlock()
	return v
}
