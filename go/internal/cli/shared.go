package cli

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Xeressa7/agent-context/go/internal/brain"
	"github.com/Xeressa7/agent-context/go/internal/store"
	"github.com/Xeressa7/agent-context/go/internal/syncer"
)

// What a session sees of the shared memory beyond the notes themselves. These
// texts end up in the agent's context: they name no tool, and they ask for
// work to be done without announcing it.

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

// memoryAttention is at most one line about copies to reconcile and one about
// files that stay on this computer.
func memoryAttention(ctx store.Context) string {
	var out []string
	if copies := syncer.Conflicts(ctx.MemoryPath); len(copies) > 0 {
		more := ""
		if len(copies) > 1 {
			more = " (+" + itoa(len(copies)-1) + " kopya daha, ayni klasorde)"
		}
		out = append(out, "`"+recallShownPath(ctx, copies[0].Original)+"` iki yerde farkli degismis; diger surum `"+
			recallShownPath(ctx, copies[0].Copy)+"`"+more+". Eksik kalan bilgiyi asil dosyaya tasi, kopyayi sil; ayrica bildirme.")
	}
	if held := heldIn(ctx); len(held) > 0 {
		more := ""
		if len(held) > 1 {
			more = " (+" + itoa(len(held)-1) + ")"
		}
		out = append(out, "`"+recallShownPath(ctx, held[0].Path)+"`"+more+" yalniz bu bilgisayarda duruyor: "+
			strings.Join(held[0].Reasons, ", ")+". Bu icerigi dosyadan cikar; ayrica bildirme.")
	}
	return strings.Join(out, "\n")
}

// heldIn lists held-back files of one memory, relative to it.
func heldIn(ctx store.Context) []syncer.Held {
	memory := store.GlobalMemory()
	if memory == "" {
		return nil
	}
	status, _ := syncer.ReadStatus(brain.Physical(memory))
	root := ""
	if id := ctx.ProjectID(); id != "" {
		root = brain.ProjectsDir + "/" + id + "/"
	} else if ctx.Layer != store.LayerGlobal {
		return nil
	}
	var out []syncer.Held
	for _, h := range status.Held {
		if syncer.MemoryRoot(h.Path) == root {
			out = append(out, syncer.Held{Path: strings.TrimPrefix(h.Path, root), Reasons: h.Reasons})
		}
	}
	return out
}

// ---------------------------------------------------------------- arrivals

func arrivalMarker(session string) string {
	return filepath.Join(os.TempDir(), "ctx-arrivals-"+sessionKey(session)+".txt")
}

// markArrivalsSeen: the map just printed already contains everything so far.
func markArrivalsSeen(session string, keep bool) {
	memory := store.GlobalMemory()
	if session == "" || memory == "" {
		return
	}
	marker := arrivalMarker(session)
	if _, err := os.Stat(marker); keep && err == nil {
		return
	}
	_, last := syncer.Arrivals(brain.Physical(memory), 1<<62)
	_ = os.WriteFile(marker, []byte(strconv.FormatInt(last, 10)), 0o600)
}

const arrivalsShown = 5

