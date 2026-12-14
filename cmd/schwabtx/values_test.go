package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/history/schwabfile"
	"github.com/dterei/schwab-mcp/internal/nyse"
	"github.com/dterei/schwab-mcp/internal/nytime"
	"github.com/dterei/schwab-mcp/internal/schwab/schwabtest"
	"github.com/dterei/schwab-mcp/internal/valuation"
)

// valuesNow is when the tests of values run: 07:00 in New York on
// Wednesday 2026-11-11, before its session opens, so that the last day
// that has ended is Tuesday 2026-11-10.
var valuesNow = time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)

// valuesCloses are the closes that the fake serves of each session from
// 2026-10-26 to 2026-11-10: from 2026-11-02 on, those of the demo series of
// internal/valuation (demo_test.go), around Schwab's marks of the
// fixtures' positions, 603.40 of META, 312.41 of VTI and 227.51 of AAPL
// (R10 of the design's revisions); before them, a week of each within the
// band of those marks.
var valuesCloses = map[string][]float64{
	"META": {590.00, 592.50, 588.75, 595.20, 597.10, 598.00, 601.25, 599.90, 602.10, 600.00, 610.25, 605.50},
	"VTI":  {305.10, 306.40, 304.90, 307.25, 308.00, 310.20, 311.05, 309.80, 311.60, 312.00, 314.00, 313.00},
	"AAPL": {224.10, 225.30, 223.75, 225.90, 226.20, 226.40, 225.10, 227.00, 226.80, 228.00, 229.10, 227.51},
}

// valuesFake sets up a fake Schwab, logged in to, whose clock and
// schwabtx's are valuesNow, which serves valuesCloses as the daily bars of
// META, VTI and AAPL and an empty answer of any other symbol.
func valuesFake(t *testing.T) {
	t.Helper()
	f, _ := setup(t)
	timeNow = func() time.Time { return valuesNow }
	f.SetNow(func() time.Time { return timeNow() })
	sessions, err := nyse.Between("2026-10-26", "2026-11-10")
	if err != nil {
		t.Fatal(err)
	}
	for symbol, closes := range valuesCloses {
		if len(closes) != len(sessions) {
			t.Fatalf("%s has %d closes for %d sessions", symbol, len(closes), len(sessions))
		}
		var bars []schwabtest.DailyBar
		for i, s := range sessions {
			c := closes[i]
			bars = append(bars, schwabtest.DailyBar{Day: s.Date, Open: c, High: c + 1, Low: c - 1, Close: c, Volume: 1000})
		}
		f.SetDailyBars(symbol, bars...)
	}
	for _, kind := range []string{"EQUITY", "MUTUAL_FUND", "INDEX", "", schwabtest.UnknownSymbol} {
		f.SetPriceHistoryAnswer(kind, schwabtest.HistoryEmpty)
	}
	doLogin(t)
}

