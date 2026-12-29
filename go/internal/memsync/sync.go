// Package memsync keeps the shared memory (~/.memory) the same on one person's
// computers with plain git: commit, fetch, merge, push.
//
// Merges are computed without touching the working tree (git merge-tree) and
// brought in as a fast-forward, which git refuses when it would overwrite an
// edit in progress. So no merge is ever left half done, no conflict marker
// reaches a file, and a refused merge simply waits for the next run.
package memsync

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Xeressa7/agent-context/go/internal/brain"
	"github.com/Xeressa7/agent-context/go/internal/update"
)

// Finding is one value that must not leave this computer.
type Finding struct{ Rule, Value string }

// Repo is the shared memory on this computer.
type Repo struct {
	Dir     string
	Host    string
	Scan    func([]byte) []Finding
	branch  string
	sending bool         // in the background, with time to spare
	step    func(string) // tests stop a run here
}

// State is what the next session needs to know.
type State struct {
	Problem  string         `json:"problem,omitempty"`  // needs a person
	Offline  bool           `json:"offline,omitempty"`  // the last run did not reach the remote
	Waiting  time.Time      `json:"waiting"`            // since when something is unsent; zero when nothing is
	Tried    time.Time      `json:"tried"`              // last attempt to send
	Held     []Held         `json:"held,omitempty"`     // changed files that are not committed
	Restored map[string]int `json:"restored,omitempty"` // memory root -> files put back
}

// Held is a file that stays here, and the reason.
type Held struct{ Path, Why string }

// ErrBusy: another run on this computer holds the lock.
var ErrBusy = errors.New("baska bir esitleme suruyor")

// ErrInUse: an uncommitted file is in the way of the merge; nothing was changed.
var ErrInUse = errors.New("gelen bir degisiklik, burada henuz kaydedilmemis bir dosyaya denk geldi; sonra yeniden denenecek")

// Pull brings in what other computers sent. Local changes are committed first,
// so the merge can see them.
func (r *Repo) Pull() (State, error) { return r.locked(2*time.Second, r.exchange) }

// Send commits, merges and pushes. Without anything to send it stays offline.
func (r *Repo) Send() (State, error) {
	r.sending = true
	return r.locked(30*time.Second, r.exchange)
}

// Commit records local changes, and puts a wiped memory back, without the network.
func (r *Repo) Commit() error {
	_, err := r.locked(2*time.Second, r.commit)
	return err
}

// Remove deletes one project's notes on every computer; the only way to delete
// a whole memory. Its history stays.
func (r *Repo) Remove(id string) error {
	_, err := r.locked(30*time.Second, func(s *State) error {
		if err := r.commit(s); err != nil {
			return err
		}
		if _, err := r.git("rm", "-r", "-q", "--", brain.ProjectsDir+"/"+id); err != nil {
			return err
		}
		return r.record()
	})
	return err
}

// locked runs work under the machine-wide lock and keeps its state.
func (r *Repo) locked(wait time.Duration, work func(*State) error) (State, error) {
	if err := os.MkdirAll(r.file(""), 0o700); err != nil {
		return State{}, err
	}
	for deadline := time.Now().Add(wait); ; time.Sleep(50 * time.Millisecond) {
		unlock, err := update.TryLock(r.file("lock"))
		if err != nil {
			return State{}, err
		}
		if unlock != nil {
			defer unlock()
			break
		}
		if time.Now().After(deadline) {
			return r.State(), ErrBusy
		}
	}
	r.prepare()
	s := r.State()
	if s.Problem = r.blocked(); s.Problem != "" {
		return s, r.save(s)
	}
	err := work(&s)
	if ahead, _ := r.distance(); ahead == 0 && err == nil {
		s.Waiting = time.Time{}
	} else if s.Waiting.IsZero() {
		s.Waiting = time.Now()
	}
	return s, errors.Join(err, r.save(s))
}

