package valuation

import (
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nyse"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// A day whose holdings a path gives is marked by the prices step's
// observations (D19): exact or rebuilt when one prices every holding, its
// value its cash and each holding's value, each rounded once, with the
// notes on its prices; missing when a holding has none, with the reasons
// the prices give, its cash, anchor and path, and the known part, its cash
// and the holdings priced, which is shown and never a value; no notes. An
// account's observation of an instrument on a day, such as an anchor's
// mark, takes the place of the session's close; a session's close prices
// every day whose last session it is; and a price that every other day
// takes is of the day's last session. An account's observation prices only
// that account's days: account 2, which holds VTI too, takes the session's
// close on the day that account 1's mark prices. The holdings are kept,
// with their symbols and kinds, on the days asked for only, and on an exact
// day with Schwab's market value of each.
func TestMarks(t *testing.T) {
	t.Parallel()
	s1 := snapshotOf(t, "S1", 1, nyAt(t, "2026-05-01", 20, 30), 100000, held{"VTI", 10_000_000, 250}, held{"OPT", -2_000_000, 155})
	s2 := snapshotOf(t, "S2", 2, nyAt(t, "2026-05-01", 20, 30), 100000, held{"VTI", 10_000_000, 250})
	in := covering(inputOf(nil, nil, s1, s2), "api", dayRun{"2026-04-27", "2026-05-10"})
	in.Instruments = map[string]history.ValInstrument{
		"VTI": {ID: "VTI", Kind: "stock", Symbol: "VTI"},
		"OPT": {ID: "OPT", Kind: "option", Symbol: "OPT 260619P00045000"},
	}
	provisional := Reason{Code: "close_provisional", IDs: []string{"VTI"}, Text: "the close of 2026-05-01 is the evening's"}
	unpriced := Reason{Code: "unpriced", IDs: []string{"OPT"}, Text: "an option is priced by its marks, on its anchors' days"}
	closeOf := func(session nytime.Date, price float64) *Price {
		return &Price{Source: "close", Session: session, PerUnit: price, From: "P1"}
	}
	markOf := func(price float64) *Price {
		return &Price{Source: "mark", Session: "2026-05-01", PerUnit: price, From: "S1"}
	}
	pr := &prices{ids: map[string]*instrumentPrices{
		"VTI": {
			sessions:  map[nytime.Date]observation{"2026-05-01": {price: closeOf("2026-05-01", 250), notes: []Reason{provisional}}},
			marks:     map[int64]map[nytime.Date]observation{1: {"2026-05-02": {price: markOf(260)}}},
			otherwise: observation{price: &Price{Source: "close", PerUnit: 251, From: "P1"}},
		},
		"OPT": {
			marks: map[int64]map[nytime.Date]observation{1: {
				"2026-05-01": {price: markOf(155)}, "2026-05-02": {price: markOf(155)}, "2026-05-03": {price: markOf(155)},
			}},
			otherwise: observation{reasons: []Reason{unpriced}},
		},
	}}
	s, _, err := compute(in, Options{From: "2026-05-01", To: "2026-05-05", Now: nyAt(t, "2026-05-06", 12, 0), Holdings: []nytime.Date{"2026-05-01", "2026-05-04"}}, pr)
	if err != nil {
		t.Fatal(err)
	}
	sameDays(t, "an option between its anchor's days", s, map[string]string{
		"2026-05-01":             "exact at S1 close_provisional",
		"2026-05-02":             "exact at S1",
		"2026-05-03":             "exact at S1 close_provisional",
		"2026-05-04..2026-05-05": "missing forward S1 unpriced",
	})
	for d, cents := range map[nytime.Date]int64{"2026-05-01": 319000, "2026-05-02": 329000, "2026-05-03": 319000} {
		if day := dayOf(t, s, d); day.Cents == nil || *day.Cents != cents || day.KnownCents != nil || *day.CashCents != 100000 {
			t.Errorf("%s: %+v, want %d cents, its cash 100000", d, day, cents)
		}
	}
	if day := s.Accounts[1].Days[1]; s.Accounts[1].AccountID != 2 || day.Day != "2026-05-02" || day.Cents == nil || *day.Cents != 350000 {
		t.Errorf("account 2's 2026-05-02: %+v, want 350000 cents, at the close of 250", day)
	}
	want := []Holding{
		{ID: "OPT", Symbol: "OPT 260619P00045000", Kind: "option", Micros: -2_000_000, Basis: Ratio{1, 1}, Price: markOf(155), Cents: new(int64(-31000)), SchwabCents: new(int64(-31000))},
		{ID: "VTI", Symbol: "VTI", Kind: "stock", Micros: 10_000_000, Basis: Ratio{1, 1}, Price: closeOf("2026-05-01", 250), Cents: new(int64(250000)), SchwabCents: new(int64(250000))},
	}
	if got := dayOf(t, s, "2026-05-01").Holdings; !reflect.DeepEqual(got, want) {
		t.Errorf("2026-05-01's holdings are\n%+v\nwant\n%+v", got, want)
	}
	day := dayOf(t, s, "2026-05-04")
	want = []Holding{
		{ID: "OPT", Symbol: "OPT 260619P00045000", Kind: "option", Micros: -2_000_000, Basis: Ratio{1, 1}},
		{ID: "VTI", Symbol: "VTI", Kind: "stock", Micros: 10_000_000, Basis: Ratio{1, 1}, Price: closeOf("2026-05-04", 251), Cents: new(int64(251000))},
	}
	if day.Cents != nil || day.KnownCents == nil || *day.KnownCents != 351000 || *day.CashCents != 100000 || len(day.Notes) > 0 ||
		!reflect.DeepEqual(day.Reasons, []Reason{unpriced}) || !reflect.DeepEqual(day.Holdings, want) {
		t.Errorf("2026-05-04: %+v, want missing, unpriced, with 3,510.00 known and the holdings\n%+v", day, want)
	}
	if day := dayOf(t, s, "2026-05-05"); day.Holdings != nil {
		t.Errorf("2026-05-05, not asked for, keeps its holdings: %+v", day.Holdings)
	}
}

// Beside a day that an anchor stands for is Schwab's figure, the anchor's
// liquidation value, and the day's value less it, made of two parts that
// sum to it exactly (§8.3): the closes against Schwab's marks, PriceCents,
// an instrument's part of it at a time, and the rows that the posting rule
// moves to the day, posted between the fetch and the end of the day,
// WindowCents, each named. S1, taken on Friday at 16:05, values VTI at
// 250.40 against its close of 250.00, 4.00 over on 10 shares; AAPL at
// 200.10 against 200.50, 1.20 under on 3; and the put at its mark, which
// prices it and adds 0. AAPL's 3 shares are sold at 17:30 that evening,
// T1, booked on Friday, and interest of 1.23 is posted at 21:00, T2: the
// window, T1 and T2, takes AAPL out at its close, 601.50, and puts in the
// sale's 599.35 and the interest, -0.92 in all. S1's cash is its
// cashBalance, 10,000.01, a cent above its liquidation value less its
// positions' market values, which the closes against Schwab's marks hold
// too, as the cash's part (D14); with no cashBalance its cash is 10,000.00
// and they hold the holdings' parts alone. An instrument that the anchor
// held and the day does not, and that no observation of the day prices, as
// AAPL without a read, is taken at its mark, its part without a price: it
// adds 0 to the closes against Schwab's marks, and the window takes it out
// at Schwab's value. The weekend's days stand on S1 too, with the same
// figures, and the initial liquidation value of S2, taken before Monday's
// open. A day that an anchor stands for but that is missing, as Tuesday's
// with a stock of no read, has Schwab's figure and no difference, nor its
// parts; a day that is no anchor's own, as Monday, has none.
func TestSchwabFigure(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	const opt = "XYZ260619P00045000"
	instruments := map[string]history.ValInstrument{
		"VTI":    {ID: "VTI", Kind: "stock", Symbol: "VTI", AssetType: "COLLECTIVE_INVESTMENT", Multiplier: 1},
		"AAPL":   {ID: "AAPL", Kind: "stock", Symbol: "AAPL", AssetType: "EQUITY", Multiplier: 1},
		"NOREAD": {ID: "NOREAD", Kind: "stock", Symbol: "NOREAD", AssetType: "EQUITY", Multiplier: 1},
		opt:      {ID: opt, Kind: "option", Symbol: "XYZ   260619P00045000", Multiplier: 100},
	}
	answered := at("2026-05-06", 7, 0)
	vti := readOf(t, "P1", "2026-04-27", "2026-05-05", answered, map[nytime.Date]float64{"2026-05-01": 250, "2026-05-04": 251, "2026-05-05": 252})
	aapl := readOf(t, "P2", "2026-04-27", "2026-05-05", answered, map[nytime.Date]float64{"2026-05-01": 200.5, "2026-05-04": 201, "2026-05-05": 202})
	rows := []history.ValRow{
		apiRow("T1", "2026-05-01", at("2026-05-01", 17, 30), 59935, history.ValMove{Instrument: "AAPL", Micros: new(int64(-3_000_000)), Price: new(200.0)}),
		apiRow("T2", "2026-05-01", at("2026-05-01", 21, 0), 123),
		apiRow("T3", "2026-05-04", at("2026-05-04", 10, 0), -10000, history.ValMove{Instrument: "NOREAD", Micros: new(int64(1_000_000)), Price: new(100.0)}),
	}
	for _, c := range []struct {
		what string
		// balance is S1's cashBalance, nil for none; prices are the reads.
		balance *int64
		prices  map[string]*history.ValPrices
		// value is Friday's, diff its difference from S1's liquidation
		// value, and price and window its parts; aapl is AAPL's part of
		// price, its quantity, its basis, its value, Schwab's and its price,
		// and cash the cash's.
		value, diff, price, window, aapl, cash string
	}{
		{
			"cash from cashBalance", new(int64(1_000_001)),
			map[string]*history.ValPrices{"VTI": vti, "AAPL": aapl},
			"12790.59", "-3.71", "-2.79", "-0.92", "AAPL 3 1/1 601.50 600.30 close P2", "0.01",
		},
		{
			"cash from the liquidation value", nil,
			map[string]*history.ValPrices{"VTI": vti, "AAPL": aapl},
			"12790.58", "-3.72", "-2.80", "-0.92", "AAPL 3 1/1 601.50 600.30 close P2", "0.00",
		},
		{
			"AAPL of no read", new(int64(1_000_001)),
			map[string]*history.ValPrices{"VTI": vti},
			"12790.59", "-3.71", "-3.99", "0.28", "AAPL 3 1/1 600.30 600.30 none", "0.01",
		},
	} {
		s1 := snapshotOf(t, "S1", 1, at("2026-05-01", 16, 5), 1_000_000,
			held{"VTI", 10_000_000, 250.4}, held{opt, -2_000_000, 155}, held{"AAPL", 3_000_000, 200.1})
		s1.CashBalanceCents = c.balance
		s2 := snapshotOf(t, "S2", 1, at("2026-05-04", 0, 5), 1_060_059, held{"VTI", 10_000_000, 250}, held{opt, -2_000_000, 155})
		s2.InitialCents = new(int64(1_279_500))
		s3 := snapshotOf(t, "S3", 1, at("2026-05-05", 16, 5), 1_050_059,
			held{"VTI", 10_000_000, 252}, held{opt, -2_000_000, 150}, held{"NOREAD", 1_000_000, 101})
		in := pricedInput(rows, instruments, c.prices, typed(s1, opt, "OPTION"), typed(s2, opt, "OPTION"), typed(s3, opt, "OPTION"))
		s := valued(t, in, "2026-05-01", "2026-05-05", at("2026-05-06", 12, 0), nil)
		sameDays(t, c.what, s, map[string]string{
			"2026-05-01..2026-05-03": "exact at S1",
			"2026-05-04":             "missing forward S2 no_price_read unpriced",
			"2026-05-05":             "missing at S3 no_price_read",
		})
		for _, d := range []nytime.Date{"2026-05-01", "2026-05-02", "2026-05-03"} {
			day := dayOf(t, s, d)
			f := day.Schwab
			if worth(day.Cents) != c.value || f == nil || f.Snapshot != "S1" || !f.FetchedAt.Equal(at("2026-05-01", 16, 5)) ||
				worth(f.LiquidationCents) != "12794.30" || worth(f.DiffCents) != c.diff || formatCents(f.PriceCents) != c.price ||
				formatCents(f.WindowCents) != c.window || worth(f.NextInitialCents) != "12795.00" {
				t.Errorf("%s: %s is worth %s beside Schwab's figure %+v; want %s, 12,794.30 at S1, %s of it, %s in prices and %s in the window, "+
					"S2's initial 12,795.00 next", c.what, d, worth(day.Cents), f, c.value, c.diff, c.price, c.window)
				continue
			}
			var parts []string
			for _, x := range f.Prices {
				price := "none"
				if x.Price != nil {
					price = x.Price.Source + " " + x.Price.From
				}
				parts = append(parts, fmt.Sprintf("%s %s %d/%d %s %s %s", x.ID, formatMicros(x.Micros), x.Basis.Num, x.Basis.Den, formatCents(x.Cents),
					formatCents(x.SchwabCents), price))
			}
			want := []string{c.aapl, "VTI 10 1/1 2500.00 2504.00 close P1", opt + " -2 1/1 -310.00 -310.00 mark S1"}
			if !slices.Equal(parts, want) || formatCents(f.CashCents) != c.cash || !slices.Equal(f.WindowRefs, []string{"T1", "T2"}) {
				t.Errorf("%s: %s's closes against Schwab's marks are %v and %s of cash, and its window %v; want %v, %s, and T1 and T2",
					c.what, d, parts, formatCents(f.CashCents), f.WindowRefs, want, c.cash)
			}
		}
		if f := dayOf(t, s, "2026-05-04").Schwab; f != nil {
			t.Errorf("%s: 2026-05-04, no anchor's own day, has Schwab's figure %+v", c.what, f)
		}
		want := &Schwab{Snapshot: "S3", FetchedAt: at("2026-05-05", 16, 5).UTC(), LiquidationCents: new(int64(1_050_059 + 252_000 - 30_000 + 10_100))}
		if f := dayOf(t, s, "2026-05-05").Schwab; !reflect.DeepEqual(f, want) {
			t.Errorf("%s: 2026-05-05, missing, has Schwab's figure %+v, want %+v", c.what, f, want)
		}
	}
}

// The rows of each exact day's window are found without a scan of every
// row for each day (windows), so that what Compute costs grows with the
// rows and with the days, and not with their product: of an account of two
// years, 2024 and 2025, with a snapshot at 16:05 after each session, so
// that every day is exact, and ten API rows on each session, 5,020 in all,
// the last posted at 17:30, after the snapshot, finding every day's window
// visits each row at most twice, as it joins the windows and as it leaves
// them, and each day's window once, where a scan of every row for each day
// would visit each row once for each of its 730 days. That holds on any
// machine, at any speed. Each day's window names the row of its last
// session posted after its anchor's fetch.
func TestWindowsOfDailySnapshots(t *testing.T) {
	t.Parallel()
	sessions, err := nyse.Between("2024-01-02", "2025-12-31")
	if err != nil {
		t.Fatal(err)
	}
	var rows []history.ValRow
	var snapshots []history.ValSnapshot
	// late is the row of each session posted after its snapshot.
	late := map[nytime.Date]string{}
	cash := int64(1_000_000)
	for _, s := range sessions {
		for k := range 10 {
			at := nyAt(t, s.Date, 10, 0).Add(time.Duration(k) * 20 * time.Minute)
			ref := fmt.Sprintf("T%d", len(rows)+1)
			if k == 9 {
				at, late[s.Date] = nyAt(t, s.Date, 17, 30), ref
			}
			rows = append(rows, apiRow(ref, s.Date, at, 1))
		}
		cash += 9
		snapshots = append(snapshots, snapshotOf(t, fmt.Sprintf("S%d", len(snapshots)+1), 1, nyAt(t, s.Date, 16, 5), cash))
		cash++
	}
	in := inputOf(rows, nil, snapshots...)
	s, err := Compute(in, Options{From: "2024-01-02", To: "2025-12-31", Now: nyAt(t, "2026-01-02", 12, 0)})
	if err != nil {
		t.Fatal(err)
	}
	cal, err := calendar(s.From, s.To)
	if err != nil {
		t.Fatal(err)
	}
	for j, d := range s.Accounts[0].Days {
		if d.Mark != Exact || d.Schwab == nil || !slices.Equal(d.Schwab.WindowRefs, []string{late[cal[j].session]}) {
			t.Fatalf("%s is %s, its figure %+v; want exact, its window %s", d.Day, d.Mark, d.Schwab, late[cal[j].session])
		}
	}
	a := accounts(t, in)[1]
	places := make([]place, len(cal))
	for j, c := range cal {
		places[j] = a.place(c)
	}
	if visits, most := a.windows(places), 2*len(rows)+len(cal); visits > most {
		t.Errorf("finding the windows of %d days of %d rows visits %d rows, more than %d, twice each row and once each day's window", len(cal), len(rows),
			visits, most)
	}
}

// A day's window holds the rows that enter its holdings by its anchor's
// path, as a scan of every row finds them, even when the day's anchor was
// fetched before the day before's, which the rules of standing never give
// (windows): the rows posted between the two fetches leave the window, or
// join it, again. Of S1, taken at 16:05 on Friday, and S2, at 00:05 on
// Saturday, Friday at S1 takes interest posted at 17:30, T2; Saturday at
// S2 a fill posted on Friday at 20:00 and booked on Monday, which S2 holds
// and Saturday does not, T3, and a row of Saturday, T4; and Sunday at S1
// T2 and T4 again.
func TestWindowFetchedEarlier(t *testing.T) {
	t.Parallel()
	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	in := inputOf([]history.ValRow{
		apiRow("T1", "2026-05-01", at("2026-05-01", 15, 0), 100),
		apiRow("T2", "2026-05-01", at("2026-05-01", 17, 30), 123),
		apiRow("T3", "2026-05-04", at("2026-05-01", 20, 0), -5000, vtiMove(20_000_000)),
		apiRow("T4", "2026-05-02", at("2026-05-02", 10, 0), 200),
	}, nil, snapshotOf(t, "S1", 1, at("2026-05-01", 16, 5), 100000), snapshotOf(t, "S2", 1, at("2026-05-02", 0, 5), 100123))
	a := accounts(t, in)[1]
	s1, s2 := anchorOf(t, a, "S1"), anchorOf(t, a, "S2")
	places := []place{
		{calendarDay: calendarDay{"2026-05-01", "2026-05-01"}, from: s1, path: pathAt},
		{calendarDay: calendarDay{"2026-05-02", "2026-05-01"}, from: s2, path: pathAt},
		{calendarDay: calendarDay{"2026-05-03", "2026-05-01"}, from: s1, path: pathAt},
	}
	a.windows(places)
	for k, want := range [][]string{{"T2"}, {"T4", "T3"}, {"T2", "T4"}} {
		p := places[k]
		var got, scan []string
		for _, r := range p.window {
			got = append(got, r.Ref)
		}
		for _, r := range a.rows {
			if r.enters(p.from, p.day) {
				scan = append(scan, r.Ref)
			}
		}
		if !slices.Equal(got, want) || !slices.Equal(scan, want) {
			t.Errorf("%s at %s: the window is %v, a scan finds %v; want %v", p.day, p.from.Snapshot, got, scan, want)
		}
	}
}