// snapshotAccount returns the element of the fixtures' accounts.json of
// the account whose number is number, as a snapshot of it holds it, with
// each position of a symbol in held set to its quantity, as of the session
// before too, and market value, or left out when they are "", and each
// figure that set names, a path and then its value, set to it: a path
// under securitiesAccount, such as currentBalances.cashBalance, or
// aggregatedBalance's.
func snapshotAccount(t *testing.T, number string, held map[string][2]string, set ...string) json.RawMessage {
	t.Helper()
	var raws []json.RawMessage
	if err := json.Unmarshal(schwabtest.Fixture(t, "accounts.json"), &raws); err != nil {
		t.Fatal(err)
	}
	for _, raw := range raws {
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		var a map[string]any
		if err := d.Decode(&a); err != nil {
			t.Fatal(err)
		}
		sa, _ := a["securitiesAccount"].(map[string]any)
		if sa["accountNumber"] != number {
			continue
		}
		for i := 0; i+1 < len(set); i += 2 {
			group, key, _ := strings.Cut(set[i], ".")
			in := sa
			if group == "aggregatedBalance" {
				in = a
			}
			m, _ := in[group].(map[string]any)
			if _, ok := m[key]; !ok {
				t.Fatalf("account %s has no %s", "..."+number[len(number)-3:], set[i])
			}
			m[key] = json.Number(set[i+1])
		}
		list, _ := sa["positions"].([]any)
		var positions []any
		for _, p := range list {
			pos, _ := p.(map[string]any)
			instrument, _ := pos["instrument"].(map[string]any)
			symbol, _ := instrument["symbol"].(string)
			q, ok := held[symbol]
			switch {
			case !ok:
			case q[0] == "":
				continue
			default:
				for _, k := range []string{"longQuantity", "settledLongQuantity", "previousSessionLongQuantity"} {
					pos[k] = json.Number(q[0])
				}
				pos["marketValue"] = json.Number(q[1])
			}
			positions = append(positions, pos)
		}
		if list != nil {
			sa["positions"] = positions
		}
		b, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	t.Fatalf("accounts.json has no account %s", "..."+number[len(number)-3:])
	return nil
}

// valuesSnapshots returns a snapshot file of a line for each time in at,
// RFC 3339, each with the accounts of its element of accounts.
func valuesSnapshots(t *testing.T, at []string, accounts ...[]json.RawMessage) string {
	t.Helper()
	var b strings.Builder
	for i, s := range at {
		when, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		line, err := schwabfile.SnapshotLine(when, accounts[i])
		if err != nil {
			t.Fatal(err)
		}
		b.Write(line)
	}
	return b.String()
}

// valuesRow returns Schwab's JSON of a row of ...135, posted at hh:mm in
// New York on day: of type, one of cash, amount, with description; or,
// when symbol is not "", a buy of quantity of it, an asset of assetType,
// at price, without fees.
func valuesRow(t *testing.T, id int64, day, hhmm, typ, description string, amount float64, symbol, assetType string, quantity, price float64) string {
	t.Helper()
	at, err := time.ParseInLocation(time.DateOnly+" 15:04", day+" "+hhmm, nytime.NewYork())
	if err != nil {
		t.Fatal(err)
	}
	midnight, err := time.ParseInLocation(time.DateOnly, day, nytime.NewYork())
	if err != nil {
		t.Fatal(err)
	}
	const layout = "2006-01-02T15:04:05-0700"
	if symbol == "" {
		return fmt.Sprintf(`{"activityId":%d,"time":%q,"description":%q,"accountNumber":%q,"type":%q,"status":"VALID","subAccount":"CASH",`+
			`"tradeDate":%q,"settlementDate":%q,"netAmount":%v,"transferItems":[{"instrument":{"assetType":"CURRENCY","status":"ACTIVE",`+
			`"symbol":"CURRENCY_USD","description":"USD currency","instrumentId":1,"closingPrice":0.0},"amount":%v,"cost":0.0,"price":0.0}]}`,
			id, at.UTC().Format(layout), description, cashNumber, typ, midnight.UTC().Format(layout), midnight.UTC().Format(layout), amount, amount)
	}
	return fmt.Sprintf(`{"activityId":%d,"time":%q,"accountNumber":%q,"type":"TRADE","status":"VALID","subAccount":"CASH","tradeDate":%q,`+
		`"netAmount":%v,"transferItems":[{"instrument":{"assetType":%q,"status":"ACTIVE","symbol":%q,"instrumentId":%d,"closingPrice":%v},`+
		`"amount":%v,"cost":%v,"price":%v,"positionEffect":"OPENING"}]}`,
		id, at.UTC().Format(layout), cashNumber, at.UTC().Format(layout), -quantity*price, assetType, symbol, id+1000, price, quantity, -quantity*price, price)
}

// The fixtures' accounts: ...135, a cash account, ...398, a margin
// account, and ...783, one without a liquidation value.
const cashNumber, marginNumber, emptyNumber = "29470135", "61803398", "40221783"

// valuesStore fills the store at store with a consistent history of
// ...135 beside the fixtures' ...398 and ...783, the prices that schwabtx
// prices reads of it from the fake, and returns a twin of it whose last
// snapshot of ...135 holds 250.00 more cash than its rows explain, and a
// History export that holds out a deposit of 250.00 that may be it.
//
// The rows of ...135 are a deposit of 1,000.00 on 2026-10-26, which
// starts a schwabtx transactions -json file whose rows then cover the
// days from 2026-10-27; a deposit of 2,000.00 on 2026-10-29; a buy of 2
// VTI at 310.00 on 2026-11-04; the interest of 0.42 posted at 20:30 on
// Friday 2026-11-06, after that day's snapshot; a buy of 1 AAPL at 229.00
// on Monday 2026-11-09; and a dividend of 3.00 posted at 06:30 on
// 2026-11-11, which ends the file, so that it covers the days to
// 2026-11-10. The snapshots are the fixtures' at the demo's three times
// (S1 to S9, ...135 first): ...135's without its position of 00507V109,
// which Schwab values at 0, the second, after the interest, with 0.42
// more cash, and the third, after the buy of AAPL, with 3.1788 of AAPL
// and 229.00 less cash, and a liquidation value a cent below its cash and
// its positions' market values, as Schwab's may be by a cent a position,
// so that S7's cash is a cent of what our value less Schwab's is made of.
func valuesStore(t *testing.T, store string) (twin string) {
	t.Helper()
	dir := t.TempDir()
	rows := cliJSON(t,
		valuesRow(t, 9100001, "2026-10-26", "10:00", "ELECTRONIC_FUND", "ACH Credit Received", 1000, "", "", 0, 0),
		valuesRow(t, 9100002, "2026-10-29", "10:30", "ELECTRONIC_FUND", "ACH Credit Received", 2000, "", "", 0, 0),
		valuesRow(t, 9100003, "2026-11-04", "11:00", "TRADE", "", 0, "VTI", "COLLECTIVE_INVESTMENT", 2, 310),
		valuesRow(t, 9100004, "2026-11-06", "20:30", "DIVIDEND_OR_INTEREST", "Free Balance Interest Adjustment", 0.42, "", "", 0, 0),
		valuesRow(t, 9100005, "2026-11-09", "10:15", "TRADE", "", 0, "AAPL", "EQUITY", 1, 229),
		valuesRow(t, 9100006, "2026-11-11", "06:30", "DIVIDEND_OR_INTEREST", "Ordinary Dividend~VTI", 3, "", "", 0, 0),
	)
	noZero := map[string][2]string{"00507V109": {}}
	others := []json.RawMessage{snapshotAccount(t, marginNumber, nil), snapshotAccount(t, emptyNumber, nil)}
	first := valuesSnapshots(t, []string{"2026-11-06T21:05:00Z", "2026-11-07T05:05:00Z"},
		append([]json.RawMessage{snapshotAccount(t, cashNumber, noZero)}, others...),
		append([]json.RawMessage{snapshotAccount(t, cashNumber, noZero, "currentBalances.cashBalance", "1532.59",
			"currentBalances.liquidationValue", "6998.10", "aggregatedBalance.liquidationValue", "6998.10",
			"aggregatedBalance.currentLiquidationValue", "6998.10", "initialBalances.liquidationValue", "6998.10")}, others...))
	mustRun(t, "import", writeFile(t, dir, "transactions.json", rows), writeFile(t, dir, "snapshots.jsonl", first))
	mustRun(t, "prices")
	twin = filepath.Join(t.TempDir(), "twin.db")
	b, err := os.ReadFile(store)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(twin, b, 0o600); err != nil {
		t.Fatal(err)
	}
	// last returns the last snapshot, of ...135 with cash.
	last := func(name, cash, value string) string {
		held := map[string][2]string{"00507V109": {}, "AAPL": {"3.1788", "723.21"}}
		return writeFile(t, dir, name, valuesSnapshots(t, []string{"2026-11-10T21:05:00Z"},
			append([]json.RawMessage{snapshotAccount(t, cashNumber, held, "currentBalances.cashBalance", cash,
				"currentBalances.liquidationValue", value, "currentBalances.longMarketValue", "4472.13",
				"aggregatedBalance.liquidationValue", value, "aggregatedBalance.currentLiquidationValue", value)}, others...)))
	}
	mustRun(t, "import", last("last.jsonl", "1303.59", "6996.60"))
	mustRun(t, "import", "-store", twin, last("off.jsonl", "1553.59", "7246.61"),
		writeFile(t, dir, "Individual_XXX135_Transactions_20261111-070000.csv", historyCSV(
			historyRow{"11/09/2026", "MoneyLink Transfer", "", "Tfr BANK", "", "", "", "$250.00"})))
	return twin
}

// schwabtx values prints, from a consistent store, each day's value of
// each account and of their total to the cent, with its mark, and each
// account's runs of marks: ...135 rebuilt back from S1 through the rows
// to 2026-10-26, the day before the first that they cover, exact on
// 2026-11-06 to 2026-11-08 at S1 with the interest posted that evening,
// rebuilt on 2026-11-09, by both paths, and exact at S7 on 2026-11-10;
// ...398 exact on its snapshots' days alone; ...783 missing, as is the
// total of the three, which -account of fewer accounts gives. A day is
// its cash and each holding's quantity times its price, each rounded once:
// 2026-11-06 is S1's cash of 1532.17 and the interest's 0.42, 2.1788 AAPL
// at 228.00 (496.77), 1220.89 SWVXX at 1.00 and 12 VTI at 312.00, 6994.25
// in all, which is 3.43 below Schwab's 6997.68 at S1: -3.85 of the closes
// against Schwab's marks and 0.42 of the interest; and 2026-11-10 is 7.09
// above Schwab's 6996.60 at S7, 7.08 of VTI's close and 0.01 of S7's cash,
// which is a cent above its liquidation value less its positions' market
// values. Below the runs, the summary gives each account's value on the
// first and last day, what flowed in and out between them, and the gain:
// ...135 gains 91.36 from 4912.33 rebuilt on 2026-10-26 to 7003.69 exact
// on 2026-11-10, with 2000.00 in, the days that only transactions -json
// files cover noted; ...398 and ...783, and so the total, are refused,
// with no gain, as having no value on a first or last day, naming the
// nearest day that has one, and as having days that no carrier covers,
// whose flows are not known, so that what flowed in and out is -, and null
// in -json, as get_value_history gives it, the total naming the account
// whose refusal it repeats; a first day without a value is fixed by a run
// of -gaps over that day alone, which lists what keeps it missing whatever
// -from the run took, and, of a total that no account has a value on, by no
// fewer accounts. -on shows a day so, -gaps what keeps days missing and the
// snapshots refused, -every the table's rows, by default each of 62 days
// and each month's last of 63, and -json the series, in which each of
// ...135's snapshots gives quantities of the session before that the rows
// rebuild, and the summary, its money in dollars with two places; flags
// that do not go together, and a day or an account that is not one, are
// refused, each with why. The command that the table prints names the
// accounts by their refs, though -account is given a full number. A twin
// whose last snapshot holds 250.00 more cash than the rows explain is
// missing the stretch's days as disagrees, with the held-out deposit that
// explains it and the command that settles it; and its ...135, and its
// total, from 2026-11-05 have no gain, refused as crossing the stretch,
// whose 250.00 the values at either end hold and the flows do not, with
// that command, where the math, which bridges the missing days, would count
// the 250.00 in a gain of 267.28; what flowed in and out of them is -, not
// known, rather than nothing. Valued with -store, as the store that a
// command opens without -store is not, every command that it prints names
// it, in the text and in -json. schwabtx perf runs on the store and the
// twin as testPerf says. No output, of values or of perf, holds a full
// account number. The cases run side by side, as subtests.
func TestValues(t *testing.T) {
	valuesFake(t)
	twin := valuesStore(t, newStoreFile(t))
	var (
		mu      sync.Mutex
		outputs []string
	)
	// command returns a run of schwabtx cmd with args, which keeps what it
	// printed for the scan below.
	command := func(cmd string) func(t *testing.T, args ...string) (string, error) {
		return func(t *testing.T, args ...string) (string, error) {
			t.Helper()
			stdout, stderr, err := runTx(t, append([]string{cmd}, args...)...)
			mu.Lock()
			outputs = append(outputs, stdout+stderr+fmt.Sprint(err))
			mu.Unlock()
			return stdout, err
		}
	}
	values := command("values")
	// The parallel subtests end after this function returns, and so before
	// its cleanups.
	t.Cleanup(func() {
		for _, o := range outputs {
			for _, n := range []string{cashNumber, marginNumber, emptyNumber} {
				if strings.Contains(o, n) {
					t.Errorf("an output holds %s:\n%s", "..."+n[len(n)-3:], o)
				}
			}
		}
	})
	// golden checks that values with args prints want, written after a
	// newline, the twin's path written TWIN.
	golden := func(t *testing.T, want string, args ...string) {
		t.Helper()
		got, err := values(t, args...)
		got = strings.ReplaceAll(got, quoteArg(twin), "TWIN")
		if want = strings.TrimPrefix(want, "\n"); err != nil || got != want {
			t.Errorf("values %s: %v\n%s\nwant\n%s", strings.Join(args, " "), err, got, want)
		}
	}

	t.Run("table", func(t *testing.T) {
		t.Parallel()
		golden(t, `
day         Schwab ...135  mark     Schwab ...398  mark     Schwab ...783  mark     total  mark
2026-10-26        4912.33  rebuilt              -  missing              -  missing      -  missing
2026-10-27        4927.94  rebuilt              -  missing              -  missing      -  missing
2026-10-28        4909.57  rebuilt              -  missing              -  missing      -  missing
2026-10-29        6937.75  rebuilt              -  missing              -  missing      -  missing
2026-10-30        6945.90  rebuilt              -  missing              -  missing      -  missing
2026-10-31        6945.90  rebuilt              -  missing              -  missing      -  missing
2026-11-01        6945.90  rebuilt              -  missing              -  missing      -  missing
2026-11-02        6968.34  rebuilt              -  missing              -  missing      -  missing
2026-11-03        6974.01  rebuilt              -  missing              -  missing      -  missing
2026-11-04        6965.25  rebuilt              -  missing              -  missing      -  missing
2026-11-05        6986.41  rebuilt              -  missing              -  missing      -  missing
2026-11-06        6994.25  exact          5500.44  exact                -  missing      -  missing
2026-11-07        6994.25  exact          5500.44  exact                -  missing      -  missing
2026-11-08        6994.25  exact          5500.44  exact                -  missing      -  missing
2026-11-09        7020.74  rebuilt              -  missing              -  missing      -  missing
2026-11-10        7003.69  exact          5505.94  exact                -  missing      -  missing

Schwab ...135: rebuilt 2026-10-26 to 2026-11-05, exact 2026-11-06 to 2026-11-08, rebuilt 2026-11-09, exact 2026-11-10
Schwab ...398: missing 2026-10-26 to 2026-11-05, exact 2026-11-06 to 2026-11-08, missing 2026-11-09, exact 2026-11-10
Schwab ...783: missing 2026-10-26 to 2026-11-10
total: missing 2026-10-26 to 2026-11-10
the total is missing on 16 days that an account has a value of, since it needs every account's value: -account values fewer accounts

from 2026-10-26 to 2026-11-10, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...135: from 4912.33 rebuilt to 7003.69 exact, in 2000.00, out 0.00, gain 91.36
  notes:
    history_not_established: Schwab ...135: the flows of 2026-10-27 to 2026-11-10 are those that only schwabtx transactions -json files give, which the sync has not established whole
Schwab ...398: from - missing to 5505.94 exact, in -, out -, no gain
  refused:
    period_end_missing: Schwab ...398 has no value on 2026-10-26, the period's first day: the nearest day of the series that has one is 2026-11-06, after it; none before it has one
      fix: what schwabtx values -from 2026-10-26 -to 2026-10-26 -gaps names, which fills the day; or a period whose first day has a value, such as -from 2026-11-06
    flows_unknown: Schwab ...398: no carrier covers 2026-10-27 to 2026-11-10 of the period, so the flows of those days are not known
      fix: export the account's History of those days on schwab.com, of every type and no symbol, then schwabtx import -all-types FILE; or schwabtx transactions -json -n 100000 -lookback N > FILE.json, then schwabtx import FILE.json, N enough days back that the file holds a row of the account from before 2026-10-27: such a file covers only the days strictly between its oldest row's day and its newest's; or schwabtx edit F… -completeness complete, of a History file of those days whose completeness nothing established, if it holds every type and symbol
Schwab ...783: from - missing to - missing, in -, out -, no gain
  refused:
    period_end_missing: Schwab ...783 has no value on 2026-10-26, the period's first day: no day of the series has one
      fix: what schwabtx values -from 2026-10-26 -to 2026-10-26 -gaps names, which fills the day
    period_end_missing: Schwab ...783 has no value on 2026-11-10, the period's last day: no day of the series has one
      fix: what schwabtx values -from 2026-11-10 -to 2026-11-10 -gaps names, which fills the day
    flows_unknown: Schwab ...783: no carrier covers 2026-10-27 to 2026-11-10 of the period, so the flows of those days are not known
      fix: export the account's History of those days on schwab.com, of every type and no symbol, then schwabtx import -all-types FILE; or schwabtx transactions -json -n 100000 -lookback N > FILE.json, then schwabtx import FILE.json, N enough days back that the file holds a row of the account from before 2026-10-27: such a file covers only the days strictly between its oldest row's day and its newest's; or schwabtx edit F… -completeness complete, of a History file of those days whose completeness nothing established, if it holds every type and symbol
total: from - missing to - missing, in -, out -, no gain
  refused:
    period_end_missing: the set's total has no value on 2026-10-26, the period's first day: no day of the series has one; Schwab ...398 and Schwab ...783 have no value on the day, which the set's total needs
      fix: what schwabtx values -from 2026-10-26 -to 2026-10-26 -gaps names, which fills the day; or fewer accounts, those that have a value on the day: -account
    period_end_missing: the set's total has no value on 2026-11-10, the period's last day: no day of the series has one; Schwab ...783 has no value on the day, which the set's total needs
      fix: what schwabtx values -from 2026-11-10 -to 2026-11-10 -gaps names, which fills the day; or fewer accounts, those that have a value on the day: -account
    flows_unknown: as Schwab ...398's above
    flows_unknown: as Schwab ...783's above
  notes:
    history_not_established: Schwab ...135: the flows of 2026-10-27 to 2026-11-10 are those that only schwabtx transactions -json files give, which the sync has not established whole

3 gaps; schwabtx values -gaps says how to fill them
`)
	})
	t.Run("every", func(t *testing.T) {
		t.Parallel()
		golden(t, `
day         Schwab ...135  mark     Schwab ...398  mark     Schwab ...783  mark     total  mark
2026-10-26        4912.33  rebuilt              -  missing              -  missing      -  missing
2026-10-31        6945.90  rebuilt              -  missing              -  missing      -  missing
2026-11-10        7003.69  exact          5505.94  exact                -  missing      -  missing

Schwab ...135: rebuilt 2026-10-26 to 2026-11-05, exact 2026-11-06 to 2026-11-08, rebuilt 2026-11-09, exact 2026-11-10
Schwab ...398: missing 2026-10-26 to 2026-11-05, exact 2026-11-06 to 2026-11-08, missing 2026-11-09, exact 2026-11-10
Schwab ...783: missing 2026-10-26 to 2026-11-10
total: missing 2026-10-26 to 2026-11-10
the total is missing on 16 days that an account has a value of, since it needs every account's value: -account values fewer accounts

from 2026-10-26 to 2026-11-10, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...135: from 4912.33 rebuilt to 7003.69 exact, in 2000.00, out 0.00, gain 91.36
  notes:
    history_not_established: Schwab ...135: the flows of 2026-10-27 to 2026-11-10 are those that only schwabtx transactions -json files give, which the sync has not established whole
Schwab ...398: from - missing to 5505.94 exact, in -, out -, no gain
  refused:
    period_end_missing: Schwab ...398 has no value on 2026-10-26, the period's first day: the nearest day of the series that has one is 2026-11-06, after it; none before it has one
      fix: what schwabtx values -from 2026-10-26 -to 2026-10-26 -gaps names, which fills the day; or a period whose first day has a value, such as -from 2026-11-06
    flows_unknown: Schwab ...398: no carrier covers 2026-10-27 to 2026-11-10 of the period, so the flows of those days are not known
      fix: export the account's History of those days on schwab.com, of every type and no symbol, then schwabtx import -all-types FILE; or schwabtx transactions -json -n 100000 -lookback N > FILE.json, then schwabtx import FILE.json, N enough days back that the file holds a row of the account from before 2026-10-27: such a file covers only the days strictly between its oldest row's day and its newest's; or schwabtx edit F… -completeness complete, of a History file of those days whose completeness nothing established, if it holds every type and symbol
Schwab ...783: from - missing to - missing, in -, out -, no gain
  refused:
    period_end_missing: Schwab ...783 has no value on 2026-10-26, the period's first day: no day of the series has one
      fix: what schwabtx values -from 2026-10-26 -to 2026-10-26 -gaps names, which fills the day
    period_end_missing: Schwab ...783 has no value on 2026-11-10, the period's last day: no day of the series has one
      fix: what schwabtx values -from 2026-11-10 -to 2026-11-10 -gaps names, which fills the day
    flows_unknown: Schwab ...783: no carrier covers 2026-10-27 to 2026-11-10 of the period, so the flows of those days are not known
      fix: export the account's History of those days on schwab.com, of every type and no symbol, then schwabtx import -all-types FILE; or schwabtx transactions -json -n 100000 -lookback N > FILE.json, then schwabtx import FILE.json, N enough days back that the file holds a row of the account from before 2026-10-27: such a file covers only the days strictly between its oldest row's day and its newest's; or schwabtx edit F… -completeness complete, of a History file of those days whose completeness nothing established, if it holds every type and symbol
total: from - missing to - missing, in -, out -, no gain
  refused:
    period_end_missing: the set's total has no value on 2026-10-26, the period's first day: no day of the series has one; Schwab ...398 and Schwab ...783 have no value on the day, which the set's total needs
      fix: what schwabtx values -from 2026-10-26 -to 2026-10-26 -gaps names, which fills the day; or fewer accounts, those that have a value on the day: -account
    period_end_missing: the set's total has no value on 2026-11-10, the period's last day: no day of the series has one; Schwab ...783 has no value on the day, which the set's total needs
      fix: what schwabtx values -from 2026-11-10 -to 2026-11-10 -gaps names, which fills the day; or fewer accounts, those that have a value on the day: -account
    flows_unknown: as Schwab ...398's above
    flows_unknown: as Schwab ...783's above
  notes:
    history_not_established: Schwab ...135: the flows of 2026-10-27 to 2026-11-10 are those that only schwabtx transactions -json files give, which the sync has not established whole

3 gaps; schwabtx values -gaps says how to fill them
`, "-every", "month")
		golden(t, `
day         Schwab ...135  mark       total  mark
2026-10-26        4912.33  rebuilt  4912.33  rebuilt
2026-11-01        6945.90  rebuilt  6945.90  rebuilt
2026-11-08        6994.25  exact    6994.25  exact
2026-11-10        7003.69  exact    7003.69  exact

Schwab ...135: rebuilt 2026-10-26 to 2026-11-05, exact 2026-11-06 to 2026-11-08, rebuilt 2026-11-09, exact 2026-11-10
total: rebuilt 2026-10-26 to 2026-11-05, exact 2026-11-06 to 2026-11-08, rebuilt 2026-11-09, exact 2026-11-10

from 2026-10-26 to 2026-11-10, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...135: from 4912.33 rebuilt to 7003.69 exact, in 2000.00, out 0.00, gain 91.36
  notes:
    history_not_established: Schwab ...135: the flows of 2026-10-27 to 2026-11-10 are those that only schwabtx transactions -json files give, which the sync has not established whole
total: from 4912.33 rebuilt to 7003.69 exact, in 2000.00, out 0.00, gain 91.36
  notes:
    history_not_established: Schwab ...135: the flows of 2026-10-27 to 2026-11-10 are those that only schwabtx transactions -json files give, which the sync has not established whole

no gaps
`, "-every", "week", "-account", "...135")
	})
	t.Run("fewer accounts", func(t *testing.T) {
		t.Parallel()
		golden(t, `
day         Schwab ...135  mark     Schwab ...398  mark        total  mark
2026-11-05        6986.41  rebuilt              -  missing         -  missing
2026-11-06        6994.25  exact          5500.44  exact    12494.69  exact
2026-11-07        6994.25  exact          5500.44  exact    12494.69  exact
2026-11-08        6994.25  exact          5500.44  exact    12494.69  exact
2026-11-09        7020.74  rebuilt              -  missing         -  missing
2026-11-10        7003.69  exact          5505.94  exact    12509.63  exact

Schwab ...135: rebuilt 2026-11-05, exact 2026-11-06 to 2026-11-08, rebuilt 2026-11-09, exact 2026-11-10
Schwab ...398: missing 2026-11-05, exact 2026-11-06 to 2026-11-08, missing 2026-11-09, exact 2026-11-10
total: missing 2026-11-05, exact 2026-11-06 to 2026-11-08, missing 2026-11-09, exact 2026-11-10
the total is missing on 2 days that an account has a value of, since it needs every account's value: -account values fewer accounts

from 2026-11-05 to 2026-11-10, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...135: from 6986.41 rebuilt to 7003.69 exact, in 0.00, out 0.00, gain 17.28
  notes:
    history_not_established: Schwab ...135: the flows of 2026-11-06 to 2026-11-10 are those that only schwabtx transactions -json files give, which the sync has not established whole
Schwab ...398: from - missing to 5505.94 exact, in -, out -, no gain
  refused:
    period_end_missing: Schwab ...398 has no value on 2026-11-05, the period's first day: the nearest day of the series that has one is 2026-11-06, after it; none before it has one
      fix: what schwabtx values -from 2026-11-05 -to 2026-11-05 -gaps names, which fills the day; or a period whose first day has a value, such as -from 2026-11-06
    flows_unknown: Schwab ...398: no carrier covers 2026-11-06 to 2026-11-10 of the period, so the flows of those days are not known
      fix: export the account's History of those days on schwab.com, of every type and no symbol, then schwabtx import -all-types FILE; or schwabtx transactions -json -n 100000 -lookback N > FILE.json, then schwabtx import FILE.json, N enough days back that the file holds a row of the account from before 2026-11-06: such a file covers only the days strictly between its oldest row's day and its newest's; or schwabtx edit F… -completeness complete, of a History file of those days whose completeness nothing established, if it holds every type and symbol
total: from - missing to 12509.63 exact, in -, out -, no gain
  refused:
    period_end_missing: the set's total has no value on 2026-11-05, the period's first day: the nearest day of the series that has one is 2026-11-06, after it; none before it has one; Schwab ...398 has no value on the day, which the set's total needs
      fix: what schwabtx values -from 2026-11-05 -to 2026-11-05 -gaps names, which fills the day; or a period whose first day has a value, such as -from 2026-11-06; or fewer accounts, those that have a value on the day: -account
    flows_unknown: as Schwab ...398's above
  notes:
    history_not_established: Schwab ...135: the flows of 2026-11-06 to 2026-11-10 are those that only schwabtx transactions -json files give, which the sync has not established whole

2 gaps; schwabtx values -account A1,A2 -from 2026-11-05 -gaps says how to fill them
`, "-account", cashNumber+",...398", "-from", "2026-11-05")
		golden(t, `
day         Schwab ...135  mark     total  mark
2026-11-10        7003.69  exact  7003.69  exact

Schwab ...135: exact 2026-11-10
total: exact 2026-11-10

from 2026-11-10 to 2026-11-10, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...135: from 7003.69 exact to 7003.69 exact, in 0.00, out 0.00, gain 0.00
total: from 7003.69 exact to 7003.69 exact, in 0.00, out 0.00, gain 0.00

no gaps
`, "-account", cashNumber, "-from", "2026-11-10")
	})
	t.Run("on an anchor's day", func(t *testing.T) {
		t.Parallel()
		golden(t, `
2026-11-06

Schwab ...135: 6994.25, exact, at S1, fetched 2026-11-06 16:05 New York, which stands for the day; confirmed
  cash 1532.59
  holding  quantity   price  source  session     from    value  Schwab's
  AAPL       2.1788  228.00  close   2026-11-06  P1     496.77    495.70
  SWVXX     1220.89    1.00  unit    2026-11-06  S1    1220.89   1220.89
  VTI            12  312.00  close   2026-11-06  P4    3744.00   3748.92
  Schwab's liquidation value at S1, fetched 2026-11-06 16:05 New York: 6997.68
  ours less Schwab's: -3.43 = -3.85 of the prices + 0.42 of the rows of the window
    the prices     held      at     ours  Schwab's  difference
    AAPL         2.1788  228.00   496.77    495.70        1.07
    SWVXX       1220.89    1.00  1220.89   1220.89        0.00
    VTI              12  312.00  3744.00   3748.92       -4.92
    cash                                                  0.00
    the rows of the window, T9100004: 0.42
  the next snapshot's initial liquidation value, before the next session opened: 6998.10

Schwab ...398: 5500.44, exact, at S2, fetched 2026-11-06 16:05 New York, which stands for the day; confirmed
  cash 5210.44
  holding             quantity   price  source  session     from    value  Schwab's
  META                       1  600.00  close   2026-11-06  P2     600.00    603.40
  XYZ260619P00045000        -2  155.00  mark    2026-11-06  S2    -310.00   -310.00
  Schwab's liquidation value at S2, fetched 2026-11-06 16:05 New York: 5503.84
  ours less Schwab's: -3.40 = -3.40 of the prices + 0.00 of the rows of the window
    the prices          held      at     ours  Schwab's  difference
    META                   1  600.00   600.00    603.40       -3.40
    XYZ260619P00045000    -2  155.00  -310.00   -310.00        0.00
    cash                                                       0.00
    the rows of the window, no row: 0.00
  the next snapshot's initial liquidation value, before the next session opened: 5500.63

Schwab ...783: -, missing
  cash -
  reasons:
    no_anchor: none of the account's snapshots anchors it: S3 (no_liquidation_value, positions_unchecked), S6 (no_liquidation_value, positions_unchecked), S9 (no_liquidation_value, positions_unchecked)

total: -, missing
  reasons:
    account_missing: Schwab ...783 has no value on the day, which the set's total needs
`, "-on", "2026-11-06")
	})
	t.Run("on a rebuilt day", func(t *testing.T) {
		t.Parallel()
		golden(t, `
2026-11-09

Schwab ...135: 7020.74, rebuilt, forward from S4, fetched 2026-11-07 00:05 New York; both paths to it agree
  cash 1303.59
  holding  quantity   price  source  session     from    value  Schwab's
  AAPL       3.1788  229.10  close   2026-11-09  P1     728.26         -
  SWVXX     1220.89    1.00  unit    2026-11-09  S1    1220.89         -
  VTI            12  314.00  close   2026-11-09  P4    3768.00         -
  notes:
    history_not_established: its path crosses 2026-11-06 to 2026-11-09, whose rows only schwabtx transactions -json files give, which the sync has not established whole

total: 7020.74, rebuilt
`, "-on", "11/09/2026", "-account", "...135")
	})
	t.Run("gaps", func(t *testing.T) {
		t.Parallel()
		golden(t, `
2026-10-26 to 2026-11-10: 3 gaps

Schwab ...398: before_history, 12 days, 11 with no other reason found: 2026-10-26 to 2026-11-05, 2026-11-09
  no carrier covers any day of the account, so its history, as the store holds it, holds none
  fix: export the account's History of the days before on schwab.com, of every type and no symbol, then schwabtx import -all-types FILE; or, when the account held nothing before a day, as before it was opened, schwabtx edit A2 -start DATE, DATE that day, which values every day before it at 0

Schwab ...398: not_whole, 1 day, 0 with no other reason found: 2026-11-09
  no carrier covers any day of the account, so no path crosses it
  fix: export the account's History of the days that no carrier covers on schwab.com, of every type and no symbol, then schwabtx import -all-types FILE; or schwabtx transactions -json -n 100000 -lookback N > FILE.json, then schwabtx import FILE.json, N enough days back that the file holds a row of the account from before 2026-11-06, the first day that a path to the missing days crosses, or from before the first of the days that no carrier covers when that is later: such a file covers only the days strictly between its oldest row's day and its newest's

Schwab ...783: no_anchor, 16 days, 16 with no other reason found: 2026-10-26 to 2026-11-10
  none of the account's snapshots anchors it: S3 (no_liquidation_value, positions_unchecked), S6 (no_liquidation_value, positions_unchecked), S9 (no_liquidation_value, positions_unchecked)
  refs: S3, S6, S9
  fix: a snapshot with current balances: schwabtx snapshot, then schwabtx import

every stretch between two snapshots of these days agrees

3 snapshots of these days refused:
Schwab ...783: S3, fetched 2026-11-06 16:05 New York
  no_liquidation_value: S3 has no current liquidationValue on the cent grid
  positions_unchecked: Schwab sent none of S3's holding figures, nor a cashBalance and a liquidation value, to check its positions against
Schwab ...783: S6, fetched 2026-11-07 00:05 New York
  no_liquidation_value: S6 has no current liquidationValue on the cent grid
  positions_unchecked: Schwab sent none of S6's holding figures, nor a cashBalance and a liquidation value, to check its positions against
Schwab ...783: S9, fetched 2026-11-10 16:05 New York
  no_liquidation_value: S9 has no current liquidationValue on the cent grid
  positions_unchecked: Schwab sent none of S9's holding figures, nor a cashBalance and a liquidation value, to check its positions against
`, "-gaps")
	})
	t.Run("json", func(t *testing.T) {
		t.Parallel()
		golden(t, `
{
  "rules": 1,
  "from": "2026-11-05",
  "to": "2026-11-06",
  "accounts": [
    {
      "account_id": 1,
      "account": "...135",
      "label": "Schwab ...135",
      "type": "CASH",
      "anchors": [
        {
          "kind": "snapshot",
          "snapshot": "S1",
          "fetched_at": "2026-11-06T21:05:00Z",
          "market_date": "2026-11-06",
          "in_session": false,
          "admitted": true,
          "refused": [],
          "cash": 1532.17,
          "cash_from": "cash_balance",
          "prev_session_agrees": true,
          "notes": []
        },
        {
          "kind": "snapshot",
          "snapshot": "S4",
          "fetched_at": "2026-11-07T05:05:00Z",
          "market_date": "2026-11-06",
          "in_session": false,
          "admitted": true,
          "refused": [],
          "cash": 1532.59,
          "cash_from": "cash_balance",
          "prev_session_agrees": true,
          "notes": []
        },
        {
          "kind": "snapshot",
          "snapshot": "S7",
          "fetched_at": "2026-11-10T21:05:00Z",
          "market_date": "2026-11-10",
          "in_session": false,
          "admitted": true,
          "refused": [],
          "cash": 1303.59,
          "cash_from": "cash_balance",
          "prev_session_agrees": true,
          "notes": []
        }
      ],
      "splits": [],
      "days": [
        {
          "day": "2026-11-05",
          "mark": "rebuilt",
          "value": 6986.41,
          "known": null,
          "cash": 1532.17,
          "anchor": "S1",
          "path": "back",
          "covered": true,
          "reasons": [],
          "notes": [
            {
              "code": "one_sided",
              "instruments": [],
              "refs": [
                "S1"
              ],
              "text": "only the path back from S1 reaches the day"
            },
            {
              "code": "history_not_established",
              "instruments": [],
              "refs": [],
              "text": "its path crosses 2026-11-06, whose rows only schwabtx transactions -json files give, which the sync has not established whole"
            }
          ]
        },
        {
          "day": "2026-11-06",
          "mark": "exact",
          "value": 6994.25,
          "known": null,
          "cash": 1532.59,
          "anchor": "S1",
          "path": "at",
          "covered": true,
          "reasons": [],
          "notes": [],
          "schwab": {
            "snapshot": "S1",
            "fetched_at": "2026-11-06T21:05:00Z",
            "liquidation_value": 6997.68,
            "difference": -3.43,
            "of_prices": -3.85,
            "of_window": 0.42,
            "prices": [
              {
                "instrument": "AAPL",
                "quantity": 2.1788,
                "basis": "1/1",
                "price": {
                  "source": "close",
                  "session": "2026-11-06",
                  "per_unit": 228.00,
                  "from": "P1"
                },
                "value": 496.77,
                "schwab_value": 495.70
              },
              {
                "instrument": "SWVXX",
                "quantity": 1220.89,
                "basis": "1/1",
                "price": {
                  "source": "unit",
                  "session": "2026-11-06",
                  "per_unit": 1.00,
                  "from": "S1"
                },
                "value": 1220.89,
                "schwab_value": 1220.89
              },
              {
                "instrument": "VTI",
                "quantity": 12,
                "basis": "1/1",
                "price": {
                  "source": "close",
                  "session": "2026-11-06",
                  "per_unit": 312.00,
                  "from": "P4"
                },
                "value": 3744.00,
                "schwab_value": 3748.92
              }
            ],
            "cash": 0.00,
            "window_refs": [
              "T9100004"
            ],
            "next_initial_value": 6998.10
          }
        }
      ]
    }
  ],
  "total": [
    {
      "day": "2026-11-05",
      "mark": "rebuilt",
      "value": 6986.41,
      "known": null,
      "cash": 1532.17,
      "covered": true,
      "reasons": [],
      "notes": []
    },
    {
      "day": "2026-11-06",
      "mark": "exact",
      "value": 6994.25,
      "known": null,
      "cash": 1532.59,
      "covered": true,
      "reasons": [],
      "notes": []
    }
  ],
  "summary": [
    {
      "account_id": 1,
      "label": "Schwab ...135",
      "start": {
        "day": "2026-11-05",
        "mark": "rebuilt",
        "value": 6986.41
      },
      "end": {
        "day": "2026-11-06",
        "mark": "exact",
        "value": 6994.25
      },
      "inflow": 0.00,
      "outflow": 0.00,
      "unknown": 0,
      "gain": 7.84,
      "refused": [],
      "notes": [
        {
          "code": "history_not_established",
          "instruments": [],
          "refs": [
            "A1"
          ],
          "text": "Schwab ...135: the flows of 2026-11-06 are those that only schwabtx transactions -json files give, which the sync has not established whole"
        }
      ]
    },
    {
      "account_id": 0,
      "label": "total",
      "start": {
        "day": "2026-11-05",
        "mark": "rebuilt",
        "value": 6986.41
      },
      "end": {
        "day": "2026-11-06",
        "mark": "exact",
        "value": 6994.25
      },
      "inflow": 0.00,
      "outflow": 0.00,
      "unknown": 0,
      "gain": 7.84,
      "refused": [],
      "notes": [
        {
          "code": "history_not_established",
          "instruments": [],
          "refs": [
            "A1"
          ],
          "text": "Schwab ...135: the flows of 2026-11-06 are those that only schwabtx transactions -json files give, which the sync has not established whole"
        }
      ]
    }
  ],
  "stretches": [
    {
      "account_id": 1,
      "from": "S1",
      "to": "S4",
      "crossable": true,
      "agrees": true,
      "cash": 0.00,
      "quantities": {},
      "candidates": []
    },
    {
      "account_id": 1,
      "from": "S4",
      "to": "S7",
      "crossable": true,
      "agrees": true,
      "cash": 0.00,
      "quantities": {},
      "candidates": []
    }
  ],
  "issues": []
}
`, "-json", "-account", "...135", "-from", "2026-11-05", "-to", "2026-11-06")
		out, err := values(t, "-json")
		if err != nil {
			t.Fatal(err)
		}
		type day struct {
			Day   string       `json:"day"`
			Mark  string       `json:"mark"`
			Value *json.Number `json:"value"`
		}
		var s struct {
			From     string `json:"from"`
			To       string `json:"to"`
			Accounts []struct {
				Account string `json:"account"`
				Days    []day  `json:"days"`
			} `json:"accounts"`
			Total     []day `json:"total"`
			Stretches []struct {
				From   string `json:"from"`
				To     string `json:"to"`
				Agrees bool   `json:"agrees"`
			} `json:"stretches"`
			Issues []struct {
				Code string `json:"code"`
				Days int    `json:"days"`
			} `json:"issues"`
			Summary []struct {
				Label   string       `json:"label"`
				Inflow  *json.Number `json:"inflow"`
				Outflow *json.Number `json:"outflow"`
			} `json:"summary"`
		}
		if err := json.Unmarshal([]byte(out), &s); err != nil {
			t.Fatalf("%v:\n%s", err, out)
		}
		// money writes v as the table does: - for null.
		money := func(v *json.Number) string {
			if v == nil {
				return "-"
			}
			return v.String()
		}
		// days writes each day as the table does.
		days := func(ds []day) string {
			var b strings.Builder
			for _, d := range ds {
				fmt.Fprintf(&b, "%s %s %s\n", d.Day, money(d.Value), d.Mark)
			}
			return b.String()
		}
		var got []string
		for _, a := range s.Accounts {
			got = append(got, a.Account+"\n"+days(a.Days))
		}
		got = append(got, "total\n"+days(s.Total))
		for _, x := range s.Stretches {
			got = append(got, fmt.Sprintf("%s to %s: %t", x.From, x.To, x.Agrees))
		}
		for _, is := range s.Issues {
			got = append(got, fmt.Sprintf("%s: %d", is.Code, is.Days))
		}
		for _, r := range s.Summary {
			got = append(got, fmt.Sprintf("%s: in %s, out %s", r.Label, money(r.Inflow), money(r.Outflow)))
		}
		if want := strings.TrimPrefix(`
...135
2026-10-26 4912.33 rebuilt
2026-10-27 4927.94 rebuilt
2026-10-28 4909.57 rebuilt
2026-10-29 6937.75 rebuilt
2026-10-30 6945.90 rebuilt
2026-10-31 6945.90 rebuilt
2026-11-01 6945.90 rebuilt
2026-11-02 6968.34 rebuilt
2026-11-03 6974.01 rebuilt
2026-11-04 6965.25 rebuilt
2026-11-05 6986.41 rebuilt
2026-11-06 6994.25 exact
2026-11-07 6994.25 exact
2026-11-08 6994.25 exact
2026-11-09 7020.74 rebuilt
2026-11-10 7003.69 exact

...398
2026-10-26 - missing
2026-10-27 - missing
2026-10-28 - missing
2026-10-29 - missing
2026-10-30 - missing
2026-10-31 - missing
2026-11-01 - missing
2026-11-02 - missing
2026-11-03 - missing
2026-11-04 - missing
2026-11-05 - missing
2026-11-06 5500.44 exact
2026-11-07 5500.44 exact
2026-11-08 5500.44 exact
2026-11-09 - missing
2026-11-10 5505.94 exact

...783
2026-10-26 - missing
2026-10-27 - missing
2026-10-28 - missing
2026-10-29 - missing
2026-10-30 - missing
2026-10-31 - missing
2026-11-01 - missing
2026-11-02 - missing
2026-11-03 - missing
2026-11-04 - missing
2026-11-05 - missing
2026-11-06 - missing
2026-11-07 - missing
2026-11-08 - missing
2026-11-09 - missing
2026-11-10 - missing

total
2026-10-26 - missing
2026-10-27 - missing
2026-10-28 - missing
2026-10-29 - missing
2026-10-30 - missing
2026-10-31 - missing
2026-11-01 - missing
2026-11-02 - missing
2026-11-03 - missing
2026-11-04 - missing
2026-11-05 - missing
2026-11-06 - missing
2026-11-07 - missing
2026-11-08 - missing
2026-11-09 - missing
2026-11-10 - missing

S1 to S4: true
S4 to S7: true
S2 to S5: true
S5 to S8: true
before_history: 12
not_whole: 1
no_anchor: 16
Schwab ...135: in 2000.00, out 0.00
Schwab ...398: in -, out -
Schwab ...783: in -, out -
total: in -, out -`, "\n"); s.From != "2026-10-26" || s.To != "2026-11-10" || strings.Join(got, "\n") != want {
			t.Errorf("values -json from %s to %s:\n%s\nwant\n%s", s.From, s.To, strings.Join(got, "\n"), want)
		}

		// With -on, the day holds its holdings, each priced as -on prints
		// it, and the total none.
		out, err = values(t, "-on", "11/09/2026", "-account", "...135", "-json")
		if err != nil {
			t.Fatal(err)
		}
		type holding struct {
			Symbol   string      `json:"symbol"`
			Kind     string      `json:"kind"`
			Quantity json.Number `json:"quantity"`
			Basis    string      `json:"basis"`
			Price    *struct {
				Source  string      `json:"source"`
				Session string      `json:"session"`
				PerUnit json.Number `json:"per_unit"`
				From    string      `json:"from"`
			} `json:"price"`
			Value       *json.Number `json:"value"`
			SchwabValue *json.Number `json:"schwab_value"`
		}
		var on struct {
			From     string `json:"from"`
			To       string `json:"to"`
			Accounts []struct {
				Days []struct {
					Mark     string      `json:"mark"`
					Value    json.Number `json:"value"`
					Cash     json.Number `json:"cash"`
					Path     string      `json:"path"`
					Holdings []holding   `json:"holdings"`
				} `json:"days"`
			} `json:"accounts"`
			Total []struct {
				Holdings []holding `json:"holdings"`
			} `json:"total"`
		}
		if err := json.Unmarshal([]byte(out), &on); err != nil {
			t.Fatalf("%v:\n%s", err, out)
		}
		if on.From != "2026-11-09" || on.To != "2026-11-09" || len(on.Accounts) != 1 || len(on.Accounts[0].Days) != 1 ||
			len(on.Total) != 1 || on.Total[0].Holdings != nil {
			t.Fatalf("values -on 11/09/2026 -json is not one day of one account with no total holdings:\n%s", out)
		}
		d := on.Accounts[0].Days[0]
		got = []string{fmt.Sprintf("%s %s %s cash %s", d.Mark, d.Value, d.Path, d.Cash)}
		for _, h := range d.Holdings {
			if h.Price == nil || h.Value == nil || h.SchwabValue != nil {
				t.Fatalf("values -on 11/09/2026 -json holds %s without a price or a value, or with Schwab's:\n%s", h.Symbol, out)
			}
			got = append(got, fmt.Sprintf("%s %s %s %s %s %s %s %s %s",
				h.Symbol, h.Kind, h.Quantity, h.Basis, h.Price.PerUnit, h.Price.Source, h.Price.Session, h.Price.From, *h.Value))
		}
		if want := strings.TrimPrefix(`
rebuilt 7020.74 forward cash 1303.59
AAPL stock 3.1788 1/1 229.10 close 2026-11-09 P1 728.26
SWVXX stock 1220.89 1/1 1.00 unit 2026-11-09 S1 1220.89
VTI stock 12 1/1 314.00 close 2026-11-09 P4 3768.00`, "\n"); strings.Join(got, "\n") != want {
			t.Errorf("values -on 11/09/2026 -json:\n%s\nwant\n%s", strings.Join(got, "\n"), want)
		}
	})
	t.Run("refused", func(t *testing.T) {
		t.Parallel()
		for _, c := range []struct {
			args []string
			err  string
		}{
			{[]string{"-on", "2026-11-06", "-from", "2026-11-01"}, "-on values one day: give it without -from, -to, -every and -gaps"},
			{[]string{"-gaps", "-json"}, "-json holds the gaps: give -gaps or -json"},
			{[]string{"-every", "month", "-json"}, "-every picks the table's rows: give it without -gaps and -json"},
			{[]string{"-every", "year"}, `-every "year" is none of day, week and month`},
			{[]string{"-from", "2026-11-10", "-to", "2026-11-01"}, "-from 2026-11-10 is after -to 2026-11-01"},
			{[]string{"-on", "2026-11-11"}, "-on 2026-11-11 has not ended yet: the last day that has is 2026-11-10"},
			{[]string{"-from", "2026-11-11"}, "-from 2026-11-11 has not ended yet: the last day that has is 2026-11-10"},
			{[]string{"-on", marginNumber}, `-on "...398" is not a date: give YYYY-MM-DD or MM/DD/YYYY`},
			{[]string{"-account", "11119999"}, `no account in the store matches -account "...999"`},
			{[]string{"now"}, `unexpected argument "now"`},
			{[]string{emptyNumber}, `unexpected argument "...783"`},
		} {
			if out, err := values(t, c.args...); err == nil || err.Error() != c.err || out != "" {
				t.Errorf("values %s: %v, printed %q; want %s", strings.Join(c.args, " "), err, out, c.err)
			}
		}
	})
	t.Run("months", func(t *testing.T) {
		t.Parallel()
		golden(t, `
day         Schwab ...135  mark       total  mark
2026-09-09              -  missing        -  missing
2026-09-30              -  missing        -  missing
2026-10-31        6945.90  rebuilt  6945.90  rebuilt
2026-11-10        7003.69  exact    7003.69  exact

Schwab ...135: missing 2026-09-09 to 2026-10-25, rebuilt 2026-10-26 to 2026-11-05, exact 2026-11-06 to 2026-11-08, rebuilt 2026-11-09, exact 2026-11-10
total: missing 2026-09-09 to 2026-10-25, rebuilt 2026-10-26 to 2026-11-05, exact 2026-11-06 to 2026-11-08, rebuilt 2026-11-09, exact 2026-11-10

from 2026-09-09 to 2026-11-10, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...135: from - missing to 7003.69 exact, in -, out -, no gain
  refused:
    period_end_missing: Schwab ...135 has no value on 2026-09-09, the period's first day: the nearest day of the series that has one is 2026-10-26, after it; none before it has one
      fix: what schwabtx values -from 2026-09-09 -to 2026-09-09 -gaps names, which fills the day; or a period whose first day has a value, such as -from 2026-10-26
    flows_unknown: Schwab ...135: no carrier covers 2026-09-10 to 2026-10-26 of the period, so the flows of those days are not known
      fix: export the account's History of those days on schwab.com, of every type and no symbol, then schwabtx import -all-types FILE; or schwabtx transactions -json -n 100000 -lookback N > FILE.json, then schwabtx import FILE.json, N enough days back that the file holds a row of the account from before 2026-09-10: such a file covers only the days strictly between its oldest row's day and its newest's; or schwabtx edit F… -completeness complete, of a History file of those days whose completeness nothing established, if it holds every type and symbol
  notes:
    history_not_established: Schwab ...135: the flows of 2026-10-27 to 2026-11-10 are those that only schwabtx transactions -json files give, which the sync has not established whole
total: from - missing to 7003.69 exact, in -, out -, no gain
  refused:
    period_end_missing: the set's total has no value on 2026-09-09, the period's first day: the nearest day of the series that has one is 2026-10-26, after it; none before it has one; Schwab ...135 has no value on the day, which the set's total needs
      fix: what schwabtx values -from 2026-09-09 -to 2026-09-09 -gaps names, which fills the day; or a period whose first day has a value, such as -from 2026-10-26
    flows_unknown: as Schwab ...135's above
  notes:
    history_not_established: Schwab ...135: the flows of 2026-10-27 to 2026-11-10 are those that only schwabtx transactions -json files give, which the sync has not established whole

1 gap; schwabtx values -account A1 -from 2026-09-09 -gaps says how to fill them
`, "-account", "...135", "-from", "2026-09-09")
		got, err := values(t, "-account", "...135", "-from", "2026-09-10")
		var days []string
		for line := range strings.Lines(got) {
			if day, _, ok := strings.Cut(line, " "); ok && strings.HasPrefix(day, "2026-") {
				days = append(days, day)
			}
		}
		if err != nil || len(days) != 62 || days[0] != "2026-09-10" || days[61] != "2026-11-10" {
			t.Errorf("values -account ...135 -from 2026-09-10: %v, %d days from %v; want each of the 62 days from 2026-09-10 to 2026-11-10:\n%s",
				err, len(days), days, got)
		}
	})
	t.Run("on an anchor's day with a cent of cash", func(t *testing.T) {
		t.Parallel()
		golden(t, `
2026-11-10

Schwab ...135: 7003.69, exact, at S7, fetched 2026-11-10 16:05 New York, which stands for the day; confirmed
  cash 1303.59
  holding  quantity   price  source  session     from    value  Schwab's
  AAPL       3.1788  227.51  close   2026-11-10  P1     723.21    723.21
  SWVXX     1220.89    1.00  unit    2026-11-10  S1    1220.89   1220.89
  VTI            12  313.00  close   2026-11-10  P4    3756.00   3748.92
  Schwab's liquidation value at S7, fetched 2026-11-10 16:05 New York: 6996.60
  ours less Schwab's: 7.09 = 7.09 of the prices + 0.00 of the rows of the window
    the prices     held      at     ours  Schwab's  difference
    AAPL         3.1788  227.51   723.21    723.21        0.00
    SWVXX       1220.89    1.00  1220.89   1220.89        0.00
    VTI              12  313.00  3756.00   3748.92        7.08
    cash                                                  0.01
    the rows of the window, no row: 0.00

total: 7003.69, exact
`, "-on", "2026-11-10", "-account", "...135")
	})
	t.Run("twin", func(t *testing.T) {
		t.Parallel()
		golden(t, `
day         Schwab ...135  mark       total  mark
2026-11-05        6986.41  rebuilt  6986.41  rebuilt
2026-11-06              -  missing        -  missing
2026-11-07              -  missing        -  missing
2026-11-08              -  missing        -  missing
2026-11-09              -  missing        -  missing
2026-11-10        7253.69  exact    7253.69  exact

Schwab ...135: rebuilt 2026-11-05, missing 2026-11-06 to 2026-11-09, exact 2026-11-10
total: rebuilt 2026-11-05, missing 2026-11-06 to 2026-11-09, exact 2026-11-10

from 2026-11-05 to 2026-11-10, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...135: from 6986.41 rebuilt to 7253.69 exact, in -, out -, no gain
  refused:
    values_unexplained: Schwab ...135: S4 to S7 does not agree: the rows posted between them leave 250.00 of cash unexplained, which its candidates may explain; the values of the period hold it and its flows do not, so that a return across the stretch would count it as gain or loss
      fix: schwabtx edit -store TWIN Cb51d23a9.1 -link none, if no API row is it
  notes:
    history_not_established: Schwab ...135: the flows of 2026-11-06 to 2026-11-10 are those that only schwabtx transactions -json files give, which the sync has not established whole
total: from 6986.41 rebuilt to 7253.69 exact, in -, out -, no gain
  refused:
    values_unexplained: as Schwab ...135's above
  notes:
    history_not_established: Schwab ...135: the flows of 2026-11-06 to 2026-11-10 are those that only schwabtx transactions -json files give, which the sync has not established whole

1 gap; schwabtx values -store TWIN -account A1 -from 2026-11-05 -gaps says how to fill them
`, "-store", twin, "-account", "...135", "-from", "2026-11-05")
		golden(t, `
2026-10-26 to 2026-11-10: 4 gaps

Schwab ...135: disagrees, 4 days, 4 with no other reason found: 2026-11-06 to 2026-11-09
  S4 to S7 does not agree: the rows posted between them leave 250.00 of cash unexplained, which its candidates may explain
  refs: S4, S7
  fix: schwabtx edit -store TWIN Cb51d23a9.1 -link none, if no API row is it

Schwab ...398: before_history, 12 days, 11 with no other reason found: 2026-10-26 to 2026-11-05, 2026-11-09
  no carrier covers any day of the account, so its history, as the store holds it, holds none
  fix: export the account's History of the days before on schwab.com, of every type and no symbol, then schwabtx import -store TWIN -all-types FILE; or, when the account held nothing before a day, as before it was opened, schwabtx edit -store TWIN A2 -start DATE, DATE that day, which values every day before it at 0

Schwab ...398: not_whole, 1 day, 0 with no other reason found: 2026-11-09
  no carrier covers any day of the account, so no path crosses it
  fix: export the account's History of the days that no carrier covers on schwab.com, of every type and no symbol, then schwabtx import -store TWIN -all-types FILE; or schwabtx transactions -json -n 100000 -lookback N > FILE.json, then schwabtx import -store TWIN FILE.json, N enough days back that the file holds a row of the account from before 2026-11-06, the first day that a path to the missing days crosses, or from before the first of the days that no carrier covers when that is later: such a file covers only the days strictly between its oldest row's day and its newest's

Schwab ...783: no_anchor, 16 days, 16 with no other reason found: 2026-10-26 to 2026-11-10
  none of the account's snapshots anchors it: S3 (no_liquidation_value, positions_unchecked), S6 (no_liquidation_value, positions_unchecked), S9 (no_liquidation_value, positions_unchecked)
  refs: S3, S6, S9
  fix: a snapshot with current balances: schwabtx snapshot, then schwabtx import -store TWIN

1 stretch between two snapshots does not agree:
Schwab ...135: S4 to S7, crossable; the rows do not explain cash 250.00
  candidate    why       explains  settle
  Cb51d23a9.1  held_out  yes       schwabtx edit -store TWIN Cb51d23a9.1 -link none, if no API row is it

3 snapshots of these days refused:
Schwab ...783: S3, fetched 2026-11-06 16:05 New York
  no_liquidation_value: S3 has no current liquidationValue on the cent grid
  positions_unchecked: Schwab sent none of S3's holding figures, nor a cashBalance and a liquidation value, to check its positions against
Schwab ...783: S6, fetched 2026-11-07 00:05 New York
  no_liquidation_value: S6 has no current liquidationValue on the cent grid
  positions_unchecked: Schwab sent none of S6's holding figures, nor a cashBalance and a liquidation value, to check its positions against
Schwab ...783: S9, fetched 2026-11-10 16:05 New York
  no_liquidation_value: S9 has no current liquidationValue on the cent grid
  positions_unchecked: Schwab sent none of S9's holding figures, nor a cashBalance and a liquidation value, to check its positions against
`, "-store", twin, "-gaps")

		// -json holds the same: the stretch that does not agree, with what
		// the rows do not explain and its candidate; each issue, with its
		// runs, days and fix; and a missing day's reasons, of an account and
		// of the total; each command naming the twin, as the text does.
		out, err := values(t, "-store", twin, "-json", "-from", "2026-11-05")
		if err != nil {
			t.Fatal(err)
		}
		type reason struct {
			Code string   `json:"code"`
			Refs []string `json:"refs"`
			Text string   `json:"text"`
		}
		type day struct {
			Day     string       `json:"day"`
			Mark    string       `json:"mark"`
			Value   *json.Number `json:"value"`
			Known   *json.Number `json:"known"`
			Reasons []reason     `json:"reasons"`
		}
		var s struct {
			Accounts []struct {
				Account string `json:"account"`
				Days    []day  `json:"days"`
			} `json:"accounts"`
			Total     []day `json:"total"`
			Stretches []struct {
				AccountID  int64                  `json:"account_id"`
				From       string                 `json:"from"`
				To         string                 `json:"to"`
				Crossable  bool                   `json:"crossable"`
				Agrees     bool                   `json:"agrees"`
				Cash       json.Number            `json:"cash"`
				Quantities map[string]json.Number `json:"quantities"`
				Candidates []struct {
					Ref      string `json:"ref"`
					Why      string `json:"why"`
					Settle   string `json:"settle"`
					Explains bool   `json:"explains"`
				} `json:"candidates"`
			} `json:"stretches"`
			Issues []struct {
				AccountID int64       `json:"account_id"`
				Code      string      `json:"code"`
				Refs      []string    `json:"refs"`
				Runs      [][2]string `json:"runs"`
				Days      int         `json:"days"`
				Recovers  int         `json:"recovers"`
				Fix       string      `json:"fix"`
			} `json:"issues"`
		}
		if err := json.Unmarshal([]byte(out), &s); err != nil {
			t.Fatalf("%v:\n%s", err, out)
		}
		twinned := func(text string) string { return strings.ReplaceAll(text, quoteArg(twin), "TWIN") }
		// dayText writes a day: its mark, value, known part and reasons.
		dayText := func(who string, d day) string {
			var b strings.Builder
			fmt.Fprintf(&b, "%s %s: %s %v %v", who, d.Day, d.Mark, d.Value, d.Known)
			for _, r := range d.Reasons {
				fmt.Fprintf(&b, "\n  %s %v: %s", r.Code, r.Refs, r.Text)
			}
			return b.String()
		}
		var got []string
		for _, a := range s.Accounts {
			if a.Account == "...135" && len(a.Days) == 6 {
				got = append(got, dayText(a.Account, a.Days[2]))
			}
		}
		if len(s.Total) == 6 {
			got = append(got, dayText("total", s.Total[2]))
		}
		for _, x := range s.Stretches {
			got = append(got, fmt.Sprintf("A%d %s to %s: crossable %t, agrees %t, cash %s, quantities %v", x.AccountID, x.From, x.To, x.Crossable,
				x.Agrees, x.Cash, x.Quantities))
			for _, c := range x.Candidates {
				got = append(got, fmt.Sprintf("  %s %s %t: %s", c.Ref, c.Why, c.Explains, twinned(c.Settle)))
			}
		}
		for _, is := range s.Issues {
			got = append(got, fmt.Sprintf("A%d %s %v %v, days %d, recovers %d: %s", is.AccountID, is.Code, is.Refs, is.Runs, is.Days, is.Recovers,
				twinned(is.Fix)))
		}
		if want := strings.TrimPrefix(`
...135 2026-11-07: missing <nil> <nil>
  disagrees [S4 S7]: S4 to S7 does not agree: the rows posted between them leave 250.00 of cash unexplained, which its candidates may explain
total 2026-11-07: missing <nil> <nil>
  account_missing [A1 A3]: Schwab ...135 and Schwab ...783 have no value on the day, which the set's total needs
A1 S1 to S4: crossable true, agrees true, cash 0.00, quantities map[]
A1 S4 to S7: crossable true, agrees false, cash 250.00, quantities map[]
  Cb51d23a9.1 held_out true: schwabtx edit -store TWIN Cb51d23a9.1 -link none, if no API row is it
A2 S2 to S5: crossable false, agrees true, cash 0.00, quantities map[]
A2 S5 to S8: crossable false, agrees true, cash 0.00, quantities map[]
A1 disagrees [S4 S7] [[2026-11-06 2026-11-09]], days 4, recovers 4: schwabtx edit -store TWIN Cb51d23a9.1 -link none, if no API row is it
A2 before_history [] [[2026-11-05 2026-11-05] [2026-11-09 2026-11-09]], days 2, recovers 1: export the account's History of the days before on schwab.com, of every type and no symbol, then schwabtx import -store TWIN -all-types FILE; or, when the account held nothing before a day, as before it was opened, schwabtx edit -store TWIN A2 -start DATE, DATE that day, which values every day before it at 0
A2 not_whole [] [[2026-11-09 2026-11-09]], days 1, recovers 0: export the account's History of the days that no carrier covers on schwab.com, of every type and no symbol, then schwabtx import -store TWIN -all-types FILE; or schwabtx transactions -json -n 100000 -lookback N > FILE.json, then schwabtx import -store TWIN FILE.json, N enough days back that the file holds a row of the account from before 2026-11-06, the first day that a path to the missing days crosses, or from before the first of the days that no carrier covers when that is later: such a file covers only the days strictly between its oldest row's day and its newest's
A3 no_anchor [S3 S6 S9] [[2026-11-05 2026-11-10]], days 6, recovers 6: a snapshot with current balances: schwabtx snapshot, then schwabtx import -store TWIN`, "\n"); strings.Join(got, "\n") != want {
			t.Errorf("values -store TWIN -json -from 2026-11-05:\n%s\nwant\n%s", strings.Join(got, "\n"), want)
		}
	})
	t.Run("perf", func(t *testing.T) {
		t.Parallel()
		testPerf(t, command("perf"), twin)
	})
}

// The demo store of §12.2 of the design, made as internal/history makes
// it, through the commands: the fixtures' rows and the demo's in a
// schwabtx transactions -json file, the fixtures' accounts in three
// snapshots, two History exports of every type, and the prices that
// schwabtx prices reads from the fake. Its values are §12.2's, as
// TestDemoGolden of internal/valuation has them: ...398 exact on its
// snapshots' days, the put at its mark of -310.00, ...783 missing as
// no_anchor, ...135 missing as zero_mark on its snapshots' days and
// not_whole on the others, and the total missing. -on of a missing day
// that a path reaches names the anchor and the path, and claims nothing
// of what confirms it, which the series says only of an exact or rebuilt
// day: S7's day is unconfirmed once it is exact. Two revisions to the
// design change what §12.2 shows. With F2's, the total names the accounts
// that keep each of its days missing (account_missing). With F3's, the
// zero_mark issue's fix is a worthless decision, and after
// edit K:c:00507V109 -worthless 2026-11-06, ...135 is exact on 2026-11-06
// to 2026-11-08 at 6993.83 and on 2026-11-10 at 7004.76, with 00507V109
// at 0 from your decision, as TestDemoWorthless has it. From 2026-11-02,
// the summary refuses each account and the total, before the decision and
// after it, since none has a value on 2026-11-02 and no carrier covers the
// days after it; the total's refusal of 2026-11-02, which no account has a
// value on, suggests no fewer accounts, and that of 2026-11-10, which
// ...398 has one on, does. No output holds a full account number. The runs
// of values before the decision run side by side, as subtests, and so do
// those after it.
func TestValuesDemo(t *testing.T) {
	valuesFake(t)
	newStoreFile(t)
	dir := t.TempDir()
	demo := filepath.Join("..", "..", "internal", "history", "testdata", "portable")
	var raws []string
	for _, name := range []string{"", "demo-transactions.json"} {
		b := schwabtest.Fixture(t, "transactions.json")
		if name != "" {
			var err error
			if b, err = os.ReadFile(filepath.Join(demo, name)); err != nil {
				t.Fatal(err)
			}
		}
		var rows []json.RawMessage
		if err := json.Unmarshal(b, &rows); err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			raws = append(raws, string(r))
		}
	}
	var all []json.RawMessage
	for _, n := range []string{cashNumber, marginNumber, emptyNumber} {
		all = append(all, snapshotAccount(t, n, nil))
	}
	var (
		mu      sync.Mutex
		outputs []string
	)
	run := func(t *testing.T, args ...string) string {
		t.Helper()
		stdout, stderr := mustRun(t, args...)
		mu.Lock()
		outputs = append(outputs, stdout+stderr)
		mu.Unlock()
		return stdout
	}
	run(t, "import", "-all-types", writeFile(t, dir, "transactions.json", cliJSON(t, raws...)),
		writeFile(t, dir, "snapshots.jsonl", valuesSnapshots(t,
			[]string{"2026-11-06T21:05:00Z", "2026-11-07T05:05:00Z", "2026-11-10T21:05:00Z"}, all, all, all)),
		filepath.Join(demo, "Individual_XXX783_Transactions_20221101-090000.csv"),
		filepath.Join(demo, "Individual_XXX135_Transactions_20221101-090000.csv"))
	run(t, "prices")
	type demoCase struct {
		args []string
		want string
	}
	cases := []demoCase{
		{[]string{"values", "-from", "2026-11-02"}, `
day         Schwab ...398  mark     Schwab ...135  mark     Schwab ...783  mark     total  mark
2026-11-02              -  missing              -  missing              -  missing      -  missing
2026-11-03              -  missing              -  missing              -  missing      -  missing
2026-11-04              -  missing              -  missing              -  missing      -  missing
2026-11-05              -  missing              -  missing              -  missing      -  missing
2026-11-06        5500.44  exact                -  missing              -  missing      -  missing
2026-11-07        5500.44  exact                -  missing              -  missing      -  missing
2026-11-08        5500.44  exact                -  missing              -  missing      -  missing
2026-11-09              -  missing              -  missing              -  missing      -  missing
2026-11-10        5505.94  exact                -  missing              -  missing      -  missing

Schwab ...398: missing 2026-11-02 to 2026-11-05, exact 2026-11-06 to 2026-11-08, missing 2026-11-09, exact 2026-11-10
Schwab ...135: missing 2026-11-02 to 2026-11-10
Schwab ...783: missing 2026-11-02 to 2026-11-10
total: missing 2026-11-02 to 2026-11-10
the total is missing on 4 days that an account has a value of, since it needs every account's value: -account values fewer accounts

from 2026-11-02 to 2026-11-10, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...398: from - missing to 5505.94 exact, in -, out -, no gain
  refused:
    period_end_missing: Schwab ...398 has no value on 2026-11-02, the period's first day: the nearest day of the series that has one is 2026-11-06, after it; none before it has one
      fix: what schwabtx values -from 2026-11-02 -to 2026-11-02 -gaps names, which fills the day; or a period whose first day has a value, such as -from 2026-11-06
    flows_unknown: Schwab ...398: no carrier covers 2026-11-03 to 2026-11-10 of the period, so the flows of those days are not known
      fix: export the account's History of those days on schwab.com, of every type and no symbol, then schwabtx import -all-types FILE; or schwabtx transactions -json -n 100000 -lookback N > FILE.json, then schwabtx import FILE.json, N enough days back that the file holds a row of the account from before 2026-11-03: such a file covers only the days strictly between its oldest row's day and its newest's; or schwabtx edit F… -completeness complete, of a History file of those days whose completeness nothing established, if it holds every type and symbol
Schwab ...135: from - missing to - missing, in -, out -, no gain
  refused:
    period_end_missing: Schwab ...135 has no value on 2026-11-02, the period's first day: no day of the series has one
      fix: what schwabtx values -from 2026-11-02 -to 2026-11-02 -gaps names, which fills the day
    period_end_missing: Schwab ...135 has no value on 2026-11-10, the period's last day: no day of the series has one
      fix: what schwabtx values -from 2026-11-10 -to 2026-11-10 -gaps names, which fills the day
    flows_unknown: Schwab ...135: no carrier covers 2026-11-03 to 2026-11-10 of the period, so the flows of those days are not known
      fix: export the account's History of those days on schwab.com, of every type and no symbol, then schwabtx import -all-types FILE; or schwabtx transactions -json -n 100000 -lookback N > FILE.json, then schwabtx import FILE.json, N enough days back that the file holds a row of the account from before 2026-11-03: such a file covers only the days strictly between its oldest row's day and its newest's; or schwabtx edit F… -completeness complete, of a History file of those days whose completeness nothing established, if it holds every type and symbol
Schwab ...783: from - missing to - missing, in -, out -, no gain
  refused:
    period_end_missing: Schwab ...783 has no value on 2026-11-02, the period's first day: no day of the series has one
      fix: what schwabtx values -from 2026-11-02 -to 2026-11-02 -gaps names, which fills the day
    period_end_missing: Schwab ...783 has no value on 2026-11-10, the period's last day: no day of the series has one
      fix: what schwabtx values -from 2026-11-10 -to 2026-11-10 -gaps names, which fills the day
    flows_unknown: Schwab ...783: no carrier covers 2026-11-03 to 2026-11-10 of the period, so the flows of those days are not known
      fix: export the account's History of those days on schwab.com, of every type and no symbol, then schwabtx import -all-types FILE; or schwabtx transactions -json -n 100000 -lookback N > FILE.json, then schwabtx import FILE.json, N enough days back that the file holds a row of the account from before 2026-11-03: such a file covers only the days strictly between its oldest row's day and its newest's; or schwabtx edit F… -completeness complete, of a History file of those days whose completeness nothing established, if it holds every type and symbol
total: from - missing to - missing, in -, out -, no gain
  refused:
    period_end_missing: the set's total has no value on 2026-11-02, the period's first day: no day of the series has one; Schwab ...398, Schwab ...135 and Schwab ...783 have no value on the day, which the set's total needs
      fix: what schwabtx values -from 2026-11-02 -to 2026-11-02 -gaps names, which fills the day
    period_end_missing: the set's total has no value on 2026-11-10, the period's last day: no day of the series has one; Schwab ...135 and Schwab ...783 have no value on the day, which the set's total needs
      fix: what schwabtx values -from 2026-11-10 -to 2026-11-10 -gaps names, which fills the day; or fewer accounts, those that have a value on the day: -account
    flows_unknown: as Schwab ...398's above
    flows_unknown: as Schwab ...135's above
    flows_unknown: as Schwab ...783's above

4 gaps; schwabtx values -from 2026-11-02 -gaps says how to fill them
`},
		{[]string{"values", "-on", "2026-11-06"}, `
2026-11-06

Schwab ...398: 5500.44, exact, at S2, fetched 2026-11-06 16:05 New York, which stands for the day; confirmed
  cash 5210.44
  holding             quantity   price  source  session     from    value  Schwab's
  META                       1  600.00  close   2026-11-06  P4     600.00    603.40
  XYZ260619P00045000        -2  155.00  mark    2026-11-06  S2    -310.00   -310.00
  Schwab's liquidation value at S2, fetched 2026-11-06 16:05 New York: 5503.84
  ours less Schwab's: -3.40 = -3.40 of the prices + 0.00 of the rows of the window
    the prices          held      at     ours  Schwab's  difference
    META                   1  600.00   600.00    603.40       -3.40
    XYZ260619P00045000    -2  155.00  -310.00   -310.00        0.00
    cash                                                       0.00
    the rows of the window, no row: 0.00
  the next snapshot's initial liquidation value, before the next session opened: 5500.63

Schwab ...135: -, missing, at S1, fetched 2026-11-06 16:05 New York, which stands for the day
  known 6993.83: its cash and the holdings priced, which is no value
  cash 1532.17
  holding    quantity   price  source  session     from    value  Schwab's
  00507V109        10       -  -       -           -           -      0.00
  AAPL         2.1788  228.00  close   2026-11-06  P1     496.77    495.70
  SWVXX       1220.89    1.00  unit    2026-11-06  S1    1220.89   1220.89
  VTI              12  312.00  close   2026-11-06  P12   3744.00   3748.92
  Schwab's liquidation value at S1, fetched 2026-11-06 16:05 New York: 6997.68
  ours less Schwab's: none, since the day is not exact at S1
  the next snapshot's initial liquidation value, before the next session opened: 6975.01
  reasons:
    zero_mark: S1 values its 10 of 00507V109 at 0, which is no price

Schwab ...783: -, missing
  cash -
  reasons:
    no_anchor: none of the account's snapshots anchors it: S3 (no_liquidation_value, positions_unchecked), S6 (no_liquidation_value, positions_unchecked), S9 (no_liquidation_value, positions_unchecked)

total: -, missing
  reasons:
    account_missing: Schwab ...135 and Schwab ...783 have no value on the day, which the set's total needs
`},
		{[]string{"values", "-on", "2026-11-10", "-account", "...135"}, `
2026-11-10

Schwab ...135: -, missing, at S7, fetched 2026-11-10 16:05 New York, which stands for the day
  known 7004.76: its cash and the holdings priced, which is no value
  cash 1532.17
  holding    quantity   price  source  session     from    value  Schwab's
  00507V109        10       -  -       -           -           -      0.00
  AAPL         2.1788  227.51  close   2026-11-10  P1     495.70    495.70
  SWVXX       1220.89    1.00  unit    2026-11-10  S1    1220.89   1220.89
  VTI              12  313.00  close   2026-11-10  P12   3756.00   3748.92
  Schwab's liquidation value at S7, fetched 2026-11-10 16:05 New York: 6997.68
  ours less Schwab's: none, since the day is not exact at S7
  reasons:
    zero_mark: S7 values its 10 of 00507V109 at 0, which is no price

total: -, missing
  known 7004.76: the accounts' values and known parts, which is no value
  reasons:
    account_missing: Schwab ...135 has no value on the day, which the set's total needs
`},
		{[]string{"values", "-gaps", "-from", "2026-11-02", "-account", "...135"}, `
2026-11-02 to 2026-11-10: 2 gaps

Schwab ...135: not_whole, 5 days, 5 with no other reason found: 2026-11-02 to 2026-11-05, 2026-11-09
  no carrier covers the days from 2025-06-02 on, so no path crosses it
  fix: export the account's History of the days that no carrier covers on schwab.com, of every type and no symbol, then schwabtx import -all-types FILE; or schwabtx transactions -json -n 100000 -lookback N > FILE.json, then schwabtx import FILE.json, N enough days back that the file holds a row of the account from before 2026-11-03, the first day that a path to the missing days crosses, or from before the first of the days that no carrier covers when that is later: such a file covers only the days strictly between its oldest row's day and its newest's

Schwab ...135: zero_mark, 4 days, 4 with no other reason found: 2026-11-06 to 2026-11-08, 2026-11-10
  S1 and S7 value 00507V109 at 0, which is no price
  instruments: 00507V109
  refs: S1, S7
  fix: schwabtx edit K:… -worthless DATE, of a key of 00507V109, when it was worth nothing from DATE, as a delisted security that Schwab values at 0 may be: DATE on or before 2026-11-06, the issue's first day; else none: the store holds no other price of it on those days

every stretch between two snapshots of these days agrees

no snapshot of these days was refused
`},
		{[]string{"edit", "K:c:00507V109", "-worthless", "2026-11-06"}, `
K:c:00507V109 -worthless 2026-11-06: recorded; no transaction is booked otherwise
  K:c:00507V109: its security is worth 0 on each day from 2026-11-06, in every account, unless a mark or a trade's price from that day is not 0
`},
		{[]string{"values", "-from", "2026-11-02"}, `
day         Schwab ...398  mark     Schwab ...135  mark     Schwab ...783  mark     total  mark
2026-11-02              -  missing              -  missing              -  missing      -  missing
2026-11-03              -  missing              -  missing              -  missing      -  missing
2026-11-04              -  missing              -  missing              -  missing      -  missing
2026-11-05              -  missing              -  missing              -  missing      -  missing
2026-11-06        5500.44  exact          6993.83  exact                -  missing      -  missing
2026-11-07        5500.44  exact          6993.83  exact                -  missing      -  missing
2026-11-08        5500.44  exact          6993.83  exact                -  missing      -  missing
2026-11-09              -  missing              -  missing              -  missing      -  missing
2026-11-10        5505.94  exact          7004.76  exact                -  missing      -  missing

Schwab ...398: missing 2026-11-02 to 2026-11-05, exact 2026-11-06 to 2026-11-08, missing 2026-11-09, exact 2026-11-10
Schwab ...135: missing 2026-11-02 to 2026-11-05, exact 2026-11-06 to 2026-11-08, missing 2026-11-09, exact 2026-11-10
Schwab ...783: missing 2026-11-02 to 2026-11-10
total: missing 2026-11-02 to 2026-11-10
the total is missing on 4 days that an account has a value of, since it needs every account's value: -account values fewer accounts

from 2026-11-02 to 2026-11-10, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...398: from - missing to 5505.94 exact, in -, out -, no gain
  refused:
    period_end_missing: Schwab ...398 has no value on 2026-11-02, the period's first day: the nearest day of the series that has one is 2026-11-06, after it; none before it has one
      fix: what schwabtx values -from 2026-11-02 -to 2026-11-02 -gaps names, which fills the day; or a period whose first day has a value, such as -from 2026-11-06
    flows_unknown: Schwab ...398: no carrier covers 2026-11-03 to 2026-11-10 of the period, so the flows of those days are not known
      fix: export the account's History of those days on schwab.com, of every type and no symbol, then schwabtx import -all-types FILE; or schwabtx transactions -json -n 100000 -lookback N > FILE.json, then schwabtx import FILE.json, N enough days back that the file holds a row of the account from before 2026-11-03: such a file covers only the days strictly between its oldest row's day and its newest's; or schwabtx edit F… -completeness complete, of a History file of those days whose completeness nothing established, if it holds every type and symbol
Schwab ...135: from - missing to 7004.76 exact, in -, out -, no gain
  refused:
    period_end_missing: Schwab ...135 has no value on 2026-11-02, the period's first day: the nearest day of the series that has one is 2026-11-06, after it; none before it has one
      fix: what schwabtx values -from 2026-11-02 -to 2026-11-02 -gaps names, which fills the day; or a period whose first day has a value, such as -from 2026-11-06
    flows_unknown: Schwab ...135: no carrier covers 2026-11-03 to 2026-11-10 of the period, so the flows of those days are not known
      fix: export the account's History of those days on schwab.com, of every type and no symbol, then schwabtx import -all-types FILE; or schwabtx transactions -json -n 100000 -lookback N > FILE.json, then schwabtx import FILE.json, N enough days back that the file holds a row of the account from before 2026-11-03: such a file covers only the days strictly between its oldest row's day and its newest's; or schwabtx edit F… -completeness complete, of a History file of those days whose completeness nothing established, if it holds every type and symbol
Schwab ...783: from - missing to - missing, in -, out -, no gain
  refused:
    period_end_missing: Schwab ...783 has no value on 2026-11-02, the period's first day: no day of the series has one
      fix: what schwabtx values -from 2026-11-02 -to 2026-11-02 -gaps names, which fills the day
    period_end_missing: Schwab ...783 has no value on 2026-11-10, the period's last day: no day of the series has one
      fix: what schwabtx values -from 2026-11-10 -to 2026-11-10 -gaps names, which fills the day
    flows_unknown: Schwab ...783: no carrier covers 2026-11-03 to 2026-11-10 of the period, so the flows of those days are not known
      fix: export the account's History of those days on schwab.com, of every type and no symbol, then schwabtx import -all-types FILE; or schwabtx transactions -json -n 100000 -lookback N > FILE.json, then schwabtx import FILE.json, N enough days back that the file holds a row of the account from before 2026-11-03: such a file covers only the days strictly between its oldest row's day and its newest's; or schwabtx edit F… -completeness complete, of a History file of those days whose completeness nothing established, if it holds every type and symbol
total: from - missing to - missing, in -, out -, no gain
  refused:
    period_end_missing: the set's total has no value on 2026-11-02, the period's first day: no day of the series has one; Schwab ...398, Schwab ...135 and Schwab ...783 have no value on the day, which the set's total needs
      fix: what schwabtx values -from 2026-11-02 -to 2026-11-02 -gaps names, which fills the day
    period_end_missing: the set's total has no value on 2026-11-10, the period's last day: no day of the series has one; Schwab ...783 has no value on the day, which the set's total needs
      fix: what schwabtx values -from 2026-11-10 -to 2026-11-10 -gaps names, which fills the day; or fewer accounts, those that have a value on the day: -account
    flows_unknown: as Schwab ...398's above
    flows_unknown: as Schwab ...135's above
    flows_unknown: as Schwab ...783's above

3 gaps; schwabtx values -from 2026-11-02 -gaps says how to fill them
`},
		{[]string{"values", "-on", "2026-11-10", "-account", "...135"}, `
2026-11-10

Schwab ...135: 7004.76, exact, at S7, fetched 2026-11-10 16:05 New York, which stands for the day; unconfirmed
  cash 1532.17
  holding    quantity   price  source  session     from             value  Schwab's
  00507V109        10    0.00  unit    2026-11-10  K:c:00507V109     0.00      0.00
  AAPL         2.1788  227.51  close   2026-11-10  P1              495.70    495.70
  SWVXX       1220.89    1.00  unit    2026-11-10  S1             1220.89   1220.89
  VTI              12  313.00  close   2026-11-10  P12            3756.00   3748.92
  Schwab's liquidation value at S7, fetched 2026-11-10 16:05 New York: 6997.68
  ours less Schwab's: 7.08 = 7.08 of the prices + 0.00 of the rows of the window
    the prices     held      at     ours  Schwab's  difference
    00507V109        10    0.00     0.00      0.00        0.00
    AAPL         2.1788  227.51   495.70    495.70        0.00
    SWVXX       1220.89    1.00  1220.89   1220.89        0.00
    VTI              12  313.00  3756.00   3748.92        7.08
    cash                                                  0.00
    the rows of the window, no row: 0.00
  notes:
    unconfirmed: S7 was fetched before the end of 2026-11-10, and nothing confirms the rows posted from then to the end of the day: no carrier covers every day from 2026-11-10 to it, and no snapshot fetched after it is reached through stretches that agree
    worthless: 00507V109 was worth nothing from 2026-11-06, by your decision on K:c:00507V109: it is worth 0 on each day from then, in every account
    joined_by_id: AAPL is the id of K:i:1973757747 and K:s:FILE:AAPL@2022-11-01, which the store keeps apart as 2 securities and the series takes as one
    joined_by_id: VTI is the id of K:c:922908769 and K:s:FILE:VTI@2022-11-01, which the store keeps apart as 2 securities and the series takes as one

total: 7004.76, exact
`},
	}
	check := func(t *testing.T, c demoCase) {
		t.Helper()
		if got, want := run(t, c.args...), strings.TrimPrefix(c.want, "\n"); got != want {
			t.Errorf("%s:\n%s\nwant\n%s", strings.Join(c.args, " "), got, want)
		}
	}
	// side runs each case of cs side by side, and returns once all have.
	side := func(name string, cs []demoCase) {
		t.Run(name, func(t *testing.T) {
			for _, c := range cs {
				t.Run(strings.Join(c.args[1:], " "), func(t *testing.T) {
					t.Parallel()
					check(t, c)
				})
			}
		})
	}
	edit := slices.IndexFunc(cases, func(c demoCase) bool { return c.args[0] == "edit" })
	side("before the decision", cases[:edit])
	check(t, cases[edit])
	side("after it", cases[edit+1:])
	for _, o := range outputs {
		for _, n := range []string{cashNumber, marginNumber, emptyNumber} {
			if strings.Contains(o, n) {
				t.Errorf("an output holds %s:\n%s", "..."+n[len(n)-3:], o)
			}
		}
	}
}

