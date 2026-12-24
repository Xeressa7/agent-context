package cli

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func TestFlushParallelProcesses(t *testing.T) {
	if home := os.Getenv("CTX_TEST_PARALLEL_HOME"); home != "" {
		t.Setenv("CTX_GLOBAL", filepath.Join(home, ".memory"))
		os.Stdout.WriteString("!")
		if _, err := io.ReadAll(os.Stdin); err != nil {
			t.Fatal(err)
		}
		concurrentFlush(t, home, time.Unix(100, 0), `{"transcript_path":"session.jsonl"}`)
		return
	}
	home, mem := globalHome(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	gate, release, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Close()
	defer release.Close()
	var children []*exec.Cmd
	for range 2 {
		dir := t.TempDir()
		writeJSONL(t, filepath.Join(dir, "session.jsonl"), []string{
			`{"type":"user","message":{"content":"same prompt"}}`,
			`{"type":"assistant","message":{"content":"ok"}}`,
		})
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestFlushParallelProcesses$")
		cmd.Dir, cmd.Stdin = dir, gate
		cmd.Env = append(os.Environ(), "CTX_TEST_PARALLEL_HOME="+home)
		ready, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadFull(ready, make([]byte, 1)); err != nil {
			t.Fatal(err)
		}
		children = append(children, cmd)
	}
	release.Close() // Both children are waiting for EOF.
	for _, cmd := range children {
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	}
	if got := len(pendingDigests(mem)); got != 2 {
		t.Errorf("distinct working directories: want two digests, got %d", got)
	}
	if got := strings.Count(profileText(mem, "Son-Oturum.md"), "same prompt"); got != 2 {
		t.Errorf("distinct working directories: want two cards, got %d", got)
	}
}

func TestFlushBusy(t *testing.T) {
	if os.Getenv("CTX_TEST_FLUSH_CHILD") == "1" {
		t.Setenv("CTX_GLOBAL", filepath.Join(os.Getenv("HOME"), ".memory"))
		env, out, stderr := testEnv()
		env.In = os.Stdin
		code := HookFlush(env, FlushOptions{Repo: os.Getenv("HOME")})
		if code != 0 || out.Len() != 0 || !strings.Contains(stderr.String(), "Son-Oturum.md") ||
			strings.Contains(stderr.String(), ".pending") || strings.Contains(stderr.String(), "secret") {
			t.Fatalf("expected private warnings on stderr: %d %q %q", code, out, stderr)
		}
		return
	}
	_, mem := globalHome(t)
	input := flushInput(t, "secret.jsonl", "secret-id", "secret prompt")
	path := filepath.Join(mem, profileDir, "Son-Oturum.md")
	writeFile(t, path, "original")
	for _, dir := range []string{filepath.Dir(path), filepath.Join(mem, flushDir)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		unlock, err := tryFlushLock(dir)
		if err != nil || unlock == nil {
			t.Fatalf("lock: %v", err)
		}
		defer unlock()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestFlushBusy$")
	cmd.Env = append(os.Environ(), "CTX_TEST_FLUSH_CHILD=1")
	cmd.Stdin = strings.NewReader(input)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("child: %v %s", err, out)
	}
	if readFile(t, path) != "original" {
		t.Error("child wrote handoff without lock")
	}
	if got := len(pendingDigests(mem)); got != 1 {
		t.Errorf("locked pending dir should recover digest, got %d", got)
	}
}

func flushInput(t *testing.T, name, session, prompt string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	writeJSONL(t, path, []string{
		`{"type":"user","message":{"content":` + jsonString(prompt) + `}}`,
		`{"type":"assistant","message":{"content":"ok"}}`,
	})
	return `{"transcript_path":` + jsonString(path) + `,"session_id":` + jsonString(session) + `}`
}

func concurrentFlush(t *testing.T, repo string, now time.Time, inputs ...string) {
	t.Helper()
	var ready, done sync.WaitGroup
	ready.Add(len(inputs))
	start := make(chan struct{})
	for _, input := range inputs {
		done.Go(func() {
			env, out, stderr := testEnv()
			env.In = strings.NewReader(input)
			ready.Done()
			<-start
			code := HookFlush(env, FlushOptions{Repo: repo, Now: now})
			if code != 0 || out.Len() != 0 || stderr.Len() != 0 {
				t.Errorf("flush: %d %q %q", code, out, stderr)
			}
		})
	}
	ready.Wait()
	close(start)
	done.Wait()
}

func TestConcurrentFlushHandoff(t *testing.T) {
	home, mem := globalHome(t)
	path := filepath.Join(mem, profileDir, "Son-Oturum.md")
	writeFile(t, path, "# Original\n\n## Previous · personal · 20261223\n\nBefore\n")
	if !isWindows() {
		// Keep the original inode alive across multiple replacements.
		old, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer old.Close()
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// Hermes session IDs can share the entire visible eight-character prefix.
	a := flushInput(t, "a.jsonl", "20261223-alpha", "promptA")
	b := flushInput(t, "b.jsonl", "20261223-beta", "promptB")
	concurrentFlush(t, home, time.Now(), a, b, a)
	text := readFile(t, path)
	for _, part := range []string{"# Original", "Before", "promptA", "promptB"} {
		if strings.Count(text, part) != 1 {
			t.Errorf("expected %q once:\n%s", part, text)
		}
	}
	after, err := os.Stat(path)
	if err != nil || (!isWindows() && (after.Mode().Perm()&0o077 != 0 || os.SameFile(before, after))) {
		t.Errorf("expected private replacement: %v %v", after, err)
	}
}

func TestConcurrentFlushWithoutSessionID(t *testing.T) {
	home, mem := globalHome(t)
	a := flushInput(t, "same.jsonl", "", "promptA")
	b := flushInput(t, "same.jsonl", "", "promptB")
	concurrentFlush(t, home, time.Now(), a, b, a)
	if got := len(pendingDigests(mem)); got != 2 {
		t.Errorf("expected two digests, got %d", got)
	}
	text := profileText(mem, "Son-Oturum.md")
	if strings.Count(text, "promptA") != 1 || strings.Count(text, "promptB") != 1 {
		t.Errorf("expected one card per transcript:\n%s", text)
	}
}

func TestFlushHermesExport(t *testing.T) {
	if isWindows() {
		t.Skip("POSIX export fixture")
	}
	root := t.TempDir()
	t.Setenv("TMPDIR", root)
	t.Setenv("PATH", root)
	const script = `#!/bin/sh
for target do :; done
printf '%s\n' '{"type":"response_item","payload":{"type":"message","role":"user","content":"ask"}}' '{"type":"response_item","payload":{"type":"message","role":"assistant","content":"ok"}}' > "$target"
exit "${EXPORT_STATUS:-0}"
`
	if err := os.WriteFile(filepath.Join(root, "hermes"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EXPORT_STATUS", "0")
	a, b := hermesExport("same"), hermesExport("same")
	if a == "" || b == "" || filepath.Dir(a) == filepath.Dir(b) {
		t.Fatalf("exports need independent directories: %q %q", a, b)
	}
	for _, path := range []string{a, b} {
		dir := filepath.Dir(path)
		info, err := os.Stat(dir)
		if err != nil || filepath.Dir(dir) != root || info.Mode().Perm() != 0o700 {
			t.Fatalf("unprotected export directory: %v %v", info, err)
		}
	}
	repo := hookArea(t)
	for _, status := range []string{"0", "1"} {
		t.Setenv("EXPORT_STATUS", status)
		tmp := t.TempDir()
		t.Setenv("TMPDIR", tmp)
		env, _, _ := testEnv()
		env.In = strings.NewReader(`{"session_id":"same"}`)
		HookFlush(env, FlushOptions{Repo: repo, Tool: "hermes"})
		if entries, err := os.ReadDir(tmp); err != nil || len(entries) != 0 {
			t.Errorf("export status %s: leftover %v (%v)", status, entries, err)
		}
	}
	if len(pendingDigests(filepath.Join(repo, "..", "mem"))) != 1 {
		t.Error("missing successful export digest")
	}
}

func TestWritePendingLocklessIdempotent(t *testing.T) {
	mem := t.TempDir()
	dir := filepath.Join(mem, flushDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	unlock, err := tryFlushLock(dir)
	if err != nil || unlock == nil {
		t.Fatalf("lock: %v", err)
	}
	defer unlock()
	turns := []turn{{whoLabel(true), "gizli istem"}, {whoLabel(false), "ok"}}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := writePending(mem, "claude", "same", "session.jsonl", "sessionend", turns, now); err != nil {
		t.Fatal(err)
	}
	if err := writePending(mem, "claude", "same", "session.jsonl", "sessionend", turns, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	hits := pendingDigests(mem)
	if len(hits) != 1 {
		t.Fatalf("kilitsiz iki cagri tek dosya olmali: %d %v", len(hits), hits)
	}
	if base := filepath.Base(hits[0]); strings.Contains(base, now.Format("20060102-150405")) {
		t.Errorf("kilitsiz ad zaman damgasi icermemeli: %s", base)
	}
}

func TestHookFlushStreamsBoundedCollector(t *testing.T) {
	home, gmem := globalHome(t)
	proj := globalProject(t, home, "")
	tr := filepath.Join(t.TempDir(), "uzun.jsonl")
	const total = 120
	recs := make([]string, 0, total)
	turns := make([]turn, 0, total)
	for i := 0; i < total; i++ {
		if i%2 == 0 {
			text := "soru-" + itoa(i)
			recs = append(recs, `{"type":"user","message":{"content":`+jsonString(text)+`}}`)
			turns = append(turns, turn{whoLabel(true), text})
		} else {
			text := "cevap-" + itoa(i)
			recs = append(recs, `{"type":"assistant","message":{"content":`+jsonString(text)+`}}`)
			turns = append(turns, turn{whoLabel(false), text})
		}
	}
	writeJSONL(t, tr, recs)
	input := `{"transcript_path":` + jsonString(tr) + `,"session_id":"stream-session","cwd":` +
		jsonString(filepath.ToSlash(proj)) + `}`
	env, _, _ := testEnv()
	env.In = strings.NewReader(input)
	if code := HookFlush(env, FlushOptions{Repo: proj, Reason: "sessionend",
		Now: time.Date(2026, 12, 24, 12, 0, 0, 0, time.Local)}); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	mem := filepath.Join(proj, ".memory")
	hits := pendingDigests(mem)
	if len(hits) != 1 {
		t.Fatalf("dokum: %d", len(hits))
	}
	body := readFile(t, hits[0])
	for _, want := range []string{"**Kullanici:** soru-80", "**Ajan:** cevap-119"} {
		if !strings.Contains(body, want) {
			t.Errorf("son tur eksik %q:\n%s", want, body)
		}
	}
	for _, old := range []string{"soru-78", "cevap-79", "soru-0\n", "**Kullanici:** soru-0 "} {
		if strings.Contains(body, old) {
			t.Errorf("eski tur dokumde olmamali %q:\n%s", old, body)
		}
	}
	h := sha256.New()
	fmt.Fprintf(h, "%d:%s%d:%s", len("claude"), "claude", len("stream-session"), "stream-session")
	for _, trn := range turns {
		fmt.Fprintf(h, "%d:%s%d:%s", len(trn.who), trn.who, len(trn.text), trn.text)
	}
	if sig := fmt.Sprintf("%x", h.Sum(nil)); !strings.Contains(body, "<!-- ctx:flush imza="+sig+" ") {
		t.Errorf("imza tum turlara gore hesaplanmali:\n%s", body)
	}
	card := profileText(gmem, "Son-Oturum.md")
	for _, want := range []string{"Ilk istek: soru-0", "Son istek: soru-118"} {
		if !strings.Contains(card, want) {
			t.Errorf("kartta %q yok:\n%s", want, card)
		}
	}
}

func TestFlushLegacyPending(t *testing.T) {
	const full = "**Kullanici:** first\n\n**Ajan:** ok\n"
	const old = "session.jsonl·2"
	previous := sessionKey("claude\x00same\x002")
	for _, tc := range []struct {
		name, sig, prompt, body string
		want                    int
	}{
		{"identical", old, "first", full, 1},
		{"changed", old, "other", full, 2},
		{"clipped", old, strings.Repeat("a", flushCharCap), "**Ajan:** ok\n", 2},
		{"wrong count", old + "0", "first", full, 2},
		{"ambiguous boundary", old, "first\n\n**Ajan:** extra", "**Kullanici:** first\n\n**Ajan:** extra\n\n**Ajan:** ok\n", 2},
		{"previous identical", previous, "first", full, 1},
		{"previous changed", previous, "other", full, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mem := t.TempDir()
			name := "claude-20260101-000000"
			if tc.sig == previous {
				name += "-" + previous
			}
			path := filepath.Join(mem, flushDir, name+".md")
			raw := "<!-- ctx:flush imza=" + tc.sig + " sebep=precompact -->\n# old\n\n---\n\n" + tc.body
			writeFile(t, path, raw)
			turns := []turn{{"Kullanici", tc.prompt}, {"Ajan", "ok"}}
			if err := writePending(mem, "claude", "same", "session.jsonl", "sessionend", turns, time.Now()); err != nil {
				t.Fatal(err)
			}
			if got := len(pendingDigests(mem)); got != tc.want || readFile(t, path) != raw {
				t.Errorf("want %d digests including unchanged legacy, got %d", tc.want, got)
			}
		})
	}
}

func TestFlushFullContent(t *testing.T) {
	mem := t.TempDir()
	now := time.Now()
	for _, n := range []int{2, flushTurnCap + 1} {
		turns := make([]turn, n)
		for i := range turns {
			turns[i] = turn{"Ajan", "ok"}
		}
		for _, prompt := range []string{"first", "other", "first"} {
			turns[0] = turn{"Kullanici", prompt}
			if err := writePending(mem, "claude", "same", "session.jsonl", "sessionend", turns, now); err != nil {
				t.Fatal(err)
			}
		}
	}
	if got := len(pendingDigests(mem)); got != 4 {
		t.Errorf("want four distinct transcripts, including differences before the cutoff; got %d", got)
	}
}

func TestWritePendingRecoversOnLockTimeout(t *testing.T) {
	mem := t.TempDir()
	dir := filepath.Join(mem, flushDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	unlock, err := tryFlushLock(dir)
	if err != nil || unlock == nil {
		t.Fatalf("lock: %v", err)
	}
	defer unlock()
	turns := []turn{{whoLabel(true), "gizli istem"}, {whoLabel(false), "ok"}}
	if err := writePending(mem, "claude", "same", "session.jsonl", "sessionend", turns, time.Now()); err != nil {
		t.Fatalf("writePending: %v", err)
	}
	if got := len(pendingDigests(mem)); got != 1 {
		t.Errorf("kilit zaman asiminda dokum yine yazilmali: %d", got)
	}
}

func TestHookFlushSkipsOversizedLine(t *testing.T) {
	repo := hookArea(t)
	tr := filepath.Join(t.TempDir(), "buyuk.jsonl")
	huge := `{"type":"user","message":{"content":"` +
		strings.Repeat("a", 16<<20+100) + `"}}`
	writeJSONL(t, tr, []string{
		huge,
		`{"type":"user","message":{"content":"ilk kisa tur"}}`,
		`{"type":"assistant","message":{"content":"ikinci kisa tur"}}`,
	})
	env, out, stderr := testEnv()
	if code := HookFlush(env, FlushOptions{Repo: repo, Transcript: tr, Tool: "claude", Reason: "sessionend"}); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	if out.Len() != 0 {
		t.Errorf("beklenmeyen stdout: %q", out.String())
	}
	if !strings.Contains(stderr.String(), "16 MiB") {
		t.Errorf("satir siniri uyarisi yok: %q", stderr.String())
	}
	hits := pendingDigests(filepath.Join(repo, "..", "mem"))
	if len(hits) != 1 {
		t.Fatalf("kalan turlar dokume girmeli: %d", len(hits))
	}
	body := readFile(t, hits[0])
	for _, want := range []string{"ilk kisa tur", "ikinci kisa tur"} {
		if !strings.Contains(body, want) {
			t.Errorf("dokumde %q yok:\n%s", want, body)
		}
	}
}

func TestHookFlushKeepsTurnOrder(t *testing.T) {
	repo := hookArea(t)
	tr := filepath.Join(t.TempDir(), "sira.jsonl")
	writeJSONL(t, tr, []string{
		`{"type":"user","message":{"content":"birinci"}}`,
		`{"type":"assistant","message":{"content":"ikinci"}}`,
		`{"type":"user","message":{"content":"ucuncu"}}`,
		`{"type":"assistant","message":{"content":"dorduncu"}}`,
	})
	env, _, _ := testEnv()
	if code := HookFlush(env, FlushOptions{Repo: repo, Transcript: tr, Tool: "claude", Reason: "sessionend"}); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	hits := pendingDigests(filepath.Join(repo, "..", "mem"))
	if len(hits) != 1 {
		t.Fatalf("dokum yazilmali: %d", len(hits))
	}
	body := readFile(t, hits[0])
	last := -1
	for _, text := range []string{"birinci", "ikinci", "ucuncu", "dorduncu"} {
		i := strings.Index(body, text)
		if i <= last {
			t.Fatalf("tur sirasi bozuk (%s):\n%s", text, body)
		}
		last = i
	}
}

func TestHookFlushCapsSingleHugeTurn(t *testing.T) {
	repo := hookArea(t)
	tr := filepath.Join(t.TempDir(), "dev.jsonl")
	writeJSONL(t, tr, []string{
		`{"type":"user","message":{"content":"kisa soru"}}`,
		`{"type":"assistant","message":{"content":"` + strings.Repeat("ş", flushCharCap*3) + `"}}`,
	})
	env, _, _ := testEnv()
	if code := HookFlush(env, FlushOptions{Repo: repo, Transcript: tr, Tool: "claude", Reason: "sessionend"}); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	hits := pendingDigests(filepath.Join(repo, "..", "mem"))
	if len(hits) != 1 {
		t.Fatalf("dokum yazilmali: %d", len(hits))
	}
	body := readFile(t, hits[0])
	if !utf8.ValidString(body) {
		t.Fatal("dokum gecerli UTF-8 degil")
	}
	if !strings.Contains(body, "…") {
		t.Errorf("kirpilan tur … ile isaretlenmeli")
	}
	if n := len([]rune(body)); n > flushCharCap+2000 {
		t.Errorf("dokum cap civarinda kalmali: %d rune", n)
	}
}

func TestDigestBodyCountsBlockSeparators(t *testing.T) {
	text := strings.Repeat("a", 5990) // 2 blok: 2*(10+5990)=12000 cap'e sigar, +2 ayrac asar
	body, shown, _ := digestBody([]turn{{"Ajan", text}, {"Ajan", text}})
	if got := len([]rune(body)); got > flushCharCap {
		t.Fatalf("bloklar arasi ayrac sayilmeli: %d > %d", got, flushCharCap)
	}
	if shown != 1 {
		t.Errorf("ayrac sigmadiginda ikinci blok alinmamali: shown=%d", shown)
	}
}

func TestWritePendingDoesNotDedupeClippedDigest(t *testing.T) {
	huge := strings.Repeat("a", flushCharCap+100)
	turns := []turn{{"Kullanici", huge}}
	digest, _, _ := digestBody(turns)
	mem := t.TempDir()
	path := filepath.Join(mem, flushDir, "claude-20260101-000000.md")
	raw := "<!-- ctx:flush imza=session.jsonl·1 sebep=precompact -->\n# old\n\n---\n\n" + digest + "\n"
	writeFile(t, path, raw)
	if err := writePending(mem, "claude", "same", "session.jsonl", "sessionend", turns, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := len(pendingDigests(mem)); got != 2 || readFile(t, path) != raw {
		t.Fatalf("kirpilmis digest eski tam dokumle tekillesmemeli: %d dosya", got)
	}
}

func TestDigestBodyCapsSingleHugeTurn(t *testing.T) {
	body, shown, clipped := digestBody([]turn{{"Ajan", strings.Repeat("ş", flushCharCap*3)}})
	if shown != 1 {
		t.Fatalf("shown = %d", shown)
	}
	if !clipped {
		t.Error("kirpilan tek tur clipped bildirmeli")
	}
	if !utf8.ValidString(body) || !strings.HasSuffix(body, "…") {
		t.Errorf("rune-guvenli kirpim yok: %q", body[max(0, len(body)-10):])
	}
	if n := len([]rune(body)); n > flushCharCap+100 {
		t.Errorf("tek dev tur capi asiyor: %d rune", n)
	}
}

func TestHandoffRedactsPrompts(t *testing.T) {
	home, mem := globalHome(t)
	input := flushInput(t, "redact.jsonl", "redact-session",
		"sadece siradan bir cumle; ornek@example.com ve token=abcdef1234567890XYZ")
	env, _, _ := testEnv()
	env.In = strings.NewReader(input)
	if code := HookFlush(env, FlushOptions{Repo: home, Reason: "sessionend", Now: time.Now()}); code != 0 {
		t.Fatalf("flush: %d", code)
	}
	card := profileText(mem, "Son-Oturum.md")
	for _, raw := range []string{"ornek@example.com", "abcdef1234567890XYZ"} {
		if strings.Contains(card, raw) {
			t.Errorf("ham deger kartta: %q\n%s", raw, card)
		}
	}
	for _, want := range []string{"[eposta]", "token=***", "sadece siradan bir cumle"} {
		if !strings.Contains(card, want) {
			t.Errorf("kartta %q yok:\n%s", want, card)
		}
	}
}

func TestRedactPrompt(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"eposta", "iletisim ornek@example.com olsun", "iletisim [eposta] olsun"},
		{"token esit", "token=abcdef1234567890XYZ", "token=***"},
		{"json token", `{"token": "abcdef1234567890XYZ"}`, `{"token": "***"}`},
		{"sifre iki nokta", "password: hunter2", "password: ***"},
		{"sifre unlem", "password=abc!123", "password=***"},
		{"tirnakli sifre karsit tirnak", `password="abc'defgh"`, `password="***"`},
		{"tek tirnak karsit tirnak", `password='abc"defgh'`, `password='***'`},
		{"kacisli tirnak", `password="abc\"defgh"`, `password="***"`},
		{"kisa token", "token=xyz", "token=***"},
		{"unicode eposta", "Şükr@örnek.com adresi", "[eposta] adresi"},
		{"citplak token", "deger abcdef1234567890XYZ oldu", "deger [gizli] oldu"},
		{"sirali kelime", "sadece siradan bir cumle", "sadece siradan bir cumle"},
		{"uzun harf", strings.Repeat("a", 30), strings.Repeat("a", 30)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := redactPrompt(tc.in); got != tc.want {
				t.Errorf("redactPrompt(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// pendingDigests eskiden sozlüksel siraliyordu; zaman damgasiz kilitsiz
// dosya (`tool-<sig>.md`) adi yuzunden en yeni sanilabiliyordu. Siralama
// mtime artan, esitlikte ada gore olmali.
func TestPendingDigestsSortedByModTime(t *testing.T) {
	mem := t.TempDir()
	dir := filepath.Join(mem, flushDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Second)
	files := []struct {
		name string
		when time.Time
	}{
		{"claude-aaaa1111.md", now.Add(-3 * time.Hour)},
		{"claude-20260101-000000-bbbb2222.md", now.Add(-1 * time.Hour)},
		{"claude-20260102-000000-cccc3333.md", now.Add(-2 * time.Hour)},
		{"claude-20260103-000000-dddd4444.md", now},
	}
	for _, f := range files {
		path := filepath.Join(dir, f.name)
		writeFile(t, path, "x\n")
		if err := os.Chtimes(path, f.when, f.when); err != nil {
			t.Fatal(err)
		}
	}
	hits := pendingDigests(mem)
	if len(hits) != 4 {
		t.Fatalf("4 dosya beklenir, %d: %v", len(hits), hits)
	}
	var got []string
	for _, p := range hits {
		got = append(got, filepath.Base(p))
	}
	want := []string{
		"claude-aaaa1111.md",
		"claude-20260102-000000-cccc3333.md",
		"claude-20260101-000000-bbbb2222.md",
		"claude-20260103-000000-dddd4444.md",
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("mtime sirasi yanlis: got %v, want %v", got, want)
		}
	}
}

func TestConcurrentFlushPending(t *testing.T) {
	repo := hookArea(t)
	mem := filepath.Join(repo, "..", "mem")
	now := time.Now().Truncate(time.Second)
	legacy := filepath.Join(mem, flushDir, "claude-"+now.Format("20060102-150405")+".md")
	writeFile(t, legacy, "legacy\n")
	a := flushInput(t, "session.jsonl", "20261223-alpha", "promptA")
	b := flushInput(t, "session.jsonl", "20261223-beta", "promptB")
	concurrentFlush(t, repo, now, a, b, a)
	if got := len(pendingDigests(mem)); got != 3 {
		t.Fatalf("expected legacy and two new digests before retry; got %d", got)
	}
	concurrentFlush(t, repo, now.Add(time.Second), b, b)
	if got := readFile(t, legacy); got != "legacy\n" {
		t.Error("legacy digest overwritten")
	}
	var all string
	for _, path := range pendingDigests(mem) {
		if path == legacy {
			continue
		}
		info, err := os.Stat(path)
		if err != nil || (!isWindows() && info.Mode().Perm()&0o077 != 0) {
			t.Errorf("expected private digest: %v %v", info, err)
		}
		all += readFile(t, path)
	}
	for _, prompt := range []string{"promptA", "promptB"} {
		if strings.Count(all, prompt) != 1 {
			t.Errorf("expected one digest for %s", prompt)
		}
	}
}
