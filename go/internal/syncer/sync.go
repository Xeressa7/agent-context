package syncer

import (
	"context"
	"errors"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Xeressa7/agent-context/go/internal/brain"
	"github.com/Xeressa7/agent-context/go/internal/core"
)

// ScanFunc returns the reasons a file must not leave this computer.
type ScanFunc func(path string, data []byte) []Reason

// Options configures one run.
type Options struct {
	Dir  string // the shared memory
	Scan ScanFunc
	// DirLock serializes with this tool's own writers (read, change, rename)
	// in one directory. Optional.
	DirLock func(dir string, fn func() error) error
	// Overwrites reports that a rewrite of sessions/CURRENT.md dropped another
	// session's entry; the previous version is then kept as a copy. Optional.
	Overwrites func(before, after []byte) bool
	// Remove deletes one project (its folder name) on purpose, everywhere.
	Remove string
	// KeepDir receives a copy of every held version. Optional.
	KeepDir string
	// Timeout caps the whole run; network calls stop at it.
	Timeout time.Duration
	// Wait is how long to wait for a run already in progress.
	Wait time.Duration

	now  func() time.Time
	host string
	step func(string) // tests: called between steps
}

var (
	// ErrNotSynced: no repository or no remote; there is nothing to do.
	ErrNotSynced = errors.New("shared memory has no remote")
	// ErrBusy: another run holds the lock.
	ErrBusy = errors.New("another sync is running")
)

const (
	defaultTimeout = 90 * time.Second
	networkTimeout = 45 * time.Second
	maxRounds      = 8
	maxEditRounds  = 2
)

type session struct {
	*repo
	opts       Options
	host       string
	branch     string // full ref
	head       string // commit, "" before the first one
	remote     string // name
	remoteRef  string // full ref on the remote
	tracking   string // full local ref mirroring it
	held       []Held
	bases      map[string]base
	basesDirty bool
	arrivals   []Arrival
	unsaved    map[string]bool
	landed     map[string]bool // files of the current merge already on disk
	again      bool            // something changed late: one more round
	behind     bool            // the remote has commits that are not here yet
	seq        int
}

func (s *session) now() time.Time {
	if s.opts.now != nil {
		return s.opts.now()
	}
	return time.Now()
}

func (s *session) step(name string) {
	if s.opts.step != nil {
		s.opts.step(name)
	}
}

// Configured reports whether dir is a repository with a remote, without
// starting a process.
func Configured(dir string) bool {
	raw, err := os.ReadFile(filepath.Join(dir, ".git", "config"))
	return err == nil && strings.Contains(string(raw), "[remote ")
}

// open takes the lock on a clone.
func open(opts Options) (*session, func(), error) {
	dir := brain.Physical(opts.Dir)
	r := &repo{dir: dir, gitDir: filepath.Join(dir, ".git")}
	r.work = workDir(r.gitDir)
	if !Configured(dir) {
		return nil, nil, ErrNotSynced
	}
	if err := os.MkdirAll(r.work, 0o700); err != nil {
		return nil, nil, err
	}
	unlock, err := waitLock(filepath.Join(r.work, "lock"), opts.Wait)
	if err != nil {
		return nil, nil, err
	}
	s := &session{repo: r, opts: opts, host: opts.host, unsaved: map[string]bool{}}
	if s.host == "" {
		s.host = hostName()
	}
	return s, unlock, nil
}

// Run brings the local clone and the remote to the same state.
func Run(opts Options) (Status, error) {
	s, unlock, err := open(opts)
	if err != nil {
		return Status{}, err
	}
	defer unlock()
	status, _ := ReadStatus(s.dir)
	status.LastTry = s.now()
	err = s.run(&status)
	status.Problem, status.Kind = "", ""
	if err != nil {
		status.Problem, status.Kind = err.Error(), kindOf(err)
	}
	status.Held = s.held
	if s.head != "" && s.tracking != "" {
		status.Unpushed = s.count(s.tracking)
	}
	status.Behind = s.behind
	if s.head != "" {
		if rerr := s.rememberRoots(); err == nil {
			err = rerr
		}
	}
	if err == nil && !status.Offline {
		status.LastOK, status.FailingSince = s.now(), time.Time{}
		s.collectGarbage(&status)
		s.pruneKept()
	} else if status.FailingSince.IsZero() {
		status.FailingSince = s.now()
	}
	if werr := writeJSON(filepath.Join(s.work, "status.json"), status); err == nil {
		err = werr
	}
	return status, err
}

