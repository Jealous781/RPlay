package server

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"rplay/internal/config"
	"rplay/internal/protocol"
	"rplay/internal/remoteplay"
)

// Timings for console presence tracking and wake-up. They are fields on
// presence so tests can shorten them.
const (
	presenceWindow       = time.Second      // how long one discovery probe listens
	presenceRefreshAfter = 4 * time.Second  // older data triggers a background probe
	presenceStaleAfter   = 20 * time.Second // older data makes a request wait for the probe
	presenceOfflineAfter = 2                // probes a console may miss before it counts as offline

	wakeTimeout        = 75 * time.Second // how long a console in standby gets to wake up
	wakeUnseenTimeout  = 12 * time.Second // how long to wait on a console discovery never saw
	wakeResendInterval = 5 * time.Second  // wake packets are UDP and may be lost
	wakeSettleDelay    = 2 * time.Second  // a console reports ready slightly before it accepts sessions
)

// presence tracks the live power state of the stored consoles.
//
// State is kept in memory and laid over API responses; consoles.json is only
// rewritten when something durable changes (a new console, a new address).
// Probing is demand-driven: it runs while clients are asking for the console
// list, so an idle server sends nothing.
type presence struct {
	engine remoteplay.Engine
	store  *config.Store

	window       time.Duration
	refreshAfter time.Duration
	staleAfter   time.Duration

	mu       sync.Mutex
	live     map[string]liveState
	polledAt time.Time
	polling  chan struct{} // non-nil while a probe runs; closed when it finishes
}

type liveState struct {
	status protocol.ConsoleStatus
	seenAt time.Time
	misses int
}

func newPresence(engine remoteplay.Engine, store *config.Store) *presence {
	if engine == nil || store == nil {
		return nil
	}
	return &presence{
		engine:       engine,
		store:        store,
		window:       presenceWindow,
		refreshAfter: presenceRefreshAfter,
		staleAfter:   presenceStaleAfter,
		live:         make(map[string]liveState),
	}
}

// ensureFresh starts a background probe when the data is getting old, and
// waits for it (bounded) when the data is too old to show.
func (p *presence) ensureFresh(ctx context.Context) {
	if p == nil {
		return
	}
	p.mu.Lock()
	age := time.Since(p.polledAt)
	var wait chan struct{}
	if age > p.refreshAfter {
		if p.polling == nil {
			done := make(chan struct{})
			p.polling = done
			go func() {
				defer func() {
					p.mu.Lock()
					p.polling = nil
					p.mu.Unlock()
					close(done)
				}()
				probeCtx, cancel := context.WithTimeout(context.Background(), p.window+5*time.Second)
				defer cancel()
				_, _ = p.probe(probeCtx, p.window)
			}()
		}
		if age > p.staleAfter {
			wait = p.polling
		}
	}
	p.mu.Unlock()

	if wait != nil {
		select {
		case <-wait:
		case <-ctx.Done():
		case <-time.After(p.window + time.Second):
		}
	}
}

// probe runs one discovery pass over the LAN and every stored console address,
// merges what it finds into the store, and updates the live state. It returns
// the status of each console that answered, keyed by console ID.
func (p *presence) probe(ctx context.Context, window time.Duration) (map[string]protocol.ConsoleStatus, error) {
	stored := p.store.ListConsoles()
	hosts := make([]string, 0, len(stored))
	for _, rec := range stored {
		if h := strings.TrimSpace(rec.Host); h != "" {
			hosts = append(hosts, h)
		}
	}

	discovered, err := p.engine.Discover(ctx, window, hosts...)
	if err != nil {
		return nil, err
	}
	seen, err := mergeDiscovered(p.store, discovered)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	p.mu.Lock()
	for _, rec := range p.store.ListConsoles() {
		state := p.live[rec.ID]
		if status, ok := seen[rec.ID]; ok {
			state = liveState{status: status, seenAt: now}
		} else {
			state.misses++
			if state.misses >= presenceOfflineAfter {
				state.status = protocol.StatusOffline
			} else if state.status == "" {
				state.status = protocol.StatusUnknown
			}
		}
		p.live[rec.ID] = state
	}
	p.polledAt = now
	p.mu.Unlock()
	return seen, nil
}

// apply lays the live status over a stored record.
func (p *presence) apply(rec protocol.ConsoleRecord) protocol.ConsoleRecord {
	if p == nil {
		return rec
	}
	p.mu.Lock()
	state, ok := p.live[rec.ID]
	p.mu.Unlock()
	if !ok {
		return rec
	}
	rec.Status = state.status
	if !state.seenAt.IsZero() {
		rec.LastSeen = state.seenAt.UTC()
	}
	return rec
}

func (p *presence) forget(consoleID string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	delete(p.live, consoleID)
	p.mu.Unlock()
}

