package syncer

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// Local bookkeeping lives inside the clone's git directory: it describes this
// clone and must never be synced.
const workDirName = "ctx-sync"

// Held is a file kept out of the shared repository, with the reasons.
type Held struct {
	Path    string   `json:"path"`
	Reasons []string `json:"reasons"`
}

// Status is the outcome of the last runs, for the health check and hooks.
type Status struct {
	LastTry  time.Time `json:"last_try"`
	LastOK   time.Time `json:"last_ok"` // last time both directions completed
	Problem  string    `json:"problem,omitempty"`
	Offline  bool      `json:"offline,omitempty"`
	Unpushed int       `json:"unpushed"`
	Held     []Held    `json:"held,omitempty"`
	LastGC   time.Time `json:"last_gc,omitempty"`
}

// Arrival is one change that came from another computer.
type Arrival struct {
	Seq   int64     `json:"seq"`
	At    time.Time `json:"at"`
	Path  string    `json:"path"`
	Host  string    `json:"host"`
	Title string    `json:"title,omitempty"`
	Old   string    `json:"old,omitempty"`
	New   string    `json:"new,omitempty"` // "" when deleted
	// Private notes are never mentioned on their own.
	Private bool `json:"private,omitempty"`
}

const arrivalsKept = 500

func readJSON(path string, v any) bool {
	raw, err := os.ReadFile(path)
	return err == nil && json.Unmarshal(raw, v) == nil
}

// writeJSON replaces the file atomically and durably.
func writeJSON(path string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp := path + ".part"
	if err := writeSynced(tmp, raw, 0o600); err != nil {
		return err
	}
	for i := 0; ; i++ {
		if err = os.Rename(tmp, path); err == nil || i == 20 {
			return err
		}
		time.Sleep(10 * time.Millisecond) // Windows: a reader has it open
	}
}

func writeSynced(path string, data []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func workDir(gitDir string) string { return filepath.Join(gitDir, workDirName) }

// ReadStatus returns the recorded status; ok is false before the first run.
func ReadStatus(dir string) (Status, bool) {
	var s Status
	ok := readJSON(filepath.Join(workDir(filepath.Join(dir, ".git")), "status.json"), &s)
	return s, ok
}

// Arrivals returns what came in after a sequence number, and the newest number.
func Arrivals(dir string, after int64) ([]Arrival, int64) {
	var all, out []Arrival
	readJSON(filepath.Join(workDir(filepath.Join(dir, ".git")), "arrivals.json"), &all)
	last := int64(0)
	for _, a := range all {
		last = max(last, a.Seq)
		if a.Seq > after {
			out = append(out, a)
		}
	}
	return out, last
}
