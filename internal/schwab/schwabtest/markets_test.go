package schwabtest

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/nyse"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// fixtureNow is the fixtures' clock: 16:40 in New York on Friday
// 2026-11-13, after the close of the session that they are as of.
var fixtureNow = time.Date(2026, time.November, 13, 21, 40, 0, 0, time.UTC)

// entryOf returns the index's entry of the file name.
func entryOf(t *testing.T, name string) Entry {
	t.Helper()
	i := slices.IndexFunc(Index(), func(e Entry) bool { return e.File == name })
	if i < 0 {
		t.Fatalf("the index has no %s", name)
	}
	return Index()[i]
}

// marketErrorOf returns the status, title, detail and parameter of rec, an
// error in the Market Data API's form, checking that it is one.
func marketErrorOf(t *testing.T, body []byte) (status, title, detail, parameter string) {
	t.Helper()
	var e struct {
		Errors []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Title  string `json:"title"`
			Detail string `json:"detail"`
			Source struct {
				Parameter string `json:"parameter"`
			} `json:"source"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(body, &e); err != nil || len(e.Errors) != 1 || !counterID.MatchString(e.Errors[0].ID) {
		t.Fatalf("not one error of the Market Data API's form, with an ID of the counter: %s", body)
	}
	x := e.Errors[0]
	return x.Status, x.Title, x.Detail, x.Source.Parameter
}

// The fake's hours of the fixtures' requests are the fixtures, but the
// 2027 holiday, which Schwab answered open and the fake, by the NYSE's
// calendar, closed; a date out of the window gets Schwab's 400s; and
// /markets/{market_id} answers as /markets of that market.
func TestMarketHoursAnswer(t *testing.T) {
	s, get := loggedIn(t, t)
	s.SetNow(func() time.Time { return fixtureNow })
	for _, name := range []string{"markets.json", "markets_early_close.json", "markets_closed.json", "markets_equity.json"} {
		e := entryOf(t, name)
		rec := get(e.Request.Path + "?" + e.Request.Query)
		if rec.Code != http.StatusOK || rec.Body.String() != compact(t, Fixture(t, name)) {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
		wantFakeHeaders(t, rec.Header(), http.StatusOK)
	}
	e := entryOf(t, "markets_2027_holiday.json")
	if rec := get(e.Request.Path + "?" + e.Request.Query); rec.Code != http.StatusOK ||
		rec.Body.String() != `{"option":{"option":{"date":"2027-01-01","marketType":"OPTION","product":"option","isOpen":false}},`+
			`"equity":{"equity":{"date":"2027-01-01","marketType":"EQUITY","product":"equity","isOpen":false}}}` {
		t.Errorf("New Year's Day of 2027: %d %s", rec.Code, rec.Body)
	}
	// Schwab's refusals of a date out of the window, as
	// evargas963/Ed-s-Console-App's capture of 2026-10-07 keeps them.
	for date, want := range map[string]string{"2026-11-05": hoursTooOld, "2027-11-14": hoursTooFar} {
		rec := get("/marketdata/v1/markets?markets=equity%2Coption&date=" + date)
		status, title, detail, parameter := marketErrorOf(t, rec.Body.Bytes())
		if rec.Code != http.StatusBadRequest || status != "400" || title != "Bad Request" || detail != want || parameter != "date" {
			t.Errorf("%s: %d %s", date, rec.Code, rec.Body)
		}
		wantFakeHeaders(t, rec.Header(), http.StatusBadRequest)
	}
	// The window's ends are both served: 7 days back and a year on.
	for _, date := range []string{"2026-11-06", "2027-11-13"} {
		if rec := get("/marketdata/v1/markets?markets=forex&date=" + date); rec.Code != http.StatusOK {
			t.Errorf("%s: %d %s", date, rec.Code, rec.Body)
		}
	}
	// No date is the fake's New York date.
	if rec := get("/marketdata/v1/markets?markets=option%2Cequity"); rec.Code != http.StatusOK ||
		rec.Body.String() != compact(t, Fixture(t, "markets.json")) {
		t.Errorf("no date: %d %s", rec.Code, rec.Body)
	}
	// Forex, bond and future are closed on a date with a session too.
	if rec := get("/marketdata/v1/markets?markets=future,forex,bond&date=2026-11-13"); rec.Code != http.StatusOK ||
		strings.Count(rec.Body.String(), `"isOpen":false`) != 3 || keysOf(t, rec.Body.Bytes())[0] != "bond" {
		t.Errorf("forex, bond and future: %d %s", rec.Code, rec.Body)
	}
	for _, path := range []string{
		"/marketdata/v1/markets", "/marketdata/v1/markets?markets=", "/marketdata/v1/markets?markets=EQUITY",
		"/marketdata/v1/markets?markets=equity,stock", "/marketdata/v1/markets?markets=equity,equity",
		"/marketdata/v1/markets?markets=equity&date=2026-11-31", "/marketdata/v1/markets?markets=equity&date=20261113",
		"/marketdata/v1/markets/equity?date=13/11/2026",
	} {
		rec := get(path)
		if _, _, detail, _ := marketErrorOf(t, rec.Body.Bytes()); rec.Code != http.StatusBadRequest || !strings.HasPrefix(detail, "a guess: ") {
			t.Errorf("%s: %d %s, want a 400 that says it is a guess", path, rec.Code, rec.Body)
		}
	}
	rec := get("/marketdata/v1/markets/stocks")
	if status, _, detail, _ := marketErrorOf(t, rec.Body.Bytes()); rec.Code != http.StatusNotFound || status != "404" ||
		!strings.HasPrefix(detail, "a guess: ") {
		t.Errorf("an unknown market's path: %d %s", rec.Code, rec.Body)
	}
}

// The fake's hours agree with the NYSE's calendar on every date of a
// year: a market is open on a date when, and only when, the NYSE has a
// session, its regular session is the NYSE's, and equity's post-market
// ends four hours after the close.
func TestMarketHoursFollowTheCalendar(t *testing.T) {
	day := nytime.Date("2026-11-01")
	for range 400 {
		sn, open, err := nyse.On(day)
		if err != nil {
			t.Fatal(err)
		}
		body, err := MarketHoursBody(day, "equity", "option")
		if err != nil {
			t.Fatal(err)
		}
		var a map[string]map[string]struct {
			Date         string `json:"date"`
			IsOpen       bool   `json:"isOpen"`
			SessionHours map[string][]struct {
				Start, End time.Time
			} `json:"sessionHours"`
		}
		if err := json.Unmarshal(body, &a); err != nil {
			t.Fatal(err)
		}
		eq, ok := a["equity"]["EQ"]
		if ok != open || !open && (a["equity"]["equity"].IsOpen || len(a["option"]) != 1) {
			t.Fatalf("%s: open %v, the NYSE's %v: %s", day, ok, open, body)
		}
		if open {
			reg, post := eq.SessionHours["regularMarket"], eq.SessionHours["postMarket"]
			if eq.Date != string(day) || len(reg) != 1 || !reg[0].Start.Equal(sn.Open) || !reg[0].End.Equal(sn.Close) ||
				len(post) != 1 || !post[0].End.Equal(sn.Close.Add(4*time.Hour)) || len(a["option"]) != 2 {
				t.Fatalf("%s: %s, the NYSE's %+v", day, body, sn)
			}
		}
		next, _ := time.Parse(time.DateOnly, string(day))
		day = nytime.Date(next.AddDate(0, 0, 1).Format(time.DateOnly))
	}
	if _, err := MarketHoursBody("2026-11-13", "stocks"); err == nil {
		t.Error("a market that is none of the five was taken")
	}
}

// The fixtures' movers are $DJI's on a date with a session, whatever the
// sort and frequency asked; on a date without one, every index has none,
// as movers_closed.json has it; an index without movers in the world has
// none; and what is none of the spec's gets a guess.
func TestMoversAnswer(t *testing.T) {
	s, get := loggedIn(t, t)
	s.SetNow(func() time.Time { return fixtureNow })
	s.LoadFixtures()
	e := entryOf(t, "movers.json")
	for _, query := range []string{e.Request.Query, "", "sort=PERCENT_CHANGE_DOWN&frequency=60"} {
		rec := get(e.Request.Path + "?" + query)
		if rec.Code != http.StatusOK || rec.Body.String() != string(Fixture(t, "movers.json")) {
			t.Errorf("%s?%s: %d %s", e.Request.Path, query, rec.Code, rec.Body)
		}
		wantFakeHeaders(t, rec.Header(), http.StatusOK)
	}
	if rec := get("/marketdata/v1/movers/%24DJI"); rec.Code != http.StatusOK || rec.Body.String() != string(Fixture(t, "movers.json")) {
		t.Errorf("an escaped $: %d %s", rec.Code, rec.Body)
	}
	if rec := get("/marketdata/v1/movers/NASDAQ"); rec.Code != http.StatusOK || rec.Body.String() != noMovers {
		t.Errorf("an index without movers: %d %s", rec.Code, rec.Body)
	}
	s.SetMovers("NASDAQ", `{"screeners":[{"symbol":"X"}]}`)
	if rec := get("/marketdata/v1/movers/NASDAQ"); rec.Code != http.StatusOK || rec.Body.String() != `{"screeners":[{"symbol":"X"}]}` {
		t.Errorf("an index's movers set: %d %s", rec.Code, rec.Body)
	}
	s.SetMovers("NASDAQ", "")
	if rec := get("/marketdata/v1/movers/NASDAQ"); rec.Body.String() != noMovers {
		t.Errorf("an index's movers taken out: %d %s", rec.Code, rec.Body)
	}

	sunday := time.Date(2026, time.November, 15, 15, 0, 0, 0, time.UTC)
	s.SetNow(func() time.Time { return sunday })
	if rec := get(e.Request.Path + "?" + e.Request.Query); rec.Code != http.StatusOK ||
		rec.Body.String() != compact(t, Fixture(t, "movers_closed.json")) {
		t.Errorf("a Sunday: %d %s", rec.Code, rec.Body)
	}
	s.SetNow(func() time.Time { return fixtureNow })

	for _, path := range []string{
		"/marketdata/v1/movers/$DJI?sort=volume", "/marketdata/v1/movers/$DJI?sort=AVERAGE_PERCENT_VOLUME",
		"/marketdata/v1/movers/$DJI?frequency=15", "/marketdata/v1/movers/$DJI?frequency=",
	} {
		rec := get(path)
		if _, _, detail, _ := marketErrorOf(t, rec.Body.Bytes()); rec.Code != http.StatusBadRequest || !strings.HasPrefix(detail, "a guess: ") {
			t.Errorf("%s: %d %s, want a 400 that says it is a guess", path, rec.Code, rec.Body)
		}
	}
	for _, index := range []string{"DJI", "$dji", "$SPX.X", "INDEX_AL"} {
		rec := get("/marketdata/v1/movers/" + index)
		if status, _, detail, _ := marketErrorOf(t, rec.Body.Bytes()); rec.Code != http.StatusNotFound || status != "404" ||
			!strings.HasPrefix(detail, "a guess: ") {
			t.Errorf("%s: %d %s, want a 404 that says it is a guess", index, rec.Code, rec.Body)
		}
	}
}

// The fake's today is New York's date, not UTC's: on a Friday evening in
// New York, already Saturday in UTC, the hours asked with no date are
// Friday's, the window runs from 7 days before Friday to a year after it,
// and the movers are Friday's; late on a Sunday in New York, already
// Monday in UTC, there are none.
func TestMarketsTodayIsNewYorks(t *testing.T) {
	s, get := loggedIn(t, t)
	s.LoadFixtures()
	friday := time.Date(2026, time.November, 14, 2, 0, 0, 0, time.UTC) // 21:00 on Friday 2026-11-13 in New York
	s.SetNow(func() time.Time { return friday })
	if rec := get("/marketdata/v1/markets?markets=option%2Cequity"); rec.Code != http.StatusOK ||
		rec.Body.String() != compact(t, Fixture(t, "markets.json")) {
		t.Errorf("no date on a Friday evening: %d %s", rec.Code, rec.Body)
	}
	for date, want := range map[string]int{
		"2026-11-05": http.StatusBadRequest, "2026-11-06": http.StatusOK,
		"2027-11-13": http.StatusOK, "2027-11-14": http.StatusBadRequest,
	} {
		if rec := get("/marketdata/v1/markets?markets=forex&date=" + date); rec.Code != want {
			t.Errorf("%s on a Friday evening: %d %s, want %d", date, rec.Code, rec.Body, want)
		}
	}
	e := entryOf(t, "movers.json")
	if rec := get(e.Request.Path + "?" + e.Request.Query); rec.Code != http.StatusOK ||
		rec.Body.String() != string(Fixture(t, "movers.json")) {
		t.Errorf("movers on a Friday evening: %d %s", rec.Code, rec.Body)
	}
	sunday := time.Date(2026, time.November, 16, 4, 0, 0, 0, time.UTC) // 23:00 on Sunday 2026-11-15 in New York
	s.SetNow(func() time.Time { return sunday })
	if rec := get(e.Request.Path + "?" + e.Request.Query); rec.Code != http.StatusOK ||
		rec.Body.String() != compact(t, Fixture(t, "movers_closed.json")) {
		t.Errorf("movers late on a Sunday: %d %s", rec.Code, rec.Body)
	}
}

// SetMovers refuses an index that is none of the spec's, and a body that
// is not an object, and changes nothing.
func TestSetMoversRefuses(t *testing.T) {
	r := &recorder{TB: t}
	s := New(r)
	for _, tc := range []struct{ index, body, want string }{
		{"DJI", noMovers, "no index of movers"}, {"$DJI", "[]", "not a JSON object"}, {"$DJI", "{", "not a JSON object"},
	} {
		wantReported(t, r, tc.want, func() { s.SetMovers(tc.index, tc.body) })
		if len(s.movers) != 0 {
			t.Errorf("SetMovers(%q, %q) changed the world", tc.index, tc.body)
		}
	}
}
