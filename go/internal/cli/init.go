package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	root "github.com/Xeressa7/agent-context"
	"github.com/Xeressa7/agent-context/go/internal/store"
)

// InitOptions mirrors the Python `ctx init` arguments.
type InitOptions struct {
	Project    string
	MemoryPath string
	Role       string
	Components string

	// UpdateSkills overwrites installed SKILL.md files that differ from the
	// template. Off by default: a differing file may be the user's edit.
	UpdateSkills bool // --update-skills (bootstrap)
}

// Init scaffolds a memory and the adapter files next to it.
//
// The promise is NON-DESTRUCTIVE: nothing that already exists is overwritten,
// and the summary says explicitly what was created and what was left alone. A
// setup command that silently clobbers an AGENTS.md is a command nobody dares
// run twice.
func Init(env Env, opts InitOptions) int {
	cwd, err := os.Getwd()
	if err != nil {
		env.errorf("HATA: calisma dizini okunamadi: %s\n", err)
		return 2
	}
	memoryRel := memoryRelPath(cwd, opts)
	memory := memoryRel
	if !filepath.IsAbs(memory) {
		memory = filepath.Join(cwd, filepath.FromSlash(memoryRel))
	}
	if abs, err := filepath.Abs(memory); err == nil {
		memory = abs
	}

	var created, skipped []string

	if opts.MemoryPath == "" {
		// With a shared memory the project gets a folder there and a link here.
		if line := linkSharedProject(cwd, opts.Project, memory); line != "" {
			created = append(created, line)
		}
	}
	if _, err := os.Stat(memory); err == nil {
		skipped = append(skipped, memory+" (mevcut — dokunulmadi)")
		// A half-made memory (interrupted install, hand-created folder) gets
		// its missing skeleton; existing notes are never touched.
		lines, err := completeMemory(memory, opts.Project)
		if err != nil {
			env.errorf("HATA: hafiza iskeleti tamamlanamadi: %s\n", err)
			return 2
		}
		created = append(created, lines...)
		if _, err := os.Stat(filepath.Join(memory, ".git")); err != nil && !store.InShared(memory) {
			if err := exec.Command("git", "init", "--quiet", memory).Run(); err != nil {
				env.errorf("! git init basarisiz: %s — hafiza reposu elle kurulmali\n", err)
			} else {
				created = append(created, "git init (COMMIT YOK)")
			}
		}
	} else {
		warnings, err := scaffoldMemory(memory, opts.Project, false)
		if err != nil {
			env.errorf("HATA: hafiza iskeleti kurulamadi: %s\n", err)
			return 2
		}
		skipped = append(skipped, warnings...)
		// git init but NO commit: the first commit is the user's call, after
		// they have looked at what is about to be tracked (PII lives here).
		if err := exec.Command("git", "init", "--quiet", memory).Run(); err != nil {
			env.errorf("! git init basarisiz: %s — hafiza reposu elle kurulmali\n", err)
			created = append(created, memory+" (iskelet)")
		} else {
			created = append(created, memory+" (iskelet + git init, COMMIT YOK)")
		}
	}

	switch entry, status, err := ensureGitignored(cwd, memoryRel, true); {
	case err != nil:
		env.errorf("HATA: .gitignore yazilamadi: %s\n", err)
		return 2
	case status == "olusturuldu":
		created = append(created, ".gitignore ("+entry+")")
	case status == "eklendi":
		created = append(created, ".gitignore'a "+entry+" eklendi")
	case status == "mevcut":
		skipped = append(skipped, ".gitignore ("+entry+" zaten var)")
	case status == "symlink":
		skipped = append(skipped, "! .gitignore symlink — DOKUNULMADI")
	}

	manifest := filepath.Join(cwd, "context.yaml")
	if _, err := os.Stat(manifest); err == nil {
		skipped = append(skipped, "context.yaml (mevcut)")
	} else {
		text, err := template("context.yaml")
		if err != nil {
			env.errorf("HATA: %s\n", err)
			return 2
		}
		text = strings.NewReplacer(
			"{project}", opts.Project,
			"{memory_path}", memoryRel,
			"{role}", opts.Role,
			"{components}", opts.Components,
		).Replace(text)
		if err := writeText(manifest, text); err != nil {
			env.errorf("HATA: context.yaml yazilamadi: %s\n", err)
			return 2
		}
		created = append(created, "context.yaml")
	}

	router, err := template("AGENTS-router.md")
	if err != nil {
		env.errorf("HATA: %s\n", err)
		return 2
	}
	router = strings.NewReplacer(
		"{memory_path}", memoryRel,
		"{filter}", "product + "+opts.Role,
	).Replace(router)

	agents := filepath.Join(cwd, "AGENTS.md")
	if _, err := os.Stat(agents); err == nil {
		skipped = append(skipped, "AGENTS.md (MEVCUT — DOKUNULMADI)")
		env.printf("AGENTS.md mevcut; router blogunu elle ekleyin:\n\n")
		env.printf("%s\n", router)
	} else {
		if err := writeText(agents, router); err != nil {
			env.errorf("HATA: AGENTS.md yazilamadi: %s\n", err)
			return 2
		}
		created = append(created, "AGENTS.md (router)")
	}

	claude := filepath.Join(cwd, "CLAUDE.md")
	if _, err := os.Stat(claude); err == nil {
		skipped = append(skipped, "CLAUDE.md (mevcut)")
	} else {
		text, err := template("CLAUDE.md")
		if err != nil {
			env.errorf("HATA: %s\n", err)
			return 2
		}
		if err := writeText(claude, text); err != nil {
			env.errorf("HATA: CLAUDE.md yazilamadi: %s\n", err)
			return 2
		}
		created = append(created, "CLAUDE.md")
	}

	// Modelin cagirdigi fiiller: arama, yazma, kapatma (bkz. skills.go).
	skCreated, skSkipped, err := syncSkills(cwd, true, opts.UpdateSkills)
	if err != nil {
		env.errorf("HATA: skill yazilamadi: %s\n", err)
		return 2
	}
	created = append(created, skCreated...)
	skipped = append(skipped, skSkipped...)

	env.printf("\n--- ozet ---\n")
	for _, c := range created {
		env.printf("  olusturuldu: %s\n", c)
	}
	for _, s := range skipped {
		env.printf("  atlandi    : %s\n", s)
	}
	return 0
}

