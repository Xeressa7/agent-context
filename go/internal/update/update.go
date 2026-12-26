package update

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	releaseBase     = "https://github.com/Xeressa7/agent-context/releases/download/latest-build"
	maxManifestSize = 64 << 10
	maxBinarySize   = 64 << 20
	manifestTimeout = 30 * time.Second
	runTimeout      = 10 * time.Minute
)

// ErrNotLive means the running binary is not the live install; it must not
// replace anything (it is usually a checkout's own build).
var ErrNotLive = errors.New("bu ctx canlı kurulumdan çalışmıyor — canlı kurulum: ctx install")

// Updater's fields are unexported on purpose: only this package's tests can
// point it at another server; no env var or config file can.
type Updater struct {
	base   string
	allow  func(*url.URL) error
	client *http.Client
	live   string // live binary path
	exe    string // running executable
	own    Build
	now    func() time.Time
	rename func(from, to string) error
}

func newUpdater() *Updater {
	exe, _ := os.Executable()
	return &Updater{
		base: releaseBase, allow: githubOnly, client: &http.Client{},
		live: LiveBinary(), exe: exe, own: Current(),
		now: time.Now, rename: renameRetry,
	}
}

// githubOnly is the policy for the first request and for every redirect.
func githubOnly(u *url.URL) error {
	host := strings.ToLower(u.Hostname())
	if u.Scheme != "https" || (u.Port() != "" && u.Port() != "443") ||
		(host != "github.com" && !strings.HasSuffix(host, ".githubusercontent.com")) {
		return fmt.Errorf("izin verilmeyen adres: %s://%s", u.Scheme, u.Host)
	}
	return nil
}

// Disabled reports the CTX_NO_UPDATE switch.
func Disabled() bool {
	v := os.Getenv("CTX_NO_UPDATE")
	return v != "" && v != "0"
}

// get streams a release file into w and fails when it exceeds limit bytes.
func (u *Updater) get(ctx context.Context, name string, limit int64, w io.Writer) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.base+"/"+name, nil)
	if err != nil {
		return 0, err
	}
	if err := u.allow(req.URL); err != nil {
		return 0, err
	}
	client := *u.client
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("çok fazla yönlendirme")
		}
		return u.allow(req.URL)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("%s indirilemedi: HTTP %d", name, resp.StatusCode)
	}
	n, err := io.Copy(w, io.LimitReader(resp.Body, limit+1))
	if err == nil && n > limit {
		err = fmt.Errorf("%s beklenenden büyük", name)
	}
	return n, err
}

func (u *Updater) manifest(ctx context.Context) (Manifest, error) {
	ctx, cancel := context.WithTimeout(ctx, manifestTimeout)
	defer cancel()
	var buf bytes.Buffer
	if _, err := u.get(ctx, "manifest.json", maxManifestSize, &buf); err != nil {
		return Manifest{}, err
	}
	return parseManifest(buf.Bytes())
}

// download fetches the asset next to the live binary and verifies its bytes.
func (u *Updater) download(ctx context.Context, a Asset) (string, error) {
	return writeTemp(u.live, func(w io.Writer) error {
		sum := sha256.New()
		n, err := u.get(ctx, a.Name, a.Size, io.MultiWriter(w, sum))
		if err == nil && (n != a.Size || hex.EncodeToString(sum.Sum(nil)) != a.SHA256) {
			err = errors.New("indirilen dosya manifestle uyuşmuyor")
		}
		return err
	})
}

// run performs one update; the lock must be held. It returns the build that is
// live afterwards and whether it was just installed.
func (u *Updater) run(ctx context.Context) (Build, bool, error) {
	m, err := u.manifest(ctx)
	if err != nil {
		return u.own, false, err
	}
	if !m.newer(u.own) {
		return u.own, false, nil
	}
	// Another process may have updated the file since this one started.
	if live, err := Probe(ctx, u.live); err == nil && !m.newer(live) {
		return live, false, nil
	}
	a, err := m.asset(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return u.own, false, err
	}
	tmp, err := u.download(ctx, a)
	if err != nil {
		return u.own, false, err
	}
	defer os.Remove(tmp)
	got, err := Probe(ctx, tmp)
	if err != nil {
		return u.own, false, err
	}
	if got.Number != m.Build || got.Commit != m.Commit {
		return u.own, false, fmt.Errorf("indirilen binary beklenen build %d değil: %s", m.Build, got)
	}
	if err := smoke(ctx, tmp); err != nil {
		return u.own, false, err
	}
	if err := swap(tmp, u.live, u.rename); err != nil {
		return u.own, false, err
	}
	refreshLauncher(ctx, u.live)
	return got, true, nil
}

