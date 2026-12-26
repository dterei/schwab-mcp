package mcpserver

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/nytime"
	"github.com/dterei/schwab-mcp/internal/schwab/schwabtest"
)

// get_market_hours' tests join the shared ones.
var _ = addToolCases(hoursCases...) && addLeaks(hoursPlantings, hoursLeakCalls...) && addSizeCases(hoursSizeCases...)

// daysOf returns the dates of r, get_market_hours' answer, and each date's
// products, as "market/product", "-" for a null product.
func daysOf(r result) ([]string, map[string][]map[string]any) {
	var dates []string
	products := map[string][]map[string]any{}
	ds, _ := r.value["days"].([]any)
	for _, d := range ds {
		m, _ := d.(map[string]any)
		date := fmt.Sprint(m["date"])
		dates = append(dates, date)
		ps, _ := m["products"].([]any)
		for _, p := range ps {
			pm, _ := p.(map[string]any)
			products[date] = append(products[date], pm)
		}
	}
	return dates, products
}

// productsOf returns the products of a date of r as "market/product".
func productsOf(r result, date string) []string {
	_, products := daysOf(r)
	var out []string
	for _, p := range products[date] {
		product := "-"
		if s, ok := p["product"].(string); ok {
			product = s
		}
		out = append(out, fmt.Sprint(p["market"])+"/"+product)
	}
	return out
}

// productOf returns the row of market's product on date in r.
func productOf(r result, date, market, product string) map[string]any {
	_, products := daysOf(r)
	for _, p := range products[date] {
		if p["market"] == market && p["product"] == product {
			return p
		}
	}
	return nil
}

// spanOf returns the one interval of a session of p, as "start end".
func spanOf(p map[string]any, session string) string {
	ivs, _ := p[session].([]any)
	if len(ivs) != 1 {
		return fmt.Sprint(len(ivs), " intervals")
	}
	iv, _ := ivs[0].(map[string]any)
	return fmt.Sprint(iv["start"], " ", iv["end"])
}

// hoursAnswer returns a handler that answers market hours with body,
// whatever the date asked.
func hoursAnswer(body string) http.HandlerFunc {
	return schwabtest.Answer(http.StatusOK, body, "Content-Type", "application/json")
}

