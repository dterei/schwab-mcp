package valuation

import (
	"cmp"
	"flag"
	"fmt"
	"maps"
	"math"
	"math/big"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nyse"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// seeds is how many truths TestSoundness draws: 4 in CI; make volume
// draws many more.
var seeds = flag.Int("valuation.seeds", 4, "TestSoundness: how many seeds to run")

// The soundness test (DC §9.3 of the design) draws histories as they
// happened, truths, renders each into what the store would read of it, and
// checks the engine's every claim against the truth: on the history as it
// is, and on the history with each error that the engine claims to detect
// made in it, a perturbation. Each rule that the engine gains adds its
// perturbations and its properties.

// A truth is a history of a set of accounts as it happened, over days of
// the NYSE's calendar: what each account held before its history, every
// event that moved its cash or shares, booked on a day and posted by
// Schwab at an instant, and the instants its snapshots were taken. render
// gives what the store would read of it.
type truth struct {
	// from and to are its first and last days, and sessions the NYSE's
	// sessions of them, by date.
	from, to nytime.Date
	sessions map[nytime.Date]nyse.Session
	// ids are its stocks, and closes each one's close of each session from
	// 14 days before from to 14 after to, as it happened, on the basis of
	// its session; priced are those sessions, in order.
	ids    []string
	closes map[string]map[nytime.Date]float64
	priced []nytime.Date
	// split is a split of one of its stocks, nil for none; fund is one of
	// its stocks that is a fund, and no money market fund, "" for none.
	split *trueSplit
	fund  string
	// accounts are its accounts, by id.
	accounts []*trueAccount
	// now is when it is valued: just after the last of its events was
	// posted and the last of its snapshots taken.
	now time.Time
}

// A trueAccount is an account of a truth.
type trueAccount struct {
	id int64
	// opening is what it held before its first event.
	opening holdings
	// events are what moved its cash or shares, by day.
	events []*event
	// snapshots are its snapshots, by when they were taken.
	snapshots []*trueSnapshot
	// coverage is what the coverages view holds of it, runs of api, file
	// and api_file, which carry a path, and of file_unknown, which does
	// not; covered are the runs of those that carry one, whose rows the
	// store holds whole. gap is the days, if any, that its coverage leaves
	// out between its runs, which a History file of unknown completeness
	// covers when unknown says so.
	coverage []history.ExportCoverage
	covered  []dayRun
	gap      dayRun
	unknown  bool
	// credit is the day of the History row that credited its shares on the
	// truth's split, "" for none, as when it held none of the stock then.
	credit nytime.Date
}

// A trueSplit is a split of a stock of a truth, id: from the session ex
// on, each share of before is ratio shares, more than one, and the close
// is on the new basis. Each account that holds the stock then has its
// shares credited by a History row booked on the day that credits gives
// it: the session before ex, as on the payable day; ex; or the second
// session after it, late; posted, as History writes it, "as of" that day
// on the next session's day, at the instant that posted gives as a part
// of the time from 16:00 on its day to the next session's open; no other
// row of the stock is booked between the row and ex. Schwab applies the
// split to the closes of before ex at applied, from ex's open to the close
// of the fifth session after the earliest of the credits, so that a read
// of the stock's prices answered then or later serves them divided by the
// ratio, and one answered before serves every close as it happened, those
// from ex on on the new basis; but undone, the ref of a read that serves
// them so whenever it was answered, as if Schwab had undone the split,
// "" for none. A read answered before applied is answered at before, at
// 20:00 on a session from the third before ex; twoReads says that the
// store holds it, beside the read answered after the truth's last day,
// which then shows the split against it.
type trueSplit struct {
	id       string
	ex       nytime.Date
	applied  time.Time
	ratio    Ratio
	credits  map[int64]nytime.Date
	posted   map[int64]float64
	before   time.Time
	twoReads bool
	undone   string
}

// An event is something that moved an account's cash or shares, rendered
// as a counted row.
type event struct {
	ref, kind string
	// day is the day it is booked on, posted when Schwab posted it, and
	// dated the date History gives as its posted date: posted's, or, for
	// interest posted in the evening, the next session's.
	day, dated nytime.Date
	posted     time.Time
	// moved is what it moved, to the millionth, and price its price a
	// share, 0 for none.
	moved holdings
	price float64
	// api says that it is rendered as an API row, with posted as its time
	// when timed; else as a History row, posted on dated, "as of" day when
	// that is earlier, its quantities written to four places.
	api, timed bool
}

// A trueSnapshot is a snapshot of an account: when it was taken, how far
// its prices are from the closes, as an evening's are, whether Schwab sent
// a cashBalance, and what Schwab's answer left out, for which the engine
// refuses it: its liquidation value (no_liquidation_value) or a position,
// with its figures intact (positions_incomplete); "" for nothing.
type trueSnapshot struct {
	ref           string
	at            time.Time
	drift         float64
	noCashBalance bool
	refuse        string
}

// dateOf returns the calendar date of t, a date at midnight in UTC.
func dateOf(t time.Time) nytime.Date { return nytime.Date(t.Format(time.DateOnly)) }

// mustDays returns n days after d.
func mustDays(t *testing.T, d nytime.Date, n int) nytime.Date {
	t.Helper()
	out, ok := addDays(d, n)
	if !ok {
		t.Fatalf("%q is not a date", d)
	}
	return out
}

// newTruth returns a truth that rnd draws: one to three accounts over 30 to
// 90 days from a day of 2001 to mid-2026, holidays and all, holding two or
// three stocks whose closes walk at random, most times one of them split,
// half the time one of them a fund that trades and is valued at its close
// (drawSplit), each account's shares of it credited by a History row
// booked on the payable day, the ex-date or two days late, "as of" it on
// the next session's day. Each account holds cash and
// some shares before its history, or now and then nothing; trades,
// deposits and withdrawals, dividends, transfers of shares, some of them
// of less than a hundred millionths, and interest move them, in millionths
// of a share, as API rows with a time and without one, and as History
// rows, "as of" an earlier day when posted later, which write four places
// of a quantity, 0.0000 for less than 50 millionths; snapshots are taken
// at 16:05 New York, at 00:05 the next day, as a schedule in Pacific time
// takes them, and now and then in session, at 20:30, before interest
// posted in the evening, and before the open, after a dividend posted that
// morning, and now and then Schwab's answer leaves out the liquidation
// value or a position; and the store's coverage holds every day whole, as
// runs of api, file and api_file, but, now and then, a few days, which a
// History file of unknown completeness covers half the time.
func newTruth(t *testing.T, rnd *rand.Rand) *truth {
	t.Helper()
	start := time.Date(2001, time.January, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, rnd.IntN(9280))
	tr := &truth{
		from: dateOf(start), to: dateOf(start.AddDate(0, 0, 29+rnd.IntN(61))),
		sessions: map[nytime.Date]nyse.Session{}, closes: map[string]map[nytime.Date]float64{},
	}
	sessions, err := nyse.Between(mustDays(t, tr.from, -14), mustDays(t, tr.to, 14))
	if err != nil {
		t.Fatal(err)
	}
	tr.ids = []string{"AAA", "BBB", "CCC"}[:2+rnd.IntN(2)]
	tr.drawSplit(t, sessions, rand.New(rand.NewPCG(uint64(start.Unix()), 7)), rand.New(rand.NewPCG(uint64(start.Unix()), 11)))
	for _, id := range tr.ids {
		tr.closes[id] = map[nytime.Date]float64{}
		p := 20 + rnd.Float64()*280
		for _, s := range sessions {
			p *= 1 + (rnd.Float64()-0.5)*0.04
			if sp := tr.split; sp != nil && id == sp.id && s.Date == sp.ex {
				p = p * float64(sp.ratio.Den) / float64(sp.ratio.Num)
			}
			tr.closes[id][s.Date] = math.Round(p*100) / 100
		}
	}
	for _, s := range sessions {
		tr.priced = append(tr.priced, s.Date)
		if tr.from <= s.Date && s.Date <= tr.to {
			tr.sessions[s.Date] = s
		}
	}
	snapshots := 0
	for id := range int64(1 + rnd.IntN(2)) {
		tr.accounts = append(tr.accounts, tr.account(t, rnd, id+1, &snapshots))
	}
	// Now and then one account more, drawn from a stream of its own, seeded
	// by the first day, so that each seed draws the history it drew before
	// it was added, with it.
	if more := rand.New(rand.NewPCG(uint64(start.Unix()), 3)); more.IntN(3) == 0 {
		tr.accounts = append(tr.accounts, tr.account(t, more, int64(len(tr.accounts)+1), &snapshots))
	}
	for _, a := range tr.accounts {
		for _, e := range a.events {
			tr.now = later(tr.now, e.posted)
		}
		for _, s := range a.snapshots {
			tr.now = later(tr.now, s.at)
		}
	}
	tr.now = tr.now.Add(time.Minute)
	return tr
}

// drawSplit draws, from extra, a stream of its own, seeded by tr's first
// day, so that each seed draws the history it drew before but for the
// closes after the split and what follows from them, and from when,
// another, the instants that the credits were posted and the split
// applied at: three times in four, a
// split of one of tr's stocks, of 2, 3, 3/2 or 4 for 1, whose ex-date is
// one of sessions, those from 14 days before tr's first day to 14 after its
// last, from the fourth of tr's days to the fourth before its last, each
// account's credit booked on the session before it, on it or the second
// after it, and posted from 16:00 that day to the next session's open;
// applied to the closes before it at its open half the time, and else at an
// instant up to the close of the fifth session after the earliest credit; a
// read of its prices answered at 20:00 on a session from the third before
// it, before the split was applied, which the store holds half the time;
// and, half the time, one of tr's other stocks a fund. A reverse split is
// not drawn: History writes it as two rows of two securities (D24), whose
// basis the series leaves to a later version of its rules
// (TestBasisUnhandled).
func (tr *truth) drawSplit(t *testing.T, sessions []nyse.Session, extra, when *rand.Rand) {
	t.Helper()
	var inside []nyse.Session
	for _, s := range sessions {
		if tr.from <= s.Date && s.Date <= tr.to {
			inside = append(inside, s)
		}
	}
	if extra.IntN(4) > 0 && len(inside) > 8 {
		k := 3 + extra.IntN(len(inside)-6)
		ratios := []Ratio{{2, 1}, {3, 1}, {3, 2}, {4, 1}}
		sp := &trueSplit{
			id: tr.ids[extra.IntN(len(tr.ids))], ex: inside[k].Date, applied: inside[k].Open, ratio: ratios[extra.IntN(len(ratios))],
			credits: map[int64]nytime.Date{}, posted: map[int64]float64{},
		}
		first := inside[k+2].Date
		for id := range int64(3) {
			sp.credits[id+1] = inside[k+[]int{-1, 0, 2}[extra.IntN(3)]].Date
			sp.posted[id+1] = when.Float64()
			first = min(first, sp.credits[id+1])
		}
		if when.IntN(2) == 0 {
			// Schwab applies it later than the ex-date's open, but by the close
			// of the fifth session after each credit, by when the engine takes
			// a read to hold it.
			limit := sessionAfter(t, first, splitSessions).Close
			sp.applied = sp.applied.Add(time.Duration(when.Int64N(int64(limit.Sub(sp.applied)))))
		}
		var evenings []time.Time
		for j := k - 3; j < len(inside) && nyAt(t, inside[j].Date, 20, 0).Before(sp.applied); j++ {
			evenings = append(evenings, nyAt(t, inside[j].Date, 20, 0))
		}
		sp.before = evenings[extra.IntN(len(evenings))]
		sp.twoReads = extra.IntN(2) == 0
		tr.split = sp
	}
	if extra.IntN(2) == 0 {
		others := slices.DeleteFunc(slices.Clone(tr.ids), func(id string) bool { return tr.split != nil && id == tr.split.id })
		tr.fund = others[extra.IntN(len(others))]
	}
}

// later returns the later of a and b.
func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// sessionAfter returns the nth session after the date d.
func sessionAfter(t *testing.T, d nytime.Date, n int) nyse.Session {
	t.Helper()
	for {
		d = mustDays(t, d, 1)
		s, ok, err := nyse.On(d)
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			if n--; n == 0 {
				return s
			}
		}
	}
}

// account draws an account of tr, of the id, whose snapshots are numbered
// after the n that tr holds.
func (tr *truth) account(t *testing.T, rnd *rand.Rand, id int64, n *int) *trueAccount {
	t.Helper()
	a := &trueAccount{id: id}
	if rnd.IntN(4) > 0 {
		a.opening.cash = int64(5_000+rnd.IntN(45_000)) * 100
		for _, x := range tr.ids {
			if rnd.IntN(2) == 0 {
				a.opening.addMicros(x, int64(10+rnd.IntN(190))*1_000_000)
			}
		}
	}
	// holding is what a holds after the events drawn so far.
	holding := a.opening.clone()
	apiRefs, fileRefs := 0, 0
	// add adds an event of the day d, posted at, of moved at price, as an
	// API row (timed or not) or a History row, which History dates on the
	// date it was posted.
	add := func(kind string, d nytime.Date, at time.Time, moved holdings, price float64, api, timed bool) *event {
		e := &event{kind: kind, day: d, posted: at, dated: nytime.DateOf(at), moved: moved, price: price, api: api, timed: timed}
		if api {
			apiRefs++
			e.ref = fmt.Sprintf("T%d%04d", id, apiRefs)
		} else {
			fileRefs++
			e.ref = fmt.Sprintf("C%d.%d", id, fileRefs)
		}
		a.events = append(a.events, e)
		holding.add(moved, 1)
		return e
	}
	// source draws whether an event is an API row, and whether it has a
	// time.
	source := func() (api, timed bool) {
		api = rnd.IntN(10) < 6
		return api, api && rnd.IntN(10) > 0
	}
	ny := nytime.NewYork()
	at := func(d nytime.Date, hour, minute int) time.Time {
		day, _ := time.Parse(time.DateOnly, string(d))
		return time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, ny)
	}
	// shoot adds a snapshot taken at when, what Schwab's answer holds drawn
	// from r.
	shoot := func(r *rand.Rand, when time.Time) {
		s := &trueSnapshot{at: when, drift: (r.Float64() - 0.5) * 0.02, noCashBalance: r.IntN(10) == 0}
		switch r.IntN(40) {
		case 0:
			s.refuse = "no_liquidation_value"
		case 1:
			s.refuse = "positions_incomplete"
		}
		a.snapshots = append(a.snapshots, s)
	}
	// more draws the snapshots taken at 20:30 and before the open from a
	// stream of their own, seeded by the account and its first day, so that
	// each seed draws the history it drew before they were added, with them.
	first, _ := time.Parse(time.DateOnly, string(tr.from))
	more := rand.New(rand.NewPCG(uint64(first.Unix()), uint64(id)))
	for d := tr.from; d <= tr.to; d = mustDays(t, d, 1) {
		s, ok := tr.sessions[d]
		if !ok {
			if rnd.IntN(20) == 0 {
				api, timed := source()
				add("Deposit", d, at(d, 10+rnd.IntN(6), rnd.IntN(60)), holdings{cash: int64(100+rnd.IntN(4900)) * 100}, 0, api, timed)
			}
			continue
		}
		// morning says that a dividend of the day was posted in its morning.
		morning := false
		// Events of the session are posted in order through it.
		cursor := s.Open
		during := func() time.Time {
			cursor = cursor.Add(time.Duration(1+rnd.IntN(40)) * time.Minute)
			if !cursor.Before(s.Close) {
				cursor = s.Close.Add(-time.Minute)
			}
			return cursor
		}
		// split says that x is the stock of the truth's split and the day is
		// from its credit to its ex-date, or from its ex-date to its credit,
		// on which no row of it is booked: a row of it there would trade or
		// move old shares that the split credits, or new shares, as a due
		// bill does, which the truth does not draw. Its draws are made, so
		// that the stream draws what it would.
		split := func(x string) bool {
			sp := tr.split
			return sp != nil && x == sp.id && min(sp.ex, sp.credits[id]) <= d && d <= max(sp.ex, sp.credits[id])
		}
		if sp := tr.split; sp != nil && d == sp.credits[id] && holding.micros[sp.id] != 0 {
			// History books the credit "as of" its day and posts it on the next
			// session's day; Schwab posted it from 16:00 on its day to that
			// session's open.
			var moved holdings
			moved.addMicros(sp.id, holding.micros[sp.id]*(sp.ratio.Num-sp.ratio.Den)/sp.ratio.Den)
			next, evening := sessionAfter(t, d, 1), at(d, 16, 0)
			posted := evening.Add(time.Duration(sp.posted[id] * float64(next.Open.Sub(evening))))
			add("Stock Split", d, posted, moved, 0, false, false).dated = next.Date
			a.credit = d
		}
		for range rnd.IntN(3) {
			x := tr.ids[rnd.IntN(len(tr.ids))]
			api, timed := source()
			q := int64(1+rnd.IntN(50)) * 1_000_000
			if rnd.IntN(3) == 0 {
				q += rnd.Int64N(1_000_000)
			}
			sell := holding.micros[x] > 0 && rnd.IntN(3) == 0
			if sell {
				q = holding.micros[x] * int64(1+rnd.IntN(100)) / 100
			}
			if q == 0 {
				continue
			}
			price := math.Round(tr.closes[x][d]*(1+(rnd.Float64()-0.5)*0.01)*10_000) / 10_000
			if x == tr.fund {
				// A fund trades at its net asset value, its close.
				price = tr.closes[x][d]
			}
			cents, _ := holdingCents(q, price, Ratio{1, 1})
			moved, kind := holdings{cash: -cents}, "Buy"
			moved.addMicros(x, q)
			if sell {
				moved, kind = holdings{cash: cents}, "Sell"
				moved.addMicros(x, -q)
			}
			if rnd.IntN(3) == 0 {
				moved.cash -= 65
			}
			if posted := during(); !split(x) {
				add(kind, d, posted, moved, price, api, timed)
			}
		}
		if rnd.IntN(7) == 0 {
			api, timed := source()
			cents := int64(100+rnd.IntN(4900)) * 100
			kind := "Deposit"
			if rnd.IntN(3) == 0 {
				cents, kind = -cents, "Withdrawal"
			}
			add(kind, d, during(), holdings{cash: cents}, 0, api, timed)
		}
		if owned := slices.DeleteFunc(slices.Clone(tr.ids), func(x string) bool { return holding.micros[x] <= 0 }); len(owned) > 0 && rnd.IntN(10) == 0 {
			x := owned[rnd.IntN(len(owned))]
			cents, _ := holdingCents(holding.micros[x], 0.05+rnd.Float64()*0.95, Ratio{1, 1})
			api, timed := source()
			posted := at(d, 7, rnd.IntN(120))
			if !api && rnd.IntN(2) == 0 {
				// "As of" its day, posted in a later session's day.
				posted = at(sessionAfter(t, d, 1+rnd.IntN(3)).Date, 8+rnd.IntN(7), rnd.IntN(60))
			}
			add("Dividend", d, posted, holdings{cash: cents}, 0, api, timed)
			morning = nytime.DateOf(posted) == d
		}
		if rnd.IntN(16) == 0 {
			x := tr.ids[rnd.IntN(len(tr.ids))]
			api, timed := source()
			q := int64(1+rnd.IntN(20)) * 1_000_000
			switch {
			case rnd.IntN(4) == 0:
				q = 1 + rnd.Int64N(99)
			case holding.micros[x] > 0 && rnd.IntN(2) == 0:
				q = -(holding.micros[x] / 2)
			}
			if q != 0 {
				var moved holdings
				moved.addMicros(x, q)
				if posted := during(); !split(x) {
					add("Journal", d, posted, moved, 0, api, timed)
				}
			}
		}
		evening := false
		if rnd.IntN(16) == 0 {
			// Interest, posted in the evening; History dates it on the next
			// session, "as of" its day.
			api, timed := source()
			e := add("Credit Interest", d, at(d, 21, rnd.IntN(30)), holdings{cash: int64(1 + rnd.IntN(2000))}, 0, api, timed)
			e.dated = sessionAfter(t, d, 1).Date
			evening = true
		}
		var shots []time.Time
		if rnd.IntN(10) < 4 {
			shots = append(shots, at(d, 16, 5))
		}
		if rnd.IntN(10) < 2 {
			shots = append(shots, at(mustDays(t, d, 1), 0, 5))
		}
		if rnd.IntN(20) == 0 {
			shots = append(shots, s.Open.Add(30*time.Minute+time.Duration(rnd.Int64N(int64(s.Close.Sub(s.Open)-time.Hour)))))
		}
		for _, when := range shots {
			shoot(rnd, when)
		}
		shots = nil
		if morning && more.IntN(2) == 0 || !morning && more.IntN(20) == 0 {
			// Before the open, as a run missed in the evening is made when the
			// computer wakes: half the time on a day whose dividend was posted
			// that morning, which it then holds, else now and then.
			shots = append(shots, at(d, 9, more.IntN(30)))
		}
		if evening && more.IntN(2) == 0 || !evening && more.IntN(20) == 0 {
			// At 20:30: half the time on a day of interest posted in the
			// evening, which comes after it, else now and then.
			shots = append(shots, at(d, 20, 30))
		}
		for _, when := range shots {
			shoot(more, when)
		}
	}
	if len(a.snapshots) < 2 {
		dates := slices.Sorted(maps.Keys(tr.sessions))
		for _, d := range []nytime.Date{dates[0], dates[len(dates)-1]} {
			a.snapshots = append(a.snapshots, &trueSnapshot{at: at(d, 16, 5)})
		}
	}
	slices.SortStableFunc(a.snapshots, func(x, y *trueSnapshot) int { return x.at.Compare(y.at) })
	a.snapshots = slices.CompactFunc(a.snapshots, func(x, y *trueSnapshot) bool { return x.at.Equal(y.at) })
	for _, s := range a.snapshots {
		*n++
		s.ref = fmt.Sprintf("S%d", *n)
	}
	// The coverage runs from a week before the history to two weeks after
	// it, past every posting, cut into runs of api, file and api_file at up
	// to two days.
	before, after := mustDays(t, tr.from, -7), mustDays(t, tr.to, 14)
	cuts := []nytime.Date{before}
	for range rnd.IntN(3) {
		cuts = append(cuts, mustDays(t, tr.from, rnd.IntN(30)))
	}
	slices.Sort(cuts)
	cuts = slices.Compact(cuts)
	masked := fmt.Sprintf("...%03d", id)
	for i, from := range cuts {
		to := after
		if i+1 < len(cuts) {
			to = mustDays(t, cuts[i+1], -1)
		}
		source := []string{sourceAPI, sourceFile, sourceAPIFile}[rnd.IntN(3)]
		a.coverage = append(a.coverage, history.ExportCoverage{AccountID: id, Account: masked, Source: source, From: from, To: to})
	}
	if rnd.IntN(3) == 0 {
		start := mustDays(t, tr.from, 1+rnd.IntN(25))
		a.gap = dayRun{start, mustDays(t, start, rnd.IntN(4))}
		a.coverage = uncover(t, a.coverage, id, a.gap)
		if a.unknown = rnd.IntN(2) == 0; a.unknown {
			a.coverage = append(a.coverage, history.ExportCoverage{
				AccountID: id, Account: masked, Source: sourceFileUnknown, From: a.gap.From, To: a.gap.To,
			})
		}
	}
	for _, c := range a.coverage {
		if c.Source != sourceFileUnknown {
			a.covered = append(a.covered, dayRun{c.From, c.To})
		}
	}
	return a
}