func waitLock(path string, wait time.Duration) (func(), error) {
	deadline := time.Now().Add(wait)
	for {
		unlock, err := tryLock(path)
		if err != nil {
			return nil, err
		}
		if unlock != nil {
			return unlock, nil
		}
		if time.Now().After(deadline) {
			return nil, ErrBusy
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (s *session) count(remote string) int {
	n := 0
	args := []string{"rev-list", s.head}
	switch s.ref(remote) {
	case "":
	case s.head:
		return 0
	default:
		args = append(args, "^"+remote)
	}
	out, err := s.git(args...)
	if err == nil {
		n = len(strings.Fields(out))
	}
	return n
}

// unfinished names a merge or rebase somebody left open. Its files may hold
// conflict markers, so nothing is committed until it is over.
func (s *session) unfinished() string {
	for _, name := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply"} {
		if _, err := os.Stat(filepath.Join(s.gitDir, name)); err == nil {
			return name
		}
	}
	return ""
}

// locate finds branch and remote. The branch is remembered from the first run:
// notes committed on whatever branch somebody left checked out would go
// astray.
func (s *session) locate() error {
	raw, err := os.ReadFile(filepath.Join(s.gitDir, "HEAD"))
	if err != nil {
		return err
	}
	if err := s.loadConfig(); err != nil {
		return err
	}
	s.branch = strings.TrimSpace(strings.TrimPrefix(string(raw), "ref:"))
	pinFile := filepath.Join(s.work, "branch")
	pinned := ""
	if raw, err := os.ReadFile(pinFile); err == nil {
		pinned = strings.TrimSpace(string(raw))
	} else if raw, err := os.ReadFile(filepath.Join(s.gitDir, "refs", "remotes", "origin", "HEAD")); err == nil {
		if main, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), "ref: refs/remotes/origin/"); ok {
			pinned = "refs/heads/" + main
		}
	}
	name, ok := strings.CutPrefix(s.branch, "refs/heads/")
	if !ok {
		return &problem{KindBranch, "hafiza deposu bir dalda degil (detached HEAD)"}
	}
	if pinned == "" {
		pinned = s.branch
	}
	if pinned != s.branch {
		return &problem{KindBranch, "hafiza deposu baska bir dalda: " + name + ", beklenen " + strings.TrimPrefix(pinned, "refs/heads/")}
	}
	if err := os.WriteFile(pinFile, []byte(pinned+"\n"), 0o600); err != nil {
		return err
	}
	s.remote = s.config["branch."+name+".remote"]
	if s.remote == "" || s.remote == "." {
		s.remote = "origin"
	}
	if s.config["remote."+s.remote+".url"] == "" {
		return ErrNotSynced
	}
	s.remoteRef = s.config["branch."+name+".merge"]
	if s.remoteRef == "" {
		s.remoteRef = s.branch
	}
	s.tracking = "refs/remotes/" + s.remote + "/" + strings.TrimPrefix(s.remoteRef, "refs/heads/")
	return nil
}

func (s *session) nothingOpen() error {
	if open := s.unfinished(); open != "" {
		return &problem{KindUnfinished, "hafiza deposunda yarim kalmis bir git islemi var (" + open + ")"}
	}
	return nil
}

// prepare finishes whatever an earlier run left behind.
func (s *session) prepare() error {
	s.removeStaleLocks(time.Now())
	if err := s.locate(); err != nil {
		return err
	}
	if err := s.nothingOpen(); err != nil {
		return err
	}
	s.loadBases()
	readJSON(filepath.Join(s.work, "arrivals.json"), &s.arrivals)
	if err := s.recoverSwaps(); err != nil {
		return err
	}
	if err := ensureMeta(s.dir); err != nil {
		return err
	}
	s.step("start")
	return s.resume()
}

