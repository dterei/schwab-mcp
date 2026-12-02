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
// the days before, and the total is exact on them, though no carrier
// covers them: account 1 is exact. The zero anchor, A2:start, is listed
// among the account's anchors, of its own kind, by when it was fetched, as
// it were, an instant before 00:00 New York on that day, of the market date
// of the session before; a day before the history is the first that a
// path reaches. A snapshot of the account fetched before that day that
// holds something contradicts the decision: the days before it are then
// missing, start_contradicted, naming the snapshot, as is the zero anchor,
// refused, and the total of those days, while the days from it are as
// they would be without the decision.
func TestAccountStart(t *testing.T) {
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
	// more snapshots.
	input := func(more ...history.ValSnapshot) *history.ValuationInput {
		in := inputOf(rows, nil, slices.Concat(snapshots, more)...)
		coveringOf(in, 1, "api", dayRun{"2026-04-27", "2026-05-10"})
		coveringOf(in, 2, "api", dayRun{"2026-05-04", "2026-05-10"})
		in.Instruments = map[string]history.ValInstrument{"VTI": {ID: "VTI", Kind: "stock", Symbol: "VTI", AssetType: "COLLECTIVE_INVESTMENT", Multiplier: 1}}
		in.Prices = map[string]*history.ValPrices{"VTI": readOf(t, "P1", "2026-04-27", "2026-05-06", at("2026-05-07", 7, 0), map[nytime.Date]float64{
			"2026-04-30": 249, "2026-05-01": 250, "2026-05-04": 251, "2026-05-05": 252, "2026-05-06": 253,
		})}
		in.Accounts[1].Start = "2026-05-04"
		return in
	}
	now := at("2026-05-07", 12, 0)
	s := valued(t, input(), "2026-05-01", "2026-05-06", now, nil)
	accountDays(t, "started", s, 2, map[string]string{
		"2026-05-01..2026-05-03": "exact start A2:start account_start",
		"2026-05-04..2026-05-05": "rebuilt forward A2:start",
		"2026-05-06":             "exact at S7",
	})
	sameTotal(t, "started", s, map[nytime.Date]string{
		"2026-05-01": "exact 35000.00", "2026-05-02": "exact 35000.00", "2026-05-03": "exact 35000.00",
		"2026-05-04": "rebuilt 37100.00", "2026-05-05": "rebuilt 37210.00", "2026-05-06": "exact 37315.00",
	})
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
	if first := firstReached([]*account{accounts(t, input())[2]}, "2026-05-06"); first != "2026-05-03" {
		t.Errorf("the first day that a path reaches of the account started is %s, want 2026-05-03", first)
	}

	s = valued(t, input(snapshotOf(t, "S8", 2, at("2026-05-01", 16, 5), 10000)), "2026-05-01", "2026-05-06", now, nil)
	accountDays(t, "contradicted", s, 2, map[string]string{
		"2026-05-01..2026-05-03": "missing start_contradicted",
		"2026-05-04..2026-05-05": "rebuilt back S7 one_sided",
		"2026-05-06":             "exact at S7",
	})
	want := Reason{
		Code: "start_contradicted", Refs: []string{"S8"},
		Text: "your decision that A2 started on 2026-05-04, holding nothing before it, is contradicted: S8 fetched before it held something, the first on 2026-05-01",
	}
	as = s.Accounts[1]
	if r := as.Days[0].Reasons; !reflect.DeepEqual(r, []Reason{want}) {
		t.Errorf("a day before a start contradicted is missing for %+v, want %+v", r, want)
	}
	if z := as.Anchors[1]; z.Kind != KindStart || z.Admitted || !reflect.DeepEqual(z.Refused, []Reason{want}) {
		t.Errorf("the zero anchor contradicted: %+v", z)
	}
	if got := totalSummary(s.Total[0]); got != "missing known nothing account_missing A2" {
		t.Errorf("the total of a day before a start contradicted is %q", got)
	}
	if i := slices.IndexFunc(s.Issues, func(is Issue) bool { return is.Code == "start_contradicted" }); i < 0 ||
		!strings.HasPrefix(s.Issues[i].Fix, "schwabtx edit A2 -start DATE") {
		t.Errorf("the issues: %+v", s.Issues)
	}
}