// uncover returns cov without the days of g in the account's runs.
func uncover(t *testing.T, cov []history.ExportCoverage, account int64, g dayRun) []history.ExportCoverage {
	t.Helper()
	var out []history.ExportCoverage
	for _, c := range cov {
		if c.AccountID != account || c.To < g.From || c.From > g.To {
			out = append(out, c)
			continue
		}
		if c.From < g.From {
			x := c
			x.To = mustDays(t, g.From, -1)
			out = append(out, x)
		}
		if c.To > g.To {
			x := c
			x.From = mustDays(t, g.To, 1)
			out = append(out, x)
		}
	}
	return out
}

// heldAt returns what a held at the instant t: its opening holdings and
// what every event posted at or before t moved.
func (a *trueAccount) heldAt(t time.Time) holdings {
	h := a.opening.clone()
	for _, e := range a.events {
		if !e.posted.After(t) {
			h.add(e.moved, 1)
		}
	}
	return h
}

// render returns what the store would read of tr.
func (tr *truth) render(t *testing.T) *history.ValuationInput {
	t.Helper()
	in := &history.ValuationInput{Instruments: map[string]history.ValInstrument{}, Prices: map[string]*history.ValPrices{}}
	for i, id := range tr.ids {
		in.Instruments[id] = history.ValInstrument{ID: id, Kind: "stock", Symbol: id, AssetType: "EQUITY", Multiplier: 1}
		if id == tr.fund {
			in.Instruments[id] = history.ValInstrument{ID: id, Kind: "stock", Symbol: id, AssetType: mutualFund, Multiplier: 1}
		}
		in.Prices[id] = tr.reads(t, i, id, tr.split != nil && id == tr.split.id && tr.split.twoReads)
	}
	for _, a := range tr.accounts {
		masked := fmt.Sprintf("...%03d", a.id)
		in.Accounts = append(in.Accounts, history.ValAccount{ID: a.id, Masked: masked, Label: "Schwab " + masked, Type: "MARGIN"})
		for _, e := range a.events {
			in.Rows = append(in.Rows, e.row(a.id))
		}
		for _, s := range a.snapshots {
			in.Snapshots = append(in.Snapshots, tr.snapshot(t, a, s))
		}
		in.Coverage = append(in.Coverage, a.coverage...)
	}
	slices.SortStableFunc(in.Rows, func(x, y history.ValRow) int {
		return cmp.Or(strings.Compare(string(x.Day), string(y.Day)), x.Time.Compare(y.Time), cmp.Compare(x.AccountID, y.AccountID),
			strings.Compare(x.Ref, y.Ref))
	})
	return in
}

// reads returns the prices of the stock id, the ith of tr's, as the store
// reads them: its read answered after tr's last day, P and i+1, the basis
// read; and, when before says so, the read of the split's stock answered
// before Schwab applied the split, P and one more than tr's stocks, which
// the basis read shows the split against, as history.CompareCloses gives
// it.
func (tr *truth) reads(t *testing.T, i int, id string, before bool) *history.ValPrices {
	t.Helper()
	after := tr.readAt(t, fmt.Sprintf("P%d", i+1), id, tr.answered(t))
	if !before {
		return after
	}
	return revised(tr.readAt(t, fmt.Sprintf("P%d", len(tr.ids)+1), id, tr.split.before), after)
}

// answered returns when each read of tr's stocks answered after its last
// day was answered: at 07:00 New York on the day after the last session
// that tr prices, when Schwab had settled each candle.
func (tr *truth) answered(t *testing.T) time.Time {
	t.Helper()
	return nyAt(t, mustDays(t, tr.priced[len(tr.priced)-1], 1), 7, 0)
}

// readAt returns the closes of the stock id as the store reads one read of
// its prices, of the ref, that asked for every day from 14 days before tr's
// first day to 14 after its last and that Schwab answered at answered: of
// tr's sessions of those days that had closed by then, the closes as the
// read served them (served), each stamped at midnight in Chicago, 01:00
// New York, on its session's day.
func (tr *truth) readAt(t *testing.T, ref, id string, answered time.Time) *history.ValPrices {
	t.Helper()
	return tr.readFrom(t, ref, id, mustDays(t, tr.from, -14), answered)
}

// readFrom returns the closes of the stock id as readAt does, of a read
// that asked for the days from first on.
func (tr *truth) readFrom(t *testing.T, ref, id string, first nytime.Date, answered time.Time) *history.ValPrices {
	t.Helper()
	last, err := nyse.LastClosed(answered)
	if err != nil {
		t.Fatal(err)
	}
	closes := map[nytime.Date]float64{}
	for _, s := range tr.priced {
		if first <= s && s <= last.Date {
			closes[s] = tr.served(id, s, tr.holds(ref, answered))
		}
	}
	return readOf(t, ref, first, mustDays(t, tr.to, 14), answered, closes)
}

// holds reports whether the read of the ref, answered at answered, of the
// prices of the truth's split's stock holds the split: it was answered
// from the instant Schwab applied it on, and is not the read that undoes
// it.
func (tr *truth) holds(ref string, answered time.Time) bool {
	sp := tr.split
	return sp != nil && !answered.Before(sp.applied) && ref != sp.undone
}

// served returns the close of the session s of the stock id as a read of
// its prices serves it, which holds the split of the truth when holds says
// so: the truth's, divided by the ratio of the split of id when s is before
// its ex-date and the read holds the split, since Schwab adjusts its closes
// for splits (RP §2.4).
func (tr *truth) served(id string, s nytime.Date, holds bool) float64 {
	c := tr.closes[id][s]
	if sp := tr.split; sp != nil && id == sp.id && s < sp.ex && holds {
		return c * float64(sp.ratio.Den) / float64(sp.ratio.Num)
	}
	return c
}

// basis returns B of the truth (D21) of what the account a held of the
// stock id at the end of the day d, its prices read by a read that holds
// the split of the truth when holds says so: what, times the quantity as
// held and the close as the read serves it, is what the account held worth
// at the close as it happened. Of the split's stock, the quantity is on
// the new basis from the day of a's credit on, or, of an account with no
// credit, which held none of the stock then, from the day that it would
// have had it on; the close as it happened from the ex-date on; and the
// close as the read serves it of a session before the ex-date is on the
// new basis when the read holds the split. B is the ratio for a quantity
// on the old basis and a close on the new, and its inverse for the other
// way round; else 1.
func (tr *truth) basis(t *testing.T, a *trueAccount, id string, d nytime.Date, holds bool) Ratio {
	t.Helper()
	sp := tr.split
	if sp == nil || id != sp.id {
		return Ratio{1, 1}
	}
	credit := cmp.Or(a.credit, sp.credits[a.id])
	oldQuantity, oldClose := d < credit, tr.sessionOf(t, d) < sp.ex && !holds
	switch {
	case oldQuantity && !oldClose:
		return sp.ratio
	case !oldQuantity && oldClose:
		return Ratio{sp.ratio.Den, sp.ratio.Num}
	}
	return Ratio{1, 1}
}

// row returns e as a counted row of the account: of an API row, what it
// moved; of a History row, its quantities written to four places, rounded
// half away from zero.
func (e *event) row(account int64) history.ValRow {
	x := history.ValRow{
		AccountID: account, Ref: e.ref, Kind: e.kind, Day: e.day, AmountCents: new(e.moved.cash),
		Source: "file", CountedWhy: "file", Category: strings.ToLower(e.kind),
	}
	if e.api {
		x.Source, x.CountedWhy, x.Status = "api", "api", "VALID"
		if e.timed {
			x.Time = e.posted
		}
	} else {
		x.PostedDay = e.dated
	}
	for _, id := range slices.Sorted(maps.Keys(e.moved.micros)) {
		q := e.moved.micros[id]
		if !e.api {
			// The remainder of a hundred, added again, carries to the next
			// hundred away from zero when it is half of one or more.
			q = (q + q%100) / 100 * 100
		}
		m := history.ValMove{Instrument: id, Micros: new(q)}
		if e.price > 0 {
			m.Price = new(e.price)
		}
		x.Moves = append(x.Moves, m)
	}
	return x
}

// snapshot returns s, of a, as the store reads a snapshot: its market date
// and session from the calendar; a position of each instrument a held at
// s's instant, its market value at the close of its session, moved by s's
// drift, to the cent, but a fund's, a MUTUAL_FUND at its close, its net
// asset value; its cash; and Schwab's figures of them, each rounded
// to the cent once from the sum of the market values before they were
// rounded, so that the positions' market values sum to the holding
// figures, and the liquidation value less them to the cash, within a cent
// a position. What s's answer leaves out is left out: the liquidation
// value, or the position of the largest market value, when that is at
// least 2 cents a position, so that Schwab's figures show it.
func (tr *truth) snapshot(t *testing.T, a *trueAccount, s *trueSnapshot) history.ValSnapshot {
	t.Helper()
	h := a.heldAt(s.at)
	v := history.ValSnapshot{Ref: s.ref, AccountID: a.id, FetchedAt: s.at.UTC()}
	last, err := nyse.LastClosed(s.at)
	if err != nil {
		t.Fatal(err)
	}
	v.MarketDate = last.Date
	session := last.Date
	if during, ok := nyse.During(s.at); ok {
		v.InSessionDate, session = during.Date, during.Date
	}
	// long and short are the positions' market values in cents, before
	// they are rounded, and largest the position of the largest, in cents
	// rounded.
	var long, short float64
	largest, largestCents := -1, int64(0)
	for _, id := range tr.ids {
		q := h.micros[id]
		if q == 0 {
			continue
		}
		value := float64(q) / 1e6 * tr.closes[id][session] * (1 + s.drift) * 100
		p := history.ValPosition{Instrument: id, Symbol: id, AssetType: "EQUITY", MarketValue: new(math.Round(value) / 100)}
		if id == tr.fund {
			// A fund is valued at its net asset value, its close.
			value = float64(q) / 1e6 * tr.closes[id][session] * 100
			p.AssetType, p.MarketValue = mutualFund, new(math.Round(value)/100)
		}
		if q > 0 {
			p.LongMicros, p.ShortMicros = new(q), new(int64(0))
			long += value
		} else {
			p.LongMicros, p.ShortMicros = new(int64(0)), new(-q)
			short += value
		}
		if cents := abs(int64(math.Round(value))); cents > largestCents {
			largest, largestCents = len(v.Positions), cents
		}
		v.Positions = append(v.Positions, p)
	}
	v.LiquidationCents = new(h.cash + int64(math.Round(long+short)))
	v.Figures = map[string]*int64{
		"liquidationValue": v.LiquidationCents, "longMarketValue": new(int64(math.Round(long))),
		"shortMarketValue": new(int64(math.Round(short))), "mutualFundValue": new(int64(0)), "longOptionMarketValue": new(int64(0)),
		"shortOptionMarketValue": new(int64(0)), "bondValue": new(int64(0)), "moneyMarketFund": new(int64(0)), "savings": new(int64(0)),
	}
	if !s.noCashBalance {
		v.CashBalanceCents = new(h.cash)
		v.Figures["cashBalance"] = v.CashBalanceCents
	}
	switch s.refuse {
	case "no_liquidation_value":
		v.LiquidationCents = nil
		delete(v.Figures, "liquidationValue")
	case "positions_incomplete":
		if largest >= 0 && largestCents >= 2*int64(len(v.Positions)) {
			v.Positions = slices.Delete(v.Positions, largest, largest+1)
		}
	}
	return v
}

// refusal returns the code by which the engine refuses x, the anchor of s,
// a snapshot of a, or "" when it admits it: what snapshot left out of the
// store's view of s.
func refusal(a *trueAccount, s *trueSnapshot, x *anchor) string {
	switch {
	case s.refuse == "no_liquidation_value",
		s.refuse == "positions_incomplete" && len(x.snap.Positions) < len(a.heldAt(s.at).micros):
		return s.refuse
	}
	return ""
}

// An outcome is what the engine makes of an input: the input, its
// accounts, each one's stretches, by id, and the series of its days, which
// options asked for.
type outcome struct {
	input     *history.ValuationInput
	accounts  map[int64]*account
	stretches map[int64][]Stretch
	series    *Series
	options   Options
}

// stretchOutcome returns what the engine makes of in but its days: its
// accounts and stretches.
func stretchOutcome(t *testing.T, in *history.ValuationInput) *outcome {
	t.Helper()
	o := &outcome{input: in, accounts: accounts(t, in), stretches: map[int64][]Stretch{}}
	for id, a := range o.accounts {
		o.stretches[id] = a.stretches
	}
	return o
}

// outcomeOf returns what the engine makes of in, a rendering of tr, with
// its series from 10 days before tr's first day to the last day ended at
// tr's now, priced by the prices step from in's reads of prices and its
// snapshots, every day's holdings kept.
func outcomeOf(t *testing.T, tr *truth, in *history.ValuationInput) *outcome {
	t.Helper()
	o := stretchOutcome(t, in)
	from := mustDays(t, tr.from, -10)
	var keep []nytime.Date
	for d := from; d <= lastEnded(tr.now); d = mustDays(t, d, 1) {
		keep = append(keep, d)
	}
	o.options = Options{From: from, Now: tr.now, Holdings: keep}
	var err error
	if o.series, err = Compute(in, o.options); err != nil {
		t.Fatal(err)
	}
	return o
}

// misplaced returns the events of a that the engine, whose counted rows
// are rows, places on the other side of the instant t from where Schwab
// posted them, and what that puts the opening holdings of an anchor
// fetched at t off by. An event of no row, one dropped, is placed nowhere.
func (a *trueAccount) misplaced(rows map[string]*row, t time.Time) ([]*event, holdings) {
	var out []*event
	var off holdings
	for _, e := range a.events {
		r := rows[e.ref]
		if r == nil {
			continue
		}
		before, _ := r.postedBy(t)
		if truly := !e.posted.After(t); before == truly {
			continue
		} else if truly {
			off.add(e.moved, 1)
		} else {
			off.add(e.moved, -1)
		}
		out = append(out, e)
	}
	return out, off
}

// standsFor returns the session whose holdings a snapshot taken at holds:
// the session under way, or else the last closed.
func standsFor(t *testing.T, at time.Time) nytime.Date {
	t.Helper()
	if s, ok := nyse.During(at); ok {
		return s.Date
	}
	s, err := nyse.LastClosed(at)
	if err != nil {
		t.Fatal(err)
	}
	return s.Date
}

// heldThrough returns the last day whose rows a snapshot taken at may
// hold: the day it was taken, when that is a session's day and it was
// taken from 04:00, before the session opened, whose rows posted before
// then it holds; else the session it stands for. Before 04:00 only fills
// of the overnight session may have posted that day, which the truth does
// not draw.
func heldThrough(t *testing.T, at time.Time) nytime.Date {
	t.Helper()
	day, taken := standsFor(t, at), nytime.DateOf(at)
	if _, ok, err := nyse.On(taken); err != nil {
		t.Fatal(err)
	} else if ok && taken > day && at.In(nytime.NewYork()).Hour() >= 4 {
		return taken
	}
	return day
}

// carried returns the runs of in's coverage of the account of the id that
// carry a path: api, file and api_file.
func carried(in *history.ValuationInput, id int64) []dayRun {
	var out []dayRun
	for _, c := range in.Coverage {
		if c.AccountID == id && (c.Source == sourceAPI || c.Source == sourceFile || c.Source == sourceAPIFile) {
			out = append(out, dayRun{c.From, c.To})
		}
	}
	return out
}

// coversAll reports whether runs cover every day from from to to, day by
// day.
func coversAll(t *testing.T, runs []dayRun, from, to nytime.Date) bool {
	t.Helper()
	for d := from; d <= to; d = mustDays(t, d, 1) {
		if !slices.ContainsFunc(runs, func(r dayRun) bool { return r.From <= d && d <= r.To }) {
			return false
		}
	}
	return true
}

// rowsOf returns a's counted rows by ref.
func rowsOf(a *account) map[string]*row {
	out := map[string]*row{}
	for _, r := range slices.Concat(a.rows, a.unknown) {
		out[r.Ref] = r
	}
	return out
}

// A perturbation is an error that the store can hold of a truth, made at
// one counted row: the stretch whose anchors' fetches the row was posted
// between must show it, when it can, and every other stretch must be as
// it was.
type perturbation struct {
	name string
	// fits reports whether it can be made at e's row.
	fits func(e *event) bool
	// make makes it in in, at in.Rows[i], drawing from rnd, and returns
	// what it adds to Δ of the row's stretch: what the row's counted moves
	// that the store reads exactly no longer take from it.
	make func(rnd *rand.Rand, in *history.ValuationInput, i int) holdings
	// always says that the stretch shows it whatever it adds to Δ; else
	// the stretch shows it only when Δ is then beyond its tolerance.
	always bool
	// shows says what s, the stretch over the row of ref, whose tolerance
	// is tol, lacks to show it; "" when it shows it.
	shows func(s Stretch, ref string, tol tolerance) string
}

// disagrees is what a stretch shows of an error in what its rows moved.
func disagrees(s Stretch, _ string, _ tolerance) string {
	if s.Agrees {
		return "it agrees"
	}
	return ""
}

// unknownRow is what a stretch shows of a row of unknown amount or
// quantity posted inside it.
func unknownRow(s Stretch, ref string, _ tolerance) string {
	if s.Crossable || s.Agrees {
		return "it is crossable or agrees"
	}
	if !slices.ContainsFunc(s.Candidates, func(c Candidate) bool { return c.Ref == ref && c.Why == "unknown_row" }) {
		return "the row is no candidate"
	}
	return ""
}

// sign returns 1 or -1, as rnd draws.
func sign(rnd *rand.Rand) int64 { return int64(1 - 2*rnd.IntN(2)) }

// movedOf returns what x moves that the store reads exactly.
func movedOf(x history.ValRow) holdings {
	var h holdings
	if x.AmountCents != nil {
		h.cash = *x.AmountCents
	}
	for _, m := range x.Moves {
		if m.Micros != nil {
			h.addMicros(m.Instrument, *m.Micros)
		}
	}
	return h
}

// perturbations are the errors that the engine claims to detect.
var perturbations = []perturbation{
	{
		name: "a row dropped",
		fits: func(*event) bool { return true },
		make: func(_ *rand.Rand, in *history.ValuationInput, i int) holdings {
			added := movedOf(in.Rows[i])
			in.Rows = slices.Delete(in.Rows, i, i+1)
			return added
		},
		shows: disagrees,
	},
	{
		name: "a row doubled",
		fits: func(*event) bool { return true },
		make: func(_ *rand.Rand, in *history.ValuationInput, i int) holdings {
			x := in.Rows[i]
			x.Ref += "x"
			in.Rows = slices.Insert(in.Rows, i+1, x)
			return negated(movedOf(x))
		},
		shows: disagrees,
	},
	{
		name: "a wrong amount",
		fits: func(*event) bool { return true },
		make: func(rnd *rand.Rand, in *history.ValuationInput, i int) holdings {
			wrong := sign(rnd) * (100 + rnd.Int64N(100_000))
			in.Rows[i].AmountCents = new(*in.Rows[i].AmountCents + wrong)
			return holdings{cash: -wrong}
		},
		shows: disagrees,
	},
	{
		name: "a wrong quantity",
		fits: func(e *event) bool { return len(e.moved.micros) > 0 },
		make: func(rnd *rand.Rand, in *history.ValuationInput, i int) holdings {
			moves := slices.Clone(in.Rows[i].Moves)
			wrong := sign(rnd) * (10_000 + rnd.Int64N(5_000_000))
			moves[0].Micros = new(*moves[0].Micros + wrong)
			in.Rows[i].Moves = moves
			var added holdings
			added.addMicros(moves[0].Instrument, -wrong)
			return added
		},
		shows: disagrees,
	},
	{
		name: "an unknown amount",
		fits: func(*event) bool { return true },
		make: func(_ *rand.Rand, in *history.ValuationInput, i int) holdings {
			added := holdings{cash: *in.Rows[i].AmountCents}
			in.Rows[i].AmountCents = nil
			return added
		},
		always: true,
		shows:  unknownRow,
	},
	{
		name: "an unknown quantity",
		fits: func(e *event) bool { return len(e.moved.micros) > 0 },
		make: func(_ *rand.Rand, in *history.ValuationInput, i int) holdings {
			moves := slices.Clone(in.Rows[i].Moves)
			var added holdings
			added.addMicros(moves[0].Instrument, *moves[0].Micros)
			moves[0].Micros = nil
			in.Rows[i].Moves = moves
			return added
		},
		always: true,
		shows:  unknownRow,
	},
	{
		// Beside the row held out, its mirror, of the opposite sign, is held
		// out too: counting it would take Δ further from 0.
		name: "a row held out",
		fits: func(e *event) bool { return !e.api },
		make: func(_ *rand.Rand, in *history.ValuationInput, i int) holdings {
			x := in.Rows[i]
			x.CountedWhy, x.Flags = "held_out", []string{"held_out"}
			in.Rows = slices.Delete(in.Rows, i, i+1)
			mirror := x
			mirror.Ref += "-"
			mirror.AmountCents = new(-*x.AmountCents)
			mirror.Moves = slices.Clone(x.Moves)
			for k, m := range mirror.Moves {
				mirror.Moves[k].Micros = new(-*m.Micros)
			}
			in.Uncounted = append(in.Uncounted, x, mirror)
			return movedOf(x)
		},
		shows: func(s Stretch, ref string, tol tolerance) string {
			if s.Agrees {
				return "it agrees"
			}
			if !slices.ContainsFunc(s.Candidates, func(c Candidate) bool { return c.Ref == ref && c.Why == "held_out" && c.Explains }) {
				return "the row is no candidate that explains it"
			}
			// With no other candidate, and Δ beyond the cash tolerance by the
			// row's cash, neither the mirror alone nor the two together can
			// explain Δ.
			if len(s.Candidates) == 2 && abs(s.CashCents) > tol.cash &&
				slices.ContainsFunc(s.Candidates, func(c Candidate) bool { return c.Ref == ref+"-" && c.Explains }) {
				return "its mirror, of the opposite sign, explains it"
			}
			return ""
		},
	},
}