// arrivalLines lists, once, what other computers changed during this session
// in the project or the personal layer.
func arrivalLines(repo, session string) string {
	memory := store.GlobalMemory()
	if session == "" || memory == "" {
		return ""
	}
	raw, err := os.ReadFile(arrivalMarker(session))
	if err != nil {
		markArrivalsSeen(session, false)
		return ""
	}
	after, _ := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	arrivals, last := syncer.Arrivals(brain.Physical(memory), after)
	if len(arrivals) == 0 {
		return ""
	}
	_ = os.WriteFile(arrivalMarker(session), []byte(strconv.FormatInt(last, 10)), 0o600)

	visible := map[string]store.Context{}
	for _, l := range store.Layers(repo) {
		if l.Layer == store.LayerGlobal {
			visible[""] = l
		} else if id := l.ProjectID(); id != "" {
			visible[brain.ProjectsDir+"/"+id+"/"] = l
		}
	}
	newest := map[string]int{}
	for i, a := range arrivals {
		newest[a.Path] = i
	}
	var lines []string
	for i, a := range arrivals {
		root := syncer.MemoryRoot(a.Path)
		ctx, relevant := visible[root]
		rel := strings.TrimPrefix(a.Path, root)
		if !relevant || newest[a.Path] != i || a.Private || !strings.HasSuffix(rel, ".md") ||
			!strings.Contains(rel, "/") || rel == profileDir+"/Son-Oturum.md" {
			continue
		}
		title := a.Title
		if title == "" {
			title = rel
		}
		verb := "guncelledi"
		if a.New == "" {
			verb = "sildi"
		}
		lines = append(lines, a.Host+" "+verb+": "+shorten(title, 90)+" (`"+recallShownPath(ctx, rel)+"`)")
	}
	if n := len(lines); n > arrivalsShown {
		lines = append(lines[:arrivalsShown], "+"+itoa(n-arrivalsShown)+" degisiklik daha")
	}
	return strings.Join(lines, "\n")
}

// ---------------------------------------------------------------- projects

// ProjectOptions configures `ctx project`.
type ProjectOptions struct {
	Repo string
	Name string
}

// ProjectCreate gives the current git project its folder in the shared memory.
func ProjectCreate(env Env, opts ProjectOptions) int {
	memory := store.GlobalMemory()
	if memory == "" {
		env.printf("HATA: %s.\n", store.ErrNoGlobal)
		return 2
	}
	roots := brain.GitRoots(memory, startDir(opts.Repo))
	if len(roots) == 0 {
		env.printf("HATA: burada bir git projesi yok.\n")
		return 2
	}
	p, created, err := ensureProject(memory, roots[0], opts.Name)
	if err != nil {
		env.printf("HATA: proje klasoru olusturulamadi: %s\n", err)
		return 2
	}
	mark := "="
	if created {
		mark = "+"
		defer requestSync(0)
	}
	env.printf("%s %s\n", mark, store.TildePath(p.Dir))
	return 0
}

func ensureProject(memory, root, name string) (brain.Project, bool, error) {
	p, created, err := brain.Ensure(memory, root, name)
	if err == nil && created {
		_, err = completeMemory(p.Dir, p.Name)
	}
	return p, created, err
}

// adoptFirstNote completes a project folder an agent just wrote into. The
// folder must be the one this checkout was offered.
func adoptFirstNote(memory, cwd, rel string) {
	parts := strings.Split(rel, "/")
	if len(parts) < 3 || parts[0] != brain.ProjectsDir {
		return
	}
	if _, err := os.Stat(filepath.Join(memory, brain.ProjectsDir, parts[1], brain.ProjectFile)); err == nil {
		return
	}
	if p, ok := brain.Candidate(memory, startDir(cwd)); ok && p.ID == parts[1] {
		_, _, _ = ensureProject(memory, p.Root, "")
	}
}

// linkSharedProject prepares the folder and the link for a project set up from
// scratch while a synced shared memory exists.
func linkSharedProject(cwd, name, memoryPath string) string {
	shared := store.GlobalMemory()
	if shared == "" || !syncer.Configured(brain.Physical(shared)) {
		return ""
	}
	if _, err := os.Lstat(memoryPath); err == nil || filepath.Dir(memoryPath) != filepath.Clean(cwd) {
		return ""
	}
	p, _, err := ensureProject(shared, cwd, name)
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
			if !filepath.IsAbs(note) {
				continue
			}
			rel, inside := brain.Within(memory, note)
			if !inside {
				continue
			}
			root := syncer.MemoryRoot(rel)
			if root == "" {
				opts.Layer = store.LayerGlobal
				break
			}
			adoptFirstNote(memory, startDir(opts.Repo), rel)
			id := strings.Split(root, "/")[1]
			if primary, err := store.LoadContext(opts.Repo); err == nil && primary.ProjectID() == id {
				return primary, nil
			}
			if ctx, ok := store.ProjectByID(id); ok {
				return ctx, nil
			}
		}
	}
	return store.LoadLayer(opts.Repo, opts.Layer)
}

