package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Xeressa7/agent-context/go/internal/brain"
	"github.com/Xeressa7/agent-context/go/internal/store"
	"github.com/Xeressa7/agent-context/go/internal/syncer"
)

// sharedArea: a home with the shared memory as a git repository that has a
// (local, bare) remote, and one known project `app` with a note about its code.
// Temp is moved below the home: projects inside temp are ignored on purpose.
func sharedArea(t *testing.T) (home, mem, proj string) {
	t.Helper()
	home, mem = globalHome(t)
	home, mem = brain.Physical(home), brain.Physical(mem)
	tmp := filepath.Join(home, "tmp")
	os.MkdirAll(tmp, 0o755)
	for _, k := range []string{"TMP", "TEMP", "TMPDIR"} {
		t.Setenv(k, tmp)
	}
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, "gitconfig"))
	writeFile(t, filepath.Join(home, "gitconfig"), "[user]\n\tname = T\n\temail = t@example.invalid\n[init]\n\tdefaultBranch = master\n")

	app := filepath.Join(mem, "projects", "app")
	writeFile(t, filepath.Join(app, "project.yaml"), "name: app\nremotes: [github.com/me/app]\n")
	writeFile(t, filepath.Join(app, "ctx.yaml"), "consumers: [..]\npii_profiles: [tr]\n")
	writeFile(t, filepath.Join(app, "README.md"), "# app\n")
	writeFile(t, filepath.Join(app, "tasks", "OPEN.md"), "# acik\n")
	writeFile(t, filepath.Join(app, "sessions", "CURRENT.md"), "## Tur 2\n\nikinci turun govdesi\n\n## Tur 1\n\nilk turun govdesi\n")
	writeFile(t, filepath.Join(app, "facts", "rapor.md"),
		"---\ntitle: Rapor motoru\ndescription: rapor ureten kod\nupdated: 2026-08-13\n---\n\n`src/rapor.py` icinde `rapor_uret` calisir.\n")
	gitOK(t, mem, "init", "-q")
	gitOK(t, home, "init", "-q", "--bare", filepath.Join(home, "remote.git"))
	gitOK(t, mem, "remote", "add", "origin", filepath.Join(home, "remote.git"))
	gitOK(t, mem, "add", "-A")
	gitOK(t, mem, "commit", "-q", "-m", "seed")
	gitOK(t, mem, "push", "-q", "-u", "origin", "master")

	proj = filepath.Join(home, "Dev", "app-folder")
	writeFile(t, filepath.Join(proj, "src", "rapor.py"), "def rapor_uret():\n    pass\n")
	gitOK(t, proj, "init", "-q")
	gitOK(t, proj, "remote", "add", "origin", "git@github.com:Me/App.git")
	gitOK(t, proj, "add", "-A")
	gitOK(t, proj, "commit", "-q", "-m", "code")
	return home, mem, proj
}

func addManifest(t *testing.T, proj string) {
	t.Helper()
	writeFile(t, filepath.Join(proj, "context.yaml"), "version: 1\nproject: app\nmemory_path: .memory\nscope: [current]\n")
}

func TestProjectWithoutManifestUsesSharedFolder(t *testing.T) {
	_, mem, proj := sharedArea(t)
	before, _ := os.ReadDir(proj)
	ctx, err := store.LoadContext(filepath.Join(proj, "src"))
	if err != nil || ctx.Layer != store.LayerProject || ctx.ProjectID() != "app" || !brain.SameDir(ctx.MemoryPath, filepath.Join(mem, "projects", "app")) {
		t.Fatalf("%+v %v", ctx, err)
	}
	env, out, _ := testEnv()
	HookIndex(env, proj)
	if got := hookContext(t, out.String()); !strings.Contains(got, "rapor.md") || !strings.Contains(got, "~/.memory/projects/app/tasks/OPEN.md") {
		t.Errorf("map:\n%s", got)
	}
	if after, _ := os.ReadDir(proj); len(after) != len(before) {
		t.Error("something was written into the project")
	}
	env, out, _ = testEnv()
	if code := Doctor(env, proj); code != 0 || !strings.Contains(out.String(), "ortak hafiza") {
		t.Errorf("doctor %d:\n%s", code, out.String())
	}
}

