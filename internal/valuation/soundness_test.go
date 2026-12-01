package valuation

import (
	"cmp"
	"flag"
	"fmt"
	"maps"
	"math"
	"math/rand/v2"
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
	// ids are its stocks, and closes each one's close of each session.
	ids    []string
	closes map[string]map[nytime.Date]float64
	// accounts are its accounts, by id.
	accounts []*trueAccount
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
	// covered are the runs of days whose rows the store holds whole.
	covered []dayRun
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

// newTruth returns a truth that rnd draws: one or two accounts over 30 to
// 90 days from a day of 2001 to mid-2026, holidays and all, holding two or
// three stocks whose closes walk at random. Each account holds cash and
// some shares before its history; trades, deposits and withdrawals,
// dividends, transfers of shares and interest move them, in millionths of
// a share, as API rows with a time and without one, and as History rows,
// "as of" an earlier day when posted later, which write four places of a
// quantity, so that none is drawn that they would write as 0; snapshots
// are taken at 16:05 New York, at 00:05 the next day, as a schedule in
// Pacific time takes them, and now and then in session, and now and then
// Schwab's answer leaves out the liquidation value or a position; and the
// store's coverage holds every day whole but, now and then, a few.
func newTruth(t *testing.T, rnd *rand.Rand) *truth {
	t.Helper()
	start := time.Date(2001, time.January, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, rnd.IntN(9280))
	tr := &truth{
		from: dateOf(start), to: dateOf(start.AddDate(0, 0, 29+rnd.IntN(61))),
		sessions: map[nytime.Date]nyse.Session{}, closes: map[string]map[nytime.Date]float64{},
	}
	sessions, err := nyse.Between(tr.from, tr.to)
	if err != nil {
		t.Fatal(err)
	}
	tr.ids = []string{"AAA", "BBB", "CCC"}[:2+rnd.IntN(2)]
	for _, id := range tr.ids {
		tr.closes[id] = map[nytime.Date]float64{}
		p := 20 + rnd.Float64()*280
		for _, s := range sessions {
			p *= 1 + (rnd.Float64()-0.5)*0.04
			tr.closes[id][s.Date] = math.Round(p*100) / 100
		}
	}
	for _, s := range sessions {
		tr.sessions[s.Date] = s
	}
	snapshots := 0
	for id := range int64(1 + rnd.IntN(2)) {
		tr.accounts = append(tr.accounts, tr.account(t, rnd, id+1, &snapshots))
	}
	return tr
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
	a.opening.cash = int64(5_000+rnd.IntN(45_000)) * 100
	for _, x := range tr.ids {
		if rnd.IntN(2) == 0 {
			a.opening.addMicros(x, int64(10+rnd.IntN(190))*1_000_000)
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
	// written reports whether a quantity of q millionths is written as more
	// than 0 by an API row, or a History row, which writes four places.
	written := func(q int64, api bool) bool { return q != 0 && (api || abs(q) >= 50) }
	ny := nytime.NewYork()
	at := func(d nytime.Date, hour, minute int) time.Time {
		day, _ := time.Parse(time.DateOnly, string(d))
		return time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, ny)
	}
	for d := tr.from; d <= tr.to; d = mustDays(t, d, 1) {
		s, ok := tr.sessions[d]
		if !ok {
			if rnd.IntN(20) == 0 {
				api, timed := source()
				add("Deposit", d, at(d, 10+rnd.IntN(6), rnd.IntN(60)), holdings{cash: int64(100+rnd.IntN(4900)) * 100}, 0, api, timed)
			}
			continue
		}
		// Events of the session are posted in order through it.
		cursor := s.Open
		during := func() time.Time {
			cursor = cursor.Add(time.Duration(1+rnd.IntN(40)) * time.Minute)
			if !cursor.Before(s.Close) {
				cursor = s.Close.Add(-time.Minute)
			}
			return cursor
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
			if !written(q, api) {
				continue
			}
			price := math.Round(tr.closes[x][d]*(1+(rnd.Float64()-0.5)*0.01)*10_000) / 10_000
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
			add(kind, d, during(), moved, price, api, timed)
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
		}
		if rnd.IntN(16) == 0 {
			x := tr.ids[rnd.IntN(len(tr.ids))]
			api, timed := source()
			q := int64(1+rnd.IntN(20)) * 1_000_000
			if holding.micros[x] > 0 && rnd.IntN(2) == 0 {
				q = -(holding.micros[x] / 2)
			}
			if written(q, api) {
				var moved holdings
				moved.addMicros(x, q)
				add("Journal", d, during(), moved, 0, api, timed)
			}
		}
		if rnd.IntN(16) == 0 {
			// Interest, posted in the evening; History dates it on the next
			// session, "as of" its day.
			api, timed := source()
			e := add("Credit Interest", d, at(d, 21, rnd.IntN(30)), holdings{cash: int64(1 + rnd.IntN(2000))}, 0, api, timed)
			e.dated = sessionAfter(t, d, 1).Date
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
			s := &trueSnapshot{at: when, drift: (rnd.Float64() - 0.5) * 0.02, noCashBalance: rnd.IntN(10) == 0}
			switch rnd.IntN(40) {
			case 0:
				s.refuse = "no_liquidation_value"
			case 1:
				s.refuse = "positions_incomplete"
			}
			a.snapshots = append(a.snapshots, s)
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
	before, after := mustDays(t, tr.from, -7), mustDays(t, tr.to, 7)
	a.covered = []dayRun{{before, after}}
	if rnd.IntN(3) == 0 {
		gap := mustDays(t, tr.from, 1+rnd.IntN(25))
		a.covered = []dayRun{{before, mustDays(t, gap, -1)}, {mustDays(t, gap, 1+rnd.IntN(4)), after}}
	}
	return a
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

// render returns what the store would read of tr, and the days that each
// account's coverage holds whole, by account.
func (tr *truth) render(t *testing.T) (*history.ValuationInput, map[int64]covered) {
	t.Helper()
	in := &history.ValuationInput{Instruments: map[string]history.ValInstrument{}, Prices: map[string]*history.ValPrices{}}
	for _, id := range tr.ids {
		in.Instruments[id] = history.ValInstrument{ID: id, Kind: "stock", Symbol: id, AssetType: "EQUITY", Multiplier: 1}
	}
	cov := map[int64]covered{}
	for _, a := range tr.accounts {
		masked := fmt.Sprintf("...%03d", a.id)
		in.Accounts = append(in.Accounts, history.ValAccount{ID: a.id, Masked: masked, Label: "Schwab " + masked, Type: "MARGIN"})
		for _, e := range a.events {
			in.Rows = append(in.Rows, e.row(a.id))
		}
		for _, s := range a.snapshots {
			in.Snapshots = append(in.Snapshots, tr.snapshot(t, a, s))
		}
		for _, r := range a.covered {
			in.Coverage = append(in.Coverage, history.ExportCoverage{AccountID: a.id, Account: masked, Source: "api", From: r.From, To: r.To})
		}
		cov[a.id] = coveredBy(a.covered...)
	}
	slices.SortStableFunc(in.Rows, func(x, y history.ValRow) int {
		return cmp.Or(strings.Compare(string(x.Day), string(y.Day)), x.Time.Compare(y.Time), cmp.Compare(x.AccountID, y.AccountID),
			strings.Compare(x.Ref, y.Ref))
	})
	return in, cov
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
// drift, to the cent; its cash; and Schwab's figures of them, each rounded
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

// An outcome is what the engine makes of an input: its accounts, and each
// one's stretches, by id.
type outcome struct {
	accounts  map[int64]*account
	stretches map[int64][]Stretch
}

// outcomeOf returns what the engine makes of in, cov being the days each
// account's coverage holds whole.
func outcomeOf(t *testing.T, in *history.ValuationInput, cov map[int64]covered) *outcome {
	t.Helper()
	o := &outcome{accounts: accounts(t, in), stretches: map[int64][]Stretch{}}
	for id, a := range o.accounts {
		o.stretches[id] = a.stretches(cov[id])
	}
	return o
}

// misplaced returns the events of a that the engine, whose counted rows
// are rows, places on the other side of the instant t from where Schwab
// posted them, and what that puts the opening holdings of an anchor
// fetched at t off by.
func (a *trueAccount) misplaced(rows map[string]*row, t time.Time) ([]*event, holdings) {
	var out []*event
	var off holdings
	for _, e := range a.events {
		before, _ := rows[e.ref].postedBy(t)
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

// negated returns -h.
func negated(h holdings) holdings {
	var out holdings
	out.add(h, -1)
	return out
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
// snapshot, or posted after a 16:05 one), or anchors taken in session: one
// taken at or after 16:00 New York, or before 09:30, misplaces no row
// posted in the session of its posted date. The stretches join the
// admitted anchors, a refused snapshot's neighbours among them. Every
// stretch over covered days is crossable, and one over a day not covered
// is not; what its rows do not explain is what its anchors' misplaced rows
// put them off by, within its tolerance, so that it agrees when neither
// misplaces one; when it does not agree, the rows misplaced are its
// candidates, and when one or two of them put it off, each explains it.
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
// What no stretch can see is not checked: a row missing before the first
// anchor or after the last, which looks like holdings before the history,
// or coverage that holds a day whole without all its rows, where a
// missing row's day is in no stretch.
func TestSoundness(t *testing.T) {
	made := make([]atomic.Int64, len(perturbations))
	var misplaced, clean, rounded, joined atomic.Int64
	t.Run("seeds", func(t *testing.T) {
		for seed := range uint64(*seeds) {
			t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) {
				t.Parallel()
				rnd := rand.New(rand.NewPCG(seed, 5))
				tr := newTruth(t, rnd)
				in, cov := tr.render(t)
				o := outcomeOf(t, in, cov)
				misplaced.Add(int64(checkAnchors(t, tr, o)))
				c, r, j := checkStretches(t, tr, o)
				clean.Add(int64(c))
				rounded.Add(int64(r))
				joined.Add(int64(j))
				for i, p := range perturbations {
					made[i].Add(int64(perturb(t, rnd, tr, o, p)))
				}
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
		fmt.Fprintf(&b, "\n  covered %v", a.covered)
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
			if crossable := coversAll(t, ta.covered, x.MarketDate, y.MarketDate); s.Crossable != crossable {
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
		in, cov := tr.render(t)
		i := slices.IndexFunc(in.Rows, func(x history.ValRow) bool { return x.Ref == at.ref })
		added := p.make(rnd, in, i)
		after := outcomeOf(t, in, cov)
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
