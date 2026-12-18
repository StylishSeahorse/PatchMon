package handler

import (
	"strings"
	"testing"

	"github.com/PatchMon/PatchMon/server-source-code/internal/models"
)

func TestReleaseUpgradeRequestError(t *testing.T) {
	bookworm := &models.Host{OSType: "Debian GNU/Linux", OSVersion: "12 (bookworm)"}
	cases := []struct {
		name            string
		host            *models.Host
		target          string
		dryRun, pending bool
		want            string // "" for allowed
	}{
		{"next release, dry run", bookworm, "trixie", true, false, ""},
		{"skipping a release", &models.Host{OSType: "Debian GNU/Linux", OSVersion: "11 (bullseye)"}, "trixie", true, false, "one release at a time"},
		{"already newest", &models.Host{OSType: "Debian GNU/Linux", OSVersion: "13 (trixie)"}, "forky", true, false, "no newer release"},
		{"not Debian", &models.Host{OSType: "Ubuntu", OSVersion: "24.04 LTS"}, "trixie", true, false, "only available for Debian"},
		{"Windows", &models.Host{OSType: "Windows", OSVersion: "11"}, "trixie", true, false, "only available for Debian"},
		{"without a dry run", bookworm, "trixie", false, false, "starts with its checks and dry run"},
		{"submitted for approval", bookworm, "trixie", true, true, "starts with its checks and dry run"},
	}
	for _, c := range cases {
		e := releaseUpgradeRequestError(c.host, c.target, c.dryRun, c.pending)
		switch {
		case c.want == "" && e != nil:
			t.Errorf("%s: refused: %v", c.name, e.Body)
		case c.want != "" && (e == nil || !strings.Contains(e.Body["error"].(string), c.want)):
			t.Errorf("%s: got %v, want error containing %q", c.name, e, c.want)
		}
	}
}
