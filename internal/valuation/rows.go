package valuation

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// holdings are what an account holds, or what rows move: cash, in cents,
// and each instrument, in millionths, by id. An instrument of 0 is not
// kept, so that two equal holdings hold the same ids.
type holdings struct {
	cash   int64
	micros map[string]int64
}

// addMicros adds m millionths of the instrument id.
func (h *holdings) addMicros(id string, m int64) {
	if m == 0 {
		return
	}
	if h.micros == nil {
		h.micros = map[string]int64{}
	}
	if v := h.micros[id] + m; v != 0 {
		h.micros[id] = v
	} else {
		delete(h.micros, id)
	}
}

// add adds sign times o, sign being 1 or -1.
func (h *holdings) add(o holdings, sign int64) {
	h.cash += sign * o.cash
	for id, m := range o.micros {
		h.addMicros(id, sign*m)
	}
}

// clone returns a copy of h.
func (h holdings) clone() holdings {
	return holdings{cash: h.cash, micros: maps.Clone(h.micros)}
}

// equal reports whether h and o hold the same.
func (h holdings) equal(o holdings) bool {
	return h.cash == o.cash && maps.Equal(h.micros, o.micros)
}

// A row is a row of an account as the engine applies it (D11): it moves
// cash by its amount and each instrument by its moves, whatever its
// category, never by its legs' cash.
type row struct {
	*history.ValRow
	// moved is what it moved that the store read exactly: its amount, and
	// each instrument it moved by a known quantity, summed by id.
	moved holdings
	// exact are the instruments it moved by a known quantity, in order, one
	// of 0 among them: History writes four places, so that its 0.0000 may
	// be a quantity under 50 millionths.
	exact []string
	// cashUnknown says that its amount is not known, and idsUnknown are
	// the instruments it moved by a quantity not known, in order.
	cashUnknown bool
	idsUnknown  []string
	// undated says that it has no day, so that nothing places it.
	undated bool
	// endUnsettled says that it is a History row that ends an option whose
	// sign nothing settles, which keeps the sign that History wrote
	// (settleEnds); a settled one moves the option by the settled sign.
	endUnsettled bool
	// at is when, by the posting rule, it was posted: a snapshot fetched
	// at or after at holds it (postedBy). from and to bound its posting
	// window, which is empty for a row with a time: a fetch in [from, to)
	// places it by assumption.
	at, from, to time.Time
	// index is its place among its account's counted rows, in order.
	index int
}

// newRow returns x as the engine applies it.
func newRow(x *history.ValRow) (*row, error) {
	r := &row{ValRow: x}
	if x.AmountCents != nil {
		r.moved.cash = *x.AmountCents
	} else {
		r.cashUnknown = true
	}
	for _, m := range x.Moves {
		if m.Micros == nil {
			if !slices.Contains(r.idsUnknown, m.Instrument) {
				r.idsUnknown = append(r.idsUnknown, m.Instrument)
			}
			continue
		}
		r.moved.addMicros(m.Instrument, *m.Micros)
		if !slices.Contains(r.exact, m.Instrument) {
			r.exact = append(r.exact, m.Instrument)
		}
	}
	if !x.Time.IsZero() {
		r.at, r.from, r.to = x.Time, x.Time, x.Time
		r.undated = x.Day == ""
		return r, nil
	}
	posted := x.PostedDay
	if posted == "" {
		posted = x.Day
	}
	if posted == "" || x.Day == "" {
		r.undated = true
		return r, nil
	}
	var err error
	if r.at, err = clock(posted, 16); err != nil {
		return nil, fmt.Errorf("row %s: %w", x.Ref, err)
	}
	if r.to, err = clock(posted, 24); err != nil {
		return nil, fmt.Errorf("row %s: %w", x.Ref, err)
	}
	evening := x.Day
	hour := 16
	if x.Day >= posted {
		evening, hour = posted, 0
	}
	if r.from, err = clock(evening, hour); err != nil {
		return nil, fmt.Errorf("row %s: %w", x.Ref, err)
	}
	return r, nil
}

// unknown reports whether the store could not read all that r moved, or
// when.
func (r *row) unknown() bool {
	return r.cashUnknown || len(r.idsUnknown) > 0 || r.undated
}

