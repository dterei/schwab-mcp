package valuation

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// The sources of coverage that carry a path or name a gap, as the
// coverages view names them (history.ExportCoverage).
const (
	sourceAPI          = "api"
	sourceAPIFile      = "api_file"
	sourceFile         = "file"
	sourceFileUnknown  = "file_unknown"
	sourceFileFiltered = "file_filtered"
)

// covered is a set of days: runs of days, in order, apart and not
// adjacent.
type covered struct {
	runs []dayRun
}

// A dayRun is the days from From to To, both included.
type dayRun struct {
	From, To nytime.Date
}

// coveredBy returns the days that runs cover.
func coveredBy(runs ...dayRun) covered {
	sorted := slices.SortedFunc(slices.Values(runs), func(a, b dayRun) int { return cmp.Compare(a.From, b.From) })
	var c covered
	for _, r := range sorted {
		if r.To < r.From {
			continue
		}
		if n := len(c.runs); n > 0 {
			last := &c.runs[n-1]
			if after, ok := addDays(last.To, 1); r.From <= last.To || ok && r.From == after {
				last.To = max(last.To, r.To)
				continue
			}
		}
		c.runs = append(c.runs, r)
	}
	return c
}

// index returns the index of the last run of c that starts on or before
// d, -1 for none.
func (c covered) index(d nytime.Date) int {
	i, found := slices.BinarySearchFunc(c.runs, d, func(r dayRun, d nytime.Date) int { return cmp.Compare(r.From, d) })
	if !found {
		i--
	}
	return i
}

// every reports whether c covers every day from from to to, as it does
// when from is after to, which are no days.
func (c covered) every(from, to nytime.Date) bool {
	if from > to {
		return true
	}
	i := c.index(from)
	return i >= 0 && c.runs[i].To >= to
}

// has reports whether c covers d.
func (c covered) has(d nytime.Date) bool { return c.every(d, d) }

// run returns the run of c that holds d, and whether one does.
func (c covered) run(d nytime.Date) (dayRun, bool) {
	if i := c.index(d); i >= 0 && c.runs[i].To >= d {
		return c.runs[i], true
	}
	return dayRun{}, false
}

// firstOut returns the first day from from to to that c does not cover,
// and whether there is one.
func (c covered) firstOut(from, to nytime.Date) (nytime.Date, bool) {
	if from > to {
		return "", false
	}
	r, ok := c.run(from)
	if !ok {
		return from, true
	}
	d := mustAddDays(r.To, 1)
	return d, d <= to
}

// lastOut returns the last day from from to to that c does not cover, and
// whether there is one.
func (c covered) lastOut(from, to nytime.Date) (nytime.Date, bool) {
	if from > to {
		return "", false
	}
	r, ok := c.run(to)
	if !ok {
		return to, true
	}
	d := mustAddDays(r.From, -1)
	return d, d >= from
}

// gap returns the run of days around d, a day that c does not cover, that
// c does not cover either: from the day after the run before it, "" when
// there is none, to the day before the run after it, "" when there is
// none.
func (c covered) gap(d nytime.Date) dayRun {
	var g dayRun
	i := c.index(d)
	if i >= 0 {
		g.From = mustAddDays(c.runs[i].To, 1)
	}
	if i+1 < len(c.runs) {
		g.To = mustAddDays(c.runs[i+1].From, -1)
	}
	return g
}

// within returns the days of c from from to to; from "" and to "" leave a
// side open.
func (c covered) within(from, to nytime.Date) covered {
	var out covered
	for _, r := range c.runs {
		if from != "" {
			r.From = max(r.From, from)
		}
		if to != "" {
			r.To = min(r.To, to)
		}
		if r.From <= r.To {
			out.runs = append(out.runs, r)
		}
	}
	return out
}

// minus returns the days of c that o does not cover.
func (c covered) minus(o covered) covered {
	var out covered
	for _, r := range c.runs {
		from := r.From
		for _, x := range o.within(r.From, r.To).runs {
			if from < x.From {
				out.runs = append(out.runs, dayRun{from, mustAddDays(x.From, -1)})
			}
			from = mustAddDays(x.To, 1)
		}
		if from <= r.To {
			out.runs = append(out.runs, dayRun{from, r.To})
		}
	}
	return out
}

// String writes c's runs, each as its first and last day, or its one day,
// in a list.
func (c covered) String() string {
	parts := make([]string, len(c.runs))
	for i, r := range c.runs {
		parts[i] = r.String()
	}
	return joinAnd(parts)
}

// String writes r as its first and last day, or its one day; a side left
// open, "", as the days before or from the other.
func (r dayRun) String() string {
	switch {
	case r.From == "" && r.To == "":
		return "any day of the account"
	case r.From == "":
		return "the days to " + string(r.To)
	case r.To == "":
		return "the days from " + string(r.From) + " on"
	case r.From == r.To:
		return string(r.From)
	}
	return string(r.From) + " to " + string(r.To)
}

// addDays returns n days after d, and whether d is a date. Most of the
// engine's steps through runs of days stay within a month, which it takes
// by rewriting the day's two digits: parsing and formatting a time for each
// step was a large part of the engine's work.
func addDays(d nytime.Date, n int) (nytime.Date, bool) {
	y, m, day, ok := dateParts(d)
	if !ok {
		return "", false
	}
	if to := day + n; 1 <= to && to <= 28 {
		return d[:8] + nytime.Date([]byte{byte('0' + to/10), byte('0' + to%10)}), true
	}
	return nytime.Date(time.Date(y, m, day+n, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)), true
}

