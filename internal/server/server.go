package server

import (
	"context"
	"crypto/subtle"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"atrium/assets"
	"atrium/internal/config"
	"atrium/internal/export"
	"atrium/internal/httpapi"
	"atrium/internal/markdown"
	"atrium/internal/model"
	"atrium/internal/room"
	"atrium/internal/security"
	"atrium/internal/store"
	"atrium/internal/tunnel"
)

// Run implements `atr serve`. It blocks until SIGINT/SIGTERM or a fatal server
// error, then gracefully shuts down, writes the markdown export, and closes DB.
func Run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("atr serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	addr := fs.String("addr", "127.0.0.1:8787", "listen address")
	dbPath := fs.String("db", "", "SQLite database path (default <config-dir>/atrium.db)")
	hostName := fs.String("host-name", "host", "host human display name")
	publicURL := fs.String("public-url", "", "public base URL (overrides tunnel detection)")
	useTunnel := fs.Bool("tunnel", false, "start a tunnel helper (cloudflared, tailscale, ngrok)")
	exportDir := fs.String("export-dir", ".", "directory for automatic markdown export on shutdown")
	configDirFlag := fs.String("config-dir", "", "config directory (default $ATR_CONFIG_DIR or ~/.config/atr)")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	logger := slog.New(slog.NewJSONHandler(stderr, nil))

	cfgDir, err := config.ConfigDir(*configDirFlag)
	if err != nil {
		fmt.Fprintf(stderr, "atr serve: %v\n", err)
		return 1
	}
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		fmt.Fprintf(stderr, "atr serve: config dir: %v\n", err)
		return 1
	}
	_ = os.Chmod(cfgDir, 0o700)

	adminToken, err := ensureAdminToken(cfgDir)
	if err != nil {
		fmt.Fprintf(stderr, "atr serve: admin token: %v\n", err)
		return 1
	}

	if *dbPath == "" {
		*dbPath = filepath.Join(cfgDir, "atrium.db")
	}
	st, err := store.Open(*dbPath)
	if err != nil {
		fmt.Fprintf(stderr, "atr serve: open db: %v\n", err)
		return 1
	}
	defer st.Close()

	svc, err := room.New(st, model.Config{
		HostName:   *hostName,
		AdminToken: adminToken,
	})
	if err != nil {
		fmt.Fprintf(stderr, "atr serve: room service: %v\n", err)
		return 1
	}

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		fmt.Fprintf(stderr, "atr serve: listen %s: %v\n", *addr, err)
		return 1
	}
	actualAddr := ln.Addr().String()
	localURL := "http://" + displayHostPort(actualAddr)

	var baseMu sync.RWMutex
	base := localURL
	if *publicURL != "" {
		base = strings.TrimRight(*publicURL, "/")
	}
	getBase := func() string {
		baseMu.RLock()
		defer baseMu.RUnlock()
		return base
	}
	setBase := func(v string) {
		baseMu.Lock()
		base = strings.TrimRight(v, "/")
		baseMu.Unlock()
	}

	handler := httpapi.New(httpapi.Config{
		BaseURL:        getBase,
		ListenAddr:     actualAddr,
		SkillMD:        assets.Skill(),
		RenderMarkdown: markdown.Render,
		IsAdminToken: func(tok string) bool {
			return subtle.ConstantTimeCompare([]byte(tok), []byte(adminToken)) == 1
		},
	}, svc).Handler()

	httpSrv := &http.Server{
		Handler:           requestLogger(logger, handler),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- httpSrv.Serve(ln)
	}()

	var tunnelStop func()
	if *useTunnel && *publicURL == "" {
		name, ok := tunnel.Detect()
		if !ok {
			fmt.Fprintln(stderr, "atr serve: tunnel helper not found. Install cloudflared, tailscale, or ngrok, or run your own tunnel and pass --public-url https://<host>")
		} else {
			pub, stopFn, err := tunnel.Start(ctx, name, localURL)
			if err != nil {
				fmt.Fprintf(stderr, "atr serve: tunnel %s failed: %v\n", name, err)
			} else {
				tunnelStop = stopFn
				setBase(pub)
				logger.Info("tunnel started", "helper", name, "public_url", pub)
			}
		}
	}

	roomInfo, _ := svc.Room(context.Background())
	roomID := roomInfo.ID
	currentBase := getBase()
	fmt.Fprintf(stdout, "Atrium is running\n")
	fmt.Fprintf(stdout, "Local URL: %s\n", localURL)
	fmt.Fprintf(stdout, "Public URL: %s\n", currentBase)
	fmt.Fprintf(stdout, "Room ID: %s\n", roomID)
	fmt.Fprintf(stdout, "Room URL: %s/r/%s\n", currentBase, roomID)
	fmt.Fprintf(stdout, "Admin token: %s\n", adminToken)
	fmt.Fprintf(stdout, "Admin link (local only): %s/admin#%s\n", localURL, adminToken)
	fmt.Fprintf(stdout, "DB: %s\n", *dbPath)
	fmt.Fprintf(stdout, "Config dir: %s\n", cfgDir)
	fmt.Fprintf(stdout, "Next: open the Admin link locally -> Manage -> create an observer invite or an agent join link. Agents join over HTTP/curl with the link; no CLI install is needed.\n")
	logger.Info("server started", "addr", actualAddr, "room_id", roomID, "public_url", currentBase)

	var exitCode int
	select {
	case <-ctx.Done():
		logger.Info("shutdown requested")
	case err := <-serveErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintf(stderr, "atr serve: %v\n", err)
			exitCode = 1
		}
	}

	if closer, ok := any(svc).(interface{ Close() }); ok {
		closer.Close()
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = httpSrv.Shutdown(shutdownCtx)
	cancel()
	if tunnelStop != nil {
		tunnelStop()
	}

	// Best-effort final export before closing the database.
	expCtx, expCancel := context.WithTimeout(context.Background(), 5*time.Second)
	if roomID != "" {
		if md, err := svc.ExportMarkdown(expCtx); err != nil {
			fmt.Fprintf(stderr, "atr serve: export failed: %v\n", err)
			if exitCode == 0 {
				exitCode = 1
			}
		} else if path, err := writeExport(*exportDir, roomID, md); err != nil {
			fmt.Fprintf(stderr, "atr serve: write export: %v\n", err)
			if exitCode == 0 {
				exitCode = 1
			}
		} else {
			fmt.Fprintf(stdout, "Exported: %s\n", path)
		}
	}
	expCancel()

	logger.Info("server stopped")
	return exitCode
}