// postedBy reports whether r was posted at or before t, the instant a
// snapshot was fetched, by the posting rule (D13 of the design, as its R4
// revises it), and whether that rests on an assumption.
//
//   - A row of the API with a time was posted at that time.
//   - Any other row was posted on its posted date: a file row's posted
//     date, else its day. Of a fetch on that date it was posted before
//     when the fetch was at or after 16:00 New York, the scheduled evening
//     snapshot, and after when it was earlier; of a fetch on an earlier
//     date it was posted after, and on a later date before.
//   - Its posting window, the instants it may have been posted at, is its
//     posted date; for a History row "as of" an earlier day, it starts at
//     16:00 New York on that day, since History dates what was posted in
//     an evening, such as month-end interest, on the next business day.
//     Of a fetch inside the window the rule assumes; outside it, it is
//     certain.
//
// An undated row is posted at no time that the store knows.
func (r *row) postedBy(t time.Time) (before, assumed bool) {
	if r.undated {
		return false, false
	}
	return !t.Before(r.at), !t.Before(r.from) && t.Before(r.to)
}

// postedBefore reports whether x, an anchor of r's account, holds r: of a
// snapshot, whether r was posted at or before its fetch (postedBy), and
// whether that rests on an assumption; of a zero anchor (startOf), whether
// r was booked before the day that the account started, whenever it was
// posted, which rests on none: the account held nothing at the start of
// that day, so that what it held at the end of a day from it is what the
// rows booked from it moved. An undated row is held by no anchor.
func (r *row) postedBefore(x *anchor) (before, assumed bool) {
	if x.Kind == KindStart {
		return !r.undated && r.Day < x.start, false
	}
	return r.postedBy(x.FetchedAt)
}

// between returns 1 when y holds r and x does not (postedBefore), as when
// r was posted after x's fetch and at or before y's; -1 when x holds it
// and y does not, as when the fetches are the other way round, or when y
// is a zero anchor and x a snapshot fetched before it that holds a row
// booked from the start; and 0 when both hold it or neither does. What the
// rows do not explain of the stretch from x to y, Δ, y's opening holdings
// less x's, rests on the rows of which it is not 0, as each anchor's
// opening holdings leave out what the rows that it holds moved.
func (r *row) between(x, y *anchor) int64 {
	byX, _ := r.postedBefore(x)
	byY, _ := r.postedBefore(y)
	switch {
	case byY && !byX:
		return 1
	case byX && !byY:
		return -1
	}
	return 0
}

// enters reports whether r enters what an account held at the end of d by
// the path of x, an anchor of it (D16, DC 6.4's affected-days rule): when
// x holds it (postedBefore) and it was booked after d, which the path
// undoes, or x does not hold it and it was booked on or before d, which
// the path adds. An undated row may be either, so it enters every day's.
func (r *row) enters(x *anchor, d nytime.Date) bool {
	if r.undated {
		return true
	}
	before, _ := r.postedBefore(x)
	return before && r.Day > d || !before && r.Day <= d
}

// mayEnter reports whether r may enter what an account held at the end of
// d by the path of x, an anchor of it: when it enters it (enters), or when
// x was fetched inside r's posting window, so that r may have been posted
// on either side of the fetch, and enter it either way.
func (r *row) mayEnter(x *anchor, d nytime.Date) bool {
	_, assumed := r.postedBefore(x)
	return assumed || r.enters(x, d)
}

// clock returns the instant hour o'clock in New York on d; at hour 24, the
// next day's midnight.
func clock(d nytime.Date, hour int) (time.Time, error) {
	day, err := time.Parse(time.DateOnly, string(d))
	if err != nil {
		return time.Time{}, fmt.Errorf("%q is not a date", d)
	}
	y, m, dd := day.Date()
	return time.Date(y, m, dd, hour, 0, 0, 0, nytime.NewYork()), nil
}

// compareRows orders rows by day, then by when they were posted, as far as
// the store knows: an API row's time, else its posted date.
func compareRows(a, b *row) int {
	return cmp.Or(cmp.Compare(a.Day, b.Day), a.at.Compare(b.at))
}

// steps are a prefix sum by day: the days on which it changes, in order,
// and its value from each.
type steps struct {
	days []nytime.Date
	sums []int64
}

