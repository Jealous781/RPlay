package config

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"rplay/internal/protocol"
)

func TestStoreConsolesLifecycleAndPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "rplay-data")

	store, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}

	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat dataDir failed: %v", err)
	}
	if perm := dirInfo.Mode().Perm(); perm != 0700 {
		t.Fatalf("dataDir perm = %o, want 0700", perm)
	}

	if got := store.ListConsoles(); len(got) != 0 {
		t.Fatalf("initial ListConsoles len = %d, want 0", len(got))
	}

	created, err := store.UpsertConsole(protocol.ConsoleRecord{
		Name:       "Living Room PS5",
		Host:       "192.168.1.50",
		Type:       protocol.ConsolePS5,
		HostID:     "PS5-HOST-01",
		Status:     protocol.StatusReady,
		Registered: true,
		RegistKey:  "deadbeef",
		RPKey:      "00112233445566778899aabbccddeeff",
	})
	if err != nil {
		t.Fatalf("UpsertConsole create failed: %v", err)
	}
	if created.ID == "" {
		t.Fatalf("expected generated ID, got empty")
	}
	if created.CreatedAt.IsZero() {
		t.Fatalf("expected non-zero CreatedAt")
	}

	consolesFile := filepath.Join(dir, consolesFilename)
	fileInfo, err := os.Stat(consolesFile)
	if err != nil {
		t.Fatalf("stat consoles.json failed: %v", err)
	}
	if perm := fileInfo.Mode().Perm(); perm != 0600 {
		t.Fatalf("consoles.json perm = %o, want 0600", perm)
	}

	// Verify deterministic ID generation for same HostID/Type and CreatedAt preservation.
	updatedInput := created
	updatedInput.ID = ""
	updatedInput.Name = "Living Room PS5 Updated"
	updatedInput.CreatedAt = time.Now().Add(24 * time.Hour)
	updated, err := store.UpsertConsole(updatedInput)
	if err != nil {
		t.Fatalf("UpsertConsole update failed: %v", err)
	}
	if updated.ID != created.ID {
		t.Fatalf("deterministic ID mismatch: got %q, want %q", updated.ID, created.ID)
	}
	if !updated.CreatedAt.Equal(created.CreatedAt) {
		t.Fatalf("CreatedAt changed on update: got %v, want %v", updated.CreatedAt, created.CreatedAt)
	}

	// Re-open store from disk and verify persistence.
	reloaded, err := NewStore(dir)
	if err != nil {
		t.Fatalf("reload NewStore failed: %v", err)
	}
	got, ok := reloaded.GetConsole(created.ID)
	if !ok {
		t.Fatalf("GetConsole(%q) returned false after reload", created.ID)
	}
	if got.Name != "Living Room PS5 Updated" {
		t.Fatalf("reloaded Name = %q, want %q", got.Name, "Living Room PS5 Updated")
	}

	// Add second console with no Host/HostID to test random ID generation.
	second, err := reloaded.UpsertConsole(protocol.ConsoleRecord{
		Name:   "Bedroom PS4",
		Type:   protocol.ConsolePS4,
		Status: protocol.StatusStandby,
	})
	if err != nil {
		t.Fatalf("UpsertConsole second failed: %v", err)
	}
	if second.ID == "" || second.ID == created.ID {
		t.Fatalf("unexpected second ID: %q", second.ID)
	}

	list := reloaded.ListConsoles()
	if len(list) != 2 {
		t.Fatalf("ListConsoles len = %d, want 2", len(list))
	}

	if err := reloaded.DeleteConsole(created.ID); err != nil {
		t.Fatalf("DeleteConsole failed: %v", err)
	}
	if _, ok := reloaded.GetConsole(created.ID); ok {
		t.Fatalf("console %q still present after DeleteConsole", created.ID)
	}
	if err := reloaded.DeleteConsole("nonexistent"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteConsole(nonexistent) err = %v, want ErrNotFound", err)
	}
}