func (r *Repo) exchange(s *State) error {
	err := r.commit(s)
	r.at("committed")
	if r.sending {
		if ahead, _ := r.distance(); ahead == 0 && err == nil {
			return nil
		}
		s.Tried = time.Now()
	}
	if err != nil {
		return err
	}
	s.Offline = false
	for retry := false; ; retry = true {
		if _, err := r.remote("fetch", "-q", "--no-tags", "origin"); err != nil {
			if denied.MatchString(err.Error()) {
				s.Problem = "uzak depo girisi kabul etmiyor"
			} else {
				s.Offline = true // normal, the next run tries again
			}
			return nil
		}
		r.at("fetched")
		if err := r.merge(s); err != nil {
			return err
		}
		r.at("merged")
		if ahead, _ := r.distance(); ahead == 0 {
			return nil
		}
		if s.Problem = r.unpublishable(); s.Problem != "" || !r.sending {
			return nil
		}
		_, err := r.remote("push", "-q", "origin", "HEAD:refs/heads/"+r.branch)
		if err == nil || retry || !raced.MatchString(err.Error()) {
			return err
		}
	}
}

var (
	raced  = regexp.MustCompile(`fetch first|non-fast-forward|cannot lock ref|failed to update ref|incorrect old value`)
	denied = regexp.MustCompile(`(?i)authentication failed|permission denied|could not read (username|password)|access denied|repository not found|host key verification|error: 40[13]`)
)

// blocked names a state only a person can resolve.
func (r *Repo) blocked() string {
	for _, name := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply"} {
		if _, err := os.Stat(filepath.Join(r.Dir, ".git", name)); err == nil {
			return "hafiza deposunda yarim kalmis bir git islemi var"
		}
	}
	if out, _ := r.git("ls-files", "--unmerged"); out != "" {
		return "hafiza deposunda cozulmemis bir birlestirme var"
	}
	r.branch = r.symref("HEAD", "refs/heads/")
	main := r.symref("refs/remotes/origin/HEAD", "refs/remotes/origin/")
	if r.branch == "" || (main != "" && main != r.branch) ||
		(main == "" && !r.exists(r.upstream()) && r.value("for-each-ref", "refs/remotes/origin") != "") {
		return "hafiza deposu baska bir dalda duruyor"
	}
	return ""
}

// ---------------------------------------------------------------- commit

// commit records what changed on disk, except files that must stay here.
func (r *Repo) commit(s *State) error {
	out, err := r.git("status", "--porcelain", "-z", "-uall", "--no-renames", "--", ".", noDigests)
	if err != nil {
		return err
	}
	s.Held = nil
	if out == "" {
		return nil
	}
	add, held := []string{".", noDigests}, []string{}
	for _, entry := range list(out) {
		path := entry[3:]
		if why := r.refuse(path); why != "" {
			s.Held = append(s.Held, Held{path, why})
			held = append(held, ":(literal)"+path)
			add = append(add, ":(exclude,literal)"+path)
		}
	}
	if len(held) > 0 { // somebody may have staged them
		if err := r.each(held, "reset", "-q"); err != nil {
			return err
		}
	}
	if err := r.each(add, "add", "-A"); err != nil {
		return err
	}
	if err := r.restoreWiped(s); err != nil {
		return err
	}
	return r.record()
}

// record commits what is staged. Other sessions read host, time and paths of
// these commits (see Peers).
func (r *Repo) record() error {
	if _, err := r.git("diff", "--cached", "--quiet"); err == nil {
		return nil
	}
	_, err := r.git("commit", "-q", "-m", r.subject())
	return err
}