// The engine is sound on histories drawn at random (DC §9.3): what it
// claims of a truth rendered as the store would read it is the truth's.
//
// On the history as it is, every snapshot is admitted, for the session it
// holds, with what the account held when it was taken, its cash exact
// when Schwab sent a cashBalance and within a cent a position of it when
// not, but for one whose answer left out its liquidation value, or a
// position that Schwab's figures show, which is refused for it. Each
// anchor's opening holdings are what the account held before its history,
// their cash off by as much as the anchor's, and each instrument within 50
// millionths for each History row of it that the anchor places before its
// fetch: but for rows that the anchor places by assumption, posted inside
// their window on the other side of its fetch than they were, which it
// notes as posting_assumed, by exactly what they moved. Those are rows
// posted in the evening (R4's interest "as of" the day before a 00:05
// snapshot, or posted after a 16:05 one, and a split's credit "as of" its
// day, posted before the next session's open), or anchors taken in session: one
// taken at or after 16:00 New York, or before 09:30, misplaces no row
// posted in the session of its posted date. The stretches join the
// admitted anchors, a refused snapshot's neighbours among them. A stretch
// is crossable when every day is covered from its first anchor's market
// date to the last day whose rows its second may hold, the day that one
// was taken when it was taken from 04:00 before a session opened, and only
// then; what its rows do not explain is what its anchors' misplaced rows
// put them off by, within its tolerance, so that it agrees when neither
// misplaces one; when it does not agree, the rows misplaced are its
// candidates, and when one or two of them put it off, each explains it.
//
// Of each day of the series, from 10 days before the history to the last
// day ended when it is valued, priced by the prices step from one read of
// each stock's daily prices that served the truth's closes, those of the
// split's stock before its ex-date divided by its ratio, and, half the
// time, beside it a read answered before Schwab applied the split, which
// the split of its closes shows the split against, every exact and rebuilt
// day rests on the rows of covered days only, those its path
// crosses and, from an anchor taken from 04:00 before a session opened,
// every day after it to that session's, as on a dividend posted that
// morning; an exact day's anchor was taken outside a session, and stands
// for the day's last session. Every exact and rebuilt day holds what the
// account held at the end of the day, each instrument within 50 millionths
// for each History row of it on its path from the anchor to the day, and
// the truth's cash, off by exactly what the anchor's cash is off, a cent a
// position at most when it is the liquidation value less the positions'
// market values; its value is the truth's within those bounds at the day's
// closes, as the read served them, times B of the truth (D21), each rounded
// up to the cent, so that an exact day's, whose path holds no row but
// those of its window, posted between its anchor's fetch and its end, as a
// split's credit posted that evening is, is the truth's to the cent when
// that window holds no History row of a stock. Each stock that it holds is priced by the close of
// its last session, never another's, at the truth's B, nor by an anchor's
// mark while the read served that close, but a fund's whose closes are not
// verified. A holding that the day takes as 0
// (dust) is within those bounds of 0 as the path rebuilt it, its note
// naming that many History rows, and is held to the truth as the path
// rebuilt it: the truth may be up to twice the bounds from 0, as a few
// partial sales by History rows leave it. An exact or rebuilt day is noted
// history_not_established when its path crosses a day that api_file alone
// covers, and only then. A day whose anchor misplaces a row is held to the
// truth as well, and is missing: its doubt of R4, posting_assumed, which no
// stretch settles, leaves every path from the anchor to none. Of an
// account whose coverage leaves out no day, no day from the day before its
// first covered day to the last is missing but the days of a crossable
// stretch that does not agree because an anchor misplaces a row, the days
// of the paths from an anchor that places a row by assumption that no
// stretch settles, posting_assumed, and every day when none of its
// snapshots is admitted; that first day is
// noted empty_before_history when the account held nothing before its
// history and its anchor's cash is the truth's, and only then, and the days
// before it are before_history. Of an account whose coverage leaves out a
// few days, every missing day is not_whole, naming those days, with the
// edit that says complete the History file of unknown completeness that
// covers them, if one does; before_history; disagrees or posting_assumed,
// as before. And a
// day may be missing for the basis of the split's stock of an account that
// held it only before the split, which needs no credit and whose B leaves
// its old shares on the old basis (split_without_row, or a check that
// fails); for the ratio of a credit of less than a share, which more than
// one ratio fits, or between the anchors either side of it that place it
// with certainty, whose rows do not explain what they held of the stock,
// or with none that does (split_ratio_unknown); or for a fund that no
// trade and no snapshot verifies (fund_unverified).
//
// Each perturbation, made at a row posted between the anchors of a
// crossable stretch that agrees, and placed by neither by assumption,
// moves that stretch's Δ by what it adds to it, shows in that stretch,
// and leaves every other as it was: a row dropped, doubled, of a wrong
// amount or of a wrong quantity makes it disagree; a row of unknown amount
// or of unknown quantity makes it uncrossable, with the row a candidate; a
// History row held out makes it disagree, the row a candidate that
// explains it, and its mirror, held out beside it, none that does. A
// perturbation that leaves Δ within the stretch's tolerance cannot show,
// so it is not counted as made: a dividend of a few cents, or a sale of a
// few millionths.
//
// Then the days show what breaks or voids a path (D15-D18), and no day of
// a perturbed history that shows the error is wrong. A few days of an
// account whose coverage leaves out none, left out of it, or covered by a
// History file of unknown completeness alone, make missing only days that
// they cut off, each not_whole naming them, with the edit that says the
// file complete when one covers them, and leave no day among them but the
// last, whose end a path back from a later anchor may reach, that no
// anchor stands for rebuilt. A row dropped from inside a crossable stretch
// that agrees, booked on or after its first anchor's market date, makes
// missing, disagrees, when it shows in the stretch, every day from that
// date to the day before the last day whose rows its second anchor may
// hold, and every day that the first, taken outside a session, would stand
// for, though the second, of the same market date, would stand for them
// too; and it changes no other day's mark or value, but that a row of the
// split's stock may leave its credit's ratio not known. A row of any day
// whose amount is made unknown makes missing only days that name it,
// unknown_row, all before its day or all from its day on.
//
// And the days show what leaves a holding unpriced (D25), and no day is
// wrong. A candle dropped from a stock's read, as of a halt, leaves its
// session's days that hold the stock to the mark of the anchor that stands
// for each, when that anchor holds the stock, and else missing, no_candle,
// never priced by another session's close; with the anchor's market value
// of the stock made 0 as well, its days are missing, zero_mark. A stock
// whose read is taken away, or refused, leaves each day that holds it
// missing, no_price_read, an anchor's days too. A candle stamped at
// midnight in New York, as Schwab stamps an evening's, notes the days that
// its close prices close_provisional, and changes no mark or value. No
// other day changes.
//
// And the days show what leaves the basis of a price in doubt (D21-D26),
// and no day is wrong. A split's credit row dropped, the split known from
// its closes, leaves the account's days that it changes missing,
// split_without_row, basis_mismatch, price_check_failed or disagrees, and
// another account's only missing split_without_row. A read of the split's
// stock answered before Schwab applied the split, alone, leaves the days
// that it changes missing split_not_in_prices, or no_price_read, but for
// the days before a credit's window when a check before it shows the read
// to lack the split, which it prices at B 1, the days from the window on
// staying missing since the read may serve the closes from the ex-date on
// as they happened; one that asked for no day before the credit's window
// is split_not_in_prices. A basis read that undoes the split, serving the
// closes before the ex-date as they happened after a read that held it,
// leaves every day of an account that credits the split that holds the
// stock missing split_not_in_prices. A ticker whose read is another company's, of every
// account that holds the stock has a check of it, leaves every day that
// held it missing, price_check_failed or basis_mismatch. A fund's closes a
// cent off its net asset value leave its days to its anchors' marks, else
// missing fund_unverified.
//
// And the days show what the doubts of a row leave unknown (D27, D29), and
// what the checks of a path's holdings find (D28), and no day is wrong. A
// row of the truth flagged near_duplicate, one that is PENDING, and one of
// cash flagged unpaired_sweep, which the store counts rightly, leave
// missing only days that name them, the days that they enter by a
// one-sided path, and none when a stretch settles them: posted between the
// anchors of a crossable stretch that agrees, which would not were they not
// counted. Rows of no event of the truth, a History deposit held out and
// counted deposits that are near_duplicate, PENDING or an unpaired sweep,
// and a sweep out and back of one account, each unpaired, which offset each
// other in a stretch that holds both, leave missing only days that name
// them, or a stretch that does not agree; the deposit held out is named by
// no day when a stretch settles it. A row
// of the truth held out leaves missing only days that name it, waiting_row,
// or a stretch that does not agree. A call bought on a session and expired
// days later, with no snapshot between, whose History Expired row writes
// +1, is settled to -1 by its opening row (D29): no day changes but those
// that hold the call, which no mark prices. A call without the row of its
// end, bought after the account's last snapshot that is kept, leaves
// missing the days of the path forward that hold it after its expiration
// (option_without_end); a covered call written before its first snapshot
// that is kept leaves missing the days of the path back to its expiration,
// which holds it long before the opening sale (R2); and each day that is
// not missing holds of the call what the truth, which holds it from its
// opening to its expiration, holds. A journal of shares booked as a share
// event, as an API row of the RECEIVE_AND_DELIVER kind, or else a History
// Stock Div Dist row, whose basis the truth's closes take as the shares'
// before it, leaves missing only days of the stock, share_event, or
// fund_unverified of a fund whose checks fall in its window (D23). A spin-off of a stock in a copy of
// the truth leaves no exact or rebuilt day of the account before it holding
// a stock that it held then, a parent that Schwab may adjust the closes of
// (spin_off_parent), nor any whose last session is within five sessions of
// it holding the new shares (spin_off_window, R6). A stock of two
// securities that share its id leaves each day that held it missing,
// id_conflict alone, and no other day changes (D12). A perturbation that
// takes a row or a day's coverage away from a stretch that settled the rows
// that its anchors place by assumption leaves the days of the paths from
// them missing, posting_assumed, or to another anchor or path.
//
// And of every series, the history's and each perturbed one's, the total
// of each day is the sum of the accounts' values, exact when every one is
// and rebuilt when none is missing, else missing, naming by their refs the
// accounts that are and no other (D31): a truth holds one to three
// accounts, so that the totals sum several and are missing for one while
// another has a value. Each missing day of an account lies in exactly one
// run of one of its issues for the cause of each of its reasons, no issue
// holds a day that does not give its cause, and each counts its days and
// the days of its cause alone, in order. Beside each of an anchor's own
// days, and no other, whether or not the anchor stands for it, is
// Schwab's figure, whose parts, on an exact day, sum to the day's value
// less the anchor's liquidation value, and the closes against Schwab's
// marks to its instruments' parts and its cash's, and whose window names
// the rows that a scan of every row finds to enter the day's holdings by
// the anchor's path. The same input, valued twice, gives the same series.
//
// What no stretch can see is not checked: a row missing before the first
// anchor or after the last, which looks like holdings before the history,
// or coverage that holds a day whole without all its rows, where a
// missing row's day is in no stretch; and, of the days, a row posted
// inside a stretch but booked before its first anchor's market date,
// which neither anchor of the stretch before it saw, so that it agrees,
// while the days from the row's day to that market date lack it. Nor is a
// row posted before a snapshot and booked after the last day whose rows
// it may hold, as a fill of the overnight session may be (probe Q2), which
// the engine takes as the store holds it: the truth draws none.
func TestSoundness(t *testing.T) {
	made := make([]atomic.Int64, len(perturbations))
	var misplaced, clean, rounded, joined atomic.Int64
	var held, empty, later, cut, unknownFile, voided, unknownRows atomic.Int64
	var halted, noCandle, zeroMarks, unreadDays, provisional atomic.Int64
	var summed, named, issues, windowed atomic.Int64
	var based, withoutRow, notInPrices, lacked, undone, reused, unverified atomic.Int64
	var doubted, settled, phantom, heldOutDays, signed, forwardEnd, backEnd, shareDays, parentDays, windowDays, conflicted atomic.Int64
	t.Run("seeds", func(t *testing.T) {
		for seed := range uint64(*seeds) {
			t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) {
				t.Parallel()
				rnd := rand.New(rand.NewPCG(seed, 5))
				tr := newTruth(t, rnd)
				o := outcomeOf(t, tr, tr.render(t))
				if again, err := Compute(o.input, o.options); err != nil || !reflect.DeepEqual(again, o.series) {
					t.Errorf("the same input, valued again, gives another series (%v)", err)
				}
				sm, nm, is, ws := checkSeries(t, o, "")
				summed.Add(int64(sm))
				named.Add(int64(nm))
				issues.Add(int64(is))
				windowed.Add(int64(ws))
				misplaced.Add(int64(checkAnchors(t, tr, o)))
				c, r, j := checkStretches(t, tr, o)
				clean.Add(int64(c))
				rounded.Add(int64(r))
				joined.Add(int64(j))
				h, e, l := checkDays(t, tr, o)
				held.Add(int64(h))
				empty.Add(int64(e))
				later.Add(int64(l))
				for i, p := range perturbations {
					made[i].Add(int64(perturb(t, rnd, tr, o, p)))
				}
				cut.Add(int64(cutCoverage(t, rnd, tr, o, false)))
				unknownFile.Add(int64(cutCoverage(t, rnd, tr, o, true)))
				voided.Add(int64(dropInside(t, rnd, tr, o)))
				unknownRows.Add(int64(unknownAmount(t, rnd, tr, o)))
				m, c := dropCandle(t, rnd, tr, o)
				halted.Add(int64(m))
				noCandle.Add(int64(c))
				zeroMarks.Add(int64(zeroMark(t, rnd, tr, o)))
				unreadDays.Add(int64(unread(t, rnd, tr, o)))
				provisional.Add(int64(provisionalCandle(t, rnd, tr, o)))
				based.Add(int64(rebased(o)))
				withoutRow.Add(int64(dropCredit(t, tr)))
				b, l := beforeOnly(t, tr, o)
				notInPrices.Add(int64(b))
				lacked.Add(int64(l))
				undone.Add(int64(undoSplit(t, tr, o)))
				reused.Add(int64(reusedTicker(t, rnd, tr, o)))
				unverified.Add(int64(fundOff(t, tr, o)))
				m, st := flagged(t, rnd, tr, o)
				doubted.Add(int64(m))
				settled.Add(int64(st))
				phantom.Add(int64(phantoms(t, rnd, tr, o)))
				heldOutDays.Add(int64(heldOut(t, rnd, tr, o)))
				signed.Add(int64(wrongSign(t, rnd, tr, o)))
				f, b := endless(t, rnd, tr)
				forwardEnd.Add(int64(f))
				backEnd.Add(int64(b))
				shareDays.Add(int64(shareEvent(t, rnd, tr, o)))
				pd, wd := spunOff(t, rnd, tr)
				parentDays.Add(int64(pd))
				windowDays.Add(int64(wd))
				conflicted.Add(int64(idConflict(t, rnd, tr, o)))
				if t.Failed() {
					t.Logf("the truth: %d accounts from %s to %s, %s", len(tr.accounts), tr.from, tr.to, tr.describe())
				}
			})
		}
	})
	for _, c := range []struct {
		n    int64
		what string
	}{
		{misplaced.Load(), "anchors that misplace a row"},
		{clean.Load(), "stretches with nothing misplaced"},
		{rounded.Load(), "stretches that agree with something unexplained"},
		{joined.Load(), "stretches across a refused snapshot"},
		{held.Load(), "exact or rebuilt days held to the truth"},
		{empty.Load(), "accounts whose history starts empty"},
		{later.Load(), "days held to the truth whose anchor holds a row booked after its market date"},
		{cut.Load(), "days cut off by days left out of the coverage"},
		{unknownFile.Load(), "days cut off by days that a History file of unknown completeness covers"},
		{voided.Load(), "days voided by a dropped row"},
		{unknownRows.Load(), "days missing for a row of unknown amount"},
		{halted.Load(), "days of a dropped candle that an anchor's mark prices"},
		{noCandle.Load(), "days missing for a dropped candle"},
		{zeroMarks.Load(), "days missing for a mark of 0"},
		{unreadDays.Load(), "days missing for a stock unread"},
		{provisional.Load(), "days noted for a provisional candle"},
		{based.Load(), "exact or rebuilt days holding a stock at a basis that is not 1"},
		{withoutRow.Load(), "days missing for a split's credit dropped"},
		{notInPrices.Load(), "days missing split_not_in_prices with a read from before the split only"},
		{lacked.Load(), "days before a credit's window priced by a read from before the split that a check shows to lack it"},
		{undone.Load(), "days missing for a split that the basis read undoes"},
		{reused.Load(), "days missing for a ticker of another company"},
		{unverified.Load(), "days missing for a fund's closes a cent off"},
		{doubted.Load(), "days missing for rows in doubt that count rightly"},
		{settled.Load(), "rows in doubt that a stretch settles"},
		{phantom.Load(), "days missing for rows of no event of the truth"},
		{heldOutDays.Load(), "days missing for a row of the truth held out"},
		{signed.Load(), "days missing for a call whose Expired row is written +1"},
		{forwardEnd.Load(), "days missing option_without_end for a call without its end"},
		{backEnd.Load(), "days missing option_without_end for a covered call without its end"},
		{shareDays.Load(), "days missing for a journal booked as a share event"},
		{parentDays.Load(), "days missing spin_off_parent"},
		{windowDays.Load(), "days missing spin_off_window"},
		{conflicted.Load(), "days missing for an id of two securities"},
		{summed.Load(), "total days that sum two accounts' values or more"},
		{named.Load(), "total days missing for an account while another has a value"},
		{issues.Load(), "issues of missing days"},
		{windowed.Load(), "exact days whose window names a row"},
	} {
		t.Logf("%d %s", c.n, c.what)
		if c.n == 0 {
			t.Errorf("the seeds drew no %s: draw more", c.what)
		}
	}
	for i, p := range perturbations {
		if made[i].Load() == 0 {
			t.Errorf("no seed made %s: draw more", p.name)
		}
	}
}

// describe writes tr's accounts' events and snapshots, for a failure.
func (tr *truth) describe() string {
	var b strings.Builder
	for _, a := range tr.accounts {
		fmt.Fprintf(&b, "\naccount %d, opening %+v", a.id, a.opening)
		for _, e := range a.events {
			fmt.Fprintf(&b, "\n  %s %s %s posted %s api %v timed %v %+v", e.ref, e.kind, e.day, e.posted.In(nytime.NewYork()).Format(time.DateTime),
				e.api, e.timed, e.moved)
		}
		for _, s := range a.snapshots {
			fmt.Fprintf(&b, "\n  %s at %s no cashBalance %v refused %q", s.ref, s.at.In(nytime.NewYork()).Format(time.DateTime),
				s.noCashBalance, s.refuse)
		}
		fmt.Fprintf(&b, "\n  coverage %v", a.coverage)
	}
	return b.String()
}

