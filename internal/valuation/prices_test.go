package valuation

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// readOf returns a ticker's daily prices as the store reads them: of one
// read, the ref, that asked for the days from first to last and that
// Schwab answered at answered, the candles of closes, by session, each
// stamped at midnight in Chicago, 01:00 New York, on its session's day.
func readOf(t *testing.T, ref string, first, last nytime.Date, answered time.Time, closes map[nytime.Date]float64) *history.ValPrices {
	t.Helper()
	r := history.ValPriceRead{
		Ref: ref, First: first, Last: last, SentAt: answered.Add(-time.Second).UTC(), AnsweredAt: answered.UTC(),
		Outcome: "answered", Candles: len(closes),
	}
	v := &history.ValPrices{Basis: r, Reads: []history.ValPriceRead{r}}
	for _, d := range slices.Sorted(maps.Keys(closes)) {
		c := closes[d]
		v.Bars = append(v.Bars, history.PriceBar{Day: d, Open: c, High: c, Low: c, Close: c, Volume: 1_000_000, Stamp: nyAt(t, d, 1, 0).UnixMilli()})
	}
	return v
}

// pricedInput returns an input of rows and snapshots, as inputOf gives it,
// that api covers from 2026-04-27 to 2026-05-20, of instruments and the
// reads of prices of prices.
func pricedInput(rows []history.ValRow, instruments map[string]history.ValInstrument, prices map[string]*history.ValPrices,
	snapshots ...history.ValSnapshot,
) *history.ValuationInput {
	in := covering(inputOf(rows, nil, snapshots...), "api", dayRun{"2026-04-27", "2026-05-20"})
	in.Instruments, in.Prices = instruments, prices
	if in.Prices == nil {
		in.Prices = map[string]*history.ValPrices{}
	}
	return in
}

// worth writes an amount of cents as dollars, or "nothing" when there is
// none.
func worth(cents *int64) string {
	if cents == nil {
		return "nothing"
	}
	return formatCents(*cents)
}

// typed returns v with the asset type of its positions of the instrument
// id set to asset.
func typed(v history.ValSnapshot, id, asset string) history.ValSnapshot {
	v.Positions = slices.Clone(v.Positions)
	for i := range v.Positions {
		if v.Positions[i].Instrument == id {
			v.Positions[i].AssetType = asset
		}
	}
	return v
}