// mergeDiscovered folds discovery results into the store. A console is matched
// by host ID first and address second, so a console that changed IP keeps its
// pairing. The store is only written when a durable field changes. It returns
// the status of each discovered console keyed by its stored ID.
func mergeDiscovered(store *config.Store, discovered []protocol.DiscoveredConsole) (map[string]protocol.ConsoleStatus, error) {
	existing := store.ListConsoles()
	byHostID := make(map[string]protocol.ConsoleRecord, len(existing))
	byHost := make(map[string]protocol.ConsoleRecord, len(existing))
	for _, rec := range existing {
		if rec.HostID != "" {
			byHostID[rec.HostID] = rec
		}
		if rec.Host != "" {
			byHost[rec.Host] = rec
		}
	}

	seen := make(map[string]protocol.ConsoleStatus, len(discovered))
	now := time.Now().UTC()
	for _, d := range discovered {
		var rec protocol.ConsoleRecord
		var matched bool
		if d.HostID != "" {
			rec, matched = byHostID[d.HostID]
		}
		if !matched && d.Host != "" {
			rec, matched = byHost[d.Host]
		}

		before := rec
		if !matched {
			rec = protocol.ConsoleRecord{CreatedAt: now}
		}
		if d.Name != "" && (!matched || !rec.Registered) {
			// Keep the name the user chose (or that pairing reported) once paired.
			rec.Name = d.Name
		}
		if d.Host != "" {
			rec.Host = d.Host
		}
		if d.Type != "" {
			rec.Type = d.Type
		}
		if d.HostID != "" {
			rec.HostID = d.HostID
		}
		if d.SystemVer != "" {
			rec.SystemVer = d.SystemVer
		}

		status := d.Status
		if status == "" {
			status = protocol.StatusUnknown
		}

		durableChange := !matched ||
			rec.Name != before.Name || rec.Host != before.Host || rec.Type != before.Type ||
			rec.HostID != before.HostID || rec.SystemVer != before.SystemVer
		if durableChange {
			rec.Status = status
			rec.LastSeen = now
			saved, err := store.UpsertConsole(rec)
			if err != nil {
				return nil, err
			}
			rec = saved
			if rec.HostID != "" {
				byHostID[rec.HostID] = rec
			}
			if rec.Host != "" {
				byHost[rec.Host] = rec
			}
		}
		seen[rec.ID] = status
	}
	return seen, nil
}

// awakeResult is the JSON body of POST /api/consoles/{id}/awake.
type awakeResult struct {
	Status protocol.ConsoleStatus `json:"status"`
	// Woke is true when the console had to be woken from rest mode.
	Woke bool `json:"woke"`
}

// waker wakes a console and waits until it can accept a session.
type waker struct {
	presence *presence

	timeout       time.Duration
	unseenTimeout time.Duration
	resend        time.Duration
	settle        time.Duration
}

func newWaker(p *presence) *waker {
	return &waker{
		presence:      p,
		timeout:       wakeTimeout,
		unseenTimeout: wakeUnseenTimeout,
		resend:        wakeResendInterval,
		settle:        wakeSettleDelay,
	}
}

// ensureAwake returns once the console reports ready. A console in rest mode is
// sent wake packets until it does. A console that discovery cannot see at all
// is given a short while and then reported as "unknown" rather than failed: it
// may still be reachable for Remote Play even though discovery is blocked.
func (w *waker) ensureAwake(ctx context.Context, rec protocol.ConsoleRecord) (awakeResult, error) {
	p := w.presence
	statusOf := func() (protocol.ConsoleStatus, error) {
		seen, err := p.probe(ctx, p.window)
		if err != nil {
			return "", err
		}
		if status, ok := seen[rec.ID]; ok {
			return status, nil
		}
		return protocol.StatusUnknown, nil
	}

	status, err := statusOf()
	if err != nil {
		return awakeResult{}, fmt.Errorf("console discovery failed: %w", err)
	}
	if status == protocol.StatusReady {
		return awakeResult{Status: status}, nil
	}

	registKey, err := hex.DecodeString(rec.RegistKey)
	if !rec.Registered || err != nil || len(registKey) == 0 {
		// Without a pairing there is no credential to wake it with.
		return awakeResult{Status: status}, nil
	}

	started := time.Now()
	sawStandby := status == protocol.StatusStandby
	var lastWake time.Time
	for {
		if time.Since(lastWake) >= w.resend {
			if err := p.engine.Wakeup(ctx, rec.Host, registKey, rec.Type); err != nil && !sawStandby {
				return awakeResult{}, fmt.Errorf("wakeup failed: %w", err)
			}
			lastWake = time.Now()
		}

		status, err = statusOf()
		if err != nil {
			if ctx.Err() != nil {
				return awakeResult{}, ctx.Err()
			}
			return awakeResult{}, fmt.Errorf("console discovery failed: %w", err)
		}
		switch status {
		case protocol.StatusReady:
			select {
			case <-time.After(w.settle):
			case <-ctx.Done():
				return awakeResult{}, ctx.Err()
			}
			return awakeResult{Status: status, Woke: true}, nil
		case protocol.StatusStandby:
			sawStandby = true
		}

		elapsed := time.Since(started)
		if !sawStandby && elapsed >= w.unseenTimeout {
			return awakeResult{Status: protocol.StatusUnknown}, nil
		}
		if elapsed >= w.timeout {
			return awakeResult{}, errWakeTimeout
		}
	}
}

var errWakeTimeout = errors.New("the console did not wake up in time; check that it is in rest mode with network features enabled")
