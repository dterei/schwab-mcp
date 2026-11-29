package schwab

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/schwab/schwabtest"
)

// baseInterval is an interval of a session.
const baseInterval = `{"start":"2026-11-13T09:30:00-05:00","end":"2026-11-13T16:00:00-05:00"}`

// baseMarketHours is a product's record of hours on a date with a session,
// with every key that Schwab sends on every such record.
const baseMarketHours = `{"date":"2026-11-13","marketType":"EQUITY","product":"EQ","productName":"equity","isOpen":true,` +
	`"sessionHours":{"preMarket":[{"start":"2026-11-13T07:00:00-05:00","end":"2026-11-13T09:30:00-05:00"}],` +
	`"regularMarket":[` + baseInterval + `],` +
	`"postMarket":[{"start":"2026-11-13T16:00:00-05:00","end":"2026-11-13T20:00:00-05:00"}]}}`

// baseClosedHours is a market's record on a date without a session.
const baseClosedHours = `{"date":"2026-11-15","marketType":"EQUITY","product":"equity","isOpen":false}`

// hoursWith returns baseMarketHours with sessions as its sessionHours,
// JSON as sent.
func hoursWith(sessions string) string { return withKeys(baseMarketHours, "sessionHours", sessions) }

// A record of hours reads its date and its intervals' ends by hand,
// gathers its intervals' problems under their sessions' keys, and names a
// session that it has no field for, which it would otherwise lose.
func TestDecodeMarketHours(t *testing.T) {
	ny := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v.UTC()
	}
	var h MarketHours
	if err := json.Unmarshal([]byte(baseMarketHours), &h); err != nil || len(h.Problems) > 0 {
		t.Fatalf("%+v, %v", h, err)
	}
	s := h.SessionHours
	if h.Date != "2026-11-13" || h.Market != "" || h.Key != "" || !h.IsOpen || s == nil || len(s.PreMarket) != 1 ||
		!s.RegularMarket[0].Start.Equal(ny("2026-11-13T09:30:00-05:00")) || s.RegularMarket[0].End.Location() != time.UTC ||
		!s.PostMarket[0].End.Equal(ny("2026-11-14T01:00:00Z")) || s.RegularMarket[0].problems != nil {
		t.Errorf("%+v", h)
	}
	for _, tc := range []struct {
		name, body string
		problems   []string
	}{
		{"closed", baseClosedHours, nil},
		{"open without its sessions", withKeys(baseMarketHours, "productName", "", "sessionHours", ""), nil},
		{"open without a regular session", hoursWith(`{"preMarket":[` + baseInterval + `],"regularMarket":[]}`), nil},
		{"every key missing", `{}`, missing("marketType", "product", "isOpen", "date")},
		{"a date that is none", withKeys(baseMarketHours, "date", `"2026-02-30"`), []string{
			`date: Schwab sent "2026-02-30", which is not a date`,
		}},
		{"an empty date", withKeys(baseMarketHours, "date", `""`), missing("date")},
		{"an open flag of another kind", withKeys(baseMarketHours, "isOpen", `"true"`), []string{
			"isOpen: Schwab sent a string where a boolean was expected",
		}},
		{"intervals' problems", hoursWith(`{"regularMarket":[{"start":"2026-11-13T09:30:00-05:00","end":"16:00"},` +
			`null,{"start":"2026-11-13T16:00:00-05:00","end":"2026-11-13T09:30:00-05:00"},{"end":5,"zz":1}],` +
			`"postMarket":"x"}`), []string{
			"sessionHours.postMarket: Schwab sent a string where an array was expected",
			`sessionHours.regularMarket.end: Schwab sent "16:00", which is not a time`,
			"sessionHours.regularMarket: Schwab sent null where an object was expected",
			"sessionHours.regularMarket.end: an interval's end is not after its start",
			"sessionHours.regularMarket.end: Schwab sent a number where a time was expected",
			"sessionHours.regularMarket.start: missing, though Schwab sends it on every record of its kind",
		}},
		{"a session it does not know", hoursWith(`{"overnight":[` + baseInterval + `],"regularMarket":[` + baseInterval +
			`],"Overnight":[],"PREMARKET":[]}`), []string{
			`sessionHours: Schwab sent the session "overnight", which the record does not know; Raw has it`,
			`sessionHours: Schwab sent the session "Overnight", which the record does not know; Raw has it`,
		}},
		{"a session it does not know, in an earlier copy", `{"sessionHours":{"overnight":[]},` + baseMarketHours[1:], []string{
			"sessionHours: Schwab sent it more than once, so what it holds is uncertain",
		}},
		{"the spec's keys", withKeys(baseClosedHours, "exchange", `"NULL"`, "category", `"NULL"`), nil},
		{"not an object", `[]`, []string{"Schwab sent an array where an object was expected"}},
	} {
		var h MarketHours
		if err := json.Unmarshal([]byte(tc.body), &h); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := problemStrings(h.Problems); !slices.Equal(got, tc.problems) {
			t.Errorf("%s: problems\n got %q\nwant %q", tc.name, got, tc.problems)
		}
		if string(h.Raw) != tc.body {
			t.Errorf("%s: Raw %s", tc.name, h.Raw)
		}
	}
}

