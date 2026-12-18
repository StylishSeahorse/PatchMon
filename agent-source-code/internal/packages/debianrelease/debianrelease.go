// Package debianrelease plans an upgrade of a Debian host to the next stable
// release: it identifies the host's release and rewrites its APT sources.
package debianrelease

import (
	"bufio"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// Releases Debian can be upgraded between, oldest first. Debian supports
// upgrading only to the next release, one at a time.
var releases = []struct {
	Version  int
	Codename string
}{
	{10, "buster"},
	{11, "bullseye"},
	{12, "bookworm"},
	{13, "trixie"},
}

// Next returns the release after codename, if an upgrade to it is supported.
func Next(codename string) (version int, next string, ok bool) {
	for i, r := range releases[:len(releases)-1] {
		if r.Codename == codename {
			n := releases[i+1]
			return n.Version, n.Codename, true
		}
	}
	return 0, "", false
}

// VersionOf returns the release number for a codename.
func VersionOf(codename string) (int, bool) {
	for _, r := range releases {
		if r.Codename == codename {
			return r.Version, true
		}
	}
	return 0, false
}

// Host is what release-upgrade checks need to know about the system.
type Host struct {
	ID       string // os-release ID
	Codename string // os-release VERSION_CODENAME
	// Derivative names a Debian-based system with its own upgrade procedure
	// (Raspberry Pi OS, Proxmox VE), or is empty.
	Derivative string
}

// DetectHost reads os-release and the markers of Debian derivatives under root
// ("/" on a real system).
func DetectHost(root string) (Host, error) {
	f, err := os.Open(filepath.Join(root, "etc/os-release"))
	if err != nil {
		return Host{}, err
	}
	defer func() { _ = f.Close() }()
	var h Host
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), "=")
		if !ok {
			continue
		}
		v = strings.Trim(v, `"'`)
		switch k {
		case "ID":
			h.ID = v
		case "VERSION_CODENAME":
			h.Codename = v
		}
	}
	if err := sc.Err(); err != nil {
		return Host{}, err
	}
	switch {
	case exists(filepath.Join(root, "usr/bin/pveversion")) || exists(filepath.Join(root, "etc/pve")):
		h.Derivative = "Proxmox VE"
	case exists(filepath.Join(root, "etc/rpi-issue")) || h.ID == "raspbian":
		h.Derivative = "Raspberry Pi OS"
	}
	return h, nil
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// Refusal explains why the host cannot be upgraded to target, or is empty.
func (h Host) Refusal(target string) string {
	switch {
	case h.Derivative != "":
		return fmt.Sprintf("This host runs %s, which has its own upgrade procedure. PatchMon only upgrades plain Debian.", h.Derivative)
	case h.ID != "debian":
		return fmt.Sprintf("This host is not Debian (os-release ID %q). PatchMon only upgrades plain Debian.", h.ID)
	case h.Codename == "":
		return "This host's Debian release is unknown (no VERSION_CODENAME in /etc/os-release), for example because it tracks testing or unstable."
	}
	_, next, ok := Next(h.Codename)
	switch {
	case !ok:
		return fmt.Sprintf("Upgrading from Debian %s is not supported.", h.Codename)
	case next != target:
		return fmt.Sprintf("This host runs Debian %s, which upgrades to %s, not %s. Debian supports upgrading one release at a time.", h.Codename, next, target)
	}
	return ""
}

// debianComponents are the archive areas of Debian's own repositories.
var debianComponents = []string{"main", "contrib", "non-free", "non-free-firmware"}

// isOfficial reports whether an entry points at a Debian archive rather than
// a third-party repository. Debian's hosts always count; a mirror counts when
// its path is the conventional /debian or /debian-security and it only serves
// Debian's own components (Docker's .../linux/debian with "stable" does not).
func isOfficial(uris, components []string) bool {
	if len(uris) == 0 {
		return false
	}
	for _, raw := range uris {
		u, err := url.Parse(raw)
		if err != nil {
			return false
		}
		host := strings.ToLower(u.Hostname())
		if host == "debian.org" || strings.HasSuffix(host, ".debian.org") {
			continue
		}
		base := path.Base(strings.TrimSuffix(u.Path, "/"))
		if base != "debian" && base != "debian-security" {
			return false
		}
		for _, c := range components {
			if !slices.Contains(debianComponents, c) {
				return false
			}
		}
	}
	return true
}

// mapSuite moves a suite of the old release to the new one, leaving others.
func mapSuite(suite, from, to string) string {
	switch suite {
	case from:
		return to
	case from + "/updates": // buster's security suite
		return to + "-security"
	}
	for _, s := range []string{"-updates", "-security", "-backports", "-proposed-updates", "-backports-sloppy"} {
		if suite == from+s {
			return to + s
		}
	}
	return suite
}

