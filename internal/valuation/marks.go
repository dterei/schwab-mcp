package valuation

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"slices"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nyse"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// An observation is what a holding of an instrument is priced at, at the
// end of a day (D25): its price, or none and the reasons why; and the
// notes on the price, such as close_provisional.
type observation struct {
	price *Price
	// per is the price of a unit exactly, when the float PerUnit does not
	// hold it: a mark's market value, to the cent, over the quantity it is
	// of; nil when PerUnit is the price.
	per *big.Rat
	// basis is B of D21, by which the quantity as held is multiplied to be
	// on the basis of a close's read: 1 for a mark, which is of the
	// anchor's quantity as held, and for a unit.
	basis          Ratio
	reasons, notes []Reason
}

// cents returns the value in cents of micros millionths of a unit at o's
// price, the quantity multiplied by basis first, and whether it is a number
// that fits.
func (o observation) cents(micros int64, basis Ratio) (int64, bool) {
	if o.per != nil {
		return valueCents(micros, o.per, basis)
	}
	return holdingCents(micros, o.price.PerUnit, basis)
}

// prices are the prices step's result, which marking takes (D25): each
// instrument's observation of each day, by id. The prices step fills them,
// from the input's reads of daily prices and the anchors' market values;
// marking only reads them, through observe, and prices only what an
// account holds, so that a holding of 0 needs no price.
type prices struct {
	ids map[string]*instrumentPrices
	// splits are the splits that each account's days rest on, by account
	// id (AccountSeries.Splits).
	splits map[int64][]Split
	// lacking are, by account id, the instruments, in order, of which a cut
	// says that the store may lack the account's credit of a split
	// (cut.lacked), with those cuts; and rows the account's counted rows
	// that have a day, by account id and then by instrument id
	// (facts.byID), which tell whether a path that holds none of one on a
	// day held some on a day that a credit may be booked on
	// (account.emptyIn).
	lacking map[int64][]lackedCuts
	rows    map[int64]map[string][]*row
}

// lackedCuts are the cuts of the instrument id in an account that say that
// the store may lack the account's credit of a split (cut.lacked).
type lackedCuts struct {
	id   string
	cuts []cut
}

// instrumentPrices are the observations of an instrument.
type instrumentPrices struct {
	// sessions are its observations by session, each of every calendar day
	// whose last session it is: a close of the session, or why it has
	// none.
	sessions map[nytime.Date]observation
	// marks are its observations of the days that an admitted anchor of an
	// account stands for, by account and then by day, which take the place
	// of the session's for that account on those days: a mark, where the
	// session gives no close.
	marks map[int64]map[nytime.Date]observation
	// otherwise is its observation of a day that neither gives: none, and
	// why; or a price that every day takes, of the day's last session, as
	// a money market fund's unit.
	otherwise observation
	// read is, of an instrument that takes closes, its basis read, and
	// closes the closes above 0 of every session that the read served, by
	// session, which the checks of its prices compare with (D26); nil when
	// it has none.
	read   *history.ValPriceRead
	closes map[nytime.Date]float64
	// basis is, of an instrument that takes closes, what the series knows
	// of the basis of its closes in each account, by account id (D21-D26),
	// and cuts are the days that it leaves unpriced in every account
	// (adjustment_unknown).
	basis map[int64]*accountBasis
	cuts  []cut
	// fund is, of a fund that is no money market fund, the closes that it
	// takes once they are verified (D25), which the prices step puts in its
	// place when they are.
	fund *pendingFund
	// notes are the notes of each observation that prices it, such as
	// joined_by_id.
	notes []Reason
	// marked says that an anchor's mark prices it on each day that the
	// anchor stands for, as it does an instrument that takes no close; and
	// halts are the sessions of one that takes closes whose read holds no
	// candle of them, whose days an anchor's mark prices too. The prices
	// step reads them, and marking does not.
	marked bool
	halts  map[nytime.Date]bool
	// worthless is the day from which your decision says that it was worth
	// nothing, "" when none does, and worth its observation of each day
	// from then, which takes the place of every other, its cuts' too: a
	// unit of 0, or none when a mark or a trade says otherwise
	// (worthlessOf).
	worthless nytime.Date
	worth     observation
}

// zeroOn reports whether ip is worth 0 on the day d, by your decision
// that it was worth nothing from that day or before, which nothing
// contradicts, so that what a day holds of it does not matter to its
// value.
func (ip *instrumentPrices) zeroOn(d nytime.Date) bool {
	return ip != nil && ip.worthless != "" && d >= ip.worthless && ip.worth.price != nil
}