// An answer of hours is read two objects deep, in the order sent, each
// record under its market and product; a key sent twice keeps its last
// copy, a value that is not an object is a problem of the answer's, as is
// a record that disagrees with its keys, and only an answer that is not an
// object is an error.
func TestDecodeMarketHoursAnswer(t *testing.T) {
	type rec struct{ market, key, product string }
	for _, tc := range []struct {
		name, body string
		records    []rec
		problems   []string
	}{
		{"none", `{}`, nil, nil},
		{"the fixture", string(readTestdata(t, "markets.json")), []rec{
			{"option", "EQO", "EQO"}, {"option", "IND", "IND"}, {"equity", "EQ", "EQ"},
		}, nil},
		{
			"closed", `{"bond":{"bond":` + strings.ReplaceAll(withKeys(baseClosedHours, "marketType", `"BOND"`), "equity", "bond") + `}}`,
			[]rec{{"bond", "bond", "bond"}},
			nil,
		},
		{
			"a market sent twice", `{"equity":{"EQ":` + baseMarketHours + `},"option":{},"equity":{"equity":` + baseClosedHours + `}}`,
			[]rec{{"equity", "equity", "equity"}},
			[]string{"equity: Schwab sent it more than once; the last copy counts"},
		},
		{
			"a product sent twice", `{"equity":{"EQ":` + baseClosedHours + `,"X":` + baseClosedHours + `,"EQ":` + baseMarketHours + `}}`,
			[]rec{{"equity", "X", "equity"}, {"equity", "EQ", "EQ"}},
			[]string{
				"equity.EQ: Schwab sent it more than once; the last copy counts",
				"equity.X: Schwab sent a record whose product is not the key it came under",
			},
		},
		{"values of other kinds", `{"equity":[],"option":{"EQO":null,"IND":5},"forex":null}`, nil, []string{
			"equity: Schwab sent an array where an object was expected",
			"option.EQO: Schwab sent null where an object was expected",
			"option.IND: Schwab sent a number where an object was expected",
			"forex: Schwab sent null where an object was expected",
		}},
		{"a record under another market", `{"option":{"EQ":` + baseMarketHours + `}}`, []rec{{"option", "EQ", "EQ"}}, []string{
			"option.EQ: Schwab sent a record whose marketType is not the market it came under",
		}},
		{"escaped keys", `{"equity":{"EQ":` + baseMarketHours + `}}`, []rec{{"equity", "EQ", "EQ"}}, nil},
	} {
		a, err := decodeMarketHours([]byte(tc.body))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		var got []rec
		for _, h := range a.Hours {
			got = append(got, rec{string(h.Market), h.Key, h.Product})
		}
		if !slices.Equal(got, tc.records) || !slices.Equal(problemStrings(a.Problems), tc.problems) {
			t.Errorf("%s: %v, %q; want %v, %q", tc.name, got, problemStrings(a.Problems), tc.records, tc.problems)
		}
	}
	for _, body := range []string{``, `[]`, `null`, `"x"`, `{"equity":`} {
		if a, err := decodeMarketHours([]byte(body)); err == nil {
			t.Errorf("decodeMarketHours(%q) = %+v, want an error", body, a)
		}
	}
	a, _ := decodeMarketHours(readTestdata(t, "markets.json"))
	if of := a.Of(MarketOption); len(of) != 2 || of[1].Product != "IND" || len(a.Of(MarketForex)) != 0 {
		t.Errorf("Of: %+v", of)
	}
}