func ensureAdminToken(cfgDir string) (string, error) {
	path := filepath.Join(cfgDir, "admin-token")
	if b, err := os.ReadFile(path); err == nil {
		if tok := strings.TrimSpace(string(b)); tok != "" {
			_ = os.Chmod(path, 0o600)
			return tok, nil
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}
	tok, err := security.RandomToken(32)
	if err != nil {
		return "", err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(tok+"\n"), 0o600); err != nil {
		return "", err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return tok, nil
}

func writeExport(dir, roomID, md string) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, export.Filename(roomID, time.Now()))
	if err := os.WriteFile(path, []byte(md), 0o644); err != nil {
		return "", err
	}
	return path, nil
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

type loggingWriter struct {
	http.ResponseWriter
	status int
}

func (l *loggingWriter) WriteHeader(code int) {
	l.status = code
	l.ResponseWriter.WriteHeader(code)
}

func (l *loggingWriter) Flush() {
	if f, ok := l.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (l *loggingWriter) Unwrap() http.ResponseWriter { return l.ResponseWriter }

func requestLogger(logger *slog.Logger, next http.Handler) http.Handler {
	var reqSeq atomic.Int64
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		lw := &loggingWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(lw, r)
		logger.Info("http request",
			"id", reqSeq.Add(1),
			"method", r.Method,
			"path", r.URL.Path,
			"status", lw.status,
			"duration_ms", time.Since(start).Milliseconds(),
		)
	})
}