// observe returns the observation of a holding of the instrument id in the
// account of the id account at the end of the day c, whose holdings come
// from the anchor from, nil for none: from the day from which your
// decision says that it was worth nothing, a unit of 0, or none when that
// is contradicted (worthlessOf), whatever its basis; else none, when its
// basis (basisOf, check) leaves the day unpriced, with every reason that
// does; else a mark, a close or a unit, a close with the day's B.
func (p *prices) observe(account int64, id string, c calendarDay, from *anchor) observation {
	ip := p.ids[id]
	if ip == nil {
		return observation{reasons: []Reason{{Code: "unpriced", IDs: []string{id}, Text: "nothing prices " + id}}}
	}
	if ip.worthless != "" && c.day >= ip.worthless {
		o := ip.worth
		if o.price != nil {
			price := *o.price
			price.Session = c.session
			o.price, o.notes = &price, slices.Concat(o.notes, ip.notes)
		}
		o.basis = Ratio{1, 1}
		return o
	}
	b := ip.basis[account]
	var cuts []Reason
	for _, k := range ip.cuts {
		if k.holds(c.day, from) && !slices.ContainsFunc(cuts, func(r Reason) bool { return sameReason(r, k.reason) }) {
			cuts = append(cuts, k.reason)
		}
	}
	if b != nil {
		for _, k := range b.cuts {
			if k.holds(c.day, from) && !slices.ContainsFunc(cuts, func(r Reason) bool { return sameReason(r, k.reason) }) {
				cuts = append(cuts, k.reason)
			}
		}
	}
	if len(cuts) > 0 {
		return observation{reasons: cuts}
	}
	o, ok := ip.marks[account][c.day]
	if !ok {
		o, ok = ip.sessions[c.session]
	}
	if !ok {
		o = ip.otherwise
		if o.price != nil && o.price.Session == "" {
			price := *o.price
			price.Session = c.session
			o.price = &price
		}
	}
	if o.price != nil && len(ip.notes) > 0 {
		o.notes = slices.Concat(o.notes, ip.notes)
	}
	o.basis = Ratio{1, 1}
	if o.price != nil && o.price.Source == priceClose {
		basis, ok := b.at(c.day)
		if !ok {
			// No credit leaves B unknown on a day that no cut leaves
			// unpriced, but a B too large for an int64 over an int64.
			return observation{reasons: []Reason{{
				Code: "unpriced", IDs: []string{id}, Text: fmt.Sprintf("the basis of %s's closes, the product of its splits' ratios, does not fit", id),
			}}}
		}
		o.basis = basis
	}
	return o
}

