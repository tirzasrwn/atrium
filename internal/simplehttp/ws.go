package simplehttp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/gorilla/websocket"

	"atrium/internal/model"
	"atrium/internal/simple"
)

var wsUpgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 4096,
}

// wsBacklog is the first frame sent to an agent that missed room messages
// while offline. Human UI clients never receive it.
type wsBacklog struct {
	Type     string           `json:"type"`
	Messages []simple.Message `json:"messages"`
}

type wsInbound struct {
	Type string `json:"type"`
	Text string `json:"text"`
	Seq  int64  `json:"seq"`
}

// handleWSInbound applies one client JSON frame (`typing` or `ack`). Invalid
// frames and domain errors are ignored so the reader keeps processing; only a
// rate-limit violation is returned so the caller can close the stream.
func (s *Server) handleWSInbound(member simple.Member, data []byte) error {
	var frame wsInbound
	if err := json.Unmarshal(data, &frame); err != nil {
		return nil
	}
	switch frame.Type {
	case simple.EventTyping:
		if err := s.limits.allowErr("typing", member.ID); err != nil {
			return err
		}
		_ = s.svc.Typing(member, frame.Text)
	case simple.EventAck:
		if err := s.limits.allowErr("ack", member.ID); err != nil {
			return err
		}
		_, _ = s.svc.Ack(member, frame.Seq)
	}
	return nil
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
	if err := s.streams.acquire(q.member.ID); err != nil {
		writeError(w, err)
		return
	}
	defer s.streams.release(q.member.ID)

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

	// Agents may have been offline while messages arrived. Replay all pending
	// room messages in one `backlog` frame before streaming live events, then
	// advance the per-member WebSocket cursor. Human UI already fetches history
	// over REST and does not need replay.
	var backlogMaxSeq int64
	if q.member.Kind == simple.KindAgent {
		pending := s.pendingMessages(q.member.ID)
		if len(pending) > 0 {
			missed := make([]simple.Message, 0, len(pending))
			for _, m := range pending {
				if m.FromID != q.member.ID {
					missed = append(missed, m)
				}
			}
			if len(missed) > 0 {
				_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
				if err := conn.WriteJSON(wsBacklog{Type: "backlog", Messages: missed}); err != nil {
					return
				}
			}
			backlogMaxSeq = pending[len(pending)-1].Seq
			s.svc.MarkDelivered(q.member.ID, backlogMaxSeq)
		}
	}

	// Gorilla requires a reader to process close frames and detect disconnects.
	// Clients may also send inbound `typing` and `ack` JSON frames here; bad
	// frames are ignored without closing the stream.
	go func() {
		defer cancel()
		conn.SetReadLimit(4096)
		_ = conn.SetReadDeadline(time.Now().Add(s.wsPongWait))
		conn.SetPongHandler(func(string) error {
			return conn.SetReadDeadline(time.Now().Add(s.wsPongWait))
		})
		for {
			msgType, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			_ = conn.SetReadDeadline(time.Now().Add(s.wsPongWait))
			if msgType != websocket.TextMessage {
				continue
			}
			if err := s.handleWSInbound(q.member, data); err != nil {
				retry := 1
				var me *model.Error
				if errors.As(err, &me) && me.RetryAfter > 0 {
					retry = me.RetryAfter
				}
				_ = conn.WriteControl(websocket.CloseMessage,
					websocket.FormatCloseMessage(websocket.ClosePolicyViolation,
						fmt.Sprintf("rate_limited; retry after %ds", retry)),
					time.Now().Add(2*time.Second))
				return
			}
		}
	}()

	ping := time.NewTicker(s.wsPingPeriod)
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
			if ev.Type == simple.EventMessage && ev.Seq > 0 && ev.Seq <= backlogMaxSeq {
				continue
			}
			ownAgentMessage := q.member.Kind == simple.KindAgent &&
				ev.Type == simple.EventMessage && ev.Message != nil && ev.Message.FromID == q.member.ID
			if !ownAgentMessage {
				_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
				if err := conn.WriteJSON(ev); err != nil {
					return
				}
			}
			if ev.Type == simple.EventMessage && ev.Seq > 0 {
				s.svc.MarkDelivered(q.member.ID, ev.Seq)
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
