package valuation

import (
	"maps"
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
// missing on that anchor's day, zero_mark, and unpriced on the others. A
// fund that is no money market fund takes its anchor's mark, never the
// closes of its read, until they are verified (fund_unverified). A money
// market fund is one that some admitted anchor holds as a MUTUAL_FUND,
// though another does not, every admitted anchor values at its quantity
// within a cent, though one is a cent off, and every counted row giving a
// price trades at 1.00; it is not when an anchor values it 2 cents off, a
// row trades it at 1.01, or no anchor holds it as a MUTUAL_FUND, each
// named.
func TestPrices(t *testing.T) {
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
	in = pricedInput(nil, map[string]history.ValInstrument{cusip: {ID: cusip, Kind: "cusip", Symbol: cusip}}, nil,
		snapshotOf(t, "S1", 1, at("2026-05-05", 16, 5), 100000, held{cusip, 5_000_000, 0}))
	s = valued(t, in, "2026-05-04", "2026-05-06", now, nil)
	sameDays(t, "a mark of 0", s, map[string]string{
		"2026-05-04": "missing back S1 unpriced",
		"2026-05-05": "missing at S1 zero_mark",
		"2026-05-06": "missing forward S1 unpriced",
	})
	if r := reasonOf(t, s, "2026-05-05", "zero_mark"); !sameReason(r, Reason{
		Code: "zero_mark", IDs: []string{cusip}, Refs: []string{"S1"}, Text: "S1 values its 5 of " + cusip + " at 0, which is no price",
	}) || *dayOf(t, s, "2026-05-05").KnownCents != 100000 {
		t.Errorf("2026-05-05 is %+v, want missing zero_mark with its cash known", dayOf(t, s, "2026-05-05"))
	}

	in = pricedInput(nil, map[string]history.ValInstrument{"SWPPX": {ID: "SWPPX", Kind: "stock", Symbol: "SWPPX", AssetType: mutualFund}},
		map[string]*history.ValPrices{"SWPPX": readOf(t, "P1", "2026-04-27", "2026-05-08", at("2026-05-09", 7, 0), map[nytime.Date]float64{
			"2026-05-04": 80, "2026-05-05": 80, "2026-05-06": 80,
		})},
		typed(snapshotOf(t, "S1", 1, at("2026-05-05", 16, 5), 0, held{"SWPPX", 10_000_000, 80.5}), "SWPPX", mutualFund))
	s = valued(t, in, "2026-05-04", "2026-05-06", now, nil)
	sameDays(t, "a fund", s, map[string]string{
		"2026-05-04": "missing back S1 fund_unverified",
		"2026-05-05": "exact at S1",
		"2026-05-06": "missing forward S1 fund_unverified",
	})
	if d := dayOf(t, s, "2026-05-05"); *d.Cents != 80500 || d.Holdings[0].Price.Source != "mark" {
		t.Errorf("a fund: 2026-05-05 is %+v, want 805.00 by its mark, not its close", d)
	}
	if r := reasonOf(t, s, "2026-05-06", "fund_unverified"); !reflect.DeepEqual(r.Refs, []string{"S1"}) ||
		r.Text != "SWPPX is a fund whose closes nothing has verified, and no money market fund, since S1 values 10 of it at 805.00: "+
			"an anchor's mark prices it, on the days that the anchor stands for" {
		t.Errorf("a fund: 2026-05-06's fund_unverified is %+v", r)
	}

	for _, c := range []struct {
		what     string
		price    float64 // what S2 values a share at
		asset    string  // S2's asset type of it
		trade    float64 // T1's price
		refs     []string
		why      string // "" for a money market fund
		equityS1 bool
	}{
		{what: "valued at its quantity, traded at 1.00", price: 1, asset: mutualFund, trade: 1},
		{what: "a cent off its quantity", price: 1.00001, asset: mutualFund, trade: 1},
		{what: "a MUTUAL_FUND at one snapshot", price: 1, asset: "EQUITY", trade: 1},
		{what: "two cents off its quantity", price: 1.00002, asset: mutualFund, trade: 1, refs: []string{"S2"}, why: "S2 values 1000 of it at 1000.02"},
		{what: "traded at 1.01", price: 1, asset: mutualFund, trade: 1.01, refs: []string{"T1"}, why: "T1 trades it at 1.01"},
		{what: "a MUTUAL_FUND at no snapshot", price: 1, asset: "EQUITY", trade: 1, why: "no snapshot that anchors an account holds it as a MUTUAL_FUND", equityS1: true},
	} {
		rows := []history.ValRow{apiRow("T1", "2026-05-04", at("2026-05-04", 10, 0), -10000, history.ValMove{Instrument: "MMF", Micros: new(int64(100_000_000)), Price: new(c.trade)})}
		s1 := snapshotOf(t, "S1", 1, at("2026-05-05", 16, 5), 0, held{"MMF", 1_000_000_000, 1})
		if !c.equityS1 {
			s1 = typed(s1, "MMF", mutualFund)
		}
		s2 := typed(snapshotOf(t, "S2", 1, at("2026-05-07", 16, 5), 0, held{"MMF", 1_000_000_000, c.price}), "MMF", c.asset)
		in := pricedInput(rows, map[string]history.ValInstrument{"MMF": {ID: "MMF", Kind: "stock", Symbol: "MMF", AssetType: mutualFund}}, nil, s1, s2)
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
			Text: "MMF is a fund whose closes nothing has verified, and no money market fund, since " + c.why +
				": an anchor's mark prices it, on the days that the anchor stands for",
		}
		if summary(day) != "missing forward S1 fund_unverified" || !sameReason(day.Reasons[0], want) {
			t.Errorf("%s: 2026-05-06 is %+v, want missing %+v", c.what, day, want)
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
// an older read served it, whose figures stay as evidence only. The basis
// is the latest answered read that served candles: a read answered empty,
// or refused, after it does not take its place, and the days after the
// basis's last are no_price_read, naming it.
func TestCloses(t *testing.T) {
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
func TestBondByMark(t *testing.T) {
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
}

// A future, or an option on one, is never priced (D25), not even on a day
// that an anchor holding it stands for: what it is worth to the account is
// its open profit or loss (future).
func TestFutures(t *testing.T) {
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	instruments := map[string]history.ValInstrument{
		"/ESM26":       {ID: "/ESM26", Kind: "future", Symbol: "/ESM26"},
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

// Of an instrument that takes closes, a day before the last split or share
// event that moved it is unpriced, basis_unhandled, until the basis of a
// price is worked out (D21-D23), even a day that an anchor stands for; the
// days from it are priced. Such an event is a History row of a split, a
// split of its closes between two reads, and a row that moves its shares
// as a share event: one of RECEIVE_AND_DELIVER that the probes have not
// settled, but not once you book it a transfer. The last of them counts.
func TestBasisUnhandled(t *testing.T) {
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	split := fileRow("C1.1", "2026-05-06", "2026-05-06", 0, vtiMove(10_000_000))
	split.Kind, split.Category = "Stock Split", "other"
	probe := apiRow("T1", "2026-05-05", at("2026-05-05", 10, 0), 0, vtiMove(1_000_000))
	probe.Kind, probe.Category, probe.Flags = "RECEIVE_AND_DELIVER", "other", []string{"awaits_probe"}
	transfer := probe
	transfer.Category = "transfer_in"
	revision := history.ValPriceAdjustment{Older: "P1", Newer: "P2", PriceAdjustment: history.PriceAdjustment{Kind: "split", Before: "2026-05-07", Factor: 0.5, P: 2, Q: 1, Days: 8}}
	revised := Reason{
		Code: "basis_unhandled", IDs: []string{"VTI"}, Refs: []string{"P1", "P2"},
		Text: "P2's closes of VTI before 2026-05-07 are P1's times 1/2, as of a 2-for-1 split: its quantities before then may be on another basis than its closes, which the series does not yet work out",
	}
	for _, c := range []struct {
		what     string
		rows     []history.ValRow
		revision bool
		want     map[string]string
		reason   Reason
	}{
		{
			what: "a split's credit row", rows: []history.ValRow{split},
			want: map[string]string{
				"2026-05-04":             "missing at S1 basis_unhandled",
				"2026-05-05":             "missing forward S1 basis_unhandled",
				"2026-05-06..2026-05-08": "rebuilt forward S1 one_sided",
			},
			reason: Reason{
				Code: "basis_unhandled", IDs: []string{"VTI"}, Refs: []string{"C1.1"},
				Text: "C1.1, a Stock Split, moved VTI on 2026-05-06: its quantities before then may be on another basis than its closes, which the series does not yet work out",
			},
		},
		{
			what: "a split of its closes", revision: true,
			want: map[string]string{
				"2026-05-04":             "missing at S1 basis_unhandled",
				"2026-05-05..2026-05-06": "missing forward S1 basis_unhandled",
				"2026-05-07..2026-05-08": "rebuilt forward S1 one_sided",
			},
			reason: revised,
		},
		{
			what: "a share event", rows: []history.ValRow{probe},
			want: map[string]string{
				"2026-05-04":             "missing at S1 basis_unhandled",
				"2026-05-05..2026-05-08": "rebuilt forward S1 one_sided",
			},
			reason: Reason{
				Code: "basis_unhandled", IDs: []string{"VTI"}, Refs: []string{"T1"},
				Text: "T1, a RECEIVE_AND_DELIVER, moved VTI on 2026-05-05: its quantities before then may be on another basis than its closes, which the series does not yet work out",
			},
		},
		{
			what: "a transfer", rows: []history.ValRow{transfer},
			want: map[string]string{"2026-05-04": "exact at S1", "2026-05-05..2026-05-08": "rebuilt forward S1 one_sided"},
		},
		{
			what: "the last of three", rows: []history.ValRow{probe, split}, revision: true,
			want: map[string]string{
				"2026-05-04":             "missing at S1 basis_unhandled",
				"2026-05-05..2026-05-06": "missing forward S1 basis_unhandled",
				"2026-05-07..2026-05-08": "rebuilt forward S1 one_sided",
			},
			reason: revised,
		},
	} {
		v := readOf(t, "P2", "2026-04-27", "2026-05-08", at("2026-05-09", 7, 0), map[nytime.Date]float64{
			"2026-05-05": 251, "2026-05-06": 126, "2026-05-07": 127, "2026-05-08": 128,
		})
		if c.revision {
			v.Adjustments = []history.ValPriceAdjustment{revision}
		}
		// S1, of a halt's day, holds 10 VTI before the events: its mark would
		// price its day, but for an event after it.
		in := pricedInput(c.rows, map[string]history.ValInstrument{"VTI": {ID: "VTI", Kind: "stock", Symbol: "VTI"}}, map[string]*history.ValPrices{"VTI": v},
			snapshotOf(t, "S1", 1, at("2026-05-04", 16, 5), 0, held{"VTI", 10_000_000, 250}))
		s := valued(t, in, "2026-05-04", "2026-05-08", at("2026-05-09", 12, 0), nil)
		sameDays(t, c.what, s, c.want)
		if c.reason.Code != "" {
			if r := reasonOf(t, s, "2026-05-04", "basis_unhandled"); !sameReason(r, c.reason) {
				t.Errorf("%s: 2026-05-04's basis_unhandled is %+v, want %+v", c.what, r, c.reason)
			}
		}
	}
}

// A holding is worth its quantity times its price, signed, so that a short
// position, or a negative holding, is worth less than nothing; taken
// exactly and rounded half away from zero to the cent once per holding
// (D35), so that a share at 2.125 is worth 2.13, a short one -2.13, and
// two such holdings 4.26, not the 4.25 of their sum rounded.
func TestHoldingValues(t *testing.T) {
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

// A day that an observation of an instrument prices, whose id is that of
// securities that the store keeps apart, is noted joined_by_id, naming
// them (D12); a day that leaves it unpriced is not, nor is a day that
// holds only an instrument of one security.
func TestJoinedByID(t *testing.T) {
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
