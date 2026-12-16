// Package realtime provides a goroutine-owned event hub for one room.
package realtime

import (
	"context"
	"sync"

	"atrium/internal/model"
)

const subscriberBuffer = 64

// Subscriber describes a stream consumer registered with the hub.
// Match, when non-nil, filters events before delivery.
type Subscriber struct {
	Kind          string
	HumanID       string
	ParticipantID string
	Match         func(model.Event) bool
}

type sub struct {
	id    int
	info  Subscriber
	ch    chan model.Event
	match func(model.Event) bool
}

type cmdKind int

const (
	cmdRegister cmdKind = iota
	cmdUnregister
	cmdPublish
	cmdCloseParticipant
	cmdCloseHuman
	cmdHasParticipant
	cmdHasHuman
	cmdActiveParticipants
	cmdCount
)

type command struct {
	kind          cmdKind
	info          Subscriber
	id            int
	participantID string
	humanID       string
	event         model.Event
	reply         chan any
	ack           chan struct{}
}

// Hub fans events out to subscribers. The subscriber map is owned exclusively
// by the hub goroutine. Create with NewHub and call Close when done.
type Hub struct {
	cmd      chan command
	done     chan struct{}
	loopDone chan struct{}
	once     sync.Once
	nextID   int
}

// NewHub starts a hub goroutine. Call Close to stop it and close all streams.
func NewHub() *Hub {
	h := &Hub{
		cmd:      make(chan command, 256),
		done:     make(chan struct{}),
		loopDone: make(chan struct{}),
	}
	go h.run()
	return h
}

// Close stops the hub and closes every subscriber channel. Safe to call more
// than once.
func (h *Hub) Close() {
	h.once.Do(func() {
		close(h.done)
		<-h.loopDone
	})
}

// Subscribe registers a stream and returns its receive channel. The channel is
// closed when ctx is canceled, the hub closes, or CloseParticipant/CloseHuman
// targets the subscriber.
type registerReply struct {
	id int
	ch <-chan model.Event
}

func (h *Hub) Subscribe(ctx context.Context, info Subscriber) <-chan model.Event {
	reply := make(chan any, 1)
	select {
	case h.cmd <- command{kind: cmdRegister, info: info, reply: reply}:
	case <-h.done:
		return closedChan()
	}
	var res registerReply
	select {
	case v := <-reply:
		res = v.(registerReply)
	case <-h.done:
		return closedChan()
	}
	if res.id == 0 {
		return res.ch
	}

	go func() {
		select {
		case <-ctx.Done():
			h.unregister(res.id)
		case <-h.done:
		}
	}()
	return res.ch
}

func closedChan() <-chan model.Event {
	ch := make(chan model.Event)
	close(ch)
	return ch
}

func (h *Hub) unregister(id int) {
	select {
	case h.cmd <- command{kind: cmdUnregister, id: id}:
	case <-h.done:
	}
}

// Publish delivers an event to every matching subscriber without blocking.
// Slow subscribers may miss events when their buffer is full.
func (h *Hub) Publish(ev model.Event) {
	select {
	case h.cmd <- command{kind: cmdPublish, event: ev}:
	case <-h.done:
	}
}

// CloseParticipant closes every subscriber stream for participantID and waits
// until the hub has processed the close.
func (h *Hub) CloseParticipant(participantID string) {
	if participantID == "" {
		return
	}
	ack := make(chan struct{})
	select {
	case h.cmd <- command{kind: cmdCloseParticipant, participantID: participantID, ack: ack}:
	case <-h.done:
		return
	}
	select {
	case <-ack:
	case <-h.done:
	}
}

// CloseHuman closes every UI session stream for humanID and waits until the
// hub has processed the close. Participant streams owned by that human stay
// connected.
func (h *Hub) CloseHuman(humanID string) {
	if humanID == "" {
		return
	}
	ack := make(chan struct{})
	select {
	case h.cmd <- command{kind: cmdCloseHuman, humanID: humanID, ack: ack}:
	case <-h.done:
		return
	}
	select {
	case <-ack:
	case <-h.done:
	}
}

