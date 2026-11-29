package history

import (
	"bytes"
	"cmp"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/dterei/schwab-mcp/internal/nytime"
)

// -format pp writes the ledger as Portfolio Performance's CSV import takes
// it (docs/store.md "Exports"): its Account Transactions, which hold every
// row that moves cash, and its Portfolio Transactions, which hold the rows
// that move shares without cash; a template for each, which maps the
// columns by position whatever PP's language and locale; and a setup text,
// which names the accounts to make in PP and lists the rows left out.

// The files of -format pp, in the order written.
const (
	ppAccountFile       = "pp-account-transactions.csv"
	ppPortfolioFile     = "pp-portfolio-transactions.csv"
	ppAccountTemplate   = "pp-account-transactions.json"
	ppPortfolioTemplate = "pp-portfolio-transactions.json"
	ppSetupFile         = "pp-setup.txt"
)

// PP's types, as its English labels write them, which its CSV import and
// the templates take (pp-format §2.6, §2.7).
const (
	ppDeposit          = "Deposit"
	ppWithdrawal       = "Withdrawal"
	ppInterest         = "Interest"
	ppInterestCharge   = "Interest Charge"
	ppDividend         = "Dividend"
	ppFees             = "Fees"
	ppFeesRefund       = "Fees Refund"
	ppTaxes            = "Taxes"
	ppTaxRefund        = "Tax Refund"
	ppBuy              = "Buy"
	ppSell             = "Sell"
	ppTransferIn       = "Transfer (Inbound)"
	ppTransferOut      = "Transfer (Outbound)"
	ppDeliveryInbound  = "Delivery (Inbound)"
	ppDeliveryOutbound = "Delivery (Outbound)"
)

// ppAccountColumns and ppPortfolioColumns are the two CSVs' headers, in
// the order that the templates map by position.
var (
	ppAccountColumns = []string{
		"Date", "Time", "Type", "Value", "Transaction Currency", "Fees", "Taxes", "Shares", "ISIN",
		"Ticker Symbol", "Security Name", "Cash Account", "Offset Account", "Securities Account", "Note",
	}
	ppPortfolioColumns = []string{
		"Date", "Time", "Type", "Value", "Transaction Currency", "Fees", "Taxes", "Shares", "ISIN",
		"Ticker Symbol", "Security Name", "Cash Account", "Securities Account", "Offset securities account", "Note",
	}
)

// A ppRow is a row of one of the two CSVs.
type ppRow struct {
	portfolio          bool // a row of the Portfolio Transactions
	day                nytime.Date
	clock              string // HH:mm in New York, "" for none
	label              string // the account's, which orders rows of one time
	ref                string
	typ                string
	value              int64  // cents, not negative
	fees               int64  // cents, not negative
	shares             string // "" for none
	isin, ticker, name string
	// cash and offset are the deposit accounts; securities and
	// offsetSecurities the securities accounts.
	cash, offset, securities, offsetSecurities string
	note                                       string
}

// A ppBuilder makes -format pp's rows of what was read.
type ppBuilder struct {
	p        *portable
	byKey    map[portableKey]*LedgerRow
	events   map[portableKey]*LedgerRow // twoRowEvents
	taken    map[portableKey]bool       // share rows that their cash row writes
	rows     []ppRow
	skipped  []ExportSkip
	notes    map[string]bool
	sweeps   int
	reversed int
	internal int
}

