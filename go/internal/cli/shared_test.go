package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Xeressa7/agent-context/go/internal/brain"
	"github.com/Xeressa7/agent-context/go/internal/memsync"
	"github.com/Xeressa7/agent-context/go/internal/store"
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
	writeFile(t, filepath.Join(mem, "facts", "tarayici.md.conflict-01234567"), "kopya\n")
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

	env, out, _ := testEnv()
	HookIndex(env, fresh)
	if got := hookContext(t, out.String()); !strings.Contains(got, "~/.memory/projects/yeni/facts/") {
		t.Fatalf("hint missing:\n%s", got)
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

// The repository is private: only credentials and real ID numbers stop a file.
func TestGateIgnoresOrdinaryPersonalData(t *testing.T) {
	for text, held := range map[string]bool{
		"ali@example.com, 0532 123 45 67, TR330006100519786457841326, 4111 1111 1111 1111": false,
		"kimlik 10000000146": true, "siparis 12345678901": false, "token: abcdefghijklmnop12345": true,
	} {
		if got := len(gateFindings([]byte(text))) > 0; got != held {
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
	if code, out := run(dry); code != 0 || brain.LinkState(filepath.Join(mem, "projects", "app"), old) != "directory" {
		t.Fatalf("dry run: %d %s", code, out)
	}
	if code, out := run(opts); code != 0 || !brain.SameDir(old, filepath.Join(mem, "projects", "app")) {
		t.Fatalf("apply: %d %s", code, out)
	}
}

// otherComputer clones the remote, applies change and pushes it as host would.
func otherComputer(t *testing.T, home, host string, change func(dir string)) {
	t.Helper()
	dir := filepath.Join(home, host)
	gitOK(t, home, "clone", "-q", filepath.Join(home, "remote.git"), dir)
	change(dir)
	gitOK(t, dir, "add", "-A")
	gitOK(t, dir, "commit", "-q", "-m", "sync: "+host+" 2026-08-13 10:00")
	gitOK(t, dir, "push", "-q")
}

func openSession(t *testing.T, repo, source string) string {
	t.Helper()
	env, out, _ := testEnv()
	env.In = strings.NewReader(`{"session_id":"s1","source":"` + source + `"}`)
	HookIndex(env, repo)
	return hookContext(t, out.String())
}

func TestSessionStartShowsOtherComputers(t *testing.T) {
	home, mem, proj := sharedArea(t)
	otherComputer(t, home, "laptop", func(dir string) {
		writeFile(t, filepath.Join(dir, "projects", "app", "facts", "yeni.md"), validNote("Yeni bilgi", ""))
	})
	writeFile(t, filepath.Join(mem, "facts", "yerel.md"), "yerel\n")
	got := openSession(t, proj, "startup")
	if !strings.Contains(got, "yeni.md") {
		t.Errorf("the other computer's note is not on the map:\n%s", got)
	}
	if !strings.Contains(got, "laptop "+time.Now().Format("2006-01-02")) || !strings.Contains(got, "(app)") {
		t.Errorf("no freshness line:\n%s", got)
	}
	gitOK(t, mem, "remote", "set-url", "origin", filepath.Join(home, "yok"))
	if got = openSession(t, proj, "startup"); !strings.Contains(got, "yeni.md") || !strings.Contains(got, "ulasilamadi") {
		t.Errorf("offline:\n%s", got)
	}
}

// One line per subject, for the memory it concerns, without the value itself.
func TestSyncLines(t *testing.T) {
	home, mem, proj := sharedArea(t)
	addManifest(t, proj)
	app := filepath.Join(mem, "projects", "app")
	openSession(t, proj, "startup") // makes the link
	expect := func(repo string, want ...string) {
		t.Helper()
		r := hookMemory()
		state, err := r.Pull()
		if err != nil {
			t.Fatal(err)
		}
		lines := syncLines(r, state, store.Layers(repo)[0])
		if n := len(strings.Split(lines, "\n")); lines != "" && n != len(want) || lines == "" && len(want) > 0 {
			t.Errorf("%d lines, want %d:\n%s", n, len(want), lines)
		}
		for _, w := range append(want, "") {
			if !strings.Contains(lines, w) || strings.Contains(lines, "ctx") || strings.Contains(lines, "abcdefghij") {
				t.Errorf("want %q:\n%s", w, lines)
			}
		}
	}
	expect(proj)
	writeFile(t, filepath.Join(app, "facts", "rapor.md.conflict-01234567"), "diger\n")
	writeFile(t, filepath.Join(app, "facts", "anahtar.md"), "---\ntitle: A\n---\napi_key: abcdefghijklmnopqrstu\n")
	expect(proj, "`.memory/facts/rapor.md.conflict-01234567`", "`.memory/facts/anahtar.md` yalniz bu bilgisayarda")
	expect(home)
	os.RemoveAll(filepath.Join(app, "facts"))
	os.RemoveAll(filepath.Join(app, "tasks"))
	os.RemoveAll(filepath.Join(app, "sessions"))
	os.Remove(filepath.Join(app, "README.md"))
	expect(proj, "geri yuklendi", "conflict-01234567")
	os.Remove(filepath.Join(app, "facts", "rapor.md.conflict-01234567"))
	expect(proj)
	gitOK(t, mem, "checkout", "-q", "-b", "deneme")
	expect(proj, "baska bir dalda")
	gitOK(t, mem, "checkout", "-q", "master")

	os.Remove(filepath.Join(proj, ".memory"))
	writeFile(t, filepath.Join(proj, ".memory", "facts", "x.md"), "x\n")
	expect(proj, "iki yerde")
}

func TestPersonalLinesInProjectSession(t *testing.T) {
	_, mem, proj := sharedArea(t)
	writeFile(t, filepath.Join(mem, "facts", "tarayici.md.conflict-01234567"), "diger\n")
	writeFile(t, filepath.Join(mem, "facts", "anahtar.md"), "api_key: abcdefghijklmnopqrstu\n")
	r := hookMemory()
	state, err := r.Pull()
	if err != nil {
		t.Fatal(err)
	}
	got := syncLines(r, state, store.Layers(proj)[0])
	if strings.Contains(got, "\n") || !strings.Contains(got, "tarayici.md.conflict-01234567") || !strings.Contains(got, "facts/anahtar.md") {
		t.Errorf("lines:\n%s", got)
	}
}

func TestProblemLineNeedsADayOfFailedSends(t *testing.T) {
	friday := time.Now().Add(-72 * time.Hour)
	if got := problemLine(memsync.State{Waiting: friday, Tried: friday.Add(time.Minute)}); got != "" {
		t.Errorf("after a weekend: %q", got)
	}
	if got := problemLine(memsync.State{Waiting: friday, Tried: friday.Add(25 * time.Hour)}); !strings.Contains(got, "bir gunden uzun") {
		t.Errorf("failing for a day: %q", got)
	}
}

func TestResumeShowsOnlyAProblem(t *testing.T) {
	_, mem, proj := sharedArea(t)
	if got := openSession(t, proj, "resume"); got != "" {
		t.Errorf("healthy: %q", got)
	}
	gitOK(t, mem, "checkout", "-q", "-b", "deneme")
	if got := openSession(t, proj, "resume"); !strings.Contains(got, "baska bir dalda") || strings.Contains(got, "\n") {
		t.Errorf("problem: %q", got)
	}
}

func TestWhenNotesAreSent(t *testing.T) {
	home, mem, _ := sharedArea(t)
	sends := 0
	old := launchSend
	launchSend = func() { sends++ }
	t.Cleanup(func() { launchSend = old })
	expect := func(what string, want int) {
		t.Helper()
		if sends != want {
			t.Errorf("%s: %d sends, want %d", what, sends, want)
		}
		sends = 0
	}
	HookSync()
	expect("first turn", 1)
	writeFile(t, filepath.Join(mem, "facts", "x.md"), "x\n")
	env, out, _ := testEnv()
	if code := Sync(env, true); code != 0 || out.String() != "" {
		t.Errorf("quiet run: %d %q", code, out.String())
	}
	if gitOK(t, mem, "status", "--porcelain") != "" || gitOK(t, mem, "rev-parse", "HEAD") != gitOK(t, filepath.Join(home, "remote.git"), "rev-parse", "master") {
		t.Error("not sent")
	}
	HookSync()
	expect("just sent", 0)
	state := filepath.Join(mem, ".git", "ctx-sync", "state.json")
	writeFile(t, state, `{"tried":"`+time.Now().Add(-4*time.Minute).Format(time.RFC3339)+`"}`)
	HookSync()
	expect("four minutes later", 1)
	HookFlush(env, FlushOptions{Reason: "sessionend"})
	expect("session end", 1)
	HookFlush(env, FlushOptions{Reason: "precompact"})
	expect("compaction", 0)
	t.Setenv("CTX_SYNC", "off")
	HookSync()
	expect("switched off", 0)
}

// The whole path a real accident takes: the folder is wiped through the link,
// then the running session writes a note.
func TestWipeThroughLinkThenNote(t *testing.T) {
	_, mem, proj := sharedArea(t)
	app := filepath.Join(mem, "projects", "app")
	current := readFile(t, filepath.Join(app, "sessions", "CURRENT.md"))
	openSession(t, proj, "startup")
	os.RemoveAll(app)
	file := filepath.Join(app, "facts", "yeni.md")
	writeFile(t, file, validNote("Yeni", ""))
	env, _, _ := testEnv()
	env.In = strings.NewReader(`{"cwd":"` + filepath.ToSlash(proj) + `","tool_name":"Write","tool_input":{"file_path":"` + filepath.ToSlash(file) + `"}}`)
	HookRecall(env, "")
	if readFile(t, filepath.Join(app, "sessions", "CURRENT.md")) != current {
		t.Error("a template replaced the real state file")
	}
	ctx, _ := store.LoadContext(proj)
	if notes, _ := store.WalkNotes(ctx.MemoryPath); ctx.ProjectID() != "app" || len(notes) != 2 {
		t.Errorf("%s notes: %v", ctx.ProjectID(), notes)
	}
}

func TestProjectRemove(t *testing.T) {
	_, mem, _ := sharedArea(t)
	env, out, _ := testEnv()
	if code := ProjectRemove(env, "app"); code != 0 {
		t.Fatalf("%d %s", code, out.String())
	}
	if len(brain.Projects(mem)) != 0 || gitOK(t, mem, "rev-list", "--count", "origin/master..HEAD") != "0" {
		t.Error("not removed or not sent")
	}
	if code := ProjectRemove(env, "../facts"); code != 2 {
		t.Errorf("unknown project: %d", code)
	}
}