func (s *session) run(status *Status) error {
	timeout := s.opts.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := s.prepare(); err != nil {
		return err
	}

	status.Offline = false
	for round := 0; round < maxRounds; round++ {
		if round > 0 {
			time.Sleep(time.Duration(50+rand.Intn(250)) * time.Millisecond)
		}
		s.head = s.ref(s.branch)
		if err := s.commitLocal(); err != nil {
			if errors.Is(err, errMoved) {
				continue
			}
			return err
		}
		if s.opts.Remove != "" {
			if err := s.removeProject(s.opts.Remove); errors.Is(err, errMoved) {
				continue
			} else if err != nil {
				return err
			}
			s.opts.Remove = ""
		}
		s.again = false
		remote, err := s.fetch(ctx)
		if err != nil {
			return s.unreachable(status, err)
		}
		s.step("fetched")
		if err := s.integrate(remote); err != nil {
			if errors.Is(err, errMoved) {
				continue
			}
			return err
		}
		if s.head == "" {
			return nil // both sides are empty
		}
		s.behind = false
		if err := s.markSeen(remote); err != nil {
			return err
		}
		if s.head != remote {
			if err := s.gate(remote); err != nil {
				if errors.Is(err, errMoved) || errors.Is(err, errWithheld) || errors.Is(err, errRestored) {
					continue
				}
				return err
			}
			s.step("push")
			if err := s.nothingOpen(); err != nil {
				return err
			}
			if err := s.push(ctx); err != nil {
				now, lsErr := s.remoteHead(ctx)
				if lsErr != nil {
					return s.unreachable(status, lsErr)
				}
				if now != remote {
					continue // another computer was faster
				}
				if authFailure(err) {
					return s.unreachable(status, err)
				}
				return errors.New("gonderilemedi: " + err.Error())
			}
			s.step("pushed")
			if err := s.markSeen(s.head); err != nil {
				return err
			}
		}
		if !s.retryBases() || round >= maxEditRounds {
			return nil // a file that never rests is merged by a later run
		}
	}
	return errors.New("tamamlanamadi, sonraki kosuda yeniden denenecek")
}

// retryBases: a file was being edited while its new version arrived. Another
// round merges the edit, unless the file is deliberately held back or its new
// version cannot be written at all, which is reported.
func (s *session) retryBases() bool {
	held := map[string]bool{}
	for _, h := range s.held {
		held[h.Path] = true
	}
	retry := s.again
	for p, base := range s.bases {
		if held[p] {
			continue
		}
		data, err := os.ReadFile(s.abs(p))
		if (base.Oid == "" && os.IsNotExist(err)) || (err == nil && s.matches(data, base.entry())) {
			s.held = append(s.held, Held{Path: p, Reasons: []Reason{{Kind: KindTechnical,
				Text: "yeni surum yazilamadi (salt okunur, kilitli ya da yolu cok uzun)"}}})
			continue
		}
		retry = true
	}
	return retry
}

// ---------------------------------------------------------------- problems

const (
	KindAuth       = "auth"
	KindBranch     = "branch"
	KindUnfinished = "unfinished"
	KindHistory    = "history"
	KindFirstPush  = "first-push"
	KindOther      = "other"
)

type problem struct{ kind, text string }

func (p *problem) Error() string { return p.text }

func kindOf(err error) string {
	var p *problem
	if errors.As(err, &p) {
		return p.kind
	}
	return KindOther
}

var authMessage = regexp.MustCompile(`(?i)authentication failed|could not read (?:username|password)|permission (?:to .* )?denied|terminal prompts disabled|invalid (?:username|credentials)|repository not found|returned error: 40[13]|host key verification failed|access denied`)

func authFailure(err error) bool {
	var g *gitError
	return errors.As(err, &g) && authMessage.MatchString(g.text)
}

// unreachable separates "no network", which is silent and passes, from a
// refusal that only a person can fix.
func (s *session) unreachable(status *Status, err error) error {
	if authFailure(err) {
		return &problem{KindAuth, "uzak depo girisi reddetti"}
	}
	if kindOf(err) != KindOther {
		return err
	}
	status.Offline = true
	return nil
}

// NeedsAttention reports a state that will not pass by itself: a problem only
// a person can solve, or a day without success while something is waiting.
func (s Status) NeedsAttention(now time.Time) bool {
	if s.Problem != "" && s.Kind != KindOther {
		return true
	}
	return !s.FailingSince.IsZero() && now.Sub(s.FailingSince) > 24*time.Hour &&
		(s.Problem != "" || s.Unpushed > 0 || s.Behind)
}

func (s *session) network(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, networkTimeout)
	defer cancel()
	var env []string
	if os.Getenv("GIT_SSH_COMMAND") == "" && os.Getenv("GIT_SSH") == "" && s.config["core.sshcommand"] == "" {
		env = []string{"GIT_SSH_COMMAND=ssh -o BatchMode=yes -o ConnectTimeout=8"}
	}
	return s.command(ctx, env, nil, args...)
}

