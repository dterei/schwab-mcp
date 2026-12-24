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
// an instrument's shares without cash onto what may be another basis and
// that are no split's credit: a stock dividend's, a share event of D23. A
// split's credit is a row of splitActions (D22). A reverse split is not
// among them: History writes it as two rows of two securities, the new
// shares under the ticker and the old ones taken out under their CUSIP, a
// change of identity of D24, which the uniform rule applies to as rows,
// and whose old shares a path back from after it holds below 0, or whose
// marks before it fail their checks. Nor is a spin-off: its row moves the
// new shares, a plain row, and the basis in doubt is the parent's, which
// the row does not name (spinOff, R6).
var shareActions = []string{"stock div dist"}

// spinOff is the action of a History row of a spin-off, in lower case.
const spinOff = "spin-off"

// spinOffParentsUnadjusted is the answer to open question S6 of
// docs/ROADMAP.md, true once it shows that Schwab serves a spin-off's
// parent's closes before the spin-off as they happened, unadjusted for it,
// so that what an account held of the parent is on their basis on every
// day. Until then, whether Schwab adjusts them, by a factor that the store
// cannot measure, is not known, and an account's days of each instrument
// that may be a parent are not priced before the spin-off (spin_off_parent,
// R6).
const spinOffParentsUnadjusted = false

// isShareEvent reports whether x, a counted row, is a share event (D23):
// one that has a day and that sharesOnly says moves shares onto what may
// be another basis.
func isShareEvent(x *history.ValRow) bool {
	return x.Day != "" && sharesOnly(x)
}

// sharesOnly reports whether x, a counted row, whatever its day, is a
// History row of shareActions, or an API row of a kind that the probes
// have not settled (probeKinds), that moves shares, by a quantity known or
// not, and moved no cash, unless you booked it a trade, a transfer or a
// journal. It is decided by the row itself, whatever rule booked it:
// setting any other category answers nothing of the basis of the closes
// before it, and drops the flag awaits_probe, which says only that no
// category is set. Whatever its kind, a row that moves shares without cash
// and that is no trade, transfer or journal leaves the basis of the closes
// before it in doubt, so that every such kind is one.
func sharesOnly(x *history.ValRow) bool {
	if x.AmountCents == nil || *x.AmountCents != 0 || slices.Contains(tradeCategories, x.Category) ||
		!slices.ContainsFunc(x.Moves, func(m history.ValMove) bool { return m.Instrument != "" && (m.Micros == nil || *m.Micros != 0) }) {
		return false
	}
	return x.Source == "file" && slices.Contains(shareActions, strings.ToLower(x.Kind)) || x.Source == "api" && slices.Contains(probeKinds, x.Kind)
}