// mark returns the day of a that p places, its holdings priced as pr says
// (D19), and kept in it when keep says so; instruments name them.
//
//   - A day that no anchor gives is missing, with the reasons why.
//   - A day whose every holding an observation prices, and whose value
//     fits, is exact when an anchor stands for it, else rebuilt, with what
//     its holdings rest on: an exact day's window unconfirmed, a rebuilt
//     one's path one_sided, the days its path crosses that api_file alone
//     covers (history_not_established), a holding taken as 0 (dust), the
//     account's start (empty_before_history); and the notes on its prices.
//     Its value is its cash and each holding's value, rounded once.
//   - Any other day is missing, with every reason that leaves a holding
//     unpriced, or what it holds of an instrument of none unknown
//     (restatedIn, emptyIn), and unpriced when its cash and the values of
//     its priced holdings, summed exactly, do not fit in cents; its cash
//     and its holdings as the path gives them, and the part of its value
//     that is known, when that fits: its cash and each holding priced,
//     shown but never a value.
//
// A day that your decision of a's start or end gives is exact and 0, or,
// from an end that does not stand, missing (decidedDay).
//
// A day that is an anchor's own, whose last session is the market date of
// an anchor fetched outside a session, has that anchor's figure beside it,
// exact, rebuilt or missing, whether or not the anchor stands for it
// (schwabOf), and each holding the anchor's market value of the
// instrument.
//
// A holding is valued at its observation's price, exactly, times its
// quantity and Basis, B of D21, rounded once (D35): of a close, the ratios
// of the splits credited after the day that its read holds, over those
// credited on or before it that its read lacks, and of the share events
// after the day whose closes before them are on the basis after them; 1 of
// a mark or a unit, and of a holding not priced. The prices step leaves a
// day whose B is in doubt to no observation (basisOf, check). An exact or
// rebuilt day of a CASH account whose cash is below 0 is noted
// negative_cash.
func (a *account) mark(p place, pr *prices, instruments map[string]history.ValInstrument, keep bool) Day {
	if p.decided != "" {
		return a.decidedDay(p)
	}
	d := Day{Day: p.day, Mark: Missing, Covered: p.covered}
	if p.from == nil {
		d.Reasons = p.reasons
		if p.own != nil {
			d.Schwab = a.schwabOf(p, pr, nil, nil, nil)
		}
		return d
	}
	d.Anchor, d.Path, d.CashCents = p.from.Snapshot, p.path, new(p.held.cash)
	known := []int64{p.held.cash}
	var reasons, notes []Reason
	// valued are the holdings priced, by id, on a day that an anchor stands
	// for, which Schwab's figure beside it takes.
	var valued map[string]Holding
	if p.path == pathAt {
		valued = map[string]Holding{}
	}
	for _, id := range slices.Sorted(maps.Keys(p.held.micros)) {
		h := Holding{ID: id, Micros: p.held.micros[id], Basis: Ratio{1, 1}}
		if v, ok := instruments[id]; ok {
			h.Symbol, h.Kind = v.Symbol, v.Kind
		}
		if p.own != nil {
			h.SchwabCents = p.own.marketValue(id)
		}
		o := pr.observe(a.ID, id, p.calendarDay, p.from)
		if o.price != nil {
			if cents, ok := o.cents(h.Micros, o.basis); ok {
				h.Price, h.Cents, h.Basis = o.price, new(cents), o.basis
				known = append(known, cents)
				notes = append(notes, o.notes...)
				if valued != nil {
					valued[id] = h
				}
			} else {
				// The text names no quantity, which may differ from day to
				// day, so that the days' issue says it once (issueText).
				reasons = append(reasons, Reason{Code: "unpriced", IDs: []string{id}, Text: fmt.Sprintf("the value of the account's holding of %s does not fit in cents", id)})
			}
		} else {
			reasons = append(reasons, o.reasons...)
		}
		if keep {
			d.Holdings = append(d.Holdings, h)
		}
	}
	reasons = append(reasons, a.restatedIn(p, pr)...)
	reasons = append(reasons, a.emptyIn(p, pr)...)
	value, fits := sumCents(known)
	if !fits {
		reasons = append(reasons, Reason{Code: "unpriced", Text: "the value of the day, its cash and the values of its holdings, does not fit"})
	}
	switch {
	case len(reasons) > 0:
		d.Reasons = reasons
		if fits {
			d.KnownCents = new(value)
		}
	default:
		d.Mark = Rebuilt
		if p.path == pathAt {
			d.Mark = Exact
		}
		d.Cents, d.Notes = new(value), slices.Concat(p.notes, notes)
		if a.Type == "CASH" && p.held.cash < 0 {
			d.Notes = append(d.Notes, Reason{
				Code: "negative_cash", Text: "the account is a CASH account, and its cash at the end of the day is below 0, which Schwab is not known to allow",
			})
		}
	}
	if p.own != nil {
		d.Schwab = a.schwabOf(p, pr, d.Cents, known, valued)
	}
	return d
}

// restatedIn returns the reasons quantity_basis_unknown of a's rows whose
// quantity may be restated, which neither a stretch nor their own price
// settles, checked against a close (restatedCuts) or a money market fund's
// unit, or a stretch alone, of any other instrument that takes no close
// (restatedUnchecked), that enter the day p by its path and move an
// instrument that the day holds none of, as pr says: what the day holds of
// it is not known, though the path holds none (D23), as a sale of every
// share that a later split restates, twice as many at half the price,
// leaves a path that holds half of them before it. Of an instrument that
// the day holds, the prices step leaves the holding unpriced for the same
// reason (observe). Of one worth 0 on the day by your decision (zeroOn),
// what the day holds of it does not matter.
func (a *account) restatedIn(p place, pr *prices) []Reason {
	var out []Reason
	for _, d := range a.restated {
		for _, id := range d.r.exact {
			ip := pr.ids[id]
			if p.held.micros[id] != 0 || ip == nil || ip.basis[a.ID] == nil || ip.zeroOn(p.day) {
				continue
			}
			for _, k := range ip.basis[a.ID].cuts {
				if k.row == d.r && k.holds(p.day, p.from) && !slices.ContainsFunc(out, func(r Reason) bool { return sameReason(r, k.reason) }) {
					out = append(out, k.reason)
				}
			}
		}
	}
	return out
}

