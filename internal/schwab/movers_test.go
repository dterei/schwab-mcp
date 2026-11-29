package schwab

import (
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/schwab/schwabtest"
)

// baseMoversAnswer is the answer of an index without movers.
const baseMoversAnswer = `{"screeners":[]}`

// baseMover is a mover with every key that Schwab sends on every one.
const baseMover = `{"description":"Apple Inc","volume":47201345,"lastPrice":234.7,"netChange":1.89,"marketShare":9.48,` +
	`"totalVolume":497724649,"trades":612907,"netPercentChange":0.0081,"symbol":"AAPL"}`

// moversOf returns an answer of movers that holds rows.
func moversOf(rows ...string) string { return `{"screeners":[` + strings.Join(rows, ",") + `]}` }

// An answer of movers reads each mover as a record of its own, with its
// own problems; an element that is null or no object is a zero mover, so
// that the list keeps its length; and the answer's own problems are its
// list's.
func TestDecodeMovers(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		symbols    []string
		problems   []string
	}{
		{"none", baseMoversAnswer, []string{}, nil},
		{"one", moversOf(baseMover), []string{"AAPL"}, nil},
		{"no list", `{}`, nil, missing("screeners")},
		{"a null list", `{"screeners":null}`, nil, missing("screeners")},
		{"a list of another kind", `{"screeners":{}}`, nil, []string{"screeners: Schwab sent an object where an array was expected"}},
		{"elements of other kinds", moversOf("null", baseMover, "5"), []string{"", "AAPL", ""}, []string{
			"screeners: Schwab sent null where an object was expected",
			"screeners: Schwab sent a number where an object was expected",
		}},
		{
			"a row's problems", moversOf(withKeys(baseMover, "volume", `"1"`, "symbol", `""`, "trades", "", "netPercentChange", "1")),
			[]string{""},
			[]string{
				"screeners.volume: Schwab sent a string where a number was expected",
				"screeners.trades: missing, though Schwab sends it on every record of its kind",
				"screeners.symbol: missing, though Schwab sends it on every record of its kind",
			},
		},
		{"the spec's keys", moversOf(withKeys(baseMover, "direction", `"up"`, "last", "100", "change", "10")), []string{"AAPL"}, nil},
	} {
		var a Movers
		if err := json.Unmarshal([]byte(tc.body), &a); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := problemStrings(gatheredProblems(reflect.ValueOf(&a).Elem())); !slices.Equal(got, tc.problems) {
			t.Errorf("%s: problems\n got %q\nwant %q", tc.name, got, tc.problems)
		}
		var symbols []string
		if a.Screeners != nil {
			symbols = []string{}
		}
		for _, m := range a.Screeners {
			symbols = append(symbols, m.Symbol)
		}
		if !slices.Equal(symbols, tc.symbols) || (symbols == nil) != (tc.symbols == nil) {
			t.Errorf("%s: symbols %q, want %q", tc.name, symbols, tc.symbols)
		}
		if string(a.Raw) != tc.body {
			t.Errorf("%s: Raw %s", tc.name, a.Raw)
		}
	}
	var m Mover
	if err := json.Unmarshal([]byte(withKeys(baseMover, "direction", `"up"`, "last", "0", "change", "0")), &m); err != nil ||
		m.Direction != "up" || m.Last == nil || *m.Last != 0 || m.Change == nil {
		t.Errorf("the spec's keys: %+v, %v", m, err)
	}
}

// A mover whose change is its last price, as Schwab sent after the close
// in 2024, has no previous close; any other has one.
func TestMoverNoPreviousClose(t *testing.T) {
	for _, tc := range []struct {
		body string
		want bool
	}{
		{baseMover, false},
		{withKeys(baseMover, "netChange", "234.7", "netPercentChange", "1"), true},
		{withKeys(baseMover, "lastPrice", "0", "netChange", "0"), false},
		{withKeys(baseMover, "netChange", "-234.7"), false},
	} {
		var m Mover
		if err := json.Unmarshal([]byte(tc.body), &m); err != nil {
			t.Fatal(err)
		}
		if got := m.NoPreviousClose(); got != tc.want {
			t.Errorf("%s: NoPreviousClose() = %v", tc.body, got)
		}
	}
}

