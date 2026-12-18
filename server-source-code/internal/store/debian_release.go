package store

import (
	"regexp"
	"strconv"
	"strings"
)

// PatchTypeReleaseUpgrade moves a Debian host to the next release. Its run's
// package_name holds the target codename.
const PatchTypeReleaseUpgrade = "release_upgrade"

// debianReleases are the releases PatchMon can upgrade between, oldest first.
// The agent checks the host itself before changing anything.
var debianReleases = []struct {
	version  int
	codename string
}{
	{10, "buster"},
	{11, "bullseye"},
	{12, "bookworm"},
	{13, "trixie"},
}

// debianVersionRe reads os_version as the agent reports it: "12 (bookworm)".
var debianVersionRe = regexp.MustCompile(`^(\d+)(?:\.\d+)*\s*(?:\(([a-z]+)\))?`)

// DebianRelease is a host's Debian release and the one it can upgrade to.
type DebianRelease struct {
	Version     int
	Codename    string
	NextVersion int    // 0 when no upgrade is offered
	NextName    string // codename of the next release
}

// ParseDebianRelease reads a host's release from its reported OS. ok is false
// for anything but Debian.
func ParseDebianRelease(osType, osVersion string) (DebianRelease, bool) {
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(osType)), "debian") {
		return DebianRelease{}, false
	}
	m := debianVersionRe.FindStringSubmatch(strings.TrimSpace(osVersion))
	if m == nil {
		return DebianRelease{}, false
	}
	v, _ := strconv.Atoi(m[1])
	r := DebianRelease{Version: v, Codename: m[2]}
	for i, rel := range debianReleases {
		if rel.version != v {
			continue
		}
		if r.Codename == "" {
			r.Codename = rel.codename
		}
		if i+1 < len(debianReleases) {
			r.NextVersion, r.NextName = debianReleases[i+1].version, debianReleases[i+1].codename
		}
	}
	return r, true
}