// probeKinds are the kinds of the API's transactions that the probes have
// not settled, which the store books awaits_probe until you set a category
// (classify.go): what such a row moves of a security is booked as sent.
var probeKinds = []string{"RECEIVE_AND_DELIVER", "MEMORANDUM", "MARGIN_CALL", "MONEY_MARKET", "SMA_ADJUSTMENT"}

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
// account's places of the days days, in order. It works out as well the
// basis of each instrument that the anchor of a day's path holds or a
// counted row of the account moves, whose cuts may leave in doubt what a
// day that holds none of it held (account.emptyIn); of an instrument that
// takes no close, the credits of a split of it that the store may lack,
// which need none (lackedOf).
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
//     counted row giving a price trades at 1.00. The unit checks such a
//     row's price as a close does, which settles its quantity when it may
//     be restated (restatedUnchecked).
//   - Any other fund with a ticker takes closes, as a stock does, once its
//     closes are verified (verify): every trade of it, but one by a row
//     whose quantity may be restated, which no stretch settles, and every
//     anchor's mark of it on a session that its basis read served a close
//     of is within half a cent a share of that close times its basis, and
//     one is.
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
// check say: across a split or a share event (D22, D23), a spin-off (R6),
// or a row whose quantity may be restated.
//
// Each observation that prices an instrument whose id is that of securities
// that the store keeps apart is noted joined_by_id (D12); an instrument
// whose id two securities may share, which the store's decisions or their
// CUSIPs say, is never priced (id_conflict). Your decision that a security
// was worth nothing from a day prices its instrument at 0 from then, in
// place of all of these, unless a mark or a trade contradicts it
// (worthlessOf).
func pricesOf(in *history.ValuationInput, days []calendarDay, accounts []*account, places [][]place) *prices {
	f := factsOf(in, accounts)
	pr := &prices{ids: map[string]*instrumentPrices{}, lacking: map[int64][]lackedCuts{}, rows: f.byID}
	var sessions []nytime.Date
	for _, c := range days {
		if c.session != "" && (len(sessions) == 0 || sessions[len(sessions)-1] != c.session) {
			sessions = append(sessions, c.session)
		}
	}
	for i, a := range accounts {
		for _, p := range places[i] {
			for _, id := range p.ids() {
				if pr.ids[id] == nil {
					pr.ids[id] = f.instrument(id, sessions)
				}
			}
		}
		// A row whose quantity may be restated leaves what a day that it
		// enters holds of its instrument unknown, though no day holds it
		// (account.restatedIn); and so may a split whose credit the store
		// may lack, of an instrument that the path's anchor holds or a row
		// of the account moves (account.emptyIn).
		var taken []string
		for _, d := range a.restated {
			taken = append(taken, d.r.exact...)
		}
		for _, p := range places[i] {
			if p.from != nil {
				taken = slices.AppendSeq(taken, maps.Keys(p.from.held.micros))
			}
		}
		taken = slices.AppendSeq(taken, maps.Keys(f.byID[a.ID]))
		for _, id := range taken {
			if pr.ids[id] == nil {
				pr.ids[id] = f.instrument(id, sessions)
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
				ip.carryLacked(fund.closes)
			}
		} else if ip.closes == nil {
			f.lackedOf(ip, id, accounts)
		}
		if !ip.marked && ip.closes != nil {
			f.check(ip, id, accounts)
		}
		f.spinOffs(ip, id)
		f.worthlessOf(ip, id)
	}
	f.restatedUnchecked(pr, accounts)
	for i, a := range accounts {
		for _, p := range places[i] {
			if p.path != pathAt {
				continue
			}
			for _, id := range p.ids() {
				ip := pr.ids[id]
				if !ip.marked && (!ip.halts[p.session] || ip.basis[a.ID].inWindow(p.session)) {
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
		for _, a := range accounts {
			cuts := slices.DeleteFunc(slices.Clone(pr.ids[id].cutsOf(a.ID)), func(k cut) bool { return k.lacked == nil })
			if len(cuts) > 0 {
				pr.lacking[a.ID] = append(pr.lacking[a.ID], lackedCuts{id: id, cuts: cuts})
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
// prices that its counted rows moved it at, its events of a basis, share
// events and spin-offs, and its counted rows of no day that would credit a
// split of it or be a share event of it had they one; and, of each
// account, its counted rows that have a day by each instrument that they
// move, and its Cash In Lieu rows.
type facts struct {
	in        *history.ValuationInput
	positions map[string][]position
	trades    map[string][]trade
	events    map[string][]basisEvent
	undated   map[string][]*history.ValRow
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
// market value are read (A3), and the anchor's snapshot, S and its number,
// and its market date.
type position struct {
	snapshot string
	day      nytime.Date
	*history.ValPosition
}

// A trade is a price at which a counted row, of the ref and the day, ""
// when it has none, moved an instrument.
type trade struct {
	ref   string
	day   nytime.Date
	price float64
}

// The kinds of a basisEvent.
const (
	// eventShares is a share event's row of the instrument (D23).
	eventShares = "shares"
	// eventParent is a spin-off from what may be the instrument, which the
	// account held across it (R6).
	eventParent = "parent"
	// eventSpun is a spin-off of the instrument, its new shares (R6).
	eventSpun = "spun"
)

// A basisEvent is an event in an account that may move what it held of an
// instrument onto another basis than its closes, around whose day no check
// of a price is made and no mark prices a halt (D26): its day, the account
// of its row, its kind, and its row.
type basisEvent struct {
	day     nytime.Date
	account int64
	kind    string
	r       *history.ValRow
}

// factsOf returns the facts of in, whose accounts the engine works out as
// accounts.
func factsOf(in *history.ValuationInput, accounts []*account) *facts {
	f := &facts{
		in: in, positions: map[string][]position{}, trades: map[string][]trade{}, events: map[string][]basisEvent{}, undated: map[string][]*history.ValRow{},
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
				f.positions[p.Instrument] = append(f.positions[p.Instrument], position{x.Snapshot, x.MarketDate, p})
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
		event := isShareEvent(r)
		credit, shares := r.Day == "" && r.Source == "file" && slices.Contains(splitActions, strings.ToLower(r.Kind)), r.Day == "" && sharesOnly(r)
		for _, m := range r.Moves {
			if m.Instrument == "" {
				continue
			}
			if m.Price != nil {
				f.trades[m.Instrument] = append(f.trades[m.Instrument], trade{r.Ref, r.Day, *m.Price})
			}
			if event {
				f.event(m.Instrument, basisEvent{day: r.Day, account: r.AccountID, kind: eventShares, r: r})
			}
			if (credit && m.Micros != nil || shares && m.Micros != nil && *m.Micros != 0) && !slices.Contains(f.undated[m.Instrument], r) {
				f.undated[m.Instrument] = append(f.undated[m.Instrument], r)
			}
		}
		if r.Day != "" && r.Source == "file" && strings.ToLower(r.Kind) == spinOff {
			f.parents(byID[r.AccountID], r)
		}
	}
	return f
}

// parents adds the events of r, a counted History row of a spin-off of the
// account a (R6): of each instrument that it moves, the new shares; and of
// each other instrument that a held at the end of the day before r's, by
// the rows from the latest anchor of a market date on or before that day,
// or from the first of a market date after it, a parent that it may be:
// a path reaches that day only forward from the one or back from the
// other, and the rows from the one may give none of an instrument that
// those from the other hold, as when the store lacks a purchase of it
// between them, on days that no carrier covers. So it is of each that the
// rows from either give none of but rest on a row in doubt of
// (heldInDoubt), as a sale of the anchor's day that the anchor holds and
// takes as posted after it, which the rows then count twice, or a sale
// whose quantity may be restated, which gives a sale of part of a holding
// as one of the whole. r names only the new security, and which of the
// account's holdings it was spun off is not known, nor whether Schwab
// adjusts the parent's closes for it (S6).
func (f *facts) parents(a *account, r *history.ValRow) {
	for _, m := range r.Moves {
		if m.Instrument != "" {
			f.event(m.Instrument, basisEvent{day: r.Day, account: r.AccountID, kind: eventSpun, r: r})
		}
	}
	before, ok := addDays(r.Day, -1)
	if a == nil || len(a.chain) == 0 || !ok {
		return
	}
	// anchors are the latest anchor of a market date on or before the day
	// before r's, and the first of a market date after it, of those there
	// are.
	var anchors []*anchor
	for k, x := range a.chain {
		if x.MarketDate > before {
			if k > 0 {
				anchors = append(anchors, a.chain[k-1])
			}
			anchors = append(anchors, x)
			break
		}
		if k == len(a.chain)-1 {
			anchors = append(anchors, x)
		}
	}
	var ids []string
	for _, x := range anchors {
		held, _ := a.heldAt(x, before)
		for id := range held.micros {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	for _, x := range anchors {
		doubted := func(id string) {
			if _, ok := f.in.Instruments[id]; ok && !slices.Contains(ids, id) && len(a.heldInDoubt(x, before, id)) > 0 {
				ids = append(ids, id)
			}
		}
		for _, d := range slices.Concat(x.doubts, a.doubts, a.restated) {
			for _, id := range slices.Concat(slices.Collect(maps.Keys(d.r.moved.micros)), slices.Collect(maps.Keys(d.alt.micros)), d.r.idsUnknown) {
				doubted(id)
			}
		}
		for _, u := range a.unknown {
			for _, id := range u.idsUnknown {
				doubted(id)
			}
		}
	}
	slices.Sort(ids)
	for _, id := range ids {
		if id == r.Instrument || slices.ContainsFunc(r.Moves, func(m history.ValMove) bool { return m.Instrument == id }) {
			continue
		}
		f.event(id, basisEvent{day: r.Day, account: a.ID, kind: eventParent, r: r})
	}
}

// event adds e to the events of the instrument id.
func (f *facts) event(id string, e basisEvent) {
	f.events[id] = append(f.events[id], e)
}

// instrument returns the observations of the instrument id, but its marks:
// of an instrument that takes closes, those of sessions, the days' last
// sessions, in order.
func (f *facts) instrument(id string, sessions []nytime.Date) *instrumentPrices {
	v := f.in.Instruments[id]
	ip := &instrumentPrices{}
	keys := make([]string, len(v.Keys))
	for i, k := range v.Keys {
		keys[i] = "K:" + k
	}
	if v.Conflict != "" {
		// Two securities may share its id (D12): what the account held of
		// each is not known, so no day that holds it is priced.
		ip.otherwise.reasons = []Reason{{
			Code: "id_conflict", IDs: []string{id},
			Text: fmt.Sprintf("%s is the id of %s, which may be two securities, since %s: the series, which joins securities by their ids, "+
				"cannot tell what the account held of each", id, cmp.Or(joinAnd(keys), "no key that the store holds"), v.Conflict),
		}}
		return ip
	}
	if len(v.Keys) > 1 {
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

// worthlessOf gives ip, the observations of the instrument id, the day from
// which your decision says that it was worth nothing (schwabtx edit K:…
// -worthless DATE), the earliest that the decisions on its keys give
// (history.ValInstrument.Worthless), and its observation of each day from
// then, which takes the place of every other: a unit of 0, noted
// worthless, naming the decisions. A mark or a trade's price from that day
// that is not 0 contradicts the decision: an admitted anchor of any
// account whose market date is on or after the day and that values a
// position of it at other than 0, to the cent, or a counted row of any
// account booked on or after the day that moves it at a price other than
// 0. No day from then that holds it is then priced (worthless_contradicted),
// naming them, and the days before it are priced as they were. A close
// contradicts nothing, since a delisted security's ticker may be another's
// by then, nor does an undated row. An id that two securities may share is
// never priced, nor is a future, whatever the decision says.
func (f *facts) worthlessOf(ip *instrumentPrices, id string) {
	v := f.in.Instruments[id]
	if len(v.Worthless) == 0 || v.Conflict != "" || v.Kind == "future" || v.Kind == "future_option" {
		return
	}
	from := v.Worthless[0].Day
	by := "your decision on K:" + v.Worthless[0].Key
	if len(v.Worthless) > 1 {
		parts := make([]string, len(v.Worthless))
		for i, w := range v.Worthless {
			parts[i] = fmt.Sprintf("K:%s, from %s", w.Key, w.Day)
		}
		by = fmt.Sprintf("your decisions on %s, of which the series takes the earliest", strings.Join(parts, ", and "))
	}
	ip.worthless = from
	// The positions are by account, and the anchors' snapshots are named in
	// order of day; the trades are in the ledger's order already.
	positions := slices.Clone(f.positions[id])
	slices.SortStableFunc(positions, func(x, y position) int { return cmp.Compare(x.day, y.day) })
	var snapshots, rows []string
	first := everyDay
	for _, p := range positions {
		if cents, _ := dollarCents(*p.MarketValue); p.day >= from && cents != 0 && !slices.Contains(snapshots, p.snapshot) {
			snapshots, first = append(snapshots, p.snapshot), min(first, p.day)
		}
	}
	for _, t := range f.trades[id] {
		if t.day != "" && t.day >= from && t.price != 0 && !slices.Contains(rows, t.ref) {
			rows, first = append(rows, t.ref), min(first, t.day)
		}
	}
	if len(snapshots) == 0 && len(rows) == 0 {
		ip.worth = observation{price: &Price{Source: priceUnit, From: "K:" + v.Worthless[0].Key}, notes: []Reason{{
			Code: "worthless", IDs: []string{id},
			Text: fmt.Sprintf("%s was worth nothing from %s, by %s: it is worth 0 on each day from then, in every account", id, from, by),
		}}}
		return
	}
	var what []string
	if len(snapshots) > 0 {
		what = append(what, refsText(snapshots, "snapshots")+" of a day from then valued it at other than 0")
	}
	if len(rows) > 0 {
		what = append(what, refsText(rows, "rows")+" booked from then moved it at a price other than 0")
	}
	ip.worth = observation{reasons: []Reason{{
		Code: "worthless_contradicted", IDs: []string{id}, Refs: slices.Concat(snapshots, rows),
		Text: fmt.Sprintf("%s was worth nothing from %s, by %s, but %s, the first on %s: no day from then that holds it is priced",
			id, from, by, strings.Join(what, ", and "), first),
	}}}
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
// checks of its prices compare with (D26).
func (f *facts) closes(ip *instrumentPrices, id string, sessions []nytime.Date) {
	v := f.in.Prices[id]
	if v == nil || v.Basis.Ref == "" {
		ip.otherwise.reasons = []Reason{noRead(id, v)}
		return
	}
	c := basisClosesOf(id, v)
	ip.otherwise.reasons = []Reason{c.outside()}
	// A copy, so that c, and its candles by day, end with this call.
	r := c.read
	ip.read, ip.closes = &r, map[nytime.Date]float64{}
	for _, b := range v.Bars {
		if c.served(b) {
			ip.closes[b.Day] = b.Close
		}
	}
	ip.sessions = map[nytime.Date]observation{}
	for _, s := range sessions {
		if !c.within(s) {
			continue
		}
		o := c.at(s)
		ip.sessions[s] = o
		if o.price != nil {
			continue
		}
		if ip.halts == nil {
			ip.halts = map[nytime.Date]bool{}
		}
		ip.halts[s] = true
	}
}

// basisCloses are the closes of a ticker, or of a $ index, id, as its basis
// read served them: of the sessions from the read's first day to the last
// session that had closed when Schwab answered it, or its last day before
// that, last.
type basisCloses struct {
	id   string
	read history.ValPriceRead
	last nytime.Date
	bars map[nytime.Date]history.PriceBar
}

// basisClosesOf returns the closes of id that v, its prices, which hold a
// basis read, served.
func basisClosesOf(id string, v *history.ValPrices) *basisCloses {
	c := &basisCloses{id: id, read: v.Basis, bars: make(map[nytime.Date]history.PriceBar, len(v.Bars))}
	if s, err := nyse.LastClosed(c.read.AnsweredAt); err == nil {
		c.last = min(c.read.Last, s.Date)
	}
	for _, b := range v.Bars {
		c.bars[b.Day] = b
	}
	return c
}

// within reports whether the read served the session s.
func (c *basisCloses) within(s nytime.Date) bool {
	return c.read.First <= s && s <= c.last
}

// served reports whether b is a close that the read served, one above 0 of
// a session that it served.
func (c *basisCloses) served(b history.PriceBar) bool {
	return c.within(b.Day) && b.Close > 0
}

// outside returns the reason no_price_read of a session that the read did
// not serve.
func (c *basisCloses) outside() Reason {
	r := c.read
	return Reason{
		Code: "no_price_read", IDs: []string{c.id}, Refs: []string{r.Ref},
		Text: fmt.Sprintf("%s, the latest read of %s's daily prices that served candles, asked for %s to %s and was answered at %s, "+
			"so that it holds no close of a session outside those days or after then: schwabtx prices -symbols %s, with -from DAY for a day before %s",
			r.Ref, c.id, r.First, r.Last, r.AnsweredAt.In(nytime.NewYork()).Format("2006-01-02 15:04 MST"), commandSymbol(c.id), r.First),
	}
}

// at returns the observation of the session s, which the read served: its
// close, noted close_provisional when Schwab may yet change it; or, when
// the read served no candle of it, or one without a close above 0, none,
// and why (no_candle).
func (c *basisCloses) at(s nytime.Date) observation {
	r, id := c.read, c.id
	b, ok := c.bars[s]
	switch {
	case !ok:
		return observation{reasons: []Reason{{
			Code: "no_candle", IDs: []string{id}, Refs: []string{r.Ref},
			Text: fmt.Sprintf("%s asked for %s's session of %s and served no candle of it, as of a halt, and no other session's close stands for it", r.Ref, id, s),
		}}}
	case !(b.Close > 0):
		return observation{reasons: []Reason{{
			Code: "no_candle", IDs: []string{id}, Refs: []string{r.Ref},
			Text: fmt.Sprintf("%s served a candle of %s's session of %s without a close above 0, and no other session's close stands for it", r.Ref, id, s),
		}}}
	}
	o := observation{price: &Price{Source: priceClose, Session: s, PerUnit: b.Close, From: r.Ref}}
	if b.Provisional(r.AnsweredAt) {
		o.notes = []Reason{{
			Code: "close_provisional", IDs: []string{id}, Refs: []string{r.Ref},
			Text: fmt.Sprintf("%s's close of %s, as %s served it, may yet change: %s was answered before Schwab settled the candle, "+
				"which it does by 06:00 New York the next day; schwabtx prices -symbols %s reads it again", id, s, r.Ref, r.Ref, commandSymbol(id)),
		}}
	}
	return o
}

// commandSymbol writes the symbol id as a command takes it: a $ index in
// single quotes, which a shell keeps as they are, and a ticker as it is.
func commandSymbol(id string) string {
	if strings.HasPrefix(id, "$") {
		return "'" + id + "'"
	}
	return id
}

// noRead returns the reason no_price_read of the ticker id, whose prices v
// hold no answered read that served candles; v is nil when the input holds
// none of them.
func noRead(id string, v *history.ValPrices) Reason {
	r := Reason{
		Code: "no_price_read", IDs: []string{id},
		Text: fmt.Sprintf("the store holds no read of %s's daily prices that served candles: schwabtx prices -symbols %s", id, commandSymbol(id)),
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