// hoursCases are get_market_hours' cases of TestToolsEmptyAndFull.
var hoursCases = []toolCase{
	{tool: "get_market_hours", name: "empty", args: `{"from":"2026-11-14","to":"2026-11-15"}`, check: func(t *testing.T, e *env, r result) {
		dates, _ := daysOf(r)
		if !slices.Equal(dates, []string{"2026-11-14", "2026-11-15"}) || len(r.warnings()) != 0 || r.value["next_cursor"] != nil {
			t.Fatalf("a weekend: %s", r.text)
		}
		for _, d := range dates {
			if got := productsOf(r, d); !slices.Equal(got, []string{"equity/equity", "option/option"}) {
				t.Errorf("%s: products %q", d, got)
			}
			if p := productOf(r, d, "equity", "equity"); p["has_session"] != false || p["now"] != nil || spanOf(p, "regular") != "0 intervals" {
				t.Errorf("%s: %v", d, p)
			}
		}
		if q := lastQuery(t, e, schwabtest.MarketsRoute); q.Encode() != "date=2026-11-15&markets=equity%2Coption" {
			t.Errorf("asked %s", q.Encode())
		}
		if n := asked(e, schwabtest.MarketsRoute); n != 2 {
			t.Errorf("asked Schwab %d times, want once for each date", n)
		}
	}},
	{
		tool: "get_market_hours", name: "full",
		args: `{"markets":["equity","option","bond","future","forex"],"from":"2026-11-13","to":"2026-11-16","detail":"full"}`,
		check: func(t *testing.T, _ *env, r result) {
			dates, _ := daysOf(r)
			if !slices.Equal(dates, []string{"2026-11-13", "2026-11-14", "2026-11-15", "2026-11-16"}) || len(r.warnings()) != 0 {
				t.Fatalf("four dates: %s", r.text)
			}
			if fmt.Sprint(r.value["markets"]) != "[equity option bond future forex]" {
				t.Errorf("markets %v, in the order asked", r.value["markets"])
			}
			if got := productsOf(r, "2026-11-13"); !slices.Equal(got, []string{
				"equity/EQ", "option/EQO", "option/IND", "bond/bond", "future/future", "forex/forex",
			}) {
				t.Errorf("Friday's products %q", got)
			}
			// At 16:40 on Friday, equity is in its post-market, and options'
			// sessions are over.
			eq, eqo, ind := productOf(r, "2026-11-13", "equity", "EQ"), productOf(r, "2026-11-13", "option", "EQO"),
				productOf(r, "2026-11-13", "option", "IND")
			if eq["now"] != "post_market" || eqo["now"] != "closed" || ind["now"] != "closed" || productOf(r, "2026-11-16", "equity", "EQ")["now"] != nil {
				t.Errorf("now: %v, %v, %v", eq["now"], eqo["now"], ind["now"])
			}
			if s := spanOf(eq, "pre_market"); s != "2026-11-13T07:00:00-05:00 2026-11-13T09:30:00-05:00" {
				t.Errorf("EQ's pre-market %s", s)
			}
			if s := spanOf(ind, "regular"); s != "2026-11-13T09:30:00-05:00 2026-11-13T16:15:00-05:00" {
				t.Errorf("IND's regular session %s", s)
			}
			if d, _ := eqo["detail"].(map[string]any); d == nil || d["product_name"] != "equity option" || d["market_type"] != "OPTION" {
				t.Errorf("EQO's detail: %v", eqo["detail"])
			}
			ds, _ := r.value["days"].([]any)
			if n, _ := ds[0].(map[string]any)["nyse"].(map[string]any); n["open"] != true || n["close"] != "2026-11-13T16:00:00-05:00" {
				t.Errorf("the NYSE's Friday: %v", n)
			}
			if n, _ := ds[1].(map[string]any)["nyse"].(map[string]any); n["open"] != false || n["close"] != nil {
				t.Errorf("the NYSE's Saturday: %v", n)
			}
		},
	},
	{
		tool: "get_market_hours", name: "early_close", args: `{"markets":["equity","equity"],"from":"2026-11-25","to":"2026-11-27"}`,
		check: func(t *testing.T, _ *env, r result) {
			if fmt.Sprint(r.value["markets"]) != "[equity]" {
				t.Errorf("markets %v, want each once", r.value["markets"])
			}
			if got := productsOf(r, "2026-11-26"); !slices.Equal(got, []string{"equity/equity"}) {
				t.Errorf("Thanksgiving: %q", got)
			}
			eq := productOf(r, "2026-11-27", "equity", "EQ")
			if spanOf(eq, "regular") != "2026-11-27T09:30:00-05:00 2026-11-27T13:00:00-05:00" ||
				spanOf(eq, "post_market") != "2026-11-27T13:00:00-05:00 2026-11-27T17:00:00-05:00" || len(r.warnings()) != 0 {
				t.Errorf("the early close: %v, %v", eq, r.warnings())
			}
		},
	},
	{
		tool: "get_market_hours", name: "calendar_differs", args: `{"from":"2027-01-01"}`,
		opts: []envOption{withFake(func(f *schwabtest.Server) {
			// New Year's Day of 2027 answered open with a full session, as
			// Schwab answered each of 2027's holidays in October 2026.
			f.Override(schwabtest.MarketsRoute, func(w http.ResponseWriter, r *http.Request) {
				b, err := schwabtest.MarketHoursBody("2026-12-31", "equity", "option")
				if err != nil {
					panic(err)
				}
				hoursAnswer(strings.ReplaceAll(string(b), "2026-12-31", "2027-01-01"))(w, r)
			})
		})},
		check: func(t *testing.T, _ *env, r result) {
			if !slices.Equal(r.warnings(), []string{"calendar_differs"}) || !strings.Contains(r.text, "on 2027-01-01") {
				t.Errorf("Schwab's 2027 holiday open: %s", r.text)
			}
			ds, _ := r.value["days"].([]any)
			if n, _ := ds[0].(map[string]any)["nyse"].(map[string]any); n["open"] != false || productOf(r, "2027-01-01", "equity", "EQ")["has_session"] != true {
				t.Errorf("the NYSE's holiday, Schwab's session: %s", r.text)
			}
		},
	},
	{tool: "get_market_hours", name: "too_far", args: `{"from":"2027-11-14"}`, check: func(t *testing.T, e *env, r result) {
		if r.code() != "bad_argument" || !strings.Contains(r.text, "2027-11-13") || asked(e, schwabtest.MarketsRoute) != 0 {
			t.Errorf("a date more than a year ahead: %s", r.text)
		}
	}},
}

