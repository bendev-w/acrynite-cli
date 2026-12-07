package wal

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// A WAL segment file name is 24 hex characters: an 8-digit timeline id, an 8-digit
// logical log number, and an 8-digit segment number within that log.
var segmentNameRe = regexp.MustCompile(`^[0-9A-Fa-f]{24}$`)

// segmentsPerLogID is the number of WAL segments in one logical log file for the
// default 16 MB segment size (0x100000000 / 0x1000000 = 256). pg_basebackup's
// default (-X stream) produces 16 MB segments, so this is the overwhelmingly common
// case; a cluster built with a non-default --wal-segsize is rejected explicitly
// rather than being reported on with wrong arithmetic.
const segmentsPerLogID = 0x100

// segPosition decomposes a segment name into its timeline and an absolute segment
// position (logID*256 + segment), so consecutive segments differ by exactly one.
func segPosition(name string) (tli uint32, pos uint64, err error) {
	if !segmentNameRe.MatchString(name) {
		return 0, 0, fmt.Errorf("%q is not a WAL segment file name", name)
	}
	t, err := strconv.ParseUint(name[0:8], 16, 32)
	if err != nil {
		return 0, 0, err
	}
	logID, err := strconv.ParseUint(name[8:16], 16, 32)
	if err != nil {
		return 0, 0, err
	}
	seg, err := strconv.ParseUint(name[16:24], 16, 32)
	if err != nil {
		return 0, 0, err
	}
	if seg >= segmentsPerLogID {
		return 0, 0, fmt.Errorf("WAL segment %q uses a non-default segment size, which continuity checking does not support", name)
	}
	return uint32(t), logID*segmentsPerLogID + seg, nil
}

// formatSegment renders a timeline and absolute position back into a 24-char name.
func formatSegment(tli uint32, pos uint64) string {
	return fmt.Sprintf("%08X%08X%08X", tli, pos/segmentsPerLogID, pos%segmentsPerLogID)
}

// walSegmentSize is the default WAL segment size (16 MB) that SegmentFromLSN assumes.
const walSegmentSize = 0x1000000

// SegmentFromLSN returns the WAL segment file name that contains an LSN written as
// "hi/lo" (hexadecimal, as PostgreSQL and pg_basebackup report it) on the given
// timeline. It assumes the default 16 MB segment size.
func SegmentFromLSN(lsn string, timeline uint32) (string, error) {
	parts := strings.SplitN(lsn, "/", 2)
	if len(parts) != 2 {
		return "", fmt.Errorf("%q is not an LSN of the form hi/lo", lsn)
	}
	hi, err := strconv.ParseUint(parts[0], 16, 32)
	if err != nil {
		return "", fmt.Errorf("invalid LSN %q: %w", lsn, err)
	}
	lo, err := strconv.ParseUint(parts[1], 16, 32)
	if err != nil {
		return "", fmt.Errorf("invalid LSN %q: %w", lsn, err)
	}
	value := hi<<32 | lo
	segNo := value / walSegmentSize
	if timeline == 0 {
		timeline = 1
	}
	return fmt.Sprintf("%08X%08X%08X", timeline, segNo/segmentsPerLogID, segNo%segmentsPerLogID), nil
}

// Timeline returns the timeline id encoded in a WAL segment file name, and false if
// the name is not a segment (for example a .history file).
func Timeline(name string) (uint32, bool) {
	tli, _, err := segPosition(name)
	if err != nil {
		return 0, false
	}
	return tli, true
}