// priceText writes a price per unit as a decimal number that JSON takes:
// two places of a whole number of cents, up to six of any other, and every
// place it takes of one that six would write as a whole number, as they
// would a mark near one, whether of a large holding or of one worth a cent.
func TestPriceText(t *testing.T) {
	for _, c := range []struct {
		price float64
		want  string
	}{
		{228, "228.00"},
		{1, "1.00"},
		{0, "0.00"},
		{99.75, "99.75"},
		{0.123456789, "0.123457"},
		{1.0000041, "1.000004"},
		{3_000_000.01 / 30_000, "100.00000033333333"},
		{12_345.68 / 12_345.678, "1.0000001620000132"},
		{99.9999996, "99.9999996"},
		{0.01 / 100_000, "0.0000001"},
	} {
		got := priceText(c.price)
		if got != c.want || !json.Valid([]byte(got)) {
			t.Errorf("priceText(%v) = %q, want %q, a JSON number", c.price, got, c.want)
		}
	}
}

// -on, -gaps and -json write every part of a series that the stores of
// TestValues hold none of, from a series written by hand, of one day:
// ...135 exact at S1, holding VTI at a basis of 2/1, so that Schwab's
// part of it is 100 at 99.75 x 2/1, and two marks that six places would
// write as whole numbers, of 30,000 shares worth 3,000,000.01 and of
// 100,000 worth 0.01; its difference from Schwab's figure -0.42, of
// prices that hold an instrument whose positions net to 0, written -, and
// a cent of cash; ...398 missing, though its path forward from S2 reaches
// the day, which says nothing of what confirms that path, with its known
// part, its reasons and a split of no known ratio; a stretch that does not
// agree, of cash and VTI, with its candidate; an issue whose fix ends in
// schwabtx import; and a summary of the one day, ...135's gain 0.00 and
// ...398's refused once, and so the total's, as the day is both the
// period's first and its last. Read from a store that is not the default,
// each command in a fix, a settle or a refusal names it, in the text and in
// -json; its
// path holds a space, so that it is quoted on every system, and in -json
// it is written as a JSON string writes it, escapes and all.
func TestValuesWriters(t *testing.T) {
	def, other := filepath.Join(t.TempDir(), "history.db"), filepath.Join(t.TempDir(), "other store.db")
	t.Setenv("SCHWAB_STORE_FILE", def)
	one, two := valuation.Ratio{Num: 1, Den: 1}, valuation.Ratio{Num: 2, Den: 1}
	const opt = "XYZ260619P00045000"
	fetched := func(day int) time.Time { return time.Date(2026, 6, day, 20, 5, 0, 0, time.UTC) }
	vti := &valuation.Price{Source: "close", Session: "2026-06-03", PerUnit: 99.75, From: "P2"}
	bigf := &valuation.Price{Source: "mark", Session: "2026-06-03", PerUnit: 3_000_000.01 / 30_000, From: "S1"}
	dlst := &valuation.Price{Source: "mark", Session: "2026-06-03", PerUnit: 0.01 / 100_000, From: "S1"}
	unpriced := valuation.Reason{
		Code: "unpriced", IDs: []string{opt},
		Text: "no observation of the day prices " + opt + ", which only a snapshot's mark of the day prices",
	}
	s := &valuation.Series{
		Version: 1, From: "2026-06-03", To: "2026-06-03",
		Accounts: []valuation.AccountSeries{
			{
				AccountID: 1, Label: "Schwab ...135", Type: "CASH",
				Anchors: []valuation.Anchor{{
					Kind: "snapshot", Snapshot: "S1", FetchedAt: fetched(3), MarketDate: "2026-06-03", Admitted: true,
					CashCents: 100_000, CashFrom: "cash_balance",
				}},
				Splits: []valuation.Split{{ID: "VTI", Ex: "2026-06-08", Ratio: two, From: "revision", Refs: []string{"P1", "P2"}, Applied: true}},
				Days: []valuation.Day{{
					Day: "2026-06-03", Mark: valuation.Exact, Cents: new(int64(302_094_964)), CashCents: new(int64(99_962)), Anchor: "S1", Path: "at",
					Covered: true,
					Holdings: []valuation.Holding{
						{
							ID: "BIGF", Symbol: "BIGF", Kind: "stock", Micros: 30_000_000_000, Basis: one, Price: bigf, Cents: new(int64(300_000_001)),
							SchwabCents: new(int64(300_000_001)),
						},
						{
							ID: "DLST", Symbol: "DLST", Kind: "stock", Micros: 100_000_000_000, Basis: one, Price: dlst, Cents: new(int64(1)),
							SchwabCents: new(int64(1)),
						},
						{
							ID: "VTI", Symbol: "VTI", Kind: "stock", Micros: 100_000_000, Basis: two, Price: vti, Cents: new(int64(1_995_000)),
							SchwabCents: new(int64(1_995_000)),
						},
					},
					Schwab: &valuation.Schwab{
						Snapshot: "S1", FetchedAt: fetched(3), LiquidationCents: new(int64(302_095_006)), DiffCents: new(int64(-42)),
						PriceCents: -4, WindowCents: -38,
						Prices: []valuation.SchwabPrice{
							{ID: "BIGF", Micros: 30_000_000_000, Price: bigf, Basis: one, Cents: 300_000_001, SchwabCents: 300_000_001},
							{ID: "DLST", Micros: 100_000_000_000, Price: dlst, Basis: one, Cents: 1, SchwabCents: 1},
							{ID: "VTI", Micros: 100_000_000, Price: vti, Basis: two, Cents: 1_995_000, SchwabCents: 1_995_000},
							{ID: "XYZ", Basis: one, SchwabCents: 5},
						},
						CashCents: 1, WindowRefs: []string{"T1"},
					},
				}},
			},
			{
				AccountID: 2, Label: "Schwab ...398", Type: "MARGIN",
				Anchors: []valuation.Anchor{
					{
						Kind: "snapshot", Snapshot: "S2", FetchedAt: fetched(2), MarketDate: "2026-06-02", Admitted: true, CashCents: 25_000,
						CashFrom: "liquidation", Notes: []valuation.Reason{{
							Code: "cash_from_liquidation", Refs: []string{"S2"},
							Text: "S2's cash is its liquidation value less its positions' market values",
						}},
					},
					{Kind: "snapshot", Snapshot: "S3", FetchedAt: fetched(3), MarketDate: "2026-06-03", Refused: []valuation.Reason{{
						Code: "no_liquidation_value", Refs: []string{"S3"}, Text: "S3 has no current liquidationValue on the cent grid",
					}}},
					{
						Kind: "snapshot", Snapshot: "S5", FetchedAt: fetched(5), MarketDate: "2026-06-05", Admitted: true, CashCents: 50_000,
						CashFrom: "cash_balance", PrevSessionAgrees: new(true),
					},
				},
				Splits: []valuation.Split{{ID: "VTI", Credit: "2026-06-08", From: "credit", Refs: []string{"T9"}}},
				Days: []valuation.Day{{
					Day: "2026-06-03", Mark: valuation.Missing, KnownCents: new(int64(1_022_500)), CashCents: new(int64(25_000)), Anchor: "S2",
					Path: "forward", Covered: true,
					Holdings: []valuation.Holding{
						{ID: "VTI", Symbol: "VTI", Kind: "stock", Micros: 50_000_000, Basis: two, Price: vti, Cents: new(int64(997_500))},
						{ID: opt, Symbol: "XYZ   260619P00045000", Kind: "option", Micros: -2_000_000, Basis: one},
					},
					Reasons: []valuation.Reason{unpriced},
				}},
			},
		},
		Total: []valuation.Day{{
			Day: "2026-06-03", Mark: valuation.Missing, KnownCents: new(int64(303_117_464)), CashCents: new(int64(124_962)), Covered: true,
			Reasons: []valuation.Reason{{Code: "account_missing", Refs: []string{"A2"}, Text: "Schwab ...398 has no value on the day, which the set's total needs"}},
		}},
		Stretches: []valuation.Stretch{{
			AccountID: 2, From: "S2", To: "S5", CashCents: 25_000, Micros: map[string]int64{"VTI": -1_500_000},
			Candidates: []valuation.Candidate{{Ref: "C1.2", Why: "held_out", Settle: "schwabtx edit C1.2 -link none, if no API row is it", Explains: true}},
		}},
		Issues: []valuation.Issue{{
			AccountID: 2, Code: "unpriced", IDs: []string{opt}, Runs: [][2]nytime.Date{{"2026-06-03", "2026-06-03"}}, Days: 1, Recovers: 1,
			Text: unpriced.Text, Fix: "none for the days past; a snapshot of each day from now on prices it by its mark: schwabtx snapshot, then schwabtx import",
		}},
	}
	in := &history.ValuationInput{Accounts: []history.ValAccount{{ID: 1, Masked: "...135"}, {ID: 2, Masked: "...398"}}}
	// written is what write writes, through withStore of the other store
	// as runValues writes it, its path written OTHER.
	written := func(write func(b *strings.Builder)) string {
		var b strings.Builder
		write(&b)
		return strings.ReplaceAll(withStore(other, b.String()), quoteArg(other), "OTHER")
	}
	for _, c := range []struct {
		what, got, want string
	}{
		{"-on", written(func(b *strings.Builder) { writeValuesOn(b, s) }), `
2026-06-03

Schwab ...135: 3020949.64, exact, at S1, fetched 2026-06-03 16:05 New York, which stands for the day; confirmed
  cash 999.62
  holding  quantity               price  source  session     from       value    Schwab's
  BIGF        30000  100.00000033333333  mark    2026-06-03  S1    3000000.01  3000000.01
  DLST       100000           0.0000001  mark    2026-06-03  S1          0.01        0.01
  VTI           100         99.75 x 2/1  close   2026-06-03  P2      19950.00    19950.00
  Schwab's liquidation value at S1, fetched 2026-06-03 16:05 New York: 3020950.06
  ours less Schwab's: -0.42 = -0.04 of the prices + -0.38 of the rows of the window
    the prices    held                  at        ours    Schwab's  difference
    BIGF         30000  100.00000033333333  3000000.01  3000000.01        0.00
    DLST        100000           0.0000001        0.01        0.01        0.00
    VTI            100         99.75 x 2/1    19950.00    19950.00        0.00
    XYZ              0                   -        0.00        0.05       -0.05
    cash                                                                  0.01
    the rows of the window, T1: -0.38

Schwab ...398: -, missing, forward from S2, fetched 2026-06-02 16:05 New York
  known 10225.00: its cash and the holdings priced, which is no value
  cash 250.00
  holding             quantity        price  source  session     from    value  Schwab's
  VTI                       50  99.75 x 2/1  close   2026-06-03  P2    9975.00         -
  XYZ260619P00045000        -2            -  -       -           -           -         -
  reasons:
    unpriced: no observation of the day prices XYZ260619P00045000, which only a snapshot's mark of the day prices

total: -, missing
  known 3031174.64: the accounts' values and known parts, which is no value
  reasons:
    account_missing: Schwab ...398 has no value on the day, which the set's total needs
`},
		{"-gaps", written(func(b *strings.Builder) { writeGaps(b, s) }), `
2026-06-03 to 2026-06-03: 1 gap

Schwab ...398: unpriced, 1 day, 1 with no other reason found: 2026-06-03
  no observation of the day prices XYZ260619P00045000, which only a snapshot's mark of the day prices
  instruments: XYZ260619P00045000
  fix: none for the days past; a snapshot of each day from now on prices it by its mark: schwabtx snapshot, then schwabtx import -store OTHER

1 stretch between two snapshots does not agree:
Schwab ...398: S2 to S5, not crossable; the rows do not explain cash 250.00, VTI -1.5
  candidate  why       explains  settle
  C1.2       held_out  yes       schwabtx edit -store OTHER C1.2 -link none, if no API row is it

1 snapshot of these days refused:
Schwab ...398: S3, fetched 2026-06-03 16:05 New York
  no_liquidation_value: S3 has no current liquidationValue on the cent grid
`},
	} {
		if want := strings.TrimPrefix(c.want, "\n"); c.got != want {
			t.Errorf("%s:\n%s\nwant\n%s", c.what, c.got, want)
		}
	}
	var b bytes.Buffer
	if err := writeValuesJSON(&b, other, in, s); err != nil {
		t.Fatal(err)
	}
	// inJSON is s as the JSON writes it in a string, without the string's
	// own quotes, which are cut rather than trimmed: a path quoted for the
	// shells of Windows ends in a quote, which JSON writes \", and the
	// escape stays whole.
	inJSON := func(s string) string {
		var j bytes.Buffer
		enc := json.NewEncoder(&j)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(s); err != nil {
			t.Fatal(err)
		}
		text := strings.TrimSuffix(j.String(), "\n")
		return text[1 : len(text)-1]
	}
	if got, want := inJSON(quoteWord(`C:\Temp\Store.db`, true)), `\"C:\\Temp\\Store.db\"`; got != want {
		t.Errorf("a path quoted for Windows is %s in JSON, want %s", got, want)
	}
	if got, want := strings.ReplaceAll(b.String(), inJSON(quoteArg(other)), "OTHER"), strings.TrimPrefix(`
{
  "rules": 1,
  "from": "2026-06-03",
  "to": "2026-06-03",
  "accounts": [
    {
      "account_id": 1,
      "account": "...135",
      "label": "Schwab ...135",
      "type": "CASH",
      "anchors": [
        {
          "kind": "snapshot",
          "snapshot": "S1",
          "fetched_at": "2026-06-03T20:05:00Z",
          "market_date": "2026-06-03",
          "in_session": false,
          "admitted": true,
          "refused": [],
          "cash": 1000.00,
          "cash_from": "cash_balance",
          "prev_session_agrees": null,
          "notes": []
        }
      ],
      "splits": [
        {
          "instrument": "VTI",
          "ex": "2026-06-08",
          "ratio": "2/1",
          "from": "revision",
          "refs": [
            "P1",
            "P2"
          ],
          "applied": true
        }
      ],
      "days": [
        {
          "day": "2026-06-03",
          "mark": "exact",
          "value": 3020949.64,
          "known": null,
          "cash": 999.62,
          "anchor": "S1",
          "path": "at",
          "covered": true,
          "holdings": [
            {
              "instrument": "BIGF",
              "symbol": "BIGF",
              "kind": "stock",
              "quantity": 30000,
              "basis": "1/1",
              "price": {
                "source": "mark",
                "session": "2026-06-03",
                "per_unit": 100.00000033333333,
                "from": "S1"
              },
              "value": 3000000.01,
              "schwab_value": 3000000.01
            },
            {
              "instrument": "DLST",
              "symbol": "DLST",
              "kind": "stock",
              "quantity": 100000,
              "basis": "1/1",
              "price": {
                "source": "mark",
                "session": "2026-06-03",
                "per_unit": 0.0000001,
                "from": "S1"
              },
              "value": 0.01,
              "schwab_value": 0.01
            },
            {
              "instrument": "VTI",
              "symbol": "VTI",
              "kind": "stock",
              "quantity": 100,
              "basis": "2/1",
              "price": {
                "source": "close",
                "session": "2026-06-03",
                "per_unit": 99.75,
                "from": "P2"
              },
              "value": 19950.00,
              "schwab_value": 19950.00
            }
          ],
          "reasons": [],
          "notes": [],
          "schwab": {
            "snapshot": "S1",
            "fetched_at": "2026-06-03T20:05:00Z",
            "liquidation_value": 3020950.06,
            "difference": -0.42,
            "of_prices": -0.04,
            "of_window": -0.38,
            "prices": [
              {
                "instrument": "BIGF",
                "quantity": 30000,
                "basis": "1/1",
                "price": {
                  "source": "mark",
                  "session": "2026-06-03",
                  "per_unit": 100.00000033333333,
                  "from": "S1"
                },
                "value": 3000000.01,
                "schwab_value": 3000000.01
              },
              {
                "instrument": "DLST",
                "quantity": 100000,
                "basis": "1/1",
                "price": {
                  "source": "mark",
                  "session": "2026-06-03",
                  "per_unit": 0.0000001,
                  "from": "S1"
                },
                "value": 0.01,
                "schwab_value": 0.01
              },
              {
                "instrument": "VTI",
                "quantity": 100,
                "basis": "2/1",
                "price": {
                  "source": "close",
                  "session": "2026-06-03",
                  "per_unit": 99.75,
                  "from": "P2"
                },
                "value": 19950.00,
                "schwab_value": 19950.00
              },
              {
                "instrument": "XYZ",
                "quantity": 0,
                "basis": "1/1",
                "price": null,
                "value": 0.00,
                "schwab_value": 0.05
              }
            ],
            "cash": 0.01,
            "window_refs": [
              "T1"
            ],
            "next_initial_value": null
          }
        }
      ]
    },
    {
      "account_id": 2,
      "account": "...398",
      "label": "Schwab ...398",
      "type": "MARGIN",
      "anchors": [
        {
          "kind": "snapshot",
          "snapshot": "S2",
          "fetched_at": "2026-06-02T20:05:00Z",
          "market_date": "2026-06-02",
          "in_session": false,
          "admitted": true,
          "refused": [],
          "cash": 250.00,
          "cash_from": "liquidation",
          "prev_session_agrees": null,
          "notes": [
            {
              "code": "cash_from_liquidation",
              "instruments": [],
              "refs": [
                "S2"
              ],
              "text": "S2's cash is its liquidation value less its positions' market values"
            }
          ]
        },
        {
          "kind": "snapshot",
          "snapshot": "S3",
          "fetched_at": "2026-06-03T20:05:00Z",
          "market_date": "2026-06-03",
          "in_session": false,
          "admitted": false,
          "refused": [
            {
              "code": "no_liquidation_value",
              "instruments": [],
              "refs": [
                "S3"
              ],
              "text": "S3 has no current liquidationValue on the cent grid"
            }
          ],
          "cash": null,
          "prev_session_agrees": null,
          "notes": []
        },
        {
          "kind": "snapshot",
          "snapshot": "S5",
          "fetched_at": "2026-06-05T20:05:00Z",
          "market_date": "2026-06-05",
          "in_session": false,
          "admitted": true,
          "refused": [],
          "cash": 500.00,
          "cash_from": "cash_balance",
          "prev_session_agrees": true,
          "notes": []
        }
      ],
      "splits": [
        {
          "instrument": "VTI",
          "credit": "2026-06-08",
          "ratio": null,
          "from": "credit",
          "refs": [
            "T9"
          ],
          "applied": false
        }
      ],
      "days": [
        {
          "day": "2026-06-03",
          "mark": "missing",
          "value": null,
          "known": 10225.00,
          "cash": 250.00,
          "anchor": "S2",
          "path": "forward",
          "covered": true,
          "holdings": [
            {
              "instrument": "VTI",
              "symbol": "VTI",
              "kind": "stock",
              "quantity": 50,
              "basis": "2/1",
              "price": {
                "source": "close",
                "session": "2026-06-03",
                "per_unit": 99.75,
                "from": "P2"
              },
              "value": 9975.00,
              "schwab_value": null
            },
            {
              "instrument": "XYZ260619P00045000",
              "symbol": "XYZ   260619P00045000",
              "kind": "option",
              "quantity": -2,
              "basis": "1/1",
              "price": null,
              "value": null,
              "schwab_value": null
            }
          ],
          "reasons": [
            {
              "code": "unpriced",
              "instruments": [
                "XYZ260619P00045000"
              ],
              "refs": [],
              "text": "no observation of the day prices XYZ260619P00045000, which only a snapshot's mark of the day prices"
            }
          ],
          "notes": []
        }
      ]
    }
  ],
  "total": [
    {
      "day": "2026-06-03",
      "mark": "missing",
      "value": null,
      "known": 3031174.64,
      "cash": 1249.62,
      "covered": true,
      "reasons": [
        {
          "code": "account_missing",
          "instruments": [],
          "refs": [
            "A2"
          ],
          "text": "Schwab ...398 has no value on the day, which the set's total needs"
        }
      ],
      "notes": []
    }
  ],
  "summary": [
    {
      "account_id": 1,
      "label": "Schwab ...135",
      "start": {
        "day": "2026-06-03",
        "mark": "exact",
        "value": 3020949.64
      },
      "end": {
        "day": "2026-06-03",
        "mark": "exact",
        "value": 3020949.64
      },
      "inflow": 0.00,
      "outflow": 0.00,
      "unknown": 0,
      "gain": 0.00,
      "refused": [],
      "notes": []
    },
    {
      "account_id": 2,
      "label": "Schwab ...398",
      "start": {
        "day": "2026-06-03",
        "mark": "missing",
        "value": null
      },
      "end": {
        "day": "2026-06-03",
        "mark": "missing",
        "value": null
      },
      "inflow": 0.00,
      "outflow": 0.00,
      "unknown": 0,
      "gain": null,
      "refused": [
        {
          "code": "period_end_missing",
          "instruments": [],
          "refs": [],
          "text": "Schwab ...398 has no value on 2026-06-03, the period's first and last day: no day of the series has one",
          "fix": "what schwabtx values -store OTHER -from 2026-06-03 -to 2026-06-03 -gaps names, which fills the day"
        }
      ],
      "notes": []
    },
    {
      "account_id": 0,
      "label": "total",
      "start": {
        "day": "2026-06-03",
        "mark": "missing",
        "value": null
      },
      "end": {
        "day": "2026-06-03",
        "mark": "missing",
        "value": null
      },
      "inflow": 0.00,
      "outflow": 0.00,
      "unknown": 0,
      "gain": null,
      "refused": [
        {
          "code": "period_end_missing",
          "instruments": [],
          "refs": [
            "A2"
          ],
          "text": "the set's total has no value on 2026-06-03, the period's first and last day: no day of the series has one; Schwab ...398 has no value on the day, which the set's total needs",
          "fix": "what schwabtx values -store OTHER -from 2026-06-03 -to 2026-06-03 -gaps names, which fills the day; or fewer accounts, those that have a value on the day: -account"
        }
      ],
      "notes": []
    }
  ],
  "stretches": [
    {
      "account_id": 2,
      "from": "S2",
      "to": "S5",
      "crossable": false,
      "agrees": false,
      "cash": 250.00,
      "quantities": {
        "VTI": -1.5
      },
      "candidates": [
        {
          "ref": "C1.2",
          "why": "held_out",
          "settle": "schwabtx edit -store OTHER C1.2 -link none, if no API row is it",
          "explains": true
        }
      ]
    }
  ],
  "issues": [
    {
      "account_id": 2,
      "code": "unpriced",
      "instruments": [
        "XYZ260619P00045000"
      ],
      "refs": [],
      "runs": [
        [
          "2026-06-03",
          "2026-06-03"
        ]
      ],
      "days": 1,
      "recovers": 1,
      "text": "no observation of the day prices XYZ260619P00045000, which only a snapshot's mark of the day prices",
      "fix": "none for the days past; a snapshot of each day from now on prices it by its mark: schwabtx snapshot, then schwabtx import -store OTHER"
    }
  ]
}
`, "\n"); got != want {
		t.Errorf("-json:\n%s\nwant\n%s", got, want)
	}
}

