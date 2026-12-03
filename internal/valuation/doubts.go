package valuation

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// The doubts of a path (D27 of the design, as R3, R4 and R7 of its
// revisions add to them), and the signs of History's option ends (D29).
// A doubt is a row that the store counts one way and that may be the
// other: a row held out that may count, a counted row that a flag or
// PENDING questions, an option's end whose sign History may have written
// wrong, or a row that an anchor fetched inside its posting window places
// by assumption. The values follow the store's counting, as Store.Flows
// does, and never a hypothesis; a doubt that no stretch settles leaves the
// days that it may change to no path.

// optionEnds are the actions of History's rows, in lower case, that end an
// option: its expiration, an assignment or an exercise, whose sign History
// writes as the file wrote it, which is not settled (D29, S3).
var optionEnds = []string{"expired", "assigned", "exercised", "exchange or exercise"}

// isOptionEnd reports whether r is a History row that ends the option id
// (D29): of an action of optionEnds, of no cash or of an amount that the
// store could not read, moving the option by a quantity that it read. Its
// sign is settled whether or not its amount is known: a row of unknown
// amount breaks the paths that it enters (unknown_row), but its quantity,
// in the sign that History wrote, would hold the option past it on the
// path from an anchor on its other side, which the checks of R2 look at
// whole, and leave days that the row does not enter to no path.
func isOptionEnd(r *row, id string, instruments map[string]history.ValInstrument) bool {
	return r.Source == "file" && slices.Contains(optionEnds, strings.ToLower(r.Kind)) && instruments[id].Kind == "option" &&
		r.moved.cash == 0 && r.moved.micros[id] != 0
}

// opens reports whether r opens a position of the option id (R2): a move of
// it whose positionEffect is OPENING, or that may open a short, as a short
// sale or an option written does; or a History Buy to Open or Sell to Open.
func opens(r *row, id string) bool {
	if k := strings.ToLower(r.Kind); r.Source == "file" && (k == "buy to open" || k == "sell to open") && r.moved.micros[id] != 0 {
		return true
	}
	return slices.ContainsFunc(r.Moves, func(m history.ValMove) bool {
		return m.Instrument == id && m.Micros != nil && *m.Micros != 0 && (m.PositionEffect == "OPENING" || m.OpensShort)
	})
}

// settleEnds settles the sign of each of a's History rows that ends an
// option (D29): the sign that brings what the rows hold of the contract to
// 0, from its first opening row on the account's rows to the end; or, when
// no opening row does, the sign against what the latest admitted anchor
// fetched before the end's posting window and of a market date on or
// before the option's expiration holds of it just before the end, by the
// rows from it. A row that neither settles keeps the sign that History
// wrote, noted on it (endUnsettled), and is a doubt, option_end_sign. Each
// is settled with the rows before it settled, in order, the quantities of
// History's rows within 50 millionths each. An end that the API sent, as
// "Removed due to Expiration", applies as sent.
func (a *account) settleEnds(instruments map[string]history.ValInstrument) {
	for i, r := range a.rows {
		var id string
		for c := range r.moved.micros {
			if isOptionEnd(r, c, instruments) {
				id = c
			}
		}
		if id == "" || len(r.moved.micros) != 1 {
			continue
		}
		q := r.moved.micros[id]
		// sign returns the sign that takes held to 0, within 50 millionths
		// for each of rows History rows that held it and for r, 0 for none.
		sign := func(held int64, rows int) int64 {
			tol := historyTolerance * int64(rows+1)
			switch {
			case abs(held+q) <= tol:
				return 1
			case abs(held-q) <= tol:
				return -1
			}
			return 0
		}
		var s int64
		first := slices.IndexFunc(a.rows[:i], func(o *row) bool { return opens(o, id) })
		if first >= 0 {
			held, rows, known := int64(0), 0, true
			for _, o := range a.rows[first:i] {
				if slices.Contains(o.idsUnknown, id) {
					known = false
				}
				held += o.moved.micros[id]
				if o.Source == "file" && o.moved.micros[id] != 0 {
					rows++
				}
			}
			if known {
				s = sign(held, rows)
			}
		}
		if s == 0 {
			s = a.endByAnchor(r, id, instruments[id].Expiration)
		}
		if s == 0 {
			r.endUnsettled = true
			continue
		}
		if s < 0 {
			r.moved.micros[id] = -q
		}
	}
}

