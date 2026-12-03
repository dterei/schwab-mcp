package valuation

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// Your decision that an account started on a day (D30, revision F2) is a
// zero anchor at the start of that day: every day before it is exact and
// 0, noted account_start, its flows known, and the paths run forward from
// it as from any anchor, across the days that a carrier covers, the
// stretch from it to the next anchor one like any other. So in RM example
// 5's set, account 2, opened on Monday 2026-05-04 with a deposit, is 0 on
// the days before, and the total is exact and covered on them, its flows
// known, though no carrier covers them: account 1 is exact. The zero
// anchor, A2:start, is listed among the account's anchors, of its own
// kind, by when it was fetched, as it were, an instant before 00:00 New
// York on that day, of the market date of the session before; a day before
// the history is the first that a path reaches.
//
// A snapshot whose holdings are of a day before the start that holds
// something contradicts the decision, as one fetched three days before,
// and one fetched on the eve, a Sunday, which holds Friday's, the first day
// that it shows the account holding something; and so does a counted row
// booked before it whose amount the store could not read. The days before
// it are then missing, start_contradicted, naming the snapshot or the row,
// as is the zero anchor, refused, and the total of those days, while the
// days from it are as they would be without the decision.
//
// The decision covers the days before the start, and no other: when no
// carrier covers the start's own day, no path forward from the zero anchor
// crosses it, so that it is rebuilt back and not covered, and the stretch
// from A2:start is not crossable; and a day before the start that api_file
// alone covers is no longer one, so that the paths from the zero anchor
// are not noted history_not_established. When the store lacks account 2's
// deposit, the stretch from A2:start does not agree, so that the days
// before the start, from the zero anchor's market date, are missing
// (disagrees), as are the days after it, and the total of each of them is
// missing, naming account 2, as before the eve of a young account's
// history with no decision.
func TestAccountStart(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	rows := []history.ValRow{
		ofAccount2(apiRow("T21", "2026-05-04", at("2026-05-04", 10, 0), 200000)),
		ofAccount2(apiRow("T22", "2026-05-05", at("2026-05-05", 10, 0), -125000, vtiMove(5_000_000))),
	}
	snapshots := []history.ValSnapshot{
		snapshotOf(t, "S1", 1, at("2026-05-01", 16, 5), 1_000_000, held{"VTI", 100_000_000, 250}),
		snapshotOf(t, "S3", 1, at("2026-05-04", 16, 5), 1_000_000, held{"VTI", 100_000_000, 251}),
		snapshotOf(t, "S4", 1, at("2026-05-05", 16, 5), 1_000_000, held{"VTI", 100_000_000, 252}),
		snapshotOf(t, "S6", 1, at("2026-05-06", 16, 5), 1_000_000, held{"VTI", 100_000_000, 253}),
		snapshotOf(t, "S7", 2, at("2026-05-06", 16, 5), 75000, held{"VTI", 5_000_000, 253}),
	}
	// input returns the set's input, account 2 started on 2026-05-04, with
	// more rows and snapshots, account 2 covered by the runs of the source
	// that cover2 gives, else by api from 2026-05-04.
	input := func(more []history.ValRow, cover2 []history.ExportCoverage, snaps ...history.ValSnapshot) *history.ValuationInput {
		in := inputOf(slices.Concat(rows, more), nil, slices.Concat(snapshots, snaps)...)
		coveringOf(in, 1, "api", dayRun{"2026-04-27", "2026-05-10"})
		if cover2 == nil {
			coveringOf(in, 2, "api", dayRun{"2026-05-04", "2026-05-10"})
		}
		in.Coverage = append(in.Coverage, cover2...)
		in.Instruments = map[string]history.ValInstrument{"VTI": {ID: "VTI", Kind: "stock", Symbol: "VTI", AssetType: "COLLECTIVE_INVESTMENT", Multiplier: 1}}
		in.Prices = map[string]*history.ValPrices{"VTI": readOf(t, "P1", "2026-04-27", "2026-05-06", at("2026-05-07", 7, 0), map[nytime.Date]float64{
			"2026-04-30": 249, "2026-05-01": 250, "2026-05-04": 251, "2026-05-05": 252, "2026-05-06": 253,
		})}
		in.Accounts[1].Start = "2026-05-04"
		return in
	}
	// account2 returns coverage of account 2 by the source over runs.
	account2 := func(source string, runs ...dayRun) []history.ExportCoverage {
		return coveringOf(&history.ValuationInput{}, 2, source, runs...).Coverage
	}
	now := at("2026-05-07", 12, 0)
	s := valued(t, input(nil, nil), "2026-05-01", "2026-05-06", now, nil)
	started := map[string]string{
		"2026-05-01..2026-05-03": "exact start A2:start account_start",
		"2026-05-04..2026-05-05": "rebuilt forward A2:start",
		"2026-05-06":             "exact at S7",
	}
	accountDays(t, "started", s, 2, started)
	sameTotal(t, "started", s, map[nytime.Date]string{
		"2026-05-01": "exact 35000.00", "2026-05-02": "exact 35000.00", "2026-05-03": "exact 35000.00",
		"2026-05-04": "rebuilt 37100.00", "2026-05-05": "rebuilt 37210.00", "2026-05-06": "exact 37315.00",
	})
	for _, d := range s.Total[:3] {
		if !d.Covered {
			t.Errorf("the total of %s, before account 2's start and its carrier, is not covered", d.Day)
		}
	}
	as := s.Accounts[1]
	if d := as.Days[0]; worth(d.Cents) != "0.00" || worth(d.CashCents) != "0.00" || !d.Covered || d.Schwab != nil || len(d.Holdings) > 0 ||
		d.Notes[0].Text != "A2 started on 2026-05-04, by your decision: it held nothing before that day" {
		t.Errorf("the day before the start: %+v", d)
	}
	z := as.Anchors[0]
	if len(as.Anchors) != 2 || z.Kind != KindStart || as.Anchors[1].Kind != KindSnapshot || z.Snapshot != "A2:start" || !z.Admitted ||
		z.MarketDate != "2026-05-01" || !z.FetchedAt.Equal(at("2026-05-04", 0, 0).Add(-time.Nanosecond)) {
		t.Errorf("the anchors of the account started: %+v", as.Anchors)
	}
	if i := slices.IndexFunc(s.Stretches, func(x Stretch) bool { return x.From == "A2:start" }); i < 0 || s.Stretches[i].To != "S7" ||
		!s.Stretches[i].Crossable || !s.Stretches[i].Agrees {
		t.Errorf("the stretches: %+v", s.Stretches)
	}
	if first := firstReached([]*account{accounts(t, input(nil, nil))[2]}, "2026-05-06"); first != "2026-05-03" {
		t.Errorf("the first day that a path reaches of the account started is %s, want 2026-05-03", first)
	}

	unread := ofAccount2(apiRow("T20", "2026-05-01", at("2026-05-01", 10, 0), 0))
	unread.AmountCents = nil
	for _, c := range []struct {
		what string
		rows []history.ValRow
		snap []history.ValSnapshot
		refs []string
		text string
	}{
		{
			"a snapshot before", nil,
			[]history.ValSnapshot{snapshotOf(t, "S8", 2, at("2026-05-01", 16, 5), 10000)},
			[]string{"S8"},
			"S8 of a day before it held something, the first on 2026-05-01",
		},
		{
			"a snapshot of the eve", nil,
			[]history.ValSnapshot{snapshotOf(t, "S9", 2, at("2026-05-03", 16, 5), 10000)},
			[]string{"S9"},
			"S9 of a day before it held something, the first on 2026-05-01",
		},
		{"a row of an amount not read", []history.ValRow{unread}, nil, []string{"T20"}, "T20 booked before it moved something, the first on 2026-05-01"},
	} {
		s := valued(t, input(c.rows, nil, c.snap...), "2026-05-01", "2026-05-06", now, nil)
		accountDays(t, c.what, s, 2, map[string]string{
			"2026-05-01..2026-05-03": "missing start_contradicted",
			"2026-05-04..2026-05-05": "rebuilt back S7 one_sided",
			"2026-05-06":             "exact at S7",
		})
		want := Reason{
			Code: "start_contradicted", Refs: c.refs,
			Text: "your decision that A2 started on 2026-05-04, holding nothing before it, is contradicted: " + c.text,
		}
		as := s.Accounts[1]
		if r := as.Days[0].Reasons; !reflect.DeepEqual(r, []Reason{want}) {
			t.Errorf("%s: a day before a start contradicted is missing for %+v, want %+v", c.what, r, want)
		}
		if i := slices.IndexFunc(as.Anchors, func(x Anchor) bool { return x.Kind == KindStart }); i < 0 || as.Anchors[i].Admitted ||
			!reflect.DeepEqual(as.Anchors[i].Refused, []Reason{want}) {
			t.Errorf("%s: the zero anchor contradicted: %+v", c.what, as.Anchors)
		}
		if got := totalSummary(s.Total[0]); got != "missing known nothing account_missing A2" {
			t.Errorf("%s: the total of a day before a start contradicted is %q", c.what, got)
		}
		if i := slices.IndexFunc(s.Issues, func(is Issue) bool { return is.Code == "start_contradicted" }); i < 0 ||
			!strings.HasPrefix(s.Issues[i].Fix, "schwabtx edit A2 -start DATE") {
			t.Errorf("%s: the issues: %+v", c.what, s.Issues)
		}
	}

	s = valued(t, input(nil, account2("api", dayRun{"2026-05-05", "2026-05-10"})), "2026-05-01", "2026-05-06", now, nil)
	accountDays(t, "the start's own day not covered", s, 2, map[string]string{
		"2026-05-01..2026-05-03": "exact start A2:start account_start",
		"2026-05-04..2026-05-05": "rebuilt back S7 one_sided",
		"2026-05-06":             "exact at S7",
	})
	if d := s.Accounts[1].Days[3]; d.Covered {
		t.Errorf("the start's own day, which no carrier covers, is covered: %+v", d)
	}
	if i := slices.IndexFunc(s.Stretches, func(x Stretch) bool { return x.From == "A2:start" }); i < 0 || s.Stretches[i].Crossable {
		t.Errorf("the stretch from a start whose own day no carrier covers: %+v", s.Stretches)
	}

	s = valued(t, input(nil, slices.Concat(account2("api_file", dayRun{"2026-04-27", "2026-05-03"}), account2("api", dayRun{"2026-05-04", "2026-05-10"}))),
		"2026-05-01", "2026-05-06", now, nil)
	accountDays(t, "api_file before the start", s, 2, started)

	in := input(nil, nil)
	in.Rows = slices.DeleteFunc(in.Rows, func(r history.ValRow) bool { return r.Ref == "T21" })
	s = valued(t, in, "2026-05-01", "2026-05-06", now, nil)
	accountDays(t, "the deposit not in the store", s, 2, map[string]string{
		"2026-05-01..2026-05-05": "missing disagrees",
		"2026-05-06":             "exact at S7",
	})
	sameTotal(t, "the deposit not in the store", s, map[nytime.Date]string{
		"2026-05-01": "missing known nothing account_missing A2", "2026-05-02": "missing known nothing account_missing A2",
		"2026-05-03": "missing known nothing account_missing A2", "2026-05-04": "missing known nothing account_missing A2",
		"2026-05-05": "missing known nothing account_missing A2", "2026-05-06": "exact 37315.00",
	})
}