// checkAnchors checks o's anchors against tr, and returns how many
// misplace a row.
func checkAnchors(t *testing.T, tr *truth, o *outcome) int {
	t.Helper()
	n := 0
	for _, ta := range tr.accounts {
		a := o.accounts[ta.id]
		rows := rowsOf(a)
		if len(a.anchors) != len(ta.snapshots) {
			t.Errorf("account %d has %d anchors of %d snapshots", ta.id, len(a.anchors), len(ta.snapshots))
		}
		for _, s := range ta.snapshots {
			x := anchorOf(t, a, s.ref)
			if code := refusal(ta, s, x); code != "" {
				if x.Admitted || !slices.Equal(codes(x.Refused), []string{code}) {
					t.Errorf("%s: %+v; want refused %s", s.ref, x.Anchor, code)
				}
				continue
			}
			// Its cash is its cashBalance, exact, or, when Schwab sent none,
			// its liquidation value less its positions' market values, within
			// a cent a position of the truth's.
			held, day := ta.heldAt(s.at), standsFor(t, s.at)
			from, slack := cashFromBalance, int64(0)
			if s.noCashBalance {
				from, slack = cashFromLiquidation, int64(x.positions)
			}
			if !x.Admitted || !sameMicros(x.held.micros, held.micros) || x.CashFrom != from || abs(x.held.cash-held.cash) > slack ||
				x.MarketDate != day {
				t.Errorf("%s: %+v, holding %+v; want admitted for %s, holding %+v, its cash from %s", s.ref, x.Anchor, x.held, day, held, from)
				continue
			}
			wrong, off := ta.misplaced(rows, s.at)
			if len(wrong) > 0 {
				n++
			}
			local := s.at.In(nytime.NewYork())
			evening := local.Hour() >= 16 || local.Hour()*60+local.Minute() < 9*60+30
			for _, e := range wrong {
				if !slices.ContainsFunc(x.assumed, func(r *row) bool { return r.Ref == e.ref }) {
					t.Errorf("%s places %s, posted at %v, on the wrong side of its fetch, at %v, without noting it", s.ref, e.ref, e.posted, s.at)
				}
				if session, ok := tr.sessions[e.dated]; ok && evening && e.dated == nytime.DateOf(e.posted) &&
					!e.posted.Before(session.Open) && e.posted.Before(session.Close) {
					t.Errorf("%s, fetched at %v, outside a session, misplaces %s, posted at %v in the session of its posted date", s.ref, s.at, e.ref, e.posted)
				}
			}
			// The opening holdings are what the account held before its
			// history, off by the misplaced rows and by the anchor's cash, and
			// within what History's four places round off the rows that the
			// anchor places before its fetch.
			want := ta.opening.clone()
			want.add(off, 1)
			want.cash += x.held.cash - held.cash
			places := tolerance{micros: map[string]int64{}}
			for _, e := range ta.events {
				if before, _ := rows[e.ref].postedBy(s.at); before && !e.api {
					for id := range e.moved.micros {
						places.micros[id] += historyTolerance
					}
				}
			}
			diff := x.open.clone()
			diff.add(want, -1)
			if !places.within(diff) {
				t.Errorf("%s's opening holdings are %+v, want %+v within %v: the account's before its history, %+v, off by its misplaced rows' %+v",
					s.ref, x.open, want, places.micros, ta.opening, off)
			}
		}
	}
	return n
}

// checkStretches checks o's stretches against tr, and returns how many
// have nothing misplaced, how many of those leave something unexplained,
// and how many join two admitted anchors across a refused snapshot.
func checkStretches(t *testing.T, tr *truth, o *outcome) (clean, rounded, joined int) {
	t.Helper()
	for _, ta := range tr.accounts {
		a := o.accounts[ta.id]
		rows := rowsOf(a)
		// admitted are the indexes of the snapshots that the engine admits.
		var admitted []int
		for i, s := range ta.snapshots {
			if refusal(ta, s, anchorOf(t, a, s.ref)) == "" {
				admitted = append(admitted, i)
			}
		}
		ss := o.stretches[ta.id]
		if len(ss) != max(len(admitted)-1, 0) {
			t.Errorf("account %d has %d stretches between %d admitted snapshots", ta.id, len(ss), len(admitted))
			continue
		}
		for i, s := range ss {
			from, to := admitted[i], admitted[i+1]
			if to > from+1 {
				joined++
			}
			x, y := anchorOf(t, a, ta.snapshots[from].ref), anchorOf(t, a, ta.snapshots[to].ref)
			wrongX, offX := ta.misplaced(rows, x.FetchedAt)
			wrongY, offY := ta.misplaced(rows, y.FetchedAt)
			want := offY.clone()
			want.add(offX, -1)
			if s.From != x.Snapshot || s.To != y.Snapshot {
				t.Errorf("stretch %d of account %d is %s to %s, want %s to %s", i, ta.id, s.From, s.To, x.Snapshot, y.Snapshot)
			}
			if crossable := coversAll(t, ta.covered, x.MarketDate, heldThrough(t, y.FetchedAt)); s.Crossable != crossable {
				t.Errorf("%s to %s: crossable %v, want %v", s.From, s.To, s.Crossable, crossable)
			}
			// What the rows do not explain is what the misplaced rows put
			// the anchors off by, within the stretch's tolerance: the
			// rounding of market values and History's four places.
			tol := toleranceOf(x, y, a.postedIn(x.FetchedAt, y.FetchedAt))
			rest := holdings{cash: s.CashCents, micros: maps.Clone(s.Micros)}
			rest.add(want, -1)
			if !tol.within(rest) {
				t.Errorf("%s to %s leaves %d cents and %v unexplained, want %+v within %+v", s.From, s.To, s.CashCents, s.Micros, want, tol)
			}
			if want.equal(holdings{}) {
				clean++
				if !s.Agrees {
					t.Errorf("%s to %s has nothing misplaced, and does not agree: %+v", s.From, s.To, s)
				} else if s.CashCents != 0 || len(s.Micros) > 0 {
					rounded++
				}
			}
			if s.Agrees {
				continue
			}
			// Δ less what the misplaced rows put the anchors off by is within
			// the tolerance, so that when one or two rows put it off, each
			// explains it: a row that moved something, misplaced by one
			// anchor; one that both misplace, on the same side, leaves Δ as
			// it is.
			var off []string
			for _, e := range slices.Concat(wrongX, wrongY) {
				if !e.moved.equal(holdings{}) && slices.Contains(wrongX, e) != slices.Contains(wrongY, e) {
					off = append(off, e.ref)
				}
			}
			for _, e := range slices.Concat(wrongX, wrongY) {
				explains := len(off) <= 2 && slices.Contains(off, e.ref)
				if !slices.ContainsFunc(s.Candidates, func(c Candidate) bool {
					return c.Ref == e.ref && c.Why == "posting_assumed" && (c.Explains || !explains)
				}) {
					t.Errorf("%s to %s does not agree, and %s, which an anchor misplaces, of the %d that put it off, is no candidate that explains it: %+v",
						s.From, s.To, e.ref, len(off), s.Candidates)
				}
			}
		}
	}
	return clean, rounded, joined
}

// perturb makes p at up to three rows of tr that fit it, each posted
// between the anchors of a crossable stretch of o, the outcome of tr as it
// is, that agrees, and placed by neither anchor by assumption; checks that
// each moves its stretch's Δ by what it adds to it, shows in its stretch
// when it can, and leaves every other as it was; and returns how many it
// made that can show.
func perturb(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome, p perturbation) int {
	t.Helper()
	type target struct {
		account int64
		s       Stretch
		ref     string
	}
	var targets []target
	for _, ta := range tr.accounts {
		a := o.accounts[ta.id]
		events := map[string]*event{}
		for _, e := range ta.events {
			events[e.ref] = e
		}
		for _, s := range o.stretches[ta.id] {
			if !s.Crossable || !s.Agrees {
				continue
			}
			x, y := anchorOf(t, a, s.From), anchorOf(t, a, s.To)
			for _, r := range a.postedIn(x.FetchedAt, y.FetchedAt) {
				if !slices.Contains(x.assumed, r) && !slices.Contains(y.assumed, r) && p.fits(events[r.Ref]) {
					targets = append(targets, target{ta.id, s, r.Ref})
				}
			}
		}
	}
	rnd.Shuffle(len(targets), func(i, j int) { targets[i], targets[j] = targets[j], targets[i] })
	targets = targets[:min(3, len(targets))]
	made := 0
	for _, at := range targets {
		in := tr.render(t)
		i := slices.IndexFunc(in.Rows, func(x history.ValRow) bool { return x.Ref == at.ref })
		added := p.make(rnd, in, i)
		after := stretchOutcome(t, in)
		for id, ss := range o.stretches {
			for k, s := range ss {
				got := after.stretches[id][k]
				if id == at.account && s.From == at.s.From {
					want := holdings{cash: s.CashCents, micros: maps.Clone(s.Micros)}
					want.add(added, 1)
					if got.CashCents != want.cash || !sameMicros(got.Micros, want.micros) {
						t.Errorf("%s at %s, between %s and %s, leaves %d cents and %v unexplained, want %+v",
							p.name, at.ref, s.From, s.To, got.CashCents, got.Micros, want)
					}
					a := after.accounts[id]
					x, y := anchorOf(t, a, s.From), anchorOf(t, a, s.To)
					tol := toleranceOf(x, y, a.postedIn(x.FetchedAt, y.FetchedAt))
					if !p.always && tol.within(want) {
						continue
					}
					made++
					if why := p.shows(got, at.ref, tol); why != "" {
						t.Errorf("%s at %s, between %s and %s: %s: %+v", p.name, at.ref, s.From, s.To, why, got)
					}
					continue
				}
				if got.From != s.From || got.Crossable != s.Crossable || got.Agrees != s.Agrees || got.CashCents != s.CashCents ||
					!sameMicros(got.Micros, s.Micros) {
					t.Errorf("%s at %s, between %s and %s, changes the stretch from %s to %s:\n%+v\nwas\n%+v",
						p.name, at.ref, at.s.From, at.s.To, s.From, s.To, got, s)
				}
			}
		}
	}
	return made
}

// byID returns tr's account of the id.
func (tr *truth) byID(id int64) *trueAccount { return tr.accounts[id-1] }

// sessionOf returns the last session on or before d of those tr prices.
func (tr *truth) sessionOf(t *testing.T, d nytime.Date) nytime.Date {
	t.Helper()
	i, found := slices.BinarySearch(tr.priced, d)
	if !found {
		i--
	}
	if i < 0 {
		t.Fatalf("the truth prices no session on or before %s", d)
	}
	return tr.priced[i]
}

// endOf returns what a held at the end of the day d: its opening holdings
// and what every event booked on or before d moved.
func (a *trueAccount) endOf(d nytime.Date) holdings {
	h := a.opening.clone()
	for _, e := range a.events {
		if e.day <= d {
			h.add(e.moved, 1)
		}
	}
	return h
}

// historyRows counts a's events rendered as History rows that move the
// instrument id and enter what a held at the end of d by the path of an
// anchor fetched at at, by when Schwab posted them: those posted at or
// before at and booked after d, and those posted after at and booked on or
// before d.
func (a *trueAccount) historyRows(at time.Time, d nytime.Date, id string) int64 {
	var n int64
	for _, e := range a.events {
		if e.api || e.moved.micros[id] == 0 {
			continue
		}
		if before := !e.posted.After(at); before && e.day > d || !before && e.day <= d {
			n++
		}
	}
	return n
}

// weak reports whether api_file alone covers the day d of a.
func (a *trueAccount) weak(d nytime.Date) bool {
	weak := false
	for _, c := range a.coverage {
		if c.From <= d && d <= c.To {
			switch c.Source {
			case sourceAPI, sourceFile:
				return false
			case sourceAPIFile:
				weak = true
			}
		}
	}
	return weak
}

// seriesOf returns o's series of the account of the id.
func seriesOf(t *testing.T, o *outcome, id int64) AccountSeries {
	t.Helper()
	for _, as := range o.series.Accounts {
		if as.AccountID == id {
			return as
		}
	}
	t.Fatalf("the series holds no account %d", id)
	return AccountSeries{}
}

// ceilCents returns micros millionths at price, in dollars a unit, in
// cents, rounded up.
func ceilCents(micros int64, price *big.Rat) int64 {
	r := new(big.Rat).Mul(price, big.NewRat(micros, 10_000))
	q, m := new(big.Int).QuoRem(r.Num(), r.Denom(), new(big.Int))
	if m.Sign() > 0 {
		q.Add(q, big.NewInt(1))
	}
	return q.Int64()
}

// checkTruth checks each exact and rebuilt day of o's series, what the
// engine makes of tr rendered and perturbed by what ("" for none), against
// tr. Its path rests on the rows of days that a carrier covers only: the
// days it crosses, and, from an anchor taken on a session's day from
// 04:00, before the session opened, every day after the day to that one,
// whose rows posted before the fetch the anchor holds. An exact day's
// anchor was taken outside a session, and stands for the day's last
// session. An exact or rebuilt day is noted history_not_established when
// its path crosses a day that api_file alone covers, and only then. Each
// holding that it prices is priced by the close of the day's last session,
// never another's, as the basis read of the stock's prices would serve it,
// the truth's, divided by the ratio of a split that the read holds of a
// session before the split's ex-date, times B of the truth (truth.basis);
// or, times 1, on a day that an anchor stands for, of a session that the
// read served no close above 0 of, or of a fund whose closes are not
// verified, by the anchor's mark: the market values of its positions of
// the stock, each to the cent, over their quantity.
//
// Its holdings are what the account held at the end of the day, each
// instrument within 50 millionths for each History row of it on the path
// from the day's anchor; its cash the truth's, off by what the anchor's
// cash is off; it holds nothing that the truth's closes, or an anchor's
// mark, do not price, of which the truth holds as little, an option among
// them; and its value the truth's at the prices of the day, the
// close and B, or the mark, that price the holding as the truth would, off
// by as much, and within those bounds, each rounded up to the cent; an
// exact day's to the cent when its window, the rows posted between its
// anchor's fetch and its end, holds no History row of a stock. A holding
// that the day takes as 0, noted dust, is within those bounds of 0 as the
// path rebuilt it, and its note names that many History rows; it is held
// to the truth as the path rebuilt it, since the truth may be up to twice
// the bounds from 0, as a few partial sales by History rows leave it. A
// day whose anchor misplaces a row is held to the truth as well: the
// doubts of R4, posting_assumed, which no stretch settles when the anchor
// misplaces it, leave such a day to no path.
//
// It returns how many days it held to the truth, and how many of those
// days stand on an anchor that holds a row booked after its market date.
func checkTruth(t *testing.T, tr *truth, o *outcome, what string) (n, later int) {
	t.Helper()
	return checkTruthBut(t, tr, o, what, nil)
}

// checkTruthBut checks the days of o against tr as checkTruth does, but the
// days that skip says to skip, by account id and day; nil for none.
func checkTruthBut(t *testing.T, tr *truth, o *outcome, what string, skip func(int64, nytime.Date) bool) (n, later int) {
	t.Helper()
	if what != "" {
		checkSeries(t, o, what)
		what += ": "
	}
	for _, as := range o.series.Accounts {
		ta, a := tr.byID(as.AccountID), o.accounts[as.AccountID]
		runs := carried(o.input, as.AccountID)
		// offs are what each anchor's cash is off by, and throughs the last
		// day whose rows each may hold.
		offs, throughs := map[*anchor]int64{}, map[*anchor]nytime.Date{}
		for _, x := range a.chain {
			offs[x], throughs[x] = x.held.cash-ta.heldAt(x.FetchedAt).cash, heldThrough(t, x.FetchedAt)
		}
		// ended is what the account held at the end of each day in turn,
		// its events being in order of day, and next the first event that it
		// does not hold yet.
		ended, next := ta.opening.clone(), 0
		if !slices.IsSortedFunc(ta.events, func(x, y *event) int { return cmp.Compare(x.day, y.day) }) {
			t.Fatalf("account %d's events are not in order of day", ta.id)
		}
		for _, day := range as.Days {
			for ; next < len(ta.events) && ta.events[next].day <= day.Day; next++ {
				ended.add(ta.events[next].moved, 1)
			}
			if day.Mark == Missing || skip != nil && skip(as.AccountID, day.Day) {
				continue
			}
			x := anchorOf(t, a, day.Anchor)
			// The days whose rows the path takes are from from to to, none when
			// to is before from.
			through, session := throughs[x], tr.sessionOf(t, day.Day)
			from, to := mustDays(t, day.Day, 1), through
			switch day.Path {
			case pathAt:
				if x.InSession || x.MarketDate != session {
					t.Errorf("%saccount %d's %s is exact at %s, of %s, in session %v; want an anchor taken outside a session, of %s",
						what, ta.id, day.Day, x.Snapshot, x.MarketDate, x.InSession, session)
				}
			case pathForward:
				from, to = x.MarketDate, max(day.Day, through)
			}
			if !coversAll(t, runs, from, to) {
				t.Errorf("%saccount %d's %s, %s from %s, rests on the rows of %s to %s, which no carrier covers whole",
					what, ta.id, day.Day, day.Path, day.Anchor, from, to)
			}
			crosses := false
			for d := from; d <= to; d = mustDays(t, d, 1) {
				crosses = crosses || ta.weak(d)
			}
			if noted := slices.Contains(codes(day.Notes), "history_not_established"); noted != crosses {
				t.Errorf("%saccount %d's %s, %s from %s: noted history_not_established %v, its path crossing a day of api_file alone %v",
					what, ta.id, day.Day, day.Path, day.Anchor, noted, crosses)
			}
			// price is what each stock is worth a share at the end of the day:
			// the anchor's mark of it, when that prices the holding, else the
			// truth's close of the day's last session as the basis read would
			// serve it, times B of the truth.
			price, basis := map[string]*big.Rat{}, map[string]Ratio{}
			for _, id := range tr.ids {
				read := o.input.Prices[id].Basis
				holds := tr.holds(read.Ref, read.AnsweredAt)
				basis[id] = tr.basis(t, ta, id, day.Day, holds)
				price[id] = new(big.Rat).SetFloat64(tr.served(id, session, holds))
				price[id].Mul(price[id], big.NewRat(basis[id].Num, basis[id].Den))
			}
			for _, h := range day.Holdings {
				switch p := h.Price; {
				case p == nil:
					t.Errorf("%saccount %d's %s, %s, holds %s unpriced", what, ta.id, day.Day, day.Mark, h.ID)
				case p.Source == priceClose:
					read := o.input.Prices[h.ID].Basis
					want := tr.served(h.ID, session, tr.holds(read.Ref, read.AnsweredAt))
					if p.Session != session || p.PerUnit != want || p.From != read.Ref || h.Basis != basis[h.ID] {
						t.Errorf("%saccount %d's %s prices %s at %v, the close of %s as %s served it, times %v; want %v, the close of %s as %s served it, times %v",
							what, ta.id, day.Day, h.ID, p.PerUnit, p.Session, p.From, h.Basis, want, session, read.Ref, basis[h.ID])
					}
				case p.Source == priceMark:
					if day.Path != pathAt || p.From != day.Anchor || p.Session != session || h.Basis != (Ratio{1, 1}) {
						t.Errorf("%saccount %d's %s, %s from %s, prices %s by the mark of %s of the session %s, times %v; want its anchor's, of %s, times 1",
							what, ta.id, day.Day, day.Path, day.Anchor, h.ID, p.From, p.Session, h.Basis, session)
						continue
					}
					if v := o.input.Prices[h.ID]; v != nil && h.ID != tr.fund &&
						slices.ContainsFunc(v.Bars, func(b history.PriceBar) bool { return b.Day == session && b.Close > 0 }) {
						t.Errorf("%saccount %d's %s prices %s by the mark of %s, though %s served its close of %s",
							what, ta.id, day.Day, h.ID, p.From, v.Basis.Ref, session)
						continue
					}
					price[h.ID] = markPrice(x, h.ID)
				default:
					t.Errorf("%saccount %d's %s prices %s by its %s", what, ta.id, day.Day, h.ID, p.Source)
				}
			}
			off := offs[x]
			n++
			if slices.ContainsFunc(ta.events, func(e *event) bool { return e.day > x.MarketDate && !e.posted.After(x.FetchedAt) }) {
				later++
			}
			want, got := ended.clone(), holdings{cash: *day.CashCents}
			for _, h := range day.Holdings {
				got.addMicros(h.ID, h.Micros)
			}
			// A holding taken as 0 is within 50 millionths of 0 for each
			// History row of it on the path, as its note says, and is held to
			// the truth as the path rebuilt it, and so is its value.
			cents := *day.Cents
			for _, r := range day.Notes {
				if r.Code != "dust" {
					continue
				}
				id := r.IDs[0]
				m, onPath := x.open.micros[id]+a.sums.at(day.Day).micros[id], ta.historyRows(x.FetchedAt, day.Day, id)
				note := fmt.Sprintf("a holding of %s %s, within 50 millionths of 0 for each of the %d History rows of it on the path from %s, is taken as 0",
					formatMicros(m), id, onPath, x.Snapshot)
				if abs(m) > historyTolerance*onPath || r.Text != note {
					t.Errorf("%saccount %d's %s takes %s %s as dust, %s from %s, noted %q; its bound is %s, for its %d History rows on the path",
						what, ta.id, day.Day, formatMicros(m), id, day.Path, day.Anchor, r.Text, formatMicros(historyTolerance*onPath), onPath)
				}
				got.addMicros(id, m)
				dust, _ := valueCents(got.micros[id], price[id], Ratio{1, 1})
				cents += dust
			}
			// ids are the truth's stocks and whatever else the day or the
			// truth holds, as an option, which nothing but an anchor's mark
			// prices.
			ids := slices.Clone(tr.ids)
			for _, h := range []holdings{want, got} {
				for _, id := range slices.Sorted(maps.Keys(h.micros)) {
					if !slices.Contains(ids, id) {
						ids = append(ids, id)
					}
				}
			}
			value, slack := want.cash+off, int64(0)
			for _, id := range ids {
				bound := historyTolerance * ta.historyRows(x.FetchedAt, day.Day, id)
				if abs(got.micros[id]-want.micros[id]) > bound {
					t.Errorf("%saccount %d holds %s %s at the end of %s, %s from %s; want %s within %s",
						what, ta.id, formatMicros(got.micros[id]), id, day.Day, day.Path, day.Anchor, formatMicros(want.micros[id]), formatMicros(bound))
				}
				if price[id] == nil {
					if got.micros[id] != 0 {
						t.Errorf("%saccount %d holds %s %s at the end of %s, %s from %s, which nothing prices",
							what, ta.id, formatMicros(got.micros[id]), id, day.Day, day.Path, day.Anchor)
					}
					continue
				}
				cents, _ := valueCents(want.micros[id], price[id], Ratio{1, 1})
				value += cents
				slack += ceilCents(bound, price[id])
			}
			if got.cash != want.cash+off {
				t.Errorf("%saccount %d holds %s of cash at the end of %s, %s from %s; want %s, the truth's %s and its anchor's %s",
					what, ta.id, formatCents(got.cash), day.Day, day.Path, day.Anchor, formatCents(want.cash+off), formatCents(want.cash), formatCents(off))
			}
			if abs(cents-value) > slack {
				t.Errorf("%saccount %d is worth %s at the end of %s, %s from %s; want %s within %s",
					what, ta.id, formatCents(cents), day.Day, day.Path, day.Anchor, formatCents(value), formatCents(slack))
			}
		}
	}
	return n, later
}