// ppFiles makes the files of -format pp of what was read.
func ppFiles(p *portable, _ ExportOptions) (portableOut, error) {
	b := &ppBuilder{
		p: p, byKey: map[portableKey]*LedgerRow{}, events: p.twoRowEvents(), taken: map[portableKey]bool{},
		notes: map[string]bool{},
	}
	for i := range p.rows {
		x := &p.rows[i]
		b.byKey[portableKey{x.AccountID, x.Ref}] = x
	}
	for _, s := range b.events {
		b.taken[portableKey{s.AccountID, s.Ref}] = true
	}
	for i := range p.rows {
		b.row(&p.rows[i])
	}
	slices.SortStableFunc(b.rows, func(a, c ppRow) int {
		return cmp.Or(cmp.Compare(a.day, c.day), cmp.Compare(lastIfEmpty(a.clock), lastIfEmpty(c.clock)), cmp.Compare(a.clock, c.clock),
			cmp.Compare(a.label, c.label), cmp.Compare(a.ref, c.ref))
	})
	var out portableOut
	account, portfolio, err := b.csvs()
	if err != nil {
		return out, err
	}
	accountTemplate, err := ppTemplate("schwabtx: account transactions", "account-transaction", ppAccountColumns,
		[]string{
			"date", "time", "type", "value", "currency", "fees", "taxes", "shares", "isin", "ticker", "name", "account",
			"account2nd", "portfolio", "note",
		},
		"DEPOSIT=Deposit;REMOVAL=Withdrawal;INTEREST=Interest;INTEREST_CHARGE=Interest Charge;DIVIDENDS=Dividend;"+
			"FEES=Fees;FEES_REFUND=Fees Refund;TAXES=Taxes;TAX_REFUND=Tax Refund;BUY=Buy;SELL=Sell;"+
			"TRANSFER_IN=Transfer (Inbound);TRANSFER_OUT=Transfer (Outbound)")
	if err != nil {
		return out, err
	}
	portfolioTemplate, err := ppTemplate("schwabtx: portfolio transactions", "portfolio-transaction", ppPortfolioColumns,
		[]string{
			"date", "time", "type", "value", "currency", "fees", "taxes", "shares", "isin", "ticker", "name", "account",
			"portfolio", "portfolio2nd", "note",
		},
		"BUY=Buy;SELL=Sell;TRANSFER_IN=Transfer (Inbound);TRANSFER_OUT=Transfer (Outbound);"+
			"DELIVERY_INBOUND=Delivery (Inbound);DELIVERY_OUTBOUND=Delivery (Outbound)")
	if err != nil {
		return out, err
	}
	out.skipped = b.skipped
	out.notes = slices.Sorted(func(yield func(string) bool) {
		for n := range b.notes {
			if !yield(n) {
				return
			}
		}
	})
	out.files = []portableFile{
		{name: ppAccountFile, data: account},
		{name: ppPortfolioFile, data: portfolio},
		{name: ppAccountTemplate, data: accountTemplate},
		{name: ppPortfolioTemplate, data: portfolioTemplate},
		{name: ppSetupFile, data: b.setup(out.notes)},
	}
	return out, nil
}

// row maps one row of the ledger (design §3, §4.5).
func (b *ppBuilder) row(x *LedgerRow) {
	switch {
	case x.AmountCents == nil:
		b.skip(x, "inexact", "the store could not read its amount exactly; see schwabtx status -review", false)
		return
	case x.PairKind == "sweep":
		b.sweeps++
		return
	case x.PairKind == "reversal":
		if o := b.partner(x); o != nil && opposite(x.AmountCents, o.AmountCents) && opposite(x.QuantityMicros, o.QuantityMicros) {
			if slices.Contains(x.Flags, "reversal_signs") || slices.Contains(o.Flags, "reversal_signs") {
				b.skip(x, "reversal_signs", "the cancel and the trade it cancels have one sign, so its cash counts twice; "+
					"settle it with schwabtx edit", false)
				return
			}
			b.reversed++
			return
		}
	case x.PairKind == "journal" && x.PairAccountID == x.AccountID:
		b.internal++
		return
	case x.PairKind == "journal" && b.partner(x) != nil:
		b.journal(x, b.partner(x))
		return
	}
	switch x.Category {
	case "deposit", "withdrawal", "journal":
		if x.QuantityMicros != nil && *x.QuantityMicros != 0 {
			b.delivery(x)
			return
		}
		b.cash(x)
	case "transfer_in", "transfer_out":
		b.delivery(x)
	case "buy", "sell":
		b.trade(x)
	case "dividend":
		b.dividend(x)
	case "interest":
		b.interest(x)
	case "fee":
		b.feeOrTax(x, ppFees, ppFeesRefund)
	case "tax":
		b.feeOrTax(x, ppTaxes, ppTaxRefund)
	default:
		b.other(x)
	}
}

