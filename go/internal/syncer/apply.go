package syncer

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Xeressa7/agent-context/go/internal/brain"
)

// settleTime lets a writer that read a file just before it was swapped finish;
// its result is then seen before HEAD moves.
var settleTime = 150 * time.Millisecond

// swap is the journal of one file replacement. The displaced content stays in
// slot until the next run: a program may still be writing to it.
type swap struct {
	Path string `json:"path"`
	Old  entryJSON
	New  entryJSON
}

type entryJSON struct{ Mode, Oid string }

func (e entryJSON) entry() entry { return entry{mode: e.Mode, oid: e.Oid} }

func (s *session) opsDir() string        { return filepath.Join(s.work, "ops") }
func (s *session) abs(p string) string   { return filepath.Join(s.dir, filepath.FromSlash(p)) }
func (s *session) slot(id string) string { return filepath.Join(s.opsDir(), id+".slot") }

// matches reports whether file bytes are the given version, line endings aside.
func (s *session) matches(data []byte, e entry) bool {
	if e.oid == "" {
		return false
	}
	if oidOf(data, e.oid) == e.oid || oidOf(toLF(data), e.oid) == e.oid {
		return true
	}
	want, err := s.blob(e.oid)
	return err == nil && sameText(data, want)
}

// applyAll brings the files on disk to the new versions. Files that could not
// be updated are returned with the version their content is based on.
func (s *session) applyAll(changes tree, old func(string) entry) (failed map[string]entry, err error) {
	var oids []string
	for _, e := range changes {
		oids = append(oids, e.oid)
	}
	data, err := s.blobs(oids)
	if err != nil {
		return nil, err
	}
	type done struct{ id, path string }
	var swaps []done
	failed = map[string]entry{}
	// A rename that only changes case is one file here, not a deletion and a
	// new file: from maps the new name to the old one.
	from, renamed := map[string]string{}, map[string]bool{}
	if foldsCase {
		byName := map[string]string{}
		for p, e := range changes {
			if e.oid == "" {
				byName[strings.ToLower(p)] = p
			}
		}
		for p, e := range changes {
			if was, ok := byName[strings.ToLower(p)]; ok && e.oid != "" {
				from[p], renamed[was] = was, true
			}
		}
	}
	base := func(p string) entry {
		if was, ok := from[p]; ok {
			return old(was)
		}
		return old(p)
	}
	for _, p := range sortedPaths(changes) {
		if s.landed[p] {
			s.again = true // whatever is there now was made from the new version
			continue
		}
		if renamed[p] || unmanaged(changes[p]) || unmanaged(old(p)) {
			continue
		}
		id, ok := s.apply(p, base(p), changes[p], data[changes[p].oid])
		if was, isRename := from[p]; isRename && s.actualName(p) != p {
			_ = os.Rename(s.abs(was), s.abs(p))
		}
		if !ok {
			failed[p] = base(p)
		} else {
			s.markLanded(p)
			if id != "" {
				swaps = append(swaps, done{id, p})
			}
		}
		s.step("apply")
	}
	if len(changes) > 0 {
		time.Sleep(settleTime)
	}
	for _, sw := range swaps {
		if !s.checkSwap(sw.id) {
			failed[sw.path] = base(sw.path)
		}
	}
	for p, e := range changes {
		if _, bad := failed[p]; bad || s.landed[p] || renamed[p] || unmanaged(e) || unmanaged(old(p)) {
			continue
		}
		cur, readErr := os.ReadFile(s.abs(p))
		switch {
		case e.oid == "":
			if !os.IsNotExist(readErr) && s.actualName(p) == p {
				failed[p] = base(p)
			}
		case readErr != nil:
			failed[p] = base(p)
		case !s.matches(cur, e):
			// Saved a moment after the swap. Made from the new version it is an
			// ordinary edit; otherwise its author had read the old one.
			before, err := s.blob(base(p).oid)
			if err != nil {
				return nil, err
			}
			_, keeps, added, has := lineage(before, data[e.oid], cur)
			if has > keeps || (added == 0 && keeps == 0) {
				s.again = true
			} else {
				failed[p] = base(p)
			}
		}
	}
	return failed, nil
}

// markLanded notes progress for resume; only merges keep such a list.
func (s *session) markLanded(p string) {
	if s.landed == nil {
		return
	}
	if f, err := os.OpenFile(s.landedFile(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		_, _ = f.WriteString(p + "\x00")
		_ = f.Close()
	}
}

// apply replaces one file if it still holds the old version. It returns a
// journal id when something was displaced.
func (s *session) apply(p string, old, want entry, data []byte) (id string, ok bool) {
	target := s.abs(p)
	if !portable(p) {
		return "", false
	}
	dir := filepath.Dir(target)
	if want.oid != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", false
		}
	} else if _, err := os.Lstat(target); os.IsNotExist(err) {
		return "", true
	}
	// Never write through a link that leads out of the repository.
	if !strings.EqualFold(brain.Physical(dir), dir) {
		return "", false
	}
	run := func() error { id, ok = s.applyLocked(target, p, old, want, data); return nil }
	if s.opts.DirLock == nil {
		_ = run()
	} else if err := s.opts.DirLock(dir, run); err != nil {
		return "", false
	}
	return id, ok
}

