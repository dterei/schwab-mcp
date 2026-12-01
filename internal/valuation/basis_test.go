package valuation

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nyse"
	"github.com/dterei/schwab-mcp/internal/nytime"
	"github.com/dterei/schwab-mcp/internal/returns"
)

// The tests of the basis build their inputs as the store would read them,
// with these.

// exDate is the first session on the new basis of the 2-for-1 split of VTI
// that the tests of the basis draw: Monday 2026-06-08 (DM Appendix A,
// proto/basis.py).
const exDate nytime.Date = "2026-06-08"

// vtiCloses are VTI's closes as they happened, each on the basis of its
// own session: the close halves on the ex-date.
var vtiCloses = map[nytime.Date]float64{
	"2026-05-18": 190, "2026-05-19": 191, "2026-05-20": 192, "2026-05-21": 193, "2026-05-22": 194, "2026-05-26": 195, "2026-05-27": 196,
	"2026-05-28": 197, "2026-05-29": 198, "2026-06-01": 198.5, "2026-06-02": 199, "2026-06-03": 199.5, "2026-06-04": 200, "2026-06-05": 202,
	"2026-06-08": 101.5, "2026-06-09": 102, "2026-06-10": 103, "2026-06-11": 103.5, "2026-06-12": 104, "2026-06-15": 104.5, "2026-06-16": 105,
	"2026-06-17": 105.5, "2026-06-18": 106, "2026-06-22": 106.5, "2026-06-23": 107,
}

// splitRead returns VTI's prices as the store reads one read of them, the
// ref, that asked for 2026-05-18 to 2026-06-23 and that Schwab answered at
// answered: the closes of the sessions closed by then, those before the
// ex-date halved when it was answered from the ex-date's open on, since
// Schwab's daily closes are adjusted for splits (RP §2.4).
func splitRead(t *testing.T, ref string, answered time.Time) *history.ValPrices {
	t.Helper()
	return servedRead(t, ref, answered, vtiCloses, func(d nytime.Date, c float64) float64 {
		if d < exDate && !answered.Before(nyAt(t, exDate, 9, 30)) {
			return c / 2
		}
		return c
	})
}

// servedRead returns a ticker's prices as the store reads one read of
// them, the ref, that asked for 2026-05-18 to 2026-06-23 and that Schwab
// answered at answered: of closes, those of the sessions closed by then,
// each as served gives it.
func servedRead(t *testing.T, ref string, answered time.Time, closes map[nytime.Date]float64, served func(nytime.Date, float64) float64) *history.ValPrices {
	t.Helper()
	last, err := nyse.LastClosed(answered)
	if err != nil {
		t.Fatal(err)
	}
	out := map[nytime.Date]float64{}
	for d, c := range closes {
		if d <= last.Date {
			out[d] = served(d, c)
		}
	}
	return readOf(t, ref, "2026-05-18", "2026-06-23", answered, out)
}

// flatRead returns a ticker's prices as the store reads one read of them,
// P1, answered at 07:00 on 2026-06-24, of the close c on every session from
// 2026-05-18 to 2026-06-23 but those of skip.
func flatRead(t *testing.T, c float64, skip ...nytime.Date) *history.ValPrices {
	t.Helper()
	closes := map[nytime.Date]float64{}
	for d := range vtiCloses {
		if !slices.Contains(skip, d) {
			closes[d] = c
		}
	}
	return readOf(t, "P1", "2026-05-18", "2026-06-23", nyAt(t, "2026-06-24", 7, 0), closes)
}

// revised returns the prices of the reads older and newer, the newer the
// basis, with the adjustments that history.CompareCloses gives of their
// closes, as ValuationInput gives them.
func revised(older, newer *history.ValPrices) *history.ValPrices {
	v := *newer
	v.Reads = []history.ValPriceRead{older.Basis, newer.Basis}
	for _, a := range history.CompareCloses(older.Bars, newer.Bars) {
		v.Adjustments = append(v.Adjustments, history.ValPriceAdjustment{Older: older.Basis.Ref, Newer: newer.Basis.Ref, PriceAdjustment: a})
	}
	return &v
}

// splitRow returns C1.1, a counted History row of account 1, a Stock Split
// booked and posted on day, that moved micros of the instrument id.
func splitRow(day nytime.Date, id string, micros int64) history.ValRow {
	x := fileRow("C1.1", day, day, 0, history.ValMove{Instrument: id, Micros: new(micros)})
	x.Kind, x.Category = "Stock Split", "other"
	return x
}

// basisInput returns an input of rows, uncounted rows and snapshots, as
// inputOf gives it, that api covers from 2026-05-01 to 2026-06-30, of the
// stocks that prices read.
func basisInput(rows, uncounted []history.ValRow, prices map[string]*history.ValPrices, snapshots ...history.ValSnapshot) *history.ValuationInput {
	in := covering(inputOf(rows, uncounted, snapshots...), "api", dayRun{"2026-05-01", "2026-06-30"})
	in.Instruments, in.Prices = map[string]history.ValInstrument{}, prices
	for id := range prices {
		in.Instruments[id] = history.ValInstrument{ID: id, Kind: "stock", Symbol: id, AssetType: "EQUITY", Multiplier: 1}
	}
	return in
}

