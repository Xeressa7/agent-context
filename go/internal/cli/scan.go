package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/Xeressa7/agent-context/go/internal/core"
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
	// Thousands of revisions: share the work.
	workers := runtime.GOMAXPROCS(0)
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
			errs[w] = readObjects(memory, mine, func(oid string, data []byte) {
				hits := gateFindings(data)
				for path := range paths[oid] {
					for _, h := range hits {
						ref := h.rule + "@" + path + "#" + digest(h.value)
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

var nationalID = regexp.MustCompile(`[1-9][0-9]{10}`)

// gateFindings is what keeps a file, or a history, out of the shared memory:
// credentials and valid national ID numbers. The repository is one person's
// own and private; e-mail addresses, phone and account numbers in it are only
// mentioned by validation.
func gateFindings(data []byte) []secretHit {
	text := decodeText(data)
	out := findSecrets(text)
	ids := piiPattern{re: nationalID, digitEdges: true, verify: core.TCKNValid}
	for _, id := range ids.find(text) {
		out = append(out, secretHit{nationalIDRule, id})
	}
	return out
}

const nationalIDRule = "kimlik numarasi"

func digest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:4])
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
