package cli

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Xeressa7/agent-context/go/internal/brain"
	"github.com/Xeressa7/agent-context/go/internal/memsync"
	"github.com/Xeressa7/agent-context/go/internal/store"
)

// What a session is told about the shared memory beyond the notes themselves.
// These lines are background knowledge for the agent: they name no tool.

// firstNoteHint tells an agent in a project without notes where the first one
// goes. Nothing is created until it is written.
func firstNoteHint(repo string, primary store.Context) string {
	if primary.Layer != store.LayerGlobal {
		return ""
	}
	p, ok := brain.Candidate(primary.MemoryPath, startDir(repo))
	if !ok {
		return ""
	}
	return "Bu projenin henuz kendi notu yok. Projeye ait ilk kalici bilgiyi `" +
		store.TildePath(p.Dir) + "/facts/<konu>.md` dosyasina yaz (frontmatter: title, description, updated)."
}

func startDir(repo string) string {
	if repo != "" {
		return repo
	}
	wd, _ := os.Getwd()
	return wd
}

// problemLine says that notes have stopped travelling. Waiting alone is no
// problem: sends must have kept failing for a day.
func problemLine(state memsync.State) string {
	why := state.Problem
	if why == "" && !state.Waiting.IsZero() && state.Tried.Sub(state.Waiting) > 24*time.Hour {
		why = "bir gunden uzun suredir bekleyen degisiklikler var"
	}
	if why == "" {
		return ""
	}
	return "Notlar su an diger bilgisayarlara gitmiyor: " + why + ". Notlar burada guvende; kullanicinin bilmesi gerekir."
}

// syncLines is at most one line per subject for the memory in use, and one for
// the personal notes beside a project.
func syncLines(r *memsync.Repo, state memsync.State, ctx store.Context) string {
	var out []string
	if line := problemLine(state); line != "" {
		out = append(out, line)
	}
	if p, ok := oldFolder(ctx); ok {
		out = append(out, "Bu projenin notlari iki yerde: burada kullanilan `"+filepath.Base(ctx.MemoryPath)+"` eski klasor ve diger bilgisayarlara gitmiyor, "+
			"ortak notlar `"+store.TildePath(p.Dir)+"` altinda. Kullanicinin bilmesi gerekir.")
	}
	if root, shared := sharedRoot(ctx); shared {
		if n := r.TakeRestored(root); n > 0 {
			out = append(out, "Bu hafizadan topluca silinen "+itoa(n)+" dosya geri yuklendi (`"+defaultMemoryDir+"` bir bagdir; icini silmek asil notlari siler).")
		}
		out = append(out, openLines(state, ctx, root)...)
	}
	if personal, ok := store.GlobalContext(); ok && ctx.Layer != store.LayerGlobal {
		if lines := openLines(state, personal, ""); len(lines) > 0 {
			out = append(out, strings.Join(lines, " "))
		}
	}
	if line := peersLine(r.Peers(), state.Offline); line != "" {
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// openLines names the copies to merge and the files that stay here in one memory.
func openLines(state memsync.State, ctx store.Context, root string) (out []string) {
	if copies := keptCopies(ctx.MemoryPath); len(copies) > 0 {
		out = append(out, "`"+recallShownPath(ctx, memsync.CopyOf(copies[0]))+"` iki bilgisayarda farkli degismis; diger surum yaninda: `"+
			recallShownPath(ctx, copies[0])+"`"+more(len(copies))+". Yalniz onda olan bilgi asil dosyaya tasininca kopya kaldirilir.")
	}
	var held []memsync.Held
	for _, h := range state.Held {
		if brain.MemoryRoot(h.Path) == root {
			held = append(held, h)
		}
	}
	if len(held) > 0 {
		out = append(out, "`"+recallShownPath(ctx, strings.TrimPrefix(held[0].Path, root))+"`"+more(len(held))+
			" yalniz bu bilgisayarda duruyor: "+held[0].Why+".")
	}
	return out
}

func more(n int) string {
	if n < 2 {
		return ""
	}
	return " (+" + itoa(n-1) + " dosya daha)"
}

// peersLine says how fresh the notes from each other computer are.
func peersLine(peers []memsync.Peer, offline bool) string {
	var hosts []string
	for _, p := range peers {
		var where []string
		for _, root := range p.Roots {
			name := "kisisel"
			if root != "" {
				name = filepath.Base(root)
			}
			where = append(where, name)
		}
		hosts = append(hosts, p.Host+" "+p.Last.Format("2006-01-02 15:04")+" ("+strings.Join(where, ", ")+")")
	}
	if len(hosts) == 0 {
		return ""
	}
	line := "Diger bilgisayarlarin buraya ulasan son kayitlari: " + strings.Join(hosts, " · ") + "."
	if offline {
		line += " Uzak depoya su an ulasilamadi; daha yenisi olabilir."
	}
	return line
}

// keptCopies lists the other versions waiting to be merged into their note.
func keptCopies(memory string) (copies []string) {
	root := brain.Physical(memory)
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		rel, _ := filepath.Rel(root, path)
		switch rel = filepath.ToSlash(rel); {
		case err != nil:
		case d.IsDir() && (rel == ".git" || rel == brain.ProjectsDir):
			return fs.SkipDir
		case memsync.CopyOf(rel) != "":
			copies = append(copies, rel)
		}
		return nil
	})
	return copies
}