// The -json of a day holds anchor and path as docs/store.md says: both on
// a day that a path from a snapshot reaches, and on a day before the
// account's start, whose anchor is its zero anchor; path alone, end, on a
// day from the account's end, which has no anchor; and neither on a day
// that no path reaches, nor on the total's days. docs/store.md's list of a
// day's fields says each of the two ways in which they are left out.
func TestValuesJSONAnchorAndPath(t *testing.T) {
	t.Parallel()
	ended := valuation.Reason{Code: "account_end", Text: "A1 ended on 2026-06-03, by your decision, holding nothing at the end of that day: it held nothing from then"}
	s := &valuation.Series{
		Version: 1, From: "2026-06-01", To: "2026-06-04",
		Accounts: []valuation.AccountSeries{{AccountID: 1, Label: "Schwab ...135", Type: "CASH", Days: []valuation.Day{
			{Day: "2026-06-01", Mark: valuation.Exact, Cents: new(int64(0)), CashCents: new(int64(0)), Anchor: "A1:start", Path: "start", Covered: true},
			{Day: "2026-06-02", Mark: valuation.Exact, Cents: new(int64(100_000)), CashCents: new(int64(100_000)), Anchor: "S1", Path: "at", Covered: true},
			{Day: "2026-06-03", Mark: valuation.Exact, Cents: new(int64(0)), CashCents: new(int64(0)), Path: "end", Covered: true, Notes: []valuation.Reason{ended}},
			{Day: "2026-06-04", Mark: valuation.Missing, Reasons: []valuation.Reason{{Code: "no_anchor", Text: "the store holds no snapshot of the account"}}},
		}}},
	}
	s.Total = []valuation.Day{
		{Day: "2026-06-01", Mark: valuation.Exact, Cents: new(int64(0)), Covered: true},
		{Day: "2026-06-02", Mark: valuation.Exact, Cents: new(int64(100_000)), Covered: true},
		{Day: "2026-06-03", Mark: valuation.Exact, Cents: new(int64(0)), Covered: true},
		{Day: "2026-06-04", Mark: valuation.Missing, Reasons: []valuation.Reason{{Code: "account_missing", Refs: []string{"A1"}, Text: "Schwab ...135 has no value on the day, which the set's total needs"}}},
	}
	in := &history.ValuationInput{Accounts: []history.ValAccount{{ID: 1, Masked: "...135"}}}
	var b bytes.Buffer
	if err := writeValuesJSON(&b, filepath.Join(t.TempDir(), "history.db"), in, s); err != nil {
		t.Fatal(err)
	}
	var out struct {
		Accounts []struct {
			Days []map[string]json.RawMessage `json:"days"`
		} `json:"accounts"`
		Total []map[string]json.RawMessage `json:"total"`
	}
	if err := json.Unmarshal(b.Bytes(), &out); err != nil || len(out.Accounts) != 1 {
		t.Fatalf("values -json is not one account (%v):\n%s", err, b.String())
	}
	// held writes what a day holds of anchor and path, - for a field that
	// is left out.
	held := func(d map[string]json.RawMessage) string {
		field := func(name string) string {
			if v, ok := d[name]; ok {
				return string(v)
			}
			return "-"
		}
		return field("anchor") + " " + field("path")
	}
	var got []string
	for _, d := range out.Accounts[0].Days {
		got = append(got, held(d))
	}
	for _, d := range out.Total {
		got = append(got, "total "+held(d))
	}
	if want := []string{
		`"A1:start" "start"`, `"S1" "at"`, `- "end"`, `- -`,
		`total - -`, `total - -`, `total - -`, `total - -`,
	}; !slices.Equal(got, want) {
		t.Errorf("values -json's anchor and path of each day:\n%s\nwant\n%s\nin:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"), b.String())
	}
	doc, err := os.ReadFile(filepath.Join("..", "..", "docs", "store.md"))
	if err != nil {
		t.Fatal(err)
	}
	// fields is the list of a day's fields under values' -json, its words
	// joined by single spaces.
	_, fields, _ := strings.Cut(strings.Join(strings.Fields(string(doc)), " "), "### `-json`")
	_, fields, _ = strings.Cut(fields, "- each day:")
	fields, _, _ = strings.Cut(fields, "- a holding:")
	for _, says := range []string{
		"`anchor` and `path` (`at`, `back`, `forward`, `start` or `end`; both left out when no path reaches the day,",
		"and `anchor` left out too on a day from the account's end, whose path is `end`)",
	} {
		if !strings.Contains(fields, says) {
			t.Errorf("docs/store.md's list of a day's fields under values -json does not say %q; it says:\n%s", says, fields)
		}
	}
}

