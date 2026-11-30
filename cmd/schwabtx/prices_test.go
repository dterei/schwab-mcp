package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/history/schwabfile"
	"github.com/dterei/schwab-mcp/internal/nyse"
	"github.com/dterei/schwab-mcp/internal/nytime"
	"github.com/dterei/schwab-mcp/internal/schwab"
	"github.com/dterei/schwab-mcp/internal/schwab/schwabtest"
)

// pricesStore fills the store with what TestPrices asks prices for: a
// snapshot of the account with the given number, taken on the evening of
// 2026-10-07, that holds AAPL, the fund SWPPX, an option, a bond and a
// stock known only by its CUSIP; and the account's History export of
// September 2026, which buys XYZ, buys VBR and sells it, buys the option,
// and moves in shares of a security named by 8 digits.
func pricesStore(t *testing.T, number string) {
	t.Helper()
	dir := t.TempDir()
	var positions []string
	for _, p := range [][4]string{
		{"EQUITY", "AAPL", "10", "2300"},
		{"MUTUAL_FUND", "SWPPX", "5", "75"},
		{"OPTION", "XYZ   261016C00050000", "1", "200"},
		{"FIXED_INCOME", "912810RZ3", "1000", "990"},
		{"EQUITY", "00507V109", "3", "30"},
	} {
		positions = append(positions, fmt.Sprintf(`{"longQuantity":%s,"shortQuantity":0,"instrument":{"assetType":%q,"symbol":%q},"marketValue":%s}`,
			p[2], p[0], p[1], p[3]))
	}
	raw := fmt.Sprintf(`{"securitiesAccount":{"type":"MARGIN","accountNumber":%q,"positions":[%s],`+
		`"currentBalances":{"cashBalance":100.0,"liquidationValue":3695.0}},"aggregatedBalance":{"liquidationValue":3695.0}}`,
		number, strings.Join(positions, ","))
	line, err := schwabfile.SnapshotLine(time.Date(2026, 10, 8, 1, 5, 0, 0, time.UTC), []json.RawMessage{json.RawMessage(raw)})
	if err != nil {
		t.Fatal(err)
	}
	mustRun(t, "import", writeFile(t, dir, "snapshots.jsonl", string(line)),
		writeFile(t, dir, "Individual_XXX"+number[len(number)-3:]+"_Transactions_20261001-120000.csv", historyCSV(
			historyRow{"09/15/2026", "Sell", "VBR", "VANGUARD SMALL-CAP VALUE ETF", "5", "$210.00", "", "$1,050.00"},
			historyRow{"09/10/2026", "Buy to Open", "XYZ 10/16/2026 50.00 C", "CALL XYZ CORP $50 EXP 10/16/26", "1", "$2.00", "$0.66", "-$200.66"},
			historyRow{"09/08/2026", "Security Transfer", "87654321", "SOMETHING", "1", "", "", ""},
			historyRow{"09/03/2026", "Buy", "VBR", "VANGUARD SMALL-CAP VALUE ETF", "5", "$200.00", "", "-$1,000.00"},
			historyRow{"09/02/2026", "Buy", "XYZ", "XYZ CORP", "10", "$100.00", "", "-$1,000.00"},
			historyRow{"09/01/2026", "MoneyLink Transfer", "", "Tfr BANK", "", "", "", "$10,000.00"})))
}

// dailyBars returns a bar of each NYSE session from from to 2026-10-07,
// the last before testNow, closing at what closeOf gives of its day.
func dailyBars(t *testing.T, from nytime.Date, closeOf func(nytime.Date) float64) []schwabtest.DailyBar {
	t.Helper()
	sessions, err := nyse.Between(from, "2026-10-07")
	if err != nil {
		t.Fatal(err)
	}
	var bars []schwabtest.DailyBar
	for _, s := range sessions {
		c := closeOf(s.Date)
		bars = append(bars, schwabtest.DailyBar{Day: s.Date, Open: c, High: c + 1, Low: c - 1, Close: c, Volume: 1000})
	}
	return bars
}

