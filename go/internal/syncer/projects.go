package syncer

import (
	"sort"
	"strings"

	"github.com/Xeressa7/agent-context/go/internal/brain"
)

func isProjectFile(p string) bool {
	root := MemoryRoot(p)
	return root != "" && p == root+brain.ProjectFile
}

// alignProjects makes both sides name project folders the same way before
// they are merged. Two offline computers may have created the same project
// under different names, or different projects under one name; the remotes in
// the identity file tell which is which. Folders both sides already shared are
// never touched.
func (r *repo) alignProjects(mine, other tree, bases []tree) error {
	ids := func(t tree) (map[string][]string, error) {
		var oids []string
		for p, e := range t {
			if isProjectFile(p) {
				oids = append(oids, e.oid)
			}
		}
		data, err := r.blobs(oids)
		if err != nil {
			return nil, err
		}
		out := map[string][]string{}
		for p, e := range t {
			if isProjectFile(p) {
				out[strings.Split(p, "/")[1]] = brain.FileRemotes(data[e.oid])
			}
		}
		return out, nil
	}
	shared := func(id string) bool {
		for _, b := range bases {
			if _, ok := b[brain.ProjectsDir+"/"+id+"/"+brain.ProjectFile]; ok {
				return true
			}
		}
		return false
	}
	a, err := ids(mine)
	if err != nil {
		return err
	}
	b, err := ids(other)
	if err != nil {
		return err
	}

	// One name, two projects: the later remote in sort order moves.
	for _, id := range keys(a) {
		ra, rb := a[id], b[id]
		if len(ra) == 0 || len(rb) == 0 || shared(id) || overlap(ra, rb) {
			continue
		}
		side, names, remote := other, b, rb[0]
		if ra[0] > rb[0] {
			side, names, remote = mine, a, ra[0]
		}
		to := brain.AlternativeID(remote)
		if to == id {
			continue
		}
		renameProject(side, id, to)
		names[to] = append(names[to], names[id]...)
		delete(names, id)
	}

	// One project, two names: everything goes to the shorter name.
	known := map[string][]string{}
	for _, names := range []map[string][]string{a, b} {
		for id, remotes := range names {
			known[id] = append(known[id], remotes...)
		}
	}
	order := keys(known)
	sort.SliceStable(order, func(i, j int) bool { return len(order[i]) < len(order[j]) })
	for i, keep := range order {
		for _, drop := range order[i+1:] {
			if !overlap(known[keep], known[drop]) || (shared(keep) && shared(drop)) {
				continue
			}
			renameProject(mine, drop, keep)
			renameProject(other, drop, keep)
			for _, base := range bases {
				renameProject(base, drop, keep)
			}
			known[keep] = append(known[keep], known[drop]...)
			known[drop] = nil
		}
	}
	return nil
}

func keys(m map[string][]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func overlap(a, b []string) bool {
	for _, x := range a {
		for _, y := range b {
			if x == y {
				return true
			}
		}
	}
	return false
}

func renameProject(t tree, from, to string) {
	prefix := brain.ProjectsDir + "/" + from + "/"
	for _, p := range sortedPaths(t) {
		rest, ok := strings.CutPrefix(p, prefix)
		if !ok {
			continue
		}
		e := t[p]
		delete(t, p)
		target := brain.ProjectsDir + "/" + to + "/" + rest
		if have, taken := t[target]; taken && have != e && rest != brain.ProjectFile {
			target = conflictPath(target, e.oid)
		} else if taken {
			continue
		}
		t[target] = e
	}
}
