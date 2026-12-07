package history

import (
	"cmp"
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/dterei/schwab-mcp/internal/nytime"
)

// The plan turns the ledger's rows into moves, what each portable format
// writes in its own way: cash in or out of an account, a buy or a sale, a
// dividend, shares in or out without cash. It holds the rules that both
// formats share (design §3): which rows it can map exactly, which pairs of
// rows net to nothing, the order of the rows, and what each row moves. A
// row it cannot map exactly is listed, with why and what you can do.

// A moveKind is what a move does in its account.
type moveKind int

const (
	moveDeposit        moveKind = iota // cash in from outside the export
	moveWithdrawal                     // cash out of the export
	moveTransfer                       // cash to the account of to
	moveBuy                            // shares in for cash
	moveSell                           // shares out for cash
	moveDeliverIn                      // shares in without cash
	moveDeliverOut                     // shares out without cash
	moveShareTransfer                  // shares to the account of to
	moveDividend                       // income of a security
	moveInterest                       // interest paid to the account
	moveInterestCharge                 // interest the account paid
	moveFee                            // a fee paid
	moveFeeRefund                      // a fee refunded
	moveTax                            // a tax paid
	moveTaxRefund                      // a tax refunded
)

// A move is what a format writes for a row of the ledger, or for a part of
// one.
type move struct {
	kind moveKind
	// x is the row; for a pair of journals, the side that pays; for an
	// event of two rows, its cash row.
	x *LedgerRow
	// refs names the rows it stands for: x's ref, joined with "+" to the
	// others' when it stands for several of one account; and the leg of a
	// spread, "T1 leg 2".
	refs string
	// to is the other side of a transfer.
	to *LedgerRow
	// cents is the cash that moves, not negative: a trade's net cash, fees
	// included; a dividend's or interest's amount.
	cents int64
	// fees are a trade's fees, not negative; gross the cash of its shares
	// without them.
	fees, gross int64
	// in is the security, when sec is true.
	in  instrument
	sec bool
	// units are the shares, contracts times the multiplier, not negative.
	units *big.Rat
	// value is shares' value in cents when they move without cash; nil
	// when the store has no price for them.
	value *int64
	// valuePrice is the price per unit that value is of, when value is set.
	valuePrice *big.Rat
	// opening says that a sale opens a short position.
	opening bool
	// capital says that a dividend is, or holds, a return of capital.
	capital bool
	// note is said of it in the files, "" for nothing.
	note string
}

// A planSkip is a row left out, why, and what you can do: a format names
// itself where hint says %s.
type planSkip struct {
	x            *LedgerRow
	reason, hint string
}

// A plan is what the rows come to.
type plan struct {
	moves []move
	skips []planSkip
	// The rows left out because they move nothing in or out of an
	// account, or nothing at all.
	sweeps, reversed, internal, zero int
	// notes are what the importer should know, one a line.
	notes map[string]bool
	// short counts the sales of shares that the export did not hold, by
	// account and security, other than short sales.
	short map[shortKey]*big.Rat
}

// A shortKey names a security in an account, for plan.short.
type shortKey struct {
	account int64
	id      string
}

// ticker is a plain ticker, as Schwab writes a stock's, a fund's or an
// index's symbol without its $ (schwab's plainSymbol).
var ticker = regexp.MustCompile(`^[A-Z][A-Z0-9]{0,5}(?:[./][A-Z]{1,3})?$`)

// planRows makes the plan of what was read.
func planRows(p *portable) *plan {
	pl := &plan{notes: map[string]bool{}, short: map[shortKey]*big.Rat{}}
	rows := make([]*LedgerRow, len(p.rows))
	byKey := map[portableKey]*LedgerRow{}
	for i := range p.rows {
		rows[i] = &p.rows[i]
		byKey[portableKey{rows[i].AccountID, rows[i].Ref}] = rows[i]
	}
	newest := p.newest
	if newest == nil {
		newest = newestFirst(rows)
	}
	slices.SortStableFunc(rows, func(a, b *LedgerRow) int { return compareRows(p, newest, a, b) })
	done := map[portableKey]bool{}
	events := p.twoRowEvents()
	for _, s := range events {
		done[portableKey{s.AccountID, s.Ref}] = true
	}
	dividends := dividendGroups(p, rows)
	positions := map[string]*big.Rat{}
	pr := &planner{p: p, pl: pl, byKey: byKey, done: done, events: events, dividends: dividends, positions: positions}
	for _, x := range rows {
		if done[portableKey{x.AccountID, x.Ref}] {
			continue
		}
		pr.row(x)
	}
	for k, n := range pl.short {
		if n.Sign() > 0 {
			pl.notes[fmt.Sprintf("%s sells or moves out %s %s more than the export holds of it, such as shares bought before its first "+
				"day or before the store's history: the tool will show a short position. Export from an earlier day.",
				p.account(k.account).label, ratText(n, 6), k.id)] = true
		}
	}
	return pl
}

