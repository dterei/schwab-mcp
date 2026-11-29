package history

import (
	"slices"
	"strconv"
	"strings"
	"testing"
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
	if f := byDesc["ABCD INC"]; cents(f) != 10000 || f.Shares == nil || f.Shares.QuantityMicros != 4e6 {
		t.Errorf("shares in at a price: %+v", f)
	}
	if f := byDesc["XYZ CORP"]; f.Cents != nil || f.Shares == nil {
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
