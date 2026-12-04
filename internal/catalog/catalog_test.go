package catalog

import (
	"testing"
	"time"
)

func completedManifest() *Manifest {
	return &Manifest{
		ID:       "bkp_1",
		Type:     TypeLogical,
		Status:   StatusCompleted,
		Database: "app",
		Checksum: "sha256:abc",
		Storage:  StorageLocator{Provider: "local", Artifact: "/backups/bkp_1.sql"},
	}
}

func TestManifestValidate(t *testing.T) {
	if err := completedManifest().Validate(); err != nil {
		t.Fatalf("a completed, checksummed manifest should validate: %v", err)
	}

	noChecksum := completedManifest()
	noChecksum.Checksum = ""
	if err := noChecksum.Validate(); err == nil {
		t.Fatal("a manifest without a checksum must not validate")
	}

	running := completedManifest()
	running.Status = StatusRunning
	if err := running.Validate(); err == nil {
		t.Fatal("a non-completed manifest must not validate")
	}

	incomplete := completedManifest()
	incomplete.Status = StatusIncomplete
	if err := incomplete.Validate(); err == nil {
		t.Fatal("an incomplete manifest must not validate")
	}

	badType := completedManifest()
	badType.Type = "weird"
	if err := badType.Validate(); err == nil {
		t.Fatal("an unknown backup type must not validate")
	}

	noArtifact := completedManifest()
	noArtifact.Storage.Artifact = ""
	if err := noArtifact.Validate(); err == nil {
		t.Fatal("a manifest without a stored artifact must not validate")
	}
}

func TestReconcileRunning(t *testing.T) {
	// NewManager persists under ./storage/configs; isolate it to a temp working dir.
	t.Chdir(t.TempDir())
	m, err := NewManager()
	if err != nil {
		t.Fatal(err)
	}

	stale := &Manifest{ID: "stale", Type: TypePhysical, Status: StatusRunning, Database: "app", StartedAt: time.Now().Add(-24 * time.Hour)}
	fresh := &Manifest{ID: "fresh", Type: TypePhysical, Status: StatusRunning, Database: "app", StartedAt: time.Now()}
	done := completedManifest()
	done.CompletedAt = time.Now().Add(-24 * time.Hour)
	for _, b := range []*Manifest{stale, fresh, done} {
		if err := m.PutBackup(b); err != nil {
			t.Fatal(err)
		}
	}

	changed, err := m.ReconcileRunning(DefaultRunningGrace)
	if err != nil {
		t.Fatal(err)
	}
	if changed != 1 {
		t.Fatalf("expected exactly one record reconciled, got %d", changed)
	}

	got, _ := m.GetBackup("stale")
	if got.Status != StatusIncomplete {
		t.Fatalf("stale running backup should be incomplete, got %s", got.Status)
	}
	if got.Error == "" {
		t.Fatal("reconciled backup should record why it was marked incomplete")
	}
	if f, _ := m.GetBackup("fresh"); f.Status != StatusRunning {
		t.Fatalf("a recent running backup must be left alone, got %s", f.Status)
	}
	if d, _ := m.GetBackup("bkp_1"); d.Status != StatusCompleted {
		t.Fatalf("a completed backup must be left alone, got %s", d.Status)
	}
}
