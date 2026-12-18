package store

import "testing"

func TestParseDebianRelease(t *testing.T) {
	cases := []struct {
		osType, osVersion string
		want              DebianRelease
		ok                bool
	}{
		{"Debian GNU/Linux", "12 (bookworm)", DebianRelease{12, "bookworm", 13, "trixie"}, true},
		{"Debian GNU/Linux", "11 (bullseye)", DebianRelease{11, "bullseye", 12, "bookworm"}, true},
		{"Debian GNU/Linux", "10 (buster)", DebianRelease{10, "buster", 11, "bullseye"}, true},
		{"Debian GNU/Linux", "13 (trixie)", DebianRelease{13, "trixie", 0, ""}, true},
		{"Debian GNU/Linux", "12", DebianRelease{12, "bookworm", 13, "trixie"}, true},
		{"Debian GNU/Linux", "9 (stretch)", DebianRelease{9, "stretch", 0, ""}, true},
		{"Ubuntu", "24.04.1 LTS (Noble Numbat)", DebianRelease{}, false},
		{"Debian GNU/Linux", "trixie/sid", DebianRelease{}, false},
	}
	for _, c := range cases {
		got, ok := ParseDebianRelease(c.osType, c.osVersion)
		if got != c.want || ok != c.ok {
			t.Errorf("%s %q = (%+v, %v), want (%+v, %v)", c.osType, c.osVersion, got, ok, c.want, c.ok)
		}
	}
}
