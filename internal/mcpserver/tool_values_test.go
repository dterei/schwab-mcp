package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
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
	"github.com/dterei/schwab-mcp/internal/schwab"
	"github.com/dterei/schwab-mcp/internal/valuation"
)

// The stores of get_value_history's tests, each made once per test binary,
// in TestMain's folder, by the first test that needs it, and never written
// after (design 15.1):
//
//   - empty, a store that holds nothing;
//   - full, the consistent history of schwabtx values' tests
//     (cmd/schwabtx/values_test.go): ...135's rows from 2026-10-26 to
//     2026-11-10 in a transactions -json file, the fixtures' snapshots of
//     the three accounts at the demo's three times, and the closes of
//     META, VTI and AAPL of each session from 2026-10-26 to 2026-11-10,
//     read the next morning;
//   - many, 20 cash and stock accounts, each a copy of ...135's snapshot
//     of Friday 2026-11-06 under a number of its own, and no rows or
//     closes, so that every day of each is missing, with a gap or more of
//     its own.
var (
	emptyValues = sync.OnceValues(func() (string, error) { return makeValuesStore("values-empty", nil) })
	fullValues  = sync.OnceValues(func() (string, error) { return makeValuesStore("values-full", fillFullValues) })
	manyValues  = sync.OnceValues(func() (string, error) { return makeValuesStore("values-many", fillManyValues) })
)

// withValuesStore makes the server read the store whose path made returns,
// made first if no test has made it. A store that cannot be made panics,
// which fails the test that needed it.
func withValuesStore(made func() (string, error)) envOption {
	return func(c *envConfig) {
		path, err := made()
		if err != nil {
			panic("making a store of get_value_history's tests: " + err.Error())
		}
		c.store = path
	}
}

// makeValuesStore makes the store named name in TestMain's folder, filled
// by fill when it is not nil, and returns its path.
func makeValuesStore(name string, fill func(ctx context.Context, s *history.Store) error) (string, error) {
	ctx := context.Background()
	path := filepath.Join(testDir, name, "history.db")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	s, err := history.Open(ctx, history.Options{Path: path, Now: func() time.Time { return testNow }})
	if err != nil {
		return "", err
	}
	if fill != nil {
		if err := fill(ctx, s); err != nil {
			s.Close()
			return "", err
		}
	}
	return path, s.Close()
}

// valuesCloses are the closes of each session from 2026-10-26 to
// 2026-11-10 that the full store holds, as schwabtx values' tests have
// them.
var valuesCloses = map[string][]float64{
	"META": {590.00, 592.50, 588.75, 595.20, 597.10, 598.00, 601.25, 599.90, 602.10, 600.00, 610.25, 605.50},
	"VTI":  {305.10, 306.40, 304.90, 307.25, 308.00, 310.20, 311.05, 309.80, 311.60, 312.00, 314.00, 313.00},
	"AAPL": {224.10, 225.30, 223.75, 225.90, 226.20, 226.40, 225.10, 227.00, 226.80, 228.00, 229.10, 227.51},
}

