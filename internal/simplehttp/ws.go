package simplehttp

import (
	"context"
	"net/http"
	"time"

	"github.com/gorilla/websocket"

	"atrium/internal/simple"
)

var wsUpgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 4096,
}

// handleWS upgrades an authenticated member to a realtime WebSocket stream.
// Humans authenticate with the HttpOnly session cookie (browsers send it
// automatically); agents authenticate with Authorization: Bearer <token>.
// The server sends one JSON Event per text frame (message/member/notice/
// closed) and closes the socket when the member is kicked, leaves, or the
// room shuts down.
func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	q, err := s.authenticate(r)
	if err != nil {
		writeError(w, err)
		return
	}

	upgrader := wsUpgrader
	upgrader.CheckOrigin = func(req *http.Request) bool {
		origin := req.Header.Get("Origin")
		if origin == "" {
			return true // non-browser WS clients (curl/Python/agents)
		}
		return s.checkOrigin(req) == nil
	}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	events, err := s.svc.Subscribe(ctx, q.member)
	if err != nil {
		_ = conn.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.ClosePolicyViolation, "unauthorized"),
			time.Now().Add(2*time.Second))
		return
	}

	// Gorilla requires a reader to process close frames and detect disconnects.
	// Clients do not send application frames on this stream.
	go func() {
		defer cancel()
		conn.SetReadLimit(4096)
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()

	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-events:
			if !ok {
				_ = conn.WriteControl(websocket.CloseMessage,
					websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""),
					time.Now().Add(2*time.Second))
				return
			}
			_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := conn.WriteJSON(ev); err != nil {
				return
			}
			if ev.Type == simple.EventClosed {
				_ = conn.WriteControl(websocket.CloseMessage,
					websocket.FormatCloseMessage(websocket.CloseNormalClosure, "closed"),
					time.Now().Add(2*time.Second))
				return
			}
		case <-ping.C:
			_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)); err != nil {
				return
			}
		}
	}
}
