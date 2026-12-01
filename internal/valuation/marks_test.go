package valuation

import (
	"reflect"
	"testing"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// A day whose holdings a path gives is marked by the prices step's
// observations (D19): exact or rebuilt when one prices every holding, its
// value its cash and each holding's value, each rounded once, with the
// notes on its prices; missing when a holding has none, with the reasons
// the prices give, its cash, anchor and path, and the known part, its cash
// and the holdings priced, which is shown and never a value; no notes. An
// account's observation of an instrument on a day, such as an anchor's
// mark, takes the place of the session's close; a session's close prices
// every day whose last session it is; and a price that every other day
// takes is of the day's last session. An account's observation prices only
// that account's days: account 2, which holds VTI too, takes the session's
// close on the day that account 1's mark prices. The holdings are kept,
// with their symbols and kinds, on the days asked for only, and on an exact
// day with Schwab's market value of each.
func TestMarks(t *testing.T) {
	s1 := snapshotOf(t, "S1", 1, nyAt(t, "2026-05-01", 20, 30), 100000, held{"VTI", 10_000_000, 250}, held{"OPT", -2_000_000, 155})
	s2 := snapshotOf(t, "S2", 2, nyAt(t, "2026-05-01", 20, 30), 100000, held{"VTI", 10_000_000, 250})
	in := covering(inputOf(nil, nil, s1, s2), "api", dayRun{"2026-04-27", "2026-05-10"})
	in.Instruments = map[string]history.ValInstrument{
		"VTI": {ID: "VTI", Kind: "stock", Symbol: "VTI"},
		"OPT": {ID: "OPT", Kind: "option", Symbol: "OPT 260619P00045000"},
	}
	provisional := Reason{Code: "close_provisional", IDs: []string{"VTI"}, Text: "the close of 2026-05-01 is the evening's"}
	unpriced := Reason{Code: "unpriced", IDs: []string{"OPT"}, Text: "an option is priced by its marks, on its anchors' days"}
	closeOf := func(session nytime.Date, price float64) *Price {
		return &Price{Source: "close", Session: session, PerUnit: price, From: "P1"}
	}
	markOf := func(price float64) *Price {
		return &Price{Source: "mark", Session: "2026-05-01", PerUnit: price, From: "S1"}
	}
	pr := &prices{ids: map[string]*instrumentPrices{
		"VTI": {
			sessions:  map[nytime.Date]observation{"2026-05-01": {price: closeOf("2026-05-01", 250), notes: []Reason{provisional}}},
			marks:     map[int64]map[nytime.Date]observation{1: {"2026-05-02": {price: markOf(260)}}},
			otherwise: observation{price: &Price{Source: "close", PerUnit: 251, From: "P1"}},
		},
		"OPT": {
			marks: map[int64]map[nytime.Date]observation{1: {
				"2026-05-01": {price: markOf(155)}, "2026-05-02": {price: markOf(155)}, "2026-05-03": {price: markOf(155)},
			}},
			otherwise: observation{reasons: []Reason{unpriced}},
		},
	}}
	s, err := compute(in, Options{From: "2026-05-01", To: "2026-05-05", Now: nyAt(t, "2026-05-06", 12, 0), Holdings: []nytime.Date{"2026-05-01", "2026-05-04"}}, pr)
	if err != nil {
		t.Fatal(err)
	}
	sameDays(t, "an option between its anchor's days", s, map[string]string{
		"2026-05-01":             "exact at S1 close_provisional",
		"2026-05-02":             "exact at S1",
		"2026-05-03":             "exact at S1 close_provisional",
		"2026-05-04..2026-05-05": "missing forward S1 unpriced",
	})
	for d, cents := range map[nytime.Date]int64{"2026-05-01": 319000, "2026-05-02": 329000, "2026-05-03": 319000} {
		if day := dayOf(t, s, d); day.Cents == nil || *day.Cents != cents || day.KnownCents != nil || *day.CashCents != 100000 {
			t.Errorf("%s: %+v, want %d cents, its cash 100000", d, day, cents)
		}
	}
	if day := s.Accounts[1].Days[1]; s.Accounts[1].AccountID != 2 || day.Day != "2026-05-02" || day.Cents == nil || *day.Cents != 350000 {
		t.Errorf("account 2's 2026-05-02: %+v, want 350000 cents, at the close of 250", day)
	}
	want := []Holding{
		{ID: "OPT", Symbol: "OPT 260619P00045000", Kind: "option", Micros: -2_000_000, Basis: Ratio{1, 1}, Price: markOf(155), Cents: new(int64(-31000)), SchwabCents: new(int64(-31000))},
		{ID: "VTI", Symbol: "VTI", Kind: "stock", Micros: 10_000_000, Basis: Ratio{1, 1}, Price: closeOf("2026-05-01", 250), Cents: new(int64(250000)), SchwabCents: new(int64(250000))},
	}
	if got := dayOf(t, s, "2026-05-01").Holdings; !reflect.DeepEqual(got, want) {
		t.Errorf("2026-05-01's holdings are\n%+v\nwant\n%+v", got, want)
	}
	day := dayOf(t, s, "2026-05-04")
	want = []Holding{
		{ID: "OPT", Symbol: "OPT 260619P00045000", Kind: "option", Micros: -2_000_000, Basis: Ratio{1, 1}},
		{ID: "VTI", Symbol: "VTI", Kind: "stock", Micros: 10_000_000, Basis: Ratio{1, 1}, Price: closeOf("2026-05-04", 251), Cents: new(int64(251000))},
	}
	if day.Cents != nil || day.KnownCents == nil || *day.KnownCents != 351000 || *day.CashCents != 100000 || len(day.Notes) > 0 ||
		!reflect.DeepEqual(day.Reasons, []Reason{unpriced}) || !reflect.DeepEqual(day.Holdings, want) {
		t.Errorf("2026-05-04: %+v, want missing, unpriced, with 3,510.00 known and the holdings\n%+v", day, want)
	}
	if day := dayOf(t, s, "2026-05-05"); day.Holdings != nil {
		t.Errorf("2026-05-05, not asked for, keeps its holdings: %+v", day.Holdings)
	}
}