// add adds v on d, a day on or after every day added before.
func (s *steps) add(d nytime.Date, v int64) {
	if n := len(s.days); n > 0 && s.days[n-1] == d {
		s.sums[n-1] += v
		return
	}
	last := int64(0)
	if n := len(s.sums); n > 0 {
		last = s.sums[n-1]
	}
	s.days, s.sums = append(s.days, d), append(s.sums, last+v)
}

// at returns the sum at the end of d.
func (s steps) at(d nytime.Date) int64 {
	i, found := slices.BinarySearch(s.days, d)
	if found {
		return s.sums[i]
	}
	if i == 0 {
		return 0
	}
	return s.sums[i-1]
}

// sums are L of D13: what an account's counted rows of each day up to a
// day moved, of what the store read exactly, as prefix sums of cash and of
// each instrument.
type sums struct {
	cash steps
	ids  map[string]*steps
}

// sumsOf returns the prefix sums of rows, which are in order.
func sumsOf(rows []*row) sums {
	s := sums{ids: map[string]*steps{}}
	for _, r := range rows {
		s.cash.add(r.Day, r.moved.cash)
		for _, id := range slices.Sorted(maps.Keys(r.moved.micros)) {
			if s.ids[id] == nil {
				s.ids[id] = &steps{}
			}
			s.ids[id].add(r.Day, r.moved.micros[id])
		}
	}
	return s
}

// at returns L(d): what the rows of every day up to d moved.
func (s sums) at(d nytime.Date) holdings {
	h := holdings{cash: s.cash.at(d)}
	for id, st := range s.ids {
		h.addMicros(id, st.at(d))
	}
	return h
}

// An account is what the engine works out of one account of the input.
type account struct {
	history.ValAccount
	// rows are its counted rows that have a day, in order (compareRows);
	// byPosting are the same by when they were posted (row.at).
	rows, byPosting []*row
	// uncounted are its rows that do not count and move cash or shares, in
	// order.
	uncounted []*row
	// unknown are its counted rows that moved what the store could not read
	// exactly, or that have no day: the sums and the opening holdings
	// leave out what is unknown of them, and an undated one is in no other
	// list.
	unknown []*row
	// sums are L, of rows.
	sums sums
	// history are its counted rows from History files that have a day, by
	// each instrument they moved by a known quantity, in order: each of
	// them may be 50 millionths from what it moved.
	history map[string][]*row
	// anchors are its snapshots, admitted or refused, by when they were
	// fetched; chain its admitted anchors of distinct instants, in order,
	// of two of one instant, which hold the same (A5), the first; and
	// stretches the stretches between them, the kth from chain[k] to
	// chain[k+1].
	anchors   []*anchor
	chain     []*anchor
	stretches []Stretch
	// carriers are what covers its days.
	carriers carriers
	// doubts are the doubts of its rows (D27), uncounted and counted, by
	// row; and restated those of its counted rows whose quantity may be
	// restated, which the prices step settles when no stretch does
	// (doubtsOf). An anchor's doubts of the rows it places by assumption
	// are the anchor's.
	doubts, restated []*doubt
	// start is the zero anchor of your decision that it started on its
	// Start, admitted or refused, nil when no decision says so (startOf);
	// one admitted is in chain too, though not in anchors. unended are why
	// its End, your decision of when it ended, does not stand, none when
	// it does or the series holds none of its days from it (endOf); ends
	// the day before the End, its eve, and the End itself, as the paths
	// give them whatever the decision says, priced; endRest the index in
	// ends of the one that the end rests on, -1 when it does not stand;
	// and endNotes what the days from it rest on when it does.
	start    *anchor
	unended  []Reason
	ends     []Day
	endRest  int
	endNotes []Reason
	// none is the reason no_anchor of its days, once noAnchor has worked
	// it out.
	none *Reason
}

