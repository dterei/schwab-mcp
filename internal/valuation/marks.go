package valuation

import (
	"errors"
	"fmt"
	"maps"
	"math/big"
	"slices"

	"github.com/dterei/schwab-mcp/internal/history"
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
	per            *big.Rat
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
	// unhandled is, when the instrument has a split or a share event, the
	// first day whose holding of it an observation may price, and
	// unhandledWhy the reason basis_unhandled of each day before it, whose
	// quantities may be on another basis than its closes: the day of its
	// last event; or everyDay, no day, when its basis read may not yet hold
	// an event whose row moved its shares; "" when it has none.
	unhandled    nytime.Date
	unhandledWhy Reason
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
}

// observe returns the observation of a holding of the instrument id in the
// account of the id account at the end of the day c.
func (p *prices) observe(account int64, id string, c calendarDay) observation {
	ip := p.ids[id]
	if ip == nil {
		return observation{reasons: []Reason{{Code: "unpriced", IDs: []string{id}, Text: "nothing prices " + id}}}
	}
	if c.day < ip.unhandled {
		return observation{reasons: []Reason{ip.unhandledWhy}}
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
//     unpriced, and unpriced when its cash and the values of its priced
//     holdings, summed exactly, do not fit in cents; its cash and its
//     holdings as the path gives them, and the part of its value that is
//     known, when that fits: its cash and each holding priced, shown but
//     never a value.
//
// A holding is valued at its observation's price, exactly, times its
// quantity and Basis, B of D21, rounded once (D35): B is 1 until the basis
// of splits is worked out, and the prices step leaves a day that it may not
// be 1 on to no observation (basis_unhandled): each day before an
// instrument's last split or share event, and each day of it while its
// basis read may not yet hold a split or a share event that moved it.
func (a *account) mark(p place, pr *prices, instruments map[string]history.ValInstrument, keep bool) Day {
	d := Day{Day: p.day, Mark: Missing, Covered: p.covered}
	if p.from == nil {
		d.Reasons = p.reasons
		return d
	}
	d.Anchor, d.Path, d.CashCents = p.from.Snapshot, p.path, new(p.held.cash)
	known := []int64{p.held.cash}
	var reasons, notes []Reason
	for _, id := range slices.Sorted(maps.Keys(p.held.micros)) {
		h := Holding{ID: id, Micros: p.held.micros[id], Basis: Ratio{1, 1}}
		if v, ok := instruments[id]; ok {
			h.Symbol, h.Kind = v.Symbol, v.Kind
		}
		if p.path == pathAt {
			h.SchwabCents = p.from.marketValue(id)
		}
		o := pr.observe(a.ID, id, p.calendarDay)
		if o.price != nil {
			if cents, ok := o.cents(h.Micros, h.Basis); ok {
				h.Price, h.Cents = o.price, new(cents)
				known = append(known, cents)
				notes = append(notes, o.notes...)
			} else {
				reasons = append(reasons, Reason{Code: "unpriced", IDs: []string{id}, Text: fmt.Sprintf("the value of %s %s does not fit", formatMicros(h.Micros), id)})
			}
		} else {
			reasons = append(reasons, o.reasons...)
		}
		if keep {
			d.Holdings = append(d.Holdings, h)
		}
	}
	value, fits := sumCents(known)
	if !fits {
		reasons = append(reasons, Reason{Code: "unpriced", Text: "the value of the day, its cash and the values of its holdings, does not fit"})
	}
	if len(reasons) > 0 {
		d.Reasons = reasons
		if fits {
			d.KnownCents = new(value)
		}
		return d
	}
	d.Mark = Rebuilt
	if p.path == pathAt {
		d.Mark = Exact
	}
	d.Cents, d.Notes = new(value), slices.Concat(p.notes, notes)
	return d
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

// Compute works out the series of in that o asks for: every calendar day
// from From to To of each account, each with where its holdings come from,
// their prices and its mark, and the stretches between each account's
// anchors. To is at most the last day that has ended at o.Now, and From,
// when not given, the first day that a path reaches. The series' total and
// its issues, and Schwab's figures beside an exact day, are still to come:
// Total, Issues and each Day's Schwab are nil.
func Compute(in *history.ValuationInput, o Options) (*Series, error) {
	return compute(in, o, nil)
}

// compute works out the series of in that o asks for, as Compute does, each
// holding priced as pr says, or, when pr is nil, by the prices step. An
// account's days are placed, every one, before any is marked, so that the
// prices step can find the days that each anchor stands for, and a check
// of a whole path can come between.
func compute(in *history.ValuationInput, o Options, pr *prices) (*Series, error) {
	if o.Now.IsZero() {
		return nil, errors.New("valuation: Options.Now is not set")
	}
	for _, d := range []nytime.Date{o.From, o.To} {
		if _, ok := addDays(d, 0); d != "" && !ok {
			return nil, fmt.Errorf("valuation: %q is not a date", d)
		}
	}
	accounts, err := accountsOf(in)
	if err != nil {
		return nil, err
	}
	to := lastEnded(o.Now)
	if o.To != "" {
		to = min(o.To, to)
	}
	from := o.From
	if from == "" {
		from = firstReached(accounts, to)
	}
	if from > to {
		return nil, fmt.Errorf("valuation: the series would start on %s, after its last day, %s", from, to)
	}
	days, err := calendar(from, to)
	if err != nil {
		return nil, err
	}
	keep := map[nytime.Date]bool{}
	for _, d := range o.Holdings {
		keep[d] = true
	}
	places := make([][]place, len(accounts))
	for i, a := range accounts {
		places[i] = make([]place, len(days))
		for j, c := range days {
			places[i][j] = a.place(c)
		}
	}
	if pr == nil {
		pr = pricesOf(in, days, accounts, places)
	}
	s := &Series{Version: Version, From: from, To: to}
	for i, a := range accounts {
		as := AccountSeries{AccountID: a.ID, Label: a.Label, Type: a.Type, Days: make([]Day, 0, len(days))}
		for _, x := range a.anchors {
			as.Anchors = append(as.Anchors, x.Anchor)
		}
		for _, p := range places[i] {
			as.Days = append(as.Days, a.mark(p, pr, in.Instruments, keep[p.day]))
		}
		s.Accounts = append(s.Accounts, as)
		s.Stretches = append(s.Stretches, a.stretches...)
	}
	return s, nil
}
