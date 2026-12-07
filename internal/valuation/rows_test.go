package valuation

import (
	"slices"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// RM's example 1 (the method's research, §4.4): an anchor fetched at
// 20:30 New York on 2026-04-30 holds 10,000.00 and 100 VTI. A sale of 20
// VTI was posted before it that day, at 11:00; interest of 3.21 after it
// that day, at 21:02; a dividend of 45.00 "as of" 04-28 the next morning,
// at 07:10; and a buy of 10 VTI the next morning, at 09:35. Its opening
// holdings are 5,000.00 and 120 VTI, and with the rows' sums they give the
// ends of 05-01, 04-30, 04-29 and 04-27 as 7,548.21 and 110 VTI,
// 10,048.21 and 100, 5,045.00 and 120, and 5,000.00 and 120. Taking the
// anchor for the end of 04-30, by day alone, puts every one of those days
// 48.21 short: the interest and the dividend undone from a snapshot that
// never held them.
func TestTimeRule(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	vti := func(shares int64) history.ValMove { return vtiMove(shares * 1_000_000) }
	rows := []history.ValRow{
		apiRow("T1", "2026-04-30", at("2026-04-30", 11, 0), 500000, vti(-20)),
		apiRow("T2", "2026-04-30", at("2026-04-30", 21, 2), 321),
		apiRow("T3", "2026-04-28", at("2026-05-01", 7, 10), 4500),
		apiRow("T4", "2026-05-01", at("2026-05-01", 9, 35), -250000, vti(10)),
	}
	s := snapshotOf(t, "S1", 1, at("2026-04-30", 20, 30), 1_000_000, held{"VTI", 100_000_000, 250})
	a := accounts(t, inputOf(rows, nil, s))[1]
	x := anchorOf(t, a, "S1")
	if !x.Admitted || x.CashCents != 1_000_000 || x.MarketDate != "2026-04-30" {
		t.Fatalf("S1: %+v, want admitted with 10000.00 for 2026-04-30", x.Anchor)
	}
	if want := holdingsOf(500000, "VTI", int64(120_000_000)); !x.open.equal(want) {
		t.Errorf("S1's opening holdings are %+v, want %+v", x.open, want)
	}
	byDay := x.held.clone()
	byDay.add(a.sums.at(x.MarketDate), -1)
	for _, c := range []struct {
		day  nytime.Date
		want holdings
	}{
		{"2026-05-01", holdingsOf(754821, "VTI", int64(110_000_000))},
		{"2026-04-30", holdingsOf(1_004_821, "VTI", int64(100_000_000))},
		{"2026-04-29", holdingsOf(504500, "VTI", int64(120_000_000))},
		{"2026-04-27", holdingsOf(500000, "VTI", int64(120_000_000))},
	} {
		got := x.open.clone()
		got.add(a.sums.at(c.day), 1)
		if !got.equal(c.want) {
			t.Errorf("the end of %s is %+v, want %+v", c.day, got, c.want)
		}
		alone := byDay.clone()
		alone.add(a.sums.at(c.day), 1)
		if alone.cash != c.want.cash-4821 || !sameMicros(alone.micros, c.want.micros) {
			t.Errorf("by day alone, the end of %s is %+v, want 48.21 short of %+v", c.day, alone, c.want)
		}
	}
}

// sameMicros reports whether two maps of quantities are equal.
func sameMicros(a, b map[string]int64) bool { return holdings{micros: a}.equal(holdings{micros: b}) }

// A row is posted before or after an anchor's fetch by the posting rule.
// An API row with a time was posted at it, with certainty. Any other row
// was posted on its posted date: before a fetch on a later date and after
// one on an earlier date, with certainty; of a fetch on that date, before
// one at or after 16:00 New York, the evening snapshot, and after an
// earlier one, by assumption. A History row "as of" an earlier day may
// have been posted from 16:00 New York on that day to the end of its
// posted date, so a fetch in that window places it by its posted date, by
// assumption: a 16:05 fetch on the "as of" day, a 00:05 fetch after an
// evening's interest dated on the next business day (R4's first case), or
// a 00:05 fetch on the Saturday after a Friday's. A fetch before the
// window or after it is certain. An anchor notes as posting_assumed the
// rows whose window its fetch falls in, in R4's two cases: a 00:05
// snapshot after interest "as of" the evening before, and a 16:05
// snapshot with a row posted that day. An API row with a time and no day
// is posted at no time the store knows, and is kept out of the rows that
// are summed.
func TestPosting(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	interest := fileRow("C1.1", "2026-04-30", "2026-05-01", 321)
	sameDay := fileRow("C1.2", "2026-04-30", "2026-04-30", 100000)
	dividend := fileRow("C1.3", "2026-04-28", "2026-05-01", 4500)
	friday := fileRow("C1.4", "2026-05-01", "2026-05-04", 321)
	timed := apiRow("T1", "2026-04-30", at("2026-04-30", 21, 2), 321)
	untimed := apiRow("T2", "2026-04-30", time.Time{}, 100000)
	dayless := apiRow("T3", "", at("2026-04-30", 11, 0), 100)
	for _, c := range []struct {
		what            string
		x               history.ValRow
		fetched         time.Time
		before, assumed bool
	}{
		{"a History row of the day before an evening fetch", fileRow("C2.1", "2026-04-29", "2026-04-29", 1), at("2026-04-30", 16, 5), true, false},
		{"a History row of the day after an evening fetch", fileRow("C2.2", "2026-05-01", "2026-05-01", 1), at("2026-04-30", 16, 5), false, false},
		{"a History row of the day of an evening fetch", sameDay, at("2026-04-30", 16, 5), true, true},
		{"a History row of the day of a morning fetch", sameDay, at("2026-04-30", 9, 0), false, true},
		{"a History row of the day before a 00:05 fetch", sameDay, at("2026-05-01", 0, 5), true, false},
		{"interest as of the evening before a 00:05 fetch", interest, at("2026-05-01", 0, 5), false, true},
		{"interest as of the day of an evening fetch", interest, at("2026-04-30", 16, 5), false, true},
		{"interest as of the day of a fetch in session", interest, at("2026-04-30", 15, 0), false, false},
		{"interest as of the day before an evening fetch on its posted date", interest, at("2026-05-01", 16, 5), true, true},
		{"interest as of two days before a 00:05 fetch", interest, at("2026-05-02", 0, 5), true, false},
		{"a dividend as of two days before an evening fetch", dividend, at("2026-04-30", 20, 30), false, true},
		{"a dividend as of a day before a fetch in session on that day", dividend, at("2026-04-28", 11, 0), false, false},
		{"Friday's interest, dated Monday, and a 00:05 fetch on Saturday", friday, at("2026-05-02", 0, 5), false, true},
		{"Friday's interest, dated Monday, and a 00:05 fetch on Tuesday", friday, at("2026-05-05", 0, 5), true, false},
		{"an API row posted after the fetch", timed, at("2026-04-30", 20, 30), false, false},
		{"an API row posted at the fetch", timed, at("2026-04-30", 21, 2), true, false},
		{"an API row posted before the fetch", timed, at("2026-05-01", 0, 5), true, false},
		{"an API row of no time, and an evening fetch on its day", untimed, at("2026-04-30", 16, 5), true, true},
		{"an API row of no time, and a morning fetch on its day", untimed, at("2026-04-30", 9, 0), false, true},
		{"an API row of no time, and a 00:05 fetch after its day", untimed, at("2026-05-01", 0, 5), true, false},
		{"an API row of a time and no day, and an evening fetch after it", dayless, at("2026-04-30", 16, 5), false, false},
	} {
		r, err := newRow(&c.x)
		if err != nil {
			t.Fatal(err)
		}
		if before, assumed := r.postedBy(c.fetched); before != c.before || assumed != c.assumed {
			t.Errorf("%s: posted before %v, assumed %v; want %v, %v", c.what, before, assumed, c.before, c.assumed)
		}
	}
	if a := accounts(t, inputOf([]history.ValRow{dayless}, nil))[1]; len(a.rows) > 0 || len(a.unknown) != 1 {
		t.Errorf("an API row of a time and no day: in the rows %d times and among the unknown %d, want 0 and 1", len(a.rows), len(a.unknown))
	}

	for _, c := range []struct {
		what    string
		x       history.ValRow
		fetched time.Time
		open    int64
	}{
		// The interest was posted at about 21:00 on 04-30, before the
		// snapshot; its posted date places it after, which the note says.
		{"a 00:05 snapshot after interest as of the evening before", interest, at("2026-05-01", 0, 5), 100000},
		{"a 16:05 snapshot and a row posted that day", sameDay, at("2026-04-30", 16, 5), 0},
	} {
		s := snapshotOf(t, "S1", 1, c.fetched, 100000)
		x := anchorOf(t, accounts(t, inputOf([]history.ValRow{c.x}, nil, s))[1], "S1")
		if !slices.Equal(codes(x.Notes), []string{"posting_assumed"}) || !slices.Equal(x.Notes[0].Refs, []string{c.x.Ref}) ||
			x.open.cash != c.open {
			t.Errorf("%s: %+v, opening %+v; want %s noted posting_assumed, opening %d", c.what, x.Anchor, x.open, c.x.Ref, c.open)
		}
	}
}
