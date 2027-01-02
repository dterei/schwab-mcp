package history

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dterei/schwab-mcp/internal/nytime"
)

// newGainsFile returns an export of its id and time that covers the days
// from and to, "" for none.
func newGainsFile(id int64, at, from, to string) *gainsFile {
	return &gainsFile{
		id: id, ref: fmt.Sprintf("F%d", id), at: at, from: nytime.Date(from), to: nytime.Date(to), shares: map[symbolDay]closedShares{},
	}
}

// lot returns a lot of account 1 that f has, and shows.
func (f *gainsFile) lot(ref, symbol, term, closed string, quantity, proceeds, cost int64) gainsLot {
	f.addLot(symbol, nytime.Date(closed), &quantity)
	return gainsLot{account: 1, file: f, ref: ref, symbol: symbol, term: term, closed: nytime.Date(closed), proceeds: &proceeds, cost: &cost}
}

func gainsText(g Gains) string {
	cells := []string{fmt.Sprint(g.Lots, " ", g.NotKnown)}
	for _, s := range []Sum{g.Proceeds, g.Cost, g.DisallowedLoss, g.Gain} {
		cell := "-"
		if v := s.Value(); v != nil {
			cell = formatCents(*v)
		}
		cells = append(cells, cell)
	}
	return strings.Join(cells, " ")
}

// A lot's gain is the same whichever way its export writes a wash sale, and
// not known, never a guess, when the export lacks what it takes: both whether
// or not days may lack lots, and of 0.00 too.
func TestGainsOfLot(t *testing.T) {
	t.Parallel()
	c := func(n int64) *int64 { return &n }
	const unknown = "1 1 - - - -"
	for _, x := range []struct {
		name string
		lot  gainsLot
		want string // the lots, those not known, the proceeds, the cost, the disallowed loss and the gain
	}{
		{"a gain", gainsLot{proceeds: c(12000), cost: c(10000)}, "1 0 120.00 100.00 0.00 20.00"},
		{"an option that expired", gainsLot{proceeds: c(0), cost: c(12566)}, "1 0 0.00 125.66 0.00 -125.66"},
		{"nothing for nothing", gainsLot{proceeds: c(0), cost: c(0)}, "1 0 0.00 0.00 0.00 0.00"},
		{"a wash sale of a part", gainsLot{proceeds: c(4600), cost: c(5200), disallowed: c(200), washSale: true}, "1 0 46.00 52.00 2.00 -4.00"},
		{"one of the whole loss", gainsLot{proceeds: c(8000), cost: c(10000), disallowed: c(2000), washSale: true}, "1 0 80.00 100.00 20.00 0.00"},
		{"one that disallows nothing", gainsLot{proceeds: c(3600), cost: c(4400), disallowed: c(0), washSale: true}, "1 0 36.00 44.00 0.00 -8.00"},
		{"one without a loss", gainsLot{proceeds: c(4400), cost: c(4400), washSale: true}, "1 0 44.00 44.00 0.00 0.00"},
		{"a disallowed loss alone", gainsLot{proceeds: c(4600), cost: c(5200), disallowed: c(200)}, "1 0 46.00 52.00 2.00 -4.00"},
		{"no proceeds", gainsLot{cost: c(20000)}, unknown},
		{"no cost", gainsLot{proceeds: c(20000)}, unknown},
		{"a wash sale at a loss that it does not split", gainsLot{proceeds: c(3600), cost: c(4400), washSale: true}, unknown},
		{"more than the loss", gainsLot{proceeds: c(8000), cost: c(9900), disallowed: c(2000), washSale: true}, unknown},
		{"a disallowed loss below 0", gainsLot{proceeds: c(3600), cost: c(4400), disallowed: c(-100), washSale: true}, unknown},
	} {
		for _, whole := range []bool{true, false} {
			g := gainsOfLot(&x.lot)
			g.settle(whole)
			if got := gainsText(g); got != x.want {
				t.Errorf("%s, the days whole %t: %s, want %s", x.name, whole, got, x.want)
			}
		}
	}
}

