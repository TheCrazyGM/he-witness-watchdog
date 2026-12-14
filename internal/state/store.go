package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// State persists watchdog hysteresis, cooldown, daily cap, and alert deduplication.
type State struct {
	ConsecutiveHealthyTicks int         `json:"consecutive_healthy_ticks"`
	RegistrationTimes       []time.Time `json:"registration_times"`
	LastForkAlertHash       string      `json:"last_fork_alert_hash,omitempty"`
	CircuitBreakerAlerted   bool        `json:"circuit_breaker_alerted,omitempty"`
	DisabledAlerted         bool        `json:"disabled_alerted,omitempty"`
}

// Store loads and saves State atomically to disk.
type Store struct {
	Path string
}

// Load reads the JSON state file, returning a zero State if it does not exist yet.
func (s *Store) Load() (*State, error) {
	raw, err := os.ReadFile(s.Path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &State{}, nil
		}
		return nil, fmt.Errorf("read state %s: %w", s.Path, err)
	}
	var st State
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, fmt.Errorf("parse state %s: %w", s.Path, err)
	}
	return &st, nil
}

// Save writes State atomically via a temp file + rename.
func (s *Store) Save(st *State) error {
	dir := filepath.Dir(s.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create state dir %s: %w", dir, err)
	}

	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal state: %w", err)
	}
	raw = append(raw, '\n')

	tmp := s.Path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return fmt.Errorf("write temp state %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, s.Path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("rename state %s: %w", s.Path, err)
	}
	return nil
}

// PruneOldRegistrations drops registration timestamps older than 24 hours.
func (st *State) PruneOldRegistrations(now time.Time) {
	cutoff := now.Add(-24 * time.Hour)
	kept := st.RegistrationTimes[:0]
	for _, ts := range st.RegistrationTimes {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	st.RegistrationTimes = kept
}

// LastRegistration returns the most recent registration time, if any.
func (st *State) LastRegistration() (time.Time, bool) {
	if len(st.RegistrationTimes) == 0 {
		return time.Time{}, false
	}
	latest := st.RegistrationTimes[0]
	for _, ts := range st.RegistrationTimes[1:] {
		if ts.After(latest) {
			latest = ts
		}
	}
	return latest, true
}