// schwabtx prices asks, in one request each, for each ticker that the
// store's rows and positions name, and for those that -symbols names, from
// 10 days before the store's earliest needed day to now, and sends nothing
// but tickers: no option, no CUSIP, no bond and no symbol of 8 digits;
// -dry-run logs in to nothing and asks nothing. A fund that Schwab refuses
// is recorded refused, and the run still exits 0. A second run asks only
// what may still be held, and says why it leaves out the rest; bars
// replaced between runs give the split that Schwab applied. A 429 is tried
// again; a 503 is recorded, and the run goes on, prints its JSON and exits
// non-zero; Schwab's 401 stops the run with what to do about the Market
// Data product, and records nothing. No output, an error that echoes a
// flag's value included, holds the account's number.
func TestPrices(t *testing.T) {
	f, _ := setup(t)
	f.SetNow(func() time.Time { return timeNow() })
	store := newStoreFile(t)
	const number = "61803398"
	pricesStore(t, number)
	var outputs []string
	prices := func(args ...string) (string, error) {
		t.Helper()
		stdout, stderr, err := runTx(t, append([]string{"prices"}, args...)...)
		outputs = append(outputs, stdout+stderr+fmt.Sprint(err))
		return stdout, err
	}
	// asked returns the symbol of each request of price history from the
	// nth on.
	asked := func(n int) []string {
		var out []string
		for _, q := range f.queries(schwabtest.PriceHistoryRoute)[n:] {
			out = append(out, q.Get("symbol"))
		}
		return out
	}
	// reads returns how many reads of price history the store holds, read
	// as another program would, which costs less than a command.
	reads := func() int {
		t.Helper()
		db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(store)+"?mode=ro")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var n int
		if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM price_read").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	flat := func(c float64) func(nytime.Date) float64 { return func(nytime.Date) float64 { return c } }
	f.SetDailyBars("AAPL", dailyBars(t, "2026-08-24", flat(230))...)
	f.SetDailyBars("VBR", dailyBars(t, "2026-08-24", flat(200))...)
	// XYZ split 2 for 1 on 2026-09-21, which Schwab has not applied yet.
	f.SetDailyBars("XYZ", dailyBars(t, "2026-08-24", func(d nytime.Date) float64 {
		if d < "2026-09-21" {
			return 100
		}
		return 50
	})...)
	f.SetPriceHistoryAnswer(schwabtest.UnknownSymbol, schwabtest.HistoryBadRequest)
	sessions := strconv.Itoa(len(dailyBars(t, "2026-08-24", flat(1))))
	notAsked := "not asked: 1 option, 1 bond, 1 security known only by its CUSIP, 1 security of another kind (no price history at Schwab)\n"

	// Before any login, a dry run says what it would ask, and asks nothing.
	out, err := prices("-dry-run")
	if want := "AAPL   would ask 2026-08-22 to 2026-10-08: not read yet\n" +
		"SWPPX  would ask 2026-08-22 to 2026-10-08: not read yet\n" +
		"VBR    would ask 2026-08-22 to 2026-10-08: not read yet\n" +
		"XYZ    would ask 2026-08-22 to 2026-10-08: not read yet\n" +
		notAsked + "would ask for 4 symbols; nothing was asked (-dry-run)\n"; err != nil || out != want {
		t.Errorf("prices -dry-run: %v\n%s\nwant\n%s", err, out, want)
	}
	if n := f.APICalls(); n != 0 {
		t.Errorf("a dry run made %d requests", n)
	}
	if _, err := os.Stat(os.Getenv("SCHWAB_TOKEN_FILE")); err == nil {
		t.Error("a dry run made a token file")
	}

	// The first run asks for each ticker once, from 2026-08-22, ten days
	// before the first counted row's day, at the start of the day in New
	// York, to now.
	doLogin(t)
	out, err = prices()
	if want := "AAPL   2026-08-24 to 2026-10-07: " + sessions + " kept, " + sessions + " new\n" +
		"SWPPX  no price history at Schwab (P2, HTTP 400): priced only where a snapshot stands\n" +
		"VBR    2026-08-24 to 2026-10-07: " + sessions + " kept, " + sessions + " new\n" +
		"XYZ    2026-08-24 to 2026-10-07: " + sessions + " kept, " + sessions + " new\n" + notAsked; err != nil || out != want {
		t.Errorf("the first run: %v\n%s\nwant\n%s", err, out, want)
	}
	start := time.Date(2026, 8, 22, 0, 0, 0, 0, nytime.NewYork()).UnixMilli()
	for i, q := range f.queries(schwabtest.PriceHistoryRoute) {
		if q.Get("symbol") != []string{"AAPL", "SWPPX", "VBR", "XYZ"}[i] || q.Get("startDate") != strconv.FormatInt(start, 10) ||
			q.Get("endDate") != strconv.FormatInt(testNow.UnixMilli(), 10) || q.Get("frequencyType") != "daily" {
			t.Errorf("request %d of the first run: %v", i, q)
		}
	}

	// The next morning, AAPL is held and XYZ's rows hold 10 shares; VBR,
	// sold, and SWPPX, refused, are not asked.
	timeNow = func() time.Time { return testNow.Add(24 * time.Hour) }
	n := len(asked(0))
	out, err = prices()
	if want := "AAPL   2026-08-24 to 2026-10-07: " + sessions + " kept, " + sessions + " the same\n" +
		"XYZ    2026-08-24 to 2026-10-07: " + sessions + " kept, " + sessions + " the same\n" +
		"SWPPX  not asked: refused at P2 (HTTP 400); asked again when a new row or snapshot names it\n" +
		"VBR    not asked: not held since P3 (2026-10-08)\n" + notAsked; err != nil || out != want {
		t.Errorf("the second run: %v\n%s\nwant\n%s", err, out, want)
	}
	if got := asked(n); !slices.Equal(got, []string{"AAPL", "XYZ"}) {
		t.Errorf("the second run asked for %q", got)
	}

	// By the morning after, Schwab has applied XYZ's split to its past
	// prices. -symbols asks for benchmarks too, in either case; the first
	// request, for $SPX, gets a 429 and is tried again.
	timeNow = func() time.Time { return testNow.Add(48 * time.Hour) }
	f.SetDailyBars("XYZ", dailyBars(t, "2026-08-24", flat(50))...)
	f.SetDailyBars("SPY", dailyBars(t, "2026-08-24", flat(600))...)
	f.SetDailyBars("$SPX", dailyBars(t, "2026-08-24", flat(6000))...)
	f.Queue(schwabtest.PriceHistoryRoute, schwabtest.TooMany)
	n = len(asked(0))
	out, err = prices("-symbols", "SPY,$spx")
	if want := "$SPX   2026-08-24 to 2026-10-07: " + sessions + " kept, " + sessions + " new\n" +
		"AAPL   2026-08-24 to 2026-10-07: " + sessions + " kept, " + sessions + " the same\n" +
		"SPY    2026-08-24 to 2026-10-07: " + sessions + " kept, " + sessions + " new\n" +
		"XYZ    2026-08-24 to 2026-10-07: " + sessions + " kept, 19 changed, " + strconv.Itoa(len(dailyBars(t, "2026-09-21", flat(1)))) + " the same\n" +
		"       closes before 2026-09-21 by 1/2, a 2-for-1 split Schwab applied between P6 (2026-10-09) and P10 (2026-10-10)\n" +
		"SWPPX  not asked: refused at P2 (HTTP 400); asked again when a new row or snapshot names it\n" +
		"VBR    not asked: not held since P3 (2026-10-08)\n" + notAsked; err != nil || out != want {
		t.Errorf("prices -symbols SPY,$spx after XYZ's split: %v\n%s\nwant\n%s", err, out, want)
	}
	if got := asked(n); !slices.Equal(got, []string{"$SPX", "$SPX", "AAPL", "SPY", "XYZ"}) {
		t.Errorf("prices -symbols SPY,$spx asked for %q", got)
	}

	// A 503 on every try fails AAPL's read, which is recorded; XYZ is read
	// after it, and the run prints its JSON and fails.
	f.Queue(schwabtest.PriceHistoryRoute, schwabtest.Unavailable, schwabtest.Unavailable, schwabtest.Unavailable, schwabtest.Unavailable)
	out, err = prices("-json")
	if err == nil || !strings.Contains(err.Error(), "the price history of 1 symbol could not be read (AAPL)") {
		t.Errorf("a run whose read of AAPL failed: %v", err)
	}
	var j struct {
		DryRun bool `json:"dry_run"`
		Asked  []struct {
			Symbol string `json:"symbol"`
			Why    string `json:"why"`
			Read   struct {
				Ref        string `json:"ref"`
				Outcome    string `json:"outcome"`
				HTTPStatus int    `json:"http_status"`
				Same       int    `json:"same"`
				Basis      string `json:"basis"`
			} `json:"read"`
		} `json:"asked"`
		NotAsked []struct {
			Symbol string `json:"symbol"`
		} `json:"not_asked"`
		Unpriced []struct {
			Kind  string `json:"kind"`
			Count int    `json:"count"`
		} `json:"unpriced"`
	}
	if err := json.Unmarshal([]byte(out), &j); err != nil {
		t.Fatalf("prices -json: %v\n%s", err, out)
	}
	if j.DryRun || len(j.Asked) != 2 || j.Asked[0].Read.Ref != "P11" || j.Asked[0].Read.Outcome != "failed" || j.Asked[0].Read.HTTPStatus != 503 ||
		j.Asked[1].Symbol != "XYZ" || j.Asked[1].Read.Outcome != "answered" || j.Asked[1].Read.Same != len(dailyBars(t, "2026-08-24", flat(1))) ||
		j.Asked[1].Read.Basis != "P10" || j.Asked[1].Why != "its counted rows in A1 net to 10 shares" || len(j.NotAsked) != 4 || len(j.Unpriced) != 4 {
		t.Errorf("prices -json:\n%s", out)
	}

	// Schwab's 401 stops the run at once, and records nothing.
	n, before := len(asked(0)), reads()
	f.Override(schwabtest.PriceHistoryRoute, schwabtest.NotAuthorized)
	if out, err = prices(); err == nil || !strings.Contains(err.Error(), "HTTP 401 from Schwab") ||
		!strings.Contains(err.Error(), "add the Market Data Production product to it on developer.schwab.com") || out != "" {
		t.Errorf("a run that Schwab answers 401: %v\n%s", err, out)
	}
	f.Override(schwabtest.PriceHistoryRoute, nil)
	if got, after := asked(n), reads(); len(got) == 0 || slices.ContainsFunc(got, func(s string) bool { return s != "AAPL" }) || after != before {
		t.Errorf("a run that Schwab answered 401 asked for %q, and the store went from %d reads to %d", got, before, after)
	}

	for _, q := range f.queries(schwabtest.PriceHistoryRoute) {
		if !slices.Contains([]string{"AAPL", "SWPPX", "VBR", "XYZ", "SPY", "$SPX"}, q.Get("symbol")) {
			t.Errorf("a request asked for %q", q.Get("symbol"))
		}
	}
	for _, args := range [][]string{{"-symbols", "SPY," + number}, {"-from", "1999-12-31"}, {"-from", "6180-3398"}} {
		if _, err := prices(args...); err == nil {
			t.Errorf("prices %q was taken", args)
		}
	}
	if !strings.Contains(outputs[len(outputs)-3], `-symbols: "...398" is neither a ticker nor a $ index`) {
		t.Errorf("prices -symbols with an account's number: %s", outputs[len(outputs)-3])
	}
	for _, o := range outputs {
		if strings.Contains(o, number) {
			t.Errorf("an output holds %s:\n%s", number, o)
		}
	}
}