// restoreWiped puts a memory back that is about to lose nearly all of its
// notes, unless they moved elsewhere: agents reach the notes through a link
// inside the project, where a clean-up command deletes the originals.
func (r *Repo) restoreWiped(s *State) error {
	out, _ := r.git("diff", "--cached", "-z", "-M", "--diff-filter=D", "--name-only")
	if out == "" {
		return nil
	}
	tracked, err := r.git("ls-tree", "-r", "-z", "--name-only", "HEAD")
	if err != nil {
		return err
	}
	had, lost := byMemory(list(tracked)), byMemory(list(out))
	for root, files := range lost {
		// Without its identity file half is enough: a running session may
		// already have written some files again.
		all, gone := notes(had[root]), notes(files)
		if gone == 0 || (gone*10 < all*8 && !(gone*2 >= all && slices.Contains(files, root+brain.ProjectFile))) {
			continue
		}
		for i, f := range files {
			files[i] = ":(literal)" + f
		}
		if err := r.each(files, "restore", "--source=HEAD", "--staged", "--worktree"); err != nil {
			return err
		}
		if s.Restored == nil {
			s.Restored = map[string]int{}
		}
		s.Restored[root] += len(files)
	}
	return nil
}

func byMemory(paths []string) map[string][]string {
	out := map[string][]string{}
	for _, p := range paths {
		out[brain.MemoryRoot(p)] = append(out[brain.MemoryRoot(p)], p)
	}
	return out
}

func notes(paths []string) (n int) {
	for _, p := range paths {
		if strings.HasSuffix(p, ".md") {
			n++
		}
	}
	return n
}

// refuse says why a changed file stays on this computer, "" when it may go.
func (r *Repo) refuse(path string) string {
	if strings.HasSuffix(path, "/") {
		return "icinde ayri bir git deposu var"
	}
	if strings.ContainsAny(path, `\:*?"<>|`) {
		return "adi her bilgisayarda gecerli degil"
	}
	data, err := os.ReadFile(r.path(path))
	if err != nil && !os.IsNotExist(err) {
		return "dosya okunamadi"
	}
	if rule := r.newFinding(data, "HEAD:"+path); rule != "" {
		return "gizli bir deger iceriyor gibi (" + rule + ")"
	}
	return ""
}

// newFinding names a finding in data that none of the given versions has.
func (r *Repo) newFinding(data []byte, versions ...string) string {
	found, known := r.Scan(data), map[string]bool{}
	for i := 0; i < len(versions) && len(found) > 0; i++ {
		old, _ := r.git("cat-file", "blob", versions[i])
		for _, f := range r.Scan([]byte(old)) {
			known[f.Value] = true
		}
	}
	for _, f := range found {
		if !known[f.Value] {
			return f.Rule
		}
	}
	return ""
}

// ---------------------------------------------------------------- merge

func (r *Repo) merge(s *State) error {
	ahead, behind := r.distance()
	if behind == 0 {
		return nil
	}
	target := r.upstream()
	if ahead > 0 {
		var err error
		if target, err = r.join(target); err != nil {
			return err
		}
		r.at("joined")
	}
	_, err := r.git("merge", "-q", "--ff-only", "--no-autostash", target)
	if err != nil && strings.Contains(err.Error(), "would be overwritten") {
		for _, h := range s.Held { // this one will not go away by itself
			if strings.Contains(err.Error(), "\t"+h.Path+"\n") {
				s.Problem = "`" + h.Path + "` gonderilemiyor ve baska bir bilgisayarda da degismis, bu yuzden yeni notlar da alinamiyor"
			}
		}
		return ErrInUse
	}
	return err
}