func (s *session) applyLocked(target, p string, old, want entry, data []byte) (string, bool) {
	info, err := os.Lstat(target)
	missing := os.IsNotExist(err)
	if err != nil && !missing {
		return "", false
	}
	var cur []byte
	if !missing {
		if !info.Mode().IsRegular() {
			return "", false
		}
		if cur, err = os.ReadFile(target); err != nil {
			return "", false
		}
		if want.oid != "" && s.matches(cur, want) {
			return "", true
		}
	}
	if missing != (old.oid == "") || (!missing && !s.matches(cur, old)) {
		return "", false
	}

	s.seq++
	id := fmt.Sprintf("%d-%d", time.Now().UnixNano(), s.seq)
	slot := s.slot(id)
	if want.oid != "" {
		mode := os.FileMode(0o644)
		if info != nil {
			mode = info.Mode().Perm()
		}
		if want.mode == "100755" {
			mode |= 0o111
		}
		if err := writeSynced(slot+".part", data, mode); err != nil {
			return "", false
		}
		if runtime.GOOS != "windows" {
			_ = os.Chmod(slot+".part", mode)
		}
		if missing {
			err := moveNoReplace(slot+".part", target)
			os.Remove(slot + ".part")
			return "", err == nil
		}
	}
	journal := swap{Path: p, Old: entryJSON{old.mode, old.oid}, New: entryJSON{want.mode, want.oid}}
	if err := writeJSON(filepath.Join(s.opsDir(), id+".json"), journal); err != nil {
		return "", false
	}
	if want.oid == "" {
		err = os.Rename(target, slot)
	} else if err = os.Rename(slot+".part", slot); err == nil {
		err = exchange(slot, target)
	}
	if err != nil {
		s.checkSwap(id)
		s.dropSwap(id)
		return "", false
	}
	return id, s.checkSwap(id)
}

// checkSwap looks for an edit that ended up in the displaced file. It is put
// back in place, or kept as a copy when the new file was edited as well.
func (s *session) checkSwap(id string) bool {
	var j swap
	if !readJSON(filepath.Join(s.opsDir(), id+".json"), &j) {
		return true
	}
	slot, target := s.slot(id), s.abs(j.Path)
	// Leftover of a replacement that was interrupted half way.
	if _, err := os.Lstat(slot + ".old"); err == nil {
		if moveNoReplace(slot+".old", target) != nil {
			os.Remove(slot)
			if os.Rename(slot+".old", slot) != nil {
				return false
			}
		}
	}
	held, err := os.ReadFile(slot)
	if err != nil || s.matches(held, j.Old.entry()) || s.matches(held, j.New.entry()) {
		return true
	}
	// The displaced file holds an edit made on top of the old version.
	s.needBase(j.Path, j.Old.entry(), j.New.Oid)
	cur, readErr := os.ReadFile(target)
	switch {
	case os.IsNotExist(readErr):
		if moveNoReplace(slot, target) == nil {
			return false
		}
	case readErr == nil && s.matches(cur, j.New.entry()):
		if exchange(slot, target) == nil {
			if out, err := os.ReadFile(slot); err != nil || !s.matches(out, j.New.entry()) {
				s.unsaved[id] = err != nil || !s.keepCopy(j.Path, out)
			}
			return false
		}
	}
	s.unsaved[id] = !s.keepCopy(j.Path, held)
	return false
}

// keepCopy saves content that has no other home; the next commit picks it up.
func (s *session) keepCopy(p string, data []byte) bool {
	like := strings.Repeat("0", 40)
	target := s.abs(conflictPath(p, oidOf(toLF(data), like)))
	if _, err := os.Lstat(target); err == nil {
		return true
	}
	return os.MkdirAll(filepath.Dir(target), 0o755) == nil && writeSynced(target, toLF(data), 0o644) == nil
}

// dropSwap ends a journal entry, unless it still holds the only copy of
// something.
func (s *session) dropSwap(id string) {
	if _, err := os.Lstat(s.slot(id) + ".old"); err == nil || s.unsaved[id] {
		return
	}
	for _, suffix := range []string{".slot", ".slot.part", ".json"} {
		os.Remove(filepath.Join(s.opsDir(), id+suffix))
	}
}

// recoverSwaps finishes what an earlier run left: interrupted replacements and
// edits that were written to a displaced file after that run ended.
func (s *session) recoverSwaps() error {
	entries, err := os.ReadDir(s.opsDir())
	if err != nil {
		return os.MkdirAll(s.opsDir(), 0o700)
	}
	for _, e := range entries {
		id, isJournal := strings.CutSuffix(e.Name(), ".json")
		if !isJournal {
			continue
		}
		s.checkSwap(id)
	}
	if err := s.saveBases(); err != nil {
		return err
	}
	for _, e := range entries {
		id, _, _ := strings.Cut(e.Name(), ".")
		s.dropSwap(id)
	}
	return nil
}

// removeEmptyDirs drops folders a deletion emptied, up to the memory's root.
func (s *session) removeEmptyDirs(changes tree) {
	for p, e := range changes {
		if e.oid != "" {
			continue
		}
		root := strings.TrimSuffix(MemoryRoot(p), "/")
		for dir := pathDir(p); dir != "" && dir != root; dir = pathDir(dir) {
			if os.Remove(s.abs(dir)) != nil {
				break
			}
		}
	}
}

func pathDir(p string) string {
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[:i]
	}
	return ""
}