func TestMissingMemoryIsLinked(t *testing.T) {
	_, mem, proj := sharedArea(t)
	addManifest(t, proj)
	ctx, err := store.LoadContext(proj)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(proj, ".memory")
	if ctx.MemoryPath != link || !brain.SameDir(link, filepath.Join(mem, "projects", "app")) {
		t.Fatalf("memory = %s", ctx.MemoryPath)
	}
	if notes, err := store.WalkNotes(link); err != nil || len(notes) != 1 {
		t.Errorf("notes through the link: %v %v", notes, err)
	}
	if got := ConsumerManifests(ctx); len(got) != 1 || got[0] != filepath.Join(proj, "context.yaml") {
		t.Errorf("consumers = %v", got)
	}
	if dead := deadConsumerEntries(ctx); len(dead) != 0 {
		t.Errorf("dead consumers = %v", dead)
	}
	if gitOK(t, proj, "status", "--porcelain", "--", ".memory") != "" {
		t.Error("the link shows up in the project")
	}
}

func TestPersonalLayerIgnoresProjects(t *testing.T) {
	_, mem, _ := sharedArea(t)
	writeFile(t, filepath.Join(mem, ".conflicts", "facts", "x.0123456789.md"), "kopya\n")
	notes, err := store.WalkNotes(mem)
	if err != nil || len(notes) != 1 || notes[0].Rel != "facts/tarayici.md" {
		t.Errorf("%v %v", notes, err)
	}
	env, out, _ := testEnv()
	Search(env, SearchOptions{Query: "rapor", Repo: mem, Top: 8, Layer: "genel"})
	if strings.Contains(out.String(), "rapor.md") {
		t.Errorf("personal search returned a project note:\n%s", out.String())
	}
}

// Git questions about one project see only its folder of the repository.
func TestGitChecksInLinkedMemory(t *testing.T) {
	_, mem, proj := sharedArea(t)
	addManifest(t, proj)
	ctx, _ := store.LoadContext(proj)
	old := time.Now().Add(-48 * time.Hour)
	gitAt(t, mem, old, "commit", "-q", "--amend", "--no-edit", "--date", old.Format(time.RFC3339))
	writeFile(t, filepath.Join(mem, "facts", "tarayici.md"), "kirli\n")

	notes, _ := store.LoadNotes(ctx.MemoryPath)
	if at := noteTimes(ctx.MemoryPath, notes)["facts/rapor.md"]; at.Unix() != old.Unix() {
		t.Errorf("note time = %s, want %s", at, old)
	}
	writeFile(t, filepath.Join(ctx.MemoryPath, "facts", "rapor.md"), readFile(t, filepath.Join(ctx.MemoryPath, "facts", "rapor.md"))+"ek\n")
	if at := noteTimes(ctx.MemoryPath, notes)["facts/rapor.md"]; time.Since(at) > time.Minute {
		t.Errorf("edited note time = %s", at)
	}
	gitOK(t, mem, "checkout", "-q", "--", ".")
	writeFile(t, filepath.Join(proj, "src", "rapor.py"), "def yeni_ad():\n    pass\n")
	gitOK(t, proj, "commit", "-qam", "rename")
	hits, err := StaleNotes(ctx, proj, time.Time{})
	if err != nil || len(hits) != 1 || !hits[0].strong {
		t.Errorf("stale = %+v %v", hits, err)
	}

	if !pendingIgnoredAfter(t, ctx.MemoryPath, mem) {
		t.Error("pending digests are not ignored")
	}
	current := filepath.Join(ctx.MemoryPath, "sessions", "CURRENT.md")
	writeFile(t, current, "## Tur 3\n\nyeni\n\n## Tur 1\n\nilk turun govdesi\n")
	gitOK(t, mem, "add", "-A")
	if f := currentTourFindings(ctx.MemoryPath); len(f) != 1 || !strings.Contains(f[0].Msg, "Tur 2") {
		t.Errorf("current guard = %+v", f)
	}
}

func pendingIgnoredAfter(t *testing.T, memory, mem string) bool {
	t.Helper()
	if pendingIgnored(memory) {
		t.Error("nothing ignores the digests yet")
	}
	writeFile(t, filepath.Join(mem, ".gitignore"), "**/sessions/.pending/\n")
	return pendingIgnored(memory)
}

