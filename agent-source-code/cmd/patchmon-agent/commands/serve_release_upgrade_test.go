package commands

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/sirupsen/logrus"
)

// releaseFixture is a fake Debian root with APT sources and a scripted runner.
type releaseFixture struct {
	t      *testing.T
	root   string
	apt    string
	calls  []string
	notes  []string
	outs   map[string]string // command prefix -> output
	errs   map[string]error  // command prefix -> error
	staged string            // simulation dir seen by apt
}

const (
	fixtureSources = "deb http://deb.debian.org/debian bookworm main\ndeb http://security.debian.org/debian-security bookworm-security main\n"
	fixtureDocker  = "deb https://download.docker.com/linux/debian bookworm stable\n"
)

func newReleaseFixture(t *testing.T, extra ...string) *releaseFixture {
	t.Helper()
	prevLogger := logger
	logger = logrus.New()
	logger.SetOutput(io.Discard)
	t.Cleanup(func() { logger = prevLogger })
	prevFree := freeSpace
	freeSpace = func(string) (uint64, error) { return 50 << 30, nil }
	t.Cleanup(func() { freeSpace = prevFree })

	root := t.TempDir()
	files := map[string]string{
		"etc/os-release":                     "ID=debian\nVERSION_CODENAME=bookworm\n",
		"etc/apt/sources.list":               fixtureSources,
		"etc/apt/sources.list.d/docker.list": fixtureDocker,
	}
	for _, e := range extra {
		files[e] = ""
	}
	for rel, c := range files {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return &releaseFixture{t: t, root: root, apt: filepath.Join(root, "etc/apt"), outs: map[string]string{}, errs: map[string]error{}}
}

func (f *releaseFixture) run(_ context.Context, name string, args ...string) (string, error) {
	var plain []string
	for i := 0; i < len(args); i++ {
		if args[i] == "-o" {
			if v := args[i+1]; strings.HasPrefix(v, "Dir::State::Lists=") {
				f.staged = filepath.Dir(strings.TrimPrefix(v, "Dir::State::Lists="))
			}
			i++
			continue
		}
		plain = append(plain, args[i])
	}
	cmd := strings.Join(append([]string{name}, plain...), " ")
	f.calls = append(f.calls, cmd)
	for prefix, err := range f.errs {
		if strings.HasPrefix(cmd, prefix) {
			return "", err
		}
	}
	return f.outs[cmd], nil
}

func (f *releaseFixture) note(s string) { f.notes = append(f.notes, s) }

func (f *releaseFixture) steps(ctx context.Context, dryRun bool) error {
	return releaseUpgradeSteps(ctx, context.Background(), f.run, f.note, f.root, f.apt, "trixie", dryRun)
}

func (f *releaseFixture) read(rel string) string {
	b, err := os.ReadFile(filepath.Join(f.root, rel))
	if err != nil {
		f.t.Fatal(err)
	}
	return string(b)
}

func TestReleaseUpgradeRefusesBeforeChangingAnything(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*releaseFixture)
		want  string
	}{
		{"proxmox", func(f *releaseFixture) {
			_ = os.WriteFile(filepath.Join(f.root, "etc/pve"), nil, 0o644)
		}, "Proxmox VE"},
		{"broken dpkg", func(f *releaseFixture) {
			f.outs["dpkg --audit"] = "The following packages are only half configured"
		}, "half-installed or broken"},
		{"held packages", func(f *releaseFixture) {
			f.outs["apt-mark showhold"] = "linux-image-amd64\nnginx\n"
		}, "linux-image-amd64, nginx"},
		{"low disk", func(_ *releaseFixture) {
			freeSpace = func(string) (uint64, error) { return 1 << 20, nil }
		}, "not enough free space"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newReleaseFixture(t)
			c.setup(f)
			err := f.steps(context.Background(), false)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want it to mention %q", err, c.want)
			}
			if slices.ContainsFunc(f.calls, func(c string) bool { return strings.HasPrefix(c, "apt-get") }) {
				t.Errorf("ran apt after refusing: %q", f.calls)
			}
			if f.read("etc/apt/sources.list") != fixtureSources {
				t.Error("sources changed after refusing")
			}
		})
	}
}