// emptyIn returns the reasons of the cuts that leave in doubt that a held
// none of an instrument on the day p, though its path holds none of it
// (cut.heldNone), by the account's counted rows of it. A path forward from
// an anchor that lacks the account's credit of a split, which the store
// lacks too, holds the old quantity, which a sale of as many of the new
// shares takes to 0 while the account still held the rest. A path that
// holds none of the instrument on p's day holds none as the account did
// when no row of it is booked between the credit and the day, since it
// then holds what the account held, or that times the split's ratio, which
// is 0 only when that is. Of an instrument that the day holds, the prices
// step leaves the holding unpriced for the same reasons (observe); of one
// worth 0 on the day by your decision (zeroOn), what the day holds of it
// does not matter.
func (a *account) emptyIn(p place, pr *prices) []Reason {
	var out []Reason
	for _, l := range pr.lacking[a.ID] {
		if p.held.micros[l.id] != 0 || pr.ids[l.id].zeroOn(p.day) {
			continue
		}
		for _, k := range l.cuts {
			if k.heldNone(p.day, p.from, pr.rows[a.ID][l.id]) && !slices.ContainsFunc(out, func(r Reason) bool { return sameReason(r, k.reason) }) {
				out = append(out, k.reason)
			}
		}
	}
	return out
}

// cutsOf returns the cuts of ip in the account of the id account: those of
// every account, and the account's own.
func (ip *instrumentPrices) cutsOf(account int64) []cut {
	if b := ip.basis[account]; b != nil {
		return slices.Concat(ip.cuts, b.cuts)
	}
	return ip.cuts
}

// addCut adds k to the cuts of ip in the account of the id account, giving
// ip a basis of it when it has none.
func (ip *instrumentPrices) addCut(account int64, k cut) {
	if ip.basis == nil {
		ip.basis = map[int64]*accountBasis{}
	}
	if ip.basis[account] == nil {
		ip.basis[account] = &accountBasis{}
	}
	ip.basis[account].cuts = append(ip.basis[account].cuts, k)
}

// schwabOf returns Schwab's figure of the day p, the anchor p.own's own
// day, priced as pr says, beside ours, the day's value, nil when it is
// missing; and, when the anchor stands for the day (at), what that
// difference is made of (§8.3 of the design): day are the day's cash and
// the values of its holdings, which sum to ours, and valued those
// holdings by id.
//
// What the anchor held of each instrument is valued at the day's
// observation of it, as the day's holding of it is, its quantity times the
// day's B, since both are of the day, rounded once, which is the holding's
// value when the day holds as much; when no observation of
// the day prices it, as of one that the rows in the window sold off and
// that no close prices, at its mark, its market value, which adds 0 to the
// closes against Schwab's marks and leaves the sale to the window. The
// anchor's quantity of an instrument that the day prices by its mark is
// worth its market value exactly (markOf), so that it adds 0 as well. An
// instrument whose positions net to 0 is worth 0, less its market values;
// and the anchor's cash less its liquidation value less its positions'
// market values is the rest, so that the parts sum to the closes against
// Schwab's marks. The window's rows are the place's (windows): those that
// enter what the account held at the end of the day by the anchor's path
// (row.enters), which the day's holdings and cash take and the anchor's do
// not, or the anchor's take and the day's do not.
func (a *account) schwabOf(p place, pr *prices, ours *int64, day []int64, valued map[string]Holding) *Schwab {
	x := p.own
	s := &Schwab{Snapshot: x.Snapshot, FetchedAt: x.FetchedAt}
	if v := x.snap.LiquidationCents; v != nil {
		s.LiquidationCents = new(*v)
	}
	if v := x.nextInitial; v != nil {
		s.NextInitialCents = new(*v)
	}
	if p.path != pathAt || ours == nil || s.LiquidationCents == nil {
		return s
	}
	lv := *s.LiquidationCents
	anchor := []int64{x.held.cash}
	var parts []SchwabPrice
	// values are the positions' market values, each to the cent, which an
	// admitted anchor has, of every position.
	var values []int64
	ids := make([]string, 0, len(x.snap.Positions))
	for _, v := range x.snap.Positions {
		ids = append(ids, v.Instrument)
	}
	slices.Sort(ids)
	for _, id := range slices.Compact(ids) {
		part := SchwabPrice{ID: id, Micros: x.held.micros[id], Basis: Ratio{1, 1}, SchwabCents: *x.marketValue(id)}
		values = append(values, part.SchwabCents)
		if part.Micros != 0 {
			h, ok := valued[id]
			if !ok || h.Micros != part.Micros {
				h, ok = Holding{}, false
				if o := pr.observe(a.ID, id, p.calendarDay, p.from); o.price != nil {
					if cents, fits := o.cents(part.Micros, o.basis); fits {
						h, ok = Holding{Basis: o.basis, Price: o.price, Cents: new(cents)}, true
					}
				}
			}
			part.Cents = part.SchwabCents
			if ok {
				part.Price, part.Basis, part.Cents = h.Price, h.Basis, *h.Cents
			}
			anchor = append(anchor, part.Cents)
		}
		parts = append(parts, part)
	}
	var refs []string
	for _, r := range p.window {
		refs = append(refs, r.Ref)
	}
	diff, ok := netCents([]int64{*ours}, []int64{lv})
	price, okPrice := netCents(anchor, []int64{lv})
	cash, okCash := netCents(append([]int64{x.held.cash}, values...), []int64{lv})
	window, okWindow := netCents(day, anchor)
	if ok && okPrice && okCash && okWindow {
		s.DiffCents, s.PriceCents, s.WindowCents = new(diff), price, window
		s.Prices, s.CashCents, s.WindowRefs = parts, cash, refs
	}
	return s
}