func TestCloseByPathPicksTheProject(t *testing.T) {
	home, mem, proj := sharedArea(t)
	addManifest(t, proj)
	shared := "~/.memory/projects/app/facts/rapor.md"
	for i, tc := range [][2]string{{proj, shared}, {home, shared}, {proj, "facts/rapor.md"},
		{proj, filepath.Join(proj, ".memory", "facts", "rapor.md")}} {
		env, out, _ := testEnv()
		if code := Close(env, CloseOptions{Repo: tc[0], Notes: []string{tc[1]}}); code != 0 {
			t.Fatalf("close: %d %s", code, out.String())
		}
		log := readFile(t, filepath.Join(mem, "projects", "app", "sessions", "capture-log.jsonl"))
		if strings.Count(log, `["facts/rapor.md"]`) != i+1 {
			t.Errorf("log:\n%s", log)
		}
	}
	if _, err := os.Stat(filepath.Join(mem, "sessions", "capture-log.jsonl")); err == nil {
		t.Error("the decision went to the personal layer")
	}
}

func TestFirstNoteCreatesTheProject(t *testing.T) {
	home, mem, _ := sharedArea(t)
	fresh := filepath.Join(home, "Dev", "yeni")
	os.MkdirAll(fresh, 0o755)
	gitOK(t, fresh, "init", "-q")
	gitOK(t, fresh, "remote", "add", "origin", "https://github.com/me/yeni.git")

	var delays []time.Duration
	launch := launchSync
	launchSync = func(delay, wait time.Duration) bool { delays = append(delays, delay+wait); return true }
	t.Cleanup(func() { launchSync = launch })

	env, out, _ := testEnv()
	HookIndex(env, fresh)
	if got := hookContext(t, out.String()); !strings.Contains(got, "~/.memory/projects/yeni/facts/") {
		t.Fatalf("hint missing:\n%s", got)
	}
	if len(delays) != 1 || delays[0] != sessionStartWait {
		t.Errorf("session start sync: %v", delays)
	}
	folder := filepath.Join(mem, "projects", "yeni")
	if _, err := os.Stat(folder); err == nil {
		t.Fatal("folder created before there was something to store")
	}
	file := filepath.Join(folder, "facts", "ilk.md")
	writeFile(t, file, validNote("Ilk", ""))
	env, _, _ = testEnv()
	env.In = strings.NewReader(`{"cwd":"` + filepath.ToSlash(fresh) + `","tool_name":"Write","tool_input":{"file_path":"` + filepath.ToSlash(file) + `"}}`)
	HookRecall(env, "")
	if len(delays) != 2 {
		t.Errorf("writing a note must request a sync: %v", delays)
	}
	if got := readFile(t, filepath.Join(folder, "project.yaml")); !strings.Contains(got, "github.com/me/yeni") {
		t.Errorf("project.yaml: %s", got)
	}
	ctx, err := store.LoadContext(fresh)
	if err != nil || ctx.ProjectID() != "yeni" {
		t.Errorf("%+v %v", ctx, err)
	}
	if _, err := os.Stat(filepath.Join(folder, "tasks", "OPEN.md")); err != nil {
		t.Error("skeleton incomplete")
	}
}

func TestInitLinksIntoSharedMemory(t *testing.T) {
	home, mem, _ := sharedArea(t)
	fresh := filepath.Join(home, "Dev", "kurulan")
	os.MkdirAll(fresh, 0o755)
	gitOK(t, fresh, "init", "-q")
	chdir(t, fresh)
	env, out, _ := testEnv()
	if code := Init(env, InitOptions{Project: "kurulan", Role: "current", Components: "app"}); code != 0 {
		t.Fatalf("init: %s", out.String())
	}
	if !brain.SameDir(filepath.Join(fresh, ".memory"), filepath.Join(mem, "projects", "kurulan")) {
		t.Error("not linked")
	}
	if _, err := os.Stat(filepath.Join(mem, "projects", "kurulan", ".git")); err == nil {
		t.Error("a repository inside the shared one")
	}
	if report, failed := installQualityGate(filepath.Join(fresh, ".memory"), true); failed || !strings.HasPrefix(report[0], "=") {
		t.Errorf("gate: %v", report)
	}
}