// partner returns the row that x is paired with, when the export holds it.
func (b *ppBuilder) partner(x *LedgerRow) *LedgerRow {
	if x.PairRef == "" {
		return nil
	}
	return b.byKey[portableKey{x.PairAccountID, x.PairRef}]
}

// opposite reports whether a and c are both nil, or each the other's
// negation.
func opposite(a, c *int64) bool {
	if a == nil || c == nil {
		return a == nil && c == nil
	}
	return *a == -*c
}

// base returns a row of the account CSV for x, of type typ and value
// value, with its day, time, account and note.
func (b *ppBuilder) base(x *LedgerRow, typ string, value int64) ppRow {
	a := b.p.account(x.AccountID)
	r := ppRow{day: x.Day, label: a.label, ref: x.Ref, typ: typ, value: abs(value), cash: a.label + " Cash", note: b.note(x, nil)}
	if !x.Time.IsZero() {
		r.clock = x.Time.In(nytime.NewYork()).Format("15:04")
	}
	return r
}

// note returns the note of x's row: its account and ref, its partner's,
// its description, and its flags that need attention.
func (b *ppBuilder) note(x, partner *LedgerRow) string {
	n := fmt.Sprintf("schwabtx A%d %s", x.AccountID, x.Ref)
	if partner != nil {
		n += fmt.Sprintf(" / A%d %s", partner.AccountID, partner.Ref)
	}
	if x.Description != "" {
		n += ": " + x.Description
	}
	var flags []string
	for _, f := range x.Flags {
		if flagSeverity(f) == attention {
			flags = append(flags, f)
		}
	}
	if len(flags) > 0 {
		n += " [flags: " + strings.Join(flags, ",") + "]"
	}
	return n
}

// cash maps a deposit, a withdrawal, or a journal of cash whose
// counterpart the export does not hold: by its sign.
func (b *ppBuilder) cash(x *LedgerRow) {
	switch a := *x.AmountCents; {
	case a > 0:
		b.rows = append(b.rows, b.base(x, ppDeposit, a))
	case a < 0:
		b.rows = append(b.rows, b.base(x, ppWithdrawal, a))
	default:
		b.skip(x, "zero_amount", "it moves no cash", false)
	}
}

// journal maps a pair of journals between two accounts that the export
// holds, once, from the side that pays: cash as a transfer between the
// deposit accounts, shares as a transfer between the securities accounts.
func (b *ppBuilder) journal(x, o *LedgerRow) {
	shares := x.QuantityMicros != nil && *x.QuantityMicros != 0
	if shares && *x.QuantityMicros > 0 || !shares && *x.AmountCents > 0 {
		return // written from the other side
	}
	other := b.p.account(o.AccountID)
	if !shares {
		if *x.AmountCents == 0 {
			b.skip(x, "zero_amount", "it moves no cash", false)
			return
		}
		r := b.base(x, ppTransferOut, *x.AmountCents)
		r.offset, r.note = other.label+" Cash", b.note(x, o)
		b.rows = append(b.rows, r)
		return
	}
	in, ok := b.p.instrumentOf(x.SecurityKey, x.Symbol)
	if !ok {
		b.skip(x, "no_security", "the store names no security for it", false)
		return
	}
	shareText, units, ok := b.units(x, in, *x.QuantityMicros)
	if !ok {
		return
	}
	r := b.base(x, ppTransferOut, 0)
	r.portfolio, r.cash = true, ""
	r.shares, r.note = shareText, b.note(x, o)
	r.securities, r.offsetSecurities = r.label, other.label
	b.security(&r, in, x)
	r.value = b.shareValue(x, o, units)
	b.rows = append(b.rows, r)
}

