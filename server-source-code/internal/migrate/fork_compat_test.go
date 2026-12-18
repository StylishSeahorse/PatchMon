package migrate

import (
	"fmt"
	"io/fs"
	"strings"
	"testing"
)

// Earlier builds of this fork stamped databases with versions 000059-000062
// from its old migration numbering. golang-migrate stops with "no migration
// found for version N" when the database's version has no file, so every
// one of those versions must keep both an up and a down file. Keep this in
// mind when an upstream sync brings migrations with these numbers.
func TestForkCompatVersionsKeepFiles(t *testing.T) {
	entries, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, e := range entries {
		have[e.Name()] = true
	}
	for v := 59; v <= 62; v++ {
		prefix := fmt.Sprintf("%06d_", v)
		for _, dir := range []string{".up.sql", ".down.sql"} {
			found := false
			for name := range have {
				if strings.HasPrefix(name, prefix) && strings.HasSuffix(name, dir) {
					found = true
				}
			}
			if !found {
				t.Errorf("no %s migration for version %d: databases migrated by earlier fork builds could not start", strings.TrimPrefix(dir, "."), v)
			}
		}
	}
}
