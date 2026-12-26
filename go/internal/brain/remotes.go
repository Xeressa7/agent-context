package brain

import (
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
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

// recordable drops remotes that address one machine rather than a hosting
// service; they match locally but must not enter the shared repository.
func recordable(remotes []string) []string {
	var out []string
	for _, r := range remotes {
		host, _, _ := strings.Cut(r, "/")
		if net.ParseIP(host) == nil && strings.Contains(host, ".") && !strings.HasSuffix(host, ".local") {
			out = append(out, r)
		}
	}
	return out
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

// remoteMap reads a checkout's remotes, name to normalized URL. The config is
// read directly: this runs several times in every hook, and a git process
// costs tens of milliseconds on Windows.
func remoteMap(dir string) map[string]string {
	out := map[string]string{}
	gitDir := gitDirOf(dir)
	if gitDir == "" {
		return out
	}
	raw, err := os.ReadFile(filepath.Join(commonGitDir(gitDir), "config"))
	if err != nil {
		return out
	}
	name := ""
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			name = ""
			if rest, ok := strings.CutPrefix(line, `[remote "`); ok {
				name, _, _ = strings.Cut(rest, `"`)
			}
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if name == "" || !ok || strings.ToLower(strings.TrimSpace(key)) != "url" {
			continue
		}
		if r := NormalizeRemote(strings.Trim(strings.TrimSpace(value), `"`)); r != "" {
			out[name] = r
		}
	}
	return out
}

// Remotes lists a checkout's distinct normalized remotes.
func Remotes(dir string) []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range remoteMap(dir) {
		if !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	sort.Strings(out)
	return out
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
