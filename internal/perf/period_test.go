package perf

import (
	"testing"

	"github.com/dterei/schwab-mcp/internal/nytime"
	"github.com/dterei/schwab-mcp/internal/returns"
	"github.com/dterei/schwab-mcp/internal/valuation"
)

// totalOf returns a series of the days from from to to, as Compute gives
// it for an Ask, whose total has a value on the days valued alone.
func totalOf(from, to nytime.Date, valued ...nytime.Date) *valuation.Series {
	s := &valuation.Series{From: from, To: to}
	for d := from; d <= to; d = after(d, 1) {
		day := valuation.Day{Day: d, Mark: valuation.Missing}
		for _, w := range valued {
			if w == d {
				day.Mark, day.Cents = valuation.Exact, new(int64(100000))
			}
		}
		s.Total = append(s.Total, day)
	}
	return s
}

// A periodCase is a series and an ask of it, and the period that PeriodOf
// picks, as its line writes it.
type periodCase struct {
	name   string
	series *valuation.Series
	ask    Ask
	// fromIs and toIs are the period's, and line its line.
	fromIs, toIs string
	line         string
}

// periodCases are the asks of §4.1 of the design, each of whose ends is
// given or left to its default, over totals that have a value on some
// days of the series, on one, or on none, and over series of one day. Of
// a lone -from, and of a lone -to, a case has the total valued on a day
// nearer to it than the day taken.
func periodCases() []periodCase {
	full := totalOf("2026-03-01", "2026-03-12", "2026-03-03", "2026-03-04", "2026-03-05", "2026-03-06", "2026-03-07", "2026-03-08",
		"2026-03-09", "2026-03-10")
	return []periodCase{
		{
			"the total's first and last day", full,
			Ask{},
			FirstValued, LastValued,
			"from the end of 2026-03-03 to the end of 2026-03-10, 7 days: the first and the last day that the total has a value",
		},
		{
			"both ends given", full,
			Ask{From: "2026-03-04", To: "2026-03-09", Narrowed: true},
			Asked, Asked,
			"from the end of 2026-03-04 to the end of 2026-03-09, 5 days: as -from and -to ask",
		},
		{
			"both ends given, on days without a value", full,
			Ask{From: "2026-03-01", To: "2026-03-12"},
			Asked, Asked,
			"from the end of 2026-03-01 to the end of 2026-03-12, 11 days: as -from and -to ask",
		},
		{
			"both ends one day", full,
			Ask{From: "2026-03-05", To: "2026-03-05"},
			Asked, Asked,
			"from the end of 2026-03-05 to the end of 2026-03-05, 0 days: as -from and -to ask",
		},
		{
			"-from", totalOf("2026-03-05", "2026-03-12", "2026-03-05", "2026-03-06", "2026-03-10"),
			Ask{From: "2026-03-05"},
			Asked, LastValued,
			"from the end of 2026-03-05 to the end of 2026-03-10, 5 days: -from as asked, to the last day after it that the total has a value",
		},
		{
			"-to", totalOf("2026-03-01", "2026-03-08", "2026-03-03", "2026-03-08"),
			Ask{To: "2026-03-08"},
			FirstValued, Asked,
			"from the end of 2026-03-03 to the end of 2026-03-08, 5 days: from the first day before -to that the total has a value, " +
				"to -to as asked",
		},
		{
			"-to, the total valued on several days before it", full,
			Ask{To: "2026-03-12"},
			FirstValued, Asked,
			"from the end of 2026-03-03 to the end of 2026-03-12, 9 days: from the first day before -to that the total has a value, " +
				"to -to as asked",
		},
		{
			"-from, the total valued on it alone", totalOf("2026-03-10", "2026-03-12", "2026-03-10"),
			Ask{From: "2026-03-10"},
			Asked, LastEnded,
			"from the end of 2026-03-10 to the end of 2026-03-12, 2 days: -from as asked; the total has a value on no day after it, so to " +
				"the last day that has ended",
		},
		{
			"-to, the total valued on it alone", totalOf("2026-03-01", "2026-03-03", "2026-03-03"),
			Ask{To: "2026-03-03"},
			FirstReached, Asked,
			"from the end of 2026-03-01 to the end of 2026-03-03, 2 days: the total has a value on no day before -to, so from the first " +
				"day that a snapshot's holdings reach, to -to as asked",
		},
		{
			"-to, the total valued on no day", totalOf("2026-03-01", "2026-03-08"),
			Ask{To: "2026-03-08"},
			FirstReached, Asked,
			"from the end of 2026-03-01 to the end of 2026-03-08, 7 days: the total has a value on no day before -to, so from the first " +
				"day that a snapshot's holdings reach, to -to as asked",
		},
		{
			"-to, a series of one day", totalOf("2026-03-08", "2026-03-08"),
			Ask{To: "2026-03-08"},
			FirstReached, Asked,
			"from the end of 2026-03-08 to the end of 2026-03-08, 0 days: no snapshot's holdings reach a day before -to, so the series is " +
				"that day alone",
		},
		{
			"-from, the last day that has ended", totalOf("2026-03-12", "2026-03-12", "2026-03-12"),
			Ask{From: "2026-03-12"},
			Asked, LastEnded,
			"from the end of 2026-03-12 to the end of 2026-03-12, 0 days: -from as asked, which is the last day that has ended",
		},
		{
			"the total valued on no day", totalOf("2026-03-01", "2026-03-12"),
			Ask{},
			FirstReached, LastEnded,
			"from the end of 2026-03-01 to the end of 2026-03-12, 11 days: the total has a value on no day, so from the first day that a " +
				"snapshot's holdings reach to the last day that has ended",
		},
		{
			"the total valued on one day", totalOf("2026-03-01", "2026-03-12", "2026-03-05"),
			Ask{},
			FirstReached, LastEnded,
			"from the end of 2026-03-01 to the end of 2026-03-12, 11 days: the total has a value on 2026-03-05 only, so from the first day " +
				"that a snapshot's holdings reach to the last day that has ended",
		},
		{
			"a series of one day", totalOf("2026-03-12", "2026-03-12"),
			Ask{},
			FirstReached, LastEnded,
			"from the end of 2026-03-12 to the end of 2026-03-12, 0 days: no snapshot's holdings reach a day before 2026-03-12, the last " +
				"day that has ended, so the series is that day alone",
		},
		{
			"a series of one day, valued", totalOf("2026-03-12", "2026-03-12", "2026-03-12"),
			Ask{Narrowed: true},
			FirstReached, LastEnded,
			"from the end of 2026-03-12 to the end of 2026-03-12, 0 days: no snapshot's holdings reach a day before 2026-03-12, the last " +
				"day that has ended, so the series is that day alone",
		},
	}
}