// A refusal of the summary whose text counts more than three rows, and
// names only the first and the last, lists every one of them under it, so
// that the edit that its fix names of each can be given; one of three rows,
// which its text names each of, lists none; and so does the total's refusal
// of an end day that four accounts have no value on, whose refs are the
// accounts, which its text names each of by its label.
func TestValuesSummaryRefs(t *testing.T) {
	t.Parallel()
	var days []valuation.Day
	for _, d := range []nytime.Date{"2026-06-01", "2026-06-02", "2026-06-03"} {
		days = append(days, valuation.Day{
			Day: d, Mark: valuation.Exact, Cents: new(int64(100_000)), CashCents: new(int64(100_000)), Anchor: "S1", Path: "at", Covered: true,
		})
	}
	var warnings []history.FlowWarning
	for _, ref := range []string{"T11", "T12", "T13", "T14"} {
		warnings = append(warnings, history.FlowWarning{AccountID: 1, Ref: ref, Day: "2026-06-02", Code: "unclassified_cash"})
	}
	for _, ref := range []string{"C1", "C2", "C3"} {
		warnings = append(warnings, history.FlowWarning{AccountID: 1, Ref: ref, Day: "2026-06-03", Code: "late_api_row"})
	}
	s := &valuation.Series{
		Version: 1, From: "2026-06-01", To: "2026-06-03",
		Accounts:     []valuation.AccountSeries{{AccountID: 1, Label: "Schwab ...135", Type: "CASH", Days: days}},
		Total:        days,
		FlowWarnings: warnings,
	}
	var b strings.Builder
	writeSummary(&b, s)
	want := `from 2026-06-01 to 2026-06-03, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...135: from 1000.00 exact to 1000.00 exact, in -, out -, no gain
  refused:
    flows_unclassified: Schwab ...135: 4 rows from T11 to T14 moved cash that nothing classifies, booked other, which the values count and the flows do not, so that a deposit or a withdrawal would be gain or loss (unclassified_cash)
      refs: T11, T12, T13, T14
      fix: schwabtx edit REF -category deposit or -category withdrawal, if it came in or went out; else -category of what it is, such as interest or fee, of each of them
    flows_unclassified: Schwab ...135: C1, C2 and C3 may be API rows that count too, so that their money may count twice (late_api_row)
      fix: schwabtx edit REF -link T… with the API row that is it, and -count auto if you gave -count yes; else -reject T…, of each of them
total: from 1000.00 exact to 1000.00 exact, in -, out -, no gain
  refused:
    flows_unclassified: as Schwab ...135's above
    flows_unclassified: as Schwab ...135's above
`
	if got := b.String(); got != want {
		t.Errorf("the summary:\n%s\nwant\n%s", got, want)
	}

	missing := valuation.Reason{Code: "no_anchor", Text: "the store holds no snapshot of the account"}
	s = &valuation.Series{Version: 1, From: "2026-06-01", To: "2026-06-03"}
	var refs, labels []string
	for id := int64(1); id <= 4; id++ {
		label := fmt.Sprintf("Schwab ...%03d", 100+id)
		refs, labels = append(refs, fmt.Sprintf("A%d", id)), append(labels, label)
		s.Accounts = append(s.Accounts, valuation.AccountSeries{AccountID: id, Label: label, Type: "CASH", Days: []valuation.Day{
			days[0], days[1], {Day: "2026-06-03", Mark: valuation.Missing, Reasons: []valuation.Reason{missing}, Covered: true},
		}})
	}
	text := strings.Join(labels[:3], ", ") + " and " + labels[3] + " have no value on the day, which the set's total needs"
	s.Total = []valuation.Day{days[0], days[1], {
		Day: "2026-06-03", Mark: valuation.Missing, Reasons: []valuation.Reason{{Code: "account_missing", Refs: refs, Text: text}},
	}}
	b.Reset()
	writeSummary(&b, s)
	got := b.String()
	if strings.Contains(got, "refs:") || !strings.Contains(got, "\n    period_end_missing: the set's total has no value on 2026-06-03, "+
		"the period's last day: the nearest day of the series that has one is 2026-06-02, before it; none after it has one; "+text+"\n      fix: ") {
		t.Errorf("the summary of four accounts missing on the last day:\n%s\nwant the total's refusal naming each of them, and no refs: line", got)
	}
}
