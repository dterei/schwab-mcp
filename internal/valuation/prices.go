package valuation

import (
	"cmp"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strings"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nyse"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// How a holding is priced (Price.Source).
const (
	priceClose = "close"
	priceMark  = "mark"
	priceUnit  = "unit"
)

// mutualFund is the asset type that Schwab gives a fund, a money market
// fund among them.
const mutualFund = "MUTUAL_FUND"

// shareActions are the actions of History's rows, in lower case, that move
// an instrument's shares onto another basis and that are no split's
// credit: a stock dividend's, a share event of D23; and a reverse split's,
// which History writes as two rows of two securities, the new shares under
// the ticker and the old ones under their CUSIP, an identity change of
// D24, whose chaining waits for a later version of the rules. A split's
// credit is a row of splitActions, whose basis the series works out (D22);
// a share event's it does not yet, which commit 8 of the design adds. A
// spin-off is not among them: its row moves the new shares, a plain row
// (D23), and the basis in doubt is the parent's, which the row does not
// name (spinOff).
var shareActions = []string{"stock div dist", "reverse split"}

// spinOff is the action of a History row of a spin-off, in lower case.
const spinOff = "spin-off"

// tradeCategories are the categories of a row that trades, transfers or
// journals shares, which is no share event (D23) whatever its kind.
var tradeCategories = []string{"buy", "sell", "transfer_in", "transfer_out", "journal"}

// everyDay is a day after every day that the series values: a cut before
// it leaves every day unpriced.
const everyDay nytime.Date = "9999-12-31"

// pricesOf is the prices step (D25, D26): it returns the observations of
// each instrument that a day of accounts, the engine's accounts of in,
// holds as its place gives it, or that the anchor that stands for the day
// held, which Schwab's figure beside the day prices; places holding each
// account's places of the days days, in order.
//
//   - A stock or an ETF with a ticker takes closes: of a session, the close
//     of the candle that its basis read served, its latest answered read
//     that kept candles (D7), when the read asked for the session's day and
//     the session had closed when Schwab answered; noted close_provisional
//     when Schwab may yet change it (PriceBar.Provisional). A session that
//     the read asked for and served no candle of, as of a halt, has no close
//     (no_candle); nor has a session outside the read's days or after it,
//     nor any of a ticker that has no such read (no_price_read). No close is
//     carried from another session, and no trade's price is a close.
//   - A money market fund takes a unit, 1, on every day: a fund that some
//     admitted anchor holds as a MUTUAL_FUND, that every admitted anchor
//     holding it values at its quantity, within a cent, and that every
//     counted row giving a price trades at 1.00.
//   - Any other fund with a ticker takes closes, as a stock does, once its
//     closes are verified (verify): every trade of it and every anchor's
//     mark of it on a session that its basis read served a close of is
//     within half a cent a share of that close times its basis, and one is.
//   - An anchor's mark prices, on a day that the anchor stands for, the
//     holding of an instrument that takes no close (an option, a bond, a
//     security known by its CUSIP alone, one of no kind that the store
//     knows, or a fund that is no money market fund whose closes nothing
//     has verified: fund_unverified), and of one that does on a session
//     that its read holds no candle of, but within the window of a split or
//     a share event of it in the account, where the mark may be of the old
//     basis and the quantity of the new. The mark is the market values of
//     the anchor's positions of it, each to the cent as the anchor's cash
//     takes it, over their quantity, long less short, exactly: a
//     contract's, its multiplier in it, as Schwab's market value holds it,
//     and a bond's such that its quantity as the anchor held it is worth
//     Schwab's value, to the cent. Market values that sum to 0 as Schwab
//     sent them are no price (zero_mark); ones that do not but are 0 to the
//     cent price the holding at 0. The other days of such an instrument are
//     unpriced.
//   - A future, or an option on one, is never priced (future): what it is
//     worth to the account is its open profit or loss, which no figure of
//     the store gives.
//
// A close is the price of a share on the basis of its read, and B (D21),
// which basisOf works out, puts the quantity on that basis; the days that
// the basis leaves in doubt are not priced, mark or close, as basisOf and
// check say. A day before the last share event of an instrument that
// takes closes is left unpriced (basis_unhandled), mark or close, until
// commit 8 of the design works out the basis of share events (D23): a
// counted History row of a stock dividend or of a reverse split (D24), or
// a counted awaits_probe row that moved its shares, of any account, unless
// you booked it a trade, a transfer or a journal; and a counted History
// row of a spin-off from it, of an account that held it at the end of the
// day before (R6). Every day of it is left so too when such a row may not
// be in its basis read's closes yet: no split of its closes shows a new
// basis from the row's day or later, and the read was answered before the
// fifth session after that day had closed.
//
// Each observation that prices an instrument whose id is that of securities
// that the store keeps apart is noted joined_by_id (D12).
func pricesOf(in *history.ValuationInput, days []calendarDay, accounts []*account, places [][]place) *prices {
	pr := &prices{ids: map[string]*instrumentPrices{}}
	f := factsOf(in, accounts)
	var sessions []nytime.Date
	for _, c := range days {
		if c.session != "" && (len(sessions) == 0 || sessions[len(sessions)-1] != c.session) {
			sessions = append(sessions, c.session)
		}
	}
	for i := range accounts {
		for _, p := range places[i] {
			for _, id := range p.ids() {
				if pr.ids[id] == nil {
					pr.ids[id] = f.instrument(id, sessions)
				}
			}
		}
	}
	for _, id := range slices.Sorted(maps.Keys(pr.ids)) {
		ip := pr.ids[id]
		if ip.closes != nil {
			f.basisOf(ip, id, accounts)
		}
		if fund := ip.fund; fund != nil && fund.closes != nil {
			f.basisOf(fund.closes, id, accounts)
			why, refs := f.verify(fund.closes, id, accounts)
			if why == "" {
				fund.closes.notes, ip = ip.notes, fund.closes
				pr.ids[id] = ip
			} else {
				ip.otherwise.reasons = []Reason{fund.reason(id, why, refs)}
			}
		}
		if !ip.marked && ip.closes != nil {
			f.check(ip, id, accounts)
		}
	}
	for i, a := range accounts {
		for _, p := range places[i] {
			if p.path != pathAt {
				continue
			}
			for _, id := range p.ids() {
				ip := pr.ids[id]
				if p.day < ip.unhandled || !ip.marked && (!ip.halts[p.session] || ip.basis[a.ID].inWindow(p.session)) {
					continue
				}
				o, ok := markOf(p.from, id, p.calendarDay)
				if !ok {
					continue
				}
				if ip.marks == nil {
					ip.marks = map[int64]map[nytime.Date]observation{}
				}
				if ip.marks[a.ID] == nil {
					ip.marks[a.ID] = map[nytime.Date]observation{}
				}
				ip.marks[a.ID][p.day] = o
			}
		}
	}
	for _, id := range slices.Sorted(maps.Keys(pr.ids)) {
		for account, b := range pr.ids[id].basis {
			if len(b.splits) > 0 {
				if pr.splits == nil {
					pr.splits = map[int64][]Split{}
				}
				pr.splits[account] = append(pr.splits[account], b.splits...)
			}
		}
	}
	return pr
}

// ids returns the instruments that p's holdings hold, and, on a day that
// an anchor stands for, that the anchor held, which Schwab's figure beside
// the day prices, in order.
func (p place) ids() []string {
	ids := slices.Collect(maps.Keys(p.held.micros))
	if p.path == pathAt {
		ids = append(ids, slices.Collect(maps.Keys(p.from.held.micros))...)
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// markOf returns the observation of the instrument id that x, an anchor
// that stands for the day c, gives (D25): the market values of its
// positions of id, each rounded to the cent as x's cash and Schwab's value
// of the holding take it, over their quantity, long less short, per unit,
// exactly, so that the quantity x held is worth that value. x's cash and
// its holdings, each at its mark, are then worth its liquidation value
// when its cash is that value less its positions' market values, and that
// within a cent a position when its cash is its cashBalance (D14).
//
// The market values as Schwab sent them, summed exactly, say whether the
// mark is a price: a sum of 0 is not (zero_mark), as Schwab values at 0
// what it has no price of, nor is one whose sign is not the quantity's
// (unpriced); any other is, though its value to the cent be 0. It gives
// none when x holds no position of id, or its positions of it net to 0.
func markOf(x *anchor, id string, c calendarDay) (observation, bool) {
	sent, value := new(big.Rat), new(big.Rat)
	var micros int64
	for _, v := range x.snap.Positions {
		if v.Instrument != id {
			continue
		}
		// An admitted anchor's positions have their quantities and a market
		// value that is a number that fits in cents.
		cents, _ := dollarCents(*v.MarketValue)
		sent.Add(sent, new(big.Rat).SetFloat64(*v.MarketValue))
		value.Add(value, big.NewRat(cents, 100))
		micros += *v.LongMicros - *v.ShortMicros
	}
	if micros == 0 {
		return observation{}, false
	}
	if sent.Sign()*cmp.Compare(micros, 0) <= 0 {
		code, text := "zero_mark", fmt.Sprintf("%s values its %s of %s at 0, which is no price", x.Snapshot, formatMicros(micros), id)
		if sent.Sign() != 0 {
			dollars, _ := sent.Float64()
			code, text = "unpriced", fmt.Sprintf("%s values its %s of %s at %s, whose sign is not the quantity's, which is no price",
				x.Snapshot, formatMicros(micros), id, formatDollars(dollars))
		}
		return observation{reasons: []Reason{{Code: code, IDs: []string{id}, Refs: []string{x.Snapshot}, Text: text}}}, true
	}
	per := new(big.Rat).Mul(value, million)
	per.Quo(per, big.NewRat(micros, 1))
	perUnit, _ := per.Float64()
	return observation{price: &Price{Source: priceMark, Session: c.session, PerUnit: perUnit, From: x.Snapshot}, per: per}, true
}

// facts are what the prices step reads of the input besides its reads of
// prices, by instrument id: the positions of its admitted anchors, the
// prices that its counted rows moved it at, and its share events; and,
// of each account, its counted rows that have a day by each instrument
// that they move, and its Cash In Lieu rows.
type facts struct {
	in        *history.ValuationInput
	positions map[string][]position
	trades    map[string][]trade
	events    map[string][]basisEvent
	// byID are, by account id and then by instrument id, the account's
	// counted rows that have a day and move the instrument, in order; lieus
	// are, by account id, its counted Cash In Lieu rows that have a day,
	// in order.
	byID  map[int64]map[string][]*row
	lieus map[int64][]*row
	// sightings are the sightings of each instrument in each account, and
	// sessions the last session of each day, as the checks of prices find
	// them, kept once found.
	sightings map[accountID][]sighting
	sessions  map[nytime.Date]nytime.Date
}

// A position is a position of an admitted anchor, whose quantities and
// market value are read (A3), and the anchor's snapshot, S and its number.
type position struct {
	snapshot string
	*history.ValPosition
}

// A trade is a price at which a counted row, of the ref, moved an
// instrument.
type trade struct {
	ref   string
	price float64
}

// A basisEvent is a share event of an instrument (D23), whose basis the
// series does not yet work out: its day, the account of its row, and the
// rows that show it, and what they show, in a sentence. credit says that
// its row moved the instrument's shares, so that a read of its prices
// answered soon after may not hold it yet.
type basisEvent struct {
	day     nytime.Date
	account int64
	refs    []string
	what    string
	credit  bool
}

// factsOf returns the facts of in, whose accounts the engine works out as
// accounts.
func factsOf(in *history.ValuationInput, accounts []*account) *facts {
	f := &facts{
		in: in, positions: map[string][]position{}, trades: map[string][]trade{}, events: map[string][]basisEvent{},
		byID: map[int64]map[string][]*row{}, lieus: map[int64][]*row{}, sightings: map[accountID][]sighting{}, sessions: map[nytime.Date]nytime.Date{},
	}
	byID := map[int64]*account{}
	for _, a := range accounts {
		byID[a.ID] = a
		for _, x := range a.anchors {
			if !x.Admitted {
				continue
			}
			for j := range x.snap.Positions {
				p := &x.snap.Positions[j]
				f.positions[p.Instrument] = append(f.positions[p.Instrument], position{x.Snapshot, p})
			}
		}
		f.byID[a.ID] = map[string][]*row{}
		for _, r := range a.rows {
			if strings.ToLower(r.Kind) == cashInLieu {
				f.lieus[a.ID] = append(f.lieus[a.ID], r)
			}
			var ids []string
			for _, m := range r.Moves {
				if m.Instrument != "" && !slices.Contains(ids, m.Instrument) {
					ids = append(ids, m.Instrument)
					f.byID[a.ID][m.Instrument] = append(f.byID[a.ID][m.Instrument], r)
				}
			}
		}
	}
	for i := range in.Rows {
		r := &in.Rows[i]
		event := r.Day != "" && (r.Source == "file" && slices.Contains(shareActions, strings.ToLower(r.Kind)) ||
			slices.Contains(r.Flags, "awaits_probe") && !slices.Contains(tradeCategories, r.Category))
		for _, m := range r.Moves {
			if m.Instrument == "" {
				continue
			}
			if m.Price != nil {
				f.trades[m.Instrument] = append(f.trades[m.Instrument], trade{r.Ref, *m.Price})
			}
			if event {
				f.event(m.Instrument, basisEvent{
					day: r.Day, account: r.AccountID, refs: []string{r.Ref}, credit: true,
					what: fmt.Sprintf("%s, a %s, moved %s on %s", r.Ref, r.Kind, m.Instrument, r.Day),
				})
			}
		}
		if r.Day != "" && r.Source == "file" && strings.ToLower(r.Kind) == spinOff {
			f.parents(byID[r.AccountID], r)
		}
	}
	return f
}

// parents adds r, a counted History row of a spin-off of the account a, as
// a share event of each instrument that a held at the end of the day
// before r's, by the rows from its latest anchor of a market date on or
// before that day, or else its first, but the new shares that r moves
// (D23, R6): r names only the new security, and whether Schwab adjusts the
// closes of the parent, which may be any of them, for the spin-off is not
// known (S6). Commit 8 of the design settles the parent (spin_off_parent);
// until then, it is a share event whose basis is not worked out.
func (f *facts) parents(a *account, r *history.ValRow) {
	before, ok := addDays(r.Day, -1)
	if a == nil || len(a.chain) == 0 || !ok {
		return
	}
	x := a.chain[0]
	for _, y := range a.chain {
		if y.MarketDate <= before {
			x = y
		}
	}
	held, _ := a.heldAt(x, before)
	for _, id := range slices.Sorted(maps.Keys(held.micros)) {
		if id == r.Instrument || slices.ContainsFunc(r.Moves, func(m history.ValMove) bool { return m.Instrument == id }) {
			continue
		}
		f.event(id, basisEvent{
			day: r.Day, account: a.ID, refs: []string{r.Ref},
			what: fmt.Sprintf("%s, a %s on %s, may have spun shares off %s, which the account held across it", r.Ref, r.Kind, r.Day, id),
		})
	}
}

// event adds e to the share events of the instrument id.
func (f *facts) event(id string, e basisEvent) {
	f.events[id] = append(f.events[id], e)
}

// unhandled returns, of the share events of the ticker id, the first day
// whose holding of it an observation may price, and the reason
// basis_unhandled of each day before it; "" when it has none. That is the
// day of its last event, the first of them when two share that day; or
// everyDay, no day, when r, its basis read, may not yet hold an event
// whose row moved its shares (D22): no split of its closes shows a new
// basis from the row's day or later, and r was answered before the fifth
// session after that day had closed, which is when the series takes it
// that Schwab has applied a change of basis to its closes (inferred). Of
// two such rows, the later names the reason. Commit 8 of the design works
// out the basis of share events (D23), which leaves basis_unhandled to
// none.
func (f *facts) unhandled(id string, r history.ValPriceRead) (nytime.Date, Reason) {
	events := f.events[id]
	if len(events) == 0 {
		return "", Reason{}
	}
	last := events[0]
	for _, e := range events {
		if e.day > last.day {
			last = e
		}
	}
	// revised is the latest first day on a new basis of a split of the
	// closes from one read to the next, everyDay for one whose every common
	// day changed.
	var revised nytime.Date
	if v := f.in.Prices[id]; v != nil {
		for _, a := range v.Adjustments {
			if a.Kind == "split" {
				revised = max(revised, cmp.Or(a.Before, everyDay))
			}
		}
	}
	var held nytime.Date
	if s, err := nyse.LastClosed(r.AnsweredAt); err == nil {
		held = s.Date
	}
	var doubt *basisEvent
	var fifth nytime.Date
	for i, e := range events {
		if !e.credit || r.Ref == "" || revised >= e.day {
			continue
		}
		s, ok := session(e.day, splitSessions)
		if ok && held >= s || doubt != nil && e.day < doubt.day {
			continue
		}
		doubt, fifth = &events[i], s
	}
	if doubt == nil {
		return last.day, last.reason(id)
	}
	after := "the fifth session after it"
	if fifth != "" {
		after = fmt.Sprintf("%s's session, the fifth after it,", fifth)
	}
	return everyDay, Reason{
		Code: "basis_unhandled", IDs: []string{id}, Refs: slices.Concat(doubt.refs, []string{r.Ref}),
		Text: fmt.Sprintf("%s, and %s was answered before %s had closed, so that %s's closes may not hold it yet: "+
			"%s's quantities on any day may be on another basis than its closes, which the series does not yet work out for a share event; "+
			"schwabtx prices -symbols %s, run after then, reads them again", doubt.what, r.Ref, after, r.Ref, id, id),
	}
}

// reason returns e, the last share event of the instrument id, as the
// reason basis_unhandled of each day before it.
func (e basisEvent) reason(id string) Reason {
	return Reason{
		Code: "basis_unhandled", IDs: []string{id}, Refs: e.refs,
		Text: e.what + ": its quantities before then may be on another basis than its closes, which the series does not yet work out for a share event",
	}
}

// instrument returns the observations of the instrument id, but its marks:
// of an instrument that takes closes, those of sessions, the days' last
// sessions, in order.
func (f *facts) instrument(id string, sessions []nytime.Date) *instrumentPrices {
	v := f.in.Instruments[id]
	ip := &instrumentPrices{}
	if len(v.Keys) > 1 {
		keys := make([]string, len(v.Keys))
		for i, k := range v.Keys {
			keys[i] = "K:" + k
		}
		ip.notes = []Reason{{
			Code: "joined_by_id", IDs: []string{id},
			Text: fmt.Sprintf("%s is the id of %s, which the store keeps apart as %d securities and the series takes as one", id, joinAnd(keys), len(keys)),
		}}
	}
	// marked leaves ip to the anchors' marks: an instrument that is what,
	// which takes no close.
	marked := func(what string) {
		ip.marked = true
		ip.otherwise.reasons = []Reason{{
			Code: "unpriced", IDs: []string{id},
			Text: fmt.Sprintf("%s %s, which no read of daily prices serves: an anchor's mark prices it, on the days that the anchor stands for", id, what),
		}}
	}
	switch {
	case v.Kind == "future" || v.Kind == "future_option":
		ip.otherwise.reasons = []Reason{{
			Code: "future", IDs: []string{id},
			Text: fmt.Sprintf("%s is a future, or an option on one, which the series does not value: "+
				"what it is worth to the account is its open profit or loss, which no figure of the store gives", id),
		}}
	case f.fund(id, v):
		from, why, refs := f.moneyMarket(id)
		if why == "" {
			ip.otherwise.price = &Price{Source: priceUnit, PerUnit: 1, From: from}
			break
		}
		ip.marked = true
		ip.fund = &pendingFund{why: why, refs: refs}
		closes := "its symbol is no ticker, of which a read of daily prices serves none"
		switch p := f.in.Prices[id]; {
		case v.Kind != "stock" || !history.IsPriceSymbol(id):
		case p == nil || p.Basis.Ref == "":
			closes = "the store holds no read of its daily prices that served candles"
		default:
			ip.fund.closes = &instrumentPrices{}
			f.closes(ip.fund.closes, id, sessions)
			closes = "nothing has verified them yet"
		}
		ip.otherwise.reasons = []Reason{ip.fund.reason(id, closes, nil)}
	case v.Kind == "stock" && history.IsPriceSymbol(id):
		f.closes(ip, id, sessions)
	case v.Kind == "option":
		marked("is an option")
	case v.Kind == "bond":
		marked("is a bond")
	case v.Kind == "cusip":
		marked("is known by its CUSIP alone")
	case v.Kind == "stock":
		marked("is a stock whose symbol is no ticker")
	default:
		marked("is of no kind that the store knows")
	}
	return ip
}

// fund reports whether the instrument id, v, is a fund: a stock, or one
// known by its CUSIP alone, that Schwab gives the asset type MUTUAL_FUND,
// itself or a position of it at an admitted anchor.
func (f *facts) fund(id string, v history.ValInstrument) bool {
	if v.Kind != "stock" && v.Kind != "cusip" {
		return false
	}
	return v.AssetType == mutualFund || slices.ContainsFunc(f.positions[id], func(p position) bool { return p.AssetType == mutualFund })
}

// moneyMarket returns, when the fund of the id is a money market fund
// (D25), the first admitted anchor that holds it as a MUTUAL_FUND: one that
// every admitted anchor holding it values at its quantity, within a cent,
// and that every counted row giving a price trades at 1.00. Else it returns
// why it is not, and the anchor or row that shows it.
func (f *facts) moneyMarket(id string) (from, why string, refs []string) {
	for _, p := range f.positions[id] {
		if from == "" && p.AssetType == mutualFund {
			from = p.snapshot
		}
		q := *p.LongMicros - *p.ShortMicros
		cents, _ := dollarCents(*p.MarketValue)
		// The market value, to the cent, less the quantity, in ten
		// thousandths of a cent.
		off := new(big.Int).Mul(big.NewInt(cents), big.NewInt(10_000))
		if off.Sub(off, big.NewInt(q)).CmpAbs(big.NewInt(10_000)) > 0 {
			return "", fmt.Sprintf("%s values %s of it at %s", p.snapshot, formatMicros(q), formatCents(cents)), []string{p.snapshot}
		}
	}
	if from == "" {
		return "", "no snapshot that anchors an account holds it as a MUTUAL_FUND", nil
	}
	for _, t := range f.trades[id] {
		if t.price != 1 {
			return "", fmt.Sprintf("%s trades it at %v", t.ref, t.price), []string{t.ref}
		}
	}
	return from, "", nil
}

// A pendingFund is a fund that is no money market fund, why, which the
// anchors or rows refs show (D25): it takes its closes, closes, nil when
// it has none, once they are verified, and else an anchor's mark.
type pendingFund struct {
	closes *instrumentPrices
	why    string
	refs   []string
}

// reason returns the reason fund_unverified of the fund id, whose closes
// are not verified, since closes, which more refs show.
func (p *pendingFund) reason(id, closes string, more []string) Reason {
	var refs []string
	for _, ref := range slices.Concat(p.refs, more) {
		if !slices.Contains(refs, ref) {
			refs = append(refs, ref)
		}
	}
	return Reason{
		Code: "fund_unverified", IDs: []string{id}, Refs: refs,
		Text: fmt.Sprintf("%s is a fund that is no money market fund, since %s, and whose closes are not verified, since %s: "+
			"an anchor's mark prices it, on the days that the anchor stands for", id, p.why, closes),
	}
}

// closes fills ip with the closes of the ticker id of each of sessions, in
// order, as its basis read served them, and why a session has none; with
// the read, and its closes of every session that it served, which the
// checks of its prices compare with (D26); and with the first day that its
// share events leave an observation to price.
func (f *facts) closes(ip *instrumentPrices, id string, sessions []nytime.Date) {
	v := f.in.Prices[id]
	var basis history.ValPriceRead
	if v != nil {
		basis = v.Basis
	}
	ip.unhandled, ip.unhandledWhy = f.unhandled(id, basis)
	if v == nil || v.Basis.Ref == "" {
		ip.otherwise.reasons = []Reason{noRead(id, v)}
		return
	}
	r := v.Basis
	// The read served the sessions from its first day to the last session
	// that had closed when Schwab answered it, or its last day before that.
	last := nytime.Date("")
	if s, err := nyse.LastClosed(r.AnsweredAt); err == nil {
		last = min(r.Last, s.Date)
	}
	ip.otherwise.reasons = []Reason{{
		Code: "no_price_read", IDs: []string{id}, Refs: []string{r.Ref},
		Text: fmt.Sprintf("%s, the latest read of %s's daily prices that served candles, asked for %s to %s and was answered at %s, "+
			"so that it holds no close of a session outside those days or after then: schwabtx prices -symbols %s, with -from DAY for a day before %s",
			r.Ref, id, r.First, r.Last, r.AnsweredAt.In(nytime.NewYork()).Format("2006-01-02 15:04 MST"), id, r.First),
	}}
	bars := make(map[nytime.Date]history.PriceBar, len(v.Bars))
	ip.read, ip.closes = &r, map[nytime.Date]float64{}
	for _, b := range v.Bars {
		bars[b.Day] = b
		if r.First <= b.Day && b.Day <= last && b.Close > 0 {
			ip.closes[b.Day] = b.Close
		}
	}
	ip.sessions = map[nytime.Date]observation{}
	for _, s := range sessions {
		if s < r.First || s > last {
			continue
		}
		b, ok := bars[s]
		switch {
		case !ok:
			ip.sessions[s] = observation{reasons: []Reason{{
				Code: "no_candle", IDs: []string{id}, Refs: []string{r.Ref},
				Text: fmt.Sprintf("%s asked for %s's session of %s and served no candle of it, as of a halt, and no other session's close stands for it", r.Ref, id, s),
			}}}
		case !(b.Close > 0):
			ip.sessions[s] = observation{reasons: []Reason{{
				Code: "no_candle", IDs: []string{id}, Refs: []string{r.Ref},
				Text: fmt.Sprintf("%s served a candle of %s's session of %s without a close above 0, and no other session's close stands for it", r.Ref, id, s),
			}}}
		default:
			o := observation{price: &Price{Source: priceClose, Session: s, PerUnit: b.Close, From: r.Ref}}
			if b.Provisional(r.AnsweredAt) {
				o.notes = []Reason{{
					Code: "close_provisional", IDs: []string{id}, Refs: []string{r.Ref},
					Text: fmt.Sprintf("%s's close of %s, as %s served it, may yet change: %s was answered before Schwab settled the candle, "+
						"which it does by 06:00 New York the next day; schwabtx prices -symbols %s reads it again", id, s, r.Ref, r.Ref, id),
				}}
			}
			ip.sessions[s] = o
			continue
		}
		if ip.halts == nil {
			ip.halts = map[nytime.Date]bool{}
		}
		ip.halts[s] = true
	}
}

// noRead returns the reason no_price_read of the ticker id, whose prices v
// hold no answered read that served candles; v is nil when the input holds
// none of them.
func noRead(id string, v *history.ValPrices) Reason {
	r := Reason{
		Code: "no_price_read", IDs: []string{id},
		Text: fmt.Sprintf("the store holds no read of %s's daily prices that served candles: schwabtx prices -symbols %s", id, id),
	}
	if v == nil || len(v.Reads) == 0 {
		return r
	}
	x := v.Reads[len(v.Reads)-1]
	what := x.Outcome
	switch {
	case x.Outcome == "refused" && x.HTTPStatus != 0:
		what = fmt.Sprintf("refused (HTTP %d)", x.HTTPStatus)
	case x.Outcome == "answered" && x.Empty:
		what = "answered empty"
	case x.Outcome == "answered":
		what = "answered without a candle of the days it asked for"
	}
	r.Refs = []string{x.Ref}
	r.Text += fmt.Sprintf("; its latest read, %s, was %s", x.Ref, what)
	return r
}

// joinAnd writes words as a list: "a", "a and b", "a, b and c".
func joinAnd(words []string) string {
	if n := len(words); n > 1 {
		return strings.Join(words[:n-1], ", ") + " and " + words[n-1]
	}
	return strings.Join(words, "")
}