// get_market_hours refuses what Schwab would, and what it does not take,
// without asking Schwab.
func TestMarketHoursRefuses(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, args := range []string{
		`{"from":"2026-11-05"}`, `{"from":"2026-11-06","to":"2027-11-14"}`, `{"from":"2026-11-20","to":"2026-11-19"}`,
		`{"from":"2026-11-13","to":"2026-12-14"}`, `{"from":"2026-02-30"}`, `{"to":"2026-13-01"}`,
		`{"markets":["stocks"]}`, `{"markets":["EQUITY"]}`, `{"limit":15}`, `{"limit":0}`, `{"detail":"more"}`,
	} {
		if r := e.call("get_market_hours", args); r.code() != "bad_argument" {
			t.Errorf("%s: %s", args, r.text)
		}
	}
	if n := asked(e, schwabtest.MarketsRoute); n != 0 {
		t.Errorf("asked Schwab %d times", n)
	}
	// The window's ends are taken: 7 days back, and a year on, 31 dates.
	for _, args := range []string{`{"from":"2026-11-06"}`, `{"from":"2027-11-13","markets":["forex"]}`, `{"from":"2026-11-06","to":"2026-12-06","limit":1}`} {
		if r := e.call("get_market_hours", args); r.isError {
			t.Errorf("%s: %s", args, r.text)
		}
	}
}

// get_market_hours' today is New York's date, not UTC's: on a Friday
// evening in New York, already Saturday in UTC, the hours asked with no
// date are Friday's, and the window runs from 7 days before Friday to a
// year after it.
func TestMarketHoursTodayIsNewYorks(t *testing.T) {
	t.Parallel()
	friday := time.Date(2026, time.November, 14, 2, 0, 0, 0, time.UTC) // 21:00 on Friday 2026-11-13 in New York
	e := newEnv(t, withOptions(func(o *Options) { o.Now = func() time.Time { return friday } }),
		withFake(func(f *schwabtest.Server) { f.SetNow(func() time.Time { return friday }) }))
	r := e.call("get_market_hours", `{}`)
	if dates, _ := daysOf(r); r.isError || !slices.Equal(dates, []string{"2026-11-13"}) {
		t.Errorf("no date on a Friday evening: %s", r.text)
	}
	for args, ok := range map[string]bool{
		`{"from":"2026-11-05"}`: false, `{"from":"2026-11-06"}`: true,
		`{"from":"2027-11-13","markets":["forex"]}`: true, `{"from":"2027-11-14","markets":["forex"]}`: false,
	} {
		if r := e.call("get_market_hours", args); r.isError == ok {
			t.Errorf("%s on a Friday evening: %s", args, r.text)
		}
	}
}

// Pages hold the dates in turn, each asking Schwab for its own dates
// only; a cursor of other arguments is bad_cursor.
func TestMarketHoursPages(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	args := map[string]any{"from": "2026-11-12", "to": "2026-11-16", "limit": 2}
	var dates []string
	for page := 0; ; page++ {
		r := e.call("get_market_hours", args)
		if r.isError {
			t.Fatal(r.text)
		}
		ds, _ := daysOf(r)
		if len(ds) != 2 && r.value["next_cursor"] != nil || page > 3 {
			t.Fatalf("page %d: %s", page, r.text)
		}
		dates = append(dates, ds...)
		if r.value["next_cursor"] == nil {
			break
		}
		if page == 0 {
			other := e.call("get_market_hours", map[string]any{"from": "2026-11-12", "to": "2026-11-17", "cursor": r.value["next_cursor"]})
			if other.code() != "bad_cursor" {
				t.Errorf("a cursor of other dates: %s", other.text)
			}
		}
		args["cursor"] = r.value["next_cursor"]
	}
	if !slices.Equal(dates, []string{"2026-11-12", "2026-11-13", "2026-11-14", "2026-11-15", "2026-11-16"}) {
		t.Errorf("dates %q", dates)
	}
	if n := asked(e, schwabtest.MarketsRoute); n != 5 {
		t.Errorf("asked Schwab %d times, want once for each date", n)
	}
}