// snapshotOf returns the fixtures' account whose number is number, as a
// snapshot holds it, numbered as instead when as is not "": each position
// of a symbol in held set to its quantity, as of the session before too,
// and its market value, or left out when they are "", and each figure that
// set names, a path and then its value, set to it: a path under
// securitiesAccount, such as currentBalances.cashBalance, or
// aggregatedBalance's.
func snapshotOf(number, as string, held map[string][2]string, set ...string) (json.RawMessage, error) {
	accounts, err := fixtureAccounts()
	if err != nil {
		return nil, err
	}
	raw, ok := accounts[number]
	if !ok {
		return nil, fmt.Errorf("the fixtures hold no account ending in %s", number[len(number)-3:])
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var a map[string]any
	if err := d.Decode(&a); err != nil {
		return nil, err
	}
	sa, _ := a["securitiesAccount"].(map[string]any)
	if as != "" {
		sa["accountNumber"] = as
	}
	for i := 0; i+1 < len(set); i += 2 {
		group, key, _ := strings.Cut(set[i], ".")
		in := sa
		if group == "aggregatedBalance" {
			in = a
		}
		m, _ := in[group].(map[string]any)
		if _, ok := m[key]; !ok {
			return nil, fmt.Errorf("the account has no %s", set[i])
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
	return json.Marshal(a)
}

// snapshotFile returns a snapshot file of a line for each time in at, RFC
// 3339, each with the accounts of its element of accounts.
func snapshotFile(at []string, accounts ...[]json.RawMessage) ([]byte, error) {
	var b bytes.Buffer
	for i, s := range at {
		when, err := time.Parse(time.RFC3339, s)
		if err != nil {
			return nil, err
		}
		line, err := schwabfile.SnapshotLine(when, accounts[i])
		if err != nil {
			return nil, err
		}
		b.Write(line)
	}
	return b.Bytes(), nil
}

// valuesRow returns Schwab's JSON of a row of ...135, posted at hh:mm in
// New York on day: of type, one of cash, amount, with description; or,
// when symbol is not "", a buy of quantity of it, an asset of assetType,
// at price, without fees.
func valuesRow(id int64, day, hhmm, typ, description string, amount float64, symbol, assetType string, quantity, price float64) string {
	at, _ := time.ParseInLocation(time.DateOnly+" 15:04", day+" "+hhmm, nytime.NewYork())
	midnight, _ := time.ParseInLocation(time.DateOnly, day, nytime.NewYork())
	const layout = "2006-01-02T15:04:05-0700"
	if symbol == "" {
		return fmt.Sprintf(`{"activityId":%d,"time":%q,"description":%q,"accountNumber":%q,"type":%q,"status":"VALID","subAccount":"CASH",`+
			`"tradeDate":%q,"settlementDate":%q,"netAmount":%v,"transferItems":[{"instrument":{"assetType":"CURRENCY","status":"ACTIVE",`+
			`"symbol":"CURRENCY_USD","description":"USD currency","instrumentId":1,"closingPrice":0.0},"amount":%v,"cost":0.0,"price":0.0}]}`,
			id, at.UTC().Format(layout), description, individual, typ, midnight.UTC().Format(layout), midnight.UTC().Format(layout), amount, amount)
	}
	return fmt.Sprintf(`{"activityId":%d,"time":%q,"accountNumber":%q,"type":"TRADE","status":"VALID","subAccount":"CASH","tradeDate":%q,`+
		`"netAmount":%v,"transferItems":[{"instrument":{"assetType":%q,"status":"ACTIVE","symbol":%q,"instrumentId":%d,"closingPrice":%v},`+
		`"amount":%v,"cost":%v,"price":%v,"positionEffect":"OPENING"}]}`,
		id, at.UTC().Format(layout), individual, at.UTC().Format(layout), -quantity*price, assetType, symbol, id+1000, price, quantity, -quantity*price, price)
}

// fillFullValues fills s as schwabtx values' tests fill their store
// (valuesStore): ...135's rows, a deposit of 1,000.00 on 2026-10-26, which
// starts the transactions -json file, a deposit of 2,000.00 on 2026-10-29,
// a buy of 2 VTI at 310.00 on 2026-11-04, the interest of 0.42 posted at
// 20:30 on Friday 2026-11-06, a buy of 1 AAPL at 229.00 on 2026-11-09 and
// a dividend of 3.00 posted at 06:30 on 2026-11-11, which ends it; the
// snapshots of the three accounts on that Friday evening, on Saturday at
// 00:05 with the interest, and on Tuesday 2026-11-10 after the buy of
// AAPL, ...135's without its position of 00507V109, which Schwab values
// at 0; and a read of each of META's, VTI's and AAPL's closes, answered on
// 2026-11-11 at 07:00, after Schwab settles the candles.
func fillFullValues(ctx context.Context, s *history.Store) error {
	rows := "[" + strings.Join([]string{
		valuesRow(9100001, "2026-10-26", "10:00", "ELECTRONIC_FUND", "ACH Credit Received", 1000, "", "", 0, 0),
		valuesRow(9100002, "2026-10-29", "10:30", "ELECTRONIC_FUND", "ACH Credit Received", 2000, "", "", 0, 0),
		valuesRow(9100003, "2026-11-04", "11:00", "TRADE", "", 0, "VTI", "COLLECTIVE_INVESTMENT", 2, 310),
		valuesRow(9100004, "2026-11-06", "20:30", "DIVIDEND_OR_INTEREST", "Free Balance Interest Adjustment", 0.42, "", "", 0, 0),
		valuesRow(9100005, "2026-11-09", "10:15", "TRADE", "", 0, "AAPL", "EQUITY", 1, 229),
		valuesRow(9100006, "2026-11-11", "06:30", "DIVIDEND_OR_INTEREST", "Ordinary Dividend~VTI", 3, "", "", 0, 0),
	}, ",\n") + "]\n"
	noZero := map[string][2]string{"00507V109": {}}
	var others []json.RawMessage
	for _, n := range []string{options, empty} {
		a, err := snapshotOf(n, "", nil)
		if err != nil {
			return err
		}
		others = append(others, a)
	}
	friday, err := snapshotOf(individual, "", noZero)
	if err != nil {
		return err
	}
	saturday, err := snapshotOf(individual, "", noZero, "currentBalances.cashBalance", "1532.59",
		"currentBalances.liquidationValue", "6998.10", "aggregatedBalance.liquidationValue", "6998.10",
		"aggregatedBalance.currentLiquidationValue", "6998.10", "initialBalances.liquidationValue", "6998.10")
	if err != nil {
		return err
	}
	tuesday, err := snapshotOf(individual, "", map[string][2]string{"00507V109": {}, "AAPL": {"3.1788", "723.21"}},
		"currentBalances.cashBalance", "1303.59", "currentBalances.liquidationValue", "6996.60",
		"currentBalances.longMarketValue", "4472.13", "aggregatedBalance.liquidationValue", "6996.60",
		"aggregatedBalance.currentLiquidationValue", "6996.60")
	if err != nil {
		return err
	}
	first, err := snapshotFile([]string{"2026-11-06T21:05:00Z", "2026-11-07T05:05:00Z"},
		append([]json.RawMessage{friday}, others...), append([]json.RawMessage{saturday}, others...))
	if err != nil {
		return err
	}
	if _, err := s.Import(ctx, []history.FileInput{{Name: "transactions.json", Content: []byte(rows)}, {Name: "snapshots.jsonl", Content: first}},
		history.ImportOptions{}); err != nil {
		return err
	}
	sessions, err := nyse.Between("2026-10-26", "2026-11-10")
	if err != nil {
		return err
	}
	answered := time.Date(2026, time.November, 11, 12, 0, 0, 0, time.UTC)
	for _, symbol := range []string{"META", "VTI", "AAPL"} {
		var candles []string
		for i, ss := range sessions {
			c := valuesCloses[symbol][i]
			// Schwab stamps a settled daily candle at midnight in Chicago,
			// 01:00 in New York.
			stamp := midnight(ss.Date).Add(time.Hour).UnixMilli()
			candles = append(candles, fmt.Sprintf(`{"open":%v,"high":%v,"low":%v,"close":%v,"volume":1000,"datetime":%d}`, c, c+1, c-1, c, stamp))
		}
		var a schwab.PriceHistory
		if err := json.Unmarshal(fmt.Appendf(nil, `{"symbol":%q,"empty":false,"candles":[%s]}`, symbol, strings.Join(candles, ",")), &a); err != nil {
			return err
		}
		first, last := sessions[0].Date, sessions[len(sessions)-1].Date
		if _, err := s.RecordPriceHistory(ctx, history.PriceHistoryRead{
			Read:  history.Read{SentAt: answered.Add(-time.Second), AnsweredAt: answered},
			First: first, Last: last,
			Query:  schwab.PriceHistoryQuery{Symbol: symbol, Frequency: schwab.DailyBars, Start: midnight(first), End: midnight(addDays(last, 1)).Add(-time.Millisecond)},
			Answer: &a,
		}); err != nil {
			return err
		}
	}
	last, err := snapshotFile([]string{"2026-11-10T21:05:00Z"}, append([]json.RawMessage{tuesday}, others...))
	if err != nil {
		return err
	}
	_, err = s.Import(ctx, []history.FileInput{{Name: "last.jsonl", Content: last}}, history.ImportOptions{})
	return err
}

// manyNumbers are the numbers of the many store's accounts.
var manyNumbers = func() []string {
	out := make([]string, 20)
	for i := range out {
		out[i] = fmt.Sprintf("7310%04d", i)
	}
	return out
}()

// fillManyValues fills s with one snapshot, of Friday 2026-11-06 at 16:05
// in New York, of 20 accounts, each ...135's without its position of
// 00507V109 under a number of manyNumbers.
func fillManyValues(ctx context.Context, s *history.Store) error {
	var accounts []json.RawMessage
	for _, n := range manyNumbers {
		a, err := snapshotOf(individual, n, map[string][2]string{"00507V109": {}})
		if err != nil {
			return err
		}
		accounts = append(accounts, a)
	}
	file, err := snapshotFile([]string{"2026-11-06T21:05:00Z"}, accounts)
	if err != nil {
		return err
	}
	_, err = s.Import(ctx, []history.FileInput{{Name: "snapshots.jsonl", Content: file}}, history.ImportOptions{})
	return err
}

// get_value_history's cases (design 15.2). empty is a store that holds no
// account; full is schwabtx values' store over the days its rows cover,
// each day a row; detail_full adds the detail of the days around its
// snapshots; prices_missing is the shared store, which holds no closes;
// one_account values one account by its last digits, a row each Sunday
// with from and to, its total its own; not_found names an account that
// the store does not hold.
var getValueHistoryCases = []toolCase{
	{
		tool: "get_value_history", name: "empty", opts: []envOption{withValuesStore(emptyValues)},
		args: `{"from":"2026-11-01","to":"2026-11-13"}`,
		check: func(t *testing.T, _ *env, r result) {
			if len(listOf(r.value, "accounts")) != 0 || len(listOf(r.value, "rows")) != 0 || r.value["summary"] != nil ||
				r.value["source"] != "store" || !slices.Contains(r.warnings(), "values_missing") {
				t.Errorf("an empty store: %s", r.text)
			}
		},
	},
	{
		tool: "get_value_history", name: "full", opts: []envOption{withValuesStore(fullValues)},
		args: `{"from":"2026-10-26","to":"2026-11-10"}`,
		check: func(t *testing.T, _ *env, r result) {
			if got := len(listOf(r.value, "rows")); got != 16 || r.value["every"] != "day" || r.value["next_cursor"] != nil {
				t.Errorf("%d rows every %v, want 16 every day on one page", got, r.value["every"])
			}
			// ...135 gains 91.36 from 4912.33 rebuilt on 2026-10-26 to
			// 7003.69 exact on 2026-11-10, with 2000.00 in, as schwabtx
			// values gives it of the same history.
			sum, _ := r.value["summary"].(map[string]any)
			first, _ := listOf(sum, "accounts")[0].(map[string]any)
			start, _ := first["start"].(map[string]any)
			end, _ := first["end"].(map[string]any)
			if first["account"] != "...135" || start["value"] != 4912.33 || start["mark"] != "rebuilt" || end["value"] != 7003.69 ||
				end["mark"] != "exact" || first["inflow"] != 2000.0 || first["outflow"] != 0.0 || first["gain"] != 91.36 {
				t.Errorf("...135's summary: %v", first)
			}
			for _, code := range []string{"values_missing", "history_not_established"} {
				if !slices.Contains(r.warnings(), code) {
					t.Errorf("no warning %s: %v", code, r.warnings())
				}
			}
			if slices.Contains(r.warnings(), "prices_missing") {
				t.Errorf("a store that holds every close needed warns prices_missing: %v", r.warnings())
			}
		},
	},
	{
		tool: "get_value_history", name: "detail_full", opts: []envOption{withValuesStore(fullValues)},
		args: `{"accounts":["A1","398"],"from":"2026-11-06","to":"2026-11-10","detail":"full"}`,
		check: func(t *testing.T, _ *env, r result) {
			row, _ := listOf(r.value, "rows")[0].(map[string]any)
			cell, _ := listOf(row, "accounts")[0].(map[string]any)
			d, _ := cell["detail"].(map[string]any)
			if d == nil || len(listOf(d, "holdings")) == 0 || d["schwab"] == nil || d["anchor"] == nil {
				t.Errorf("the first day's detail of ...135: %v", d)
			}
		},
	},
	{
		tool: "get_value_history", name: "prices_missing", args: `{"from":"2026-01-02","to":"2026-01-09"}`,
		check: func(t *testing.T, _ *env, r result) {
			if !slices.Contains(r.warnings(), "prices_missing") || !strings.Contains(r.text, "schwabtx prices") {
				t.Errorf("no warning that closes are missing: %v", r.warnings())
			}
		},
	},
	{
		tool: "get_value_history", name: "one_account", opts: []envOption{withValuesStore(fullValues)},
		args: `{"accounts":["135"],"from":"2026-10-26","to":"2026-11-10","every":"week"}`,
		check: func(t *testing.T, _ *env, r result) {
			rows := listOf(r.value, "rows")
			var days []string
			for _, x := range rows {
				days = append(days, fmt.Sprint(x.(map[string]any)["day"]))
			}
			if want := []string{"2026-10-26", "2026-11-01", "2026-11-08", "2026-11-10"}; !slices.Equal(days, want) {
				t.Errorf("rows of %v, want %v", days, want)
			}
		},
	},
	{
		tool: "get_value_history", name: "not_found", opts: []envOption{withValuesStore(fullValues)},
		args: `{"accounts":["999"]}`,
		check: func(t *testing.T, _ *env, r result) {
			if r.code() != "account_not_found" || !strings.Contains(r.text, "store_ref A1") {
				t.Errorf("an account the store does not hold: %s", r.text)
			}
		},
	},
}

// listOf returns the list under key of m, nil when there is none.
func listOf(m map[string]any, key string) []any {
	l, _ := m[key].([]any)
	return l
}

// get_value_history's leak calls: an account named by its whole number,
// whose detail names the snapshots and the rows' refs, over days that take
// pages; two accounts by their last digits, and every account; and an
// account that the store does not hold, whose error lists those it holds.
var valueLeakCalls = []leakCall{
	{"get_value_history", `{"accounts":["29470135"],"from":"2025-12-01","to":"2026-01-31","detail":"full"}`},
	{"get_value_history", `{"accounts":["...398","783"],"every":"week"}`},
	{"get_value_history", `{"from":"2023-01-01","to":"2026-11-13"}`},
	{"get_value_history", `{"accounts":["99887766"]}`},
}

// get_value_history's size case (design 8.3): 20 accounts over two years,
// a row each month by default, whose first page's summary and gaps pass
// the cap on their own and are cut, with list_cut; every page fits, as
// env.call checks, and the pages, followed by their cursors, hold each
// row once, in order, every account in each, the summary and the gaps on
// the first alone; the first page's cursor, given again, gives the same
// second page.
var valueSizeCases = []sizeCase{{
	name: "get_value_history over 20 accounts and two years", opts: []envOption{withValuesStore(manyValues)},
	run: func(t *testing.T, e *env) {
		e.plant(manyNumbers...)
		args := `{"from":"2024-11-13","to":"2026-11-13"}`
		pages := e.txnPages("get_value_history", args, 100)
		if len(pages) < 3 {
			t.Fatalf("%d pages, want several", len(pages))
		}
		var days []nytime.Date
		for i, p := range pages {
			if n := len(listOf(p.value, "accounts")); n != len(manyNumbers) {
				t.Errorf("page %d lists %d accounts, want %d", i+1, n, len(manyNumbers))
			}
			for _, x := range listOf(p.value, "rows") {
				row, _ := x.(map[string]any)
				days = append(days, nytime.Date(fmt.Sprint(row["day"])))
				if n := len(listOf(row, "accounts")); n != len(manyNumbers) {
					t.Errorf("page %d's row of %v has %d accounts", i+1, row["day"], n)
				}
			}
			if i > 0 && (p.value["summary"] != nil || p.value["gaps"] != nil) {
				t.Errorf("page %d holds the summary or the gaps", i+1)
			}
		}
		if want := valuation.RowDays("2024-11-13", "2026-11-13", "month"); !slices.Equal(days, want) {
			t.Errorf("the pages hold the rows of %v, want %v", days, want)
		}
		first := pages[0]
		if len(listOf(first.value, "cut")) == 0 || !slices.Contains(first.warnings(), "list_cut") {
			t.Errorf("the first page cut nothing: %v", first.value["cut"])
		}
		cur, _ := first.value["next_cursor"].(string)
		if again := e.call("get_value_history", txnWithCursor(t, args, cur)); again.text != pages[1].text {
			t.Errorf("the second page asked again is\n%s\nwant\n%s", again.text, pages[1].text)
		}
	},
}}

// The value tool's cases of the shared tests, added once the core's
// package-level vars have added theirs, as the transaction tools' are.
func init() {
	toolCases = append(toolCases, getValueHistoryCases...)
	leakCalls = append(leakCalls, valueLeakCalls...)
	sizeCases = append(sizeCases, valueSizeCases...)
}

// cents returns v, an amount of an answer, in cents, and whether it is one.
func cents(v any) (int64, bool) {
	f, ok := v.(float64)
	return int64(math.Round(f * 100)), ok
}

// sameMoney reports whether v, an amount of an answer or null, is c, cents
// or nil.
func sameMoney(v any, c *int64) bool {
	got, ok := cents(v)
	if c == nil {
		return v == nil
	}
	return ok && got == *c
}

// get_value_history answers what schwabtx values works out of the same
// store (design 11.2): for the full store over its rows' days and over a
// year by default, every account, two accounts and one, and for the
// shared store, each row's values and marks, the total's and each
// account's, each account's reasons, its day counts, the gaps by account
// and code, and the summary of each account and of the total: its ends'
// days, values and marks, what flowed in and out, the flows of unknown
// value, the gain and the codes of its refusals, all as valuation.Compute
// and Series.Returns give them of the series' days, read here as schwabtx
// values reads them. The pages, followed by their cursors, hold every row
// that the table of schwabtx values shows of those days, in order.
func TestValueHistoryIsSchwabtxValues(t *testing.T) {
	t.Parallel()
	full, err := fullValues()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name     string
		store    string
		args     string
		accounts []string
		from, to nytime.Date
		every    string
	}{
		{"rows", full, `{"from":"2026-10-26","to":"2026-11-10"}`, nil, "2026-10-26", "2026-11-10", ""},
		{"year_weeks_full", full, `{"detail":"full","every":"week"}`, nil, "2025-11-13", "2026-11-13", "week"},
		{"year", full, `{}`, nil, "2025-11-13", "2026-11-13", ""},
		{"two_accounts", full, `{"accounts":["398","A1"],"from":"2026-11-01","to":"2026-12-31"}`, []string{"A1", "A2"}, "2026-11-01", "2026-11-13", ""},
		{"one_account", full, `{"accounts":["...135"],"from":"2026-10-20","to":"2026-11-13","every":"day"}`, []string{"A1"}, "2026-10-20", "2026-11-13", "day"},
		{"shared", sharedStore(t), `{"from":"2025-01-01","to":"2026-02-28","every":"week"}`, nil, "2025-01-01", "2026-02-28", "week"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := seriesOf(t, c.store, c.accounts, c.from, c.to)
			e := newEnv(t, withStore(c.store))
			pages := e.txnPages("get_value_history", c.args, 20)
			first := pages[0].value
			if first["from"] != string(c.from) || first["to"] != string(c.to) || first["rules"] != float64(valuation.Version) {
				t.Errorf("from %v to %v of rules %v, want %s to %s of %d", first["from"], first["to"], first["rules"], c.from, c.to, valuation.Version)
			}
			accounts := listOf(first, "accounts")
			if len(accounts) != len(s.Accounts) {
				t.Fatalf("%d accounts, want %d", len(accounts), len(s.Accounts))
			}
			for k, as := range s.Accounts {
				a, _ := accounts[k].(map[string]any)
				n := countMarks(as.Days)
				days, _ := a["days"].(map[string]any)
				if a["store_ref"] != fmt.Sprintf("A%d", as.AccountID) || days["exact"] != float64(n.Exact) ||
					days["rebuilt"] != float64(n.Rebuilt) || days["missing"] != float64(n.Missing) {
					t.Errorf("account %d: %v, want A%d with %+v", k, a, as.AccountID, n)
				}
			}
			var shown []nytime.Date
			for _, p := range pages {
				for _, x := range listOf(p.value, "rows") {
					row, _ := x.(map[string]any)
					day := nytime.Date(fmt.Sprint(row["day"]))
					shown = append(shown, day)
					i := daysFrom(s.From, day)
					if i < 0 || i >= len(s.Total) {
						t.Fatalf("a row of %s, outside the series", day)
					}
					total, _ := row["total"].(map[string]any)
					if want := s.Total[i]; !sameMoney(total["value"], want.Cents) || total["mark"] != string(want.Mark) ||
						!sameMoney(total["known"], want.KnownCents) {
						t.Errorf("%s: the total is %v, want %v %s", day, total, want.Cents, want.Mark)
					}
					for k, x := range listOf(row, "accounts") {
						cell, _ := x.(map[string]any)
						want := s.Accounts[k].Days[i]
						var reasons []string
						for _, r := range listOf(cell, "reasons") {
							reasons = append(reasons, fmt.Sprint(r))
						}
						if !sameMoney(cell["value"], want.Cents) || cell["mark"] != string(want.Mark) ||
							!slices.Equal(reasons, codesOf(want.Reasons)) {
							t.Errorf("%s: account %d is %v, want %v %s %v", day, k, cell, want.Cents, want.Mark, codesOf(want.Reasons))
						}
					}
				}
			}
			if want := valuation.RowDays(s.From, s.To, c.every); !slices.Equal(shown, want) {
				t.Errorf("the rows are of %v, want %v", shown, want)
			}
			gaps := listOf(first, "gaps")
			if len(gaps) != len(s.Issues) {
				t.Errorf("%d gaps, want %d", len(gaps), len(s.Issues))
			}
			for i, is := range s.Issues {
				if i >= len(gaps) {
					break
				}
				g, _ := gaps[i].(map[string]any)
				if g["code"] != is.Code || g["days"] != float64(is.Days) || len(listOf(g, "runs")) != len(is.Runs) {
					t.Errorf("gap %d: %v, want %s of %d days", i, g, is.Code, is.Days)
				}
			}
			sum, _ := first["summary"].(map[string]any)
			for k, as := range s.Accounts {
				a, _ := listOf(sum, "accounts")[k].(map[string]any)
				sameReturn(t, fmt.Sprintf("A%d", as.AccountID), a, s.Returns(as.AccountID, s.From, s.To))
			}
			total, _ := sum["total"].(map[string]any)
			sameReturn(t, "the total", total, s.Returns(0, s.From, s.To))
		})
	}
}

// seriesOf returns the series of the store at path, of the accounts of
// refs, every account when there are none, from from to to, as schwabtx
// values works it out: one read of the store and valuation.Compute, as of
// the tests' clock.
func seriesOf(t *testing.T, path string, refs []string, from, to nytime.Date) *valuation.Series {
	t.Helper()
	r, err := history.OpenReader(t.Context(), history.ReaderOptions{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	in, err := r.ValuationInput(t.Context(), history.ValuationQuery{Accounts: refs})
	if err != nil {
		t.Fatal(err)
	}
	s, err := valuation.Compute(in, valuation.Options{From: from, To: to, Now: testNow})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// codesOf returns the codes of rs, each once, in order.
func codesOf(rs []valuation.Reason) []string {
	var out []string
	for _, r := range rs {
		if !slices.Contains(out, r.Code) {
			out = append(out, r.Code)
		}
	}
	return out
}

// sameReturn checks got, a summary of the answer, against want, what
// Series.Returns gives.
func sameReturn(t *testing.T, what string, got map[string]any, want valuation.ReturnsInput) {
	t.Helper()
	for _, end := range []struct {
		key string
		d   valuation.Day
	}{{"start", want.Start}, {"end", want.End}} {
		e, _ := got[end.key].(map[string]any)
		if e["day"] != string(end.d.Day) || e["mark"] != string(end.d.Mark) || !sameMoney(e["value"], end.d.Cents) {
			t.Errorf("%s's %s is %v, want %s %v %s", what, end.key, e, end.d.Day, end.d.Cents, end.d.Mark)
		}
	}
	var refused []string
	for _, x := range listOf(got, "refused") {
		refused = append(refused, fmt.Sprint(x.(map[string]any)["code"]))
	}
	var wantRefused []string
	for _, x := range want.Refused {
		wantRefused = append(wantRefused, x.Code)
	}
	if !sameMoney(got["inflow"], &want.InCents) || !sameMoney(got["outflow"], &want.OutCents) ||
		got["unknown_flows"] != float64(want.Unknown) || !sameMoney(got["gain"], want.GainCents) || !slices.Equal(refused, wantRefused) ||
		len(listOf(got, "notes")) != len(want.Notes) {
		t.Errorf("%s's summary is %v; want in %d, out %d, %d unknown, gain %v, refused %v and %d notes", what, got,
			want.InCents, want.OutCents, want.Unknown, want.GainCents, wantRefused, len(want.Notes))
	}
}

// get_value_history pages by bytes: with detail full, the full store's days
// take several pages, each within the page's budget, and the pages,
// followed by their cursors, hold each row once, in order, the summary and
// the gaps on the first alone; a page asked again with its cursor is the
// same. A cursor is the call's: with other arguments, of another tool, or
// altered, it is bad_cursor.
func TestValueHistoryPages(t *testing.T) {
	t.Parallel()
	e := newEnv(t, withValuesStore(fullValues))
	args := `{"from":"2026-10-26","to":"2026-11-13","detail":"full"}`
	pages := e.txnPages("get_value_history", args, 20)
	if len(pages) < 2 {
		t.Fatalf("%d pages, want several", len(pages))
	}
	var days []nytime.Date
	for i, p := range pages {
		if len(p.text) > e.srv.o.PageBytes+cursorMax {
			t.Errorf("page %d is %d bytes, over the page's budget", i+1, len(p.text))
		}
		if (i == 0) != (p.value["summary"] != nil) || (i == 0) != (p.value["gaps"] != nil) {
			t.Errorf("page %d: summary %v, gaps %v", i+1, p.value["summary"] != nil, p.value["gaps"] != nil)
		}
		for _, x := range listOf(p.value, "rows") {
			days = append(days, nytime.Date(fmt.Sprint(x.(map[string]any)["day"])))
		}
	}
	if want := valuation.RowDays("2026-10-26", "2026-11-13", "day"); !slices.Equal(days, want) {
		t.Errorf("the pages hold the rows of %v, want %v", days, want)
	}
	cur, _ := pages[0].value["next_cursor"].(string)
	if again := e.call("get_value_history", txnWithCursor(t, args, cur)); again.text != pages[1].text {
		t.Errorf("the second page asked again is\n%s\nwant\n%s", again.text, pages[1].text)
	}
	for _, c := range []struct{ tool, args string }{
		{"get_value_history", txnWithCursor(t, `{"from":"2026-10-26","to":"2026-11-13"}`, cur)},
		{"get_value_history", txnWithCursor(t, `{"accounts":["A1"],"from":"2026-10-26","to":"2026-11-13","detail":"full"}`, cur)},
		{"get_value_history", txnWithCursor(t, args, cur[:len(cur)-2])},
		{"get_transactions", txnWithCursor(t, `{"from":"2026-10-26","to":"2026-11-13"}`, cur)},
	} {
		if r := e.call(c.tool, c.args); r.code() != "bad_cursor" {
			t.Errorf("%s %s: %s", c.tool, c.args, r.text)
		}
	}
}

// A later page keeps the days that the first took: from and to left out
// or later than the last day that has ended, a day that ends between
// pages adds no row, and the pages hold the rows of the first page's days
// once each. A cursor whose days are none that a first page of the call
// could have taken is bad_cursor.
func TestValueHistoryCursorKeepsItsDays(t *testing.T) {
	t.Parallel()
	clock := &fakeClock{now: time.Date(2026, time.November, 12, 22, 0, 0, 0, time.UTC)}
	e := newEnv(t, withValuesStore(fullValues), withOptions(func(o *Options) { o.Now = clock.Now }))
	args := `{"from":"2026-10-26","to":"2026-12-31","detail":"full"}`
	first := e.call("get_value_history", args)
	cur, _ := first.value["next_cursor"].(string)
	if first.value["to"] != "2026-11-12" || cur == "" {
		t.Fatalf("the first page: to %v, cursor %q", first.value["to"], cur)
	}
	clock.set(testNow)
	pages := append([]result{first}, e.txnPages("get_value_history", txnWithCursor(t, args, cur), 20)...)
	var days []nytime.Date
	for i, p := range pages {
		if p.value["from"] != "2026-10-26" || p.value["to"] != "2026-11-12" {
			t.Errorf("page %d is of %v to %v", i+1, p.value["from"], p.value["to"])
		}
		for _, x := range listOf(p.value, "rows") {
			days = append(days, nytime.Date(fmt.Sprint(x.(map[string]any)["day"])))
		}
	}
	if want := valuation.RowDays("2026-10-26", "2026-11-12", "day"); !slices.Equal(days, want) {
		t.Errorf("the pages hold the rows of %v, want %v", days, want)
	}
	c := &call{tool: "get_value_history"}
	for _, key := range []valueKey{
		{Day: "2026-11-01", From: "2026-10-26", To: "2026-11-14"}, // after the last day that has ended
		{Day: "2026-11-01", From: "2026-10-27", To: "2026-11-12"}, // not the call's from
		{Day: "2026-11-12", From: "2026-10-26", To: "2026-11-12"}, // the last row
		{Day: "2026-10-25", From: "2026-10-26", To: "2026-11-12"}, // before from
		{Day: "2026-11-01", From: "2026-10-26", To: "2026-11-31"}, // no date
	} {
		bad, err := c.newCursor(valueArgs{Accounts: []string{}, From: "2026-10-26", To: "2026-12-31", Detail: "full"}, key)
		if err != nil {
			t.Fatal(err)
		}
		if r := e.call("get_value_history", txnWithCursor(t, args, string(*bad))); r.code() != "bad_cursor" {
			t.Errorf("a cursor of %+v: %s", key, r.text)
		}
	}
	// The same cursor, of a call that left from out, is bad unless its from
	// is 365 days before its to.
	for key, want := range map[valueKey]string{
		{Day: "2025-11-30", From: "2025-11-13", To: "2026-11-13"}: "",
		{Day: "2025-11-30", From: "2025-11-12", To: "2026-11-13"}: "bad_cursor",
	} {
		cur, err := c.newCursor(valueArgs{Accounts: []string{}, Detail: "compact"}, key)
		if err != nil {
			t.Fatal(err)
		}
		if r := e.call("get_value_history", txnWithCursor(t, `{}`, string(*cur))); r.code() != want {
			t.Errorf("a cursor of %+v: %s", key, r.text)
		}
	}
}

// fullRowBytes is less than the shortest row of detail full: a day whose
// total and only account are missing, with a detail that holds nothing.
func TestFullRowBytes(t *testing.T) {
	t.Parallel()
	row := valueRow{
		Day:   "2026-11-10",
		Total: valueTotal{Mark: "missing", Reasons: []Ident{}, MissingAccounts: []MaskedNumber{}},
		Accounts: []valueCell{{
			Account: "...135", Mark: "missing", Reasons: []Ident{},
			Detail: &valueDetail{Notes: []Ident{}, Holdings: []valueHolding{}},
		}},
	}
	b, err := encode(row)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) <= fullRowBytes {
		t.Errorf("the shortest row of detail full takes %d bytes, not more than %d:\n%s", len(b), fullRowBytes, b)
	}
}

// get_value_history refuses arguments that are not days in order, a span
// longer than 7320 days, an every that is none of its own, an empty
// account, and an account that several accounts' nicknames match, each
// as bad_argument or account_ambiguous with what it takes; a to later than
// the last day that has ended is cut to it.
func TestValueHistoryArguments(t *testing.T) {
	t.Parallel()
	e := newEnv(t, withValuesStore(fullValues))
	for args, want := range map[string]string{
		`{"from":"2026-11-10","to":"2026-11-01"}`: "[bad_argument] from comes after to",
		`{"from":"2026-11-14"}`:                   "[bad_argument] from comes after to, or after 2026-11-13",
		`{"from":"2000-01-01","to":"2026-11-13"}`: "[bad_argument] from: one call values at most 7320 days",
		`{"from":"2026-02-30"}`:                   "[bad_argument] from takes a New York date",
		`{"to":"2026-13-01"}`:                     "[bad_argument] to takes a New York date",
		`{"every":"year"}`:                        "[bad_argument] every takes one of day, week, month",
		`{"accounts":[" "]}`:                      "[bad_argument] accounts takes accounts, none of them empty",
		`{"accounts":["1","2","3","4","5","6","7","8","9","10","11","12","13","14","15","16","17","18","19","20","21","22","23","24","25","26","27","28","29","30","31","32","33","34","35","36","37","38","39","40","41","42","43","44","45","46","47","48","49","50","51"]}`: "[bad_argument] accounts",
	} {
		if r := e.call("get_value_history", args); !strings.HasPrefix(r.text, want) {
			t.Errorf("%s: %s, want %s", args, r.text, want)
		}
	}
	r := e.call("get_value_history", `{"from":"2026-11-10","to":"2027-01-01"}`)
	if r.isError || r.value["to"] != "2026-11-13" {
		t.Errorf("a to after the last day that has ended: %s", r.text)
	}
}