func TestReleaseUpgradeDryRunChangesNothing(t *testing.T) {
	f := newReleaseFixture(t)
	if err := f.steps(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	want := []string{"dpkg --audit", "apt-mark showhold", "apt-get update", "apt-get -s full-upgrade"}
	if !slices.Equal(f.calls, want) {
		t.Fatalf("calls = %q, want %q", f.calls, want)
	}
	if f.read("etc/apt/sources.list") != fixtureSources || f.read("etc/apt/sources.list.d/docker.list") != fixtureDocker {
		t.Error("dry run changed the real sources")
	}
	if f.staged == "" {
		t.Fatal("apt was not pointed at staged sources")
	}
	if _, err := os.Stat(f.staged); !os.IsNotExist(err) {
		t.Errorf("staged sources left behind at %s", f.staged)
	}
	if !slices.ContainsFunc(f.notes, func(n string) bool { return strings.Contains(n, "download.docker.com") }) {
		t.Errorf("third-party repository not reported: %q", f.notes)
	}
}

func TestReleaseUpgradeSuccess(t *testing.T) {
	f := newReleaseFixture(t)
	if err := f.steps(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"dpkg --audit", "apt-mark showhold",
		"apt-get update", "apt-get -y full-upgrade",
		"apt-get update", "apt-get -y upgrade --without-new-pkgs", "apt-get -y full-upgrade",
		"apt-get update",
	}
	if !slices.Equal(f.calls, want) {
		t.Fatalf("calls\n got %q\nwant %q", f.calls, want)
	}
	if got := f.read("etc/apt/sources.list"); got != "deb http://deb.debian.org/debian trixie main\ndeb http://security.debian.org/debian-security trixie-security main\n" {
		t.Errorf("sources.list = %q", got)
	}
	if got := f.read("etc/apt/sources.list.d/docker.list"); got != fixtureDocker {
		t.Errorf("Docker repository not restored unchanged: %q", got)
	}
	backups, _ := filepath.Glob(filepath.Join(f.root, "var/backups/patchmon/apt-sources-bookworm-*/sources.list"))
	if len(backups) != 1 {
		t.Fatalf("backups = %q", backups)
	}
	if b, _ := os.ReadFile(backups[0]); string(b) != fixtureSources {
		t.Errorf("backup = %q", b)
	}
}

func TestReleaseUpgradeRestoresSourcesWhenNewReleaseUnreachable(t *testing.T) {
	f := newReleaseFixture(t)
	calls := 0
	run := func(ctx context.Context, name string, args ...string) (string, error) {
		out, err := f.run(ctx, name, args...)
		if name == "apt-get" && slices.Equal(args, []string{"update"}) {
			calls++
			if calls == 2 {
				return "", errors.New("Release file not found")
			}
		}
		return out, err
	}
	err := releaseUpgradeSteps(context.Background(), context.Background(), run, f.note, f.root, f.apt, "trixie", false)
	if err == nil || !strings.Contains(err.Error(), "nothing was upgraded") {
		t.Fatalf("err = %v", err)
	}
	if f.read("etc/apt/sources.list") != fixtureSources || f.read("etc/apt/sources.list.d/docker.list") != fixtureDocker {
		t.Error("original sources not restored")
	}
	if slices.ContainsFunc(f.calls, func(c string) bool { return strings.Contains(c, "--without-new-pkgs") }) {
		t.Errorf("upgraded after the new release could not be read: %q", f.calls)
	}
}

func TestReleaseUpgradeFailureMidwayKeepsNewSources(t *testing.T) {
	f := newReleaseFixture(t)
	f.errs["apt-get -y upgrade --without-new-pkgs"] = errors.New("dpkg returned an error code (1)")
	err := f.steps(context.Background(), false)
	if err == nil || !strings.Contains(err.Error(), "minimal upgrade step failed") {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(f.read("etc/apt/sources.list"), "trixie") {
		t.Error("sources should stay on the new release so the upgrade can be finished")
	}
	if f.read("etc/apt/sources.list.d/docker.list") != fixtureDocker {
		t.Error("third-party repository not turned back on")
	}
	if !slices.ContainsFunc(f.notes, func(n string) bool { return strings.Contains(n, "apt-get -f install") }) {
		t.Errorf("no recovery advice: %q", f.notes)
	}
}

func TestReleaseUpgradeStoppedBeforeSwitchChangesNothing(t *testing.T) {
	f := newReleaseFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	run := func(c context.Context, name string, args ...string) (string, error) {
		out, err := f.run(c, name, args...)
		if slices.Contains(args, "full-upgrade") {
			cancel() // stopped while bringing the current release up to date
		}
		return out, err
	}
	err := releaseUpgradeSteps(ctx, context.Background(), run, f.note, f.root, f.apt, "trixie", false)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want canceled", err)
	}
	if f.read("etc/apt/sources.list") != fixtureSources {
		t.Error("sources switched after a stop")
	}
}