// A start whose stretch to the next anchor, crossable, does not agree,
// whatever its weekday, leaves the days of the stretch before the start
// in doubt, as the stretch from any anchor does (disagrees), and the issue
// of them names the withdrawal of the start as a fix: account 1, of no row
// and covered from 2026-04-27, holds 1000.00 of cash at S1, which no row
// explains. Started on Monday 2026-05-04, S1 taken that evening, the days
// from the Friday before, the zero anchor's market date, are missing, and
// S1 stands for Monday. A snapshot taken at 00:05 on the start's day holds
// what the account held at the end of the day before, so that it
// contradicts a start on Tuesday 2026-05-05, the first day that it shows
// the account holding something being Monday, its market date; and one
// taken at 09:00, before the session opened, which may hold the day's
// rows, does not, but leaves Monday, the zero anchor's day, in doubt. Only
// the stretch from the zero anchor holds the days before the start in
// doubt: when S1, taken at 00:05 on Tuesday 2026-05-05, the start, holds
// nothing, as the zero anchor does, and S2, taken on Wednesday, holds
// 3362.00 that no row explains, the stretch from S1 leaves Tuesday in
// doubt, and Monday, S1's own day, is still exact and 0, before the start;
// the issue of Tuesday does not offer to withdraw the start. So too when
// the account started on Sunday 2026-05-03 and S1, holding nothing, was
// taken at 09:00 on Monday, before the session opened: its own days reach
// back to Friday, its market date, but the stretch from it to S2 leaves in
// doubt only the start's day and the days after it, and Friday and
// Saturday are exact and 0.
func TestStartInDoubt(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	// input returns account 1's input, started on start, S1 fetched at.
	input := func(start nytime.Date, fetched time.Time) *history.ValuationInput {
		in := covering(inputOf(nil, nil, snapshotOf(t, "S1", 1, fetched, 100000)), "api", dayRun{"2026-04-27", "2026-05-10"})
		in.Accounts[0].Start = start
		return in
	}
	now := at("2026-05-08", 12, 0)
	s := valued(t, input("2026-05-04", at("2026-05-04", 16, 5)), "2026-04-30", "2026-05-07", now, nil)
	sameDays(t, "started on Monday", s, map[string]string{
		"2026-04-30":             "exact start A1:start account_start",
		"2026-05-01..2026-05-03": "missing disagrees",
		"2026-05-04":             "exact at S1",
		"2026-05-05..2026-05-07": "rebuilt forward S1 one_sided",
	})
	if i := slices.IndexFunc(s.Stretches, func(x Stretch) bool { return x.From == "A1:start" }); i < 0 || !s.Stretches[i].Crossable || s.Stretches[i].Agrees ||
		s.Stretches[i].CashCents != 100000 {
		t.Errorf("the stretches: %+v", s.Stretches)
	}
	if i := slices.IndexFunc(s.Issues, func(is Issue) bool { return is.Code == "disagrees" }); i < 0 ||
		!strings.HasSuffix(s.Issues[i].Fix, "; or schwabtx edit A1 -start auto, which withdraws your decision, when the account held something before the day it names") {
		t.Errorf("the issues: %+v", s.Issues)
	}
	if got := totalSummary(s.Total[1]); !strings.HasPrefix(got, "missing") {
		t.Errorf("the total of a day in doubt before the start is %q", got)
	}

	s = valued(t, input("2026-05-05", at("2026-05-05", 0, 5)), "2026-04-30", "2026-05-07", now, nil)
	sameDays(t, "a snapshot at 00:05 of the start's day", s, map[string]string{
		"2026-04-30..2026-05-04": "missing start_contradicted",
		"2026-05-05..2026-05-07": "rebuilt forward S1 one_sided",
	})
	want := Reason{
		Code: "start_contradicted", Refs: []string{"S1"},
		Text: "your decision that A1 started on 2026-05-05, holding nothing before it, is contradicted: S1 of a day before it held something, the first on 2026-05-04",
	}
	if r := dayOf(t, s, "2026-05-04").Reasons; !reflect.DeepEqual(r, []Reason{want}) {
		t.Errorf("a day before a start that a snapshot at 00:05 contradicts is missing for %+v, want %+v", r, want)
	}

	s = valued(t, input("2026-05-05", at("2026-05-05", 9, 0)), "2026-04-30", "2026-05-07", now, nil)
	sameDays(t, "a snapshot at 09:00 of the start's day", s, map[string]string{
		"2026-04-30..2026-05-03": "exact start A1:start account_start",
		"2026-05-04":             "missing disagrees",
		"2026-05-05..2026-05-07": "rebuilt forward S1 one_sided",
	})

	in := covering(inputOf(nil, nil, snapshotOf(t, "S1", 1, at("2026-05-05", 0, 5), 0), snapshotOf(t, "S2", 1, at("2026-05-06", 11, 35), 336200)),
		"api", dayRun{"2026-04-27", "2026-05-10"})
	in.Accounts[0].Start = "2026-05-05"
	s = valued(t, in, "2026-04-30", "2026-05-07", now, nil)
	sameDays(t, "a later stretch that does not agree", s, map[string]string{
		"2026-04-30..2026-05-04": "exact start A1:start account_start",
		"2026-05-05":             "missing disagrees",
		"2026-05-06..2026-05-07": "rebuilt forward S2 one_sided",
	})
	if r := reasonOf(t, s, "2026-05-05", "disagrees"); !reflect.DeepEqual(r.Refs, []string{"S1", "S2"}) {
		t.Errorf("the start's day is missing for %+v, want S1 to S2", r)
	}
	if i := slices.IndexFunc(s.Issues, func(is Issue) bool { return is.Code == "disagrees" }); i < 0 ||
		!reflect.DeepEqual(s.Issues[i].Refs, []string{"S1", "S2"}) || strings.Contains(s.Issues[i].Fix, "-start auto") {
		t.Errorf("the issues of a later stretch that does not agree: %+v", s.Issues)
	}

	in = covering(inputOf(nil, nil, snapshotOf(t, "S1", 1, at("2026-05-04", 9, 0), 0), snapshotOf(t, "S2", 1, at("2026-05-06", 11, 35), 336200)),
		"api", dayRun{"2026-04-27", "2026-05-10"})
	in.Accounts[0].Start = "2026-05-03"
	s = valued(t, in, "2026-04-30", "2026-05-07", now, nil)
	sameDays(t, "a later stretch from a snapshot whose own days reach back before the start", s, map[string]string{
		"2026-04-30..2026-05-02": "exact start A1:start account_start",
		"2026-05-03..2026-05-05": "missing disagrees",
		"2026-05-06..2026-05-07": "rebuilt forward S2 one_sided",
	})
	if r := reasonOf(t, s, "2026-05-03", "disagrees"); !reflect.DeepEqual(r.Refs, []string{"S1", "S2"}) {
		t.Errorf("the start's day is missing for %+v, want S1 to S2", r)
	}
}