// accountsOf returns the accounts of in, in its order: each with its rows,
// the signs of its History rows that end an option settled (D29), their
// sums, its anchors with their opening holdings, its stretches, and its
// doubts, settled by its stretches where they can be (D27).
func accountsOf(in *history.ValuationInput) ([]*account, error) {
	var out []*account
	byID := map[int64]*account{}
	for _, v := range in.Accounts {
		a := &account{ValAccount: v, history: map[string][]*row{}, carriers: carriersOf(in.Coverage, v.ID)}
		out = append(out, a)
		byID[v.ID] = a
	}
	of := func(x *history.ValRow) (*account, *row, error) {
		a := byID[x.AccountID]
		if a == nil {
			return nil, nil, fmt.Errorf("row %s is of account %d, which the input does not hold", x.Ref, x.AccountID)
		}
		r, err := newRow(x)
		return a, r, err
	}
	for i := range in.Rows {
		a, r, err := of(&in.Rows[i])
		if err != nil {
			return nil, err
		}
		if r.unknown() {
			a.unknown = append(a.unknown, r)
		}
		if !r.undated {
			a.rows = append(a.rows, r)
		}
	}
	for i := range in.Uncounted {
		a, r, err := of(&in.Uncounted[i])
		if err != nil {
			return nil, err
		}
		a.uncounted = append(a.uncounted, r)
	}
	for _, a := range out {
		slices.SortStableFunc(a.rows, compareRows)
		slices.SortStableFunc(a.uncounted, compareRows)
		for i, r := range a.rows {
			r.index = i
			if r.Source == "file" {
				for _, id := range r.exact {
					a.history[id] = append(a.history[id], r)
				}
			}
		}
		a.byPosting = slices.SortedStableFunc(slices.Values(a.rows), func(x, y *row) int { return x.at.Compare(y.at) })
	}
	for i := range in.Snapshots {
		v := &in.Snapshots[i]
		a := byID[v.AccountID]
		if a == nil {
			return nil, fmt.Errorf("snapshot %s is of account %d, which the input does not hold", v.Ref, v.AccountID)
		}
		a.anchors = append(a.anchors, admit(v))
	}
	for _, a := range out {
		slices.SortStableFunc(a.anchors, func(x, y *anchor) int { return x.FetchedAt.Compare(y.FetchedAt) })
		conflicts(a.anchors)
		a.settleEnds(in.Instruments)
		a.sums = sumsOf(a.rows)
		a.open()
		for _, x := range a.anchors {
			if x.Admitted && (len(a.chain) == 0 || x.FetchedAt.After(a.chain[len(a.chain)-1].FetchedAt)) {
				a.chain = append(a.chain, x)
				x.nextInitial = a.initialAfter(x)
			}
		}
		if a.Start != "" {
			z, err := a.startOf()
			if err != nil {
				return nil, err
			}
			a.start = z
			if z.Admitted {
				i, _ := slices.BinarySearchFunc(a.chain, z.FetchedAt, func(x *anchor, t time.Time) int { return x.FetchedAt.Compare(t) })
				a.chain = slices.Insert(a.chain, i, z)
				a.carriers = a.carriers.decided(a.Start)
			}
		}
		if _, err := clock(a.End, 0); a.End != "" && err != nil {
			return nil, fmt.Errorf("account %d's end: %w", a.ID, err)
		}
		a.stretches = a.stretchesOf()
		a.doubtsOf()
		a.prevSessions()
	}
	return out, nil
}

// postedIn returns a's counted rows posted between x and y, anchors of it,
// in order of posting: those that one of them holds and the other does
// not (row.between). Of two snapshots they are the rows posted after
// the earlier's fetch and at or before the later's. Of a zero anchor and a
// snapshot they are the rows booked from the start that the snapshot
// holds, and those booked before the start that it does not, which moved
// nothing, or the zero anchor would be refused (startOf).
func (a *account) postedIn(x, y *anchor) []*row {
	if x.Kind == KindStart || y.Kind == KindStart {
		return slices.DeleteFunc(slices.Clone(a.byPosting), func(r *row) bool { return r.between(x, y) == 0 })
	}
	from, to := x.FetchedAt, y.FetchedAt
	if to.Before(from) {
		from, to = to, from
	}
	// after finds the first row posted after t.
	after := func(r *row, t time.Time) int {
		if r.at.After(t) {
			return 1
		}
		return -1
	}
	i, _ := slices.BinarySearchFunc(a.byPosting, from, after)
	j, _ := slices.BinarySearchFunc(a.byPosting, to, after)
	return a.byPosting[i:j]
}