// endByAnchor returns the sign of r, a History row that ends the option
// id, expiring on expiration, that what the latest admitted anchor of a
// fetched before r's posting window, of a market date on or before the
// expiration, held of it just before r, by the rows from it, gives (D29):
// the sign that takes that holding toward 0, 1 for the sign that History
// wrote and -1 for the other; 0 when no such anchor holds it then, beyond
// 50 millionths for each History row of it among those rows.
func (a *account) endByAnchor(r *row, id string, expiration nytime.Date) int64 {
	for _, x := range slices.Backward(a.anchors) {
		if !x.Admitted || !x.FetchedAt.Before(r.from) || expiration != "" && x.MarketDate > expiration {
			continue
		}
		// What x held, less what the rows posted by its fetch and booked on
		// or after r's day moved, and plus what those posted after it and
		// booked before r's day moved: what the account held at the end of
		// the day before r's.
		held, rows := x.held.micros[id], 0
		for _, o := range a.rows {
			if o == r || o.moved.micros[id] == 0 {
				continue
			}
			before, _ := o.postedBefore(x)
			switch {
			case before && o.Day >= r.Day:
				held -= o.moved.micros[id]
			case !before && o.Day < r.Day:
				held += o.moved.micros[id]
			default:
				continue
			}
			if o.Source == "file" {
				rows++
			}
		}
		if abs(held) <= historyTolerance*int64(rows) {
			return 0
		}
		if (held > 0) == (r.moved.micros[id] > 0) {
			return -1
		}
		return 1
	}
	return 0
}

// A doubt is a row that the store counts one way and that may be the other
// (D27): of a doubt of a row, how it may be otherwise; of posting_assumed,
// an anchor fetched inside the row's posting window, which places it by
// assumption (R4).
type doubt struct {
	r *row
	// x is, of posting_assumed, the anchor that places r by assumption; nil
	// for any other.
	x *anchor
	// reason is why the days that rest on it are missing while it is not
	// settled.
	reason Reason
	// alt is what taking r otherwise adds to what the rows do not explain
	// of a stretch between whose anchors' fetches it was posted: of a
	// doubt that moves what no instrument of the store is, such as a money
	// market fund's shares that a MONEY_MARKET row may have bought, what it
	// moves of that too (unseen), which no tolerance holds; and open says
	// that what r moved is not all known, so that nothing settles it, nor
	// any doubt that it may offset.
	alt  holdings
	open bool
	// settled says that a stretch settles it (settleDoubts).
	settled bool
}

// unseen returns the id, in a doubt's alt, of what the doubt taken
// otherwise moves that no instrument of the store is, of the kind and of
// the instrument id that it is named by: an id that no instrument has, of
// which no tolerance holds anything, so that a stretch whose rows it would
// leave unexplained agrees with the doubt taken otherwise only when another
// doubt of the stretch taken otherwise moves as much of it back.
func unseen(kind, id string) string {
	return "\x00" + kind + "\x00" + id
}

// doubtFlags are the flags that question whether a counted row counts as
// it should (D27's doubtful_row), in the order they are named: a sweep
// without its opposite is sweep_unpaired, and the rest are the flags of
// stretch.go's doubts.
var doubtFlags = []string{
	"late_api_row", "near_duplicate", "counts_differ", "missing_from_later", "absent_earlier", "not_in_files", "reversal_signs",
	"unpaired_reversal",
}

// restated is the flag that says that a counted History row's quantity may
// be on the basis of a later split than its day's (D23): another export
// shows it with another quantity. A History row linked to an API row never
// counts, whatever quantity each gives (differs_from_api), so that the API
// row's quantity is the one used: RS §3.3 shows it on its day's basis, and
// whether the API restates a quantity is S2, which is still open.
const restated = "restated_quantity"