// The prices step prices each holding by an observation of its day (D25),
// and never carries one. VTI takes the close of the day's last session, so
// that a weekend takes Friday's; a session that its read asked for and
// served no candle of, as of a halt, leaves its days unpriced, no_candle,
// with no close of another session; but a day that an anchor holding VTI
// stands for takes the anchor's mark, its market value over its quantity.
// An option takes its anchor's mark, per contract with the multiplier in
// it, so that the one contract left after a buy to close posted after the
// fetch is worth the mark once, and it is unpriced on the days between. A
// money market fund takes a unit, 1, on every day.
//
// A security known by its CUSIP alone that its anchor values at 0 is
// missing on that anchor's day, zero_mark, and unpriced on the others; so
// is one that a long position values below 0, unpriced on its anchor's day
// too, even at -0.004, which is 0 to the cent, the reason saying what
// Schwab sent. One valued at 0.004, above 0 as Schwab sent it though 0 to
// the cent, takes its mark, so that its anchor's day is exact and worth
// its cash, the holding worth Schwab's value of it, 0. A stock whose
// symbol is no ticker takes its anchor's mark, as a CUSIP does. A fund
// that is no money market fund takes its anchor's mark, never the closes
// of its read, until they are verified (fund_unverified), whether its
// security or only a position of it says MUTUAL_FUND: here its anchor's
// mark, 80.50, is more than half a cent a share from its read's close of
// 80, which leaves them not verified, as its reason says; a fund of no
// read is named so too. A money market fund is one that some admitted
// anchor holds as a MUTUAL_FUND, though another does not, every admitted
// anchor values at its quantity within a cent, though one is a cent off and
// a refused snapshot 2 cents, and every counted row giving a price trades
// at 1.00; it is not when an anchor values it 2 cents off, as 1000.019 for
// 1000 is once rounded to the cent, a row trades it at 1.01, or no anchor
// holds it as a MUTUAL_FUND, each named. An anchor of another account that
// holds it as a MUTUAL_FUND makes it one in an account whose anchors hold
// it as an EQUITY, its unit from that anchor; once Schwab's answer of that
// anchor is refused, no admitted anchor does, and it is not.
func TestPrices(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	now := at("2026-05-11", 12, 0)
	const opt = "XYZ260619P00045000"
	instruments := map[string]history.ValInstrument{
		"VTI":   {ID: "VTI", Kind: "stock", Symbol: "VTI", AssetType: "COLLECTIVE_INVESTMENT", Multiplier: 1},
		"SWVXX": {ID: "SWVXX", Kind: "stock", Symbol: "SWVXX", AssetType: mutualFund, Multiplier: 1},
		opt:     {ID: opt, Kind: "option", Symbol: "XYZ   260619P00045000", Multiplier: 100},
	}
	vti := readOf(t, "P1", "2026-04-27", "2026-05-08", at("2026-05-09", 7, 0), map[nytime.Date]float64{
		"2026-05-04": 249, "2026-05-05": 250, "2026-05-08": 253,
	})
	rows := []history.ValRow{
		apiRow("T1", "2026-05-04", at("2026-05-04", 10, 0), -10000, history.ValMove{Instrument: "SWVXX", Micros: new(int64(100_000_000)), Price: new(1.0)}),
		apiRow("T2", "2026-05-05", at("2026-05-05", 17, 0), -15500, history.ValMove{Instrument: opt, Micros: new(int64(1_000_000)), Price: new(1.55)}),
	}
	shot := func(ref string, d nytime.Date, cash int64, vtiPrice float64, contracts int64, mark float64) history.ValSnapshot {
		v := snapshotOf(t, ref, 1, at(d, 16, 5), cash, held{"VTI", 10_000_000, vtiPrice}, held{opt, contracts, mark}, held{"SWVXX", 1_000_000_000, 1})
		return typed(typed(v, "SWVXX", mutualFund), opt, "OPTION")
	}
	s1 := shot("S1", "2026-05-05", 100000, 250, -2_000_000, 155)
	s2 := shot("S2", "2026-05-07", 84500, 252, -1_000_000, 160)
	s3 := shot("S3", "2026-05-08", 84500, 253.5, -1_000_000, 158)
	in := pricedInput(rows, instruments, map[string]*history.ValPrices{"VTI": vti}, s1, s2, s3)
	s := valued(t, in, "2026-05-04", "2026-05-10", now, nil)
	sameDays(t, "an option, a halt and a money market fund", s, map[string]string{
		"2026-05-04":             "missing back S1 unpriced",
		"2026-05-05":             "exact at S1",
		"2026-05-06":             "missing forward S1 no_candle unpriced",
		"2026-05-07":             "exact at S2",
		"2026-05-08..2026-05-10": "exact at S3",
	})
	for d, cents := range map[nytime.Date]int64{"2026-05-05": 419000, "2026-05-07": 420500, "2026-05-08": 421700, "2026-05-10": 421700} {
		if day := dayOf(t, s, d); day.Cents == nil || *day.Cents != cents {
			t.Errorf("%s is worth %v, want %d cents", d, day.Cents, cents)
		}
	}
	if day := dayOf(t, s, "2026-05-04"); day.KnownCents == nil || *day.KnownCents != 449000 {
		t.Errorf("2026-05-04 has %v known, want 4,490.00: its cash, VTI at 249 and SWVXX at 1", day.KnownCents)
	}
	prices := func(d nytime.Date) map[string]*Price {
		out := map[string]*Price{}
		for _, h := range dayOf(t, s, d).Holdings {
			out[h.ID] = h.Price
		}
		return out
	}
	for d, want := range map[nytime.Date]map[string]*Price{
		"2026-05-05": {
			"VTI":   {Source: "close", Session: "2026-05-05", PerUnit: 250, From: "P1"},
			opt:     {Source: "mark", Session: "2026-05-05", PerUnit: 155, From: "S1"},
			"SWVXX": {Source: "unit", Session: "2026-05-05", PerUnit: 1, From: "S1"},
		},
		"2026-05-06": {"VTI": nil, opt: nil, "SWVXX": {Source: "unit", Session: "2026-05-06", PerUnit: 1, From: "S1"}},
		"2026-05-07": {
			"VTI":   {Source: "mark", Session: "2026-05-07", PerUnit: 252, From: "S2"},
			opt:     {Source: "mark", Session: "2026-05-07", PerUnit: 160, From: "S2"},
			"SWVXX": {Source: "unit", Session: "2026-05-07", PerUnit: 1, From: "S1"},
		},
		"2026-05-10": {
			"VTI":   {Source: "close", Session: "2026-05-08", PerUnit: 253, From: "P1"},
			opt:     {Source: "mark", Session: "2026-05-08", PerUnit: 158, From: "S3"},
			"SWVXX": {Source: "unit", Session: "2026-05-08", PerUnit: 1, From: "S1"},
		},
	} {
		if got := prices(d); !reflect.DeepEqual(got, want) {
			t.Errorf("%s's prices are %+v, want %+v", d, got, want)
		}
	}
	if h := dayOf(t, s, "2026-05-05").Holdings[2]; h.ID != opt || h.Micros != -1_000_000 || *h.Cents != -15500 {
		t.Errorf("2026-05-05's option is %+v, want one contract short, worth -155.00 at its mark of 155 a contract", h)
	}
	if r := reasonOf(t, s, "2026-05-06", "no_candle"); !reflect.DeepEqual(r.IDs, []string{"VTI"}) || !reflect.DeepEqual(r.Refs, []string{"P1"}) ||
		r.Text != "P1 asked for VTI's session of 2026-05-06 and served no candle of it, as of a halt, and no other session's close stands for it" {
		t.Errorf("2026-05-06's no_candle is %+v", r)
	}
	if r := reasonOf(t, s, "2026-05-06", "unpriced"); r.Text != opt+" is an option, which no read of daily prices serves: an anchor's mark prices it, on the days that the anchor stands for" {
		t.Errorf("2026-05-06's unpriced is %+v", r)
	}

	const cusip = "00507V109"
	for _, c := range []struct {
		what  string
		price float64 // what S1 values a unit at, to the cent
		value float64 // what S1 values its 5 at, when not 5 times price
		code  string  // "" when its mark prices it
		text  string
	}{
		{what: "a mark of 0", price: 0, code: "zero_mark", text: "S1 values its 5 of " + cusip + " at 0, which is no price"},
		{
			what: "a long position valued below 0", price: -0.2, code: "unpriced",
			text: "S1 values its 5 of " + cusip + " at -1.00, whose sign is not the quantity's, which is no price",
		},
		{
			what: "a long position valued below 0, at 0 to the cent", price: -0.0008, value: -0.004, code: "unpriced",
			text: "S1 values its 5 of " + cusip + " at -0.004, whose sign is not the quantity's, which is no price",
		},
		{what: "a mark above 0, at 0 to the cent", price: 0.0008, value: 0.004},
	} {
		v := snapshotOf(t, "S1", 1, at("2026-05-05", 16, 5), 100000, held{cusip, 5_000_000, c.price})
		if c.value != 0 {
			v.Positions[0].MarketValue = new(c.value)
		}
		in = pricedInput(nil, map[string]history.ValInstrument{cusip: {ID: cusip, Kind: "cusip", Symbol: cusip}}, nil, v)
		s = valued(t, in, "2026-05-04", "2026-05-06", now, nil)
		day := dayOf(t, s, "2026-05-05")
		if c.code == "" {
			sameDays(t, c.what, s, map[string]string{
				"2026-05-04": "missing back S1 unpriced",
				"2026-05-05": "exact at S1",
				"2026-05-06": "missing forward S1 unpriced",
			})
			if h := day.Holdings[0]; !sameCents(day.Cents, new(int64(100000))) || !sameCents(h.Cents, new(int64(0))) || !sameCents(h.SchwabCents, h.Cents) ||
				!reflect.DeepEqual(h.Price, &Price{Source: "mark", Session: "2026-05-05", PerUnit: 0, From: "S1"}) {
				t.Errorf("%s: 2026-05-05 is worth %s, its holding %+v; want 1,000.00, its cash, the holding worth 0 as Schwab's value is, at its mark", c.what, worth(day.Cents), h)
			}
			continue
		}
		sameDays(t, c.what, s, map[string]string{
			"2026-05-04": "missing back S1 unpriced",
			"2026-05-05": "missing at S1 " + c.code,
			"2026-05-06": "missing forward S1 unpriced",
		})
		if r := reasonOf(t, s, "2026-05-05", c.code); !sameReason(r, Reason{Code: c.code, IDs: []string{cusip}, Refs: []string{"S1"}, Text: c.text}) ||
			!sameCents(day.KnownCents, new(int64(100000))) {
			t.Errorf("%s: 2026-05-05 is %+v, want missing %s with its cash known", c.what, day, c.code)
		}
	}

	in = pricedInput(nil, map[string]history.ValInstrument{"ABCDEFGH": {ID: "ABCDEFGH", Kind: "stock", Symbol: "ABCDEFGH"}}, nil,
		snapshotOf(t, "S1", 1, at("2026-05-05", 16, 5), 0, held{"ABCDEFGH", 10_000_000, 12.5}))
	s = valued(t, in, "2026-05-04", "2026-05-06", now, nil)
	sameDays(t, "a stock whose symbol is no ticker", s, map[string]string{
		"2026-05-04": "missing back S1 unpriced",
		"2026-05-05": "exact at S1",
		"2026-05-06": "missing forward S1 unpriced",
	})
	if r := reasonOf(t, s, "2026-05-06", "unpriced"); r.Text != "ABCDEFGH is a stock whose symbol is no ticker, which no read of daily prices serves: "+
		"an anchor's mark prices it, on the days that the anchor stands for" || !sameCents(dayOf(t, s, "2026-05-05").Cents, new(int64(12500))) {
		t.Errorf("a stock whose symbol is no ticker: 2026-05-06's unpriced is %+v, and 2026-05-05 is worth %s, want 125.00", r, worth(dayOf(t, s, "2026-05-05").Cents))
	}

	// asset is the asset type of SWPPX itself, as the store knows it.
	for _, asset := range []string{mutualFund, ""} {
		in = pricedInput(nil, map[string]history.ValInstrument{"SWPPX": {ID: "SWPPX", Kind: "stock", Symbol: "SWPPX", AssetType: asset}},
			map[string]*history.ValPrices{"SWPPX": readOf(t, "P1", "2026-04-27", "2026-05-08", at("2026-05-09", 7, 0), map[nytime.Date]float64{
				"2026-05-04": 80, "2026-05-05": 80, "2026-05-06": 80,
			})},
			typed(snapshotOf(t, "S1", 1, at("2026-05-05", 16, 5), 0, held{"SWPPX", 10_000_000, 80.5}), "SWPPX", mutualFund))
		s = valued(t, in, "2026-05-04", "2026-05-06", now, nil)
		what := "a fund, " + cmp.Or(asset, "a MUTUAL_FUND by its position alone")
		sameDays(t, what, s, map[string]string{
			"2026-05-04": "missing back S1 fund_unverified",
			"2026-05-05": "exact at S1",
			"2026-05-06": "missing forward S1 fund_unverified",
		})
		if d := dayOf(t, s, "2026-05-05"); *d.Cents != 80500 || d.Holdings[0].Price.Source != "mark" {
			t.Errorf("%s: 2026-05-05 is %+v, want 805.00 by its mark, not its close", what, d)
		}
		if r := reasonOf(t, s, "2026-05-06", "fund_unverified"); !reflect.DeepEqual(r.Refs, []string{"S1", "P1"}) ||
			r.Text != "SWPPX is a fund that is no money market fund, since S1 values 10 of it at 805.00, and whose closes are not verified, "+
				"since S1's mark of SWPPX, 80.50 a share, its market value of 805.00 over its 10, is more than half a cent a share "+
				"from P1's close of 2026-05-05, 80.00, times its basis, 1/1: an anchor's mark prices it, on the days that the anchor stands for" {
			t.Errorf("%s: 2026-05-06's fund_unverified is %+v", what, r)
		}
	}

	for _, c := range []struct {
		what     string
		price    float64 // what S2 values a share at
		value    float64 // what S2 values its 1000 at, when not 1000 times price
		asset    string  // S2's asset type of it
		trade    float64 // T1's price
		refs     []string
		why      string // "" for a money market fund
		equityS1 bool
		refused  bool // whether S0, refused, values it at 1000.02
	}{
		{what: "valued at its quantity, traded at 1.00", price: 1, asset: mutualFund, trade: 1},
		{what: "a cent off its quantity", price: 1.00001, asset: mutualFund, trade: 1},
		{what: "a MUTUAL_FUND at one snapshot", price: 1, asset: "EQUITY", trade: 1},
		{what: "two cents off its quantity at a refused snapshot", price: 1, asset: mutualFund, trade: 1, refused: true},
		{what: "two cents off its quantity", price: 1.00002, asset: mutualFund, trade: 1, refs: []string{"S2"}, why: "S2 values 1000 of it at 1000.02"},
		{
			what: "two cents off its quantity, rounded", price: 1.00002, value: 1000.019, asset: mutualFund, trade: 1,
			refs: []string{"S2"}, why: "S2 values 1000 of it at 1000.02",
		},
		{what: "traded at 1.01", price: 1, asset: mutualFund, trade: 1.01, refs: []string{"T1"}, why: "T1 trades it at 1.01"},
		{what: "a MUTUAL_FUND at no snapshot", price: 1, asset: "EQUITY", trade: 1, why: "no snapshot that anchors an account holds it as a MUTUAL_FUND", equityS1: true},
	} {
		rows := []history.ValRow{apiRow("T1", "2026-05-04", at("2026-05-04", 10, 0), -10000, history.ValMove{Instrument: "MMF", Micros: new(int64(100_000_000)), Price: new(c.trade)})}
		s1 := snapshotOf(t, "S1", 1, at("2026-05-05", 16, 5), 0, held{"MMF", 1_000_000_000, 1})
		if !c.equityS1 {
			s1 = typed(s1, "MMF", mutualFund)
		}
		s2 := typed(snapshotOf(t, "S2", 1, at("2026-05-07", 16, 5), 0, held{"MMF", 1_000_000_000, c.price}), "MMF", c.asset)
		if c.value != 0 {
			s2.Positions[0].MarketValue = new(c.value)
		}
		snapshots := []history.ValSnapshot{s1, s2}
		if c.refused {
			s0 := typed(snapshotOf(t, "S0", 1, at("2026-05-04", 16, 5), 0, held{"MMF", 1_000_000_000, 1.00002}), "MMF", mutualFund)
			s0.LiquidationCents = nil
			snapshots = append([]history.ValSnapshot{s0}, snapshots...)
		}
		in := pricedInput(rows, map[string]history.ValInstrument{"MMF": {ID: "MMF", Kind: "stock", Symbol: "MMF", AssetType: mutualFund}}, nil, snapshots...)
		day := dayOf(t, valued(t, in, "2026-05-06", "2026-05-06", now, nil), "2026-05-06")
		if c.why == "" {
			if want := (&Price{Source: "unit", Session: "2026-05-06", PerUnit: 1, From: "S1"}); summary(day) != "rebuilt forward S1" ||
				*day.Cents != 100000 || !reflect.DeepEqual(day.Holdings[0].Price, want) {
				t.Errorf("%s: 2026-05-06 is %+v, want rebuilt at 1,000.00, priced %+v", c.what, day, want)
			}
			continue
		}
		want := Reason{
			Code: "fund_unverified", IDs: []string{"MMF"}, Refs: c.refs,
			Text: "MMF is a fund that is no money market fund, since " + c.why + ", and whose closes are not verified, " +
				"since the store holds no read of its daily prices that served candles: an anchor's mark prices it, on the days that the anchor stands for",
		}
		if summary(day) != "missing forward S1 fund_unverified" || !sameReason(day.Reasons[0], want) {
			t.Errorf("%s: 2026-05-06 is %+v, want missing %+v", c.what, day, want)
		}
	}

	for _, refused := range []bool{false, true} {
		rows := []history.ValRow{apiRow("T1", "2026-05-04", at("2026-05-04", 10, 0), -10000, history.ValMove{Instrument: "MMF", Micros: new(int64(100_000_000)), Price: new(1.0)})}
		s1 := snapshotOf(t, "S1", 1, at("2026-05-05", 16, 5), 0, held{"MMF", 1_000_000_000, 1})
		s3 := typed(snapshotOf(t, "S3", 2, at("2026-05-05", 16, 5), 0, held{"MMF", 500_000_000, 1}), "MMF", mutualFund)
		what := "a MUTUAL_FUND at another account's snapshot alone"
		if refused {
			s3.Flags, what = []string{"no_account_number"}, what+", refused"
		}
		in := pricedInput(rows, map[string]history.ValInstrument{"MMF": {ID: "MMF", Kind: "stock", Symbol: "MMF", AssetType: mutualFund}}, nil, s1, s3)
		day := dayOf(t, valued(t, in, "2026-05-06", "2026-05-06", now, nil), "2026-05-06")
		if !refused {
			if want := (&Price{Source: "unit", Session: "2026-05-06", PerUnit: 1, From: "S3"}); summary(day) != "rebuilt forward S1 one_sided" ||
				*day.Cents != 100000 || !reflect.DeepEqual(day.Holdings[0].Price, want) {
				t.Errorf("%s: 2026-05-06 is %+v, want rebuilt at 1,000.00, priced %+v", what, day, want)
			}
			continue
		}
		if summary(day) != "missing forward S1 fund_unverified" || !strings.Contains(day.Reasons[0].Text, "since no snapshot that anchors an account holds it as a MUTUAL_FUND") {
			t.Errorf("%s: 2026-05-06 is %+v, want missing fund_unverified, as no anchor holds it as a MUTUAL_FUND", what, day)
		}
	}
}