// checkSeries checks what o's series says of its days as a whole, o being
// what the engine makes of a truth rendered and perturbed by what ("" for
// none), and returns how many total days sum the values of two accounts or
// more, how many are missing for an account while another has a value, how
// many issues the series holds, and how many exact days have a window that
// names a row:
//
//   - the total of each day is the sum of the accounts' values, exact when
//     every account is and rebuilt when none is missing (D31); else it is
//     missing, for the one reason account_missing, which names by their
//     refs the accounts that are missing, and no other;
//   - each missing day of an account lies in exactly one run of one of its
//     issues for the cause of each reason that it gives (causeOf), and no
//     issue holds a day that does not give its cause; each issue counts the
//     days of its runs, which are in order, apart and not adjacent, and the
//     days that give its cause alone, and has a fix; and the issues are in
//     order of account, then of the days of their cause alone and of the
//     days, most first;
//   - Schwab's figure stands beside each of an anchor's own days, and no
//     other: of the anchor that stands for it, at, or else of the first by
//     fetch of the account's admitted anchors fetched outside a session
//     whose market date is the day's last session, with the anchor's
//     liquidation value; and, on an exact day, the day's value less it,
//     which its parts sum to exactly (§8.3), the closes against Schwab's
//     marks the sum of its instruments' parts and its cash's, and the
//     window 0 when it names no row, and naming the rows that a scan of
//     every counted row finds to enter the day's holdings by the anchor's
//     path (row.enters), in order; and no difference, nor its parts, on
//     any other day.
func checkSeries(t *testing.T, o *outcome, what string) (summed, named, issues, windows int) {
	t.Helper()
	if what != "" {
		what += ": "
	}
	s := o.series
	cal, err := calendar(s.From, s.To)
	if err != nil {
		t.Fatal(err)
	}
	for j, d := range s.Total {
		var missing []string
		mark, sum, valued := Exact, int64(0), 0
		for _, as := range s.Accounts {
			x := as.Days[j]
			switch x.Mark {
			case Missing:
				missing = append(missing, fmt.Sprintf("A%d", as.AccountID))
				continue
			case Rebuilt:
				mark = Rebuilt
			}
			sum += *x.Cents
			valued++
		}
		switch {
		case d.Day != s.Accounts[0].Days[j].Day:
			t.Errorf("%sthe total's day %d is %s, the accounts' %s", what, j, d.Day, s.Accounts[0].Days[j].Day)
		case len(missing) > 0:
			if d.Mark != Missing || d.Cents != nil || len(d.Reasons) != 1 || d.Reasons[0].Code != "account_missing" || !slices.Equal(d.Reasons[0].Refs, missing) {
				t.Errorf("%sthe total of %s is %s %s %v; want missing, account_missing naming %v", what, d.Day, d.Mark, worth(d.Cents), d.Reasons, missing)
			}
			if valued > 0 {
				named++
			}
		case d.Mark != mark || d.Cents == nil || *d.Cents != sum || len(d.Reasons) > 0:
			t.Errorf("%sthe total of %s is %s %s %v; want %s %s, the sum of the accounts' values", what, d.Day, d.Mark, worth(d.Cents), d.Reasons,
				mark, formatCents(sum))
		case valued > 1:
			summed++
		}
	}
	// seen are the accounts whose issues have come.
	seen := map[int64]bool{}
	for k, is := range s.Issues {
		if k > 0 && s.Issues[k-1].AccountID != is.AccountID && seen[is.AccountID] {
			t.Errorf("%saccount %d's issues are not together", what, is.AccountID)
		}
		seen[is.AccountID] = true
	}
	for _, as := range s.Accounts {
		var mine []Issue
		for _, is := range s.Issues {
			if is.AccountID == as.AccountID {
				mine = append(mine, is)
			}
		}
		issues += len(mine)
		// on are the issues, by index in mine, whose runs hold each day.
		on := map[nytime.Date][]int{}
		for k, is := range mine {
			if k > 0 && cmp.Or(cmp.Compare(mine[k-1].Recovers, is.Recovers), cmp.Compare(mine[k-1].Days, is.Days)) < 0 {
				t.Errorf("%saccount %d's issue %s (%d days, %d recovered) comes after %s (%d, %d)", what, as.AccountID, is.Code, is.Days, is.Recovers,
					mine[k-1].Code, mine[k-1].Days, mine[k-1].Recovers)
			}
			days := 0
			for r, run := range is.Runs {
				if run[0] > run[1] || r > 0 && run[0] <= mustDays(t, is.Runs[r-1][1], 1) {
					t.Errorf("%saccount %d's issue %s has the runs %v, not in order, apart and not adjacent", what, as.AccountID, is.Code, is.Runs)
					break
				}
				for d := run[0]; d <= run[1]; d = mustDays(t, d, 1) {
					on[d] = append(on[d], k)
					days++
				}
			}
			if is.Days != days || is.Fix == "" {
				t.Errorf("%saccount %d's issue %s counts %d days, its runs %v hold %d; its fix is %q", what, as.AccountID, is.Code, is.Days, is.Runs, days, is.Fix)
			}
		}
		// cause reports whether the issue at k is of r's cause.
		cause := func(k int, r Reason) bool {
			is := mine[k]
			return causeOf(r) == causeOf(Reason{Code: is.Code, IDs: is.IDs, Refs: is.Refs, Text: is.Text})
		}
		recovers := make([]int, len(mine))
		for _, d := range as.Days {
			if d.Mark != Missing {
				if len(on[d.Day]) > 0 {
					t.Errorf("%saccount %d's %s is %s, and in its issue %s", what, as.AccountID, d.Day, d.Mark, mine[on[d.Day][0]].Code)
				}
				continue
			}
			var reasons []Reason
			for _, r := range d.Reasons {
				if !slices.ContainsFunc(reasons, func(x Reason) bool { return sameReason(x, r) }) {
					reasons = append(reasons, r)
				}
				if n := len(slices.DeleteFunc(slices.Clone(on[d.Day]), func(k int) bool { return !cause(k, r) })); n != 1 {
					t.Errorf("%saccount %d's %s, missing %s, is in %d runs of its issues of that reason's cause", what, as.AccountID, d.Day, r.Code, n)
				}
			}
			for _, k := range on[d.Day] {
				if !slices.ContainsFunc(reasons, func(r Reason) bool { return cause(k, r) }) {
					t.Errorf("%saccount %d's %s is in its issue %s, which is of none of its reasons %v", what, as.AccountID, d.Day, mine[k].Code, codes(d.Reasons))
				}
			}
			// The day's causes are its issues, one for each.
			if len(on[d.Day]) == 1 {
				recovers[on[d.Day][0]]++
			}
		}
		for k, is := range mine {
			if is.Recovers != recovers[k] {
				t.Errorf("%saccount %d's issue %s recovers %d days, want %d", what, as.AccountID, is.Code, is.Recovers, recovers[k])
			}
		}
		for j, d := range as.Days {
			// own is the anchor whose own day it is, "" for none.
			own := ""
			if d.Path == pathAt {
				own = d.Anchor
			} else if c := cal[j]; c.session != "" {
				if k := slices.IndexFunc(as.Anchors, func(x Anchor) bool { return x.Admitted && !x.InSession && x.MarketDate == c.session }); k >= 0 {
					own = as.Anchors[k].Snapshot
				}
			}
			f := d.Schwab
			if (own != "") != (f != nil) || f != nil && f.Snapshot != own {
				t.Errorf("%saccount %d's %s, %s from %s, %q's own day, has Schwab's figure %+v", what, as.AccountID, d.Day, d.Path, d.Anchor, own, f)
				continue
			}
			if f == nil {
				continue
			}
			x := anchorOf(t, o.accounts[as.AccountID], own)
			if !f.FetchedAt.Equal(x.FetchedAt) || !sameCents(f.LiquidationCents, x.snap.LiquidationCents) {
				t.Errorf("%saccount %d's %s, %s's own day, has Schwab's figure %+v", what, as.AccountID, d.Day, own, f)
			}
			parts := f.CashCents
			for _, x := range f.Prices {
				parts += x.Cents - x.SchwabCents
			}
			switch {
			case d.Mark != Exact:
				if f.DiffCents != nil || f.PriceCents != 0 || f.WindowCents != 0 || f.Prices != nil || f.CashCents != 0 || f.WindowRefs != nil {
					t.Errorf("%saccount %d's %s, %s, differs from Schwab's figure by %s, of %d and %d, of %v, %d and %v", what, as.AccountID, d.Day, d.Mark,
						worth(f.DiffCents), f.PriceCents, f.WindowCents, f.Prices, f.CashCents, f.WindowRefs)
				}
			case f.DiffCents == nil || *f.DiffCents != *d.Cents-*f.LiquidationCents || *f.DiffCents != f.PriceCents+f.WindowCents ||
				parts != f.PriceCents || len(f.WindowRefs) == 0 && f.WindowCents != 0:
				t.Errorf("%saccount %d's %s, worth %s, differs from Schwab's %s by %s, of %s in prices, %v and %s of cash, and %s in the window %v",
					what, as.AccountID, d.Day, formatCents(*d.Cents), worth(f.LiquidationCents), worth(f.DiffCents), formatCents(f.PriceCents),
					f.Prices, formatCents(f.CashCents), formatCents(f.WindowCents), f.WindowRefs)
			default:
				var window []string
				for _, r := range o.accounts[as.AccountID].rows {
					if r.enters(x, d.Day) {
						window = append(window, r.Ref)
					}
				}
				if !slices.Equal(f.WindowRefs, window) {
					t.Errorf("%saccount %d's %s, at %s, has the window %v; the rows that enter it are %v", what, as.AccountID, d.Day, own, f.WindowRefs, window)
				}
				if len(window) > 0 {
					windows++
				}
			}
		}
	}
	return summed, named, issues, windows
}

// checkDays checks o's days against tr, the truth o is of: each exact and
// rebuilt day against the truth (checkTruth); and, of each account, the
// day before its first covered day empty_before_history when the account
// held nothing before its history and the day's anchor misplaces no row
// and its cash is the truth's, and only then, the days before it
// missing before_history, or not_whole when its coverage leaves out a few
// days, beside the doubts of the rows that the first anchor places by
// assumption (assumedBy), and every day from it on but the days of a
// crossable stretch that does not agree because an anchor misplaces a row,
// which are disagrees, the days of the paths from an anchor that places a
// row by assumption, which no stretch settles (posting_assumed, R4), and,
// when its coverage leaves out a few days, those that the days left out
// cut off, which are not_whole, naming them, and the edit that says
// complete the History file of unknown completeness that covers them, if
// one does; all of them no_anchor when no snapshot of it is admitted. It
// returns how many days it held to the truth, how many accounts start
// empty, and how many of the days held stand on an anchor that holds a row
// booked after its market date.
func checkDays(t *testing.T, tr *truth, o *outcome) (held, empty, later int) {
	t.Helper()
	held, later = checkTruth(t, tr, o, "")
	for _, as := range o.series.Accounts {
		ta, a := tr.byID(as.AccountID), o.accounts[as.AccountID]
		rows := rowsOf(a)
		first := mustDays(t, tr.from, -8)
		// gapped reports whether r is not_whole, naming the days that ta's
		// coverage leaves out.
		gapped := func(r Reason) bool {
			return r.Code == "not_whole" && ta.gap != (dayRun{}) && strings.Contains(r.Text, "no carrier covers "+ta.gap.String()+",") &&
				(!ta.unknown || strings.Contains(r.Text, "schwabtx edit F… -completeness complete"))
		}
		for _, day := range as.Days {
			switch {
			case len(a.chain) == 0:
				if !slices.Equal(codes(day.Reasons), []string{"no_anchor"}) {
					t.Errorf("account %d, of no admitted snapshot, on %s: %s %v, want missing no_anchor", ta.id, day.Day, day.Mark, day.Reasons)
				}
			case day.Day < first:
				rest := slices.DeleteFunc(slices.Clone(day.Reasons), func(r Reason) bool { return assumedBy(a, r) })
				if day.Mark != Missing || len(rest) != 1 || rest[0].Code != "before_history" && !gapped(rest[0]) {
					t.Errorf("account %d on %s, before its first covered day's eve: %s %v, want missing before_history", ta.id, day.Day, day.Mark, day.Reasons)
				}
			case day.Mark != Missing:
				// A cent a position off, the cash of an anchor that is its
				// liquidation value less its positions' market values leaves
				// the account holding a few cents before its history.
				x := anchorOf(t, a, day.Anchor)
				if wrong, _ := ta.misplaced(rows, x.FetchedAt); len(wrong) > 0 {
					continue
				}
				startsEmpty := ta.opening.equal(holdings{}) && x.held.cash == ta.heldAt(x.FetchedAt).cash
				if noted := slices.Contains(codes(day.Notes), "empty_before_history"); noted != (day.Day == first && startsEmpty) {
					t.Errorf("account %d on %s: noted empty_before_history %v; it is the eve of its first covered day %v, "+
						"and it held nothing before, %s's cash the truth's, %v", ta.id, day.Day, noted, day.Day == first, x.Snapshot, startsEmpty)
				} else if noted {
					empty++
				}
			default:
				for _, r := range day.Reasons {
					switch {
					case r.Code == "disagrees":
						x, y := anchorOf(t, a, r.Refs[0]), anchorOf(t, a, r.Refs[1])
						wrongX, _ := ta.misplaced(rows, x.FetchedAt)
						wrongY, _ := ta.misplaced(rows, y.FetchedAt)
						if len(wrongX)+len(wrongY) == 0 {
							t.Errorf("account %d on %s: %v, though neither anchor misplaces a row", ta.id, day.Day, r)
						}
					case slices.Contains([]string{"split_without_row", "basis_mismatch", "price_check_failed"}, r.Code):
						// An account that held the split's stock only before the
						// split needs no credit, and B of its credits leaves what it
						// held then on the old basis, which the split, known from the
						// closes or another account's credit, or a check of a price
						// before it, shows.
						if tr.split == nil || ta.credit != "" || !slices.Equal(r.IDs, []string{tr.split.id}) {
							t.Errorf("account %d on %s: missing %v, though it credits the split, or holds none", ta.id, day.Day, r)
						}
					case r.Code == "split_ratio_unknown":
						// Of a holding of less than a share, more than one ratio
						// fits the credit within History's places; the rows
						// between the anchors either side of it that place it
						// with certainty, when they do not explain what those
						// held of the stock, as an anchor that misplaces a row of
						// it leaves them, give none; and nor does an account none
						// of whose anchors places it so.
						if tr.split == nil || ta.credit == "" {
							t.Errorf("account %d on %s: missing %v, though it credits no split", ta.id, day.Day, r)
							continue
						}
						if abs(ta.endOf(mustDays(t, ta.credit, -1)).micros[tr.split.id]) >= 1_000_000 && !tr.unexplained(ta, a, rows) {
							t.Errorf("account %d on %s: missing %v, though it held a share or more of the split's stock before its credit", ta.id, day.Day, r)
						}
					case r.Code == "fund_unverified":
						if tr.fund == "" || tr.observed(tr.fund) {
							t.Errorf("account %d on %s: missing %v, though a trade or a snapshot verifies the fund's closes", ta.id, day.Day, r)
						}
					case assumedBy(a, r):
					case !gapped(r):
						t.Errorf("account %d on %s: missing %v, want disagrees, or not_whole naming %v", ta.id, day.Day, r, ta.gap)
					}
				}
			}
		}
	}
	return held, empty, later
}

// assumedBy reports whether r is the reason posting_assumed of an anchor of
// a that places the row it names by assumption, which no stretch settles.
func assumedBy(a *account, r Reason) bool {
	if r.Code != "posting_assumed" || len(r.Refs) != 2 {
		return false
	}
	for _, x := range a.chain {
		if x.Snapshot == r.Refs[0] && slices.ContainsFunc(x.doubts, func(d *doubt) bool { return d.r.Ref == r.Refs[1] && !d.settled }) {
			return true
		}
	}
	return false
}

// assumedIn reports whether d is missing for a doubt of posting_assumed, of
// an anchor of a that places a row by assumption, which no stretch settles
// (assumedBy), among others: what a perturbation that leaves a stretch
// that settled it uncrossable, or not agreeing, leaves of the days of the
// paths from the anchor, which other paths, broken as they were, may not
// reach.
func assumedIn(a *account, d Day) bool {
	return d.Mark == Missing && slices.ContainsFunc(d.Reasons, func(r Reason) bool { return assumedBy(a, r) })
}

// observed reports whether a trade or a snapshot of tr's accounts holds the
// stock id: what verifies a fund's closes, but for a snapshot refused.
func (tr *truth) observed(id string) bool {
	for _, a := range tr.accounts {
		if slices.ContainsFunc(a.events, func(e *event) bool { return e.price > 0 && e.moved.micros[id] != 0 }) ||
			slices.ContainsFunc(a.snapshots, func(s *trueSnapshot) bool { return s.refuse == "" && a.heldAt(s.at).micros[id] != 0 }) {
			return true
		}
	}
	return false
}

// unexplained reports whether what ta's account, a as the engine works it
// out, its counted rows by ref rows, held of the truth's split's stock
// before and after the History row that credited the split is not known
// by the rows from an anchor: none of a's anchors places the row with
// certainty, its fetch outside the row's posting window; or of those that
// do, the latest of a market date on or before the credit's day and the
// first after it, the rows between them do not explain what they held of
// the stock.
func (tr *truth) unexplained(ta *trueAccount, a *account, rows map[string]*row) bool {
	i := slices.IndexFunc(ta.events, func(e *event) bool { return e.day == ta.credit && e.moved.micros[tr.split.id] != 0 && !e.api })
	r := rows[ta.events[i].ref]
	var before, after *anchor
	for _, x := range a.chain {
		switch {
		case slices.Contains(x.assumed, r):
		case x.MarketDate <= ta.credit:
			before = x
		case after == nil:
			after = x
		}
	}
	return before == nil && after == nil || before != nil && after != nil && !a.explains(before, after, tr.split.id)
}

// rebased counts the exact and rebuilt days of o that hold a stock priced
// by a close times a B that is not 1.
func rebased(o *outcome) int {
	n := 0
	for _, as := range o.series.Accounts {
		for _, d := range as.Days {
			if d.Mark != Missing && slices.ContainsFunc(d.Holdings, func(h Holding) bool { return h.Price != nil && h.Basis != (Ratio{1, 1}) }) {
				n++
			}
		}
	}
	return n
}

// withReads returns tr rendered with the read of its split's stock answered
// before Schwab applied the split, beside the read after it, which shows
// the split against it, when before says so, and without it otherwise.
func (tr *truth) withReads(t *testing.T, before bool) *history.ValuationInput {
	t.Helper()
	was := tr.split.twoReads
	tr.split.twoReads = before
	defer func() { tr.split.twoReads = was }()
	return tr.render(t)
}

// dropCredit drops, each in turn, the credit row of the truth's split of
// each account that has one, of tr rendered with the read of the split's
// stock answered before Schwab applied the split, so that the split of the closes from
// it to the read after shows the split (D22). It checks the days against
// those of tr so rendered: no day is wrong; each day of the account that
// becomes missing names split_without_row, basis_mismatch,
// price_check_failed, disagrees of a stretch whose rows lack the credit,
// negative_holding of a path that carries the old quantity past the split
// into sales of the new, or posting_assumed of an anchor that such a
// stretch no longer settles; and every day of the other accounts is as it
// was, but for days
// that become missing split_without_row, of an account that holds no
// credit of the split, since the credit narrowed the days that the split
// may take effect on. It returns how many days become missing.
func dropCredit(t *testing.T, tr *truth) int {
	t.Helper()
	if tr.split == nil {
		return 0
	}
	o := outcomeOf(t, tr, tr.withReads(t, true))
	n := 0
	for _, ta := range tr.accounts {
		i := slices.IndexFunc(ta.events, func(e *event) bool { return e.day == ta.credit && e.moved.micros[tr.split.id] != 0 && !e.api })
		if ta.credit == "" || i < 0 {
			continue
		}
		ref := ta.events[i].ref
		in := tr.withReads(t, true)
		in.Rows = slices.DeleteFunc(in.Rows, func(x history.ValRow) bool { return x.AccountID == ta.id && x.Ref == ref })
		after := outcomeOf(t, tr, in)
		what := ref + ", the credit of the split, dropped"
		checkTruth(t, tr, after, what)
		for _, as := range o.series.Accounts {
			now := seriesOf(t, after, as.AccountID)
			for k, was := range as.Days {
				d := now.Days[k]
				switch {
				case as.AccountID != ta.id:
					// The credits of the split narrow the days that it may take
					// effect on, which another account that holds no credit of it
					// takes its days before as of the old basis from.
					if (d.Mark != was.Mark || !sameCents(d.Cents, was.Cents)) &&
						(d.Mark != Missing || !slices.ContainsFunc(d.Reasons, func(r Reason) bool { return r.Code == "split_without_row" })) {
						t.Errorf("%s: account %d's %s is %s %v, was %s %v", what, as.AccountID, d.Day, d.Mark, d.Cents, was.Mark, was.Cents)
					}
				case was.Mark != Missing && d.Mark == Missing:
					n++
					if !slices.ContainsFunc(d.Reasons, func(r Reason) bool {
						return slices.Contains([]string{"split_without_row", "basis_mismatch", "price_check_failed", "disagrees", "negative_holding"}, r.Code)
					}) && !assumedIn(after.accounts[as.AccountID], d) {
						t.Errorf("%s: account %d's %s becomes missing %v", what, as.AccountID, d.Day, d.Reasons)
					}
				}
			}
		}
	}
	return n
}

