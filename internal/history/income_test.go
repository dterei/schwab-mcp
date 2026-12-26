package history

import (
	"slices"
	"strings"
	"testing"

	"github.com/dterei/schwab-mcp/internal/nytime"
)

// incomeRow returns a counted row of account 1, an API row when its ref is a
// T, with its amount and fees.
func incomeRow(ref, day, kind, category, symbol string, amount, fees int64) LedgerRow {
	gross, source := amount+fees, "file"
	if ref[0] == 'T' {
		source = "api"
	}
	return LedgerRow{
		AccountID: 1, Ref: ref, Day: nytime.Date(day), Source: source, Kind: kind, Category: category, Symbol: symbol,
		Counted: true, AmountCents: &amount, FeesCents: &fees, GrossCents: &gross,
	}
}

// unread returns x with an amount that the store could not read exactly.
func unread(x LedgerRow) LedgerRow {
	x.AmountCents, x.GrossCents = nil, nil
	return x
}

func incomeText(in Income) string {
	var cells []string
	for _, s := range in {
		cell := "-"
		if v := s.Value(); v != nil {
			cell = formatCents(*v)
		}
		cells = append(cells, cell)
	}
	return strings.Join(cells, " ")
}

// Each kind of row adds to the figures that it should, once, signed as its
// cash moved.
func TestIncomeOfRow(t *testing.T) {
	t.Parallel()
	row := func(ref, kind, category string, amount, fees int64) LedgerRow {
		return incomeRow(ref, "", kind, category, "", amount, fees)
	}
	cancelled := row("C1", "Sell", "sell", 998, 2)
	cancelled.PairKind = "reversal"
	for _, c := range []struct {
		name   string
		row    LedgerRow
		linked string // the Action of an API row's History row
		want   string // the figures, in the order of IncomeNames
	}{
		{"a dividend, before a fee of its own", row("C1", "Cash Dividend", "dividend", 950, 50), "", "10.00 0.00 0.00 0.00 -0.50 0.00 9.50 0.00"},
		{"an event's cash that its leg gives as a cost", row("T1", "DIVIDEND_OR_INTEREST", "dividend", 2500, -2500), "", "25.00 0.00 0.00 0.00 0.00 0.00 25.00 0.00"},
		{"interest paid", row("T1", "DIVIDEND_OR_INTEREST", "interest", -410, 0), "", "0.00 0.00 -4.10 0.00 0.00 0.00 -4.10 0.00"},
		{"margin interest given back", row("C1", "Margin Interest", "interest", 100, 0), "", "0.00 0.00 1.00 0.00 0.00 0.00 1.00 0.00"},
		{"interest taken back", row("C1", "Credit Interest", "interest", -10, 0), "", "0.00 -0.10 0.00 0.00 0.00 0.00 -0.10 0.00"},
		{"bank interest taken back", row("C1", "Bank Interest", "interest", -10, 0), "", "0.00 -0.10 0.00 0.00 0.00 0.00 -0.10 0.00"},
		{"bond interest taken back", row("C1", "Bond Interest", "interest", -10, 0), "", "0.00 -0.10 0.00 0.00 0.00 0.00 -0.10 0.00"},
		{"a refund of tax", row("T1", "JOURNAL", "tax", 40, 0), "", "0.00 0.00 0.00 0.40 0.00 0.00 0.40 0.00"},
		{"a tax row's own fee", row("C1", "NRA Tax Adj", "tax", -1040, 40), "", "0.00 0.00 0.00 -10.00 -0.40 0.00 -10.40 0.00"},
		{"a fee that both columns hold", row("C1", "Wire Fee", "fee", -2500, 2500), "", "0.00 0.00 0.00 0.00 -25.00 0.00 -25.00 0.00"},
		{"a wire's own fee", row("C1", "Wire Sent", "withdrawal", -101500, 1500), "", "0.00 0.00 0.00 0.00 -15.00 0.00 -15.00 0.00"},
		{"a deposit's own fee", row("C1", "Wire Funds Received", "deposit", 98500, 1500), "", "0.00 0.00 0.00 0.00 -15.00 0.00 -15.00 0.00"},
		{"a journal's own fee", row("C1", "Journal", "journal", -101500, 1500), "", "0.00 0.00 0.00 0.00 -15.00 0.00 -15.00 0.00"},
		{"a trade's fee", row("T1", "TRADE", "sell", 9935, 65), "", "0.00 0.00 0.00 0.00 0.00 -0.65 -0.65 0.00"},
		{"a trade's fee not read", LedgerRow{Source: "file", Category: "sell", GrossCents: new(int64(1000))}, "", "0.00 0.00 0.00 0.00 0.00 - - 0.00"},
		{"an assignment's fee", row("C1", "Assigned", "other", -65, 65), "", "0.00 0.00 0.00 0.00 0.00 -0.65 -0.65 0.00"},
		{"a cancelled trade's fee, which came back", cancelled, "", "0.00 0.00 0.00 0.00 0.00 0.00 0.00 0.00"},
		{"a cancel without its trade", row("C1", "Cancel Sell", "sell", -998, 2), "", "0.00 0.00 0.00 0.00 0.00 0.00 0.00 0.00"},
		{"an API cancel, which gives its fee back", row("T1", "TRADE", "sell", 100695, -695), "Cancel Buy", "0.00 0.00 0.00 0.00 0.00 6.95 6.95 0.00"},
		{"a return of capital", row("C1", "Return Of Capital", "dividend", 900, 0), "", "0.00 0.00 0.00 0.00 0.00 0.00 0.00 9.00"},
		{"one that its History row names", row("T1", "DIVIDEND_OR_INTEREST", "dividend", 900, 0), "Return Of Capital", "0.00 0.00 0.00 0.00 0.00 0.00 0.00 9.00"},
		{"interest not read", unread(row("T1", "DIVIDEND_OR_INTEREST", "interest", 0, 0)), "", "0.00 - - 0.00 0.00 0.00 - 0.00"},
		{"margin interest not read", unread(row("C1", "Margin Interest", "interest", 0, 0)), "", "0.00 0.00 - 0.00 0.00 0.00 - 0.00"},
	} {
		in := reportInput{linked: map[portableKey]linkedRow{{1, "T1"}: {action: c.linked}}}
		if got := incomeText(incomeOfRow(&c.row, in.action(&c.row))); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

// Each grouping adds up to the total; a figure without a row is 0 only when
// no row waits for it and the days are held whole, with those on which late
// rows would come; a guess gives way to the History row; and each doubt is
// said, but none of a row that you booked.
func TestIncomeOf(t *testing.T) {
	t.Parallel()
	flagged := func(flag string, x LedgerRow) LedgerRow {
		x.Flags = []string{flag}
		return x
	}
	waits := func(x LedgerRow) LedgerRow {
		x.Counted = false
		return x
	}
	by := func(rule string, account int64, x LedgerRow) LedgerRow {
		x.Rule, x.AccountID = rule, account
		return x
	}
	option := incomeRow("C5", "2026-01-05", "Buy", "buy", "BRKB  260619C00500000", -10065, 65)
	option.SecurityKey = "i:91"
	const event, wording = "DIVIDEND_OR_INTEREST", "unknown_wording"
	q := ReportQuery{From: "2025-12-01", To: "2026-04-30", last: "2026-06-30"}
	r := incomeOf(&reportInput{
		ReportQuery: q, names: &portable{securities: map[string]portableSecurity{"i:91": {assetType: "OPTION", symbol: option.Symbol, underlying: "BRK/B"}}},
		accounts: []reportAccount{
			newReportAccount(q, portableAccount{id: 1, masked: "...135"}, "", ""),
			newReportAccount(q, portableAccount{id: 2, masked: "...398"}, "2026-03-01", "2026-04-02"),
			newReportAccount(q, portableAccount{id: 3, masked: "...783"}, "2026-04-01", "2026-04-02"),
			newReportAccount(q, portableAccount{id: 4, masked: "...246"}, "", "2025-12-05"),
		},
		coverage: []ExportCoverage{
			{AccountID: 1, Source: "file", From: "2025-12-01", To: "2026-03-02"},
			{AccountID: 1, Source: "file_unknown", From: "2026-03-03", To: "2026-05-04"},
			{AccountID: 2, Source: "api", From: "2026-03-01", To: "2026-04-02"},
			{AccountID: 3, Source: "file_filtered", From: "2026-04-01", To: "2026-04-02"},
			{AccountID: 3, Source: "api_file", From: "2026-04-01", To: "2026-04-02"},
			{AccountID: 4, Source: "file", From: "2025-12-01", To: "2025-12-05"},
		},
		undated: map[int64][]undatedFile{4: {{"F9", [2]nytime.Date{"2025-12-01", "2025-12-05"}}}},
		rows: []LedgerRow{
			option,
			waits(incomeRow("C1", "2026-01-13", "Cash Dividend", "dividend", "VTI", 400, 0)),
			waits(incomeRow("C2", "2026-01-13", "Return Of Capital", "dividend", "VTI", 900, 0)),
			waits(incomeRow("C4", "2026-01-13", "Buy", "buy", "FREE", -100, 0)), // adds to no figure
			waits(incomeRow("C9", "2026-01-14", "Cancel Buy", "buy", "VTI", 100695, 695)),
			flagged("unpaired_reversal", incomeRow("C10", "2026-01-15", "Cancel Sell", "sell", "VTI", -998, 2)),
			incomeRow("C14", "2026-01-15", "Cancel Sell", "sell", "VTI", -998, 2), // paired with its trade
			flagged("late_api_row", incomeRow("C3", "2026-02-10", "Cash Dividend", "dividend", "VTI", 2500, 0)),
			incomeRow("C6", "2026-02-11", "Promotional Award", "other", "", 5000, 0),
			waits(unread(incomeRow("C11", "2026-02-11", "Promotional Award", "other", "", 0, 0))),
			incomeRow("C12", "2026-02-11", "Promotional Award", "other", "", 0, 0),
			unread(incomeRow("C13", "2026-02-11", "Return Of Capital", "dividend", "VTI", 0, 50)),
			flagged(wording, incomeRow("T2", "2026-02-20", event, "interest", "", -40, 0)),
			// History rows are linked to these three.
			flagged(wording, incomeRow("T5", "2026-02-20", event, "interest", "", -40, 0)),
			incomeRow("T8", "2026-02-20", "WIRE_OUT", "withdrawal", "", -2500, 0),
			incomeRow("T9", "2026-02-20", "MEMORANDUM", "other", "", 500, 0),
			unread(incomeRow("T4", "2026-03-02", event, "interest", "", 0, 0)),
			by("doi.dividend", 2, waits(unread(incomeRow("C7", "2026-03-04", "Cash Dividend", "dividend", "VTI", 0, 0)))),
			by("user", 2, flagged(wording, incomeRow("T6", "2026-03-05", event, "interest", "", 30, 0))),
			by("user", 2, incomeRow("T10", "2026-03-05", event, "other", "", 900, 0)),
			by("journal.sweep", 2, incomeRow("T7", "2026-03-05", "JOURNAL", "other", "", 5000, 0)),
		},
		linked: map[portableKey]linkedRow{
			{1, "T5"}: {"tax", "Foreign Tax Paid"}, {1, "T8"}: {"fee", "Wire Fee"}, {1, "T9"}: {"interest", "Bank Interest"},
			{2, "T6"}: {"tax", "Foreign Tax Paid"}, {2, "T10"}: {"dividend", "Cash Dividend"},
		},
	})
	if !r.Months[1].Income[ReturnOfCapital].Any() {
		t.Error("a return of capital that waits, in 2026-01, is not said to be any")
	}
	var got []string
	for _, a := range r.Accounts {
		got = append(got, a.Masked+" "+incomeText(a.Income))
	}
	for _, g := range slices.Concat(r.Months, r.Symbols) {
		got = append(got, g.Name+" "+incomeText(g.Income))
	}
	got = append(got, "total "+incomeText(r.Total))
	for _, w := range r.Warnings {
		got = append(got, w.Code+" "+w.Text)
	}
	const missing = ", so rows of those days, or late ones of the 5 days before, may be missing: export as JSON from the last " +
		"transaction before them on, every type and no symbol, then schwabtx import -all-types FILE"
	want := []string{
		"...135 25.00 - - -0.40 -25.50 -0.65 - -",
		"...398 - 0.30 0.00 0.00 0.00 0.00 0.30 0.00", // open for a month, all of it held
		"...783 - - - - - - - -",
		"...246 - - - - - - - -", // held, but for a row without a date
		"2025-12 - - - - - - - -",
		"2026-01 - 0.00 0.00 0.00 0.00 -0.65 -0.65 -",
		"2026-02 25.00 5.00 -0.40 -0.40 -25.50 - 3.70 -", // late rows of its last days would be posted on 3 March
		"2026-03 - - - - - - - -",
		"2026-04 - - - - - - - -",
		"VTI 25.00 - - - -0.50 - 24.50 -",
		" - - - -0.40 -25.00 - - -",
		"BRK/B - - - - - -0.65 -0.65 -",
		"total 25.00 - - -0.40 -25.50 -0.65 - -",
		"not_whole rows of 2026-03-03 to 2026-05-04 may be missing, as nothing says that the History export of those days holds " +
			"every type and symbol: if it does, schwabtx edit F… -completeness complete",
		"not_whole no complete History export covers 2026-05-05 to 2026-05-05" + missing,
		"unknown_amount an amount or a fee that the store could not read exactly, so its figures and net are not known: C13, T4",
		"waiting_row waiting for your decision, so in no figure (schwabtx status -review): dividends 4.00, return of capital 9.00 " +
			"(C1, C2, C9, C10)",
		"sources_differ counted, though your sources disagree about them (schwabtx status -review -all): dividends 25.00 (C3)",
		"unknown_wording counted by a guess at Schwab's wording: import a History export of the day, which says what it is, or " +
			"schwabtx edit REF -category NAME: interest paid -0.40 (T2)",
		"unclassified_cash cash that nothing classifies, so in no figure: if it is income, tax or a fee, schwabtx edit REF " +
			"-category NAME: cash 50.00 (C6, C11)",
		"waiting_row waiting for your decision, so in no figure (schwabtx status -review): C7",
		"not_whole no complete History export covers 2026-04-01 to 2026-04-02" + missing + "; if the account opened in the period, " +
			"export from its first transaction on, and schwabtx edit A3 -start its day",
		"undated_rows rows without a date, which may be of these days, so in no figure: export the file's days again, import that, " +
			"then schwabtx import -forget REF: F9",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// Symbols of one net come in the order of their names, a security under its
// own symbol, not one that its row had; a month is not known when its first
// day alone may lack rows; and a History row's category does not replace one
// that the API's words give.
func TestIncomeGroups(t *testing.T) {
	t.Parallel()
	var rows []LedgerRow
	for _, symbol := range []string{"E", "D", "C", "B", "OLD"} {
		rows = append(rows, incomeRow("T1", "2026-01-05", "DIVIDEND_OR_INTEREST", "dividend", symbol, 100, 0))
	}
	rows[4].SecurityKey = "i:5"
	q := ReportQuery{From: "2025-12-01", To: "2026-02-28", last: "2026-06-30"}
	r := incomeOf(&reportInput{
		ReportQuery: q, rows: rows, accounts: []reportAccount{newReportAccount(q, portableAccount{id: 1}, "", "")},
		coverage: []ExportCoverage{{AccountID: 1, Source: "file", From: "2026-01-02", To: "2026-03-05"}},
		names:    &portable{securities: map[string]portableSecurity{"i:5": {symbol: "A"}}},
		linked:   map[portableKey]linkedRow{{1, "T1"}: {"tax", "Foreign Tax Paid"}},
	})
	var got []string
	for _, g := range r.Symbols {
		got = append(got, g.Name)
	}
	for _, g := range r.Months {
		got = append(got, g.Name+" "+incomeText(g.Income))
	}
	if want := []string{
		"A", "B", "C", "D", "E",
		"2025-12 - - - - - - - -", "2026-01 5.00 - - - - - 5.00 -", "2026-02 0.00 0.00 0.00 0.00 0.00 0.00 0.00 0.00",
	}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// Each flag that says that the sources disagree puts a row in doubt, until
// you decide whether it counts; late_api_row comes only after that.
func TestSourcesDiffer(t *testing.T) {
	t.Parallel()
	for _, flag := range []string{
		"absent_earlier", "counts_differ", "late_api_row", "missing_from_later", "near_duplicate", "not_in_files",
		"split_by_security", "symbol_unsure",
	} {
		x := incomeRow("C1", "2026-02-10", "Cash Dividend", "dividend", "VTI", 2500, 0)
		x.Flags = []string{flag}
		for why, want := range map[string]bool{"file": true, "user": flag == "late_api_row"} {
			x.CountedWhy = why
			sums := sumIncome(&reportInput{names: &portable{}, rows: []LedgerRow{x}})
			if _, got := sums.doubts[doubtKey{1, "sources_differ"}]; got != want {
				t.Errorf("a row flagged %s that counts by %s: in doubt %t, want %t", flag, why, got, want)
			}
		}
	}
}