// A planner makes a plan, row by row in the ledger's order.
type planner struct {
	p         *portable
	pl        *plan
	byKey     map[portableKey]*LedgerRow
	done      map[portableKey]bool
	events    map[portableKey]*LedgerRow
	dividends map[portableKey][]*LedgerRow
	// positions are the units held, signed, by account and security, of
	// the moves made so far.
	positions map[string]*big.Rat
}

// compareRows orders rows as they happened, as far as the store knows: by
// day and account; an account's API rows of a day by time; a History
// file's rows of a day in the order the file lists them, backwards when it
// lists the newest first, as Schwab's do (newest); then rows that bring
// shares in before rows that take them out; then by ref.
func compareRows(p *portable, newest map[string]bool, a, b *LedgerRow) int {
	if c := cmp.Or(cmp.Compare(a.Day, b.Day), cmp.Compare(p.account(a.AccountID).label, p.account(b.AccountID).label)); c != 0 {
		return c
	}
	if c := cmp.Compare(lastIfZero(a), lastIfZero(b)); c != 0 {
		return c
	}
	if c := a.Time.Compare(b.Time); c != 0 {
		return c
	}
	pa, oa, fa := fileOrdinal(a.Ref)
	pb, ob, fb := fileOrdinal(b.Ref)
	if fa && fb && pa == pb && oa != ob {
		if newest[pa] {
			return cmp.Compare(ob, oa)
		}
		return cmp.Compare(oa, ob)
	}
	return cmp.Or(cmp.Compare(outflow(a), outflow(b)), cmp.Compare(a.Ref, b.Ref))
}

// newestFirst returns, by the prefix of their refs, the History files
// whose rows read the newest first: whose first row is of a later day
// than their last, or of the same day, as Schwab writes them.
func newestFirst(rows []*LedgerRow) map[string]bool {
	type end struct {
		ordinal int
		day     nytime.Date
	}
	first, last := map[string]end{}, map[string]end{}
	for _, x := range rows {
		prefix, n, ok := fileOrdinal(x.Ref)
		if !ok {
			continue
		}
		if f, seen := first[prefix]; !seen || n < f.ordinal {
			first[prefix] = end{n, x.Day}
		}
		if l, seen := last[prefix]; !seen || n > l.ordinal {
			last[prefix] = end{n, x.Day}
		}
	}
	out := map[string]bool{}
	for prefix, f := range first {
		out[prefix] = f.day >= last[prefix].day
	}
	return out
}

// lastIfZero is 1 for a row without a time, 0 for one with.
func lastIfZero(x *LedgerRow) int {
	if x.Time.IsZero() {
		return 1
	}
	return 0
}

// outflow is 1 for a row that takes shares out, 0 otherwise.
func outflow(x *LedgerRow) int {
	if x.QuantityMicros != nil && *x.QuantityMicros < 0 {
		return 1
	}
	return 0
}

// fileOrdinal returns a file row's ref split into its prefix and its
// place in the file, as C2d2d4d6b.10 is C2d2d4d6b and 10.
func fileOrdinal(ref string) (string, int, bool) {
	prefix, n, found := strings.Cut(ref, ".")
	if !found || !strings.HasPrefix(ref, "C") {
		return "", 0, false
	}
	i, err := strconv.Atoi(n)
	return prefix, i, err == nil
}

// dividendGroups gathers the dividends of one account, day and security
// that the store counts, such as a dividend and its adjustment, so that
// they are written as their sum: by the key of the group's first row, in
// the ledger's order. A dividend whose legs move shares is in none.
func dividendGroups(p *portable, rows []*LedgerRow) map[portableKey][]*LedgerRow {
	type key struct {
		account int64
		day     nytime.Date
		sec     string
	}
	first := map[key]*LedgerRow{}
	out := map[portableKey][]*LedgerRow{}
	for _, x := range rows {
		if x.Category != "dividend" || x.AmountCents == nil || x.PairKind != "" || x.Day == "" ||
			(x.QuantityMicros != nil && *x.QuantityMicros != 0) || slices.Contains(x.Flags, "inexact") ||
			slices.Contains(x.Flags, "late_api_row") || legShares(p, x) {
			continue
		}
		k := key{x.AccountID, x.Day, cmp.Or(x.SecurityKey, "s:"+strings.ToUpper(x.Symbol))}
		f, ok := first[k]
		if !ok {
			first[k] = x
			f = x
		}
		fk := portableKey{f.AccountID, f.Ref}
		out[fk] = append(out[fk], x)
	}
	return out
}

