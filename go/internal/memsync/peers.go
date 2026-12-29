package memsync

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Xeressa7/agent-context/go/internal/brain"
)

// Peer is another computer that saves into this memory.
type Peer struct {
	Host  string
	Last  time.Time
	Roots []string // memory roots it changed in the day before that
}

// Peers reads from the commits when each other computer last saved, newest first.
func (r *Repo) Peers() (peers []Peer) {
	log := r.value("log", "--no-merges", "--since=60.days", "--grep=^sync: ", "--format=%x1e%at %s", "--name-only")
	for _, commit := range strings.Split(log, "\x1e") {
		lines := strings.Split(strings.TrimSpace(commit), "\n")
		f := strings.Fields(lines[0])
		if len(f) < 3 || strings.EqualFold(f[2], r.Host) {
			continue
		}
		unix, _ := strconv.ParseInt(f[0], 10, 64)
		i := slices.IndexFunc(peers, func(p Peer) bool { return strings.EqualFold(p.Host, f[2]) })
		if i < 0 {
			i = len(peers)
			peers = append(peers, Peer{Host: f[2], Last: time.Unix(unix, 0)})
		}
		for _, path := range lines[1:] {
			root := brain.MemoryRoot(path)
			if path != "" && peers[i].Last.Unix()-unix < 24*60*60 && !slices.Contains(peers[i].Roots, root) {
				peers[i].Roots = append(peers[i].Roots, root)
			}
		}
	}
	return peers
}