func (s *session) remoteHead(ctx context.Context) (string, error) {
	out, err := s.network(ctx, "ls-remote", s.remote, s.remoteRef)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(out, "\n") {
		if oid, ref, ok := strings.Cut(line, "\t"); ok && strings.TrimSpace(ref) == s.remoteRef {
			return oid, nil
		}
	}
	return "", nil
}

// fetch returns the remote's commit. When it did not move since last time,
// one ls-remote is the whole cost.
func (s *session) fetch(ctx context.Context) (string, error) {
	head, err := s.remoteHead(ctx)
	if err != nil {
		return "", err
	}
	seen := s.ref(seenRef)
	if seen == "" {
		seen = s.ref(s.tracking)
	}
	if head == "" {
		if seen != "" {
			return "", &problem{KindHistory, "uzak depodaki dal silinmis"}
		}
		return "", nil
	}
	s.behind = head != seen
	if s.ref(s.tracking) == head && head == seen {
		return head, nil
	}
	if _, err := s.network(ctx, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", s.remote,
		"+"+s.remoteRef+":"+s.tracking); err != nil {
		return "", err
	}
	if seen != "" && seen != head {
		kept := func(commit, by string) bool {
			_, err := s.git("merge-base", "--is-ancestor", commit, by)
			return err == nil
		}
		// Rewritten here (an amend and a forced push): our own history dropped
		// the old commit as well and already contains the new one.
		ours := s.head != "" && kept(head, s.head) && !kept(seen, s.head)
		if !kept(seen, head) && !ours {
			return "", &problem{KindHistory, "uzak deponun gecmisi yeniden yazilmis"}
		}
	}
	return head, nil
}

// seenRef is the newest remote commit this clone holds. If the remote no
// longer contains it, somebody rewrote its history, perhaps to purge
// something: pushing our copy would bring that back.
const seenRef = "refs/ctx/seen"

func (s *session) markSeen(remote string) error {
	if remote == "" || s.ref(seenRef) == remote {
		return nil
	}
	_, err := s.git("update-ref", seenRef, remote)
	return err
}

func (s *session) push(ctx context.Context) error {
	_, err := s.network(ctx, "push", "--quiet", "--no-verify", s.remote, s.head+":"+s.remoteRef)
	return err
}

// integrate merges the remote's commit into the local branch and the files.
func (s *session) integrate(remote string) error {
	if remote == "" || remote == s.head {
		return nil
	}
	var common []string
	if s.head != "" {
		common = strings.Fields(s.value("merge-base", "--all", s.head, remote)) // none: unrelated
		if len(common) == 1 && common[0] == remote {
			return nil
		}
	}
	mine, err := s.tree(s.head)
	if err != nil {
		return err
	}
	fastForward := s.head == "" || (len(common) == 1 && common[0] == s.head)
	var changes tree
	var lost map[string]bool
	target := remote
	if fastForward {
		theirs, err := s.tree(remote)
		if err != nil {
			return err
		}
		changes = diffTrees(mine, theirs)
	} else {
		if changes, lost, err = s.mergeTrees(s.head, remote, common, s.opts.Scan); err != nil {
			return err
		}
		if target, err = s.commit(s.head, changes, s.message("birlestirme"), s.head, remote); err != nil {
			return err
		}
	}
	s.step("merged")
	s.clearPending()
	return s.install(pending{From: s.head, To: target, Lost: lost}, mine, changes)
}

// pending is a merge on its way to the disk. Without it, a run that dies half
// way would make the next one take the files already written for local edits.
type pending struct {
	From string          `json:"from"`
	To   string          `json:"to"`
	Lost map[string]bool `json:"lost,omitempty"`
}

func (s *session) pendingFile() string { return filepath.Join(s.work, "pending.json") }
func (s *session) landedFile() string  { return filepath.Join(s.work, "landed") }

// install writes a merge to the disk and moves the branch to it.
func (s *session) install(job pending, mine, changes tree) error {
	if err := writeJSON(s.pendingFile(), job); err != nil {
		return err
	}
	s.landed = map[string]bool{}
	if raw, err := os.ReadFile(s.landedFile()); err == nil {
		for _, p := range strings.Split(string(raw), "\x00") {
			s.landed[p] = true
		}
	}
	failed, err := s.applyAll(changes, func(p string) entry { return mine[p] })
	if err != nil {
		return err
	}
	for p, base := range failed {
		s.needBase(p, ancestor(base, job.Lost[p]), changes[p].oid)
	}
	if err := s.saveBases(); err != nil {
		return err
	}
	s.step("applied")
	if err := s.advance(s.branch, job.From, job.To, changes, "changes from "+s.remote); err != nil {
		return err
	}
	s.head = job.To
	s.step("advanced")
	s.clearPending()
	s.removeEmptyDirs(changes)
	return s.recordArrivals(job.From, job.To, mine, changes)
}