// A page that the call's time cuts short holds the dates asked so far,
// complete false, the warning partial and a cursor from the next date;
// the pages that follow hold the rest, and no date is asked twice.
func TestMarketHoursPartial(t *testing.T) {
	t.Parallel()
	// The fake, and no clock, leaves a call only its reserve: as it is
	// asked for the third date, and for the sixth.
	var c *call
	e := newEnv(t, withFake(func(f *schwabtest.Server) {
		f.OnAPI(func(r *http.Request) {
			if d := r.URL.Query().Get("date"); d == "2026-11-15" || d == "2026-11-18" {
				c.deadline = time.Now().Add(c.reserve())
			}
		})
	}))
	in := getMarketHoursIn{From: "2026-11-13", To: "2026-11-26", Limit: 14}
	var dates []string
	for _, want := range []int{3, 3, 8} {
		c = &call{
			s: e.srv, tool: "get_market_hours", mask: e.srv.mask, accounts: e.srv.accounts, store: e.srv.store,
			now: testNow, budget: time.Minute, deadline: time.Now().Add(time.Minute),
		}
		out, err := getMarketHours(t.Context(), c, in)
		if err != nil {
			t.Fatal(err)
		}
		cut := want != 8
		partial := slices.ContainsFunc(c.warnings, func(w warning) bool { return w.Code == "partial" })
		if len(out.Days) != want || out.Complete == cut || partial != cut || (out.NextCursor != nil) != cut {
			t.Fatalf("a page of %d dates, want %d: complete %v, cursor %v, warnings %v", len(out.Days), want, out.Complete, out.NextCursor, c.warnings)
		}
		for _, d := range out.Days {
			dates = append(dates, string(d.Date))
		}
		if cut {
			in.Cursor = string(*out.NextCursor)
		}
	}
	if dates[13] != "2026-11-26" || !slices.IsSorted(dates) || len(slices.Compact(slices.Clone(dates))) != 14 {
		t.Errorf("the pages hold %q", dates)
	}
	if n := asked(e, schwabtest.MarketsRoute); n != 14 {
		t.Errorf("asked Schwab %d times, want once for each date", n)
	}
}

// A page that its bytes end asks Schwab for one date it does not show,
// and no more, though that date's warning, calendar_differs of a 2027
// holiday that Schwab answers open, takes more room than the page has
// left: the dates before it fit without it, at every page budget.
func TestMarketHoursPageAsksOneMore(t *testing.T) {
	t.Parallel()
	for budget := 2000; budget <= 4000; budget += 100 {
		e := newEnv(t, withOptions(func(o *Options) { o.PageBytes = budget }), withFake(func(f *schwabtest.Server) {
			f.Override(schwabtest.MarketsRoute, func(w http.ResponseWriter, r *http.Request) {
				date, src := r.URL.Query().Get("date"), r.URL.Query().Get("date")
				if date == "2027-01-01" {
					src = "2026-12-31"
				}
				b, err := schwabtest.MarketHoursBody(nytime.Date(src), strings.Split(r.URL.Query().Get("markets"), ",")...)
				if err != nil {
					panic(err)
				}
				hoursAnswer(strings.ReplaceAll(string(b), src, date))(w, r)
			})
		}))
		r := e.call("get_market_hours", `{"from":"2026-12-30","to":"2027-01-01","limit":3}`)
		if r.isError {
			t.Fatal(r.text)
		}
		ds, _ := daysOf(r)
		if n := asked(e, schwabtest.MarketsRoute); len(ds) == 0 || n > len(ds)+1 {
			t.Errorf("a budget of %d bytes: asked Schwab %d times for a page of %q", budget, n, ds)
		}
	}
}