// beforeOnly gives the store of tr only a read of its split's stock
// answered before Schwab applied the split, which lacks it, each in turn:
// the read of its whole days; and one that asked for the days from the
// session that it was answered on only, which serves no close of a session
// before the window of a credit of the split, so that no check of a price
// before it shows whether the read holds the split. It checks the days
// against o, what the engine makes of tr: no day is wrong; and each day
// that becomes missing is split_not_in_prices, when nothing shows whether
// the read holds the split of an account's credit, or of a day from the
// credit's window on when a check shows the read to lack it, since the
// read may serve the closes from the ex-date on on the new basis;
// no_price_read, of a session that the read did not serve;
// split_ratio_unknown, of a credit of less than a share that more than one
// ratio fits, which the split of the closes gave its ratio; or
// split_without_row, of an account that credits no split, since the split
// of the closes from the read before to the read after, when the read
// before served the ex-date, narrows the days that the split may take
// effect on to that date, more than another account's credit does. It returns how
// many days are split_not_in_prices, and how many of an account whose
// credit's split a check before its window shows the read to lack are
// priced, those before the window, at B 1.
func beforeOnly(t *testing.T, tr *truth, o *outcome) (missing, lacked int) {
	t.Helper()
	sp := tr.split
	if sp == nil {
		return 0, 0
	}
	ref, i := fmt.Sprintf("P%d", len(tr.ids)+1), slices.Index(tr.ids, sp.id)
	for _, first := range []nytime.Date{mustDays(t, tr.from, -14), nytime.DateOf(sp.before)} {
		in := tr.render(t)
		in.Prices[sp.id] = tr.readFrom(t, ref, sp.id, first, sp.before)
		after := outcomeOf(t, tr, in)
		what := fmt.Sprintf("only %s's read before Schwab applied its split, of %s on, not P%d", sp.id, first, i+1)
		checkTruth(t, tr, after, what)
		for _, as := range o.series.Accounts {
			now, allowed := seriesOf(t, after, as.AccountID), []string{"split_not_in_prices", "no_price_read", "split_ratio_unknown"}
			if tr.byID(as.AccountID).credit == "" {
				allowed = append(allowed, "split_without_row")
			}
			lacking := slices.ContainsFunc(now.Splits, func(s Split) bool { return s.ID == sp.id && s.Credit != "" && !s.Applied })
			for k, was := range as.Days {
				d := now.Days[k]
				if d.Mark != Missing {
					if h := heldOn(d, sp.id); lacking && h != nil && h.Price != nil && h.Price.Source == priceClose {
						lacked++
					}
					continue
				}
				if slices.ContainsFunc(d.Reasons, func(r Reason) bool { return r.Code == "split_not_in_prices" }) {
					missing++
				}
				if was.Mark != Missing && slices.ContainsFunc(d.Reasons, func(r Reason) bool {
					return !slices.Contains(allowed, r.Code) || !slices.Equal(r.IDs, []string{sp.id})
				}) {
					t.Errorf("%s: account %d's %s becomes missing %v", what, as.AccountID, d.Day, d.Reasons)
				}
			}
		}
	}
	return missing, lacked
}

// undoSplit gives the store of tr three reads of its split's stock: the
// read answered before Schwab applied the split, which lacks it; the read
// answered after tr's last day, which holds it; and, the basis read, one
// answered a day later that serves every close as it happened, as if
// Schwab had undone the split, which changes the closes before the
// ex-date back by the inverse of its ratio (D22.1). It checks the days
// against o, what the engine makes of tr: no day is wrong; each day of an
// account that credits the split that holds the stock is missing
// split_not_in_prices of it, since whether the basis read holds the split
// is not known; each other day that becomes missing is so for a reason of
// the stock, split_without_row, basis_mismatch or price_check_failed; and a
// day that holds no stock of it is as it was. It returns how many days are
// missing split_not_in_prices.
func undoSplit(t *testing.T, tr *truth, o *outcome) int {
	t.Helper()
	sp := tr.split
	if sp == nil {
		return 0
	}
	ref, answered := fmt.Sprintf("P%d", len(tr.ids)+2), tr.answered(t)
	sp.undone = ref
	defer func() { sp.undone = "" }()
	in := tr.render(t)
	in.Prices[sp.id] = revised(tr.readAt(t, fmt.Sprintf("P%d", len(tr.ids)+1), sp.id, sp.before),
		tr.readAt(t, fmt.Sprintf("P%d", slices.Index(tr.ids, sp.id)+1), sp.id, answered), tr.readAt(t, ref, sp.id, answered.Add(24*time.Hour)))
	after := outcomeOf(t, tr, in)
	what := fmt.Sprintf("%s's split undone by %s, its basis read", sp.id, ref)
	checkTruth(t, tr, after, what)
	n := 0
	for _, as := range o.series.Accounts {
		ta, now := tr.byID(as.AccountID), seriesOf(t, after, as.AccountID)
		for k, was := range as.Days {
			d := now.Days[k]
			switch {
			case heldOn(d, sp.id) == nil:
				if d.Mark != was.Mark || !sameCents(d.Cents, was.Cents) {
					t.Errorf("%s: account %d's %s, which holds none of it, is %s %v, was %s %v", what, as.AccountID, d.Day, d.Mark, d.Cents, was.Mark, was.Cents)
				}
			case ta.credit != "":
				n++
				if d.Mark != Missing || !slices.ContainsFunc(d.Reasons, func(r Reason) bool {
					return r.Code == "split_not_in_prices" && slices.Equal(r.IDs, []string{sp.id})
				}) {
					t.Errorf("%s: account %d's %s, which credits the split, is %s %v; want missing split_not_in_prices", what, as.AccountID, d.Day, d.Mark, d.Reasons)
				}
			case d.Mark == Missing && was.Mark != Missing && slices.ContainsFunc(d.Reasons, func(r Reason) bool {
				return !slices.Contains([]string{"split_without_row", "basis_mismatch", "price_check_failed"}, r.Code) || !slices.Equal(r.IDs, []string{sp.id})
			}):
				t.Errorf("%s: account %d's %s becomes missing %v", what, as.AccountID, d.Day, d.Reasons)
			}
		}
	}
	return n
}

// reusedTicker gives the read of a stock of tr, but the split's and the
// fund, the closes of another company that used its ticker, 3.7 times its
// own on every session, when every account that holds it on a day of o,
// what the engine makes of tr, holds a check of it: an admitted anchor that
// holds it, or a trade of it. It checks the days: no day is wrong, priced
// by the other company's closes; and each day that held it priced is
// missing, price_check_failed or basis_mismatch of it. It returns how many
// days become missing.
func reusedTicker(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) int {
	t.Helper()
	var ids []string
	for _, id := range tr.ids {
		if id == tr.fund || tr.split != nil && id == tr.split.id {
			continue
		}
		checked := true
		for _, as := range o.series.Accounts {
			a := o.accounts[as.AccountID]
			holds := slices.ContainsFunc(as.Days, func(d Day) bool { return heldOn(d, id) != nil })
			seen := slices.ContainsFunc(a.chain, func(x *anchor) bool { return x.held.micros[id] != 0 }) ||
				slices.ContainsFunc(a.rows, func(r *row) bool {
					return slices.ContainsFunc(r.Moves, func(m history.ValMove) bool { return m.Instrument == id && m.Price != nil })
				})
			checked = checked && (!holds || seen)
		}
		if checked {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return 0
	}
	id := ids[rnd.IntN(len(ids))]
	in := tr.render(t)
	v := *in.Prices[id]
	v.Bars = slices.Clone(v.Bars)
	for k := range v.Bars {
		v.Bars[k].Close *= 3.7
	}
	in.Prices[id] = &v
	after := outcomeOf(t, tr, in)
	what := id + "'s ticker of another company, its closes 3.7 times"
	checkTruth(t, tr, after, what)
	n := 0
	for _, as := range o.series.Accounts {
		now := seriesOf(t, after, as.AccountID)
		for k, was := range as.Days {
			if d := now.Days[k]; was.Mark != Missing && heldOn(was, id) != nil {
				n++
				if !onlyReasons(d, "price_check_failed", id) && !onlyReasons(d, "basis_mismatch", id) {
					t.Errorf("%s: account %d's %s is %s %v; want missing, its checks failing", what, as.AccountID, d.Day, d.Mark, d.Reasons)
				}
			}
		}
	}
	return n
}

// fundOff gives the read of tr's fund, when a trade of it verifies its
// closes, closes a cent above its net asset value on every session, more
// than half a cent a share from every trade of it, and checks the days: no
// day is wrong; and each day that held the fund priced by a close is
// missing, fund_unverified of it alone, but a day that an anchor holding it
// stands for, which its mark prices, or leaves missing, zero_mark, when it
// values a few millionths of a share at 0. It returns how many days become
// missing.
func fundOff(t *testing.T, tr *truth, o *outcome) int {
	t.Helper()
	traded := slices.ContainsFunc(tr.accounts, func(a *trueAccount) bool {
		return slices.ContainsFunc(a.events, func(e *event) bool { return e.price > 0 && e.moved.micros[tr.fund] != 0 })
	})
	if tr.fund == "" || !traded {
		return 0
	}
	in := tr.render(t)
	v := *in.Prices[tr.fund]
	v.Bars = slices.Clone(v.Bars)
	for k := range v.Bars {
		v.Bars[k].Close += 0.01
	}
	in.Prices[tr.fund] = &v
	after := outcomeOf(t, tr, in)
	what := tr.fund + "'s closes a cent above its net asset value"
	checkTruth(t, tr, after, what)
	n := 0
	for _, as := range o.series.Accounts {
		now := seriesOf(t, after, as.AccountID)
		for k, was := range as.Days {
			d := now.Days[k]
			if h := heldOn(was, tr.fund); was.Mark == Missing || h == nil || h.Price == nil || h.Price.Source != priceClose {
				continue
			}
			if p := heldOn(d, tr.fund).Price; d.Mark != Missing && (p == nil || p.Source != priceMark) {
				t.Errorf("%s: account %d's %s is %s, %s priced %+v; want its mark, or missing fund_unverified", what, as.AccountID, d.Day, d.Mark, tr.fund, p)
			} else if d.Mark == Missing {
				n++
				if !onlyReasons(d, "fund_unverified", tr.fund) && (d.Path != pathAt || !onlyReasons(d, "zero_mark", tr.fund)) {
					t.Errorf("%s: account %d's %s is missing %v; want fund_unverified of %s, or its anchor's mark of 0", what, as.AccountID, d.Day, d.Reasons, tr.fund)
				}
			}
		}
	}
	return n
}

// cutCoverage leaves a few days of an account of tr whose coverage leaves
// out none, o being what the engine makes of it, out of its coverage, or,
// when unknown, covers them by a History file of unknown completeness
// alone, and checks the days: no day is wrong; each day that becomes
// missing is not_whole, naming them, and, when unknown, the edit that says
// the file complete, or posting_assumed of an anchor that a stretch over
// them no longer settles; and no day among them but the last, whose end a path
// back from a later anchor may reach (D16), that no anchor stands for is
// rebuilt. It draws up to three such runs, in turn, until one cuts off a
// day, and returns how many days that one cuts off.
func cutCoverage(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome, unknown bool) int {
	t.Helper()
	var whole []*trueAccount
	for _, ta := range tr.accounts {
		if ta.gap == (dayRun{}) {
			whole = append(whole, ta)
		}
	}
	n := 0
	for range 3 {
		if len(whole) == 0 || n > 0 {
			break
		}
		n = cutRun(t, rnd, tr, o, whole[rnd.IntN(len(whole))], unknown)
	}
	return n
}

// cutRun leaves a few days of ta, an account of tr whose coverage leaves
// out none, out of its coverage, as cutCoverage says, and returns how many
// days they cut off.
func cutRun(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome, ta *trueAccount, unknown bool) int {
	t.Helper()
	start := mustDays(t, tr.from, rnd.IntN(30))
	g := dayRun{start, mustDays(t, start, rnd.IntN(4))}
	in := tr.render(t)
	in.Coverage = uncover(t, in.Coverage, ta.id, g)
	what := fmt.Sprintf("%v left out of account %d's coverage", g, ta.id)
	if unknown {
		in.Coverage = append(in.Coverage, history.ExportCoverage{
			AccountID: ta.id, Account: fmt.Sprintf("...%03d", ta.id), Source: sourceFileUnknown, From: g.From, To: g.To,
		})
		what += ", which a History file of unknown completeness covers"
	}
	after := outcomeOf(t, tr, in)
	checkTruth(t, tr, after, what)
	before, now := seriesOf(t, o, ta.id), seriesOf(t, after, ta.id)
	n := 0
	for i, d := range now.Days {
		if before.Days[i].Mark != Missing && d.Mark == Missing {
			n++
			if !slices.ContainsFunc(d.Reasons, func(r Reason) bool {
				return r.Code == "not_whole" && strings.Contains(r.Text, "no carrier covers "+g.String()+",") &&
					(!unknown || strings.Contains(r.Text, "schwabtx edit F… -completeness complete"))
			}) && !assumedIn(after.accounts[ta.id], d) {
				t.Errorf("%s: %s becomes missing, %v, without not_whole naming them", what, d.Day, d.Reasons)
			}
		}
		if g.From <= d.Day && d.Day < g.To && d.Mark == Rebuilt {
			t.Errorf("%s: %s, which no anchor stands for, is rebuilt %s from %s", what, d.Day, d.Path, d.Anchor)
		}
	}
	return n
}

// dropInside drops, each in turn, rows of tr, o being what the engine
// makes of it, each posted between the anchors of a crossable stretch that
// agrees, placed by neither by assumption and booked on or after the
// first's market date, but a split's credit, which dropCredit drops: up to
// three drawn at random, and every one between two anchors of one market
// date, such as interest posted at 21:00 between snapshots taken at 20:30
// and at 00:05. It checks the days: no other day's mark, cash or value
// changes, but that a row of the split's stock may leave the split's ratio
// not known (split_ratio_unknown), and that a stretch that no longer
// settles the rows that its anchors place by assumption leaves the days of
// the paths from them missing, posting_assumed, or to another anchor or
// path, held to the truth; and when the stretch shows it, every
// day from the first anchor's market date to the day before the last day
// whose rows the second may hold, the day it was taken when that was from
// 04:00 before a session opened, and, when the first was taken outside a
// session, every day that it would stand for, which, when the two anchors
// are of one market date, as one taken at 16:05 on Friday and one at 00:05
// on Saturday, the second would stand for too, is missing, disagrees,
// naming the stretch among any others that do not agree, and no day is
// wrong. A drop that leaves what the stretch's rows do not explain within
// its tolerance, as of a few millionths, shows nowhere, and leaves its
// days off by as much, which alone are not held to the truth. It returns
// how many days the drops make missing.
func dropInside(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) int {
	t.Helper()
	type target struct {
		account int64
		k       int
		ref     string
	}
	// targets are the rows that may be dropped, and shared those of them
	// between two anchors of one market date.
	var targets, shared []target
	for _, ta := range tr.accounts {
		a := o.accounts[ta.id]
		for k, s := range a.stretches {
			x, y := a.chain[k], a.chain[k+1]
			if !s.Crossable || !s.Agrees {
				continue
			}
			for _, r := range a.postedIn(x.FetchedAt, y.FetchedAt) {
				if r.Day >= x.MarketDate && !slices.Contains(x.assumed, r) && !slices.Contains(y.assumed, r) && !slices.Contains(splitActions, strings.ToLower(r.Kind)) {
					targets = append(targets, target{ta.id, k, r.Ref})
					if x.MarketDate == y.MarketDate {
						shared = append(shared, target{ta.id, k, r.Ref})
					}
				}
			}
		}
	}
	rnd.Shuffle(len(targets), func(i, j int) { targets[i], targets[j] = targets[j], targets[i] })
	targets = targets[:min(3, len(targets))]
	for _, x := range shared {
		if !slices.Contains(targets, x) {
			targets = append(targets, x)
		}
	}
	n := 0
	for _, at := range targets {
		in := tr.render(t)
		in.Rows = slices.DeleteFunc(in.Rows, func(x history.ValRow) bool { return x.AccountID == at.account && x.Ref == at.ref })
		after := outcomeOf(t, tr, in)
		what := at.ref + " dropped"
		a := after.accounts[at.account]
		s, x, y := a.stretches[at.k], a.chain[at.k], a.chain[at.k+1]
		through := heldThrough(t, y.FetchedAt)
		// inside reports whether the day d of the account of the id is one of
		// the stretch's days, which a drop that leaves what its rows do not
		// explain within its tolerance leaves off by as much.
		inside := func(id int64, d nytime.Date) bool {
			return id == at.account && x.MarketDate <= d && (d < through || !x.InSession && tr.sessionOf(t, d) == x.MarketDate)
		}
		if s.Agrees {
			checkTruthBut(t, tr, after, what, inside)
		} else {
			checkTruth(t, tr, after, what)
		}
		before, now := seriesOf(t, o, at.account), seriesOf(t, after, at.account)
		for i, d := range now.Days {
			was := before.Days[i]
			inside := inside(at.account, d.Day)
			switch {
			case inside && !s.Agrees:
				n++
				if d.Mark != Missing || slices.ContainsFunc(d.Reasons, func(r Reason) bool { return r.Code != "disagrees" }) ||
					!slices.ContainsFunc(d.Reasons, func(r Reason) bool { return slices.Equal(r.Refs, []string{x.Snapshot, y.Snapshot}) }) {
					t.Errorf("%s, between %s and %s, which does not agree: %s is %s %v, want missing disagrees", what, x.Snapshot, y.Snapshot, d.Day, d.Mark, d.Reasons)
				}
			case !inside:
				// A row of the split's stock dropped before its credit leaves what
				// the rows from an anchor give of the stock before and after the
				// credit off by the row, and the split's ratio not known. A
				// stretch that no longer settles the rows that its anchors place
				// by assumption leaves the days of the paths from them to others,
				// which checkTruth holds, or to none (assumedIn).
				changed := d.Mark != was.Mark || !sameCents(d.Cents, was.Cents) || !sameCents(d.CashCents, was.CashCents)
				moved := d.Anchor != was.Anchor || d.Path != was.Path
				if changed && (d.Mark != Missing && !moved ||
					d.Mark == Missing && !assumedIn(a, d) && (tr.split == nil || !onlyReasons(d, "split_ratio_unknown", tr.split.id))) {
					t.Errorf("%s, between %s and %s: %s, outside them, is %s %v %v, was %s %v", what, x.Snapshot, y.Snapshot, d.Day, d.Mark, d.Cents, d.Reasons, was.Mark, was.Cents)
				}
			}
		}
	}
	return n
}

// unknownAmount makes the amount of up to three rows of tr unknown, each in
// turn, o being what the engine makes of it: two drawn from all of them,
// and one posted after its account's last snapshot, when one is, which
// enters the one path that reaches its days, those from its day on; and
// checks the days: no day is wrong; and each day that becomes missing
// names the row, unknown_row, all of them before its day or all from its
// day on, unless an anchor fetched inside its posting window, which may
// hold it or not, places it by assumption, and but those missing
// posting_assumed of an anchor that the stretch over the row no longer
// settles. A day missing before names it too when the row enters every
// path that reaches it. It returns how many days become missing.
func unknownAmount(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) int {
	t.Helper()
	rows := tr.render(t).Rows
	picks := rnd.Perm(len(rows))[:min(2, len(rows))]
	posted := map[string]time.Time{}
	for _, ta := range tr.accounts {
		for _, e := range ta.events {
			posted[e.ref] = e.posted
		}
	}
	var late []int
	for i, x := range rows {
		snapshots := tr.byID(x.AccountID).snapshots
		if posted[x.Ref].After(snapshots[len(snapshots)-1].at) {
			late = append(late, i)
		}
	}
	if len(late) > 0 {
		if i := late[rnd.IntN(len(late))]; !slices.Contains(picks, i) {
			picks = append(picks, i)
		}
	}
	n := 0
	for _, i := range picks {
		in := tr.render(t)
		x := in.Rows[i]
		in.Rows[i].AmountCents = nil
		after := outcomeOf(t, tr, in)
		what := "the amount of " + x.Ref + " unknown"
		checkTruth(t, tr, after, what)
		before, now := seriesOf(t, o, x.AccountID), seriesOf(t, after, x.AccountID)
		var earlier, later bool
		for k, d := range now.Days {
			if before.Days[k].Mark == Missing || d.Mark != Missing {
				continue
			}
			if assumedIn(after.accounts[x.AccountID], d) {
				continue
			}
			n++
			earlier, later = earlier || d.Day < x.Day, later || d.Day >= x.Day
			if !slices.ContainsFunc(d.Reasons, func(r Reason) bool { return r.Code == "unknown_row" && slices.Equal(r.Refs, []string{x.Ref}) }) {
				t.Errorf("%s: %s becomes missing, %v, without naming it", what, d.Day, d.Reasons)
			}
		}
		// An anchor fetched inside the row's posting window may hold it or
		// not, so that it may enter every day of the anchor's paths.
		assumed := slices.ContainsFunc(after.accounts[x.AccountID].chain, func(a *anchor) bool {
			return slices.ContainsFunc(a.assumed, func(r *row) bool { return r.Ref == x.Ref })
		})
		if earlier && later && !assumed {
			t.Errorf("%s: days both before its day, %s, and from it on become missing", what, x.Day)
		}
	}
	return n
}

// sameCents reports whether a and b are both nil or the same amount.
func sameCents(a, b *int64) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }

