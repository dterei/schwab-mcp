package valuation

import (
	"cmp"
	"fmt"
	"math"
	"math/rand/v2"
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

// revised returns the prices of reads, in the order they were answered,
// the last the basis, with the adjustments that history.CompareCloses
// gives of the closes of each and the next, as ValuationInput gives them.
func revised(reads ...*history.ValPrices) *history.ValPrices {
	v := *reads[len(reads)-1]
	v.Reads = nil
	for i, r := range reads {
		v.Reads = append(v.Reads, r.Basis)
		if i == 0 {
			continue
		}
		older := reads[i-1]
		for _, a := range history.CompareCloses(older.Bars, r.Bars) {
			v.Adjustments = append(v.Adjustments, history.ValPriceAdjustment{Older: older.Basis.Ref, Newer: r.Basis.Ref, PriceAdjustment: a})
		}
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

// splitNotInPrices returns the reason split_not_in_prices of the days of
// VTI of an account whose credit, C1.1, a Stock Split of 2026-06-05, credited
// a 2-for-1 split that nothing shows P1, the basis read of VTI's prices,
// answered before the close of 2026-06-12, the fifth session after it, to
// hold or to lack.
func splitNotInPrices() Reason {
	return Reason{
		Code: "split_not_in_prices", IDs: []string{"VTI"}, Refs: []string{"C1.1", "P1"},
		Text: "C1.1, a Stock Split of VTI on 2026-06-05, credited a 2-for-1 split, and P1, the basis read of its prices, was answered before " +
			"2026-06-12's session, the fifth after it, had closed: no split of its closes from one read to the next shows whether P1 holds the split, " +
			"nor do the checks of prices before it that one choice alone fits agree on one, so that its days are not priced until schwabtx prices -symbols VTI reads them after then",
	}
}

// splitInDoubt returns the reason split_not_in_prices of the days of VTI of
// an account whose credit, C1.1, a Stock Split of 2026-06-05, credited
// what, and whose split change, a change of VTI's closes, leaves in doubt,
// is saying what it is beside the split of the closes that shows the
// credit's, if one does; refs are the reads that the reason names, the
// basis read last.
func splitInDoubt(what, change, is string, refs ...string) Reason {
	return Reason{
		Code: "split_not_in_prices", IDs: []string{"VTI"}, Refs: append([]string{"C1.1"}, refs...),
		Text: "C1.1, a Stock Split of VTI on 2026-06-05, credited " + what + "; but " + change + ", " + is + ", so that whether " + refs[len(refs)-1] +
			", the basis read of its prices, holds the credit's split is not known, and no later read of its prices can show it, " +
			"since the store keeps both reads of that change: its days of VTI are not priced",
	}
}

// secondDay returns the day d of account 2 in s.
func secondDay(t *testing.T, s *Series, d nytime.Date) Day {
	t.Helper()
	for _, as := range s.Accounts {
		for _, x := range as.Days {
			if as.AccountID == 2 && x.Day == d {
				return x
			}
		}
	}
	t.Fatalf("the series holds no day %s of account 2", d)
	return Day{}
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
// after; and with the row held out, the path back from an anchor of 200 on
// Tuesday, which nothing undoes, with B 1, from Friday, the row's day, on:
// the days before it, which the row would enter were it counted, are not
// placed, since no stretch settles it (waiting_row, D27). TestBasisRead
// holds a read that lacks the split. A buy of 50 old shares on Thursday at
// 199.00, on that path, checks at 1.99 times the close, near 2/1: the days
// from Friday up to Tuesday, whose anchor's mark checks, are not priced
// (basis_mismatch). Schwab's figure beside an anchor's day takes the
// anchor's quantity at the day's B, as the day's holding does, so that the
// anchor of 100 shares the day before Thursday, at half its close times 2,
// is worth Schwab's value of it; and so it is when a buy posted after the
// anchor's fetch makes the day's holding 110 shares, the buy the window's.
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
// Cash In Lieu row paying the quarter that the 23.25 shares leave, the one
// likely split that does, though 46/31 takes 15.5 to 23 exactly; and none
// of 101 shares credited 50, half a share short of 3 for 2, with no Cash In
// Lieu row, nor of 7 for 3 of 100 shares credited 133, a third short, nor
// of 5 for 4 of 5 shares credited 1, with a Cash In Lieu row, which 4/3,
// 5/4, 6/5 and 9/7 all take short by less than a share, nor of 3 for 1 of
// 100 millionths of a share credited 200, which 2/1 takes within History's
// places as well: each leaves the days before the credit unpriced
// (split_ratio_unknown). TestCreditRatio holds the rest.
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
// credit of, as the held-out row, leaves its days before the fifth session
// after the last day it may take effect on unpriced, and those of an anchor
// fetched before the session after that ended, on which History posts a
// credit booked as of it (split_without_row). A change of every close
// before a day by 49/50, which history.CompareCloses takes for a split of
// 50 for 49, is taken for one only with a row that credits it, and else
// leaves the days before the fifth session after it unpriced, and those
// whose holdings come from an anchor fetched before the session after that
// ended, which may hold the old quantity of a split with no row, as Monday
// and Tuesday from Wednesday's anchor are (adjustment_unknown); a factor of
// 0.97, 0.73 or 1.07, which is no split's, leaves only the days before it
// unpriced, 1.07 named as raising the closes, as no adjustment that Schwab
// is known to make does; a split of 6 for 5 with its credit row is a split.
func TestBasis(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	now := at("2026-06-24", 12, 0)
	vti := map[string]string{"2026-06-04": "20000.00", "2026-06-05..2026-06-07": "20200.00", "2026-06-08": "20300.00", "2026-06-09": "20400.00"}
	s1 := snapshotOf(t, "S1", 1, at("2026-06-03", 16, 5), 0, held{"VTI", 100_000_000, 199.5})
	s2 := snapshotOf(t, "S2", 1, at("2026-06-09", 16, 5), 0, held{"VTI", 200_000_000, 102})
	saturday, wednesday := at("2026-06-06", 7, 0), at("2026-06-10", 7, 0)
	heldOut := splitRow("2026-06-05", "VTI", 100_000_000)
	heldOut.CountedWhy, heldOut.Flags = "held_out", []string{"held_out"}
	buy := apiRow("T1", "2026-06-04", at("2026-06-04", 10, 0), -995000, history.ValMove{Instrument: "VTI", Micros: new(int64(50_000_000)), Price: new(199.0)})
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
			what: "the row as of Friday, read on Saturday, with no check before it", rows: []history.ValRow{splitRow("2026-06-05", "VTI", 100_000_000)},
			prices: splitRead(t, "P1", saturday), snapshots: []history.ValSnapshot{s1, s2},
			want: map[string]string{
				"2026-06-03": "missing at S1 split_not_in_prices", "2026-06-04..2026-06-08": "missing forward S1 split_not_in_prices",
				"2026-06-09": "missing at S2 split_not_in_prices",
			},
			reason: splitNotInPrices(), reasonDays: []nytime.Date{"2026-06-03", "2026-06-09"},
		},
		{
			what: "the row as of Friday, read a minute before the fifth session after it closed", rows: []history.ValRow{splitRow("2026-06-05", "VTI", 100_000_000)},
			prices: splitRead(t, "P1", at("2026-06-12", 15, 59)), snapshots: []history.ValSnapshot{s1, s2},
			want: map[string]string{
				"2026-06-03": "missing at S1 split_not_in_prices", "2026-06-04..2026-06-08": "missing forward S1 split_not_in_prices",
				"2026-06-09": "missing at S2 split_not_in_prices",
			},
			reason: splitNotInPrices(), reasonDays: []nytime.Date{"2026-06-05"},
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
			want: map[string]string{
				"2026-06-03..2026-06-04": "missing waiting_row", "2026-06-05..2026-06-08": "rebuilt back S2 one_sided", "2026-06-09": "exact at S2",
			},
			values: map[string]string{"2026-06-05..2026-06-07": "20200.00", "2026-06-08": "20300.00", "2026-06-09": "20400.00"},
			basis:  map[nytime.Date]Ratio{"2026-06-05": {1, 1}},
			reason: Reason{
				Code: "waiting_row", IDs: []string{"VTI"}, Refs: []string{"C1.1"},
				Text: "C1.1, a row that does not count, is held out, since the API covers its days and no API row is it; it may count, " +
					"and no stretch whose snapshots agree shows whether it does",
			},
			reasonDays: []nytime.Date{"2026-06-03", "2026-06-04"},
		},
		{
			what: "the row held out, and a buy of 50 old shares on Thursday at 199.00", rows: []history.ValRow{buy}, uncounted: []history.ValRow{heldOut},
			prices: splitRead(t, "P1", wednesday), snapshots: []history.ValSnapshot{s2},
			want: map[string]string{
				"2026-06-03..2026-06-04": "missing waiting_row", "2026-06-05..2026-06-08": "missing back S2 basis_mismatch", "2026-06-09": "exact at S2",
			},
			reason: Reason{
				Code: "basis_mismatch", IDs: []string{"VTI"}, Refs: []string{"T1", "P1"},
				Text: "T1's price of VTI on 2026-06-04, 199.00 a share, is 1.99 times P1's close of 2026-06-04, 100.00, times its basis, 1/1, outside 0.8 to 1.25: " +
					"near 2/1, as of a 2-for-1 split that the store holds no row of, or a ticker that two companies used; its days are not priced before 2026-06-09, " +
					"the market date of S2, whose mark checks, nor those whose holdings come from an anchor fetched before it",
			},
			reasonDays: []nytime.Date{"2026-06-05", "2026-06-08"},
		},
		{
			what: "the row held out, a split of the closes showing the split", uncounted: []history.ValRow{heldOut},
			prices: revised(splitRead(t, "P1", saturday), splitRead(t, "P2", wednesday)), snapshots: []history.ValSnapshot{s2},
			want: map[string]string{
				"2026-06-03..2026-06-04": "missing waiting_row", "2026-06-05..2026-06-08": "missing back S2 split_without_row",
				"2026-06-09": "missing at S2 split_without_row",
			},
			reason: Reason{
				Code: "split_without_row", IDs: []string{"VTI"}, Refs: []string{"P1", "P2"},
				Text: "P2's closes of VTI before 2026-06-08 are P1's times 1/2, as of a 2-for-1 split, and the account holds no row that credits its shares of VTI on it, " +
					"which may be booked as late as 2026-06-17, the fifth session after 2026-06-10, and posted on 2026-06-18, the session after it: what it held " +
					"before 2026-06-17, and what an anchor of the account fetched before the end of 2026-06-18 held, may be on the old basis, so that those days " +
					"of VTI are not priced",
			},
			reasonDays: []nytime.Date{"2026-06-05", "2026-06-09"},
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
	// quantity at the day's B, as the day's holding, and says so: 100 shares
	// at 99.75 times 2, Schwab's 19,950.00, and no window.
	in := basisInput([]history.ValRow{splitRow("2026-06-09", "VTI", 100_000_000)}, nil,
		map[string]*history.ValPrices{"VTI": revised(splitRead(t, "P1", saturday), splitRead(t, "P2", wednesday))}, s1, s2)
	f := dayOf(t, valued(t, in, "2026-06-03", "2026-06-09", now, nil), "2026-06-03").Schwab
	if f == nil || !sameCents(f.DiffCents, new(int64(0))) || f.WindowCents != 0 || len(f.Prices) != 1 || f.Prices[0].Cents != 1_995_000 ||
		f.Prices[0].SchwabCents != 1_995_000 || f.Prices[0].Basis != (Ratio{2, 1}) || f.Prices[0].Price == nil || f.Prices[0].Price.PerUnit != 99.75 {
		t.Errorf("Schwab's figure beside 2026-06-03, at B 2/1, is %+v; want no difference, VTI's part 100 at 99.75 x 2/1, 19,950.00, "+
			"against Schwab's 19,950.00", f)
	}

	// And when a buy of 10 shares posted after S1's fetch makes the day's
	// holding 110, S1's 100 shares are at the day's B still: VTI's part is
	// 19,950.00, the buy is the window's, and the parts sum to no difference.
	in = basisInput([]history.ValRow{
		apiRow("T1", "2026-06-03", at("2026-06-03", 17, 0), -199500, history.ValMove{Instrument: "VTI", Micros: new(int64(10_000_000)), Price: new(199.5)}),
		splitRow("2026-06-09", "VTI", 110_000_000),
	}, nil, map[string]*history.ValPrices{"VTI": revised(splitRead(t, "P1", saturday), splitRead(t, "P2", wednesday))},
		snapshotOf(t, "S1", 1, at("2026-06-03", 16, 5), 199500, held{"VTI", 100_000_000, 199.5}),
		snapshotOf(t, "S2", 1, at("2026-06-09", 16, 5), 0, held{"VTI", 220_000_000, 102}))
	f = dayOf(t, valued(t, in, "2026-06-03", "2026-06-09", now, nil), "2026-06-03").Schwab
	if f == nil || !sameCents(f.DiffCents, new(int64(0))) || f.PriceCents != 0 || f.WindowCents != 0 || len(f.Prices) != 1 || f.Prices[0].Cents != 1_995_000 ||
		f.Prices[0].Basis != (Ratio{2, 1}) || !slices.Equal(f.WindowRefs, []string{"T1"}) {
		t.Errorf("Schwab's figure beside 2026-06-03, at B 2/1, with a buy after S1's fetch, is %+v; want no difference, VTI's part 19,950.00 and T1 the window's", f)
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
	unknownWhy := func(why string) Reason {
		return Reason{
			Code: "split_ratio_unknown", IDs: []string{"ABC"}, Refs: []string{"C1.1"},
			Text: "C1.1, a Stock Split of ABC on 2026-06-05, credited a split whose ratio is not known: it took what the account held of it, by the rows from S1, " +
				why + "; its days of ABC before then are not priced",
		}
	}
	unknown := func(what string) Reason {
		return unknownWhy(what + ", which no split of p for q, each from 1 to 50, does within History's places, and no Cash In Lieu row of it within 10 sessions " +
			"pays a fraction of a share")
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
		{
			what: "5 for 4 of 5 shares credited 1, a Cash In Lieu row paying the quarter", before: 5_000_000, added: 1_000_000, price: 72, lieu: true,
			values: map[string]string{"2026-06-03..2026-06-04": "nothing", "2026-06-05..2026-06-07": "432.00"},
			reason: unknownWhy("from 5 to 6, which more than one likely split, of p for q each up to 10 or one of them 1 and the other up to 50, " +
				"does within History's places or falls short of by less than a share, 4/3 and 5/4 among them"),
		},
		{
			what: "3 for 1 of 100 millionths of a share credited 200", before: 100, added: 200, price: 500,
			values: map[string]string{"2026-06-03..2026-06-04": "nothing", "2026-06-05..2026-06-09": "0.15"},
			reason: unknownWhy("from 0.0001 to 0.0003, which more than one split of p for q, each from 1 to 50, does within History's places, 2/1 and 3/1 among them"),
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
			want: map[string]string{"2026-06-03": "missing at S1 adjustment_unknown", "2026-06-04..2026-06-09": "missing forward S1 adjustment_unknown"},
			reason: Reason{
				Code: "adjustment_unknown", IDs: []string{"GHI"}, Refs: []string{"P1", "P2"},
				Text: "P2's closes of GHI before 2026-06-08 are P1's times 49/50, as of a 50-for-49 split, a ratio strictly between 0.8 and 1.25, which the series " +
					"takes for a split only with a row that credits it, and none does: its closes are not used before 2026-06-08, by when it took effect, nor are " +
					"the days before 2026-06-15, the fifth session after then, as late as a row that credits it may be booked, or whose holdings come from an " +
					"anchor fetched before the end of 2026-06-16, the session after it, on which History posts such a row, which may hold the old quantity of " +
					"a split that no row credits",
			},
		},
		{
			what: "0.97, a dividend's", factor: 0.97, after: 10_000_000,
			want: map[string]string{"2026-06-03": "missing at S1 adjustment_unknown", "2026-06-04..2026-06-07": "missing forward S1 adjustment_unknown", "2026-06-08..2026-06-09": "rebuilt forward S1"},
			reason: Reason{
				Code: "adjustment_unknown", IDs: []string{"GHI"}, Refs: []string{"P1", "P2"},
				Text: "P2's closes of GHI before 2026-06-08 are P1's times 0.97, which is no split's ratio, as an adjustment for a dividend would be, " +
					"which Schwab is not known to make (open question Q8): its closes are not used before 2026-06-08, by when it took effect",
			},
		},
		{
			what: "0.73, no dividend's that Schwab is known to make", factor: 0.73, after: 10_000_000,
			want: map[string]string{"2026-06-03": "missing at S1 adjustment_unknown", "2026-06-04..2026-06-07": "missing forward S1 adjustment_unknown", "2026-06-08..2026-06-09": "rebuilt forward S1"},
			reason: Reason{
				Code: "adjustment_unknown", IDs: []string{"GHI"}, Refs: []string{"P1", "P2"},
				Text: "P2's closes of GHI before 2026-06-08 are P1's times 0.73, which is no split's ratio, as an adjustment for a dividend would be, " +
					"which Schwab is not known to make (open question Q8): its closes are not used before 2026-06-08, by when it took effect",
			},
		},
		{
			what: "1.07, which raises them", factor: 1.07, after: 10_000_000,
			want: map[string]string{"2026-06-03": "missing at S1 adjustment_unknown", "2026-06-04..2026-06-07": "missing forward S1 adjustment_unknown", "2026-06-08..2026-06-09": "rebuilt forward S1"},
			reason: Reason{
				Code: "adjustment_unknown", IDs: []string{"GHI"}, Refs: []string{"P1", "P2"},
				Text: "P2's closes of GHI before 2026-06-08 are P1's times 1.07, which is no split's ratio, and raises them, as no adjustment that Schwab " +
					"is known to make does (open question Q8): its closes are not used before 2026-06-08, by when it took effect",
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

// Whether the basis read holds a credit's split (D22) is what B rests on,
// and what leaves it in doubt leaves days unpriced. Of the row as of
// Friday 2026-06-05 and VTI's prices read on Saturday morning, before the
// ex-date, the check of an anchor's mark weeks before shows the read to
// lack the split: the days before the credit's window, which opens on
// Friday 2026-05-29, the fifth session before it, are worth their closes at
// B 1, and those from it on are not priced (split_not_in_prices), since a
// read that lacks a split may serve the closes from its first day on the
// new basis on as they happened, on the new basis; as a read on Wednesday
// morning does that Schwab answered before applying the split, whose
// Monday close of 101.50 B would halve. Either way the split is not
// applied. A buy at 388.00 on 2026-05-21, twice the close, fits the read
// holding the split, and the anchor's mark weeks before fits it lacking
// it: they do not agree, so every day is unpriced. A buy of 10 shares at
// 192.00 on 2026-05-20 that History restates as 20 at 96.00, on the basis
// after the split, flagged restated_quantity, checks nothing: its price
// fits a read on Wednesday morning that holds the split as though the read
// lacked it, as it would fit whichever basis its quantity were on. With no
// other check before the window, the only anchor before the credit being
// inside it, every day is unpriced (split_not_in_prices), and none is
// worth half what the account held, at B 1; those before the buy, which
// it enters by the path back, are unpriced for its quantity as well
// (quantity_basis_unknown).
//
// A split of the closes that the credit joins shows the read that it ends
// in to hold the split, but not a later read that changes the closes about
// it again: P2 halving the closes before the ex-date and P3, the basis
// read, doubling them back leave every day unpriced, the split in doubt,
// which no later read can settle, and another account that holds the stock
// and no credit of it lists both splits of the closes as not applied. P1
// halving them and P2, the basis read, not, leave every day unpriced too,
// though P2 was answered after the fifth session after the credit, which
// alone would show it to hold the split: the credit does not fit P2's split
// of 1 for 2, so that its ratio is not known either (split_ratio_unknown),
// and that split of the closes, whose ratio is not the credit's, leaves
// the split in doubt, as a split of 2 for 1 does of a credit of 3 for 1
// (TestCreditRatio).
//
// A split of the closes whose newer read served no day after the last that
// changed, P2 read on Saturday morning halving every close that P1, read
// on Friday evening, served, takes effect on the first session after them,
// Monday 2026-06-08, by inference, not on Saturday; no read served that
// day, so that its Split's Ex is "". A change of 0.97 so leaves Saturday
// and Sunday, which take Friday's changed close, unpriced
// (adjustment_unknown). With the row as of Friday, which joins no split of
// the closes, that change, which is no split, leaves whether the read holds
// the credit's split in doubt: every day is unpriced (split_not_in_prices),
// and the reason says that the change is no split.
func TestBasisRead(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	now := at("2026-06-24", 12, 0)
	s0 := snapshotOf(t, "S0", 1, at("2026-05-20", 16, 5), 0, held{"VTI", 100_000_000, 192})
	s1 := snapshotOf(t, "S1", 1, at("2026-06-03", 16, 5), 0, held{"VTI", 100_000_000, 199.5})
	s2 := snapshotOf(t, "S2", 1, at("2026-06-09", 16, 5), 0, held{"VTI", 200_000_000, 102})
	credit := splitRow("2026-06-05", "VTI", 100_000_000)
	// restated is the buy of 10 shares at 192.00 on 2026-05-20 as History
	// restates it on the basis after the split, and restatedCredit the
	// credit of the 110 shares that the account then held.
	restated := fileRow("C1.2", "2026-05-20", "2026-05-20", -192000, history.ValMove{Instrument: "VTI", Micros: new(int64(20_000_000)), Price: new(96.0)})
	restated.Category, restated.Flags = "buy", []string{"restated_quantity"}
	restatedCredit := splitRow("2026-06-05", "VTI", 110_000_000)
	saturday := at("2026-06-06", 7, 0)
	asHappened := func(_ nytime.Date, c float64) float64 { return c }
	halved := func(d nytime.Date, c float64) float64 {
		if d < exDate {
			return c / 2
		}
		return c
	}
	lacking := func(read string) Reason {
		return Reason{
			Code: "split_not_in_prices", IDs: []string{"VTI"}, Refs: []string{"C1.1", read},
			Text: "C1.1, a Stock Split of VTI on 2026-06-05, credited a 2-for-1 split, which " + read + ", the basis read of its prices, lacks, as a check of a price " +
				"before 2026-05-29, the fifth session before it, shows; but " + read + " was answered before 2026-06-12's session, the fifth after it, had closed, " +
				"so that it may serve the closes from the first session on the new basis on as they happened, on the new basis: its days of VTI from 2026-05-29 on " +
				"are not priced until schwabtx prices -symbols VTI reads them after then",
		}
	}
	// doubt is the reason split_not_in_prices of a credit that joins the
	// split of P1 to P2, which P3 doubles back; refused that of a credit
	// whose rows do not fit the split of P1 to P2, which undoes the halving
	// of P1, a read that held the split; and noSplit that of a credit that
	// joins no split of the closes, which P2 changes from P1's by 0.97.
	doubt := splitInDoubt("a 2-for-1 split, as P2's closes of VTI before 2026-06-08 are P1's times 1/2, as of a 2-for-1 split",
		"P3's closes of VTI before 2026-06-08 are P2's times 2/1, as of a 1-for-2 split", "another change of them that may take effect within five sessions of it",
		"P1", "P2", "P3")
	refused := splitInDoubt("a split", "P2's closes of VTI before 2026-06-08 are P1's times 2/1, as of a 1-for-2 split",
		"one that may take effect within five sessions of it and whose ratio does not take what the account held of it before the credit to what it held after",
		"P1", "P2")
	noSplit := splitInDoubt("a 2-for-1 split", "P2's closes of VTI on every day that both served are P1's times 0.97",
		"a change of them that may take effect within five sessions of it and that is no split", "P1", "P2")
	everyDay := map[string]string{
		"2026-06-03": "missing at S1 split_not_in_prices", "2026-06-04..2026-06-08": "missing forward S1 split_not_in_prices", "2026-06-09": "missing at S2 split_not_in_prices",
	}
	for _, c := range []struct {
		what      string
		rows      []history.ValRow
		prices    *history.ValPrices
		snapshots []history.ValSnapshot
		from      nytime.Date
		want      map[string]string
		values    map[string]string
		reason    Reason
		splits    []Split
		others    []Split
	}{
		{
			what: "read on Saturday, before the ex-date", rows: []history.ValRow{credit}, prices: splitRead(t, "P1", saturday),
			snapshots: []history.ValSnapshot{s0, s1, s2}, from: "2026-05-20",
			want: map[string]string{
				"2026-05-20": "exact at S0", "2026-05-21..2026-05-28": "rebuilt forward S0", "2026-05-29..2026-06-02": "missing forward S0 split_not_in_prices",
				"2026-06-03": "missing at S1 split_not_in_prices", "2026-06-04..2026-06-08": "missing forward S1 split_not_in_prices", "2026-06-09": "missing at S2 split_not_in_prices",
			},
			values: map[string]string{"2026-05-20": "19200.00", "2026-05-27": "19600.00", "2026-05-28": "19700.00"},
			reason: lacking("P1"),
			splits: []Split{{ID: "VTI", Credit: "2026-06-05", Ratio: Ratio{2, 1}, From: "credit", Refs: []string{"C1.1"}}},
		},
		{
			what: "read on Wednesday, before Schwab applied the split", rows: []history.ValRow{credit},
			prices: servedRead(t, "P1", at("2026-06-10", 7, 0), vtiCloses, asHappened), snapshots: []history.ValSnapshot{s0, s1, s2}, from: "2026-05-20",
			want: map[string]string{
				"2026-05-20": "exact at S0", "2026-05-21..2026-05-28": "rebuilt forward S0", "2026-05-29..2026-06-02": "missing forward S0 split_not_in_prices",
				"2026-06-03": "missing at S1 split_not_in_prices", "2026-06-04..2026-06-08": "missing forward S1 split_not_in_prices", "2026-06-09": "missing at S2 split_not_in_prices",
			},
			values: map[string]string{"2026-05-20": "19200.00", "2026-05-28": "19700.00"},
			reason: lacking("P1"),
		},
		{
			what: "read on Saturday, a buy at twice the close beside an anchor's mark weeks before",
			rows: []history.ValRow{
				credit,
				apiRow("T1", "2026-05-21", at("2026-05-21", 10, 0), -388000, history.ValMove{Instrument: "VTI", Micros: new(int64(1_000_000)), Price: new(388.0)}),
				apiRow("T2", "2026-05-22", at("2026-05-22", 10, 0), 388000, history.ValMove{Instrument: "VTI", Micros: new(int64(-1_000_000)), Price: new(388.0)}),
			},
			prices: splitRead(t, "P1", saturday), snapshots: []history.ValSnapshot{s0, s1, s2}, from: "2026-05-20",
			want: map[string]string{
				"2026-05-20": "missing at S0 split_not_in_prices", "2026-05-21..2026-06-02": "missing forward S0 split_not_in_prices",
				"2026-06-03": "missing at S1 split_not_in_prices", "2026-06-04..2026-06-08": "missing forward S1 split_not_in_prices", "2026-06-09": "missing at S2 split_not_in_prices",
			},
			reason: splitNotInPrices(),
			splits: []Split{{ID: "VTI", Credit: "2026-06-05", Ratio: Ratio{2, 1}, From: "credit", Refs: []string{"C1.1"}}},
		},
		{
			what: "read on Wednesday, holding the split, a buy restated at half its price the only check before the window",
			rows: []history.ValRow{restatedCredit, restated}, prices: splitRead(t, "P1", at("2026-06-10", 7, 0)),
			snapshots: []history.ValSnapshot{
				snapshotOf(t, "S1", 1, at("2026-06-03", 16, 5), 0, held{"VTI", 110_000_000, 199.5}),
				snapshotOf(t, "S2", 1, at("2026-06-09", 16, 5), 0, held{"VTI", 220_000_000, 102}),
			},
			from: "2026-05-18",
			want: map[string]string{
				"2026-05-18..2026-05-19": "missing back S1 split_not_in_prices quantity_basis_unknown", "2026-05-20..2026-06-02": "missing back S1 split_not_in_prices",
				"2026-06-03": "missing at S1 split_not_in_prices", "2026-06-04..2026-06-08": "missing forward S1 split_not_in_prices", "2026-06-09": "missing at S2 split_not_in_prices",
			},
			reason: splitNotInPrices(),
			splits: []Split{{ID: "VTI", Credit: "2026-06-05", Ratio: Ratio{2, 1}, From: "credit", Refs: []string{"C1.1"}}},
		},
		{
			what: "halved by P2, doubled back by P3", rows: []history.ValRow{credit},
			prices:    revised(splitRead(t, "P1", saturday), splitRead(t, "P2", at("2026-06-10", 7, 0)), servedRead(t, "P3", at("2026-06-11", 7, 0), vtiCloses, asHappened)),
			snapshots: []history.ValSnapshot{s1, s2, snapshotOf(t, "S9", 2, at("2026-06-03", 16, 5), 0, held{"VTI", 50_000_000, 199.5})},
			from:      "2026-06-03", want: everyDay, reason: doubt,
			splits: []Split{{ID: "VTI", Credit: "2026-06-05", Ratio: Ratio{2, 1}, From: "revision", Refs: []string{"C1.1", "P1", "P2"}}},
			others: []Split{
				{ID: "VTI", Ratio: Ratio{2, 1}, From: "revision", Refs: []string{"P1", "P2"}},
				{ID: "VTI", Ex: "2026-06-08", Ratio: Ratio{1, 2}, From: "revision", Refs: []string{"P2", "P3"}},
			},
		},
		{
			what: "halved by P1, not by P2", rows: []history.ValRow{credit},
			prices:    revised(splitRead(t, "P1", at("2026-06-10", 7, 0)), servedRead(t, "P2", at("2026-06-16", 7, 0), vtiCloses, asHappened)),
			snapshots: []history.ValSnapshot{s1, s2}, from: "2026-06-03",
			want: map[string]string{
				"2026-06-03": "missing at S1 split_ratio_unknown split_not_in_prices", "2026-06-04": "missing forward S1 split_ratio_unknown split_not_in_prices",
				"2026-06-05..2026-06-08": "missing forward S1 split_not_in_prices", "2026-06-09": "missing at S2 split_not_in_prices",
			},
			reason: refused,
			splits: []Split{{ID: "VTI", Credit: "2026-06-05", From: "credit", Refs: []string{"C1.1"}}},
		},
		{
			what: "read on Saturday, every close that Friday's read served halved", rows: []history.ValRow{credit},
			prices:    revised(servedRead(t, "P1", at("2026-06-05", 17, 0), vtiCloses, asHappened), servedRead(t, "P2", saturday, vtiCloses, halved)),
			snapshots: []history.ValSnapshot{s1, s2}, from: "2026-06-03",
			want: map[string]string{
				"2026-06-03": "exact at S1", "2026-06-04..2026-06-07": "rebuilt forward S1", "2026-06-08": "missing forward S1 no_price_read",
				"2026-06-09": "missing at S2 no_price_read",
			},
			values: map[string]string{"2026-06-03": "19950.00", "2026-06-04": "20000.00", "2026-06-05..2026-06-07": "20200.00"},
			splits: []Split{{ID: "VTI", Credit: "2026-06-05", Ratio: Ratio{2, 1}, From: "revision", Refs: []string{"C1.1", "P1", "P2"}, Applied: true}},
		},
		{
			what: "read on Saturday, every close that Friday's read served times 0.97",
			prices: revised(servedRead(t, "P1", at("2026-06-05", 17, 0), vtiCloses, asHappened),
				servedRead(t, "P2", saturday, vtiCloses, func(_ nytime.Date, c float64) float64 { return c * 0.97 })),
			snapshots: []history.ValSnapshot{s1}, from: "2026-06-03",
			want: map[string]string{"2026-06-03": "missing at S1 adjustment_unknown", "2026-06-04..2026-06-07": "missing forward S1 adjustment_unknown", "2026-06-08..2026-06-09": "missing forward S1 no_price_read"},
			reason: Reason{
				Code: "adjustment_unknown", IDs: []string{"VTI"}, Refs: []string{"P1", "P2"},
				Text: "P2's closes of VTI on every day that both served are P1's times 0.97, which is no split's ratio, as an adjustment for a dividend would be, " +
					"which Schwab is not known to make (open question Q8): its closes are not used before 2026-06-08, by when it took effect",
			},
		},
		{
			what: "the credit, and every close that Friday's read served times 0.97 on Saturday", rows: []history.ValRow{credit},
			prices: revised(servedRead(t, "P1", at("2026-06-05", 17, 0), vtiCloses, asHappened),
				servedRead(t, "P2", saturday, vtiCloses, func(_ nytime.Date, c float64) float64 { return c * 0.97 })),
			snapshots: []history.ValSnapshot{s1, s2}, from: "2026-06-03",
			want: map[string]string{
				"2026-06-03": "missing at S1 adjustment_unknown split_not_in_prices", "2026-06-04..2026-06-07": "missing forward S1 adjustment_unknown split_not_in_prices",
				"2026-06-08": "missing forward S1 split_not_in_prices", "2026-06-09": "missing at S2 split_not_in_prices",
			},
			reason: noSplit,
			splits: []Split{{ID: "VTI", Credit: "2026-06-05", Ratio: Ratio{2, 1}, From: "credit", Refs: []string{"C1.1"}}},
		},
	} {
		in := coveringOf(basisInput(c.rows, nil, map[string]*history.ValPrices{"VTI": c.prices}, c.snapshots...), 2, "api", dayRun{"2026-05-01", "2026-06-30"})
		s := valued(t, in, c.from, "2026-06-09", now, nil)
		sameDays(t, c.what, s, c.want)
		sameValues(t, c.what, s, c.values)
		if c.others != nil && !reflect.DeepEqual(s.Accounts[1].Splits, c.others) {
			t.Errorf("%s: account 2's splits are %+v, want %+v", c.what, s.Accounts[1].Splits, c.others)
		}
		if c.reason.Code != "" {
			if r := reasonOf(t, s, "2026-06-06", c.reason.Code); !sameReason(r, c.reason) {
				t.Errorf("%s: the reason is\n%+v, want\n%+v", c.what, r, c.reason)
			}
		}
		if c.splits != nil && !reflect.DeepEqual(s.Accounts[0].Splits, c.splits) {
			t.Errorf("%s: the splits are %+v, want %+v", c.what, s.Accounts[0].Splits, c.splits)
		}
	}
}

// A credit's ratio (D22.2), beyond what TestBasis holds. Of 5 shares
// credited 1 with a Cash In Lieu row, which more than one likely split
// takes short by less than a share, a split of the closes of 5 for 4 that
// the credit joins gives the ratio, 5/4, and B. When the rows between the
// anchors either side of a credit do not explain what those held of the
// stock, as when a sale of 25 of 100 shares is not among them before a
// credit of 75, which 7/4 would then take from 100 to 175 exactly, no ratio
// is known, and the stretch over the credit does not agree. Nor is one
// known when what the rows from every anchor give rests on a row in doubt
// that no stretch settles: a sale of 50 of 150 shares held out before a
// credit of 50 of a split of 3 for 2 leaves the rows from the anchor
// before it at 150 shares, which 4/3 takes to 200, within the band of 3/2,
// so that the anchor's own day would be worth 12,000.00 of the 13,500.00
// that it held; the days before the credit are missing for the row in
// doubt as well, by its own reason, which says what settles it (D27). So
// it is of a purchase of 50 old shares before a credit of 150 of a split
// of 2 for 1, which History restates as 100 shares at half the price, on
// the basis after the split, flagged restated_quantity: the rows take 200
// shares to 350, which 7/4 does, and the anchor's own day would be worth
// 27,368.75 of the 29,850.00 that it held; the row's own price settles its
// quantity only by B, which rests on the ratio (quantity_basis_unknown). An
// anchor fetched inside the posting window of a purchase of 50 shares that
// it holds, which the posting rule takes as posted after it, counts the
// purchase twice in the rows from it, 200 shares before a credit of 75,
// which 11/8 takes to 275; the ratio comes from the anchor before it
// instead, 3/2 of 150 shares. So it does from an anchor that places such a
// purchase by assumption, a doubt that the stretch from it settles, when
// the anchor after the credit places the credit by assumption. A sale of
// 30 shares booked on the day of a credit of 50 of a split of 3 for 2 of
// 100 may come before it or after it, since a History row has no time:
// the rows take what the account held from 70 to 120 with the sale before
// it, which 12/7 does, and from 100 to 150 with it after, which 3/2 does,
// so that no ratio is known, and the days before the credit are not
// priced: by 12/7, whose close of 102.86 a share the anchor's mark of 90.00
// passes the check of, the days from the anchor to it would be worth
// 10,285.71 of the 9,000.00 that the account held. A split of the closes
// that the rows fit in either order is the credit's, and gives its ratio:
// of 3 for 2 by the sale of 30 after the credit, or of 2 for 1 by a sale of
// 50 before it, every day is worth 9,000.00; of 2 for 1 by the sale of 30,
// which no order fits, no day is priced (split_not_in_prices), and the
// reason says so. A row of 100 millionths of a share on the credit's day,
// or two, gives 3/2 in every order, so that the ratio is known and the days
// before the credit are priced; nine, more than eight, give none, and of a
// split of the closes of 2 for 1, which they do not fit with each before the
// credit, no day is priced, and the reason says that their other orders are
// not tried. Of two sales on the credit's day, of 30 and of 10 shares, the
// reason names orders that give two ratios, one with both before the
// credit and one with the first after it and the second before it; and of
// a credit of 1.234567 shares and a sale of 10 on its day, it says that no
// one split does what either order does. A credit of 200 on 100
// shares, 3 for 1 by the rows, whose window meets a split of the closes of
// 2 for 1, has no ratio known, and whether the read holds the split is not
// known either, though the read was answered after the fifth session after
// the credit: the rows and the closes contradict each other, which no
// later read of the prices settles, so that the reason says so
// and the issue's fix is none yet, a decision of the split. A credit that
// joins a split of the closes whose first day on the new basis is known
// only to lie from 2026-06-08 to the day that its newer read was answered
// narrows it to the credit's window, which ends on 2026-06-08: its Ex is
// that day, and another account that holds the stock and no credit of it
// leaves its days unpriced only up to it (split_without_row). An account
// that never holds the stock lists no split of it, whether the split is
// known from the closes or from another account's credit alone.
func TestCreditRatio(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	now := at("2026-06-24", 12, 0)
	saturday := at("2026-06-06", 7, 0)

	// 5 for 4 of 5 shares credited 1, with a Cash In Lieu row, and a split
	// of the closes of 5 for 4.
	lieu := fileRow("C1.2", "2026-06-08", "2026-06-08", 1500)
	lieu.Kind, lieu.Instrument = "Cash In Lieu", "ABC"
	in := basisInput([]history.ValRow{splitRow("2026-06-05", "ABC", 1_000_000), lieu}, nil,
		map[string]*history.ValPrices{"ABC": revised(
			servedRead(t, "P1", saturday, vtiCloses, func(d nytime.Date, _ float64) float64 {
				if d < exDate {
					return 90
				}
				return 72
			}),
			servedRead(t, "P2", now, vtiCloses, func(nytime.Date, float64) float64 { return 72 }))},
		snapshotOf(t, "S1", 1, at("2026-06-03", 16, 5), 0, held{"ABC", 5_000_000, 90}),
		snapshotOf(t, "S2", 1, at("2026-06-10", 16, 5), 1500, held{"ABC", 6_000_000, 72}))
	s := valued(t, in, "2026-06-03", "2026-06-09", now, nil)
	sameValues(t, "5 for 4 with a split of the closes", s, map[string]string{"2026-06-03..2026-06-04": "450.00", "2026-06-05..2026-06-07": "432.00", "2026-06-08..2026-06-09": "447.00"})
	want := []Split{{ID: "ABC", Credit: "2026-06-05", Ratio: Ratio{5, 4}, From: "revision", Refs: []string{"C1.1", "P1", "P2"}, Applied: true}}
	if got := s.Accounts[0].Splits; !reflect.DeepEqual(got, want) || basisOn(t, s, "2026-06-04", "ABC") != (Ratio{5, 4}) {
		t.Errorf("5 for 4 with a split of the closes: the splits are %+v, 2026-06-04's B %v; want %+v", got, basisOn(t, s, "2026-06-04", "ABC"), want)
	}

	// A sale of 25 of 100 shares not among the rows, before a credit of 75.
	in = basisInput([]history.ValRow{splitRow("2026-06-05", "ABC", 75_000_000)}, nil, map[string]*history.ValPrices{"ABC": flatRead(t, 60)},
		snapshotOf(t, "S0", 1, at("2026-05-20", 16, 5), 0, held{"ABC", 100_000_000, 120}),
		snapshotOf(t, "S1", 1, at("2026-06-03", 16, 5), 0, held{"ABC", 100_000_000, 120}),
		snapshotOf(t, "S2", 1, at("2026-06-10", 16, 5), 0, held{"ABC", 150_000_000, 60}))
	s = valued(t, in, "2026-05-20", "2026-06-10", now, nil)
	sameDays(t, "a sale not among the rows", s, map[string]string{
		"2026-05-20": "missing at S0 split_ratio_unknown", "2026-05-21..2026-06-02": "missing forward S0 split_ratio_unknown",
		"2026-06-03..2026-06-09": "missing disagrees", "2026-06-10": "exact at S2",
	})
	unexplained := Reason{
		Code: "split_ratio_unknown", IDs: []string{"ABC"}, Refs: []string{"C1.1"},
		Text: "C1.1, a Stock Split of ABC on 2026-06-05, credited a split whose ratio is not known: the rows between S1 and S2, either side of it, " +
			"do not explain what they held of it, so that what the account held before and after it is not known; its days of ABC before then are not priced",
	}
	if r := reasonOf(t, s, "2026-05-21", "split_ratio_unknown"); !sameReason(r, unexplained) {
		t.Errorf("a sale not among the rows: the reason is\n%+v, want\n%+v", r, unexplained)
	}

	// A sale of 50 of 150 shares held out, before a credit of 50 of a split
	// of 3 for 2 that the read holds.
	abc := func(micros int64) history.ValMove { return history.ValMove{Instrument: "ABC", Micros: new(micros)} }
	sale := fileRow("C1.2", "2026-06-03", "2026-06-03", 450_000, abc(-50_000_000))
	sale.Kind, sale.Category, sale.CountedWhy, sale.Flags = "Sell", "sell", "held_out", []string{"held_out"}
	in = basisInput([]history.ValRow{splitRow("2026-06-05", "ABC", 50_000_000)}, []history.ValRow{sale}, map[string]*history.ValPrices{"ABC": flatRead(t, 60)},
		snapshotOf(t, "S1", 1, at("2026-06-01", 16, 5), 0, held{"ABC", 150_000_000, 90}))
	s = valued(t, in, "2026-06-01", "2026-06-09", now, nil)
	sameDays(t, "a sale held out", s, map[string]string{
		"2026-06-01": "missing at S1 split_ratio_unknown waiting_row", "2026-06-02": "missing forward S1 split_ratio_unknown waiting_row",
		"2026-06-03..2026-06-09": "missing waiting_row",
	})
	inDoubt := Reason{
		Code: "split_ratio_unknown", IDs: []string{"ABC"}, Refs: []string{"C1.1"},
		Text: "C1.1, a Stock Split of ABC on 2026-06-05, credited a split whose ratio is not known: what the account held of it before and after it, " +
			"by the rows from each snapshot that anchors the account and places it with certainty, rests on rows in doubt that no stretch whose " +
			"snapshots agree settles (waiting_row of C1.2), so that it is not known; its days of ABC before then are not priced",
	}
	if r := reasonOf(t, s, "2026-06-01", "split_ratio_unknown"); !sameReason(r, inDoubt) {
		t.Errorf("a sale held out: the reason is\n%+v, want\n%+v", r, inDoubt)
	}
	if r, w := reasonOf(t, s, "2026-06-01", "waiting_row"), reasonOf(t, s, "2026-06-03", "waiting_row"); !sameReason(r, w) {
		t.Errorf("a sale held out: 2026-06-01's waiting_row is\n%+v, want the row's own\n%+v", r, w)
	}

	// A purchase of 50 old shares at 199.50 before a credit of 150 of a
	// split of 2 for 1, which History restates as 100 at 99.75, on the basis
	// after the split, flagged restated_quantity.
	restated := fileRow("C1.2", "2026-06-03", "2026-06-03", -997_500, history.ValMove{Instrument: "VTI", Micros: new(int64(100_000_000)), Price: new(99.75)})
	restated.Category, restated.Flags = "buy", []string{"restated_quantity"}
	in = basisInput([]history.ValRow{splitRow("2026-06-05", "VTI", 150_000_000), restated}, nil,
		map[string]*history.ValPrices{"VTI": splitRead(t, "P1", at("2026-06-20", 7, 0))},
		snapshotOf(t, "S1", 1, at("2026-06-01", 16, 5), 1_000_000, held{"VTI", 100_000_000, 198.5}))
	s = valued(t, in, "2026-06-01", "2026-06-09", now, nil)
	sameDays(t, "a restated purchase", s, map[string]string{
		"2026-06-01": "missing at S1 split_ratio_unknown quantity_basis_unknown", "2026-06-02..2026-06-04": "missing forward S1 split_ratio_unknown quantity_basis_unknown",
		"2026-06-05..2026-06-09": "missing forward S1 quantity_basis_unknown",
	})
	restatedDoubt := Reason{
		Code: "split_ratio_unknown", IDs: []string{"VTI"}, Refs: []string{"C1.1"},
		Text: "C1.1, a Stock Split of VTI on 2026-06-05, credited a split whose ratio is not known: what the account held of it before and after it, " +
			"by the rows from each snapshot that anchors the account and places it with certainty, rests on rows in doubt that no stretch whose " +
			"snapshots agree settles (quantity_basis_unknown of C1.2), so that it is not known; its days of VTI before then are not priced",
	}
	if r := reasonOf(t, s, "2026-06-01", "split_ratio_unknown"); !sameReason(r, restatedDoubt) {
		t.Errorf("a restated purchase: the reason is\n%+v, want\n%+v", r, restatedDoubt)
	}

	// S1, fetched at 13:00 on 2026-06-02, holds 50 shares bought that day,
	// whose History row the posting rule takes as posted at 16:00, after it.
	buy := fileRow("C1.2", "2026-06-02", "2026-06-02", -450_000, abc(50_000_000))
	in = basisInput([]history.ValRow{splitRow("2026-06-05", "ABC", 75_000_000), buy}, nil, map[string]*history.ValPrices{"ABC": flatRead(t, 60)},
		snapshotOf(t, "S0", 1, at("2026-05-28", 16, 5), 1_000_000, held{"ABC", 100_000_000, 90}),
		snapshotOf(t, "S1", 1, at("2026-06-02", 13, 0), 550_000, held{"ABC", 150_000_000, 90}))
	s = valued(t, in, "2026-05-28", "2026-06-09", now, nil)
	want = []Split{{ID: "ABC", Credit: "2026-06-05", Ratio: Ratio{3, 2}, From: "credit", Refs: []string{"C1.1"}, Applied: true}}
	if got := s.Accounts[0].Splits; !reflect.DeepEqual(got, want) {
		t.Errorf("a purchase that an anchor fetched inside its posting window holds: the splits are %+v, want %+v", got, want)
	}

	// S0, fetched at 13:00 on 2026-06-01, inside the posting window of a
	// purchase of 50 shares that day, places it by assumption, a doubt that
	// the stretch to S1 settles; S1, fetched at 13:00 on 2026-06-05, places
	// the credit of that day by assumption.
	buy = fileRow("C1.2", "2026-06-01", "2026-06-01", -450_000, abc(50_000_000))
	in = basisInput([]history.ValRow{splitRow("2026-06-05", "ABC", 75_000_000), buy}, nil, map[string]*history.ValPrices{"ABC": flatRead(t, 60)},
		snapshotOf(t, "S0", 1, at("2026-06-01", 13, 0), 1_000_000, held{"ABC", 100_000_000, 90}),
		snapshotOf(t, "S1", 1, at("2026-06-05", 13, 0), 550_000, held{"ABC", 150_000_000, 90}))
	s = valued(t, in, "2026-06-01", "2026-06-09", now, nil)
	want = []Split{{ID: "ABC", Credit: "2026-06-05", Ratio: Ratio{3, 2}, From: "credit", Refs: []string{"C1.1"}, Applied: true}}
	if got := s.Accounts[0].Splits; !reflect.DeepEqual(got, want) {
		t.Errorf("a doubt of the anchor before the credit that a stretch settles: the splits are %+v, want %+v", got, want)
	}

	// A sale of 30 shares booked on the day of a credit of 50 of a split of
	// 3 for 2 of 100.
	sale = fileRow("C1.2", "2026-06-05", "2026-06-05", 180_000, abc(-30_000_000))
	sale.Kind, sale.Category = "Sell", "sell"
	in = basisInput([]history.ValRow{splitRow("2026-06-05", "ABC", 50_000_000), sale}, nil, map[string]*history.ValPrices{"ABC": flatRead(t, 60)},
		snapshotOf(t, "S1", 1, at("2026-06-01", 16, 5), 0, held{"ABC", 100_000_000, 90}))
	s = valued(t, in, "2026-06-01", "2026-06-09", now, nil)
	sameDays(t, "a sale on the credit's day", s, map[string]string{
		"2026-06-01": "missing at S1 split_ratio_unknown", "2026-06-02..2026-06-04": "missing forward S1 split_ratio_unknown",
		"2026-06-05..2026-06-09": "rebuilt forward S1 one_sided",
	})
	unordered := Reason{
		Code: "split_ratio_unknown", IDs: []string{"ABC"}, Refs: []string{"C1.1"},
		Text: "C1.1, a Stock Split of ABC on 2026-06-05, credited a split whose ratio is not known: C1.2, booked on its day too, may come before it or " +
			"after it, since the store does not know their order, and the rows from S1 take what the account held of it just before it and just after it " +
			"from 70 to 120, which a 12-for-7 split does, with C1.2 before it, and from 100 to 150, which a 3-for-2 split does, with C1.2 after it; " +
			"its days of ABC before then are not priced",
	}
	if r := reasonOf(t, s, "2026-06-02", "split_ratio_unknown"); !sameReason(r, unordered) {
		t.Errorf("a sale on the credit's day: the reason is\n%+v, want\n%+v", r, unordered)
	}

	// Rows of ABC booked on the day of a credit of it, of 100 shares, each
	// of n shares, its cents: sales, or rows of 100 millionths of a share.
	sameDay := func(n int, micros, cents int64) []history.ValRow {
		var out []history.ValRow
		for i := range n {
			x := fileRow(fmt.Sprintf("C1.%d", i+2), "2026-06-05", "2026-06-05", cents, abc(micros))
			x.Kind, x.Category = "Sell", "sell"
			if micros > 0 {
				x.Kind, x.Category = "Buy", "buy"
			}
			out = append(out, x)
		}
		return out
	}
	// split returns ABC's prices as P1, read on Saturday 2026-06-06 at 90,
	// and P2, read on 2026-06-24 at 90 over the ratio p/q, show them.
	split := func(p, q float64) *history.ValPrices {
		return revised(servedRead(t, "P1", saturday, vtiCloses, func(nytime.Date, float64) float64 { return 90 }),
			servedRead(t, "P2", now, vtiCloses, func(nytime.Date, float64) float64 { return 90 * q / p }))
	}
	for _, c := range []struct {
		what   string
		credit int64
		rows   []history.ValRow
		prices *history.ValPrices
		want   map[string]string
		values map[string]string
		splits []Split
		reason Reason
	}{
		{
			what: "a sale on the credit's day that comes after it by a split of the closes", credit: 50_000_000, rows: sameDay(1, -30_000_000, 180_000),
			prices: split(3, 2), want: map[string]string{"2026-06-01": "exact at S1", "2026-06-02..2026-06-09": "rebuilt forward S1 one_sided"},
			values: map[string]string{"2026-06-01..2026-06-09": "9000.00"},
			splits: []Split{{ID: "ABC", Credit: "2026-06-05", Ratio: Ratio{3, 2}, From: "revision", Refs: []string{"C1.1", "P1", "P2"}, Applied: true}},
		},
		{
			what: "a sale on the credit's day that comes before it by a split of the closes", credit: 50_000_000, rows: sameDay(1, -50_000_000, 450_000),
			prices: split(2, 1), want: map[string]string{"2026-06-01": "exact at S1", "2026-06-02..2026-06-09": "rebuilt forward S1 one_sided"},
			values: map[string]string{"2026-06-01..2026-06-09": "9000.00"},
			splits: []Split{{ID: "ABC", Credit: "2026-06-05", Ratio: Ratio{2, 1}, From: "revision", Refs: []string{"C1.1", "P1", "P2"}, Applied: true}},
		},
		{
			what: "a sale on the credit's day that no order fits to a split of the closes", credit: 50_000_000, rows: sameDay(1, -30_000_000, 180_000),
			prices: split(2, 1), want: map[string]string{
				"2026-06-01":             "missing at S1 split_ratio_unknown split_not_in_prices",
				"2026-06-02..2026-06-04": "missing forward S1 split_ratio_unknown split_not_in_prices",
				"2026-06-05..2026-06-09": "missing forward S1 split_not_in_prices",
			},
			reason: Reason{
				Code: "split_not_in_prices", IDs: []string{"ABC"}, Refs: []string{"C1.1", "P1", "P2"},
				Text: "C1.1, a Stock Split of ABC on 2026-06-05, credited a split; but P2's closes of ABC before 2026-06-08 are P1's times 1/2, as of a 2-for-1 " +
					"split, one that may take effect within five sessions of it and whose ratio does not take what the account held of it before the credit " +
					"to what it held after, in any order of the credit and the rows of it booked on its day too, which may come before it or after it, so " +
					"that whether P2, the basis read of its prices, holds the credit's split is not known, and no later read of its prices can show it, " +
					"since the store keeps both reads of that change: its days of ABC are not priced",
			},
		},
		{
			what: "a row of a few millionths of a share on the credit's day", credit: 50_000_000, rows: sameDay(1, 100, 0), prices: flatRead(t, 60),
			want:   map[string]string{"2026-06-01": "exact at S1", "2026-06-02..2026-06-09": "rebuilt forward S1 one_sided"},
			values: map[string]string{"2026-06-01..2026-06-04": "9000.00", "2026-06-05..2026-06-09": "9000.01"},
			splits: []Split{{ID: "ABC", Credit: "2026-06-05", Ratio: Ratio{3, 2}, From: "credit", Refs: []string{"C1.1"}, Applied: true}},
		},
		{
			what: "two rows of a few millionths of a share on the credit's day", credit: 50_000_000, rows: sameDay(2, 100, 0), prices: flatRead(t, 60),
			want:   map[string]string{"2026-06-01": "exact at S1", "2026-06-02..2026-06-09": "rebuilt forward S1 one_sided"},
			values: map[string]string{"2026-06-01..2026-06-04": "9000.00", "2026-06-05..2026-06-09": "9000.01"},
			splits: []Split{{ID: "ABC", Credit: "2026-06-05", Ratio: Ratio{3, 2}, From: "credit", Refs: []string{"C1.1"}, Applied: true}},
		},
		{
			what: "nine rows of a few millionths of a share on the credit's day", credit: 50_000_000, rows: sameDay(9, 100, 0), prices: flatRead(t, 60),
			want: map[string]string{
				"2026-06-01": "missing at S1 split_ratio_unknown", "2026-06-02..2026-06-04": "missing forward S1 split_ratio_unknown",
				"2026-06-05..2026-06-09": "rebuilt forward S1 one_sided",
			},
			reason: Reason{
				Code: "split_ratio_unknown", IDs: []string{"ABC"}, Refs: []string{"C1.1"},
				Text: "C1.1, a Stock Split of ABC on 2026-06-05, credited a split whose ratio is not known: 9 rows of it booked on its day too, more than 8, " +
					"may each come before it or after it, since the store does not know their order, so that what the account held of it just before it and " +
					"just after it, by the rows from S1, is not known; its days of ABC before then are not priced",
			},
		},
		{
			what: "nine rows of a few millionths of a share on the credit's day, and a split of the closes that they do not fit", credit: 50_000_000,
			rows: sameDay(9, 100, 0), prices: split(2, 1), want: map[string]string{
				"2026-06-01":             "missing at S1 split_ratio_unknown split_not_in_prices",
				"2026-06-02..2026-06-04": "missing forward S1 split_ratio_unknown split_not_in_prices",
				"2026-06-05..2026-06-09": "missing forward S1 split_not_in_prices",
			},
			reason: Reason{
				Code: "split_not_in_prices", IDs: []string{"ABC"}, Refs: []string{"C1.1", "P1", "P2"},
				Text: "C1.1, a Stock Split of ABC on 2026-06-05, credited a split; but P2's closes of ABC before 2026-06-08 are P1's times 1/2, as of a 2-for-1 " +
					"split, one that may take effect within five sessions of it and whose ratio does not take what the account held of it before the credit " +
					"to what it held after, with each of the 9 rows of it booked on the credit's day too before it, more than 8, whose other orders are not " +
					"tried, so that whether P2, the basis read of its prices, holds the credit's split is not known, and no later read of its prices can show " +
					"it, since the store keeps both reads of that change: its days of ABC are not priced",
			},
		},
		{
			what: "two sales on the credit's day", credit: 50_000_000, rows: []history.ValRow{sameDay(1, -30_000_000, 180_000)[0], sameDay(2, -10_000_000, 60_000)[1]},
			prices: flatRead(t, 60), want: map[string]string{
				"2026-06-01": "missing at S1 split_ratio_unknown", "2026-06-02..2026-06-04": "missing forward S1 split_ratio_unknown",
				"2026-06-05..2026-06-09": "rebuilt forward S1 one_sided",
			},
			reason: Reason{
				Code: "split_ratio_unknown", IDs: []string{"ABC"}, Refs: []string{"C1.1"},
				Text: "C1.1, a Stock Split of ABC on 2026-06-05, credited a split whose ratio is not known: C1.2 and C1.3, booked on its day too, may come " +
					"before it or after it, since the store does not know their order, and the rows from S1 take what the account held of it just before it " +
					"and just after it from 60 to 110, which an 11-for-6 split does, with C1.2 and C1.3 before it, and from 90 to 140, which a 14-for-9 split " +
					"does, with C1.2 after it and C1.3 before it; its days of ABC before then are not priced",
			},
		},
		{
			what: "a credit of a fraction of a share that no order fits, and a sale on its day", credit: 1_234_567, rows: sameDay(1, -10_000_000, 60_000),
			prices: flatRead(t, 60), want: map[string]string{
				"2026-06-01": "missing at S1 split_ratio_unknown", "2026-06-02..2026-06-04": "missing forward S1 split_ratio_unknown",
				"2026-06-05..2026-06-09": "rebuilt forward S1 one_sided",
			},
			reason: Reason{
				Code: "split_ratio_unknown", IDs: []string{"ABC"}, Refs: []string{"C1.1"},
				Text: "C1.1, a Stock Split of ABC on 2026-06-05, credited a split whose ratio is not known: C1.2, booked on its day too, may come before it " +
					"or after it, since the store does not know their order, and the rows from S1 take what the account held of it just before it and just " +
					"after it from 90 to 91.234567, which no one split does, with C1.2 before it, and from 100 to 101.234567, which no one split does, with " +
					"C1.2 after it; its days of ABC before then are not priced",
			},
		},
	} {
		in := basisInput(append([]history.ValRow{splitRow("2026-06-05", "ABC", c.credit)}, c.rows...), nil, map[string]*history.ValPrices{"ABC": c.prices},
			snapshotOf(t, "S1", 1, at("2026-06-01", 16, 5), 0, held{"ABC", 100_000_000, 90}))
		s := valued(t, in, "2026-06-01", "2026-06-09", now, nil)
		sameDays(t, c.what, s, c.want)
		sameValues(t, c.what, s, c.values)
		if c.splits != nil && !reflect.DeepEqual(s.Accounts[0].Splits, c.splits) {
			t.Errorf("%s: the splits are %+v, want %+v", c.what, s.Accounts[0].Splits, c.splits)
		}
		if c.reason.Code != "" {
			if r := reasonOf(t, s, "2026-06-02", c.reason.Code); !sameReason(r, c.reason) {
				t.Errorf("%s: the reason is\n%+v, want\n%+v", c.what, r, c.reason)
			}
		}
	}

	// A credit of 200 on 100 shares, and a split of the closes of 2 for 1.
	in = basisInput([]history.ValRow{splitRow("2026-06-05", "VTI", 200_000_000)}, nil,
		map[string]*history.ValPrices{"VTI": revised(splitRead(t, "P1", saturday), splitRead(t, "P2", at("2026-06-15", 7, 0)))},
		snapshotOf(t, "S1", 1, at("2026-06-03", 16, 5), 0, held{"VTI", 100_000_000, 199.5}),
		snapshotOf(t, "S2", 1, at("2026-06-09", 16, 5), 0, held{"VTI", 300_000_000, 102}))
	s = valued(t, in, "2026-06-03", "2026-06-09", now, nil)
	sameDays(t, "3 for 1 by the rows, 2 for 1 by the closes", s, map[string]string{
		"2026-06-03": "missing at S1 split_ratio_unknown split_not_in_prices", "2026-06-04": "missing forward S1 split_ratio_unknown split_not_in_prices",
		"2026-06-05..2026-06-08": "missing forward S1 split_not_in_prices", "2026-06-09": "missing at S2 split_not_in_prices",
	})
	refused := Reason{
		Code: "split_ratio_unknown", IDs: []string{"VTI"}, Refs: []string{"C1.1"},
		Text: "C1.1, a Stock Split of VTI on 2026-06-05, credited a split whose ratio is not known: it took what the account held of it, by the rows from S1, " +
			"from 100 to 300, which no 2-for-1 split does, though P2's closes of VTI before 2026-06-08 are P1's times 1/2, as of a 2-for-1 split; " +
			"its days of VTI before then are not priced",
	}
	if r := reasonOf(t, s, "2026-06-04", "split_ratio_unknown"); !sameReason(r, refused) {
		t.Errorf("3 for 1 by the rows, 2 for 1 by the closes: the reason is\n%+v, want\n%+v", r, refused)
	}
	doubt := splitInDoubt("a split", "P2's closes of VTI before 2026-06-08 are P1's times 1/2, as of a 2-for-1 split",
		"one that may take effect within five sessions of it and whose ratio does not take what the account held of it before the credit to what it held after",
		"P1", "P2")
	if r := reasonOf(t, s, "2026-06-06", "split_not_in_prices"); !sameReason(r, doubt) {
		t.Errorf("3 for 1 by the rows, 2 for 1 by the closes: the doubt is\n%+v, want\n%+v", r, doubt)
	}
	fix := "schwabtx prices -symbols VTI, run after the fifth session after the split's credit has closed, when the issue's text names it; " +
		"none yet when it says that no later read of its prices can show whether the basis read holds the credit's split: " +
		"a decision of the split, which a later version of the series' rules adds"
	if i := slices.IndexFunc(s.Issues, func(i Issue) bool { return i.Code == "split_not_in_prices" }); i < 0 ||
		s.Issues[i].Text != doubt.Text || s.Issues[i].Fix != fix || !strings.Contains(s.Issues[i].Text, "no later read of its prices can show it") {
		t.Errorf("3 for 1 by the rows, 2 for 1 by the closes: the issues are %+v; want one of split_not_in_prices saying\n%q\nand fixed by\n%q", s.Issues, doubt.Text, fix)
	}
	want = []Split{{ID: "VTI", Credit: "2026-06-05", From: "credit", Refs: []string{"C1.1"}}}
	if got := s.Accounts[0].Splits; !reflect.DeepEqual(got, want) {
		t.Errorf("3 for 1 by the rows, 2 for 1 by the closes: the splits are %+v, want %+v", got, want)
	}

	// A credit on Monday 2026-06-01, whose window ends on 2026-06-08, the
	// first day of a split of the closes read on 2026-06-23; account 2 holds
	// VTI with no credit, and account 3 only AAA.
	for _, c := range []struct {
		what         string
		prices       *history.ValPrices
		ex           nytime.Date
		from         string
		refs, others []string
		known        string
	}{
		{
			what: "a split of the closes", prices: revised(splitRead(t, "P1", saturday), splitRead(t, "P2", at("2026-06-23", 7, 0))),
			ex: "2026-06-08", from: "revision", refs: []string{"C1.1", "P1", "P2"}, others: []string{"P1", "P2"},
			known: "P2's closes of VTI before 2026-06-08 are P1's times 1/2, as of a 2-for-1 split",
		},
		{
			what: "the credit alone", prices: splitRead(t, "P1", at("2026-06-23", 7, 0)), from: "credit", refs: []string{"C1.1"}, others: []string{"C1.1"},
			known: "C1.1, a Stock Split of VTI on 2026-06-01 in A1, credited a 2-for-1 split",
		},
	} {
		in := basisInput([]history.ValRow{splitRow("2026-06-01", "VTI", 100_000_000)}, nil,
			map[string]*history.ValPrices{"VTI": c.prices, "AAA": flatRead(t, 50)},
			snapshotOf(t, "S1", 1, at("2026-05-28", 16, 5), 0, held{"VTI", 100_000_000, 197}),
			snapshotOf(t, "S2", 2, at("2026-06-03", 16, 5), 0, held{"VTI", 50_000_000, 99.75}),
			snapshotOf(t, "S3", 3, at("2026-06-03", 16, 5), 0, held{"AAA", 10_000_000, 50}))
		coveringOf(in, 2, "api", dayRun{"2026-05-01", "2026-06-30"})
		coveringOf(in, 3, "api", dayRun{"2026-05-01", "2026-06-30"})
		s := valued(t, in, "2026-06-01", "2026-06-09", now, nil)
		want := []Split{{ID: "VTI", Ex: c.ex, Credit: "2026-06-01", Ratio: Ratio{2, 1}, From: c.from, Refs: c.refs, Applied: true}}
		other := []Split{{ID: "VTI", Ex: c.ex, Ratio: Ratio{2, 1}, From: c.from, Refs: c.others, Applied: true}}
		if !reflect.DeepEqual(s.Accounts[0].Splits, want) || !reflect.DeepEqual(s.Accounts[1].Splits, other) || s.Accounts[2].Splits != nil {
			t.Errorf("%s: the splits are %+v, %+v and %+v; want %+v, %+v and none", c.what, s.Accounts[0].Splits, s.Accounts[1].Splits, s.Accounts[2].Splits, want, other)
		}
		without := Reason{
			Code: "split_without_row", IDs: []string{"VTI"}, Refs: c.others,
			Text: c.known + ", and the account holds no row that credits its shares of VTI on it, which may be booked as late as 2026-06-15, the fifth " +
				"session after 2026-06-08, and posted on 2026-06-16, the session after it: what it held before 2026-06-15, and what an anchor of the " +
				"account fetched before the end of 2026-06-16 held, may be on the old basis, so that those days of VTI are not priced",
		}
		d := secondDay(t, s, "2026-06-04")
		if i := slices.IndexFunc(d.Reasons, func(r Reason) bool { return r.Code == "split_without_row" }); d.Mark != Missing || i < 0 || !sameReason(d.Reasons[i], without) {
			t.Errorf("%s: account 2's 2026-06-04 is %s %+v; want missing\n%+v", c.what, d.Mark, d.Reasons, without)
		}
	}
}

// A split known from the closes, or from another account's credit, that an
// account holding the stock holds no credit of leaves the account's days of
// it unpriced (split_without_row, D22): those before the fifth session
// after the last day that the split may take effect on, the last day that
// its own credit may be booked on, and those whose holdings come from an
// anchor fetched before the session after that had ended, on which History
// posts a credit booked as of it, so that the anchor may lack the credit.
// Of a split of the closes from P1, read on Saturday 2026-06-06, to P2,
// read on the next Saturday, the last day is 2026-06-13 and the fifth
// session after it 2026-06-22, and an anchor of 100 shares on Friday
// 2026-06-12 leaves the days after then that its path gives unpriced too:
// among them those that hold none of the stock after a sale of 100 of the
// new shares on 2026-06-15, of the 200 that the account then held, even
// when no day of the window holds any. An anchor of 100 shares on
// 2026-05-18 that sold them all on 2026-05-20, or one on 2026-05-28 that
// sold them on 2026-05-29, before 2026-06-01, the first day that a credit
// may be booked on, leaves its days after then priced, though not the day
// of the one on 2026-05-28, whose mark of the old shares fails its check
// at 2/1 (basis_mismatch); one on 2026-05-28
// that sold 100 on 2026-06-01 or on 2026-06-03, which may have been 100 of
// the new shares, of the 200 that the account then held, leaves the days
// that hold none after the sale unpriced too. A path back
// from an anchor of 200 shares on 2026-06-23, of a split of the closes
// read on Wednesday 2026-06-10, leaves the days before 2026-06-17, the
// fifth session after then, unpriced: what they are worth at the new
// closes is right, but the account may not have been credited by then, and
// so may have held 100 shares. When the account bought those 200 shares on
// 2026-06-22, the path holds none before then, and its days are priced:
// the anchor was fetched after History had posted the credit, however late
// it was booked, so that it holds every share that the credit gave. So are
// the days before a first purchase of 100 shares on 2026-06-10, inside the
// split's window, back from an anchor fetched at 16:05 that day, which may
// lack a credit booked as of any of them: the path holds none from the
// first day that the credit may be booked on to the purchase, so that the
// account, which held none, was credited none (cut.heldNone). An
// account that journaled its 100 old shares out before the split, its
// anchor of nothing fetched after the fifth session, has its days that held
// some unpriced; and so it has when 50 shares come to it inside the split's
// window by a row that the probes have not settled, a share event into its
// holding of 0, which credits none of the shares that it held before (R1).
// Nor is a stock dividend of 5 shares to 100 inside the split's window,
// which no check settles (R8), a credit of it: the days after its window
// whose holdings come from an anchor before the split are unpriced, where
// its rows give 105 shares, 10,972.50 on 2026-06-15, of the 210 that the
// account held. Another account's credit, with one read and no split of the
// closes, is such a split; and a credit of the account two weeks before a
// split of the closes is no credit of it. Another account's credit narrows
// a split of the closes read on 2026-06-06 and 2026-06-24 to its window,
// whose fifth session after it is 2026-06-22, so that a path back from an
// anchor fetched at 00:05 on 2026-06-24, after the session after that, of
// 100 shares bought on 2026-06-15, prices the days from 2026-06-22 on;
// without its day it narrows nothing, so that the split may have taken
// effect as late as 2026-06-23, and it tells of a split of a day and a
// ratio not known, which leaves none of the days that held the shares
// priced. So it does with one read and no split of the closes, of an
// account that held 100 shares from 2026-05-15, which the closes adjusted
// for the split would make worth half what it held, and of an account that
// holds a credit of its own, which may be of another split. An anchor of
// none fetched at 16:05 on 2026-06-15, after a sale of 100 of the new
// shares that morning, leaves its days unpriced too: a credit booked as of
// the session before and posted after the fetch would have left the
// account holding the other 100.
//
// Another account's credit, with its day or without, tells of a split
// whatever prices the stock: the days that a sale of 100 of the new shares
// on 2026-06-15 takes the path forward from an anchor of 100 old ones to
// none of are unpriced, of a read as of no read, of one that Schwab
// refused, of a fund whose closes nothing verifies, of an id that two
// securities may share and of a security known by its CUSIP alone, which
// take no close, though the account still held the other 100.
//
// A split of the closes of 5 for 4 or of 4 for 5, the band's edges, with no
// credit row, is such a split too; one of 6 for 5, inside the band, is
// taken for a split only with a row that credits it, but leaves the same
// days unpriced (adjustment_unknown), since the closes cannot tell it from
// a split with no row. Of each, read on 2026-06-06, 2026-06-11 and
// 2026-06-20, no day whose holdings come from an anchor of 100 shares
// before it is priced, before the split or after it, where the old quantity
// at the new closes would be worth 4,000.00 of 5,000.00 after a split of 5
// for 4; and, read on 2026-06-24 instead of 2026-06-20, no day before
// 2026-06-18, the fifth session after 2026-06-11, is priced back from an
// anchor after it.
//
// A read answered at 07:00 on 2026-06-09, before Schwab applied a split of
// 2 for 1 or of 6 for 5 to the closes, that served the ex-date puts the
// split's first day on the new basis on the ex-date, so that the account's
// credit may be booked as late as 2026-06-15, the fifth session after it,
// and posted on 2026-06-16: an anchor of the old shares fetched at 00:05,
// at 09:00 or at 16:05 on 2026-06-16 may lack the credit, and no day whose
// holdings come from it is priced, where the old shares at the new closes
// would make 2026-06-15 worth 2,500.00 of the 5,000.00 that the account
// held after a split of 2 for 1, nor are the days that a sale of 100 of the
// new shares on 2026-06-17 takes to none, of the 100 that the account still
// held; one of the new shares fetched at 00:05 on 2026-06-17 prices its
// days from 2026-06-15 on. So the closes of a fund that they do not price,
// since nothing verifies them, as an anchor's mark of the old shares 3
// cents a share above them does not, tell of each split all the same: the
// days that the sale takes to none are unpriced, though the anchor's mark
// prices the day that it stands for.
func TestSplitWithoutRow(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	now := at("2026-06-24", 12, 0)
	saturday, wednesday := at("2026-06-06", 7, 0), at("2026-06-10", 7, 0)
	byCloses := revised(splitRead(t, "P1", saturday), splitRead(t, "P2", wednesday))
	journal := apiRow("T1", "2026-06-04", at("2026-06-04", 10, 0), 0, vtiMove(-100_000_000))
	journal.Kind, journal.Category = "JOURNAL", "journal"
	received := apiRow("T2", "2026-06-09", at("2026-06-09", 10, 0), 0, vtiMove(50_000_000))
	received.Kind, received.Category, received.Rule, received.Flags = "RECEIVE_AND_DELIVER", "other", "awaits_probe", []string{"awaits_probe"}
	dividend := fileRow("C1.1", "2026-06-05", "2026-06-05", 0, vtiMove(5_000_000))
	dividend.Kind, dividend.Category = "Stock Div Dist", "other"
	early := splitRow("2026-05-19", "VTI", 100_000_000)
	other := splitRow("2026-06-05", "VTI", 100_000_000)
	other.AccountID, other.Ref = 2, "C2.1"
	sale := apiRow("T3", "2026-06-15", at("2026-06-15", 10, 0), 1_045_000, vtiMove(-100_000_000))
	early100 := apiRow("T4", "2026-05-20", at("2026-05-20", 10, 0), 1_920_000, vtiMove(-100_000_000))
	bought := apiRow("T5", "2026-06-22", at("2026-06-22", 10, 0), -2_130_000, vtiMove(200_000_000))
	firstBuy := apiRow("T6", "2026-06-10", at("2026-06-10", 10, 0), -1_040_000, vtiMove(100_000_000))
	lateBuy := apiRow("T7", "2026-06-15", at("2026-06-15", 10, 0), -1_045_000, vtiMove(100_000_000))
	undatedOther := other
	undatedOther.Day, undatedOther.PostedDay = "", ""
	own := splitRow("2026-06-05", "VTI", 100_000_000)
	undatedCredit := Reason{
		Code: "split_without_row", IDs: []string{"VTI"}, Refs: []string{"C2.1"},
		Text: "C2.1, a Stock Split of VTI in A2, credited a split, but the store could not read its day, so that the split may have taken effect on any " +
			"day, by a ratio not known, and no row of the account is known to credit its shares of VTI on it: what the account held of VTI on any day, " +
			"and what any anchor of it held, may be on another basis than the closes, so that its days of VTI are not priced",
	}
	for _, c := range []struct {
		what      string
		rows      []history.ValRow
		prices    *history.ValPrices
		snapshots []history.ValSnapshot
		from, to  nytime.Date
		want      map[string]string
		reason    Reason
	}{
		{
			what: "an anchor before the end of the fifth session after the last day", prices: revised(splitRead(t, "P1", saturday), splitRead(t, "P2", at("2026-06-13", 7, 0))),
			snapshots: []history.ValSnapshot{snapshotOf(t, "S2", 1, at("2026-06-12", 16, 5), 0, held{"VTI", 100_000_000, 104})}, from: "2026-06-12", to: "2026-06-23",
			want: map[string]string{"2026-06-12..2026-06-14": "missing at S2 split_without_row", "2026-06-15..2026-06-23": "missing forward S2 split_without_row"},
			reason: Reason{
				Code: "split_without_row", IDs: []string{"VTI"}, Refs: []string{"P1", "P2"},
				Text: "P2's closes of VTI before 2026-06-08 are P1's times 1/2, as of a 2-for-1 split, and the account holds no row that credits its shares of VTI on it, " +
					"which may be booked as late as 2026-06-22, the fifth session after 2026-06-13, and posted on 2026-06-23, the session after it: what it held " +
					"before 2026-06-22, and what an anchor of the account fetched before the end of 2026-06-23 held, may be on the old basis, so that those days " +
					"of VTI are not priced",
			},
		},
		{
			what: "an anchor before the end of the fifth session after the last day, and a sale of as many of the new shares", rows: []history.ValRow{sale},
			prices:    revised(splitRead(t, "P1", saturday), splitRead(t, "P2", at("2026-06-13", 7, 0))),
			snapshots: []history.ValSnapshot{snapshotOf(t, "S2", 1, at("2026-06-12", 16, 5), 0, held{"VTI", 100_000_000, 104})}, from: "2026-06-12", to: "2026-06-23",
			want: map[string]string{"2026-06-12..2026-06-14": "missing at S2 split_without_row", "2026-06-15..2026-06-23": "missing forward S2 split_without_row"},
		},
		{
			what: "an anchor before the end of the fifth session after the last day, and a sale of as many of the new shares, of the days after it",
			rows: []history.ValRow{sale}, prices: revised(splitRead(t, "P1", saturday), splitRead(t, "P2", at("2026-06-13", 7, 0))),
			snapshots: []history.ValSnapshot{snapshotOf(t, "S2", 1, at("2026-06-12", 16, 5), 0, held{"VTI", 100_000_000, 104})}, from: "2026-06-15", to: "2026-06-23",
			want: map[string]string{"2026-06-15..2026-06-23": "missing forward S2 split_without_row"},
		},
		{
			what: "a sale of every share before the first day that a credit may be booked on", rows: []history.ValRow{early100}, prices: byCloses,
			snapshots: []history.ValSnapshot{snapshotOf(t, "S1", 1, at("2026-05-18", 16, 5), 0, held{"VTI", 100_000_000, 190})}, from: "2026-05-20", to: "2026-05-29",
			want: map[string]string{"2026-05-20..2026-05-29": "rebuilt forward S1 one_sided"},
		},
		{
			what: "a sale of every share on the day before the first day that a credit may be booked on", prices: byCloses,
			rows:      []history.ValRow{apiRow("T8", "2026-05-29", at("2026-05-29", 10, 0), 1_980_000, vtiMove(-100_000_000))},
			snapshots: []history.ValSnapshot{snapshotOf(t, "S1", 1, at("2026-05-28", 16, 5), 0, held{"VTI", 100_000_000, 197})}, from: "2026-05-28", to: "2026-06-05",
			want: map[string]string{"2026-05-28": "missing at S1 split_without_row basis_mismatch", "2026-05-29..2026-06-05": "rebuilt forward S1 one_sided"},
		},
		{
			what: "a sale of 100 shares on the first day that a credit may be booked on", prices: byCloses,
			rows:      []history.ValRow{apiRow("T8", "2026-06-01", at("2026-06-01", 10, 0), 992_500, vtiMove(-100_000_000))},
			snapshots: []history.ValSnapshot{snapshotOf(t, "S1", 1, at("2026-05-28", 16, 5), 0, held{"VTI", 100_000_000, 197})}, from: "2026-05-28", to: "2026-06-05",
			want: map[string]string{
				"2026-05-28": "missing at S1 split_without_row basis_mismatch", "2026-05-29..2026-05-31": "missing forward S1 split_without_row basis_mismatch",
				"2026-06-01..2026-06-05": "missing forward S1 split_without_row",
			},
		},
		{
			what: "a sale of 100 shares after the first day that a credit may be booked on", prices: byCloses,
			rows:      []history.ValRow{apiRow("T8", "2026-06-03", at("2026-06-03", 10, 0), 997_500, vtiMove(-100_000_000))},
			snapshots: []history.ValSnapshot{snapshotOf(t, "S1", 1, at("2026-05-28", 16, 5), 0, held{"VTI", 100_000_000, 197})}, from: "2026-05-28", to: "2026-06-05",
			want: map[string]string{
				"2026-05-28": "missing at S1 split_without_row basis_mismatch", "2026-05-29..2026-06-02": "missing forward S1 split_without_row basis_mismatch",
				"2026-06-03..2026-06-05": "missing forward S1 split_without_row",
			},
		},
		{
			what: "a purchase after the split, back from an anchor after the end of the session after the fifth", rows: []history.ValRow{bought},
			prices:    revised(splitRead(t, "P1", saturday), splitRead(t, "P2", wednesday), splitRead(t, "P3", at("2026-06-24", 7, 0))),
			snapshots: []history.ValSnapshot{snapshotOf(t, "S2", 1, at("2026-06-23", 16, 5), 0, held{"VTI", 200_000_000, 107})}, from: "2026-06-08", to: "2026-06-23",
			want: map[string]string{"2026-06-08..2026-06-22": "rebuilt back S2 one_sided", "2026-06-23": "exact at S2"},
		},
		{
			what: "a first purchase in the split's window, back from an anchor fetched before the end of the session after it", rows: []history.ValRow{firstBuy},
			prices: byCloses, snapshots: []history.ValSnapshot{snapshotOf(t, "S2", 1, at("2026-06-10", 16, 5), 0, held{"VTI", 100_000_000, 104})},
			from: "2026-05-28", to: "2026-06-10",
			want: map[string]string{"2026-05-28..2026-06-09": "rebuilt back S2 one_sided", "2026-06-10": "missing at S2 split_without_row"},
		},
		{
			what: "old shares journaled out before the split", rows: []history.ValRow{journal}, prices: byCloses,
			snapshots: []history.ValSnapshot{snapshotOf(t, "S2", 1, at("2026-06-19", 16, 5), 0)}, from: "2026-06-01", to: "2026-06-05",
			want: map[string]string{"2026-06-01..2026-06-03": "missing back S2 split_without_row", "2026-06-04..2026-06-05": "rebuilt back S2 one_sided"},
		},
		{
			what: "old shares journaled out before the split, and shares received into the holding of 0 in its window", rows: []history.ValRow{journal, received},
			prices: byCloses, snapshots: []history.ValSnapshot{snapshotOf(t, "S2", 1, at("2026-06-19", 16, 5), 0, held{"VTI", 50_000_000, 106})},
			from: "2026-06-01", to: "2026-06-09",
			want: map[string]string{
				"2026-06-01..2026-06-03": "missing back S2 split_without_row", "2026-06-04..2026-06-08": "rebuilt back S2 one_sided",
				"2026-06-09": "missing back S2 split_without_row",
			},
		},
		{
			what: "a stock dividend of 5% in the split's window", rows: []history.ValRow{dividend},
			prices:    revised(splitRead(t, "P1", saturday), splitRead(t, "P2", wednesday), splitRead(t, "P3", at("2026-06-24", 7, 0))),
			snapshots: []history.ValSnapshot{snapshotOf(t, "S1", 1, at("2026-06-03", 16, 5), 0, held{"VTI", 100_000_000, 199.5})}, from: "2026-06-03", to: "2026-06-23",
			want: map[string]string{
				"2026-06-03": "missing at S1 share_event split_without_row", "2026-06-04..2026-06-14": "missing forward S1 share_event split_without_row",
				"2026-06-15..2026-06-23": "missing forward S1 split_without_row",
			},
		},
		{
			what: "another account's credit", rows: []history.ValRow{other}, prices: splitRead(t, "P1", at("2026-06-15", 7, 0)),
			snapshots: []history.ValSnapshot{
				snapshotOf(t, "S1", 1, at("2026-05-15", 16, 5), 0, held{"VTI", 100_000_000, 190}),
				snapshotOf(t, "S3", 2, at("2026-06-03", 16, 5), 0, held{"VTI", 100_000_000, 199.5}),
				snapshotOf(t, "S4", 2, at("2026-06-10", 16, 5), 0, held{"VTI", 200_000_000, 103}),
			},
			from: "2026-06-01", to: "2026-06-12", want: map[string]string{"2026-06-01..2026-06-12": "missing forward S1 split_without_row"},
			reason: Reason{
				Code: "split_without_row", IDs: []string{"VTI"}, Refs: []string{"C2.1"},
				Text: "C2.1, a Stock Split of VTI on 2026-06-05 in A2, credited a 2-for-1 split, and the account holds no row that credits its shares of VTI on it, " +
					"which may be booked as late as 2026-06-22, the fifth session after 2026-06-12, and posted on 2026-06-23, the session after it: what it held " +
					"before 2026-06-22, and what an anchor of the account fetched before the end of 2026-06-23 held, may be on the old basis, so that those days " +
					"of VTI are not priced",
			},
		},
		{
			what: "another account's credit, which narrows the split of the closes to its window", rows: []history.ValRow{other, lateBuy},
			prices:    revised(splitRead(t, "P1", saturday), splitRead(t, "P2", at("2026-06-24", 7, 0))),
			snapshots: []history.ValSnapshot{snapshotOf(t, "S2", 1, at("2026-06-24", 0, 5), 0, held{"VTI", 100_000_000, 107})}, from: "2026-06-12", to: "2026-06-23",
			want: map[string]string{
				"2026-06-12..2026-06-14": "rebuilt back S2 one_sided", "2026-06-15..2026-06-21": "missing back S2 split_without_row",
				"2026-06-22": "rebuilt back S2 one_sided", "2026-06-23": "exact at S2",
			},
		},
		{
			what: "another account's credit without its day, which narrows no split", rows: []history.ValRow{undatedOther, lateBuy},
			prices:    revised(splitRead(t, "P1", saturday), splitRead(t, "P2", at("2026-06-24", 7, 0))),
			snapshots: []history.ValSnapshot{snapshotOf(t, "S2", 1, at("2026-06-24", 0, 5), 0, held{"VTI", 100_000_000, 107})}, from: "2026-06-12", to: "2026-06-23",
			want: map[string]string{
				"2026-06-12..2026-06-14": "rebuilt back S2 one_sided", "2026-06-15..2026-06-22": "missing back S2 split_without_row split_without_row",
				"2026-06-23": "missing at S2 split_without_row split_without_row",
			},
		},
		{
			what: "another account's credit without its day, with one read and no split of the closes", rows: []history.ValRow{undatedOther},
			prices: splitRead(t, "P1", at("2026-06-15", 7, 0)),
			snapshots: []history.ValSnapshot{
				snapshotOf(t, "S1", 1, at("2026-05-15", 16, 5), 0, held{"VTI", 100_000_000, 190}),
				snapshotOf(t, "S3", 2, at("2026-06-03", 16, 5), 0, held{"VTI", 100_000_000, 199.5}),
				snapshotOf(t, "S4", 2, at("2026-06-10", 16, 5), 0, held{"VTI", 200_000_000, 103}),
			},
			from: "2026-05-18", to: "2026-06-12", want: map[string]string{"2026-05-18..2026-06-12": "missing forward S1 split_without_row"},
			reason: undatedCredit,
		},
		{
			what: "another account's credit without its day, of an account that holds a credit of its own", rows: []history.ValRow{undatedOther, own},
			prices:    splitRead(t, "P1", at("2026-06-15", 7, 0)),
			snapshots: []history.ValSnapshot{snapshotOf(t, "S1", 1, at("2026-05-15", 16, 5), 0, held{"VTI", 100_000_000, 190})},
			from:      "2026-05-18", to: "2026-06-12", want: map[string]string{"2026-05-18..2026-06-12": "missing forward S1 split_without_row"},
			reason: undatedCredit,
		},
		{
			what: "an anchor of none fetched on the day of a sale of the new shares, before History posts a credit booked as of the day before",
			rows: []history.ValRow{sale}, prices: byCloses, snapshots: []history.ValSnapshot{snapshotOf(t, "S2", 1, at("2026-06-15", 16, 5), 1_045_000)},
			from: "2026-06-15", to: "2026-06-23",
			want: map[string]string{"2026-06-15": "missing at S2 split_without_row", "2026-06-16..2026-06-23": "missing forward S2 split_without_row"},
		},
		{
			what: "a credit two weeks before the split", rows: []history.ValRow{early}, prices: byCloses,
			snapshots: []history.ValSnapshot{snapshotOf(t, "S1", 1, at("2026-06-03", 16, 5), 0, held{"VTI", 200_000_000, 199.5})}, from: "2026-06-03", to: "2026-06-09",
			want: map[string]string{
				"2026-06-03": "missing at S1 split_without_row basis_mismatch", "2026-06-04..2026-06-09": "missing forward S1 split_without_row basis_mismatch",
			},
		},
		{
			what:      "an anchor after the split, back across the sessions that a credit may be booked on",
			prices:    revised(splitRead(t, "P1", saturday), splitRead(t, "P2", wednesday), splitRead(t, "P3", at("2026-06-24", 7, 0))),
			snapshots: []history.ValSnapshot{snapshotOf(t, "S2", 1, at("2026-06-23", 16, 5), 0, held{"VTI", 200_000_000, 107})}, from: "2026-06-08", to: "2026-06-23",
			want: map[string]string{
				"2026-06-08..2026-06-16": "missing back S2 split_without_row", "2026-06-17..2026-06-22": "rebuilt back S2 one_sided", "2026-06-23": "exact at S2",
			},
		},
	} {
		in := basisInput(c.rows, nil, map[string]*history.ValPrices{"VTI": c.prices}, c.snapshots...)
		coveringOf(in, 2, "api", dayRun{"2026-05-01", "2026-06-30"})
		s := valued(t, in, c.from, c.to, now, nil)
		sameDays(t, c.what, s, c.want)
		if c.reason.Code != "" {
			if r := reasonOf(t, s, c.from, c.reason.Code); !sameReason(r, c.reason) {
				t.Errorf("%s: the reason is\n%+v, want\n%+v", c.what, r, c.reason)
			}
		}
	}

	// VTI priced as each of these says, beside another account's credit and
	// a sale of 100 of the new shares, of an anchor of 100 old ones.
	for _, how := range []struct {
		what   string
		priced func(in *history.ValuationInput)
	}{
		{"of a read", func(*history.ValuationInput) {}},
		{"of no read", func(in *history.ValuationInput) { delete(in.Prices, "VTI") }},
		{"of a refused read", func(in *history.ValuationInput) {
			in.Prices["VTI"] = &history.ValPrices{Reads: []history.ValPriceRead{{Ref: "P1", Outcome: "refused", HTTPStatus: 400}}}
		}},
		{"of a fund whose closes nothing verifies", func(in *history.ValuationInput) {
			v := in.Instruments["VTI"]
			v.AssetType = mutualFund
			in.Instruments["VTI"] = v
		}},
		{"of an id that two securities may share", func(in *history.ValuationInput) {
			v := in.Instruments["VTI"]
			v.Conflict = "its securities hold different CUSIPs: 000000001, 000000002"
			in.Instruments["VTI"] = v
		}},
		{"known by its CUSIP alone", func(in *history.ValuationInput) {
			v := in.Instruments["VTI"]
			v.Kind = "cusip"
			in.Instruments["VTI"] = v
		}},
	} {
		for _, c := range []struct {
			what   string
			credit history.ValRow
			reason Reason
		}{
			{
				what: "another account's credit", credit: other,
				reason: Reason{
					Code: "split_without_row", IDs: []string{"VTI"}, Refs: []string{"C2.1"},
					Text: "C2.1, a Stock Split of VTI on 2026-06-05 in A2, credited a split, and the account holds no row that credits its shares of VTI on it, " +
						"which may be booked as late as 2026-06-22, the fifth session after 2026-06-12, and posted on 2026-06-23, the session after it: what it held " +
						"before 2026-06-22, and what an anchor of the account fetched before the end of 2026-06-23 held, may be on the old basis, so that those days " +
						"of VTI are not priced",
				},
			},
			{what: "another account's credit without its day", credit: undatedOther, reason: undatedCredit},
		} {
			what := fmt.Sprintf("%s, %s, and a sale of every share", c.what, how.what)
			in := basisInput([]history.ValRow{c.credit, sale}, nil, map[string]*history.ValPrices{"VTI": splitRead(t, "P1", at("2026-06-15", 7, 0))},
				snapshotOf(t, "S1", 1, at("2026-05-15", 16, 5), 0, held{"VTI", 100_000_000, 190}))
			how.priced(in)
			s := valued(t, in, "2026-06-15", "2026-06-23", now, nil)
			sameDays(t, what, s, map[string]string{"2026-06-15..2026-06-23": "missing forward S1 split_without_row"})
			if r := reasonOf(t, s, "2026-06-15", "split_without_row"); !sameReason(r, c.reason) {
				t.Errorf("%s: the reason is\n%+v, want\n%+v", what, r, c.reason)
			}
		}
	}

	for _, c := range []struct {
		p, q float64
		code string
	}{{5, 4, "split_without_row"}, {4, 5, "split_without_row"}, {6, 5, "adjustment_unknown"}} {
		what := fmt.Sprintf("a split of the closes of %v for %v with no row", c.p, c.q)
		// The account holds 100 shares at 50.00 throughout, which the split of
		// p for q makes 100 p/q shares at 50 q/p from 2026-06-08.
		split := func(d nytime.Date, _ float64) float64 {
			if d < exDate {
				return 50
			}
			return 50 * c.q / c.p
		}
		adjusted := func(nytime.Date, float64) float64 { return 50 * c.q / c.p }
		in := basisInput(nil, nil, map[string]*history.ValPrices{"GHI": revised(servedRead(t, "P1", saturday, vtiCloses, split),
			servedRead(t, "P2", at("2026-06-11", 7, 0), vtiCloses, adjusted), servedRead(t, "P3", at("2026-06-20", 7, 0), vtiCloses, adjusted))},
			snapshotOf(t, "S1", 1, at("2026-06-03", 16, 5), 0, held{"GHI", 100_000_000, 50}))
		s := valued(t, in, "2026-06-03", "2026-06-18", now, nil)
		sameDays(t, what, s, map[string]string{"2026-06-03": "missing at S1 " + c.code, "2026-06-04..2026-06-18": "missing forward S1 " + c.code})
		in = basisInput(nil, nil, map[string]*history.ValPrices{"GHI": revised(servedRead(t, "P1", saturday, vtiCloses, split),
			servedRead(t, "P2", at("2026-06-11", 7, 0), vtiCloses, adjusted), servedRead(t, "P3", at("2026-06-24", 7, 0), vtiCloses, adjusted))},
			snapshotOf(t, "S2", 1, at("2026-06-23", 16, 5), 0, held{"GHI", int64(100_000_000 * c.p / c.q), 50 * c.q / c.p}))
		s = valued(t, in, "2026-06-08", "2026-06-23", now, nil)
		sameDays(t, what+", back from an anchor after it", s, map[string]string{
			"2026-06-08..2026-06-17": "missing back S2 " + c.code, "2026-06-18..2026-06-22": "rebuilt back S2 one_sided", "2026-06-23": "exact at S2",
		})
	}

	for _, c := range []struct {
		p, q float64
		code string
	}{{2, 1, "split_without_row"}, {6, 5, "adjustment_unknown"}} {
		// P1, answered at 07:00 on 2026-06-09 before Schwab applied the split
		// to the closes before the ex-date, served the ex-date, so that the
		// split's first day on the new basis is the ex-date and no other.
		split := func(d nytime.Date, _ float64) float64 {
			if d < exDate {
				return 50
			}
			return 50 * c.q / c.p
		}
		adjusted := func(nytime.Date, float64) float64 { return 50 * c.q / c.p }
		pinned := revised(servedRead(t, "P1", at("2026-06-09", 7, 0), vtiCloses, split), servedRead(t, "P2", at("2026-06-24", 7, 0), vtiCloses, adjusted))
		oldShares, newShares := held{"GHI", 100_000_000, 50 * c.q / c.p}, held{"GHI", int64(100_000_000 * c.p / c.q), 50 * c.q / c.p}
		missing := map[string]string{
			"2026-06-08..2026-06-14": "missing back S2 " + c.code, "2026-06-15": "missing at S2 " + c.code, "2026-06-16..2026-06-23": "missing forward S2 " + c.code,
		}
		// A sale of 100 of the new shares on 2026-06-17 takes the path forward
		// from an anchor of the old ones to none of them.
		sold := apiRow("T1", "2026-06-17", at("2026-06-17", 10, 0), int64(math.Round(500_000*c.q/c.p)), history.ValMove{Instrument: "GHI", Micros: new(int64(-100_000_000))})
		for _, x := range []struct {
			what     string
			rows     []history.ValRow
			snapshot history.ValSnapshot
			want     map[string]string
		}{
			{what: "an anchor of the old shares at 00:05 after the fifth session", snapshot: snapshotOf(t, "S2", 1, at("2026-06-16", 0, 5), 0, oldShares), want: missing},
			{
				what: "an anchor of the old shares at 00:05 after the fifth session, and a sale of as many of the new shares", rows: []history.ValRow{sold},
				snapshot: snapshotOf(t, "S2", 1, at("2026-06-16", 0, 5), 0, oldShares), want: missing,
			},
			{what: "an anchor of the old shares at 09:00 after the fifth session", snapshot: snapshotOf(t, "S2", 1, at("2026-06-16", 9, 0), 0, oldShares), want: missing},
			{
				what: "an anchor of the old shares at 16:05 on the session after it", snapshot: snapshotOf(t, "S2", 1, at("2026-06-16", 16, 5), 0, oldShares),
				want: map[string]string{
					"2026-06-08..2026-06-15": "missing back S2 " + c.code, "2026-06-16": "missing at S2 " + c.code, "2026-06-17..2026-06-23": "missing forward S2 " + c.code,
				},
			},
			{
				what: "an anchor of the new shares at 00:05 after the session after it", snapshot: snapshotOf(t, "S2", 1, at("2026-06-17", 0, 5), 0, newShares),
				want: map[string]string{
					"2026-06-08..2026-06-14": "missing back S2 " + c.code, "2026-06-15": "rebuilt back S2 one_sided", "2026-06-16": "exact at S2",
					"2026-06-17..2026-06-23": "rebuilt forward S2 one_sided",
				},
			},
		} {
			s := valued(t, basisInput(x.rows, nil, map[string]*history.ValPrices{"GHI": pinned}, x.snapshot), "2026-06-08", "2026-06-23", now, nil)
			sameDays(t, fmt.Sprintf("a split of the closes of %v for %v from the ex-date with no row, %s", c.p, c.q, x.what), s, x.want)
		}

		// GHI as a fund whose closes its anchor's mark of the old shares, 3
		// cents a share above them, does not verify.
		in := basisInput([]history.ValRow{sold}, nil, map[string]*history.ValPrices{"GHI": pinned},
			typed(snapshotOf(t, "S2", 1, at("2026-06-16", 0, 5), 0, held{"GHI", 100_000_000, oldShares.price + 0.03}), "GHI", mutualFund))
		v := in.Instruments["GHI"]
		v.AssetType = mutualFund
		in.Instruments["GHI"] = v
		s := valued(t, in, "2026-06-08", "2026-06-23", now, nil)
		sameDays(t, fmt.Sprintf("a split of the closes of %v for %v from the ex-date with no row, of a fund whose closes nothing verifies", c.p, c.q), s,
			map[string]string{
				"2026-06-08..2026-06-14": "missing back S2 fund_unverified", "2026-06-15": "exact at S2", "2026-06-16": "missing forward S2 fund_unverified",
				"2026-06-17..2026-06-23": "missing forward S2 " + c.code,
			})
	}
}

// A credit of a split that the store may lack, of a split whose first day
// on the new basis lies from 2026-06-08 to 2026-06-12, may be booked from
// 2026-06-01 to 2026-06-17, five sessions either side, and leaves in doubt
// that a day whose path holds none of the stock held none (cut.heldNone),
// by the day of a counted row of the stock, which the path holds none of
// without the credit that the row's moving it may follow: of a split that
// adds shares, a row from 2026-06-01 to the day, as a sale of the new
// shares, of whose day, or 2026-06-17, whichever is earlier, the path's
// anchor was fetched before the end of the session after it, by when
// History has posted a credit booked as of either, so that the anchor may
// lack the credit; of a split that takes shares away, a row after the day
// and on or before 2026-06-17 and the market date of the path's anchor, as
// a purchase before the credit, so that the anchor may hold the credit; of
// a split whose ratio is not known, as the row that tells it moved shares,
// or either when it moved none; and of a cut that names no such credit, or
// of a path with no such row, none: a path that holds none on the day, no
// row of the stock being booked between the credit and the day, holds what
// the account held, or that times the split's ratio, which is none only
// when that is. The bounds are the days themselves: a row on 2026-06-01
// leaves a day after it in doubt, and one on 2026-05-29 does not; a row on
// 2026-06-17 leaves the day before in doubt, of a split that takes shares
// away, and one on 2026-06-18 does not; nor does one after the market date
// of an anchor fetched at 16:05 on 2026-06-16, though one on it does.
// Another account's credit of no day, told by a row that added shares, may
// be booked on any day: a row before the calendar, whose session after it
// the calendar does not hold, leaves the day in doubt however late the
// anchor was fetched, beside a later row whose credit the anchor holds as
// well, which alone does not. Of many rows, drawn on the days around the
// split and before the calendar, a day is in doubt exactly when it is by
// one of them alone.
func TestHeldNone(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) *anchor {
		x := &anchor{Anchor: Anchor{FetchedAt: nyAt(t, d, hour, minute)}}
		s, err := nyse.LastClosed(x.FetchedAt)
		if err != nil {
			t.Fatal(err)
		}
		x.MarketDate = s.Date
		return x
	}
	type split struct {
		ratio Ratio
		moved int64
	}
	adds, takes, unknown := &split{ratio: Ratio{2, 1}}, &split{ratio: Ratio{4, 5}}, &split{}
	added, taken := &split{moved: 100_000_000}, &split{moved: -20_000_000}
	for _, c := range []struct {
		what  string
		split *split
		day   nytime.Date
		from  *anchor
		row   nytime.Date
		want  bool
	}{
		{"adding, a day before the first that the credit may be booked on", adds, "2026-05-29", at("2026-05-18", 16, 5), "2026-05-29", false},
		{"adding, a day after it, of an anchor before it", adds, "2026-06-15", at("2026-06-12", 16, 5), "2026-06-15", true},
		{"adding, a day after it, of an anchor before it, and a row before the first day", adds, "2026-06-15", at("2026-06-12", 16, 5), "2026-05-29", false},
		{"adding, a day after it, of an anchor before it, and a row after the day", adds, "2026-06-15", at("2026-06-12", 16, 5), "2026-06-16", false},
		{"adding, a day after it, of an anchor before it, and no row", adds, "2026-06-15", at("2026-06-12", 16, 5), "", false},
		{"adding, a row on the first day, of an anchor before it", adds, "2026-06-03", at("2026-05-28", 16, 5), "2026-06-01", true},
		{"adding, a row on the day before the first, of an anchor before it", adds, "2026-06-03", at("2026-05-28", 16, 5), "2026-05-29", false},
		{"adding, of an anchor fetched before the end of the session after the day", adds, "2026-06-15", at("2026-06-16", 23, 55), "2026-06-15", true},
		{
			"adding, of an anchor fetched before the end of the session after the day, and a row of a day whose credit it holds", adds, "2026-06-15",
			at("2026-06-16", 23, 55), "2026-06-11", false,
		},
		{"adding, of an anchor fetched after the end of the session after the day", adds, "2026-06-15", at("2026-06-17", 0, 5), "2026-06-15", false},
		{"adding, a day after the last, of an anchor fetched before the end of the session after it", adds, "2026-06-23", at("2026-06-18", 20, 0), "2026-06-23", true},
		{"adding, a day after the last, of an anchor fetched after the end of the session after it", adds, "2026-06-23", at("2026-06-19", 0, 5), "2026-06-23", false},
		{"taking away, a day before the last, of an anchor of a later market date", takes, "2026-06-15", at("2026-06-23", 16, 5), "2026-06-16", true},
		{
			"taking away, a day before the last, of an anchor of a later market date, and a row on the day", takes, "2026-06-15", at("2026-06-23", 16, 5),
			"2026-06-15", false,
		},
		{
			"taking away, a day before the last, of an anchor of a later market date, and a row after the last", takes, "2026-06-15", at("2026-06-23", 16, 5),
			"2026-06-18", false,
		},
		{"taking away, a day before the last, of an anchor of an earlier market date", takes, "2026-06-15", at("2026-06-12", 16, 5), "2026-06-16", false},
		{"taking away, a day before the last, of an anchor of a market date before the row's", takes, "2026-06-15", at("2026-06-16", 0, 5), "2026-06-16", false},
		{"taking away, a row on the anchor's market date", takes, "2026-06-15", at("2026-06-16", 16, 5), "2026-06-16", true},
		{"taking away, a row on the day after the anchor's market date", takes, "2026-06-15", at("2026-06-16", 16, 5), "2026-06-17", false},
		{"taking away, a row on the last day", takes, "2026-06-16", at("2026-06-23", 16, 5), "2026-06-17", true},
		{"taking away, a row on the day after the last", takes, "2026-06-16", at("2026-06-23", 16, 5), "2026-06-18", false},
		{"taking away, the last day", takes, "2026-06-17", at("2026-06-23", 16, 5), "2026-06-18", false},
		{"of a ratio not known, of an anchor before the day", unknown, "2026-06-15", at("2026-06-12", 16, 5), "2026-06-15", true},
		{"of a ratio not known, of an anchor after the day", unknown, "2026-06-15", at("2026-06-23", 16, 5), "2026-06-16", true},
		{"of a ratio not known, a day after the last, of an anchor after it", unknown, "2026-06-23", at("2026-06-23", 16, 5), "2026-06-22", false},
		{"of a ratio not known, told by a row that added shares, of an anchor before the day", added, "2026-06-15", at("2026-06-12", 16, 5), "2026-06-15", true},
		{"of a ratio not known, told by a row that added shares, of an anchor after the day", added, "2026-06-15", at("2026-06-23", 16, 5), "2026-06-16", false},
		{"of a ratio not known, told by a row that took shares, of an anchor before the day", taken, "2026-06-15", at("2026-06-12", 16, 5), "2026-06-15", false},
		{"of a ratio not known, told by a row that took shares, of an anchor after the day", taken, "2026-06-15", at("2026-06-23", 16, 5), "2026-06-16", true},
		{"of no such credit", nil, "2026-06-15", at("2026-06-12", 16, 5), "2026-06-15", false},
	} {
		var k cut
		if c.split != nil {
			k.lacked = mayLack(c.split.ratio, c.split.moved, "2026-06-08", "2026-06-17")
		}
		var rows []*row
		if c.row != "" {
			rows = append(rows, &row{ValRow: &history.ValRow{Day: c.row}})
		}
		if got := k.heldNone(c.day, c.from, rows); got != c.want {
			t.Errorf("%s: %s from %s fetched at %s, a row on %q: held none in doubt %v, want %v", c.what, c.day, c.from.MarketDate, c.from.FetchedAt, c.row,
				got, c.want)
		}
	}

	// A credit of another account of no day, told by a row that added
	// shares, of a split of a ratio not known.
	undated := cut{lacked: mayLack(Ratio{}, 100_000_000, "", everyDay)}
	for _, c := range []struct {
		what string
		rows []nytime.Date
		want bool
	}{
		{"a row before the calendar", []nytime.Date{"1999-06-01"}, true},
		{"a row before the calendar, and one whose credit the anchor holds", []nytime.Date{"1999-06-01", "2026-06-10"}, true},
		{"a row whose credit the anchor holds", []nytime.Date{"2026-06-10"}, false},
	} {
		var rows []*row
		for _, d := range c.rows {
			rows = append(rows, &row{ValRow: &history.ValRow{Day: d}})
		}
		if got := undated.heldNone("2026-06-15", at("2026-06-12", 16, 5), rows); got != c.want {
			t.Errorf("of a credit of no day, %s: held none in doubt %v, want %v", c.what, got, c.want)
		}
	}

	// Rows drawn on the days from 2026-05-25 to 2026-06-25, and before the
	// calendar, in order of day.
	rnd := rand.New(rand.NewPCG(1, 2))
	froms := []*anchor{at("2026-06-03", 16, 5), at("2026-06-12", 16, 5), at("2026-06-16", 23, 55), at("2026-06-23", 16, 5)}
	for range 50 {
		var rows []*row
		for range rnd.IntN(7) {
			d := mustDays(t, "2026-05-25", rnd.IntN(32))
			if rnd.IntN(10) == 0 {
				d = "1999-06-01"
			}
			rows = append(rows, &row{ValRow: &history.ValRow{Day: d}})
		}
		slices.SortStableFunc(rows, func(x, y *row) int { return cmp.Compare(x.Day, y.Day) })
		for _, s := range []*split{adds, takes, unknown, added, taken} {
			k := cut{lacked: mayLack(s.ratio, s.moved, "2026-06-08", "2026-06-17")}
			for _, k := range []cut{k, undated} {
				for _, from := range froms {
					for d := nytime.Date("2026-05-28"); d <= "2026-06-25"; d = mustDays(t, d, 1) {
						alone := slices.ContainsFunc(rows, func(r *row) bool { return k.heldNone(d, from, []*row{r}) })
						if got := k.heldNone(d, from, rows); got != alone {
							var days []nytime.Date
							for _, r := range rows {
								days = append(days, r.Day)
							}
							t.Fatalf("%s from %s fetched at %s, rows on %v: held none in doubt %v, but by one row alone %v", d, from.MarketDate, from.FetchedAt,
								days, got, alone)
						}
					}
				}
			}
		}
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
// says nothing of the quantities that a path carries past it. A failure, an
// anchor that passes and a failure after it leave every day unpriced, for
// the last failure. The days that a failing anchor fetched at 16:05 on a
// Friday stands for stay unpriced though an anchor fetched at 00:05 on the
// Saturday, of the same market date, passes, since their holdings come from
// an anchor fetched before the one that passes; the days after them, from
// that one, are priced. No check is made of a day whose closes a change of
// the closes that is not used leaves unpriced, as of a factor of 0.37 before
// 2026-05-26, nor of a day before a share event whose basis no check
// settles, as a stock dividend of 3/2, too near 1 for the band to tell its
// two bases apart (share_event, R8): the days after them, and after its
// window, stay priced. A mark of 70 millionths of a share at 0.01, 142.86 a
// share to the cent of its market value, passes against a close of 100.00
// by the room of its rounding.
func TestChecks(t *testing.T) {
	t.Parallel()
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

	// A failure, an anchor that passes, and a failure after it.
	in = basisInput(nil, nil, map[string]*history.ValPrices{"AAA": flatRead(t, 100)},
		snapshotOf(t, "S1", 1, at("2026-06-03", 16, 5), 0, held{"AAA", 100_000_000, 300}),
		snapshotOf(t, "S2", 1, at("2026-06-10", 16, 5), 0, held{"AAA", 100_000_000, 100}),
		snapshotOf(t, "S3", 1, at("2026-06-16", 16, 5), 0, held{"AAA", 100_000_000, 300}))
	s = valued(t, in, "2026-06-03", "2026-06-18", now, nil)
	sameDays(t, "a failure, an anchor that passes and a failure", s, map[string]string{
		"2026-06-03": "missing at S1 basis_mismatch", "2026-06-04..2026-06-09": "missing forward S1 basis_mismatch",
		"2026-06-10": "missing at S2 basis_mismatch", "2026-06-11..2026-06-15": "missing forward S2 basis_mismatch",
		"2026-06-16": "missing at S3 basis_mismatch", "2026-06-17..2026-06-18": "missing forward S3 basis_mismatch",
	})
	if r := reasonOf(t, s, "2026-06-11", "basis_mismatch"); r.Text != "S3's mark of AAA, 300.00 a share, its market value of 30000.00 over its 100, "+
		"is 3 times P1's close of 2026-06-16, 100.00, times its basis, 1/1, outside 0.8 to 1.25: near 3/1, as of a 3-for-1 split that the store holds no row of, "+
		"or a ticker that two companies used; no anchor's mark of AAA after it checks, so that none of its days is priced" || !slices.Equal(r.Refs, []string{"S3", "P1"}) {
		t.Errorf("a failure, an anchor that passes and a failure: the reason is %+v", r)
	}

	// A failing anchor at 16:05 on Friday, and one that passes at 00:05 on
	// Saturday, of the same market date.
	in = basisInput(nil, nil, map[string]*history.ValPrices{"AAA": flatRead(t, 100)}, s1,
		snapshotOf(t, "S2", 1, at("2026-06-12", 16, 5), 0, held{"AAA", 100_000_000, 300}),
		snapshotOf(t, "S3", 1, at("2026-06-13", 0, 5), 0, held{"AAA", 100_000_000, 100}))
	s = valued(t, in, "2026-06-03", "2026-06-16", now, nil)
	sameDays(t, "a failure on Friday evening, a pass at midnight", s, map[string]string{
		"2026-06-03": "missing at S1 basis_mismatch", "2026-06-04..2026-06-11": "missing forward S1 basis_mismatch",
		"2026-06-12..2026-06-14": "missing at S2 basis_mismatch", "2026-06-15..2026-06-16": "rebuilt forward S3 one_sided",
	})

	// A mark before a change of 0.37 of the closes before 2026-05-26, which is
	// not used.
	in = basisInput(nil, nil, map[string]*history.ValPrices{"GHI": revised(
		servedRead(t, "P1", at("2026-05-27", 7, 0), vtiCloses, func(nytime.Date, float64) float64 { return 100 }),
		servedRead(t, "P2", at("2026-06-24", 7, 0), vtiCloses, func(d nytime.Date, _ float64) float64 {
			if d < "2026-05-26" {
				return 37
			}
			return 100
		}))},
		snapshotOf(t, "S0", 1, at("2026-05-20", 16, 5), 0, held{"GHI", 100_000_000, 100}),
		snapshotOf(t, "S1", 1, at("2026-06-03", 16, 5), 0, held{"GHI", 100_000_000, 100}))
	s = valued(t, in, "2026-05-20", "2026-06-03", now, nil)
	sameDays(t, "a mark before a change of the closes that is not used", s, map[string]string{
		"2026-05-20": "missing at S0 adjustment_unknown", "2026-05-21..2026-05-25": "missing forward S0 adjustment_unknown",
		"2026-05-26..2026-06-02": "rebuilt forward S0", "2026-06-03": "exact at S1",
	})

	// A mark before a stock dividend, of 3/2, which Schwab's closes hold.
	dividend := fileRow("C1.1", "2026-06-05", "2026-06-05", 0, vtiMove(50_000_000))
	dividend.Kind, dividend.Category = "Stock Div Dist", "other"
	in = basisInput([]history.ValRow{dividend}, nil, map[string]*history.ValPrices{"VTI": flatRead(t, 128)},
		snapshotOf(t, "S0", 1, at("2026-05-20", 16, 5), 0, held{"VTI", 100_000_000, 192}),
		snapshotOf(t, "S1", 1, at("2026-06-16", 16, 5), 0, held{"VTI", 150_000_000, 128}))
	s = valued(t, in, "2026-05-20", "2026-06-18", now, nil)
	sameDays(t, "a mark before a share event", s, map[string]string{
		"2026-05-20": "missing at S0 share_event", "2026-05-21..2026-06-14": "missing forward S0 share_event",
		"2026-06-15": "rebuilt forward S0", "2026-06-16": "exact at S1", "2026-06-17..2026-06-18": "rebuilt forward S1 one_sided",
	})

	// A mark of 70 millionths of a share, worth 0.007 at the close, 0.01 to
	// the cent.
	in = basisInput(nil, nil, map[string]*history.ValPrices{"AAA": flatRead(t, 100)}, snapshotOf(t, "S1", 1, at("2026-06-03", 16, 5), 0, held{"AAA", 70, 100}))
	s = valued(t, in, "2026-06-03", "2026-06-05", now, nil)
	sameDays(t, "a mark of 70 millionths of a share", s, map[string]string{"2026-06-03": "exact at S1", "2026-06-04..2026-06-05": "rebuilt forward S1 one_sided"})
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
// its days but its anchors' take marks only (fund_unverified), naming why;
// so does a trade at 26.00 after one at 25.00 that passes; and nothing
// verifies the closes of a fund of which no trade and no anchor's mark is
// of a session that its read served. Of a fund split 2 for 1 on
// 2026-06-05, whose read holds the split, a buy at 25.00 on 2026-05-26,
// ten days before, outside the credit's window, which opens on 2026-05-29,
// 12.50 times B, 2, verifies its closes of 12.50, and a buy at 12.50 does
// not; a buy at 30.00 on 2026-06-02, within five sessions of the credit,
// where the first day on the new basis may lie either side of it, is not
// checked.
func TestFundVerification(t *testing.T) {
	t.Parallel()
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
			what: "with no sighting of a session that its read served", anchor: "2026-06-03", mark: 25,
			want:    map[string]string{"2026-06-03": "exact at S1", "2026-06-04..2026-06-05": "missing forward S1 fund_unverified"},
			closes:  "no trade of it and no anchor's mark of it is of a session that P1, its basis read, served a close of",
			reasons: []string{"S1", "P1"},
		},
		{
			what: "refused by a trade after one that passes", anchor: "2026-06-03", mark: 25,
			rows: append(trade(25), apiRow("T2", "2026-06-05", at("2026-06-05", 10, 0), -2600,
				history.ValMove{Instrument: "FND", Micros: new(int64(1_000_000)), Price: new(26.0)})),
			want:    map[string]string{"2026-06-03": "exact at S1", "2026-06-04..2026-06-05": "missing forward S1 fund_unverified"},
			closes:  "T2's price of FND on 2026-06-05, 26.00 a share, is more than half a cent a share from P1's close of 2026-06-05, 25.00, times its basis, 1/1",
			reasons: []string{"S1", "T2", "P1"},
		},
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

	// A fund split 2 for 1 on 2026-06-05, whose read, of closes of 12.50,
	// holds the split.
	buy := func(ref string, day nytime.Date, price float64) history.ValRow {
		cents, _ := holdingCents(10_000_000, price, Ratio{1, 1})
		return apiRow(ref, day, at(day, 10, 0), -cents, history.ValMove{Instrument: "FND", Micros: new(int64(10_000_000)), Price: new(price)})
	}
	for _, c := range []struct {
		what  string
		price float64
		want  map[string]string
	}{
		{"a buy at the old basis's price", 25, map[string]string{"2026-06-03": "exact at S1", "2026-06-04..2026-06-09": "rebuilt forward S1 one_sided"}},
		{"a buy at the close", 12.5, map[string]string{"2026-06-03": "exact at S1", "2026-06-04..2026-06-09": "missing forward S1 fund_unverified"}},
	} {
		what := "a fund split 2 for 1, " + c.what
		in := basisInput([]history.ValRow{buy("T1", "2026-05-26", c.price), buy("T2", "2026-06-02", 30), splitRow("2026-06-05", "FND", 100_000_000)}, nil,
			map[string]*history.ValPrices{"FND": flatRead(t, 12.5)}, fund(snapshotOf(t, "S1", 1, at("2026-06-03", 16, 5), 0, held{"FND", 100_000_000, 25})))
		in.Instruments["FND"] = history.ValInstrument{ID: "FND", Kind: "stock", Symbol: "FND", AssetType: mutualFund, Multiplier: 1}
		s := valued(t, in, "2026-06-03", "2026-06-09", now, nil)
		sameDays(t, what, s, c.want)
		sameValues(t, what, s, map[string]string{"2026-06-03": "2500.00"})
	}
}

// A share event, a History Stock Div Dist row or an API row of a kind that
// the probes have not settled, which moves shares without cash and that you
// booked no trade, transfer or journal, whatever its flags (D23), moves
// what an account holds onto the basis after it or leaves the closes before
// it on the basis before it, which the checks of prices before its window
// settle: a stock dividend of 100 shares on Friday 2026-06-05 to the 100 of
// an anchor whose mark, 200.00, is twice the closes of 100.00 before it,
// which Schwab's closes adjust for it, is on the basis after it, B 2 before
// it, so that every day is worth 20,000; a row of 100 shares that the
// probes have not settled, as of a transfer in, to the 100 of an anchor
// whose mark is the closes of 200.00, is on the basis before it, B 1, worth
// 20,000 before it and 40,000 after it. But its first session on the basis
// after it, as its ex-date is, may be any of the five either side of it,
// so that the days of its window are not priced (share_event), however
// late its read was answered: of a stock dividend on Friday whose closes
// drop on Monday, as they happened, a day of its window after it would be
// worth 40,400 at B 1, twice the 20,200 that the account held, and a day
// before a drop before it half what it held. With no check before it, or
// for a stock dividend of 25 to 100 shares, a 5-for-4, whose two bases are
// 25% apart, nearer than the band of a check is wide, so that a day's move
// may take a check from one into the other (R8), its days before the end
// of its window are not priced; as they are not when the checks show the
// basis after it of a ratio that no one split of p and q up to 50 gives,
// as 21/10 of a holding of 0.0010, which 2/1 fits within History's
// places as well. A share event into a holding of 0, as of shares sold
// before it, has no question of basis (R1), and one that you booked a
// transfer is no share event, nor is a row that moved cash; but one that
// you booked a dividend is, as is a MEMORANDUM row of shares. No share
// event is a split of the account's; but one that the checks settle on the
// basis after it is a split that another account holding the stock across
// it must credit (split_without_row), and one that nothing settles leaves
// that account's days of it before the end of its window unpriced too
// (share_event), though that account receives shares inside the window
// into its holding of 0, a share event that credits none of the shares
// that it held before. One whose day the store could not read tells of an
// event of a day not known, which leaves every day of that account that
// holds the stock unpriced, after the window too. Nor is one settled when a
// sale of 10 shares booked on the day of a stock dividend of 100 shares to
// the 100 of an anchor may come before it or after it, since a History row
// has no time, so that it took what the account held from 90 to 190 or
// from 100 to 200: by 19/9, which the checks would settle on the basis
// after it, the days from the anchor to it would be worth 21,111.11 of the
// 20,000.00 that the account held. Nor is one settled by the price of a
// row whose quantity may be restated: a buy of 10 shares at 200.00 before
// a stock dividend of 100%, which History restates as 20 at 100.00, on
// the basis after the dividend, flagged restated_quantity, fits the closes
// of 100.00 before the dividend at B 1, as though they were on the basis
// before it, though Schwab's closes adjust for it, as its price would fit
// whichever basis its quantity were on. With no other check before it,
// the dividend's days before the end of its window are not priced, and
// none is worth half what the account held, at B 1.
func TestShareEvents(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	now := at("2026-06-24", 12, 0)
	dividend := func(micros int64) history.ValRow {
		x := fileRow("C1.1", "2026-06-05", "2026-06-05", 0, vtiMove(micros))
		x.Kind, x.Category = "Stock Div Dist", "other"
		return x
	}
	probe := apiRow("T1", "2026-06-05", at("2026-06-05", 10, 0), 0, vtiMove(100_000_000))
	probe.Kind, probe.Category, probe.Rule, probe.Flags = "RECEIVE_AND_DELIVER", "other", "awaits_probe", []string{"awaits_probe"}
	// booked returns the probe's row as the store gives it once you set its
	// category: booked by you, and no longer awaiting a probe.
	booked := func(category string) history.ValRow {
		x := probe
		x.Category, x.Rule, x.Flags = category, "user", nil
		return x
	}
	paid := probe
	paid.AmountCents = new(int64(-4_000_000))
	memo := probe
	memo.Kind = "MEMORANDUM"
	sold := apiRow("T0", "2026-05-27", at("2026-05-27", 10, 0), 2_000_000, vtiMove(-100_000_000))
	sale := fileRow("C1.2", "2026-06-05", "2026-06-05", 100_000, vtiMove(-10_000_000))
	sale.Kind, sale.Category = "Sell", "sell"
	apiSale := apiRow("T4", "2026-06-05", at("2026-06-05", 14, 0), 100_000, vtiMove(-10_000_000))
	// restated is a buy of 10 shares at 200.00 on 2026-05-20 as History
	// restates it on the basis after a stock dividend of 100%.
	restated := fileRow("C1.2", "2026-05-20", "2026-05-20", -200_000, history.ValMove{Instrument: "VTI", Micros: new(int64(20_000_000)), Price: new(100.0)})
	restated.Category, restated.Flags = "buy", []string{"restated_quantity"}
	s0 := func(micros int64, price float64) history.ValSnapshot {
		return snapshotOf(t, "S0", 1, at("2026-05-20", 16, 5), 0, held{"VTI", micros, price})
	}
	s1 := func(micros int64, price float64) history.ValSnapshot {
		return snapshotOf(t, "S1", 1, at("2026-06-16", 16, 5), 0, held{"VTI", micros, price})
	}
	// early is a read of 200.00 a share answered on Wednesday 2026-06-10,
	// before the close of 2026-06-12, the fifth session after the event.
	early := servedRead(t, "P1", at("2026-06-10", 7, 0), vtiCloses, func(nytime.Date, float64) float64 { return 200 })
	asHappened := func(_ nytime.Date, c float64) float64 { return c }
	noCheck := Reason{
		Code: "share_event", IDs: []string{"VTI"}, Refs: []string{"T1"},
		Text: "T1, a RECEIVE_AND_DELIVER of VTI on 2026-06-05, moved its shares without cash, so that the closes before its first session on the " +
			"basis after it, which may be any of the five either side of it, may be on the basis of the shares before it or after it: it took what " +
			"the account held of it, by the rows from S1, from 100 to 200, a ratio of 2, and no check of a price before it that one basis alone fits " +
			"shows which it is, or two such checks disagree; its days of VTI before 2026-06-15 are not priced",
	}
	window := func(read string) Reason {
		basis := "as " + read + ", the basis read of its prices, serves them"
		return Reason{
			Code: "share_event", IDs: []string{"VTI"}, Refs: []string{"C1.1", read},
			Text: "C1.1, a Stock Div Dist of VTI on 2026-06-05, moved its shares without cash, and a check of a price before 2026-05-29, the fifth " +
				"session before it, shows the closes before it on the basis of the shares before it, " + basis + "; but its first session on the " +
				"basis after it may be any of the five either side of it, so that the closes of those sessions may be on either basis: its days of " +
				"VTI from 2026-05-29 to the day before 2026-06-15 are not priced",
		}
	}
	for _, c := range []struct {
		what      string
		rows      []history.ValRow
		prices    *history.ValPrices
		snapshots []history.ValSnapshot
		to        nytime.Date
		want      map[string]string
		values    map[string]string
		basis     map[nytime.Date]Ratio
		reason    Reason
	}{
		{
			what: "a stock dividend of 100%, which the closes hold", rows: []history.ValRow{dividend(100_000_000)}, prices: flatRead(t, 100),
			snapshots: []history.ValSnapshot{s0(100_000_000, 200), s1(200_000_000, 100)},
			want:      map[string]string{"2026-05-20": "exact at S0", "2026-05-21..2026-06-15": "rebuilt forward S0", "2026-06-16": "exact at S1", "2026-06-17..2026-06-23": "rebuilt forward S1 one_sided"},
			values:    map[string]string{"2026-05-20..2026-06-23": "20000.00"},
			basis:     map[nytime.Date]Ratio{"2026-05-20": {2, 1}, "2026-06-04": {2, 1}, "2026-06-05": {1, 1}},
		},
		{
			what: "a row of shares that the probes have not settled, which the closes do not hold", rows: []history.ValRow{probe}, prices: flatRead(t, 200),
			snapshots: []history.ValSnapshot{s0(100_000_000, 200), s1(200_000_000, 200)},
			want: map[string]string{
				"2026-05-20": "exact at S0", "2026-05-21..2026-05-28": "rebuilt forward S0", "2026-05-29..2026-06-14": "missing forward S0 share_event",
				"2026-06-15": "rebuilt forward S0", "2026-06-16": "exact at S1", "2026-06-17..2026-06-23": "rebuilt forward S1 one_sided",
			},
			values: map[string]string{"2026-05-20..2026-05-28": "20000.00", "2026-06-15..2026-06-23": "40000.00"},
			basis:  map[nytime.Date]Ratio{"2026-05-28": {1, 1}, "2026-06-15": {1, 1}},
		},
		{
			what: "the same, with no check before it", rows: []history.ValRow{probe}, prices: flatRead(t, 200),
			snapshots: []history.ValSnapshot{s1(200_000_000, 200)},
			want: map[string]string{
				"2026-05-20..2026-06-14": "missing back S1 share_event", "2026-06-15": "rebuilt back S1 one_sided", "2026-06-16": "exact at S1",
				"2026-06-17..2026-06-23": "rebuilt forward S1 one_sided",
			},
			reason: noCheck,
		},
		{
			what: "the same, booked a dividend", rows: []history.ValRow{booked("dividend")}, prices: flatRead(t, 200),
			snapshots: []history.ValSnapshot{s1(200_000_000, 200)},
			want: map[string]string{
				"2026-05-20..2026-06-14": "missing back S1 share_event", "2026-06-15": "rebuilt back S1 one_sided", "2026-06-16": "exact at S1",
				"2026-06-17..2026-06-23": "rebuilt forward S1 one_sided",
			},
			reason: noCheck,
		},
		{
			what: "the same, of a MEMORANDUM row", rows: []history.ValRow{memo}, prices: flatRead(t, 200), snapshots: []history.ValSnapshot{s1(200_000_000, 200)},
			want: map[string]string{
				"2026-05-20..2026-06-14": "missing back S1 share_event", "2026-06-15": "rebuilt back S1 one_sided", "2026-06-16": "exact at S1",
				"2026-06-17..2026-06-23": "rebuilt forward S1 one_sided",
			},
		},
		{
			what: "a stock dividend of 100%, which the closes hold, with no check before it but a buy restated at half its price",
			rows: []history.ValRow{restated, dividend(100_000_000)}, prices: flatRead(t, 100), snapshots: []history.ValSnapshot{s1(200_000_000, 100)},
			want: map[string]string{
				"2026-05-20..2026-06-14": "missing back S1 share_event", "2026-06-15": "rebuilt back S1 one_sided", "2026-06-16": "exact at S1",
				"2026-06-17..2026-06-23": "rebuilt forward S1 one_sided",
			},
			values: map[string]string{"2026-06-15..2026-06-23": "20000.00"},
			reason: Reason{
				Code: "share_event", IDs: []string{"VTI"}, Refs: []string{"C1.1"},
				Text: "C1.1, a Stock Div Dist of VTI on 2026-06-05, moved its shares without cash, so that the closes before its first session on the " +
					"basis after it, which may be any of the five either side of it, may be on the basis of the shares before it or after it: it took " +
					"what the account held of it, by the rows from S1, from 100 to 200, a ratio of 2, and no check of a price before it that one basis " +
					"alone fits shows which it is, or two such checks disagree; its days of VTI before 2026-06-15 are not priced",
			},
		},
		{
			what: "a stock dividend of 25%, as of a 5-for-4", rows: []history.ValRow{dividend(25_000_000)}, prices: flatRead(t, 100),
			snapshots: []history.ValSnapshot{s0(100_000_000, 125), s1(125_000_000, 100)},
			want: map[string]string{
				"2026-05-20": "missing at S0 share_event", "2026-05-21..2026-06-14": "missing forward S0 share_event",
				"2026-06-15": "rebuilt forward S0", "2026-06-16": "exact at S1", "2026-06-17..2026-06-23": "rebuilt forward S1 one_sided",
			},
			reason: Reason{
				Code: "share_event", IDs: []string{"VTI"}, Refs: []string{"C1.1"},
				Text: "C1.1, a Stock Div Dist of VTI on 2026-06-05, moved its shares without cash, so that the closes before its first session on the " +
					"basis after it, which may be any of the five either side of it, may be on the basis of the shares before it or after it: it took " +
					"what the account held of it, by the rows from S0, from 100 to 125, a ratio of 1.25, too near 1 for a check of a price, whose band " +
					"is 0.8 to 1.25, to tell the two bases apart from a day's move; its days of VTI before 2026-06-15 are not priced",
			},
		},
		{
			what: "a stock dividend of 100%, which the closes hold, and a sale of 10 shares booked on its day", rows: []history.ValRow{dividend(100_000_000), sale},
			prices: flatRead(t, 100), snapshots: []history.ValSnapshot{s0(100_000_000, 200), snapshotOf(t, "S1", 1, at("2026-06-16", 16, 5), 100_000, held{"VTI", 190_000_000, 100})},
			want: map[string]string{
				"2026-05-20": "missing at S0 share_event", "2026-05-21..2026-06-14": "missing forward S0 share_event",
				"2026-06-15": "rebuilt forward S0", "2026-06-16": "exact at S1", "2026-06-17..2026-06-23": "rebuilt forward S1 one_sided",
			},
			reason: Reason{
				Code: "share_event", IDs: []string{"VTI"}, Refs: []string{"C1.1"},
				Text: "C1.1, a Stock Div Dist of VTI on 2026-06-05, moved its shares without cash, so that the closes before its first session on the " +
					"basis after it, which may be any of the five either side of it, may be on the basis of the shares before it or after it: C1.2, booked " +
					"on its day too, may come before it or after it, since the store does not know their order, and the rows from S0 take what the account " +
					"held of it just before it and just after it from 90 to 190 with C1.2 before it, and from 100 to 200 with C1.2 after it; its days of " +
					"VTI before 2026-06-15 are not priced",
			},
		},
		{
			what: "a row of shares that the probes have not settled, which the closes hold, and a sale of 10 shares after it on its day", rows: []history.ValRow{probe, apiSale},
			prices: flatRead(t, 100), snapshots: []history.ValSnapshot{s0(100_000_000, 200), snapshotOf(t, "S1", 1, at("2026-06-16", 16, 5), 100_000, held{"VTI", 190_000_000, 100})},
			want:   map[string]string{"2026-05-20": "exact at S0", "2026-05-21..2026-06-15": "rebuilt forward S0", "2026-06-16": "exact at S1", "2026-06-17..2026-06-23": "rebuilt forward S1 one_sided"},
			values: map[string]string{"2026-05-20..2026-06-23": "20000.00"},
			basis:  map[nytime.Date]Ratio{"2026-05-20": {2, 1}, "2026-06-04": {2, 1}, "2026-06-05": {1, 1}},
		},
		{
			what: "a stock dividend of a small holding, of a ratio that more than one split fits", rows: []history.ValRow{dividend(1_100)},
			prices: flatRead(t, 10000), snapshots: []history.ValSnapshot{s0(1_000, 21000)}, to: "2026-06-04",
			want: map[string]string{"2026-05-20": "missing at S0 share_event", "2026-05-21..2026-06-04": "missing forward S0 share_event"},
			reason: Reason{
				Code: "share_event", IDs: []string{"VTI"}, Refs: []string{"C1.1"},
				Text: "C1.1, a Stock Div Dist of VTI on 2026-06-05, moved its shares without cash, so that the closes before its first session on the " +
					"basis after it, which may be any of the five either side of it, may be on the basis of the shares before it or after it: it took " +
					"what the account held of it, by the rows from S0, from 0.001 to 0.0021, a ratio of 2.1, and the checks of prices before it show " +
					"the closes before it on the basis of the shares after it, but no one split of p for q, each from 1 to 50, gives that ratio within " +
					"History's places, which B would take; its days of VTI before 2026-06-15 are not priced",
			},
		},
		{
			what: "a row of shares into a holding of 0, the shares before it sold", rows: []history.ValRow{sold, probe}, prices: flatRead(t, 200),
			snapshots: []history.ValSnapshot{s0(100_000_000, 200), snapshotOf(t, "S1", 1, at("2026-06-16", 16, 5), 2_000_000, held{"VTI", 100_000_000, 200})},
			want:      map[string]string{"2026-05-20": "exact at S0", "2026-05-21..2026-06-15": "rebuilt forward S0", "2026-06-16": "exact at S1", "2026-06-17..2026-06-23": "rebuilt forward S1 one_sided"},
			values:    map[string]string{"2026-05-20..2026-06-04": "20000.00", "2026-06-05..2026-06-23": "40000.00"},
			basis:     map[nytime.Date]Ratio{"2026-05-21": {1, 1}},
		},
		{
			what: "a transfer", rows: []history.ValRow{booked("transfer_in")}, prices: flatRead(t, 200), snapshots: []history.ValSnapshot{s1(200_000_000, 200)},
			want:   map[string]string{"2026-05-20..2026-06-15": "rebuilt back S1 one_sided", "2026-06-16": "exact at S1", "2026-06-17..2026-06-23": "rebuilt forward S1 one_sided"},
			values: map[string]string{"2026-05-20..2026-06-04": "20000.00", "2026-06-05..2026-06-23": "40000.00"},
		},
		{
			what: "a row of shares that moved cash", rows: []history.ValRow{paid}, prices: flatRead(t, 200),
			snapshots: []history.ValSnapshot{snapshotOf(t, "S1", 1, at("2026-06-16", 16, 5), 0, held{"VTI", 200_000_000, 200})},
			want:      map[string]string{"2026-05-20..2026-06-15": "rebuilt back S1 one_sided", "2026-06-16": "exact at S1", "2026-06-17..2026-06-23": "rebuilt forward S1 one_sided"},
			values:    map[string]string{"2026-05-20..2026-06-04": "60000.00", "2026-06-05..2026-06-23": "40000.00"},
		},
		{
			what: "the row of shares, read before the fifth session after it", rows: []history.ValRow{probe}, prices: early,
			snapshots: []history.ValSnapshot{s0(100_000_000, 200), s1(200_000_000, 200)}, to: "2026-06-09",
			want: map[string]string{
				"2026-05-20": "exact at S0", "2026-05-21..2026-05-28": "rebuilt forward S0", "2026-05-29..2026-06-09": "missing forward S0 share_event",
			},
			values: map[string]string{"2026-05-28": "20000.00"},
		},
		{
			what: "a stock dividend on Friday whose closes drop on Monday, read late", rows: []history.ValRow{dividend(100_000_000)},
			prices: servedRead(t, "P1", at("2026-06-24", 7, 0), vtiCloses, asHappened), snapshots: []history.ValSnapshot{s0(100_000_000, 192)},
			want: map[string]string{
				"2026-05-20": "exact at S0", "2026-05-21..2026-05-28": "rebuilt forward S0 one_sided", "2026-05-29..2026-06-14": "missing forward S0 share_event",
				"2026-06-15..2026-06-23": "rebuilt forward S0 one_sided",
			},
			values: map[string]string{"2026-05-28": "19700.00", "2026-06-15": "20900.00"},
			reason: window("P1"),
		},
		{
			what: "a stock dividend on Friday whose closes drop on Monday, read on Saturday", rows: []history.ValRow{dividend(100_000_000)},
			prices: servedRead(t, "P1", at("2026-06-06", 7, 0), vtiCloses, asHappened), snapshots: []history.ValSnapshot{s0(100_000_000, 192)}, to: "2026-06-14",
			want: map[string]string{
				"2026-05-20": "exact at S0", "2026-05-21..2026-05-28": "rebuilt forward S0 one_sided", "2026-05-29..2026-06-14": "missing forward S0 share_event",
			},
			values: map[string]string{"2026-05-28": "19700.00"},
			reason: window("P1"),
		},
	} {
		to := cmp.Or(c.to, "2026-06-23")
		in := basisInput(c.rows, nil, map[string]*history.ValPrices{"VTI": c.prices}, c.snapshots...)
		s := valued(t, in, "2026-05-20", to, now, nil)
		sameDays(t, c.what, s, c.want)
		sameValues(t, c.what, s, c.values)
		for d, want := range c.basis {
			if got := basisOn(t, s, d, "VTI"); got != want {
				t.Errorf("%s: %s's B is %v, want %v", c.what, d, got, want)
			}
		}
		if c.reason.Code != "" {
			if r := reasonOf(t, s, "2026-06-04", c.reason.Code); !sameReason(r, c.reason) {
				t.Errorf("%s: 2026-06-04's %s is\n%+v, want\n%+v", c.what, c.reason.Code, r, c.reason)
			}
		}
		if s.Accounts[0].Splits != nil {
			t.Errorf("%s: the splits are %+v, want none", c.what, s.Accounts[0].Splits)
		}
	}

	// A second account that transfers its 100 shares out on 2026-06-01,
	// before a stock dividend of 100% of the first account's that the checks
	// settle on the basis after it, and before one that nothing settles; and
	// the same account receiving 50 shares into its holding of 0 on
	// 2026-06-09, inside the dividend's window, by a row that the probes have
	// not settled, a share event that credits none of the shares that it
	// held before (R1).
	out := apiRow("T2", "2026-06-01", at("2026-06-01", 10, 0), 0, vtiMove(-100_000_000))
	out.AccountID, out.Kind, out.Category, out.Rule = 2, "RECEIVE_AND_DELIVER", "transfer_out", "user"
	into := apiRow("T3", "2026-06-09", at("2026-06-09", 10, 0), 0, vtiMove(50_000_000))
	into.AccountID, into.Kind, into.Category, into.Rule, into.Flags = 2, probe.Kind, probe.Category, probe.Rule, probe.Flags
	for _, c := range []struct {
		what      string
		undated   bool
		snapshots []history.ValSnapshot
		want      Reason
		// late is account 2's 2026-06-22 when it receives the shares.
		late string
	}{
		{"a stock dividend that the checks settle", false, []history.ValSnapshot{s0(100_000_000, 200), snapshotOf(t, "S1", 1, at("2026-06-16", 16, 5), 0, held{"VTI", 200_000_000, 100})}, Reason{
			Code: "split_without_row", IDs: []string{"VTI"}, Refs: []string{"C1.1"},
			Text: "C1.1, a Stock Div Dist of VTI on 2026-06-05 in A1, moved its shares without cash, and the checks of prices before it show the closes " +
				"before it on the basis of the shares after it, as of a 2-for-1 split, and the account holds no row that credits its shares of VTI on it, " +
				"which may be booked as late as 2026-06-22, the fifth session after 2026-06-12, and posted on 2026-06-23, the session after it: what it held " +
				"before 2026-06-22, and what an anchor of the account fetched before the end of 2026-06-23 held, may be on the old basis, so that those days " +
				"of VTI are not priced",
		}, "missing forward S2 split_without_row"},
		{"a stock dividend that nothing settles", false, []history.ValSnapshot{snapshotOf(t, "S1", 1, at("2026-06-16", 16, 5), 0, held{"VTI", 200_000_000, 100})}, Reason{
			Code: "share_event", IDs: []string{"VTI"}, Refs: []string{"C1.1"},
			Text: "C1.1, a Stock Div Dist of VTI on 2026-06-05 in A1, moved its shares without cash, and whether the closes before its first session " +
				"on the basis after it, which may be any of the five either side of it, are on the basis of the shares before it or after it is not " +
				"known: were it a distribution to every holder, whose closes before it Schwab adjusted, what the account held before 2026-06-15 would " +
				"be on the basis before it and the closes on the basis after it, so that those days of VTI are not priced",
		}, "rebuilt forward S2 one_sided"},
		{"a stock dividend of no day", true, []history.ValSnapshot{snapshotOf(t, "S1", 1, at("2026-06-16", 16, 5), 0, held{"VTI", 200_000_000, 100})}, Reason{
			Code: "share_event", IDs: []string{"VTI"}, Refs: []string{"C1.1"},
			Text: "C1.1, a Stock Div Dist of VTI in A1, moved its shares without cash, but the store could not read its day, so that its first session " +
				"on the basis after it may be any day's, and whether the closes before it are on the basis of the shares before it or after it is not " +
				"known: were it a distribution to every holder, whose closes before it Schwab adjusted, what the account held on a day before it would " +
				"be on the basis before it and the closes on the basis after it, so that its days of VTI are not priced",
		}, "missing forward S2 share_event"},
	} {
		for _, received := range []bool{false, true} {
			event := dividend(100_000_000)
			if c.undated {
				event.Day, event.PostedDay = "", ""
			}
			what, rows, s2 := c.what, []history.ValRow{event, out}, snapshotOf(t, "S2", 2, at("2026-06-16", 16, 5), 0)
			if received {
				what, rows = what+", account 2 receiving shares into its holding of 0", append(rows, into)
				s2 = snapshotOf(t, "S2", 2, at("2026-06-16", 16, 5), 0, held{"VTI", 50_000_000, 100})
			}
			in := coveringOf(basisInput(rows, nil, map[string]*history.ValPrices{"VTI": flatRead(t, 100)}, append(slices.Clone(c.snapshots), s2)...),
				2, "api", dayRun{"2026-05-01", "2026-06-30"})
			s := valued(t, in, "2026-05-20", "2026-06-23", now, nil)
			late := "rebuilt forward S2 one_sided"
			if received {
				late = c.late
			}
			if day := secondDay(t, s, "2026-06-22"); summary(day) != late {
				t.Errorf("%s: account 2's 2026-06-22 is %q, want %q", what, summary(day), late)
			}
			for d := nytime.Date("2026-05-20"); d <= "2026-06-10"; d = mustDays(t, d, 1) {
				day, want := secondDay(t, s, d), "rebuilt back S2 one_sided"
				if d < "2026-06-01" || received && d >= "2026-06-09" {
					want = "missing back S2 " + c.want.Code
				}
				if summary(day) != want {
					t.Errorf("%s: account 2's %s is %q, want %q", what, d, summary(day), want)
				}
			}
			if day := secondDay(t, s, "2026-05-29"); len(day.Reasons) != 1 || !sameReason(day.Reasons[0], c.want) {
				t.Errorf("%s: account 2's 2026-05-29 is missing for\n%+v, want\n%+v", what, day.Reasons, c.want)
			}
		}
	}
}

// A History Spin-off row names only the new security (R6). Every holding
// that takes closes and that the account held across the row's day may be
// its parent, whose closes Schwab may adjust for it by a factor that the
// store cannot measure (S6): its days before the row's day are not priced
// (spin_off_parent), whatever prices them, an anchor's mark too; and the
// new shares' days whose last session is within five sessions either side
// of it are not priced (spin_off_window), since the parent's drop and the
// new shares' arrival may fall on different days. New shares held before
// the spin-off, as bought when issued, are no parent of it. A holding that
// the rows from the latest anchor before the spin-off give none of is a
// parent all the same when they rest on a row of it in doubt: of 20 MMM,
// the 10 left after a morning's sale that the anchor, fetched at noon,
// holds and takes as posted after it, so that the rows sell them twice;
// and so it is when the rows from the first anchor after the spin-off hold
// it the day before: 20 MMM bought on a day that no carrier covers, after
// an anchor of cash alone, whose row the store lacks, and whose days
// before the spin-off a path back from the anchor after it reaches; or
// when those rows give none of it but rest on a row of it in doubt: 20 MMM
// sold, bought again on such a day and sold by a History row on the day
// of an anchor, fetched at noon, that takes the row as posted after it, so
// that the days of the 20 MMM held before the first sale are unpriced; or
// on a sale of 10 of 20 MMM before the spin-off, with no anchor after it,
// that another export gives as 20, flagged restated_quantity.
func TestSpinOffs(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	spin := fileRow("C1.1", "2026-06-05", "2026-06-05", 0, history.ValMove{Instrument: "SOLV", Micros: new(int64(2_500_000))})
	spin.Kind, spin.Category = "Spin-off", "other"
	parent := Reason{
		Code: "spin_off_parent", IDs: []string{"MMM"}, Refs: []string{"C1.1"},
		Text: "C1.1, a Spin-off on 2026-06-05, may have spun shares off MMM, which the account held across it, and whether Schwab adjusts " +
			"the closes of a spin-off's parent before it is not known (open question S6): its days of MMM before then are not priced",
	}
	window := Reason{
		Code: "spin_off_window", IDs: []string{"SOLV"}, Refs: []string{"C1.1"},
		Text: "C1.1, a Spin-off on 2026-06-05, gave the account SOLV, and the parent's drop and the new shares' arrival may fall on different " +
			"days within five sessions either side of it: its days of SOLV from 2026-05-29 to the day before 2026-06-15 are not priced",
	}
	for _, c := range []struct {
		what    string
		held    held
		want    map[string]string
		reasons map[nytime.Date]Reason
	}{
		{
			what: "a spin-off from a holding", held: held{"MMM", 10_000_000, 100},
			want: map[string]string{
				"2026-05-20": "missing at S0 spin_off_parent", "2026-05-21..2026-06-04": "missing forward S0 spin_off_parent",
				"2026-06-05..2026-06-14": "missing forward S0 spin_off_window", "2026-06-15..2026-06-23": "rebuilt forward S0 one_sided",
			},
			reasons: map[nytime.Date]Reason{"2026-05-20": parent, "2026-06-04": parent, "2026-06-05": window, "2026-06-14": window},
		},
		{
			what: "a spin-off's new shares, held before it, as bought when issued", held: held{"SOLV", 1_000_000, 20},
			want: map[string]string{
				"2026-05-20": "exact at S0", "2026-05-21..2026-05-28": "rebuilt forward S0 one_sided",
				"2026-05-29..2026-06-14": "missing forward S0 spin_off_window", "2026-06-15..2026-06-23": "rebuilt forward S0 one_sided",
			},
			reasons: map[nytime.Date]Reason{"2026-05-29": window},
		},
	} {
		in := basisInput([]history.ValRow{spin}, nil, map[string]*history.ValPrices{"MMM": flatRead(t, 100), "SOLV": flatRead(t, 20)},
			snapshotOf(t, "S0", 1, at("2026-05-20", 16, 5), 0, c.held))
		s := valued(t, in, "2026-05-20", "2026-06-23", at("2026-06-24", 12, 0), nil)
		sameDays(t, c.what, s, c.want)
		for d, want := range c.reasons {
			if r := reasonOf(t, s, d, want.Code); !sameReason(r, want) {
				t.Errorf("%s: %s's %s is\n%+v, want\n%+v", c.what, d, want.Code, r, want)
			}
		}
	}

	// S2, fetched at noon on 2026-06-03, holds the 10 MMM left of 20 after a
	// sale of 10 that morning, which the posting rule takes as posted at
	// 16:00, after it.
	sale := fileRow("C1.2", "2026-06-03", "2026-06-03", 100_000, history.ValMove{Instrument: "MMM", Micros: new(int64(-10_000_000))})
	sale.Kind, sale.Category = "Sell", "sell"
	in := basisInput([]history.ValRow{spin, sale}, nil, map[string]*history.ValPrices{"MMM": flatRead(t, 100), "SOLV": flatRead(t, 20)},
		snapshotOf(t, "S0", 1, at("2026-05-18", 16, 5), 0, held{"MMM", 20_000_000, 100}),
		snapshotOf(t, "S1", 1, at("2026-05-20", 16, 5), 0, held{"MMM", 20_000_000, 100}),
		snapshotOf(t, "S2", 1, at("2026-06-03", 12, 0), 100_000, held{"MMM", 10_000_000, 100}))
	s := valued(t, in, "2026-05-18", "2026-06-05", at("2026-06-24", 12, 0), nil)
	sameDays(t, "a parent that the rows from an anchor fetched inside a sale's posting window sell twice", s, map[string]string{
		"2026-05-18": "missing at S0 spin_off_parent", "2026-05-19": "missing forward S0 spin_off_parent",
		"2026-05-20..2026-06-02": "missing disagrees", "2026-06-03..2026-06-05": "missing posting_assumed",
	})
	if r := reasonOf(t, s, "2026-05-18", "spin_off_parent"); !sameReason(r, parent) {
		t.Errorf("a parent that the rows from an anchor fetched inside a sale's posting window sell twice: the reason is\n%+v, want\n%+v", r, parent)
	}

	// S0, fetched at 16:05 on 2026-05-18, holds cash only, and S1, fetched
	// at 16:05 on 2026-06-10, the 20 MMM bought on a day that no carrier
	// covers, whose row the store lacks, and the 2.5 SOLV spun off them.
	in = basisInput([]history.ValRow{spin}, nil, map[string]*history.ValPrices{"MMM": flatRead(t, 100), "SOLV": flatRead(t, 20)},
		snapshotOf(t, "S0", 1, at("2026-05-18", 16, 5), 200_000),
		snapshotOf(t, "S1", 1, at("2026-06-10", 16, 5), 0, held{"MMM", 20_000_000, 100}, held{"SOLV", 2_500_000, 20}))
	in.Coverage = nil
	covering(in, "api", dayRun{"2026-05-01", "2026-05-25"}, dayRun{"2026-05-29", "2026-06-30"})
	s = valued(t, in, "2026-05-18", "2026-06-15", at("2026-06-24", 12, 0), nil)
	sameDays(t, "a parent that the rows from the anchor before the spin-off give none of", s, map[string]string{
		"2026-05-18": "exact at S0", "2026-05-19..2026-05-25": "rebuilt forward S0 one_sided", "2026-05-26..2026-05-27": "missing not_whole",
		"2026-05-28..2026-06-04": "missing back S1 spin_off_parent", "2026-06-05..2026-06-09": "missing back S1 spin_off_window",
		"2026-06-10": "missing at S1 spin_off_window", "2026-06-11..2026-06-14": "missing forward S1 spin_off_window",
		"2026-06-15": "rebuilt forward S1 one_sided",
	})
	if r := reasonOf(t, s, "2026-05-28", "spin_off_parent"); !sameReason(r, parent) {
		t.Errorf("a parent that the rows from the anchor before the spin-off give none of: the reason is\n%+v, want\n%+v", r, parent)
	}

	// S0, fetched at 16:05 on 2026-05-18, holds 20 MMM, sold on 2026-05-20
	// and bought again on a day that no carrier covers, whose row the store
	// lacks; C1.3 sells them on 2026-06-10, by noon, when S1 holds the
	// 2,000.00 that they fetched and the 2.5 SOLV spun off them.
	sold := apiRow("T1", "2026-05-20", at("2026-05-20", 10, 0), 200_000, history.ValMove{Instrument: "MMM", Micros: new(int64(-20_000_000))})
	resold := fileRow("C1.3", "2026-06-10", "2026-06-10", 200_000, history.ValMove{Instrument: "MMM", Micros: new(int64(-20_000_000))})
	resold.Kind, resold.Category = "Sell", "sell"
	in = basisInput([]history.ValRow{sold, spin, resold}, nil, map[string]*history.ValPrices{"MMM": flatRead(t, 100), "SOLV": flatRead(t, 20)},
		snapshotOf(t, "S0", 1, at("2026-05-18", 16, 5), 0, held{"MMM", 20_000_000, 100}),
		snapshotOf(t, "S1", 1, at("2026-06-10", 12, 0), 200_000, held{"SOLV", 2_500_000, 20}))
	in.Coverage = nil
	covering(in, "api", dayRun{"2026-05-01", "2026-05-25"}, dayRun{"2026-05-29", "2026-06-30"})
	s = valued(t, in, "2026-05-18", "2026-06-15", at("2026-06-24", 12, 0), nil)
	sameDays(t, "a parent that the rows from the anchor after the spin-off give none of, as of a sale that they take as posted after it", s, map[string]string{
		"2026-05-18": "missing at S0 spin_off_parent", "2026-05-19": "missing forward S0 spin_off_parent",
		"2026-05-20..2026-05-25": "rebuilt forward S0 one_sided", "2026-05-26..2026-06-09": "missing not_whole posting_assumed",
		"2026-06-10..2026-06-15": "missing posting_assumed",
	})
	if r := reasonOf(t, s, "2026-05-18", "spin_off_parent"); !sameReason(r, parent) {
		t.Errorf("a parent that the rows from the anchor after the spin-off give none of: the reason is\n%+v, want\n%+v", r, parent)
	}

	// S0, fetched at 16:05 on 2026-05-18, holds 20 MMM, and C1.2 sells 10 of
	// them on 2026-05-28, which another export gives as 20, flagged
	// restated_quantity; no anchor comes after the spin-off.
	restatedSale := fileRow("C1.2", "2026-05-28", "2026-05-28", 100_000, history.ValMove{Instrument: "MMM", Micros: new(int64(-20_000_000))})
	restatedSale.Kind, restatedSale.Category, restatedSale.Flags = "Sell", "sell", []string{"restated_quantity"}
	in = basisInput([]history.ValRow{restatedSale, spin}, nil, map[string]*history.ValPrices{"MMM": flatRead(t, 100), "SOLV": flatRead(t, 20)},
		snapshotOf(t, "S0", 1, at("2026-05-18", 16, 5), 0, held{"MMM", 20_000_000, 100}))
	s = valued(t, in, "2026-05-18", "2026-06-04", at("2026-06-24", 12, 0), nil)
	sameDays(t, "a parent that the rows give none of by a sale whose quantity may be restated", s, map[string]string{
		"2026-05-18": "missing at S0 spin_off_parent", "2026-05-19..2026-05-27": "missing forward S0 spin_off_parent",
		"2026-05-28..2026-06-04": "missing forward S0 quantity_basis_unknown",
	})
	if r := reasonOf(t, s, "2026-05-18", "spin_off_parent"); !sameReason(r, parent) {
		t.Errorf("a parent that the rows give none of by a sale whose quantity may be restated: the reason is\n%+v, want\n%+v", r, parent)
	}
}

// A counted row whose quantity another export gives otherwise
// (restated_quantity) may be on the basis of a split after its day (D23); a
// History row linked to an API row never counts, so that the API row's
// quantity is the one used. Its own price settles it, when it checks
// against its day's close times B: a buy of 10 shares at 200.00 of closes
// of 200.00. So does a money market fund's unit, against which a buy of it
// at 1.00 checks as against a close, and a stretch over it whose snapshots
// agree. Else the days whose holdings it enters by their path are not
// priced (quantity_basis_unknown): of a buy without a price, the days
// before it, by the path back from an anchor after it.
func TestRestatedQuantity(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	buy := func(price float64) history.ValRow {
		m := vtiMove(10_000_000)
		if price > 0 {
			m.Price = new(price)
		}
		x := fileRow("C1.1", "2026-06-03", "2026-06-03", -200000, m)
		x.Flags = []string{"restated_quantity"}
		return x
	}
	s0 := snapshotOf(t, "S0", 1, at("2026-05-20", 16, 5), 0, held{"VTI", 100_000_000, 200})
	s1 := snapshotOf(t, "S1", 1, at("2026-06-16", 16, 5), -200000, held{"VTI", 110_000_000, 200})
	// VTI as a money market fund, which S1 holds as a MUTUAL_FUND worth its
	// quantity, bought at 1.00.
	fund := buy(1)
	fund.AmountCents = new(int64(-1000))
	fundS1 := typed(snapshotOf(t, "S1", 1, at("2026-06-16", 16, 5), -1000, held{"VTI", 110_000_000, 1}), "VTI", mutualFund)
	for _, c := range []struct {
		what      string
		row       history.ValRow
		snapshots []history.ValSnapshot
		want      map[string]string
	}{
		{
			what: "a row whose own price checks", row: buy(200), snapshots: []history.ValSnapshot{s1},
			want: map[string]string{"2026-05-20..2026-06-15": "rebuilt back S1 one_sided", "2026-06-16": "exact at S1"},
		},
		{
			what: "a row of a money market fund whose unit checks its own price", row: fund, snapshots: []history.ValSnapshot{fundS1},
			want: map[string]string{"2026-05-20..2026-06-15": "rebuilt back S1 one_sided", "2026-06-16": "exact at S1"},
		},
		{
			what: "a row without a price", row: buy(0), snapshots: []history.ValSnapshot{s1},
			want: map[string]string{
				"2026-05-20..2026-06-02": "missing back S1 quantity_basis_unknown", "2026-06-03..2026-06-15": "rebuilt back S1 one_sided",
				"2026-06-16": "exact at S1",
			},
		},
		{
			what: "a row without a price, inside a stretch whose snapshots agree", row: buy(0), snapshots: []history.ValSnapshot{s0, s1},
			want: map[string]string{"2026-05-20": "exact at S0", "2026-05-21..2026-06-15": "rebuilt forward S0", "2026-06-16": "exact at S1"},
		},
	} {
		in := basisInput([]history.ValRow{c.row}, nil, map[string]*history.ValPrices{"VTI": flatRead(t, 200)}, c.snapshots...)
		s := valued(t, in, "2026-05-20", "2026-06-16", at("2026-06-24", 12, 0), nil)
		sameDays(t, c.what, s, c.want)
	}
	in := basisInput([]history.ValRow{buy(0)}, nil, map[string]*history.ValPrices{"VTI": flatRead(t, 200)}, s1)
	s := valued(t, in, "2026-05-20", "2026-06-16", at("2026-06-24", 12, 0), nil)
	want := Reason{
		Code: "quantity_basis_unknown", IDs: []string{"VTI"}, Refs: []string{"C1.1"},
		Text: "C1.1 is flagged restated_quantity: its quantity may be on the basis of a split after its day, as another export restates it, " +
			"and neither its own price nor a stretch whose snapshots agree shows that it is on its day's",
	}
	if r := reasonOf(t, s, "2026-06-02", "quantity_basis_unknown"); !sameReason(r, want) {
		t.Errorf("a row without a price: the reason is\n%+v, want\n%+v", r, want)
	}
}

// A row whose quantity may be restated leaves what the days that it enters
// by their path hold of its instrument unknown, even when the path holds
// none of it (D23): of an anchor that holds 20 shares, a History sale of 20
// at 100.00, of closes of 200.00, which its own price does not settle, may
// be a sale of 10 at 200.00 that a later split of 2 for 1 restates, so that
// the days from it on, by the path forward from the anchor, holding no
// VTI, are missing, quantity_basis_unknown, and not worth the cash alone,
// and the days before it, whose closes its price, half of them, checks
// against (D26), basis_mismatch. A sale of 20 at 200.00, which its price
// settles, leaves them all rebuilt. So it is of an instrument whose close
// cannot check the row's price: a stock that the store holds no read of,
// whose days before the sale are missing too, no_price_read, or a fund
// whose closes the anchor's mark of 201.00 does not verify, whose days
// before it are fund_unverified. The sale's own price, being in doubt,
// takes no part in a fund's verification: a fund that the anchor's mark of
// 200.00 verifies takes its closes, which a stock's check then holds to the
// sale's price, and which settle a sale at 200.00 and not one at 100.00. A
// money market fund, which the anchor values at its quantity, takes its
// unit, which checks a sale at 1.00 as a close would, so that every day is
// rebuilt; but not one of no price, whose days from it on are missing.
func TestRestatedToNone(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	for _, c := range []struct {
		what string
		// price is the sale's, 0 for none, and mark the anchor's.
		price, mark  float64
		unread       bool
		asset        string
		before, want string
	}{
		{"its price unsettled", 100, 200, false, "EQUITY", "missing forward S0 basis_mismatch", "missing forward S0 quantity_basis_unknown"},
		{"its price settled", 200, 200, false, "EQUITY", "rebuilt forward S0 one_sided", "rebuilt forward S0 one_sided"},
		{"of a stock of no read", 200, 200, true, "EQUITY", "missing forward S0 no_price_read", "missing forward S0 quantity_basis_unknown"},
		{
			"of a fund that the anchor verifies, its price unsettled", 100, 200, false, mutualFund, "missing forward S0 basis_mismatch",
			"missing forward S0 quantity_basis_unknown",
		},
		{
			"of a fund that the anchor verifies, its price settled", 200, 200, false, mutualFund, "rebuilt forward S0 one_sided",
			"rebuilt forward S0 one_sided",
		},
		{"of a fund that nothing verifies", 200, 201, false, mutualFund, "missing forward S0 fund_unverified", "missing forward S0 quantity_basis_unknown"},
		{"of a money market fund, at 1.00", 1, 1, false, mutualFund, "rebuilt forward S0 one_sided", "rebuilt forward S0 one_sided"},
		{
			"of a money market fund, of no price", 0, 1, false, mutualFund, "rebuilt forward S0 one_sided",
			"missing forward S0 quantity_basis_unknown",
		},
	} {
		m := history.ValMove{Instrument: "VTI", Micros: new(int64(-20_000_000))}
		cents := int64(2000 * c.mark)
		if c.price > 0 {
			m.Price, cents = new(c.price), int64(2000*c.price)
		}
		x := fileRow("C1.1", "2026-06-03", "2026-06-03", cents, m)
		x.Kind, x.Category, x.Flags = "Sell", "sell", []string{"restated_quantity"}
		in := basisInput([]history.ValRow{x}, nil, map[string]*history.ValPrices{"VTI": flatRead(t, 200)},
			typed(snapshotOf(t, "S0", 1, at("2026-05-20", 16, 5), 0, held{"VTI", 20_000_000, c.mark}), "VTI", c.asset))
		in.Instruments["VTI"] = history.ValInstrument{ID: "VTI", Kind: "stock", Symbol: "VTI", AssetType: c.asset, Multiplier: 1}
		if c.unread {
			delete(in.Prices, "VTI")
		}
		s := valued(t, in, "2026-06-01", "2026-06-05", at("2026-06-24", 12, 0), nil)
		sameDays(t, "a sale of every share, restated, "+c.what, s, map[string]string{"2026-06-01..2026-06-02": c.before, "2026-06-03..2026-06-05": c.want})
	}
}