// sharedRoot is a memory's folder in the shared repository.
func sharedRoot(ctx store.Context) (root string, ok bool) {
	if id := ctx.ProjectID(); id != "" {
		return brain.ProjectsDir + "/" + id + "/", true
	}
	return "", ctx.Layer == store.LayerGlobal
}

// oldFolder is a project that still writes into its own memory folder although
// the shared memory has the project.
func oldFolder(ctx store.Context) (brain.Project, bool) {
	memory := store.GlobalMemory()
	if memory == "" || ctx.Layer != store.LayerProject || ctx.ManifestPath == "" || ctx.ProjectID() != "" {
		return brain.Project{}, false
	}
	return brain.Lookup(memory, ctx.ProjectDir())
}

// ---------------------------------------------------------------- projects

// ProjectAddRemote makes other repositories (the parts of an umbrella project,
// cloned anywhere) share the current project's memory.
func ProjectAddRemote(env Env, repo string, remotes []string) int {
	ctx, err := store.LoadContext(repo)
	if err != nil || ctx.ProjectID() == "" {
		env.printf("HATA: bu dizinin ortak hafizada projesi yok.\n")
		return 2
	}
	for _, raw := range remotes {
		remote, err := brain.AddRemote(store.GlobalMemory(), ctx.ProjectID(), raw)
		if err != nil {
			env.printf("HATA: %s\n", err)
			return 1
		}
		env.printf("+ %s: %s\n", ctx.ProjectID(), remote)
	}
	return 0
}

// ProjectRemove deletes a project's notes on every computer. Its history stays
// in the repository.
func ProjectRemove(env Env, id string) int {
	r := syncedMemory()
	if _, ok := store.ProjectByID(id); !ok || r == nil {
		env.printf("HATA: ortak hafizada boyle bir proje yok: %s\n", id)
		return 2
	}
	if err := r.Remove(id); err != nil {
		env.printf("HATA: %s\n", err)
		return 1
	}
	env.printf("- %s/%s kaldirildi (gecmisi depoda duruyor)\n", brain.ProjectsDir, id)
	return Sync(env, false)
}

func ensureProject(memory, root, name string) (brain.Project, error) {
	if r := hookMemory(); r != nil {
		_ = r.Commit() // puts a wiped folder back, so it is not taken for a new one
	}
	p, created, err := brain.Ensure(memory, root, name)
	if err == nil && created {
		_, err = completeMemory(p.Dir, p.Name)
	}
	return p, err
}

// adoptFirstNote completes a project folder an agent just wrote into. The
// folder must be the one this checkout was offered.
func adoptFirstNote(cwd, file string) {
	memory := store.GlobalMemory()
	if memory == "" {
		return
	}
	rel, _ := brain.Within(memory, file)
	root := brain.MemoryRoot(rel)
	if root == "" {
		return
	}
	if _, err := os.Stat(filepath.Join(memory, root, brain.ProjectFile)); err == nil {
		return
	}
	if p, ok := brain.Candidate(memory, startDir(cwd)); ok && p.ID == filepath.Base(root) {
		_, _ = ensureProject(memory, p.Root, "")
	}
}