// A close is the basis read's, as it served it (D6, D7, D25). A candle
// stamped at midnight in New York, as Schwab stamps the newest on its
// session's evening, is used and noted close_provisional, as is one that
// a read answered before 06:00 New York on the next day served, and not
// one it answered at 06:00. A candle of a session that had not closed when
// the read was answered is not used, though the input hold it, nor one
// outside the days that the read asked for: their days are no_price_read.
// A day that the basis read left out (recorded absent) is no_candle, though
// an older read served it, whose figures stay as evidence only; so is one
// whose candle has a close that is no number, as the store reads a close
// it could not keep, or one of 0, and an anchor's mark prices such a day
// that the anchor stands for, as on a halt. An anchor taken at 00:05 the
// next day, as a schedule in Pacific time takes one, stands for a session
// whose close the read served, and that close, not its mark, prices it.
// The basis is the latest answered read that served candles: a read
// answered empty, or refused, after it does not take its place, and the
// days after the basis's last are no_price_read, naming it.
func TestCloses(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	week := map[nytime.Date]float64{"2026-05-04": 250, "2026-05-05": 251, "2026-05-06": 252, "2026-05-07": 253, "2026-05-08": 254}
	// days returns the days from Monday, 2026-05-04, to Sunday of an account
	// that S1, on Monday's evening, holds 10 VTI at, VTI's prices v.
	days := func(v *history.ValPrices) *Series {
		s1 := snapshotOf(t, "S1", 1, at("2026-05-04", 16, 5), 0, held{"VTI", 10_000_000, 250})
		in := pricedInput(nil, map[string]history.ValInstrument{"VTI": {ID: "VTI", Kind: "stock", Symbol: "VTI"}}, map[string]*history.ValPrices{"VTI": v}, s1)
		return valued(t, in, "2026-05-04", "2026-05-10", at("2026-05-11", 12, 0), nil)
	}
	settled := at("2026-05-09", 7, 0)

	v := readOf(t, "P1", "2026-04-27", "2026-05-08", settled, week)
	v.Bars[2].Stamp = at("2026-05-06", 0, 0).UnixMilli()
	s := days(v)
	sameDays(t, "a candle stamped at midnight", s, map[string]string{
		"2026-05-04":             "exact at S1",
		"2026-05-05":             "rebuilt forward S1 one_sided",
		"2026-05-06":             "rebuilt forward S1 one_sided close_provisional",
		"2026-05-07..2026-05-10": "rebuilt forward S1 one_sided",
	})
	if r := reasonOf(t, s, "2026-05-06", "close_provisional"); !reflect.DeepEqual(r.IDs, []string{"VTI"}) || !reflect.DeepEqual(r.Refs, []string{"P1"}) ||
		r.Text != "VTI's close of 2026-05-06, as P1 served it, may yet change: P1 was answered before Schwab settled the candle, "+
			"which it does by 06:00 New York the next day; schwabtx prices -symbols VTI reads it again" {
		t.Errorf("a candle stamped at midnight: 2026-05-06's close_provisional is %+v", r)
	}
	if d := dayOf(t, s, "2026-05-06"); *d.Cents != 252000 {
		t.Errorf("a candle stamped at midnight: 2026-05-06 is worth %d cents, want 2,520.00", *d.Cents)
	}
	sameDays(t, "a read answered at 05:59 the next day", days(readOf(t, "P1", "2026-04-27", "2026-05-08", at("2026-05-09", 5, 59), week)), map[string]string{
		"2026-05-04":             "exact at S1",
		"2026-05-05..2026-05-07": "rebuilt forward S1 one_sided",
		"2026-05-08..2026-05-10": "rebuilt forward S1 one_sided close_provisional",
	})
	sameDays(t, "a read answered at 06:00 the next day", days(readOf(t, "P1", "2026-04-27", "2026-05-08", at("2026-05-09", 6, 0), week)), map[string]string{
		"2026-05-04":             "exact at S1",
		"2026-05-05..2026-05-10": "rebuilt forward S1 one_sided",
	})

	sameDays(t, "a candle of a session not closed when the read was answered",
		days(readOf(t, "P1", "2026-04-27", "2026-05-08", at("2026-05-08", 15, 0), week)), map[string]string{
			"2026-05-04":             "exact at S1",
			"2026-05-05..2026-05-07": "rebuilt forward S1 one_sided",
			"2026-05-08..2026-05-10": "missing forward S1 no_price_read",
		})
	s = days(readOf(t, "P1", "2026-05-04", "2026-05-07", settled, week))
	sameDays(t, "candles outside the days asked for", s, map[string]string{
		"2026-05-04":             "exact at S1",
		"2026-05-05..2026-05-07": "rebuilt forward S1 one_sided",
		"2026-05-08..2026-05-10": "missing forward S1 no_price_read",
	})
	if r := reasonOf(t, s, "2026-05-09", "no_price_read"); !reflect.DeepEqual(r.Refs, []string{"P1"}) ||
		r.Text != "P1, the latest read of VTI's daily prices that served candles, asked for 2026-05-04 to 2026-05-07 and was answered at 2026-05-09 07:00 EDT, "+
			"so that it holds no close of a session outside those days or after then: schwabtx prices -symbols VTI, with -from DAY for a day before 2026-05-04" {
		t.Errorf("candles outside the days asked for: 2026-05-09's no_price_read is %+v", r)
	}

	older := readOf(t, "P1", "2026-04-27", "2026-05-08", at("2026-05-08", 18, 0), week)
	v = readOf(t, "P2", "2026-04-27", "2026-05-08", settled, week)
	v.Bars = slices.Delete(v.Bars, 2, 3)
	v.Reads = append(older.Reads, v.Reads...)
	v.Revisions = []history.ValBarRevision{{PriceBar: older.Bars[2], Read: "P1", AnsweredAt: older.Basis.AnsweredAt}}
	s = days(v)
	sameDays(t, "a day the basis read left out", s, map[string]string{
		"2026-05-04":             "exact at S1",
		"2026-05-05":             "rebuilt forward S1 one_sided",
		"2026-05-06":             "missing forward S1 no_candle",
		"2026-05-07..2026-05-10": "rebuilt forward S1 one_sided",
	})
	if r := reasonOf(t, s, "2026-05-06", "no_candle"); !reflect.DeepEqual(r.Refs, []string{"P2"}) {
		t.Errorf("a day the basis read left out: 2026-05-06's no_candle names %v, want P2", r.Refs)
	}

	// S2, on Thursday's evening, holds VTI at 253.5 a share, and P1 served
	// Tuesday's close as no number and Thursday's as 0.
	v = readOf(t, "P1", "2026-04-27", "2026-05-08", settled, week)
	v.Bars[1].Close, v.Bars[3].Close = math.NaN(), 0
	in := pricedInput(nil, map[string]history.ValInstrument{"VTI": {ID: "VTI", Kind: "stock", Symbol: "VTI"}}, map[string]*history.ValPrices{"VTI": v},
		snapshotOf(t, "S1", 1, at("2026-05-04", 16, 5), 0, held{"VTI", 10_000_000, 250}),
		snapshotOf(t, "S2", 1, at("2026-05-07", 16, 5), 0, held{"VTI", 10_000_000, 253.5}))
	s = valued(t, in, "2026-05-04", "2026-05-10", at("2026-05-11", 12, 0), nil)
	sameDays(t, "closes that are no number and 0", s, map[string]string{
		"2026-05-04":             "exact at S1",
		"2026-05-05":             "missing forward S1 no_candle",
		"2026-05-06":             "rebuilt forward S1",
		"2026-05-07":             "exact at S2",
		"2026-05-08..2026-05-10": "rebuilt forward S2 one_sided",
	})
	if r := reasonOf(t, s, "2026-05-05", "no_candle"); !sameReason(r, Reason{
		Code: "no_candle", IDs: []string{"VTI"}, Refs: []string{"P1"},
		Text: "P1 served a candle of VTI's session of 2026-05-05 without a close above 0, and no other session's close stands for it",
	}) {
		t.Errorf("closes that are no number and 0: 2026-05-05's no_candle is %+v", r)
	}
	if d := dayOf(t, s, "2026-05-07"); !sameCents(d.Cents, new(int64(253500))) || d.Holdings[0].Price == nil || d.Holdings[0].Price.Source != "mark" {
		t.Errorf("closes that are no number and 0: 2026-05-07 is %+v, want 2,535.00 by S2's mark", d)
	}

	in = pricedInput(nil, map[string]history.ValInstrument{"VTI": {ID: "VTI", Kind: "stock", Symbol: "VTI"}},
		map[string]*history.ValPrices{"VTI": readOf(t, "P1", "2026-04-27", "2026-05-08", settled, week)},
		snapshotOf(t, "S1", 1, at("2026-05-05", 0, 5), 0, held{"VTI", 10_000_000, 249.9}))
	d := dayOf(t, valued(t, in, "2026-05-04", "2026-05-04", at("2026-05-11", 12, 0), nil), "2026-05-04")
	if p := d.Holdings[0].Price; summary(d) != "exact at S1" || *d.Cents != 250000 || p.Source != "close" || p.From != "P1" {
		t.Errorf("an anchor taken at 00:05 the next day: 2026-05-04 is %s, worth %s, priced %+v; want exact at 2,500.00, P1's close", summary(d), worth(d.Cents), p)
	}

	v = readOf(t, "P1", "2026-04-27", "2026-05-06", at("2026-05-07", 7, 0), map[nytime.Date]float64{"2026-05-04": 250, "2026-05-05": 251, "2026-05-06": 252})
	v.Reads = append(v.Reads,
		history.ValPriceRead{Ref: "P2", First: "2026-04-27", Last: "2026-05-08", SentAt: settled, AnsweredAt: settled, Outcome: "answered", Empty: true},
		history.ValPriceRead{Ref: "P3", First: "2026-04-27", Last: "2026-05-08", SentAt: settled.Add(time.Hour), AnsweredAt: settled.Add(time.Hour), Outcome: "refused", HTTPStatus: 400},
	)
	s = days(v)
	sameDays(t, "a read answered empty and one refused after the basis", s, map[string]string{
		"2026-05-04":             "exact at S1",
		"2026-05-05..2026-05-06": "rebuilt forward S1 one_sided",
		"2026-05-07..2026-05-10": "missing forward S1 no_price_read",
	})
	if p := dayOf(t, s, "2026-05-06").Holdings[0].Price; p == nil || p.From != "P1" || p.PerUnit != 252 {
		t.Errorf("a read answered empty and one refused after the basis: 2026-05-06 is priced %+v, want P1's close of 252", p)
	}
	if r := reasonOf(t, s, "2026-05-07", "no_price_read"); !reflect.DeepEqual(r.Refs, []string{"P1"}) || !strings.HasPrefix(r.Text, "P1, the latest read of VTI's daily prices that served candles, asked for 2026-04-27 to 2026-05-06 and") {
		t.Errorf("a read answered empty and one refused after the basis: 2026-05-07's no_price_read is %+v", r)
	}

	v = &history.ValPrices{Reads: []history.ValPriceRead{{Ref: "P3", First: "2026-04-27", Last: "2026-05-08", SentAt: settled, AnsweredAt: settled, Outcome: "refused", HTTPStatus: 400}}}
	s = days(v)
	sameDays(t, "no read that served candles", s, map[string]string{
		"2026-05-04":             "missing at S1 no_price_read",
		"2026-05-05..2026-05-10": "missing forward S1 no_price_read",
	})
	if r := reasonOf(t, s, "2026-05-04", "no_price_read"); !sameReason(r, Reason{
		Code: "no_price_read", IDs: []string{"VTI"}, Refs: []string{"P3"},
		Text: "the store holds no read of VTI's daily prices that served candles: schwabtx prices -symbols VTI; its latest read, P3, was refused (HTTP 400)",
	}) {
		t.Errorf("no read that served candles: 2026-05-04's no_price_read is %+v", r)
	}
}

