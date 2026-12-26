package update

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
)

// Stamped by the release build (scripts/release.py) through -ldflags -X.
var (
	stampBuild  string
	stampCommit string
	stampTime   string
)

// Build identifies a binary. Number is 0 for a build that was not stamped.
type Build struct {
	Number int    `json:"build"`
	Commit string `json:"commit"`
	Time   string `json:"time"`
	Dirty  bool   `json:"dirty,omitempty"`
}

// Current is the running binary's identity.
func Current() Build {
	if n, err := strconv.Atoi(stampBuild); err == nil && n > 0 {
		return Build{Number: n, Commit: stampCommit, Time: stampTime}
	}
	var b Build
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			switch s.Key {
			case "vcs.revision":
				b.Commit = s.Value
			case "vcs.time":
				b.Time = s.Value
			case "vcs.modified":
				b.Dirty = s.Value == "true"
			}
		}
	}
	return b
}

func (b Build) String() string {
	name := "geliştirme derlemesi"
	if b.Number > 0 {
		name = "build " + strconv.Itoa(b.Number)
	}
	if b.Commit != "" {
		name += " · " + b.Commit[:min(7, len(b.Commit))]
	}
	if b.Dirty {
		name += " (değiştirilmiş)"
	}
	if b.Time != "" {
		name += " · " + b.Time
	}
	return name
}

const probeTimeout = 30 * time.Second

// smoke runs the binary's session-start hook in a throwaway home, so a build
// that cannot do its main job is never installed. The exit code is the whole
// contract: a later build may read or print something else.
func smoke(ctx context.Context, binary string) error {
	home, err := os.MkdirTemp("", "ctx-smoke-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(home)
	proj := filepath.Join(home, "proj")
	// Its own manifest: the search for one walks up and must not leave here.
	for path, text := range map[string]string{
		filepath.Join(proj, "context.yaml"):         "project: smoke\nmemory_path: ./mem\nscope: [current]\n",
		filepath.Join(proj, "mem", "facts", "a.md"): "---\ntitle: A\ndescription: a\n---\n\na\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			return err
		}
	}

	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "hook", "index")
	cmd.Dir = proj
	cmd.Stdin = strings.NewReader("{}")
	cmd.Env = append(os.Environ(), "HOME="+home, "USERPROFILE="+home,
		"XDG_DATA_HOME="+home, "XDG_CONFIG_HOME="+home,
		"TMP="+home, "TEMP="+home, "TMPDIR="+home,
		"CTX_GLOBAL=off", "CTX_NO_UPDATE=1")
	cmd.WaitDelay = time.Second
	hideWindow(cmd)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("indirilen binary deneme koşusunu geçemedi: %w", err)
	}
	return nil
}

// Probe asks a binary for its identity by running `version --json`.
func Probe(ctx context.Context, binary string) (Build, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "version", "--json")
	cmd.WaitDelay = time.Second
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return Build{}, fmt.Errorf("binary çalışmadı: %w", err)
	}
	var b Build
	if err := json.Unmarshal(out, &b); err != nil {
		return Build{}, fmt.Errorf("sürüm çıktısı okunamadı: %w", err)
	}
	return b, nil
}
