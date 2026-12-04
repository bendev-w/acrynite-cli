package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"acrynite-cli/internal/catalog"
	"acrynite-cli/utils"
)

func hasFailingCheck(r *verifyReport, name string) bool {
	for _, c := range r.Checks {
		if c.Name == name && !c.OK {
			return true
		}
	}
	return false
}

func TestVerifyBackupLogicalLocal(t *testing.T) {
	dir := t.TempDir()
	artifact := filepath.Join(dir, "bkp_test.sql")
	content := []byte("-- PostgreSQL database dump\nCREATE TABLE t (id int);\nINSERT INTO t VALUES (1);\n")
	if err := os.WriteFile(artifact, content, 0o600); err != nil {
		t.Fatal(err)
	}
	sum, err := utils.SHA256File(artifact)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(artifact)
	if err != nil {
		t.Fatal(err)
	}
	m := &catalog.Manifest{
		ID:        "bkp_test",
		Type:      catalog.TypeLogical,
		Status:    catalog.StatusCompleted,
		Database:  "app",
		SizeBytes: info.Size(),
		Checksum:  "sha256:" + sum,
		Storage:   catalog.StorageLocator{Provider: "local", Artifact: artifact},
	}

	if report := verifyBackup(m, verifyOptions{}); !report.OK {
		t.Fatalf("expected a valid backup, report:\n%s", report.String())
	}

	// Tampering with the artifact must be caught by the checksum.
	if err := os.WriteFile(artifact, append(content, 'x'), 0o600); err != nil {
		t.Fatal(err)
	}
	report := verifyBackup(m, verifyOptions{})
	if report.OK {
		t.Fatalf("expected verification to fail after tampering:\n%s", report.String())
	}
	if !hasFailingCheck(report, "integrity (sha256)") {
		t.Fatalf("expected an integrity failure, got:\n%s", report.String())
	}

	// An empty/truncated artifact fails completeness.
	if err := os.WriteFile(artifact, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if report := verifyBackup(m, verifyOptions{}); report.OK {
		t.Fatalf("expected verification to fail for an empty artifact:\n%s", report.String())
	}
}

func TestVerifyBackupRejectsIncompleteMetadata(t *testing.T) {
	// A manifest that never recorded a checksum fails at the metadata gate before any
	// artifact access.
	m := &catalog.Manifest{
		ID:       "bkp_nochk",
		Type:     catalog.TypeLogical,
		Status:   catalog.StatusCompleted,
		Database: "app",
		Storage:  catalog.StorageLocator{Provider: "local", Artifact: "/nonexistent.sql"},
	}
	report := verifyBackup(m, verifyOptions{})
	if report.OK {
		t.Fatal("expected verification to fail for a manifest without a checksum")
	}
	if !hasFailingCheck(report, "metadata") {
		t.Fatalf("expected a metadata failure, got:\n%s", report.String())
	}
}