// A bond takes its anchor's mark (D25), so that the face that the anchor
// holds is worth Schwab's market value of it to the cent, whatever its
// price a unit, and half the face, after a sale posted after the fetch,
// half of that value; it is unpriced on the days that no anchor stands for.
// Two lots of it whose market values are off the cent grid are worth what
// the anchor's cash takes them at, each rounded to the cent, as Schwab's
// value of the holding takes them. The anchor's day is then worth its
// liquidation value when its cash is that value less its positions' market
// values, and its cashBalance and the lots, which may be a cent a position
// off that value, when its cash is its cashBalance (D14).
func TestBondByMark(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	const bond = "91282CJN6"
	rows := []history.ValRow{apiRow("T1", "2026-05-05", at("2026-05-05", 17, 0), 495000, history.ValMove{Instrument: bond, Micros: new(int64(-5_000_000_000))})}
	in := pricedInput(rows, map[string]history.ValInstrument{bond: {ID: bond, Kind: "bond", Symbol: bond, AssetType: "FIXED_INCOME"}}, nil,
		snapshotOf(t, "S1", 1, at("2026-05-05", 16, 5), 0, held{bond, 10_000_000_000, 0.987654}),
		snapshotOf(t, "S2", 1, at("2026-05-07", 16, 5), 495000, held{bond, 5_000_000_000, 0.990123}))
	s := valued(t, in, "2026-05-05", "2026-05-07", at("2026-05-08", 12, 0), nil)
	sameDays(t, "a bond", s, map[string]string{
		"2026-05-05": "exact at S1",
		"2026-05-06": "missing forward S1 unpriced",
		"2026-05-07": "exact at S2",
	})
	for d, want := range map[nytime.Date]int64{"2026-05-05": 493827, "2026-05-07": 495062} {
		day := dayOf(t, s, d)
		if h := day.Holdings[0]; *day.Cents != 495000+want || *h.Cents != want || h.Price.Source != "mark" {
			t.Errorf("%s is worth %d cents, the bond %+v; want the bond at %d cents, by its mark", d, *day.Cents, h, want)
		}
	}
	if h := dayOf(t, s, "2026-05-07").Holdings[0]; *h.SchwabCents != *h.Cents {
		t.Errorf("2026-05-07's bond is worth %d cents, and Schwab's value of it is %d", *h.Cents, *h.SchwabCents)
	}

	// S3 holds two lots of the bond, each valued at 100.006, off the cent
	// grid: 100.01 each to its cash and to Schwab's figures, 200.02 in all,
	// though the sum of the two, 200.012, rounds to 200.01. Its cash is its
	// cashBalance, 1,000.00, when Schwab sent one, within a cent a lot of its
	// liquidation value less the lots, and else that.
	for _, c := range []struct {
		what        string
		liquidation int64  // S3's liquidation value
		balance     *int64 // its cashBalance
		cash        int64
		from        string // where its cash comes from
		day         int64  // what its day is worth
	}{
		{what: "its cashBalance, its liquidation value less the lots", liquidation: 120002, balance: new(int64(100000)), cash: 100000, from: cashFromBalance, day: 120002},
		{what: "its cashBalance, a cent off", liquidation: 120001, balance: new(int64(100000)), cash: 100000, from: cashFromBalance, day: 120002},
		{what: "no cashBalance", liquidation: 120001, cash: 99999, from: cashFromLiquidation, day: 120001},
	} {
		v := snapshotOf(t, "S3", 1, at("2026-05-08", 16, 5), 100000, held{bond, 100_000_000, 1.0001}, held{bond, 100_000_000, 1.0001})
		for i := range v.Positions {
			v.Positions[i].MarketValue = new(100.006)
		}
		v.LiquidationCents, v.CashBalanceCents = new(c.liquidation), c.balance
		v.Figures["liquidationValue"], v.Figures["cashBalance"] = v.LiquidationCents, v.CashBalanceCents
		if c.balance == nil {
			delete(v.Figures, "cashBalance")
		}
		in = pricedInput(nil, map[string]history.ValInstrument{bond: {ID: bond, Kind: "bond", Symbol: bond, AssetType: "FIXED_INCOME"}}, nil, v)
		s := valued(t, in, "2026-05-08", "2026-05-08", at("2026-05-09", 12, 0), nil)
		day, x := dayOf(t, s, "2026-05-08"), s.Accounts[0].Anchors[0]
		if h := day.Holdings[0]; x.CashCents != c.cash || x.CashFrom != c.from || day.Mark != Exact || !sameCents(day.Cents, new(c.day)) ||
			*h.Cents != 20002 || *h.SchwabCents != *h.Cents {
			t.Errorf("two lots off the cent grid, %s: S3's cash is %s from %s, and 2026-05-08 is %s, worth %s, the bond %s, as Schwab values it %s; "+
				"want cash %s from %s, and exact, worth %s, the bond 200.02 as Schwab values it",
				c.what, formatCents(x.CashCents), x.CashFrom, day.Mark, worth(day.Cents), worth(h.Cents), worth(h.SchwabCents),
				formatCents(c.cash), c.from, formatCents(c.day))
		}
	}
}