// A date after the page's first that Schwab fails ends the page with the
// dates read, complete false and the warning partial, which names the
// date and the error, and a cursor from that date; the next page asks for
// it again, and no date read is asked for twice. A failure of the page's
// first date fails the call.
func TestMarketHoursFailsLate(t *testing.T) {
	t.Parallel()
	for _, status := range []int{http.StatusTooManyRequests, http.StatusServiceUnavailable, http.StatusBadRequest} {
		var failing atomic.Bool
		failing.Store(true)
		e := newEnv(t, withFake(func(f *schwabtest.Server) {
			f.Override(schwabtest.MarketsRoute, func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				if failing.Load() && q.Get("date") == "2026-11-15" {
					schwabtest.Answer(status, `{"errors":[{"status":"`+strconv.Itoa(status)+`","detail":"Not now."}]}`,
						"Content-Type", "application/json")(w, r)
					return
				}
				b, err := schwabtest.MarketHoursBody(nytime.Date(q.Get("date")), strings.Split(q.Get("markets"), ",")...)
				if err != nil {
					panic(err)
				}
				hoursAnswer(string(b))(w, r)
			})
		}))
		args := map[string]any{"from": "2026-11-13", "to": "2026-11-17", "limit": 5}
		r := e.call("get_market_hours", args)
		dates, _ := daysOf(r)
		if r.isError || r.value["complete"] != false || !slices.Equal(r.warnings(), []string{"partial"}) ||
			!strings.Contains(r.text, "ends before 2026-11-15") || !strings.Contains(r.text, "Not now.") ||
			!slices.Equal(dates, []string{"2026-11-13", "2026-11-14"}) || r.value["next_cursor"] == nil {
			t.Fatalf("%d on the third date: %.800s", status, r.text)
		}
		firstAsked := asked(e, schwabtest.MarketsRoute)
		failing.Store(false)
		args["cursor"] = r.value["next_cursor"]
		r = e.call("get_market_hours", args)
		if dates, _ := daysOf(r); r.isError || !slices.Equal(dates, []string{"2026-11-15", "2026-11-16", "2026-11-17"}) {
			t.Errorf("%d, the next page: %.400s", status, r.text)
		}
		if n := asked(e, schwabtest.MarketsRoute) - firstAsked; n != 3 {
			t.Errorf("%d: the next page asked Schwab %d times, want once for each date not read", status, n)
		}
		failing.Store(true)
		if r := e.call("get_market_hours", args); !r.isError {
			t.Errorf("%d on the page's first date: %.400s", status, r.text)
		}
	}
}

// What Schwab sends otherwise is shown as it is, with warnings: a market
// it did not answer, a record whose figures could not be read, whose
// times are null, and whose codes hold digits; Schwab's refusal of a date
// is bad_argument, and its 401 market_data_not_enabled.
func TestMarketHoursFromSchwab(t *testing.T) {
	t.Parallel()
	e := newEnv(t, withFake(func(f *schwabtest.Server) {
		f.Override(schwabtest.MarketsRoute, hoursAnswer(`{"equity":{"EQ7":{"date":"2026-11-13","marketType":"EQUITY1",`+
			`"product":"EQ7","productName":"equity","isOpen":"yes","sessionHours":{"regularMarket":[{"start":"09:30",`+
			`"end":"2026-11-13T16:00:00-05:00"}],"overnight":[]}}}}`))
	}))
	r := e.call("get_market_hours", `{"detail":"full"}`)
	if r.isError {
		t.Fatal(r.text)
	}
	if w := r.warnings(); !slices.Equal(w, []string{"not_answered", "problems"}) || !strings.Contains(r.text, "no hours of option on 2026-11-13") {
		t.Errorf("warnings %v: %s", w, r.text)
	}
	_, products := daysOf(r)
	p := products["2026-11-13"][0]
	d, _ := p["detail"].(map[string]any)
	if p["product"] != nil || p["has_session"] != nil || p["now"] != nil || spanOf(p, "regular") != "<nil> 2026-11-13T16:00:00-05:00" ||
		d["market_type"] != nil || len(d["problems"].([]any)) != 3 {
		t.Errorf("the record: %v", p)
	}

	e2 := newEnv(t, withFake(func(f *schwabtest.Server) {
		f.Override(schwabtest.MarketsRoute, schwabtest.Answer(http.StatusBadRequest, `{"errors":[{"id":"00000000-0000-4000-8000-000000000001",`+
			`"status":"400","title":"Bad Request","detail":"Date cannot be more than 7 days in the past.","source":{"parameter":"date"}}]}`,
			"Content-Type", "application/json"))
	}))
	if r := e2.call("get_market_hours", `{"from":"2026-11-06"}`); r.code() != "bad_argument" || !strings.Contains(r.text, "more than 7 days in the past") {
		t.Errorf("Schwab's refusal of a date: %s", r.text)
	}
	e3 := newEnv(t, withFake(func(f *schwabtest.Server) { f.Override(schwabtest.MarketsRoute, schwabtest.NotAuthorized) }))
	if r := e3.call("get_market_hours", `{}`); r.code() != "market_data_not_enabled" {
		t.Errorf("a 401: %s", r.text)
	}
}

