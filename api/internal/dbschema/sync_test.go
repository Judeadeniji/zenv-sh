package dbschema

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The journal is the single source of truth for migration order in both
// production and tests. Every SQL file must be journaled (an unjournaled
// file silently never runs in production, which is how the granular
// token permissions migration was lost), and every journal entry must
// have its file.
func TestJournalCoversAllMigrationFiles(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := findDrizzleDir(cwd)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := loadJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatal("journal has no entries")
	}

	journaled := map[string]bool{}
	var prevWhen int64
	for i, e := range entries {
		if i > 0 && e.When <= prevWhen {
			t.Errorf("journal entry %s: when %d is not after previous %d; the migrator applies by timestamp", e.Tag, e.When, prevWhen)
		}
		prevWhen = e.When
		journaled[e.Tag+".sql"] = true
		if _, err := os.Stat(filepath.Join(dir, e.Tag+".sql")); err != nil {
			t.Errorf("journal entry %s has no SQL file: %v", e.Tag, err)
		}
		if _, err := os.Stat(filepath.Join(dir, "meta", snapshotName(e.Idx))); err != nil {
			t.Errorf("journal entry %s (idx %d) has no snapshot: %v", e.Tag, e.Idx, err)
		}
	}

	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f.Name(), ".sql") && !journaled[f.Name()] {
			t.Errorf("migration file %s is not in the journal and would never run in production", f.Name())
		}
	}
}

func snapshotName(idx int) string {
	return fmt.Sprintf("%04d_snapshot.json", idx)
}