// The fixtures read without problems: ten of the Dow's members, largest
// volume first, each one's share its volume's percent of the index's
// total, the same on every row, and AAPL's figures its quote's; and none.
func TestMoversFixtures(t *testing.T) {
	a, err := decodeOne[Movers](readTestdata(t, "movers.json"))
	if err != nil || len(a.Problems) > 0 || len(a.Screeners) != MaxMovers {
		t.Fatalf("movers.json: %+v, %v", a, err)
	}
	quotes, err := decodeQuotes(readTestdata(t, "quotes.json"))
	if err != nil {
		t.Fatal(err)
	}
	for i, m := range a.Screeners {
		if len(m.Problems) > 0 || m.NoPreviousClose() || m.TotalVolume != a.Screeners[0].TotalVolume ||
			i > 0 && m.Volume > a.Screeners[i-1].Volume {
			t.Errorf("%s: %+v", m.Symbol, m)
		}
		if share := m.Volume / m.TotalVolume * 100; share-m.MarketShare > 0.005 || m.MarketShare-share > 0.005 {
			t.Errorf("%s: share %v of %v", m.Symbol, m.MarketShare, share)
		}
		if pct := m.NetChange / (m.LastPrice - m.NetChange); pct-m.NetPercentChange > 0.00005 || m.NetPercentChange-pct > 0.00005 {
			t.Errorf("%s: change %v, %v", m.Symbol, m.NetPercentChange, pct)
		}
		for _, q := range quotes.Quotes {
			if q.Symbol != m.Symbol {
				continue
			}
			if f := q.Quote; f == nil || f.LastPrice == nil || *f.LastPrice != m.LastPrice || f.NetChange != m.NetChange ||
				f.TotalVolume == nil || *f.TotalVolume != m.Volume || q.Reference.Description != m.Description {
				t.Errorf("%s's mover %+v disagrees with its quote", m.Symbol, m)
			}
		}
	}
	none, err := decodeOne[Movers](readTestdata(t, "movers_closed.json"))
	if err != nil || len(none.Problems) > 0 || none.Screeners == nil || len(none.Screeners) != 0 {
		t.Errorf("movers_closed.json: %+v, %v", none, err)
	}
}

// The client asks for the index in Schwab's path, its $ as it is, with the
// sort and the frequency asked; reads the fake's answers; and refuses what
// Schwab would, or what is no index, sort or frequency of its spec's,
// without sending it.
func TestClientMovers(t *testing.T) {
	cl, f := fixturesClient(t)
	f.SetNow(func() time.Time { return time.Date(2026, 11, 13, 21, 40, 0, 0, time.UTC) })
	ctx := t.Context()
	last := func() schwabtest.Request { r := f.Requests(); return r[len(r)-1] }

	a, err := cl.Movers(ctx, MoversQuery{Index: MoversDJI, Sort: MoversByVolume})
	if err != nil || len(a.Problems) > 0 || len(a.Screeners) != 10 || a.Screeners[1].Symbol != "AAPL" {
		t.Fatalf("$DJI: %+v, %v", a, err)
	}
	if r := last(); r.Route != schwabtest.MoversRoute || r.Path != "/marketdata/v1/movers/$DJI" || r.Query != "sort=VOLUME" {
		t.Errorf("the request: %+v", r)
	}
	if a, err := cl.Movers(ctx, MoversQuery{Index: MoversOptionCall, Frequency: 5}); err != nil || a.Screeners == nil || len(a.Screeners) != 0 {
		t.Errorf("an index without movers: %+v, %v", a, err)
	}
	if r := last(); r.Path != "/marketdata/v1/movers/OPTION_CALL" || r.Query != "frequency=5" {
		t.Errorf("the request: %+v", r)
	}
	f.SetNow(func() time.Time { return time.Date(2026, 11, 15, 15, 0, 0, 0, time.UTC) })
	if a, err := cl.Movers(ctx, MoversQuery{Index: MoversDJI}); err != nil || len(a.Screeners) != 0 || string(a.Raw) != baseMoversAnswer {
		t.Errorf("a Sunday: %+v, %v", a, err)
	}
	f.Override(schwabtest.MoversRoute, schwabtest.Answer(http.StatusNotFound, `{"errors":[{"status":"404","title":"Not Found"}]}`,
		"Content-Type", "application/json"))
	var se *Error
	if _, err := cl.Movers(ctx, MoversQuery{Index: MoversSPX}); !errors.As(err, &se) || se.Status != http.StatusNotFound {
		t.Errorf("a 404: %v", err)
	}

	calls := f.APICalls()
	for name, q := range map[string]MoversQuery{
		"no index":               {},
		"the streamer's name":    {Index: "$SPX.X"},
		"an index in lower case": {Index: "$dji"},
		"another sort":           {Index: MoversDJI, Sort: "AVERAGE_PERCENT_VOLUME"},
		"a sort in lower case":   {Index: MoversDJI, Sort: "volume"},
		"another frequency":      {Index: MoversDJI, Frequency: 15},
		"a negative frequency":   {Index: MoversDJI, Frequency: -1},
	} {
		if _, err := cl.Movers(ctx, q); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	if f.APICalls() != calls {
		t.Error("a refused request was sent")
	}
}