// tdaTrade matches the description of a row of TD Ameritrade's history that
// is a trade, "TDA TRAN - Bought 100 (XYZ) @12.3400", in any case (R3), and
// gives which way it traded and the symbol.
var tdaTrade = regexp.MustCompile(`(?i)^TDA TRAN - (BOUGHT|SOLD)\b.*\((.+)\).*@`)

// maxFlips is how many doubts a stretch may hold for it to settle any of
// them: it tries each set of them taken otherwise (settle).
const maxFlips = 10

// doubtsOf finds a's doubts (D27): of each of its uncounted rows that move
// cash or shares and wait for you, waiting_row, and of each linked to an
// API row that does not count, linked_api_uncounted (R7); of its counted
// rows, an option's end whose sign nothing settles (option_end_sign), a
// row that is PENDING (pending_row), flagged by doubtFlags (doubtful_row),
// a sweep without its opposite (sweep_unpaired), a MONEY_MARKET row of
// cash without a fund's shares, whatever its category (money_market_cash,
// RH S8), a TD Ameritrade row whose description is a trade that moved no
// shares (tda_trade, R3), and a row of shares flagged symbol_unsure (R7),
// each by the first of these that it is; of each row that an admitted
// anchor of its chain places by assumption and that moved something,
// posting_assumed of the anchor (R4); and, apart, the counted rows of
// shares whose quantity may be restated (restated), which the prices step
// settles by their own price when no stretch does (quantity_basis_unknown).
// A row that moved nothing, as a History row of 0.0000 shares and no cash,
// is in no doubt: it moved less than History's places. Then it settles them
// by the stretches (settleDoubts).
func (a *account) doubtsOf() {
	for _, r := range a.uncounted {
		var code, what string
		switch r.CountedWhy {
		case "held_out":
			code, what = "waiting_row", "is held out, since the API covers its days and no API row is it"
		case "uncertain":
			code, what = "waiting_row", "waits for you, since more than one API row may be it"
		case "linked":
			code, what = "linked_api_uncounted", "is linked to an API row that does not count, so that neither counts"
		default:
			continue
		}
		if r.moved.equal(holdings{}) && !r.unknown() {
			continue
		}
		d := &doubt{r: r, alt: negated(r.moved), open: r.unknown()}
		d.reason = Reason{
			Code: code, IDs: r.idsOf(), Refs: []string{r.Ref},
			Text: fmt.Sprintf("%s, a row that does not count, %s; it may count, and no stretch whose snapshots agree shows whether it does", r.Ref, what),
		}
		a.doubts = append(a.doubts, d)
	}
	for _, r := range a.rows {
		d := a.rowDoubt(r)
		if d == nil {
			continue
		}
		if d.reason.Code == "quantity_basis_unknown" {
			a.restated = append(a.restated, d)
		} else {
			a.doubts = append(a.doubts, d)
		}
	}
	for _, x := range a.chain {
		for _, r := range x.assumed {
			if r.moved.equal(holdings{}) {
				continue
			}
			side := "after"
			if before, _ := r.postedBefore(x); before {
				side = "at or before"
			}
			x.doubts = append(x.doubts, &doubt{r: r, x: x, reason: Reason{
				Code: "posting_assumed", IDs: r.idsOf(), Refs: []string{x.Snapshot, r.Ref},
				Text: fmt.Sprintf("%s was fetched inside the posting window of %s, which it takes as posted %s its fetch by its posted date, "+
					"and no stretch whose snapshots agree shows that it was", x.Snapshot, r.Ref, side),
			}})
		}
	}
	a.settleDoubts()
}