// row plans one row.
func (pr *planner) row(x *LedgerRow) {
	switch {
	case x.Day == "":
		pr.skip(x, "no_date", "Schwab sent no date for it; set it right with schwabtx edit, or add it by hand")
		return
	case x.AmountCents == nil || slices.Contains(x.Flags, "inexact"):
		pr.skip(x, "inexact", "the store could not read one of its values exactly; see schwabtx status -review")
		return
	case slices.Contains(x.Flags, "late_api_row"):
		pr.skip(x, "late_api_row", "an API row that may be the same transaction counts too; settle which with schwabtx edit")
		return
	}
	if pr.pair(x) {
		return
	}
	pr.alone(x)
}

// partner returns x's partner when the export holds it and maps it: counted,
// of an account exported, inside the days, and not listed by row (no day,
// inexact, a late API row).
func (pr *planner) partner(x *LedgerRow) *LedgerRow {
	if x.PairRef == "" {
		return nil
	}
	o := pr.byKey[portableKey{x.PairAccountID, x.PairRef}]
	if o == nil || o.Day == "" || o.AmountCents == nil || slices.Contains(o.Flags, "inexact") ||
		slices.Contains(o.Flags, "late_api_row") {
		return nil
	}
	return o
}

// pair plans a row that is paired with another, when the pair holds as the
// store's own rules would make it: a sweep or a cancel within an account
// that nets to nothing, or a journal between two accounts of opposite cash
// or of opposite shares of one security. It reports false for a row to be
// mapped alone: unpaired, its partner outside the export, or a pair that
// your decision made of rows that do not net.
func (pr *planner) pair(x *LedgerRow) bool {
	o := pr.partner(x)
	switch x.PairKind {
	case "reversal":
		if slices.Contains(x.Flags, "reversal_signs") || (o != nil && slices.Contains(o.Flags, "reversal_signs")) {
			pr.skip(x, "reversal_signs", "a cancel and the trade it cancels have one sign, so the cash counts twice; "+
				"settle it with schwabtx edit")
			return true
		}
		if o != nil && o.AccountID == x.AccountID && opposite(x.AmountCents, o.AmountCents) &&
			opposite(x.QuantityMicros, o.QuantityMicros) {
			pr.done[portableKey{o.AccountID, o.Ref}] = true
			pr.pl.reversed++
			return true
		}
	case "sweep":
		if o != nil && o.AccountID == x.AccountID && opposite(x.AmountCents, o.AmountCents) && noShares(x) && noShares(o) {
			pr.done[portableKey{o.AccountID, o.Ref}] = true
			pr.pl.sweeps++
			return true
		}
	case "journal":
		if o == nil {
			return false
		}
		cash := noShares(x) && noShares(o) && !legShares(pr.p, x) && !legShares(pr.p, o) && *x.AmountCents != 0 &&
			opposite(x.AmountCents, o.AmountCents)
		shares := !noShares(x) && opposite(x.QuantityMicros, o.QuantityMicros) && *x.AmountCents == 0 && *o.AmountCents == 0 &&
			sameSecurity(x, o)
		if !cash && !shares {
			return false
		}
		pr.done[portableKey{o.AccountID, o.Ref}] = true
		if x.AccountID == o.AccountID {
			pr.pl.internal++
			return true
		}
		from, to := x, o
		if cash && *x.AmountCents > 0 || shares && *x.QuantityMicros > 0 {
			from, to = o, x
		}
		if cash {
			pr.add(move{kind: moveTransfer, x: from, refs: from.Ref, to: to, cents: abs(*from.AmountCents)})
			return true
		}
		in, ok := pr.security(from)
		var units *big.Rat
		if ok {
			units, ok = pr.units(from, in, *from.QuantityMicros)
		}
		if !ok {
			// The other side is listed too, for the reason its partner was.
			last := pr.pl.skips[len(pr.pl.skips)-1]
			pr.pl.skips = append(pr.pl.skips, planSkip{x: to, reason: last.reason, hint: last.hint})
			return true
		}
		m := move{kind: moveShareTransfer, x: from, refs: from.Ref, to: to, in: in, sec: true, units: units}
		m.value, m.valuePrice = shareValue(in, units, from.Price, to.Price)
		pr.add(m)
		return true
	}
	return false
}