// sameValues checks that account 1's days of s are worth what want says,
// by runs of days as sameDays takes them, "nothing" for none.
func sameValues(t *testing.T, what string, s *Series, want map[string]string) {
	t.Helper()
	for run, worthWant := range want {
		from, to, _ := strings.Cut(run, "..")
		if to == "" {
			to = from
		}
		for d := nytime.Date(from); d <= nytime.Date(to); d = mustDays(t, d, 1) {
			if got := worth(dayOf(t, s, d).Cents); got != worthWant {
				t.Errorf("%s: %s is worth %s, want %s", what, d, got, worthWant)
			}
		}
	}
}

// basisOn returns B of account 1's holding of the instrument id on the day
// d of s, as the day keeps it.
func basisOn(t *testing.T, s *Series, d nytime.Date, id string) Ratio {
	t.Helper()
	if h := heldOn(dayOf(t, s, d), id); h != nil {
		return h.Basis
	}
	t.Fatalf("%s holds no %s", d, id)
	return Ratio{}
}

// A holding is worth its quantity as held times the close as its basis read
// served it times B (D21): the ratios of the splits credited after the day
// whose split the read holds, over those credited on or before it whose
// split the read lacks. So every day is right whichever comes first, the
// credit or the ex-date, as proto/basis.py's cases show of 100 shares of
// VTI, whose 2-for-1 split takes effect on Monday 2026-06-08, worth 20,000
// on Thursday, 20,200 on Friday and the weekend, 20,300 on Monday and
// 20,400 on Tuesday: with the split's row as of Friday, the payable day,
// or on Tuesday, after the ex-date, and the prices read on Wednesday
// morning, which a split of the closes against those read on Saturday
// morning shows to hold the split, so that B is 2 before the credit and 1
// after; with the row as of Friday and the prices read on Saturday
// morning, before the ex-date, which the check of an anchor's mark weeks
// before shows to lack it, so that B is 1 before the credit and 1/2 after,
// and Monday and Tuesday have no close; and with the row held out, the
// path back from an anchor of 200 on Tuesday, which nothing undoes, with B
// 1. A buy of 50 old shares on Thursday at 199.00, on that path, checks at
// 1.99 times the close, near 2/1: the days up to Tuesday, whose anchor's
// mark checks, are not priced (basis_mismatch). Schwab's figure beside an
// anchor's day takes the anchor's quantity at the day's B, as the day's
// holding does, so that the anchor of 100 shares the day before Thursday,
// at half its close times 2, is worth Schwab's value of it.
//
// DM Appendix A's split rows, dated on the payable day, the ex-date and two
// days late, each give 20,000, 20,200, 20,200, 20,200, 30,300, 30,400 and
// 30,600 from Thursday to Wednesday, a deposit of 10,000.00 on Monday among
// them, and a time-weighted return of 2.3377% through internal/returns;
// RM example 3, the row on the payable day, 1.3344% from Thursday to
// Monday.
//
// A credit's ratio is what it took the account's holding from and to: 10
// for 1 of 1 share credited 9; 3 for 2 of 15.5 shares credited 7.5, a
// Cash In Lieu row paying the quarter that the 23.25 shares leave, though
// 46/31 takes 15.5 to 23 exactly; and none of 101 shares credited 50, half
// a share short of 3 for 2, with no Cash In Lieu row, nor of 7 for 3 of 100
// shares credited 133, a third short, which leaves the days before the
// credit unpriced (split_ratio_unknown).
//
// A credit's split is in the basis read when a split of the closes shows
// it, when the read was answered after the fifth session after the credit
// had closed, or when a check before the credit's window fits one choice
// alone; with none of them, every day of it is unpriced
// (split_not_in_prices), as with the row as of Friday and the read on
// Saturday morning, but no anchor weeks before, or a read answered a
// minute before the close of Friday 2026-06-12, the fifth session after
// it, and not one answered at that close.
//
// A split that the closes show, of a holding that the account holds no
// credit of, as the held-out row, leaves its days before the last day it
// may take effect on unpriced, and those of an anchor fetched before the
// fifth session after it ended (split_without_row). A change of every close
// before a day by 49/50, which history.CompareCloses takes for a split of
// 50 for 49, is taken for one only with a row that credits it, and else
// leaves the days before it unpriced, as does a factor of 0.97, which is
// no split's (adjustment_unknown); a split of 6 for 5 with its credit row
// is a split.
func TestBasis(t *testing.T) {
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	now := at("2026-06-24", 12, 0)
	vti := map[string]string{"2026-06-04": "20000.00", "2026-06-05..2026-06-07": "20200.00", "2026-06-08": "20300.00", "2026-06-09": "20400.00"}
	s0 := snapshotOf(t, "S0", 1, at("2026-05-20", 16, 5), 0, held{"VTI", 100_000_000, 192})
	s1 := snapshotOf(t, "S1", 1, at("2026-06-03", 16, 5), 0, held{"VTI", 100_000_000, 199.5})
	s2 := snapshotOf(t, "S2", 1, at("2026-06-09", 16, 5), 0, held{"VTI", 200_000_000, 102})
	saturday, wednesday := at("2026-06-06", 7, 0), at("2026-06-10", 7, 0)
	heldOut := splitRow("2026-06-05", "VTI", 100_000_000)
	heldOut.CountedWhy, heldOut.Flags = "held_out", []string{"held_out"}
	buy := apiRow("T1", "2026-06-04", at("2026-06-04", 10, 0), -995000, history.ValMove{Instrument: "VTI", Micros: new(int64(50_000_000)), Price: new(199.0)})
	notInPrices := func(read string, fifth nytime.Date) Reason {
		return Reason{
			Code: "split_not_in_prices", IDs: []string{"VTI"}, Refs: []string{"C1.1", read},
			Text: "C1.1, a Stock Split of VTI on 2026-06-05, credited a 2-for-1 split, and " + read + ", the basis read of its prices, was answered before " +
				string(fifth) + "'s session, the fifth after it, had closed: no split of its closes from one read to the next, and no check of a price before it " +
				"that one choice alone fits, shows whether " + read + " holds the split, so that its days are not priced until schwabtx prices -symbols VTI reads them after then",
		}
	}
	for _, c := range []struct {
		what       string
		rows       []history.ValRow
		uncounted  []history.ValRow
		prices     *history.ValPrices
		snapshots  []history.ValSnapshot
		want       map[string]string
		values     map[string]string
		basis      map[nytime.Date]Ratio
		reason     Reason
		reasonDays []nytime.Date
	}{
		{
			what: "the row as of Friday, read on Wednesday", rows: []history.ValRow{splitRow("2026-06-05", "VTI", 100_000_000)},
			prices: revised(splitRead(t, "P1", saturday), splitRead(t, "P2", wednesday)), snapshots: []history.ValSnapshot{s1, s2},
			want:   map[string]string{"2026-06-03": "exact at S1", "2026-06-04..2026-06-08": "rebuilt forward S1", "2026-06-09": "exact at S2"},
			values: vti, basis: map[nytime.Date]Ratio{"2026-06-04": {2, 1}, "2026-06-05": {1, 1}, "2026-06-09": {1, 1}},
		},
		{
			what: "the row on Tuesday, read on Wednesday", rows: []history.ValRow{splitRow("2026-06-09", "VTI", 100_000_000)},
			prices: revised(splitRead(t, "P1", saturday), splitRead(t, "P2", wednesday)), snapshots: []history.ValSnapshot{s1, s2},
			want:   map[string]string{"2026-06-03": "exact at S1", "2026-06-04..2026-06-08": "rebuilt forward S1", "2026-06-09": "exact at S2"},
			values: vti, basis: map[nytime.Date]Ratio{"2026-06-08": {2, 1}, "2026-06-09": {1, 1}},
		},
		{
			what: "the row as of Friday, read on Saturday, before the ex-date", rows: []history.ValRow{splitRow("2026-06-05", "VTI", 100_000_000)},
			prices: splitRead(t, "P1", saturday), snapshots: []history.ValSnapshot{s0, s1, s2},
			want: map[string]string{
				"2026-06-03": "exact at S1", "2026-06-04..2026-06-07": "rebuilt forward S1",
				"2026-06-08": "missing forward S1 no_price_read", "2026-06-09": "missing at S2 no_price_read",
			},
			values: map[string]string{"2026-06-03": "19950.00", "2026-06-04": "20000.00", "2026-06-05..2026-06-07": "20200.00"},
			basis:  map[nytime.Date]Ratio{"2026-06-04": {1, 1}, "2026-06-05": {1, 2}},
		},
		{
			what: "the row as of Friday, read on Saturday, with no check before it", rows: []history.ValRow{splitRow("2026-06-05", "VTI", 100_000_000)},
			prices: splitRead(t, "P1", saturday), snapshots: []history.ValSnapshot{s1, s2},
			want: map[string]string{
				"2026-06-03": "missing at S1 split_not_in_prices", "2026-06-04..2026-06-08": "missing forward S1 split_not_in_prices",
				"2026-06-09": "missing at S2 split_not_in_prices",
			},
			reason: notInPrices("P1", "2026-06-12"), reasonDays: []nytime.Date{"2026-06-03", "2026-06-09"},
		},
		{
			what: "the row as of Friday, read a minute before the fifth session after it closed", rows: []history.ValRow{splitRow("2026-06-05", "VTI", 100_000_000)},
			prices: splitRead(t, "P1", at("2026-06-12", 15, 59)), snapshots: []history.ValSnapshot{s1, s2},
			want: map[string]string{
				"2026-06-03": "missing at S1 split_not_in_prices", "2026-06-04..2026-06-08": "missing forward S1 split_not_in_prices",
				"2026-06-09": "missing at S2 split_not_in_prices",
			},
			reason: notInPrices("P1", "2026-06-12"), reasonDays: []nytime.Date{"2026-06-05"},
		},
		{
			what: "the row as of Friday, read as the fifth session after it closed", rows: []history.ValRow{splitRow("2026-06-05", "VTI", 100_000_000)},
			prices: splitRead(t, "P1", at("2026-06-12", 16, 0)), snapshots: []history.ValSnapshot{s1, s2},
			want:   map[string]string{"2026-06-03": "exact at S1", "2026-06-04..2026-06-08": "rebuilt forward S1", "2026-06-09": "exact at S2"},
			values: vti,
		},
		{
			what: "the row held out, back from Tuesday's 200", uncounted: []history.ValRow{heldOut},
			prices: splitRead(t, "P1", wednesday), snapshots: []history.ValSnapshot{s2},
			want:   map[string]string{"2026-06-03..2026-06-08": "rebuilt back S2 one_sided", "2026-06-09": "exact at S2"},
			values: map[string]string{"2026-06-03": "19950.00", "2026-06-04": "20000.00", "2026-06-05..2026-06-07": "20200.00", "2026-06-08": "20300.00", "2026-06-09": "20400.00"},
			basis:  map[nytime.Date]Ratio{"2026-06-04": {1, 1}},
		},
		{
			what: "the row held out, and a buy of 50 old shares on Thursday at 199.00", rows: []history.ValRow{buy}, uncounted: []history.ValRow{heldOut},
			prices: splitRead(t, "P1", wednesday), snapshots: []history.ValSnapshot{s2},
			want: map[string]string{"2026-06-03..2026-06-08": "missing back S2 basis_mismatch", "2026-06-09": "exact at S2"},
			reason: Reason{
				Code: "basis_mismatch", IDs: []string{"VTI"}, Refs: []string{"T1", "P1"},
				Text: "T1's price of VTI on 2026-06-04, 199.00 a share, is 1.99 times P1's close of 2026-06-04, 100.00, times its basis, 1/1, outside 0.8 to 1.25: " +
					"near 2/1, as of a 2-for-1 split that the store holds no row of, or a ticker that two companies used; its days are not priced before 2026-06-09, " +
					"the market date of S2, whose mark checks, nor those whose holdings come from an anchor fetched before it",
			},
			reasonDays: []nytime.Date{"2026-06-03", "2026-06-08"},
		},
		{
			what: "the row held out, a split of the closes showing the split", uncounted: []history.ValRow{heldOut},
			prices: revised(splitRead(t, "P1", saturday), splitRead(t, "P2", wednesday)), snapshots: []history.ValSnapshot{s2},
			want: map[string]string{"2026-06-03..2026-06-08": "missing back S2 split_without_row", "2026-06-09": "missing at S2 split_without_row"},
			reason: Reason{
				Code: "split_without_row", IDs: []string{"VTI"}, Refs: []string{"P1", "P2"},
				Text: "P2's closes of VTI before 2026-06-08 are P1's times 1/2, as of a 2-for-1 split, and the account holds no row that credits its shares of VTI on it: " +
					"what it held before 2026-06-10, and what an anchor of the account fetched before the end of 2026-06-17 held, may be on the old basis, so that those days of VTI are not priced",
			},
			reasonDays: []nytime.Date{"2026-06-03", "2026-06-09"},
		},
	} {
		in := basisInput(c.rows, c.uncounted, map[string]*history.ValPrices{"VTI": c.prices}, c.snapshots...)
		s := valued(t, in, "2026-06-03", "2026-06-09", now, nil)
		sameDays(t, c.what, s, c.want)
		sameValues(t, c.what, s, c.values)
		for d, want := range c.basis {
			if got := basisOn(t, s, d, "VTI"); got != want {
				t.Errorf("%s: %s's B is %v, want %v", c.what, d, got, want)
			}
		}
		for _, d := range c.reasonDays {
			if r := reasonOf(t, s, d, c.reason.Code); !sameReason(r, c.reason) {
				t.Errorf("%s: %s's %s is\n%+v, want\n%+v", c.what, d, c.reason.Code, r, c.reason)
			}
		}
	}

	// Schwab's figure beside S1's day, before the row on Tuesday, takes S1's
	// quantity at the day's B, as the day's holding: 100 shares at 99.75
	// times 2, Schwab's 19,950.00, and no window.
	in := basisInput([]history.ValRow{splitRow("2026-06-09", "VTI", 100_000_000)}, nil,
		map[string]*history.ValPrices{"VTI": revised(splitRead(t, "P1", saturday), splitRead(t, "P2", wednesday))}, s1, s2)
	f := dayOf(t, valued(t, in, "2026-06-03", "2026-06-09", now, nil), "2026-06-03").Schwab
	if f == nil || !sameCents(f.DiffCents, new(int64(0))) || f.WindowCents != 0 || len(f.Prices) != 1 || f.Prices[0].Cents != 1_995_000 ||
		f.Prices[0].SchwabCents != 1_995_000 {
		t.Errorf("Schwab's figure beside 2026-06-03, at B 2/1, is %+v; want no difference, VTI's part 19,950.00 against Schwab's 19,950.00", f)
	}

	// DM Appendix A and RM example 3.
	for _, credit := range []nytime.Date{"2026-06-05", "2026-06-08", "2026-06-10"} {
		in := basisInput([]history.ValRow{
			apiRow("T1", "2026-06-08", at("2026-06-08", 10, 0), 1_000_000),
			splitRow(credit, "VTI", 100_000_000),
		}, nil, map[string]*history.ValPrices{"VTI": revised(splitRead(t, "P1", saturday), splitRead(t, "P2", at("2026-06-11", 7, 0)))},
			s1, snapshotOf(t, "S2", 1, at("2026-06-10", 16, 5), 1_000_000, held{"VTI", 200_000_000, 103}))
		s := valued(t, in, "2026-06-04", "2026-06-10", now, nil)
		what := "DM Appendix A, the row dated " + string(credit)
		sameValues(t, what, s, map[string]string{
			"2026-06-04": "20000.00", "2026-06-05..2026-06-07": "20200.00", "2026-06-08": "30300.00", "2026-06-09": "30400.00", "2026-06-10": "30600.00",
		})
		var values []returns.Value
		for _, d := range s.Accounts[0].Days {
			if d.Cents != nil {
				values = append(values, returns.Value{Day: d.Day, Amount: float64(*d.Cents) / 100})
			}
		}
		flows := []returns.Flow{{Day: "2026-06-08", Amount: 10_000}}
		if r, err := returns.TimeWeighted(values, flows); err != nil || fmt.Sprintf("%.4f%%", r.Return*100) != "2.3377%" {
			t.Errorf("%s: the time-weighted return is %.4f%% (%v), want 2.3377%%", what, r.Return*100, err)
		}
		if credit != "2026-06-05" {
			continue
		}
		if r, err := returns.TimeWeighted(values[:5], flows); err != nil || fmt.Sprintf("%.4f%%", r.Return*100) != "1.3344%" {
			t.Errorf("RM example 3: the time-weighted return from Thursday to Monday is %.4f%% (%v), want 1.3344%%", r.Return*100, err)
		}
		want := []Split{{ID: "VTI", Credit: credit, Ratio: Ratio{2, 1}, From: "revision", Refs: []string{"C1.1", "P1", "P2"}, Applied: true}}
		if !reflect.DeepEqual(s.Accounts[0].Splits, want) {
			t.Errorf("%s: the splits are %+v, want %+v", what, s.Accounts[0].Splits, want)
		}
	}

	// The ratio of a credit, of a read answered after the fifth session after
	// it, which holds it.
	lieu := fileRow("C1.2", "2026-06-08", "2026-06-08", 1500)
	lieu.Kind, lieu.Instrument = "Cash In Lieu", "ABC"
	unknown := func(what string) Reason {
		return Reason{
			Code: "split_ratio_unknown", IDs: []string{"ABC"}, Refs: []string{"C1.1"},
			Text: "C1.1, a Stock Split of ABC on 2026-06-05, credited a split whose ratio is not known: it took what the account held of it, by the rows from S1, " +
				what + ", which no split of p for q, each from 1 to 50, does within History's places, and no Cash In Lieu row of it within 10 sessions " +
				"pays a fraction of a share; its days of ABC before then are not priced",
		}
	}
	for _, c := range []struct {
		what          string
		before, added int64
		price         float64
		lieu          bool
		ratio         Ratio
		values        map[string]string
		reason        Reason
	}{
		{
			what: "10 for 1 of 1 share credited 9", before: 1_000_000, added: 9_000_000, price: 160, ratio: Ratio{10, 1},
			values: map[string]string{"2026-06-03..2026-06-04": "1600.00", "2026-06-05..2026-06-09": "1600.00"},
		},
		{
			what: "3 for 2 of 15.5 shares credited 7.5, a Cash In Lieu row paying the quarter", before: 15_500_000, added: 7_500_000, price: 60, lieu: true,
			ratio: Ratio{3, 2}, values: map[string]string{"2026-06-03..2026-06-04": "1395.00", "2026-06-05..2026-06-07": "1380.00", "2026-06-08..2026-06-09": "1395.00"},
		},
		{
			what: "101 shares credited 50, with no Cash In Lieu row", before: 101_000_000, added: 50_000_000, price: 60,
			values: map[string]string{"2026-06-03..2026-06-04": "nothing", "2026-06-05..2026-06-09": "9060.00"}, reason: unknown("from 101 to 151"),
		},
		{
			what: "7 for 3 of 100 shares credited 133", before: 100_000_000, added: 133_000_000, price: 30,
			values: map[string]string{"2026-06-03..2026-06-04": "nothing", "2026-06-05..2026-06-09": "6990.00"}, reason: unknown("from 100 to 233"),
		},
	} {
		rows := []history.ValRow{splitRow("2026-06-05", "ABC", c.added)}
		cash := int64(0)
		if c.lieu {
			rows, cash = append(rows, lieu), 1500
		}
		in := basisInput(rows, nil, map[string]*history.ValPrices{"ABC": flatRead(t, c.price)},
			snapshotOf(t, "S1", 1, at("2026-06-03", 16, 5), 0, held{"ABC", c.before, c.price * float64(c.before+c.added) / float64(c.before)}),
			snapshotOf(t, "S2", 1, at("2026-06-10", 16, 5), cash, held{"ABC", c.before + c.added, c.price}))
		s := valued(t, in, "2026-06-03", "2026-06-09", now, nil)
		sameValues(t, c.what, s, c.values)
		if c.reason.Code != "" {
			sameDays(t, c.what, s, map[string]string{
				"2026-06-03": "missing at S1 split_ratio_unknown", "2026-06-04": "missing forward S1 split_ratio_unknown", "2026-06-05..2026-06-09": "rebuilt forward S1",
			})
			if r := reasonOf(t, s, "2026-06-04", "split_ratio_unknown"); !sameReason(r, c.reason) {
				t.Errorf("%s: the reason is\n%+v, want\n%+v", c.what, r, c.reason)
			}
			continue
		}
		want := []Split{{ID: "ABC", Credit: "2026-06-05", Ratio: c.ratio, From: "credit", Refs: []string{"C1.1"}, Applied: true}}
		if got := s.Accounts[0].Splits; !reflect.DeepEqual(got, want) || basisOn(t, s, "2026-06-04", "ABC") != c.ratio {
			t.Errorf("%s: the splits are %+v, 2026-06-04's B %v; want %+v", c.what, got, basisOn(t, s, "2026-06-04", "ABC"), want)
		}
	}

	// Changes of every close before a day by one factor that is no split
	// that a row credits.
	scaled := func(f float64) *history.ValPrices {
		v := servedRead(t, "P2", at("2026-06-11", 7, 0), vtiCloses, func(d nytime.Date, _ float64) float64 {
			if d < exDate {
				return 50 * f
			}
			return 50
		})
		return revised(servedRead(t, "P1", at("2026-06-10", 7, 0), vtiCloses, func(nytime.Date, float64) float64 { return 50 }), v)
	}
	for _, c := range []struct {
		what   string
		factor float64
		rows   []history.ValRow
		after  int64
		want   map[string]string
		reason Reason
	}{
		{
			what: "49/50 with no row", factor: 0.98, after: 10_000_000,
			want: map[string]string{"2026-06-03": "missing at S1 adjustment_unknown", "2026-06-04..2026-06-07": "missing forward S1 adjustment_unknown", "2026-06-08..2026-06-09": "rebuilt forward S1"},
			reason: Reason{
				Code: "adjustment_unknown", IDs: []string{"GHI"}, Refs: []string{"P1", "P2"},
				Text: "P2's closes of GHI before 2026-06-08 are P1's times 49/50, as of a 50-for-49 split, a factor within 0.8 to 1.25, which the series takes for " +
					"a split only with a row that credits it, and none does: its closes are not used before 2026-06-08, by when it took effect",
			},
		},
		{
			what: "0.97, a dividend's", factor: 0.97, after: 10_000_000,
			want: map[string]string{"2026-06-03": "missing at S1 adjustment_unknown", "2026-06-04..2026-06-07": "missing forward S1 adjustment_unknown", "2026-06-08..2026-06-09": "rebuilt forward S1"},
			reason: Reason{
				Code: "adjustment_unknown", IDs: []string{"GHI"}, Refs: []string{"P1", "P2"},
				Text: "P2's closes of GHI before 2026-06-08 are P1's times 0.97, which is no split's ratio, as an adjustment for a dividend would be, " +
					"which Schwab is not known to make (Q8): its closes are not used before 2026-06-08, by when it took effect",
			},
		},
		{
			what: "6 for 5 with its row", factor: 5.0 / 6, rows: []history.ValRow{splitRow("2026-06-08", "GHI", 2_000_000)}, after: 12_000_000,
			want: map[string]string{"2026-06-03": "exact at S1", "2026-06-04..2026-06-09": "rebuilt forward S1"},
		},
	} {
		in := basisInput(c.rows, nil, map[string]*history.ValPrices{"GHI": scaled(c.factor)},
			snapshotOf(t, "S1", 1, at("2026-06-03", 16, 5), 0, held{"GHI", 10_000_000, 50 * c.factor}),
			snapshotOf(t, "S2", 1, at("2026-06-10", 16, 5), 0, held{"GHI", c.after, 50}))
		s := valued(t, in, "2026-06-03", "2026-06-09", now, nil)
		sameDays(t, c.what, s, c.want)
		if c.reason.Code != "" {
			if r := reasonOf(t, s, "2026-06-05", c.reason.Code); !sameReason(r, c.reason) {
				t.Errorf("%s: the reason is\n%+v, want\n%+v", c.what, r, c.reason)
			}
			continue
		}
		sameValues(t, c.what, s, map[string]string{"2026-06-03..2026-06-07": "500.00", "2026-06-08..2026-06-09": "600.00"})
	}
}

