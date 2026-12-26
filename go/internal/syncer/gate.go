package syncer

import (
	"errors"
	"sort"
	"strings"
)

// approvedRefs mark histories the import tool brought in. It scans every
// revision and wants each finding accepted, so they are not judged again here.
const approvedRefs = "refs/ctx/approved"

var errFirstPush = &problem{KindFirstPush, "ilk gonderimin gecmisinde gizli bilgi gorunumlu icerik var"}

// gate checks everything a push would publish, however it got into the
// history: a manual commit, a merge or a rename. When something is found, the
// unpublished commits are replaced by one commit without it; the originals
// stay under refs/ctx/withheld and the files stay on disk.
func (s *session) gate(remote string) error {
	if remote != "" {
		if err := s.undoManualWipe(remote); err != nil {
			return err
		}
	}
	if s.opts.Scan == nil {
		return nil
	}
	args := []string{"rev-list", "--objects", "--filter=object:type=blob", "--filter-provided-objects", s.head, "--not", "--glob=" + approvedRefs}
	if remote != "" {
		args = append(args, remote)
	}
	raw, err := s.git(args...)
	if err != nil {
		return err
	}
	paths := map[string]string{}
	var blobs []string
	for _, line := range strings.Split(raw, "\n") {
		if oid, path, ok := strings.Cut(strings.TrimRight(line, "\r"), " "); ok && path != "" {
			paths[oid] = path
			blobs = append(blobs, oid)
		}
	}
	data, err := s.blobs(blobs)
	if err != nil {
		return err
	}
	shared := strings.Fields(s.value("for-each-ref", "--format=%(objectname)", approvedRefs))
	if remote != "" {
		shared = append(shared, remote)
	}
	bad := map[string]bool{}
	for oid, content := range data {
		if len(content) <= maxFile && len(s.opts.Scan(paths[oid], content)) == 0 {
			continue
		}
		var earlier [][]byte
		for _, commit := range shared {
			t, err := s.tree(commit)
			if err != nil {
				return err
			}
			old, err := s.blob(t[paths[oid]].oid)
			if err != nil {
				return err
			}
			earlier = append(earlier, old)
		}
		if len(content) > maxFile || len(newFindings(s.opts.Scan, paths[oid], content, earlier...)) > 0 {
			bad[oid] = true
		}
	}
	if len(bad) == 0 {
		return nil
	}
	if remote == "" {
		return errFirstPush
	}
	return s.withhold(remote, bad)
}

func (s *session) withhold(remote string, bad map[string]bool) error {
	head, err := s.tree(s.head)
	if err != nil {
		return err
	}
	published, err := s.tree(remote)
	if err != nil {
		return err
	}
	changes := tree{}
	for p, e := range head {
		if bad[e.oid] {
			changes[p] = published[p]
		}
	}
	parents := []string{remote}
	tips := strings.Fields(s.value("for-each-ref", "--format=%(objectname)", approvedRefs))
	sort.Strings(tips)
	for _, tip := range tips {
		_, inHead := s.git("merge-base", "--is-ancestor", tip, s.head)
		_, inRemote := s.git("merge-base", "--is-ancestor", tip, remote)
		if inHead == nil && inRemote != nil {
			parents = append(parents, tip)
		}
	}
	id, err := s.commit(s.head, changes, s.message(""), parents...)
	if err != nil {
		return err
	}
	if _, err := s.git("update-ref", "refs/ctx/withheld/"+s.head, s.head); err != nil {
		return err
	}
	if err := s.advance(s.branch, s.head, id, changes, "withheld content"); err != nil {
		return err
	}
	s.head = id
	return errWithheld
}

// errWithheld: history changed; the files with findings are local edits again.
var errWithheld = errors.New("content withheld")