// noShares reports whether x moves no shares.
func noShares(x *LedgerRow) bool { return x.QuantityMicros == nil || *x.QuantityMicros == 0 }

// legShares reports whether x, without a quantity, moves shares in its
// legs: a row of two or more securities, whose quantity the ledger leaves
// empty.
func legShares(p *portable, x *LedgerRow) bool {
	if x.QuantityMicros != nil {
		return false
	}
	return slices.ContainsFunc(p.legs[portableKey{x.AccountID, x.Ref}], func(l LegRow) bool {
		return l.AssetType != "CURRENCY" && l.QuantityMicros != nil && *l.QuantityMicros != 0
	})
}

// sameSecurity reports whether x and o name one security: by key, or by
// symbol when neither has a key.
func sameSecurity(x, o *LedgerRow) bool {
	if x.SecurityKey != "" || o.SecurityKey != "" {
		return x.SecurityKey == o.SecurityKey
	}
	return x.Symbol != "" && strings.EqualFold(x.Symbol, o.Symbol)
}

// opposite reports whether a and c are both nil, or each the other's
// negation.
func opposite(a, c *int64) bool {
	if a == nil || c == nil {
		return a == nil && c == nil
	}
	return *a == -*c
}

// alone plans a row by itself: by what it moves, and its category.
func (pr *planner) alone(x *LedgerRow) {
	amount := *x.AmountCents
	if !noShares(x) {
		switch x.Category {
		case "buy", "sell", "transfer_in", "transfer_out", "journal", "deposit", "withdrawal":
			pr.shares(x)
		case "other":
			pr.other(x)
		default:
			pr.skip(x, "shape", "a "+x.Category+" that moves shares, which neither format holds; book it by hand")
		}
		return
	}
	if x.Category != "buy" && x.Category != "sell" && x.Category != "other" && legShares(pr.p, x) {
		// A buy or a sale of several securities is a spread, and a row
		// booked other is listed by what it is.
		pr.skip(x, "legs", "moves several securities in one row, which neither format maps; book it by hand")
		return
	}
	switch x.Category {
	case "buy", "sell":
		pr.cashTrade(x)
	case "deposit", "withdrawal", "journal", "transfer_in", "transfer_out":
		pr.cash(x, moveDeposit, moveWithdrawal)
	case "dividend":
		pr.dividend(x)
	case "interest":
		if amount > 0 && x.Symbol != "" {
			if in, ok := pr.p.instrumentOf(x.SecurityKey, x.Symbol); ok && in.kind == kindBond {
				pr.withFees(x, move{kind: moveDividend, x: x, refs: x.Ref, in: in, sec: true, note: "a bond's interest"})
				return
			}
		}
		pr.cash(x, moveInterest, moveInterestCharge)
	case "fee":
		pr.cash(x, moveFeeRefund, moveFee)
	case "tax":
		pr.cash(x, moveTaxRefund, moveTax)
	default:
		pr.other(x)
	}
}

// cash plans a row of cash alone: in as in, out as out, with its security
// when it names one (a fee's or a tax's); fees of its own as a fee.
func (pr *planner) cash(x *LedgerRow, in, out moveKind) {
	amount := *x.AmountCents
	if amount == 0 {
		pr.pl.zero++
		return
	}
	m := move{kind: in, x: x, refs: x.Ref}
	if amount < 0 {
		m.kind = out
	}
	if (m.kind == moveFee || m.kind == moveFeeRefund || m.kind == moveTax || m.kind == moveTaxRefund) && x.Symbol != "" {
		if s, ok := pr.p.instrumentOf(x.SecurityKey, x.Symbol); ok {
			m.in, m.sec = s, true
		}
	}
	pr.withFees(x, m)
}

// withFees adds m, a move of x's cash, at x's gross, and x's fees as a fee
// of their own, when x has fees: a wire's, say. A credit of fees stays in
// the amount.
func (pr *planner) withFees(x *LedgerRow, m move) {
	amount := *x.AmountCents
	if x.FeesCents != nil && *x.FeesCents > 0 && x.GrossCents != nil && *x.GrossCents != 0 && (*x.GrossCents > 0) == (amount >= 0) {
		m.cents = abs(*x.GrossCents)
		pr.add(m)
		pr.add(move{kind: moveFee, x: x, refs: x.Ref, cents: *x.FeesCents, note: "the fees of " + x.Ref})
		return
	}
	m.cents = abs(amount)
	pr.add(m)
}