// A symbol's line says that Schwab has no price history of it, with the
// status of its refusal or that its answer was empty; that its read
// failed, with the error masked and what to do; or the days kept and how
// they compare, with only the counts that are not 0, and a line for each
// way its closes changed: a split as its ratio, a factor like a
// dividend's, and a revision with a factor or of some days.
func TestWritePriceResult(t *testing.T) {
	ny := nytime.NewYork()
	want := history.PriceWant{Symbol: "XYZ", First: "2026-01-02", Basis: "P1", BasisAt: time.Date(2026, 11, 6, 18, 0, 0, 0, ny)}
	answered := time.Date(2026, 11, 9, 7, 0, 0, 0, ny)
	for _, tc := range []struct {
		name string
		r    priceResult
		want string
	}{
		{
			"refused",
			priceResult{err: &schwab.Error{Status: 404}, rec: history.PricesRecorded{Ref: "P2"}},
			"XYZ  no price history at Schwab (P2, HTTP 404): priced only where a snapshot stands\n",
		},
		{
			"empty",
			priceResult{empty: true, rec: history.PricesRecorded{Ref: "P2"}},
			"XYZ  Schwab served no price history (P2, empty): priced only where a snapshot stands\n",
		},
		{
			"rate limited",
			priceResult{err: fmt.Errorf("GET: %w", &schwab.Error{Status: 429, Tries: 4, Message: "too many 61803398"}), rec: history.PricesRecorded{Ref: "P2"}},
			"XYZ  failed (P2): GET: HTTP 429 from Schwab after 4 tries: too many ...398; Schwab is limiting requests from your app key, " +
				"counting every program that uses it; wait a minute and try again\n",
		},
		{
			"counts",
			priceResult{rec: history.PricesRecorded{
				Ref: "P2", New: 1, Same: 2_499, Absent: 1, Unclosed: 1, Provisional: 1, First: "2016-01-04", Last: "2026-11-06",
			}},
			"XYZ  2016-01-04 to 2026-11-06: 2,500 kept, 1 new, 2,499 the same, 1 left out, 1 of a session still open, not kept, " +
				"1 provisional (the evening's candle; run again after 06:00 New York)\n",
		},
		{
			"adjustments",
			priceResult{rec: history.PricesRecorded{
				Ref: "P2", Same: 2, Changed: 9, First: "2026-01-02", Last: "2026-01-14", Adjustments: []history.PriceAdjustment{
					{Kind: "split", Before: "2026-01-08", Factor: 1.5, P: 2, Q: 3, Days: 4},
					{Kind: "dividend", Factor: 0.98765, Days: 3},
					{Kind: "revision", Before: "2026-01-12", Factor: 1.25, Days: 1},
					{Kind: "revision", Before: "2026-01-14", Days: 1},
				},
			}},
			"XYZ  2026-01-02 to 2026-01-14: 11 kept, 9 changed, 2 the same\n" +
				"     closes before 2026-01-08 by 3/2, a 2-for-3 split Schwab applied between P1 (2026-11-06) and P2 (2026-11-09)\n" +
				"     every close by 0.98765, as for a dividend, which Schwab is not known to adjust for, between P1 (2026-11-06) and P2 (2026-11-09)\n" +
				"     closes before 2026-01-12 by 1.25, a revision between P1 (2026-11-06) and P2 (2026-11-09)\n" +
				"     1 close revised between P1 (2026-11-06) and P2 (2026-11-09), the last of them before 2026-01-14\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.r.want, tc.r.answered = want, answered
			var b strings.Builder
			writePriceResult(&b, tc.r, 5)
			if b.String() != tc.want {
				t.Errorf("got\n%s\nwant\n%s", b.String(), tc.want)
			}
		})
	}
}

// A request that failed stops the run when the run was cancelled, when the
// login failed, saying what to do, and on Schwab's own 401, which names
// the Market Data product; any other failure, a 401 that a failed login
// wraps aside, lets the run go on.
func TestStopPrices(t *testing.T) {
	unauthorized := &schwab.Error{Status: 401, Message: "Client not authorized"}
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"Schwab's 401", fmt.Errorf("GET /marketdata/v1/pricehistory: %w", unauthorized), "add the Market Data Production product"},
		{"a lapsed login", fmt.Errorf("%w, after the request got: %w", schwab.ErrLoginExpired, unauthorized), "run `schwabtx login` again"},
		{"no login", schwab.ErrNotLoggedIn, "run `schwabtx login` first"},
		{"a 503", &schwab.Error{Status: 503}, ""},
		{"a 400", &schwab.Error{Status: 400}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := stopPrices(t.Context(), tc.err)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Errorf("stopPrices: %v, want %q", err, tc.want)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := stopPrices(ctx, &schwab.Error{Status: 503}); !errors.Is(err, context.Canceled) {
		t.Errorf("stopPrices of a cancelled run: %v", err)
	}
}
