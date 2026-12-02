package valuation

import (
	"cmp"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// demoInput returns what history.ValuationInput reads of the demo store of
// the exports' review, the store that internal/history's portableDemo
// makes (fillDemo, in portable_test.go), with every account, as a test of
// internal/history wrote it out from a copy, and the closes that
// schwabtx prices would store of META, AAPL and VTI.
//
// From the demo store:
//
//   - the accounts view's three accounts, A1 ...398, A2 ...135 and A3
//     ...783, of the fixture accounts.json of internal/schwab/schwabtest;
//   - their snapshots, of accounts.json as fillDemo takes it at 2026-11-06
//     21:05Z (16:05 New York), 2026-11-07 05:05Z (00:05) and 2026-11-10
//     21:05Z: the same three answers each time. ...398 holds META 1 at
//     603.40 and the put XYZ260619P00045000 -2 at -310.00, with a
//     liquidation value of 5,503.84 and a cashBalance of 5,210.44;
//     ...135 VTI 12 at 3,748.92, AAPL 2.1788 at 495.70, 00507V109 10 at
//     0.0 and SWVXX 1,220.89 at 1,220.89, with 6,997.68 and 1,532.17;
//     ...783 no position, no liquidation value and no cashBalance. Of the
//     balances, only the figures that A4 reads, and the initial
//     liquidation value, are given;
//   - their coverage, of transactions.json and demo-transactions.json, and
//     the History exports of ...135 and ...783 imported complete;
//   - the instruments that the rows and positions given name, as the
//     store's securities give them: AAPL and VTI each of two keys, the put
//     of a multiplier of 100 assumed, 00507V109 known by its CUSIP alone;
//   - of its 72 counted rows, the last of ...398 and of ...135, from
//     2025-06-02 on, and the Stock Split of VTI in ...783. The other 67
//     were booked and posted before 2025-06-02, and enter no day valued
//     here: each would enter a path from S1 to S9 only across days that
//     no carrier covers, and no stretch holds them. The store holds no
//     uncounted row of these accounts, and its flows are all of days
//     before 2025-04-08.
//
// Not from the demo store, which holds no read of prices: the reads of
// AAPL, META and VTI that schwabtx prices would store in it, run at 07:00
// New York on 2026-11-11. The run asks, in order, for the thirteen tickers
// that Store.PriceWants gives of the demo store, AAPL, ACQD, BND, META,
// MSFT, NEWCO, OLDCO, QQQ, SPIN, SWVXX, VBR, VTI and XYZ, each from
// 2021-12-24, and records one read of each, answered or not, P1 to P13: so
// AAPL's is P1, META's P4 and VTI's P12, each asked for 2021-12-24 to
// 2026-11-11, the day it was asked, and answered then. Of their candles,
// only those of the days valued here are given, and their closes are
// written for this test, around the demo's marks, as commit 10 will set
// the fake's bars (R10): META around 603.40, VTI around 312.41 and AAPL
// around 227.51.
func demoInput(t *testing.T) *history.ValuationInput {
	t.Helper()
	utc := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute).UTC() }
	position := func(id, symbol, asset string, long, short int64, value float64) history.ValPosition {
		return history.ValPosition{Instrument: id, Symbol: symbol, AssetType: asset, LongMicros: new(long), ShortMicros: new(short), MarketValue: new(value)}
	}
	figures := func(long, mutualFund, shortOption int64) map[string]*int64 {
		return map[string]*int64{
			"longMarketValue": new(long), "mutualFundValue": new(mutualFund), "longOptionMarketValue": new(int64(0)),
			"shortOptionMarketValue": new(shortOption), "shortMarketValue": new(int64(0)), "bondValue": new(int64(0)),
			"moneyMarketFund": new(int64(0)), "savings": new(int64(0)),
		}
	}
	const put = "XYZ260619P00045000"
	in := &history.ValuationInput{
		Accounts: []history.ValAccount{
			{ID: 1, Masked: "...398", Label: "Schwab ...398", Type: "MARGIN"},
			{ID: 2, Masked: "...135", Label: "Schwab ...135", Type: "CASH"},
			{ID: 3, Masked: "...783", Label: "Schwab ...783", Type: "MARGIN"},
		},
		Instruments: map[string]history.ValInstrument{
			"VTI": {
				ID: "VTI", Kind: "stock", Symbol: "VTI", AssetType: "COLLECTIVE_INVESTMENT", Keys: []string{"c:922908769", "s:FILE:VTI@2022-11-01"},
				CUSIPs: []string{"922908769"}, Multiplier: 1,
			},
			"AAPL": {
				ID: "AAPL", Kind: "stock", Symbol: "AAPL", AssetType: "EQUITY", Keys: []string{"i:1973757747", "s:FILE:AAPL@2022-11-01"},
				CUSIPs: []string{"037833100"}, Multiplier: 1,
			},
			"META": {ID: "META", Kind: "stock", Symbol: "META", AssetType: "EQUITY", Keys: []string{"i:1940083512"}, CUSIPs: []string{"30303M102"}, Multiplier: 1},
			"SWVXX": {
				ID: "SWVXX", Kind: "stock", Symbol: "SWVXX", AssetType: mutualFund, Keys: []string{"c:808515779"}, CUSIPs: []string{"808515779"},
				Multiplier: 1,
			},
			"00507V109": {
				ID: "00507V109", Kind: "cusip", Symbol: "00507V109", AssetType: "EQUITY", Keys: []string{"c:00507V109"},
				CUSIPs: []string{"00507V109"}, Multiplier: 1,
			},
			put: {
				ID: put, Kind: "option", Symbol: "XYZ   260619P00045000", AssetType: "OPTION", Keys: []string{"c:0XYZ..RI60045000"},
				CUSIPs: []string{"0XYZ..RI60045000"}, Multiplier: 100, AssumedMultiplier: true, Expiration: "2026-06-19", PutCall: "PUT",
				Underlying: "XYZ", Strike: 45,
			},
			"XYZ260918C00050000": {
				ID: "XYZ260918C00050000", Kind: "option", Symbol: "XYZ   260918C00050000", AssetType: "OPTION",
				Keys: []string{"i:219834765"}, Multiplier: 100, Expiration: "2026-09-18", PutCall: "CALL", Underlying: "XYZ", Strike: 50,
			},
			"XYZ": {
				ID: "XYZ", Kind: "stock", Symbol: "XYZ", AssetType: "EQUITY", Keys: []string{"i:1854092", "s:FILE:XYZ@2022-11-01"},
				CUSIPs: []string{"98389B100"}, Multiplier: 1,
			},
		},
		Rows: []history.ValRow{
			{
				AccountID: 3, Ref: "C2d2d4d6b.25", Instrument: "VTI", Source: "file", Kind: "Stock Split", Category: "other", Rule: "file.holding",
				CountedWhy: "file", Day: "2022-04-29", PostedDay: "2022-05-02", QuantityAsOf: "2022-11-01", AmountCents: new(int64(0)),
				Moves: []history.ValMove{{Instrument: "VTI", Micros: new(int64(5_000_000))}},
			},
			{
				AccountID: 2, Ref: "T73508261943", Instrument: "AAPL", Source: "api", Kind: "TRADE", Category: "buy", Rule: "trade.buy",
				Status: "VALID", CountedWhy: "api", Day: "2025-06-02", Time: time.Date(2025, time.June, 2, 14, 30, 27, 0, time.UTC),
				AmountCents: new(int64(-60546)), Moves: []history.ValMove{{Instrument: "AAPL", Micros: new(int64(3_000_000)), Price: new(201.82), PositionEffect: "OPENING"}},
			},
			{
				AccountID: 1, Ref: "T73508261942", Instrument: "META", Source: "api", Kind: "TRADE", Category: "sell", Rule: "trade.sell",
				Status: "VALID", CountedWhy: "api", Day: "2026-03-13", Time: time.Date(2026, time.March, 13, 13, 55, 9, 0, time.UTC),
				AmountCents: new(int64(60336)), Moves: []history.ValMove{{Instrument: "META", Micros: new(int64(-1_000_000)), Price: new(603.4), PositionEffect: "CLOSING"}},
			},
			{
				AccountID: 1, Ref: "T73508261948", Instrument: "XYZ", Source: "api", Kind: "DIVIDEND_OR_INTEREST", Description: "Ordinary Dividend~XYZ",
				Category: "dividend", Rule: "doi.dividend", Status: "VALID", CountedWhy: "api", Day: "2026-07-15",
				Time: time.Date(2026, time.July, 15, 14, 40, 3, 0, time.UTC), AmountCents: new(int64(2500)), Flags: []string{"unresolved_security"},
			},
			{
				AccountID: 1, Ref: "T73508261941", Instrument: "XYZ260918C00050000", Source: "api", Kind: "TRADE", Category: "sell", Rule: "trade.sell",
				Status: "VALID", CountedWhy: "api", Day: "2026-08-04", Time: time.Date(2026, time.August, 4, 15, 22, 41, 0, time.UTC),
				AmountCents: new(int64(31131)),
				Moves:       []history.ValMove{{Instrument: "XYZ260918C00050000", Micros: new(int64(-1_000_000)), Price: new(3.12), PositionEffect: "CLOSING"}},
			},
		},
		Coverage: []history.ExportCoverage{
			{AccountID: 1, Account: "...398", Source: "api_file", From: "2025-01-15", To: "2026-08-03"},
			{AccountID: 1, Account: "...398", Source: "snapshot", From: "2026-11-06", To: "2026-11-10"},
			{AccountID: 2, Account: "...135", Source: "api_file", From: "2023-06-13", To: "2025-06-01"},
			{AccountID: 2, Account: "...135", Source: "file", From: "2022-04-06", To: "2022-04-07"},
			{AccountID: 2, Account: "...135", Source: "snapshot", From: "2026-11-06", To: "2026-11-10"},
			{AccountID: 3, Account: "...783", Source: "file", From: "2022-01-03", To: "2022-05-17"},
			{AccountID: 3, Account: "...783", Source: "snapshot", From: "2026-11-06", To: "2026-11-10"},
		},
	}
	fetches := []time.Time{utc("2026-11-06", 16, 5), utc("2026-11-07", 0, 5), utc("2026-11-10", 16, 5)}
	markets := []nytime.Date{"2026-11-06", "2026-11-06", "2026-11-10"}
	refs := [][]string{{"S2", "S5", "S8"}, {"S1", "S4", "S7"}, {"S3", "S6", "S9"}}
	for i, at := range fetches {
		in.Snapshots = append(in.Snapshots,
			history.ValSnapshot{
				Ref: refs[0][i], AccountID: 1, FetchedAt: at, MarketDate: markets[i],
				LiquidationCents: new(int64(550384)), InitialCents: new(int64(550063)), CashBalanceCents: new(int64(521044)),
				Figures: figures(60340, 0, -31000),
				Positions: []history.ValPosition{
					position(put, "XYZ   260619P00045000", "OPTION", 0, 2_000_000, -310),
					position("META", "META", "EQUITY", 1_000_000, 0, 603.4),
				},
			},
			history.ValSnapshot{
				Ref: refs[1][i], AccountID: 2, FetchedAt: at, MarketDate: markets[i],
				LiquidationCents: new(int64(699768)), InitialCents: new(int64(697501)), CashBalanceCents: new(int64(153217)),
				Figures: figures(424462, 122089, 0),
				Positions: []history.ValPosition{
					position("VTI", "VTI", "COLLECTIVE_INVESTMENT", 12_000_000, 0, 3748.92),
					position("AAPL", "AAPL", "EQUITY", 2_178_800, 0, 495.7),
					position("00507V109", "00507V109", "EQUITY", 10_000_000, 0, 0),
					position("SWVXX", "SWVXX", mutualFund, 1_220_890_000, 0, 1220.89),
				},
			},
			history.ValSnapshot{
				Ref: refs[2][i], AccountID: 3, FetchedAt: at, MarketDate: markets[i], InitialCents: new(int64(485550)), Figures: map[string]*int64{},
			},
		)
	}
	slices.SortStableFunc(in.Snapshots, func(a, b history.ValSnapshot) int { return cmp.Compare(a.AccountID, b.AccountID) })
	answered := nyAt(t, "2026-11-11", 7, 0)
	in.Prices = map[string]*history.ValPrices{
		"AAPL": readOf(t, "P1", "2021-12-24", "2026-11-11", answered, map[nytime.Date]float64{
			"2026-11-02": 226.40, "2026-11-03": 225.10, "2026-11-04": 227.00, "2026-11-05": 226.80, "2026-11-06": 228.00, "2026-11-09": 229.10,
			"2026-11-10": 227.51,
		}),
		"META": readOf(t, "P4", "2021-12-24", "2026-11-11", answered, map[nytime.Date]float64{
			"2026-11-02": 598.00, "2026-11-03": 601.25, "2026-11-04": 599.90, "2026-11-05": 602.10, "2026-11-06": 600.00, "2026-11-09": 610.25,
			"2026-11-10": 605.50,
		}),
		"VTI": readOf(t, "P12", "2021-12-24", "2026-11-11", answered, map[nytime.Date]float64{
			"2026-11-02": 310.20, "2026-11-03": 311.05, "2026-11-04": 309.80, "2026-11-05": 311.60, "2026-11-06": 312.00, "2026-11-09": 314.00,
			"2026-11-10": 313.00,
		}),
	}
	return in
}