// Every counted trade's price and every anchor's mark of a stock is checked
// against the close of its session times B (D26), and passes within 0.8 to
// 1.25 of it, both included: a buy at 80.00 and one at 125.00 of a close of
// 100.00 pass; one at 79.99 fails near 4/5 and one at 125.01 near 5/4, each
// basis_mismatch, which leaves the days before the next anchor whose mark
// passes unpriced, those of the anchors fetched before it among them. A
// ticker whose read is of another company's closes, 3.7 times, fails at
// every anchor, so that no day is priced (price_check_failed). An anchor of
// 100 shares at 200.00 against closes of 100.00, a split that the store
// holds no row of, fails at 2/1 (basis_mismatch). A check within five
// sessions either side of a split's credit is skipped, since the ex-date
// may lie either side of it: an anchor on Friday 2026-06-12, the fifth
// session after the credit, whose mark is of the old basis, as Schwab's may
// be before it credits the shares, and not one on the Monday after. A
// failure leaves the days unpriced up to the first check of an anchor's
// mark that passes after the last failure, not of a trade: a trade's price
// says nothing of the quantities that a path carries past it.
func TestChecks(t *testing.T) {
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	now := at("2026-06-24", 12, 0)
	s1 := snapshotOf(t, "S1", 1, at("2026-06-03", 16, 5), 0, held{"AAA", 100_000_000, 100})
	for _, c := range []struct {
		price float64
		near  string
	}{{80, ""}, {125, ""}, {79.99, "4/5"}, {125.01, "5/4"}} {
		what := fmt.Sprintf("a buy at %v of a close of 100.00", c.price)
		cents, _ := holdingCents(1_000_000, c.price, Ratio{1, 1})
		in := basisInput([]history.ValRow{apiRow("T1", "2026-06-04", at("2026-06-04", 10, 0), -cents,
			history.ValMove{Instrument: "AAA", Micros: new(int64(1_000_000)), Price: new(c.price)})}, nil,
			map[string]*history.ValPrices{"AAA": flatRead(t, 100)},
			s1, snapshotOf(t, "S2", 1, at("2026-06-10", 16, 5), -cents, held{"AAA", 101_000_000, 100}))
		s := valued(t, in, "2026-06-03", "2026-06-11", now, nil)
		if c.near == "" {
			sameDays(t, what, s, map[string]string{
				"2026-06-03": "exact at S1", "2026-06-04..2026-06-09": "rebuilt forward S1", "2026-06-10": "exact at S2", "2026-06-11": "rebuilt forward S2 one_sided",
			})
			continue
		}
		sameDays(t, what, s, map[string]string{
			"2026-06-03": "missing at S1 basis_mismatch", "2026-06-04..2026-06-09": "missing forward S1 basis_mismatch",
			"2026-06-10": "exact at S2", "2026-06-11": "rebuilt forward S2 one_sided",
		})
		if r := reasonOf(t, s, "2026-06-04", "basis_mismatch"); !strings.Contains(r.Text, ": near "+c.near+",") || !slices.Equal(r.Refs, []string{"T1", "P1"}) {
			t.Errorf("%s: the reason is %+v, want one naming %s", what, r, c.near)
		}
	}

	s2 := snapshotOf(t, "S2", 1, at("2026-06-10", 16, 5), 0, held{"AAA", 100_000_000, 100})
	in := basisInput(nil, nil, map[string]*history.ValPrices{"AAA": flatRead(t, 370)}, s1, s2)
	s := valued(t, in, "2026-06-03", "2026-06-11", now, nil)
	sameDays(t, "a reused ticker", s, map[string]string{
		"2026-06-03": "missing at S1 price_check_failed", "2026-06-04..2026-06-09": "missing forward S1 price_check_failed",
		"2026-06-10": "missing at S2 price_check_failed", "2026-06-11": "missing forward S2 price_check_failed",
	})
	if r := reasonOf(t, s, "2026-06-11", "price_check_failed"); r.Text != "S2's mark of AAA, 100.00 a share, its market value of 10000.00 over its 100, "+
		"is 0.2703 times P1's close of 2026-06-10, 370.00, times its basis, 1/1, outside 0.8 to 1.25: as of a ticker that two companies used, or a split "+
		"that the store holds no row of; no anchor's mark of AAA after it checks, so that none of its days is priced" || !slices.Equal(r.Refs, []string{"S2", "P1"}) {
		t.Errorf("a reused ticker: the reason is %+v", r)
	}

	in = basisInput(nil, nil, map[string]*history.ValPrices{"AAA": flatRead(t, 100)},
		snapshotOf(t, "S1", 1, at("2026-06-03", 16, 5), 0, held{"AAA", 100_000_000, 200}))
	s = valued(t, in, "2026-06-03", "2026-06-05", now, nil)
	sameDays(t, "a split with no row", s, map[string]string{"2026-06-03": "missing at S1 basis_mismatch", "2026-06-04..2026-06-05": "missing forward S1 basis_mismatch"})
	if r := reasonOf(t, s, "2026-06-04", "basis_mismatch"); !strings.Contains(r.Text, " is 2 times P1's close of 2026-06-03, 100.00, times its basis, 1/1, "+
		"outside 0.8 to 1.25: near 2/1, as of a 2-for-1 split that the store holds no row of") {
		t.Errorf("a split with no row: the reason is %+v", r)
	}

	// Of DM Appendix A's split, the row on Friday 2026-06-05, an anchor whose
	// mark is of the old basis, holding the new shares at Schwab's old price.
	for _, c := range []struct {
		day  nytime.Date
		want map[string]string
	}{
		{"2026-06-12", map[string]string{
			"2026-06-03": "exact at S1", "2026-06-04..2026-06-11": "rebuilt forward S1", "2026-06-12..2026-06-14": "exact at S3",
			"2026-06-15": "rebuilt forward S3 one_sided",
		}},
		{"2026-06-15", map[string]string{
			"2026-06-03": "missing at S1 basis_mismatch", "2026-06-04..2026-06-14": "missing forward S1 basis_mismatch", "2026-06-15": "missing at S3 basis_mismatch",
		}},
	} {
		in := basisInput([]history.ValRow{splitRow("2026-06-05", "VTI", 100_000_000)}, nil,
			map[string]*history.ValPrices{"VTI": revised(splitRead(t, "P1", at("2026-06-06", 7, 0)), splitRead(t, "P2", at("2026-06-16", 7, 0)))},
			snapshotOf(t, "S1", 1, at("2026-06-03", 16, 5), 0, held{"VTI", 100_000_000, 199.5}),
			snapshotOf(t, "S3", 1, at(c.day, 16, 5), 0, held{"VTI", 200_000_000, 2 * vtiCloses[c.day]}))
		s := valued(t, in, "2026-06-03", "2026-06-15", now, nil)
		sameDays(t, "an anchor of the old basis on "+string(c.day), s, c.want)
	}

	// A failure, a trade that passes and an anchor that passes.
	in = basisInput([]history.ValRow{apiRow("T1", "2026-06-09", at("2026-06-09", 10, 0), -10000,
		history.ValMove{Instrument: "AAA", Micros: new(int64(1_000_000)), Price: new(100.0)})}, nil,
		map[string]*history.ValPrices{"AAA": servedRead(t, "P1", at("2026-06-24", 7, 0), vtiCloses, func(d nytime.Date, _ float64) float64 {
			if d < exDate {
				return 300
			}
			return 100
		})},
		s1, snapshotOf(t, "S2", 1, at("2026-06-10", 16, 5), -10000, held{"AAA", 101_000_000, 100}),
		snapshotOf(t, "S3", 1, at("2026-06-12", 16, 5), -10000, held{"AAA", 101_000_000, 100}))
	s = valued(t, in, "2026-06-03", "2026-06-14", now, nil)
	sameDays(t, "a failure, then a trade and an anchor that pass", s, map[string]string{
		"2026-06-03": "missing at S1 basis_mismatch", "2026-06-04..2026-06-09": "missing forward S1 basis_mismatch",
		"2026-06-10": "exact at S2", "2026-06-11": "rebuilt forward S2", "2026-06-12..2026-06-14": "exact at S3",
	})
	if r := reasonOf(t, s, "2026-06-09", "basis_mismatch"); !strings.HasPrefix(r.Text, "S1's mark of AAA, 100.00 a share, its market value of 10000.00 over its 100, "+
		"is 0.3333 times P1's close of 2026-06-03, 300.00") || !strings.HasSuffix(r.Text, "; its days are not priced before 2026-06-10, the market date of S2, "+
		"whose mark checks, nor those whose holdings come from an anchor fetched before it") {
		t.Errorf("a failure, then a trade and an anchor that pass: the reason is %+v", r)
	}
}