// HasParticipant reports whether an active SSE subscriber exists for
// participantID.
func (h *Hub) HasParticipant(participantID string) bool {
	reply := make(chan any, 1)
	select {
	case h.cmd <- command{kind: cmdHasParticipant, participantID: participantID, reply: reply}:
	case <-h.done:
		return false
	}
	select {
	case v := <-reply:
		ok, _ := v.(bool)
		return ok
	case <-h.done:
		return false
	}
}

// ActiveParticipants returns the distinct participant IDs with at least one
// active subscriber stream.
func (h *Hub) ActiveParticipants() []string {
	reply := make(chan any, 1)
	select {
	case h.cmd <- command{kind: cmdActiveParticipants, reply: reply}:
	case <-h.done:
		return nil
	}
	select {
	case v := <-reply:
		ids, _ := v.([]string)
		return ids
	case <-h.done:
		return nil
	}
}

// HasHuman reports whether an active UI stream exists for humanID.
func (h *Hub) HasHuman(humanID string) bool {
	reply := make(chan any, 1)
	select {
	case h.cmd <- command{kind: cmdHasHuman, humanID: humanID, reply: reply}:
	case <-h.done:
		return false
	}
	select {
	case v := <-reply:
		ok, _ := v.(bool)
		return ok
	case <-h.done:
		return false
	}
}

func isHumanStream(kind string) bool {
	return kind == model.ActorSession || kind == model.ActorAdminToken
}

func (h *Hub) run() {
	defer close(h.loopDone)
	subs := map[int]*sub{}
	defer func() {
		for _, s := range subs {
			close(s.ch)
		}
	}()
	for {
		select {
		case <-h.done:
			return
		case c := <-h.cmd:
			switch c.kind {
			case cmdRegister:
				h.nextID++
				id := h.nextID
				ch := make(chan model.Event, subscriberBuffer)
				subs[id] = &sub{id: id, info: c.info, ch: ch, match: c.info.Match}
				c.reply <- registerReply{id: id, ch: ch}
			case cmdUnregister:
				if s, ok := subs[c.id]; ok {
					delete(subs, c.id)
					close(s.ch)
				}
			case cmdPublish:
				for _, s := range subs {
					if s.match != nil && !s.match(c.event) {
						continue
					}
					select {
					case s.ch <- c.event:
					default:
					}
				}
			case cmdCloseParticipant:
				for id, s := range subs {
					if s.info.ParticipantID == c.participantID {
						delete(subs, id)
						close(s.ch)
					}
				}
				if c.ack != nil {
					close(c.ack)
				}
			case cmdCloseHuman:
				for id, s := range subs {
					if isHumanStream(s.info.Kind) && s.info.HumanID == c.humanID {
						delete(subs, id)
						close(s.ch)
					}
				}
				if c.ack != nil {
					close(c.ack)
				}
			case cmdHasParticipant:
				found := false
				for _, s := range subs {
					if s.info.ParticipantID == c.participantID {
						found = true
						break
					}
				}
				c.reply <- found
			case cmdHasHuman:
				found := false
				for _, s := range subs {
					if isHumanStream(s.info.Kind) && s.info.HumanID == c.humanID {
						found = true
						break
					}
				}
				c.reply <- found
			case cmdActiveParticipants:
				seen := map[string]struct{}{}
				ids := []string{}
				for _, s := range subs {
					if s.info.ParticipantID == "" {
						continue
					}
					if _, ok := seen[s.info.ParticipantID]; ok {
						continue
					}
					seen[s.info.ParticipantID] = struct{}{}
					ids = append(ids, s.info.ParticipantID)
				}
				c.reply <- ids
			case cmdCount:
				c.reply <- len(subs)
			}
		}
	}
}
