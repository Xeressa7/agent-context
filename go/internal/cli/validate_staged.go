package cli

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Xeressa7/agent-context/go/internal/brain"
	"github.com/Xeressa7/agent-context/go/internal/syncer"
)

// isStagedCheck: git runs its pre-commit hook with GIT_INDEX_FILE set. In the
// shared memory such a run judges only what is being committed; otherwise one
// unfinished note would block every project.
func isStagedCheck(memory string) bool {
	if os.Getenv("GIT_INDEX_FILE") == "" {
		return false
	}
	info, err := os.Stat(filepath.Join(memory, brain.ProjectsDir))
	return err == nil && info.IsDir()
}

func validateStaged(env Env, memory string) int {
	// Git passes paths relative to the repository root; the checks below run
	// git inside project folders.
	for _, name := range []string{"GIT_INDEX_FILE", "GIT_DIR"} {
		if v := os.Getenv(name); v != "" && !filepath.IsAbs(v) {
			os.Setenv(name, filepath.Join(memory, v))
		}
	}
	raw, ok := gitIn(memory, "diff", "--cached", "--name-only", "--diff-filter=d", "-z")
	if !ok {
		env.printf("HATA: hazirlanan dosyalar okunamadi\n")
		return 2
	}
	staged := map[string]bool{}
	roots := map[string]bool{}
	for _, p := range strings.Split(raw, "\x00") {
		if p != "" {
			staged[p] = true
			roots[syncer.MemoryRoot(p)] = true
		}
	}
	order := make([]string, 0, len(roots))
	for r := range roots {
		order = append(order, r)
	}
	sort.Strings(order)
	errs := 0
	for _, root := range order {
		findings, err := Check(filepath.Join(memory, filepath.FromSlash(root)), true)
		if err != nil {
			env.errorf("HATA: hafiza okunamadi: %s\n", err)
			return 2
		}
		for _, f := range findings {
			file, _, _ := strings.Cut(f.Path, ":")
			if !staged[root+file] {
				continue
			}
			mark := "⚠"
			if f.Level == "hata" {
				mark = "✗"
				errs++
			}
			env.printf("%s %s%s · %s\n", mark, root, f.Path, f.Msg)
		}
	}
	if errs > 0 {
		return 1
	}
	env.printf("✓ hazirlanan %d dosyada hata yok\n", len(staged))
	return 0
}