func TestArrivalsAreShownOnce(t *testing.T) {
	home, mem, proj := sharedArea(t)
	env, _, _ := testEnv()
	env.In = strings.NewReader(`{"session_id":"s1","source":"startup"}`)
	HookIndex(env, proj)

	other := filepath.Join(home, "other")
	gitOK(t, home, "clone", "-q", filepath.Join(home, "remote.git"), other)
	writeFile(t, filepath.Join(other, "projects", "app", "facts", "yeni.md"), "---\ntitle: Yeni bilgi\nupdated: 2026-08-13\n---\nx\n")
	writeFile(t, filepath.Join(other, "projects", "baska", "facts", "z.md"), "---\ntitle: Ilgisiz\n---\nx\n")
	writeFile(t, filepath.Join(other, "facts", "gizli.md"), "---\ntitle: Gizli sey\nvisibility: private\n---\nx\n")
	gitOK(t, other, "add", "-A")
	gitOK(t, other, "commit", "-q", "-m", "sync: laptop 2026-08-13 10:00")
	gitOK(t, other, "push", "-q")
	if _, err := syncer.Run(syncerOptions(mem)); err != nil {
		t.Fatal(err)
	}
	prompt := func() string {
		env, out, _ := testEnv()
		env.In = strings.NewReader(`{"session_id":"s1","prompt":"devam et"}`)
		HookPrompt(env, proj)
		return hookContext(t, out.String())
	}
	if got := prompt(); got != "laptop guncelledi: Yeni bilgi (`~/.memory/projects/app/facts/yeni.md`)" {
		t.Errorf("arrival line = %q", got)
	}
	if got := prompt(); got != "" {
		t.Errorf("shown twice: %q", got)
	}
}

func TestAttentionLines(t *testing.T) {
	_, mem, proj := sharedArea(t)
	writeFile(t, filepath.Join(mem, "projects", "app", ".conflicts", "facts", "rapor.0123456789.md"), "diger\n")
	writeFile(t, filepath.Join(mem, "projects", "app", "facts", "anahtar.md"), "---\ntitle: A\n---\napi_key: abcdefghijklmnopqrstu\n")
	if status, err := syncer.Run(syncerOptions(mem)); err != nil || len(status.Held) != 1 {
		t.Fatalf("%+v %v", status, err)
	}
	ctx, _ := store.LoadContext(proj)
	got := memoryAttention(ctx)
	if lines := strings.Split(got, "\n"); len(lines) != 2 || !strings.Contains(lines[0], ".conflicts/facts/rapor.0123456789.md") ||
		!strings.Contains(lines[1], "facts/anahtar.md") || strings.Contains(got, "abcdefghij") || strings.Contains(got, "ctx") {
		t.Errorf("lines:\n%s", got)
	}
	if g, _ := store.GlobalContext(); memoryAttention(g) != "" {
		t.Error("the project's lines reached the personal layer")
	}
}

// What an agent is told depends on why a file is held. It is never told to
// delete content or to keep quiet about it.
func TestHeldLinePerKind(t *testing.T) {
	_, _, proj := sharedArea(t)
	ctx, _ := store.LoadContext(proj)
	line := func(kind, text string) string {
		return heldLine(ctx, []syncer.Held{{Path: "facts/x.md", Reasons: []syncer.Reason{{Kind: kind, Text: text}}}})
	}
	for kind, want := range map[string][]string{
		syncer.KindSecret:    {"guvenli bir yere tasi", "kullaniciya sade bir cumleyle soyle"},
		syncer.KindPersonal:  {"Bilgiyi koruyarak", "yeniden ifade et"},
		syncer.KindTechnical: {"dosya cok buyuk", "dokunmak gerekmez"},
	} {
		got := line(kind, "dosya cok buyuk")
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: %q lacks %q", kind, got, w)
			}
		}
		for _, bad := range []string{"cikar", "sil;", "silin", "bildirme"} {
			if strings.Contains(got, bad) {
				t.Errorf("%s: %q says %q", kind, got, bad)
			}
		}
	}
}