// refreshLauncher lets the new binary write its own version of the launcher.
// The update is complete without it: any older launcher starts any binary.
func refreshLauncher(ctx context.Context, live string) {
	if runtime.GOOS != "windows" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, live, "install")
	hideWindow(cmd)
	_ = cmd.Run()
}

// apply is run plus locking, the throttle and the state file.
func (u *Updater) apply(ctx context.Context, throttled bool) (Build, bool, error) {
	if !u.isLive() {
		return u.own, false, ErrNotLive
	}
	// The frequent case ends here, before the lock.
	if throttled && !readState(u.live).due(u.now()) {
		return u.own, false, nil
	}
	unlock, err := lockLive(u.live)
	if err != nil {
		return u.own, false, err
	}
	defer unlock()
	state := readState(u.live) // again: another process may have just finished
	if throttled && !state.due(u.now()) {
		return u.own, false, nil
	}
	tidy(u.live)
	// Recorded before the work: a run that gets killed still counts as failed.
	state.LastAttempt, state.LastError = u.now().UTC(), "güncelleme yarıda kaldı"
	if err := writeState(u.live, state); err != nil && throttled {
		// Without this record every trigger would download again.
		return u.own, false, err
	}
	ctx, cancel := context.WithTimeout(ctx, runTimeout)
	defer cancel()
	b, updated, err := u.run(ctx)
	if err != nil {
		state.LastError = err.Error()
	} else {
		state.LastSuccess, state.LastError = u.now().UTC(), ""
	}
	_ = writeState(u.live, state) // bookkeeping; the update itself is decided
	return b, updated, err
}

// isLive reports whether the live binary is the one running, after repairing
// an update that was cut short.
func (u *Updater) isLive() bool {
	if u.live == "" {
		return false
	}
	restore(u.live)
	return sameFile(u.exe, u.live)
}

// Run updates the live binary now, ignoring the throttle.
func Run(ctx context.Context) (Build, bool, error) {
	return newUpdater().apply(ctx, false)
}

// Check reads the published manifest and changes nothing.
func Check(ctx context.Context) (published Build, newer bool, err error) {
	u := newUpdater()
	m, err := u.manifest(ctx)
	if err != nil {
		return Build{}, false, err
	}
	return Build{Number: m.Build, Commit: m.Commit, Time: m.Time}, m.newer(u.own), nil
}

// Maybe updates the live binary if a check is due. It blocks while it works,
// so it belongs in a background process. It is silent: failures only reach the
// state file, which `ctx doctor` reports.
func Maybe(ctx context.Context) {
	if !Disabled() {
		_, _, _ = newUpdater().apply(ctx, true)
	}
}

// MaybeDetached is Maybe in a separate process, for callers that must return
// at once. Unless a check is due it only reads the state file.
func MaybeDetached() { newUpdater().maybeDetached() }

func (u *Updater) maybeDetached() {
	if !u.isLive() || Disabled() || !readState(u.live).due(u.now()) {
		return
	}
	cmd := exec.Command(u.live, "self-update", "--background")
	cmd.Dir = filepath.Dir(u.live) // do not pin the caller's project dir
	detach(cmd)
	if cmd.Start() == nil {
		_ = cmd.Process.Release()
	}
}

// Detach lets a command outlive this process, without a window.
func Detach(cmd *exec.Cmd) { detach(cmd) }

// TryLock takes a lock the kernel drops with its owner; a nil unlock means
// somebody else holds it.
func TryLock(path string) (unlock func(), err error) { return tryLock(path) }