// rowDoubt returns the doubt of r, a counted row of a that has a day, nil
// for none (doubtsOf). Taken otherwise, a row flagged by doubtFlags, a
// PENDING row and a sweep without its opposite do not count, and an
// option's end takes the other sign; a MONEY_MARKET row of cash bought or
// sold as many shares of a money market fund as it moved dollars, and a
// TD Ameritrade trade moved shares of its symbol, which way its
// description says, both unseen by any instrument of the store; a row
// flagged symbol_unsure moved another security than the one that the store
// names, unseen; and a row whose quantity may be restated moved another
// quantity, as much of its instrument unseen.
func (a *account) rowDoubt(r *row) *doubt {
	if r.unknown() {
		// It breaks every path that it enters already (unknown_row).
		return nil
	}
	d := &doubt{r: r, alt: r.moved.clone()}
	shares := len(r.moved.micros) > 0
	var code, text string
	switch {
	case r.endUnsettled:
		code = "option_end_sign"
		d.alt = holdings{}
		for id, m := range r.moved.micros {
			d.alt.addMicros(id, 2*m)
		}
		text = fmt.Sprintf("%s, a History %s row, takes the sign that History wrote, which neither an opening row of the contract "+
			"nor an anchor holding it before its expiration settles (open question S3), and no stretch whose snapshots agree shows that it is right", r.Ref, r.Kind)
	case r.Status == "PENDING":
		code = "pending_row"
		text = r.Ref + " is PENDING, so that Schwab may not have booked it, and no stretch whose snapshots agree shows that it did"
	case slices.ContainsFunc(doubtFlags, func(f string) bool { return slices.Contains(r.Flags, f) }):
		code = "doubtful_row"
		flag := doubtFlags[slices.IndexFunc(doubtFlags, func(f string) bool { return slices.Contains(r.Flags, f) })]
		if flag == "reversal_signs" {
			// Its cash has the sign of the trade it cancels: taken
			// otherwise, it is negated.
			d.alt = holdings{cash: 2 * r.moved.cash}
		}
		text = fmt.Sprintf("%s is flagged %s, so that whether it counts as it does is in doubt, and no stretch whose snapshots agree shows that it does: %s",
			r.Ref, flag, fmt.Sprintf(settles[flag], r.Ref))
	case slices.Contains(r.Flags, "unpaired_sweep"):
		code = "sweep_unpaired"
		text = fmt.Sprintf("%s is a sweep without its opposite, so that whether the cash it moved left the account's value is in doubt (open question S7), "+
			"and no stretch whose snapshots agree shows that it did", r.Ref)
	case r.Kind == "MONEY_MARKET" && !shares && r.moved.cash != 0:
		// A dollar a share, in millionths of a share.
		code, d.alt = "money_market_cash", holdings{micros: map[string]int64{unseen("money market fund", ""): -r.moved.cash * 10_000}}
		text = fmt.Sprintf("%s, a MONEY_MARKET row of cash and no fund's shares, may have moved as many shares of a money market fund (open question S8), "+
			"and no stretch whose snapshots agree shows that it did not", r.Ref)
	case slices.Contains(r.Flags, "tda_history") && tdaTrade.MatchString(r.Description) && len(r.Moves) == 0:
		m := tdaTrade.FindStringSubmatch(r.Description)
		way := int64(1_000_000)
		if strings.EqualFold(m[1], "sold") {
			way = -way
		}
		code, d.alt = "tda_trade", holdings{micros: map[string]int64{unseen("tda_trade", strings.ToUpper(strings.TrimSpace(m[2]))): way}}
		text = fmt.Sprintf("%s, a row of TD Ameritrade's history whose description is a trade, moved no shares, so that the shares it traded "+
			"may be in no row of the store (open question S12), and no stretch whose snapshots agree shows that they are", r.Ref)
	case slices.Contains(r.Flags, "symbol_unsure") && shares:
		code, d.alt = "symbol_unsure", holdings{}
		for id, m := range r.moved.micros {
			d.alt.addMicros(id, m)
			d.alt.addMicros(unseen(code, id), -m)
		}
		text = fmt.Sprintf("%s is flagged symbol_unsure: History's exports name two symbols for it, so that which security it moved is in doubt, "+
			"and no stretch whose snapshots agree shows that it moved %s", r.Ref, strings.Join(r.idsOf(), " and "))
	case slices.Contains(r.Flags, restated) && shares:
		code, d.alt = "quantity_basis_unknown", holdings{}
		for id, m := range r.moved.micros {
			d.alt.addMicros(unseen(code, id), m)
		}
		text = fmt.Sprintf("%s is flagged %s: its quantity may be on the basis of a split after its day, as another export restates it, "+
			"and neither its own price nor a stretch whose snapshots agree shows that it is on its day's", r.Ref, restated)
	default:
		return nil
	}
	if r.moved.equal(holdings{}) {
		return nil
	}
	d.reason = Reason{Code: code, IDs: r.idsOf(), Refs: []string{r.Ref}, Text: text}
	return d
}

