package main

import (
	"encoding/json"
	"strings"
	"testing"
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
	if _, _, err := runTx(t, "flows", "-account", "999"); err == nil {
		t.Error("an account the store does not hold was taken")
	}
	if _, _, err := runTx(t, "flows", "-from", "yesterday"); err == nil {
		t.Error("a day that is no date was taken")
	}
}
