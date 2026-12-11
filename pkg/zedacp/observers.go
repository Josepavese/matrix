package zedacp

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const responseObserverDrainIdle = 250 * time.Millisecond

// notificationQueueBuffer bounds the per-session notification backlog. A slow
// compatible text chunks coalesce; distinct updates remain ordered. Overflow
// fails explicitly without stalling JSON-RPC correlation on the read loop.
const notificationQueueBuffer = 256

// ErrNotificationOverflow means the peer's stream could not be delivered in
// full. A caller must not accept the partial turn as a successful response.
var ErrNotificationOverflow = errors.New("acp notification delivery overflow")

// notificationDrainPoll is how often a drain waits for the queue to empty.
const notificationDrainPoll = time.Millisecond

// enqueueSessionUpdate hands an update to the session's worker without waiting.
// sessionDeliveryTargets resolves who receives one update: the session's own
// observers and the connection-wide watchers, and, for a subagent's traffic,
// the root session that owns the run. The filter keeps only observers that
// were already registered when the update was enqueued.
func (c *Client) sessionDeliveryTargets(sessionID string, filter map[uint64]SessionObserver) map[uint64]SessionObserver {
	targets := c.sessionObserverSnapshot(sessionID, filter)
	if root := c.rootAncestorOf(sessionID); root != sessionID {
		for id, observer := range c.sessionObserverSnapshot(root, filter) {
			targets[id] = observer
		}
	}
	return targets
}

func (c *Client) enqueueSessionUpdate(update SessionNotification, size int) {
	targets := c.sessionDeliveryTargets(update.SessionID, nil)
	deliverySession := c.rootAncestorOf(update.SessionID)
	if len(targets) == 0 {
		return
	}
	// The root's queue keeps the whole conversation tree in one stream in
	// wire order.
	queue := c.sessionNotificationQueue(deliverySession)
	update.PostTerminal = c.postTerminal.seen(update.SessionID)
	if !queue.enqueue(observedNotification{update: update, observers: targets, bytes: size}) {
		c.fail(ErrNotificationOverflow)
	}
}

// rootAncestorOf walks the announced parent chain up to the session that
// started it. Announcements forbid cycles; the depth cap is the belt to that
// suspenders, and an unannounced session resolves to itself.
func (c *Client) rootAncestorOf(sessionID string) string {
	c.notifyMu.Lock()
	defer c.notifyMu.Unlock()
	for depth := 0; depth < 16; depth++ {
		parent, ok := c.subagentParents[sessionID]
		if !ok || parent == "" || parent == sessionID {
			return sessionID
		}
		sessionID = parent
	}
	return sessionID
}

func (c *Client) sessionNotificationQueue(sessionID string) *sessionNotifications {
	sessionID = strings.TrimSpace(sessionID)
	c.notifyMu.Lock()
	defer c.notifyMu.Unlock()
	if c.notifyQueues == nil {
		c.notifyQueues = make(map[string]*sessionNotifications)
	}
	if existing, ok := c.notifyQueues[sessionID]; ok {
		return existing
	}
	queue := &sessionNotifications{ready: make(chan struct{}, 1)}
	c.notifyQueues[sessionID] = queue
	// A client built without NewClient has no context: fall back to one that
	// never cancels rather than panicking on a nil dereference.
	ctx := c.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go c.dispatchSessionUpdates(ctx, sessionID, queue)
	return queue
}

// dispatchSessionUpdates delivers one session's updates in order until the
// client closes.
func (c *Client) dispatchSessionUpdates(ctx context.Context, _ string, queue *sessionNotifications) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-queue.ready:
			if update, ok := queue.take(); ok {
				c.deliverSessionUpdate(update)
				queue.delivered(update)
			}
		}
	}
}

// deliverSessionUpdate fans one update out to the session's observers. Each
// callback is isolated: a panicking frontend must neither kill the process nor
// steal the update from the other observers.
func (c *Client) deliverSessionUpdate(notification observedNotification) {
	update := notification.update
	for _, observer := range c.sessionDeliveryTargets(update.SessionID, notification.observers) {
		c.notifyObserverSafely(observer, update)
	}
}

func (c *Client) notifyObserverSafely(observer SessionObserver, update SessionNotification) {
	defer func() {
		if recovered := recover(); recovered != nil {
			slog.Error("acp session observer panicked",
				"event", "acp_session_observer_panic", "session", update.SessionID, "panic", recovered)
		}
	}()
	observer.OnUpdate(update)
}

