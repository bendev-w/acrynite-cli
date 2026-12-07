package wal

import (
	"strings"
	"testing"
)

func TestNextSegment(t *testing.T) {
	cases := map[string]string{
		"000000010000000000000004": "000000010000000000000005",
		"0000000100000000000000FF": "000000010000000100000000", // wrap into the next logical log
		"000000020000000A000000FE": "000000020000000A000000FF",
	}
	for in, want := range cases {
		got, err := NextSegment(in)
		if err != nil {
			t.Fatalf("NextSegment(%s): %v", in, err)
		}
		if got != want {
			t.Fatalf("NextSegment(%s) = %s, want %s", in, got, want)
		}
	}
	if _, err := NextSegment("not-a-segment"); err == nil {
		t.Fatal("expected an error for a non-segment name")
	}
}

func TestSegmentFromLSN(t *testing.T) {
	got, err := SegmentFromLSN("0/2000028", 1)
	if err != nil {
		t.Fatal(err)
	}
	if want := "000000010000000000000002"; got != want {
		t.Fatalf("SegmentFromLSN = %s, want %s", got, want)
	}
	// Timeline 0 defaults to 1; higher LSN crosses into a non-zero logical log.
	got, err = SegmentFromLSN("1/0", 0)
	if err != nil {
		t.Fatal(err)
	}
	if want := "000000010000000100000000"; got != want {
		t.Fatalf("SegmentFromLSN(1/0) = %s, want %s", got, want)
	}
	if _, err := SegmentFromLSN("nope", 1); err == nil {
		t.Fatal("expected an error for a malformed LSN")
	}
}

func TestTimelineHelpers(t *testing.T) {
	if tli, ok := Timeline("000000030000000000000005"); !ok || tli != 3 {
		t.Fatalf("Timeline = %d, %t; want 3, true", tli, ok)
	}
	if _, ok := Timeline("00000003.history"); ok {
		t.Fatal("a history file is not a segment")
	}

	got := TimelinesPresent([]string{"000000010000000000000004", "000000030000000000000005", "000000010000000000000006", "00000003.history"})
	if len(got) != 2 || got[0] != 1 || got[1] != 3 {
		t.Fatalf("TimelinesPresent = %v, want [1 3]", got)
	}

	hist := RequiredHistoryFiles([]string{"000000010000000000000004", "000000030000000000000005"})
	if len(hist) != 1 || hist[0] != "00000003.history" {
		t.Fatalf("RequiredHistoryFiles = %v, want [00000003.history]", hist)
	}
	if h := RequiredHistoryFiles([]string{"000000010000000000000004"}); len(h) != 0 {
		t.Fatalf("timeline 1 needs no history files, got %v", h)
	}
}

func TestValidateContinuity(t *testing.T) {
	start := "000000010000000000000004"

	// Contiguous run on one timeline.
	if missing, err := ValidateContinuity(
		[]string{"000000010000000000000004", "000000010000000000000005", "000000010000000000000006"},
		start, ""); err != nil || len(missing) != 0 {
		t.Fatalf("contiguous: missing=%v err=%v", missing, err)
	}

	// Mid-sequence gap must be detected.
	missing, err := ValidateContinuity(
		[]string{"000000010000000000000004", "000000010000000000000006"}, start, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(missing) != 1 || missing[0] != "000000010000000000000005" {
		t.Fatalf("expected a single missing segment ...0005, got %v", missing)
	}

	// Timeline switch (promotion): the later timeline continuing is not a gap.
	if missing, err := ValidateContinuity(
		[]string{"000000010000000000000004", "000000020000000000000006"}, start, ""); err != nil || len(missing) != 0 {
		t.Fatalf("timeline switch should be continuous: missing=%v err=%v", missing, err)
	}

	// Stepping stops at the target: both the gap (...0006) and the absent target
	// segment (...0007) are reported, but ...0008 beyond the target is not.
	missing, err = ValidateContinuity(
		[]string{"000000010000000000000004", "000000010000000000000005", "000000010000000000000008"},
		start, "000000010000000000000007")
	if err != nil {
		t.Fatal(err)
	}
	if len(missing) != 2 || missing[0] != "000000010000000000000006" || missing[1] != "000000010000000000000007" {
		t.Fatalf("expected missing ...0006 and ...0007 up to target ...0007, got %v", missing)
	}

	// An empty archive is an error.
	if _, err := ValidateContinuity([]string{"00000001.history"}, start, ""); err == nil ||
		!strings.Contains(err.Error(), "no archived WAL segments") {
		t.Fatalf("expected 'no archived WAL segments' error, got %v", err)
	}
}
