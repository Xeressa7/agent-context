package update

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	helperEnv = "UPDATE_TEST_HELPER"
	trailer   = "\nUPDATE-TEST-BUILD:"

	brokenHook = "broken-hook" // as Build.Time: hooks of this fake panic
)

// The test binary doubles as a fake ctx: its own file ends in a trailer that
// carries the identity `version --json` prints.
func TestMain(m *testing.M) {
	switch os.Getenv(helperEnv) {
	case "version":
		exe, _ := os.Executable()
		raw, _ := os.ReadFile(exe)
		i := strings.LastIndex(string(raw), trailer)
		if len(os.Args) > 1 && os.Args[1] == "hook" {
			// The smoke run has to be isolated from the real home and updater.
			home, _ := os.UserHomeDir()
			if !isFile(filepath.Join(home, "proj", "context.yaml")) || !Disabled() {
				os.Exit(3)
			}
			if strings.Contains(string(raw[i:]), brokenHook) {
				panic("broken hook")
			}
			os.Exit(0)
		}
		fmt.Println(string(raw[i+len(trailer):]))
		os.Exit(0)
	case "lock":
		unlock, err := tryLock(os.Args[1])
		fmt.Println(unlock != nil, err)
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	os.Unsetenv("CTX_NO_UPDATE")
	os.Exit(m.Run())
}

func testCommit(n int) string { return fmt.Sprintf("%040x", n) }

func testBuild(n int) Build {
	return Build{Number: n, Commit: testCommit(n), Time: "2026-01-02T03:04:05Z"}
}

func fakeBinary(t *testing.T, b Build) []byte {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := json.Marshal(b)
	return append(append(raw, trailer...), id...)
}

// server publishes one build and counts asset downloads.
type server struct {
	*httptest.Server
	manifest  Manifest
	asset     []byte
	downloads atomic.Int32
}

func publish(t *testing.T, build int, binary []byte) *server {
	t.Helper()
	sum := sha256.Sum256(binary)
	b := testBuild(build)
	s := &server{asset: binary, manifest: Manifest{Build: build, Commit: b.Commit, Time: b.Time,
		Files: map[string]Asset{runtime.GOOS + "-" + runtime.GOARCH: {
			Name: fmt.Sprintf("ctx-%d-%s-%s%s", build, runtime.GOOS, runtime.GOARCH, exeSuffix(runtime.GOOS)),
			Size: int64(len(binary)), SHA256: hex.EncodeToString(sum[:])}}}}
	s.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/manifest.json" {
			json.NewEncoder(w).Encode(s.manifest)
			return
		}
		s.downloads.Add(1)
		w.Write(s.asset)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *server) edit(f func(*Asset)) {
	key := runtime.GOOS + "-" + runtime.GOARCH
	a := s.manifest.Files[key]
	f(&a)
	s.manifest.Files[key] = a
}