// idsOf returns the instruments that r moved, by a known quantity or not,
// in order.
func (r *row) idsOf() []string {
	var ids []string
	for _, m := range r.Moves {
		if m.Instrument != "" && !slices.Contains(ids, m.Instrument) {
			ids = append(ids, m.Instrument)
		}
	}
	slices.Sort(ids)
	return ids
}

// settleDoubts settles a's doubts by its stretches that a carrier covers
// whole and whose snapshots agree (D27), each as the store counts it, all
// of a stretch's together (settle). A doubt that one stretch settles is no
// longer a doubt of the others, which may then settle what it offset: of
// two anchors fetched inside one row's posting window that place it alike,
// whose stretch settles neither, one is settled by a stretch to an anchor
// fetched outside the window, and then the other by their own stretch,
// whichever side of them that anchor is on. So the stretches settle again,
// in turn, until none settles one more doubt; a doubt once settled stays
// settled, so that each pass but the last settles one at least.
func (a *account) settleDoubts() {
	for more := true; more; {
		more = false
		for k, s := range a.stretches {
			if !s.Crossable || !s.Agrees {
				continue
			}
			x, y := a.chain[k], a.chain[k+1]
			if a.settle(x, y, holdings{cash: s.CashCents, micros: s.Micros}, toleranceOf(x, y, a.postedIn(x, y))) {
				more = true
			}
		}
	}
}

