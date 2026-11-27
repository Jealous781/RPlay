package server

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"rplay/internal/config"
	"rplay/internal/protocol"
	"rplay/internal/remoteplay"
)

// scriptedEngine answers each Discover call with the next scripted result and
// repeats the last one, so a test can describe a console changing state.
type scriptedEngine struct {
	mu      sync.Mutex
	script  [][]protocol.DiscoveredConsole
	calls   int
	hosts   [][]string
	wakeups int
	wakeErr error
}

func (e *scriptedEngine) Name() string { return "scripted" }

func (e *scriptedEngine) Discover(ctx context.Context, _ time.Duration, hosts ...string) ([]protocol.DiscoveredConsole, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	time.Sleep(time.Millisecond) // stand in for the listen window so loops do not spin
	e.mu.Lock()
	defer e.mu.Unlock()
	e.hosts = append(e.hosts, append([]string(nil), hosts...))
	if len(e.script) == 0 {
		return nil, nil
	}
	idx := e.calls
	if idx >= len(e.script) {
		idx = len(e.script) - 1
	}
	e.calls++
	return e.script[idx], nil
}

func (e *scriptedEngine) Wakeup(context.Context, string, []byte, protocol.ConsoleType) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.wakeups++
	return e.wakeErr
}

func (e *scriptedEngine) Register(context.Context, protocol.RegisterRequest) (*protocol.RegisteredCredentials, error) {
	return nil, errors.New("not implemented")
}

func (e *scriptedEngine) StartSession(context.Context, remoteplay.SessionConfig, remoteplay.SessionCallbacks) (remoteplay.Session, error) {
	return nil, errors.New("not implemented")
}

func (e *scriptedEngine) wakeCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.wakeups
}

const testHostID = "78C881000001"

func sighting(host string, status protocol.ConsoleStatus) []protocol.DiscoveredConsole {
	return []protocol.DiscoveredConsole{{
		Name:   "PS5-123",
		Host:   host,
		Type:   protocol.ConsolePS5,
		HostID: testHostID,
		Status: status,
	}}
}

func pairedConsole(t *testing.T, store *config.Store) protocol.ConsoleRecord {
	t.Helper()
	rec, err := store.UpsertConsole(protocol.ConsoleRecord{
		Name:       "Living Room",
		Host:       "10.0.0.5",
		Type:       protocol.ConsolePS5,
		HostID:     testHostID,
		Status:     protocol.StatusReady,
		Registered: true,
		RegistKey:  hex.EncodeToString([]byte("1a2b3c4d")),
		RPKey:      "000102030405060708090a0b0c0d0e0f",
	})
	if err != nil {
		t.Fatalf("UpsertConsole: %v", err)
	}
	return rec
}

func newTestStore(t *testing.T) *config.Store {
	t.Helper()
	store, err := config.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	return store
}

func TestMergeDiscoveredFollowsAddressChangeAndKeepsPairing(t *testing.T) {
	store := newTestStore(t)
	paired := pairedConsole(t, store)

	seen, err := mergeDiscovered(store, sighting("10.0.0.9", protocol.StatusStandby))
	if err != nil {
		t.Fatalf("mergeDiscovered: %v", err)
	}
	if seen[paired.ID] != protocol.StatusStandby {
		t.Fatalf("seen = %v, want %s standby", seen, paired.ID)
	}
	after, _ := store.GetConsole(paired.ID)
	if after.Host != "10.0.0.9" {
		t.Errorf("host = %q, want the new address 10.0.0.9", after.Host)
	}
	if after.Name != "Living Room" {
		t.Errorf("name = %q; a paired console keeps the name it was given", after.Name)
	}
	if !after.Registered || after.RegistKey != paired.RegistKey || after.RPKey != paired.RPKey {
		t.Errorf("pairing was lost: %+v", after)
	}
	if len(store.ListConsoles()) != 1 {
		t.Fatalf("address change created a duplicate console: %+v", store.ListConsoles())
	}

	// Seeing the same console again changes nothing durable, so nothing is written.
	if _, err := mergeDiscovered(store, sighting("10.0.0.9", protocol.StatusReady)); err != nil {
		t.Fatalf("mergeDiscovered: %v", err)
	}
	again, _ := store.GetConsole(paired.ID)
	if !again.LastSeen.Equal(after.LastSeen) || again.Status != after.Status {
		t.Errorf("an unchanged sighting rewrote the stored record: %+v -> %+v", after, again)
	}
}