// defaultMemoryDir is where the memory lives when --memory-path is not given:
// INSIDE the project, as a gitignored folder — the layout people expect from
// tools like this. A memory shared by several repos of one product still goes
// next to them, explicitly: `--memory-path ../<product>-memory`.
const defaultMemoryDir = ".memory"

// memoryRelPath is the memory_path written to context.yaml. ONE place, so init
// and bootstrap can never disagree about the default.
// memoryRelPath picks the memory location: the flag, else the memory_path of a
// context.yaml already in the project, else the default. Without the middle
// step a re-run in a consumer repo (memory_path: ../.memory) planned a second,
// empty memory inside that repo plus a .gitignore line for it.
func memoryRelPath(cwd string, opts InitOptions) string {
	if opts.MemoryPath != "" {
		return opts.MemoryPath
	}
	if m, err := store.ReadManifest(filepath.Join(cwd, "context.yaml")); err == nil {
		if p := m.Str("memory_path"); p != "" {
			return p
		}
	}
	return defaultMemoryDir
}

// ensureGitignored keeps a memory that lives INSIDE the project out of the
// project's own repo: the memory is a separate Git repo and may carry PII.
//
// Same promise as the rest of init: the user's .gitignore is never rewritten,
// only the missing line is appended (in the file's own line endings), and a
// second run reports "mevcut". A memory outside the project (../x-memory, an
// absolute path) is none of this repo's business — status "". With write=false
// (bootstrap --dry-run) the status is computed and nothing is written.
func ensureGitignored(cwd, memoryRel string, write bool) (entry, status string, err error) {
	if filepath.IsAbs(memoryRel) {
		return "", "", nil
	}
	rel := filepath.ToSlash(filepath.Clean(filepath.FromSlash(memoryRel)))
	if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", "", nil
	}
	entry = "/" + rel + "/"

	path := filepath.Join(cwd, ".gitignore")
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		// Following a symlink here would append to (or create) its target.
		return entry, "symlink", nil
	}
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		if !write {
			return entry, "olusturuldu", nil
		}
		text := "# ctx hafizasi — ayri bir Git reposu, bu repoya girmez\n" + entry + "\n"
		if err := writeText(path, text); err != nil {
			return entry, "", err
		}
		return entry, "olusturuldu", nil
	}
	if err != nil {
		return entry, "", err
	}

	text := string(raw)
	for _, line := range strings.Split(normalizeNewlines(text), "\n") {
		if strings.Trim(strings.TrimSpace(line), "/") == rel {
			return entry, "mevcut", nil
		}
	}
	if !write {
		return entry, "eklendi", nil
	}
	nl := "\n"
	if strings.Contains(text, "\r\n") {
		nl = "\r\n"
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += nl
	}
	text += entry + nl
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		return entry, "", err
	}
	return entry, "eklendi", nil
}