// A future, or an option on one, is never priced (D25), not even on a day
// that an anchor holding it stands for: what it is worth to the account is
// its open profit or loss (future). Nor does your decision that it was
// worth nothing price it: /ESM26, decided worthless from 2026-05-06, is a
// future on that day still, and not worth 0.
func TestFutures(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	instruments := map[string]history.ValInstrument{
		"/ESM26": {
			ID: "/ESM26", Kind: "future", Symbol: "/ESM26", Keys: []string{"s:FUTURE:/ESM26"},
			Worthless: []history.ValWorthless{{Key: "s:FUTURE:/ESM26", Day: "2026-05-06"}},
		},
		"./ESM26P5000": {ID: "./ESM26P5000", Kind: "future_option", Symbol: "./ESM26P5000"},
	}
	in := pricedInput(nil, instruments, nil,
		snapshotOf(t, "S1", 1, at("2026-05-05", 16, 5), 100000, held{"/ESM26", 1_000_000, 1234.56}, held{"./ESM26P5000", 2_000_000, 12.5}))
	s := valued(t, in, "2026-05-05", "2026-05-06", at("2026-05-07", 12, 0), nil)
	sameDays(t, "futures", s, map[string]string{
		"2026-05-05": "missing at S1 future future",
		"2026-05-06": "missing forward S1 future future",
	})
	if r := reasonOf(t, s, "2026-05-05", "future"); r.IDs[0] != "./ESM26P5000" ||
		r.Text != "./ESM26P5000 is a future, or an option on one, which the series does not value: what it is worth to the account is its open profit or loss, which no figure of the store gives" {
		t.Errorf("2026-05-05's future is %+v", r)
	}
}

// A holding is worth its quantity times its price, signed, so that a short
// position, or a negative holding, is worth less than nothing; taken
// exactly and rounded half away from zero to the cent once per holding
// (D35), so that a share at 2.125 is worth 2.13, a short one -2.13, and
// two such holdings 4.26, not the 4.25 of their sum rounded.
func TestHoldingValues(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	instruments, prices := map[string]history.ValInstrument{}, map[string]*history.ValPrices{}
	for id, c := range map[string]float64{"AAA": 2.125, "BBB": 2.125, "CCC": 2.125, "VTI": 250.125} {
		instruments[id] = history.ValInstrument{ID: id, Kind: "stock", Symbol: id}
		prices[id] = readOf(t, "P1", "2026-04-27", "2026-05-08", at("2026-05-09", 7, 0), map[nytime.Date]float64{"2026-05-04": c})
	}
	in := pricedInput(nil, instruments, prices, snapshotOf(t, "S1", 1, at("2026-05-04", 16, 5), 100000,
		held{"AAA", 1_000_000, 2.125}, held{"BBB", 1_000_000, 2.125}, held{"CCC", -1_000_000, 2.125}, held{"VTI", -10_000_000, 250.125}))
	day := dayOf(t, valued(t, in, "2026-05-04", "2026-05-04", at("2026-05-05", 12, 0), nil), "2026-05-04")
	got := map[string]int64{}
	for _, h := range day.Holdings {
		got[h.ID] = *h.Cents
	}
	if want := map[string]int64{"AAA": 213, "BBB": 213, "CCC": -213, "VTI": -250125}; day.Mark != Exact || !maps.Equal(got, want) || *day.Cents != -149912 {
		t.Errorf("2026-05-04 is %s, worth %v, its holdings %v; want exact, worth -1,499.12, its holdings %v", day.Mark, day.Cents, got, want)
	}
}