func TestSyncProblemIsOneLine(t *testing.T) {
	_, mem, proj := sharedArea(t)
	ctx, _ := store.LoadContext(proj)
	if _, err := syncer.Run(syncerOptions(mem)); err != nil {
		t.Fatal(err)
	}
	if got := memoryAttention(ctx); got != "" {
		t.Errorf("healthy: %q", got)
	}
	gitOK(t, mem, "checkout", "-q", "-b", "deneme")
	_, _ = syncer.Run(syncerOptions(mem))
	if got := memoryAttention(ctx); strings.Count(got, "\n") != 0 || !strings.Contains(got, "baska bir dalda") {
		t.Errorf("line: %q", got)
	}
}

func TestSessionStartStopsWaitingForSlowRemote(t *testing.T) {
	_, mem, _ := sharedArea(t)
	var waits []time.Duration
	answer := false
	launch := launchSync
	launchSync = func(_, wait time.Duration) bool { waits = append(waits, wait); return answer }
	t.Cleanup(func() { launchSync = launch })
	syncNow(sessionStartWait)
	syncNow(sessionStartWait)
	marker := filepath.Join(mem, ".git", "ctx-sync-slow")
	old := time.Now().Add(-2 * slowPause)
	os.Chtimes(marker, old, old)
	answer = true
	syncNow(sessionStartWait)
	syncNow(sessionStartWait)
	want := []time.Duration{sessionStartWait, 0, sessionStartWait, sessionStartWait}
	for i := range want {
		if waits[i] != want[i] {
			t.Fatalf("waits = %v", waits)
		}
	}
}

func TestScanHistorySeesEveryRevision(t *testing.T) {
	sharedArea(t)
	repo := t.TempDir()
	writeFile(t, filepath.Join(repo, "ctx.yaml"), "pii_profiles: [tr]\n")
	writeFile(t, filepath.Join(repo, "facts", "a.md"), "api_key: abcdefghijklmnop12345\n")
	writeFile(t, filepath.Join(repo, "sessions", ".pending", "ham.md"), "10000000146\n")
	gitOK(t, repo, "init", "-q")
	gitOK(t, repo, "add", "-A")
	gitOK(t, repo, "commit", "-qm", "1")
	writeFile(t, filepath.Join(repo, "facts", "a.md"), "temiz\nveli 10000000146\n")
	gitOK(t, repo, "commit", "-qam", "2")
	env, out, _ := testEnv()
	if code := ScanHistory(env, ScanOptions{Memory: repo}); code != 0 {
		t.Fatal(out.String())
	}
	got := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(got) != 2 || !strings.Contains(out.String(), "atanmis anahtar@facts/a.md#") || !strings.Contains(out.String(), "kimlik numarasi@facts/a.md#") ||
		strings.Contains(out.String(), "abcdefgh") || strings.Contains(out.String(), "veli") || strings.Contains(out.String(), "pending") {
		t.Errorf("findings:\n%s", out.String())
	}
}

func TestTickChecksForUpdates(t *testing.T) {
	calls := 0
	old := maybeUpdate
	maybeUpdate = func(context.Context) { calls++ }
	t.Cleanup(func() { maybeUpdate = old })
	if Tick(); calls != 1 {
		t.Errorf("calls = %d", calls)
	}
}

func TestStagedGateJudgesOnlyTheCommit(t *testing.T) {
	_, mem, _ := sharedArea(t)
	writeFile(t, filepath.Join(mem, "projects", "bozuk", "facts", "yarim.md"), "baslik yok\n")
	writeFile(t, filepath.Join(mem, "projects", "bozuk", "tasks", "OPEN.md"), "# x\n")
	writeFile(t, filepath.Join(mem, "projects", "app", "facts", "iyi.md"), validNote("Iyi", ""))
	gitOK(t, mem, "add", "projects/app")
	chdir(t, mem)
	t.Setenv("GIT_INDEX_FILE", ".git/index")
	env, out, _ := testEnv()
	if code := Validate(env, ValidateOptions{Memory: mem, Full: true}); code != 0 {
		t.Errorf("another project's unfinished note blocked the commit:\n%s", out.String())
	}
	t.Setenv("GIT_INDEX_FILE", ".git/index")
	gitOK(t, mem, "add", "-A")
	env, out, _ = testEnv()
	if code := Validate(env, ValidateOptions{Memory: mem, Full: true}); code != 1 || !strings.Contains(out.String(), "projects/bozuk/facts/yarim.md") {
		t.Errorf("a staged broken note passed (%d):\n%s", code, out.String())
	}
}

