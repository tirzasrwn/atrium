package simple

import "sync"

// subscriber is one event stream consumer. The hub goroutine owns the
// subscriber registry and is the only closer of subscriber channels. start
// is the publish order the subscriber begins at; queued publishes older
// than start are skipped by the hub.
type subscriber struct {
	ch       chan Event
	memberID string
	start    int64
	dead     chan struct{} // closed alongside ch, lets watchers stop early
	once     sync.Once
}

func (sub *subscriber) close() {
	sub.once.Do(func() {
		close(sub.ch)
		close(sub.dead)
	})
}

// queuedEvent pairs an event with its publish order so late-processing
// publishes (already queued before a subscriber registered) can be skipped.
type queuedEvent struct {
	order int64
	ev    Event
}

// hub fans room events out to subscribers. Publishes are fire-and-forget:
// events are dropped, never blocked, when a subscriber's buffer is full.
// The run goroutine is the single owner/mutator of the subs map, so request
// goroutines share no locks with it.
type hub struct {
	reg   chan registerReq
	unreg chan *subscriber
	pub   chan queuedEvent
	tgt   chan targetReq
	qry   chan chan map[string]bool
	done  chan struct{}
	once  sync.Once
	subs  map[*subscriber]bool
}

// registerReq is a synchronous stream registration; the hub replies once
// the subscriber is in the map so no publish can race ahead of it.
type registerReq struct {
	sub   *subscriber
	start int64 // publish order the stream begins at; older items skipped
	ok    chan bool
}

// targetReq closes every stream of one member, synchronously.
type targetReq struct {
	memberID string
	done     chan struct{}
}

const (
	unregBuffer = 32
	pubBuffer   = 256
)

func newHub() *hub {
	return &hub{
		reg:   make(chan registerReq),
		unreg: make(chan *subscriber, unregBuffer),
		pub:   make(chan queuedEvent, pubBuffer),
		tgt:   make(chan targetReq),
		qry:   make(chan chan map[string]bool),
		done:  make(chan struct{}),
		subs:  map[*subscriber]bool{},
	}
}

func (h *hub) run() {
	for {
		select {
		case req := <-h.reg:
			req.sub.start = req.start
			h.subs[req.sub] = true
			req.ok <- true
		case sub := <-h.unreg:
			h.drop(sub)
		case item := <-h.pub:
			for sub := range h.subs {
				if item.order <= sub.start {
					continue
				}
				select {
				case sub.ch <- item.ev:
				default:
				}
			}
		case req := <-h.tgt:
			closed := Event{Type: EventClosed}
			for sub := range h.subs {
				if sub.memberID != req.memberID {
					continue
				}
				select {
				case sub.ch <- closed:
				default:
				}
				h.drop(sub)
			}
			close(req.done)
		case reply := <-h.qry:
			set := make(map[string]bool, len(h.subs))
			for sub := range h.subs {
				set[sub.memberID] = true
			}
			reply <- set
		case <-h.done:
			for sub := range h.subs {
				sub.close()
			}
			clear(h.subs)
			return
		}
	}
}

// drop closes and forgets a subscriber; safe to call twice.
func (h *hub) drop(sub *subscriber) {
	if sub == nil {
		return
	}
	delete(h.subs, sub)
	sub.close()
}

func (h *hub) register(memberID string, start int64) *subscriber {
	sub := &subscriber{
		ch:       make(chan Event, sseBuffer),
		memberID: memberID,
		dead:     make(chan struct{}),
	}
	req := registerReq{sub: sub, start: start, ok: make(chan bool, 1)}
	select {
	case h.reg <- req:
		select {
		case <-req.ok:
			return sub
		case <-h.done:
			return nil
		}
	case <-h.done:
		return nil
	}
}

func (h *hub) unregister(sub *subscriber) {
	select {
	case h.unreg <- sub:
	case <-h.done:
	}
}

func (h *hub) publish(item queuedEvent) {
	select {
	case h.pub <- item:
	default:
	}
}

// closeMember synchronously delivers a closed event to the member's streams
// and shuts them. It blocks only on the hub, which never blocks on it.
func (h *hub) closeMember(memberID string) {
	req := targetReq{memberID: memberID, done: make(chan struct{})}
	select {
	case h.tgt <- req:
		select {
		case <-req.done:
		case <-h.done:
		}
	case <-h.done:
	}
}

// subscribedMembers reports which member IDs have at least one live stream.
func (h *hub) subscribedMembers() map[string]bool {
	reply := make(chan map[string]bool, 1)
	select {
	case h.qry <- reply:
		select {
		case set := <-reply:
			return set
		case <-h.done:
			return nil
		}
	case <-h.done:
		return nil
	}
}

func (h *hub) close() {
	h.once.Do(func() { close(h.done) })
}

// messagesSince returns history entries with seq > threshold, ascending.
func messagesSince(history []Message, threshold int64) []Message {
	out := make([]Message, 0, len(history))
	for _, m := range history {
		if m.Seq > threshold {
			out = append(out, copyMessage(m))
		}
	}
	return out
}