// dividend plans a dividend with the others of its account, day and
// security: their sum, written once at the first; a sum of 0 is nothing,
// and a negative one, a dividend taken back, is listed.
func (pr *planner) dividend(x *LedgerRow) {
	group := pr.dividends[portableKey{x.AccountID, x.Ref}]
	if len(group) == 0 {
		group = []*LedgerRow{x}
	}
	var sum int64
	refs := make([]string, len(group))
	for i, d := range group {
		sum += *d.AmountCents
		refs[i] = d.Ref
		pr.done[portableKey{d.AccountID, d.Ref}] = true
	}
	switch {
	case sum == 0:
		pr.pl.zero += len(group)
		return
	case sum < 0:
		for _, d := range group {
			pr.skip(d, "negative_dividend", "a dividend taken back, which %s cannot hold; lower or delete the dividend it "+
				"takes back")
		}
		return
	}
	in, ok := pr.p.instrumentOf(x.SecurityKey, x.Symbol)
	if !ok {
		for _, d := range group {
			pr.skip(d, "no_security", "the store names no security for it, and a dividend needs one; book it by hand")
		}
		return
	}
	m := move{kind: moveDividend, x: x, refs: strings.Join(refs, "+"), cents: sum, in: in, sec: true}
	if slices.ContainsFunc(group, func(d *LedgerRow) bool { return slices.Contains(d.Flags, "return_of_capital") }) {
		m.capital, m.note = true, "a return of capital"
	}
	if len(group) > 1 {
		m.note = strings.TrimPrefix(m.note+"; the sum of "+strings.Join(refs, ", "), "; ")
	}
	pr.add(m)
}

// cashTrade plans a buy or a sale that names no shares: a spread, leg by
// leg; the cash of an event whose shares leave in a row of their own, as
// one sale; cash for a fraction of a share, listed.
func (pr *planner) cashTrade(x *LedgerRow) {
	if pr.spread(x) {
		return
	}
	if s := pr.events[portableKey{x.AccountID, x.Ref}]; s != nil {
		y := *x
		y.QuantityMicros = s.QuantityMicros
		if y.SecurityKey == "" {
			y.SecurityKey = s.SecurityKey
		}
		pr.trade(&y, x.Ref+"+"+s.Ref, "the cash of "+x.Ref+" for the shares of "+s.Ref)
		return
	}
	switch {
	case *x.AmountCents == 0:
		pr.pl.zero++
	case slices.Contains(x.Flags, "two_row_event"):
		pr.skip(x, "two_row_event", "the cash of an event whose shares leave in another row, which the store could not "+
			"find alone; book the sale by hand")
	case x.Rule == "file.proceeds":
		pr.skip(x, "cash_in_lieu", "cash for shares the row does not name, such as cash in lieu of a fraction of a "+
			"share; book it with its corporate action")
	default:
		pr.skip(x, "zero_quantity", "a trade that names no shares; see schwabtx status "+x.Ref)
	}
}

// shares plans a row that moves shares: for cash, a trade; without cash, a
// delivery; a cash of the shares' own sign, which neither format holds,
// listed.
func (pr *planner) shares(x *LedgerRow) {
	q, amount := *x.QuantityMicros, *x.AmountCents
	switch {
	case amount == 0 && (x.Category == "buy" || x.Category == "sell"):
		// A trade of nothing for nothing: shares in or out at a value of 0.
		in, ok := pr.security(x)
		if !ok {
			return
		}
		units, ok := pr.units(x, in, q)
		if !ok {
			return
		}
		zero := int64(0)
		pr.add(move{
			kind: deliveryKind(q), x: x, refs: x.Ref, in: in, sec: true, units: units, value: &zero,
			valuePrice: new(big.Rat),
		})
	case amount == 0:
		in, ok := pr.security(x)
		if !ok {
			return
		}
		units, ok := pr.units(x, in, q)
		if !ok {
			return
		}
		m := move{kind: deliveryKind(q), x: x, refs: x.Ref, in: in, sec: true, units: units}
		m.value, m.valuePrice = shareValue(in, units, x.Price, nil)
		pr.add(m)
	case (amount < 0) == (q > 0):
		pr.trade(x, x.Ref, "")
	default:
		pr.skip(x, "sign_mismatch", "its cash and its shares move the same way, as a sale whose fees are more than its "+
			"proceeds would; see schwabtx status "+x.Ref)
	}
}

// deliveryKind returns the delivery that moves a quantity of q.
func deliveryKind(q int64) moveKind {
	if q < 0 {
		return moveDeliverOut
	}
	return moveDeliverIn
}

