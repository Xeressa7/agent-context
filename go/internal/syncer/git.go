// Package syncer keeps the shared memory repository the same on every
// computer. It runs in the background while agents write notes in the same
// working tree, so it never trusts git's own checkout: merges are computed in
// the object database, and each file is swapped in only if it still holds what
// the merge started from.
//
// Invariant behind every step: HEAD never moves past a file on disk without
// either the file being updated or its true base being recorded (bases, local.go).
// A crash at any point therefore leaves a state the next run can finish.
package syncer

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// localTimeout bounds one local git call. Local steps ignore the overall
// deadline: cutting them short is what leaves stale locks behind.
const localTimeout = 60 * time.Second

type repo struct {
	dir    string // working tree root, links resolved
	gitDir string
	work   string // private scratch space inside gitDir
	config map[string]string
	trees  map[string]tree // commits never change, so neither do these
}

// loadConfig reads the whole configuration in one process.
func (r *repo) loadConfig() error {
	raw, err := r.git("config", "--list", "-z")
	if err != nil {
		return err
	}
	r.config = map[string]string{}
	for _, rec := range strings.Split(raw, "\x00") {
		key, value, _ := strings.Cut(rec, "\n")
		r.config[key] = value // the last one wins, as in git
	}
	return nil
}

// ref resolves a full ref name; the files are read directly because this is
// asked on every idle run.
func (r *repo) ref(name string) string {
	if raw, err := os.ReadFile(filepath.Join(r.gitDir, filepath.FromSlash(name))); err == nil {
		if oid := strings.TrimSpace(string(raw)); len(oid) >= 40 && !strings.Contains(oid, " ") {
			return oid
		}
	}
	return r.value("rev-parse", "-q", "--verify", name)
}

func gitEnv(extra ...string) []string {
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(name) {
		// Inherited from a surrounding git hook, these would point elsewhere.
		case "GIT_DIR", "GIT_INDEX_FILE", "GIT_WORK_TREE", "GIT_PREFIX", "GIT_COMMON_DIR",
			"GIT_OBJECT_DIRECTORY", "GIT_NAMESPACE":
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never", "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C")
	return append(env, extra...)
}

func (r *repo) command(ctx context.Context, env []string, stdin []byte, args ...string) (string, error) {
	base := []string{"-C", r.dir, "-c", "core.quotepath=off", "-c", "gc.auto=0", "-c", "maintenance.auto=false",
		"-c", "core.longpaths=true"}
	cmd := exec.CommandContext(ctx, "git", append(base, args...)...)
	cmd.Env = gitEnv(env...)
	cmd.WaitDelay = 2 * time.Second
	hideWindow(cmd)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return out.String(), &gitError{args: args[0], text: strings.TrimSpace(errOut.String()), err: err}
	}
	return out.String(), nil
}

type gitError struct {
	args, text string
	err        error
}

func (e *gitError) Error() string {
	return fmt.Sprintf("git %s: %v: %s", e.args, e.err, lastLine(e.text))
}
func (e *gitError) Unwrap() error { return e.err }

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	return strings.TrimSpace(s[strings.LastIndex(s, "\n")+1:])
}

func (r *repo) git(args ...string) (string, error) { return r.gitWith(nil, nil, args...) }

func (r *repo) gitWith(env []string, stdin []byte, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), localTimeout)
	defer cancel()
	return r.command(ctx, env, stdin, args...)
}

