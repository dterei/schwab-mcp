package valuation

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// flat returns prices that price each instrument of closes at its close
// on every day, as a read P1 served it.
func flat(closes map[string]float64) *prices {
	p := &prices{ids: map[string]*instrumentPrices{}}
	for id, c := range closes {
		p.ids[id] = &instrumentPrices{otherwise: observation{price: &Price{Source: "close", PerUnit: c, From: "P1"}}}
	}
	return p
}

// valued returns the series of in from from to to, valued at now, priced
// by pr, with every day's holdings, failing the test if the engine cannot
// work it out.
func valued(t *testing.T, in *history.ValuationInput, from, to nytime.Date, now time.Time, pr *prices) *Series {
	t.Helper()
	var keep []nytime.Date
	for d := from; d <= to; d = mustDays(t, d, 1) {
		keep = append(keep, d)
	}
	s, _, err := compute(in, Options{From: from, To: to, Now: now, Holdings: keep}, pr)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// summary writes d as its mark, the path and the anchor its holdings come
// from, and the codes of its reasons or notes, as "exact at S1" or
// "rebuilt back S2 one_sided".
func summary(d Day) string {
	parts := []string{string(d.Mark)}
	if d.Path != "" {
		parts = append(parts, d.Path, d.Anchor)
	}
	return strings.Join(slices.Concat(parts, codes(d.Reasons), codes(d.Notes)), " ")
}

// dayOf returns account 1's day d of s.
func dayOf(t *testing.T, s *Series, d nytime.Date) Day {
	t.Helper()
	for _, x := range s.Accounts[0].Days {
		if x.Day == d {
			return x
		}
	}
	t.Fatalf("the series holds no day %s", d)
	return Day{}
}

// sameDays checks that account 1's days of s are summarized as want says,
// by runs of days written "2026-05-01" or "2026-05-01..2026-05-03".
func sameDays(t *testing.T, what string, s *Series, want map[string]string) {
	t.Helper()
	expected := map[nytime.Date]string{}
	for run, sum := range want {
		from, to, _ := strings.Cut(run, "..")
		if to == "" {
			to = from
		}
		for d := nytime.Date(from); d <= nytime.Date(to); d = mustDays(t, d, 1) {
			expected[d] = sum
		}
	}
	got := map[nytime.Date]string{}
	for _, d := range s.Accounts[0].Days {
		got[d.Day] = summary(d)
	}
	days := slices.Sorted(maps.Keys(got))
	for d := range expected {
		if _, ok := got[d]; !ok {
			days = append(days, d)
		}
	}
	for _, d := range days {
		if got[d] != expected[d] {
			t.Errorf("%s: %s is %q, want %q", what, d, got[d], expected[d])
		}
	}
}

// reasonOf returns the reason of the code of account 1's day d of s.
func reasonOf(t *testing.T, s *Series, d nytime.Date, code string) Reason {
	t.Helper()
	day := dayOf(t, s, d)
	for _, r := range slices.Concat(day.Reasons, day.Notes) {
		if r.Code == code {
			return r
		}
	}
	t.Fatalf("%s has no reason or note %s: %+v", d, code, day)
	return Reason{}
}

// A path reaches a day across covered days only (D16, D18). An uncovered
// run G breaks the path back from a later anchor to every day before G's
// last, while the end of that last day is reached, and the path forward
// from an earlier anchor to every day from G's first on; the days between
// two runs, that no path reaches, are missing not_whole, naming the run,
// as are the days after the last covered day. An anchor's own days are
// exact, its window covered.
//
// A row of unknown amount breaks what it enters by the affected-days rule:
// through an anchor fetched after it was posted, the days before its day;
// through one fetched before, its day and the days after. A row posted
// before S1 breaks S1's path back to the days before its day; one posted
// after S2 the path forward from S2 from its day; and one booked before S1
// and posted after it breaks the days from its day to S1's both ways, and
// S1's own days, which S2's path back reaches: S1 does not stand for them,
// and its figure stands beside them without a difference. A counted row of
// no day, which the store cannot place, breaks every path of its account,
// the anchors' own days among them. Of two anchors of one instant that agree
// (A5), the first stands for their days.
//
// A snapshot taken in session anchors holdings and stands for no day (D14):
// its session's days are rebuilt forward from it. One taken on a session's
// day from 04:00, before the session opens, as on Monday at 09:00, stands
// for the session before, and holds the rows posted that morning, such as
// a dividend booked on Monday and posted at 07:15: its days, and the paths
// from it, rest on Monday's rows as well, which undo the dividend, so they
// need Monday covered, and the window of Schwab's figure beside its days
// names the dividend, which it takes out; its days and the paths are noted
// history_not_established when api_file alone covers it. One taken at
// 00:05, before 04:00, may hold no row of its day but a fill of the
// overnight session, which probe Q2's default takes as the store holds
// it: it stands for the session before without its day covered, so that,
// of snapshots taken at 00:05 every night, as a schedule in Pacific time
// takes them, the newest weekday is exact once the days to it are covered,
// and one taken at 00:05 on Monday stands for Friday to Sunday while
// Monday is not covered. A day that no anchor stands for and no
// path reaches names what keeps each anchor that might stand for it from
// it, beside what breaks the paths: Sunday, after a Sunday row of unknown
// amount that Friday's anchor does not hold, and Monday not covered, names
// both, and has Friday's anchor's figure beside it, without a difference.
func TestPaths(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	s1 := snapshotOf(t, "S1", 1, at("2026-05-01", 20, 30), 100000)
	s2 := snapshotOf(t, "S2", 1, at("2026-05-15", 20, 30), 100000)
	now := at("2026-05-21", 12, 0)

	in := covering(inputOf(nil, nil, s1, s2), "api",
		dayRun{"2026-04-20", "2026-04-25"}, dayRun{"2026-04-28", "2026-05-06"}, dayRun{"2026-05-09", "2026-05-18"})
	s := valued(t, in, "2026-04-24", "2026-05-20", now, flat(nil))
	sameDays(t, "an uncovered G", s, map[string]string{
		"2026-04-24..2026-04-26": "missing not_whole",
		"2026-04-27..2026-04-30": "rebuilt back S1 one_sided",
		"2026-05-01..2026-05-03": "exact at S1",
		"2026-05-04..2026-05-06": "rebuilt forward S1 one_sided",
		"2026-05-07":             "missing not_whole",
		"2026-05-08..2026-05-14": "rebuilt back S2 one_sided",
		"2026-05-15..2026-05-17": "exact at S2",
		"2026-05-18":             "rebuilt forward S2 one_sided",
		"2026-05-19..2026-05-20": "missing not_whole",
	})
	for d, want := range map[nytime.Date]string{
		"2026-04-24": "no carrier covers 2026-04-26 to 2026-04-27, so no path crosses it",
		"2026-05-07": "no carrier covers 2026-05-07 to 2026-05-08, so no path crosses it",
		"2026-05-20": "no carrier covers the days from 2026-05-19 on, so no path crosses it",
	} {
		if r := reasonOf(t, s, d, "not_whole"); r.Text != want {
			t.Errorf("an uncovered G: %s is not_whole for %q, want %q", d, r.Text, want)
		}
	}
	if d := dayOf(t, s, "2026-05-08"); d.Cents == nil || *d.Cents != 100000 || d.Covered || dayOf(t, s, "2026-05-07").Covered {
		t.Errorf("an uncovered G: the end of its last day, 2026-05-08, is %+v, want rebuilt at 1000.00, and not covered; 2026-05-07 not covered either", d)
	}

	unknown := func(x history.ValRow) history.ValRow {
		x.AmountCents = nil
		return x
	}
	rows := []history.ValRow{
		unknown(apiRow("T1", "2026-04-27", at("2026-04-27", 11, 0), 0)),
		unknown(apiRow("T2", "2026-05-18", at("2026-05-18", 11, 0), 0)),
		unknown(apiRow("T3", "2026-04-29", at("2026-05-04", 7, 10), 0)),
	}
	in = covering(inputOf(rows, nil, s1, s2), "api", dayRun{"2026-04-20", "2026-05-25"})
	s = valued(t, in, "2026-04-24", "2026-05-20", now, flat(nil))
	sameDays(t, "rows of unknown amount", s, map[string]string{
		"2026-04-24..2026-04-26": "missing unknown_row",
		"2026-04-27..2026-04-28": "rebuilt back S1 one_sided",
		"2026-04-29..2026-04-30": "missing unknown_row",
		"2026-05-01..2026-05-14": "rebuilt back S2 one_sided",
		"2026-05-15..2026-05-17": "exact at S2",
		"2026-05-18..2026-05-20": "missing unknown_row",
	})
	for d, ref := range map[nytime.Date]string{"2026-04-26": "T1", "2026-04-29": "T3", "2026-04-30": "T3", "2026-05-18": "T2"} {
		if r := reasonOf(t, s, d, "unknown_row"); !slices.Equal(r.Refs, []string{ref}) || r.Text != "the store could not read "+ref+"'s amount" {
			t.Errorf("rows of unknown amount: %s is %+v, want unknown_row of %s", d, r, ref)
		}
	}
	// beside returns S1's figure without a difference.
	beside := &Schwab{Snapshot: "S1", FetchedAt: s1.FetchedAt, LiquidationCents: new(int64(100000))}
	for _, d := range []nytime.Date{"2026-05-01", "2026-05-02", "2026-05-03"} {
		if f := dayOf(t, s, d).Schwab; !reflect.DeepEqual(f, beside) {
			t.Errorf("rows of unknown amount: %s, S1's own day, which S2's path back gives, has Schwab's figure %+v, want %+v", d, f, beside)
		}
	}

	undated := apiRow("T4", "", at("2026-04-30", 11, 0), 100)
	in = covering(inputOf([]history.ValRow{undated}, nil, s1, s2), "api", dayRun{"2026-04-20", "2026-05-25"})
	s = valued(t, in, "2026-04-24", "2026-05-20", now, flat(nil))
	sameDays(t, "a row of no day", s, map[string]string{"2026-04-24..2026-05-20": "missing unknown_row"})
	if r := reasonOf(t, s, "2026-05-15", "unknown_row"); !slices.Equal(r.Refs, []string{"T4"}) || r.Text != "the store could not read T4's day" {
		t.Errorf("a row of no day: 2026-05-15 is %+v, want unknown_row of T4", r)
	}

	twin := func(ref string) history.ValSnapshot {
		v := snapshotOf(t, ref, 1, s2.FetchedAt, 100000)
		v.Flags = []string{"snapshot_conflict"}
		return v
	}
	in = covering(inputOf(nil, nil, s1, twin("S2"), twin("S3")), "api", dayRun{"2026-04-20", "2026-05-25"})
	sameDays(t, "two anchors of one instant", valued(t, in, "2026-05-14", "2026-05-18", now, flat(nil)), map[string]string{
		"2026-05-14":             "rebuilt forward S1",
		"2026-05-15..2026-05-17": "exact at S2",
		"2026-05-18":             "rebuilt forward S2 one_sided",
	})

	monday := snapshotOf(t, "S1", 1, at("2026-05-04", 20, 30), 100000)
	tuesday := snapshotOf(t, "S2", 1, at("2026-05-05", 11, 0), 100000)
	in = covering(inputOf(nil, nil, monday, tuesday), "api", dayRun{"2026-04-27", "2026-05-10"})
	sameDays(t, "a snapshot in session", valued(t, in, "2026-05-04", "2026-05-06", now, flat(nil)), map[string]string{
		"2026-05-04":             "exact at S1",
		"2026-05-05..2026-05-06": "rebuilt forward S2 one_sided",
	})

	vti := flat(map[string]float64{"VTI": 250})
	morning := snapshotOf(t, "S1", 1, at("2026-05-04", 9, 0), 112345, held{"VTI", 10_000_000, 250})
	dividend := apiRow("T5", "2026-05-04", at("2026-05-04", 7, 15), 12345)
	in = covering(inputOf([]history.ValRow{dividend}, nil, morning), "api", dayRun{"2026-04-27", "2026-05-10"})
	s = valued(t, in, "2026-04-29", "2026-05-04", now, vti)
	sameDays(t, "a snapshot on Monday before the open", s, map[string]string{
		"2026-04-29..2026-04-30": "rebuilt back S1 one_sided",
		"2026-05-01..2026-05-03": "exact at S1",
		"2026-05-04":             "rebuilt forward S1 one_sided",
	})
	for _, d := range s.Accounts[0].Days {
		// Monday holds the dividend; the days before it do not.
		want := int64(350000)
		if d.Day == "2026-05-04" {
			want = 362345
		}
		if d.Cents == nil || *d.Cents != want {
			t.Errorf("a snapshot on Monday before the open: %s is %+v, want %d cents", d.Day, d, want)
		}
	}
	if f := dayOf(t, s, "2026-05-02").Schwab; f == nil || !slices.Equal(f.WindowRefs, []string{"T5"}) || f.WindowCents != -12345 || worth(f.DiffCents) != "-123.45" {
		t.Errorf("a snapshot on Monday before the open: Saturday has Schwab's figure %+v, want -123.45 from S1's, T5's in the window", f)
	}
	in = covering(covering(inputOf([]history.ValRow{dividend}, nil, morning), "api", dayRun{"2026-04-27", "2026-05-03"}), "api_file", dayRun{"2026-05-04", "2026-05-10"})
	sameDays(t, "a snapshot on Monday before the open, api_file alone covering Monday", valued(t, in, "2026-04-29", "2026-05-04", now, vti), map[string]string{
		"2026-04-29..2026-04-30": "rebuilt back S1 one_sided history_not_established",
		"2026-05-01..2026-05-03": "exact at S1 history_not_established",
		"2026-05-04":             "rebuilt forward S1 one_sided history_not_established",
	})
	in = covering(inputOf(nil, nil, morning), "api", dayRun{"2026-04-27", "2026-05-03"})
	s = valued(t, in, "2026-04-29", "2026-05-04", now, vti)
	sameDays(t, "a snapshot on Monday before the open, Monday not covered", s, map[string]string{"2026-04-29..2026-05-04": "missing not_whole"})
	if r := reasonOf(t, s, "2026-05-01", "not_whole"); r.Text != "no carrier covers the days from 2026-05-04 on, so no path crosses it" {
		t.Errorf("a snapshot on Monday before the open, Monday not covered: 2026-05-01 is not_whole for %q", r.Text)
	}
	in = covering(inputOf(nil, nil, snapshotOf(t, "S1", 1, at("2026-05-04", 0, 5), 100000)), "api", dayRun{"2026-04-27", "2026-05-03"})
	sameDays(t, "a snapshot at 00:05 on Monday, Monday not covered", valued(t, in, "2026-04-29", "2026-05-04", now, flat(nil)), map[string]string{
		"2026-04-29..2026-04-30": "rebuilt back S1 one_sided",
		"2026-05-01..2026-05-03": "exact at S1",
		"2026-05-04":             "missing not_whole",
	})
	var nightly []history.ValSnapshot
	for i, d := range []nytime.Date{"2026-05-02", "2026-05-03", "2026-05-04", "2026-05-05", "2026-05-06"} {
		nightly = append(nightly, snapshotOf(t, fmt.Sprintf("S%d", i+1), 1, at(d, 0, 5), 100000))
	}
	// A read sent after Tuesday ended covers the days to Tuesday.
	in = covering(inputOf(nil, nil, nightly...), "api", dayRun{"2026-04-27", "2026-05-05"})
	s = valued(t, in, "2026-05-01", "2026-05-05", at("2026-05-06", 0, 10), flat(nil))
	sameDays(t, "snapshots at 00:05 every night", s, map[string]string{
		"2026-05-01..2026-05-03": "exact at S1",
		"2026-05-04":             "exact at S4",
		"2026-05-05":             "exact at S5",
	})
	if i := slices.IndexFunc(s.Stretches, func(x Stretch) bool { return !x.Crossable || !x.Agrees }); i >= 0 {
		t.Errorf("snapshots at 00:05 every night: %+v, want every stretch crossable and agreeing", s.Stretches[i])
	}

	sunday := unknown(apiRow("T6", "2026-05-03", at("2026-05-03", 12, 0), 0))
	in = covering(inputOf([]history.ValRow{sunday}, nil, s1, snapshotOf(t, "S2", 1, at("2026-05-04", 9, 0), 100000)), "api", dayRun{"2026-04-27", "2026-05-03"})
	s = valued(t, in, "2026-05-01", "2026-05-03", now, flat(nil))
	sameDays(t, "a Sunday row of unknown amount, Monday not covered", s, map[string]string{
		"2026-05-01..2026-05-02": "exact at S1",
		"2026-05-03":             "missing unknown_row not_whole",
	})
	if f := dayOf(t, s, "2026-05-03").Schwab; !reflect.DeepEqual(f, beside) {
		t.Errorf("a Sunday row of unknown amount, Monday not covered: Sunday has Schwab's figure %+v, want %+v", f, beside)
	}
}

// A crossable stretch that does not agree makes its days missing, its
// inner days and its first anchor's days (D17), with the anchors and what
// the rows leave unexplained, which its candidates may explain; its second
// anchor's days keep their mark. In RM's example 2, S1 and S2 a week
// apart, a held-out deposit of 250.00 leaves S2 250.00 over: 05-01 to
// 05-07 are missing and 05-08 exact, while S0 and S3, a week either side,
// agree with their neighbours. 05-01 to 05-03 are S1's own days, which it
// does not stand for, so that its figure, its liquidation value, stands
// beside them without a difference, to compare with what the stretch's
// candidates would make of them. The same stretch with 05-05 not covered,
// and no row of the 250.00, which must then have come on 05-05, cannot be
// crossed, and voids nothing: its days are rebuilt one way or the other,
// 05-05 itself from S2, whose path back crosses the days after it.
//
// Of two anchors of one market date, the first's days are the second's,
// and missing too (D19): S1 on Friday at 16:05, and S2 at 00:05 on
// Saturday, which holds 5.00 more, leave Friday to Sunday missing, and S3,
// on Monday, keeps its day. Of three, S1 at 16:05 and S2 at 20:30 on
// Friday, which agree, and S3 at 00:05 on Saturday, which holds what the
// store lacks, Friday to Sunday are missing for S2 to S3, as they must
// be, since the rows cannot tell two cases apart: S3 holding interest of
// 1.23 posted at 21:00 and booked on Friday is right for those days, and
// S1 and S2 are not; S3 holding a sale of 1 VTI at 260.00 made that
// evening and booked on Monday (probe Q2) is wrong for them, and S1 and
// S2 are right. Of two taken at 00:05 on Tuesday and on Wednesday, the
// second holding interest of 1.23 posted at 21:00 and booked on Tuesday
// that the store lacks, Monday, the first's day, is missing, and Tuesday,
// the second's, is exact with the interest: the second holds no row of
// Wednesday, the day it was taken.
//
// A second anchor taken on a session's day from 04:00, before it opens,
// may hold rows booked on that day, such as a dividend of 123.45 posted on
// Monday at 07:15 that the store lacks: the stretch to it can be crossed
// only when Monday is covered as well, and then its days before Monday are
// missing too, since such a row would be what the rows do not explain. Not
// covered, S1 stands for Friday to Sunday.
func TestFailingStretch(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	snapshots := []history.ValSnapshot{
		snapshotOf(t, "S0", 1, at("2026-04-24", 20, 30), 754821, held{"VTI", 110_000_000, 250}),
		snapshotOf(t, "S1", 1, at("2026-05-01", 20, 30), 754821, held{"VTI", 110_000_000, 250}),
		snapshotOf(t, "S2", 1, at("2026-05-08", 20, 30), 779781, held{"VTI", 114_000_000, 250}),
		snapshotOf(t, "S3", 1, at("2026-05-15", 20, 30), 779781, held{"VTI", 114_000_000, 250}),
	}
	rows := []history.ValRow{
		apiRow("T1", "2026-05-04", at("2026-05-04", 10, 0), 100000),
		apiRow("T2", "2026-05-05", at("2026-05-05", 11, 0), -100040, vtiMove(4_000_000)),
	}
	deposit := fileRow("C1.1", "2026-05-06", "2026-05-06", 25000)
	deposit.Kind, deposit.CountedWhy, deposit.Flags = "MoneyLink Deposit", "held_out", []string{"held_out"}
	now := at("2026-05-18", 12, 0)
	vti := flat(map[string]float64{"VTI": 250})

	in := covering(inputOf(rows, []history.ValRow{deposit}, snapshots...), "api", dayRun{"2026-04-20", "2026-05-20"})
	s := valued(t, in, "2026-04-24", "2026-05-17", now, vti)
	sameDays(t, "RM's example 2", s, map[string]string{
		"2026-04-24..2026-04-26": "exact at S0",
		"2026-04-27..2026-04-30": "rebuilt forward S0",
		"2026-05-01..2026-05-07": "missing disagrees",
		"2026-05-08..2026-05-10": "exact at S2",
		"2026-05-11..2026-05-14": "rebuilt forward S2",
		"2026-05-15..2026-05-17": "exact at S3",
	})
	want := Reason{
		Code: "disagrees", Refs: []string{"S1", "S2"},
		Text: "S1 to S2 does not agree: the rows posted between them leave 250.00 of cash unexplained, which its candidates may explain",
	}
	if r := reasonOf(t, s, "2026-05-01", "disagrees"); !sameReason(r, want) {
		t.Errorf("RM's example 2: 05-01 is %+v, want %+v", r, want)
	}
	if d := dayOf(t, s, "2026-05-08"); d.Cents == nil || *d.Cents != 779781+2850000 {
		t.Errorf("RM's example 2: 05-08 is %+v, want exact at 36,297.81", d)
	}
	if i := slices.IndexFunc(s.Stretches, func(x Stretch) bool { return x.From == "S1" }); i < 0 || s.Stretches[i].Agrees ||
		len(s.Stretches[i].Candidates) != 1 || !s.Stretches[i].Candidates[0].Explains {
		t.Errorf("RM's example 2: the stretches are %+v, want S1 to S2 not agreeing, with C1.1 explaining it", s.Stretches)
	}
	for _, d := range []nytime.Date{"2026-05-01", "2026-05-02", "2026-05-03"} {
		want := &Schwab{Snapshot: "S1", FetchedAt: at("2026-05-01", 20, 30).UTC(), LiquidationCents: new(int64(754821 + 2750000))}
		if f := dayOf(t, s, d).Schwab; !reflect.DeepEqual(f, want) {
			t.Errorf("RM's example 2: %s, S1's own day, has Schwab's figure %+v, want %+v, without a difference", d, f, want)
		}
	}
	if f := dayOf(t, s, "2026-05-04").Schwab; f != nil {
		t.Errorf("RM's example 2: 2026-05-04, no anchor's own day, has Schwab's figure %+v", f)
	}

	in = covering(inputOf(rows, nil, snapshots...), "api", dayRun{"2026-04-20", "2026-05-04"}, dayRun{"2026-05-06", "2026-05-20"})
	s = valued(t, in, "2026-05-01", "2026-05-10", now, vti)
	sameDays(t, "RM's example 2 with 05-05 not covered", s, map[string]string{
		"2026-05-01..2026-05-03": "exact at S1",
		"2026-05-04":             "rebuilt forward S1 one_sided",
		"2026-05-05..2026-05-07": "rebuilt back S2 one_sided",
		"2026-05-08..2026-05-10": "exact at S2",
	})
	if d := dayOf(t, s, "2026-05-05"); d.CashCents == nil || *d.CashCents != 779781 {
		t.Errorf("RM's example 2 with 05-05 not covered: 05-05 is %+v, want its cash 7,797.81, the 250.00 come that day", d)
	}

	cents := func(s *Series, d nytime.Date) int64 {
		if day := dayOf(t, s, d); day.Cents != nil {
			return *day.Cents
		}
		return -1
	}
	week := dayRun{"2026-04-27", "2026-05-10"}
	in = covering(inputOf(nil, nil,
		snapshotOf(t, "S1", 1, at("2026-05-01", 16, 5), 100000),
		snapshotOf(t, "S2", 1, at("2026-05-02", 0, 5), 100500),
		snapshotOf(t, "S3", 1, at("2026-05-04", 20, 30), 100500),
	), "api", week)
	s = valued(t, in, "2026-05-01", "2026-05-04", now, vti)
	sameDays(t, "two anchors of one market date", s, map[string]string{"2026-05-01..2026-05-03": "missing disagrees", "2026-05-04": "exact at S3"})
	if r := reasonOf(t, s, "2026-05-02", "disagrees"); !slices.Equal(r.Refs, []string{"S1", "S2"}) || s.Stretches[0].Agrees || !s.Stretches[0].Crossable {
		t.Errorf("two anchors of one market date: 2026-05-02 is %+v, and the stretches are %+v; want disagrees of S1 to S2, crossable and not agreeing",
			r, s.Stretches)
	}
	if c := cents(s, "2026-05-04"); c != 100500 {
		t.Errorf("two anchors of one market date: 2026-05-04 is worth %d cents, want 100500", c)
	}
	for _, c := range []struct {
		what          string
		cents, micros int64
	}{
		{"three anchors of one market date, S3 holding interest booked on Friday", 100123, 10_000_000},
		{"three anchors of one market date, S3 holding an evening's sale booked on Monday", 126000, 9_000_000},
	} {
		in = covering(inputOf(nil, nil,
			snapshotOf(t, "S1", 1, at("2026-05-01", 16, 5), 100000, held{"VTI", 10_000_000, 250}),
			snapshotOf(t, "S2", 1, at("2026-05-01", 20, 30), 100000, held{"VTI", 10_000_000, 250}),
			snapshotOf(t, "S3", 1, at("2026-05-02", 0, 5), c.cents, held{"VTI", c.micros, 250}),
		), "api", week)
		s = valued(t, in, "2026-05-01", "2026-05-03", now, vti)
		sameDays(t, c.what, s, map[string]string{"2026-05-01..2026-05-03": "missing disagrees"})
		if r := reasonOf(t, s, "2026-05-01", "disagrees"); !slices.Equal(r.Refs, []string{"S2", "S3"}) {
			t.Errorf("%s: 2026-05-01 is %+v, want disagrees of S2 to S3", c.what, r)
		}
	}
	in = covering(inputOf(nil, nil,
		snapshotOf(t, "S1", 1, at("2026-05-05", 0, 5), 100000),
		snapshotOf(t, "S2", 1, at("2026-05-06", 0, 5), 100123),
	), "api", dayRun{"2026-04-27", "2026-05-05"})
	s = valued(t, in, "2026-05-04", "2026-05-05", at("2026-05-06", 0, 10), vti)
	sameDays(t, "two anchors at 00:05 on weekdays", s, map[string]string{"2026-05-04": "missing disagrees", "2026-05-05": "exact at S2"})
	if c := cents(s, "2026-05-05"); c != 100123 || !s.Stretches[0].Crossable {
		t.Errorf("two anchors at 00:05 on weekdays: 2026-05-05 is worth %d cents, and the stretches are %+v; want 100123, S1 to S2 crossable",
			c, s.Stretches)
	}

	friday := snapshotOf(t, "S1", 1, at("2026-05-01", 20, 30), 100000, held{"VTI", 10_000_000, 250})
	morning := snapshotOf(t, "S2", 1, at("2026-05-04", 9, 0), 112345, held{"VTI", 10_000_000, 250})
	s = valued(t, covering(inputOf(nil, nil, friday, morning), "api", dayRun{"2026-04-27", "2026-05-03"}), "2026-04-29", "2026-05-03", now, vti)
	sameDays(t, "a stretch to Monday before the open, Monday not covered", s, map[string]string{
		"2026-04-29..2026-04-30": "rebuilt back S1 one_sided",
		"2026-05-01..2026-05-03": "exact at S1",
	})
	if c := cents(s, "2026-05-02"); c != 350000 || s.Stretches[0].Crossable {
		t.Errorf("a stretch to Monday before the open, Monday not covered: 2026-05-02 is worth %d cents, and the stretches are %+v; "+
			"want 350000, S1 to S2 not crossable", c, s.Stretches)
	}
	s = valued(t, covering(inputOf(nil, nil, friday, morning), "api", week), "2026-04-29", "2026-05-04", now, vti)
	sameDays(t, "a stretch to Monday before the open", s, map[string]string{
		"2026-04-29..2026-04-30": "rebuilt back S1 one_sided",
		"2026-05-01..2026-05-03": "missing disagrees",
		"2026-05-04":             "rebuilt forward S2 one_sided",
	})
	if c := cents(s, "2026-05-04"); c != 362345 {
		t.Errorf("a stretch to Monday before the open: 2026-05-04 is worth %d cents, want 362345", c)
	}
}

// An exact day's window, the rows posted between its anchor's fetch and
// the end of the day, is confirmed (D19) when (a) the anchor was fetched
// after the day ended, as a snapshot taken on Monday before the open is
// for Friday and the weekend, whose days to Monday are covered, so that it
// stands for them; (b) a carrier covers every day from the anchor's market
// date to the day; or (c) every stretch from the anchor to the first
// anchor fetched after the day ended agrees, crossable or not, as S1 to
// S2, taken at 00:05 on Saturday, does for Friday, and S1 to S2 to S3 for
// the weekend. Otherwise the day stays exact, noted unconfirmed: the
// newest anchor's days, the days that coverage leaves out, and the
// weekend when S3 holds a dollar more than S2.
func TestConfirmation(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	friday := snapshotOf(t, "S1", 1, at("2026-05-01", 20, 30), 100000)
	saturday := snapshotOf(t, "S2", 1, at("2026-05-02", 0, 5), 100000)
	monday := func(cents int64) history.ValSnapshot { return snapshotOf(t, "S3", 1, at("2026-05-04", 20, 30), cents) }
	now := at("2026-05-05", 12, 0)
	for _, c := range []struct {
		what string
		in   *history.ValuationInput
		to   nytime.Date
		want map[string]string
	}{
		{
			"no later anchor and no coverage", inputOf(nil, nil, friday), "2026-05-03",
			map[string]string{"2026-05-01..2026-05-03": "exact at S1 unconfirmed"},
		},
		{
			"(a) a snapshot on Monday before the open",
			covering(inputOf(nil, nil, snapshotOf(t, "S1", 1, at("2026-05-04", 9, 0), 100000)), "api", dayRun{"2026-05-02", "2026-05-04"}), "2026-05-03",
			map[string]string{"2026-05-01..2026-05-03": "exact at S1"},
		},
		{
			"(b) coverage of Friday and Saturday", covering(inputOf(nil, nil, friday), "api_file", dayRun{"2026-05-01", "2026-05-02"}), "2026-05-03",
			map[string]string{"2026-05-01..2026-05-02": "exact at S1", "2026-05-03": "exact at S1 unconfirmed"},
		},
		{
			"(c) stretches that agree", inputOf(nil, nil, friday, saturday, monday(100000)), "2026-05-04",
			map[string]string{"2026-05-01..2026-05-03": "exact at S1", "2026-05-04": "exact at S3 unconfirmed"},
		},
		{
			"(c) a stretch that does not agree", inputOf(nil, nil, friday, saturday, monday(100100)), "2026-05-04",
			map[string]string{"2026-05-01": "exact at S1", "2026-05-02..2026-05-03": "exact at S1 unconfirmed", "2026-05-04": "exact at S3 unconfirmed"},
		},
	} {
		sameDays(t, c.what, valued(t, c.in, "2026-05-01", c.to, now, flat(nil)), c.want)
	}
	r := reasonOf(t, valued(t, inputOf(nil, nil, friday), "2026-05-01", "2026-05-01", now, flat(nil)), "2026-05-01", "unconfirmed")
	if want := "S1 was fetched before the end of 2026-05-01, and nothing confirms the rows posted from then to the end of the day: " +
		"no carrier covers every day from 2026-05-01 to it, and no snapshot fetched after it is reached through stretches that agree"; r.Text != want || !slices.Equal(r.Refs, []string{"S1"}) {
		t.Errorf("unconfirmed: %+v, want %q of S1", r, want)
	}
}

// Every calendar day is valued (D20): a snapshot taken on Friday evening,
// or at 00:05 on Saturday, stands for Friday, Saturday and Sunday, and one
// taken on the Thursday before Good Friday, a holiday, for Thursday to
// Sunday, while the Monday after is not covered. One taken in session, on
// Tuesday at 11:00, stands for no day, not even its session's. The last day
// is the last that has ended when the series is valued: Thursday at 15:59
// on Friday, Friday from 16:00, its session closed, and Saturday on
// Saturday morning, which has no session; a To after it is cut to it. Days
// before the calendar's first session, on 2000-01-03, are before_calendar,
// all of them one issue of one run, whose text names no day. Without From,
// the series starts on the first day that a path reaches: the day before
// the run of coverage that holds an anchor's market date. A series needs
// Now, dates, and a first day not after its last.
func TestCalendarDays(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	for _, c := range []struct {
		what     string
		snapshot history.ValSnapshot
		from, to nytime.Date
		want     map[string]string
	}{
		{
			"a Friday evening's", snapshotOf(t, "S1", 1, at("2026-05-01", 20, 30), 100000), "2026-05-01", "2026-05-04",
			map[string]string{"2026-05-01..2026-05-03": "exact at S1 unconfirmed", "2026-05-04": "missing not_whole"},
		},
		{
			"a Saturday's at 00:05", snapshotOf(t, "S1", 1, at("2026-05-02", 0, 5), 100000), "2026-05-01", "2026-05-04",
			map[string]string{"2026-05-01": "exact at S1", "2026-05-02..2026-05-03": "exact at S1 unconfirmed", "2026-05-04": "missing not_whole"},
		},
		{
			"the Thursday's before Good Friday", snapshotOf(t, "S1", 1, at("2026-04-02", 20, 30), 100000), "2026-04-02", "2026-04-06",
			map[string]string{"2026-04-02..2026-04-05": "exact at S1 unconfirmed", "2026-04-06": "missing not_whole"},
		},
		{
			"the calendar's first session's", snapshotOf(t, "S1", 1, at("2000-01-03", 20, 30), 100000), "1999-12-30", "2000-01-03",
			map[string]string{"1999-12-30..2000-01-02": "missing before_calendar", "2000-01-03": "exact at S1 unconfirmed"},
		},
		{
			"a Tuesday's at 11:00, in session", snapshotOf(t, "S1", 1, at("2026-05-05", 11, 0), 100000), "2026-05-04", "2026-05-06",
			map[string]string{"2026-05-04": "missing before_history", "2026-05-05..2026-05-06": "missing not_whole"},
		},
	} {
		now := at(mustDays(t, c.to, 1), 12, 0)
		sameDays(t, c.what, valued(t, inputOf(nil, nil, c.snapshot), c.from, c.to, now, flat(nil)), c.want)
	}
	first := inputOf(nil, nil, snapshotOf(t, "S1", 1, at("2000-01-03", 20, 30), 100000))
	want := []Issue{{
		AccountID: 1, Code: "before_calendar", Runs: [][2]nytime.Date{{"1999-12-27", "2000-01-02"}}, Days: 7, Recovers: 7,
		Text: "no session's closes price a day before the NYSE calendar's first session, on 2000-01-03",
		Fix:  "none: no session's closes price a day before 2000-01-03, the NYSE calendar's first session",
	}}
	if s := valued(t, first, "1999-12-27", "2000-01-03", at("2000-01-04", 12, 0), flat(nil)); !reflect.DeepEqual(s.Issues, want) {
		t.Errorf("the days before the calendar: the issues are\n%+v\nwant\n%+v", s.Issues, want)
	}

	in := covering(inputOf(nil, nil, snapshotOf(t, "S1", 1, at("2026-05-01", 20, 30), 100000)), "api", dayRun{"2026-04-27", "2026-05-10"})
	for _, c := range []struct {
		o        Options
		from, to nytime.Date
	}{
		{Options{Now: at("2026-05-01", 15, 59)}, "2026-04-26", "2026-04-30"},
		{Options{Now: at("2026-05-01", 16, 0)}, "2026-04-26", "2026-05-01"},
		{Options{Now: at("2026-05-02", 10, 0)}, "2026-04-26", "2026-05-02"},
		{Options{From: "2026-04-28", To: "2026-05-05", Now: at("2026-05-02", 10, 0)}, "2026-04-28", "2026-05-02"},
	} {
		s, _, err := compute(in, c.o, flat(nil))
		if err != nil {
			t.Errorf("valued at %v, from %q to %q: %v", c.o.Now, c.o.From, c.o.To, err)
			continue
		}
		if s.From != c.from || s.To != c.to || len(s.Accounts[0].Days) != int(nyAt(t, c.to, 0, 0).Sub(nyAt(t, c.from, 0, 0)).Hours()/24)+1 {
			t.Errorf("valued at %v, from %q to %q: from %s to %s; want every day from %s to %s", c.o.Now, c.o.From, c.o.To, s.From, s.To, c.from, c.to)
		}
	}
	for what, o := range map[string]Options{
		"no Now":           {To: "2026-05-01"},
		"From no date":     {From: "May 1", Now: at("2026-05-02", 12, 0)},
		"From after To":    {From: "2026-05-02", To: "2026-05-01", Now: at("2026-05-03", 12, 0)},
		"From after Now's": {From: "2026-05-03", Now: at("2026-05-02", 12, 0)},
	} {
		if _, _, err := compute(in, o, flat(nil)); err == nil {
			t.Errorf("%s: no error", what)
		}
	}
}

// A table of a series shows its first and last days, and between them each
// day, each Sunday or each month's last day; when not told which, each day
// of a span of up to 62 days, and each month's last day of a longer one,
// whose first and last days are rows too though neither is a month's last.
// A span that is not one, of days that are not dates or the wrong way
// round, has no rows.
func TestRowDays(t *testing.T) {
	t.Parallel()
	days := func(from, to nytime.Date) []nytime.Date {
		var out []nytime.Date
		for d := from; d <= to; d = mustDays(t, d, 1) {
			out = append(out, d)
		}
		return out
	}
	for _, c := range []struct {
		from, to nytime.Date
		every    string
		want     []nytime.Date
	}{
		{"2026-11-01", "2026-11-04", "day", days("2026-11-01", "2026-11-04")},
		{"2026-11-01", "2026-11-04", "", days("2026-11-01", "2026-11-04")},
		{"2026-10-02", "2026-12-02", "", days("2026-10-02", "2026-12-02")},
		{"2026-10-01", "2026-12-02", "", []nytime.Date{"2026-10-01", "2026-10-31", "2026-11-30", "2026-12-02"}},
		{"2026-11-03", "2026-11-24", "week", []nytime.Date{"2026-11-03", "2026-11-08", "2026-11-15", "2026-11-22", "2026-11-24"}},
		{"2026-11-08", "2026-11-22", "week", []nytime.Date{"2026-11-08", "2026-11-15", "2026-11-22"}},
		{"2026-01-15", "2026-03-31", "month", []nytime.Date{"2026-01-15", "2026-01-31", "2026-02-28", "2026-03-31"}},
		{"2026-11-13", "2026-11-13", "month", []nytime.Date{"2026-11-13"}},
		{"2026-11-14", "2026-11-13", "day", nil},
		{"Nov 1", "2026-11-13", "day", nil},
		{"2026-11-01", "2026-11-31", "day", nil},
	} {
		if got := RowDays(c.from, c.to, c.every); !slices.Equal(got, c.want) {
			t.Errorf("RowDays(%s, %s, %q) = %v, want %v", c.from, c.to, c.every, got, c.want)
		}
	}
}

// Before its history and after (D30). An account that held nothing before
// the first day that a carrier covers, as the path back from its anchor
// shows, is rebuilt at 0 on the day before, noted empty_before_history:
// its start, as far as the store knows; the days before that are missing,
// before_history. One that held shares before its history is rebuilt with
// them that day, unnoted. The last day of a gap inside the account's
// history, reached back with nothing held, is rebuilt at 0 but not noted
// empty_before_history, since a carrier covers days before it.
//
// After the last anchor, a path forward over covered days that sells
// everything and withdraws the cash is rebuilt at 0, its History sale's
// dust taken as 0, so that no price is needed. A holding is dust when it is
// within 50 millionths of 0 for each History row of it on the path: 50
// millionths left by one History sale is, 51 is not, and is priced; and 80
// left by a History sale is not, though an API sale is on the path too and
// a History buy before the anchor is off it: only History rows on the path
// count. A History row counts on the side of the anchor's fetch that the
// posting rule places it, whatever side Schwab posted it on: 36 millionths
// that an anchor fetched at 13:15 holds, inside the posting window of a
// History journal of 0.0000 posted that day, which the rule places after
// the fetch, are dust on the path forward to the journal's day, which a
// stretch that agrees either way settles, though Schwab may have posted the
// journal before the fetch, so that the account held them.
func TestBeforeHistory(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	rows := []history.ValRow{
		apiRow("T1", "2026-04-28", at("2026-04-28", 10, 0), 500000),
		apiRow("T2", "2026-04-29", at("2026-04-29", 10, 0), -250000, vtiMove(10_000_000)),
	}
	now := at("2026-05-02", 12, 0)
	vti := flat(map[string]float64{"VTI": 250})
	for _, c := range []struct {
		what   string
		shares int64
		want   map[string]string
		cents  int64
	}{
		{
			"empty before its history", 10_000_000,
			map[string]string{
				"2026-04-22..2026-04-25": "missing before_history",
				"2026-04-26":             "rebuilt back S1 one_sided empty_before_history",
				"2026-04-27..2026-04-30": "rebuilt back S1 one_sided",
				"2026-05-01":             "exact at S1",
			},
			0,
		},
		{
			"5 VTI before its history", 15_000_000,
			map[string]string{
				"2026-04-22..2026-04-25": "missing before_history",
				"2026-04-26..2026-04-30": "rebuilt back S1 one_sided",
				"2026-05-01":             "exact at S1",
			},
			125000,
		},
	} {
		s1 := snapshotOf(t, "S1", 1, at("2026-05-01", 20, 30), 250000, held{"VTI", c.shares, 250})
		s := valued(t, covering(inputOf(rows, nil, s1), "api", dayRun{"2026-04-27", "2026-05-10"}), "2026-04-22", "2026-05-01", now, vti)
		sameDays(t, c.what, s, c.want)
		if d := dayOf(t, s, "2026-04-26"); d.Cents == nil || *d.Cents != c.cents {
			t.Errorf("%s: 2026-04-26 is %+v, want %d cents", c.what, d, c.cents)
		}
		if r := reasonOf(t, s, "2026-04-25", "before_history"); r.Text != "no carrier covers a day of the account before 2026-04-27, where its history, as the store holds it, starts" {
			t.Errorf("%s: 2026-04-25 is before_history for %q", c.what, r.Text)
		}
	}

	s1 := snapshotOf(t, "S1", 1, at("2026-05-01", 20, 30), 250000, held{"VTI", 10_000_000, 250})
	in := covering(inputOf(rows, nil, s1), "api", dayRun{"2026-04-20", "2026-04-25"}, dayRun{"2026-04-28", "2026-05-10"})
	s := valued(t, in, "2026-04-22", "2026-05-01", now, vti)
	sameDays(t, "a gap inside its history", s, map[string]string{
		"2026-04-22..2026-04-26": "missing not_whole",
		"2026-04-27..2026-04-30": "rebuilt back S1 one_sided",
		"2026-05-01":             "exact at S1",
	})
	if d := dayOf(t, s, "2026-04-27"); d.Cents == nil || *d.Cents != 0 {
		t.Errorf("a gap inside its history: 2026-04-27 is %+v, want rebuilt at 0", d)
	}

	// VTI has a close of 2026-05-01's session only.
	pr := &prices{ids: map[string]*instrumentPrices{"VTI": {
		sessions:  map[nytime.Date]observation{"2026-05-01": {price: &Price{Source: "close", Session: "2026-05-01", PerUnit: 250, From: "P1"}}},
		otherwise: observation{reasons: []Reason{{Code: "no_candle", IDs: []string{"VTI"}, Text: "no close"}}},
	}}}
	rows = []history.ValRow{
		fileRow("C1.1", "2026-05-04", "2026-05-04", 30864, vtiMove(-1_234_600)),
		apiRow("T1", "2026-05-05", at("2026-05-05", 10, 0), -30864),
	}
	s1 = snapshotOf(t, "S1", 1, at("2026-05-01", 20, 30), 0, held{"VTI", 1_234_567, 250})
	s = valued(t, covering(inputOf(rows, nil, s1), "api", dayRun{"2026-04-27", "2026-05-10"}), "2026-05-01", "2026-05-08", at("2026-05-09", 12, 0), pr)
	sameDays(t, "everything sold after the last anchor", s, map[string]string{
		"2026-05-01..2026-05-03": "exact at S1",
		"2026-05-04..2026-05-08": "rebuilt forward S1 one_sided dust",
	})
	for d, cents := range map[nytime.Date]int64{"2026-05-04": 30864, "2026-05-05": 0, "2026-05-08": 0} {
		if day := dayOf(t, s, d); day.Cents == nil || *day.Cents != cents || len(day.Holdings) != 0 {
			t.Errorf("everything sold after the last anchor: %s is %+v, want %d cents and no holding", d, day, cents)
		}
	}
	want := Reason{
		Code: "dust", IDs: []string{"VTI"},
		Text: "a holding of -0.000033 VTI, within 50 millionths of 0 for each of the 1 History rows of it on the path from S1, is taken as 0",
	}
	if r := reasonOf(t, s, "2026-05-05", "dust"); !sameReason(r, want) {
		t.Errorf("everything sold after the last anchor: 2026-05-05's dust is %+v, want %+v", r, want)
	}

	for _, c := range []struct {
		what string
		// shares are what S1 holds, rows what moves them, and left what is
		// held from 2026-05-05 on.
		shares int64
		rows   []history.ValRow
		left   int64
		dust   bool
	}{
		{
			"51 millionths left by a History sale", 10_000_000,
			[]history.ValRow{fileRow("C1.1", "2026-05-05", "2026-05-05", 0, vtiMove(-9_999_949))},
			51, false,
		},
		{
			"50 millionths left by a History sale", 10_000_000,
			[]history.ValRow{fileRow("C1.1", "2026-05-05", "2026-05-05", 0, vtiMove(-9_999_950))},
			50, true,
		},
		{
			"80 millionths left by a History sale after an API sale, a History buy off the path", 11_000_000,
			[]history.ValRow{
				fileRow("C1.1", "2026-04-28", "2026-04-28", 0, vtiMove(1_000_000)),
				apiRow("T1", "2026-05-04", at("2026-05-04", 10, 0), 0, vtiMove(-5_000_000)),
				fileRow("C1.2", "2026-05-05", "2026-05-05", 0, vtiMove(-5_999_920)),
			},
			80, false,
		},
	} {
		s1 := snapshotOf(t, "S1", 1, at("2026-05-01", 20, 30), 0, held{"VTI", c.shares, 250})
		s := valued(t, covering(inputOf(c.rows, nil, s1), "api", dayRun{"2026-04-27", "2026-05-10"}), "2026-05-05", "2026-05-06", at("2026-05-09", 12, 0), vti)
		day := dayOf(t, s, "2026-05-05")
		switch {
		case c.dust:
			want := Reason{
				Code: "dust", IDs: []string{"VTI"},
				Text: fmt.Sprintf("a holding of %s VTI, within 50 millionths of 0 for each of the 1 History rows of it on the path from S1, is taken as 0",
					formatMicros(c.left)),
			}
			if summary(day) != "rebuilt forward S1 one_sided dust" || day.Cents == nil || *day.Cents != 0 || len(day.Holdings) != 0 || !sameReason(reasonOf(t, s, "2026-05-05", "dust"), want) {
				t.Errorf("%s: 2026-05-05 is %+v, want rebuilt at 0 with no holding, noted %+v", c.what, day, want)
			}
		default:
			cents, _ := holdingCents(c.left, 250, Ratio{1, 1})
			if summary(day) != "rebuilt forward S1 one_sided" || day.Cents == nil || *day.Cents != cents || len(day.Holdings) != 1 || day.Holdings[0].Micros != c.left {
				t.Errorf("%s: 2026-05-05 is %+v, want rebuilt at %d cents, holding %d millionths of VTI", c.what, day, cents, c.left)
			}
		}
	}

	journal := fileRow("C1.1", "2026-05-05", "2026-05-05", 0, vtiMove(0))
	journal.Kind, journal.Category = "Journal", "journal"
	s1 = snapshotOf(t, "S1", 1, at("2026-05-05", 13, 15), 0, held{"VTI", 36, 250})
	s2 := snapshotOf(t, "S2", 1, at("2026-05-06", 16, 5), 0, held{"VTI", 36, 250})
	s = valued(t, covering(inputOf([]history.ValRow{journal}, nil, s1, s2), "api", dayRun{"2026-04-27", "2026-05-10"}), "2026-05-04", "2026-05-06", at("2026-05-09", 12, 0), vti)
	sameDays(t, "an anchor inside a History row's posting window", s, map[string]string{
		"2026-05-04": "rebuilt back S1 one_sided", "2026-05-05": "rebuilt forward S1 dust", "2026-05-06": "exact at S2",
	})
	want = Reason{
		Code: "dust", IDs: []string{"VTI"},
		Text: "a holding of 0.000036 VTI, within 50 millionths of 0 for each of the 1 History rows of it on the path from S1, is taken as 0",
	}
	if day := dayOf(t, s, "2026-05-05"); day.Cents == nil || *day.Cents != 0 || len(day.Holdings) != 0 || !sameReason(reasonOf(t, s, "2026-05-05", "dust"), want) {
		t.Errorf("an anchor inside a History row's posting window: 2026-05-05 is %+v, want rebuilt at 0 with no holding, noted %+v", day, want)
	}
}
