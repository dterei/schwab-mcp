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

// basisActions are the actions of History's rows, in lower case, that move
// an instrument's shares onto another basis: a split's credit, and the
// share events of D23.
var basisActions = []string{"stock split", "reverse split", "stock div dist", "spin-off"}

// tradeCategories are the categories of a row that trades, transfers or
// journals shares, which is no share event (D23) whatever its kind.
var tradeCategories = []string{"buy", "sell", "transfer_in", "transfer_out", "journal"}

// everyDay is the first day on the new basis of a split that every day
// that two reads of prices served shows, which leaves no day before it.
const everyDay nytime.Date = "9999-12-31"

// pricesOf is the prices step (D25): it returns the observations of each
// instrument that a day of accounts, the engine's accounts of in, holds as
// its place gives it, places holding each account's places of the days
// days, in order.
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
//   - An anchor's mark prices, on a day that the anchor stands for, the
//     holding of an instrument that takes no close (an option, a bond, a
//     security known by its CUSIP alone, one of no kind that the store
//     knows, or a fund that is no money market fund, whose closes are not
//     used until verified: fund_unverified), and of one that does on a
//     session that its read holds no candle of. The mark is the market value
//     of the anchor's positions of it over their quantity, long less short,
//     exactly: a contract's, its multiplier in it, as Schwab's market value
//     holds it, and a bond's such that its quantity as the anchor held it is
//     worth Schwab's value. A mark of 0 is no price (zero_mark). The other
//     days of such an instrument are unpriced.
//   - A future, or an option on one, is never priced (future): what it is
//     worth to the account is its open profit or loss, which no figure of
//     the store gives.
//
// A day before the last split or share event that moved an instrument that
// takes closes is left unpriced (basis_unhandled), mark or close: its
// quantities may then be on another basis than its closes, which the
// engine does not yet work out (D21). Such an event is a split's credit row
// or a share event's (D23), counted, of any account; or a split of its
// closes from one read to the next (history.CompareCloses).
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
	for i, a := range accounts {
		for _, p := range places[i] {
			for _, id := range slices.Sorted(maps.Keys(p.held.micros)) {
				ip := pr.ids[id]
				if ip == nil {
					ip = f.instrument(id, sessions)
					pr.ids[id] = ip
				}
				if p.path != pathAt || p.day < ip.unhandled || !ip.marked && !ip.halts[p.session] {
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
	return pr
}

// markOf returns the observation of the instrument id that x, an anchor
// that stands for the day c, gives (D25): the market value of its positions
// of id over their quantity, long less short, per unit, exactly; zero_mark
// when that value is 0, and unpriced when its sign is not the quantity's.
// It gives none when x holds no position of id, or its positions of it net
// to 0.
func markOf(x *anchor, id string, c calendarDay) (observation, bool) {
	value := new(big.Rat)
	var micros int64
	for _, v := range x.snap.Positions {
		if v.Instrument != id {
			continue
		}
		// An admitted anchor's positions have their quantities and a market
		// value that is a number.
		value.Add(value, new(big.Rat).SetFloat64(*v.MarketValue))
		micros += *v.LongMicros - *v.ShortMicros
	}
	if micros == 0 {
		return observation{}, false
	}
	if value.Sign()*cmp.Compare(micros, 0) <= 0 {
		code, text := "zero_mark", fmt.Sprintf("%s values its %s of %s at 0, which is no price", x.Snapshot, formatMicros(micros), id)
		if value.Sign() != 0 {
			code, text = "unpriced", fmt.Sprintf("%s values its %s of %s at %s, whose sign is not the quantity's, which is no price",
				x.Snapshot, formatMicros(micros), id, value.FloatString(2))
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
// prices that its counted rows moved it at, and the last split or share
// event that moved it.
type facts struct {
	in        *history.ValuationInput
	positions map[string][]position
	trades    map[string][]trade
	events    map[string]basisEvent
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

// A basisEvent is a split or a share event of an instrument (D21-D23): the
// first day on its new basis, everyDay when every day that two reads served
// shows it; the rows or reads that show it, and what they show, in a
// sentence.
type basisEvent struct {
	day  nytime.Date
	refs []string
	what string
}

// factsOf returns the facts of in, whose accounts the engine works out as
// accounts.
func factsOf(in *history.ValuationInput, accounts []*account) *facts {
	f := &facts{in: in, positions: map[string][]position{}, trades: map[string][]trade{}, events: map[string]basisEvent{}}
	for _, a := range accounts {
		for _, x := range a.anchors {
			if !x.Admitted {
				continue
			}
			for j := range x.snap.Positions {
				p := &x.snap.Positions[j]
				f.positions[p.Instrument] = append(f.positions[p.Instrument], position{x.Snapshot, p})
			}
		}
	}
	for i := range in.Rows {
		r := &in.Rows[i]
		event := r.Day != "" && (r.Source == "file" && slices.Contains(basisActions, strings.ToLower(r.Kind)) ||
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
					day: r.Day, refs: []string{r.Ref},
					what: fmt.Sprintf("%s, a %s, moved %s on %s", r.Ref, r.Kind, m.Instrument, r.Day),
				})
			}
		}
	}
	for _, id := range slices.Sorted(maps.Keys(in.Prices)) {
		for _, a := range in.Prices[id].Adjustments {
			if a.Kind != "split" {
				continue
			}
			e := basisEvent{
				day: a.Before, refs: []string{a.Older, a.Newer},
				what: fmt.Sprintf("%s's closes of %s before %s are %s's times %d/%d, as of a %d-for-%d split", a.Newer, id, a.Before, a.Older, a.Q, a.P, a.P, a.Q),
			}
			if a.Before == "" {
				e.day = everyDay
				e.what = fmt.Sprintf("%s's closes of %s are %s's times %d/%d on every day that both served, as of a %d-for-%d split", a.Newer, id, a.Older, a.Q, a.P, a.P, a.Q)
			}
			f.event(id, e)
		}
	}
	return f
}

// event keeps e as the instrument id's last split or share event when it
// is later than the last kept.
func (f *facts) event(id string, e basisEvent) {
	if last, ok := f.events[id]; !ok || e.day > last.day {
		f.events[id] = e
	}
}

// reason returns e, the last split or share event of the instrument id, as
// the reason basis_unhandled of each day before it.
func (e basisEvent) reason(id string) Reason {
	when := "before then"
	if e.day == everyDay {
		when = "on any day"
	}
	return Reason{
		Code: "basis_unhandled", IDs: []string{id}, Refs: e.refs,
		Text: fmt.Sprintf("%s: its quantities %s may be on another basis than its closes, which the series does not yet work out", e.what, when),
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
		ip.otherwise.reasons = []Reason{{
			Code: "fund_unverified", IDs: []string{id}, Refs: refs,
			Text: fmt.Sprintf("%s is a fund whose closes nothing has verified, and no money market fund, since %s: "+
				"an anchor's mark prices it, on the days that the anchor stands for", id, why),
		}}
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

// closes fills ip with the closes of the ticker id of each of sessions, in
// order, as its basis read served them, and why a session has none; and
// with the last split or share event that moved it.
func (f *facts) closes(ip *instrumentPrices, id string, sessions []nytime.Date) {
	if e, ok := f.events[id]; ok {
		ip.unhandled, ip.unhandledWhy = e.day, e.reason(id)
	}
	v := f.in.Prices[id]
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
	for _, b := range v.Bars {
		bars[b.Day] = b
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