// initialAfter returns the initial liquidation value of a's snapshot fetched
// next after the anchor x, when it was fetched before the session after x's
// market date opened; nil when there is none, or Schwab sent none.
func (a *account) initialAfter(x *anchor) *int64 {
	i := slices.Index(a.anchors, x)
	j := slices.IndexFunc(a.anchors[i+1:], func(y *anchor) bool { return y.FetchedAt.After(x.FetchedAt) })
	if j < 0 || a.anchors[i+1+j].snap.InitialCents == nil {
		return nil
	}
	y := a.anchors[i+1+j]
	// No run of days without a session since 2000 is longer than six.
	for n := 1; n <= 7; n++ {
		s, ok, err := nyse.On(mustAddDays(x.MarketDate, n))
		switch {
		case err != nil:
			return nil
		case ok && !y.FetchedAt.Before(s.Open):
			return nil
		case ok:
			return new(*y.snap.InitialCents)
		}
	}
	return nil
}

// marketValue returns the cents of x's positions of the instrument id,
// each its market value rounded to the cent; nil when x holds none.
func (x *anchor) marketValue(id string) *int64 {
	var sum int64
	held := false
	for _, v := range x.snap.Positions {
		if v.Instrument != id || v.MarketValue == nil {
			continue
		}
		if c, ok := dollarCents(*v.MarketValue); ok {
			sum, held = sum+c, true
		}
	}
	if !held {
		return nil
	}
	return new(sum)
}

// Compute works out the series of in that o asks for, of the set of in's
// accounts, which the query that read it selected: every calendar day from
// From to To of each account, each with where its holdings come from,
// their prices, its mark, and, on an anchor's own day, whether or not the
// anchor stands for it, Schwab's figure beside it; the set's total of each
// day and its flows; the stretches between each account's anchors; and
// the issues, the reasons of the missing days grouped by cause. To is at
// most the last day that has ended at o.Now, and From, when not given, the
// first day that a path reaches. It is a pure function of in and o: the
// same input gives the same series.
func Compute(in *history.ValuationInput, o Options) (*Series, error) {
	s, _, err := compute(in, o, nil)
	return s, err
}

// errStopped is what compute returns when the done of its options closes
// before it ends.
var errStopped = errors.New("valuation: stopped before the series was worked out")

// ComputeContext is Compute, which stops once ctx ends, between one day of
// an account and the next, in each of its steps that go through the days,
// and between its steps, and then returns ctx's error and no series: so
// that a caller whose time is up stops the work, rather than leave it
// running on its own.
func ComputeContext(ctx context.Context, in *history.ValuationInput, o Options) (*Series, error) {
	o.done = ctx.Done()
	s, _, err := compute(in, o, nil)
	if errors.Is(err, errStopped) {
		return nil, ctx.Err()
	}
	return s, err
}

