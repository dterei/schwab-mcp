package valuation

import (
	"cmp"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nyse"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// The basis of a price (D21-D26 of the design). A holding is worth its
// quantity as held, Q_held, times the close as the basis read R of its
// prices served it, A_R, times B, which puts the quantity on the basis of
// that close: the ratios of the splits credited after the day and applied
// in R, over those of the splits credited on or before it and not applied
// in R. Quantities change basis at a split's credit, its counted row;
// closes at its first day on the new basis, which Schwab's adjusted closes
// carry; so B is right whichever comes first, and the first day on the
// new basis never enters it.

// splitActions are the actions of History's rows, in lower case, that
// credit an account's shares of an instrument on a split (D22.2): a
// reverse split's among them, whose ratio is below 1.
var splitActions = []string{"stock split", "reverse split"}

// cashInLieu is the action of a History row, in lower case, that pays in
// cash the fraction of a share that a split leaves.
const cashInLieu = "cash in lieu"

const (
	// splitSessions are the sessions either side of a split's credit within
	// which its first day on the new basis is taken to lie (inferred): a
	// read of prices answered after the close of the fifth session after
	// the credit's day holds the split (D22), a check of a price within
	// them is skipped (D26), and so is a mark of a halt.
	splitSessions = 5
	// lieuSessions are the sessions either side of a split's credit within
	// which a Cash In Lieu row pays the fraction that it leaves (D22.2).
	lieuSessions = 10
	// maxRatio is the largest p and q of a split of p for q (RP §4.4).
	maxRatio = 50
)

var (
	// bandLow and bandHigh bound a check (D26): an observation passes when
	// it is from 0.8 to 1.25 times the close of its session times its
	// basis, both included. Evening marks follow extended hours, trades are
	// intraday, and a split is a factor of 1.5 or more, but 5 for 4, which
	// the band cannot tell from a day's move (inferred band).
	bandLow, bandHigh = big.NewRat(4, 5), big.NewRat(5, 4)
	// halfCent is half a cent, in dollars: how far a fund's trade may be
	// from the close of its session times its basis, a share, for its
	// closes to be verified (D25); and how far a position's market value,
	// rounded to the cent, may be from what Schwab summed.
	halfCent = big.NewRat(1, 200)
)

// Whether the basis read of an instrument's prices holds a split (D22).
type inRead int

const (
	readUnknown inRead = iota
	readHolds
	readLacks
)

// A credit is a counted History row that credited an account's shares of
// an instrument on a split (D21, D22.2): from its day on, the account holds
// the instrument on the new basis.
type credit struct {
	r *row
	// added is what it moved of the instrument, and rebuilds what the
	// account held of it before and after the row by the rows from each
	// anchor that its ratio is worked out from, none when no admitted
	// anchor gives them.
	added    int64
	rebuilds []rebuild
	// lieu says that a Cash In Lieu row of the instrument is within
	// lieuSessions sessions of its day.
	lieu bool
	// ratio is the split's ratio, r of D21, {0, 0} when not known, and
	// unknown the reason split_ratio_unknown when not.
	ratio   Ratio
	unknown Reason
	// held says whether the basis read holds the split.
	held inRead
	// revision is the split of the closes that it joins, nil for none.
	revision *revision
	// from and to are the sessions splitSessions before and after its day:
	// its window, inside which the first day on the new basis lies.
	from, to nytime.Date
}

// A rebuild is what an account held of an instrument by the rows from
// anchor: before, at the end of the day before a credit's row, H_before,
// and after, at the end of its day, H_after; rows count the History rows
// of the instrument on that path, the credit among them, each of which may
// be 50 millionths off.
type rebuild struct {
	anchor        *anchor
	before, after int64
	rows          int
}

// A revision is a split of an instrument's closes from one of its reads to
// the next (D22.1, history.CompareCloses): the newer read's closes of every
// day before the first day on the new basis are the older's divided by its
// ratio. That day lies from first to last: from the adjustment's Before,
// the newer read's first day after the last common day that changed, to
// that day itself when the older read served it, unchanged, and else to
// the day that the newer read was answered on, by when Schwab had applied
// the split; and, of a revision whose every common day changed, from the
// day after the newer read's last served day. A credit that joins it
// narrows it to the credit's window.
type revision struct {
	history.ValPriceAdjustment
	ratio       Ratio
	first, last nytime.Date
	// credits are the credits that join it, of any account; trusted says
	// that it is a split: its ratio is outside 0.8 to 1.25, or a credit
	// joins it (D22).
	credits []*credit
	trusted bool
}

// An accountBasis is what the series knows of the basis of an instrument's
// closes in an account: the account's credits of it, in order of day; the
// windows of its split and share events, inside which no check is made and
// no mark prices a halt; and the cuts that leave days of it unpriced.
type accountBasis struct {
	credits []*credit
	windows []dayRun
	cuts    []cut
	// splits are the splits of the instrument that the account's days
	// rest on (AccountSeries.Splits).
	splits []Split
}

// A cut leaves days of an instrument unpriced in an account, for a reason:
// those before a day, everyDay for every day; and those whose holdings
// come from an anchor fetched before an instant, the zero time for none.
type cut struct {
	before  nytime.Date
	fetched time.Time
	reason  Reason
}

// holds reports whether k leaves the day d unpriced, its holdings coming
// from the anchor from, nil for none.
func (k cut) holds(d nytime.Date, from *anchor) bool {
	return d < k.before || from != nil && from.FetchedAt.Before(k.fetched)
}

// at returns B of the day d (D21), and whether it is known: the ratios of
// the credits after d whose split the basis read holds, over those of the
// credits on or before it whose split it lacks. It is not known when a
// credit's split may or may not be in the read, when a ratio that it needs
// is not known, or when it does not fit in an int64 over an int64.
func (b *accountBasis) at(d nytime.Date) (Ratio, bool) {
	return b.assuming(d, nil, readUnknown)
}

// assuming returns B of the day d, as at does, with the read taken to hold
// the split of the credit c, or to lack it, as held says.
func (b *accountBasis) assuming(d nytime.Date, c *credit, held inRead) (Ratio, bool) {
	if b == nil {
		return Ratio{1, 1}, true
	}
	v := big.NewRat(1, 1)
	for _, x := range b.credits {
		h := x.held
		if x == c {
			h = held
		}
		after := x.r.Day > d
		switch {
		case h == readUnknown:
			return Ratio{}, false
		case after && h == readHolds || !after && h == readLacks:
			if x.ratio.Num == 0 {
				return Ratio{}, false
			}
			r := big.NewRat(x.ratio.Num, x.ratio.Den)
			if after {
				v.Mul(v, r)
			} else {
				v.Quo(v, r)
			}
		}
	}
	if !v.Num().IsInt64() || !v.Denom().IsInt64() {
		return Ratio{}, false
	}
	return Ratio{v.Num().Int64(), v.Denom().Int64()}, true
}

// inWindow reports whether the session s is inside a window of b, as are
// the days whose last session it is.
func (b *accountBasis) inWindow(s nytime.Date) bool {
	return b != nil && slices.ContainsFunc(b.windows, func(w dayRun) bool { return w.From <= s && s <= w.To })
}

// A sighting is a price of an instrument that a check compares with the
// close of its session times its basis (D26): a counted trade's price, or
// an anchor's mark.
type sighting struct {
	// ref is the row's ref or the anchor's, day its day, the row's or the
	// anchor's market date, and session the last session on or before it;
	// at is when the row was posted or the anchor fetched, which orders the
	// sightings of a day.
	ref          string
	day, session nytime.Date
	at           time.Time
	// anchor is the anchor whose mark it is, nil for a trade's price.
	anchor *anchor
	// price is the price of a unit, exactly; of a mark, value, its market
	// values to the cent, over micros, its quantity, and room is how far
	// value may be from what Schwab's market values summed before each was
	// rounded to the cent: half a cent a position.
	price  *big.Rat
	value  *big.Rat
	micros int64
	room   *big.Rat
	// id is the instrument, and sent a trade's price as the row gave it.
	id   string
	sent float64
}

// what says what s is, in words.
func (s sighting) what() string {
	if s.anchor == nil {
		return fmt.Sprintf("%s's price of %s on %s, %s a share,", s.ref, s.id, s.day, formatDollars(s.sent))
	}
	return fmt.Sprintf("%s's mark of %s, %s a share, its market value of %s over its %s,", s.ref, s.id, formatRat(s.price),
		formatRat(s.value), formatMicros(s.micros))
}

// sightingsOf returns the sightings of the instrument id in the account a,
// in order of day and then of when: the prices of its counted rows' moves
// of id, and the marks of its admitted anchors that hold id, whose market
// values, as Schwab sent them, sum to a figure of the quantity's sign. It
// works them out once, and keeps them.
func (f *facts) sightingsOf(a *account, id string) []sighting {
	key := accountID{a.ID, id}
	if out, ok := f.sightings[key]; ok {
		return out
	}
	var out []sighting
	for _, r := range f.byID[a.ID][id] {
		for _, m := range r.Moves {
			if m.Instrument != id || m.Price == nil || !(*m.Price > 0) {
				continue
			}
			s, ok := f.sessionOf(r.Day)
			price := new(big.Rat).SetFloat64(*m.Price)
			if !ok || price == nil {
				continue
			}
			out = append(out, sighting{ref: r.Ref, day: r.Day, session: s, at: r.at, price: price, id: id, sent: *m.Price})
		}
	}
	for _, x := range a.chain {
		q := x.held.micros[id]
		if q == 0 {
			continue
		}
		o, ok := markOf(x, id, calendarDay{x.MarketDate, x.MarketDate})
		if !ok || o.per == nil {
			continue
		}
		value := new(big.Rat).Mul(o.per, big.NewRat(q, 1_000_000))
		positions := int64(0)
		for _, p := range x.snap.Positions {
			if p.Instrument == id {
				positions++
			}
		}
		out = append(out, sighting{
			ref: x.Snapshot, day: x.MarketDate, session: x.MarketDate, at: x.FetchedAt, anchor: x, price: o.per, value: value, micros: q,
			room: new(big.Rat).Mul(halfCent, big.NewRat(positions, 1)), id: id,
		})
	}
	slices.SortStableFunc(out, func(x, y sighting) int { return cmp.Or(cmp.Compare(x.day, y.day), x.at.Compare(y.at)) })
	f.sightings[key] = out
	return out
}

// An accountID names an instrument, by its id, in an account, by its id.
type accountID struct {
	account int64
	id      string
}

// sessionOf returns the last session on or before the day d, as sessionOf
// does, once for each day.
func (f *facts) sessionOf(d nytime.Date) (nytime.Date, bool) {
	if s, ok := f.sessions[d]; ok {
		return s, s != ""
	}
	s, _ := sessionOf(d)
	f.sessions[d] = s
	return s, s != ""
}

// basisOf works out what the series knows of the basis of the closes of
// ip, the instrument id, which takes closes, in each of accounts (D21,
// D22, D26): its credits and their ratios, whether its basis read holds
// each split, and the days that are not priced because of it.
//
//   - A split of the closes from one read to the next whose ratio is within
//     0.8 to 1.25, as 49/50 is of a factor of 0.98, is taken for a split
//     only when a credit joins it (CompareCloses takes any factor within
//     1e-5 of a ratio of p and q up to 50 for a split); else it, and any
//     other change of every close before a day by one factor, as a
//     dividend's adjustment would be, leaves the instrument's days before
//     its first day on the new basis unpriced in every account
//     (adjustment_unknown).
//   - A credit's ratio is a split of the closes that it joins: one whose
//     window its window meets, whose ratio takes what the account held
//     before the credit to what it held after, within History's places, or
//     short of it by less than a share when a Cash In Lieu row pays the
//     fraction. Else it is the one ratio of p for q, each from 1 to 50,
//     that does so within History's places; or, when a Cash In Lieu row
//     pays the fraction, the simplest that does so or falls short by less
//     than a share (fit). What the account held is what the rows from an
//     anchor either side of the credit give, when the rows of the stretch
//     between them explain what its anchors held of the instrument
//     (creditOf). Else the ratio is not known, and the account's days of
//     the instrument before the credit are not priced
//     (split_ratio_unknown); so too when a split of the closes that its
//     window meets has another ratio.
//   - The basis read holds a credit's split when a split of the closes
//     joins it, or when it was answered after the fifth session after the
//     credit's day had closed (inferred); else when a check of a price
//     before the credit's window fits one choice, held or not, and no such
//     check fits the other alone. Else every day of the instrument in the
//     account is unpriced (split_not_in_prices) until a read answered
//     after then.
//   - A split of the closes that is a split, and a credit of another
//     account that no such split holds, are splits that every account
//     holding the instrument must credit: in an account with no credit
//     within its window, the days of the instrument before the last day
//     that the split may take effect on, and those whose holdings come from
//     an anchor fetched before the fifth session after it had ended, which
//     may hold the old basis, are unpriced (split_without_row). That is
//     strict: an account that sold the instrument before the split needs
//     no credit, and its quantities are then on the old basis, which B of
//     its credits would not convert.
func (f *facts) basisOf(ip *instrumentPrices, id string, accounts []*account) {
	revisions := f.revisions(ip, id)
	ip.basis = map[int64]*accountBasis{}
	var credits []*credit
	for _, a := range accounts {
		b := &accountBasis{}
		for _, r := range f.byID[a.ID][id] {
			if r.Source == "file" && slices.Contains(splitActions, strings.ToLower(r.Kind)) && slices.Contains(r.exact, id) {
				c := f.creditOf(a, r, id)
				b.credits = append(b.credits, c)
				b.windows = append(b.windows, dayRun{c.from, c.to})
				credits = append(credits, c)
			}
		}
		for _, e := range f.events[id] {
			if e.account == a.ID {
				from, okFrom := session(e.day, -splitSessions)
				to, okTo := session(e.day, splitSessions)
				if okFrom && okTo {
					b.windows = append(b.windows, dayRun{from, to})
				}
			}
		}
		ip.basis[a.ID] = b
	}
	f.join(revisions, credits, id)
	for _, v := range revisions {
		if !v.trusted {
			ip.cuts = append(ip.cuts, cut{before: v.last, reason: Reason{
				Code: "adjustment_unknown", IDs: []string{id}, Refs: []string{v.Older, v.Newer},
				Text: fmt.Sprintf("%s, a factor within 0.8 to 1.25, which the series takes for a split only with a row that credits it, and none does: "+
					"its closes are not used before %s, by when it took effect", v.describe(id), v.last),
			}})
		}
	}
	read := ip.read
	for _, c := range credits {
		switch {
		case c.revision != nil:
			c.held = readHolds
		case read != nil:
			if fifth, ok := session(c.r.Day, splitSessions); ok {
				if s, _, err := nyse.On(fifth); err == nil && !read.AnsweredAt.Before(s.Close) {
					c.held = readHolds
				}
			}
		}
	}
	f.decide(ip, id, accounts)
	for _, a := range accounts {
		b := ip.basis[a.ID]
		for _, c := range b.credits {
			if c.ratio.Num == 0 {
				b.cuts = append(b.cuts, cut{before: c.r.Day, reason: c.unknown})
			}
			if c.held == readUnknown {
				b.cuts = append(b.cuts, cut{before: everyDay, reason: c.notInPrices(id, read)})
			}
			b.splits = append(b.splits, c.split(id))
		}
	}
	f.withoutRows(ip, id, accounts, revisions, credits)
}

// revisions returns the splits of the closes of the instrument id, whose
// prices ip holds, from one read to the next, in order, each with the days
// its first day on the new basis lies within; and adds to ip's cuts any
// other change of every close before a day by one factor, as a dividend's
// adjustment would be, which leaves the days before then unpriced in every
// account (adjustment_unknown).
func (f *facts) revisions(ip *instrumentPrices, id string) []*revision {
	v := f.in.Prices[id]
	if v == nil {
		return nil
	}
	reads := map[string]history.ValPriceRead{}
	for _, r := range v.Reads {
		reads[r.Ref] = r
	}
	var out []*revision
	for _, a := range v.Adjustments {
		if a.Kind != "split" && a.Kind != "dividend" && (a.Kind != "revision" || a.Factor == 0) {
			continue
		}
		x := &revision{ValPriceAdjustment: a}
		x.first, x.last = changedBefore(a, reads[a.Older], reads[a.Newer])
		if a.Kind == "split" {
			x.ratio = Ratio{int64(a.P), int64(a.Q)}
			x.trusted = x.ratio.Num*5 < x.ratio.Den*4 || x.ratio.Num*4 > x.ratio.Den*5
			out = append(out, x)
			continue
		}
		ip.cuts = append(ip.cuts, cut{before: x.last, reason: Reason{
			Code: "adjustment_unknown", IDs: []string{id}, Refs: []string{a.Older, a.Newer},
			Text: fmt.Sprintf("%s's closes of %s before %s are %s's times %s, which is no split's ratio, as an adjustment for a dividend would be, "+
				"which Schwab is not known to make (Q8): its closes are not used before %s, by when it took effect",
				a.Newer, id, x.first, a.Older, formatFactor(a.Factor), x.last),
		}})
	}
	return out
}

// changedBefore returns the days that the first day on the new basis of
// a, an adjustment of every close before a day from the read older to the
// read newer, lies within (revision).
func changedBefore(a history.ValPriceAdjustment, older, newer history.ValPriceRead) (first, last nytime.Date) {
	answered := nytime.DateOf(newer.AnsweredAt)
	if a.Before == "" {
		first = mustAddDays(servedLast(newer), 1)
		return first, max(first, answered)
	}
	if older.First <= a.Before && a.Before <= servedLast(older) {
		return a.Before, a.Before
	}
	return a.Before, max(a.Before, answered)
}

// servedLast returns the last day that the read r may have served a candle
// of: its last day asked for, or the last session closed when Schwab
// answered, when that is earlier.
func servedLast(r history.ValPriceRead) nytime.Date {
	if s, err := nyse.LastClosed(r.AnsweredAt); err == nil && s.Date < r.Last {
		return s.Date
	}
	return r.Last
}

// describe says what v shows of the closes of the instrument id.
func (v *revision) describe(id string) string {
	if v.Before == "" {
		return fmt.Sprintf("%s's closes of %s are %s's times %d/%d on every day that both served, as of a %d-for-%d split",
			v.Newer, id, v.Older, v.Q, v.P, v.P, v.Q)
	}
	return fmt.Sprintf("%s's closes of %s before %s are %s's times %d/%d, as of a %d-for-%d split", v.Newer, id, v.Before, v.Older, v.Q, v.P, v.P, v.Q)
}

// creditOf returns r, a counted History row of a split of the account a
// that moved the instrument id, as a credit, with its ratio worked out
// from what a held of id before and after it (D22.2), by the rows from a's
// latest admitted anchor of a market date on or before its day, or, when
// that gives no ratio, from its first of a market date after it, which
// may hold a row of the instrument that the first places by assumption on
// the wrong side of its fetch. When the rows of the stretch between them
// do not explain what they held of it (explains), no ratio is known: the
// rows may lack one, or hold one too many, which leaves what the account
// held off by as much, and some ratio of p and q up to 50 may fit that
// within History's places by chance.
func (f *facts) creditOf(a *account, r *row, id string) *credit {
	c := &credit{r: r, added: r.moved.micros[id]}
	c.from, _ = session(r.Day, -splitSessions)
	c.to, _ = session(r.Day, splitSessions)
	for _, x := range f.lieus[a.ID] {
		if x.Instrument == id && c.within(x.Day, lieuSessions) {
			c.lieu = true
		}
	}
	if len(a.chain) == 0 {
		c.unknown = c.unknownRatio(id, "no snapshot anchors the account, so that what it held is not known")
		return c
	}
	k := a.firstOf(mustAddDays(r.Day, 1))
	if k > 0 && k < len(a.chain) && !a.explains(k-1, id) {
		s := a.stretches[k-1]
		c.unknown = c.unknownRatio(id, fmt.Sprintf("the rows between %s and %s, whose stretch holds it, do not explain what they held of it, "+
			"so that what the account held before and after it is not known", s.From, s.To))
		return c
	}
	for _, x := range a.chain[max(k-1, 0):min(k+1, len(a.chain))] {
		h := x.open.clone()
		h.add(a.sums.at(r.Day), 1)
		b := rebuild{anchor: x, after: h.micros[id], rows: a.historyRows(x, r.Day, id)}
		b.before = b.after - c.added
		if !r.enters(x, r.Day) {
			// The anchor holds the credit, whose quantity H_before then takes.
			b.rows++
		}
		c.rebuilds = append(c.rebuilds, b)
	}
	for i, b := range c.rebuilds {
		ratio, why := c.fit(b)
		if why == "" {
			c.ratio, c.unknown = ratio, Reason{}
			break
		}
		if i == 0 {
			c.unknown = c.unknownRatio(id, why)
		}
	}
	return c
}

// explains reports whether the rows of a's kth stretch explain what its
// anchors held of the instrument id: what they do not explain of it is
// within the stretch's tolerance (D17), and none of them moved it by a
// quantity not known.
func (a *account) explains(k int, id string) bool {
	x, y := a.chain[k], a.chain[k+1]
	tol := toleranceOf(x, y, a.postedIn(x.FetchedAt, y.FetchedAt))
	if !tol.within(holdings{micros: map[string]int64{id: a.stretches[k].Micros[id]}}) {
		return false
	}
	return !slices.ContainsFunc(a.unknown, func(r *row) bool {
		return slices.Contains(r.idsUnknown, id) && (r.undated || r.at.After(x.FetchedAt) && !r.at.After(y.FetchedAt))
	})
}

// within reports whether the day d is within n sessions of c's day, either
// side.
func (c *credit) within(d nytime.Date, n int) bool {
	from, okFrom := session(c.r.Day, -n)
	to, okTo := session(c.r.Day, n)
	return okFrom && okTo && from <= d && d <= to
}

// fits reports whether the ratio p/q takes what c's account held before it
// to what it held after, by one of its rebuilds (rebuild.fits).
func (c *credit) fits(p, q int64, lieu bool) bool {
	return slices.ContainsFunc(c.rebuilds, func(b rebuild) bool { return b.fits(p, q, lieu) })
}

// fits reports whether the ratio p/q takes what b says the account held
// before a credit to what it held after: within 50 millionths for each
// History row of the instrument on the path, times the larger of p and q
// over q; or, when lieu says so, to anything from that much above it to
// less than a share short of it, as when a Cash In Lieu row pays the
// fraction.
func (b rebuild) fits(p, q int64, lieu bool) bool {
	before, after := abs(b.before), abs(b.after)
	if b.before == 0 || b.after == 0 || (b.before > 0) != (b.after > 0) {
		return false
	}
	// short is, times q, what before at p/q is above after.
	short := new(big.Int).Mul(big.NewInt(before), big.NewInt(p))
	short.Sub(short, new(big.Int).Mul(big.NewInt(after), big.NewInt(q)))
	tolerance := big.NewInt(historyTolerance * int64(b.rows) * max(p, q))
	if lieu {
		return short.Cmp(new(big.Int).Neg(tolerance)) >= 0 && short.Cmp(big.NewInt(1_000_000*q)) < 0
	}
	return short.CmpAbs(tolerance) <= 0
}

// fit returns c's ratio by b, one of its rebuilds (D22.2): when a Cash In
// Lieu row pays a fraction, the simplest split of p for q, each from 1 to
// maxRatio, of the smallest q and then p, that takes what the account held
// before it to what it held after, or falls short of it by less than a
// share, since a ratio of larger numbers may fit exactly what a simple one
// leaves a fraction of, as 46/31 takes 15.5 shares to the 23 that 3/2
// leaves a quarter of; else the one split that takes it to what it held
// after within History's places. Else it returns why none is taken.
func (c *credit) fit(b rebuild) (Ratio, string) {
	held := fmt.Sprintf("it took what the account held of it, by the rows from %s, from %s to %s", b.anchor.Snapshot, formatMicros(b.before), formatMicros(b.after))
	if b.before == 0 || b.after == 0 || (b.before > 0) != (b.after > 0) {
		return Ratio{}, held + ", which no split does"
	}
	var fits []Ratio
	for q := int64(1); q <= maxRatio; q++ {
		for p := int64(1); p <= maxRatio; p++ {
			if p != q && gcd(p, q) == 1 && b.fits(p, q, c.lieu) {
				fits = append(fits, Ratio{p, q})
			}
		}
	}
	switch {
	case c.lieu && len(fits) > 0, len(fits) == 1:
		return fits[0], ""
	case len(fits) > 1:
		return Ratio{}, fmt.Sprintf("%s, which more than one split of p for q, each from 1 to %d, does within History's places, %s and %s among them",
			held, maxRatio, formatRatio(fits[0]), formatRatio(fits[1]))
	case c.lieu:
		return Ratio{}, fmt.Sprintf("%s, which no split of p for q, each from 1 to %d, does within History's places, nor short of it by less than a share", held, maxRatio)
	}
	return Ratio{}, fmt.Sprintf("%s, which no split of p for q, each from 1 to %d, does within History's places, "+
		"and no Cash In Lieu row of it within %d sessions pays a fraction of a share", held, maxRatio, lieuSessions)
}

// unknownRatio returns the reason split_ratio_unknown of c, a credit of
// the instrument id whose ratio is not known, why.
func (c *credit) unknownRatio(id, why string) Reason {
	return Reason{
		Code: "split_ratio_unknown", IDs: []string{id}, Refs: []string{c.r.Ref},
		Text: fmt.Sprintf("%s, a %s of %s on %s, credited a split whose ratio is not known: %s; its days of %s before then are not priced",
			c.r.Ref, c.r.Kind, id, c.r.Day, why, id),
	}
}

// notInPrices returns the reason split_not_in_prices of c, a credit of the
// instrument id whose split nothing shows the basis read, read, to hold or
// to lack.
func (c *credit) notInPrices(id string, read *history.ValPriceRead) Reason {
	fifth, _ := session(c.r.Day, splitSessions)
	r := Reason{Code: "split_not_in_prices", IDs: []string{id}, Refs: []string{c.r.Ref}}
	what := fmt.Sprintf("%s, a %s of %s on %s, credited a %s split", c.r.Ref, c.r.Kind, id, c.r.Day, splitWords(c.ratio))
	if c.ratio.Num == 0 {
		what = fmt.Sprintf("%s, a %s of %s on %s, credited a split", c.r.Ref, c.r.Kind, id, c.r.Day)
	}
	if read == nil {
		r.Text = fmt.Sprintf("%s, and the store holds no read of its daily prices that served candles: its days are not priced until "+
			"schwabtx prices -symbols %s reads them after %s's session, the fifth after it, has closed", what, id, fifth)
		return r
	}
	r.Refs = append(r.Refs, read.Ref)
	r.Text = fmt.Sprintf("%s, and %s, the basis read of its prices, was answered before %s's session, the fifth after it, had closed: "+
		"no split of its closes from one read to the next, and no check of a price before it that one choice alone fits, shows whether %s holds the split, "+
		"so that its days are not priced until schwabtx prices -symbols %s reads them after then", what, read.Ref, fifth, read.Ref, id)
	return r
}

// split returns c, a credit of the instrument id, as a Split.
func (c *credit) split(id string) Split {
	s := Split{ID: id, Credit: c.r.Day, Ratio: c.ratio, From: "credit", Refs: []string{c.r.Ref}, Applied: c.held == readHolds}
	if v := c.revision; v != nil {
		s.From, s.Refs = "revision", []string{c.r.Ref, v.Older, v.Newer}
		if v.first == v.last {
			s.Ex = v.first
		}
	}
	return s
}

// join joins each of credits, of the instrument id, of every account, to
// the split of the closes of revisions whose window its window meets and
// whose ratio takes what its account held before it to what it held after,
// within History's places, or short of it by less than a share when a Cash
// In Lieu row pays the fraction: its ratio is then the revision's, and
// the revision's window is narrowed to the credit's. A credit whose window
// meets that of a split of the closes, whose ratio does not fit it, has no
// ratio known (split_ratio_unknown). A revision that a credit joins is a
// split, whatever its ratio.
func (f *facts) join(revisions []*revision, credits []*credit, id string) {
	for _, c := range credits {
		for _, v := range revisions {
			if c.to < v.first || c.from > v.last {
				continue
			}
			if len(c.rebuilds) == 0 || c.fits(v.ratio.Num, v.ratio.Den, c.lieu) {
				c.ratio, c.unknown, c.revision = v.ratio, Reason{}, v
				v.credits, v.trusted = append(v.credits, c), true
				break
			}
			if b := c.rebuilds[0]; v.trusted && c.unknown.Code == "" {
				c.ratio, c.unknown = Ratio{}, c.unknownRatio(id, fmt.Sprintf("it took what the account held of it, by the rows from %s, from %s to %s, "+
					"which the %s split that %s does not", b.anchor.Snapshot, formatMicros(b.before), formatMicros(b.after), splitWords(v.ratio), v.describe(id)))
			}
		}
	}
	for _, v := range revisions {
		for _, c := range v.credits {
			if v.first < c.from && c.from <= v.last {
				v.first = c.from
			}
			if v.first <= c.to && c.to < v.last {
				v.last = c.to
			}
		}
	}
}

// decide decides, of each credit of the instrument id whose ratio is known
// and whose split nothing yet shows the basis read of ip to hold or to
// lack, whether it does, by the checks of its account's prices before the
// credit's window (D22): a sighting whose session the read served a close
// of, outside every window of its account, on or after the day from which
// share events leave the instrument's closes to price, and not before the
// first day of a change of the closes that is not used, whose B is known
// were the read to hold the split and were it to lack it, and that one of
// the two alone puts within the band. When every such sighting that one
// alone fits fits the same, and one does, that is so. Deciding one credit
// may let the sightings of another be checked, so it goes on until no more
// is decided.
func (f *facts) decide(ip *instrumentPrices, id string, accounts []*account) {
	for changed := true; changed; {
		changed = false
		for _, a := range accounts {
			b := ip.basis[a.ID]
			var sightings []sighting
			for _, c := range b.credits {
				if c.held != readUnknown || c.ratio.Num == 0 {
					continue
				}
				if sightings == nil {
					sightings = f.sightingsOf(a, id)
				}
				var vote inRead
				agreed := true
				for _, s := range sightings {
					if s.session >= c.from || !ip.checkable(b, s) {
						continue
					}
					served := ip.closeOf(s.session)
					yes, okYes := b.assuming(s.day, c, readHolds)
					no, okNo := b.assuming(s.day, c, readLacks)
					if served == nil || !okYes || !okNo {
						continue
					}
					inYes, inNo := s.inBand(served, yes), s.inBand(served, no)
					if inYes == inNo {
						continue
					}
					v := readLacks
					if inYes {
						v = readHolds
					}
					if vote != readUnknown && vote != v {
						agreed = false
					}
					vote = v
				}
				if vote != readUnknown && agreed {
					c.held, changed = vote, true
				}
			}
		}
	}
}

// A knownSplit is a split of an instrument that every account holding it
// across it must credit: a split of the closes that is a split, or a
// credit of an account that no such split holds, as split says it. The
// first day on its new basis lies from first to last, and what says what
// shows it.
type knownSplit struct {
	first, last nytime.Date
	what        string
	split       Split
}

// withoutRows leaves unpriced, in each of accounts, the days of the
// instrument id, whose closes ip prices, that a split of it that the
// account holds no credit of may leave on another basis than the closes
// (split_without_row): every day before the last day that the split may
// take effect on, and every day whose holdings come from an anchor fetched
// before the fifth session after that day had ended, which may hold the
// old basis. The splits are those of revisions that are splits, and the
// credits of every account that none of them holds, each once: a credit
// within the window of a split already known is that split. An account
// holds a credit of a split when it holds a credit of id whose window
// meets the split's.
func (f *facts) withoutRows(ip *instrumentPrices, id string, accounts []*account, revisions []*revision, credits []*credit) {
	var known []knownSplit
	for _, v := range revisions {
		if v.trusted {
			s := Split{ID: id, Ratio: v.ratio, From: "revision", Refs: []string{v.Older, v.Newer}, Applied: true}
			if v.first == v.last {
				s.Ex = v.first
			}
			known = append(known, knownSplit{v.first, v.last, v.describe(id), s})
		}
	}
	for _, c := range slices.SortedStableFunc(slices.Values(credits), func(x, y *credit) int { return cmp.Compare(x.r.Day, y.r.Day) }) {
		if c.revision != nil || c.from == "" || c.to == "" ||
			slices.ContainsFunc(known, func(k knownSplit) bool { return c.from <= k.last && c.to >= k.first }) {
			continue
		}
		what := fmt.Sprintf("%s, a %s of %s on %s in A%d, credited a split", c.r.Ref, c.r.Kind, id, c.r.Day, c.r.AccountID)
		if c.ratio.Num != 0 {
			what = fmt.Sprintf("%s, a %s of %s on %s in A%d, credited a %s split", c.r.Ref, c.r.Kind, id, c.r.Day, c.r.AccountID, splitWords(c.ratio))
		}
		s := Split{ID: id, Ratio: c.ratio, From: "credit", Refs: []string{c.r.Ref}, Applied: c.held == readHolds}
		known = append(known, knownSplit{c.from, c.to, what, s})
	}
	for _, a := range accounts {
		b := ip.basis[a.ID]
		for _, k := range known {
			if slices.ContainsFunc(b.credits, func(c *credit) bool { return c.from <= k.last && c.to >= k.first }) {
				continue
			}
			fifth, ok := session(k.last, splitSessions)
			if !ok {
				continue
			}
			end, err := clock(fifth, 24)
			if err != nil {
				continue
			}
			b.cuts = append(b.cuts, cut{before: k.last, fetched: end, reason: Reason{
				Code: "split_without_row", IDs: []string{id}, Refs: k.split.Refs,
				Text: fmt.Sprintf("%s, and the account holds no row that credits its shares of %s on it: what it held before %s, and what an anchor of "+
					"the account fetched before the end of %s held, may be on the old basis, so that those days of %s are not priced", k.what, id, k.last, fifth, id),
			}})
			b.splits = append(b.splits, k.split)
		}
	}
}

// checkable reports whether the sighting s of an instrument, in the
// account whose basis of it is b, is checked (D26): outside every window
// of b's split and share events, on or after the day from which share
// events leave ip's closes to price, and on no day of a change of the
// closes that is not used.
func (ip *instrumentPrices) checkable(b *accountBasis, s sighting) bool {
	return !b.inWindow(s.session) && s.day >= ip.unhandled && !slices.ContainsFunc(ip.cuts, func(k cut) bool { return k.holds(s.day, nil) })
}

// closeOf returns the close of the session s as ip's basis read served it,
// exactly, nil when it served none above 0.
func (ip *instrumentPrices) closeOf(s nytime.Date) *big.Rat {
	c, ok := ip.closes[s]
	if !ok {
		return nil
	}
	return new(big.Rat).SetFloat64(c)
}

// inBand reports whether s is within the band of served, the close of its
// session as a read served it, times basis (D26): a trade's price; a mark
// of any market value that Schwab's, rounded to
// the cent, may have been, over its quantity, since a cent of a small
// quantity is a large part of a share's price.
func (s sighting) inBand(served *big.Rat, basis Ratio) bool {
	e := new(big.Rat).Mul(served, big.NewRat(basis.Num, basis.Den))
	lo, hi := new(big.Rat).Mul(e, bandLow), new(big.Rat).Mul(e, bandHigh)
	if s.room == nil {
		return s.price.Cmp(lo) >= 0 && s.price.Cmp(hi) <= 0
	}
	slack := new(big.Rat).Quo(s.room, big.NewRat(abs(s.micros), 1_000_000))
	return new(big.Rat).Add(s.price, slack).Cmp(lo) >= 0 && new(big.Rat).Sub(s.price, slack).Cmp(hi) <= 0
}

// ratioOf returns price over served, a close, times basis.
func ratioOf(price, served *big.Rat, basis Ratio) *big.Rat {
	e := new(big.Rat).Mul(served, big.NewRat(basis.Num, basis.Den))
	return new(big.Rat).Quo(price, e)
}

// check checks the prices of the instrument id, whose closes ip prices, in
// each of accounts (D26): each sighting that is checkable, whose session
// the basis read served a close of and whose B is known, against that
// close times B, a mark with the room of its rounding to the cent
// (sighting.inBand). When one fails, the account's days of the instrument
// before the first check of an anchor's mark that passes after the last
// failure are unpriced, and so are those whose holdings come from an anchor
// fetched before that anchor; every day of it when none passes. Only an
// anchor's check ends a failure's days, since only an anchor's quantities
// are what the paths from it carry: a trade's price that checks after a
// split that the store holds no row of says nothing of the quantities that
// a path from an anchor before the split carries past it. The reason is
// the last failure's: basis_mismatch when its ratio is within 2% of a split
// of p for q, each up to 10 or one of them 1 and the other up to 50, which
// it names, else price_check_failed.
func (f *facts) check(ip *instrumentPrices, id string, accounts []*account) {
	for _, a := range accounts {
		b := ip.basis[a.ID]
		var last *sighting
		var lastRatio *big.Rat
		var lastBasis Ratio
		var pass *sighting
		for _, s := range f.sightingsOf(a, id) {
			served := ip.closeOf(s.session)
			basis, ok := b.at(s.day)
			if served == nil || !ok || !ip.checkable(b, s) {
				continue
			}
			if s.inBand(served, basis) {
				if last != nil && pass == nil && s.anchor != nil {
					pass = &s
				}
				continue
			}
			last, lastRatio, lastBasis, pass = &s, ratioOf(s.price, served, basis), basis, nil
		}
		if last == nil {
			continue
		}
		k := cut{before: everyDay, reason: ip.failure(*last, lastRatio, lastBasis, pass, id)}
		if pass != nil {
			k.before, k.fetched = pass.anchor.MarketDate, pass.anchor.FetchedAt
		}
		b.cuts = append(b.cuts, k)
	}
}

// failure returns the reason of the days that the failed check of s, of
// the instrument id, ratio times the close of its session times basis,
// leaves unpriced, up to pass, the first check of an anchor's mark that
// passes after it, nil for none.
func (ip *instrumentPrices) failure(s sighting, ratio *big.Rat, basis Ratio, pass *sighting, id string) Reason {
	f, _ := ratio.Float64()
	served, _ := ip.closeOf(s.session).Float64()
	r := Reason{Code: "price_check_failed", IDs: []string{id}, Refs: []string{s.ref, ip.read.Ref}}
	what := fmt.Sprintf("%s is %s times %s's close of %s, %s, times its basis, %s, outside 0.8 to 1.25", s.what(), formatFactor(f), ip.read.Ref, s.session,
		formatDollars(served), formatRatio(basis))
	if p, ok := likelySplit(f); ok {
		r.Code = "basis_mismatch"
		what += fmt.Sprintf(": near %s, as of a %s split that the store holds no row of, or a ticker that two companies used", formatRatio(p), splitWords(p))
	} else {
		what += ": as of a ticker that two companies used, or a split that the store holds no row of"
	}
	if pass == nil {
		r.Text = fmt.Sprintf("%s; no anchor's mark of %s after it checks, so that none of its days is priced", what, id)
		return r
	}
	r.Text = fmt.Sprintf("%s; its days are not priced before %s, the market date of %s, whose mark checks, nor those whose holdings come from an anchor fetched before it",
		what, pass.anchor.MarketDate, pass.ref)
	return r
}

// likelySplit returns the split of p for q, each up to 10 or one of them 1
// and the other up to 50, whose ratio f is within 2% of, the nearest, and
// whether there is one.
func likelySplit(f float64) (Ratio, bool) {
	var best Ratio
	bestOff := 0.02
	for q := int64(1); q <= maxRatio; q++ {
		for p := int64(1); p <= maxRatio; p++ {
			if p == q || gcd(p, q) != 1 || (p > 10 || q > 10) && p != 1 && q != 1 {
				continue
			}
			off := f/(float64(p)/float64(q)) - 1
			if off < 0 {
				off = -off
			}
			if off <= bestOff {
				best, bestOff = Ratio{p, q}, off
			}
		}
	}
	return best, best.Num != 0
}

// verify verifies the closes of fund, a fund that is no money market fund,
// the instrument id, which it would take once verified (D25): every
// sighting of it in accounts whose session its basis read served a close
// of and whose B is known, outside its account's windows, is within half a
// cent a share of that close times B: a trade's price; or a mark's market
// value within half a cent a share of the quantity at it, and half a cent
// a position more, since Schwab rounds each position's value to the cent;
// and there is one. It returns "" when they are, else why not, and the
// refs that show it.
func (f *facts) verify(fund *instrumentPrices, id string, accounts []*account) (string, []string) {
	n := 0
	for _, a := range accounts {
		b := fund.basis[a.ID]
		for _, s := range f.sightingsOf(a, id) {
			served := fund.closeOf(s.session)
			basis, ok := b.at(s.day)
			if served == nil || !ok || b.inWindow(s.session) || s.day < fund.unhandled {
				continue
			}
			e := new(big.Rat).Mul(served, big.NewRat(basis.Num, basis.Den))
			off, room := new(big.Rat).Sub(s.price, e), halfCent
			if s.anchor != nil {
				off.Sub(s.value, new(big.Rat).Mul(e, big.NewRat(s.micros, 1_000_000)))
				room = new(big.Rat).Add(new(big.Rat).Mul(halfCent, big.NewRat(abs(s.micros), 1_000_000)), s.room)
			}
			if off.Abs(off).Cmp(room) > 0 {
				c, _ := e.Float64()
				return fmt.Sprintf("%s is more than half a cent a share from %s's close of %s, %s, times its basis, %s", s.what(), fund.read.Ref, s.session,
					formatDollars(c), formatRatio(basis)), []string{s.ref, fund.read.Ref}
			}
			n++
		}
	}
	if n == 0 {
		return fmt.Sprintf("no trade of it and no anchor's mark of it is of a session that %s, its basis read, served a close of", fund.read.Ref),
			[]string{fund.read.Ref}
	}
	return "", nil
}

// session returns the nth session after the day d, for n above 0, or the
// -nth before it, for n below 0, and whether the calendar holds it.
func session(d nytime.Date, n int) (nytime.Date, bool) {
	step, left := 1, n
	if n < 0 {
		step, left = -1, -n
	}
	// Any 7 days hold a session: no run of days without one since 2000 is
	// longer than six.
	for k := 1; left > 0 && k <= 7*max(n, -n); k++ {
		day, ok := addDays(d, step*k)
		if !ok || day < nyse.First {
			return "", false
		}
		if _, open, err := nyse.On(day); err != nil {
			return "", false
		} else if open {
			if left--; left == 0 {
				return day, true
			}
		}
	}
	return "", false
}

// sessionOf returns the last session on or before the day d, and whether
// the calendar holds one.
func sessionOf(d nytime.Date) (nytime.Date, bool) {
	if s, ok, err := nyse.On(d); err == nil && ok {
		return s.Date, true
	}
	return session(d, -1)
}

// gcd returns the greatest common divisor of two positive numbers.
func gcd(a, b int64) int64 {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

// formatRatio writes r as p/q.
func formatRatio(r Ratio) string {
	return fmt.Sprintf("%d/%d", r.Num, r.Den)
}

// splitWords writes the split of the ratio r as words, as "2-for-1".
func splitWords(r Ratio) string {
	return fmt.Sprintf("%d-for-%d", r.Num, r.Den)
}

// formatFactor writes a factor with up to four significant figures.
func formatFactor(f float64) string {
	return fmt.Sprintf("%.4g", f)
}

// formatRat writes r, dollars, with two places, or with up to six when it
// has more.
func formatRat(r *big.Rat) string {
	s := r.FloatString(6)
	whole, places, _ := strings.Cut(s, ".")
	places = strings.TrimRight(places, "0")
	if len(places) < 2 {
		places += strings.Repeat("0", 2-len(places))
	}
	return whole + "." + places
}
