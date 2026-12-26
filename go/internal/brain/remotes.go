package brain

import (
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	scpLike   = regexp.MustCompile(`^(?:[^@/\\\s]+@)?([^:/\\\s]{2,}):(.+)$`)
	hostShape = regexp.MustCompile(`^[a-z0-9.\-]+$`)
	pathShape = regexp.MustCompile(`^[a-z0-9._~+\-]+(/[a-z0-9._~+\-]+)+$`)
)

// NormalizeRemote reduces every spelling of a remote to host/owner/repo.
// Credentials, ports, case and ".git" are dropped. A local path has no
// machine-independent identity and gives "".
func NormalizeRemote(raw string) string {
	raw = strings.TrimSpace(raw)
	var host, path string
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil {
			return ""
		}
		switch strings.ToLower(u.Scheme) {
		case "http", "https", "ssh", "git", "git+ssh", "ssh+git":
		default:
			return ""
		}
		host, path = u.Hostname(), u.Path
	} else if m := scpLike.FindStringSubmatch(raw); m != nil {
		host, path = m[1], m[2]
	} else {
		return ""
	}
	host = strings.ToLower(host)
	path = strings.TrimSuffix(strings.Trim(strings.ToLower(path), "/"), ".git")
	if !hostShape.MatchString(host) || !pathShape.MatchString(path) {
		return "" // unknown shape: never risk storing part of a credential
	}
	return host + "/" + path
}

// shareable reports whether a remote means the same thing on every computer.
// An address names one machine and must not enter the shared repository.
func shareable(remote string) bool {
	host, _, _ := strings.Cut(remote, "/")
	return net.ParseIP(host) == nil && strings.Contains(host, ".") && !strings.HasSuffix(host, ".local")
}

// gitDirOf returns the git directory for a checkout root, or "" when dir is
// not one. A worktree's or submodule's `.git` file is followed.
func gitDirOf(dir string) string {
	p := filepath.Join(dir, ".git")
	info, err := os.Stat(p)
	if err != nil {
		return ""
	}
	if info.IsDir() {
		if _, err := os.Stat(filepath.Join(p, "HEAD")); err != nil {
			return "" // an empty .git folder is not a repository
		}
		return p
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	target, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), "gitdir:")
	if !ok {
		return ""
	}
	target = filepath.FromSlash(strings.TrimSpace(target))
	if !filepath.IsAbs(target) {
		target = filepath.Join(dir, target)
	}
	return target
}

// commonGitDir is where config and info/exclude live, also for a worktree.
func commonGitDir(gitDir string) string {
	raw, err := os.ReadFile(filepath.Join(gitDir, "commondir"))
	if err != nil {
		return gitDir
	}
	common := filepath.FromSlash(strings.TrimSpace(string(raw)))
	if !filepath.IsAbs(common) {
		common = filepath.Join(gitDir, common)
	}
	return common
}

// Origin is a checkout's identity: its normalized `origin` remote, or "" when
// it has none that other computers would recognise. Other remotes (an upstream,
// a colleague's fork) say nothing about whose project this is. The config is
// read directly: this runs several times in every hook, and a git process
// costs tens of milliseconds on Windows.
func Origin(dir string) string {
	gitDir := gitDirOf(dir)
	if gitDir == "" {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(commonGitDir(gitDir), "config"))
	if err != nil {
		return ""
	}
	inOrigin := false
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			inOrigin = strings.HasPrefix(line, `[remote "origin"]`)
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if inOrigin && ok && strings.ToLower(strings.TrimSpace(key)) == "url" {
			if r := NormalizeRemote(strings.Trim(strings.TrimSpace(value), `"`)); r != "" && shareable(r) {
				return r
			}
			return ""
		}
	}
	return ""
}

// GitRoots lists the checkouts enclosing dir, innermost first. The home
// directory, temp directories and the memory repository itself are never
// projects.
func GitRoots(brainDir, dir string) []string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil
	}
	var out []string
	for {
		if gitDirOf(abs) != "" && !notAProject(brainDir, abs) {
			out = append(out, abs)
		}
		parent := filepath.Dir(abs)
		if parent == abs {
			return out
		}
		abs = parent
	}
}

func notAProject(brainDir, dir string) bool {
	if home, err := os.UserHomeDir(); err == nil && SameDir(home, dir) {
		return true
	}
	if SameDir(brainDir, dir) {
		return true
	}
	if _, inside := Within(brainDir, dir); inside {
		return true
	}
	tmp := os.TempDir()
	_, inTemp := Within(tmp, dir)
	return inTemp || SameDir(tmp, dir)
}
