package syncer

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/Xeressa7/agent-context/go/internal/brain"
)

// A wiped memory: `rm -rf .memory/` in a project follows the link and empties
// the shared folder. Such a folder is put back from the last commit at once,
// before anything is written into it. Deleting notes, even many, is ordinary
// work and simply syncs.

// smallMemory: with fewer notes, losing them all is an ordinary deletion.
const smallMemory = 5

// identityFile is the file no kind of note work removes.
func identityFile(root string) string {
	if root == "" {
		return "ctx.yaml"
	}
	return root + brain.ProjectFile
}

func isNote(p string) bool {
	rel := strings.TrimPrefix(p, MemoryRoot(p))
	top, _, nested := strings.Cut(rel, "/")
	return nested && strings.HasSuffix(rel, ".md") && top != "tasks" && top != "sessions" && top != brain.ConflictsDir
}

// wipedFiles lists what a wipe took, per memory folder. had is the state
// before; gone the paths missing now; fresh the files that are new or changed
// since (a note moved elsewhere is not lost, and new notes mean that somebody
// condensed the old ones).
func wipedFiles(had tree, gone map[string]bool, fresh tree) map[string][]string {
	moved := map[string]bool{}
	condensed := map[string]bool{}
	for p, e := range fresh {
		moved[e.oid] = true
		if had[p].oid == "" && isNote(p) {
			condensed[MemoryRoot(p)] = true
		}
	}
	type count struct{ notes, lost int }
	counts := map[string]*count{}
	files := map[string][]string{}
	for p, e := range had {
		root := MemoryRoot(p)
		if counts[root] == nil {
			counts[root] = &count{}
		}
		lost := gone[p] && !moved[e.oid] && !unmanaged(e)
		if lost {
			files[root] = append(files[root], p)
		}
		if isNote(p) {
			counts[root].notes++
			if lost {
				counts[root].lost++
			}
		}
	}
	for root, c := range counts {
		id := identityFile(root)
		idLost := had[id].oid != "" && gone[id] && !moved[had[id].oid]
		notesLost := c.notes >= smallMemory && c.lost*10 >= c.notes*9 && !condensed[root]
		if !idLost && !notesLost {
			delete(files, root)
		}
	}
	return files
}

// errRestored: files were put back; look at the disk again.
var errRestored = errors.New("wiped folder restored")

// restoreWiped puts a wiped folder back from HEAD.
func (s *session) restoreWiped(paths map[string]bool) (restored bool, err error) {
	if len(paths) == 0 {
		return false, nil
	}
	head, err := s.tree(s.head)
	if err != nil {
		return false, err
	}
	gone, fresh := map[string]bool{}, tree{}
	for p := range paths {
		if _, pending := s.bases[p]; pending {
			continue
		}
		if _, err := os.Lstat(s.abs(p)); os.IsNotExist(err) {
			gone[p] = true
		} else if data, err := os.ReadFile(s.abs(p)); err == nil {
			fresh[p] = entry{mode: "100644", oid: oidOf(toLF(data), s.head)}
		}
	}
	lost := wipedFiles(head, gone, fresh)
	if len(lost) == 0 {
		return false, nil
	}
	back := tree{}
	for _, files := range lost {
		for _, p := range files {
			back[p] = head[p]
		}
	}
	if _, err := s.applyAll(back, func(string) entry { return entry{} }); err != nil {
		return false, err
	}
	return true, s.noteRestored(lost)
}

// undoManualWipe does the same for a wipe somebody committed by hand, before
// it is pushed.
func (s *session) undoManualWipe(remote string) error {
	log := s.value("log", "--format=%s", s.head, "^"+remote)
	manual := false
	for _, subject := range strings.Split(log, "\n") {
		manual = manual || (subject != "" && !strings.HasPrefix(subject, "sync: ") && !strings.HasPrefix(subject, "import: "))
	}
	if !manual {
		return nil
	}
	had, err := s.tree(remote)
	if err != nil {
		return err
	}
	head, err := s.tree(s.head)
	if err != nil {
		return err
	}
	gone, fresh := map[string]bool{}, tree{}
	for p, e := range diffTrees(had, head) {
		if e.oid == "" {
			gone[p] = true
		} else {
			fresh[p] = e
		}
	}
	lost := wipedFiles(had, gone, fresh)
	back := tree{}
	for root, files := range lost {
		if strings.Contains(log+"\n", removedMark+strings.Trim(strings.TrimPrefix(root, brain.ProjectsDir), "/")+"\n") {
			delete(lost, root)
			continue
		}
		for _, p := range files {
			back[p] = had[p]
		}
	}
	if len(back) == 0 {
		return nil
	}
	if err := s.commitAndInstall(back, "geri yuklendi", head); err != nil {
		return err
	}
	if err := s.noteRestored(lost); err != nil {
		return err
	}
	return errRestored
}