// TimelinesPresent returns, in ascending order, the distinct timelines that the given
// segment file names belong to. Non-segment names are ignored.
func TimelinesPresent(names []string) []uint32 {
	seen := make(map[uint32]bool)
	for _, n := range names {
		if tli, ok := Timeline(n); ok {
			seen[tli] = true
		}
	}
	out := make([]uint32, 0, len(seen))
	for t := range seen {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// RequiredHistoryFiles returns the timeline-history file names a recovery needs in
// order to follow the timelines present in an archive. Every timeline greater than 1
// that appears requires a "<timeline>.history" file; timeline 1 has no history.
func RequiredHistoryFiles(present []string) []string {
	var out []string
	for _, tli := range TimelinesPresent(present) {
		if tli > 1 {
			out = append(out, fmt.Sprintf("%08X.history", tli))
		}
	}
	return out
}

// NextSegment returns the WAL segment that immediately follows name on the same
// timeline, wrapping the segment number into the next logical log at the 16 MB
// boundary (…FF -> next logID, …00).
func NextSegment(name string) (string, error) {
	tli, pos, err := segPosition(name)
	if err != nil {
		return "", err
	}
	return formatSegment(tli, pos+1), nil
}

// ValidateContinuity reports WAL segments that are missing from an archive between
// a base backup's start segment and a recovery point. present is the set of segment
// file names found in the archive; start is the segment the base backup needs first
// (from its backup_label); target, when non-empty, is the last segment required to
// reach the requested recovery time. When target is empty the check runs through to
// the highest segment present.
//
// Timeline switches are tolerated: once a segment on a higher timeline appears at a
// position, the walk continues on that timeline, so a promoted cluster's archive is
// not reported as a gap. The returned slice names every segment that should exist in
// the sequence but is absent (empty when the archive is continuous).
func ValidateContinuity(present []string, start, target string) ([]string, error) {
	startTLI, startPos, err := segPosition(start)
	if err != nil {
		return nil, fmt.Errorf("invalid base-backup start segment: %w", err)
	}

	// Positions present, grouped by timeline, plus the highest position overall.
	byTLI := make(map[uint32]map[uint64]bool)
	maxPos := startPos
	any := false
	for _, name := range present {
		tli, pos, perr := segPosition(name)
		if perr != nil {
			continue // ignore .history files and other non-segment entries
		}
		any = true
		if byTLI[tli] == nil {
			byTLI[tli] = make(map[uint64]bool)
		}
		byTLI[tli][pos] = true
		if pos > maxPos {
			maxPos = pos
		}
	}
	if !any {
		return nil, fmt.Errorf("no archived WAL segments found")
	}

	endPos := maxPos
	if target != "" {
		_, tp, terr := segPosition(target)
		if terr != nil {
			return nil, fmt.Errorf("invalid recovery target segment: %w", terr)
		}
		endPos = tp
	}

	hasAfter := func(tli uint32, from uint64) bool {
		for pos := range byTLI[tli] {
			if pos > from {
				return true
			}
		}
		return false
	}
	firstAtOrAfter := func(tli uint32, from uint64) (uint64, bool) {
		best, found := uint64(0), false
		for pos := range byTLI[tli] {
			if pos >= from && (!found || pos < best) {
				best, found = pos, true
			}
		}
		return best, found
	}
	higherTimelines := func(cur uint32) []uint32 {
		var out []uint32
		for t := range byTLI {
			if t > cur {
				out = append(out, t)
			}
		}
		sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
		return out
	}

	// Walk the sequence on the current timeline. A missing position is only a real gap
	// while the current timeline still has later segments; once a timeline is exhausted,
	// a higher timeline that continues at or after this point is a branch (promotion),
	// not a gap, so the walk follows it instead of flagging the skipped positions.
	curTLI := startTLI
	var missing []string
	for p := startPos; p <= endPos; {
		if byTLI[curTLI][p] {
			p++
			continue
		}
		if hasAfter(curTLI, p) {
			missing = append(missing, formatSegment(curTLI, p))
			p++
			continue
		}
		switched := false
		for _, t := range higherTimelines(curTLI) {
			if next, ok := firstAtOrAfter(t, p); ok {
				curTLI, p, switched = t, next, true
				break
			}
		}
		if !switched {
			missing = append(missing, formatSegment(curTLI, p))
			p++
		}
	}
	return missing, nil
}