// withFirmware adds non-free-firmware next to non-free from bookworm on, where
// Debian moved firmware into its own component.
func withFirmware(components []string, to string) []string {
	v, _ := VersionOf(to)
	if v < 12 || !slices.Contains(components, "non-free") || slices.Contains(components, "non-free-firmware") {
		return components
	}
	return append(slices.Clone(components), "non-free-firmware")
}

// Summary describes what a rewrite changed.
type Summary struct {
	Switched   int      // official entries moved to the new release
	ThirdParty []string // enabled third-party entries, as "file: URI suite"
}

const disabledPrefix = "# Disabled by PatchMon during the release upgrade: "

// RewriteList rewrites a one-line-style sources file (.list). Official
// entries move from one release to the next; enabled third-party entries are
// commented out when disableThirdParty is set and reported either way.
func RewriteList(name, content, from, to string, disableThirdParty bool) (string, Summary) {
	var sum Summary
	lines := strings.SplitAfter(content, "\n")
	for i, line := range lines {
		body := strings.TrimRight(line, "\n")
		fields := strings.Fields(body)
		if len(fields) < 3 || (fields[0] != "deb" && fields[0] != "deb-src") {
			continue
		}
		// Options in [ ... ] sit between the type and the URI.
		rest := fields[1:]
		var opts []string
		if strings.HasPrefix(rest[0], "[") {
			j := slices.IndexFunc(rest, func(s string) bool { return strings.HasSuffix(s, "]") })
			if j < 0 {
				continue
			}
			opts, rest = rest[:j+1], rest[j+1:]
		}
		if len(rest) < 2 {
			continue
		}
		uri, suite, comps := rest[0], rest[1], rest[2:]
		if !isOfficial([]string{uri}, comps) {
			sum.ThirdParty = append(sum.ThirdParty, fmt.Sprintf("%s: %s %s", name, uri, suite))
			if disableThirdParty {
				lines[i] = disabledPrefix + line
			}
			continue
		}
		newSuite := mapSuite(suite, from, to)
		if newSuite == suite {
			continue
		}
		out := append([]string{fields[0]}, opts...)
		out = append(out, uri, newSuite)
		out = append(out, withFirmware(comps, to)...)
		lines[i] = strings.Join(out, " ") + strings.TrimPrefix(line, body)
		sum.Switched++
	}
	return strings.Join(lines, ""), sum
}

// RewriteSources rewrites a deb822-style sources file (.sources) the same way
// as RewriteList; third-party stanzas are disabled with "Enabled: no".
func RewriteSources(name, content, from, to string, disableThirdParty bool) (string, Summary) {
	var sum Summary
	stanzas := splitStanzas(content)
	for _, st := range stanzas {
		fields := st.fields()
		if strings.EqualFold(fields["enabled"], "no") || fields["uris"] == "" {
			continue
		}
		uris := strings.Fields(fields["uris"])
		suites := strings.Fields(fields["suites"])
		comps := strings.Fields(fields["components"])
		if !isOfficial(uris, comps) {
			sum.ThirdParty = append(sum.ThirdParty, fmt.Sprintf("%s: %s %s", name, fields["uris"], fields["suites"]))
			if disableThirdParty {
				st.set("Enabled", "no")
			}
			continue
		}
		changed := false
		for i, s := range suites {
			if n := mapSuite(s, from, to); n != s {
				suites[i] = n
				changed = true
			}
		}
		if !changed {
			continue
		}
		st.set("Suites", strings.Join(suites, " "))
		if nc := withFirmware(comps, to); len(nc) != len(comps) {
			st.set("Components", strings.Join(nc, " "))
		}
		sum.Switched++
	}
	var b strings.Builder
	for _, st := range stanzas {
		b.WriteString(st.text())
	}
	return b.String(), sum
}

// stanza is one paragraph of a deb822 file, kept line by line so comments
// and field order survive a rewrite.
type stanza struct {
	lines []string // each with its newline
}

func splitStanzas(content string) []*stanza {
	var out []*stanza
	cur := &stanza{}
	for _, line := range strings.SplitAfter(content, "\n") {
		if line == "" {
			continue
		}
		cur.lines = append(cur.lines, line)
		if strings.TrimSpace(line) == "" {
			out = append(out, cur)
			cur = &stanza{}
		}
	}
	if len(cur.lines) > 0 {
		out = append(out, cur)
	}
	return out
}