// PeriodOf keeps an end that the ask gives; takes an end left to its
// default from the days on which the total has a value, the first of them
// strictly before a given -to and the last strictly after a given -from,
// and else from the series' own ends, as it does when neither end is
// given and the total has a value on fewer than two days; and its line
// says which rules chose each end, naming the day on which alone the
// total has a value.
func TestPeriodOf(t *testing.T) {
	t.Parallel()
	for _, tc := range periodCases() {
		p := PeriodOf(tc.series, tc.ask)
		var first, last nytime.Date
		for _, d := range tc.series.Total {
			if d.Cents != nil {
				if first == "" {
					first = d.Day
				}
				last = d.Day
			}
		}
		if p.FromIs != tc.fromIs || p.ToIs != tc.toIs || p.FirstValued != first || p.LastValued != last || p.Narrowed != tc.ask.Narrowed {
			t.Errorf("%s: %+v, want %s and %s, the total valued from %q to %q", tc.name, p, tc.fromIs, tc.toIs, first, last)
		}
		days, _ := returns.Days(p.From, p.To)
		if p.From < tc.series.From || p.To > tc.series.To || p.From > p.To || p.Days != days ||
			(p.FromIs == Asked) != (tc.ask.From != "") || p.FromIs == Asked && p.From != tc.ask.From ||
			(p.ToIs == Asked) != (tc.ask.To != "") || p.ToIs == Asked && p.To != tc.ask.To {
			t.Errorf("%s: %+v is not the ask's period of the series from %s to %s", tc.name, p, tc.series.From, tc.series.To)
		}
		if one := tc.ask.From != "" && tc.ask.From == tc.ask.To || tc.series.From == tc.series.To; (p.From == p.To) != one {
			t.Errorf("%s: a period of %d days", tc.name, p.Days)
		}
		if got := p.Line(); got != tc.line {
			t.Errorf("%s:\n got %s\nwant %s", tc.name, got, tc.line)
		}
	}
}
