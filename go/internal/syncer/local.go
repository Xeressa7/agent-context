package syncer

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// emptyGrace: a file that just became empty is probably being rewritten.
const emptyGrace = 10 * time.Second

func sortedPaths(t tree) []string {
	out := make([]string, 0, len(t))
	for p := range t {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// ---------------------------------------------------------------- bases

// A base records, for a file whose HEAD version moved on while the copy on
// disk could not be replaced, which version that copy was made from. Without
// it the next commit would silently revert the other computer's change.
func (s *session) basesFile() string { return filepath.Join(s.work, "bases.json") }

func (s *session) loadBases() {
	s.bases = map[string]entryJSON{}
	readJSON(s.basesFile(), &s.bases)
}

func (s *session) needBase(p string, e entry) {
	if _, have := s.bases[p]; !have {
		s.bases[p] = entryJSON{e.mode, e.oid}
		s.basesDirty = true
	}
}

func (s *session) dropBase(p string) {
	if _, have := s.bases[p]; have {
		delete(s.bases, p)
		s.basesDirty = true
	}
}

func (s *session) saveBases() error {
	if !s.basesDirty {
		return nil
	}
	if err := writeJSON(s.basesFile(), s.bases); err != nil {
		return err
	}
	s.basesDirty = false
	return nil
}

// ---------------------------------------------------------------- commit

// commitLocal records what agents wrote. The exact bytes that were scanned are
// committed. A file with a finding stays where it is, uncommitted.
func (s *session) commitLocal() error {
	raw, err := s.git("status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all")
	if err != nil {
		return err
	}
	untracked := map[string]bool{}
	candidates := map[string]bool{}
	for _, rec := range strings.Split(raw, "\x00") {
		if len(rec) > 3 {
			candidates[rec[3:]] = true
			untracked[rec[3:]] = strings.HasPrefix(rec, "??")
		}
	}
	for p := range s.bases {
		candidates[p] = true
	}
	s.held = nil
	if len(candidates) == 0 {
		return nil
	}
	head, err := s.tree(s.head)
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for _, e := range head {
		known[e.oid] = true
	}

	type edit struct {
		path string
		version
	}
	var edits []edit
	var contents [][]byte
	hold := func(p string, reasons ...string) { s.held = append(s.held, Held{Path: p, Reasons: reasons}) }
	names := make([]string, 0, len(candidates))
	for p := range candidates {
		names = append(names, p)
	}
	sort.Strings(names)
	for _, p := range names {
		h := head[p]
		if strings.HasSuffix(p, "/") {
			hold(strings.TrimSuffix(p, "/"), "ic ice git deposu")
			continue
		}
		if untracked[p] && neverSync(p) {
			continue
		}
		if !portable(p) {
			hold(p, "dosya adi her isletim sisteminde gecerli degil")
			continue
		}
		info, statErr := os.Lstat(s.abs(p))
		if statErr != nil || info.IsDir() {
			if statErr != nil && !os.IsNotExist(statErr) && !strings.Contains(statErr.Error(), "not a directory") {
				continue // cannot tell: decide next time
			}
			edits = append(edits, edit{path: p})
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if info.Size() > maxFile {
			hold(p, "dosya cok buyuk")
			continue
		}
		data, readErr := os.ReadFile(s.abs(p))
		if readErr != nil {
			continue
		}
		if len(data) == 0 && h.oid != "" && s.now().Sub(info.ModTime()) < emptyGrace && !s.matches(data, h) {
			continue
		}
		data = toLF(data)
		v := version{entry: entry{mode: fileMode(info, h)}, data: data, when: info.ModTime()}
		if s.matches(data, h) {
			v.entry = h
		} else if s.opts.Scan != nil && !known[oidOf(data, s.head)] {
			if reasons := s.opts.Scan(p, data); len(reasons) > 0 {
				hold(p, reasons...)
				continue
			}
		}
		edits = append(edits, edit{path: p, version: v})
	}

	// Names differing only in case cannot coexist everywhere.
	gone := map[string]bool{}
	taken := map[string]string{}
	for _, e := range edits {
		if e.mode == "" {
			gone[e.path] = true
		}
	}
	for p := range head {
		if !gone[p] {
			taken[strings.ToLower(p)] = p
		}
	}
	kept := edits[:0]
	for _, e := range edits {
		if e.mode != "" {
			if other, clash := taken[strings.ToLower(e.path)]; clash && other != e.path {
				hold(e.path, "ayni ad baska harf buyuklugunde var: "+other)
				continue
			}
			taken[strings.ToLower(e.path)] = e.path
		}
		kept = append(kept, e)
	}
	edits = kept
	for i := range edits {
		if edits[i].mode != "" && edits[i].oid == "" {
			contents = append(contents, edits[i].data)
		}
	}
	oids, err := s.writeBlobs(contents)
	if err != nil {
		return err
	}
	for i, n := 0, 0; i < len(edits); i++ {
		if edits[i].mode != "" && edits[i].oid == "" {
			edits[i].oid = oids[n]
			n++
		}
	}
	s.step("blobs")

	changes, onDisk := tree{}, tree{}
	before := map[string]entry{}
	var settled []string
	for _, e := range edits {
		h := head[e.path]
		base, moved := s.bases[e.path]
		from := base.entry()
		if !moved {
			from = h
			if old, stale := s.staleOverwrite(e.path, h, e.version); stale {
				from, moved = old, true
			}
		}
		if !moved {
			if e.entry != h {
				changes[e.path] = e.entry
				if copyPath, lost := s.droppedEntry(e.path, h, e.version); lost && head[copyPath].oid == "" {
					changes[copyPath] = entry{mode: "100644", oid: h.oid}
					onDisk[copyPath] = changes[copyPath]
					s.needBase(copyPath, entry{})
					settled = append(settled, copyPath)
				}
			}
			continue
		}
		s.needBase(e.path, from) // valid whether or not the commit below happens
		data, err := s.blobs([]string{from.oid, h.oid})
		if err != nil {
			return err
		}
		when, _ := time.Parse(time.RFC3339, s.value("log", "-1", "--format=%cI", s.head, "--", ":(literal)"+e.path))
		res, err := s.mergeFile(e.path, version{entry: from, data: data[from.oid]}, e.version,
			version{entry: h, data: data[h.oid], when: when}, s.opts.Scan)
		if err != nil {
			return err
		}
		if res.entry != h {
			changes[e.path] = res.entry
		}
		if res.oid != e.oid {
			onDisk[e.path], before[e.path] = res.entry, e.entry
		}
		if res.kept != nil {
			copyPath := conflictPath(e.path, res.kept.oid)
			changes[copyPath] = entry{mode: "100644", oid: res.kept.oid}
			onDisk[copyPath] = changes[copyPath]
			s.needBase(copyPath, entry{})
			settled = append(settled, copyPath)
		}
		settled = append(settled, e.path)
	}
	if err := s.saveBases(); err != nil {
		return err
	}
	failed, err := s.applyAll(onDisk, func(p string) entry { return before[p] })
	if err != nil {
		return err
	}
	stuck := map[string]bool{}
	for _, p := range failed {
		stuck[p] = true
	}
	if len(changes) > 0 {
		id, err := s.commit(s.head, changes, s.message(""), s.head)
		if err != nil {
			return err
		}
		s.step("commit")
		if err := s.advance(s.branch, s.head, id, changes, "local notes"); err != nil {
			return err
		}
		s.head = id
		s.step("committed")
	}
	for _, p := range settled {
		if !stuck[p] {
			s.dropBase(p)
		}
	}
	return s.saveBases()
}

func fileMode(info os.FileInfo, h entry) string {
	if runtime.GOOS != "windows" && h.mode == "" && info.Mode()&0o111 != 0 {
		return "100755"
	}
	if h.mode != "" {
		return h.mode
	}
	return "100644"
}

func (s *session) message(note string) string {
	m := "sync: " + s.host + " " + s.now().Format("2006-01-02 15:04")
	if note != "" {
		m += " " + note
	}
	return m
}

// staleOverwrite spots a whole-file rewrite made from a copy read before the
// other computer's version arrived: none of what arrived is left in it. The
// version before the arrival is then the edit's true base.
func (s *session) staleOverwrite(p string, h entry, v version) (entry, bool) {
	if h.oid == "" || v.absent() || v.oid == h.oid || appendOnly(p) {
		return entry{}, false
	}
	for i := len(s.arrivals) - 1; i >= 0; i-- {
		a := s.arrivals[i]
		if a.Path != p {
			continue
		}
		if a.New != h.oid || s.now().Sub(a.At) > 30*time.Minute {
			return entry{}, false
		}
		data, err := s.blobs([]string{a.Old, a.New})
		if err != nil {
			return entry{}, false
		}
		old, mine := lineSet(data[a.Old]), lineSet(v.data)
		arrived := 0
		for line := range lineSet(data[a.New]) {
			if len(line) < 12 || strings.HasPrefix(line, "updated:") || old[line] {
				continue
			}
			arrived++
			if mine[line] {
				return entry{}, false
			}
		}
		if arrived == 0 {
			return entry{}, false
		}
		from := entry{mode: h.mode, oid: a.Old}
		if a.Old == "" {
			from = entry{}
		}
		return from, true
	}
	return entry{}, false
}

// droppedEntry: two sessions on this computer rewrite the same state file, and
// the second one worked from an old copy.
func (s *session) droppedEntry(p string, h entry, v version) (copyPath string, lost bool) {
	if s.opts.Overwrites == nil || h.oid == "" || v.absent() || !strings.HasSuffix("/"+p, "/sessions/CURRENT.md") {
		return "", false
	}
	before, err := s.blob(h.oid)
	if err != nil || !s.opts.Overwrites(before, v.data) {
		return "", false
	}
	return conflictPath(p, h.oid), true
}

func lineSet(data []byte) map[string]bool {
	out := map[string]bool{}
	for _, l := range strings.Split(string(data), "\n") {
		out[strings.TrimSpace(l)] = true
	}
	return out
}

func (h Held) String() string { return fmt.Sprintf("%s (%s)", h.Path, strings.Join(h.Reasons, ", ")) }