// linkSharedProject prepares the folder and the link for a project set up from
// scratch while a synced shared memory exists.
func linkSharedProject(cwd, name, memoryPath string) string {
	if _, err := os.Lstat(memoryPath); err == nil || filepath.Dir(memoryPath) != filepath.Clean(cwd) || syncedMemory() == nil {
		return ""
	}
	p, err := ensureProject(store.GlobalMemory(), cwd, name)
	if err != nil || brain.Link(p, memoryPath) != nil {
		return ""
	}
	return filepath.Base(memoryPath) + " -> " + store.TildePath(p.Dir)
}

// closeContext picks the memory a capture decision belongs to. The layer
// follows the note: a path inside the shared memory closes where it lies,
// wherever the session runs.
func closeContext(opts CloseOptions) (store.Context, error) {
	if memory := store.GlobalMemory(); opts.Layer == "" && memory != "" {
		for _, n := range opts.Notes {
			note := store.ExpandHome(filepath.FromSlash(n))
			rel, inside := brain.Within(memory, note)
			if !filepath.IsAbs(note) || !inside {
				continue
			}
			root := brain.MemoryRoot(rel)
			if root == "" {
				opts.Layer = store.LayerGlobal
				break
			}
			adoptFirstNote(opts.Repo, note)
			if primary, err := store.LoadContext(opts.Repo); err == nil && primary.ProjectID() == filepath.Base(root) {
				return primary, nil
			}
			if ctx, ok := store.ProjectByID(filepath.Base(root)); ok {
				return ctx, nil
			}
		}
	}
	return store.LoadLayer(opts.Repo, opts.Layer)
}

// ---------------------------------------------------------------- health

var linkStates = map[string]string{"link": "bagli", "missing": "bag yok", "other": "bag baska bir yeri gosteriyor",
	"directory": "eski ayri klasor, esitlenmiyor — `ctx project adopt`"}

// doctorShared reports on the shared memory: sync, files that stay here,
// copies to merge and each project's link.
func doctorShared(env Env) {
	r := syncedMemory()
	if r == nil {
		return
	}
	env.printf("\nortak hafiza (%s):\n", store.TildePath(r.Dir))
	state := r.State()
	switch {
	case state.Problem != "":
		env.printf("  ⚠ %s\n", state.Problem)
	case !state.Waiting.IsZero():
		env.printf("  ⚠ %s tarihinden beri bekleyen degisiklik var\n", state.Waiting.Format("2006-01-02 15:04"))
	default:
		env.printf("  ✓ bekleyen degisiklik yok\n")
	}
	for _, h := range state.Held {
		env.printf("  ⚠ gonderilmedi: %s (%s)\n", h.Path, h.Why)
	}
	for _, c := range keptCopies(r.Dir) {
		env.printf("  ⚠ birlestirilmemis kopya: %s\n", c)
	}
	checkouts := brain.Checkouts()
	folders, _ := os.ReadDir(filepath.Join(r.Dir, brain.ProjectsDir))
	for _, f := range folders {
		ctx, ok := store.ProjectByID(f.Name())
		if !ok {
			env.printf("  ⚠ %s/%s: %s yok, hicbir proje bu klasoru gormuyor\n", brain.ProjectsDir, f.Name(), brain.ProjectFile)
			continue
		}
		for _, c := range keptCopies(ctx.MemoryPath) {
			env.printf("  ⚠ birlestirilmemis kopya: %s/%s/%s\n", brain.ProjectsDir, f.Name(), c)
		}
		for path, id := range checkouts {
			if id == f.Name() {
				env.printf("  · %s: %s (%s)\n", id, store.TildePath(path), linkStates[brain.LinkState(ctx.MemoryPath, filepath.Join(path, defaultMemoryDir))])
			}
		}
	}
}

// doctorProject audits a project that has no manifest.
func doctorProject(env Env, ctx store.Context) int {
	env.printf("✓ proje: %s → %s\n", ctx.Data.Str("project"), store.TildePath(ctx.MemoryPath))
	count, errs, _, err := noteFindings(ctx.MemoryPath)
	for _, f := range errs {
		env.printf("    ✗ %s · %s\n", f.Path, f.Msg)
	}
	doctorShared(env)
	if err != nil || len(errs) > 0 {
		env.printf("✗ %d not yapisal dogrulamadan gecti — %d HATA\n", count, len(errs))
		return 1
	}
	env.printf("✓ %d not yapisal dogrulamadan gecti\n", count)
	return 0
}