// The fixtures read without problems: an open date's products with every
// session, an early close, every market closed, one market by its path,
// and Schwab's 2027 holiday shown open, its options' regular session
// alone.
func TestMarketHoursFixtures(t *testing.T) {
	for _, tc := range []struct {
		file     string
		products []string
		close    string // EQ's regular session's end, in New York
	}{
		{"markets.json", []string{"EQO", "IND", "EQ"}, "16:00"},
		{"markets_early_close.json", []string{"EQO", "IND", "EQ"}, "13:00"},
		{"markets_closed.json", []string{"option", "equity", "bond", "future", "forex"}, ""},
		{"markets_equity.json", []string{"EQ"}, "16:00"},
		{"markets_2027_holiday.json", []string{"EQO", "IND", "EQ"}, "16:00"},
	} {
		a, err := decodeMarketHours(readTestdata(t, tc.file))
		if err != nil || len(a.Problems) > 0 {
			t.Fatalf("%s: %+v, %v", tc.file, a, err)
		}
		var products []string
		for _, h := range a.Hours {
			products = append(products, h.Product)
			if len(h.Problems) > 0 || h.IsOpen != (tc.close != "") {
				t.Errorf("%s: %s: %+v", tc.file, h.Product, h)
			}
		}
		if !slices.Equal(products, tc.products) {
			t.Errorf("%s: products %q, want %q", tc.file, products, tc.products)
		}
		if eq := a.Of(MarketEquity); tc.close != "" && eq[0].SessionHours.RegularMarket[0].End.In(newYork()).Format("15:04") != tc.close {
			t.Errorf("%s: EQ closes at %v", tc.file, eq[0].SessionHours.RegularMarket[0].End)
		}
	}
}

// The client asks for each market once, in the order given, and the date
// asked; reads the fake's answers; refuses what Schwab would, or what is
// no market or no date, without sending it; and names a record of another
// date than the one asked.
func TestClientMarketHours(t *testing.T) {
	cl, f := fixturesClient(t)
	f.SetNow(func() time.Time { return time.Date(2026, 11, 13, 21, 40, 0, 0, time.UTC) })
	ctx := t.Context()
	last := func() schwabtest.Request { r := f.Requests(); return r[len(r)-1] }

	a, err := cl.MarketHours(ctx, "2026-11-13", MarketEquity, MarketOption, MarketEquity)
	if err != nil || len(a.Problems) > 0 || len(a.Hours) != 3 || a.Hours[0].Market != MarketOption {
		t.Fatalf("equity and option: %+v, %v", a, err)
	}
	if r := last(); r.Route != schwabtest.MarketsRoute || r.Query != "date=2026-11-13&markets=equity%2Coption" {
		t.Errorf("the request: %+v", r)
	}
	if a, err := cl.MarketHours(ctx, "", MarketForex); err != nil || len(a.Hours) != 1 || a.Hours[0].Date != "2026-11-13" || a.Hours[0].IsOpen {
		t.Errorf("forex today: %+v, %v", a, err)
	}
	if r := last(); r.Query != "markets=forex" {
		t.Errorf("the request: %+v", r)
	}
	var se *Error
	if _, err := cl.MarketHours(ctx, "2026-11-05", MarketEquity); !errors.As(err, &se) || se.Status != http.StatusBadRequest ||
		!strings.Contains(se.Body, "more than 7 days in the past") {
		t.Errorf("a date 8 days back: %v", err)
	}
	f.Override(schwabtest.MarketsRoute, schwabtest.Answer(http.StatusOK, string(readTestdata(t, "markets.json")), "Content-Type", "application/json"))
	if a, err := cl.MarketHours(ctx, "2026-11-12", MarketEquity, MarketOption); err != nil || !slices.Equal(problemStrings(a.Problems), []string{
		"option.EQO: Schwab sent hours of another date than the one asked",
		"option.IND: Schwab sent hours of another date than the one asked",
		"equity.EQ: Schwab sent hours of another date than the one asked",
	}) {
		t.Errorf("hours of another date: %q, %v", a.Problems, err)
	}
	f.Override(schwabtest.MarketsRoute, schwabtest.Answer(http.StatusOK, `[]`, "Content-Type", "application/json"))
	if _, err := cl.MarketHours(ctx, "", MarketEquity); err == nil || !strings.Contains(err.Error(), "not an object") {
		t.Errorf("an answer that is no object: %v", err)
	}

	calls := f.APICalls()
	for name, refused := range map[string]func() error{
		"no market":        func() error { _, err := cl.MarketHours(ctx, ""); return err },
		"another market":   func() error { _, err := cl.MarketHours(ctx, "", "stock"); return err },
		"a market in caps": func() error { _, err := cl.MarketHours(ctx, "", "EQUITY"); return err },
		"a date of another form": func() error {
			_, err := cl.MarketHours(ctx, "11/13/2026", MarketEquity)
			return err
		},
		"a date that is none": func() error { _, err := cl.MarketHours(ctx, "2026-02-30", MarketEquity); return err },
	} {
		if err := refused(); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	if f.APICalls() != calls {
		t.Error("a refused request was sent")
	}
}