// markPrice returns x's mark of the instrument id: the market values of its
// positions of id, each rounded to the cent, over their quantity, long less
// short, a unit's, exactly.
func markPrice(x *anchor, id string) *big.Rat {
	value, micros := new(big.Rat), int64(0)
	for _, p := range x.snap.Positions {
		if p.Instrument == id {
			cents, _ := dollarCents(*p.MarketValue)
			value.Add(value, big.NewRat(cents, 100))
			micros += *p.LongMicros - *p.ShortMicros
		}
	}
	return value.Mul(value, big.NewRat(1_000_000, micros))
}

// heldOn returns d's holding of the instrument id, nil when it keeps none.
func heldOn(d Day, id string) *Holding {
	for i := range d.Holdings {
		if d.Holdings[i].ID == id {
			return &d.Holdings[i]
		}
	}
	return nil
}

// A pricePick is a stock that an exact or rebuilt day of an account holds,
// priced by the close of the day's last session.
type pricePick struct {
	account int64
	day     nytime.Date
	id      string
	session nytime.Date
	ref     string
}

// pricePicks returns the stocks that the exact and rebuilt days of o, what
// the engine makes of tr, hold priced by a close, with their days: all of
// them, and those of days that an anchor stands for that holds a position
// of the stock.
func pricePicks(t *testing.T, o *outcome) (all, anchored []pricePick) {
	t.Helper()
	for _, as := range o.series.Accounts {
		a := o.accounts[as.AccountID]
		for _, d := range as.Days {
			if d.Mark == Missing {
				continue
			}
			for _, h := range d.Holdings {
				if h.Price == nil || h.Price.Source != priceClose {
					continue
				}
				p := pricePick{as.AccountID, d.Day, h.ID, h.Price.Session, h.Price.From}
				all = append(all, p)
				if d.Path == pathAt && anchorOf(t, a, d.Anchor).held.micros[h.ID] != 0 {
					anchored = append(anchored, p)
				}
			}
		}
	}
	return all, anchored
}

// drawPicks returns up to two of picks, drawn by rnd: one of first, when
// there is one, and one of all, of another stock or session.
func drawPicks(rnd *rand.Rand, all, first []pricePick) []pricePick {
	var out []pricePick
	for _, from := range [][]pricePick{first, all} {
		if len(from) == 0 {
			continue
		}
		p := from[rnd.IntN(len(from))]
		if !slices.ContainsFunc(out, func(q pricePick) bool { return q.id == p.id && q.session == p.session }) {
			out = append(out, p)
		}
	}
	return out
}

// onlyReasons reports whether d is missing for the reason of the code alone,
// about the instrument id alone, once or more.
func onlyReasons(d Day, code, id string) bool {
	return d.Mark == Missing && len(d.Reasons) > 0 && !slices.ContainsFunc(d.Reasons, func(r Reason) bool {
		return r.Code != code || !slices.Equal(r.IDs, []string{id})
	})
}

// window reports whether the last session of the day d is within five
// sessions either side of the credit of the truth's split in the account of
// the id, when the stock id is the split's, where no mark of a halt prices
// it: the mark may be of the old basis and the quantity of the new.
func (tr *truth) window(t *testing.T, account int64, id string, d nytime.Date) bool {
	t.Helper()
	credit := tr.byID(account).credit
	if tr.split == nil || id != tr.split.id || credit == "" {
		return false
	}
	from, okFrom := session(credit, -splitSessions)
	to, okTo := session(credit, splitSessions)
	s := tr.sessionOf(t, d)
	return okFrom && okTo && from <= s && s <= to
}

// dropCandle drops, each in turn, the candle of a session from the read of
// a stock that an exact or rebuilt day of o, what the engine makes of tr,
// holds priced by it: of a day that an anchor holding the stock stands for,
// as of a halt, and of any day. It checks the days: no day is wrong, and
// none is priced by another session's close; a day whose last session it
// is, which held the stock priced, is exact, the stock priced by the mark
// of the anchor that stands for it, when that anchor holds the stock at a
// market value that is not 0, and the day is not within five sessions of
// its account's credit of the truth's split of the stock (truth.window);
// missing zero_mark when it holds it at 0; and else missing no_candle,
// naming the stock alone; and every other day is as it was. It returns how
// many days a mark prices, and how many become missing.
func dropCandle(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) (marked, missing int) {
	t.Helper()
	all, anchored := pricePicks(t, o)
	for _, at := range drawPicks(rnd, all, anchored) {
		in := tr.render(t)
		v := in.Prices[at.id]
		v.Bars = slices.DeleteFunc(v.Bars, func(b history.PriceBar) bool { return b.Day == at.session })
		after := outcomeOf(t, tr, in)
		what := fmt.Sprintf("%s's candle of %s dropped", at.id, at.session)
		checkTruth(t, tr, after, what)
		for _, as := range o.series.Accounts {
			a, now := after.accounts[as.AccountID], seriesOf(t, after, as.AccountID)
			for i, was := range as.Days {
				d := now.Days[i]
				if was.Mark == Missing || heldOn(was, at.id) == nil || tr.sessionOf(t, d.Day) != at.session {
					if d.Mark != was.Mark || !sameCents(d.Cents, was.Cents) {
						t.Errorf("%s: account %d's %s is %s %v, was %s %v", what, as.AccountID, d.Day, d.Mark, d.Cents, was.Mark, was.Cents)
					}
					continue
				}
				x := anchorOf(t, a, d.Anchor)
				var worth *big.Rat
				if d.Path == pathAt && x.held.micros[at.id] != 0 && !tr.window(t, as.AccountID, at.id, d.Day) {
					worth = new(big.Rat).Mul(markPrice(x, at.id), big.NewRat(x.held.micros[at.id], 1_000_000))
				}
				switch {
				case worth != nil && worth.Sign() != 0:
					if p := heldOn(d, at.id).Price; d.Mark != Exact || p == nil || p.Source != priceMark {
						t.Errorf("%s: account %d's %s, which %s holding %s stands for, is %s %v; want exact, priced by its mark",
							what, as.AccountID, d.Day, x.Snapshot, at.id, d.Mark, d.Reasons)
					}
					marked++
				case worth != nil:
					missing++
					if !onlyReasons(d, "zero_mark", at.id) {
						t.Errorf("%s: account %d's %s, which %s, holding %s at 0, stands for, is %s %v; want missing zero_mark",
							what, as.AccountID, d.Day, x.Snapshot, at.id, d.Mark, d.Reasons)
					}
				default:
					missing++
					if !onlyReasons(d, "no_candle", at.id) || !slices.Equal(d.Reasons[0].Refs, []string{at.ref}) {
						t.Errorf("%s: account %d's %s, %s from %s, is %s %v; want missing no_candle of %s, naming %s",
							what, as.AccountID, d.Day, d.Path, d.Anchor, d.Mark, d.Reasons, at.id, at.ref)
					}
				}
			}
		}
	}
	return marked, missing
}

// zeroMark makes, each in turn, the market value of a stock 0 in the
// snapshot of an anchor that stands for a day of o, what the engine makes
// of tr, that holds the stock priced by a close, its holding figures and
// liquidation value less by as much, so that its cash is as it was; and
// drops the stock's candle of the day's session, as of a halt, so that the
// mark would price it: up to two such, drawn by rnd, of days outside the
// window of a credit of the truth's split, where no mark of a halt prices
// the stock (truth.window). It checks the days: no day is wrong; the anchor
// is admitted still; and each day that it stands for whose last session
// that is and that holds the stock is missing, zero_mark naming the stock
// and the anchor, never valued at 0. It returns how many days become
// missing so.
func zeroMark(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) int {
	t.Helper()
	_, anchored := pricePicks(t, o)
	anchored = slices.DeleteFunc(anchored, func(p pricePick) bool { return tr.window(t, p.account, p.id, p.day) })
	n := 0
	for _, at := range drawPicks(rnd, anchored, anchored) {
		days := seriesOf(t, o, at.account).Days
		day := days[slices.IndexFunc(days, func(d Day) bool { return d.Day == at.day })]
		in := tr.render(t)
		v := in.Prices[at.id]
		v.Bars = slices.DeleteFunc(v.Bars, func(b history.PriceBar) bool { return b.Day == at.session })
		s := &in.Snapshots[slices.IndexFunc(in.Snapshots, func(v history.ValSnapshot) bool { return v.Ref == day.Anchor })]
		for i, p := range s.Positions {
			if p.Instrument != at.id {
				continue
			}
			cents, _ := dollarCents(*p.MarketValue)
			figure := "longMarketValue"
			if *p.ShortMicros > 0 {
				figure = "shortMarketValue"
			}
			s.Positions[i].MarketValue = new(0.0)
			s.Figures[figure] = new(*s.Figures[figure] - cents)
			s.LiquidationCents = new(*s.LiquidationCents - cents)
			s.Figures["liquidationValue"] = s.LiquidationCents
		}
		after := outcomeOf(t, tr, in)
		what := fmt.Sprintf("%s's value of %s 0, and its candle of %s dropped", day.Anchor, at.id, at.session)
		checkTruth(t, tr, after, what)
		if x := anchorOf(t, after.accounts[at.account], day.Anchor); !x.Admitted {
			t.Errorf("%s: %s is refused, %v", what, x.Snapshot, x.Refused)
		}
		for _, d := range seriesOf(t, after, at.account).Days {
			if d.Path != pathAt || d.Anchor != day.Anchor || heldOn(d, at.id) == nil || tr.sessionOf(t, d.Day) != at.session {
				continue
			}
			n++
			if !onlyReasons(d, "zero_mark", at.id) || !slices.Equal(d.Reasons[0].Refs, []string{day.Anchor}) {
				t.Errorf("%s: account %d's %s is %s %v; want missing zero_mark of %s, naming %s", what, at.account, d.Day, d.Mark, d.Reasons, at.id, day.Anchor)
			}
		}
	}
	return n
}

// unread takes away, each in turn, the reads of up to two stocks that an
// exact or rebuilt day of o, what the engine makes of tr, holds priced, as
// the input gives a ticker that schwabtx prices has not read, or whose one
// read Schwab refused: of stocks but the fund, whose closes, unread, are
// not verified (fundOff). It checks the days: no day is wrong; each day
// that held the stock priced is missing, no_price_read naming it alone, a
// day that an anchor holding it stands for too; and every other day is as
// it was. It returns how many days become missing.
func unread(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) int {
	t.Helper()
	all, _ := pricePicks(t, o)
	var ids []string
	for _, p := range all {
		if !slices.Contains(ids, p.id) && p.id != tr.fund {
			ids = append(ids, p.id)
		}
	}
	rnd.Shuffle(len(ids), func(i, j int) { ids[i], ids[j] = ids[j], ids[i] })
	n := 0
	for k, id := range ids[:min(2, len(ids))] {
		in := tr.render(t)
		r := in.Prices[id].Basis
		in.Prices[id] = &history.ValPrices{}
		what := id + " unread"
		if k == 1 {
			r.Outcome, r.HTTPStatus, r.Candles = "refused", 400, 0
			in.Prices[id].Reads = []history.ValPriceRead{r}
			what = id + "'s one read refused"
		}
		after := outcomeOf(t, tr, in)
		checkTruth(t, tr, after, what)
		for _, as := range o.series.Accounts {
			now := seriesOf(t, after, as.AccountID)
			for i, was := range as.Days {
				d := now.Days[i]
				if was.Mark != Missing && heldOn(was, id) != nil {
					n++
					if !onlyReasons(d, "no_price_read", id) {
						t.Errorf("%s: account %d's %s is %s %v; want missing no_price_read of %s", what, as.AccountID, d.Day, d.Mark, d.Reasons, id)
					}
				} else if d.Mark != was.Mark || !sameCents(d.Cents, was.Cents) {
					t.Errorf("%s: account %d's %s is %s %v, was %s %v", what, as.AccountID, d.Day, d.Mark, d.Cents, was.Mark, was.Cents)
				}
			}
		}
	}
	return n
}

// provisionalCandle stamps, each in turn, the candle of a session of a
// stock that an exact or rebuilt day of o, what the engine makes of tr,
// holds priced by it at midnight in New York, as Schwab stamps the newest
// candle on its session's evening: up to two such. It checks the days:
// none changes its mark or value; and those whose last session it is that
// hold the stock priced by its close are noted close_provisional, naming
// it, and no others. It returns how many days are noted.
func provisionalCandle(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) int {
	t.Helper()
	all, _ := pricePicks(t, o)
	n := 0
	for _, at := range drawPicks(rnd, all, all) {
		in := tr.render(t)
		bars := in.Prices[at.id].Bars
		bars[slices.IndexFunc(bars, func(b history.PriceBar) bool { return b.Day == at.session })].Stamp = nyAt(t, at.session, 0, 0).UnixMilli()
		after := outcomeOf(t, tr, in)
		what := fmt.Sprintf("%s's candle of %s stamped at midnight", at.id, at.session)
		checkSeries(t, after, what)
		for _, as := range o.series.Accounts {
			now := seriesOf(t, after, as.AccountID)
			for i, was := range as.Days {
				d := now.Days[i]
				if d.Mark != was.Mark || !sameCents(d.Cents, was.Cents) {
					t.Errorf("%s: account %d's %s is %s %v, was %s %v", what, as.AccountID, d.Day, d.Mark, d.Cents, was.Mark, was.Cents)
				}
				h := heldOn(was, at.id)
				want := was.Mark != Missing && h != nil && h.Price.Source == priceClose && h.Price.Session == at.session
				noted := slices.ContainsFunc(d.Notes, func(r Reason) bool { return r.Code == "close_provisional" })
				if want {
					n++
				}
				if noted != want || noted && !slices.ContainsFunc(d.Notes, func(r Reason) bool {
					return r.Code == "close_provisional" && slices.Equal(r.IDs, []string{at.id}) && slices.Equal(r.Refs, []string{at.ref})
				}) {
					t.Errorf("%s: account %d's %s is noted %v; want close_provisional of %s %v", what, as.AccountID, d.Day, d.Notes, at.id, want)
				}
			}
		}
	}
	return n
}

// changedFor checks the days of after, what the engine makes of tr rendered
// and perturbed by what, against o, what it makes of tr as it is: each day
// that o values and after does not is missing for a reason that allowed
// says, or for a doubt of posting_assumed that a stretch no longer settles
// (assumedIn); and each day that both value but differently comes from
// another anchor or by another path, as when a stretch no longer settles a
// row that an anchor places by assumption, which checkTruth holds to the
// truth. It returns how many days become missing.
func changedFor(t *testing.T, o, after *outcome, what string, allowed func(Reason) bool) int {
	t.Helper()
	n := 0
	for _, as := range o.series.Accounts {
		now := seriesOf(t, after, as.AccountID)
		for k, was := range as.Days {
			d := now.Days[k]
			switch {
			case was.Mark == Missing:
			case d.Mark == Missing:
				n++
				if !slices.ContainsFunc(d.Reasons, allowed) && !assumedIn(after.accounts[as.AccountID], d) {
					t.Errorf("%s: account %d's %s becomes missing %v", what, as.AccountID, d.Day, d.Reasons)
				}
			case (d.Mark != was.Mark || !sameCents(d.Cents, was.Cents)) && d.Anchor == was.Anchor && d.Path == was.Path:
				t.Errorf("%s: account %d's %s is %s %s, %s from %s, was %s %s", what, as.AccountID, d.Day, d.Mark, worth(d.Cents), d.Path, d.Anchor,
					was.Mark, worth(was.Cents))
			}
		}
	}
	return n
}

// naming returns a test of a reason: whether it is of one of the codes and
// names the row of the ref.
func naming(ref string, codes ...string) func(Reason) bool {
	return func(r Reason) bool { return slices.Contains(codes, r.Code) && slices.Contains(r.Refs, ref) }
}

// settledIn reports whether a stretch of a, what the engine makes of an
// account, settles r, a row in doubt, taken otherwise as other says, what
// that adds to what the stretch's rows do not explain (D27): posted between
// the fetches of the anchors of a crossable stretch that agrees, and placed
// by neither by assumption, it would leave the stretch beyond its
// tolerance, widened by it, were it taken otherwise, and so it would with
// any set of the stretch's other doubts taken otherwise too, each widening
// the tolerance as much: of the rows that may have been posted between its
// anchors' fetches, settled or not, each as its alt says; and of the rows
// that either anchor places by assumption, each posted on the other side
// of the anchor's fetch. A stretch that holds more than maxFlips such
// doubts, or one of a row whose amount or quantity is not known, settles
// none.
func settledIn(a *account, r *row, other holdings) bool {
	for k, s := range a.stretches {
		x, y := a.chain[k], a.chain[k+1]
		_, atX := r.postedBy(x.FetchedAt)
		_, atY := r.postedBy(y.FetchedAt)
		if !s.Crossable || !s.Agrees || atX || atY || !r.at.After(x.FetchedAt) || r.at.After(y.FetchedAt) {
			continue
		}
		// others are the other doubts' rows and what each, taken otherwise,
		// adds to delta.
		type flip struct {
			r      *row
			effect holdings
		}
		var others []flip
		for _, d := range slices.Concat(a.doubts, a.restated) {
			_, dx := d.r.postedBy(x.FetchedAt)
			_, dy := d.r.postedBy(y.FetchedAt)
			if d.r == r || !dx && !dy && !d.r.undated && (!d.r.at.After(x.FetchedAt) || d.r.at.After(y.FetchedAt)) {
				continue
			}
			if d.open {
				return false
			}
			others = append(others, flip{d.r, d.alt})
		}
		for _, z := range []*anchor{x, y} {
			for _, d := range z.doubts {
				before, _ := d.r.postedBy(z.FetchedAt)
				var effect holdings
				if before == (z == y) {
					effect.add(d.r.moved, 1)
				} else {
					effect.add(d.r.moved, -1)
				}
				others = append(others, flip{d.r, effect})
			}
		}
		if len(others) >= maxFlips {
			return false
		}
		for set := range 1 << len(others) {
			delta := holdings{cash: s.CashCents, micros: maps.Clone(s.Micros)}
			delta.add(other, 1)
			tol := toleranceOf(x, y, a.postedIn(x.FetchedAt, y.FetchedAt)).widened(r)
			for i, o := range others {
				if set&(1<<i) != 0 {
					delta.add(o.effect, 1)
					tol = tol.widened(o.r)
				}
			}
			if tol.within(delta) {
				return false
			}
		}
		return true
	}
	return false
}

// rowOf returns a's row, counted or not, of the ref, nil for none.
func rowOf(a *account, ref string) *row {
	for _, r := range slices.Concat(a.rows, a.uncounted) {
		if r.Ref == ref {
			return r
		}
	}
	return nil
}

// flagged marks rows of tr, rendered, that the store counts rightly as
// rows in doubt (D27), each drawn by rnd from the counted rows that moved
// more than a dollar of cash: one flagged near_duplicate (doubtful_row),
// posted after its account's last snapshot when one is, which only the
// path forward from it then reaches; one of the API that is PENDING
// (pending_row); and one of cash alone flagged unpaired_sweep
// (sweep_unpaired). It checks the days: no day is
// wrong; each day that becomes missing names one of them by its code; and
// each that a stretch settles, posted between the anchors of a crossable
// stretch that agrees, which would not were it taken as not counted, is
// named by no day. It returns how many days become missing, and how many
// rows a stretch settles.
func flagged(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) (missing, settled int) {
	t.Helper()
	in := tr.render(t)
	var picked []int
	pick := func(fits func(history.ValRow) bool) int {
		var fit []int
		for i, x := range in.Rows {
			if abs(*x.AmountCents) > 100 && fits(x) && !slices.Contains(picked, i) {
				fit = append(fit, i)
			}
		}
		if len(fit) == 0 {
			return -1
		}
		i := fit[rnd.IntN(len(fit))]
		picked = append(picked, i)
		return i
	}
	// late reports whether x was posted after the last snapshot of its
	// account, so that only the path forward from that snapshot gives the
	// days that it enters, which no stretch settles.
	posted := map[string]time.Time{}
	for _, ta := range tr.accounts {
		for _, e := range ta.events {
			posted[e.ref] = e.posted
		}
	}
	late := func(x history.ValRow) bool {
		snapshots := tr.byID(x.AccountID).snapshots
		return posted[x.Ref].After(snapshots[len(snapshots)-1].at)
	}
	codes := map[string]string{}
	i := pick(late)
	if i < 0 {
		i = pick(func(history.ValRow) bool { return true })
	}
	if i >= 0 {
		in.Rows[i].Flags, codes[in.Rows[i].Ref] = []string{"near_duplicate"}, "doubtful_row"
	}
	if i := pick(func(x history.ValRow) bool { return x.Source == "api" }); i >= 0 {
		in.Rows[i].Status, codes[in.Rows[i].Ref] = "PENDING", "pending_row"
	}
	if i := pick(func(x history.ValRow) bool { return len(x.Moves) == 0 }); i >= 0 {
		in.Rows[i].Flags, codes[in.Rows[i].Ref] = []string{"unpaired_sweep"}, "sweep_unpaired"
	}
	after := outcomeOf(t, tr, in)
	what := fmt.Sprintf("rows in doubt that count rightly, %v", codes)
	checkTruth(t, tr, after, what)
	missing = changedFor(t, o, after, what, func(r Reason) bool { return len(r.Refs) == 1 && codes[r.Refs[0]] == r.Code })
	for _, x := range in.Rows {
		code, ok := codes[x.Ref]
		if !ok {
			continue
		}
		a := after.accounts[x.AccountID]
		if r := rowOf(a, x.Ref); !settledIn(a, r, r.moved) {
			continue
		}
		settled++
		for _, d := range seriesOf(t, after, x.AccountID).Days {
			if slices.ContainsFunc(d.Reasons, naming(x.Ref, code)) {
				t.Errorf("%s: account %d's %s names %s, which a stretch settles", what, x.AccountID, d.Day, x.Ref)
			}
		}
	}
	return missing, settled
}