// join makes the merge commit of HEAD and theirs. Where both changed the same
// lines, ours stays and their whole version is put next to it under a name
// that is no note. A deletion yields to a change.
func (r *Repo) join(theirs string) (string, error) {
	out, err := r.git("merge-tree", "--write-tree", "-z", "--no-messages", "HEAD", theirs)
	tree, conflicts, _ := strings.Cut(out, "\x00")
	var exit *exec.ExitError
	if err != nil && !(errors.As(err, &exit) && exit.ExitCode() == 1 && conflicts != "") {
		return "", err
	}
	if conflicts != "" {
		var index strings.Builder
		ours := ""
		for _, entry := range list(conflicts) { // "mode oid stage<TAB>path", ours before theirs
			meta, path, _ := strings.Cut(entry, "\t")
			f := strings.Fields(meta)
			if len(f) != 3 || f[2] == "1" {
				continue
			}
			if f[2] == "2" {
				ours = path
			} else if path == ours {
				path += copyMark + f[1][:8]
			}
			fmt.Fprintf(&index, "%s %s\t%s\x00", f[0], f[1], path)
		}
		env := []string{"GIT_INDEX_FILE=" + r.file("index")}
		if _, err := r.run(localLimit, "", env, "read-tree", tree); err != nil {
			return "", err
		}
		if _, err := r.run(localLimit, index.String(), env, "update-index", "--add", "-z", "--index-info"); err != nil {
			return "", err
		}
		if tree, err = r.run(localLimit, "", env, "write-tree"); err != nil {
			return "", err
		}
	}
	commit, err := r.git("commit-tree", strings.TrimSpace(tree), "-p", "HEAD", "-p", theirs, "-m", r.subject())
	return strings.TrimSpace(commit), err
}

// copyMark names the other version kept by join: note.md.conflict-1a2b3c4d.
const copyMark = ".conflict-"

// CopyOf returns the note a kept version belongs to, "" for any other file.
func CopyOf(path string) string {
	return path[:max(strings.LastIndex(path, copyMark), 0)]
}

// distance counts the commits the other side is missing, and this one.
func (r *Repo) distance() (ahead, behind int) {
	if out := r.value("rev-list", "--left-right", "--count", "HEAD..."+r.upstream()); out != "" {
		fmt.Sscan(out, &ahead, &behind)
	} else if r.exists("HEAD") {
		ahead = 1 // the remote is still empty
	}
	return ahead, behind
}

// importedRefs + project id: an imported history whose findings a person has
// accepted (scripts/import_memory.py).
const importedRefs = "refs/ctx/approved/"

// unpublishable looks through everything about to leave, hand-made commits
// included.
func (r *Repo) unpublishable() string {
	out, err := r.git("rev-list", "--objects", "--filter=object:type=blob", "--filter-provided-objects",
		"HEAD", "--not", "--remotes=origin", "--glob="+importedRefs+"*")
	if err != nil {
		return "gonderilecek notlar taranamadi"
	}
	for _, line := range strings.Split(out, "\n") {
		oid, path, _ := strings.Cut(line, " ")
		if path == "" {
			continue
		}
		data, err := r.git("cat-file", "blob", oid)
		if err != nil {
			return "gonderilecek notlar taranamadi"
		}
		imported := importedRefs + filepath.Base(brain.MemoryRoot(path))
		if rule := r.newFinding([]byte(data), r.upstream()+":"+path, imported+":"+path); rule != "" {
			return "elle atilmis bir commit gizli bir deger iceriyor (`" + path + "`: " + rule + ")"
		}
	}
	return ""
}

// ---------------------------------------------------------------- state

// State reads what the last run left.
func (r *Repo) State() (s State) {
	raw, _ := os.ReadFile(r.file("state.json"))
	_ = json.Unmarshal(raw, &s)
	return s
}

func (r *Repo) save(s State) error {
	raw, err := json.Marshal(s)
	return errors.Join(err, os.WriteFile(r.file("state.tmp"), raw, 0o600), os.Rename(r.file("state.tmp"), r.file("state.json")))
}

// TakeRestored returns how many files were put back in a memory, once.
func (r *Repo) TakeRestored(root string) (n int) {
	if r.State().Restored[root] > 0 {
		_, _ = r.locked(time.Second, func(s *State) error {
			n = s.Restored[root]
			delete(s.Restored, root)
			return nil
		})
	}
	return n
}
