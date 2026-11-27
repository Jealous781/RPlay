package config

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"rplay/internal/protocol"
)

const (
	consolesFilename = "consoles.json"
	profilesFilename = "profiles.json"
	psnFilename      = "psn.json"
)

// ErrNotFound is returned when a requested console record does not exist in the store.
var ErrNotFound = errors.New("console not found")

// Store manages persisted console records and controller profiles inside a data directory.
type Store struct {
	mu         sync.RWMutex
	dataDir    string
	consoles   map[string]protocol.ConsoleRecord
	profiles   []protocol.ControllerProfile
	psnAccount *protocol.PSNAccount
}

// NewStore ensures dataDir exists with 0700 permissions and loads existing consoles, profiles, and linked PSN ID.
func NewStore(dataDir string) (*Store, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("dataDir must not be empty")
	}
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}

	s := &Store{
		dataDir:  dataDir,
		consoles: make(map[string]protocol.ConsoleRecord),
	}

	if err := s.loadConsoles(); err != nil {
		return nil, err
	}
	if err := s.loadProfiles(); err != nil {
		return nil, err
	}
	if err := s.loadPSNAccount(); err != nil {
		return nil, err
	}

	return s, nil
}

func (s *Store) consolesPath() string {
	return filepath.Join(s.dataDir, consolesFilename)
}

func (s *Store) profilesPath() string {
	return filepath.Join(s.dataDir, profilesFilename)
}

func (s *Store) psnPath() string {
	return filepath.Join(s.dataDir, psnFilename)
}

func (s *Store) loadConsoles() error {
	data, err := os.ReadFile(s.consolesPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read %s: %w", consolesFilename, err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil
	}

	var list []protocol.ConsoleRecord
	if err := json.Unmarshal(data, &list); err != nil {
		return fmt.Errorf("decode %s: %w", consolesFilename, err)
	}
	for _, rec := range list {
		if rec.ID == "" {
			continue
		}
		s.consoles[rec.ID] = rec
	}
	return nil
}

func (s *Store) loadProfiles() error {
	data, err := os.ReadFile(s.profilesPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read %s: %w", profilesFilename, err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil
	}

	var list []protocol.ControllerProfile
	if err := json.Unmarshal(data, &list); err != nil {
		return fmt.Errorf("decode %s: %w", profilesFilename, err)
	}
	s.profiles = cloneProfiles(list)
	return nil
}

func (s *Store) loadPSNAccount() error {
	data, err := os.ReadFile(s.psnPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read %s: %w", psnFilename, err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil
	}

	var acc protocol.PSNAccount
	if err := json.Unmarshal(data, &acc); err != nil {
		return fmt.Errorf("decode %s: %w", psnFilename, err)
	}
	if strings.TrimSpace(acc.PSNAccountID) != "" {
		s.psnAccount = &acc
	}
	return nil
}

// ListConsoles returns a sorted snapshot of all persisted consoles.
func (s *Store) ListConsoles() []protocol.ConsoleRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.sortedConsolesLocked()
}