// dateParts returns the year, month and day of d, and whether d is a date
// as time.DateOnly writes one, which time.Parse would read.
func dateParts(d nytime.Date) (y int, m time.Month, day int, ok bool) {
	if len(d) != len(time.DateOnly) || d[4] != '-' || d[7] != '-' {
		return 0, 0, 0, false
	}
	var v [3]int
	for i, field := range [][2]int{{0, 4}, {5, 7}, {8, 10}} {
		for _, c := range []byte(d[field[0]:field[1]]) {
			if c < '0' || c > '9' {
				return 0, 0, 0, false
			}
			v[i] = v[i]*10 + int(c-'0')
		}
	}
	y, m, day = v[0], time.Month(v[1]), v[2]
	if m < time.January || m > time.December || day < 1 || day > 28 && day > time.Date(y, m+1, 0, 0, 0, 0, 0, time.UTC).Day() {
		return 0, 0, 0, false
	}
	return y, m, day, true
}

// mustAddDays returns n days after d, a date that the engine has already
// read: a day of a run of coverage or of the series.
func mustAddDays(d nytime.Date, n int) nytime.Date {
	out, ok := addDays(d, n)
	if !ok {
		panic(fmt.Sprintf("valuation: %q is not a date", d))
	}
	return out
}

// carriers are what covers an account's days (D15): the days whose rows a
// path may cross, those that the store holds whole (api and file) or, until
// the sync, takes as the API's coverage (api_file); and the days that
// History files cover whose completeness nothing established, or that are
// filtered, which a path may not cross until you say that the file is
// complete.
//
// Each carrier implies that the day is over: api covers a day only for a
// read sent after it ended, api_file leaves out a file's newest day, and a
// History file's coverage ends the day before an export made on its last
// day.
type carriers struct {
	// covered are the days that api, file or api_file covers, which a path
	// may cross.
	covered covered
	// weak are the days of covered that api_file alone covers: their rows
	// are what transactions -json files gave, which the sync has not
	// established whole (history_not_established).
	weak covered
	// unknown are the days that History files whose completeness nothing
	// established cover (file_unknown), and filtered those that History
	// files filtered by type or symbol cover (file_filtered), each without
	// the days of covered.
	unknown, filtered covered
}

// carriersOf returns the carriers of the account of the id, of coverage,
// the input's.
func carriersOf(coverage []history.ExportCoverage, account int64) carriers {
	var crossed, whole, unknown, filtered []dayRun
	for _, c := range coverage {
		if c.AccountID != account {
			continue
		}
		r := dayRun{c.From, c.To}
		switch c.Source {
		case sourceAPI, sourceFile:
			crossed, whole = append(crossed, r), append(whole, r)
		case sourceAPIFile:
			crossed = append(crossed, r)
		case sourceFileUnknown:
			unknown = append(unknown, r)
		case sourceFileFiltered:
			filtered = append(filtered, r)
		}
	}
	cov := coveredBy(crossed...)
	return carriers{
		covered:  cov,
		weak:     cov.minus(coveredBy(whole...)),
		unknown:  coveredBy(unknown...).minus(cov),
		filtered: coveredBy(filtered...).minus(cov),
	}
}

// gapAt returns why a path does not cross d, a day that no carrier covers;
// back says that the path goes back from a later anchor. The reason is
// not_whole, naming the days around d that no carrier covers, and the
// History files of unknown completeness, or filtered, that cover some of
// them, with the edit that would let a path cross those; or, going back,
// before_history when no carrier covers a day before them: the account's
// history, as the store holds it, starts after them.
func (c carriers) gapAt(d nytime.Date, back bool) Reason {
	g := c.covered.gap(d)
	r := Reason{Code: "not_whole", Text: "no carrier covers " + g.String() + ", so no path crosses it"}
	switch {
	case back && g.From == "" && g.To == "":
		r.Code, r.Text = "before_history", "no carrier covers any day of the account, so its history, as the store holds it, holds none"
	case back && g.From == "":
		r.Code = "before_history"
		r.Text = "no carrier covers a day of the account before " + string(mustAddDays(g.To, 1)) + ", where its history, as the store holds it, starts"
	}
	if u := c.unknown.within(g.From, g.To); len(u.runs) > 0 {
		r.Text += "; History files whose completeness nothing established cover " + u.String() +
			": schwabtx edit F… -completeness complete, of each such file, if it holds every type and symbol"
	}
	if f := c.filtered.within(g.From, g.To); len(f.runs) > 0 {
		r.Text += "; History files filtered by type or symbol cover " + f.String() +
			": schwabtx edit F… -completeness complete, of each such file, if it holds every type and symbol after all; else an export of every type and symbol"
	}
	return r
}

// established returns the note history_not_established of a path that
// crosses the days from from to to, when api_file alone covers some of
// them; else none.
func (c carriers) established(from, to nytime.Date) []Reason {
	w := c.weak.within(from, to)
	if len(w.runs) == 0 {
		return nil
	}
	return []Reason{{
		Code: "history_not_established",
		Text: "its path crosses " + w.String() + ", whose rows only schwabtx transactions -json files give, which the sync has not established whole",
	}}
}