// Your decision that an account started on a day says that it held
// nothing at the start of that day, so that what it held at the end of a
// day from it is what the rows booked from the start moved, whenever they
// were posted. So a row booked on the start's day, Monday 2026-05-04, and
// timed the evening before, as a deposit or an evening's fill may be,
// enters every day from its own by the paths from the zero anchor, as one
// timed on its day does: read and VALID, T1's 1000.00 is held from Monday,
// and T2's 50.00 from Tuesday; when the store could not read its amount,
// every day from Monday is missing, unknown_row, naming it, and the
// stretch to the zero anchor from S0, taken at 21:00 that evening and
// holding nothing, which holds T1 by the posting rule while the zero
// anchor does not, is not crossable, T1 its candidate; and when it is
// PENDING, missing, pending_row. The stretch from the zero anchor to S2,
// taken on Wednesday, holds it, as it holds the rows posted between two
// snapshots: when S2 holds T1's 1000.00, the stretch agrees and settles
// the doubt, so that the days are rebuilt from A1:start and S2 stands for
// Wednesday; when S2 holds only T2's 50.00, the stretch does not agree,
// and T1, PENDING, is a candidate that explains it.
func TestStartRowsOfTheEve(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	// input returns account 1's input, started on 2026-05-04, of T1,
	// booked that day and timed at 20:00 the day before, of status and of
	// an amount read when read says so, T2, and snapshots.
	input := func(status string, read bool, snapshots ...history.ValSnapshot) *history.ValuationInput {
		t1 := apiRow("T1", "2026-05-04", at("2026-05-03", 20, 0), 100000)
		t1.Status = status
		if !read {
			t1.AmountCents = nil
		}
		t2 := apiRow("T2", "2026-05-05", at("2026-05-05", 10, 0), 5000)
		in := covering(inputOf([]history.ValRow{t1, t2}, nil, snapshots...), "api", dayRun{"2026-04-27", "2026-05-10"})
		in.Accounts[0].Start = "2026-05-04"
		return in
	}
	now := at("2026-05-09", 12, 0)
	// Each case runs on its own, so that a case that stops does not keep
	// the later ones from running.
	t.Run("read and valid", func(t *testing.T) {
		s := valued(t, input("VALID", true), "2026-05-01", "2026-05-08", now, nil)
		sameDays(t, "read and valid", s, map[string]string{
			"2026-05-01..2026-05-03": "exact start A1:start account_start",
			"2026-05-04..2026-05-08": "rebuilt forward A1:start one_sided",
		})
		if got := []string{worth(dayOf(t, s, "2026-05-04").Cents), worth(dayOf(t, s, "2026-05-05").Cents)}; !slices.Equal(got, []string{"1000.00", "1050.00"}) {
			t.Errorf("the days of a deposit timed the evening before the start are worth %v, want 1000.00 and 1050.00", got)
		}
	})
	t.Run("an amount not read", func(t *testing.T) {
		s := valued(t, input("VALID", false), "2026-05-01", "2026-05-08", now, nil)
		sameDays(t, "an amount not read", s, map[string]string{
			"2026-05-01..2026-05-03": "exact start A1:start account_start",
			"2026-05-04..2026-05-08": "missing unknown_row",
		})
		if r := reasonOf(t, s, "2026-05-06", "unknown_row"); !reflect.DeepEqual(r.Refs, []string{"T1"}) {
			t.Errorf("a day after a row of an amount not read, timed the evening before the start, is missing for %+v", r)
		}
	})
	t.Run("an amount not read, and a snapshot before the start", func(t *testing.T) {
		s := valued(t, input("VALID", false, snapshotOf(t, "S0", 1, at("2026-05-03", 21, 0), 0)), "2026-05-01", "2026-05-08", now, nil)
		sameDays(t, "an amount not read, and a snapshot before the start", s, map[string]string{
			"2026-05-01..2026-05-03": "exact start A1:start account_start",
			"2026-05-04..2026-05-08": "missing unknown_row",
		})
		if i := slices.IndexFunc(s.Stretches, func(x Stretch) bool { return x.From == "S0" }); i < 0 || s.Stretches[i].To != "A1:start" ||
			s.Stretches[i].Crossable || s.Stretches[i].Agrees ||
			!slices.ContainsFunc(s.Stretches[i].Candidates, func(c Candidate) bool { return c.Ref == "T1" && c.Why == "unknown_row" }) {
			t.Errorf("the stretch to the start from a snapshot that holds a row of an amount not read: %+v", s.Stretches)
		}
	})
	t.Run("pending", func(t *testing.T) {
		s := valued(t, input("PENDING", true), "2026-05-01", "2026-05-08", now, nil)
		sameDays(t, "pending", s, map[string]string{
			"2026-05-01..2026-05-03": "exact start A1:start account_start",
			"2026-05-04..2026-05-08": "missing pending_row",
		})
		if r := reasonOf(t, s, "2026-05-06", "pending_row"); !reflect.DeepEqual(r.Refs, []string{"T1"}) {
			t.Errorf("a day after a PENDING row timed the evening before the start is missing for %+v", r)
		}
	})
	t.Run("pending, settled", func(t *testing.T) {
		s := valued(t, input("PENDING", true, snapshotOf(t, "S2", 1, at("2026-05-06", 16, 5), 105000)), "2026-05-01", "2026-05-08", now, nil)
		sameDays(t, "pending, settled", s, map[string]string{
			"2026-05-01..2026-05-03": "exact start A1:start account_start",
			"2026-05-04..2026-05-05": "rebuilt forward A1:start",
			"2026-05-06":             "exact at S2",
			"2026-05-07..2026-05-08": "rebuilt forward S2 one_sided",
		})
	})
	t.Run("pending, not held", func(t *testing.T) {
		s := valued(t, input("PENDING", true, snapshotOf(t, "S2", 1, at("2026-05-06", 16, 5), 5000)), "2026-05-01", "2026-05-08", now, nil)
		if i := slices.IndexFunc(s.Stretches, func(x Stretch) bool { return x.From == "A1:start" }); i < 0 || s.Stretches[i].Agrees ||
			!slices.ContainsFunc(s.Stretches[i].Candidates, func(c Candidate) bool { return c.Ref == "T1" && c.Why == "pending" && c.Explains }) {
			t.Errorf("the stretch from the start to a snapshot that does not hold a PENDING row timed the evening before: %+v", s.Stretches)
		}
	})
}

