package memsync

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Xeressa7/agent-context/go/internal/brain"
)

const (
	pullLimit  = 4 * time.Second // a session start waits this long for the network
	sendLimit  = time.Minute
	localLimit = time.Minute
	staleLock  = time.Hour // git's own lock files older than this belong to a dead process
)

// attributes for every git call here. text=auto leaves files already stored
// with CRLF alone.
const attributes = "* text=auto eol=lf\n**/sessions/capture-log.jsonl merge=union\nprofil/Son-Oturum.md merge=union\n" +
	"profil/Kurallar.md merge=union\n"

// noDigests leaves raw session digests out, whatever the ignore files say.
const noDigests = ":(exclude,glob)**/sessions/.pending/**"

// Open returns the memory in dir, or nil when it has no remote to sync with.
func Open(dir string, scan func([]byte) []Finding) *Repo {
	dir = brain.Physical(dir)
	config, err := os.ReadFile(filepath.Join(dir, ".git", "config"))
	if err != nil || !bytes.Contains(config, []byte(`[remote "origin"]`)) {
		return nil
	}
	host, _ := os.Hostname()
	return &Repo{Dir: dir, Host: strings.Join(strings.Fields(host), "-"), Scan: scan}
}

// prepare writes the attributes and removes locks a killed git left behind;
// they would stop every later run.
func (r *Repo) prepare() {
	_ = os.WriteFile(r.file("attributes"), []byte(attributes), 0o600)
	_ = os.Remove(r.file("index.lock")) // ours alone
	for _, pattern := range []string{"*.lock", "refs/heads/*.lock", "refs/remotes/origin/*.lock"} {
		files, _ := filepath.Glob(filepath.Join(r.Dir, ".git", pattern))
		for _, f := range files {
			if info, err := os.Stat(f); err == nil && time.Since(info.ModTime()) > staleLock {
				_ = os.Remove(f)
			}
		}
	}
}

func (r *Repo) file(name string) string { return filepath.Join(r.Dir, ".git", "ctx-sync", name) }
func (r *Repo) path(p string) string    { return filepath.Join(r.Dir, filepath.FromSlash(p)) }
func (r *Repo) upstream() string        { return "refs/remotes/origin/" + r.branch }
func (r *Repo) exists(rev string) bool  { return r.value("rev-parse", "-q", "--verify", rev) != "" }

// symref reads a symbolic ref's target; a file read is cheaper than a process.
func (r *Repo) symref(name, prefix string) string {
	raw, _ := os.ReadFile(filepath.Join(r.Dir, ".git", name))
	target, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), "ref: "+prefix)
	if !ok {
		return ""
	}
	return target
}

func (r *Repo) subject() string {
	return "sync: " + r.Host + " " + time.Now().Format("2006-01-02 15:04")
}

func (r *Repo) at(step string) {
	if r.step != nil {
		r.step(step)
	}
}

func (r *Repo) git(args ...string) (string, error) { return r.run(localLimit, "", nil, args...) }

// value is a one-line answer, "" when git has none.
func (r *Repo) value(args ...string) string {
	out, err := r.git(args...)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

func (r *Repo) remote(args ...string) (string, error) {
	if r.sending {
		return r.run(sendLimit, "", nil, args...)
	}
	return r.run(pullLimit, "", nil, args...)
}

// each runs a command on these pathspecs, however many there are.
func (r *Repo) each(paths []string, args ...string) error {
	args = append(args, "--pathspec-from-file=-", "--pathspec-file-nul")
	_, err := r.run(localLimit, strings.Join(paths, "\x00"), nil, args...)
	return err
}

// list splits git's -z output.
func list(out string) []string {
	return strings.FieldsFunc(out, func(c rune) bool { return c == 0 })
}

func (r *Repo) run(limit time.Duration, stdin string, env []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	base := []string{"-C", r.Dir, "-c", "core.quotepath=off", "-c", "core.longpaths=true", "-c", "core.safecrlf=false",
		"-c", "core.attributesFile=" + r.file("attributes"), "-c", "core.hooksPath=" + r.file("no-hooks"),
		"-c", "commit.gpgsign=false", "-c", "merge.renames=false"}
	if !r.sending { // no housekeeping while a session waits
		base = append(base, "-c", "gc.auto=0", "-c", "maintenance.auto=false")
	}
	if strings.HasPrefix(args[0], "commit") && r.value("config", "user.email") == "" {
		base = append(base, "-c", "user.name="+r.Host, "-c", "user.email="+r.Host+"@localhost")
	}
	cmd := exec.CommandContext(ctx, "git", append(base, args...)...)
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=") // set when a git hook started this process
		if !slices.Contains([]string{"GIT_DIR", "GIT_INDEX_FILE", "GIT_WORK_TREE", "GIT_PREFIX"}, name) {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never", "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C"), env...)
	cmd.Stdin = strings.NewReader(stdin)
	cmd.WaitDelay = time.Second // a network helper may outlive a stopped git
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(errOut.String()))
	}
	return out.String(), nil
}