// compute works out the series of in that o asks for, as Compute does, each
// holding priced as pr says, or, when pr is nil, by the prices step, and
// returns it with the accounts that it works it out of. An account's days
// are placed, every one, before any is marked, so that the prices step can
// find the days that each anchor stands for, the windows of those days can
// be found in one pass (windows), and a check of a whole path can come
// between.
func compute(in *history.ValuationInput, o Options, pr *prices) (*Series, []*account, error) {
	if o.Now.IsZero() {
		return nil, nil, errors.New("valuation: Options.Now is not set")
	}
	for _, d := range []nytime.Date{o.From, o.To} {
		if _, ok := addDays(d, 0); d != "" && !ok {
			return nil, nil, fmt.Errorf("valuation: %q is not a date", d)
		}
	}
	accounts, err := accountsOf(in)
	if err != nil {
		return nil, nil, err
	}
	to := LastEnded(o.Now)
	if o.To != "" {
		to = min(o.To, to)
	}
	from := o.From
	if from == "" {
		from = firstReached(accounts, to)
	}
	if from > to {
		return nil, nil, fmt.Errorf("valuation: the series would start on %s, after its last day, %s", from, to)
	}
	days, err := calendar(from, to)
	if err != nil {
		return nil, nil, err
	}
	keep := map[nytime.Date]bool{}
	for _, d := range o.Holdings {
		keep[d] = true
	}
	places := make([][]place, len(accounts))
	for i, a := range accounts {
		places[i] = make([]place, len(days))
		for j, c := range days {
			if o.stopped() {
				return nil, nil, errStopped
			}
			places[i][j] = a.place(c)
		}
		a.check(places[i], in.Instruments)
		a.windows(places[i])
	}
	// The day before each account's end, and the day itself, are placed as
	// the paths give them, whatever the decision says, and priced with the
	// series' days, which need not hold them (endOf).
	ends := make([][]place, len(accounts))
	priced, placed := days, places
	for i, a := range accounts {
		if a.End != "" && a.End <= to {
			ends[i] = a.endPlaces(in.Instruments)
		}
	}
	if slices.ContainsFunc(ends, func(ps []place) bool { return ps != nil }) {
		priced, placed = slices.Clone(days), make([][]place, len(accounts))
		for i := range accounts {
			placed[i] = slices.Concat(places[i], ends[i])
			for _, p := range ends[i] {
				priced = append(priced, p.calendarDay)
			}
		}
		slices.SortFunc(priced, func(x, y calendarDay) int { return cmp.Compare(x.day, y.day) })
		priced = slices.Compact(priced)
	}
	if o.stopped() {
		return nil, nil, errStopped
	}
	if pr == nil {
		pr = pricesOf(in, priced, accounts, placed)
	}
	for i, a := range accounts {
		if ends[i] != nil {
			a.endOf(ends[i], pr, in.Instruments)
		}
	}
	s := &Series{Version: Version, From: from, To: to, Benchmark: benchmarkOf(in.Benchmark)}
	for i, a := range accounts {
		as := AccountSeries{AccountID: a.ID, Label: a.Label, Type: a.Type, Splits: pr.splits[a.ID], Days: make([]Day, 0, len(days))}
		// A zero anchor is listed among the snapshots by when it was
		// fetched, as it were.
		listed := a.start == nil
		for _, x := range a.anchors {
			if !listed && !x.FetchedAt.Before(a.start.FetchedAt) {
				as.Anchors, listed = append(as.Anchors, a.start.Anchor), true
			}
			as.Anchors = append(as.Anchors, x.Anchor)
		}
		if !listed {
			as.Anchors = append(as.Anchors, a.start.Anchor)
		}
		for _, p := range places[i] {
			if o.stopped() {
				return nil, nil, errStopped
			}
			as.Days = append(as.Days, a.mark(p, pr, in.Instruments, keep[p.day]))
		}
		as.Flows = flowsOf(in.Flows, from, to, func(f history.CashFlow) bool { return f.AccountID == a.ID })
		as.valued, as.weak = a.flowValues(as.Flows, places[i], ends[i], pr), a.carriers.weak.within(from, to)
		s.Accounts = append(s.Accounts, as)
		s.Stretches = append(s.Stretches, a.stretches...)
	}
	s.Total = totalOf(s.Accounts, days)
	s.TotalFlows = flowsOf(in.Flows, from, to, func(f history.CashFlow) bool { return !f.Internal })
	s.FlowWarnings = warningsOf(in.Flows, from, to)
	if o.grouping != nil {
		o.grouping()
	}
	if s.Issues, _, err = issuesOf(s, o); err != nil {
		return nil, nil, err
	}
	return s, accounts, nil
}