// trade plans a buy or a sale of one security for cash: x's quantity and
// cash, standing for refs.
func (pr *planner) trade(x *LedgerRow, refs, note string) {
	in, ok := pr.security(x)
	if !ok {
		return
	}
	if x.FeesCents == nil || x.GrossCents == nil {
		pr.skip(x, "inexact", "the store could not read its fees exactly; see schwabtx status -review")
		return
	}
	q, amount := *x.QuantityMicros, *x.AmountCents
	units, ok := pr.units(x, in, q)
	if !ok {
		return
	}
	m := move{kind: moveBuy, x: x, refs: refs, in: in, sec: true, units: units, cents: abs(amount), note: note}
	if q < 0 {
		m.kind = moveSell
		m.opening = opensShort(x, pr.p.legs[portableKey{x.AccountID, x.Ref}])
	}
	if fees := *x.FeesCents; fees > 0 {
		m.fees = fees
	} else if fees < 0 {
		m.note = strings.TrimPrefix(m.note+"; a credit of fees, in the price", "; ")
	}
	m.gross = m.cents - m.fees
	if m.kind == moveSell {
		m.gross = m.cents + m.fees
	}
	if m.gross < 0 {
		pr.skip(x, "sign_mismatch", "its fees are more than its cash; see schwabtx status "+x.Ref)
		return
	}
	if accrued := bondAccrued(in, units, x.Price, m.gross); accrued > 0 {
		// A bond's cash holds the interest accrued since its last coupon,
		// which is no part of its cost or proceeds.
		m.gross -= accrued
		if m.kind == moveBuy {
			m.cents -= accrued
			pr.add(m)
			pr.add(move{kind: moveInterestCharge, x: x, refs: refs, cents: accrued, note: "the interest accrued on the bond bought"})
			return
		}
		m.cents -= accrued
		pr.add(m)
		pr.add(move{kind: moveInterest, x: x, refs: refs, cents: accrued, note: "the interest accrued on the bond sold"})
		return
	}
	pr.add(m)
}

// bondAccrued returns the interest accrued in the cash of a bond's trade:
// what its gross is over its face times its price, a percent of face; 0
// for anything else, or a difference of a tenth of the principal or more,
// which is no interest.
func bondAccrued(in instrument, units *big.Rat, price *float64, gross int64) int64 {
	if in.kind != kindBond || price == nil || *price <= 0 {
		return 0
	}
	principal := roundCents(new(big.Rat).Quo(new(big.Rat).Mul(units, new(big.Rat).SetFloat64(*price)), big.NewRat(100, 1)))
	diff := gross - principal
	if diff <= 0 || diff*10 >= principal {
		return 0
	}
	return diff
}

// opensShort reports whether x, a sale, opens a short position: a short
// sale or an option written.
func opensShort(x *LedgerRow, legs []LegRow) bool {
	kind := strings.ToLower(x.Kind)
	if strings.Contains(kind, "sell short") || strings.Contains(kind, "sell to open") {
		return true
	}
	for _, l := range legs {
		if l.QuantityMicros != nil && *l.QuantityMicros < 0 && l.PositionEffect == "OPENING" && l.AssetType != "CURRENCY" {
			return true
		}
	}
	return false
}