func (s *Store) sortedConsolesLocked() []protocol.ConsoleRecord {
	out := make([]protocol.ConsoleRecord, 0, len(s.consoles))
	for _, rec := range s.consoles {
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// GetConsole looks up a console record by ID.
func (s *Store) GetConsole(id string) (protocol.ConsoleRecord, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	rec, ok := s.consoles[id]
	return rec, ok
}

// UpsertConsole inserts or updates a console record, generating an ID if empty and preserving CreatedAt.
func (s *Store) UpsertConsole(rec protocol.ConsoleRecord) (protocol.ConsoleRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if rec.ID == "" {
		rec.ID = s.generateConsoleIDLocked(rec)
	}

	prev, existed := s.consoles[rec.ID]
	if existed && !prev.CreatedAt.IsZero() {
		rec.CreatedAt = prev.CreatedAt
	} else if rec.CreatedAt.IsZero() {
		rec.CreatedAt = time.Now().UTC()
	}

	s.consoles[rec.ID] = rec
	if err := writeJSONAtomic(s.consolesPath(), s.sortedConsolesLocked()); err != nil {
		if existed {
			s.consoles[rec.ID] = prev
		} else {
			delete(s.consoles, rec.ID)
		}
		return protocol.ConsoleRecord{}, err
	}

	return rec, nil
}

func (s *Store) generateConsoleIDLocked(rec protocol.ConsoleRecord) string {
	var seed string
	switch {
	case strings.TrimSpace(rec.HostID) != "":
		seed = strings.ToLower(string(rec.Type)) + ":hostid:" + strings.TrimSpace(rec.HostID)
	case strings.TrimSpace(rec.Host) != "":
		seed = strings.ToLower(string(rec.Type)) + ":host:" + strings.TrimSpace(rec.Host)
	}

	if seed != "" {
		sum := sha256.Sum256([]byte(seed))
		candidate := "console-" + hex.EncodeToString(sum[:8])
		if _, exists := s.consoles[candidate]; !exists {
			return candidate
		}
		// Existing console with deterministic ID is intentionally updated unless callers collide differently;
		// deterministic ID matches the same physical console.
		return candidate
	}

	for {
		var rnd [8]byte
		if _, err := rand.Read(rnd[:]); err != nil {
			candidate := fmt.Sprintf("console-%d", time.Now().UnixNano())
			if _, exists := s.consoles[candidate]; !exists {
				return candidate
			}
			continue
		}
		candidate := "console-" + hex.EncodeToString(rnd[:])
		if _, exists := s.consoles[candidate]; !exists {
			return candidate
		}
	}
}

// DeleteConsole removes a console record by ID and persists the updated list.
func (s *Store) DeleteConsole(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	prev, ok := s.consoles[id]
	if !ok {
		return ErrNotFound
	}
	delete(s.consoles, id)

	if err := writeJSONAtomic(s.consolesPath(), s.sortedConsolesLocked()); err != nil {
		s.consoles[id] = prev
		return err
	}
	return nil
}

// ListProfiles returns a defensive copy of all stored controller profiles.
func (s *Store) ListProfiles() []protocol.ControllerProfile {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return cloneProfiles(s.profiles)
}

// ReplaceProfiles atomically replaces all stored controller profiles.
func (s *Store) ReplaceProfiles(profiles []protocol.ControllerProfile) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().UTC()
	next := cloneProfiles(profiles)
	for i := range next {
		if next[i].UpdatedAt.IsZero() {
			next[i].UpdatedAt = now
		}
	}

	if err := writeJSONAtomic(s.profilesPath(), next); err != nil {
		return err
	}
	s.profiles = next
	return nil
}

// UpsertProfile saves one controller profile, replacing a stored profile with
// the same ID and leaving every other profile untouched. Unlike
// ReplaceProfiles, two devices saving different controllers cannot overwrite
// each other's work.
func (s *Store) UpsertProfile(profile protocol.ControllerProfile) error {
	if strings.TrimSpace(profile.ID) == "" {
		return errors.New("profile id must not be empty")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	next := cloneProfiles(s.profiles)
	updated := cloneProfiles([]protocol.ControllerProfile{profile})[0]
	updated.UpdatedAt = time.Now().UTC()
	replaced := false
	for i := range next {
		if next[i].ID == updated.ID {
			next[i] = updated
			replaced = true
			break
		}
	}
	if !replaced {
		next = append(next, updated)
	}

	if err := writeJSONAtomic(s.profilesPath(), next); err != nil {
		return err
	}
	s.profiles = next
	return nil
}

// GetPSNAccount returns the saved PSN Account ID, if linked.
func (s *Store) GetPSNAccount() (protocol.PSNAccount, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.psnAccount == nil || strings.TrimSpace(s.psnAccount.PSNAccountID) == "" {
		return protocol.PSNAccount{}, false
	}
	return *s.psnAccount, true
}

// SavePSNAccount persists the linked PSN Account ID atomically with 0600 permissions.
func (s *Store) SavePSNAccount(acc protocol.PSNAccount) error {
	acc.PSNAccountID = strings.TrimSpace(acc.PSNAccountID)
	if acc.PSNAccountID == "" {
		return errors.New("psnAccountId must not be empty")
	}
	if acc.UpdatedAt.IsZero() {
		acc.UpdatedAt = time.Now().UTC()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if err := writeJSONAtomic(s.psnPath(), acc); err != nil {
		return err
	}
	copyAcc := acc
	s.psnAccount = &copyAcc
	return nil
}

// ClearPSNAccount removes any saved PSN Account ID from disk and memory.
func (s *Store) ClearPSNAccount() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := os.Remove(s.psnPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", psnFilename, err)
	}
	s.psnAccount = nil
	return nil
}

func cloneProfiles(in []protocol.ControllerProfile) []protocol.ControllerProfile {
	if in == nil {
		return []protocol.ControllerProfile{}
	}
	out := make([]protocol.ControllerProfile, len(in))
	for i, p := range in {
		if p.ButtonMap != nil {
			m := make(map[string]uint32, len(p.ButtonMap))
			for k, v := range p.ButtonMap {
				m[k] = v
			}
			p.ButtonMap = m
		}
		out[i] = p
	}
	return out
}

func writeJSONAtomic(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal %s: %w", filepath.Base(path), err)
	}
	data = append(data, '\n')

	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file for %s: %w", filepath.Base(path), err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file for %s: %w", filepath.Base(path), err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp file for %s: %w", filepath.Base(path), err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file for %s: %w", filepath.Base(path), err)
	}
	if err := os.Chmod(tmpPath, 0600); err != nil {
		return fmt.Errorf("chmod temp file for %s: %w", filepath.Base(path), err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("rename %s: %w", filepath.Base(path), err)
	}

	cleanup = false
	return nil
}
