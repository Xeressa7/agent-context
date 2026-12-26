package update

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

const (
	checkEvery = 6 * time.Hour
	retryAfter = 30 * time.Minute
)

// State remembers the last update attempt; it lives next to the live bin dir.
type State struct {
	LastAttempt time.Time `json:"last_attempt"`
	LastSuccess time.Time `json:"last_success"`
	LastError   string    `json:"last_error,omitempty"`
}

func statePath(live string) string {
	return filepath.Join(filepath.Dir(filepath.Dir(live)), "update-state.json")
}

func readState(live string) State {
	var s State
	if raw, err := os.ReadFile(statePath(live)); err == nil {
		_ = json.Unmarshal(raw, &s)
	}
	return s
}

func writeState(live string, s State) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	path := statePath(live)
	tmp := path + ".tmp" // the update lock is held, so the name is ours
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o600); err != nil {
		return err
	}
	return renameRetry(tmp, path)
}

// due reports whether a throttled check may run. A timestamp from the future
// (clock change) does not block.
func (s State) due(now time.Time) bool {
	wait := checkEvery
	if s.LastError != "" {
		wait = retryAfter
	}
	since := now.Sub(s.LastAttempt)
	return since < 0 || since >= wait
}

// LastState is the live install's update record.
func LastState() State {
	if live := LiveBinary(); live != "" {
		return readState(live)
	}
	return State{}
}
