package history

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// flowsOfStore returns s's flows that q asks for, failing the test if they
// cannot be read.
func flowsOfStore(t *testing.T, s *Store, q FlowQuery) *FlowReport {
	t.Helper()
	r, err := s.Flows(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// flowByRef returns the report's flow of account id whose ref is ref.
func flowByRef(r *FlowReport, id int64, ref string) (CashFlow, bool) {
	for _, f := range r.Flows {
		if f.AccountID == id && f.Ref == ref {
			return f, true
		}
	}
	return CashFlow{}, false
}

// A journal between two accounts is a flow of each, and none of a set that
// holds both, on one day; of a set that holds one, it is the set's.
func TestFlowsJournalBetweenAccounts(t *testing.T) {
	t.Parallel()
	s := openReaderCopy(t)
	all := flowsOfStore(t, s, FlowQuery{})
	var journal []CashFlow
	for _, f := range all.Flows {
		if f.PairRef != "" {
			journal = append(journal, f)
		}
	}
	if len(journal) != 2 || !journal[0].Internal || !journal[1].Internal || journal[0].AccountID == journal[1].AccountID ||
		journal[0].Cents == nil || journal[1].Cents == nil || *journal[0].Cents != -*journal[1].Cents {
		t.Fatalf("the journal's two sides: %+v", journal)
	}
	var in, out int64
	for _, f := range all.Flows {
		switch {
		case f.Internal || f.Cents == nil:
		case *f.Cents > 0:
			in += *f.Cents
		default:
			out -= *f.Cents
		}
	}
	if in != all.Inflow || out != all.Outflow {
		t.Errorf("the set's sums %d, %d; its flows' %d, %d", all.Inflow, all.Outflow, in, out)
	}
	one := flowsOfStore(t, s, FlowQuery{Accounts: []string{"A" + itoa(journal[0].AccountID)}})
	f, ok := flowByRef(one, journal[0].AccountID, journal[0].Ref)
	if !ok || f.Internal || len(one.Accounts) != 1 {
		t.Errorf("one side, alone in its set: %+v, %v; accounts %+v", f, ok, one.Accounts)
	}
	if one.Inflow+one.Outflow == 0 {
		t.Errorf("the one account's sums: %+v", one)
	}
}

// A cash row's flow is its amount before its own fees, which are part of
// the return; shares moved in are a flow at the row's price, or of unknown
// value, which is said; cash that nothing classifies is said, and is no
// flow; trades, income, fees and taxes are no flows.
func TestFlowsKinds(t *testing.T) {
	t.Parallel()
	s := newStore(t, Options{})
	importFiles(t, s, ImportOptions{Account: fileAccount}, exportName("20260301-090000", "csv"), historyCSV(
		csvRow{"02/20/2026", "Misc Cash Entry", "", "MISC", "", "", "", "$1.00"},
		csvRow{"02/18/2026", "Security Transfer", "XYZ", "XYZ CORP", "10", "", "", ""},
		csvRow{"02/17/2026", "Security Transfer", "ABCD", "ABCD INC", "4", "$25.00", "", ""},
		csvRow{"02/16/2026", "Qualified Dividend", "ABCD", "ABCD INC", "", "", "", "$3.21"},
		csvRow{"02/13/2026", "Buy", "XYZ", "XYZ CORP", "5", "$10.00", "$1.00", "-$51.00"},
		csvRow{"02/12/2026", "Wire Funds", "", "WIRED FUNDS DISBURSED", "", "", "$15.00", "-$1,015.00"},
		csvRow{"02/11/2026", "MoneyLink Transfer", "", "Tfr BANK", "", "", "", "$2,000.00"}))
	r := flowsOfStore(t, s, FlowQuery{})
	byDesc := map[string]CashFlow{}
	for _, f := range r.Flows {
		byDesc[f.Description] = f
	}
	cents := func(f CashFlow) int64 {
		if f.Cents == nil {
			return -1 << 62
		}
		return *f.Cents
	}
	if f := byDesc["Tfr BANK"]; cents(f) != 200000 {
		t.Errorf("a deposit: %+v", f)
	}
	if f := byDesc["WIRED FUNDS DISBURSED"]; cents(f) != -100000 {
		t.Errorf("a wire whose fees are the return's: %+v", f)
	}
	if f := byDesc["ABCD INC"]; cents(f) != 10000 || len(f.Shares) != 1 || f.Shares[0].QuantityMicros == nil ||
		*f.Shares[0].QuantityMicros != 4e6 {
		t.Errorf("shares in at a price: %+v", f)
	}
	if f := byDesc["XYZ CORP"]; f.Cents != nil || len(f.Shares) != 1 {
		t.Errorf("shares in without a price: %+v", f)
	}
	if len(r.Flows) != 4 {
		t.Errorf("flows of trades, income or other cash: %+v", r.Flows)
	}
	codes := map[string]int{}
	for _, w := range r.Warnings {
		codes[w.Code]++
	}
	if codes["unvalued_shares"] != 1 || codes["unclassified_cash"] != 1 {
		t.Errorf("warnings: %+v", r.Warnings)
	}
	if r.Inflow != 200000+10000 || r.Outflow != 100000 || r.Accounts[0].Unknown != 1 {
		t.Errorf("sums: in %d, out %d, %+v", r.Inflow, r.Outflow, r.Accounts)
	}
}

// Days that neither the API nor a complete History file covers are said,
// and the flows are bounded by the days asked for.
func TestFlowsDays(t *testing.T) {
	t.Parallel()
	s := newStore(t, Options{})
	importFiles(t, s, ImportOptions{Account: fileAccount}, exportName("20260301-090000", "csv"), historyCSV(
		csvRow{"02/12/2026", "Wire Funds", "", "WIRED FUNDS DISBURSED", "", "", "", "-$100.00"},
		csvRow{"02/11/2026", "MoneyLink Transfer", "", "Tfr BANK", "", "", "", "$2,000.00"}))
	r := flowsOfStore(t, s, FlowQuery{From: "2026-02-12"})
	if len(r.Flows) != 1 || r.Flows[0].Day != "2026-02-12" {
		t.Errorf("the days asked for: %+v", r.Flows)
	}
	if !slices.ContainsFunc(r.Warnings, func(w FlowWarning) bool {
		return w.Code == "not_whole" && w.From == "2026-02-12" && strings.Contains(w.Text, "not whole")
	}) {
		t.Errorf("a file of unknown completeness: %+v", r.Warnings)
	}
	if _, err := s.Flows(t.Context(), FlowQuery{Accounts: []string{"A99"}}); err == nil {
		t.Error("an account the store does not hold")
	}
	r = &FlowReport{From: "2026-02-12", To: "2026-02-20", Accounts: []FlowAccount{{ID: 1}}}
	p := &portable{rows: []LedgerRow{{AccountID: 1, Day: "2026-02-19"}}}
	for source, want := range map[string]int{"api": 0, "file": 0, "file_unknown": 1} {
		w := coverageWarnings(r, []ExportCoverage{{AccountID: 1, Source: source, From: "2026-02-01", To: "2026-02-28"}}, p)
		if len(w) != want || want == 1 && w[0].From != r.From {
			t.Errorf("days that %s covers: %+v", source, w)
		}
	}
}

// flowsYear bounds the API reads of the tests below: the year 2025.
var flowsYear = [2]time.Time{nyAt(2025, time.January, 1, 0, 0), nyAt(2026, time.January, 1, 0, 0)}

// recordTxns records the API transactions raws of the account whose number
// is number, read over flowsYear.
func recordTxns(t *testing.T, s *Store, number string, raws ...string) {
	t.Helper()
	r := listRead(number, flowsYear[0], flowsYear[1], flowsYear[1])
	for _, raw := range raws {
		r.Rows = append(r.Rows, decodeRow(t, raw))
	}
	record(t, s, r)
}

// warningCodes returns the codes of the report's warnings of rows, by the
// row's day.
func warningCodes(r *FlowReport) map[string][]string {
	codes := map[string][]string{}
	for _, w := range r.Warnings {
		if w.Ref != "" {
			codes[string(w.Day)] = append(codes[string(w.Day)], w.Code)
		}
	}
	return codes
}

// sharesText returns a flow's shares as symbol and quantity, joined by
// commas, the quantity ? when it is not known.
func sharesText(f CashFlow) string {
	var parts []string
	for _, s := range f.Shares {
		q := "?"
		if s.QuantityMicros != nil {
			q = strconv.FormatInt(*s.QuantityMicros, 10)
		}
		parts = append(parts, s.Symbol+" "+q)
	}
	return strings.Join(parts, ", ")
}

// A row that moves shares of several securities, which the ledger keeps
// without a quantity, is a flow of their value at each leg's price, or at
// its journal partner's for the same security, and of unknown value when a
// leg has neither; a pair of such journals between two accounts does not
// net as the exports pair rows, and stays a flow at both ends; and such a
// row booked other is said.
func TestFlowsSharesOfLegs(t *testing.T) {
	t.Parallel()
	s := newStore(t, Options{Now: tickingNow()})
	aapl, meta := stockOf("AAPL", 1973757747), stockOf("META", 1940083512)
	at := func(mo time.Month, d int) time.Time { return nyAt(2025, mo, d, 11, 30) }
	recordTxns(t, s, individual,
		txnRaw(individual, 101, at(time.January, 6), "ELECTRONIC_FUND", "ACH Credit Received", 5000, cashLeg(5000)),
		txnRaw(individual, 102, at(time.March, 11), "JOURNAL", "JOURNAL SHS FRM ...999", 0,
			securityLeg(meta, 5, 0, 600, ""), securityLeg(aapl, 10, 0, 200, "")),
		txnRaw(individual, 103, at(time.March, 12), "JOURNAL", "JOURNAL SHS TO ...398", 0,
			securityLeg(meta, -1, 0, 600, ""), securityLeg(aapl, -2, 0, 0, "")),
		txnRaw(individual, 104, at(time.March, 13), "JOURNAL", "JOURNAL SHS FRM ...999", 0,
			securityLeg(meta, 1, 0, 600, ""), securityLeg(aapl, 2, 0, 0, "")),
		txnRaw(individual, 105, at(time.March, 14), "RECEIVE_AND_DELIVER", "TRANSFER OF SECURITY", 0,
			securityLeg(meta, 7, 0, 600, ""), securityLeg(aapl, 3, 0, 200, "")))
	recordTxns(t, s, options,
		txnRaw(options, 403, at(time.March, 12), "JOURNAL", "JOURNAL SHS FRM ...135", 0,
			securityLeg(meta, 1, 0, 600, ""), securityLeg(aapl, 2, 0, 200, "")))
	decide(t, s, Decision{Kind: "pair", Subject: "a:1:103", Value: "a:2:403"})
	r := flowsOfStore(t, s, FlowQuery{})
	for _, c := range []struct {
		account int64
		ref     string
		cents   int64 // -1 for unknown
		shares  string
	}{
		{1, "T102", 500000, "META 5000000, AAPL 10000000"},
		{1, "T103", -100000, "META -1000000, AAPL -2000000"},
		{1, "T104", -1, "META 1000000, AAPL 2000000"},
		{2, "T403", 100000, "META 1000000, AAPL 2000000"},
	} {
		f, ok := flowByRef(r, c.account, c.ref)
		cents := int64(-1)
		if f.Cents != nil {
			cents = *f.Cents
		}
		if !ok || cents != c.cents || sharesText(f) != c.shares || f.Internal {
			t.Errorf("%s: %+v, %v; want %d of %s, in the set's total", c.ref, f, ok, c.cents, c.shares)
		}
	}
	if _, ok := flowByRef(r, 1, "T105"); ok || len(r.Flows) != 5 {
		t.Errorf("flows: %+v", r.Flows)
	}
	codes := warningCodes(r)
	if !slices.Equal(codes["2025-03-13"], []string{"unvalued_shares"}) || !slices.Equal(codes["2025-03-14"], []string{"unclassified_shares"}) ||
		len(codes) != 2 {
		t.Errorf("warnings: %+v", r.Warnings)
	}
	if a := r.Accounts[0]; a.Inflow != 1000000 || a.Outflow != 100000 || a.Unknown != 1 {
		t.Errorf("the account's sums: %+v", a)
	}
	if r.Inflow != 1100000 || r.Outflow != 100000 {
		t.Errorf("the set's sums: in %d, out %d", r.Inflow, r.Outflow)
	}
}

// The cash of a row that moves shares is part of its flow before the row's
// own fees, which are part of the return: a History file row's Fees & Comm,
// an API row's legs of a fee type, but not its other legs of cash; only
// cash besides those fees is said; and the flow holds that cash apart, and
// its shares' instrument.
func TestFlowsSharesCash(t *testing.T) {
	t.Parallel()
	s := newStore(t, Options{})
	importFiles(t, s, ImportOptions{Account: fileAccount, Completeness: "complete"}, exportName("20260301-090000", "csv"),
		historyCSV(
			csvRow{"02/17/2026", "Security Transfer", "ABCD", "ABCD INC", "4", "$25.00", "$1.00", "-$1.00"},
			csvRow{"02/16/2026", "Security Transfer", "ABCD", "ABCD INC", "-2", "$25.00", "$1.00", "-$1.00"}))
	meta := stockOf("META", 1940083512)
	// A leg of cash that the ledger's fees, minus its cost, would cancel.
	cash := fmt.Sprintf(`{"instrument": %s, "amount": -50.0, "cost": -50.0}`, usdInstrument)
	recordTxns(t, s, individual,
		txnRaw(individual, 201, nyAt(2025, time.March, 11, 11, 30), "JOURNAL", "JOURNAL SHS FRM ...999", -1,
			securityLeg(meta, 5, 0, 600, ""), feeLeg("COMMISSION", 1)),
		txnRaw(individual, 202, nyAt(2025, time.March, 12, 11, 30), "JOURNAL", "JOURNAL SHS FRM ...999", -50,
			securityLeg(meta, 1, 0, 600, ""), cash))
	r := flowsOfStore(t, s, FlowQuery{})
	want := map[string]int64{"2026-02-17": 10000, "2026-02-16": -5000, "2025-03-11": 300000, "2025-03-12": 55000}
	cashOf := map[string]int64{"2025-03-12": -5000}
	for _, f := range r.Flows {
		if w, ok := want[string(f.Day)]; !ok || f.Cents == nil || *f.Cents != w {
			t.Errorf("%s: %+v, want %d", f.Day, f, w)
		}
		instrument := "ABCD"
		if f.Day < "2026" {
			instrument = "META"
		}
		if f.CashCents == nil || *f.CashCents != cashOf[string(f.Day)] || len(f.Shares) != 1 || f.Shares[0].Instrument != instrument {
			t.Errorf("%s: %+v, of cash %s besides its shares, want %d and %s", f.Day, f, cellsOf(f.CashCents), cashOf[string(f.Day)], instrument)
		}
	}
	if len(r.Flows) != len(want) {
		t.Errorf("flows: %+v", r.Flows)
	}
	var with []FlowWarning
	for _, w := range r.Warnings {
		if w.Code == "shares_with_cash" {
			with = append(with, w)
		}
	}
	if len(with) != 1 || with[0].Day != "2025-03-12" || with[0].Cents == nil || *with[0].Cents != -5000 {
		t.Errorf("shares with cash: %+v", with)
	}
}

// A row booked other that moves shares, by its quantity or a leg's, or a
// journal or transfer of shares whose quantity is off the grid, is said
// whatever its rule; a trade that the rules could not read, which is the
// return, and a holding's change are not.
func TestFlowsOtherShares(t *testing.T) {
	t.Parallel()
	s := newStore(t, Options{})
	importFiles(t, s, ImportOptions{Account: fileAccount, Completeness: "complete"}, exportName("20260301-090000", "csv"),
		historyCSV(
			csvRow{"02/19/2026", "Stock Split", "XYZ", "XYZ CORP", "10", "", "", ""},
			csvRow{"02/18/2026", "Transfer Of Security In", "XYZ", "XYZ CORP", "10", "$50.00", "", ""},
			csvRow{"02/17/2026", "Adjustment", "ABCD", "ABCD INC", "4", "", "", ""},
			csvRow{"02/16/2026", "Security Transfer", "XYZ", "XYZ CORP", "10.1234567", "$50.00", "", ""},
			csvRow{"02/11/2026", "MoneyLink Transfer", "", "Tfr BANK", "", "", "", "$2,000.00"}))
	aapl, meta := stockOf("AAPL", 1973757747), stockOf("META", 1940083512)
	recordTxns(t, s, individual,
		txnRaw(individual, 301, nyAt(2025, time.March, 11, 11, 30), "JOURNAL", "JOURNAL SHS FRM ...999", 0,
			securityLeg(meta, 5.1234567, 0, 600, "")),
		txnRaw(individual, 302, nyAt(2025, time.March, 12, 11, 30), "TRADE", "Buy Trade", -100,
			securityLeg(meta, 0, -100, 600, "")),
		// Legs of both signs, which the rules book other, and of which the
		// ledger keeps no quantity.
		txnRaw(individual, 303, nyAt(2025, time.March, 13, 11, 30), "JOURNAL", "JOURNAL SHS FRM ...999", 0,
			securityLeg(meta, -5, 0, 600, ""), securityLeg(aapl, 5, 0, 200, "")))
	r := flowsOfStore(t, s, FlowQuery{})
	if len(r.Flows) != 1 || r.Flows[0].Description != "Tfr BANK" {
		t.Errorf("flows: %+v", r.Flows)
	}
	codes := warningCodes(r)
	for _, day := range []string{"2026-02-18", "2026-02-17", "2026-02-16", "2025-03-11", "2025-03-13"} {
		if !slices.Equal(codes[day], []string{"unclassified_shares"}) {
			t.Errorf("%s: %v", day, codes[day])
		}
	}
	if len(codes) != 5 {
		t.Errorf("warnings: %+v", r.Warnings)
	}
}

// A History file row of shares whose quantity is off the grid, whose
// category you set to a transfer's, is a flow of unknown value and said,
// not cash of 0 that the flows leave out.
func TestFlowsFileSharesOffTheGrid(t *testing.T) {
	t.Parallel()
	s := newStore(t, Options{})
	content := historyCSV(
		csvRow{"02/16/2026", "Security Transfer", "XYZ", "XYZ CORP", "10.1234567", "$50.00", "", ""},
		csvRow{"02/11/2026", "MoneyLink Transfer", "", "Tfr BANK", "", "", "", "$2,000.00"})
	importFiles(t, s, ImportOptions{Account: fileAccount, Completeness: "complete"}, exportName("20260301-090000", "csv"), content)
	decide(t, s, Decision{Kind: "category", Subject: subjectOf(content, 1), Value: "transfer_in"})
	r := flowsOfStore(t, s, FlowQuery{})
	if len(r.Flows) != 2 {
		t.Fatalf("flows: %+v", r.Flows)
	}
	if f := r.Flows[1]; f.Day != "2026-02-16" || f.Category != "transfer_in" || f.Cents != nil || sharesText(f) != "XYZ ?" {
		t.Errorf("the shares off the grid: %+v", f)
	}
	codes := warningCodes(r)
	if !slices.Equal(codes["2026-02-16"], []string{"unvalued_shares"}) || len(codes) != 1 {
		t.Errorf("warnings: %+v", r.Warnings)
	}
	if a := r.Accounts[0]; a.Inflow != 200000 || a.Outflow != 0 || a.Unknown != 1 {
		t.Errorf("the account's sums: %+v", a)
	}
}

// A pair of journals between two accounts that your decision made of rows
// that do not net stays a flow at both ends in the set's total, as the
// exports map it row by row.
func TestFlowsJournalPairThatDoesNotNet(t *testing.T) {
	t.Parallel()
	s := newStore(t, Options{Now: tickingNow()})
	at := nyAt(2025, time.March, 10, 11, 30)
	recordTxns(t, s, individual, txnRaw(individual, 301, at, "JOURNAL", "JOURNAL TO ...398", -100, cashLeg(-100)))
	recordTxns(t, s, options, txnRaw(options, 401, at, "JOURNAL", "JOURNAL FRM ...135", 90, cashLeg(90)))
	decide(t, s, Decision{Kind: "pair", Subject: "a:1:301", Value: "a:2:401"})
	r := flowsOfStore(t, s, FlowQuery{})
	out, ok := flowByRef(r, 1, "T301")
	in, ok2 := flowByRef(r, 2, "T401")
	if !ok || !ok2 || out.PairRef != "T401" || in.PairRef != "T301" || out.Internal || in.Internal {
		t.Errorf("the pair's two sides: %+v, %+v", out, in)
	}
	if r.Inflow != 9000 || r.Outflow != 10000 {
		t.Errorf("the set's sums: in %d, out %d", r.Inflow, r.Outflow)
	}
}

// A journal that your decision paired within one account, and that nets,
// is no flow; one whose other side -from or -to cuts off is a flow on its
// side inside the days.
func TestFlowsJournalWithinAccountCut(t *testing.T) {
	t.Parallel()
	s := newStore(t, Options{})
	content := historyCSV(
		csvRow{"02/12/2026", "Journal", "", "JOURNAL FRM ...999", "", "", "", "$500.00"},
		csvRow{"02/11/2026", "Journal", "", "JOURNAL TO ...999", "", "", "", "-$500.00"},
		csvRow{"02/10/2026", "MoneyLink Transfer", "", "Tfr BANK", "", "", "", "$2,000.00"})
	importFiles(t, s, ImportOptions{Account: fileAccount, Completeness: "complete"}, exportName("20260301-090000", "csv"), content)
	decide(t, s, Decision{Kind: "pair", Subject: subjectOf(content, 1), Value: subjectOf(content, 2)})
	for _, c := range []struct {
		q       FlowQuery
		flows   int
		in, out int64
	}{
		{FlowQuery{}, 1, 200000, 0},
		{FlowQuery{From: "2026-02-12"}, 1, 50000, 0},
		{FlowQuery{To: "2026-02-11"}, 2, 200000, 50000},
	} {
		r := flowsOfStore(t, s, c.q)
		if len(r.Flows) != c.flows || r.Inflow != c.in || r.Outflow != c.out {
			t.Errorf("%+v: in %d, out %d, flows %+v", c.q, r.Inflow, r.Outflow, r.Flows)
		}
	}
}

// itoa returns n as decimal text.
func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// openReaderCopy opens a copy of the reader's store.
func openReaderCopy(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.Context(), Options{Path: readerCopy(t), Now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}
