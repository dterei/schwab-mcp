package valuation

import (
	"reflect"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// The carriers of an account's days (D15): api, file and api_file carry a
// path, merged where they meet or overlap, and api_file alone is weak; the
// days of History files of unknown completeness, or filtered, carry none,
// and are kept without those that a carrier covers; realized and snapshot
// coverage, and another account's, carry nothing. A day that no carrier
// covers is not_whole, naming the days around it that none covers, and the
// files of unknown completeness and filtered that cover some of them, with
// the edit that would let a path cross them; going back, before the first
// day covered, before_history.
//
// On the paths: a path that crosses a day that api_file alone covers is
// noted history_not_established, naming those days, and one that crosses
// only api days is not. Days that only a History file of unknown
// completeness covers cut off the days behind them, not_whole, naming the
// edit; once the file is said complete, which makes its coverage file, a
// path crosses them.
func TestCarriers(t *testing.T) {
	t.Parallel()
	coverage := []history.ExportCoverage{
		{AccountID: 1, Source: "api", From: "2026-01-01", To: "2026-01-10"},
		{AccountID: 1, Source: "api_file", From: "2026-01-08", To: "2026-01-20"},
		{AccountID: 1, Source: "file", From: "2026-01-25", To: "2026-01-31"},
		{AccountID: 1, Source: "file_unknown", From: "2026-01-21", To: "2026-01-24"},
		{AccountID: 1, Source: "file_unknown", From: "2026-01-28", To: "2026-02-05"},
		{AccountID: 1, Source: "file_filtered", From: "2026-02-06", To: "2026-02-08"},
		{AccountID: 1, Source: "realized", From: "2025-01-01", To: "2026-12-31"},
		{AccountID: 1, Source: "snapshot", From: "2025-01-01", To: "2026-12-31"},
		{AccountID: 2, Source: "api", From: "2025-01-01", To: "2026-12-31"},
	}
	c := carriersOf(coverage, 1)
	want := carriers{
		covered:  covered{runs: []dayRun{{"2026-01-01", "2026-01-20"}, {"2026-01-25", "2026-01-31"}}},
		weak:     covered{runs: []dayRun{{"2026-01-11", "2026-01-20"}}},
		unknown:  covered{runs: []dayRun{{"2026-01-21", "2026-01-24"}, {"2026-02-01", "2026-02-05"}}},
		filtered: covered{runs: []dayRun{{"2026-02-06", "2026-02-08"}}},
	}
	if !reflect.DeepEqual(c, want) {
		t.Errorf("the carriers are\n%+v\nwant\n%+v", c, want)
	}
	unknown := "schwabtx edit F… -completeness complete, of each such file, if it holds every type and symbol"
	for _, g := range []struct {
		day  nytime.Date
		back bool
		want Reason
	}{
		{"2026-01-22", false, Reason{Code: "not_whole", Text: "no carrier covers 2026-01-21 to 2026-01-24, so no path crosses it; " +
			"History files whose completeness nothing established cover 2026-01-21 to 2026-01-24: " + unknown}},
		{"2026-02-07", false, Reason{Code: "not_whole", Text: "no carrier covers the days from 2026-02-01 on, so no path crosses it; " +
			"History files whose completeness nothing established cover 2026-02-01 to 2026-02-05: " + unknown +
			"; History files filtered by type or symbol cover 2026-02-06 to 2026-02-08: schwabtx edit F… -completeness complete, of each such file, " +
			"if it holds every type and symbol after all; else an export of every type and symbol"}},
		{"2025-12-30", true, Reason{Code: "before_history", Text: "no carrier covers a day of the account before 2026-01-01, where its history, as the store holds it, starts"}},
		{"2025-12-30", false, Reason{Code: "not_whole", Text: "no carrier covers the days to 2025-12-31, so no path crosses it"}},
	} {
		if r := c.gapAt(g.day, g.back); !reflect.DeepEqual(r, g.want) {
			t.Errorf("%s, back %v: %+v, want %+v", g.day, g.back, r, g.want)
		}
	}
	if r := carriersOf(nil, 1).gapAt("2026-01-01", true); r.Code != "before_history" ||
		r.Text != "no carrier covers any day of the account, so its history, as the store holds it, holds none" {
		t.Errorf("no coverage: %+v", r)
	}

	at := func(d nytime.Date, hour, minute int) time.Time { return nyAt(t, d, hour, minute) }
	s1 := snapshotOf(t, "S1", 1, at("2026-05-01", 20, 30), 100000)
	now := at("2026-05-06", 12, 0)
	in := covering(inputOf(nil, nil, s1), "api_file", dayRun{"2026-04-20", "2026-04-26"}, dayRun{"2026-05-02", "2026-05-10"})
	s := valued(t, covering(in, "api", dayRun{"2026-04-27", "2026-05-03"}), "2026-04-24", "2026-05-05", now, flat(nil))
	sameDays(t, "api_file's days", s, map[string]string{
		"2026-04-24..2026-04-25": "rebuilt back S1 one_sided history_not_established",
		"2026-04-26..2026-04-30": "rebuilt back S1 one_sided",
		"2026-05-01..2026-05-03": "exact at S1",
		"2026-05-04..2026-05-05": "rebuilt forward S1 one_sided history_not_established",
	})
	if r := reasonOf(t, s, "2026-04-24", "history_not_established"); r.Text !=
		"its path crosses 2026-04-25 to 2026-04-26, whose rows only schwabtx transactions -json files give, which the sync has not established whole" {
		t.Errorf("api_file's days: 2026-04-24's note is %q", r.Text)
	}

	for _, source := range []string{"file_unknown", "file"} {
		in := covering(inputOf(nil, nil, s1), "api", dayRun{"2026-04-20", "2026-04-26"}, dayRun{"2026-04-29", "2026-05-03"})
		s := valued(t, covering(in, source, dayRun{"2026-04-27", "2026-04-28"}), "2026-04-24", "2026-05-01", now, flat(nil))
		want := map[string]string{"2026-04-24..2026-04-30": "rebuilt back S1 one_sided", "2026-05-01": "exact at S1"}
		if source == "file_unknown" {
			want = map[string]string{
				"2026-04-24..2026-04-27": "missing not_whole",
				"2026-04-28..2026-04-30": "rebuilt back S1 one_sided",
				"2026-05-01":             "exact at S1",
			}
			if r := reasonOf(t, s, "2026-04-25", "not_whole"); r.Text != "no carrier covers 2026-04-27 to 2026-04-28, so no path crosses it; "+
				"History files whose completeness nothing established cover 2026-04-27 to 2026-04-28: "+unknown {
				t.Errorf("a History file of unknown completeness: 2026-04-25 is not_whole for %q", r.Text)
			}
		}
		sameDays(t, "a History file whose coverage is "+source, s, want)
	}
}

// addDays gives the date that time's own arithmetic gives, n days after a
// date, for every day of 1999 to 2001 and of 2099 to 2101, 2000's leap day
// and the ends of months among them, by steps within a month and across
// months and years; and it reads as a date only what time.Parse does.
func TestAddDays(t *testing.T) {
	t.Parallel()
	for _, first := range []string{"1999-01-01", "2099-01-01"} {
		start, _ := time.Parse(time.DateOnly, first)
		for day := start; day.Year() < start.Year()+3; day = day.AddDate(0, 0, 1) {
			d := nytime.Date(day.Format(time.DateOnly))
			for _, n := range []int{0, 1, -1, 2, -2, 6, 27, -27, 28, 31, -31, 365, -366, 1000} {
				want := nytime.Date(day.AddDate(0, 0, n).Format(time.DateOnly))
				if got, ok := addDays(d, n); !ok || got != want {
					t.Fatalf("addDays(%s, %d) = %s, %v; want %s", d, n, got, ok, want)
				}
			}
		}
	}
	for _, d := range []nytime.Date{
		"", "2026-1-01", "2026-01-1", "2026/01/01", "2026-00-10", "2026-13-01", "2026-01-00", "2026-01-32", "2026-02-29",
		"2100-02-29", "2026-04-31", "20260-1-01", "2026-01-01 ", "x026-01-01", "2026-0a-01", "2026-01-0a", "+026-01-01",
	} {
		_, err := time.Parse(time.DateOnly, string(d))
		if got, ok := addDays(d, 1); ok || err == nil {
			t.Errorf("addDays(%q, 1) = %s, %v; time.Parse gives %v; want neither to read it", d, got, ok, err)
		}
	}
}