// Your decision that an account ended on a day (D30, revision F2) holds
// once a path reaches 0 by it: when the day before it, its eve, is exact or
// rebuilt and holds nothing, no cash and no instrument, every day from it
// is exact and 0, noted account_end, its flows known. Account 1 sells its
// VTI and withdraws its cash on Tuesday 2026-05-05 and ends on Wednesday.
// When it withdraws less, the eve holds the rest, and every day from the
// end is missing, end_not_empty, naming what it held; when the eve is
// missing, as for a day that no carrier covers, every day from the end is
// missing, end_not_empty, beside the eve's own reasons; and when a row
// booked after the end moved something, as interest paid to the account,
// every day from it is missing too, naming the row, though the eve holds
// nothing. An eve before the series' first day is placed on its own.
func TestAccountEnd(t *testing.T) {
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	// input returns account 1's input, ended on 2026-05-06, that withdraws
	// cents of its cash on 2026-05-05, and more rows.
	input := func(cents int64, more ...history.ValRow) *history.ValuationInput {
		rows := []history.ValRow{
			apiRow("T1", "2026-05-05", at("2026-05-05", 10, 0), 252000, vtiMove(-10_000_000)),
			apiRow("T2", "2026-05-05", at("2026-05-05", 11, 0), -cents),
		}
		in := covering(inputOf(slices.Concat(rows, more), nil, snapshotOf(t, "S1", 1, at("2026-05-01", 16, 5), 100000, held{"VTI", 10_000_000, 250})),
			"api", dayRun{"2026-04-27", "2026-05-10"})
		in.Instruments = map[string]history.ValInstrument{"VTI": {ID: "VTI", Kind: "stock", Symbol: "VTI", AssetType: "COLLECTIVE_INVESTMENT", Multiplier: 1}}
		in.Prices = map[string]*history.ValPrices{"VTI": readOf(t, "P1", "2026-04-27", "2026-05-08", at("2026-05-09", 7, 0), map[nytime.Date]float64{
			"2026-05-01": 250, "2026-05-04": 251, "2026-05-05": 252, "2026-05-06": 253, "2026-05-07": 254, "2026-05-08": 255,
		})}
		in.Accounts[0].End = "2026-05-06"
		return in
	}
	now := at("2026-05-09", 12, 0)
	s := valued(t, input(352000), "2026-05-01", "2026-05-08", now, nil)
	sameDays(t, "ended", s, map[string]string{
		"2026-05-01..2026-05-03": "exact at S1",
		"2026-05-04..2026-05-05": "rebuilt forward S1 one_sided",
		"2026-05-06..2026-05-08": "exact end  account_end",
	})
	if d := dayOf(t, s, "2026-05-06"); worth(d.Cents) != "0.00" || worth(d.CashCents) != "0.00" || !d.Covered || d.Notes[0].Text !=
		"A1 ended on 2026-05-06, by your decision, holding nothing at the end of the day before: it held nothing from that day" {
		t.Errorf("the day it ended: %+v", d)
	}
	if s := valued(t, input(352000), "2026-05-07", "2026-05-08", now, nil); summary(s.Accounts[0].Days[0]) != "exact end  account_end" {
		t.Errorf("an end whose eve is before the series' first day: %+v", s.Accounts[0].Days[0])
	}

	s = valued(t, input(300000), "2026-05-01", "2026-05-08", now, nil)
	sameDays(t, "not empty", s, map[string]string{
		"2026-05-01..2026-05-03": "exact at S1",
		"2026-05-04..2026-05-05": "rebuilt forward S1 one_sided",
		"2026-05-06..2026-05-08": "missing end_not_empty",
	})
	if r := reasonOf(t, s, "2026-05-08", "end_not_empty"); r.Text != "A1 ended on 2026-05-06, by your decision, but at the end of 2026-05-05, the day before, it held 520.00 of cash" {
		t.Errorf("an end whose eve holds cash: %+v", r)
	}

	in := input(352000)
	in.Coverage = nil
	s = valued(t, covering(in, "api", dayRun{"2026-04-27", "2026-05-04"}, dayRun{"2026-05-06", "2026-05-10"}), "2026-05-01", "2026-05-08", now, nil)
	sameDays(t, "an eve missing", s, map[string]string{
		"2026-05-01..2026-05-03": "exact at S1",
		"2026-05-04":             "rebuilt forward S1 one_sided",
		"2026-05-05":             "missing not_whole",
		"2026-05-06..2026-05-08": "missing end_not_empty not_whole",
	})
	eve := dayOf(t, s, "2026-05-05").Reasons
	if r := dayOf(t, s, "2026-05-07").Reasons; len(r) != 2 || r[0].Text != "A1 ended on 2026-05-06, by your decision, which needs the end of 2026-05-05, "+
		"the day before, exact or rebuilt and holding nothing; it is missing, for the reasons beside this" || !reflect.DeepEqual(r[1:], eve) {
		t.Errorf("an end whose eve is missing for %+v is missing for %+v", eve, r)
	}

	s = valued(t, input(352000, apiRow("T3", "2026-05-07", at("2026-05-07", 9, 0), 12)), "2026-05-01", "2026-05-08", now, nil)
	sameDays(t, "a row after", s, map[string]string{
		"2026-05-01..2026-05-03": "exact at S1",
		"2026-05-04..2026-05-05": "rebuilt forward S1 one_sided",
		"2026-05-06..2026-05-08": "missing end_not_empty",
	})
	want := Reason{Code: "end_not_empty", Refs: []string{"T3"}, Text: "A1 ended on 2026-05-06, by your decision, but T3 from it moved or held something"}
	if r := dayOf(t, s, "2026-05-06").Reasons; !reflect.DeepEqual(r, []Reason{want}) {
		t.Errorf("an end with a row after it is missing for %+v, want %+v", r, want)
	}
}
