package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"acrynite-cli/internal/catalog"
)

func TestInterpretRecoveryState(t *testing.T) {
	cases := []struct {
		name       string
		logs       string
		inRecovery bool
		pitr       bool
		want       bool
	}{
		{"base-only consistent", "database system is ready to accept connections", false, false, true},
		{"pitr reached", "recovery stopping before commit of transaction 742\narchive recovery complete", false, true, true},
		{"pitr promoted without explicit marker", "database system is ready to accept connections", false, true, true},
		{"pitr target unreachable", "FATAL:  recovery ended before configured recovery target was reached", false, true, false},
		{"still in recovery", "LOG: restored log file", true, true, false},
	}
	for _, c := range cases {
		got, note := interpretRecoveryState(c.logs, c.inRecovery, c.pitr)
		if got != c.want {
			t.Fatalf("%s: interpretRecoveryState reached=%t, want %t (note: %s)", c.name, got, c.want, note)
		}
		if note == "" {
			t.Fatalf("%s: expected a non-empty note", c.name)
		}
	}
}

func TestCheckRecoveryTarget(t *testing.T) {
	prev := restoreTargetTime
	t.Cleanup(func() { restoreTargetTime = prev })

	now := time.Now()
	m := &catalog.Manifest{ID: "bkp", CompletedAt: now.Add(-3 * time.Hour)}
	newPlan := func() *recoveryPlan {
		p := &recoveryPlan{manifest: m, hasWAL: true, report: &preflightReport{OK: true}}
		p.window.lower = m.CompletedAt
		p.window.upper = now.Add(-2 * time.Hour) // latest archived WAL ~2h ago
		return p
	}
	lastCheck := func(p *recoveryPlan) verifyCheck { return p.report.Checks[len(p.report.Checks)-1] }

	// Within the window.
	restoreTargetTime = now.Add(-150 * time.Minute).Format(time.RFC3339)
	p := newPlan()
	checkRecoveryTarget(p.report, p, m)
	if c := lastCheck(p); !c.OK {
		t.Fatalf("in-window target should pass, got FAIL: %s", c.Detail)
	}

	// After the latest archived WAL but before now: a warning, still OK.
	restoreTargetTime = now.Add(-1 * time.Hour).Format(time.RFC3339)
	p = newPlan()
	checkRecoveryTarget(p.report, p, m)
	if c := lastCheck(p); !c.OK || !strings.Contains(c.Detail, "warning") {
		t.Fatalf("beyond-window target should warn but pass, got ok=%t detail=%q", c.OK, c.Detail)
	}

	// Before the base backup: a hard failure.
	restoreTargetTime = now.Add(-4 * time.Hour).Format(time.RFC3339)
	p = newPlan()
	checkRecoveryTarget(p.report, p, m)
	if c := lastCheck(p); c.OK {
		t.Fatalf("pre-base target must fail, got pass: %s", c.Detail)
	}
}

func TestCheckWALPreflightMissingHistory(t *testing.T) {
	dataDir := newRestoredDataDir(t, true) // backup_label start segment on timeline 1
	walDir := t.TempDir()
	// A segment on timeline 2 continues the sequence, but the 00000002.history file is absent.
	for _, seg := range []string{testStartSegment, "000000020000000000000005"} {
		if err := os.WriteFile(filepath.Join(walDir, seg), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	plan := &recoveryPlan{
		manifest: &catalog.Manifest{ID: "bkp", WALStorage: &catalog.StorageLocator{Provider: "local", Artifact: walDir}},
		dataDir:  dataDir,
		walDir:   walDir,
		hasWAL:   true,
		report:   &preflightReport{OK: true},
	}
	checkWALPreflight(plan.report, plan)
	var historyCheck *verifyCheck
	for i := range plan.report.Checks {
		if plan.report.Checks[i].Name == "timeline history" {
			historyCheck = &plan.report.Checks[i]
		}
	}
	if historyCheck == nil {
		t.Fatal("expected a timeline history check")
	}
	if historyCheck.OK {
		t.Fatalf("missing 00000002.history must fail the timeline history check: %s", historyCheck.Detail)
	}
}

func TestRecoveryReportJSON(t *testing.T) {
	m := &catalog.Manifest{ID: "bkp_1", Type: catalog.TypePhysical, Database: "app", PostgresVersion: "16.3", SizeBytes: 123, Storage: catalog.StorageLocator{Provider: "local", Artifact: "/b.tar"}}
	start := time.Now().Add(-5 * time.Second)
	r := newRecoveryReport(m, start)
	plan := &recoveryPlan{manifest: m, hasWAL: false}
	plan.fillReport(r)
	r.Verification = recoveryVerification{Ready: true, OutOfRecovery: true, ReachedTarget: true}
	r.OK = true
	r.finalize(start)

	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"backup", "target", "wal", "execution", "verification", "ok"} {
		if _, ok := decoded[key]; !ok {
			t.Fatalf("recovery report JSON is missing %q: %s", key, data)
		}
	}
	if decoded["ok"] != true {
		t.Fatalf("expected ok=true in report JSON")
	}
}