func TestPresenceTracksPowerStateAndProbesKnownHosts(t *testing.T) {
	store := newTestStore(t)
	paired := pairedConsole(t, store)
	engine := &scriptedEngine{script: [][]protocol.DiscoveredConsole{
		sighting("10.0.0.5", protocol.StatusStandby),
		nil,
		nil,
	}}
	p := newPresence(engine, store)

	probe := func() {
		t.Helper()
		if _, err := p.probe(context.Background(), time.Millisecond); err != nil {
			t.Fatalf("probe: %v", err)
		}
	}

	probe()
	if got := p.apply(paired); got.Status != protocol.StatusStandby || got.LastSeen.IsZero() {
		t.Fatalf("after a standby sighting: %+v", got)
	}
	probe() // one missed answer is tolerated
	if got := p.apply(paired); got.Status != protocol.StatusStandby {
		t.Fatalf("after one miss: status = %q, want standby", got.Status)
	}
	probe()
	if got := p.apply(paired); got.Status != protocol.StatusOffline {
		t.Fatalf("after two misses: status = %q, want offline", got.Status)
	}

	// The stored address is probed directly so consoles beyond the broadcast domain are found.
	engine.mu.Lock()
	hosts := engine.hosts[0]
	engine.mu.Unlock()
	if len(hosts) != 1 || hosts[0] != "10.0.0.5" {
		t.Fatalf("Discover was given hosts %v, want [10.0.0.5]", hosts)
	}

	stored, _ := store.GetConsole(paired.ID)
	if stored.Status != protocol.StatusReady {
		t.Errorf("live status leaked into consoles.json: %q", stored.Status)
	}
}