func (s *session) commitAndInstall(changes tree, note string, head tree) error {
	id, err := s.commit(s.head, changes, s.message(note), s.head)
	if err != nil {
		return err
	}
	s.clearPending()
	return s.install(pending{From: s.head, To: id}, head, changes)
}

const removedMark = "proje kaldirildi: "

// removeProject deletes a project on purpose, everywhere.
func (s *session) removeProject(id string) error {
	root := brain.ProjectsDir + "/" + id + "/"
	for _, h := range s.held {
		if strings.HasPrefix(h.Path, root) {
			return errors.New(h.Path + " henuz paylasilmadi (" + h.Why() + "); once onu cozun")
		}
	}
	head, err := s.tree(s.head)
	if err != nil {
		return err
	}
	changes := tree{}
	for p := range head {
		if strings.HasPrefix(p, root) {
			changes[p] = entry{}
		}
	}
	if len(changes) == 0 {
		return errors.New("proje yok: " + id)
	}
	return s.commitAndInstall(changes, removedMark+id, head)
}

// ---------------------------------------------------------------- for hooks

func (s *session) restoredFile() string { return filepath.Join(s.work, "restored.json") }

func (s *session) noteRestored(lost map[string][]string) error {
	all := map[string]int{}
	readJSON(s.restoredFile(), &all)
	for root, files := range lost {
		all[root] += len(files)
	}
	return writeJSON(s.restoredFile(), all)
}

// TakeRestored returns, once, how many files of a memory folder were put back.
func TakeRestored(dir, root string) int {
	file := filepath.Join(workDir(filepath.Join(dir, ".git")), "restored.json")
	all := map[string]int{}
	if !readJSON(file, &all) || all[root] == 0 {
		return 0
	}
	n := all[root]
	delete(all, root)
	_ = writeJSON(file, all)
	return n
}

// rememberRoots lets LooksWiped answer without starting git.
func (s *session) rememberRoots() error {
	head, err := s.tree(s.head)
	if err != nil {
		return err
	}
	roots := map[string]int{}
	for p := range head {
		root := MemoryRoot(p)
		if head[identityFile(root)].oid == "" {
			continue
		}
		if roots[root] += 0; isNote(p) {
			roots[root]++
		}
	}
	return writeJSON(filepath.Join(s.work, "roots.json"), roots)
}

// LooksWiped is the cheap question every hook asks before it reads or creates
// anything in the shared memory.
func LooksWiped(dir string) bool {
	roots := map[string]int{}
	if !readJSON(filepath.Join(workDir(filepath.Join(dir, ".git")), "roots.json"), &roots) {
		return false
	}
	for root, notes := range roots {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(identityFile(root)))); os.IsNotExist(err) {
			return true
		}
		if notes < smallMemory {
			continue
		}
		left := 0
		base := filepath.Join(dir, filepath.FromSlash(root))
		_ = filepath.WalkDir(base, func(p string, d os.DirEntry, err error) error {
			rel, relErr := filepath.Rel(dir, p)
			rel = filepath.ToSlash(rel)
			if err != nil || relErr != nil {
				return nil
			}
			if d.IsDir() && (d.Name() == ".git" || (root == "" && rel == brain.ProjectsDir)) {
				return filepath.SkipDir
			}
			if isNote(rel) {
				left++
			}
			return nil
		})
		if left*10 <= notes {
			return true
		}
	}
	return false
}

// Repair puts wiped folders back without any network.
func Repair(opts Options) error {
	s, unlock, err := open(opts)
	if err != nil {
		return err
	}
	defer unlock()
	if err := s.prepare(); err != nil {
		return err
	}
	s.head = s.ref(s.branch)
	paths, err := s.status()
	if err != nil {
		return err
	}
	_, err = s.restoreWiped(paths)
	return err
}