// A day whose holdings are each worth a value that fits in cents, but whose
// value, their sum and its cash, does not, is missing, unpriced, with no
// value, never a sum that wraps; and a day that also holds an instrument
// that is unpriced shows no such sum as the part of its value that is
// known. A day whose value fits is valued, though the sum of its cash and
// its first holdings, in the order of their ids, does not fit: 1,000.00 of
// cash, two holdings of 6e18 cents and a short one of -6e18 are worth 6e18
// cents and 1,000.00. A holding whose own value does not fit leaves its
// days missing, unpriced, for a reason that names its instrument and not
// its quantity, which may differ from day to day, so that the days' issue
// says it once.
func TestDayValueFits(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	instruments, prices := map[string]history.ValInstrument{}, map[string]*history.ValPrices{}
	for _, id := range []string{"AAA", "BBB", "CCC", "DDD"} {
		instruments[id] = history.ValInstrument{ID: id, Kind: "stock", Symbol: id}
		if id != "DDD" {
			prices[id] = readOf(t, "P1", "2026-04-27", "2026-05-08", at("2026-05-09", 7, 0), map[nytime.Date]float64{"2026-05-06": 10_000})
		}
	}
	// Each row moves 6e12 shares, worth 6e18 cents at 10,000 a share, in or
	// out as sign says, out as a short sale, which opens the short position.
	move := func(ref, id string, sign int64) history.ValRow {
		return apiRow(ref, "2026-05-06", at("2026-05-06", 10, 0), 0, history.ValMove{Instrument: id, Micros: new(sign * 6_000_000_000_000_000_000), OpensShort: sign < 0})
	}
	unfit := Reason{Code: "unpriced", Text: "the value of the day, its cash and the values of its holdings, does not fit"}
	for _, c := range []struct {
		what  string
		rows  []history.ValRow
		want  string
		cents *int64 // the day's value
	}{
		{what: "two holdings", rows: []history.ValRow{move("T1", "AAA", 1), move("T2", "BBB", 1)}, want: "missing forward S1 unpriced"},
		{
			what: "two holdings and one unpriced", rows: []history.ValRow{move("T1", "AAA", 1), move("T2", "BBB", 1), move("T3", "DDD", 1)},
			want: "missing forward S1 no_price_read unpriced",
		},
		{
			what: "two holdings and a short one", rows: []history.ValRow{move("T1", "AAA", 1), move("T2", "BBB", 1), move("T3", "CCC", -1)},
			want: "rebuilt forward S1 one_sided", cents: new(int64(6_000_000_000_000_100_000)),
		},
	} {
		in := pricedInput(c.rows, instruments, prices, snapshotOf(t, "S1", 1, at("2026-05-04", 16, 5), 100000))
		day := dayOf(t, valued(t, in, "2026-05-06", "2026-05-06", at("2026-05-07", 12, 0), nil), "2026-05-06")
		if c.cents != nil {
			if summary(day) != c.want || !sameCents(day.Cents, c.cents) {
				t.Errorf("%s: 2026-05-06 is %s, worth %s, its reasons %+v; want %s, worth %s", c.what, summary(day), worth(day.Cents), day.Reasons, c.want, worth(c.cents))
			}
		} else if summary(day) != c.want || day.Cents != nil || day.KnownCents != nil || !sameReason(day.Reasons[len(day.Reasons)-1], unfit) {
			t.Errorf("%s: 2026-05-06 is %s, worth %s, %s known, its reasons %+v; want %s, with no value known",
				c.what, summary(day), worth(day.Cents), worth(day.KnownCents), day.Reasons, c.want)
		}
		for _, h := range day.Holdings[:2] {
			if h.Cents == nil || *h.Cents != 6_000_000_000_000_000_000 {
				t.Errorf("%s: %s is worth %s, want 6e18 cents", c.what, h.ID, worth(h.Cents))
			}
		}
	}

	// 6e12 shares of AAA at 20,000 are worth 1.2e19 cents, and 7e12 the next
	// day 1.4e19, neither of which fits.
	prices["AAA"] = readOf(t, "P1", "2026-04-27", "2026-05-08", at("2026-05-09", 7, 0), map[nytime.Date]float64{"2026-05-06": 20_000, "2026-05-07": 20_000})
	rows := []history.ValRow{
		move("T1", "AAA", 1),
		apiRow("T2", "2026-05-07", at("2026-05-07", 10, 0), 0, history.ValMove{Instrument: "AAA", Micros: new(int64(1_000_000_000_000_000_000))}),
	}
	in := pricedInput(rows, instruments, prices, snapshotOf(t, "S1", 1, at("2026-05-04", 16, 5), 100000))
	s := valued(t, in, "2026-05-06", "2026-05-07", at("2026-05-08", 12, 0), nil)
	sameDays(t, "a holding whose value does not fit", s, map[string]string{"2026-05-06..2026-05-07": "missing forward S1 unpriced"})
	unfit = Reason{Code: "unpriced", IDs: []string{"AAA"}, Text: "the value of the account's holding of AAA does not fit in cents"}
	for _, d := range []nytime.Date{"2026-05-06", "2026-05-07"} {
		if day := dayOf(t, s, d); !reflect.DeepEqual(day.Reasons, []Reason{unfit}) || !sameCents(day.KnownCents, new(int64(100000))) {
			t.Errorf("a holding whose value does not fit: %s is missing for %+v, %s known; want %+v, 1,000.00 known", d, day.Reasons, worth(day.KnownCents), unfit)
		}
	}
	if len(s.Issues) != 1 || s.Issues[0].Text != unfit.Text || s.Issues[0].Days != 2 {
		t.Errorf("a holding whose value does not fit: the issues are %+v, want one of its 2 days, %q", s.Issues, unfit.Text)
	}
}

// A day that an observation of an instrument prices, whose id is that of
// securities that the store keeps apart, is noted joined_by_id, naming
// them (D12); a day that leaves it unpriced is not, nor is a day that
// holds only an instrument of one security.
func TestJoinedByID(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	instruments := map[string]history.ValInstrument{
		"VTI": {ID: "VTI", Kind: "stock", Symbol: "VTI", Keys: []string{"c:922908769", "s:FILE:VTI@2022-11-01"}},
		"AAA": {ID: "AAA", Kind: "stock", Symbol: "AAA", Keys: []string{"c:000000001"}},
	}
	closes := map[nytime.Date]float64{"2026-05-04": 250, "2026-05-06": 252}
	prices := map[string]*history.ValPrices{
		"VTI": readOf(t, "P1", "2026-04-27", "2026-05-08", at("2026-05-09", 7, 0), closes),
		"AAA": readOf(t, "P2", "2026-04-27", "2026-05-08", at("2026-05-09", 7, 0), closes),
	}
	for _, c := range []struct {
		id   string
		want map[string]string
	}{
		{"VTI", map[string]string{
			"2026-05-04": "exact at S1 joined_by_id", "2026-05-05": "missing forward S1 no_candle", "2026-05-06": "rebuilt forward S1 one_sided joined_by_id",
		}},
		{"AAA", map[string]string{
			"2026-05-04": "exact at S1", "2026-05-05": "missing forward S1 no_candle", "2026-05-06": "rebuilt forward S1 one_sided",
		}},
	} {
		in := pricedInput(nil, instruments, prices, snapshotOf(t, "S1", 1, at("2026-05-04", 16, 5), 0, held{c.id, 10_000_000, 250}))
		s := valued(t, in, "2026-05-04", "2026-05-06", at("2026-05-07", 12, 0), nil)
		sameDays(t, c.id, s, c.want)
	}
	in := pricedInput(nil, instruments, prices, snapshotOf(t, "S1", 1, at("2026-05-04", 16, 5), 0, held{"VTI", 10_000_000, 250}))
	if r := reasonOf(t, valued(t, in, "2026-05-04", "2026-05-04", at("2026-05-05", 12, 0), nil), "2026-05-04", "joined_by_id"); !sameReason(r, Reason{
		Code: "joined_by_id", IDs: []string{"VTI"},
		Text: "VTI is the id of K:c:922908769 and K:s:FILE:VTI@2022-11-01, which the store keeps apart as 2 securities and the series takes as one",
	}) {
		t.Errorf("2026-05-04's joined_by_id is %+v", r)
	}
}