// A fund that is no money market fund takes its closes once they are
// verified (D25): every trade of it and every anchor's mark of it of a
// session that its read served a close of is within half a cent a share of
// that close times B, a mark's market value within half a cent of the
// quantity at it more, since Schwab rounds it to the cent; and one is.
// Verified by a trade at 25.00 alone, the anchor's day having no close, its
// days between anchors are priced by its closes, and its anchor's day by
// the anchor's mark, as a stock's halt is; by an anchor's mark of 2,500.50
// for 100 at 25.00, half a cent a share and half a cent of the rounding
// over, likewise. A trade at 25.006, or a mark of 2,500.60, refuses them:
// its days but its anchors' take marks only (fund_unverified), naming why.
func TestFundVerification(t *testing.T) {
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	now := at("2026-06-24", 12, 0)
	fund := func(v history.ValSnapshot) history.ValSnapshot { return typed(v, "FND", mutualFund) }
	trade := func(price float64) []history.ValRow {
		cents, _ := holdingCents(10_000_000, price, Ratio{1, 1})
		return []history.ValRow{apiRow("T1", "2026-06-04", at("2026-06-04", 10, 0), -cents,
			history.ValMove{Instrument: "FND", Micros: new(int64(10_000_000)), Price: new(price)})}
	}
	for _, c := range []struct {
		what    string
		rows    []history.ValRow
		anchor  nytime.Date
		mark    float64
		want    map[string]string
		closes  string
		reasons []string
	}{
		{
			what: "by a trade", rows: trade(25), anchor: "2026-06-03", mark: 25,
			want: map[string]string{"2026-06-03": "exact at S1", "2026-06-04..2026-06-05": "rebuilt forward S1 one_sided"},
		},
		{
			what: "by a mark", anchor: "2026-06-04", mark: 25.005,
			want: map[string]string{"2026-06-04": "exact at S1", "2026-06-05": "rebuilt forward S1 one_sided"},
		},
		{
			what: "refused by a trade", rows: trade(25.006), anchor: "2026-06-03", mark: 25,
			want:    map[string]string{"2026-06-03": "exact at S1", "2026-06-04..2026-06-05": "missing forward S1 fund_unverified"},
			closes:  "T1's price of FND on 2026-06-04, 25.006 a share, is more than half a cent a share from P1's close of 2026-06-04, 25.00, times its basis, 1/1",
			reasons: []string{"S1", "T1", "P1"},
		},
		{
			what: "refused by a mark", anchor: "2026-06-04", mark: 25.006,
			want: map[string]string{"2026-06-04": "exact at S1", "2026-06-05": "missing forward S1 fund_unverified"},
			closes: "S1's mark of FND, 25.006 a share, its market value of 2500.60 over its 100, is more than half a cent a share from P1's close of 2026-06-04, " +
				"25.00, times its basis, 1/1",
			reasons: []string{"S1", "P1"},
		},
	} {
		in := basisInput(c.rows, nil, map[string]*history.ValPrices{"FND": flatRead(t, 25, "2026-06-03")},
			fund(snapshotOf(t, "S1", 1, at(c.anchor, 16, 5), 0, held{"FND", 100_000_000, c.mark})))
		in.Instruments["FND"] = history.ValInstrument{ID: "FND", Kind: "stock", Symbol: "FND", AssetType: mutualFund, Multiplier: 1}
		s := valued(t, in, c.anchor, "2026-06-05", now, nil)
		sameDays(t, c.what, s, c.want)
		if c.closes == "" {
			if p := heldOn(dayOf(t, s, "2026-06-05"), "FND").Price; p == nil || p.Source != priceClose || p.PerUnit != 25 {
				t.Errorf("%s: 2026-06-05's price is %+v, want the close of 25", c.what, p)
			}
			continue
		}
		want := Reason{
			Code: "fund_unverified", IDs: []string{"FND"}, Refs: c.reasons,
			Text: "FND is a fund that is no money market fund, since S1 values 100 of it at " + formatCents(int64(c.mark*10_000+0.5)) +
				", and whose closes are not verified, since " + c.closes + ": an anchor's mark prices it, on the days that the anchor stands for",
		}
		if r := reasonOf(t, s, "2026-06-05", "fund_unverified"); !sameReason(r, want) {
			t.Errorf("%s: the reason is\n%+v, want\n%+v", c.what, r, want)
		}
	}
}