// delivery maps shares moved in or out without cash and without a
// counterpart in the export: a delivery.
func (b *ppBuilder) delivery(x *LedgerRow) {
	if x.QuantityMicros == nil || *x.QuantityMicros == 0 {
		b.skip(x, "zero_quantity", "it moves no shares", false)
		return
	}
	in, ok := b.p.instrumentOf(x.SecurityKey, x.Symbol)
	if !ok {
		b.skip(x, "no_security", "the store names no security for it", false)
		return
	}
	shareText, units, ok := b.units(x, in, *x.QuantityMicros)
	if !ok {
		return
	}
	typ := ppDeliveryInbound
	if *x.QuantityMicros < 0 {
		typ = ppDeliveryOutbound
	}
	r := b.base(x, typ, 0)
	r.portfolio, r.cash, r.shares, r.securities = true, "", shareText, r.label
	b.security(&r, in, x)
	r.value = b.shareValue(x, nil, units)
	b.rows = append(b.rows, r)
}

// shareValue returns the value in cents of units moved without cash: the
// row's price, or its partner's, times them; 0, with the row listed, when
// neither has one.
func (b *ppBuilder) shareValue(x, o *LedgerRow, units *big.Rat) int64 {
	price := x.Price
	if (price == nil || *price <= 0) && o != nil {
		price = o.Price
	}
	if price == nil || *price <= 0 || math.IsInf(*price, 0) || math.IsNaN(*price) {
		b.skip(x, "needs_value", "set its value in Portfolio Performance: the store has no price for the shares", true)
		return 0
	}
	v := new(big.Rat).Mul(units, new(big.Rat).SetFloat64(*price))
	return roundCents(v)
}

// trade maps a buy or a sell: by the sign of its quantity, a spread leg by
// leg.
func (b *ppBuilder) trade(x *LedgerRow) {
	legs := b.p.legs[portableKey{x.AccountID, x.Ref}]
	if x.QuantityMicros == nil && slices.Contains(x.Flags, "mixed_legs") {
		b.spread(x, legs)
		return
	}
	if s := b.events[portableKey{x.AccountID, x.Ref}]; x.QuantityMicros == nil && s != nil {
		// The cash of an event whose shares leave in a row of their own: one
		// sale of those shares for the cash.
		x = withQuantity(x, s)
	}
	if x.QuantityMicros == nil || *x.QuantityMicros == 0 {
		if *x.AmountCents != 0 {
			// Cash for shares without the shares, such as cash in lieu.
			b.other(x)
			return
		}
		b.skip(x, "zero_quantity", "it moves no shares", false)
		return
	}
	in, ok := b.p.instrumentOf(x.SecurityKey, x.Symbol)
	if !ok {
		b.skip(x, "no_security", "the store names no security for it", false)
		return
	}
	shareText, _, ok := b.units(x, in, *x.QuantityMicros)
	if !ok {
		return
	}
	fees := int64(0)
	if x.FeesCents != nil && *x.FeesCents > 0 {
		fees = *x.FeesCents
	}
	typ := ppBuy
	if *x.QuantityMicros < 0 {
		typ = ppSell
	}
	if *x.AmountCents == 0 && typ == ppBuy {
		b.skip(x, "zero_amount", "a buy of nothing for nothing; Portfolio Performance takes no buy of 0", false)
		return
	}
	r := b.base(x, typ, *x.AmountCents)
	r.fees, r.shares, r.securities = fees, shareText, r.label
	b.security(&r, in, x)
	b.shorts(x, legs, typ)
	b.rows = append(b.rows, r)
}

// shorts notes a sale that opens a position, or a buy that closes one: a
// short sale or a written option.
func (b *ppBuilder) shorts(x *LedgerRow, legs []LegRow, typ string) {
	kind := strings.ToLower(x.Kind)
	opening := strings.Contains(kind, "sell short") || strings.Contains(kind, "sell to open")
	for _, l := range legs {
		if l.QuantityMicros != nil && *l.QuantityMicros < 0 && l.PositionEffect == "OPENING" && l.AssetType != "CURRENCY" {
			opening = true
		}
	}
	if typ == ppSell && opening {
		b.notes["Short sales and written options are written as plain sells, and their covers as buys: Portfolio "+
			"Performance shows a negative holding between the two, and its check of holdings warns of it."] = true
	}
}

