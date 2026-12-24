//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

package cli

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// Yeni hedefte umask uygulanır (0644 zorlanmaz); mevcut hedefte kendi izni
// korunur.
func TestWriteFileAtomicRespectsUmask(t *testing.T) {
	dir := t.TempDir()
	old := syscall.Umask(0o077)
	defer syscall.Umask(old)

	fresh := filepath.Join(dir, "yeni.md")
	if err := writeFileAtomic(fresh, []byte("a\n")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(fresh)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("umask 077 altında yeni dosya 0600 olmalı, %v", perm)
	}

	existing := filepath.Join(dir, "mevcut.md")
	writeFile(t, existing, "eski\n")
	if err := os.Chmod(existing, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(existing, []byte("yeni\n")); err != nil {
		t.Fatal(err)
	}
	info2, err := os.Stat(existing)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info2.Mode().Perm(); perm != 0o640 {
		t.Errorf("mevcut dosyanın izni 0640 korunmalı, %v", perm)
	}
	noTempLeftovers(t, dir)
}

// finalModeForNew: yeni hedef umask uygulanmış 0666 alır (umask 077 -> 0600,
// 022 -> 0644); /proc okunamazsa güvenli 0600'a düşer.
func TestFinalModeForNew(t *testing.T) {
	for _, tc := range []struct {
		name  string
		umask int
		want  os.FileMode
	}{
		{"umask-077", 0o077, 0o600},
		{"umask-022", 0o022, 0o644},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old := syscall.Umask(tc.umask)
			defer syscall.Umask(old)
			if got := finalModeForNew(); got != tc.want {
				t.Errorf("finalModeForNew = %o, beklenen %o", got, tc.want)
			}
		})
	}
	t.Run("proc-yok-guvenli-0600", func(t *testing.T) {
		orig := readProcStatus
		t.Cleanup(func() { readProcStatus = orig })
		readProcStatus = func() ([]byte, error) { return nil, os.ErrNotExist }
		if got := finalModeForNew(); got != 0o600 {
			t.Errorf("/proc yokken finalModeForNew = %o, 0600 beklenir", got)
		}
	})
	t.Run("proc-bozuk-guvenli-0600", func(t *testing.T) {
		orig := readProcStatus
		t.Cleanup(func() { readProcStatus = orig })
		readProcStatus = func() ([]byte, error) { return []byte("Umask:	zz\n"), nil }
		if got := finalModeForNew(); got != 0o600 {
			t.Errorf("bozuk /proc'ta finalModeForNew = %o, 0600 beklenir", got)
		}
	})
}

// Yeni hedef yarışı: temp oluşturulduktan sonra hedef dışarıdan beliriyorsa
// final izin hedefin o anki izni olur; geniş izinli temp hedefin üzerine
// konmaz.
func TestWriteFileAtomicNewTargetRaceMatchesExistingMode(t *testing.T) {
	dir := t.TempDir()
	old := syscall.Umask(0o077)
	defer syscall.Umask(old)
	target := filepath.Join(dir, "AGENTS.md")
	orig := atomicBeforeRename
	t.Cleanup(func() { atomicBeforeRename = orig })
	atomicBeforeRename = func(tmp, path string) {
		if err := os.WriteFile(path, []byte("disaridan\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0o640); err != nil {
			t.Fatal(err)
		}
	}
	if err := writeFileAtomic(target, []byte("yeni\n")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o640 {
		t.Errorf("yarışta final izin %o, hedefin izni 0640 olmalı", got)
	}
	if got := readFile(t, target); got != "yeni\n" {
		t.Errorf("içerik = %q", got)
	}
	noTempLeftovers(t, dir)
}

// Geçici dosya umask 000'da bile 0600 açılır; içerik asla dünya-okunur bir
// geçici dosyada beklemez.
func TestCreateAtomicTempMode(t *testing.T) {
	dir := t.TempDir()
	old := syscall.Umask(0o000)
	defer syscall.Umask(old)
	f, name, err := createAtomicTemp(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(name)
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("geçici dosya izni %o, 0600 beklenir", perm)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// Mevcut 0600 ve 0640 hedeflerde atomik yazım sonrası izin korunur.
func TestWriteFileAtomicPreservesModes(t *testing.T) {
	dir := t.TempDir()
	for _, perm := range []os.FileMode{0o600, 0o640} {
		path := filepath.Join(dir, "hedef-"+perm.String()+".md")
		writeFile(t, path, "eski\n")
		if err := os.Chmod(path, perm); err != nil {
			t.Fatal(err)
		}
		if err := writeFileAtomic(path, []byte("yeni\n")); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != perm {
			t.Errorf("hedef izni %o, beklenen %o", got, perm)
		}
	}
	noTempLeftovers(t, dir)
}
