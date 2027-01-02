package mcpserver

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/history/schwabfile"
	"github.com/dterei/schwab-mcp/internal/mask"
	"github.com/dterei/schwab-mcp/internal/nyse"
	"github.com/dterei/schwab-mcp/internal/nytime"
	"github.com/dterei/schwab-mcp/internal/schwab"
	"github.com/dterei/schwab-mcp/internal/schwab/schwabtest"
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
//   - full_zero, the full store with ...135's position of 00507V109, which
//     Schwab marks at 0 and no read of prices closes, in each of its
//     snapshots, so that each of its days is missing, with a known part;
//   - many, 26 cash and stock accounts, each a copy of ...135's snapshot
//     of Friday 2026-11-06 under a number of its own, the first's and the
//     last's ending in the same three digits, and no rows or closes, so
//     that every day of each is missing, with a gap or more of its own.
var (
	emptyValues    = sync.OnceValues(func() (string, error) { return makeValuesStore("values-empty", nil) })
	fullValues     = sync.OnceValues(func() (string, error) { return makeValuesStore("values-full", fillFullValues) })
	fullZeroValues = sync.OnceValues(func() (string, error) { return makeValuesStore("values-full-zero", fillFullZeroValues) })
	manyValues     = sync.OnceValues(func() (string, error) { return makeValuesStore("values-many", fillManyValues) })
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
// New York on day: of type, one of cash, amount, with description, and
// no activityId when id is 0, so that the store names it by a T~ ref of
// its content; or, when symbol is not "", a buy of quantity of it, an
// asset of assetType, at price, without fees.
func valuesRow(id int64, day, hhmm, typ, description string, amount float64, symbol, assetType string, quantity, price float64) string {
	at, _ := time.ParseInLocation(time.DateOnly+" 15:04", day+" "+hhmm, nytime.NewYork())
	midnight, _ := time.ParseInLocation(time.DateOnly, day, nytime.NewYork())
	const layout = "2006-01-02T15:04:05-0700"
	if symbol == "" {
		head := fmt.Sprintf(`{"activityId":%d,`, id)
		if id == 0 {
			head = "{"
		}
		return fmt.Sprintf(`%s"time":%q,"description":%q,"accountNumber":%q,"type":%q,"status":"VALID","subAccount":"CASH",`+
			`"tradeDate":%q,"settlementDate":%q,"netAmount":%v,"transferItems":[{"instrument":{"assetType":"CURRENCY","status":"ACTIVE",`+
			`"symbol":"CURRENCY_USD","description":"USD currency","instrumentId":1,"closingPrice":0.0},"amount":%v,"cost":0.0,"price":0.0}]}`,
			head, at.UTC().Format(layout), description, individual, typ, midnight.UTC().Format(layout), midnight.UTC().Format(layout), amount, amount)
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
// 2026-11-11 at 07:00, after Schwab settles the candles. The interest has
// no activityId, unlike the values tests' row, so that the store names it
// by a T~ ref, which Friday's Schwab figure names in its window.
func fillFullValues(ctx context.Context, s *history.Store) error { return fillValues(ctx, s, false) }

// fillFullZeroValues fills s as fillFullValues does, but with ...135's
// position of 00507V109 in each of its snapshots.
func fillFullZeroValues(ctx context.Context, s *history.Store) error { return fillValues(ctx, s, true) }

// fillValues fills s as fillFullValues does, with ...135's position of
// 00507V109 in each of its snapshots when zero.
func fillValues(ctx context.Context, s *history.Store, zero bool) error {
	rows := "[" + strings.Join([]string{
		valuesRow(9100001, "2026-10-26", "10:00", "ELECTRONIC_FUND", "ACH Credit Received", 1000, "", "", 0, 0),
		valuesRow(9100002, "2026-10-29", "10:30", "ELECTRONIC_FUND", "ACH Credit Received", 2000, "", "", 0, 0),
		valuesRow(9100003, "2026-11-04", "11:00", "TRADE", "", 0, "VTI", "COLLECTIVE_INVESTMENT", 2, 310),
		valuesRow(0, "2026-11-06", "20:30", "DIVIDEND_OR_INTEREST", "Free Balance Interest Adjustment", 0.42, "", "", 0, 0),
		valuesRow(9100005, "2026-11-09", "10:15", "TRADE", "", 0, "AAPL", "EQUITY", 1, 229),
		valuesRow(9100006, "2026-11-11", "06:30", "DIVIDEND_OR_INTEREST", "Ordinary Dividend~VTI", 3, "", "", 0, 0),
	}, ",\n") + "]\n"
	noZero := map[string][2]string{"00507V109": {}}
	if zero {
		noZero = nil
	}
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
	held := map[string][2]string{"00507V109": {}, "AAPL": {"3.1788", "723.21"}}
	if zero {
		delete(held, "00507V109")
	}
	tuesday, err := snapshotOf(individual, "", held,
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
	answered := time.Date(2026, time.November, 11, 12, 0, 0, 0, time.UTC)
	for _, symbol := range []string{"META", "VTI", "AAPL"} {
		if err := recordCloses(ctx, s, symbol, valuesCloses[symbol], answered); err != nil {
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

// recordCloses records in s a read of symbol's daily candles of each
// session from 2026-10-26 to 2026-11-10, whose closes are closes, answered
// at answered.
func recordCloses(ctx context.Context, s *history.Store, symbol string, closes []float64, answered time.Time) error {
	sessions, err := nyse.Between("2026-10-26", "2026-11-10")
	if err != nil {
		return err
	}
	var candles []string
	for i, ss := range sessions {
		c := closes[i]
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
	_, err = s.RecordPriceHistory(ctx, history.PriceHistoryRead{
		Read:  history.Read{SentAt: answered.Add(-time.Second), AnsweredAt: answered},
		First: first, Last: last,
		Query:  schwab.PriceHistoryQuery{Symbol: symbol, Frequency: schwab.DailyBars, Start: midnight(first), End: midnight(addDays(last, 1)).Add(-time.Millisecond)},
		Answer: &a,
	})
	return err
}

// manyNumbers are the numbers of the many store's accounts: 7310 and four
// digits of each of the first 25, and of the 26th 73200000, which ends in
// the first's three last digits.
var manyNumbers = func() []string {
	out := make([]string, 26)
	for i := range 25 {
		out[i] = fmt.Sprintf("7310%04d", i)
	}
	out[25] = "73200000"
	return out
}()

// fillManyValues fills s with one snapshot, of Friday 2026-11-06 at 16:05
// in New York, of 26 accounts, each ...135's without its position of
// 00507V109 under a number of manyNumbers, which the store numbers A1 to
// A26 in that order.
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
			// values gives it of the same history. No carrier covers the
			// days of ...398 and ...783, so that what flowed in and out of
			// each, and of the total, is not known: null, never 0.
			sum, _ := r.value["summary"].(map[string]any)
			accounts := listOf(sum, "accounts")
			first, _ := accounts[0].(map[string]any)
			start, _ := first["start"].(map[string]any)
			end, _ := first["end"].(map[string]any)
			if first["account"] != "...135" || start["value"] != 4912.33 || start["mark"] != "rebuilt" || end["value"] != 7003.69 ||
				end["mark"] != "exact" || first["inflow"] != 2000.0 || first["outflow"] != 0.0 || first["gain"] != 91.36 {
				t.Errorf("...135's summary: %v", first)
			}
			total, _ := sum["total"].(map[string]any)
			for _, x := range []any{accounts[1], accounts[2], total} {
				s, _ := x.(map[string]any)
				if s["inflow"] != nil || s["outflow"] != nil || len(listOf(s, "refused")) == 0 {
					t.Errorf("the summary of %v: inflow %v and outflow %v, refused %v; want both null, and why", s["account"], s["inflow"],
						s["outflow"], s["refused"])
				}
			}
			for _, code := range []string{"values_missing", "history_not_established", "flows_unknown"} {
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
// pages, whose cursors valueCursorsHoldNoNumber checks; two accounts by
// their last digits, and every account; and an account that the store
// does not hold, whose error lists those it holds.
var valueLeakCalls = []leakCall{
	{"get_value_history", `{"accounts":["29470135"],"from":"2025-12-01","to":"2026-01-31","detail":"full"}`},
	{"get_value_history", `{"accounts":["...398","783"],"every":"week"}`},
	{"get_value_history", `{"from":"2023-01-01","to":"2026-11-13"}`},
	{"get_value_history", `{"accounts":["99887766"]}`},
}

// get_value_history's size cases (design 8.3). 26 accounts over nine
// months, a row each month by default, whose first page's summary and gaps
// pass the cap on their own and are cut, with list_cut: every page fits,
// as env.call checks, and the pages, followed by their cursors, hold each
// row once, in order, every account in each, the summary and the gaps on
// the first alone; the first page's cursor, given again, gives the same
// second page. And detail full of 25 accounts, the most it shows, over
// their snapshot's day and the day before, a page each: the first page's
// summary and gaps are cut, and the snapshot's day's row passes the cap
// on its own and is cut, its accounts' holdings, with list_cut; every page
// fits, and the pages, followed by their cursors, hold each day once, in
// order, every account in each with its detail.
var valueSizeCases = []sizeCase{{
	name: "get_value_history over 26 accounts and nine months", opts: []envOption{withValuesStore(manyValues)},
	run: func(t *testing.T, e *env) {
		e.plant(manyNumbers...)
		args := `{"from":"2026-02-13","to":"2026-11-13"}`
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
		if want := valuation.RowDays("2026-02-13", "2026-11-13", "month"); !slices.Equal(days, want) {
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
}, {
	name: "get_value_history in detail over 25 accounts", opts: []envOption{withValuesStore(manyValues)},
	run: func(t *testing.T, e *env) {
		e.plant(manyNumbers...)
		refs := make([]string, maxFullAccounts)
		for i := range refs {
			refs[i] = fmt.Sprintf("A%d", i+1)
		}
		args, err := json.Marshal(map[string]any{"accounts": refs, "from": "2026-11-05", "to": "2026-11-06", "detail": "full"})
		if err != nil {
			t.Fatal(err)
		}
		pages := e.txnPages("get_value_history", string(args), 20)
		var days []nytime.Date
		cut := false
		for i, p := range pages {
			cut = cut || slices.Contains(p.warnings(), "list_cut")
			for _, x := range listOf(p.value, "rows") {
				row, _ := x.(map[string]any)
				days = append(days, nytime.Date(fmt.Sprint(row["day"])))
				cells := listOf(row, "accounts")
				if len(cells) != maxFullAccounts || slices.ContainsFunc(cells, func(c any) bool { return c.(map[string]any)["detail"] == nil }) {
					t.Errorf("page %d's row of %v has %d accounts, or one without its detail", i+1, row["day"], len(cells))
				}
			}
		}
		if want := valuation.RowDays("2026-11-05", "2026-11-06", "day"); !slices.Equal(days, want) {
			t.Errorf("the pages hold the rows of %v, want %v", days, want)
		}
		if len(pages) < 2 || !cut {
			t.Errorf("%d pages, cut %v; want several, and the snapshot's days cut", len(pages), cut)
		}
	},
}}

// The value tool's cases of the shared tests, added once the core's
// package-level vars have added theirs, as the transaction tools' are.
func init() {
	toolCases = append(toolCases, getValueHistoryCases...)
	leakPlantings = append(leakPlantings, plantValues)
	leakCalls = append(leakCalls, valueLeakCalls...)
	sizeCases = append(sizeCases, valueSizeCases...)
}

// plantValues adds to TestNoAccountNumberLeaks' world the check of
// get_value_history's cursors.
func plantValues(_ *testing.T, w *leakWorld) {
	w.checks = append(w.checks, valueCursorsHoldNoNumber)
}

// valueCursorsHoldNoNumber fails when a cursor of get_value_history that the
// server sent holds the digest of the first value leak call's canonical
// arguments with a planted number, whole or masked, in place of the
// account's store ref: a digest over a number would give the number away
// to anyone holding the transcript (design 8.5). It fails too when no
// cursor holds the digest of them with the store ref, A1, so that the
// check is known to see the call's cursors.
func valueCursorsHoldNoNumber(t *testing.T, e *env) {
	var digests []string
	for _, line := range e.sent() {
		for _, part := range strings.Split(line, `"next_cursor":"`)[1:] {
			cur, _, _ := strings.Cut(part, `"`)
			b, err := base64.RawURLEncoding.DecodeString(cur)
			var body cursorBody
			if err != nil || json.Unmarshal(b, &body) != nil {
				t.Errorf("a cursor that does not decode: %.80s", cur)
				continue
			}
			if body.T == "get_value_history" {
				digests = append(digests, body.F)
			}
		}
	}
	digest := func(account string) string {
		f, err := argsDigest(valueArgs{Accounts: []string{account}, From: "2025-12-01", To: "2026-01-31", Detail: "full"})
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	if !slices.Contains(digests, digest("A1")) {
		t.Errorf("no cursor of get_value_history is of the first value leak call's arguments with A1, its store ref, for the account")
	}
	for _, n := range e.planted {
		for _, account := range []string{n, mask.Number(n)} {
			if slices.Contains(digests, digest(account)) {
				t.Errorf("a cursor's digest is of the first value leak call's arguments with %s, whole or masked, for the account",
					mask.Number(n))
			}
		}
	}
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
// year by default, every account, two accounts and one, for the full_zero
// store in detail, and for the shared store, each row's values and marks,
// the total's and each account's, each account's reasons, its day counts,
// with detail full each account's cash, known part, Schwab's figure and
// its difference, and each holding's value and Schwab's, the gaps by
// account, store ref, code and days, and the summary of each account and
// of the total: its ends' days, values and marks, what flowed in and out,
// null unless every flow is known, the flows of unknown value, the gain
// and the codes of its refusals, all as valuation.Compute and
// Series.Returns give them of the series' days, read here as schwabtx
// values reads them. Each account is named by its masked number and its
// store ref. The pages, followed by their cursors, hold every row that the
// table of schwabtx values shows of those days, in order.
func TestValueHistoryIsSchwabtxValues(t *testing.T) {
	t.Parallel()
	full, err := fullValues()
	if err != nil {
		t.Fatal(err)
	}
	zero, err := fullZeroValues()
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
		{"zero_full", zero, `{"accounts":["A1","A2"],"from":"2026-11-01","detail":"full"}`, []string{"A1", "A2"}, "2026-11-01", "2026-11-13", ""},
		{"shared", sharedStore(t), `{"from":"2025-01-01","to":"2026-02-28","every":"week"}`, nil, "2025-01-01", "2026-02-28", "week"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s, masked := seriesOf(t, c.store, c.accounts, c.from, c.to)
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
				if a["account"] != masked[as.AccountID] || a["store_ref"] != fmt.Sprintf("A%d", as.AccountID) || days["exact"] != float64(n.Exact) ||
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
						t.Errorf("%s: the total is %v, want %s %s", day, total, moneyCents(want.Cents), want.Mark)
					}
					for k, x := range listOf(row, "accounts") {
						cell, _ := x.(map[string]any)
						want := s.Accounts[k].Days[i]
						var reasons []string
						for _, r := range listOf(cell, "reasons") {
							reasons = append(reasons, fmt.Sprint(r))
						}
						id := s.Accounts[k].AccountID
						if cell["account"] != masked[id] || cell["store_ref"] != fmt.Sprintf("A%d", id) || !sameMoney(cell["value"], want.Cents) ||
							cell["mark"] != string(want.Mark) || !slices.Equal(reasons, codesOf(want.Reasons)) {
							t.Errorf("%s: account %d is %v, want A%d %s %s %v", day, k, cell, id, moneyCents(want.Cents), want.Mark, codesOf(want.Reasons))
						}
						if d, ok := cell["detail"].(map[string]any); ok {
							sameDetail(t, fmt.Sprintf("%s: A%d", day, id), d, want)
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
				if g["account"] != masked[is.AccountID] || g["store_ref"] != fmt.Sprintf("A%d", is.AccountID) || g["code"] != is.Code ||
					g["days"] != float64(is.Days) || len(listOf(g, "runs")) != len(is.Runs) {
					t.Errorf("gap %d: %v, want A%d's %s of %d days", i, g, is.AccountID, is.Code, is.Days)
				}
			}
			sum, _ := first["summary"].(map[string]any)
			for k, as := range s.Accounts {
				a, _ := listOf(sum, "accounts")[k].(map[string]any)
				if a["account"] != masked[as.AccountID] || a["store_ref"] != fmt.Sprintf("A%d", as.AccountID) {
					t.Errorf("the summary's account %d is %v %v, want A%d", k, a["account"], a["store_ref"], as.AccountID)
				}
				sameReturn(t, fmt.Sprintf("A%d", as.AccountID), a, s.Returns(as.AccountID, s.From, s.To))
			}
			total, _ := sum["total"].(map[string]any)
			sameReturn(t, "the total", total, s.Returns(0, s.From, s.To))
		})
	}
}

// seriesOf returns the series of the store at path, of the accounts of
// refs, every account when there are none, from from to to, with the
// holdings of every day, as schwabtx values works it out: one read of the
// store and valuation.Compute, as of the tests' clock; and the accounts'
// numbers as Schwab masks them, by id.
func seriesOf(t *testing.T, path string, refs []string, from, to nytime.Date) (*valuation.Series, map[int64]string) {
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
	s, err := valuation.Compute(in, valuation.Options{From: from, To: to, Now: testNow, Holdings: valuation.RowDays(from, to, "day")})
	if err != nil {
		t.Fatal(err)
	}
	masked := map[int64]string{}
	for _, a := range in.Accounts {
		masked[a.ID] = a.Masked
	}
	return s, masked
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

// sameDetail checks d, the detail of an account's day in an answer,
// against want, the day as valuation.Compute gives it: its cash and known
// part, Schwab's figure beside it, its liquidation value and the
// difference, and the value and Schwab's value of each holding that d
// shows; each null where want's is nil, never 0.
func sameDetail(t *testing.T, what string, d map[string]any, want valuation.Day) {
	t.Helper()
	if !sameMoney(d["cash"], want.CashCents) || !sameMoney(d["known"], want.KnownCents) {
		t.Errorf("%s: cash %v and known %v, want %s and %s", what, d["cash"], d["known"], moneyCents(want.CashCents),
			moneyCents(want.KnownCents))
	}
	x, _ := d["schwab"].(map[string]any)
	switch {
	case (x == nil) != (want.Schwab == nil):
		t.Errorf("%s: Schwab's figure is %v, want it %v", what, x, want.Schwab != nil)
	case x != nil && (!sameMoney(x["liquidation"], want.Schwab.LiquidationCents) || !sameMoney(x["difference"], want.Schwab.DiffCents)):
		t.Errorf("%s: Schwab's figure is %v, want liquidation %s and difference %s", what, x,
			moneyCents(want.Schwab.LiquidationCents), moneyCents(want.Schwab.DiffCents))
	}
	holdings := listOf(d, "holdings")
	if len(holdings) > len(want.Holdings) {
		t.Errorf("%s: %d holdings, want at most %d", what, len(holdings), len(want.Holdings))
		return
	}
	for i, x := range holdings {
		h, _ := x.(map[string]any)
		w := want.Holdings[i]
		if h["instrument"] != w.ID || !sameMoney(h["value"], w.Cents) || !sameMoney(h["schwab_value"], w.SchwabCents) {
			t.Errorf("%s: holding %d is %v, want %s worth %s, %s by Schwab", what, i, h, w.ID, moneyCents(w.Cents),
				moneyCents(w.SchwabCents))
		}
	}
}

// sameReturn checks got, a summary of the answer, against want, what
// Series.Returns gives: its inflow and outflow null unless every flow is
// known.
func sameReturn(t *testing.T, what string, got map[string]any, want valuation.ReturnsInput) {
	t.Helper()
	for _, end := range []struct {
		key string
		d   valuation.Day
	}{{"start", want.Start}, {"end", want.End}} {
		e, _ := got[end.key].(map[string]any)
		if e["day"] != string(end.d.Day) || e["mark"] != string(end.d.Mark) || !sameMoney(e["value"], end.d.Cents) {
			t.Errorf("%s's %s is %v, want %s %s %s", what, end.key, e, end.d.Day, moneyCents(end.d.Cents), end.d.Mark)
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
	var in, out *int64
	if want.FlowsKnown {
		in, out = &want.InCents, &want.OutCents
	}
	if !sameMoney(got["inflow"], in) || !sameMoney(got["outflow"], out) ||
		got["unknown_flows"] != float64(want.Unknown) || !sameMoney(got["gain"], want.GainCents) || !slices.Equal(refused, wantRefused) ||
		len(listOf(got, "notes")) != len(want.Notes) {
		t.Errorf("%s's summary is %v; want in %s, out %s, %d unknown, gain %s, refused %v and %d notes", what, got,
			moneyCents(in), moneyCents(out), want.Unknown, moneyCents(want.GainCents), wantRefused, len(want.Notes))
	}
}

// get_value_history pages by bytes: with detail full, the full store's days
// take several pages, each within the page's budget, and the pages,
// followed by their cursors, hold each row once, in order, the summary and
// the gaps on the first alone; a page asked again with its cursor is the
// same. A cursor is the call's: with other arguments, of another tool, or
// altered, it is bad_cursor; with the same account named another way, by
// its last digits or its store ref rather than its whole number, it is
// the same call's, and gives the same page.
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
	byNumber := `{"accounts":["29470135"],"from":"2026-10-26","to":"2026-11-13","detail":"full"}`
	first := e.call("get_value_history", byNumber)
	cur, _ = first.value["next_cursor"].(string)
	if cur == "" {
		t.Fatalf("one account's days take one page: %.300s", first.text)
	}
	second := e.call("get_value_history", txnWithCursor(t, byNumber, cur))
	for _, account := range []string{"135", "A1"} {
		args := fmt.Sprintf(`{"accounts":[%q],"from":"2026-10-26","to":"2026-11-13","detail":"full"}`, account)
		if r := e.call("get_value_history", txnWithCursor(t, args, cur)); second.isError || r.text != second.text {
			t.Errorf("the cursor of a call naming ...135 by its whole number, given to one naming %s, gives\n%.300s\nwant\n%.300s",
				account, r.text, second.text)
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
		Total: valueTotal{Mark: "missing", Reasons: []Ident{}, MissingAccounts: []Ident{}},
		Accounts: []valueCell{{
			Account: "...135", StoreRef: "A1", Mark: "missing", Reasons: []Ident{},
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
// account and more than 50 accounts, each as bad_argument with what it
// takes; a to later than the last day that has ended is cut to it.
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

// get_value_history takes an account as list_accounts gives it, by its
// account_hash or by the nickname that Schwab's preferences give it, and
// names it with both and its store ref; accounts that one nickname
// matches are account_ambiguous, each named by its store ref.
func TestValueHistoryAccounts(t *testing.T) {
	t.Parallel()
	e := newEnv(t, withValuesStore(fullValues), withFake(func(f *schwabtest.Server) {
		f.SetUserPreference(`{"accounts":[{"accountNumber":"29470135","nickName":"Joint","primaryAccount":true},` +
			`{"accountNumber":"61803398","nickName":"joint"},{"accountNumber":"40221783","nickName":"Kids"}]}`)
	}))
	for _, c := range []struct{ arg, account, hash, nickname, ref string }{
		{schwabtest.HashFor(individual), "...135", schwabtest.HashFor(individual), "Joint", "A1"},
		{"Kids", "...783", schwabtest.HashFor(empty), "Kids", "A3"},
	} {
		r := e.call("get_value_history", map[string]any{"accounts": []string{c.arg}, "from": "2026-11-01", "to": "2026-11-10"})
		accounts := listOf(r.value, "accounts")
		if r.isError || len(accounts) != 1 {
			t.Errorf("%s: %.300s", c.arg, r.text)
			continue
		}
		a, _ := accounts[0].(map[string]any)
		if a["account"] != c.account || a["account_hash"] != c.hash || a["nickname"] != c.nickname || a["store_ref"] != c.ref {
			t.Errorf("%s names %v, want %s with its hash, its nickname and %s", c.arg, a, c.account, c.ref)
		}
	}
	if r := e.call("get_value_history", `{"accounts":["Joint"]}`); r.code() != "account_ambiguous" ||
		!strings.Contains(r.text, `"Joint" matches 2 accounts, ...135 (store_ref A1) and ...398 (store_ref A2); pass the store_ref`) {
		t.Errorf("a nickname of two accounts: %s", r.text)
	}
}

// A store tool picks accounts as storeAccountsOf does: an account named
// three ways is picked once; the account directory's warnings are raised;
// and with no store, an account asked is no_store, not account_not_found.
// The two subtests run side by side, so that alone the test makes the full
// store while the server without a store starts.
func TestStoreToolsPickAccounts(t *testing.T) {
	t.Parallel()
	tools := []string{"get_value_history", "get_performance", "get_income", "get_realized_gains"}
	t.Run("store", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, withValuesStore(fullValues), withFake(func(f *schwabtest.Server) {
			f.Override(schwabtest.UserPreferenceRoute, func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, `{"message":"down"}`, http.StatusServiceUnavailable)
			})
		}))
		for _, tool := range tools {
			r := e.call(tool, map[string]any{"accounts": []string{"135", "A1", individual}, "from": "2026-11-01", "to": "2026-11-10"})
			accounts := listOf(r.value, "accounts")
			if r.isError || len(accounts) != 1 || accounts[0].(map[string]any)["store_ref"] != "A1" || strings.Contains(r.text, "...135 (A1)") {
				t.Errorf("%s: one account named three ways: %.300s", tool, r.text)
			}
			if !slices.Contains(r.warnings(), "nicknames_missing") {
				t.Errorf("%s: without the preferences, the warnings are %v", tool, r.warnings())
			}
			if r := e.call(tool, `{"accounts":["999"]}`); r.code() != "account_not_found" {
				t.Errorf("%s: an account that is not there: %.300s", tool, r.text)
			}
		}
	})
	t.Run("no store", func(t *testing.T) {
		t.Parallel()
		none := newEnv(t, withoutStore())
		for _, tool := range tools {
			if r := none.call(tool, `{"accounts":["135"]}`); r.code() != "no_store" {
				t.Errorf("%s: no store, an account asked: %s", tool, r.text)
			}
		}
	})
}

// A store tool over every account of the local history, here one ...135
// alone, warns of each account of the login that the history does not know,
// here another ...135 too, masked and with its hash, after the account
// directory's warnings and on every page, without asking Schwab again. It
// warns of none when accounts are asked; nor over an empty store, nor when
// the history knows every account of the login, as the cases' empty and
// full hold.
func TestStoreToolsWarnOfUnknownAccounts(t *testing.T) {
	t.Parallel()
	e := newEnv(t, withStore(storeOf135(t)), withOptions(func(o *Options) { o.PageBytes = 1 }),
		withFake(func(f *schwabtest.Server) {
			f.Override(schwabtest.UserPreferenceRoute, schwabtest.Unavailable)
			f.AddAccount(schwabtest.Account{Number: "16180135", Details: `{}`})
		}))
	e.plant("16180135")
	unknown := func(n string) string {
		return `,{"code":"store_coverage_partial","message":"The local history does not know ` + mask.Number(n) + ` (account_hash ` +
			schwabtest.HashFor(n) + `), so this answer and its totals leave it out."}`
	}
	warned := `so every nickname is null."}` + unknown(options) + unknown(empty) + unknown("16180135")
	for _, tool := range []string{"get_value_history", "get_performance", "get_income", "get_realized_gains"} {
		pages := e.txnPages(tool, `{"from":"2026-11-12"}`, 2)
		if tool == "get_value_history" && len(pages) != 2 {
			t.Errorf("%s answers on %d pages, want a page a day", tool, len(pages))
		}
		for i, p := range pages {
			if !strings.Contains(p.text, warned) || strings.Count(p.text, "does not know") != 3 {
				t.Errorf("%s, page %d: the warnings are %v", tool, i+1, p.value["warnings"])
			}
		}
		if r := e.call(tool, `{"accounts":["135"],"from":"2026-11-12"}`); r.isError || strings.Contains(r.text, "does not know") {
			t.Errorf("%s of ...135: %.600s", tool, r.text)
		}
	}
	if n := asked(e, schwabtest.AccountNumbersRoute); n != 1 {
		t.Errorf("Schwab was asked for the accounts %d times, want once", n)
	}
}

// Without a login, a store tool answers all the same, with no warning of
// accounts that the local history does not know.
func TestStoreToolsWithoutLogin(t *testing.T) {
	t.Parallel()
	e := newEnv(t, withStore(storeOf135(t)), withoutLogin())
	for _, tool := range []string{"get_value_history", "get_performance", "get_income", "get_realized_gains"} {
		r := e.call(tool, `{"from":"2026-11-12"}`)
		if r.isError || len(listOf(r.value, "accounts")) != 1 || strings.Contains(r.text, "does not know") {
			t.Errorf("%s: %.600s", tool, r.text)
		}
	}
}

// Of the many store, of 26 accounts, an account that Schwab lists and the
// local history does not hold is account_not_found; accounts that the
// digits their numbers end in match are account_ambiguous, each named by
// its store ref; two accounts whose masked numbers are the same are told
// apart by their store refs, in their cells, gaps and summary, and with
// them in the warnings' text; and detail full takes at most 25 accounts.
func TestValueHistoryManyAccounts(t *testing.T) {
	t.Parallel()
	many := newEnv(t, withValuesStore(manyValues))
	many.plant(manyNumbers...)
	for args, want := range map[string]string{
		`{"accounts":["Individual"]}`: `[account_not_found] No account of the local history matches "Individual"`,
		`{"accounts":["000"]}`:        `[account_ambiguous] "000" matches 2 accounts, ...000 (store_ref A1) and ...000 (store_ref A26)`,
		`{"detail":"full"}`:           "[bad_argument] detail full shows at most 25 accounts, and these are 26",
	} {
		if r := many.call("get_value_history", args); !strings.HasPrefix(r.text, want) {
			t.Errorf("%s: %.300s, want %s", args, r.text, want)
		}
	}
	r := many.call("get_value_history", `{"accounts":["A26","A1"],"from":"2026-11-01","to":"2026-11-13"}`)
	if r.isError {
		t.Fatal(r.text)
	}
	if !strings.Contains(r.text, "...000 (A1) on 13 of the 13 days") || !strings.Contains(r.text, "...000 (A26) on 13 of the 13 days") {
		t.Errorf("the warnings do not tell ...000 (A1) from ...000 (A26): %v", r.value["warnings"])
	}
	refs := func(list []any, key string) []string {
		var out []string
		for _, x := range list {
			if key != "" {
				x = x.(map[string]any)[key]
			}
			out = append(out, fmt.Sprint(x))
		}
		return out
	}
	sum, _ := r.value["summary"].(map[string]any)
	row, _ := listOf(r.value, "rows")[0].(map[string]any)
	total, _ := row["total"].(map[string]any)
	for what, got := range map[string][]string{
		"the accounts":                     refs(listOf(r.value, "accounts"), "store_ref"),
		"the first row's cells":            refs(listOf(row, "accounts"), "store_ref"),
		"the summary's accounts":           refs(listOf(sum, "accounts"), "store_ref"),
		"the first row's missing accounts": refs(listOf(total, "missing_accounts"), ""),
	} {
		if !slices.Equal(got, []string{"A1", "A26"}) {
			t.Errorf("%s are %v, want A1 and A26", what, got)
		}
	}
	gaps := refs(listOf(r.value, "gaps"), "store_ref")
	if !slices.Contains(gaps, "A1") || !slices.Contains(gaps, "A26") {
		t.Errorf("the gaps are of %v, want A1's and A26's", gaps)
	}
}

// A value that is not known is null, never 0, in detail full as in the
// rows (design 11.2), and is what valuation.Compute gives of the same
// store: of the full_zero store, where Schwab marks ...135's 00507V109 at
// 0 and no read of prices closes it, each of ...135's days is missing,
// with a known part, the cash and the holdings that are priced; on a
// snapshot's day, Schwab's figure stands beside it, its difference null;
// 00507V109's value is null and Schwab's value of it 0; and the total of
// ...135 and ...398 is missing, with a known part.
func TestValueHistoryNullNeverZero(t *testing.T) {
	t.Parallel()
	path, err := fullZeroValues()
	if err != nil {
		t.Fatal(err)
	}
	s, _ := seriesOf(t, path, []string{"A1", "A2"}, "2026-11-01", "2026-11-10")
	e := newEnv(t, withStore(path))
	var known, beside, zero, total int
	for _, p := range e.txnPages("get_value_history", `{"accounts":["A1","A2"],"from":"2026-11-01","to":"2026-11-10","detail":"full"}`, 20) {
		for _, x := range listOf(p.value, "rows") {
			row, _ := x.(map[string]any)
			day := nytime.Date(fmt.Sprint(row["day"]))
			i := daysFrom(s.From, day)
			t0, _ := row["total"].(map[string]any)
			if want := s.Total[i]; !sameMoney(t0["value"], want.Cents) || !sameMoney(t0["known"], want.KnownCents) {
				t.Errorf("%s: the total is %v, want %s known %s", day, t0, moneyCents(want.Cents), moneyCents(want.KnownCents))
			}
			if t0["value"] == nil && t0["known"] != nil {
				total++
			}
			cell, _ := listOf(row, "accounts")[0].(map[string]any)
			d, _ := cell["detail"].(map[string]any)
			want := s.Accounts[0].Days[i]
			sameDetail(t, fmt.Sprintf("%s: A1", day), d, want)
			if cell["value"] != nil || !sameMoney(cell["value"], want.Cents) {
				t.Errorf("%s: ...135's value is %v, want null", day, cell["value"])
			}
			if d["known"] != nil {
				known++
			}
			if x, _ := d["schwab"].(map[string]any); x != nil && x["difference"] == nil && x["liquidation"] != nil {
				beside++
			}
			for _, y := range listOf(d, "holdings") {
				h, _ := y.(map[string]any)
				if h["instrument"] == "00507V109" && h["value"] == nil && h["schwab_value"] == 0.0 {
					zero++
				}
			}
		}
	}
	if known == 0 || beside == 0 || zero == 0 || total == 0 {
		t.Errorf("of ...135's missing days, %d have a known part, %d Schwab's figure with no difference, %d 00507V109 of no value "+
			"and Schwab's 0; the total has a known part on %d missing days: want some of each", known, beside, zero, total)
	}
}

// Before the day's session has closed, the last day that has ended is the
// day before: to, left out or later, is that day, and a from after it is
// bad_argument, naming it. A day without a session has ended once it has
// begun.
func TestValueHistoryToBeforeTheClose(t *testing.T) {
	t.Parallel()
	clock := &fakeClock{now: time.Date(2026, time.November, 12, 15, 0, 0, 0, time.UTC)} // a Thursday, 10:00 in New York
	e := newEnv(t, withValuesStore(fullValues), withOptions(func(o *Options) { o.Now = clock.Now }))
	for _, args := range []string{`{}`, `{"from":"2026-11-01"}`, `{"from":"2026-11-01","to":"2026-11-12"}`} {
		if r := e.call("get_value_history", args); r.isError || r.value["to"] != "2026-11-11" {
			t.Errorf("%s at 10:00 on 2026-11-12: %.300s, want to 2026-11-11", args, r.text)
		}
	}
	if r := e.call("get_value_history", `{"from":"2026-11-12"}`); !strings.HasPrefix(r.text,
		"[bad_argument] from comes after to, or after 2026-11-11, the last day that has ended") {
		t.Errorf("a from of 2026-11-12 at 10:00 that day: %s", r.text)
	}
	clock.set(time.Date(2026, time.November, 14, 15, 0, 0, 0, time.UTC)) // a Saturday, 10:00 in New York
	if r := e.call("get_value_history", `{"from":"2026-11-01"}`); r.isError || r.value["to"] != "2026-11-14" {
		t.Errorf("at 10:00 on Saturday 2026-11-14: %.300s, want to 2026-11-14", r.text)
	}
}

// A T~ ref, which the store makes of a row's content, reaches the answer
// with its digest permuted, as every tool shows it, wherever
// get_value_history names rows: in Schwab's figure's window_refs, a gap's
// refs, and a summary's refusals and notes; and undoing the permutation
// gives the store's ref back.
func TestValueRefsMasked(t *testing.T) {
	t.Parallel()
	c := &call{tool: "get_value_history", now: testNow, mask: testMasker("")}
	refs := []string{"T~20261106T203000.0123456789ab", "T~none.ba9876543210"}
	check := func(where string, got []Ident) {
		t.Helper()
		if len(got) != len(refs) {
			t.Errorf("%s: %v, want %d refs", where, got, len(refs))
			return
		}
		for i, g := range got {
			if string(g) == refs[i] || c.mask.storeRef(string(g)) != refs[i] {
				t.Errorf("%s: %s is shown as %s, which is not it with its digest permuted", where, refs[i], g)
			}
		}
	}
	d := c.valueDetailOf(valuation.Day{Schwab: &valuation.Schwab{Snapshot: "S1", WindowRefs: refs}})
	check("window_refs", d.Schwab.WindowRefs)
	s := &valuation.Series{Issues: []valuation.Issue{{AccountID: 1, Code: "no_candle", Refs: refs}}}
	check("a gap's refs", c.valueGapsOf(s, c.valueNamesOf([]dirAccount{{number: individual, storeID: 1, storeRef: "A1"}}))[0].Refs)
	r := c.valueReturnOf(valuation.ReturnsInput{
		Refused: []valuation.Refusal{{Code: "flow_unvalued", Refs: refs}},
		Notes:   []valuation.Reason{{Code: "flow_valued", Refs: refs}},
	})
	check("a refusal's refs", r.Refused[0].Refs)
	check("a note's refs", r.Notes[0].Refs)
}

// A call whose budget ends while its work is stuck in a step that does not
// check the call's context answers timed_out then, which says that the
// local history, and not Schwab, took the time, and names the budget. The
// work runs on until its next step, and until it stops it keeps the call's
// slot, so that another call is busy, and its place among the running
// calls that Close waits for; it gives both back once it stops. The work
// stays stuck until the call has answered, and only a call that does not
// answer while its work is stuck waits out the 20 s after which the work
// goes on regardless. A first call, with the usual budget, 3 s, does all of
// its work, and so opens the store and learns the accounts; a budget of 1 s
// ran out on it on a loaded machine. The stuck call then has a budget of
// 500 ms, which the test waits out, and which need only outlast its way to
// the work, which the first call made short: a few milliseconds under
// -race.
func TestValueHistoryOutlastsItsBudget(t *testing.T) {
	t.Parallel()
	outlastsItsBudget(t, "get_value_history", `{"accounts":["A1"],"from":"2026-10-26","to":"2026-11-10"}`)
}

// outlastsItsBudget checks of tool, called with args, what
// TestValueHistoryOutlastsItsBudget says of get_value_history.
func outlastsItsBudget(t *testing.T, tool, args string) {
	t.Helper()
	var armed, outwaited atomic.Bool
	reached, released := make(chan struct{}), make(chan struct{})
	e := newEnv(t, withValuesStore(fullValues), withOptions(func(o *Options) {
		o.MaxCalls, o.SlotWait = 1, 50*time.Millisecond
		o.onValueStep = func(step string) {
			if step != "read" || !armed.CompareAndSwap(true, false) {
				return
			}
			close(reached)
			select {
			case <-released:
			case <-time.After(20 * time.Second):
				outwaited.Store(true)
			}
		}
	}))
	release := sync.OnceFunc(func() { close(released) })
	defer release()
	running := func() int {
		e.srv.mu.Lock()
		defer e.srv.mu.Unlock()
		return e.srv.calls
	}
	// A first call opens the store and learns the accounts, so that the
	// stuck call's way to its work is short. Each call reads its budget as
	// it begins, and the first has answered before the budget changes.
	if r := e.call(tool, args); r.isError {
		t.Fatal(r.text)
	}
	e.srv.o.CallTimeout = 500 * time.Millisecond
	armed.Store(true)
	r := e.call(tool, args)
	select {
	case <-reached:
	default:
		t.Fatalf("the call answered before its work began: %s", r.text)
	}
	if outwaited.Load() {
		t.Fatalf("the call answered only once its stuck work went on: %s", r.text)
	}
	if want := "[timed_out] Working out these days' values from the local history took longer than a call's 500ms; " +
		"ask for fewer days or fewer accounts."; r.text != want {
		t.Errorf("a call whose work is stuck past its budget answers\n%s\nwant\n%s", r.text, want)
	}
	if b := e.call(tool, args); b.text != "[busy] 1 calls are already running; try again in a moment." {
		t.Errorf("a call while the stuck work runs on is not busy: %.100s", b.text)
	}
	if n := running(); n != 1 {
		t.Errorf("%d calls run while the stuck work runs on, want 1: its call", n)
	}
	release()
	select {
	case e.srv.slots <- struct{}{}:
		<-e.srv.slots
	case <-time.After(20 * time.Second):
		t.Fatal("the work kept its call's slot after it went on")
	}
	if n := running(); n != 0 {
		t.Errorf("%d calls run once the work has stopped, want 0", n)
	}
}

// Each step of get_value_history's work that goes through the days or the
// accounts, the read, the series, the returns and the rows, stops once the
// call's context ends, so that the work begins no later step: a call whose
// context ends as a step begins answers timed_out, and its work gives the
// call's slot back without beginning another. Unended, a call goes through
// every step, the page last.
func TestValueHistoryStopsAtEachStep(t *testing.T) {
	t.Parallel()
	stopsAtEachStep(t, "get_value_history", `{"accounts":["A1"],"from":"2026-10-26","to":"2026-11-10"}`,
		[]string{"read", "series", "returns", "rows", "page"})
}

// stopsAtEachStep checks of tool, called with args, whose work goes through
// steps, what TestValueHistoryStopsAtEachStep says of get_value_history.
func stopsAtEachStep(t *testing.T, tool, args string, steps []string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	var at string
	var end context.CancelFunc
	e := newEnv(t, withValuesStore(fullValues), withOptions(func(o *Options) {
		o.MaxCalls = 1
		o.onValueStep = func(step string) {
			mu.Lock()
			defer mu.Unlock()
			seen = append(seen, step)
			if step == at {
				end()
			}
		}
	}))
	// endAt makes the next call's context end as step begins, none when it
	// is "", and returns the context.
	endAt := func(step string) context.Context {
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		mu.Lock()
		defer mu.Unlock()
		seen, at, end = nil, step, cancel
		return ctx
	}
	// gone returns the steps that the call's work began, once it has
	// stopped and given back the call's slot.
	gone := func() []string {
		select {
		case e.srv.slots <- struct{}{}:
			<-e.srv.slots
		case <-time.After(20 * time.Second):
			t.Fatal("the work kept its call's slot")
		}
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(seen)
	}
	call := e.srv.runners[tool]
	if _, te := call(endAt(""), json.RawMessage(args)); te != nil {
		t.Fatal(te)
	}
	if got := gone(); !slices.Equal(got, steps) {
		t.Errorf("a call goes through the steps %v, want %v", got, steps)
	}
	for i, step := range steps[:len(steps)-1] {
		_, te := call(endAt(step), json.RawMessage(args))
		if te == nil || te.code != codeTimedOut {
			t.Errorf("a call whose context ends as %s begins answers %v, want timed_out", step, te)
		}
		if got := gone(); !slices.Equal(got, steps[:i+1]) {
			t.Errorf("the work of a call whose context ends as %s begins goes through %v, want %v", step, got, steps[:i+1])
		}
	}
}

// valueCutsCap is the cap of TestValueHistoryCuts' answers, a quarter of
// the server's, so that its shapes, and the work of cutting them, are a
// quarter of what they would be over the server's.
const valueCutsCap = 6000

// valueCutsIn is value_cuts' arguments.
type valueCutsIn struct {
	Shape string `json:"shape"`
}

// withValueCuts registers value_cuts, a tool of the tests' that answers
// get_value_history's answer of the shape that its argument names, over
// valueCutsCap: one gap of 750 runs; two gaps, the second of 750 runs; 8
// gaps of 50 runs each; an account's summary of 100 refusals, or of two,
// the second of 1,000 refs; or a day's account of 150 holdings, of 750
// notes, or of Schwab's figure of 1,000 window_refs.
func withValueCuts() envOption {
	return withTools(func(s *Server) {
		rules := map[string]argRule{"shape": {
			desc: "The answer's shape: one_gap, two_gaps, many_gaps, refusals, refusal_refs, holdings, notes or window_refs.",
		}}
		testTool(s, "value_cuts", rules, func(_ context.Context, _ *call, in valueCutsIn) (getValueHistoryOut, error) {
			out := getValueHistoryOut{
				envelope: envelope{Source: sourceStore}, page: page{Complete: true}, Rules: valuation.Version, From: "2026-01-01",
				To: "2026-01-01", Every: "day", Accounts: []valueAccount{}, Rows: []valueRow{}, Gaps: []valueGap{},
			}
			gap := func(runs int) valueGap {
				g := valueGap{
					Code: "no_candle", Account: "...135", StoreRef: "A1", Instruments: []Ident{"VTI"}, Runs: []span{}, Days: runs,
					Refs: []Ident{"P1"}, Text: "P1 served no candle of VTI", Fix: "schwabtx prices -symbols VTI",
				}
				for i := range runs {
					d := Date(addDays("2000-01-03", 2*i))
					g.Runs = append(g.Runs, span{From: d, To: d})
				}
				return g
			}
			end := valueEnd{Day: "2026-01-01", Mark: "missing"}
			none := valueReturn{Start: end, End: end, Refused: []valueRefusal{}, Notes: []valueNote{}}
			refusal := func(refs int) valueRefusal {
				r := valueRefusal{Code: "flow_unvalued", Instruments: []Ident{}, Refs: []Ident{}, Text: "A1: a flow has no value", Fix: "none yet"}
				for i := range refs {
					r.Refs = append(r.Refs, Ident(fmt.Sprintf("T%d", i)))
				}
				return r
			}
			detail := &valueDetail{Notes: []Ident{}, Holdings: []valueHolding{}}
			row := valueRow{
				Day: "2026-01-01", Total: valueTotal{Mark: "missing", Reasons: []Ident{}, MissingAccounts: []Ident{}},
				Accounts: []valueCell{{Account: "...135", StoreRef: "A1", Mark: "missing", Reasons: []Ident{}, Detail: detail}},
			}
			switch in.Shape {
			case "one_gap":
				out.Gaps = []valueGap{gap(750)}
			case "two_gaps":
				out.Gaps = []valueGap{gap(2), gap(750)}
			case "many_gaps":
				for range 8 {
					out.Gaps = append(out.Gaps, gap(50))
				}
			case "refusals", "refusal_refs":
				r := none
				r.Refused = []valueRefusal{refusal(2), refusal(1000)}
				if in.Shape == "refusals" {
					r.Refused = nil
					for range 100 {
						r.Refused = append(r.Refused, refusal(1))
					}
				}
				out.Summary = &valueSummary{Accounts: []accountReturn{{Account: "...135", StoreRef: "A1", valueReturn: r}}, Total: none}
			case "holdings":
				for i := range 150 {
					detail.Holdings = append(detail.Holdings, valueHolding{Instrument: Ident(fmt.Sprintf("X%04d", i)), Kind: "stock"})
				}
				out.Rows = []valueRow{row}
			case "notes":
				for i := range 750 {
					detail.Notes = append(detail.Notes, Ident(fmt.Sprintf("n%04d", i)))
				}
				out.Rows = []valueRow{row}
			case "window_refs":
				detail.Schwab = &valueSchwab{Snapshot: "S1", FetchedAt: "2026-01-01T16:05:00-05:00", WindowRefs: refusal(1000).Refs}
				out.Rows = []valueRow{row}
			}
			return out, nil
		})
	})
}

// get_value_history's answer over the cap is cut where its bytes are: a
// list whose items hold lists is measured by its items alone, so that a
// gap's runs, a summary's refusals, a refusal's refs, and a day's
// holdings, notes and Schwab's window_refs are cut before the list that
// holds them, and a gap of few runs beside one of many, or a refusal of
// few refs beside one of many, keeps all of its own. Each list that cut
// names is one that the answer holds, of the items that it shows: when a
// list is cut after a list in one of its items was, and that item is
// dropped, so is its record.
func TestValueHistoryCuts(t *testing.T) {
	t.Parallel()
	e := newEnv(t, withoutStore(), withValueCuts(), withOptions(func(o *Options) { o.PageBytes, o.MaxBytes = valueCutsCap-1000, valueCutsCap }))
	for shape, want := range map[string][]string{
		"one_gap":      {"gaps.0.runs"},
		"two_gaps":     {"gaps.1.runs"},
		"many_gaps":    nil,
		"refusals":     {"summary.accounts.0.refused"},
		"refusal_refs": {"summary.accounts.0.refused.1.refs"},
		"holdings":     {"rows.0.accounts.0.detail.holdings"},
		"notes":        {"rows.0.accounts.0.detail.notes"},
		"window_refs":  {"rows.0.accounts.0.detail.schwab.window_refs"},
	} {
		r := e.call("value_cuts", map[string]string{"shape": shape})
		if r.isError {
			t.Fatalf("%s: %.300s", shape, r.text)
		}
		var paths []string
		for _, x := range listOf(r.value, "cut") {
			cl, _ := x.(map[string]any)
			path := fmt.Sprint(cl["path"])
			paths = append(paths, path)
			if got, ok := listAt(r.value, path); !ok || float64(len(got)) != cl["shown"] {
				t.Errorf("%s: cut names %s, %v shown, which the answer does not hold as such", shape, path, cl["shown"])
			}
		}
		switch {
		case want != nil && !slices.Equal(paths, want):
			t.Errorf("%s: cut %v, want %v", shape, paths, want)
		case want == nil && (!slices.Contains(paths, "gaps") || !slices.ContainsFunc(paths, func(p string) bool { return strings.HasSuffix(p, ".runs") })):
			t.Errorf("%s: cut %v, want the gaps and some of their runs", shape, paths)
		}
		if shape == "two_gaps" {
			if g, _ := listOf(r.value, "gaps")[0].(map[string]any); len(listOf(g, "runs")) != 2 {
				t.Errorf("the gap of two runs shows %d", len(listOf(g, "runs")))
			}
		}
		if shape == "refusal_refs" {
			if refs, _ := listAt(r.value, "summary.accounts.0.refused.0.refs"); len(refs) != 2 {
				t.Errorf("the refusal of two refs shows %d", len(refs))
			}
		}
	}
}

// listAt returns the list that path, as cut names it, names in v, and
// whether there is one.
func listAt(v any, path string) ([]any, bool) {
	for part := range strings.SplitSeq(path, ".") {
		switch x := v.(type) {
		case map[string]any:
			v = x[part]
		case []any:
			i, err := strconv.Atoi(part)
			if err != nil || i >= len(x) {
				return nil, false
			}
			v = x[i]
		default:
			return nil, false
		}
	}
	l, ok := v.([]any)
	return l, ok
}