// spread maps a trade of several securities, leg by leg: each leg's cost
// is its value, and the trade's fees go on its first leg, so that the
// legs' cash adds up to the trade's amount.
func (b *ppBuilder) spread(x *LedgerRow, legs []LegRow) {
	var fees, sum int64
	var security []LegRow
	for _, l := range legs {
		switch {
		case l.AssetType == "CURRENCY":
			if l.CashCents != nil {
				fees += *l.CashCents
			}
		case l.QuantityMicros != nil && *l.QuantityMicros != 0:
			if l.CostCents == nil {
				b.skip(x, "inexact", "a leg's cost could not be read exactly", false)
				return
			}
			security = append(security, l)
			sum += *l.CostCents
		}
	}
	if len(security) == 0 || sum-fees != *x.AmountCents {
		b.skip(x, "legs_mismatch", "its legs' cash does not add up to its amount; see schwabtx show "+x.Ref, false)
		return
	}
	var rows []ppRow
	for i, l := range security {
		in, ok := b.p.instrumentOf(l.SecurityKey, l.Symbol)
		if !ok {
			b.skip(x, "no_security", "a leg names no security", false)
			return
		}
		shareText, _, ok := b.units(x, in, *l.QuantityMicros)
		if !ok {
			return
		}
		typ, value := ppBuy, -*l.CostCents
		if *l.QuantityMicros < 0 {
			typ, value = ppSell, *l.CostCents
		}
		r := b.base(x, typ, 0)
		if i == 0 && fees != 0 {
			if typ == ppBuy {
				value += fees
			} else {
				value -= fees
			}
			r.fees = max(fees, 0)
		}
		if value < 0 {
			b.skip(x, "legs_mismatch", "a leg's fees are more than its proceeds; see schwabtx show "+x.Ref, false)
			return
		}
		r.value, r.shares, r.securities = value, shareText, r.label
		b.security(&r, in, x)
		b.shorts(x, []LegRow{l}, typ)
		rows = append(rows, r)
	}
	b.rows = append(b.rows, rows...)
}

// units returns the shares that a quantity of in moves, as the CSV writes
// them: contracts times the multiplier for an option or a future. It lists
// x and reports false when the multiplier is not known.
func (b *ppBuilder) units(x *LedgerRow, in instrument, micros int64) (string, *big.Rat, bool) {
	if in.multiplier == 0 {
		b.skip(x, "no_multiplier", "the store does not know how many units one contract is", false)
		return "", nil, false
	}
	if in.assumedMultiplier {
		b.notes["Options whose multiplier the store does not know are written as 100 shares a contract."] = true
	}
	u := new(big.Rat).SetFrac64(abs(micros), 1e6)
	u.Mul(u, new(big.Rat).SetFloat64(in.multiplier))
	return ratText(u, 6), u, true
}

// security fills a row's security columns with in's, falling back to x's
// description for the name.
func (b *ppBuilder) security(r *ppRow, in instrument, x *LedgerRow) {
	switch in.kind {
	case kindStock:
		r.ticker = yahooTicker(in.symbol)
	case kindOption:
		r.ticker = in.occ
	case kindFuture, kindFutureOption:
		r.ticker = in.symbol
	case kindBond:
		r.isin = in.cusip
		if r.isin != "" {
			b.notes["Securities known only by a CUSIP, such as bonds, carry it in the ISIN column, as a key to match "+
				"them by; it is not an ISIN."] = true
		}
	default:
		if !strings.Contains(in.symbol, ".") {
			r.ticker = in.symbol
		}
	}
	r.name = cmp.Or(in.description, securityDescription(x), r.ticker, in.symbol)
}

// securityDescription returns x's description when it names x's security,
// as a History file's row of a trade or a holding does, and "" otherwise:
// an API row's, or a dividend's, describes the transaction.
func securityDescription(x *LedgerRow) string {
	if x.Source != "file" {
		return ""
	}
	switch x.Category {
	case "buy", "sell", "journal", "transfer_in", "transfer_out", "other":
		return x.Description
	}
	return ""
}