// value is a one-line answer, "" when git has none.
func (r *repo) value(args ...string) string {
	out, err := r.git(args...)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// entry is one file in a tree; the zero value means "absent".
type entry struct{ mode, oid string }

type tree map[string]entry

// tree lists a commit's files; the caller owns the result.
func (r *repo) tree(commit string) (tree, error) {
	if commit == "" {
		return tree{}, nil
	}
	if t, ok := r.trees[commit]; ok {
		return maps.Clone(t), nil
	}
	out := tree{}
	raw, err := r.git("ls-tree", "-r", "-z", "--full-tree", commit)
	if err != nil {
		return nil, err
	}
	for _, rec := range strings.Split(raw, "\x00") {
		meta, path, ok := strings.Cut(rec, "\t")
		f := strings.Fields(meta)
		if ok && len(f) == 3 {
			out[path] = entry{mode: f[0], oid: f[2]}
		}
	}
	if r.trees == nil {
		r.trees = map[string]tree{}
	}
	r.trees[commit] = maps.Clone(out)
	return out, nil
}

// blobs reads objects in one process.
func (r *repo) blobs(oids []string) (map[string][]byte, error) {
	out := map[string][]byte{}
	var in strings.Builder
	for _, oid := range oids {
		if _, seen := out[oid]; oid == "" || seen {
			continue
		}
		out[oid] = nil
		in.WriteString(oid + "\n")
	}
	if in.Len() == 0 {
		return out, nil
	}
	raw, err := r.gitWith(nil, []byte(in.String()), "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	for len(raw) > 0 {
		head, rest, ok := strings.Cut(raw, "\n")
		f := strings.Fields(head)
		if !ok || len(f) != 3 {
			return nil, errors.New("git cat-file: missing object " + head)
		}
		var size int
		if _, err := fmt.Sscanf(f[2], "%d", &size); err != nil || size+1 > len(rest) {
			return nil, errors.New("git cat-file: short answer")
		}
		out[f[0]] = []byte(rest[:size])
		raw = rest[size+1:]
	}
	return out, nil
}

func (r *repo) blob(oid string) ([]byte, error) {
	if oid == "" {
		return nil, nil
	}
	m, err := r.blobs([]string{oid})
	if err != nil {
		return nil, err
	}
	return m[oid], nil
}

// writeBlobs stores exactly these bytes (no filters): what was scanned is what
// is committed, even if the file changes meanwhile.
func (r *repo) writeBlobs(contents [][]byte) ([]string, error) {
	if len(contents) == 0 {
		return nil, nil
	}
	dir, err := os.MkdirTemp(r.work, "blobs-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	var in strings.Builder
	for i, c := range contents {
		p := filepath.Join(dir, fmt.Sprint(i))
		if err := os.WriteFile(p, c, 0o600); err != nil {
			return nil, err
		}
		in.WriteString(filepath.ToSlash(p) + "\n")
	}
	out, err := r.gitWith(nil, []byte(in.String()), "hash-object", "-w", "--no-filters", "--stdin-paths")
	if err != nil {
		return nil, err
	}
	oids := strings.Fields(out)
	if len(oids) != len(contents) {
		return nil, errors.New("git hash-object: unexpected answer")
	}
	return oids, nil
}

// oidOf is the object id git gives these bytes, in the format of a sample id.
func oidOf(data []byte, like string) string {
	head := fmt.Sprintf("blob %d\x00", len(data))
	if len(like) == 64 {
		sum := sha256.Sum256(append([]byte(head), data...))
		return hex.EncodeToString(sum[:])
	}
	sum := sha1.Sum(append([]byte(head), data...))
	return hex.EncodeToString(sum[:])
}

// indexInfo lists deletions first, so a file can give way to a folder.
func indexInfo(changes tree) []byte {
	var gone, put strings.Builder
	for path, e := range changes {
		if e.oid == "" {
			gone.WriteString("0 0000000000000000000000000000000000000000\t" + path + "\x00")
		} else {
			put.WriteString(e.mode + " " + e.oid + "\t" + path + "\x00")
		}
	}
	return []byte(gone.String() + put.String())
}

// commit builds a commit from a parent's tree plus changes, without touching
// the real index or any file.
func (r *repo) commit(baseTree string, changes tree, message string, parents ...string) (string, error) {
	index := filepath.Join(r.work, "index")
	os.Remove(index)
	os.Remove(index + ".lock")
	defer os.Remove(index)
	env := []string{"GIT_INDEX_FILE=" + index}
	read := []string{"read-tree", "--empty"}
	if baseTree != "" {
		read = []string{"read-tree", baseTree}
	}
	if _, err := r.gitWith(env, nil, read...); err != nil {
		return "", err
	}
	if len(changes) > 0 {
		if _, err := r.gitWith(env, indexInfo(changes), "update-index", "--replace", "-z", "--index-info"); err != nil {
			return "", err
		}
	}
	id, err := r.gitWith(env, nil, "write-tree")
	if err != nil {
		return "", err
	}
	args := []string{"commit-tree", strings.TrimSpace(id), "-m", message}
	for _, p := range parents {
		if p != "" {
			args = append(args, "-p", p)
		}
	}
	out, err := r.gitWith(r.identityEnv(), nil, args...)
	return strings.TrimSpace(out), err
}

// identityEnv supplies an author only when the machine has none configured.
func (r *repo) identityEnv() []string {
	if r.config["user.email"] != "" || os.Getenv("GIT_AUTHOR_EMAIL") != "" {
		return nil
	}
	name := hostName()
	return []string{"GIT_AUTHOR_NAME=" + name, "GIT_AUTHOR_EMAIL=sync@" + name,
		"GIT_COMMITTER_NAME=" + name, "GIT_COMMITTER_EMAIL=sync@" + name}
}

// advance records changes in the real index and then moves the branch. The
// index goes first: an index behind HEAD would make somebody's next manual
// commit silently revert what just arrived.
func (r *repo) advance(branch, from, to string, changes tree, reason string) error {
	if len(changes) > 0 {
		var err error
		for i := 0; i < 15; i++ {
			if _, err = r.gitWith(nil, indexInfo(changes), "update-index", "--replace", "-z", "--index-info"); err == nil {
				break
			}
			if _, statErr := os.Stat(filepath.Join(r.gitDir, "index.lock")); statErr != nil {
				break
			}
			time.Sleep(200 * time.Millisecond) // another git command holds the index
		}
		if err != nil {
			return err
		}
	}
	if from == "" {
		from = strings.Repeat("0", len(to))
	}
	if _, err := r.git("update-ref", "-m", "sync: "+reason, branch, to, from); err != nil {
		return errMoved
	}
	_, _ = r.git("update-index", "-q", "--refresh")
	return nil
}

// errMoved: someone else committed meanwhile; start the round again.
var errMoved = errors.New("branch moved during sync")

// removeStaleLocks clears lock files a killed git left behind. Git never
// removes them itself and every later command would fail.
func (r *repo) removeStaleLocks(now time.Time) {
	stale := func(p string) {
		if info, err := os.Stat(p); err == nil && !info.IsDir() && now.Sub(info.ModTime()) > 10*time.Minute {
			os.Remove(p)
		}
	}
	top, _ := filepath.Glob(filepath.Join(r.gitDir, "*.lock"))
	for _, p := range top {
		stale(p)
	}
	_ = filepath.WalkDir(filepath.Join(r.gitDir, "refs"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".lock") {
			stale(p)
		}
		return nil
	})
}

func hostName() string {
	name, err := os.Hostname()
	if err != nil || name == "" {
		return "unknown"
	}
	return strings.Join(strings.Fields(name), "-")
}