// Of the exports that cover a lot's day, or have a lot of its symbol closed on
// it, those newer than the one that shows it lack it: newer by their times, and
// by their ids when those are equal. One restates it when it has as many shares
// of its symbol closed on that day, all of them read.
func TestInNewer(t *testing.T) {
	t.Parallel()
	const day, at, later = "2026-05-22", "2026-07-06T14:47:11.000Z", "2026-07-20T14:47:12.000Z"
	has := func(f *gainsFile, symbol string, quantities ...int64) *gainsFile {
		for _, q := range quantities {
			f.lot("", symbol, "", day, q, 0, 0)
		}
		return f
	}
	unread := func(f *gainsFile) *gainsFile {
		f.addLot("ABCD", day, nil)
		return f
	}
	newer := func(id int64, at string) *gainsFile { return newGainsFile(id, at, day, day) }
	for _, c := range []struct {
		name   string
		shares int64
		twin   bool // its export has a lot like it
		unread bool // and one whose quantity could not be read
		others []*gainsFile
		want   string
	}{
		{name: "an older export", shares: 10, others: []*gainsFile{has(newer(9, "2026-07-01T14:47:12.000Z"), "ABCD", 10)}},
		{name: "one of its time, but a lower id", shares: 10, others: []*gainsFile{has(newer(4, at), "ABCD", 10)}},
		{name: "one of its time, and a higher id", shares: 10, others: []*gainsFile{has(newer(6, at), "ABCD", 10)}, want: "lacked restated"},
		{name: "a newer one with as many in two lots", shares: 10, others: []*gainsFile{has(newer(4, later), "abcd ", 4, 6)}, want: "lacked restated"},
		{name: "with fewer", shares: 10, twin: true, others: []*gainsFile{has(newer(6, later), "ABCD", 10)}, want: "lacked"},
		{name: "with as many of another symbol", shares: 10, others: []*gainsFile{has(newer(6, later), "QRS", 10)}, want: "lacked"},
		{name: "with a quantity not read", shares: 10, others: []*gainsFile{unread(has(newer(6, later), "ABCD", 10))}, want: "lacked"},
		{name: "a quantity not read beside it", shares: 10, unread: true, others: []*gainsFile{has(newer(6, later), "ABCD", 10)}, want: "lacked"},
		{name: "neither read", shares: 10, unread: true, others: []*gainsFile{unread(has(newer(6, later), "ABCD", 10))}, want: "lacked"},
		{name: "a lot of no shares, and none", others: []*gainsFile{newer(6, later)}, want: "lacked"},
		{name: "ones that cover other days", shares: 10, others: []*gainsFile{
			newGainsFile(6, later, "2026-05-23", "2026-07-19"), newGainsFile(7, later, "2026-01-01", "2026-05-21"), newGainsFile(8, later, "", ""),
		}},
		{name: "one of that very day, which it does not cover", shares: 10, others: []*gainsFile{
			has(newGainsFile(6, later, "2026-01-01", "2026-05-21"), "ABCD", 4, 6),
		}, want: "lacked restated"},
		{name: "one cut on that day, with fewer", shares: 10, others: []*gainsFile{
			has(newGainsFile(6, later, "2026-05-23", "2026-07-19"), "ABCD", 4),
		}, want: "lacked"},
		{name: "one cut on that day, with as many", shares: 10, others: []*gainsFile{
			has(newGainsFile(6, later, "2026-05-23", "2026-07-19"), "ABCD", 4, 6),
		}, want: "lacked restated"},
		{name: "two, the first of which restates it", shares: 10, others: []*gainsFile{has(newer(6, later), "ABCD", 10), newer(7, later)}, want: "lacked restated"},
		{name: "two, the first of which covers the day", shares: 10, others: []*gainsFile{newer(6, later), newGainsFile(7, later, "", "")}, want: "lacked"},
	} {
		own := newGainsFile(5, at, "2026-01-01", "2026-07-05")
		l := own.lot("L1", "ABCD", "", day, c.shares, 0, 0)
		if c.twin {
			has(own, "ABCD", c.shares)
		}
		if c.unread {
			unread(own)
		}
		lacked, restated := l.inNewer(append(c.others, own))
		var got []string
		if lacked {
			got = append(got, "lacked")
		}
		if restated {
			got = append(got, "restated")
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// Not every sale closes a holding, and not only sales do.
func TestCloses(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name                          string
		source, category, description string
		action, effect, pair          string
		security                      string
		cents                         int64
		want                          bool
	}{
		{name: "a sale", source: "file", category: "sell", action: "Sell", want: true},
		{name: "a sale of the API's, without a word on it", source: "api", category: "sell", want: true},
		{name: "a purchase", source: "file", category: "buy", action: "Buy", security: "s:FILE:XYZ", cents: -10000},
		{name: "a short sale", source: "file", category: "sell", action: "Sell Short"},
		{name: "an option written", source: "api", category: "sell", action: "Sell to Open"},
		{name: "a cover", source: "file", category: "buy", action: "Buy to Cover", want: true},
		{name: "an option bought back", source: "api", category: "buy", action: "Buy to Close", want: true},
		{name: "one sold in a roll booked as a purchase", source: "api", category: "buy", action: "Sell to Close", want: true},
		{name: "a leg that opens, whatever the Action", source: "api", category: "sell", action: "Sell", effect: "OPENING"},
		{name: "a leg that closes", source: "api", category: "buy", effect: "CLOSING", want: true},
		{name: "an expiration", source: "file", category: "other", action: "Expired", want: true},
		{name: "one of the API's", source: "api", category: "other", description: "Removed due to Expiration XYZ 06/19/2026 15.00 C", want: true},
		{name: "an assignment", source: "file", category: "other", action: "Assigned", description: "Removed due to Expiration"},
		{name: "one settled in cash", source: "file", category: "other", action: "Assigned", security: "s:FILE:XYZ", cents: -123500, want: true},
		{name: "an Action not known, for cash", source: "file", category: "other", action: "Cash Tender", security: "s:FILE:XYZ", cents: 10000, want: true},
		{name: "one that names no security", source: "file", category: "other", action: "Cash Tender", cents: 10000},
		{name: "income on lent shares", source: "file", category: "other", action: "Schwab Sub Inc Cr", security: "s:FILE:XYZ", cents: 75},
		{name: "a split", source: "file", category: "other", action: "Stock Split", security: "s:FILE:XYZ"},
		{name: "cash in lieu", source: "file", category: "sell", action: "Cash In Lieu", want: true},
		{name: "cash in lieu that the API words as a dividend", source: "api", category: "dividend", action: "Cash In Lieu", want: true},
		{name: "a merger for cash", source: "api", category: "dividend", action: "Cash Merger", want: true},
		{name: "a dividend", source: "api", category: "dividend", action: "Cash Dividend"},
		{name: "a sale that was cancelled", source: "file", category: "sell", action: "Sell", pair: "reversal"},
		{name: "its cancel", source: "file", category: "sell", action: "Cancel Sell"},
		{name: "the API's cancel", source: "api", category: "buy", action: "Cancel Sell", effect: "CLOSING"},
	} {
		x := LedgerRow{
			Source: c.source, Category: c.category, Description: c.description, PairKind: c.pair,
			SecurityKey: c.security, AmountCents: &c.cents,
		}
		if got := closes(&x, normalAction(c.action), c.effect); got != c.want {
			t.Errorf("%s: closes %t, want %t", c.name, got, c.want)
		}
	}
}

// The groups add up to the total; a lot that a newer export restates is in no
// figure, and one without a known gain in no sum; each doubt is said; and days
// that no export covers are said to lack lots only where the ledger closes a
// holding, or may lack a row that does.
func TestGainsOf(t *testing.T) {
	t.Parallel()
	const at, later = "2026-06-01T14:00:00.000Z", "2026-06-02T14:00:00.000Z"
	older, newer := newGainsFile(1, at, "2026-01-01", "2026-05-31"), newGainsFile(2, later, "2026-05-22", "2026-05-22")
	undated := []*gainsFile{
		newGainsFile(3, later, "2026-01-01", "2026-01-01"), newGainsFile(4, later, "", ""), newGainsFile(5, later, "2025-01-01", "2025-12-31"),
		newGainsFile(6, later, "2026-07-01", "2026-07-31"), newGainsFile(7, later, "2026-06-30", "2026-07-31"),
	}
	for _, f := range undated {
		f.undated = true
	}
	lots := []gainsLot{
		older.lot("L1", "XYZ 06/19/2026 15.00 C", "Short Term", "2026-01-05", 2, 1000, 400),
		older.lot("L2", "QRS", "", "2026-01-06", 8, 20000, 0),
		older.lot("L3", "XYZ", "LONG TERM", "2026-01-07", 5, 9000, 12200),
		older.lot("L4", "ABCD", "Short Term", "2026-01-08", 5, 3100, 3000),
		older.lot("L5", "ABCD", "Unknown", "2026-01-09", 1, 700, 650),
		older.lot("L6", "OLD", "Short Term", "2026-05-22", 3, 800, 710),
		older.lot("L7", "EFG", "Short Term", "2026-05-23", 1, 100, 190),
		older.lot("L8", "ABCD", "Short Term", "2026-05-22", 10, 900, 100), // two lots of a newer export restate it
		newer.lot("L9", "ABCD", "Short Term", "2026-05-22", 4, 360, 400),
		newer.lot("L10", "ABCD", "Short Term", "2026-05-22", 6, 540, 600),
	}
	lots[1].cost = nil
	for i, gain := range map[int]int64{2: -3200, 8: 0} { // as either way of writing a wash sale has it
		lots[i].washSale, lots[i].disallowed, lots[i].gain = true, new(int64(200)), &gain
	}
	lots[8].disallowed = new(int64(40))
	lots[1].gain, lots[3].gain, lots[4].unsure, lots[5].key = new(int64(15000)), new(int64(200)), true, "i:5"

	q := ReportQuery{From: "2026-01-01", To: "2026-06-30", last: "2026-07-31"}
	in := &gainsInput{
		reportInput: &reportInput{
			ReportQuery: q, names: &portable{securities: map[string]portableSecurity{"i:5": {symbol: "GONE"}}},
			coverage: []ExportCoverage{
				{AccountID: 1, Source: "realized", From: "2026-01-01", To: "2026-05-31"},
				{AccountID: 1, Source: "file", From: "2026-01-01", To: "2026-07-31"},
				{AccountID: 2, Source: "file", From: "2026-01-01", To: "2026-07-05"},
				{AccountID: 3, Source: "api", From: "2026-01-01", To: "2026-07-05"},
				{AccountID: 4, Source: "file", From: "2026-01-01", To: "2026-07-04"},
				{AccountID: 4, Source: "file_unknown", From: "2026-01-01", To: "2026-07-31"},
				{AccountID: 5, Source: "realized", From: "2026-01-01", To: "2026-06-29"},
				{AccountID: 5, Source: "file", From: "2026-01-01", To: "2026-07-31"},
				{AccountID: 6, Source: "realized", From: "2026-02-01", To: "2026-05-31"},
				{AccountID: 6, Source: "file", From: "2026-01-01", To: "2026-07-31"},
				{AccountID: 7, Source: "realized", From: "2026-01-01", To: "2026-06-30"},
				{AccountID: 8, Source: "realized", From: "2026-03-01", To: "2026-03-01"},
				{AccountID: 9, Source: "api", From: "2026-02-01", To: "2026-03-31"},
			},
			undated: map[int64][]undatedFile{
				5: {{"F8", [2]nytime.Date{"2026-06-30", "2026-06-30"}}}, 6: {{"F9", [2]nytime.Date{"2026-02-01", "2026-05-31"}}},
			},
		},
		lots: lots, files: map[int64][]*gainsFile{1: {older, newer}, 7: undated},
		effects: map[portableKey]string{{2, "T3"}: "OPENING", {3, "T4"}: "CLOSING"},
	}
	for id := range int64(9) {
		start, end := nytime.Date(""), nytime.Date("")
		if id >= 7 {
			start, end = "2026-02-01", "2026-03-31"
		}
		in.accounts = append(in.accounts, newReportAccount(q, portableAccount{id: id + 1, masked: strconv.FormatInt(id+1, 10)}, start, end))
	}
	for _, x := range []struct {
		account                  int64
		ref, day, kind, category string
	}{
		{1, "C1", "2026-06-01", "Sell", "sell"},
		{2, "C1", "2026-06-02", "Buy", "buy"},
		{2, "C2", "2026-06-02", "Sell Short", "sell"},
		{2, "T3", "2026-06-02", "TRADE", "sell"},
		{3, "T4", "2026-06-30", "TRADE", "buy"},
		{6, "C1", "2026-05-31", "Sell", "sell"},
	} {
		row := incomeRow(x.ref, x.day, x.kind, x.category, "XYZ", 100, 0)
		row.AccountID, row.Counted = x.account, false
		in.rows = append(in.rows, row)
	}

	r := gainsOf(in)
	var got []string
	for _, a := range r.Accounts {
		got = append(got, a.Masked+": "+gainsText(a.Gains))
	}
	for _, g := range slices.Concat(r.Terms, r.Symbols) {
		got = append(got, g.Name+": "+gainsText(g.Gains))
	}
	got = append(got, "total: "+gainsText(r.Total))
	for _, w := range r.Warnings {
		got = append(got, fmt.Sprintf("%d %s %s", w.AccountID, w.Code, w.Text))
	}
	const missing = ", when holdings may have closed, so lots may be missing: export the Lot Details of those days, or of a longer period " +
		"if they have none, then schwabtx import FILE"
	want := []string{
		"1: 9 1 156.00 181.50 2.40 -23.10",
		"2: 0 0 0.00 0.00 0.00 0.00", // it only opened holdings
		"3: 0 0 - - - -",
		"4: 0 0 - - - -",             // a sale of 30 June could be posted on 5 July
		"5: 0 0 - - - -",             // a row without a date could be a sale of 30 June
		"6: 0 0 0.00 0.00 0.00 0.00", // it closed one between the days that no export covers
		"7: 0 0 - - - -",             // covered, but for a lot without a date
		"8: 0 0 - - - -",
		"9: 0 0 0.00 0.00 0.00 0.00", // open from February to March, all of it held
		"short: 6 0 59.00 53.00 0.40 6.40",
		"long: 1 0 90.00 122.00 2.00 -30.00",
		"not_said: 2 1 7.00 6.50 0.00 0.50",
		"XYZ: 2 0 100.00 126.00 2.00 -24.00",
		"ABCD: 4 0 47.00 46.50 0.40 0.90",
		"EFG: 1 0 1.00 1.90 0.00 -0.90",
		"GONE: 1 0 8.00 7.10 0.00 0.90",
		"QRS: 1 1 - - - -",
		"total: 9 1 156.00 181.50 2.40 -23.10",
		"1 not_whole no Realized Gain/Loss export covers 2026-06-01 to 2026-06-30" + missing,
		"1 no_gain gain not known, so in no sum: the export lacks the proceeds, the cost or a wash sale's disallowed loss, or that " +
			"loss does not fit them: proceeds 200.00 (L2)",
		"1 not_in_newer counted, though a newer export of its day lacks it: export the days of each file that has it (schwabtx status " +
			"REF names them) again, import that, and if it lacks the lot too, schwabtx import -forget each of those files: proceeds " +
			"8.00, gain 0.90 (L6)",
		"1 sources_differ counted, though your exports disagree about what it is a lot of (schwabtx status REF shows how): proceeds " +
			"7.00, gain 0.50 (L5)",
		"1 gain_differs counted at proceeds less cost plus the disallowed loss, though the export gives another gain (schwabtx status " +
			"REF shows it): proceeds 31.00, gain 1.00 (L4)",
		"3 not_whole no Realized Gain/Loss export covers 2026-01-01 to 2026-06-30" + missing,
		"4 not_whole no Realized Gain/Loss export covers 2026-01-01 to 2026-06-30" + missing,
		"5 not_whole no Realized Gain/Loss export covers 2026-06-30 to 2026-06-30" + missing,
		"7 undated_rows lots without a date, which may be of these days, so in no figure: export the file's days again, import that, " +
			"then schwabtx import -forget REF: F3, F4, F7",
		"8 not_whole no Realized Gain/Loss export covers 2026-02-01 to 2026-02-28" + missing,
		"8 not_whole no Realized Gain/Loss export covers 2026-03-02 to 2026-03-31" + missing,
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// Without a lot, the total is 0.00 only when no account may lack one.
	in.lots = nil
	all := gainsText(gainsOf(in).Total)
	in.accounts = in.accounts[8:]
	if last := gainsText(gainsOf(in).Total); all != "0 0 - - - -" || last != "0 0 0.00 0.00 0.00 0.00" {
		t.Errorf("without a lot, the total is %s, and %s of the last account alone", all, last)
	}
}