func TestStoreProfilesPersistenceAndDefensiveCopy(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}

	in := []protocol.ControllerProfile{
		{
			ID:                "backbone-default",
			Name:              "Backbone One",
			Kind:              "backbone",
			NintendoSwap:      false,
			DeadzoneLeft:      0.08,
			DeadzoneRight:     0.1,
			ResponseCurve:     "precise",
			BackboneChordMode: true,
			ButtonMap: map[string]uint32{
				"A": protocol.ButtonCross,
				"B": protocol.ButtonCircle,
			},
		},
	}

	if err := store.ReplaceProfiles(in); err != nil {
		t.Fatalf("ReplaceProfiles failed: %v", err)
	}

	// Mutating caller input map must not affect stored state.
	in[0].ButtonMap["A"] = protocol.ButtonTriangle

	profilesFile := filepath.Join(dir, profilesFilename)
	fileInfo, err := os.Stat(profilesFile)
	if err != nil {
		t.Fatalf("stat profiles.json failed: %v", err)
	}
	if perm := fileInfo.Mode().Perm(); perm != 0600 {
		t.Fatalf("profiles.json perm = %o, want 0600", perm)
	}

	got := store.ListProfiles()
	if len(got) != 1 {
		t.Fatalf("ListProfiles len = %d, want 1", len(got))
	}
	if got[0].UpdatedAt.IsZero() {
		t.Fatalf("expected UpdatedAt to be populated")
	}
	if got[0].ButtonMap["A"] != protocol.ButtonCross {
		t.Fatalf("stored ButtonMap mutated via caller map: got %d, want %d", got[0].ButtonMap["A"], protocol.ButtonCross)
	}

	// Mutating returned slice/map must not affect store.
	got[0].ButtonMap["B"] = protocol.ButtonSquare

	reloaded, err := NewStore(dir)
	if err != nil {
		t.Fatalf("reload NewStore failed: %v", err)
	}
	gotReloaded := reloaded.ListProfiles()
	if len(gotReloaded) != 1 || gotReloaded[0].ButtonMap["B"] != protocol.ButtonCircle {
		t.Fatalf("reloaded profiles unexpected: %+v", gotReloaded)
	}
}

func TestStorePSNAccountPersistenceAndPermissions(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}

	if _, ok := store.GetPSNAccount(); ok {
		t.Fatalf("expected no initial PSN account")
	}

	want := protocol.PSNAccount{
		PSNAccountID: "AQAAAAAAAAA=",
		NumericID:    "1",
		OnlineID:     "Tester",
		Source:       "oauth",
	}
	if err := store.SavePSNAccount(want); err != nil {
		t.Fatalf("SavePSNAccount failed: %v", err)
	}

	psnFile := filepath.Join(dir, psnFilename)
	fileInfo, err := os.Stat(psnFile)
	if err != nil {
		t.Fatalf("stat psn.json failed: %v", err)
	}
	if perm := fileInfo.Mode().Perm(); perm != 0600 {
		t.Fatalf("psn.json perm = %o, want 0600", perm)
	}

	reloaded, err := NewStore(dir)
	if err != nil {
		t.Fatalf("reload NewStore failed: %v", err)
	}
	got, ok := reloaded.GetPSNAccount()
	if !ok {
		t.Fatalf("expected persisted PSN account after reload")
	}
	if got.PSNAccountID != want.PSNAccountID || got.OnlineID != want.OnlineID || got.UpdatedAt.IsZero() {
		t.Fatalf("reloaded PSN account mismatch: %+v", got)
	}

	if err := reloaded.ClearPSNAccount(); err != nil {
		t.Fatalf("ClearPSNAccount failed: %v", err)
	}
	if _, ok := reloaded.GetPSNAccount(); ok {
		t.Fatalf("expected PSN account cleared")
	}
}

func TestStoreUpsertProfileKeepsOtherProfiles(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	a := protocol.ControllerProfile{ID: "pad-a", Kind: "sony", DeadzoneLeft: 0.1}
	b := protocol.ControllerProfile{ID: "pad-b", Kind: "sony", DeadzoneLeft: 0.2}
	if err := store.UpsertProfile(a); err != nil {
		t.Fatalf("UpsertProfile a: %v", err)
	}
	if err := store.UpsertProfile(b); err != nil {
		t.Fatalf("UpsertProfile b: %v", err)
	}
	a.DeadzoneLeft = 0.3
	if err := store.UpsertProfile(a); err != nil {
		t.Fatalf("UpsertProfile a again: %v", err)
	}
	if err := store.UpsertProfile(protocol.ControllerProfile{}); err == nil {
		t.Fatalf("a profile without an id was accepted")
	}

	reloaded, err := NewStore(dir)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	got := reloaded.ListProfiles()
	if len(got) != 2 || got[0].ID != "pad-a" || got[0].DeadzoneLeft != 0.3 || got[1].ID != "pad-b" || got[1].DeadzoneLeft != 0.2 {
		t.Fatalf("profiles = %+v", got)
	}
	if got[0].UpdatedAt.IsZero() {
		t.Fatalf("UpdatedAt not set")
	}
}