// fields returns the stanza's single-line fields, keyed by lower-case name.
func (s *stanza) fields() map[string]string {
	m := map[string]string{}
	for _, l := range s.lines {
		if strings.HasPrefix(l, "#") || strings.HasPrefix(l, " ") || strings.HasPrefix(l, "\t") {
			continue
		}
		if k, v, ok := strings.Cut(l, ":"); ok {
			m[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
		}
	}
	return m
}

// set replaces a field's value, or adds the field after the last field line.
func (s *stanza) set(key, value string) {
	last := -1
	for i, l := range s.lines {
		if strings.TrimSpace(l) == "" || strings.HasPrefix(l, "#") || strings.HasPrefix(l, " ") || strings.HasPrefix(l, "\t") {
			continue
		}
		last = i
		if k, _, ok := strings.Cut(l, ":"); ok && strings.EqualFold(strings.TrimSpace(k), key) {
			s.lines[i] = key + ": " + value + "\n"
			return
		}
	}
	line := key + ": " + value + "\n"
	if last >= 0 && !strings.HasSuffix(s.lines[last], "\n") {
		s.lines[last] += "\n"
	}
	s.lines = slices.Insert(s.lines, last+1, line)
}

func (s *stanza) text() string { return strings.Join(s.lines, "") }

// Plan holds the rewritten content of every APT sources file.
type Plan struct {
	// During has official entries on the new release and third-party
	// repositories disabled; After is the same with third-party restored.
	During, After map[string]string
	Original      map[string]string
	Summary       Summary
}

// ErrNothingToSwitch means no official Debian entry names the old release.
var ErrNothingToSwitch = errors.New("no Debian repository in the APT sources names the current release")

// PlanSources reads the sources under aptDir (/etc/apt) and plans the switch
// from one release to the next.
func PlanSources(aptDir, from, to string) (*Plan, error) {
	files, err := SourceFiles(aptDir)
	if err != nil {
		return nil, err
	}
	p := &Plan{During: map[string]string{}, After: map[string]string{}, Original: map[string]string{}}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		content := string(b)
		rel, _ := filepath.Rel(aptDir, f)
		rewrite := RewriteList
		if strings.HasSuffix(f, ".sources") {
			rewrite = RewriteSources
		}
		during, sum := rewrite(rel, content, from, to, true)
		after, _ := rewrite(rel, content, from, to, false)
		p.Original[f], p.During[f], p.After[f] = content, during, after
		p.Summary.Switched += sum.Switched
		p.Summary.ThirdParty = append(p.Summary.ThirdParty, sum.ThirdParty...)
	}
	if p.Summary.Switched == 0 {
		return nil, ErrNothingToSwitch
	}
	return p, nil
}

// SourceFiles lists sources.list and the .list and .sources files in
// sources.list.d under aptDir, in a stable order.
func SourceFiles(aptDir string) ([]string, error) {
	var files []string
	if exists(filepath.Join(aptDir, "sources.list")) {
		files = append(files, filepath.Join(aptDir, "sources.list"))
	}
	entries, err := os.ReadDir(filepath.Join(aptDir, "sources.list.d"))
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	var parts []string
	for _, e := range entries {
		n := e.Name()
		if !e.IsDir() && (strings.HasSuffix(n, ".list") || strings.HasSuffix(n, ".sources")) {
			parts = append(parts, filepath.Join(aptDir, "sources.list.d", n))
		}
	}
	sort.Strings(parts)
	return append(files, parts...), nil
}

// Write replaces each file with its content in files, keeping its mode.
func Write(files map[string]string) error {
	names := make([]string, 0, len(files))
	for f := range files {
		names = append(names, f)
	}
	sort.Strings(names)
	for _, f := range names {
		mode := os.FileMode(0o644)
		if st, err := os.Stat(f); err == nil {
			mode = st.Mode().Perm()
		}
		tmp := f + ".patchmon-tmp"
		if err := os.WriteFile(tmp, []byte(files[f]), mode); err != nil {
			return err
		}
		if err := os.Rename(tmp, f); err != nil {
			_ = os.Remove(tmp)
			return err
		}
	}
	return nil
}

// Backup copies the original sources into dir, keeping their paths below aptDir.
func Backup(aptDir, dir string, original map[string]string) error {
	for f, content := range original {
		rel, err := filepath.Rel(aptDir, f)
		if err != nil {
			return err
		}
		dst := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// StageForSimulation writes the planned sources under dir, laid out like
// /etc/apt, so apt can resolve the upgrade without touching the real sources.
func StageForSimulation(aptDir, dir string, planned map[string]string) error {
	if err := os.MkdirAll(filepath.Join(dir, "sources.list.d"), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(dir, "lists", "partial"), 0o755); err != nil {
		return err
	}
	// apt reads sources.list even when it is absent; an empty file is fine.
	if err := os.WriteFile(filepath.Join(dir, "sources.list"), nil, 0o644); err != nil {
		return err
	}
	for f, content := range planned {
		rel, err := filepath.Rel(aptDir, f)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, rel), []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// SimulationAptOptions points apt at sources staged by StageForSimulation and
// keeps its package lists and caches there, away from the real ones.
func SimulationAptOptions(dir string) []string {
	return []string{
		"-o", "Dir::Etc::SourceList=" + filepath.Join(dir, "sources.list"),
		"-o", "Dir::Etc::SourceParts=" + filepath.Join(dir, "sources.list.d"),
		"-o", "Dir::State::Lists=" + filepath.Join(dir, "lists"),
		"-o", "Dir::Cache::pkgcache=",
		"-o", "Dir::Cache::srcpkgcache=",
	}
}
