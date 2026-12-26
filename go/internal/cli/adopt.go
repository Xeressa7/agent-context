package cli

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Xeressa7/agent-context/go/internal/brain"
	"github.com/Xeressa7/agent-context/go/internal/store"
)

// AdoptOptions configures `ctx project adopt`.
type AdoptOptions struct {
	Project string
	Backup  string // directory that receives the old folder
	Apply   bool
	Undo    bool
}

// ProjectAdopt replaces a project's old memory folder by the link to its
// imported copy. The old folder is moved, never changed, and only when the
// shared memory holds everything that is in it.
func ProjectAdopt(env Env, opts AdoptOptions) int {
	fail := func(text string) int {
		env.printf("HATA: %s\n", text)
		return 1
	}
	project, err := filepath.Abs(opts.Project)
	memory := store.GlobalMemory()
	if err != nil || memory == "" {
		return fail("ortak hafiza ya da proje dizini bulunamadi")
	}
	if opts.Backup == "" {
		return fail("--backup gerekli")
	}
	p, ok := brain.Lookup(memory, project)
	if !ok {
		return fail("bu projenin origin adresi ortak hafizada kayitli degil")
	}
	old := filepath.Join(project, defaultMemoryDir)
	backup := filepath.Join(opts.Backup, p.ID+defaultMemoryDir)
	state := brain.LinkState(p, old)
	if opts.Undo {
		if _, err := os.Stat(backup); err != nil || (state != "link" && state != "missing") {
			return fail("geri alinacak bir sey yok: " + backup)
		}
		if state == "link" && os.Remove(old) != nil {
			return fail("bag kaldirilamadi")
		}
		if err := os.Rename(backup, old); err != nil {
			return fail(err.Error())
		}
		env.printf("✓ eski klasor geri kondu: %s\n", old)
		return 0
	}
	if state != "directory" {
		return fail("`" + old + "` ayri bir klasor degil (durum: " + state + ")")
	}
	if _, err := os.Lstat(backup); err == nil {
		return fail("yedek zaten var: " + backup)
	}
	missing, err := notInShared(old, p.Dir)
	if err != nil {
		return fail(err.Error())
	}
	if len(missing) > 0 {
		env.printf("HATA: ortak hafizada olmayan %d icerik var; once bunlari tasiyin:\n", len(missing))
		for _, m := range missing {
			env.printf("  - %s\n", m)
		}
		return 1
	}
	env.printf("✓ eski klasordeki her surum ortak hafizada var\n")
	if !opts.Apply {
		env.printf("tasinacak: %s -> %s, yerine bag: %s\n(uygulamak icin --apply)\n", old, backup, store.TildePath(p.Dir))
		return 0
	}
	if err := os.MkdirAll(opts.Backup, 0o700); err != nil {
		return fail(err.Error())
	}
	if err := os.Rename(old, backup); err != nil {
		return fail("tasinamadi (acik dosya olabilir): " + err.Error())
	}
	if err := brain.Link(p, old); err != nil {
		if back := os.Rename(backup, old); back != nil {
			return fail("bag kurulamadi; eski klasor burada: " + backup)
		}
		return fail("bag kurulamadi, eski klasor yerinde: " + err.Error())
	}
	brain.Record(project, p.ID)
	env.printf("✓ baglandi; eski klasor: %s (geri almak icin ayni komut --undo ile)\n", backup)
	return 0
}

// notInShared lists content of an old memory repository that the project's
// shared folder never held: files on disk (ignored ones too), and versions on
// any branch or stash. Raw session digests stay on their machine and are
// covered by the backup.
func notInShared(old, shared string) ([]string, error) {
	have := map[string]bool{}
	known, ok := gitIn(brain.Physical(shared), "rev-list", "--objects", "HEAD", "--", ".")
	if !ok {
		return nil, errors.New("git gecmisi okunamadi")
	}
	for _, line := range strings.Split(known, "\n") {
		oid, _, _ := strings.Cut(line, " ")
		have[oid] = true
	}
	missing := map[string]bool{}
	commits := []string{"--all", "HEAD"}
	if stashes, ok := gitIn(old, "stash", "list", "--format=%H"); ok {
		commits = append(commits, strings.Fields(stashes)...)
	}
	listing, ok := gitIn(old, append([]string{"-c", "core.quotepath=off", "rev-list", "--objects",
		"--filter=object:type=blob", "--filter-provided-objects"}, commits...)...)
	if !ok {
		return nil, errors.New("git gecmisi okunamadi")
	}
	for _, line := range strings.Split(listing, "\n") {
		if oid, path, ok := strings.Cut(line, " "); ok && !have[oid] && !strings.HasPrefix(path, flushDir+"/") {
			missing[path+" (git gecmisinde bir surum: "+oid[:10]+")"] = true
		}
	}
	err := filepath.WalkDir(old, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(old, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if d.Name() == ".git" || rel == flushDir {
				return filepath.SkipDir
			}
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			missing[rel+" (okunamadi)"] = true
		} else if !have[blobID(data)] && !have[blobID([]byte(normalizeNewlines(string(data))))] {
			missing[rel+" (diskte)"] = true
		}
		return nil
	})
	out := make([]string, 0, len(missing))
	for m := range missing {
		out = append(out, m)
	}
	sort.Strings(out)
	return out, err
}

// blobID is the id git gives these bytes.
func blobID(data []byte) string {
	sum := sha1.Sum(append([]byte("blob "+itoa(len(data))+"\x00"), data...))
	return hex.EncodeToString(sum[:])
}
