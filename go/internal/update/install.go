package update

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"time"
)

const (
	tempPrefix = ".ctx-new-"
	oldSuffix  = ".old"
)

// ErrBusy means another process is updating the live binary.
var ErrBusy = errors.New("başka bir ctx güncellemesi sürüyor")

// lockLive creates the live dir and takes the update lock.
func lockLive(live string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(live), 0o755); err != nil {
		return nil, err
	}
	unlock, err := tryLock(filepath.Join(filepath.Dir(filepath.Dir(live)), "update.lock"))
	if err != nil {
		return nil, fmt.Errorf("güncelleme kilidi: %w", err)
	}
	if unlock == nil {
		return nil, ErrBusy
	}
	return unlock, nil
}

// restore puts the previous binary back if an update died between its two
// renames. It costs one stat when nothing is wrong.
func restore(live string) {
	if _, err := os.Stat(live); !errors.Is(err, fs.ErrNotExist) || len(oldBinaries(live)) == 0 {
		return
	}
	if unlock, err := lockLive(live); err == nil { // busy: a swap is in progress
		tidy(live)
		unlock()
	}
}

func oldBinaries(live string) []string {
	olds, _ := filepath.Glob(live + ".*" + oldSuffix)
	return olds
}

// tidy removes leftovers of earlier runs, after putting the previous binary
// back if there is no live one; the lock must be held.
func tidy(live string) {
	olds := oldBinaries(live)
	if _, err := os.Stat(live); errors.Is(err, fs.ErrNotExist) && len(olds) > 0 {
		last := olds[len(olds)-1] // names end in a timestamp, Glob sorts
		if renameRetry(last, live) == nil {
			olds = olds[:len(olds)-1]
		}
	}
	temps, _ := filepath.Glob(filepath.Join(filepath.Dir(live), tempPrefix+"*"))
	for _, p := range append(olds, temps...) {
		_ = os.Remove(p) // fails on Windows while still running; next run retries
	}
}

// writeTemp creates an executable temp file next to the live binary, has fill
// write it, and returns its path. On error nothing is left behind.
func writeTemp(live string, fill func(io.Writer) error) (path string, err error) {
	f, err := os.CreateTemp(filepath.Dir(live), tempPrefix+"*"+filepath.Ext(live))
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			os.Remove(f.Name())
		}
	}()
	if err = fill(f); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return "", err
	}
	return f.Name(), os.Chmod(f.Name(), 0o755)
}

// swap puts tmp in the live binary's place: one atomic rename, except that
// Windows can rename a running executable but not overwrite it. There the
// current one steps aside first and comes back if the second rename fails.
func swap(tmp, live string, rename func(from, to string) error) error {
	if runtime.GOOS != "windows" {
		if err := rename(tmp, live); err != nil {
			return fmt.Errorf("yeni binary yerleştirilemedi: %w", err)
		}
		return nil
	}
	old := live + "." + strconv.FormatInt(time.Now().UnixNano(), 10) + oldSuffix
	err := rename(live, old)
	hadLive := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := rename(tmp, live); err != nil {
		if hadLive {
			if back := rename(old, live); back != nil {
				return fmt.Errorf("yeni binary yerleştirilemedi, eskisi de geri alınamadı (%s): %w", old, errors.Join(err, back))
			}
		}
		return fmt.Errorf("yeni binary yerleştirilemedi: %w", err)
	}
	if hadLive {
		_ = os.Remove(old) // see tidy
	}
	return nil
}

// renameRetry rides out the moments a virus scanner holds a new file open.
func renameRetry(from, to string) (err error) {
	for i := 0; i < 10; i++ {
		if err = os.Rename(from, to); err == nil || errors.Is(err, fs.ErrNotExist) {
			return err
		}
		time.Sleep(50 * time.Millisecond)
	}
	return err
}

// Install copies the running executable into the live dir and writes the
// launcher. installed is false when the running executable already is the live
// binary; then only the launcher is refreshed.
func Install() (live string, installed bool, err error) {
	exe, err := os.Executable()
	if err != nil {
		return "", false, err
	}
	live = LiveBinary()
	if live == "" {
		return "", false, errors.New("ev dizini bulunamadı")
	}
	if sameFile(exe, live) {
		return live, false, writeLauncher(live)
	}
	if err := installFrom(exe, live); err != nil {
		return live, false, err
	}
	return live, true, writeLauncher(live)
}

func installFrom(exe, live string) error {
	unlock, err := lockLive(live)
	if err != nil {
		return err
	}
	defer unlock()
	tidy(live)
	src, err := os.Open(exe)
	if err != nil {
		return err
	}
	defer src.Close()
	tmp, err := writeTemp(live, func(w io.Writer) error {
		_, err := io.Copy(w, src)
		return err
	})
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	return swap(tmp, live, renameRetry)
}

// launcher is what hooks call on Windows, where replacing the binary takes two
// renames. If an update dies in between, the previous binary runs from its .old
// file and its update check puts it back (see restore).
const launcher = `#!/bin/sh
# Written by "ctx install".
EXE="${0%[/\\]*}/ctx.exe"
if [ ! -f "$EXE" ]; then
  for OLD in "$EXE".*.old; do EXE=$OLD; done
fi
exec "$EXE" "$@"
`

// writeLauncher needs no lock: the content is fixed and the rename atomic.
func writeLauncher(live string) error {
	if runtime.GOOS != "windows" {
		return nil
	}
	path := liveCommand(live)
	if raw, err := os.ReadFile(path); err == nil && string(raw) == launcher {
		return nil
	}
	tmp, err := writeTemp(live, func(w io.Writer) error {
		_, err := io.WriteString(w, launcher)
		return err
	})
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	return renameRetry(tmp, path)
}
