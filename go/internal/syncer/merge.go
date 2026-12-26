package syncer

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Xeressa7/agent-context/go/internal/brain"
)

// version is one side of a file in a merge.
type version struct {
	entry
	data []byte
	when time.Time // last change on that side; the newer one stays in place
}

func (v version) absent() bool { return v.oid == "" }

// mergeResult is what a file becomes; kept is the losing side when the two
// could not be combined.
type mergeResult struct {
	entry
	data []byte
	kept *version
}

// mergeFile combines two versions of one file. It never drops content: a
// deletion loses to a modification, append-only files take both sides, and
// when lines collide the losing version is returned whole.
func (r *repo) mergeFile(path string, base, ours, theirs version, scan ScanFunc) (mergeResult, error) {
	take := func(v version) mergeResult { return mergeResult{entry: v.entry, data: v.data} }
	same := func(a, b version) bool {
		return a.absent() == b.absent() && (a.oid == b.oid || sameText(a.data, b.data))
	}
	switch {
	case same(ours, theirs):
		return take(ours), nil
	case same(base, ours):
		return take(theirs), nil
	case same(base, theirs):
		return take(ours), nil
	case ours.absent():
		return take(theirs), nil
	case theirs.absent():
		return take(ours), nil
	}
	if isProjectFile(path) {
		keep, other := ours, theirs
		if theirs.oid > ours.oid {
			keep, other = theirs, ours
		}
		merged := brain.MergeProjectFiles(keep.data, other.data)
		oids, err := r.writeBlobs([][]byte{merged})
		if err != nil {
			return mergeResult{}, err
		}
		return mergeResult{entry: entry{mode: ours.mode, oid: oids[0]}, data: merged}, nil
	}
	if isText(ours.data) && isText(theirs.data) && isText(base.data) {
		union := appendOnly(path)
		merged, clean, err := r.mergeText(base.data, ours.data, theirs.data, union)
		if err != nil {
			return mergeResult{}, err
		}
		// Two clean halves can still join into something the gate refuses.
		if (clean || union) && len(newFindings(scan, path, merged, ours.data, theirs.data)) == 0 {
			oids, err := r.writeBlobs([][]byte{merged})
			if err != nil {
				return mergeResult{}, err
			}
			return mergeResult{entry: entry{mode: ours.mode, oid: oids[0]}, data: merged}, nil
		}
	}
	win, lose := ours, theirs
	if theirs.when.After(ours.when) || (theirs.when.Equal(ours.when) && theirs.oid > ours.oid) {
		win, lose = theirs, ours
	}
	out := take(win)
	out.kept = &lose
	return out, nil
}

func (r *repo) mergeText(base, ours, theirs []byte, union bool) (merged []byte, clean bool, err error) {
	dir, err := os.MkdirTemp(r.work, "merge-")
	if err != nil {
		return nil, false, err
	}
	defer os.RemoveAll(dir)
	args := []string{"merge-file", "-p", "-q"}
	if union {
		args = append(args, "--union")
	}
	for i, data := range [][]byte{ours, base, theirs} {
		data = toLF(data)
		if n := len(data); n > 0 && data[n-1] != '\n' {
			data = append(append([]byte{}, data...), '\n')
		}
		p := filepath.Join(dir, []string{"ours", "base", "theirs"}[i])
		if err := os.WriteFile(p, data, 0o600); err != nil {
			return nil, false, err
		}
		args = append(args, p)
	}
	out, err := r.git(args...)
	if err == nil {
		return []byte(out), true, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() > 0 && exit.ExitCode() < 128 {
		return []byte(out), false, nil
	}
	return nil, false, err
}

// mergeTrees computes ours + theirs. The result maps only paths that differ
// from ours; conflict copies are among them. lost names the files where our
// version was set aside as such a copy: what is in place no longer descends
// from it.
func (r *repo) mergeTrees(ours, theirs string, common []string, scan ScanFunc) (changes tree, lost map[string]bool, err error) {
	disk, err := r.tree(ours)
	if err != nil {
		return nil, nil, err
	}
	other, err := r.tree(theirs)
	if err != nil {
		return nil, nil, err
	}
	var bases []tree
	for _, b := range common {
		t, err := r.tree(b)
		if err != nil {
			return nil, nil, err
		}
		bases = append(bases, t)
	}
	if len(bases) == 0 {
		bases = []tree{{}} // unrelated histories: every path counts as added
	}
	mine := tree{}
	for p, e := range disk {
		mine[p] = e
	}
	if err := r.alignProjects(mine, other, bases); err != nil {
		return nil, nil, err
	}

	lost = map[string]bool{}
	merged := tree{}
	var contested []string
	paths := map[string]bool{}
	for p := range mine {
		paths[p] = true
	}
	for p := range other {
		paths[p] = true
	}
	for p := range paths {
		if mine[p] == other[p] {
			merged[p] = mine[p]
			continue
		}
		oursOld, theirsOld := false, false
		for _, b := range bases {
			oursOld = oursOld || b[p] == mine[p]
			theirsOld = theirsOld || b[p] == other[p]
		}
		switch {
		case oursOld && !theirsOld:
			merged[p] = other[p]
		case theirsOld && !oursOld:
			merged[p] = mine[p]
		default:
			contested = append(contested, p)
		}
	}
	sort.Strings(contested)
	var oids []string
	for _, p := range contested {
		oids = append(oids, mine[p].oid, other[p].oid, bases[0][p].oid)
	}
	data, err := r.blobs(oids)
	if err != nil {
		return nil, nil, err
	}
	for _, p := range contested {
		side := func(commit string, e entry) version {
			v := version{entry: e, data: data[e.oid]}
			if e.oid != "" {
				if t, err := time.Parse(time.RFC3339, r.value("log", "-1", "--format=%cI", commit, "--", ":(literal)"+p)); err == nil {
					v.when = t
				}
			}
			return v
		}
		base := version{entry: bases[0][p], data: data[bases[0][p].oid]}
		if len(bases) > 1 {
			base = version{} // ambiguous history: assume nothing is common
		}
		res, err := r.mergeFile(p, base, side(ours, mine[p]), side(theirs, other[p]), scan)
		if err != nil {
			return nil, nil, err
		}
		merged[p] = res.entry
		if res.kept != nil {
			merged[conflictPath(p, res.kept.oid)] = entry{mode: "100644", oid: res.kept.oid}
			lost[p] = res.kept.oid == mine[p].oid
		}
	}
	separateClashes(merged)
	changes = tree{}
	for p, e := range merged {
		if disk[p] != e {
			changes[p] = e
		}
	}
	for p := range disk {
		if _, still := merged[p]; !still {
			changes[p] = entry{}
		}
	}
	return changes, lost, nil
}

// separateClashes moves a file aside when the merged tree would hold two paths
// one filesystem cannot: names differing only in case, or a file where the
// other side has a folder.
func separateClashes(merged tree) {
	paths := make([]string, 0, len(merged))
	for p, e := range merged {
		if e.oid != "" {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	folders := map[string]bool{}
	for _, p := range paths {
		for i, c := range p {
			if c == '/' {
				folders[strings.ToLower(p[:i])] = true
			}
		}
	}
	seen := map[string]bool{}
	for _, p := range paths {
		key := strings.ToLower(p)
		if seen[key] || folders[key] {
			e := merged[p]
			merged[p] = entry{}
			merged[conflictPath(p, e.oid)] = entry{mode: "100644", oid: e.oid}
			continue
		}
		seen[key] = true
	}
}