// spread plans a trade of several securities, leg by leg, and reports
// whether x is one: a buy or a sale without a quantity, of two or more
// legs of securities. Each leg's cash is its cost; the trade's fees go on
// one leg, the buy of the largest cost, else the sale of the largest, so
// that the legs' cash adds up to the trade's.
func (pr *planner) spread(x *LedgerRow) bool {
	if x.QuantityMicros != nil {
		return false
	}
	var fees int64
	var legs []LegRow
	for _, l := range pr.p.legs[portableKey{x.AccountID, x.Ref}] {
		switch {
		case l.AssetType == "CURRENCY":
			if l.CostCents != nil {
				fees -= *l.CostCents
			}
		case l.QuantityMicros != nil || l.CostCents != nil:
			legs = append(legs, l)
		}
	}
	if len(legs) < 2 {
		return false
	}
	var sum int64
	for _, l := range legs {
		if l.QuantityMicros == nil || *l.QuantityMicros == 0 || l.CostCents == nil {
			pr.skip(x, "inexact", "a leg's quantity or cost could not be read exactly; see schwabtx status "+x.Ref)
			return true
		}
		sum += *l.CostCents
	}
	if slices.Contains(x.Flags, "legs_mismatch") || sum-fees != *x.AmountCents {
		pr.skip(x, "legs_mismatch", "its legs' cash does not add up to its amount; see schwabtx status "+x.Ref)
		return true
	}
	carrier := -1 // the leg that takes the fees
	for _, buy := range []bool{true, false} {
		for i, l := range legs {
			if (*l.QuantityMicros > 0) == buy && (carrier < 0 || abs(*l.CostCents) > abs(*legs[carrier].CostCents)) {
				carrier = i
			}
		}
		if carrier >= 0 {
			break
		}
	}
	var moves []move
	for i, l := range legs {
		in, ok := pr.p.instrumentOf(l.SecurityKey, l.Symbol)
		if !ok {
			pr.skip(x, "no_security", "a leg names no security; book it by hand")
			return true
		}
		if in.kind == kindFuture {
			pr.skip(x, "future", "a leg is a future, whose position neither format holds; its daily settlement moves cash")
			return true
		}
		units, ok := pr.units(x, in, *l.QuantityMicros)
		if !ok {
			return true
		}
		q, cost := *l.QuantityMicros, *l.CostCents
		if (cost < 0) != (q > 0) && cost != 0 {
			pr.skip(x, "sign_mismatch", "a leg's cash and shares move the same way; see schwabtx status "+x.Ref)
			return true
		}
		m := move{
			kind: moveBuy, x: x, refs: fmt.Sprintf("%s leg %d", x.Ref, i+1), in: in, sec: true, units: units,
			cents: abs(cost), gross: abs(cost),
		}
		if q < 0 {
			m.kind = moveSell
			m.opening = opensShort(x, []LegRow{l})
		}
		if i == carrier && fees != 0 {
			// Fees charged are the leg's fees; a credit of fees, rare, goes
			// in its price.
			if m.kind == moveBuy {
				m.cents = abs(cost) + fees
			} else {
				m.cents = abs(cost) - fees
			}
			if fees > 0 {
				m.fees = fees
			} else {
				m.gross, m.note = m.cents, "a credit of fees, in the price"
			}
			if m.cents < 0 {
				pr.skip(x, "sign_mismatch", "its fees are more than the cash of the leg that takes them; see schwabtx status "+x.Ref)
				return true
			}
		}
		moves = append(moves, m)
	}
	for _, m := range moves {
		pr.add(m)
	}
	return true
}

// other plans a row booked other: a History file's expiration, assignment
// or exercise of an option that the export holds, as the contracts gone;
// the rest listed, by what they are.
func (pr *planner) other(x *LedgerRow) {
	kind := strings.ToLower(x.Kind)
	in, known := pr.p.instrumentOf(x.SecurityKey, x.Symbol)
	switch {
	case known && isOptionEnd(x, in):
		units, ok := pr.units(x, in, *x.QuantityMicros)
		if !ok {
			return
		}
		// The file's sign is not settled: the end must bring the position
		// the export holds toward zero, and not past it.
		held := pr.position(x.AccountID, in)
		q := new(big.Rat).Set(units)
		if *x.QuantityMicros < 0 {
			q.Neg(q)
		}
		if held.Sign() == 0 || held.Sign() == q.Sign() || new(big.Rat).Abs(held).Cmp(units) < 0 {
			pr.skip(x, "expired_sign", "the export does not hold the contracts it ends, or holds them the other way; "+
				"book the option's end by hand")
			return
		}
		// The contracts leave at a value of 0: a long option's end out, a
		// written one's in.
		zero := int64(0)
		m := move{
			kind: moveDeliverOut, x: x, refs: x.Ref, in: in, sec: true, units: units, value: &zero,
			valuePrice: new(big.Rat), note: "the option's end (" + kind + "); its premium is not carried into a trade of the stock",
		}
		if held.Sign() < 0 {
			m.kind = moveDeliverIn
		}
		pr.add(m)
	case slices.Contains(x.Flags, "awaits_probe"):
		pr.skip(x, "awaits_probe", "a kind of row the probes have not settled; set its category with schwabtx edit")
	case kind == "expired" || kind == "assigned" || kind == "exercised" || strings.Contains(kind, "exercise"):
		pr.skip(x, "option_event", "an option's expiration, assignment or exercise; book the option's end by hand")
	case isCorporateAction(kind):
		pr.skip(x, "corporate_action", "a split, merger or other corporate action, which %s cannot import; apply it "+
			"there by hand. A History file may already show quantities as after a split (flag restated_quantity)")
	case x.Rule == "file.sweep" || x.Rule == "journal.sweep":
		pr.skip(x, "sweep", "a sweep without its opposite: cash moved between the account and a sweep, which the export "+
			"cannot tell from cash in or out")
	case *x.AmountCents == 0 && noShares(x) && !legShares(pr.p, x):
		pr.pl.zero++
	default:
		pr.skip(x, "other", "booked other: set its category with schwabtx edit, or book it by hand")
	}
}

