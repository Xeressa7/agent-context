package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/Xeressa7/agent-context/go/internal/store"
)

// ScanOptions configures `ctx scan-history`.
type ScanOptions struct {
	Memory string
}

// historyFinding is one value in one file, however many revisions carry it.
// The value itself is never printed; Ref names it so a person can accept it.
type historyFinding struct {
	Ref       string `json:"ref"`
	Kind      string `json:"kind"` // rule name
	Path      string `json:"path"`
	Revisions int    `json:"revisions"`
	InHead    bool   `json:"in_head"`
}

// ScanHistory runs the sync gate's detectors over every revision of a memory
// repository, one JSON object per line. Raw session digests are skipped: they
// are never shared.
func ScanHistory(env Env, opts ScanOptions) int {
	memory, err := filepath.Abs(opts.Memory)
	if err != nil || opts.Memory == "" {
		env.printf("HATA: --memory gerekli\n")
		return 2
	}
	listing, ok := gitIn(memory, "-c", "core.quotepath=off", "log", "--format=", "--raw", "-r", "-m", "--root", "--no-abbrev", "--no-renames", "-z", "HEAD")
	if !ok {
		env.printf("HATA: gecmis okunamadi: %s\n", memory)
		return 2
	}
	// Every path a blob ever had: a value may be harmless in one place only.
	paths := map[string]map[string]bool{}
	fields := strings.Split(listing, "\x00")
	for i := 0; i+1 < len(fields); i++ {
		f := strings.Fields(fields[i])
		if len(f) != 5 || !strings.HasPrefix(f[0], ":") {
			continue
		}
		oid, path := f[3], fields[i+1]
		i++
		if strings.Trim(oid, "0") == "" || strings.HasPrefix(path, flushDir+"/") {
			continue
		}
		if paths[oid] == nil {
			paths[oid] = map[string]bool{}
		}
		paths[oid][path] = true
	}
	inHead := map[string]bool{}
	if tree, ok := gitIn(memory, "ls-tree", "-r", "-z", "HEAD"); ok {
		for _, rec := range strings.Split(tree, "\x00") {
			if meta, path, ok := strings.Cut(rec, "\t"); ok {
				inHead[strings.Fields(meta)[2]+" "+path] = true
			}
		}
	}
	oids := make([]string, 0, len(paths))
	for oid := range paths {
		oids = append(oids, oid)
	}
	sort.Strings(oids)
	// Thousands of revisions: share them between the processors.
	workers := runtime.NumCPU()
	parts := make([]map[string]*historyFinding, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var mine []string
			for i := w; i < len(oids); i += workers {
				mine = append(mine, oids[i])
			}
			parts[w] = map[string]*historyFinding{}
			rules := fileRules(memory)
			errs[w] = readObjects(memory, mine, func(oid string, data []byte) {
				for path := range paths[oid] {
					for _, h := range rules("", path, data) {
						sum := sha256.Sum256([]byte(h.value))
						ref := h.rule + "@" + path + "#" + hex.EncodeToString(sum[:4])
						f := parts[w][ref]
						if f == nil {
							f = &historyFinding{Ref: ref, Kind: h.rule, Path: path}
							parts[w][ref] = f
						}
						f.Revisions++
						f.InHead = f.InHead || inHead[oid+" "+path]
					}
				}
			})
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		env.printf("HATA: %s\n", err)
		return 2
	}
	found := map[string]*historyFinding{}
	for _, part := range parts {
		for ref, f := range part {
			if have := found[ref]; have != nil {
				have.Revisions += f.Revisions
				have.InHead = have.InHead || f.InHead
			} else {
				found[ref] = f
			}
		}
	}
	refs := make([]string, 0, len(found))
	for ref := range found {
		refs = append(refs, ref)
	}
	sort.Strings(refs)
	for _, ref := range refs {
		line, _ := json.Marshal(found[ref])
		env.printf("%s\n", line)
	}
	return 0
}

type fileHit struct {
	rule, value string
	personal    bool
}

// fileRules applies the detectors to one file of a memory; root is the
// memory's folder below dir. Personal data is searched where notes and state
// files live; the folders a memory declares as "not notes" (the user's own
// profile) are checked for secrets only.
func fileRules(dir string) func(root, rel string, data []byte) []fileHit {
	type rules struct {
		patterns []piiPattern
		skip     map[string]bool
	}
	cache := map[string]rules{}
	return func(root, rel string, data []byte) []fileHit {
		r, ok := cache[root]
		if !ok {
			config := store.MemoryConfig(filepath.Join(dir, filepath.FromSlash(root)))
			r = rules{patterns: piiPatterns(config.List("pii_profiles")), skip: map[string]bool{}}
			for _, d := range config.List("skip_dirs") {
				r.skip[strings.Trim(d, "/")] = true
			}
			cache[root] = r
		}
		text, ok := decodeText(data)
		if !ok {
			return nil // binary
		}
		var out []fileHit
		for _, h := range findSecrets(text) {
			out = append(out, fileHit{rule: h.rule, value: h.value})
		}
		top, _, nested := strings.Cut(rel, "/")
		ext := strings.ToLower(filepath.Ext(rel))
		if nested && !r.skip[top] && (ext == ".md" || ext == ".jsonl") {
			for _, p := range r.patterns {
				for _, value := range p.find(text) {
					out = append(out, fileHit{rule: p.name, value: value, personal: true})
				}
			}
		}
		return out
	}
}

// readObjects streams blobs out of a repository in one process.
func readObjects(repo string, oids []string, each func(oid string, data []byte)) error {
	raw, err := gitFeed(repo, strings.Join(oids, "\n")+"\n", "cat-file", "--batch")
	if err != nil {
		return err
	}
	for len(raw) > 0 {
		end := bytes.IndexByte(raw, '\n')
		head := strings.Fields(string(raw[:max(end, 0)]))
		if len(head) != 3 {
			raw = raw[end+1:] // a missing object, or a submodule's commit
			continue
		}
		size := 0
		for _, c := range head[2] {
			size = size*10 + int(c-'0')
		}
		if head[1] == "blob" {
			each(head[0], raw[end+1:end+1+size])
		}
		raw = raw[end+1+size+1:]
	}
	return nil
}