// settle settles the doubts of the stretch from x to y, which a carrier
// covers whole and which agrees, by what its rows do not explain, delta,
// within tol, and reports whether it settled one. Its doubts are those that
// no stretch has settled of the rows that may have been posted between x
// and y: a doubt of a row whose posting window holds neither fetch, posted
// between them (postedIn); one of a row whose posting window holds either,
// which may be; and the rows that x and y place by assumption, of which a
// placement that a stretch has settled is no longer in doubt, so that it
// offsets no other. Each of them taken otherwise adds its alt to delta, or
// takes it away, of a row that x holds and y does not (row.between), and
// widens the tolerance by 50 millionths of each instrument that it moves,
// of a History row: a row that the posting rule places at or before its
// anchor's fetch, posted after it instead, takes what it moved out of the
// anchor's opening holdings, and one placed after it puts it in, the first
// anchor's opening holdings being taken from delta and the second's added
// to it. A doubt of a row posted between the anchors, or of a row placed
// by assumption, is settled when no set of the doubts that holds it, taken
// otherwise, agrees: Schwab's own snapshots then agree with the store's
// counting of it, and with no other, however the others are taken.
// So two doubts that offset each other, as a sweep out and its opposite back
// that the store does not pair, or the purchase of a money market fund and
// its sale by two MONEY_MARKET rows, settle nothing, nor do two anchors that
// misplace one row alike, as one fetched at 00:05 and one at 09:00 of the
// day that History dates interest of the evening before; and a restated
// quantity, whose other quantity is not known, is settled only when no other
// of the doubts moves its instrument. No doubt is settled of a stretch that
// holds more than maxFlips of them, or a doubt of a row whose amount or
// quantity is not known, which may offset any of them.
func (a *account) settle(x, y *anchor, delta holdings, tol tolerance) bool {
	// flips are the doubts, each with what taking it otherwise adds to delta
	// and to the tolerance, and whether this stretch can settle it.
	type flip struct {
		d       *doubt
		effect  holdings
		widen   tolerance
		settles bool
	}
	var flips []flip
	for _, d := range slices.Concat(a.doubts, a.restated) {
		r := d.r
		_, atX := r.postedBefore(x)
		_, atY := r.postedBefore(y)
		side := r.between(x, y)
		between := !atX && !atY && side != 0
		if d.settled || !between && !atX && !atY && !r.undated {
			continue
		}
		if d.open {
			return false
		}
		effect := d.alt
		if side < 0 {
			effect = negated(d.alt)
		}
		flips = append(flips, flip{d: d, effect: effect, widen: tolerance{}.widened(r), settles: between})
	}
	for _, z := range []*anchor{x, y} {
		for _, d := range z.doubts {
			if d.settled {
				continue
			}
			before, _ := d.r.postedBefore(z)
			sign := int64(1)
			if before != (z == y) {
				sign = -1
			}
			var effect holdings
			effect.add(d.r.moved, sign)
			flips = append(flips, flip{d: d, effect: effect, widen: tolerance{}.widened(d.r), settles: true})
		}
	}
	if len(flips) == 0 || len(flips) > maxFlips {
		return false
	}
	// The parts of delta that taking a doubt otherwise can change, cash
	// first and then each instrument that one moves, or that its History
	// places widen the tolerance of: of each, delta's part and its
	// tolerance, and, of each doubt, what it adds to the part and to its
	// tolerance.
	ids := []string{""}
	for _, f := range flips {
		for _, id := range slices.Concat(slices.Collect(maps.Keys(f.effect.micros)), slices.Collect(maps.Keys(f.widen.micros))) {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	slices.Sort(ids[1:])
	part, room := make([]int64, len(ids)), make([]int64, len(ids))
	part[0], room[0] = delta.cash, tol.cash
	for k, id := range ids[1:] {
		part[k+1], room[k+1] = delta.micros[id], tol.micros[id]
	}
	// held are the doubts that a set that agrees holds.
	held := make([]bool, len(flips))
	for set := uint(1); set < 1<<len(flips); set++ {
		within := true
		for k, id := range ids {
			v, t := part[k], room[k]
			for i, f := range flips {
				if set&(1<<i) == 0 {
					continue
				}
				if k == 0 {
					v += f.effect.cash
				} else {
					v, t = v+f.effect.micros[id], t+f.widen.micros[id]
				}
			}
			if abs(v) > t {
				within = false
				break
			}
		}
		if !within {
			continue
		}
		for i := range flips {
			if set&(1<<i) != 0 {
				held[i] = true
			}
		}
	}
	settled := false
	for i, f := range flips {
		if held[i] || !f.settles {
			continue
		}
		if f.d.reason.Code == "quantity_basis_unknown" && slices.ContainsFunc(flips, func(o flip) bool {
			return o.d != f.d && slices.ContainsFunc(o.d.r.exact, func(id string) bool { return f.d.r.moved.micros[id] != 0 })
		}) {
			continue
		}
		f.d.settled, settled = true, true
	}
	return settled
}

// doubtsIn returns, of a's doubts that no stretch settles, the reasons of
// those that what a held at the end of d by x's path rests on (D27): each
// row in doubt that may enter it (row.mayEnter), an uncounted row as it
// would were it counted, which one whose posting window holds x's fetch
// may whichever day d is; and each row that x places by assumption, which
// leaves all of x's opening holdings in doubt, and every day of its paths.
func (a *account) doubtsIn(x *anchor, d nytime.Date) []Reason {
	var out []Reason
	for _, o := range x.doubts {
		if !o.settled {
			out = append(out, o.reason)
		}
	}
	for _, o := range a.doubts {
		if !o.settled && o.r.mayEnter(x, d) {
			out = append(out, o.reason)
		}
	}
	return out
}

// negated returns -h.
func negated(h holdings) holdings {
	var out holdings
	out.add(h, -1)
	return out
}