// hoursPlantings plant account numbers where hours hold text and codes
// from outside: a product's name, its code and its market type.
var hoursPlantings = []func(t *testing.T, w *leakWorld){func(_ *testing.T, w *leakWorld) {
	w.opts = append(w.opts, withFake(func(f *schwabtest.Server) {
		f.Override(schwabtest.MarketsRoute, func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			if q.Get("date") == "2026-11-14" && q.Get("markets") == "option" {
				hoursAnswer(`{"option":{"EQO`+individual+`":{"date":"2026-11-14","marketType":"OPTION`+options+`",`+
					`"product":"EQO`+individual+`","productName":"equity option `+options+`","isOpen":false}}}`)(w, r)
				return
			}
			b, err := schwabtest.MarketHoursBody(nytime.Date(q.Get("date")), strings.Split(q.Get("markets"), ",")...)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			hoursAnswer(string(b))(w, r)
		})
	}))
	w.masked = append(w.masked, "equity option ...398")
	w.sides = append(w.sides, leakSide{
		name: "Schwab refuses market hours and movers",
		opts: func(string) []envOption {
			return []envOption{withFake(func(f *schwabtest.Server) {
				f.Override(schwabtest.MarketsRoute, schwabtest.NotAuthorized)
				f.Override(schwabtest.MoversRoute, schwabtest.NotAuthorized)
			})}
		},
		calls: []leakCall{
			{tool: "get_market_hours", args: `{}`},
			{tool: "get_movers", args: `{"index":"$DJI"}`},
		},
	})
}}

// hoursLeakCalls are get_market_hours' calls of TestNoAccountNumberLeaks:
// the second asks for the planted record.
var hoursLeakCalls = []leakCall{
	{tool: "get_market_hours", args: `{"from":"2026-11-13","detail":"full"}`},
	{tool: "get_market_hours", args: `{"from":"2026-11-14","markets":["option"],"detail":"full"}`},
}

// hoursSizeCases are get_market_hours' cases of TestSizeCap: 14 dates of
// a market with many products, in full detail, page within the budget and
// lose no date.
var hoursSizeCases = []sizeCase{{name: "get_market_hours pages", opts: []envOption{withFake(func(f *schwabtest.Server) {
	f.Override(schwabtest.MarketsRoute, func(w http.ResponseWriter, r *http.Request) {
		date := r.URL.Query().Get("date")
		var products []string
		for i := range 12 {
			products = append(products, fmt.Sprintf(`"F%c":{"date":%q,"marketType":"FUTURE","product":"F%c","productName":"future %c",`+
				`"isOpen":true,"sessionHours":{"preMarket":[{"start":"%sT07:00:00-05:00","end":"%sT09:30:00-05:00"}],`+
				`"regularMarket":[{"start":"%sT09:30:00-05:00","end":"%sT16:00:00-05:00"}],`+
				`"postMarket":[{"start":"%sT16:00:00-05:00","end":"%sT20:00:00-05:00"}]}}`,
				'A'+i, date, 'A'+i, 'A'+i, date, date, date, date, date, date))
		}
		hoursAnswer(`{"future":{`+strings.Join(products, ",")+`}}`)(w, r)
	})
})}, run: func(t *testing.T, e *env) {
	args := map[string]any{"markets": []string{"future"}, "from": "2026-11-13", "to": "2026-11-26", "limit": 14, "detail": "full"}
	var dates []string
	pages := 0
	for page := 0; ; page++ {
		r := e.call("get_market_hours", args)
		if r.isError {
			t.Fatal(r.text)
		}
		pages++
		ds, _ := daysOf(r)
		if len(ds) == 0 || page == 0 && len(ds) == 14 {
			t.Fatalf("page %d holds %d dates, where the budget holds fewer than 14", page, len(ds))
		}
		dates = append(dates, ds...)
		if r.value["next_cursor"] == nil {
			break
		}
		args["cursor"] = r.value["next_cursor"]
	}
	if len(dates) != 14 || dates[0] != "2026-11-13" || dates[13] != "2026-11-26" || !slices.IsSorted(dates) {
		t.Errorf("the pages hold %q", dates)
	}
	// A page that its bytes end asks for one date it does not show, and
	// no more: the last page ends at to.
	if n := asked(e, schwabtest.MarketsRoute); n > len(dates)+pages-1 {
		t.Errorf("%d pages of %d dates asked Schwab %d times, over %d", pages, len(dates), n, len(dates)+pages-1)
	}
}}}