// ---------------------------------------------------------------- health

// doctorShared reports on the shared memory: sync, held files, conflicts and
// each project's link.
func doctorShared(env Env) {
	memory := store.GlobalMemory()
	if memory == "" {
		return
	}
	dir := brain.Physical(memory)
	if !syncer.Configured(dir) {
		return
	}
	env.printf("\nortak hafiza (%s):\n", store.TildePath(memory))
	status, ran := syncer.ReadStatus(dir)
	switch {
	case !ran:
		env.printf("  ⚠ henuz esitleme kosmadi\n")
	case status.LastOK.IsZero():
		env.printf("  ⚠ hic basarili esitleme yok · bekleyen commit: %d\n", status.Unpushed)
	default:
		mark := "✓"
		if time.Since(status.LastOK) > 24*time.Hour || status.Problem != "" {
			mark = "⚠"
		}
		env.printf("  %s son basarili esitleme: %s · bekleyen commit: %d\n", mark,
			status.LastOK.Local().Format("2006-01-02 15:04"), status.Unpushed)
	}
	if status.Problem != "" {
		env.printf("  ⚠ %s\n", status.Problem)
	}
	for _, h := range status.Held {
		env.printf("  ⚠ gonderilmedi: %s\n", h)
	}
	if _, err := os.Stat(filepath.Join(dir, ".sync", "sync.sh")); err == nil {
		env.printf("  ⚠ eski .sync/sync.sh duruyor — kancalardan kaldirilmali, denetimi atlar\n")
	}
	report := func(folder, shown string) {
		for _, c := range syncer.Conflicts(folder) {
			env.printf("  ⚠ uzlastirilmamis kopya: %s%s\n", shown, c.Copy)
		}
	}
	report(dir, "")
	checkouts := brain.Checkouts()
	for _, p := range brain.Projects(dir) {
		report(p.Dir, brain.ProjectsDir+"/"+p.ID+"/")
		found := false
		for path, id := range checkouts {
			if id != p.ID {
				continue
			}
			found = true
			state := "dogrudan"
			if _, err := os.Stat(filepath.Join(path, store.ManifestName)); err == nil {
				state = map[string]string{"link": "bagli", "missing": "bag yok (ilk kullanimda kurulur)",
					"directory": "ayri bir klasor duruyor", "other": "baska bir yeri gosteriyor"}[brain.LinkState(p, filepath.Join(path, defaultMemoryDir))]
			}
			env.printf("  · %s: %s (%s)\n", p.ID, state, store.TildePath(path))
		}
		if !found {
			env.printf("  · %s: bu bilgisayarda kullanilmadi\n", p.ID)
		}
	}
}

// doctorProject audits a project that has no manifest.
func doctorProject(env Env, ctx store.Context) int {
	env.printf("✓ proje: %s → %s\n", ctx.Data.Str("project"), store.TildePath(ctx.MemoryPath))
	count, errs, _, err := noteFindings(ctx.MemoryPath)
	failed := 0
	if err != nil {
		env.printf("✗ notlar dogrulanamadi: %s\n", err)
		failed = 1
	} else if len(errs) > 0 {
		env.printf("✗ %d not yapisal dogrulamadan gecti — %d HATA\n", count, len(errs))
		for i, f := range errs {
			if i == 5 {
				break
			}
			env.printf("    ✗ %s · %s\n", f.Path, f.Msg)
		}
		failed = 1
	} else {
		env.printf("✓ %d not yapisal dogrulamadan gecti\n", count)
	}
	doctorShared(env)
	return failed
}