// The repository is private: only credentials and real ID numbers stop a file.
func TestGateIgnoresOrdinaryPersonalData(t *testing.T) {
	for text, held := range map[string]bool{
		"ali@example.com, 0532 123 45 67, TR330006100519786457841326, 4111 1111 1111 1111": false,
		"kimlik 10000000146": true, "siparis 12345678901": false, "token: abcdefghijklmnop12345": true,
	} {
		if got := len(scanFile("facts/a.md", []byte(text))) > 0; got != held {
			t.Errorf("%q held=%v", text, got)
		}
	}
}

func TestLinksOutOfTheMemory(t *testing.T) {
	_, mem, proj := sharedArea(t)
	addManifest(t, proj)
	ctx, _ := store.LoadContext(proj)
	writeFile(t, filepath.Join(ctx.MemoryPath, "facts", "bag.md"),
		validNote("Bag", "")+"\n[kod](../../docs/var.md) [yok](../../docs/yok.md)\n")
	writeFile(t, filepath.Join(proj, "docs", "var.md"), "x\n")
	broken := func(memory string) (n int) {
		for _, f := range mustCheck(t, memory, false) {
			if strings.Contains(f.Msg, "kirik markdown link") {
				n++
			}
		}
		return n
	}
	if got := broken(ctx.MemoryPath); got != 1 {
		t.Errorf("through the project: %d", got)
	}
	if got := broken(filepath.Join(mem, "projects", "app")); got != 0 {
		t.Errorf("inside the shared repository: %d", got)
	}
}

// Two sessions on one computer: the second writes CURRENT.md back without the
// entry the first one had already saved.
func TestSyncKeepsOverwrittenSessionEntry(t *testing.T) {
	_, mem, _ := sharedArea(t)
	current := filepath.Join(mem, "projects", "app", "sessions", "CURRENT.md")
	writeFile(t, current, "## Tur 3\n\nyeni\n\n## Tur 1\n\nilk turun govdesi\n")
	if _, err := syncer.Run(syncerOptions(mem)); err != nil {
		t.Fatal(err)
	}
	copies := syncer.Conflicts(filepath.Join(mem, "projects", "app"))
	if len(copies) != 1 || copies[0].Original != "sessions/CURRENT.md" ||
		!strings.Contains(readFile(t, filepath.Join(mem, "projects", "app", copies[0].Copy)), "ikinci turun govdesi") {
		t.Errorf("copies = %+v", copies)
	}
	writeFile(t, current, "## Tur 4\n\ndort\n\n## Tur 3\n\nyeni\n") // ordinary pruning
	if _, err := syncer.Run(syncerOptions(mem)); err != nil {
		t.Fatal(err)
	}
	if n := len(syncer.Conflicts(filepath.Join(mem, "projects", "app"))); n != 1 {
		t.Errorf("pruning made a copy: %d", n)
	}
}

// The whole path a real accident takes: the folder is wiped through the link,
// then the running session writes a note.
func TestWipeThroughLinkThenNote(t *testing.T) {
	_, mem, proj := sharedArea(t)
	addManifest(t, proj)
	ctx, _ := store.LoadContext(proj)
	if _, err := syncer.Run(syncerOptions(mem)); err != nil {
		t.Fatal(err)
	}
	app := filepath.Join(mem, "projects", "app")
	current := readFile(t, filepath.Join(app, "sessions", "CURRENT.md"))
	os.RemoveAll(app)
	os.Remove(ctx.MemoryPath) // the link itself
	file := filepath.Join(app, "facts", "yeni.md")
	writeFile(t, file, validNote("Yeni", ""))
	RepairShared() // main does this before every command
	env, _, _ := testEnv()
	env.In = strings.NewReader(`{"cwd":"` + filepath.ToSlash(proj) + `","tool_name":"Write","tool_input":{"file_path":"` + filepath.ToSlash(file) + `"}}`)
	HookRecall(env, "")
	if readFile(t, filepath.Join(app, "sessions", "CURRENT.md")) != current {
		t.Error("a template replaced the real state file")
	}
	ctx, _ = store.LoadContext(proj)
	if notes, _ := store.WalkNotes(ctx.MemoryPath); len(notes) != 2 {
		t.Errorf("notes: %v", notes)
	}
	if got := memoryAttention(ctx); !strings.Contains(got, "geri yuklendi") {
		t.Errorf("nobody is told: %q", got)
	}
	if got := memoryAttention(ctx); got != "" {
		t.Errorf("told twice: %q", got)
	}
}