// memoryFolders is the note taxonomy as folders. They are created empty (with
// .gitkeep) so the shape of the memory is visible before the first note exists.
var memoryFolders = []string{"facts", "decisions", "pitfalls"}

// scaffoldMemory creates the memory skeleton. private selects the personal
// layer's permissions: root and directories 0700, files 0600 (they carry the
// user's own notes); project memory keeps 0755/0644.
func scaffoldMemory(memory, project string, private bool) ([]string, error) {
	dirPerm, filePerm := os.FileMode(0o755), os.FileMode(0o644)
	if private {
		dirPerm, filePerm = 0o700, 0o600
	}
	if err := os.MkdirAll(memory, dirPerm); err != nil {
		return nil, err
	}
	if private {
		if err := os.Chmod(memory, dirPerm); err != nil {
			return nil, err
		}
	}
	for _, d := range []string{"tasks", "sessions"} {
		if err := os.MkdirAll(filepath.Join(memory, d), dirPerm); err != nil {
			return nil, err
		}
	}
	for _, d := range memoryFolders {
		if err := os.MkdirAll(filepath.Join(memory, d), dirPerm); err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(memory, d, ".gitkeep"), nil, filePerm); err != nil {
			return nil, err
		}
	}
	for _, pair := range [][2]string{
		{"memory/README.md", "README.md"},
		{"memory/tasks/OPEN.md", filepath.Join("tasks", "OPEN.md")},
		{"memory/sessions/CURRENT.md", filepath.Join("sessions", "CURRENT.md")},
	} {
		text, err := template(pair[0])
		if err != nil {
			return nil, err
		}
		if err := writeTextMode(filepath.Join(memory, pair[1]),
			strings.ReplaceAll(text, "{project}", project), filePerm); err != nil {
			return nil, err
		}
	}
	// Raw session digests (`ctx hook flush`) are transcripts: they must never
	// reach the memory's history. SPEC said they were ignored, but nothing
	// wrote the rule — only yapit's hand-made .gitignore covered it, and one
	// `git add -A` elsewhere would have committed them (found 2026-11-25).
	gitignore := filepath.Join(memory, ".gitignore")
	if info, err := os.Lstat(gitignore); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return []string{"! .gitignore symlink — DOKUNULMADI"}, nil
	} else if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if err := writeTextMode(gitignore, flushDir+"/\n", filePerm); err != nil {
		return nil, err
	}
	return nil, nil
}

