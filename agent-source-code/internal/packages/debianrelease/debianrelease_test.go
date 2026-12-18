package debianrelease

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestNext(t *testing.T) {
	cases := []struct {
		from    string
		version int
		next    string
		ok      bool
	}{
		{"buster", 11, "bullseye", true},
		{"bullseye", 12, "bookworm", true},
		{"bookworm", 13, "trixie", true},
		{"trixie", 0, "", false},
		{"jessie", 0, "", false},
		{"sid", 0, "", false},
	}
	for _, c := range cases {
		v, n, ok := Next(c.from)
		if v != c.version || n != c.next || ok != c.ok {
			t.Errorf("Next(%q) = (%d, %q, %v), want (%d, %q, %v)", c.from, v, n, ok, c.version, c.next, c.ok)
		}
	}
}

func writeRoot(t *testing.T, osRelease string, extra ...string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "etc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "etc/os-release"), []byte(osRelease), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, p := range extra {
		full := filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

const bookwormOSRelease = `PRETTY_NAME="Debian GNU/Linux 12 (bookworm)"
NAME="Debian GNU/Linux"
VERSION_ID="12"
VERSION="12 (bookworm)"
VERSION_CODENAME=bookworm
ID=debian
`

func TestDetectHostAndRefusal(t *testing.T) {
	h, err := DetectHost(writeRoot(t, bookwormOSRelease))
	if err != nil {
		t.Fatal(err)
	}
	if h.ID != "debian" || h.Codename != "bookworm" || h.Derivative != "" {
		t.Fatalf("host = %+v", h)
	}
	if r := h.Refusal("trixie"); r != "" {
		t.Errorf("plain bookworm refused: %s", r)
	}
	if r := h.Refusal("forky"); !strings.Contains(r, "one release at a time") {
		t.Errorf("skipping a release: %q", r)
	}

	pve, _ := DetectHost(writeRoot(t, bookwormOSRelease, "usr/bin/pveversion"))
	if r := pve.Refusal("trixie"); !strings.Contains(r, "Proxmox VE") {
		t.Errorf("Proxmox not refused: %q", r)
	}
	rpi, _ := DetectHost(writeRoot(t, bookwormOSRelease, "etc/rpi-issue"))
	if r := rpi.Refusal("trixie"); !strings.Contains(r, "Raspberry Pi OS") {
		t.Errorf("Raspberry Pi OS not refused: %q", r)
	}
	ubuntu, _ := DetectHost(writeRoot(t, "ID=ubuntu\nVERSION_CODENAME=noble\n"))
	if r := ubuntu.Refusal("trixie"); !strings.Contains(r, "not Debian") {
		t.Errorf("Ubuntu not refused: %q", r)
	}
	sid, _ := DetectHost(writeRoot(t, "ID=debian\nPRETTY_NAME=\"Debian GNU/Linux trixie/sid\"\n"))
	if r := sid.Refusal("trixie"); !strings.Contains(r, "unknown") {
		t.Errorf("testing/unstable not refused: %q", r)
	}
}

func TestRewriteList(t *testing.T) {
	in := `# Main archive
deb http://deb.debian.org/debian bookworm main contrib non-free non-free-firmware
deb-src http://deb.debian.org/debian bookworm main
deb http://deb.debian.org/debian bookworm-updates main
deb http://security.debian.org/debian-security bookworm-security main
deb [arch=amd64 signed-by=/usr/share/keyrings/debian.gpg] https://mirror.aarnet.edu.au/debian bookworm-backports main
# deb http://deb.debian.org/debian bookworm-proposed-updates main
deb [arch=amd64 signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/debian bookworm stable
deb https://apt.example.com/debian stable main
`
	out, sum := RewriteList("sources.list", in, "bookworm", "trixie", true)
	want := `# Main archive
deb http://deb.debian.org/debian trixie main contrib non-free non-free-firmware
deb-src http://deb.debian.org/debian trixie main
deb http://deb.debian.org/debian trixie-updates main
deb http://security.debian.org/debian-security trixie-security main
deb [arch=amd64 signed-by=/usr/share/keyrings/debian.gpg] https://mirror.aarnet.edu.au/debian trixie-backports main
# deb http://deb.debian.org/debian bookworm-proposed-updates main
# Disabled by PatchMon during the release upgrade: deb [arch=amd64 signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/debian bookworm stable
deb https://apt.example.com/debian stable main
`
	if out != want {
		t.Errorf("rewrite:\n%s\nwant:\n%s", out, want)
	}
	if sum.Switched != 5 {
		t.Errorf("switched = %d, want 5", sum.Switched)
	}
	// apt.example.com/debian serves Debian's components and is treated as a
	// mirror, but its suite is "stable", which already follows releases.
	if len(sum.ThirdParty) != 1 || !strings.Contains(sum.ThirdParty[0], "download.docker.com") {
		t.Errorf("third party = %q, want only Docker", sum.ThirdParty)
	}

	kept, _ := RewriteList("sources.list", in, "bookworm", "trixie", false)
	if !strings.Contains(kept, "\ndeb [arch=amd64 signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/debian bookworm stable\n") {
		t.Errorf("third-party entry changed when not disabling:\n%s", kept)
	}
}

func TestRewriteListOlderReleases(t *testing.T) {
	buster := "deb http://deb.debian.org/debian buster main non-free\ndeb http://security.debian.org/debian-security buster/updates main\n"
	out, _ := RewriteList("sources.list", buster, "buster", "bullseye", true)
	want := "deb http://deb.debian.org/debian bullseye main non-free\ndeb http://security.debian.org/debian-security bullseye-security main\n"
	if out != want {
		t.Errorf("buster:\n%s\nwant:\n%s", out, want)
	}

	bullseye := "deb http://deb.debian.org/debian bullseye main contrib non-free\n"
	out, _ = RewriteList("sources.list", bullseye, "bullseye", "bookworm", true)
	if out != "deb http://deb.debian.org/debian bookworm main contrib non-free non-free-firmware\n" {
		t.Errorf("bullseye to bookworm should add non-free-firmware: %q", out)
	}
}

func TestRewriteSources(t *testing.T) {
	debian := `Types: deb
URIs: http://deb.debian.org/debian
Suites: bookworm bookworm-updates
Components: main non-free-firmware
Signed-By: /usr/share/keyrings/debian-archive-keyring.gpg

# Security
Types: deb
URIs: http://deb.debian.org/debian-security
Suites: bookworm-security
Components: main non-free-firmware
Signed-By: /usr/share/keyrings/debian-archive-keyring.gpg
`
	out, sum := RewriteSources("sources.list.d/debian.sources", debian, "bookworm", "trixie", true)
	if strings.Contains(out, "bookworm") || !strings.Contains(out, "Suites: trixie trixie-updates\n") || !strings.Contains(out, "Suites: trixie-security\n") {
		t.Errorf("debian.sources:\n%s", out)
	}
	if !strings.Contains(out, "# Security\n") || sum.Switched != 2 || len(sum.ThirdParty) != 0 {
		t.Errorf("comment lost or wrong summary %+v:\n%s", sum, out)
	}

	docker := "Types: deb\nURIs: https://download.docker.com/linux/debian\nSuites: bookworm\nComponents: stable\nSigned-By: /etc/apt/keyrings/docker.asc\n"
	out, sum = RewriteSources("sources.list.d/docker.sources", docker, "bookworm", "trixie", true)
	if !strings.Contains(out, "Suites: bookworm\n") || !strings.Contains(out, "Enabled: no\n") || len(sum.ThirdParty) != 1 {
		t.Errorf("docker.sources should be disabled, not switched:\n%s", out)
	}
	out, _ = RewriteSources("sources.list.d/docker.sources", docker, "bookworm", "trixie", false)
	if out != docker {
		t.Errorf("docker.sources changed when not disabling:\n%s", out)
	}

	disabled := "Enabled: no\nTypes: deb\nURIs: https://download.docker.com/linux/debian\nSuites: bookworm\nComponents: stable\n"
	if _, sum := RewriteSources("x.sources", disabled, "bookworm", "trixie", true); len(sum.ThirdParty) != 0 {
		t.Errorf("an already disabled stanza was reported: %v", sum.ThirdParty)
	}
}

func TestPlanSources(t *testing.T) {
	apt := t.TempDir()
	if err := os.MkdirAll(filepath.Join(apt, "sources.list.d"), 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"sources.list":                 "deb http://deb.debian.org/debian bookworm main\n",
		"sources.list.d/docker.list":   "deb https://download.docker.com/linux/debian bookworm stable\n",
		"sources.list.d/notes.txt":     "ignored\n",
		"sources.list.d/extra.sources": "Types: deb\nURIs: http://deb.debian.org/debian\nSuites: bookworm-backports\nComponents: main\n",
	}
	for rel, c := range files {
		if err := os.WriteFile(filepath.Join(apt, rel), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	p, err := PlanSources(apt, "bookworm", "trixie")
	if err != nil {
		t.Fatal(err)
	}
	if p.Summary.Switched != 2 || len(p.Summary.ThirdParty) != 1 {
		t.Fatalf("summary = %+v", p.Summary)
	}
	if len(p.During) != 3 {
		t.Fatalf("planned %d files, want 3 (notes.txt is not a sources file)", len(p.During))
	}
	docker := filepath.Join(apt, "sources.list.d/docker.list")
	if !strings.HasPrefix(p.During[docker], disabledPrefix) || p.After[docker] != files["sources.list.d/docker.list"] {
		t.Errorf("docker: during %q after %q", p.During[docker], p.After[docker])
	}

	stage := t.TempDir()
	if err := StageForSimulation(apt, stage, p.During); err != nil {
		t.Fatal(err)
	}
	staged, _ := os.ReadFile(filepath.Join(stage, "sources.list"))
	if string(staged) != "deb http://deb.debian.org/debian trixie main\n" {
		t.Errorf("staged sources.list = %q", staged)
	}
	if _, err := os.Stat(filepath.Join(stage, "lists", "partial")); err != nil {
		t.Errorf("apt needs lists/partial: %v", err)
	}
	opts := SimulationAptOptions(stage)
	if !slices.Contains(opts, "Dir::State::Lists="+filepath.Join(stage, "lists")) {
		t.Errorf("options = %q", opts)
	}

	backup := t.TempDir()
	if err := Backup(apt, backup, p.Original); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(backup, "sources.list.d/docker.list")); string(b) != files["sources.list.d/docker.list"] {
		t.Errorf("backup = %q", b)
	}

	if err := Write(p.During); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(apt, "sources.list")); string(b) != "deb http://deb.debian.org/debian trixie main\n" {
		t.Errorf("written sources.list = %q", b)
	}
	if _, err := PlanSources(apt, "bookworm", "trixie"); !errors.Is(err, ErrNothingToSwitch) {
		t.Errorf("already switched: err = %v", err)
	}
}