func TestSessionStartNamesOldFolderAndDeadSync(t *testing.T) {
	_, mem, proj := sharedArea(t)
	addManifest(t, proj)
	writeFile(t, filepath.Join(proj, ".memory", "facts", "x.md"), "x\n")
	ctx, _ := store.LoadContext(proj)
	if got := memoryAttention(ctx); strings.Count(got, "\n") != 0 || !strings.Contains(got, "iki yerde") {
		t.Errorf("old folder: %q", got)
	}
	old := time.Now().Add(-30 * time.Hour)
	os.Chtimes(filepath.Join(mem, ".git", "config"), old, old)
	if got := memoryAttention(ctx); !strings.Contains(got, "hic calismadi") {
		t.Errorf("dead sync: %q", got)
	}
}

func TestAdoptOldFolder(t *testing.T) {
	home, mem, proj := sharedArea(t)
	old := filepath.Join(proj, ".memory")
	note := readFile(t, filepath.Join(mem, "projects", "app", "facts", "rapor.md"))
	writeFile(t, filepath.Join(old, "facts", "rapor.md"), note)
	writeFile(t, filepath.Join(old, ".gitignore"), "yerel.md\n")
	gitOK(t, old, "init", "-q")
	gitOK(t, old, "add", "-A")
	gitOK(t, old, "commit", "-qm", "1")
	opts := AdoptOptions{Project: proj, Backup: filepath.Join(home, "yedek"), Apply: true}
	run := func(o AdoptOptions) (int, string) {
		env, out, _ := testEnv()
		return ProjectAdopt(env, o), out.String()
	}
	// Everything the shared memory lacks is listed, wherever it hides.
	writeFile(t, filepath.Join(old, "yerel.md"), "gozardi edilen\n")
	writeFile(t, filepath.Join(old, "facts", "kirli.md"), "commit edilmemis\n")
	gitOK(t, old, "checkout", "-qb", "yan")
	writeFile(t, filepath.Join(old, "facts", "yan.md"), "yan dal\n")
	gitOK(t, old, "add", "facts/yan.md")
	gitOK(t, old, "commit", "-qm", "yan")
	gitOK(t, old, "checkout", "-q", "-")
	writeFile(t, filepath.Join(old, "facts", "rapor.md"), "zulada\n")
	gitOK(t, old, "stash", "-q")
	code, out := run(opts)
	for _, want := range []string{".gitignore", "yerel.md", "facts/kirli.md", "facts/yan.md", "facts/rapor.md (git gecmisinde"} {
		if code != 1 || !strings.Contains(out, want) {
			t.Errorf("not listed: %s\n%s", want, out)
		}
	}
	os.RemoveAll(old)
	writeFile(t, filepath.Join(old, "facts", "rapor.md"), strings.ReplaceAll(note, "\n", "\r\n"))
	gitOK(t, old, "init", "-q")
	gitOK(t, old, "-c", "core.autocrlf=input", "add", "-A")
	gitOK(t, old, "commit", "-qm", "1")
	dry := opts
	dry.Apply = false
	if code, out := run(dry); code != 0 || brain.LinkState(brain.Project{Dir: filepath.Join(mem, "projects", "app")}, old) != "directory" {
		t.Fatalf("dry run: %d %s", code, out)
	}
	if code, out := run(opts); code != 0 || !brain.SameDir(old, filepath.Join(mem, "projects", "app")) {
		t.Fatalf("apply: %d %s", code, out)
	}
	undo := opts
	undo.Undo = true
	if code, out := run(undo); code != 0 || brain.SameDir(old, filepath.Join(mem, "projects", "app")) || !strings.Contains(readFile(t, filepath.Join(old, "facts", "rapor.md")), "Rapor") {
		t.Fatalf("undo: %d %s", code, out)
	}
}