// Two keys that give one id but that your decision says differ, or that
// hold two CUSIPs, may be two securities (D12): every day that holds the id
// is missing (id_conflict), an anchor's day too, whatever prices it, and
// the days that hold it are one issue of the instrument; a day that does
// not hold it is priced. Your decision that one of its keys' securities was
// worth nothing, from 2026-05-05, does not price it either, since the other
// may have been worth something: that day is id_conflict still, and not
// worth 0.
func TestIDConflict(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	conflict := "your decision says that K:c:922908769 and K:s:FILE:VTI@2022-11-01 are two securities"
	instruments := map[string]history.ValInstrument{
		"VTI": {
			ID: "VTI", Kind: "stock", Symbol: "VTI", Keys: []string{"c:922908769", "s:FILE:VTI@2022-11-01"}, Conflict: conflict,
			Worthless: []history.ValWorthless{{Key: "c:922908769", Day: "2026-05-05"}},
		},
		"AAA": {ID: "AAA", Kind: "stock", Symbol: "AAA"},
	}
	prices := map[string]*history.ValPrices{
		"VTI": readOf(t, "P1", "2026-04-27", "2026-05-08", at("2026-05-09", 7, 0), map[nytime.Date]float64{"2026-05-04": 250, "2026-05-05": 251, "2026-05-06": 252}),
		"AAA": readOf(t, "P2", "2026-04-27", "2026-05-08", at("2026-05-09", 7, 0), map[nytime.Date]float64{"2026-05-04": 10, "2026-05-05": 10, "2026-05-06": 10}),
	}
	sell := apiRow("T1", "2026-05-06", at("2026-05-06", 10, 0), 252000, vtiMove(-10_000_000))
	in := pricedInput([]history.ValRow{sell}, instruments, prices,
		snapshotOf(t, "S1", 1, at("2026-05-04", 16, 5), 0, held{"VTI", 10_000_000, 250}, held{"AAA", 5_000_000, 10}))
	s := valued(t, in, "2026-05-04", "2026-05-06", at("2026-05-07", 12, 0), nil)
	sameDays(t, "an id of two securities", s, map[string]string{
		"2026-05-04": "missing at S1 id_conflict", "2026-05-05": "missing forward S1 id_conflict", "2026-05-06": "rebuilt forward S1 one_sided",
	})
	want := Reason{
		Code: "id_conflict", IDs: []string{"VTI"},
		Text: "VTI is the id of K:c:922908769 and K:s:FILE:VTI@2022-11-01, which may be two securities, since " + conflict +
			": the series, which joins securities by their ids, cannot tell what the account held of each",
	}
	if r := reasonOf(t, s, "2026-05-04", "id_conflict"); !sameReason(r, want) {
		t.Errorf("the reason is\n%+v, want\n%+v", r, want)
	}
	if len(s.Issues) != 1 || s.Issues[0].Code != "id_conflict" || s.Issues[0].Days != 2 || !slices.Equal(s.Issues[0].IDs, []string{"VTI"}) {
		t.Errorf("the issues are %+v, want one of id_conflict of VTI, of two days", s.Issues)
	}
	if d := dayOf(t, s, "2026-05-04"); !sameCents(d.KnownCents, new(int64(5000))) {
		t.Errorf("2026-05-04's known part is %s, want 50.00, AAA's", worth(d.KnownCents))
	}
}

// Your decision that a security was worth nothing from a day (U5,
// schwabtx edit K:… -worthless DATE) prices its instrument at 0 on each day
// from then, in every account, a unit of 0 from the key decided, noted
// worthless, naming the decision, whatever else would price it or leave
// it unpriced: 00507V109, known by its CUSIP alone, from 2026-05-06 in
// account 1, rebuilt and exact, and in account 2, whose anchor S3 is of
// 2026-05-05. The days before are priced as they were: S1's and S3's marks
// of 0 leave their days zero_mark, and the day between them and the
// decision is unpriced, as of no anchor. A decision on any key of an id
// applies to the id, and of two of its keys' decisions the series takes
// the earliest and names both: XYZ, a ticker whose read serves closes of
// 10 on every day, which contradict nothing, since its ticker may be
// another's by then, is worth 0 from 2026-05-05, the day of the decision
// on its key s:FILE:XYZ@2022-11-01, not from 2026-05-07, that of the
// decision on i:1854092; its days are noted joined_by_id too. A mark at 0
// of a later day, S2's, adds 0 to the closes against Schwab's marks.
//
// A mark or a trade's price of a day from the decision's that is not 0
// contradicts it, in any account: S4, of account 1, values 00507V109 at
// 12.50 on 2026-05-08, and T1, of account 2, buys one on 2026-05-07 at
// 0.50. Every day from 2026-05-06 that holds it, in both accounts, is then
// missing, worthless_contradicted, naming both, one issue of each account
// with its fix; the days before are as they were, and XYZ is worth 0 still.
func TestWorthless(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	instruments := map[string]history.ValInstrument{
		"00507V109": {
			ID: "00507V109", Kind: "cusip", Symbol: "00507V109", Keys: []string{"c:00507V109"},
			Worthless: []history.ValWorthless{{Key: "c:00507V109", Day: "2026-05-06"}},
		},
		"XYZ": {
			ID: "XYZ", Kind: "stock", Symbol: "XYZ", Keys: []string{"i:1854092", "s:FILE:XYZ@2022-11-01"},
			Worthless: []history.ValWorthless{{Key: "s:FILE:XYZ@2022-11-01", Day: "2026-05-05"}, {Key: "i:1854092", Day: "2026-05-07"}},
		},
	}
	closes := map[nytime.Date]float64{"2026-05-04": 10, "2026-05-05": 10, "2026-05-06": 10, "2026-05-07": 10, "2026-05-08": 10}
	prices := map[string]*history.ValPrices{"XYZ": readOf(t, "P1", "2026-04-27", "2026-05-08", at("2026-05-09", 7, 0), closes)}
	input := func(contradicted bool) *history.ValuationInput {
		snapshots := []history.ValSnapshot{
			snapshotOf(t, "S1", 1, at("2026-05-04", 16, 5), 100000, held{"00507V109", 10_000_000, 0}, held{"XYZ", 3_000_000, 10}),
			snapshotOf(t, "S2", 1, at("2026-05-07", 16, 5), 100000, held{"00507V109", 10_000_000, 0}, held{"XYZ", 3_000_000, 0}),
			snapshotOf(t, "S3", 2, at("2026-05-05", 16, 5), 50000, held{"00507V109", 5_000_000, 0}),
		}
		var rows []history.ValRow
		if contradicted {
			snapshots = append(snapshots, snapshotOf(t, "S4", 1, at("2026-05-08", 16, 5), 100000, held{"00507V109", 10_000_000, 1.25}, held{"XYZ", 3_000_000, 0}))
			buy := history.ValMove{Instrument: "00507V109", Micros: new(int64(1_000_000)), Price: new(0.5)}
			rows = append(rows, ofAccount2(apiRow("T1", "2026-05-07", at("2026-05-07", 10, 0), -50, buy)))
		}
		return coveringOf(pricedInput(rows, instruments, prices, snapshots...), 2, "api", dayRun{"2026-04-27", "2026-05-20"})
	}
	now := at("2026-05-09", 12, 0)

	s := valued(t, input(false), "2026-05-04", "2026-05-08", now, nil)
	accountDays(t, "worthless, account 1", s, 1, map[string]string{
		"2026-05-04": "missing at S1 zero_mark",
		"2026-05-05": "missing forward S1 unpriced",
		"2026-05-06": "rebuilt forward S1 worthless worthless joined_by_id",
		"2026-05-07": "exact at S2 worthless worthless joined_by_id",
		"2026-05-08": "rebuilt forward S2 one_sided worthless worthless joined_by_id",
	})
	accountDays(t, "worthless, account 2", s, 2, map[string]string{
		"2026-05-04":             "missing back S3 unpriced",
		"2026-05-05":             "missing at S3 zero_mark",
		"2026-05-06..2026-05-08": "rebuilt forward S3 one_sided worthless",
	})
	cusip := Reason{
		Code: "worthless", IDs: []string{"00507V109"},
		Text: "00507V109 was worth nothing from 2026-05-06, by your decision on K:c:00507V109: it is worth 0 on each day from then, in every account",
	}
	xyz := Reason{
		Code: "worthless", IDs: []string{"XYZ"},
		Text: "XYZ was worth nothing from 2026-05-05, by your decisions on K:s:FILE:XYZ@2022-11-01, from 2026-05-05, and K:i:1854092, " +
			"from 2026-05-07, of which the series takes the earliest: it is worth 0 on each day from then, in every account",
	}
	d := dayOf(t, s, "2026-05-06")
	if !sameCents(d.Cents, new(int64(100000))) || len(d.Notes) != 3 || !sameReason(d.Notes[0], cusip) || !sameReason(d.Notes[1], xyz) {
		t.Errorf("account 1's 2026-05-06 is %s, noted %+v; want 1,000.00, noted\n%+v\n%+v", worth(d.Cents), d.Notes, cusip, xyz)
	}
	for _, h := range d.Holdings {
		key := map[string]string{"00507V109": "K:c:00507V109", "XYZ": "K:s:FILE:XYZ@2022-11-01"}[h.ID]
		if want := (Price{Source: "unit", Session: "2026-05-06", PerUnit: 0, From: key}); h.Price == nil || *h.Price != want || !sameCents(h.Cents, new(int64(0))) {
			t.Errorf("account 1's holding of %s on 2026-05-06 is priced %+v, worth %s; want %+v, worth 0.00", h.ID, h.Price, worth(h.Cents), want)
		}
	}
	if f := dayOf(t, s, "2026-05-07").Schwab; f == nil || !sameCents(f.DiffCents, new(int64(0))) || f.PriceCents != 0 {
		t.Errorf("S2's figure beside 2026-05-07 is %+v, want no difference", f)
	}
	if d := dayOf(t, s, "2026-05-04"); !sameCents(d.KnownCents, new(int64(103000))) {
		t.Errorf("account 1's 2026-05-04 knows %s, want 1,030.00, its cash and XYZ at its close", worth(d.KnownCents))
	}

	s = valued(t, input(true), "2026-05-04", "2026-05-08", now, nil)
	accountDays(t, "worthless contradicted, account 1", s, 1, map[string]string{
		"2026-05-04": "missing at S1 zero_mark",
		"2026-05-05": "missing forward S1 unpriced",
		"2026-05-06": "missing forward S1 worthless_contradicted",
		"2026-05-07": "missing at S2 worthless_contradicted",
		"2026-05-08": "missing at S4 worthless_contradicted",
	})
	accountDays(t, "worthless contradicted, account 2", s, 2, map[string]string{
		"2026-05-04":             "missing back S3 unpriced",
		"2026-05-05":             "missing at S3 zero_mark",
		"2026-05-06..2026-05-08": "missing forward S3 worthless_contradicted",
	})
	contradicted := Reason{
		Code: "worthless_contradicted", IDs: []string{"00507V109"}, Refs: []string{"S4", "T1"},
		Text: "00507V109 was worth nothing from 2026-05-06, by your decision on K:c:00507V109, but S4 of a day from then valued it at other than 0, " +
			"and T1 booked from then moved it at a price other than 0, the first on 2026-05-07: no day from then that holds it is priced",
	}
	if r := reasonOf(t, s, "2026-05-06", "worthless_contradicted"); !sameReason(r, contradicted) {
		t.Errorf("the reason is\n%+v, want\n%+v", r, contradicted)
	}
	if d := dayOf(t, s, "2026-05-06"); !sameCents(d.KnownCents, new(int64(100000))) {
		t.Errorf("account 1's 2026-05-06 knows %s, want 1,000.00, its cash and XYZ at 0", worth(d.KnownCents))
	}
	var issues []string
	for _, is := range s.Issues {
		if is.Code == "worthless_contradicted" {
			issues = append(issues, fmt.Sprintf("A%d %v %d %s", is.AccountID, is.Refs, is.Days, is.Fix))
		}
	}
	fix := "schwabtx edit K:… -worthless DATE, of each key of 00507V109 whose decision the issue's text names, DATE after the last day on which " +
		"the snapshots and rows that it names value or move it at other than 0; or schwabtx edit K:… -worthless auto, of each of them, " +
		"which withdraws your decision"
	if want := []string{"A1 [S4 T1] 3 " + fix, "A2 [S4 T1] 3 " + fix}; !slices.Equal(issues, want) {
		t.Errorf("the issues of worthless_contradicted are\n%q, want\n%q", issues, want)
	}
}