// drainSessionNotifications waits until the session's queue has been delivered,
// so callers that registered an observer for the duration of a call still see
// every update before the call returns.
func (c *Client) drainSessionNotifications(ctx context.Context, sessionID string) error {
	sessionID = strings.TrimSpace(sessionID)
	ticker := time.NewTicker(notificationDrainPoll)
	defer ticker.Stop()
	for {
		if err := c.deliveryError(ctx); err != nil {
			return err
		}
		c.notifyMu.Lock()
		queue, ok := c.notifyQueues[sessionID]
		c.notifyMu.Unlock()
		if !ok || queue.pending.Load() == 0 {
			return nil
		}
		// Completion is delivery, not a fixed grace period. The caller's
		// context and the client lifetime bound a stalled observer.
		<-ticker.C
	}
}

type observerIdleWaiter interface {
	WaitIdle(context.Context, time.Duration)
}

func (c *Client) registerObserver(sessionID string, observer SessionObserver) func() {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" || observer == nil {
		return func() {}
	}
	id := atomic.AddUint64(&c.nextObsID, 1)
	c.mu.Lock()
	if c.observers == nil {
		c.observers = make(map[string]map[uint64]SessionObserver)
	}
	if c.observers[sessionID] == nil {
		c.observers[sessionID] = make(map[uint64]SessionObserver)
	}
	c.observers[sessionID][id] = observer
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		observers := c.observers[sessionID]
		delete(observers, id)
		if len(observers) == 0 {
			delete(c.observers, sessionID)
		}
	}
}

func (c *Client) sessionObserverSnapshot(sessionID string, targets map[uint64]SessionObserver) map[uint64]SessionObserver {
	c.mu.RLock()
	defer c.mu.RUnlock()
	registered := c.observers[sessionID]
	observers := make(map[uint64]SessionObserver, len(registered)+len(c.globalObservers))
	copyObserverTargets(observers, registered, targets)
	copyObserverTargets(observers, c.globalObservers, targets)
	return observers
}

func copyObserverTargets(out, registered, targets map[uint64]SessionObserver) {
	for id, observer := range registered {
		if observer != nil && (targets == nil || targets[id] != nil) {
			out[id] = observer
		}
	}
}

// waitObserverIdle drains both queues a session update travels through: the
// client's delivery queue and whatever backlog the observer keeps itself.
//
// The order matters. Draining first delivers what the read loop already
// received; the observer then flushes its own backlog; draining again delivers
// anything that flush produced or that arrived meanwhile. Without the second
// drain an update emitted while the observer was catching up would be queued
// after the caller unregisters it and would be lost.
// responseTerminalMarker is an optional observer capability: the client marks
// the moment the version 1 terminal response was decoded, so the observer can
// tell this turn's messages from a separate round that starts after it. The
// authoritative boundary is the enqueue stamp on each notification; this only
// lets an observer settle its own terminal semantics early.
type responseTerminalMarker interface {
	MarkResponseTerminal()
}

// markResponseTerminal signals the boundary to an observer that wants it.
func markResponseTerminal(observer SessionObserver) {
	if marker, ok := observer.(responseTerminalMarker); ok && marker != nil {
		marker.MarkResponseTerminal()
	}
}

// postTerminalState tracks, per session, that the turn's terminal was explicit
// on the wire. Updates enqueued before it belong to the turn; updates enqueued
// after it belong to whatever round comes next.
type postTerminalState struct {
	mu     sync.Mutex
	sealed map[string]bool
}

func (s *postTerminalState) mark(sessionID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sealed == nil {
		s.sealed = map[string]bool{}
	}
	s.sealed[sessionID] = true
}

func (s *postTerminalState) clear(sessionID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sealed != nil {
		delete(s.sealed, sessionID)
	}
}

func (s *postTerminalState) seen(sessionID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sealed[sessionID]
}

func (c *Client) waitObserverIdle(ctx context.Context, sessionID string, observer SessionObserver) error {
	if err := c.drainSessionNotifications(ctx, sessionID); err != nil {
		return err
	}
	if waiter, ok := observer.(observerIdleWaiter); ok && waiter != nil {
		waiter.WaitIdle(ctx, responseObserverDrainIdle)
	}
	return c.drainSessionNotifications(ctx, sessionID)
}