// updaterFor installs a fake live binary of build own and points an updater at s.
func updaterFor(t *testing.T, s *server, own Build) *Updater {
	t.Helper()
	t.Setenv(helperEnv, "version")
	live := filepath.Join(t.TempDir(), AppDir, "bin", BinaryName+exeSuffix(runtime.GOOS))
	if err := os.MkdirAll(filepath.Dir(live), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(live, fakeBinary(t, own), 0o755); err != nil {
		t.Fatal(err)
	}
	origin, _ := url.Parse(s.URL)
	return &Updater{
		base: s.URL, client: s.Client(), live: live, exe: live, own: own,
		allow: func(u *url.URL) error {
			if u.Scheme != "https" || u.Host != origin.Host {
				return errors.New("izin yok: " + u.String())
			}
			return nil
		},
		now: time.Now, rename: renameRetry,
	}
}

func assertLive(t *testing.T, u *Updater, want int) {
	t.Helper()
	b, err := Probe(context.Background(), u.live)
	if err != nil || b.Number != want {
		t.Errorf("live build = %d (%v), want %d", b.Number, err, want)
	}
	entries, _ := os.ReadDir(filepath.Dir(u.live))
	for _, e := range entries {
		if e.Name() != filepath.Base(u.live) && e.Name() != BinaryName {
			t.Errorf("left over in the live dir: %s", e.Name())
		}
	}
}

func TestApplyInstallsNewerBuild(t *testing.T) {
	u := updaterFor(t, publish(t, 6, fakeBinary(t, testBuild(6))), testBuild(5))
	got, updated, err := u.apply(context.Background(), false)
	if err != nil || !updated || got.Number != 6 {
		t.Fatalf("apply = %+v %v %v", got, updated, err)
	}
	assertLive(t, u, 6)
	if s := readState(u.live); s.LastError != "" || s.LastSuccess.IsZero() {
		t.Errorf("state = %+v", s)
	}
}

func TestApplyNeverMovesBackwards(t *testing.T) {
	for _, own := range []int{6, 7} {
		s := publish(t, 6, fakeBinary(t, testBuild(6)))
		u := updaterFor(t, s, testBuild(own))
		if _, updated, err := u.apply(context.Background(), false); err != nil || updated {
			t.Errorf("own %d: updated=%v err=%v", own, updated, err)
		}
		if s.downloads.Load() != 0 {
			t.Errorf("own %d: nothing should be downloaded", own)
		}
		assertLive(t, u, own)
	}
}

// The file may already be newer than the (older, still running) process.
func TestApplyRespectsBuildInstalledMeanwhile(t *testing.T) {
	s := publish(t, 6, fakeBinary(t, testBuild(6)))
	u := updaterFor(t, s, testBuild(7))
	u.own = testBuild(5)
	if _, updated, err := u.apply(context.Background(), false); err != nil || updated || s.downloads.Load() != 0 {
		t.Errorf("updated=%v err=%v downloads=%d", updated, err, s.downloads.Load())
	}
	assertLive(t, u, 7)
}

func TestNewerForUnstampedBuild(t *testing.T) {
	m := Manifest{Build: 6, Time: "2026-01-02T03:04:05Z"}
	for _, tc := range []struct {
		time string
		want bool
	}{
		{"", true},
		{"2026-01-01T00:00:00Z", true},
		{"2026-01-02T03:04:05Z", true},
		{"2026-01-03T00:00:00Z", false}, // local commits not published yet
	} {
		if got := m.newer(Build{Time: tc.time}); got != tc.want {
			t.Errorf("newer(%q) = %v", tc.time, got)
		}
	}
}

func TestApplyFailuresKeepLiveBinary(t *testing.T) {
	good := fakeBinary(t, testBuild(6))
	broken := testBuild(6)
	broken.Time = brokenHook
	installCall := 2 // Windows moves the live binary aside first
	if runtime.GOOS != "windows" {
		installCall = 1
	}
	cases := map[string]struct {
		binary []byte
		setup  func(*server, *Updater)
		want   string
	}{
		"checksum": {good, func(s *server, _ *Updater) {
			s.edit(func(a *Asset) { a.SHA256 = strings.Repeat("0", 64) })
		}, "uyuşmuyor"},
		"truncated":            {good, func(s *server, _ *Updater) { s.asset = s.asset[:1000] }, "uyuşmuyor"},
		"oversized":            {good, func(s *server, _ *Updater) { s.asset = append(s.asset, 'x') }, "büyük"},
		"wrong build reported": {fakeBinary(t, testBuild(4)), nil, "beklenen build 6 değil"},
		"does not run":         {[]byte("not a program"), nil, "çalışmadı"},
		"main path broken":     {fakeBinary(t, broken), nil, "deneme koşusu"},
		"hostile name": {good, func(s *server, _ *Updater) {
			s.edit(func(a *Asset) { a.Name = "../../" + a.Name })
		}, "beklenmeyen dosya adı"},
		"swap fails": {good, func(_ *server, u *Updater) {
			calls := 0
			u.rename = func(from, to string) error {
				if calls++; calls == installCall {
					return errors.New("disk")
				}
				return os.Rename(from, to)
			}
		}, "yerleştirilemedi: disk"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s := publish(t, 6, tc.binary)
			u := updaterFor(t, s, testBuild(5))
			if tc.setup != nil {
				tc.setup(s, u)
			}
			_, updated, err := u.apply(context.Background(), false)
			if updated || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("updated=%v err=%v, want %q", updated, err, tc.want)
			}
			assertLive(t, u, 5)
			st := readState(u.live)
			if !strings.Contains(st.LastError, tc.want) || !st.LastSuccess.IsZero() {
				t.Errorf("state = %+v", st)
			}
		})
	}
}

