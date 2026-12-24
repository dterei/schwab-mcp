package valuation

import (
	"cmp"
	"fmt"
	"maps"
	"math"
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
// new basis never enters it, of a read that holds the split. A read that
// lacks it, answered after that day, serves the closes of the sessions
// from it on as they happened, on the new basis, which B would take for
// the old: its days from the credit's window on are not priced
// (credit.lacking).

// splitActions are the actions of History's rows, in lower case, that
// credit an account's shares of an instrument on a split (D21, D22.2). A
// reverse split is not among them: History writes it as two rows of two
// securities, the new shares under the ticker and the old ones taken out
// under their CUSIP (D24), so that the ticker's row adds the new shares to
// the old ones that the ticker already holds, and what it took the holding
// from and to is not the reverse split's ratio, though it may be another
// split's: 50 new shares of a 1-for-2 split take 100 old ones to 150, as a
// 3-for-2 split's credit would. Nor is it a share event (shareActions): it
// is a change of identity, which the uniform rule applies to as rows, and
// whose old shares a path back from after it holds below 0.
var splitActions = []string{"stock split"}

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
	// maxSameDay is the most rows of an instrument, booked on the day of a
	// credit or a share event of it in an order with its row that the store
	// does not know, whose every order with the row, each before it or after
	// it, credit.orders tries: up to 2 to the power of it orders.
	maxSameDay = 8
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
	// sameDay are the account's counted rows of the instrument besides r
	// booked on r's day whose order with r the store does not know, as a
	// History row's, which has no time, in order: each may come before r or
	// after it, and rebuilds take them before it.
	sameDay []*row
	// ratio is the split's ratio, r of D21, {0, 0} when not known, and
	// unknown the reason split_ratio_unknown when not; doubts are, when it
	// is not known since every rebuild rests on rows in doubt, the reasons
	// of those doubts, which leave the days before it unpriced too, with
	// what settles them (D27).
	ratio   Ratio
	unknown Reason
	doubts  []Reason
	// held says whether the basis read holds the split.
	held inRead
	// revision is the split of the closes that it joins, nil for none; and
	// doubt is any other change of every close before a day by one factor,
	// from one read to the next, whose window meets its window, the first
	// such, nil for none: a change before or after the split that it joins;
	// or, when it joins none, a split of the closes whose ratio its rows do
	// not fit, or a change that is no split, as a dividend's adjustment
	// would be. Whether the basis read holds its split is then not known,
	// nor can a later read show it, since the store keeps both reads of the
	// change.
	revision, doubt *revision
	// from and to are the sessions splitSessions before and after its day:
	// its window, inside which the first day on the new basis lies.
	from, to nytime.Date
	// event says that it is a share event's row (D23), not a split's credit:
	// whether the closes before its day are on the basis of the shares
	// before it, B 1, which held readLacks says, or of those after it, B its
	// ratio, which held readHolds says, is what the checks of prices before
	// it settle (eventOf, decide), and none of the rules of a split's credit
	// that follow from the time a read was answered applies to it. empty
	// says that the account held none of the instrument before it, so that
	// it has no question of basis (R1); and rho is what it took the
	// account's holding from and to, by its first rebuild, its ratio taken
	// exactly, which a check of a price tries; nil when not known.
	event bool
	empty bool
	rho   *big.Rat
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

// An order is a rebuild of a credit, or of a share event, taken with later,
// the rows of its sameDay that come after its row, the rest before it:
// what the account held just before the row and just after it, each less
// what later moved of the instrument, shift.
type order struct {
	rebuild
	later []*row
	shift int64
}

// A revision is a change of every close of an instrument before a day by
// one factor, from one of its reads to the next (D22.1, D26,
// history.CompareCloses): a split of its closes, whose newer read's closes
// of every day before the first day on the new basis are the older's
// divided by its ratio; or any other, as a dividend's adjustment would be.
// That day lies from first to last: from the adjustment's Before, the
// newer read's first day after the last common day that changed, to that
// day itself when the older read served it, unchanged, and else to the day
// that the newer read was answered on; and, of a revision whose every
// common day changed, from the first session after the newer read's last
// served day to that session or the day that the newer read was answered
// on, the later. That the first day on the new basis is no later than the
// day that the newer read was answered on is inferred: Schwab is taken not
// to change a close for a split before the evening ahead of the first
// session on the new basis. A credit that joins a split narrows it to the
// credit's window.
type revision struct {
	history.ValPriceAdjustment
	// ratio is a split's ratio, {0, 0} of any other.
	ratio       Ratio
	first, last nytime.Date
	// credits are the credits that join a split, of any account; trusted
	// says that it is a split: its ratio is 0.8 or less, or 1.25 or more, or
	// a credit joins it (D22); and doubted that another change of the
	// closes meets its days, so that whether the basis read holds it is not
	// known.
	credits          []*credit
	trusted, doubted bool
}

// split reports whether v is a split of the closes.
func (v *revision) split() bool {
	return v.Kind == "split"
}

// meets reports whether v's days, those that its first day on the new
// basis lies within, meet the days from from to to.
func (v *revision) meets(from, to nytime.Date) bool {
	return v.first <= to && v.last >= from
}

// An accountBasis is what the series knows of the basis of an instrument's
// closes in an account: the account's credits of it, in order of day, and
// its share events of it (D23), each a credit of an event (credit.event);
// the windows of its split and share events and its spin-offs, inside
// which no check is made and no mark prices a halt; and the cuts that
// leave days of it unpriced.
type accountBasis struct {
	credits []*credit
	events  []*credit
	windows []dayRun
	cuts    []cut
	// splits are the splits of the instrument that the account's days
	// rest on (AccountSeries.Splits).
	splits []Split
}

// A cut leaves days of an instrument unpriced in an account, for a reason:
// those before a day, before, everyDay for every day; those from a day on,
// since, "" for none, to the day before until, "" for no end; those whose
// holdings come from an anchor fetched before an instant, fetched, the zero
// time for none; or, of a row, those whose holdings it enters by their
// path (row.enters), and no other. lacked is, of a cut of a split that the
// account may hold without its credit, the credit that the store may lack,
// nil for none, which leaves what a day whose path holds none of the
// instrument held in doubt too (heldNone); a cut of an instrument that
// takes no close carries it alone, and leaves no day unpriced
// (carryLacked).
type cut struct {
	before, since, until nytime.Date
	fetched              time.Time
	row                  *row
	lacked               *lackedCredit
	reason               Reason
}

// holds reports whether k leaves the day d unpriced, its holdings coming
// from the anchor from, nil for none.
func (k cut) holds(d nytime.Date, from *anchor) bool {
	if k.row != nil {
		return from != nil && k.row.enters(from, d)
	}
	return d < k.before || k.since != "" && d >= k.since && (k.until == "" || d < k.until) || from != nil && from.FetchedAt.Before(k.fetched)
}

// A lackedCredit is an account's credit of a split that the store may
// lack: whether it may add shares, and whether it may take them away, and
// the days that it may be booked on, from first, "" for no bound, to last,
// five sessions either side of the days that the split's first day on the
// new basis lies within, since a credit's window holds that day.
type lackedCredit struct {
	adds, takes bool
	first, last nytime.Date
	// posted are the ends of the days that History posts a row booked as
	// of each day on (postedBy), the zero time where the calendar holds
	// none, kept once found.
	posted map[nytime.Date]time.Time
}

// postedEnd returns the end of the day that History posts a row booked as
// of the day d on, as postedBy does, the zero time where the calendar holds
// none, once for each day.
func (c *lackedCredit) postedEnd(d nytime.Date) time.Time {
	if end, ok := c.posted[d]; ok {
		return end
	}
	_, end, ok := postedBy(d)
	if !ok {
		end = time.Time{}
	}
	if c.posted == nil {
		c.posted = map[nytime.Date]time.Time{}
	}
	c.posted[d] = end
	return end
}

// mayLack returns the credit that the store may lack of a split of the
// ratio ratio, {0, 0} when it is not known, whose first day on the new
// basis lies from first to a day whose fifth session after it is fifth
// (lastCredit): one that adds shares, of a ratio above 1, or takes them
// away, of one below; of a ratio not known, as the row that tells the
// split, which moved moved millionths of a share, did, and either when
// that is 0.
func mayLack(ratio Ratio, moved int64, first, fifth nytime.Date) *lackedCredit {
	c := &lackedCredit{adds: true, takes: true, last: fifth}
	c.first, _ = session(first, -splitSessions)
	switch {
	case ratio.Den > 0 && ratio.Num > ratio.Den, ratio.Num == 0 && moved > 0:
		c.takes = false
	case ratio.Num > 0 && ratio.Num < ratio.Den, ratio.Num == 0 && moved < 0:
		c.adds = false
	}
	return c
}

// heldNone reports whether k leaves in doubt that the account held none of
// the instrument at the end of the day d, though the path from the anchor
// from holds none (account.emptyIn), rows being the account's counted rows
// of the instrument that have a day. A credit that the store lacks moves
// what the account held from the day that it is booked on by a multiple of
// what it held just before it, and the path holds none of that move: what
// the path holds of the instrument on a day differs from what it holds on d
// by the rows booked between them, so that a path that holds none on d
// holds none on every day back to the credit, as the account then did, when
// no row of the instrument is booked from the credit's day to d, and the
// credit, of none, moves none. The credit that k says the store may lack
// leaves the path short of the shares that it adds on a day from the first
// that it may be booked on to d, when from may have been fetched before it
// was posted: before the end of the session after the day, or after the
// last day that it may be booked on, whichever is earlier, by when History
// has posted a credit booked "as of" either (postedBy); so that a row booked
// from the first day to d, of which from may lack a credit booked on its
// day or the last day, whichever is earlier, leaves it in doubt. It leaves
// the path short of the shares that it takes away on a day after d and to
// the last that it may be booked on, when from's market date is on or after
// that day, so that from may hold it; so that a row booked after d and on or
// before both leaves it in doubt. A path that holds more than the account
// did holds none only when the account held none too.
//
// rows are in order of day, so that a search finds the rows that matter
// once for each day, whatever their number: of those booked from the first
// day to d, the first and the last, since the end of the day that History
// posts a row booked as of a day on is no earlier for a later day where the
// calendar holds the session after each, and the zero time where it does
// not, before the calendar's first days or after its last, which only the
// first or the last of them can be; and of those booked after d, the
// first.
func (k cut) heldNone(d nytime.Date, from *anchor, rows []*row) bool {
	c := k.lacked
	if c == nil {
		return false
	}
	// rows[i:] are booked after d, and rows[j:i] from c.first to d.
	i, _ := slices.BinarySearchFunc(rows, d, func(r *row, d nytime.Date) int {
		if r.Day > d {
			return 1
		}
		return -1
	})
	j, _ := slices.BinarySearchFunc(rows[:i], c.first, func(r *row, d nytime.Date) int { return cmp.Compare(r.Day, d) })
	if c.adds && j < i {
		for _, r := range []*row{rows[j], rows[i-1]} {
			if end := c.postedEnd(min(r.Day, c.last)); end.IsZero() || from.FetchedAt.Before(end) {
				return true
			}
		}
	}
	return c.takes && i < len(rows) && rows[i].Day <= c.last && rows[i].Day <= from.MarketDate
}

// at returns B of the day d (D21), and whether it is known: the ratios of
// the credits after d whose split the basis read holds, and of the share
// events after it whose closes before them are on the basis after them,
// over those of the credits on or before it whose split it lacks. It is
// not known when a credit's split may or may not be in the read, or a
// share event after d has either basis, when a ratio that it needs is not
// known, or when it does not fit in an int64 over an int64.
func (b *accountBasis) at(d nytime.Date) (Ratio, bool) {
	return b.assuming(d, nil, readUnknown)
}

// assuming returns B of the day d, as at does, with the read taken to hold
// the split of the credit c, or to lack it, as held says; or, of a share
// event, its closes before it taken on the basis after it, or before it.
func (b *accountBasis) assuming(d nytime.Date, c *credit, held inRead) (Ratio, bool) {
	if b == nil {
		return Ratio{1, 1}, true
	}
	v := big.NewRat(1, 1)
	for _, x := range slices.Concat(b.credits, b.events) {
		h := x.held
		if x == c {
			h = held
		}
		after := x.r.Day > d
		if x.event && !after {
			// On or after a share event's day, B takes none of its ratio:
			// the quantity is on its basis after it, and so are the closes
			// from its first session on that basis on, and every close of
			// a read whose closes before it are on that basis; the days of
			// its window, whose closes may be on either basis of a read
			// whose closes before it are not, are not priced (eventCut).
			continue
		}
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

// restatedPrice reports whether s is the price of a trade by a counted row
// of a whose quantity may be restated (doubtsOf) and that no stretch
// settles. Its price is on the basis that its quantity is on, which may be
// a later split's, so that it fits the closes times whichever B that basis
// gives, and shows nothing of what B rests on (D23).
func (a *account) restatedPrice(s sighting) bool {
	return s.anchor == nil && slices.ContainsFunc(a.restated, func(d *doubt) bool { return !d.settled && d.r.Ref == s.ref })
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
//   - A split of the closes from one read to the next whose ratio is
//     strictly between 0.8 and 1.25, as 49/50 is of a factor of 0.98, is
//     taken for a split only when a credit joins it (CompareCloses takes
//     any factor within 1e-5 of a ratio of p and q up to 50 for a split);
//     else it leaves the instrument's days before the fifth session after
//     the last day that it may take effect on unpriced in every account,
//     and those whose holdings come from an anchor fetched before the end
//     of the session after that, on which History posts a row booked "as
//     of" it, which may hold the old quantity of a split that no row
//     credits, as split_without_row does (adjustment_unknown). Any other
//     change of every close before a day by one factor, as a dividend's
//     adjustment would be, leaves the days before it unpriced
//     (adjustment_unknown).
//   - A credit's ratio is a split of the closes that it joins: one whose
//     window its window meets, whose ratio takes what the account held
//     before the credit to what it held after, within History's places, or
//     short of it by less than a share when a Cash In Lieu row pays the
//     fraction. Else it is the one ratio of p for q, each from 1 to 50,
//     that does so within History's places; or, when a Cash In Lieu row
//     pays the fraction, the one likely split, of p for q each up to 10 or
//     one of them 1 and the other up to 50, that does so or falls short by
//     less than a share (fit). What the account held is what the rows from
//     an anchor either side of the credit give, of those that place its row
//     with certainty, when the rows between them explain what they held of
//     the instrument (creditOf). Else the ratio is not known, and the
//     account's days of the instrument before the credit are not priced
//     (split_ratio_unknown); so too when a split of the closes that its
//     window meets has another ratio.
//   - Whether the basis read holds a credit's split is in doubt when a
//     change of every close before a day by one factor, from one read to
//     the next, meets the credit's window and is not the split of the
//     closes that the credit joins: one before or after that split, as a
//     later read that undoes the split would make; or, of a credit that
//     joins none, a split of the closes whose ratio the credit's rows do
//     not fit, or a change that is no split, as a dividend's adjustment
//     would be. The closes about its first day on the new basis are then on
//     a basis that the series does not know, and every day of the
//     instrument in the account is unpriced (split_not_in_prices), however
//     late the read was answered, since the store keeps both reads of the
//     change, so that no later read settles it. Else the basis read holds
//     the split when a split of the closes joins it, or when it was
//     answered after the fifth session after the credit's day had closed
//     (inferred); else when a check of a price before the credit's window
//     fits one choice, held or not, and no such check fits the other alone,
//     the price of a row whose quantity may be restated being no such
//     check, since it fits the B of whichever basis its quantity is on
//     (decide).
//     Else every day of the instrument in the account is unpriced
//     (split_not_in_prices) until a read answered after then.
//   - A read that lacks a credit's split, as a check shows, serves the
//     closes of the sessions from the first day on the new basis on, which
//     may be any session of the credit's window, on the new basis, as they
//     happened, when Schwab had not yet applied the split to the closes
//     before it: the account's days of the instrument from the window's
//     first session on are unpriced (split_not_in_prices).
//   - A split of the closes that is a split, a credit of another account
//     that no such split holds, and a share event that the checks settle on
//     the basis after it, which is a split's credit (D21), are splits that
//     every account holding the instrument must credit: in an account that
//     holds it, by a row or an anchor, and that holds no credit of it, nor
//     a share event that is a split's credit, within its window, the days
//     of the instrument before the fifth session after the last day that
//     the split may take effect on, the last day that the account's credit
//     of it may be booked on, and those whose holdings come from an anchor
//     fetched before the end of the session after that, on which History
//     posts a credit booked "as of" it, which may hold the old basis, are
//     unpriced (split_without_row): a path back from a later anchor holds
//     the new basis on the days before the credit, when the account held
//     the old one. That is strict: an account that sold the instrument
//     before the split needs no credit, and its quantities are then on the
//     old basis, which B of its credits would not convert. Any other share
//     event credits no split: one into a holding of 0, as of shares
//     received after the account sold those it held before, converts none
//     of them; and one that the checks do not settle on the basis after it
//     may be another event in the split's window, as a stock dividend of a
//     few percent is. A share event that nothing settles, of another
//     account, leaves such an account's days of the instrument before the
//     end of its window unpriced, since the closes before it may be on the
//     basis after it (share_event). A credit or a share event of another
//     account whose day the store could not read leaves every day of the
//     instrument in an account that holds it unpriced, whatever credits of
//     it the account holds, since they may be of other splits.
func (f *facts) basisOf(ip *instrumentPrices, id string, accounts []*account) {
	changes := f.revisions(ip, id)
	splits := slices.DeleteFunc(slices.Clone(changes), func(v *revision) bool { return !v.split() })
	credits, events := f.creditsOf(ip, id, accounts)
	f.join(splits, credits, id)
	for _, v := range splits {
		v.doubted = slices.ContainsFunc(changes, func(w *revision) bool { return w != v && w.meets(v.first, v.last) })
		if !v.trusted {
			ip.cuts = append(ip.cuts, v.untrusted(id))
		}
	}
	read := ip.read
	for _, c := range credits {
		if i := slices.IndexFunc(changes, func(v *revision) bool { return v != c.revision && v.meets(c.from, c.to) }); i >= 0 {
			c.doubt = changes[i]
		}
		switch {
		case c.doubt != nil:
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
				for _, d := range c.doubts {
					b.cuts = append(b.cuts, cut{before: c.r.Day, reason: d})
				}
			}
			switch c.held {
			case readUnknown:
				b.cuts = append(b.cuts, cut{before: everyDay, reason: c.notInPrices(id, read)})
			case readLacks:
				b.cuts = append(b.cuts, cut{since: c.from, reason: c.lacking(id, read)})
			}
			b.splits = append(b.splits, c.split(id))
		}
		for _, c := range b.events {
			if k, ok := c.eventCut(id, read); ok {
				b.cuts = append(b.cuts, k)
			}
		}
		f.restatedCuts(ip, b, a, id)
	}
	f.withoutRows(ip, id, accounts, splits, credits, events)
}

// creditsOf gives ip a basis of the instrument id in each of accounts: the
// account's credits of it, its share events of it and the windows of its
// split and share events and its spin-offs. It returns the credits and the
// share events of every account, in order. A credit's ratio by its rows,
// and a share event's, need no close (creditOf, eventOf); what the closes
// show of them is for basisOf to work out.
func (f *facts) creditsOf(ip *instrumentPrices, id string, accounts []*account) (credits, events []*credit) {
	ip.basis = map[int64]*accountBasis{}
	for _, a := range accounts {
		b := &accountBasis{}
		for _, r := range f.byID[a.ID][id] {
			switch {
			case r.Source == "file" && slices.Contains(splitActions, strings.ToLower(r.Kind)) && slices.Contains(r.exact, id):
				c := f.creditOf(a, r, id)
				b.credits = append(b.credits, c)
				b.windows = append(b.windows, dayRun{c.from, c.to})
				credits = append(credits, c)
			case isShareEvent(r.ValRow) && r.moved.micros[id] != 0:
				c := f.eventOf(a, r, id)
				b.events = append(b.events, c)
				events = append(events, c)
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
	return credits, events
}

// restatedCuts adds to b, the basis of the instrument id, whose closes ip
// prices, in the account a, the cut of each of a's counted rows of it whose
// quantity may be restated (doubtsOf) that no stretch settles, and that its
// own price does not settle: a trade's price of it, checked against the
// close of its day's session as the basis read served it times B of its
// day (row.priceChecks). A row whose price checks has its quantity on its
// day's basis; else the days whose holdings it enters by their path are
// not priced (quantity_basis_unknown), since its quantity may be on
// another.
func (f *facts) restatedCuts(ip *instrumentPrices, b *accountBasis, a *account, id string) {
	for _, d := range a.restated {
		r := d.r
		if d.settled || r.moved.micros[id] == 0 {
			continue
		}
		if s, ok := f.sessionOf(r.Day); ok {
			if served := ip.closeOf(s); served != nil {
				if basis, known := b.at(r.Day); known && r.priceChecks(id, served, basis) {
					continue
				}
			}
		}
		b.cuts = append(b.cuts, cut{row: r, reason: d.reason})
	}
}

// priceChecks reports whether r's own price of the instrument id, a
// trade's, is within the band of served, a close or a unit, times basis
// (sighting.inBand); false when r gives none.
func (r *row) priceChecks(id string, served *big.Rat, basis Ratio) bool {
	i := slices.IndexFunc(r.Moves, func(m history.ValMove) bool { return m.Instrument == id && m.Price != nil && *m.Price > 0 })
	if i < 0 {
		return false
	}
	price := new(big.Rat).SetFloat64(*r.Moves[i].Price)
	return price != nil && (sighting{price: price}).inBand(served, basis)
}

// restatedUnchecked adds to the observations pr, in each of accounts, the
// cut of each counted row whose quantity may be restated that no stretch
// settles, of an instrument that takes no close (restatedCuts adds those
// of one that does): one that the store holds no read of, a fund whose
// closes nothing has verified, or one that an anchor's mark prices. No
// close checks the row's own price, so that its quantity may be on another
// basis than its day's, and the days whose holdings it enters by their
// path are not priced (quantity_basis_unknown), those that hold none of
// the instrument as well (account.restatedIn). But a money market fund's
// unit checks a row's price as a close of B 1 would, and settles a row of
// it that gives a price, since every such row trades it at 1.00 for the
// fund to take its unit (moneyMarket); a row that gives none is cut.
func (f *facts) restatedUnchecked(pr *prices, accounts []*account) {
	for _, a := range accounts {
		for _, d := range a.restated {
			for _, id := range d.r.exact {
				ip := pr.ids[id]
				if d.settled || d.r.moved.micros[id] == 0 || ip == nil || ip.closes != nil {
					continue
				}
				if u := ip.otherwise.price; u != nil && u.Source == priceUnit && d.r.priceChecks(id, new(big.Rat).SetFloat64(u.PerUnit), Ratio{1, 1}) {
					continue
				}
				ip.addCut(a.ID, cut{row: d.r, reason: d.reason})
			}
		}
	}
}

// spinOffs adds to ip, the observations of the instrument id, the cuts of
// its spin-offs in each account that it is of (R6): of a spin-off that may
// have been from it, when it takes closes, the days before the spin-off,
// since whether Schwab adjusts a parent's closes for it is not known (S6,
// spin_off_parent), unless spinOffParentsUnadjusted says that it does not;
// and of a spin-off of it, its new shares, the days whose last session is
// within five sessions either side of the spin-off's day, since the
// parent's drop and the new shares' arrival may fall on different days
// (spin_off_window, inferred), whatever prices it.
func (f *facts) spinOffs(ip *instrumentPrices, id string) {
	for _, e := range f.events[id] {
		r := e.r
		var k cut
		switch {
		case e.kind == eventParent && ip.closes != nil && !spinOffParentsUnadjusted:
			k = cut{before: e.day, reason: Reason{
				Code: "spin_off_parent", IDs: []string{id}, Refs: []string{r.Ref},
				Text: fmt.Sprintf("%s, a %s on %s, may have spun shares off %s, which the account held across it, and whether Schwab adjusts "+
					"the closes of a spin-off's parent before it is not known (open question S6): its days of %s before then are not priced", r.Ref, r.Kind, e.day, id, id),
			}}
		case e.kind == eventSpun:
			from, okFrom := session(e.day, -splitSessions)
			to, okTo := session(e.day, splitSessions)
			next, okNext := session(to, 1)
			if !okFrom || !okTo || !okNext {
				continue
			}
			k = cut{since: from, until: next, reason: Reason{
				Code: "spin_off_window", IDs: []string{id}, Refs: []string{r.Ref},
				Text: fmt.Sprintf("%s, a %s on %s, gave the account %s, and the parent's drop and the new shares' arrival may fall on different "+
					"days within five sessions either side of it: its days of %s from %s to the day before %s are not priced", r.Ref, r.Kind, e.day,
					id, id, from, next),
			}}
		default:
			continue
		}
		ip.addCut(e.account, k)
	}
}

// revisions returns the changes of every close of the instrument id, whose
// prices ip holds, before a day by one factor, from one read to the next,
// in order, each with the days its first day on the new basis lies within;
// and adds to ip's cuts each such change that is no split, as a dividend's
// adjustment would be, which leaves the days before then unpriced in every
// account (adjustment_unknown). A split whose ratio is 0.8 or less, or 1.25
// or more, is trusted.
func (f *facts) revisions(ip *instrumentPrices, id string) []*revision {
	var out []*revision
	for _, x := range changesOf(f.in.Prices[id]) {
		a := x.ValPriceAdjustment
		if a.Factor == 0 {
			continue // a Stacked revision, of no one factor
		}
		out = append(out, x)
		if x.split() {
			continue
		}
		what := "as an adjustment for a dividend would be, which Schwab is not known to make (open question Q8)"
		if a.Factor > 1 {
			what = "and raises them, as no adjustment that Schwab is known to make does (open question Q8)"
		}
		ip.cuts = append(ip.cuts, cut{before: x.last, reason: Reason{
			Code: "adjustment_unknown", IDs: []string{id}, Refs: []string{a.Older, a.Newer},
			Text: fmt.Sprintf("%s, which is no split's ratio, %s: its closes are not used before %s, by when it took effect", x.describe(id), what, x.last),
		}})
	}
	return out
}

// changesOf returns the changes of the closes that v, a symbol's prices,
// show from one read to the next, in order: each change of every close
// before a day by one factor, a split's, a dividend's or a revision's, and
// each Stacked revision, each with the days that its first day on the new
// basis lies within, and, of a split, its ratio, trusted when it is 0.8 or
// less, or 1.25 or more. Any other revision, a correction of some days, is
// none of them: the basis read holds the corrected closes.
func changesOf(v *history.ValPrices) []*revision {
	if v == nil {
		return nil
	}
	reads := map[string]history.ValPriceRead{}
	for _, r := range v.Reads {
		reads[r.Ref] = r
	}
	var out []*revision
	for _, a := range v.Adjustments {
		if a.Kind != "split" && a.Kind != "dividend" && (a.Kind != "revision" || a.Factor == 0 && !a.Stacked) {
			continue
		}
		x := &revision{ValPriceAdjustment: a}
		x.first, x.last = changedBefore(a, reads[a.Older], reads[a.Newer])
		if x.split() {
			x.ratio = Ratio{int64(a.P), int64(a.Q)}
			x.trusted = x.ratio.Num*5 <= x.ratio.Den*4 || x.ratio.Num*4 >= x.ratio.Den*5
		}
		out = append(out, x)
	}
	return out
}

// untrusted returns the cut of v, a split of the closes of the instrument
// id whose ratio is strictly between 0.8 and 1.25 and that no credit joins
// (adjustment_unknown): its days before the fifth session after the last
// day that it may take effect on, as late as a row that credits it may be
// booked, and those whose holdings come from an anchor fetched before the
// end of the session after that, on which History posts such a row, which
// may hold the old quantity of a split that no row credits, as withoutRows
// leaves a split's.
func (v *revision) untrusted(id string) cut {
	k := cut{before: v.last}
	booked, posted := "the fifth session after then", "the session after it"
	if fifth, next, end, ok := lastCredit(v.last); ok {
		k.before, k.fetched, k.lacked = fifth, end, mayLack(v.ratio, 0, v.first, fifth)
		booked, posted = fmt.Sprintf("%s, the fifth session after then", fifth), fmt.Sprintf("%s, the session after it", next)
	}
	k.reason = Reason{
		Code: "adjustment_unknown", IDs: []string{id}, Refs: []string{v.Older, v.Newer},
		Text: fmt.Sprintf("%s, a ratio strictly between 0.8 and 1.25, which the series takes for a split only with a row that credits it, and none does: "+
			"its closes are not used before %s, by when it took effect, nor are the days before %s, as late as a row that credits it may be booked, "+
			"or whose holdings come from an anchor fetched before the end of %s, on which History posts such a row, which may hold the old quantity "+
			"of a split that no row credits", v.describe(id), v.last, booked, posted),
	}
	return k
}

// lastCredit returns, of a split whose first day on the new basis is the
// day d at the latest, the last day that a row crediting it may be booked
// on, fifth, the fifth session after d, since a credit's window holds that
// day within five sessions either side of it; and the day that History
// posts such a row on, next, and its end, before which an anchor may lack
// the row (postedBy). ok reports whether the calendar holds them.
func lastCredit(d nytime.Date) (fifth, next nytime.Date, end time.Time, ok bool) {
	if fifth, ok = session(d, splitSessions); !ok {
		return "", "", time.Time{}, false
	}
	next, end, ok = postedBy(fifth)
	return fifth, next, end, ok
}

// postedBy returns the day that History posts a row booked "as of" the day
// d on, next, the session after d, as it posts a credit; and the end of
// next, midnight in New York after it, which ends the row's posting window
// (R4), so that an anchor fetched before then may lack the row. ok reports
// whether the calendar holds them.
func postedBy(d nytime.Date) (next nytime.Date, end time.Time, ok bool) {
	if next, ok = session(d, 1); !ok {
		return "", time.Time{}, false
	}
	end, err := clock(next, 24)
	return next, end, err == nil
}

// changedBefore returns the days that the first day on the new basis of
// a, an adjustment of every close before a day from the read older to the
// read newer, lies within (revision).
func changedBefore(a history.ValPriceAdjustment, older, newer history.ValPriceRead) (first, last nytime.Date) {
	answered := nytime.DateOf(newer.AnsweredAt)
	if a.Before == "" {
		served := servedLast(newer)
		first, ok := session(served, 1)
		if !ok {
			first = mustAddDays(served, 1)
		}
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
	change := fmt.Sprintf("%s's times %s", v.Older, formatFactor(v.Factor))
	if v.split() {
		change = fmt.Sprintf("%s's times %d/%d, as of %s", v.Older, v.Q, v.P, aSplit(v.ratio))
	}
	if v.Before == "" {
		return fmt.Sprintf("%s's closes of %s on every day that both served are %s", v.Newer, id, change)
	}
	return fmt.Sprintf("%s's closes of %s before %s are %s", v.Newer, id, v.Before, change)
}

// creditOf returns r, a counted History row of a split of the account a
// that moved the instrument id, as a credit, with its ratio worked out
// from what a held of id before and after it (D22.2), by the rows from an
// admitted anchor of a that places r with certainty, its fetch outside r's
// posting window, and whose rows rest on no row in doubt of id (rebuild):
// the latest such of a market date on or before r's day, or, when that
// gives no ratio, the first of a market date after it. An anchor fetched
// inside the window may hold r on the other side of its fetch than the
// posting rule takes it, which counts r twice, or not at all, in what the
// rows from it give, and some ratio, as 4/3 of a 3-for-2 split counted
// twice, may fit that. When the rows between the two do not
// explain what they held of id (explains), no ratio is known: the rows may
// lack one, or hold one too many, which leaves what the account held off
// by as much, and some ratio of p and q up to 50 may fit that within
// History's places by chance. Nor is one known when the rows of id booked
// on r's day whose order with it the store does not know, which may come
// before it or after it, give another ratio, or none, in some order of
// them (fitOrders).
func (f *facts) creditOf(a *account, r *row, id string) *credit {
	c := &credit{r: r, added: r.moved.micros[id]}
	c.from, _ = session(r.Day, -splitSessions)
	c.to, _ = session(r.Day, splitSessions)
	for _, x := range f.lieus[a.ID] {
		if x.Instrument == id && c.within(x.Day, lieuSessions) {
			c.lieu = true
		}
	}
	if why := c.rebuild(a, id); why != "" {
		c.unknown = c.unknownRatio(id, why)
		return c
	}
	for i, b := range c.rebuilds {
		ratio, why := c.fitOrders(b, id)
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

// rebuild finds c's rebuilds, of the instrument id in the account a: what
// a held of it before and after c's row, by the rows from the latest
// admitted anchor of a that places the row with certainty of a market date
// on or before its day, and from the first such of a market date after it
// (creditOf), of those whose rebuild rests on no row in doubt of id that
// no stretch settles (heldInDoubt): what such a row leaves a rebuild off
// by, as a sale that the store holds out, or a purchase that an anchor
// fetched inside its posting window holds and takes as posted after it,
// may make a ratio of p and q up to 50 other than the split's fit the
// rebuild within History's places, as 4/3 fits the credit of 50 shares of
// a 3-for-2 split of 100 when a sale of 50 held out leaves the rebuild at
// 150 before it; and one within the band of the split's own, as 4/3 is of
// 3/2, leaves every day before the credit mispriced, which no check of a
// price sees. Each rebuild takes the rows of id booked on the row's day
// that come after it, by their times and its, after it, and the others
// before it, c.sameDay among them, whose order with it the store does not
// know. It returns why there are none, "" when there are: no anchor of a,
// none that places the row with certainty and whose rebuild rests on no
// doubt, or two either side of it whose rows do not explain what they held
// of id.
func (c *credit) rebuild(a *account, id string) string {
	r := c.r
	if len(a.chain) == 0 {
		return "no snapshot anchors the account, so that what it held is not known"
	}
	// before and after are the latest anchor that places r with certainty
	// of a market date on or before its day, and the first after it, of
	// those whose rebuild rests on no doubt; and doubts are what the
	// rebuilds from the others rest on.
	var before, after *anchor
	var doubts []Reason
	for _, x := range a.chain {
		if slices.Contains(x.assumed, r) {
			continue
		}
		if rs := a.heldInDoubt(x, r.Day, id); len(rs) > 0 {
			for _, d := range rs {
				if !slices.ContainsFunc(doubts, func(o Reason) bool { return sameReason(o, d) }) {
					doubts = append(doubts, d)
				}
			}
			continue
		}
		if x.MarketDate <= r.Day {
			before = x
		} else if after == nil {
			after = x
		}
	}
	if before == nil && after == nil && len(doubts) > 0 {
		c.doubts = doubts
		what := make([]string, len(doubts))
		for i, d := range doubts {
			what[i] = d.Code + " of " + joinAnd(d.Refs)
		}
		return fmt.Sprintf("what the account held of it before and after it, by the rows from each snapshot that anchors the account and places it "+
			"with certainty, rests on rows in doubt that no stretch whose snapshots agree settles (%s), so that it is not known", strings.Join(what, "; "))
	}
	if before == nil && after == nil {
		return "every snapshot that anchors the account was fetched inside its posting window, so that what the account held before and after it is not known"
	}
	if before != nil && after != nil && !a.explains(before, after, id) {
		return fmt.Sprintf("the rows between %s and %s, either side of it, do not explain what they held of it, "+
			"so that what the account held before and after it is not known", before.Snapshot, after.Snapshot)
	}
	// later is what the rows of id booked on r's day that come after it, by
	// their times and its, moved of it.
	var later int64
	for _, o := range a.rows {
		timed := !r.Time.IsZero() && !o.Time.IsZero() && !o.Time.Equal(r.Time)
		switch {
		case o == r || o.Day != r.Day || o.moved.micros[id] == 0:
		case timed && o.Time.After(r.Time):
			later += o.moved.micros[id]
		case !timed:
			c.sameDay = append(c.sameDay, o)
		}
	}
	for _, x := range []*anchor{before, after} {
		if x == nil {
			continue
		}
		h := x.open.clone()
		h.add(a.sums.at(r.Day), 1)
		b := rebuild{anchor: x, after: h.micros[id] - later, rows: a.historyRows(x, r.Day, id)}
		b.before = b.after - c.added
		if !r.enters(x, r.Day) {
			// The anchor holds the credit, whose quantity H_before then takes.
			b.rows++
		}
		c.rebuilds = append(c.rebuilds, b)
	}
	return ""
}

// eventOf returns r, a counted row of a share event of the account a that
// moved the instrument id (D23), as a credit of an event: by what a held
// of id before and after it, by its rebuilds (credit.rebuild), empty when
// a held none of it before, within History's places, so that its basis is
// 1 (R1); else with rho, what it took the holding from and to, and its
// ratio, the one split of p for q, each from 1 to maxRatio, that does so
// within History's places, {0, 0} when there is none or more than one.
// When rows of id booked on r's day whose order with it the store does not
// know (credit.sameDay) leave what it took the holding from and to
// otherwise in some order of them (credit.orders), neither is known.
// Whether the closes before it are on the basis before it or after it is
// for the checks to settle (decide); unknown says why nothing does yet.
func (f *facts) eventOf(a *account, r *row, id string) *credit {
	c := &credit{r: r, added: r.moved.micros[id], event: true}
	c.from, _ = session(r.Day, -splitSessions)
	c.to, _ = session(r.Day, splitSessions)
	if why := c.rebuild(a, id); why != "" {
		c.unknown = c.shareEvent(id, why)
		return c
	}
	b := c.rebuilds[0]
	if orders, all := c.orders(b, id); !all || len(orders) > 1 {
		c.unknown = c.shareEvent(id, c.unordered(b, orders, all, nil))
		return c
	}
	if abs(b.before) <= historyTolerance*int64(b.rows) {
		c.empty, c.held = true, readLacks
		return c
	}
	if b.after == 0 || (b.before > 0) != (b.after > 0) {
		c.unknown = c.shareEvent(id, fmt.Sprintf("it took what the account held of it, by the rows from %s, from %s to %s, which leaves no basis "+
			"that one of the two may be on", b.anchor.Snapshot, formatMicros(b.before), formatMicros(b.after)))
		return c
	}
	c.rho = big.NewRat(b.after, b.before)
	var fits []Ratio
	for q := int64(1); q <= maxRatio; q++ {
		for p := int64(1); p <= maxRatio; p++ {
			if p != q && gcd(p, q) == 1 && b.fits(p, q, false) {
				fits = append(fits, Ratio{p, q})
			}
		}
	}
	if len(fits) == 1 {
		c.ratio = fits[0]
	}
	return c
}

// within25 reports whether rho, a share event's ratio, is within the width
// of a check's band of 1, from 16/25 to 25/16 both included: a check of a
// price that one of its two bases puts in the band, 0.8 to 1.25, may put
// the other there too, or not by a day's move alone, so that no check
// settles it (R8). A split of 5 for 4, or a stock dividend of a few
// percent, is such.
func within25(rho *big.Rat) bool {
	return rho.Cmp(big.NewRat(16, 25)) >= 0 && rho.Cmp(big.NewRat(25, 16)) <= 0
}

// asSplit reports whether c, a share event, is a split's credit (D21): the
// checks of prices before it settle the closes before it on the basis of
// the shares after it, of a ratio that B takes. One into a holding of 0
// credits no shares that the account held before it (R1); and one that
// nothing settles, or that the checks settle on the basis before it, may be
// another event than a split in its window, as a stock dividend of a few
// percent is, which leaves the shares that the account held across the
// split on the old basis.
func (c *credit) asSplit() bool {
	return c.event && !c.empty && c.held == readHolds && c.ratio.Num != 0
}

// shareEvent returns the reason share_event of c, a share event of the
// instrument id, whose basis is not known, why. Its first session on the
// basis after it may be any of its window's, so that its days are not
// priced to the end of its window (eventCut).
func (c *credit) shareEvent(id, why string) Reason {
	end, _ := c.windowEnd()
	return Reason{
		Code: "share_event", IDs: []string{id}, Refs: []string{c.r.Ref},
		Text: fmt.Sprintf("%s, a %s of %s on %s, moved its shares without cash, so that the closes before its first session on the basis "+
			"after it, which may be any of the five either side of it, may be on the basis of the shares before it or after it: %s; "+
			"its days of %s before %s are not priced", c.r.Ref, c.r.Kind, id, c.r.Day, why, id, end),
	}
}

// windowEnd returns the session after the last of c's window, and whether
// the calendar holds it; else c's day.
func (c *credit) windowEnd() (nytime.Date, bool) {
	if c.to != "" {
		if end, ok := session(c.to, 1); ok {
			return end, true
		}
	}
	return c.r.Day, false
}

// eventCut returns the cut of c, a share event of the instrument id, of
// the days that its basis leaves unpriced, and whether there is one. Its
// first session on the basis after it, as its ex-date is, may fall on
// either side of its day, within its window (DC 6.10), so that a close of
// a session of its window may be on either basis, as read, the basis read,
// serves it: of a share event whose closes before it are on the basis
// before it, the closes from that session on are on the basis after it,
// and of one whose closes before it are on the basis after it, every close
// is. So when no check settles its basis, every day before the session
// after its window is unpriced (share_event, why unknown or eventOf says);
// when a check settles that the closes before it are on the basis before
// it, the days of its window, either side of it, whenever read was
// answered, since B takes the quantity before it on the basis of the
// closes before it and the quantity after it on the basis of those after
// it; and when one settles that they are on the basis after it, none. An
// event into a holding of 0 leaves none either (R1).
func (c *credit) eventCut(id string, read *history.ValPriceRead) (cut, bool) {
	end, ok := c.windowEnd()
	switch {
	case c.empty:
		return cut{}, false
	case c.held == readUnknown:
		why := c.unknown
		if why.Code == "" {
			b := c.rebuilds[0]
			took := fmt.Sprintf("it took what the account held of it, by the rows from %s, from %s to %s", b.anchor.Snapshot, formatMicros(b.before),
				formatMicros(b.after))
			f, _ := c.rho.Float64()
			why = c.shareEvent(id, fmt.Sprintf("%s, a ratio of %s, and no check of a price before it that one basis alone fits shows which it is, "+
				"or two such checks disagree", took, formatFactor(f)))
			if within25(c.rho) {
				why = c.shareEvent(id, fmt.Sprintf("%s, a ratio of %s, too near 1 for a check of a price, whose band is 0.8 to 1.25, to tell "+
					"the two bases apart from a day's move", took, formatFactor(f)))
			}
		}
		return cut{before: end, reason: why}, true
	case c.held == readLacks && ok:
		r := Reason{Code: "share_event", IDs: []string{id}, Refs: []string{c.r.Ref}}
		basis := "as they happened"
		if read != nil {
			r.Refs, basis = append(r.Refs, read.Ref), "as "+read.Ref+", the basis read of its prices, serves them"
		}
		r.Text = fmt.Sprintf("%s, a %s of %s on %s, moved its shares without cash, and a check of a price before %s, the fifth session before it, "+
			"shows the closes before it on the basis of the shares before it, %s; but its first session on the basis after it may be any of the "+
			"five either side of it, so that the closes of those sessions may be on either basis: its days of %s from %s to the day before %s "+
			"are not priced", c.r.Ref, c.r.Kind, id, c.r.Day, c.from, basis, id, c.from, end)
		return cut{since: c.from, until: end, reason: r}, true
	}
	return cut{}, false
}

// heldInDoubt returns the reasons of the doubts that no stretch settles
// and that what a held of the instrument id at the end of d by x's path
// rests on: each row of id that x places by assumption, which leaves x's
// opening holdings of id in doubt (posting_assumed); each counted row
// whose quantity of id may be restated (quantity_basis_unknown), which may
// be on the basis of a later split, a credit's among them; and each that
// account.restsOn gives, a row in doubt that moves id, as the store counts
// it or taken otherwise, or a counted row of an unknown quantity of it:
// each of the last two that may enter d by the path. A restated row's own
// price, which settles it once B is known (restatedCuts), settles none of
// it here, since B of a credit's split rests on what the account held.
func (a *account) heldInDoubt(x *anchor, d nytime.Date, id string) []Reason {
	var out []Reason
	for _, o := range x.doubts {
		if !o.settled && (o.r.moved.micros[id] != 0 || slices.Contains(o.r.idsUnknown, id)) {
			out = append(out, o.reason)
		}
	}
	for _, o := range a.restated {
		if !o.settled && o.r.moved.micros[id] != 0 && o.r.mayEnter(x, d) {
			out = append(out, o.reason)
		}
	}
	return append(out, a.restsOn(x, d, id)...)
}

// explains reports whether the rows between x and y, admitted anchors of
// a, x the earlier, explain what they held of the instrument id: what they
// do not explain of it, y's opening holdings of it less x's, is within the
// tolerance of a stretch from x to y (D17), and none of the rows posted
// between them (postedIn) moved it by a quantity not known.
func (a *account) explains(x, y *anchor, id string) bool {
	tol := toleranceOf(x, y, a.postedIn(x, y))
	if !tol.within(holdings{micros: map[string]int64{id: y.open.micros[id] - x.open.micros[id]}}) {
		return false
	}
	return !slices.ContainsFunc(a.unknown, func(r *row) bool {
		return slices.Contains(r.idsUnknown, id) && (r.undated || r.between(x, y) != 0)
	})
}

// within reports whether the day d is within n sessions of c's day, either
// side.
func (c *credit) within(d nytime.Date, n int) bool {
	from, okFrom := session(c.r.Day, -n)
	to, okTo := session(c.r.Day, n)
	return okFrom && okTo && from <= d && d <= to
}

// fits reports whether the ratio p/q takes what c's account held of the
// instrument id before it to what it held after, by one of its rebuilds
// (rebuild.fits), in some order of its row and the rows of id booked on its
// day whose order with it the store does not know (orders), any of which
// the account may have booked; of more than maxSameDay such rows, in the
// order that the rebuilds take them, each before it.
func (c *credit) fits(p, q int64, id string) bool {
	return slices.ContainsFunc(c.rebuilds, func(b rebuild) bool {
		orders, _ := c.orders(b, id)
		return slices.ContainsFunc(orders, func(o order) bool { return o.fits(p, q, c.lieu) })
	})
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

// fit returns c's ratio by b, one of its rebuilds (D22.2): the one split of
// p for q, each from 1 to maxRatio, that takes what the account held
// before it to what it held after within History's places; or, when a
// Cash In Lieu row pays a fraction, the one likely split (likely) that
// does so or falls short of it by less than a share. Of a small holding
// more than one ratio may fall short by less than a share, as 4/3, 5/4 and
// 6/5 do of 5 shares credited 1, and a ratio of larger numbers may take it
// exactly to what a likely one leaves a fraction of, as 46/31 takes 15.5
// shares to the 23 that 3/2 leaves a quarter of. Else it returns why none
// is taken.
func (c *credit) fit(b rebuild) (Ratio, string) {
	held := fmt.Sprintf("it took what the account held of it, by the rows from %s, from %s to %s", b.anchor.Snapshot, formatMicros(b.before), formatMicros(b.after))
	if b.before == 0 || b.after == 0 || (b.before > 0) != (b.after > 0) {
		return Ratio{}, held + ", which no split does"
	}
	var fits []Ratio
	for q := int64(1); q <= maxRatio; q++ {
		for p := int64(1); p <= maxRatio; p++ {
			if p != q && gcd(p, q) == 1 && (!c.lieu || likely(p, q)) && b.fits(p, q, c.lieu) {
				fits = append(fits, Ratio{p, q})
			}
		}
	}
	switch {
	case len(fits) == 1:
		return fits[0], ""
	case len(fits) > 1 && c.lieu:
		return Ratio{}, fmt.Sprintf("%s, which more than one likely split, of p for q each up to 10 or one of them 1 and the other up to %d, "+
			"does within History's places or falls short of by less than a share, %s and %s among them", held, maxRatio, formatRatio(fits[0]), formatRatio(fits[1]))
	case len(fits) > 1:
		return Ratio{}, fmt.Sprintf("%s, which more than one split of p for q, each from 1 to %d, does within History's places, %s and %s among them",
			held, maxRatio, formatRatio(fits[0]), formatRatio(fits[1]))
	case c.lieu:
		return Ratio{}, fmt.Sprintf("%s, which no likely split, of p for q each up to 10 or one of them 1 and the other up to %d, does within History's places, "+
			"nor short of it by less than a share", held, maxRatio)
	}
	return Ratio{}, fmt.Sprintf("%s, which no split of p for q, each from 1 to %d, does within History's places, "+
		"and no Cash In Lieu row of it within %d sessions pays a fraction of a share", held, maxRatio, lieuSessions)
}

// orders returns b, one of c's rebuilds, of the instrument id, in each
// order of c's row and its sameDay rows, each of which may come before the
// row or after it, that gives what the account held just before the row
// and just after it otherwise: first with every one before it, as b takes
// them; then with some after it, each of a sum of what they moved that no
// earlier order has. all reports whether they are every such order: not
// when the row has more than maxSameDay such rows, of which it returns b
// alone.
func (c *credit) orders(b rebuild, id string) (out []order, all bool) {
	out = []order{{rebuild: b}}
	if len(c.sameDay) > maxSameDay {
		return out, false
	}
	shifts := map[int64]bool{0: true}
	for _, o := range c.sameDay {
		m := o.moved.micros[id]
		for _, x := range slices.Clone(out) {
			if s := x.shift + m; !shifts[s] {
				shifts[s] = true
				out = append(out, order{
					rebuild: rebuild{anchor: b.anchor, before: b.before - s, after: b.after - s, rows: b.rows},
					later:   append(slices.Clone(x.later), o), shift: s,
				})
			}
		}
	}
	return out, true
}

// fitOrders returns c's ratio by b, one of its rebuilds, of the instrument
// id (fit), when every order of its row and the rows booked on its day
// whose order with it the store does not know (orders) gives the same: a
// ratio that one such order gives and another does not may be wrong. Else
// it returns why none is taken.
func (c *credit) fitOrders(b rebuild, id string) (Ratio, string) {
	ratio, why := c.fit(b)
	orders, all := c.orders(b, id)
	if all && len(orders) == 1 {
		return ratio, why
	}
	// words says what fit makes of one order.
	words := func(o rebuild) string {
		if r, why := c.fit(o); why == "" {
			return fmt.Sprintf(", which %s does,", aSplit(r))
		}
		return ", which no one split does,"
	}
	if !all {
		return Ratio{}, c.unordered(b, orders, all, words)
	}
	for k, o := range orders[1:] {
		if r, _ := c.fit(o.rebuild); r != ratio {
			return Ratio{}, c.unordered(b, []order{orders[0], orders[k+1]}, all, words)
		}
	}
	if ratio.Num == 0 {
		return Ratio{}, c.unordered(b, orders[:2], all, words)
	}
	return ratio, ""
}

// unordered says why the rows booked on c's day whose order with its row
// the store does not know, c.sameDay, leave what b, one of its
// rebuilds, takes the account's holding from and to not known: that they
// are more than maxSameDay, when all says that orders are not every order;
// else what the first two of orders, with every one before it and another,
// take it from and to, each with what words, nil for nothing, says of it.
func (c *credit) unordered(b rebuild, orders []order, all bool, words func(rebuild) string) string {
	refs := make([]string, len(c.sameDay))
	for i, o := range c.sameDay {
		refs[i] = o.Ref
	}
	if !all {
		return fmt.Sprintf("%d rows of it booked on its day too, more than %d, may each come before it or after it, since the store does not know their order, "+
			"so that what the account held of it just before it and just after it, by the rows from %s, is not known", len(refs), maxSameDay,
			b.anchor.Snapshot)
	}
	// place says which of the rows o takes to come after c's row.
	place := func(o order) string {
		var before, after []string
		for _, x := range c.sameDay {
			if slices.Contains(o.later, x) {
				after = append(after, x.Ref)
			} else {
				before = append(before, x.Ref)
			}
		}
		switch {
		case len(after) == 0:
			return "with " + joinAnd(before) + " before it"
		case len(before) == 0:
			return "with " + joinAnd(after) + " after it"
		}
		return "with " + joinAnd(after) + " after it and " + joinAnd(before) + " before it"
	}
	took := make([]string, 2)
	for i, o := range orders[:2] {
		w := ""
		if words != nil {
			w = words(o.rebuild)
		}
		took[i] = fmt.Sprintf("from %s to %s%s %s", formatMicros(o.before), formatMicros(o.after), w, place(o))
	}
	return fmt.Sprintf("%s, booked on its day too, may come before it or after it, since the store does not know their order, and the rows from %s take what "+
		"the account held of it just before it and just after it %s, and %s", joinAnd(refs), b.anchor.Snapshot, took[0], took[1])
}

// likely reports whether a split of p for q, each from 1 to maxRatio, is a
// likely one: p and q each up to 10, or one of them 1.
func likely(p, q int64) bool {
	return p <= 10 && q <= 10 || p == 1 || q == 1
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
// to lack, or that its doubt, a change of the closes about its day other
// than the split of them that it joins, leaves in doubt. A later read
// settles the first, but not the second, both of whose reads the store
// keeps; its text says which, as the issue's fix asks.
func (c *credit) notInPrices(id string, read *history.ValPriceRead) Reason {
	fifth, _ := session(c.r.Day, splitSessions)
	r := Reason{Code: "split_not_in_prices", IDs: []string{id}, Refs: []string{c.r.Ref}}
	what := fmt.Sprintf("%s, a %s of %s on %s, credited %s", c.r.Ref, c.r.Kind, id, c.r.Day, aSplit(c.ratio))
	if c.ratio.Num == 0 {
		what = fmt.Sprintf("%s, a %s of %s on %s, credited a split", c.r.Ref, c.r.Kind, id, c.r.Day)
	}
	if v := c.doubt; v != nil {
		basis := v.Newer
		if read != nil {
			basis = read.Ref
		}
		change := "a change of them that may take effect within five sessions of it and that is no split"
		switch j := c.revision; {
		case j != nil:
			r.Refs = append(r.Refs, j.Older, j.Newer)
			what = fmt.Sprintf("%s, as %s", what, j.describe(id))
			change = "another change of them that may take effect within five sessions of it"
		case v.split():
			change = "one that may take effect within five sessions of it and whose ratio does not take what the account held of it " +
				"before the credit to what it held after" + c.noOrder()
		}
		for _, ref := range []string{v.Older, v.Newer, basis} {
			if !slices.Contains(r.Refs, ref) {
				r.Refs = append(r.Refs, ref)
			}
		}
		r.Text = fmt.Sprintf("%s; but %s, %s, so that whether %s, the basis read of its prices, holds the credit's split is not known, "+
			"and no later read of its prices can show it, since the store keeps both reads of that change: its days of %s are not priced",
			what, v.describe(id), change, basis, id)
		return r
	}
	if read == nil {
		r.Text = fmt.Sprintf("%s, and the store holds no read of its daily prices that served candles: its days are not priced until "+
			"schwabtx prices -symbols %s reads them after %s's session, the fifth after it, has closed", what, id, fifth)
		return r
	}
	r.Refs = append(r.Refs, read.Ref)
	r.Text = fmt.Sprintf("%s, and %s, the basis read of its prices, was answered before %s's session, the fifth after it, had closed: "+
		"no split of its closes from one read to the next shows whether %s holds the split, nor do the checks of prices before it that one choice "+
		"alone fits agree on one, so that its days are not priced until schwabtx prices -symbols %s reads them after then", what, read.Ref, fifth, read.Ref, id)
	return r
}

// noOrder says in which orders of c, a credit, and the rows booked on its
// day whose order with it the store does not know (sameDay) what the rows
// take the account's holding from and to fits no split of the closes
// (credit.fits): in any, of up to maxSameDay such rows; with every one
// before it, of more; "" of none.
func (c *credit) noOrder() string {
	switch n := len(c.sameDay); {
	case n == 0:
		return ""
	case n > maxSameDay:
		return fmt.Sprintf(", with each of the %d rows of it booked on the credit's day too before it, more than %d, whose other orders are not tried", n, maxSameDay)
	}
	return ", in any order of the credit and the rows of it booked on its day too, which may come before it or after it"
}

// lacking returns the reason split_not_in_prices of the days from the
// first session of the window of c, a credit of the instrument id whose
// split a check shows the basis read, read, to lack. Answered before the
// fifth session after c's day had closed, read may serve the closes of the
// sessions from the first on the new basis, which may be any of the
// window's, as they happened, on the new basis, Schwab not yet having
// applied the split to the closes before it, which B takes to be on the
// old basis.
func (c *credit) lacking(id string, read *history.ValPriceRead) Reason {
	fifth, _ := session(c.r.Day, splitSessions)
	return Reason{
		Code: "split_not_in_prices", IDs: []string{id}, Refs: []string{c.r.Ref, read.Ref},
		Text: fmt.Sprintf("%s, a %s of %s on %s, credited %s, which %s, the basis read of its prices, lacks, as a check of a price before %s, "+
			"the fifth session before it, shows; but %s was answered before %s's session, the fifth after it, had closed, so that it may serve the closes "+
			"from the first session on the new basis on as they happened, on the new basis: its days of %s from %s on are not priced until "+
			"schwabtx prices -symbols %s reads them after then", c.r.Ref, c.r.Kind, id, c.r.Day, aSplit(c.ratio), read.Ref, c.from, read.Ref, fifth,
			id, c.from, id),
	}
}

// split returns c, a credit of the instrument id, as a Split.
func (c *credit) split(id string) Split {
	s := Split{ID: id, Credit: c.r.Day, Ratio: c.ratio, From: "credit", Refs: []string{c.r.Ref}, Applied: c.held == readHolds}
	if v := c.revision; v != nil {
		s.From, s.Refs, s.Ex = "revision", []string{c.r.Ref, v.Older, v.Newer}, v.ex()
	}
	return s
}

// ex returns the first session on the new basis of v, a split of the
// closes, when it is known: its one day, when the older read served it;
// else "", as when the older read served no session after the last day
// that changed.
func (v *revision) ex() nytime.Date {
	if v.Before != "" && v.first == v.last {
		return v.first
	}
	return ""
}

// join joins each of credits, of the instrument id, of every account, to
// the split of the closes of revisions whose window its window meets and
// whose ratio takes what its account held before it to what it held after,
// within History's places, or short of it by less than a share when a Cash
// In Lieu row pays the fraction, in some order of the credit and the rows
// of id booked on its day whose order with it the store does not know
// (credit.fits): its ratio is then the revision's, though the orders of
// those rows give none alone (fitOrders), since the closes show the
// split's ratio and the rows fit it in an order that the account may have
// booked; and the revision's window is narrowed to the credit's. A credit
// whose window meets that of a split of the closes whose ratio fits it in
// no order has no ratio known (split_ratio_unknown). A revision that a
// credit joins is a split, whatever its ratio.
func (f *facts) join(revisions []*revision, credits []*credit, id string) {
	for _, c := range credits {
		for _, v := range revisions {
			if c.to < v.first || c.from > v.last {
				continue
			}
			if len(c.rebuilds) == 0 || c.fits(v.ratio.Num, v.ratio.Den, id) {
				c.ratio, c.unknown, c.revision = v.ratio, Reason{}, v
				v.credits, v.trusted = append(v.credits, c), true
				break
			}
			if b := c.rebuilds[0]; v.trusted && c.unknown.Code == "" {
				c.ratio, c.unknown = Ratio{}, c.unknownRatio(id, fmt.Sprintf("it took what the account held of it, by the rows from %s, from %s to %s, "+
					"which no %s split does, though %s", b.anchor.Snapshot, formatMicros(b.before), formatMicros(b.after), splitWords(v.ratio), v.describe(id)))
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

// decide decides, of each credit of the instrument id whose ratio is known,
// whose split nothing yet shows the basis read of ip to hold or to lack,
// and that no other change of the closes about its day leaves in doubt,
// whether it does, by the checks of its account's prices before the
// credit's window (D22); and, of each share event (D23) whose basis is not
// settled, whether the closes before it are on the basis of the shares
// before it or after it, which the read is taken to hold or to lack as of
// a split of its ratio. The checks are of a sighting whose session the
// read served a close of, outside every window of its account, and not
// before the first day of a change of the closes that is not used, whose
// B is known either way, and that one of the two alone puts within the
// band; never the price of a row whose quantity may be restated that no
// stretch settles (restatedPrice), which fits the B of whichever basis its
// quantity is on, so that it would decide B by the very basis that it is
// in doubt of. When every such sighting that one alone fits fits the same,
// and one does, that is so. A share event's two bases are settled so only
// when their ratio is farther from 1 than the band is wide, below 16/25 or
// above 25/16, so that a day's move cannot take one sighting from one into
// the other (R8); and to the basis after it only when one split of p for q
// up to 50 gives its ratio within History's places, which B then takes.
// Deciding one may let the sightings of another be checked, so it goes on
// until no more is decided.
func (f *facts) decide(ip *instrumentPrices, id string, accounts []*account) {
	for changed := true; changed; {
		changed = false
		for _, a := range accounts {
			b := ip.basis[a.ID]
			var sightings []sighting
			for _, c := range slices.Concat(b.credits, b.events) {
				if c.held != readUnknown || !c.event && (c.ratio.Num == 0 || c.doubt != nil) ||
					c.event && (c.rho == nil || within25(c.rho) || c.unknown.Code != "") {
					continue
				}
				if sightings == nil {
					sightings = f.sightingsOf(a, id)
				}
				var vote inRead
				agreed := true
				for _, s := range sightings {
					if s.session >= c.from || !ip.checkable(b, s) || a.restatedPrice(s) {
						continue
					}
					served := ip.closeOf(s.session)
					no, okNo := b.assuming(s.day, c, readLacks)
					if served == nil || !okNo {
						continue
					}
					var yes *big.Rat
					if c.event {
						yes = new(big.Rat).Mul(big.NewRat(no.Num, no.Den), c.rho)
					} else {
						r, okYes := b.assuming(s.day, c, readHolds)
						if !okYes {
							continue
						}
						yes = big.NewRat(r.Num, r.Den)
					}
					inYes, inNo := s.inBandRat(served, yes), s.inBand(served, no)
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
				switch {
				case vote == readUnknown || !agreed:
				case c.event && vote == readHolds && c.ratio.Num == 0:
					rf, _ := c.rho.Float64()
					bd := c.rebuilds[0]
					c.unknown = c.shareEvent(id, fmt.Sprintf("it took what the account held of it, by the rows from %s, from %s to %s, a ratio of %s, "+
						"and the checks of prices before it show the closes before it on the basis of the shares after it, but no one split of p for q, "+
						"each from 1 to %d, gives that ratio within History's places, which B would take", bd.anchor.Snapshot, formatMicros(bd.before),
						formatMicros(bd.after), formatFactor(rf), maxRatio))
				default:
					c.held, changed = vote, true
				}
			}
		}
	}
}

// A knownSplit is a split of an instrument that every account holding it
// across it must credit: a split of the closes that is a split, a credit of
// an account that no such split holds, or a share event that the checks of
// its account's prices settle on the basis after it, as split says it. The
// first day on its new basis lies from first to last, and what says what
// shows it; moved is what the row that shows it moved of the instrument, 0
// of a split of the closes.
type knownSplit struct {
	first, last nytime.Date
	what        string
	split       Split
	moved       int64
}

// withoutRows leaves unpriced, in each of accounts that holds the
// instrument id, whose closes ip prices, the days of it that a split of it
// that the account holds no credit of may leave on another basis than the
// closes (split_without_row): every day before the fifth session after the
// last day that the split may take effect on, the last day that the
// account's credit of it may be booked on, since a credit's window holds
// the first day on the new basis within five sessions either side of it,
// and every day whose holdings come from an anchor fetched before the end
// of the session after that, on which History posts a credit booked "as
// of" it, so that the anchor may lack the credit and hold the old basis
// (lastCredit). A day before then may hold the old basis though its
// holdings come from a later anchor, whose path back holds the new one:
// what it is worth is then right, but not what it held. The splits are
// those of revisions that are splits, and the credits of every account and
// its share events that are a split's credits (D21, asSplit), events, that
// none of them holds, each once: a credit within the window of a split
// already known is that split. An account holds a credit of a split when
// it holds a credit of id, or a share event of it that is a split's
// credit, whose window meets the split's; any other share event of it
// credits none, as one into a holding of 0 converts none of the shares
// that the account held before it. An account that no counted row and no
// admitted anchor of id names holds it on no day, so that the split is not
// one of what it held (AccountSeries.Splits). And a share event of events
// that nothing settles, which may be a distribution to every holder whose
// closes before it Schwab adjusted, leaves unpriced, in each other account
// that holds id and holds no such credit of it within its window, the days
// of it before the end of its window (share_event): what the account held
// then may be on the basis before it, and the closes on the basis after
// it. A counted row of another account that would be a credit of id, or a
// share event of it, had it a day (facts.undated) tells of a split, or an
// event, of a day and a ratio not known, which any account that holds id
// may have held it across without a row of it, its own credits being of
// other splits for all that the series knows: every day of id in such an
// account is unpriced (split_without_row, or share_event), and, of a
// credit, every day whose path holds none of it that cut.heldNone leaves
// in doubt.
func (f *facts) withoutRows(ip *instrumentPrices, id string, accounts []*account, revisions []*revision, credits, events []*credit) {
	var known []knownSplit
	for _, v := range revisions {
		if v.trusted {
			s := Split{ID: id, Ex: v.ex(), Ratio: v.ratio, From: "revision", Refs: []string{v.Older, v.Newer}, Applied: !v.doubted}
			known = append(known, knownSplit{v.first, v.last, v.describe(id), s, 0})
		}
	}
	settled := slices.DeleteFunc(slices.Clone(events), func(c *credit) bool { return !c.asSplit() })
	for _, c := range slices.SortedStableFunc(slices.Values(slices.Concat(credits, settled)), func(x, y *credit) int { return cmp.Compare(x.r.Day, y.r.Day) }) {
		if c.revision != nil || c.from == "" || c.to == "" ||
			slices.ContainsFunc(known, func(k knownSplit) bool { return c.from <= k.last && c.to >= k.first }) {
			continue
		}
		what := fmt.Sprintf("%s, a %s of %s on %s in A%d, credited a split", c.r.Ref, c.r.Kind, id, c.r.Day, c.r.AccountID)
		switch {
		case c.event:
			what = fmt.Sprintf("%s, a %s of %s on %s in A%d, moved its shares without cash, and the checks of prices before it show the closes "+
				"before it on the basis of the shares after it, as of %s", c.r.Ref, c.r.Kind, id, c.r.Day, c.r.AccountID, aSplit(c.ratio))
		case c.ratio.Num != 0:
			what = fmt.Sprintf("%s, a %s of %s on %s in A%d, credited %s", c.r.Ref, c.r.Kind, id, c.r.Day, c.r.AccountID, aSplit(c.ratio))
		}
		s := Split{ID: id, Ratio: c.ratio, From: "credit", Refs: []string{c.r.Ref}, Applied: c.held == readHolds}
		known = append(known, knownSplit{c.from, c.to, what, s, c.r.moved.micros[id]})
	}
	unsettled := slices.DeleteFunc(slices.Clone(events), func(c *credit) bool { return c.empty || c.held != readUnknown || c.from == "" || c.to == "" })
	for _, a := range accounts {
		if len(f.byID[a.ID][id]) == 0 && !slices.ContainsFunc(a.chain, func(x *anchor) bool { return x.held.micros[id] != 0 }) {
			continue
		}
		b := ip.basis[a.ID]
		// credited reports whether the account holds a credit of id, or a share
		// event of it that is a split's credit, whose window meets the days
		// from first to last.
		credited := func(first, last nytime.Date) bool {
			return slices.ContainsFunc(slices.Concat(b.credits, b.events), func(c *credit) bool {
				return (!c.event || c.asSplit()) && c.from <= last && c.to >= first
			})
		}
		for _, k := range known {
			if credited(k.first, k.last) {
				continue
			}
			fifth, next, end, ok := lastCredit(k.last)
			if !ok {
				continue
			}
			b.cuts = append(b.cuts, cut{before: fifth, fetched: end, lacked: mayLack(k.split.Ratio, k.moved, k.first, fifth), reason: Reason{
				Code: "split_without_row", IDs: []string{id}, Refs: k.split.Refs,
				Text: fmt.Sprintf("%s, and the account holds no row that credits its shares of %s on it, which may be booked as late as %s, the fifth "+
					"session after %s, and posted on %s, the session after it: what it held before %s, and what an anchor of the account fetched "+
					"before the end of %s held, may be on the old basis, so that those days of %s are not priced", k.what, id, fifth, k.last, next,
					fifth, next, id),
			}})
			b.splits = append(b.splits, k.split)
		}
		for _, c := range unsettled {
			if c.r.AccountID == a.ID || credited(c.from, c.to) {
				continue
			}
			end, _ := c.windowEnd()
			b.cuts = append(b.cuts, cut{before: end, reason: Reason{
				Code: "share_event", IDs: []string{id}, Refs: []string{c.r.Ref},
				Text: fmt.Sprintf("%s, a %s of %s on %s in A%d, moved its shares without cash, and whether the closes before its first session on "+
					"the basis after it, which may be any of the five either side of it, are on the basis of the shares before it or after it is not "+
					"known: were it a distribution to every holder, whose closes before it Schwab adjusted, what the account held before %s would be "+
					"on the basis before it and the closes on the basis after it, so that those days of %s are not priced", c.r.Ref, c.r.Kind, id,
					c.r.Day, c.r.AccountID, end, id),
			}})
		}
		for _, x := range f.undated[id] {
			if x.AccountID == a.ID {
				continue
			}
			if sharesOnly(x) {
				b.cuts = append(b.cuts, cut{before: everyDay, reason: Reason{
					Code: "share_event", IDs: []string{id}, Refs: []string{x.Ref},
					Text: fmt.Sprintf("%s, a %s of %s in A%d, moved its shares without cash, but the store could not read its day, so that its first "+
						"session on the basis after it may be any day's, and whether the closes before it are on the basis of the shares before it or "+
						"after it is not known: were it a distribution to every holder, whose closes before it Schwab adjusted, what the account held "+
						"on a day before it would be on the basis before it and the closes on the basis after it, so that its days of %s are not priced",
						x.Ref, x.Kind, id, x.AccountID, id),
				}})
				continue
			}
			var moved int64
			for _, m := range x.Moves {
				if m.Instrument == id && m.Micros != nil {
					moved += *m.Micros
				}
			}
			b.cuts = append(b.cuts, cut{before: everyDay, lacked: mayLack(Ratio{}, moved, "", everyDay), reason: Reason{
				Code: "split_without_row", IDs: []string{id}, Refs: []string{x.Ref},
				Text: fmt.Sprintf("%s, a %s of %s in A%d, credited a split, but the store could not read its day, so that the split may have taken "+
					"effect on any day, by a ratio not known, and no row of the account is known to credit its shares of %s on it: what the account "+
					"held of %s on any day, and what any anchor of it held, may be on another basis than the closes, so that its days of %s are not "+
					"priced", x.Ref, x.Kind, id, x.AccountID, id, id, id),
			}})
			b.splits = append(b.splits, Split{ID: id, From: "credit", Refs: []string{x.Ref}})
		}
	}
}

// lackedOf adds to ip, the observations of the instrument id, which takes
// no close, the credits of a split of it that the store may lack of each
// of accounts (carryLacked), as withoutRows finds them by the rows alone:
// of a split that another account's credit of it tells of, or a counted
// row of another account of no day that would be one. Without a close
// nothing shows a split of its closes, whether a read holds a split, or a
// share event's basis; but a credit of another account tells of a split
// all the same, which an account that holds the instrument and no credit
// of it may have held it across, so that a day whose path holds none of it
// may have held some (account.emptyIn).
func (f *facts) lackedOf(ip *instrumentPrices, id string, accounts []*account) {
	rows := &instrumentPrices{}
	credits, events := f.creditsOf(rows, id, accounts)
	f.withoutRows(rows, id, accounts, nil, credits, events)
	ip.carryLacked(rows)
}

// carryLacked adds to ip, the observations of an instrument that takes no
// close, each credit that the store may lack that a cut of from, a basis
// of it worked out apart, carries (cut.lacked), as a cut of no day: a day
// that holds the instrument is priced by an anchor's mark of it, or not at
// all, by no close whose basis the credit concerns, so that it leaves in
// doubt only what a day whose path holds none of it held.
func (ip *instrumentPrices) carryLacked(from *instrumentPrices) {
	for _, k := range from.cuts {
		if k.lacked != nil {
			ip.cuts = append(ip.cuts, cut{lacked: k.lacked, reason: k.reason})
		}
	}
	for _, account := range slices.Sorted(maps.Keys(from.basis)) {
		for _, k := range from.basis[account].cuts {
			if k.lacked != nil {
				ip.addCut(account, cut{lacked: k.lacked, reason: k.reason})
			}
		}
	}
}

// checkable reports whether the sighting s of an instrument, in the
// account whose basis of it is b, is checked (D26): outside every window
// of b's split and share events and spin-offs, and on no day of a change
// of the closes that is not used.
func (ip *instrumentPrices) checkable(b *accountBasis, s sighting) bool {
	return !b.inWindow(s.session) && !slices.ContainsFunc(ip.cuts, func(k cut) bool { return k.holds(s.day, nil) })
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
// of any market value that Schwab's, rounded to the cent, may have been,
// over its quantity, since a cent of a small quantity is a large part of a
// share's price.
func (s sighting) inBand(served *big.Rat, basis Ratio) bool {
	if in, sure := s.inBandFloat(served, float64(basis.Num)/float64(basis.Den)); sure {
		return in
	}
	return s.inBandExact(served, big.NewRat(basis.Num, basis.Den))
}

// inBandRat reports whether s is within the band of served times basis,
// as inBand does, of a basis that may be no ratio of int64s, such as what
// a share event took a holding from and to.
func (s sighting) inBandRat(served, basis *big.Rat) bool {
	b, _ := basis.Float64()
	if in, sure := s.inBandFloat(served, b); sure {
		return in
	}
	return s.inBandExact(served, basis)
}

// inBandFloat reports whether s is within the band of served times basis,
// basis being a float near the exact one, as floats find it, and whether
// they are sure of it. Each figure is a float within a few parts in 2^52
// of its exact value, when it is no larger than 10^100 nor nearer 0 than
// 10^-100, so that floats are sure of every sighting that is farther from
// an edge of the band than a billionth of its figures, which the exact
// test settles.
func (s sighting) inBandFloat(served *big.Rat, basis float64) (in, sure bool) {
	p, _ := s.price.Float64()
	c, _ := served.Float64()
	slack := 0.0
	if s.room != nil {
		r, _ := s.room.Float64()
		slack = r * 1e6 / math.Abs(float64(s.micros))
	}
	for _, v := range []float64{p, c, basis, slack} {
		if a := math.Abs(v); a > 1e100 || a < 1e-100 && v != 0 || math.IsNaN(v) {
			return false, false
		}
	}
	e := c * basis
	lo, hi := e*0.8, e*1.25
	up, down := p+slack, p-slack
	margin := 1e-9 * (math.Abs(p) + slack + math.Abs(hi))
	upSure, downSure := math.Abs(up-lo) > margin, math.Abs(down-hi) > margin
	switch {
	case upSure && up < lo, downSure && down > hi:
		return false, true
	case upSure && downSure:
		return true, true
	}
	return false, false
}

// inBandExact reports whether s is within the band of served times basis,
// as inBandRat does, exactly.
func (s sighting) inBandExact(served, basis *big.Rat) bool {
	e := new(big.Rat).Mul(served, basis)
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
// a path from an anchor before the split carries past it. The price of a
// row whose quantity may be restated is checked as any other, against a B
// that it took no part in deciding (decide): one that fails, whether on
// another basis than its day's or no price of the instrument, leaves the
// days unpriced all the same. The reason is the last failure's:
// basis_mismatch when its ratio is within 2% of a split of p for q, each
// up to 10 or one of them 1 and the other up to 50, which it names, else
// price_check_failed.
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
		what += fmt.Sprintf(": near %s, as of %s that the store holds no row of, or a ticker that two companies used", formatRatio(p), aSplit(p))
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
			if p == q || gcd(p, q) != 1 || !likely(p, q) {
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
// and there is one. A trade by a row whose quantity may be restated, which
// no stretch settles, is no sighting (restatedPrice): its price may be on
// another basis, as its quantity may, which the closes, once verified,
// settle (restatedCuts).
// It returns "" when they are, else why not, and the refs that show it.
func (f *facts) verify(fund *instrumentPrices, id string, accounts []*account) (string, []string) {
	n := 0
	for _, a := range accounts {
		b := fund.basis[a.ID]
		for _, s := range f.sightingsOf(a, id) {
			served := fund.closeOf(s.session)
			basis, ok := b.at(s.day)
			if served == nil || !ok || b.inWindow(s.session) || a.restatedPrice(s) {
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

// aSplit writes a split of the ratio r with its article, as "a 2-for-1
// split" or "an 8-for-1 split": "an" of a number said with a vowel first,
// which of those up to maxRatio are 8, 11 and 18.
func aSplit(r Ratio) string {
	if slices.Contains([]int64{8, 11, 18}, r.Num) {
		return "an " + splitWords(r) + " split"
	}
	return "a " + splitWords(r) + " split"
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
