package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/dterei/schwab-mcp/internal/history"
)

// schwabtx flows prints each account's external flows, its sums and the
// total's, and what a return over them should say; -json the same as
// JSON; an account the store does not hold is refused.
func TestFlows(t *testing.T) {
	offline(t)
	newStoreFile(t)
	dir := t.TempDir()
	mustRun(t, "import", "-account", "11110398", writeFile(t, dir, "Individual_XXX398_Transactions_20261001-120000.csv", historyCSV(
		historyRow{"09/22/2026", "Misc Cash Entry", "", "MISC", "", "", "", "$1.00"},
		historyRow{"09/18/2026", "Security Transfer", "XYZ", "XYZ CORP", "10", "", "", ""},
		historyRow{"09/15/2026", "Buy", "XYZ", "XYZ CORP", "5", "$10.00", "$1.00", "-$51.00"},
		historyRow{"09/12/2026", "Wire Funds", "", "WIRED FUNDS DISBURSED", "", "", "$15.00", "-$1,015.00"},
		historyRow{"09/11/2026", "MoneyLink Transfer", "", "Tfr BANK", "", "", "", "$2,000.00"})))
	out, _ := mustRun(t, "flows")
	for _, want := range []string{
		"2026-09-11", "2000.00", "-1000.00", "10 XYZ", "Schwab ...398: in 2000.00, out 1000.00, and 1 flow of unknown value",
		"total: in 2000.00, out 1000.00", "unvalued_shares", "unclassified_cash", "not_whole",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("flows has no %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "-51.00") {
		t.Errorf("a trade is a flow:\n%s", out)
	}
	out, _ = mustRun(t, "flows", "-json", "-from", "2026-09-12")
	var r struct {
		Flows []struct {
			Ref     string   `json:"ref"`
			Amount  *float64 `json:"amount"`
			InTotal bool     `json:"in_total"`
			Shares  []struct {
				Symbol   string   `json:"symbol"`
				Quantity *float64 `json:"quantity"`
			} `json:"shares"`
		} `json:"flows"`
		Inflow   float64 `json:"inflow"`
		Outflow  float64 `json:"outflow"`
		Warnings []struct {
			Code string `json:"code"`
		} `json:"warnings"`
	}
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
	if len(r.Flows) != 2 || r.Flows[0].Amount == nil || *r.Flows[0].Amount != -1000 || r.Flows[1].Amount != nil ||
		!r.Flows[0].InTotal || r.Inflow != 0 || r.Outflow != 1000 || len(r.Warnings) == 0 {
		t.Errorf("flows -json -from:\n%s", out)
	}
	if r.Flows[0].Shares == nil || len(r.Flows[0].Shares) != 0 || len(r.Flows[1].Shares) != 1 ||
		r.Flows[1].Shares[0].Symbol != "XYZ" || r.Flows[1].Shares[0].Quantity == nil || *r.Flows[1].Shares[0].Quantity != 10 {
		t.Errorf("flows -json -from, the shares:\n%s", out)
	}
	if _, _, err := runTx(t, "flows", "-account", "999"); err == nil {
		t.Error("an account the store does not hold was taken")
	}
	if _, _, err := runTx(t, "flows", "-from", "yesterday"); err == nil {
		t.Error("a day that is no date was taken")
	}
}

// The table lists the shares of each security a flow moved, joined by
// commas, a quantity that the store could not read exactly as ?; -json
// lists them, that quantity null, and none for cash.
func TestWriteFlowsShares(t *testing.T) {
	five, cents := int64(5_000_000), int64(500_000)
	r := &history.FlowReport{Flows: []history.CashFlow{
		{AccountID: 1, Account: "Schwab ...135", Ref: "T101", Day: "2025-01-06", Category: "deposit", Cents: &cents},
		{
			AccountID: 1, Account: "Schwab ...135", Ref: "T102", Day: "2025-03-11", Category: "transfer_in",
			Shares: []history.FlowShares{{Symbol: "META", QuantityMicros: &five}, {Symbol: "AAPL"}},
		},
	}}
	var b bytes.Buffer
	writeFlows(&b, r)
	if !strings.Contains(b.String(), "5 META, ? AAPL") {
		t.Errorf("the table:\n%s", b.String())
	}
	b.Reset()
	if err := writeFlowsJSON(&b, r); err != nil {
		t.Fatal(err)
	}
	var j struct {
		Flows []struct {
			Shares []struct {
				Symbol   string   `json:"symbol"`
				Quantity *float64 `json:"quantity"`
			} `json:"shares"`
		} `json:"flows"`
	}
	if err := json.Unmarshal(b.Bytes(), &j); err != nil {
		t.Fatalf("%v:\n%s", err, b.String())
	}
	if len(j.Flows) != 2 || j.Flows[0].Shares == nil || len(j.Flows[0].Shares) != 0 || len(j.Flows[1].Shares) != 2 ||
		j.Flows[1].Shares[0].Quantity == nil || *j.Flows[1].Shares[0].Quantity != 5 || j.Flows[1].Shares[1].Symbol != "AAPL" ||
		j.Flows[1].Shares[1].Quantity != nil {
		t.Errorf("the JSON:\n%s", b.String())
	}
}