func TestApplyOnlyFromLiveBinary(t *testing.T) {
	s := publish(t, 6, fakeBinary(t, testBuild(6)))
	u := updaterFor(t, s, testBuild(5))
	u.exe = filepath.Join(t.TempDir(), "ctx.exe")
	if err := os.WriteFile(u.exe, []byte("checkout"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := u.apply(context.Background(), false); !errors.Is(err, ErrNotLive) {
		t.Errorf("err = %v", err)
	}
	assertLive(t, u, 5)
	if raw, _ := os.ReadFile(u.exe); string(raw) != "checkout" {
		t.Error("the checkout's binary must not be touched")
	}
}

func TestAssetRejectsUntrustedNames(t *testing.T) {
	sum := strings.Repeat("a", 64)
	for _, name := range []string{"", "ctx", "../ctx-6-linux-amd64", "a/ctx-6-linux-amd64", `a\ctx-6-linux-amd64`,
		"ctx-5-linux-amd64", "ctx-6-linux-arm64", "ctx-6-linux-amd64.exe", "ctx-6-linux-amd64?x=1", "ctx-6-linux-amd64\n"} {
		m := Manifest{Build: 6, Files: map[string]Asset{"linux-amd64": {Name: name, SHA256: sum, Size: 1}}}
		if _, err := m.asset("linux", "amd64"); err == nil {
			t.Errorf("%q accepted", name)
		}
	}
	ok := Asset{Name: "ctx-6-linux-amd64", SHA256: sum, Size: 1}
	for _, tc := range []struct {
		edit  func(*Asset)
		valid bool
	}{
		{func(*Asset) {}, true},
		{func(a *Asset) { a.SHA256 = "abc" }, false},
		{func(a *Asset) { a.Size = 0 }, false},
		{func(a *Asset) { a.Size = maxBinarySize + 1 }, false},
	} {
		a := ok
		tc.edit(&a)
		if _, err := (Manifest{Build: 6, Files: map[string]Asset{"linux-amd64": a}}).asset("linux", "amd64"); (err == nil) != tc.valid {
			t.Errorf("%+v: err = %v", a, err)
		}
	}
	if _, err := (Manifest{Build: 6}).asset("linux", "amd64"); err == nil {
		t.Error("missing platform accepted")
	}
}

func TestParseManifestRejectsJunk(t *testing.T) {
	good := `{"build":6,"commit":"` + testCommit(6) + `","time":"2026-01-02T03:04:05Z","files":{}}`
	if _, err := parseManifest([]byte(good)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "<html>", "{}",
		strings.Replace(good, `:6,`, `:-1,`, 1),
		strings.Replace(good, testCommit(6), `\u001b[31m`, 1),
		strings.Replace(good, "2026-", "x", 1)} {
		if _, err := parseManifest([]byte(bad)); err == nil {
			t.Errorf("accepted: %s", bad)
		}
	}
}

func TestGithubOnly(t *testing.T) {
	for raw, want := range map[string]bool{
		releaseBase + "/manifest.json":                   true,
		"https://objects.githubusercontent.com/x":        true,
		"https://release-assets.githubusercontent.com/x": true,
		"http://github.com/x":                            false,
		"https://github.com:8443/x":                      false,
		"https://github.com.evil.example/x":              false,
		"https://evilgithubusercontent.com/x":            false,
		"https://github.com@evil.example/x":              false,
		"https://gist.github.com/x":                      false,
		"file:///etc/passwd":                             false,
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := githubOnly(u) == nil; got != want {
			t.Errorf("githubOnly(%s) = %v", raw, got)
		}
	}
}

func TestRedirectsFollowTheSamePolicy(t *testing.T) {
	reached := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	defer other.Close()
	s := publish(t, 6, []byte("x"))
	u := updaterFor(t, s, testBuild(5))
	s.Config.Handler = http.RedirectHandler(other.URL, http.StatusFound)
	if _, err := u.manifest(context.Background()); err == nil || reached {
		t.Errorf("redirect to a foreign host: err=%v reached=%v", err, reached)
	}
}

func TestThrottle(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		ago  time.Duration
		err  string
		want bool
	}{
		{5 * time.Hour, "", false},
		{6 * time.Hour, "", true},
		{29 * time.Minute, "x", false},
		{30 * time.Minute, "x", true},
		{-time.Hour, "", true}, // the clock went back
	} {
		if got := (State{LastAttempt: now.Add(-tc.ago), LastError: tc.err}).due(now); got != tc.want {
			t.Errorf("due(%v ago, %q) = %v", tc.ago, tc.err, got)
		}
	}
	if !(State{}).due(now) {
		t.Error("first run must be due")
	}

	s := publish(t, 6, fakeBinary(t, testBuild(6)))
	u := updaterFor(t, s, testBuild(5))
	recent := State{LastAttempt: time.Now()}
	if err := writeState(u.live, recent); err != nil {
		t.Fatal(err)
	}
	if _, updated, err := u.apply(context.Background(), true); updated || err != nil {
		t.Errorf("throttled apply: %v %v", updated, err)
	}
	if _, updated, err := u.apply(context.Background(), false); !updated || err != nil {
		t.Errorf("an explicit run ignores the throttle: %v %v", updated, err)
	}
}

func TestDisabled(t *testing.T) {
	for v, want := range map[string]bool{"": false, "0": false, "1": true, "true": true} {
		t.Setenv("CTX_NO_UPDATE", v)
		if Disabled() != want {
			t.Errorf("CTX_NO_UPDATE=%q: %v", v, !want)
		}
	}
}

// A crash between the two renames leaves only the .old file.
func TestTidyRestoresAfterCrash(t *testing.T) {
	live := filepath.Join(t.TempDir(), "ctx.exe")
	for name, text := range map[string]string{live + ".1.old": "older", live + ".2.old": "last",
		filepath.Join(filepath.Dir(live), tempPrefix+"1.exe"): "partial"} {
		if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tidy(live)
	entries, _ := os.ReadDir(filepath.Dir(live))
	if raw, _ := os.ReadFile(live); string(raw) != "last" || len(entries) != 1 {
		t.Errorf("live = %q, entries = %v", raw, entries)
	}
}

func TestLockHeldByAnotherProcessAndReleasedByItsDeath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "update.lock")
	if err := os.WriteFile(path, []byte("left behind"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], path)
	cmd.Env = append(os.Environ(), helperEnv+"=lock")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	if line, _ := bufio.NewReader(out).ReadString('\n'); !strings.HasPrefix(line, "true <nil>") {
		t.Fatalf("a leftover lock file must not block: %q", line)
	}
	if unlock, err := tryLock(path); unlock != nil || err != nil {
		t.Fatalf("lock should be busy: %v", err)
	}
	cmd.Process.Kill()
	cmd.Wait()
	unlock, err := tryLock(path)
	if unlock == nil || err != nil {
		t.Fatalf("a dead owner must not block: %v", err)
	}
	unlock()
}