// phantoms adds to tr, rendered, rows of no event of the truth, each of
// 100.00 to 5,000.00, in an account and posted at an instant of a session
// that rnd draws: a History deposit held out (waiting_row), which the
// store rightly does not count; and counted rows that the store wrongly
// counts, each in doubt: a deposit flagged near_duplicate (doubtful_row),
// an API deposit that is PENDING (pending_row), and a sweep of cash without
// its opposite (sweep_unpaired); and a sweep of an account out on a
// session and back on one of the next two, each without its opposite,
// which offset each other in a stretch that holds both, so that it settles
// neither (D27). It checks the days: no day is wrong, as the doubts of the
// counted ones leave each day that they enter by a one-sided path to none,
// and a stretch over one does not agree, or, over the two sweeps, agrees
// either way; each day that becomes missing names one of them by its code,
// or a stretch that does not agree; and the held-out deposit, when a
// stretch settles it, is named by no day. It returns how many days become
// missing.
func phantoms(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) int {
	t.Helper()
	in := tr.render(t)
	days := slices.Sorted(maps.Keys(tr.sessions))
	codes := map[string]string{}
	// addOn adds a row of the code, of the account ta, the session s and
	// cents, which mark marks; and add one of an account, a session and
	// cents that rnd draws.
	addOn := func(code string, ta *trueAccount, s nyse.Session, cents int64, mark func(*history.ValRow)) history.ValRow {
		x := history.ValRow{
			AccountID: ta.id, Ref: fmt.Sprintf("X%d", len(codes)+1), Source: "file", Kind: "MoneyLink Deposit", Category: "deposit",
			CountedWhy: "file", Day: s.Date, PostedDay: s.Date, AmountCents: new(cents),
		}
		mark(&x)
		codes[x.Ref] = code
		return x
	}
	add := func(code string, mark func(*history.ValRow)) history.ValRow {
		ta := tr.accounts[rnd.IntN(len(tr.accounts))]
		s := tr.sessions[days[rnd.IntN(len(days))]]
		return addOn(code, ta, s, int64(10_000+rnd.IntN(490_000)), mark)
	}
	heldOut := add("waiting_row", func(x *history.ValRow) { x.CountedWhy, x.Flags = "held_out", []string{"held_out"} })
	in.Uncounted = append(in.Uncounted, heldOut)
	in.Rows = append(in.Rows,
		add("doubtful_row", func(x *history.ValRow) { x.Flags = []string{"near_duplicate"} }),
		add("pending_row", func(x *history.ValRow) {
			x.Source, x.Kind, x.CountedWhy, x.Status, x.PostedDay = "api", "ACH_RECEIPT", "api", "PENDING", ""
			x.Time = nyAt(t, x.Day, 11, rnd.IntN(60))
		}),
		add("sweep_unpaired", func(x *history.ValRow) {
			x.Kind, x.Category, x.Flags = "Futures MM Sweep", "other", []string{"unpaired_sweep"}
			x.AmountCents = new(-*x.AmountCents)
		}))
	if len(days) > 2 {
		// The pair is drawn from a stream of its own, seeded by the first
		// day, so that each seed draws what it drew before it was added.
		first, _ := time.Parse(time.DateOnly, string(tr.from))
		pair := rand.New(rand.NewPCG(uint64(first.Unix()), 13))
		ta, i := tr.accounts[pair.IntN(len(tr.accounts))], pair.IntN(len(days)-2)
		cents := int64(10_000 + pair.IntN(490_000))
		for _, x := range []struct {
			day   nytime.Date
			cents int64
		}{{days[i], -cents}, {days[i+1+pair.IntN(2)], cents}} {
			in.Rows = append(in.Rows, addOn("sweep_unpaired", ta, tr.sessions[x.day], x.cents, func(x *history.ValRow) {
				x.Kind, x.Category, x.Flags = "Futures MM Sweep", "other", []string{"unpaired_sweep"}
			}))
		}
	}
	after := outcomeOf(t, tr, in)
	what := fmt.Sprintf("rows of no event of the truth, %v", codes)
	checkTruth(t, tr, after, what)
	n := changedFor(t, o, after, what, func(r Reason) bool {
		return r.Code == "disagrees" || len(r.Refs) == 1 && codes[r.Refs[0]] == r.Code
	})
	a := after.accounts[heldOut.AccountID]
	if r := rowOf(a, heldOut.Ref); settledIn(a, r, negated(r.moved)) {
		for _, d := range seriesOf(t, after, heldOut.AccountID).Days {
			if slices.ContainsFunc(d.Reasons, naming(heldOut.Ref, "waiting_row")) {
				t.Errorf("%s: account %d's %s names %s, which a stretch settles", what, heldOut.AccountID, d.Day, heldOut.Ref)
			}
		}
	}
	return n
}

// heldOut holds out a row of tr, rendered, drawn by rnd from its History
// rows that moved more than a dollar of cash or a share, but a split's
// credit, which dropCredit drops, as the store holds out a History row
// inside the API's coverage that no API row is: it
// checks the days: no day is wrong; and each day that becomes missing names
// it, waiting_row, or a stretch that does not agree, as one over it does.
// It returns how many days become missing.
func heldOut(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) int {
	t.Helper()
	in := tr.render(t)
	var fit []int
	for i, x := range in.Rows {
		if x.Source == "file" && !slices.Contains(splitActions, strings.ToLower(x.Kind)) &&
			(abs(*x.AmountCents) > 100 || slices.ContainsFunc(x.Moves, func(m history.ValMove) bool { return abs(*m.Micros) >= 1_000_000 })) {
			fit = append(fit, i)
		}
	}
	if len(fit) == 0 {
		return 0
	}
	i := fit[rnd.IntN(len(fit))]
	x := in.Rows[i]
	x.CountedWhy, x.Flags = "held_out", []string{"held_out"}
	in.Rows = slices.Delete(in.Rows, i, i+1)
	in.Uncounted = append(in.Uncounted, x)
	after := outcomeOf(t, tr, in)
	what := x.Ref + ", of the truth, held out"
	checkTruth(t, tr, after, what)
	return changedFor(t, o, after, what, func(r Reason) bool { return r.Code == "disagrees" || naming(x.Ref, "waiting_row")(r) })
}

// optionID returns the id of a call of tr's stock id expiring on exp, at a
// strike of 0.01, which no trade of the stock is at, and its instrument.
func optionID(id string, exp nytime.Date) (string, history.ValInstrument) {
	day, _ := time.Parse(time.DateOnly, string(exp))
	option := fmt.Sprintf("%s%sC00000010", id, day.Format("060102"))
	return option, history.ValInstrument{
		ID: option, Kind: "option", Symbol: option, AssetType: "OPTION", Multiplier: 100, Expiration: exp, PutCall: "CALL", Underlying: id, Strike: 0.01,
	}
}

// optionRows returns the rows of a call of 0 premium of the stock id of the
// account of the id, bought to open, or written when written says so, on
// the session open, at 10:00 New York, by an API row whose positionEffect
// is OPENING, and, unless ended is false, a History Expired row of it on
// the session exp, its expiration, which writes +1 contract as History may
// write a long's end, whatever its side; and the call's instrument.
func optionRows(t *testing.T, account int64, id string, open, exp nytime.Date, written, ended bool) ([]history.ValRow, string, history.ValInstrument) {
	t.Helper()
	option, v := optionID(id, exp)
	q := int64(1_000_000)
	if written {
		q = -q
	}
	buy := history.ValRow{
		AccountID: account, Ref: "X1", Source: "api", Kind: "TRADE", Category: "buy", CountedWhy: "api", Status: "VALID", Day: open,
		Time: nyAt(t, open, 10, 0), AmountCents: new(int64(0)),
		Moves: []history.ValMove{{Instrument: option, Micros: new(q), Price: new(0.0), PositionEffect: "OPENING", OpensShort: written}},
	}
	if written {
		buy.Category = "sell"
	}
	rows := []history.ValRow{buy}
	if ended {
		rows = append(rows, history.ValRow{
			AccountID: account, Ref: "X2", Source: "file", Kind: "Expired", Category: "other", CountedWhy: "file", Day: exp, PostedDay: exp,
			AmountCents: new(int64(0)), Moves: []history.ValMove{{Instrument: option, Micros: new(int64(1_000_000))}},
		})
	}
	return rows, option, v
}

// holding returns a copy of tr whose account of the id holds side, 1 or
// -1, of the option from its purchase or writing on the session open, at
// 10:00 New York, as an API row, to its end on the session exp, its
// expiration, by a History row posted that day, as optionRows renders
// them.
func (tr *truth) holding(t *testing.T, account int64, option string, open, exp nytime.Date, side int64) *truth {
	t.Helper()
	c := tr.copied()
	ca := c.byID(account)
	var opened, ended holdings
	opened.addMicros(option, side*1_000_000)
	ended.addMicros(option, -side*1_000_000)
	ca.events = append(ca.events,
		&event{ref: "X1", kind: "Trade", day: open, dated: open, posted: nyAt(t, open, 10, 0), moved: opened, api: true, timed: true},
		&event{ref: "X2", kind: "Expired", day: exp, dated: exp, posted: nyAt(t, exp, 16, 0), moved: ended})
	slices.SortStableFunc(ca.events, func(x, y *event) int { return cmp.Compare(x.day, y.day) })
	return c
}

// gapOf returns, of the account ta of tr, two sessions of tr from the
// first to the second of which, and to the end of the second, no snapshot
// of it was taken, the first after a snapshot of it, a session at least
// before the second, drawn by rnd; and whether there are any.
func gapOf(t *testing.T, rnd *rand.Rand, tr *truth, ta *trueAccount) (open, exp nytime.Date, ok bool) {
	t.Helper()
	days := slices.Sorted(maps.Keys(tr.sessions))
	type gap struct{ open, exp nytime.Date }
	var gaps []gap
	for i := range days {
		for j := i + 1; j < len(days) && j <= i+3; j++ {
			from, to := nyAt(t, days[i], 0, 0), nyAt(t, mustDays(t, days[j], 1), 0, 0)
			if !slices.ContainsFunc(ta.snapshots, func(s *trueSnapshot) bool { return !s.at.Before(from) && s.at.Before(to) }) &&
				slices.ContainsFunc(ta.snapshots, func(s *trueSnapshot) bool { return s.at.Before(from) }) {
				gaps = append(gaps, gap{days[i], days[j]})
			}
		}
	}
	if len(gaps) == 0 {
		return "", "", false
	}
	g := gaps[rnd.IntN(len(gaps))]
	return g.open, g.exp, true
}

// wrongSign adds to tr, rendered, a call of 0 premium bought to open and
// expired days later, between two snapshots of an account, with no
// snapshot taken from the session it was bought on to the end of its
// expiration: its History Expired row writes +1, as History may write a
// long's end, which D29 settles to -1 by its opening row. It checks the
// days against a copy of tr that holds the call from the purchase to the
// expiration: no day is wrong; and no day changes but those from the
// purchase to the day before the expiration, which hold the call, missing,
// since no mark prices it, and those it leaves to other anchors or paths,
// as changedFor allows. A sign left as written would leave the path back
// from a later anchor holding -2 calls before the purchase, and void it.
// It returns how many days become missing.
func wrongSign(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) int {
	t.Helper()
	ta := tr.accounts[rnd.IntN(len(tr.accounts))]
	open, exp, ok := gapOf(t, rnd, tr, ta)
	if !ok {
		return 0
	}
	in := tr.render(t)
	rows, option, v := optionRows(t, ta.id, tr.ids[0], open, exp, false, true)
	in.Rows, in.Instruments[option] = append(in.Rows, rows...), v
	after := outcomeOf(t, tr, in)
	what := fmt.Sprintf("a call bought on %s in account %d, its Expired row of %s written +1", open, ta.id, exp)
	checkTruth(t, tr.holding(t, ta.id, option, open, exp, 1), after, what)
	return changedFor(t, o, after, what, func(r Reason) bool {
		return r.Code == "unpriced" && slices.Equal(r.IDs, []string{option})
	})
}

// endless drops the snapshots of an account of tr, rendered, taken on
// or after the session five sessions before the last that tr values, or
// on or before the fifth of its first, so that a path forward, or back,
// gives the account's days there one-sided, and adds a call of 0 premium
// there with no row of its end: bought to open on the first of them,
// expiring on the next session, going forward, which the path holds after
// its expiration (option_without_end); and, going back, written to open on
// the second of tr's sessions, expiring on the third, as a covered call,
// which the path back from after it holds long before its writing, an
// opening sale while long (option_without_end, R2). It checks the days
// against a copy of tr that holds the call from its opening to its
// expiration, when it expired: no day is wrong, nor holds of the call what
// the truth does not. It returns how many days are missing
// option_without_end each way.
func endless(t *testing.T, rnd *rand.Rand, tr *truth) (forward, back int) {
	t.Helper()
	days := slices.Sorted(maps.Keys(tr.sessions))
	if len(days) < 12 {
		return 0, 0
	}
	ta := tr.accounts[rnd.IntN(len(tr.accounts))]
	for _, written := range []bool{false, true} {
		in := tr.render(t)
		var open, exp nytime.Date
		var keep func(time.Time) bool
		if written {
			open, exp = days[1], days[2]
			cut := tr.sessions[days[4]].Open
			keep = func(at time.Time) bool { return !at.Before(cut) }
		} else {
			open, exp = days[len(days)-5], days[len(days)-4]
			cut := tr.sessions[open].Open
			keep = func(at time.Time) bool { return at.Before(cut) }
		}
		in.Snapshots = slices.DeleteFunc(in.Snapshots, func(v history.ValSnapshot) bool { return v.AccountID == ta.id && !keep(v.FetchedAt) })
		if !slices.ContainsFunc(in.Snapshots, func(v history.ValSnapshot) bool { return v.AccountID == ta.id }) {
			continue
		}
		rows, option, v := optionRows(t, ta.id, tr.ids[0], open, exp, written, false)
		in.Rows, in.Instruments[option] = append(in.Rows, rows...), v
		after := outcomeOf(t, tr, in)
		what := fmt.Sprintf("a call of account %d without its end, bought on %s", ta.id, open)
		side := int64(1)
		if written {
			what, side = fmt.Sprintf("a covered call of account %d written on %s without its end", ta.id, open), -1
		}
		checkTruth(t, tr.holding(t, ta.id, option, open, exp, side), after, what)
		for _, d := range seriesOf(t, after, ta.id).Days {
			if !slices.ContainsFunc(d.Reasons, func(r Reason) bool { return r.Code == "option_without_end" && slices.Equal(r.IDs, []string{option}) }) {
				continue
			}
			if written {
				back++
			} else {
				forward++
			}
		}
	}
	return forward, back
}

// shareEvent books a journal of shares of tr, rendered, drawn by rnd, an
// API row when one is, as a share event (D23): an API row of the
// RECEIVE_AND_DELIVER kind that the probes have not settled, or a History
// Stock Div Dist row, which the truth's closes, adjusted for splits alone,
// take on the basis before it. It checks the days: no day is
// wrong; and each day that becomes missing is so for share_event of the
// stock, or, of a fund, for fund_unverified, as no trade or mark within
// five sessions of the event verifies its closes. It returns how many days
// become missing.
func shareEvent(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) int {
	t.Helper()
	in := tr.render(t)
	var fit []int
	for i, x := range in.Rows {
		if x.Kind == "Journal" && len(x.Moves) > 0 {
			fit = append(fit, i)
		}
	}
	if api := slices.DeleteFunc(slices.Clone(fit), func(i int) bool { return in.Rows[i].Source != "api" }); len(api) > 0 {
		fit = api
	}
	if len(fit) == 0 {
		return 0
	}
	x := &in.Rows[fit[rnd.IntN(len(fit))]]
	x.Kind, x.Category, x.Flags = "RECEIVE_AND_DELIVER", "other", []string{"awaits_probe"}
	if x.Source == "file" {
		x.Kind, x.Flags = "Stock Div Dist", nil
	}
	id := x.Moves[0].Instrument
	after := outcomeOf(t, tr, in)
	what := fmt.Sprintf("%s, a journal of %s, booked as a share event", x.Ref, id)
	checkTruth(t, tr, after, what)
	return changedFor(t, o, after, what, func(r Reason) bool {
		return (r.Code == "share_event" || r.Code == "fund_unverified" && id == tr.fund) && slices.Equal(r.IDs, []string{id})
	})
}

// spunOff adds to a copy of tr a spin-off, drawn by rnd: a History
// Spin-off row of 1 to 20 shares of one of its stocks, as the new shares,
// in an account that holds another at the end of the session before, on a
// session from the eighth of tr's to the eighth before its last, posted at
// noon, and taken on by every snapshot from then on (R6). The copy's
// closes, as tr's, are not adjusted for it. It checks the days of the copy:
// no day is wrong; no exact or rebuilt day of the account before the
// spin-off holds a stock that it held at the end of the session before,
// other than the new one, which Schwab may adjust the closes of a parent
// of for it (spin_off_parent); and none whose last session is within five
// sessions either side of it holds the new shares (spin_off_window). It
// returns how many days are missing spin_off_parent and spin_off_window.
func spunOff(t *testing.T, rnd *rand.Rand, tr *truth) (parent, window int) {
	t.Helper()
	days := slices.Sorted(maps.Keys(tr.sessions))
	if len(days) < 17 {
		return 0, 0
	}
	d := days[8+rnd.IntN(len(days)-16)]
	ta := tr.accounts[rnd.IntN(len(tr.accounts))]
	before := ta.endOf(mustDays(t, d, -1))
	var parents []string
	for _, id := range tr.ids {
		if abs(before.micros[id]) >= 1_000 && id != tr.fund {
			parents = append(parents, id)
		}
	}
	spun := tr.ids[rnd.IntN(len(tr.ids))]
	parents = slices.DeleteFunc(parents, func(id string) bool { return id == spun })
	if len(parents) == 0 || tr.split != nil && spun == tr.split.id {
		return 0, 0
	}
	copied := tr.copied()
	var moved holdings
	moved.addMicros(spun, int64(1+rnd.IntN(20))*1_000_000)
	ca := copied.byID(ta.id)
	ca.events = append(ca.events, &event{ref: "X1", kind: "Spin-off", day: d, dated: d, posted: nyAt(t, d, 12, 0), moved: moved})
	slices.SortStableFunc(ca.events, func(x, y *event) int { return cmp.Compare(x.day, y.day) })
	after := outcomeOf(t, copied, copied.render(t))
	what := fmt.Sprintf("a spin-off of %s in account %d on %s", spun, ta.id, d)
	checkTruth(t, copied, after, what)
	from, to := mustSession(t, d, -splitSessions), mustSession(t, d, splitSessions)
	for _, day := range seriesOf(t, after, ta.id).Days {
		if day.Mark == Missing {
			for _, r := range day.Reasons {
				switch {
				case r.Code == "spin_off_parent" && slices.Equal(r.Refs, []string{"X1"}):
					parent++
				case r.Code == "spin_off_window" && slices.Equal(r.Refs, []string{"X1"}):
					window++
				}
			}
			continue
		}
		for _, h := range day.Holdings {
			session := copied.sessionOf(t, day.Day)
			if day.Day < d && slices.Contains(parents, h.ID) || h.ID == spun && from <= session && session <= to {
				t.Errorf("%s: account %d's %s, %s, holds %s %s", what, ta.id, day.Day, day.Mark, formatMicros(h.Micros), h.ID)
			}
		}
	}
	return parent, window
}

// copied returns a copy of tr whose accounts' events and snapshots can be
// added to without changing tr's.
func (tr *truth) copied() *truth {
	c := *tr
	c.accounts = make([]*trueAccount, len(tr.accounts))
	for i, a := range tr.accounts {
		x := *a
		x.events, x.snapshots = slices.Clone(a.events), slices.Clone(a.snapshots)
		c.accounts[i] = &x
	}
	return &c
}

// mustSession returns the nth session after the date d, or the -nth before
// it.
func mustSession(t *testing.T, d nytime.Date, n int) nytime.Date {
	t.Helper()
	s, ok := session(d, n)
	if !ok {
		t.Fatalf("no %dth session from %s", n, d)
	}
	return s
}

// idConflict gives a stock of tr, rendered, that a day of o, what the engine
// makes of tr, holds priced, drawn by rnd, a conflict of two securities
// that share its id (D12). It checks the days: no day is wrong; each day
// that held it priced is missing, id_conflict of it alone; and every other
// day is as it was. It returns how many days become missing.
func idConflict(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) int {
	t.Helper()
	all, _ := pricePicks(t, o)
	if len(all) == 0 {
		return 0
	}
	id := all[rnd.IntN(len(all))].id
	in := tr.render(t)
	v := in.Instruments[id]
	v.Conflict = "its securities hold different CUSIPs: 000000001, 000000002"
	in.Instruments[id] = v
	after := outcomeOf(t, tr, in)
	what := id + " of two securities"
	checkTruth(t, tr, after, what)
	n := 0
	for _, as := range o.series.Accounts {
		now := seriesOf(t, after, as.AccountID)
		for k, was := range as.Days {
			d := now.Days[k]
			if was.Mark != Missing && heldOn(was, id) != nil {
				n++
				if !onlyReasons(d, "id_conflict", id) {
					t.Errorf("%s: account %d's %s is %s %v; want missing id_conflict of %s", what, as.AccountID, d.Day, d.Mark, d.Reasons, id)
				}
			} else if d.Mark != was.Mark || !sameCents(d.Cents, was.Cents) {
				t.Errorf("%s: account %d's %s is %s %v, was %s %v", what, as.AccountID, d.Day, d.Mark, d.Cents, was.Mark, was.Cents)
			}
		}
	}
	return n
}
