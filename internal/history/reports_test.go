package history

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/nytime"
)

// The days left out are those of this year to yesterday, New York's, so that
// days since the last export are asked for, and said to be missing.
func TestReportPeriod(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ from, to, wantFrom, wantTo string }{
		{"", "", "2025-01-01", "2025-12-31"}, // the first day of a year shows the year before
		{"", "2024-06-30", "2024-01-01", "2024-06-30"},
		{"2023-02-01", "2026-12-31", "2023-02-01", "2025-12-31"},
		{"2025-12-31", "", "2025-12-31", "2025-12-31"},
		{"2026-01-01", "", "", ""},
		{"2025-02-30", "", "", ""},
		{"", "0", "", ""},
	} {
		q, err := ReportQuery{From: nytime.Date(c.from), To: nytime.Date(c.to)}.Period(nyAt(2026, time.January, 1, 21, 0).UTC())
		if (err != nil) != (c.wantTo == "") || err == nil && (string(q.From) != c.wantFrom || string(q.To) != c.wantTo) {
			t.Errorf("%q to %q: %+v, %v", c.from, c.to, q, err)
		}
	}
}

// An account must be covered from its start to its end, and to the last day
// on which a row of the report's days may be posted, but for the days that
// no export can cover yet.
func TestReportAccountDays(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ from, to, start, end, wantFrom, wantTo string }{
		{"2025-01-01", "2025-06-30", "", "", "2025-01-01", "2025-07-05"},
		{"2025-01-01", "2025-12-28", "", "", "2025-01-01", "2025-12-31"},
		{"2025-06-30", "2025-06-30", "", "", "2025-06-30", "2025-07-05"},
		{"2025-01-01", "2025-12-31", "", "", "2025-01-01", "2025-12-31"},
		{"2025-01-01", "2025-06-30", "2025-03-04", "2025-05-06", "2025-03-04", "2025-05-06"},
		{"2025-01-01", "2025-06-30", "2024-03-04", "2025-06-30", "2025-01-01", "2025-06-30"},
		{"2025-01-01", "2025-06-30", "", "2025-07-02", "2025-01-01", "2025-07-02"},
		{"2025-01-01", "2025-06-30", "", "2024-12-31", "2025-01-01", "2024-12-31"}, // it had ended: none
		{"2025-01-01", "2025-06-30", "2025-07-01", "", "2025-07-01", "2025-06-30"}, // it had not started: none
	} {
		q, err := ReportQuery{From: nytime.Date(c.from), To: nytime.Date(c.to)}.Period(nyAt(2026, time.January, 1, 9, 0))
		if err != nil {
			t.Fatal(err)
		}
		if a := newReportAccount(q, portableAccount{}, nytime.Date(c.start), nytime.Date(c.end)); string(a.from) != c.wantFrom || string(a.to) != c.wantTo {
			t.Errorf("%+v: %s to %s", c, a.from, a.to)
		}
	}
}

// A warning of rows has the sums of their money, the first five refs and how
// many more there are; Refs has them all.
func TestDoubtWarnings(t *testing.T) {
	t.Parallel()
	d := doubts{}
	for _, ref := range []string{"C1", "C2", "C3", "C4", "C5", "C6", "C7"} {
		d.add(1, "waits", ref, namedCents{"dividends", 400}, namedCents{"fees", -10})
	}
	for _, ref := range []string{"C8", "C9", "C10", "C11", "C12"} {
		d.add(1, "unread", ref)
	}
	d.add(2, "waits", "C9", namedCents{"tax", -5})
	var got []string
	for _, w := range d.warnings(reportAccount{portableAccount: portableAccount{id: 1, label: "Schwab ...135"}}, []doubtText{
		{"unread", "not read"}, {"none", "none of these"}, {"waits", "waiting"},
	}) {
		got = append(got, fmt.Sprintf("%d %s %d %s", w.AccountID, w.Code, len(w.Refs), w.Line()))
	}
	if want := []string{
		"1 unread 5 Schwab ...135: not read: C8, C9, C10, C11, C12",
		"1 waits 7 Schwab ...135: waiting: dividends 28.00, fees -0.70 (C1, C2, C3, C4, C5 and 2 more)",
	}; !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