// Your decision that a security was worth nothing from a day takes the
// place, from then, of whatever leaves the basis of its closes in doubt, as
// it does of its closes and marks, since what the account held of it is
// worth 0 whatever its basis; the days before it are as they were. Each
// case here is one of TestSplitWithoutRow or TestRestatedToNone, with VTI
// decided worthless from a day inside the days that it leaves missing:
//   - a split of VTI's closes of 2 for 1 with no credit row leaves the days
//     of an anchor of 100 VTI fetched on 2026-06-12 missing,
//     split_without_row; from 2026-06-15, the decision's day, they are
//     rebuilt, noted worthless and worth 0;
//   - a sale of 100 of the new shares on 2026-06-01, the first day that the
//     missing credit may be booked on, takes the path forward from an
//     anchor of 100 old shares to none, while the account may still have
//     held 100, which leaves the days from it missing, split_without_row;
//     from 2026-06-02 they are rebuilt and worth the sale's cash;
//   - a sale of 20 at 100.00, of closes of 200.00, whose quantity may be
//     restated, takes the path to none, which leaves the days from it
//     missing, quantity_basis_unknown; from 2026-06-04 they are rebuilt and
//     worth the sale's cash.
func TestWorthlessOverBasis(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	byCloses := revised(splitRead(t, "P1", at("2026-06-06", 7, 0)), splitRead(t, "P2", at("2026-06-10", 7, 0)))
	restated := fileRow("C1.1", "2026-06-03", "2026-06-03", 200_000, history.ValMove{Instrument: "VTI", Micros: new(int64(-20_000_000)), Price: new(100.0)})
	restated.Kind, restated.Category, restated.Flags = "Sell", "sell", []string{"restated_quantity"}
	for _, c := range []struct {
		what      string
		rows      []history.ValRow
		prices    *history.ValPrices
		snapshot  history.ValSnapshot
		worthless nytime.Date
		from, to  nytime.Date
		want      map[string]string
		cents     int64
	}{
		{
			what: "an anchor that may lack a credit", prices: revised(splitRead(t, "P1", at("2026-06-06", 7, 0)), splitRead(t, "P2", at("2026-06-13", 7, 0))),
			snapshot: snapshotOf(t, "S2", 1, at("2026-06-12", 16, 5), 0, held{"VTI", 100_000_000, 104}), worthless: "2026-06-15", from: "2026-06-12", to: "2026-06-23",
			want: map[string]string{"2026-06-12..2026-06-14": "missing at S2 split_without_row", "2026-06-15..2026-06-23": "rebuilt forward S2 one_sided worthless"},
		},
		{
			what: "a sale of 100 shares on the first day that a credit may be booked on", prices: byCloses,
			rows:     []history.ValRow{apiRow("T8", "2026-06-01", at("2026-06-01", 10, 0), 992_500, vtiMove(-100_000_000))},
			snapshot: snapshotOf(t, "S1", 1, at("2026-05-28", 16, 5), 0, held{"VTI", 100_000_000, 197}), worthless: "2026-06-02", from: "2026-05-28", to: "2026-06-05",
			want: map[string]string{
				"2026-05-28": "missing at S1 split_without_row basis_mismatch", "2026-05-29..2026-05-31": "missing forward S1 split_without_row basis_mismatch",
				"2026-06-01": "missing forward S1 split_without_row", "2026-06-02..2026-06-05": "rebuilt forward S1 one_sided",
			},
			cents: 992_500,
		},
		{
			what: "a sale of every share whose quantity may be restated", prices: flatRead(t, 200), rows: []history.ValRow{restated},
			snapshot: snapshotOf(t, "S0", 1, at("2026-05-20", 16, 5), 0, held{"VTI", 20_000_000, 200}), worthless: "2026-06-04", from: "2026-06-01", to: "2026-06-05",
			want: map[string]string{
				"2026-06-01..2026-06-02": "missing forward S0 basis_mismatch", "2026-06-03": "missing forward S0 quantity_basis_unknown",
				"2026-06-04..2026-06-05": "rebuilt forward S0 one_sided",
			},
			cents: 200_000,
		},
	} {
		in := basisInput(c.rows, nil, map[string]*history.ValPrices{"VTI": c.prices}, c.snapshot)
		v := in.Instruments["VTI"]
		v.Keys, v.Worthless = []string{"c:922908769"}, []history.ValWorthless{{Key: "c:922908769", Day: c.worthless}}
		in.Instruments["VTI"] = v
		s := valued(t, in, c.from, c.to, at("2026-06-24", 12, 0), nil)
		sameDays(t, c.what, s, c.want)
		sameValues(t, c.what, s, map[string]string{string(c.worthless) + ".." + string(c.to): formatCents(c.cents)})
	}
}