// dividend maps a dividend: one with a security; a negative one, which PP
// has no type for, is listed.
func (b *ppBuilder) dividend(x *LedgerRow) {
	a := *x.AmountCents
	if a < 0 {
		b.skip(x, "negative_dividend", "Portfolio Performance has no type for a dividend taken back; lower or delete the "+
			"dividend it reverses", false)
		return
	}
	if a == 0 {
		b.skip(x, "zero_amount", "it moves no cash", false)
		return
	}
	in, ok := b.p.instrumentOf(x.SecurityKey, x.Symbol)
	if !ok {
		b.skip(x, "no_security", "the store names no security for it, and Portfolio Performance needs one for a "+
			"dividend", false)
		return
	}
	r := b.base(x, ppDividend, a)
	b.security(&r, in, x)
	if slices.Contains(x.Flags, "return_of_capital") {
		b.notes["Returns of capital are written as dividends: Portfolio Performance has no type that lowers the cost "+
			"of a holding; their notes say which."] = true
		r.note += " [return of capital]"
	}
	b.rows = append(b.rows, r)
}

// interest maps interest: paid as Interest, or, with a security, as a
// bond's coupon, a dividend of it; charged as Interest Charge.
func (b *ppBuilder) interest(x *LedgerRow) {
	switch a := *x.AmountCents; {
	case a > 0:
		if in, ok := b.p.instrumentOf(x.SecurityKey, x.Symbol); ok && x.Symbol != "" {
			r := b.base(x, ppDividend, a)
			b.security(&r, in, x)
			b.rows = append(b.rows, r)
			return
		}
		b.rows = append(b.rows, b.base(x, ppInterest, a))
	case a < 0:
		b.rows = append(b.rows, b.base(x, ppInterestCharge, a))
	default:
		b.skip(x, "zero_amount", "it moves no cash", false)
	}
}

// feeOrTax maps a fee or a tax: paid as charge, refunded as refund, with
// its security when the store knows it.
func (b *ppBuilder) feeOrTax(x *LedgerRow, charge, refund string) {
	a := *x.AmountCents
	if a == 0 {
		b.skip(x, "zero_amount", "it moves no cash", false)
		return
	}
	typ := charge
	if a > 0 {
		typ = refund
	}
	r := b.base(x, typ, a)
	if in, ok := b.p.instrumentOf(x.SecurityKey, x.Symbol); ok && x.Symbol != "" {
		b.security(&r, in, x)
	}
	b.rows = append(b.rows, r)
}

// other maps a row booked other: an expiration of options in a History
// file as a delivery of nothing; the rest listed, by what they are.
func (b *ppBuilder) other(x *LedgerRow) {
	kind := strings.ToLower(x.Kind)
	in, known := b.p.instrumentOf(x.SecurityKey, x.Symbol)
	switch {
	case b.taken[portableKey{x.AccountID, x.Ref}]:
		return // written with its cash row
	case known && isOptionEnd(x, in):
		shareText, _, ok := b.units(x, in, *x.QuantityMicros)
		if !ok {
			return
		}
		typ := ppDeliveryOutbound
		if *x.QuantityMicros > 0 {
			typ = ppDeliveryInbound // a written option's end
			b.notes["A written option's expiration, assignment or exercise is a delivery in of the contracts sold, at "+
				"0: the sale that opened it was its income."] = true
		}
		r := b.base(x, typ, 0)
		r.portfolio, r.cash, r.shares, r.securities = true, "", shareText, r.label
		b.security(&r, in, x)
		b.rows = append(b.rows, r)
	case slices.Contains(x.Flags, "awaits_probe"):
		b.skip(x, "awaits_probe", "a kind of row the probes have not settled; set its category with schwabtx edit", false)
	case isCorporateAction(kind):
		b.skip(x, "corporate_action", "a split, merger or other corporate action: apply it in Portfolio Performance "+
			"(Stock split for a split), or book its shares by hand", false)
	case kind == "expired" || kind == "assigned" || kind == "exercised" || strings.Contains(kind, "exercise"):
		b.skip(x, "option_event", "an option's expiration, assignment or exercise: book the option's end by hand; "+
			"an assignment's or exercise's trade of the stock is written", false)
	default:
		b.skip(x, "other", "booked other: set its category with schwabtx edit, or book it by hand", false)
	}
}