func TestConsoleListShowsLiveStatus(t *testing.T) {
	engine := &scriptedEngine{script: [][]protocol.DiscoveredConsole{sighting("10.0.0.5", protocol.StatusStandby)}}
	handler, store := newTestHandler(t, func(o *Options) { o.Engine = engine })
	paired := pairedConsole(t, store)

	// The first request finds no data at all, so it waits for a probe.
	rec := doJSON(handler, http.MethodGet, "/api/consoles", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var consoles []protocol.ConsoleRecord
	if err := json.Unmarshal(rec.Body.Bytes(), &consoles); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(consoles) != 1 || consoles[0].ID != paired.ID || consoles[0].Status != protocol.StatusStandby {
		t.Fatalf("consoles = %+v, want the paired console in standby", consoles)
	}

	rec = doJSON(handler, http.MethodDelete, "/api/consoles/"+paired.ID, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status = %d", rec.Code)
	}
}

func newTestWaker(engine *scriptedEngine, store *config.Store) *waker {
	p := newPresence(engine, store)
	p.window = time.Millisecond
	w := newWaker(p)
	w.timeout = 400 * time.Millisecond
	w.unseenTimeout = 60 * time.Millisecond
	w.resend = 20 * time.Millisecond
	w.settle = 0
	return w
}

func TestEnsureAwake(t *testing.T) {
	standby := sighting("10.0.0.5", protocol.StatusStandby)
	ready := sighting("10.0.0.5", protocol.StatusReady)

	t.Run("already on", func(t *testing.T) {
		store := newTestStore(t)
		paired := pairedConsole(t, store)
		engine := &scriptedEngine{script: [][]protocol.DiscoveredConsole{ready}}
		got, err := newTestWaker(engine, store).ensureAwake(context.Background(), paired)
		if err != nil || got.Status != protocol.StatusReady || got.Woke {
			t.Fatalf("got %+v, err %v", got, err)
		}
		if engine.wakeCount() != 0 {
			t.Fatalf("sent %d wake packets to a console that was already on", engine.wakeCount())
		}
	})

	t.Run("wakes from rest mode and waits until ready", func(t *testing.T) {
		store := newTestStore(t)
		paired := pairedConsole(t, store)
		engine := &scriptedEngine{script: [][]protocol.DiscoveredConsole{standby, standby, standby, ready}}
		got, err := newTestWaker(engine, store).ensureAwake(context.Background(), paired)
		if err != nil || got.Status != protocol.StatusReady || !got.Woke {
			t.Fatalf("got %+v, err %v", got, err)
		}
		if engine.wakeCount() == 0 {
			t.Fatalf("no wake packet was sent")
		}
	})

	t.Run("gives up on a console that stays in rest mode", func(t *testing.T) {
		store := newTestStore(t)
		paired := pairedConsole(t, store)
		engine := &scriptedEngine{script: [][]protocol.DiscoveredConsole{standby}}
		_, err := newTestWaker(engine, store).ensureAwake(context.Background(), paired)
		if !errors.Is(err, errWakeTimeout) {
			t.Fatalf("err = %v, want errWakeTimeout", err)
		}
		if engine.wakeCount() < 2 {
			t.Fatalf("wake packet was sent %d time(s); it should be repeated while waiting", engine.wakeCount())
		}
	})

	t.Run("a console discovery never sees is not treated as a failure", func(t *testing.T) {
		store := newTestStore(t)
		paired := pairedConsole(t, store)
		engine := &scriptedEngine{}
		started := time.Now()
		got, err := newTestWaker(engine, store).ensureAwake(context.Background(), paired)
		if err != nil || got.Status != protocol.StatusUnknown || got.Woke {
			t.Fatalf("got %+v, err %v", got, err)
		}
		if waited := time.Since(started); waited > 300*time.Millisecond {
			t.Fatalf("waited %s for an unseen console; expected the short timeout", waited)
		}
		if engine.wakeCount() == 0 {
			t.Fatalf("expected a wake attempt in case the console is merely out of discovery range")
		}
	})

	t.Run("an unpaired console cannot be woken", func(t *testing.T) {
		store := newTestStore(t)
		rec, err := store.UpsertConsole(protocol.ConsoleRecord{Name: "New", Host: "10.0.0.5", Type: protocol.ConsolePS5, HostID: testHostID})
		if err != nil {
			t.Fatalf("UpsertConsole: %v", err)
		}
		engine := &scriptedEngine{script: [][]protocol.DiscoveredConsole{standby}}
		got, err := newTestWaker(engine, store).ensureAwake(context.Background(), rec)
		if err != nil || got.Status != protocol.StatusStandby || engine.wakeCount() != 0 {
			t.Fatalf("got %+v, err %v, wakeups %d", got, err, engine.wakeCount())
		}
	})

	t.Run("stops when the caller goes away", func(t *testing.T) {
		store := newTestStore(t)
		paired := pairedConsole(t, store)
		engine := &scriptedEngine{script: [][]protocol.DiscoveredConsole{standby}}
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(30*time.Millisecond, cancel)
		_, err := newTestWaker(engine, store).ensureAwake(ctx, paired)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	})
}

func TestEnsureAwakeEndpoint(t *testing.T) {
	// The mock engine always reports its console as ready.
	handler, _ := newTestHandler(t, nil)
	rec := doJSON(handler, http.MethodPost, "/api/consoles/register", registerBody, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("register status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var registered protocol.ConsoleRecord
	if err := json.Unmarshal(rec.Body.Bytes(), &registered); err != nil {
		t.Fatalf("decode: %v", err)
	}

	rec = doJSON(handler, http.MethodPost, "/api/consoles/"+registered.ID+"/awake", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("awake status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var result awakeResult
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || result.Status != protocol.StatusReady || result.Woke {
		t.Fatalf("awake result = %+v (err %v), want ready without waking", result, err)
	}

	if rec := doJSON(handler, http.MethodPost, "/api/consoles/nope/awake", "", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown console: status = %d, want 404", rec.Code)
	}
	// Waking is a state-changing request, so other sites must not be able to trigger it.
	rec = doJSON(handler, http.MethodPost, "/api/consoles/"+registered.ID+"/awake", "",
		map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-site awake: status = %d, want 403", rec.Code)
	}
}