// isCorporateAction reports whether a History file's action, in lower
// case, is a corporate action's.
func isCorporateAction(kind string) bool {
	for _, k := range []string{
		"split", "stock div", "spin", "merger", "name change", "conversion", "redemption",
		"cash in lieu", "exchange", "reorg", "tender",
	} {
		if strings.Contains(kind, k) {
			return true
		}
	}
	return false
}

// security returns x's security; it lists x and reports false for none,
// and for a future, whose position neither format holds.
func (pr *planner) security(x *LedgerRow) (instrument, bool) {
	in, ok := pr.p.instrumentOf(x.SecurityKey, x.Symbol)
	switch {
	case !ok:
		pr.skip(x, "no_security", "the store names no security for it; book it by hand")
		return in, false
	case in.kind == kindFuture:
		pr.skip(x, "future", "a future, whose position neither format holds; its daily settlement moves cash")
		return in, false
	}
	return in, true
}

// units returns the units that a quantity of in moves; it lists x and
// reports false when the store does not know how many units a contract is.
func (pr *planner) units(x *LedgerRow, in instrument, micros int64) (*big.Rat, bool) {
	if in.multiplier == 0 {
		pr.skip(x, "no_multiplier", "the store does not know how many units one contract is; book it by hand")
		return nil, false
	}
	if in.assumedMultiplier {
		pr.pl.notes["Options whose multiplier the store does not know are written as 100 units a contract."] = true
	}
	u := new(big.Rat).SetFrac64(abs(micros), 1e6)
	return u.Mul(u, new(big.Rat).SetFloat64(in.multiplier)), true
}

// shareValue returns the value in cents of units of in moved without cash,
// and the price per unit it is of: at the first price > 0 of prices, a
// bond's a percent of its face; nil when there is none.
func shareValue(in instrument, units *big.Rat, prices ...*float64) (*int64, *big.Rat) {
	for _, p := range prices {
		if p == nil || *p <= 0 {
			continue
		}
		price := new(big.Rat).SetFloat64(*p)
		if price == nil {
			continue
		}
		if in.kind == kindBond {
			price.Quo(price, big.NewRat(100, 1))
		}
		v := roundCents(new(big.Rat).Mul(units, price))
		return &v, price
	}
	return nil, nil
}

// add adds a move, and keeps the positions it changes.
func (pr *planner) add(m move) {
	pr.pl.moves = append(pr.pl.moves, m)
	if !m.sec || m.units == nil {
		return
	}
	change := func(account int64, sign int) {
		k := positionKey(account, m.in)
		held := pr.position(account, m.in)
		before := new(big.Rat).Set(held)
		if sign < 0 {
			held.Sub(held, m.units)
		} else {
			held.Add(held, m.units)
		}
		pr.positions[k] = held
		// A sale below nothing, other than a short sale: the export does
		// not hold what it sells.
		if sign < 0 && held.Sign() < 0 && !m.opening {
			short := new(big.Rat).Neg(held)
			if before.Sign() < 0 {
				short.Sub(short, new(big.Rat).Neg(before))
			}
			if short.Sign() > 0 {
				sk := shortKey{account, m.in.id()}
				n := pr.pl.short[sk]
				if n == nil {
					n = new(big.Rat)
				}
				pr.pl.short[sk] = n.Add(n, short)
			}
		}
	}
	switch m.kind {
	case moveBuy, moveDeliverIn:
		change(m.x.AccountID, 1)
	case moveSell, moveDeliverOut:
		change(m.x.AccountID, -1)
	case moveShareTransfer:
		change(m.x.AccountID, -1)
		change(m.to.AccountID, 1)
	}
}

// position returns the units of in that the account holds, by the moves
// made so far.
func (pr *planner) position(account int64, in instrument) *big.Rat {
	if n, ok := pr.positions[positionKey(account, in)]; ok {
		return n
	}
	return new(big.Rat)
}

// positionKey names a security in an account, as positions keeps it: its
// account's ref and the security's id.
func positionKey(account int64, in instrument) string {
	return fmt.Sprintf("A%d %s", account, in.id())
}

// skip lists x; with the cash row of an event of two rows, its share row
// too, which the plan holds for it and would otherwise leave out unsaid.
func (pr *planner) skip(x *LedgerRow, reason, hint string) {
	pr.pl.skips = append(pr.pl.skips, planSkip{x: x, reason: reason, hint: hint})
	if s := pr.events[portableKey{x.AccountID, x.Ref}]; s != nil {
		pr.pl.skips = append(pr.pl.skips, planSkip{x: s, reason: reason, hint: hint})
	}
}
