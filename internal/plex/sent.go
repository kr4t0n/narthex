package plex

import "math"

// sentTally adds the rows of Plex's bandwidth statistics into totals that only
// grow. Each answer holds one row per second (and account, device and network)
// over the last couple of minutes, so consecutive answers overlap. A mark
// keeps a second from being counted twice:
//
//   - The first answer only sets the mark at its newest second. The totals
//     count bytes sent after the exporter started.
//   - Each later answer adds its rows newer than the mark, except those of its
//     newest second, which Plex may still be adding to. That second is held
//     back until an answer has a newer one, or until the next answer still has
//     it as the newest with the same bytes.
//
// Nothing is ever counted twice, but two kinds of bytes are never counted:
// rows that leave Plex's window before an answer shows them, so long gaps
// between answers undercount; and bytes Plex adds to a second after a newer
// second has appeared, since this assumes Plex adds only to its newest second.
type sentTally struct {
	started bool
	mark    int64     // every second up to and including mark is counted or skipped
	total   [3]uint64 // bytes by location, in the order of locations
	held    bool      // whether a newest second is held back
	heldAt  int64     // that second
	heldSum [3]uint64 // its bytes by location when it was held back
}

// add counts the rows of one answer.
func (t *sentTally) add(rows []Bandwidth) {
	if !t.started {
		t.started = true
		t.mark = math.MinInt64 // an empty first answer: every later row is new
		for _, r := range rows {
			t.mark = max(t.mark, r.At)
		}
		return
	}
	if len(rows) == 0 {
		return
	}
	newest := rows[0].At
	for _, r := range rows {
		newest = max(newest, r.At)
	}
	if newest <= t.mark {
		return // nothing newer than what is counted
	}
	var newestSum [3]uint64
	for _, r := range rows {
		switch {
		case r.At <= t.mark:
		case r.At < newest:
			t.total[locationIndex(r.Location)] += r.Bytes
		default:
			newestSum[locationIndex(r.Location)] += r.Bytes
		}
	}
	if t.held && t.heldAt == newest && t.heldSum == newestSum {
		for i, b := range newestSum {
			t.total[i] += b
		}
		t.mark, t.held = newest, false
		return
	}
	t.mark = newest - 1
	t.held, t.heldAt, t.heldSum = true, newest, newestSum
}

// locationIndex is l's index in locations, with anything else as unknown.
func locationIndex(l string) int {
	switch l {
	case "lan":
		return 0
	case "wan":
		return 1
	}
	return 2
}
