package syncer

import (
	"strings"

	"github.com/Xeressa7/agent-context/go/internal/brain"
)

func isProjectFile(p string) bool {
	root := MemoryRoot(p)
	return root != "" && p == root+brain.ProjectFile
}

// alignProjects separates different projects that two offline computers put
// into a folder of the same name; the remotes in the identity file tell.
// Folders both sides already shared are never touched.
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

	// Neither side knew the other's: both take their longer name, which only
	// depends on the remote, so every computer arrives at the same folders.
	for id, ra := range a {
		rb := b[id]
		if len(ra) == 0 || len(rb) == 0 || shared(id) || overlap(ra, rb) {
			continue
		}
		renameProject(mine, id, brain.AlternativeID(brain.MainRemote(id, ra)))
		renameProject(other, id, brain.AlternativeID(brain.MainRemote(id, rb)))
	}
	return nil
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
	if from == to {
		return
	}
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