// withQuantity returns a copy of x, a cash row of an event, with the
// quantity of s, its share row, and both refs in its note's ref.
func withQuantity(x, s *LedgerRow) *LedgerRow {
	y := *x
	y.QuantityMicros = s.QuantityMicros
	if y.SecurityKey == "" {
		y.SecurityKey = s.SecurityKey
	}
	y.Ref = x.Ref + "+" + s.Ref
	return &y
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

// skip lists x: left out, or written with a value of 0 when written.
func (b *ppBuilder) skip(x *LedgerRow, reason, hint string, written bool) {
	b.skipped = append(b.skipped, skipOf(b.p, x, reason, hint, written))
}

// skipOf returns x listed, with its account's label.
func skipOf(p *portable, x *LedgerRow, reason, hint string, written bool) ExportSkip {
	a := p.account(x.AccountID)
	return ExportSkip{
		AccountID: x.AccountID, Account: a.label, Ref: x.Ref, Day: x.Day, Category: x.Category, Kind: x.Kind,
		Symbol: x.Symbol, Description: x.Description, AmountCents: x.AmountCents, QuantityMicros: x.QuantityMicros,
		Reason: reason, Hint: hint, Written: written,
	}
}

// csvs returns the two CSVs.
func (b *ppBuilder) csvs() ([]byte, []byte, error) {
	var account, portfolio bytes.Buffer
	aw, pw := csv.NewWriter(&account), csv.NewWriter(&portfolio)
	if err := aw.Write(ppAccountColumns); err != nil {
		return nil, nil, err
	}
	if err := pw.Write(ppPortfolioColumns); err != nil {
		return nil, nil, err
	}
	for _, r := range b.rows {
		fees := ""
		if r.typ == ppBuy || r.typ == ppSell {
			fees = formatCents(r.fees)
		}
		head := []string{string(r.day), r.clock, r.typ, formatCents(r.value), "USD", fees, "", r.shares, r.isin, r.ticker, r.name}
		var err error
		if r.portfolio {
			err = pw.Write(append(head, r.cash, r.securities, r.offsetSecurities, r.note))
		} else {
			err = aw.Write(append(head, r.cash, r.offset, r.securities, r.note))
		}
		if err != nil {
			return nil, nil, err
		}
	}
	aw.Flush()
	pw.Flush()
	return account.Bytes(), portfolio.Bytes(), cmp.Or(aw.Error(), pw.Error())
}

// ppTemplate returns a PP import template ("CSV configuration") for a CSV
// of columns, mapped by position to fields, with typeFormat as its Type
// column's format: one JSON object, as the wizard's "Import
// configuration..." reads it (pp-format §3.3). Every date, amount and type
// column has a format, which PP needs.
func ppTemplate(label, target string, columns, fields []string, typeFormat string) ([]byte, error) {
	type column struct {
		Label  string `json:"label"`
		Field  string `json:"field"`
		Format string `json:"format,omitempty"`
	}
	t := struct {
		Label             string   `json:"label"`
		Target            string   `json:"target"`
		Delimiter         string   `json:"delimiter"`
		Encoding          string   `json:"encoding"`
		SkipLines         int      `json:"skipLines"`
		IsFirstLineHeader bool     `json:"isFirstLineHeader"`
		Columns           []column `json:"columns"`
	}{Label: label, Target: target, Delimiter: ",", Encoding: "UTF-8", IsFirstLineHeader: true}
	for i, c := range columns {
		col := column{Label: c, Field: fields[i]}
		switch fields[i] {
		case "date":
			col.Format = "yyyy-MM-dd"
		case "value", "fees", "taxes", "shares":
			col.Format = "0,000.00"
		case "type":
			col.Format = typeFormat
		}
		t.Columns = append(t.Columns, col)
	}
	data, err := json.MarshalIndent(t, "", "  ")
	return append(data, '\n'), err
}

// setup returns pp-setup.txt: the accounts to make in PP, the steps of the
// import, the notes, and the rows left out or written without a value.
func (b *ppBuilder) setup(notes []string) []byte {
	var s strings.Builder
	s.WriteString("Importing this export into Portfolio Performance\n\n")
	s.WriteString("1. Open or make a Portfolio Performance file; its base currency can be USD or another.\n\n")
	s.WriteString("2. Make these accounts, with exactly these names. Make each deposit account with currency USD,\n")
	s.WriteString("   then each securities account with its deposit account as its reference account:\n\n")
	for _, a := range b.p.accounts {
		fmt.Fprintf(&s, "   deposit account %q, securities account %q\n", a.label+" Cash", a.label)
	}
	s.WriteString("\n3. Portfolio Performance in a language other than English, or with a decimal comma: once, open\n")
	s.WriteString("   File > Import > CSV files, choose either CSV, then the gear button > Import configuration...,\n")
	s.WriteString("   once for " + ppAccountTemplate + " and once for " + ppPortfolioTemplate + ". They then sit\n")
	s.WriteString("   in File > Import > Templates.\n\n")
	s.WriteString("4. Import " + ppAccountFile + " as Account Transactions (or with the template\n")
	s.WriteString("   \"schwabtx: account transactions\"), then " + ppPortfolioFile + " as Portfolio\n")
	s.WriteString("   Transactions (\"schwabtx: portfolio transactions\").\n\n")
	s.WriteString("5. On the review page, leave \"Convert buy/sell into deliveries\" unticked and \"Import notes\" ticked;\n")
	s.WriteString("   leave unticked the rows it marks as possible duplicates.\n\n")
	s.WriteString("6. Book by hand, or apply with Portfolio Performance's tools, the rows listed below.\n\n")
	s.WriteString("Later exports: export only the days after the last import (-from), and import each day once.\n")
	if len(notes) > 0 {
		s.WriteString("\nNotes\n\n")
		for _, n := range notes {
			s.WriteString("- " + n + "\n")
		}
	}
	var left, unvalued []string
	for _, x := range b.skipped {
		if x.Written {
			unvalued = append(unvalued, x.Line())
		} else {
			left = append(left, x.Line())
		}
	}
	if b.sweeps+b.reversed+b.internal > 0 {
		fmt.Fprintf(&s, "\nLeft out, as they move nothing in or out of an account: %d %s within an account, "+
			"%d %s with the trades they cancel, %d %s within one account.\n", b.sweeps, plural(b.sweeps, "sweep", "sweeps"),
			b.reversed, plural(b.reversed, "cancel", "cancels"), b.internal, plural(b.internal, "journal", "journals"))
	}
	fmt.Fprintf(&s, "\nRows left out (%d)\n\n", len(left))
	for _, l := range left {
		s.WriteString(l + "\n")
	}
	fmt.Fprintf(&s, "\nRows written with a value of 0, which the store does not know (%d)\n\n", len(unvalued))
	for _, l := range unvalued {
		s.WriteString(l + "\n")
	}
	return []byte(s.String())
}

// ratText writes r, not negative, as a decimal with at most places places,
// rounded half up, without trailing zeros.
func ratText(r *big.Rat, places int) string {
	t := r.FloatString(places)
	if strings.Contains(t, ".") {
		t = strings.TrimRight(strings.TrimRight(t, "0"), ".")
	}
	return t
}

// roundCents returns r dollars in whole cents, rounded half away from zero.
func roundCents(r *big.Rat) int64 {
	c := new(big.Rat).Mul(r, big.NewRat(100, 1))
	n, _ := strconv.ParseInt(c.FloatString(0), 10, 64)
	return n
}

// lastIfEmpty is 1 for "", 0 otherwise: rows without a time go last.
func lastIfEmpty(s string) int {
	if s == "" {
		return 1
	}
	return 0
}

// abs returns |v|.
func abs(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}