func (s *session) clearPending() {
	os.Remove(s.pendingFile())
	os.Remove(s.landedFile())
	s.landed = nil
}

// resume finishes a merge an earlier run was writing when it died.
func (s *session) resume() error {
	var job pending
	if !readJSON(s.pendingFile(), &job) || job.From != s.ref(s.branch) || s.value("cat-file", "-t", job.To) != "commit" {
		s.clearPending()
		return nil
	}
	mine, err := s.tree(job.From)
	if err != nil {
		return err
	}
	theirs, err := s.tree(job.To)
	if err != nil {
		return err
	}
	if err := s.install(job, mine, diffTrees(mine, theirs)); err != nil && !errors.Is(err, errMoved) {
		return err
	}
	return nil
}

// diffTrees lists what turns one tree into another.
func diffTrees(from, to tree) tree {
	changes := tree{}
	for p, e := range to {
		if from[p] != e {
			changes[p] = e
		}
	}
	for p := range from {
		if _, still := to[p]; !still {
			changes[p] = entry{}
		}
	}
	return changes
}

// ancestor is what an edit of our version has in common with the merged one:
// nothing, when ours was set aside.
func ancestor(ours entry, lost bool) entry {
	if lost {
		return entry{}
	}
	return ours
}

func (s *session) recordArrivals(before, remote string, mine, changes tree) error {
	hosts := map[string]string{}
	rng := remote
	if before != "" {
		rng = before + ".." + remote
	}
	log, _ := s.git("log", "--no-renames", "--format=%x1e%an%x1f%s", "--name-only", rng)
	for _, block := range strings.Split(log, "\x1e") {
		lines := strings.Split(strings.TrimSpace(block), "\n")
		author, subject, _ := strings.Cut(lines[0], "\x1f")
		host := author
		if rest, ok := strings.CutPrefix(subject, "sync: "); ok {
			host, _, _ = strings.Cut(rest, " ")
		}
		for _, p := range lines[1:] {
			if p = strings.TrimSpace(p); p != "" && hosts[p] == "" {
				hosts[p] = host // newest first
			}
		}
	}
	next := int64(1)
	if n := len(s.arrivals); n > 0 {
		next = s.arrivals[n-1].Seq + 1
	}
	var oids []string
	for p, e := range changes {
		oids = append(oids, e.oid, mine[p].oid)
	}
	data, err := s.blobs(oids)
	if err != nil {
		return err
	}
	for _, p := range sortedPaths(changes) {
		if isConflictCopy(p) || hosts[p] == "" {
			continue
		}
		title := titleOf(data[changes[p].oid])
		if title == "" {
			title = titleOf(data[mine[p].oid])
		}
		s.arrivals = append(s.arrivals, Arrival{Seq: next, At: s.now(), Path: p, Host: hosts[p],
			Title: title, Old: mine[p].oid, New: changes[p].oid,
			Private: core.Private(core.ParseFrontMatter(string(data[changes[p].oid])))})
		next++
	}
	if len(s.arrivals) > arrivalsKept {
		s.arrivals = s.arrivals[len(s.arrivals)-arrivalsKept:]
	}
	return writeJSON(filepath.Join(s.work, "arrivals.json"), s.arrivals)
}

// collectGarbage packs loose objects now and then; automatic maintenance is
// off so that it never runs outside the lock.
func (s *session) collectGarbage(status *Status) {
	if s.now().Sub(status.LastGC) < 24*time.Hour {
		return
	}
	_, _ = s.git("-c", "gc.auto=1000", "-c", "gc.autoDetach=false", "gc", "--auto", "--quiet")
	status.LastGC = s.now()
}

// Conflicts lists the copies waiting to be reconciled in one memory folder.
func Conflicts(memory string) []Conflict {
	root := filepath.Join(brain.Physical(memory), brain.ConflictsDir)
	var out []Conflict
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		if rel, err := filepath.Rel(root, p); err == nil {
			rel = filepath.ToSlash(rel)
			out = append(out, Conflict{Copy: brain.ConflictsDir + "/" + rel, Original: originalOf(rel)})
		}
		return nil
	})
	return out
}
