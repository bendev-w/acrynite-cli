package catalog

import (
	"testing"
	"time"
)

// newTestManager builds a Manager backed by an in-memory store, with no on-disk config.
// ListBackups never touches config, so this stays hermetic.
func newTestManager(backups ...*Manifest) *Manager {
	m := &Manager{data: store{Version: "test", Backups: map[string]*Manifest{}, Schedules: map[string]*Schedule{}, WAL: map[string]*WALConfig{}}}
	for _, b := range backups {
		m.data.Backups[b.ID] = b
	}
	return m
}

func ids(items []*Manifest) []string {
	out := make([]string, len(items))
	for i, v := range items {
		out[i] = v.ID
	}
	return out
}

// TestListBackupsStatusFilter locks in the filtering the test-lab's "Interrupted backup"
// scenario depends on: a killed run leaves a `running` manifest in the catalog, and
//   - an empty status filter (what `acrynite backup list` uses) returns it, while
//   - a StatusCompleted filter (what `recovery-points list` and `restore` use) hides it,
// so an interrupted backup is visible but never selectable as a recovery point.
func TestListBackupsStatusFilter(t *testing.T) {
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	m := newTestManager(
		&Manifest{ID: "done", Type: TypePhysical, Status: StatusCompleted, Database: "lab", StartedAt: base},
		&Manifest{ID: "killed", Type: TypePhysical, Status: StatusRunning, Database: "lab", StartedAt: base.Add(time.Minute)},
		&Manifest{ID: "broke", Type: TypePhysical, Status: StatusFailed, Database: "lab", StartedAt: base.Add(2 * time.Minute)},
	)

	all := m.ListBackups("lab", "", "", "", 0)
	if got := ids(all); len(got) != 3 {
		t.Fatalf("empty status filter must return every run (what `backup list` shows), got %v", got)
	}

	completed := m.ListBackups("lab", "", StatusCompleted, "", 0)
	if got := ids(completed); len(got) != 1 || got[0] != "done" {
		t.Fatalf("StatusCompleted filter must hide running/failed runs, got %v", got)
	}

	running := m.ListBackups("lab", "", StatusRunning, "", 0)
	if got := ids(running); len(got) != 1 || got[0] != "killed" {
		t.Fatalf("a killed run stays catalogued as running, got %v", got)
	}
}

// TestListBackupsFiltersAndOrder covers the database/type/storage filters, the limit, and
// the newest-first ordering that `recovery-points list` and `restore --latest` rely on to
// pick the most recent completed base backup.
func TestListBackupsFiltersAndOrder(t *testing.T) {
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	m := newTestManager(
		&Manifest{ID: "old", Type: TypePhysical, Status: StatusCompleted, Database: "lab", StartedAt: base, Storage: StorageLocator{Profile: "s3"}},
		&Manifest{ID: "new", Type: TypePhysical, Status: StatusCompleted, Database: "lab", StartedAt: base.Add(time.Hour), Storage: StorageLocator{Profile: "s3"}},
		&Manifest{ID: "logical", Type: TypeLogical, Status: StatusCompleted, Database: "lab", StartedAt: base.Add(2 * time.Hour), Storage: StorageLocator{Profile: "s3"}},
		&Manifest{ID: "other-db", Type: TypePhysical, Status: StatusCompleted, Database: "prod", StartedAt: base.Add(3 * time.Hour), Storage: StorageLocator{Profile: "s3"}},
		&Manifest{ID: "other-store", Type: TypePhysical, Status: StatusCompleted, Database: "lab", StartedAt: base.Add(4 * time.Hour), Storage: StorageLocator{Profile: "local"}},
	)

	// Newest-first within the physical/completed set for database "lab": "new" before "old".
	phys := m.ListBackups("lab", TypePhysical, StatusCompleted, "", 0)
	if got := ids(phys); len(got) != 3 || got[0] != "other-store" || got[1] != "new" || got[2] != "old" {
		t.Fatalf("physical/completed must be newest-first, got %v", got)
	}

	// Storage profile filter.
	if got := ids(m.ListBackups("lab", TypePhysical, StatusCompleted, "s3", 0)); len(got) != 2 || got[0] != "new" || got[1] != "old" {
		t.Fatalf("storage filter must match on profile, got %v", got)
	}

	// Database filter excludes "prod".
	for _, v := range m.ListBackups("lab", "", "", "", 0) {
		if v.Database != "lab" {
			t.Fatalf("database filter leaked %q", v.ID)
		}
	}

	// Limit keeps only the newest N.
	if got := ids(m.ListBackups("lab", TypePhysical, StatusCompleted, "", 1)); len(got) != 1 || got[0] != "other-store" {
		t.Fatalf("limit must keep the newest run only, got %v", got)
	}
}
