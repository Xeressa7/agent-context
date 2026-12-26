package update

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"
)

// Asset is one platform's binary in the published build.
type Asset struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// Manifest describes the published build; scripts/release.py writes it.
type Manifest struct {
	Build  int              `json:"build"`
	Commit string           `json:"commit"`
	Time   string           `json:"time"`
	Files  map[string]Asset `json:"files"`
}

var (
	commitRE = regexp.MustCompile(`^[0-9a-f]{40}$`)
	sha256RE = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func parseManifest(raw []byte) (Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return Manifest{}, fmt.Errorf("manifest okunamadı: %w", err)
	}
	if m.Build <= 0 || !commitRE.MatchString(m.Commit) {
		return Manifest{}, errors.New("manifest geçersiz")
	}
	if _, err := time.Parse(time.RFC3339, m.Time); err != nil {
		return Manifest{}, errors.New("manifest geçersiz: zaman")
	}
	return m, nil
}

// asset returns this platform's file. The name is remote input that ends up in
// a URL, so only the exact expected name is accepted.
func (m Manifest) asset(goos, goarch string) (Asset, error) {
	a, ok := m.Files[goos+"-"+goarch]
	if !ok {
		return Asset{}, fmt.Errorf("bu platform için derleme yok: %s-%s", goos, goarch)
	}
	want := fmt.Sprintf("%s-%d-%s-%s%s", BinaryName, m.Build, goos, goarch, exeSuffix(goos))
	if a.Name != want {
		return Asset{}, fmt.Errorf("beklenmeyen dosya adı: %q", a.Name)
	}
	if !sha256RE.MatchString(a.SHA256) || a.Size <= 0 || a.Size > maxBinarySize {
		return Asset{}, errors.New("manifest geçersiz: özet ya da boyut")
	}
	return a, nil
}

// newer is the forward-only rule. An unstamped build has no number; it moves
// unless its own commit is later than the published one.
func (m Manifest) newer(own Build) bool {
	if own.Number > 0 {
		return m.Build > own.Number
	}
	ownTime, err := time.Parse(time.RFC3339, own.Time)
	if err != nil {
		return true
	}
	published, err := time.Parse(time.RFC3339, m.Time)
	return err == nil && !ownTime.After(published)
}