// The demo store, valued from 2026-11-02 to 2026-11-10 on 2026-11-11, is as
// §12.2 of the design says, every value to the cent:
//
//   - ...783 is missing on every day, no_anchor: no snapshot of it has a
//     liquidation value, nor the figures to check its positions with.
//   - ...135 is missing on every day. Its anchors' days, 2026-11-06 to
//     2026-11-08 at S1 and 2026-11-10 at S7, are zero_mark, since Schwab
//     values 00507V109 at 0 (U5): one issue of both anchors, since what
//     settles it is a decision of the instrument, that it was worth
//     nothing from 2026-11-06 or before (TestDemoWorthless). Each shows its
//     known part, its cash, AAPL and VTI at their closes and SWVXX, a
//     money market fund, at 1, and Schwab's figure without a difference.
//     The other days are not_whole: nothing covers 2025-06-02 on,
//     2026-11-06 among them, so no path leaves S1, S4 or S7.
//   - ...398 is exact from 2026-11-06 to 2026-11-08 at S2, confirmed by
//     S2 to S5, which agree, S5 fetched after Friday ended, and by S5 to
//     S8 for the weekend; and on 2026-11-10 at S8, unconfirmed, since
//     nothing comes after it. Its other days are not_whole: nothing covers
//     2026-08-04 on. The put is priced by its mark, -310.00, which adds 0
//     to the closes against Schwab's marks, so that the difference from
//     Schwab's figure is META's close against 603.40.
//   - The total is missing on every day, naming the accounts that are.
//   - The issues are one for each cause, by account, then by the days that
//     give that cause alone. That is not what fixing it would recover: a
//     day that no path reaches is never priced, so that a fix of not_whole
//     may bring other reasons of its days to light, as the put and
//     00507V109 would here, which only their anchors' marks price.
//
// Neither the basis of commit 7 nor the doubts and checks of commit 8
// change it. No split or share event of what the anchors hold is on or after
// 2022-04-29, VTI's Stock Split in ...783, whose ratio no anchor of ...783
// gives, and which another account holding VTI then with no credit of it
// would take for a split that it lacks a row of, leaving its days to
// mid-May 2022 unpriced (split_without_row), none of them valued here; so
// no day valued here has a question of basis, and every anchor's mark
// checks against its close (D26). The put held after its expiration is on
// anchors' days only, which D28 does not check; and no day is rebuilt, nor
// does a row fall in ...398's unconfirmed window, so no doubt or check of a
// path applies. The worthless decision (F3), not these commits, is what
// makes ...135 exact on its anchors' days (TestDemoWorthless).
//
// Left to itself, the series starts on 2026-11-06, the first day that a
// path reaches.
func TestDemoGolden(t *testing.T) {
	t.Parallel()
	in := demoInput(t)
	now := nyAt(t, "2026-11-11", 12, 0)
	s, err := Compute(in, Options{From: "2026-11-02", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if s.Version != Version || s.From != "2026-11-02" || s.To != "2026-11-10" || len(s.Accounts) != 3 {
		t.Fatalf("the series is of the rules %d, from %s to %s, of %d accounts", s.Version, s.From, s.To, len(s.Accounts))
	}
	accountDays(t, "...398", s, 1, map[string]string{
		"2026-11-02..2026-11-05": "missing not_whole",
		"2026-11-06..2026-11-08": "exact at S2",
		"2026-11-09":             "missing not_whole",
		"2026-11-10":             "exact at S8 unconfirmed",
	})
	accountDays(t, "...135", s, 2, map[string]string{
		"2026-11-02..2026-11-05": "missing not_whole",
		"2026-11-06..2026-11-08": "missing at S1 zero_mark",
		"2026-11-09":             "missing not_whole",
		"2026-11-10":             "missing at S7 zero_mark",
	})
	accountDays(t, "...783", s, 3, map[string]string{"2026-11-02..2026-11-10": "missing no_anchor"})

	// day returns a summary of the account's day d: its value or known
	// part, its cash, and Schwab's figure, with what it is made of.
	type day struct {
		value, known, cash                            string
		liquidation, diff, price, window, nextInitial string
	}
	figure := func(d Day) day {
		out := day{value: worth(d.Cents), known: worth(d.KnownCents), cash: worth(d.CashCents)}
		if f := d.Schwab; f != nil {
			out.liquidation, out.diff, out.nextInitial = worth(f.LiquidationCents), worth(f.DiffCents), worth(f.NextInitialCents)
			out.price, out.window = formatCents(f.PriceCents), formatCents(f.WindowCents)
		}
		return out
	}
	none := day{value: "nothing", known: "nothing", cash: "nothing"}
	friday398 := day{"5500.44", "nothing", "5210.44", "5503.84", "-3.40", "-3.40", "0.00", "5500.63"}
	friday135 := day{"nothing", "6993.83", "1532.17", "6997.68", "nothing", "0.00", "0.00", "6975.01"}
	for id, want := range map[int64]map[nytime.Date]day{
		1: {
			"2026-11-05": none, "2026-11-06": friday398, "2026-11-07": friday398, "2026-11-08": friday398, "2026-11-09": none,
			"2026-11-10": {"5505.94", "nothing", "5210.44", "5503.84", "2.10", "2.10", "0.00", "nothing"},
		},
		2: {
			"2026-11-05": none, "2026-11-06": friday135, "2026-11-07": friday135, "2026-11-08": friday135, "2026-11-09": none,
			"2026-11-10": {"nothing", "7004.76", "1532.17", "6997.68", "nothing", "0.00", "0.00", "nothing"},
		},
		3: {"2026-11-06": none, "2026-11-10": none},
	} {
		as := s.Accounts[id-1]
		for _, d := range as.Days {
			if w, ok := want[d.Day]; ok && figure(d) != w {
				t.Errorf("%s's %s is %+v, want %+v", as.Label, d.Day, figure(d), w)
			}
		}
	}
	for _, d := range []nytime.Date{"2026-11-06", "2026-11-10"} {
		var got []string
		for _, h := range s.Accounts[0].Days[slices.IndexFunc(s.Accounts[0].Days, func(x Day) bool { return x.Day == d })].Holdings {
			got = append(got, h.ID)
		}
		if got != nil {
			t.Errorf("...398's %s keeps its holdings %v, though no day's were asked for", d, got)
		}
	}
	valuedHoldings, err := Compute(in, Options{From: "2026-11-06", To: "2026-11-06", Now: now, Holdings: []nytime.Date{"2026-11-06"}})
	if err != nil {
		t.Fatal(err)
	}
	holdings := func(id int64) map[string]string {
		out := map[string]string{}
		for _, h := range valuedHoldings.Accounts[id-1].Days[0].Holdings {
			price := "unpriced"
			if h.Price != nil {
				price = h.Price.Source + " " + formatDollars(h.Price.PerUnit) + " " + h.Price.From
			}
			out[h.ID] = formatMicros(h.Micros) + " " + price + " " + worth(h.Cents) + " Schwab's " + worth(h.SchwabCents)
		}
		return out
	}
	for id, want := range map[int64]map[string]string{
		1: {
			"META":               "1 close 600.00 P4 600.00 Schwab's 603.40",
			"XYZ260619P00045000": "-2 mark 155.00 S2 -310.00 Schwab's -310.00",
		},
		2: {
			"00507V109": "10 unpriced nothing Schwab's 0.00",
			"AAPL":      "2.1788 close 228.00 P1 496.77 Schwab's 495.70",
			"SWVXX":     "1220.89 unit 1.00 S1 1220.89 Schwab's 1220.89",
			"VTI":       "12 close 312.00 P12 3744.00 Schwab's 3748.92",
		},
	} {
		if got := holdings(id); !reflect.DeepEqual(got, want) {
			t.Errorf("account %d's holdings on 2026-11-06 are\n%v\nwant\n%v", id, got, want)
		}
	}

	sameTotal(t, "the demo", s, map[nytime.Date]string{
		"2026-11-02": "missing known nothing account_missing A1 A2 A3",
		"2026-11-03": "missing known nothing account_missing A1 A2 A3",
		"2026-11-04": "missing known nothing account_missing A1 A2 A3",
		"2026-11-05": "missing known nothing account_missing A1 A2 A3",
		"2026-11-06": "missing known nothing account_missing A2 A3",
		"2026-11-07": "missing known nothing account_missing A2 A3",
		"2026-11-08": "missing known nothing account_missing A2 A3",
		"2026-11-09": "missing known nothing account_missing A1 A2 A3",
		"2026-11-10": "missing known nothing account_missing A2 A3",
	})
	if r := s.Total[4].Reasons[0].Text; r != "Schwab ...135 and Schwab ...783 have no value on the day, which the set's total needs" {
		t.Errorf("the total of 2026-11-06 is missing for %q", r)
	}
	if s.TotalFlows != nil || s.Accounts[0].Flows != nil {
		t.Errorf("the demo's flows of these days are %+v and %+v, want none", s.TotalFlows, s.Accounts[0].Flows)
	}

	run := func(from, to nytime.Date) [2]nytime.Date { return [2]nytime.Date{from, to} }
	// The not_whole issues' first day, 2026-11-02, is before every anchor's
	// market date, so that the paths back to it cross the days from
	// 2026-11-03.
	notWhole := notWholeFix("2026-11-03")
	want := []Issue{
		{
			AccountID: 1, Code: "not_whole", Runs: [][2]nytime.Date{run("2026-11-02", "2026-11-05"), run("2026-11-09", "2026-11-09")}, Days: 5, Recovers: 5,
			Text: "no carrier covers the days from 2026-08-04 on, so no path crosses it", Fix: notWhole,
		},
		{
			AccountID: 2, Code: "not_whole", Runs: [][2]nytime.Date{run("2026-11-02", "2026-11-05"), run("2026-11-09", "2026-11-09")}, Days: 5, Recovers: 5,
			Text: "no carrier covers the days from 2025-06-02 on, so no path crosses it", Fix: notWhole,
		},
		{
			AccountID: 2, Code: "zero_mark", IDs: []string{"00507V109"}, Refs: []string{"S1", "S7"},
			Runs: [][2]nytime.Date{run("2026-11-06", "2026-11-08"), run("2026-11-10", "2026-11-10")}, Days: 4, Recovers: 4,
			Text: "S1 and S7 value 00507V109 at 0, which is no price", Fix: zeroFix("2026-11-06"),
		},
		{
			AccountID: 3, Code: "no_anchor", Refs: []string{"S3", "S6", "S9"}, Runs: [][2]nytime.Date{run("2026-11-02", "2026-11-10")}, Days: 9, Recovers: 9,
			Text: "none of the account's snapshots anchors it: S3 (no_liquidation_value, positions_unchecked), " +
				"S6 (no_liquidation_value, positions_unchecked), S9 (no_liquidation_value, positions_unchecked)",
			Fix: "a snapshot with current balances: schwabtx snapshot, then schwabtx import",
		},
	}
	if !reflect.DeepEqual(s.Issues, want) {
		t.Errorf("the demo's issues are")
		for _, is := range s.Issues {
			t.Errorf("  %+v", is)
		}
		t.Errorf("want")
		for _, is := range want {
			t.Errorf("  %+v", is)
		}
	}
	if len(s.Stretches) != 4 || !slices.ContainsFunc(s.Stretches, func(x Stretch) bool { return x.From == "S2" && x.To == "S5" && x.Agrees && !x.Crossable }) {
		t.Errorf("the demo's stretches are %+v, want S1 to S4, S4 to S7, S2 to S5 and S5 to S8, each agreeing and none crossable", s.Stretches)
	}
	for _, x := range s.Stretches {
		if !x.Agrees || x.Crossable || x.CashCents != 0 || len(x.Micros) > 0 {
			t.Errorf("the demo's stretch %s to %s: %+v, want it to agree, with nothing unexplained, and not crossable", x.From, x.To, x)
		}
	}

	whole, err := Compute(in, Options{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if whole.From != "2026-11-06" || whole.To != "2026-11-10" {
		t.Errorf("the demo's series starts on %s and ends on %s, want 2026-11-06 to 2026-11-10", whole.From, whole.To)
	}
}

// With your decision that 00507V109 was worth nothing from 2026-11-06, the
// day of Schwab's first mark of it at 0, or from any day before (U5, as
// §12.2 of the design and revision F3 have it), the demo store's ...135 is
// exact on its anchors' days, as DM's run made it: 2026-11-06 to
// 2026-11-08 at S1, as ...398 is at S2, and 2026-11-10 at S7, unconfirmed,
// each noted worthless, and joined_by_id of AAPL and of VTI, which are
// each of two keys. Each is worth what TestDemoGolden shows known of it,
// its cash, AAPL and VTI at their closes, SWVXX at 1 and 00507V109 at 0
// from the key decided, and Schwab's figure beside it has a difference,
// the closes of AAPL and VTI against Schwab's marks, since the anchors'
// mark of 00507V109 at 0 adds nothing. The days that no path reaches,
// ...398's and ...783's days, and the other issues are as they were; the
// zero_mark issue is gone, and the total is missing for ...783 alone on
// the days that ...398 is exact.
func TestDemoWorthless(t *testing.T) {
	t.Parallel()
	now := nyAt(t, "2026-11-11", 12, 0)
	golden, err := Compute(demoInput(t), Options{From: "2026-11-02", Now: now, Holdings: []nytime.Date{"2026-11-06"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, day := range []nytime.Date{"2026-11-06", "2026-11-02"} {
		in := demoInput(t)
		v := in.Instruments["00507V109"]
		v.Worthless = []history.ValWorthless{{Key: "c:00507V109", Day: day}}
		in.Instruments["00507V109"] = v
		s, err := Compute(in, Options{From: "2026-11-02", Now: now, Holdings: []nytime.Date{"2026-11-06"}})
		if err != nil {
			t.Fatal(err)
		}
		what := "...135, worthless from " + string(day)
		accountDays(t, what, s, 2, map[string]string{
			"2026-11-02..2026-11-05": "missing not_whole",
			"2026-11-06..2026-11-08": "exact at S1 worthless joined_by_id joined_by_id",
			"2026-11-09":             "missing not_whole",
			"2026-11-10":             "exact at S7 unconfirmed worthless joined_by_id joined_by_id",
		})
		for _, c := range []struct {
			day                         nytime.Date
			value, diff, price, initial string
		}{
			{"2026-11-06", "6993.83", "-3.85", "-3.85", "6975.01"},
			{"2026-11-08", "6993.83", "-3.85", "-3.85", "6975.01"},
			{"2026-11-10", "7004.76", "7.08", "7.08", "nothing"},
		} {
			d := s.Accounts[1].Days[slices.IndexFunc(s.Accounts[1].Days, func(x Day) bool { return x.Day == c.day })]
			diff, price, initial := "nothing", "0.00", "nothing"
			if f := d.Schwab; f != nil {
				diff, price, initial = worth(f.DiffCents), formatCents(f.PriceCents), worth(f.NextInitialCents)
			}
			if worth(d.Cents) != c.value || worth(d.KnownCents) != "nothing" || diff != c.diff || price != c.price || initial != c.initial {
				t.Errorf("%s: %s is worth %s, known %s, Schwab's difference %s, of prices %s, next initial %s; want %s, nothing, %s, %s, %s",
					what, c.day, worth(d.Cents), worth(d.KnownCents), diff, price, initial, c.value, c.diff, c.price, c.initial)
			}
		}
		friday := s.Accounts[1].Days[slices.IndexFunc(s.Accounts[1].Days, func(x Day) bool { return x.Day == "2026-11-06" })]
		i := slices.IndexFunc(friday.Holdings, func(h Holding) bool { return h.ID == "00507V109" })
		if h := friday.Holdings[i]; h.Price == nil || *h.Price != (Price{Source: "unit", Session: "2026-11-06", From: "K:c:00507V109"}) ||
			!sameCents(h.Cents, new(int64(0))) || !sameCents(h.SchwabCents, new(int64(0))) {
			t.Errorf("%s: 00507V109 on 2026-11-06 is priced %+v, worth %s, Schwab's %s; want a unit of 0 from K:c:00507V109, 0.00 and 0.00",
				what, h.Price, worth(h.Cents), worth(h.SchwabCents))
		}
		for _, k := range []int{0, 2} {
			if !reflect.DeepEqual(s.Accounts[k], golden.Accounts[k]) {
				t.Errorf("%s: %s's days differ from the demo's without the decision", what, s.Accounts[k].Label)
			}
		}
		want := slices.DeleteFunc(slices.Clone(golden.Issues), func(is Issue) bool { return is.Code == "zero_mark" })
		if len(want) != len(golden.Issues)-1 || !reflect.DeepEqual(s.Issues, want) {
			t.Errorf("%s: the issues are %+v, want the demo's but its zero_mark, %+v", what, s.Issues, want)
		}
		sameTotal(t, what, s, map[nytime.Date]string{
			"2026-11-02": "missing known nothing account_missing A1 A2 A3",
			"2026-11-03": "missing known nothing account_missing A1 A2 A3",
			"2026-11-04": "missing known nothing account_missing A1 A2 A3",
			"2026-11-05": "missing known nothing account_missing A1 A2 A3",
			"2026-11-06": "missing known nothing account_missing A3",
			"2026-11-07": "missing known nothing account_missing A3",
			"2026-11-08": "missing known nothing account_missing A3",
			"2026-11-09": "missing known nothing account_missing A1 A2 A3",
			"2026-11-10": "missing known nothing account_missing A3",
		})
	}
}
