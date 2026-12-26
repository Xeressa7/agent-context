package syncer

import (
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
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
// disk could not be replaced, which version that copy was made from and which
// one it still has to meet. Until both are merged, a commit by anybody would
// silently revert the other computer's change; the record outlives it.
type base struct{ Mode, Oid, New string }

func (b base) entry() entry { return entry{mode: b.Mode, oid: b.Oid} }

func (s *session) basesFile() string { return filepath.Join(s.work, "bases.json") }

func (s *session) loadBases() {
	s.bases = map[string]base{}
	readJSON(s.basesFile(), &s.bases)
}

// needBase keeps the oldest origin and the newest arrival.
func (s *session) needBase(p string, from entry, arrived string) {
	b, have := s.bases[p]
	if !have {
		b = base{Mode: from.mode, Oid: from.oid}
	}
	if b.New = arrived; !have || b != s.bases[p] {
		s.bases[p] = b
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

// status lists the paths that differ from HEAD; the value is true when git
// does not know the file yet.
func (s *session) status() (map[string]bool, error) {
	raw, err := s.git("status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all")
	out := map[string]bool{}
	for _, rec := range strings.Split(raw, "\x00") {
		if len(rec) > 3 {
			out[rec[3:]] = strings.HasPrefix(rec, "??")
		}
	}
	return out, err
}

// commitLocal records what agents wrote. The exact bytes that were scanned are
// committed. A file with a finding stays where it is, uncommitted.
func (s *session) commitLocal() error {
	candidates, err := s.status()
	if err != nil {
		return err
	}
	if restored, err := s.restoreWiped(candidates); err != nil {
		return err
	} else if restored {
		if candidates, err = s.status(); err != nil {
			return err
		}
	}
	for p := range s.bases {
		candidates[p] = candidates[p] // also when git sees no difference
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

	var edits []edit
	var contents [][]byte
	hold := func(p string, reasons ...Reason) { s.held = append(s.held, Held{Path: p, Reasons: reasons}) }
	technical := func(text string) Reason { return Reason{Kind: KindTechnical, Text: text} }
	names := make([]string, 0, len(candidates))
	for p := range candidates {
		names = append(names, p)
	}
	sort.Strings(names)
	for _, p := range names {
		h := head[p]
		if strings.HasSuffix(p, "/") {
			hold(strings.TrimSuffix(p, "/"), technical("ic ice git deposu"))
			continue
		}
		if unmanaged(h) {
			continue
		}
		if candidates[p] && neverSync(p) {
			continue
		}
		if !portable(p) {
			hold(p, technical("dosya adi her isletim sisteminde gecerli degil"))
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
		if actual := s.actualName(p); actual != p {
			// The name on disk differs in case: p itself is gone, and what
			// opens under it is another file, or p renamed on this computer.
			edits = append(edits, edit{path: p})
			if _, tracked := head[actual]; tracked {
				continue
			}
			p, h = actual, entry{mode: h.mode}
		}
		if info.Size() > maxFile {
			hold(p, technical("dosya cok buyuk"))
			continue
		}
		data, readErr := os.ReadFile(s.abs(p))
		if readErr != nil {
			hold(p, technical("dosya okunamiyor (izin yok ya da baska bir program kilitlemis)"))
			continue
		}
		if len(data) == 0 && h.oid != "" && s.now().Sub(info.ModTime()) < emptyGrace && !s.matches(data, h) {
			continue
		}
		data = toLF(data)
		v := version{entry: entry{mode: fileMode(info, h)}, data: data, when: info.ModTime()}
		if s.matches(data, h) {
			v.entry = h
		} else if !known[oidOf(data, s.head)] {
			before, err := s.blobs([]string{h.oid, s.bases[p].Oid})
			if err != nil {
				return err
			}
			if hasMarkers(data) && !hasMarkers(before[h.oid]) {
				hold(p, technical("icinde cozulmemis birlestirme isaretleri var"))
				continue
			}
			if reasons := newFindings(s.opts.Scan, p, data, before[h.oid], before[s.bases[p].Oid]); len(reasons) > 0 {
				hold(p, reasons...)
				s.keepHeld(p, data)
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
				hold(e.path, technical("ayni ad baska harf buyuklugunde var: "+other))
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
			if e.entry != h {
				// What an agent saved stays as saved. If it seems to have
				// worked from an old copy, the version it missed is kept too.
				changes[e.path] = e.entry
				if s.missedArrival(e.path, h, e.version) || s.droppedEntry(e.path, h, e.version) {
					copyPath := conflictPath(e.path, h.oid)
					changes[copyPath] = entry{mode: "100644", oid: h.oid}
					onDisk[copyPath] = changes[copyPath]
					s.needBase(copyPath, entry{}, h.oid)
					settled = append(settled, copyPath)
				}
			}
			continue
		}
		// What arrived counts, not what HEAD holds now: somebody may have
		// committed the outdated copy by hand in the meantime.
		theirs := entry{mode: h.mode, oid: base.New}
		if theirs.oid == "" {
			theirs = entry{}
		}
		data, err := s.blobs([]string{from.oid, theirs.oid})
		if err != nil {
			return err
		}
		when, _ := time.Parse(time.RFC3339, s.value("log", "-1", "--format=%cI", s.head, "--", ":(literal)"+e.path))
		res, err := s.mergeFile(e.path, version{entry: from, data: data[from.oid]}, e.version,
			version{entry: theirs, data: data[theirs.oid], when: when}, s.opts.Scan)
		if err != nil {
			return err
		}
		if res.oid != "" && res.mode == "" {
			res.mode = "100644"
		}
		if res.entry != h {
			changes[e.path] = res.entry
		}
		s.needBase(e.path, from, res.oid) // valid whether or not the commit below happens
		if res.oid != e.oid {
			onDisk[e.path], before[e.path] = res.entry, e.entry
		}
		if res.kept != nil {
			copyPath := conflictPath(e.path, res.kept.oid)
			changes[copyPath] = entry{mode: "100644", oid: res.kept.oid}
			onDisk[copyPath] = changes[copyPath]
			s.needBase(copyPath, entry{}, res.kept.oid)
			settled = append(settled, copyPath)
		}
		settled = append(settled, e.path)
	}
	if err := s.saveBases(); err != nil {
		return err
	}
	stuck, err := s.applyAll(onDisk, func(p string) entry { return before[p] })
	if err != nil {
		return err
	}
	if err := s.nothingOpen(); err != nil {
		return err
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
		if _, failed := stuck[p]; !failed {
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

// edit is one file as an agent left it; a zero mode means it is gone.
type edit struct {
	path string
	version
}

// unmanaged entries are links and submodules: they are neither written nor
// taken for deleted notes.
func unmanaged(e entry) bool { return e.mode == "120000" || e.mode == "160000" }

// foldsCase: file names differing only in case open the same file here.
var foldsCase = runtime.GOOS == "windows" || runtime.GOOS == "darwin"

// actualName is p with its last component spelled as the folder lists it.
func (s *session) actualName(p string) string {
	if !foldsCase {
		return p
	}
	dir, base := path.Split(p)
	entries, err := os.ReadDir(s.abs(dir))
	if err != nil {
		return p
	}
	other := p
	for _, e := range entries {
		if e.Name() == base {
			return p
		}
		if strings.EqualFold(e.Name(), base) {
			other = dir + e.Name()
		}
	}
	return other
}

// lineage counts how an edit relates to a change from old to new: how many of
// the lines the change removed it still has, and how many added ones.
func lineage(old, now, edited []byte) (removed, keepsRemoved, added, hasAdded int) {
	a, b, mine := lineSet(old), lineSet(now), lineSet(edited)
	counts := func(line string) bool { return line != "" && !strings.HasPrefix(line, "updated:") }
	for line := range a {
		if counts(line) && !b[line] {
			removed++
			if mine[line] {
				keepsRemoved++
			}
		}
	}
	for line := range b {
		if counts(line) && !a[line] {
			added++
			if mine[line] {
				hasAdded++
			}
		}
	}
	return
}

// missedArrival: the edit still has lines the arrived version removed and
// lacks those it added, so its author most likely never saw that version.
// Lines that are merely missing prove little (they may be deleted on purpose),
// unless exactly the arrived block is missing from the old text.
func (s *session) missedArrival(p string, h entry, v version) bool {
	if h.oid == "" || v.absent() || appendOnly(p) || isProjectFile(p) {
		return false
	}
	for i := len(s.arrivals) - 1; i >= 0; i-- {
		a := s.arrivals[i]
		if a.Path != p {
			continue
		}
		if a.New != h.oid || a.Old == "" {
			return false
		}
		data, err := s.blobs([]string{a.Old, a.New})
		if err != nil {
			return false
		}
		removed, keeps, added, has := lineage(data[a.Old], data[a.New], v.data)
		if removed > 0 {
			return keeps > has && keeps*2 >= removed
		}
		// Only lines were added: the edit is the old text without them.
		mine := lineSet(v.data)
		for line := range lineSet(data[a.Old]) {
			if !mine[line] {
				return false
			}
		}
		return added > 0 && has == 0
	}
	return false
}

// droppedEntry: two sessions on this computer rewrite the same state file, and
// the second one worked from an old copy.
func (s *session) droppedEntry(p string, h entry, v version) bool {
	if s.opts.Overwrites == nil || h.oid == "" || v.absent() || !strings.HasSuffix("/"+p, "/sessions/CURRENT.md") {
		return false
	}
	before, err := s.blob(h.oid)
	return err == nil && s.opts.Overwrites(before, v.data)
}

func lineSet(data []byte) map[string]bool {
	out := map[string]bool{}
	for _, l := range strings.Split(string(data), "\n") {
		out[strings.TrimSpace(l)] = true
	}
	return out
}

func hasMarkers(data []byte) bool {
	open, closed := false, false
	for _, l := range strings.Split(string(data), "\n") {
		open = open || strings.HasPrefix(l, "<<<<<<< ")
		closed = closed || (open && strings.HasPrefix(l, ">>>>>>> "))
	}
	return closed
}

// newFindings are those a file's earlier versions did not have: what is
// already shared, or was accepted at import, is no reason to stop an edit.
func newFindings(scan ScanFunc, p string, data []byte, earlier ...[]byte) []Reason {
	if scan == nil {
		return nil
	}
	found := scan(p, data)
	if len(found) == 0 {
		return nil
	}
	old := map[string]bool{}
	for _, e := range earlier {
		for _, r := range scan(p, e) {
			old[r.Value] = true
		}
	}
	return slices.DeleteFunc(found, func(r Reason) bool { return old[r.Value] })
}

// keptFor is how long a held version outlives its last appearance.
const keptFor = 30 * 24 * time.Hour

// keepHeld stores the exact version that is held back outside the repository:
// it exists on no other computer and in no commit.
func (s *session) keepHeld(p string, data []byte) {
	if s.opts.KeepDir == "" {
		return
	}
	file := filepath.Join(s.opts.KeepDir, oidOf(data, "")[:12]+"-"+strings.ReplaceAll(p, "/", "_"))
	now := s.now()
	if os.Chtimes(file, now, now) == nil {
		return // already there: only refresh its age
	}
	if os.MkdirAll(s.opts.KeepDir, 0o700) == nil {
		_ = writeSynced(file, data, 0o600)
	}
}

func (s *session) pruneKept() {
	entries, _ := os.ReadDir(s.opts.KeepDir)
	for _, e := range entries {
		if info, err := e.Info(); err == nil && s.now().Sub(info.ModTime()) > keptFor {
			os.Remove(filepath.Join(s.opts.KeepDir, e.Name()))
		}
	}
}