// Your decision that an account ended on a day (D30, revision F2) holds
// once a path reaches 0 by it: when the day itself is exact or rebuilt and
// holds nothing at its end, no cash and no instrument, and no counted row
// booked after it moved something, nor does a snapshot fetched from the
// day after hold something, every day from it is exact and 0, noted
// account_end, its flows known. Account 1 sells its VTI and withdraws its
// cash on Tuesday 2026-05-05, and ends on Wednesday, or on Tuesday itself,
// whose rows are then its flows, so that it is covered only as a carrier
// covers it: when none does, a snapshot taken that evening that holds
// nothing stands for it, and it is not covered. When no path
// gives the day itself, as when no carrier covers it once the account's
// history stops, its eve stands for it, when it holds nothing and nothing
// is booked from the day: the days from the end are exact and covered, for
// the account and the total, their flows known, beyond every carrier; but
// a row booked on the day itself keeps the eve from it. Cash within the
// rounding of the anchor that the day's holdings come from, a cent of a
// position when its cash is its liquidation value less its positions'
// market values, is taken as 0, noted cash_rounding; two cents of one
// position are not, nor is a cent of an anchor whose cash is its
// cashBalance; and when a row after the day keeps the end from standing,
// the day is not said to hold the cent.
//
// Else every day from the end is missing, end_not_empty, saying what keeps
// it from standing: what the day held, as cash when the account withdraws
// less, shares when it sells none, or cash that a row booked on the day
// itself paid; a row booked after it that moved something, or whose amount
// the store could not read; a snapshot fetched after it that holds
// something, when no carrier covers the days after the eve, so that no
// stretch catches it; and, when the day itself is missing, as for a day
// that no carrier crosses to, the day's own reasons beside. The days that
// the end rests on are priced with the series whatever days it asks for:
// an eve before the series' first day, and a day ended on before it, are
// priced as when the series holds them, whether or not a row moves what
// they hold.
func TestAccountEnd(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	// T1 sells account 1's 10 VTI on 2026-05-05, and withdraw withdraws
	// cents that day.
	sale := apiRow("T1", "2026-05-05", at("2026-05-05", 10, 0), 252000, vtiMove(-10_000_000))
	withdraw := func(cents int64) history.ValRow { return apiRow("T2", "2026-05-05", at("2026-05-05", 11, 0), -cents) }
	// holding returns account 1's input, ended on 2026-05-06, of rows, S1
	// holding cash and 10 VTI, and covered from 2026-04-27 to to.
	holding := func(cash int64, to nytime.Date, rows ...history.ValRow) *history.ValuationInput {
		in := covering(inputOf(rows, nil, snapshotOf(t, "S1", 1, at("2026-05-01", 16, 5), cash, held{"VTI", 10_000_000, 250})),
			"api", dayRun{"2026-04-27", to})
		in.Instruments = map[string]history.ValInstrument{"VTI": {ID: "VTI", Kind: "stock", Symbol: "VTI", AssetType: "COLLECTIVE_INVESTMENT", Multiplier: 1}}
		in.Prices = map[string]*history.ValPrices{"VTI": readOf(t, "P1", "2026-04-27", "2026-05-08", at("2026-05-09", 7, 0), map[nytime.Date]float64{
			"2026-05-01": 250, "2026-05-04": 251, "2026-05-05": 252, "2026-05-06": 253, "2026-05-07": 254, "2026-05-08": 255,
		})}
		in.Accounts[0].End = "2026-05-06"
		return in
	}
	// input returns the input of S1 holding 1000.00 and 10 VTI, the sale,
	// a withdrawal of cents and more rows, covered to 2026-05-10.
	input := func(cents int64, more ...history.ValRow) *history.ValuationInput {
		return holding(100000, "2026-05-10", slices.Concat([]history.ValRow{sale, withdraw(cents)}, more)...)
	}
	now := at("2026-05-09", 12, 0)
	s := valued(t, input(352000), "2026-05-01", "2026-05-08", now, nil)
	sameDays(t, "ended", s, map[string]string{
		"2026-05-01..2026-05-03": "exact at S1",
		"2026-05-04..2026-05-05": "rebuilt forward S1 one_sided",
		"2026-05-06..2026-05-08": "exact end  account_end",
	})
	if d := dayOf(t, s, "2026-05-06"); worth(d.Cents) != "0.00" || worth(d.CashCents) != "0.00" || !d.Covered || d.Notes[0].Text !=
		"A1 ended on 2026-05-06, by your decision, holding nothing at the end of that day: it held nothing from then" {
		t.Errorf("the day it ended: %+v", d)
	}
	if s := valued(t, input(352000), "2026-05-07", "2026-05-08", now, nil); summary(s.Accounts[0].Days[0]) != "exact end  account_end" {
		t.Errorf("an end whose eve is before the series' first day: %+v", s.Accounts[0].Days[0])
	}

	in := input(352000)
	in.Accounts[0].End = "2026-05-05"
	s = valued(t, in, "2026-05-01", "2026-05-08", now, nil)
	sameDays(t, "ended on the day it emptied", s, map[string]string{
		"2026-05-01..2026-05-03": "exact at S1",
		"2026-05-04":             "rebuilt forward S1 one_sided",
		"2026-05-05..2026-05-08": "exact end  account_end",
	})
	if d := dayOf(t, s, "2026-05-05"); !d.Covered {
		t.Errorf("the day it ended and emptied on, which a carrier covers, is not covered: %+v", d)
	}
	in = holding(100000, "2026-05-04", sale, withdraw(352000))
	in.Accounts[0].End = "2026-05-05"
	in.Snapshots = append(in.Snapshots, snapshotOf(t, "S5", 1, at("2026-05-05", 16, 5), 0))
	s = valued(t, in, "2026-05-01", "2026-05-08", now, nil)
	sameDays(t, "ended on the day it emptied, which no carrier covers", s, map[string]string{
		"2026-05-01..2026-05-03": "exact at S1",
		"2026-05-04":             "rebuilt forward S1 one_sided",
		"2026-05-05..2026-05-08": "exact end  account_end",
	})
	for _, d := range s.Accounts[0].Days[4:] {
		if d.Covered != (d.Day > "2026-05-05") {
			t.Errorf("a day from an end on the day it emptied, which no carrier covers, is covered %v: %+v", d.Covered, d)
		}
	}

	s = valued(t, holding(100000, "2026-05-05", sale, withdraw(352000), apiRow("T3", "2026-05-06", at("2026-05-06", 9, 0), 12)),
		"2026-05-01", "2026-05-08", now, nil)
	sameDays(t, "a row of the day itself, which no carrier covers", s, map[string]string{
		"2026-05-01..2026-05-03": "exact at S1",
		"2026-05-04..2026-05-05": "rebuilt forward S1 one_sided",
		"2026-05-06..2026-05-08": "missing end_not_empty not_whole",
	})

	s = valued(t, holding(100000, "2026-05-05", sale, withdraw(352000)), "2026-05-01", "2026-05-08", now, nil)
	sameDays(t, "beyond every carrier", s, map[string]string{
		"2026-05-01..2026-05-03": "exact at S1",
		"2026-05-04..2026-05-05": "rebuilt forward S1 one_sided",
		"2026-05-06..2026-05-08": "exact end  account_end",
	})
	for i, d := range s.Accounts[0].Days[5:] {
		if total := s.Total[5+i]; !d.Covered || !total.Covered || d.Notes[0].Text !=
			"A1 ended on 2026-05-06, by your decision, holding nothing at the end of the day before: it held nothing from that day" {
			t.Errorf("a day from an end beyond every carrier: %+v, its total covered %v", d, total.Covered)
		}
	}

	fromLiquidation := func(in *history.ValuationInput) *history.ValuationInput {
		in.Snapshots[0].CashBalanceCents = nil
		delete(in.Snapshots[0].Figures, "cashBalance")
		return in
	}
	s = valued(t, fromLiquidation(holding(100001, "2026-05-10", sale, withdraw(352000))), "2026-05-01", "2026-05-08", now, nil)
	sameDays(t, "a cent of rounding", s, map[string]string{
		"2026-05-01..2026-05-03": "exact at S1",
		"2026-05-04..2026-05-05": "rebuilt forward S1 one_sided",
		"2026-05-06..2026-05-08": "exact end  account_end cash_rounding",
	})
	if r := reasonOf(t, s, "2026-05-07", "cash_rounding"); !reflect.DeepEqual(r.Refs, []string{"S1"}) || r.Text != "at the end of 2026-05-06 the account "+
		"held 0.01 of cash, within the rounding of the cash of S1, its liquidation value less its positions' market values, a cent a position: taken as 0" {
		t.Errorf("an end of a cent of rounding: %+v", r)
	}
	s = valued(t, fromLiquidation(holding(100002, "2026-05-10", sale, withdraw(352000))), "2026-05-01", "2026-05-08", now, nil)
	if r := reasonOf(t, s, "2026-05-07", "end_not_empty"); r.Text != "A1 ended on 2026-05-06, by your decision, but at the end of that day it held 0.02 of cash" {
		t.Errorf("an end of two cents of one position: %+v", r)
	}
	s = valued(t, holding(100001, "2026-05-10", sale, withdraw(352000)), "2026-05-01", "2026-05-08", now, nil)
	if r := reasonOf(t, s, "2026-05-07", "end_not_empty"); r.Text != "A1 ended on 2026-05-06, by your decision, but at the end of that day it held 0.01 of cash" {
		t.Errorf("an end of a cent from an anchor whose cash is its cashBalance: %+v", r)
	}
	s = valued(t, fromLiquidation(holding(100001, "2026-05-10", sale, withdraw(352000), apiRow("T3", "2026-05-07", at("2026-05-07", 9, 0), 12))),
		"2026-05-01", "2026-05-08", now, nil)
	if r := dayOf(t, s, "2026-05-06").Reasons; len(r) != 1 || r[0].Code != "end_not_empty" || !reflect.DeepEqual(r[0].Refs, []string{"T3"}) {
		t.Errorf("an end of a cent of rounding, with a row after it: %+v", r)
	}

	unread := apiRow("T3", "2026-05-07", at("2026-05-07", 9, 0), 0)
	unread.AmountCents = nil
	buy, sell := apiRow("T0", "2026-05-04", at("2026-05-04", 10, 0), -25100, vtiMove(1_000_000)), apiRow("T4", "2026-05-05", at("2026-05-05", 10, 0), 25200, vtiMove(-1_000_000))
	for _, c := range []struct {
		what string
		in   *history.ValuationInput
		want Reason
	}{
		{"an end whose day holds cash", input(300000), Reason{Text: "A1 ended on 2026-05-06, by your decision, but at the end of that day it held 520.00 of cash"}},
		{"an end whose day holds shares", holding(100000, "2026-05-10", withdraw(100000)), Reason{
			IDs: []string{"VTI"}, Text: "A1 ended on 2026-05-06, by your decision, but at the end of that day it held 10 VTI",
		}},
		{"an end whose day holds what a row of it paid", input(352000, apiRow("T3", "2026-05-06", at("2026-05-06", 9, 0), 12)), Reason{
			Text: "A1 ended on 2026-05-06, by your decision, but at the end of that day it held 0.12 of cash",
		}},
		{"an end with a row after it", input(352000, apiRow("T3", "2026-05-07", at("2026-05-07", 9, 0), 12)), Reason{
			Refs: []string{"T3"}, Text: "A1 ended on 2026-05-06, by your decision, but T3 after it moved or held something",
		}},
		{"an end with a row after it of an amount not read", input(352000, unread), Reason{
			Refs: []string{"T3"}, Text: "A1 ended on 2026-05-06, by your decision, but T3 after it moved or held something",
		}},
		{"an end with a snapshot after it", func() *history.ValuationInput {
			in := holding(100000, "2026-05-05", sale, withdraw(352000))
			in.Snapshots = append(in.Snapshots, snapshotOf(t, "S9", 1, at("2026-05-07", 16, 5), 5000))
			return in
		}(), Reason{Refs: []string{"S9"}, Text: "A1 ended on 2026-05-06, by your decision, but S9 after it moved or held something"}},
		{"an end whose eve holds shares that a row moves", holding(100000, "2026-05-10", buy, sell, withdraw(100100)), Reason{
			IDs: []string{"VTI"}, Text: "A1 ended on 2026-05-06, by your decision, but at the end of that day it held 10 VTI",
		}},
	} {
		c.want.Code = "end_not_empty"
		for _, from := range []nytime.Date{"2026-05-01", "2026-05-06", "2026-05-07"} {
			s := valued(t, c.in, from, "2026-05-08", now, nil)
			for _, d := range s.Accounts[0].Days {
				if d.Day >= "2026-05-06" && (d.Mark != Missing || !slices.ContainsFunc(d.Reasons, func(r Reason) bool { return reflect.DeepEqual(r, c.want) })) {
					t.Errorf("%s, from %s: %s is %s %+v, want missing for %+v", c.what, from, d.Day, d.Mark, d.Reasons, c.want)
				}
				for _, r := range d.Reasons {
					if r.Code == "unpriced" || r.Code == "no_price_read" {
						t.Errorf("%s, from %s: %s is missing for %+v", c.what, from, d.Day, r)
					}
				}
			}
		}
	}

	in = input(352000)
	in.Coverage = nil
	s = valued(t, covering(in, "api", dayRun{"2026-04-27", "2026-05-04"}, dayRun{"2026-05-06", "2026-05-10"}), "2026-05-01", "2026-05-08", now, nil)
	sameDays(t, "a day ended on missing", s, map[string]string{
		"2026-05-01..2026-05-03": "exact at S1",
		"2026-05-04":             "rebuilt forward S1 one_sided",
		"2026-05-05":             "missing not_whole",
		"2026-05-06..2026-05-08": "missing end_not_empty not_whole",
	})
	// The day itself is missing for what keeps its eve from a value: the
	// path to it crosses the eve.
	eve := dayOf(t, s, "2026-05-05").Reasons
	if r := dayOf(t, s, "2026-05-07").Reasons; len(r) != 2 || r[0].Text != "A1 ended on 2026-05-06, by your decision, which needs the end of that day, "+
		"or of the day before when nothing is booked from it, exact or rebuilt and holding nothing; the day is missing, for the reasons beside this" ||
		!reflect.DeepEqual(r[1:], eve) {
		t.Errorf("an end whose day is missing for %+v is missing for %+v", eve, r)
	}
}