// completeMemory fills in the missing skeleton of an existing memory directory
// without touching anything that is already there. Used by Init when the
// memory folder exists but the install was interrupted or hand-made.
func completeMemory(memory, project string) ([]string, error) {
	var created []string
	symlinkDirs := map[string]bool{}
	for _, d := range []string{"tasks", "sessions"} {
		path := filepath.Join(memory, d)
		info, err := os.Lstat(path)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				symlinkDirs[d] = true
				created = append(created, "! "+d+"/ symlink — DOKUNULMADI")
			}
			continue
		} else if !os.IsNotExist(err) {
			return nil, err
		}
		if err := os.MkdirAll(path, 0o755); err != nil {
			return nil, err
		}
		created = append(created, d+"/")
	}
	for _, d := range memoryFolders {
		path := filepath.Join(memory, d)
		info, err := os.Lstat(path)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				symlinkDirs[d] = true
				created = append(created, "! "+d+"/ symlink — DOKUNULMADI")
				continue
			}
		} else if os.IsNotExist(err) {
			if err := os.MkdirAll(path, 0o755); err != nil {
				return nil, err
			}
			created = append(created, d+"/")
		} else {
			return nil, err
		}
		keep := filepath.Join(path, ".gitkeep")
		keepInfo, keepErr := os.Lstat(keep)
		if keepErr == nil {
			if keepInfo.Mode()&os.ModeSymlink != 0 {
				created = append(created, "! "+filepath.ToSlash(filepath.Join(d, ".gitkeep"))+" symlink — DOKUNULMADI")
			}
		} else if os.IsNotExist(keepErr) {
			if err := os.WriteFile(keep, nil, 0o644); err != nil {
				return nil, err
			}
			created = append(created, filepath.ToSlash(filepath.Join(d, ".gitkeep")))
		} else {
			return nil, keepErr
		}
	}
	for _, pair := range [][2]string{
		{"memory/README.md", "README.md"},
		{"memory/tasks/OPEN.md", filepath.Join("tasks", "OPEN.md")},
		{"memory/sessions/CURRENT.md", filepath.Join("sessions", "CURRENT.md")},
	} {
		if symlinkDirs[filepath.Dir(pair[1])] {
			continue
		}
		target := filepath.Join(memory, pair[1])
		info, err := os.Lstat(target)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				created = append(created, "! "+filepath.ToSlash(pair[1])+" symlink — DOKUNULMADI")
			}
			continue
		} else if !os.IsNotExist(err) {
			return nil, err
		}
		text, err := template(pair[0])
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return nil, err
		}
		if err := writeText(target, strings.ReplaceAll(text, "{project}", project)); err != nil {
			return nil, err
		}
		created = append(created, filepath.ToSlash(pair[1]))
	}
	gitignore := filepath.Join(memory, ".gitignore")
	info, err := os.Lstat(gitignore)
	switch {
	case err == nil:
		if info.Mode()&os.ModeSymlink != 0 {
			created = append(created, "! .gitignore symlink — DOKUNULMADI")
		} else if !pendingIgnored(memory) {
			if err := appendLine(gitignore, flushDir+"/"); err != nil {
				return nil, err
			}
			created = append(created, ".gitignore'a "+flushDir+"/ eklendi")
		}
	case os.IsNotExist(err):
		if err := writeText(gitignore, flushDir+"/\n"); err != nil {
			return nil, err
		}
		created = append(created, ".gitignore")
	default:
		return nil, err
	}
	return created, nil
}

// template reads one embedded scaffolding file.
func template(name string) (string, error) {
	raw, err := root.Templates.ReadFile("templates/" + name)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// writeText writes a generated file the way Python's Path.write_text does —
// which on Windows means TEXT MODE, translating "\n" to "\r\n".
//
// This is not a preference, it is parity: the Python implementation has always
// written scaffolding with platform line endings, and a Go binary that wrote LF
// instead would make every generated file differ between the two. (Note the
// contrast with `ctx index --write`, which deliberately PRESERVES whatever the
// target file already uses — there the file belongs to someone else.)
func writeText(path, text string) error {
	return writeTextMode(path, text, 0o644)
}

// writeTextMode is writeText with an explicit permission mode (personal layer
// files are 0600).
func writeTextMode(path, text string, perm os.FileMode) error {
	if runtime.GOOS == "windows" {
		text = strings.ReplaceAll(text, "\n", "\r\n")
	}
	return os.WriteFile(path, []byte(text), perm)
}
