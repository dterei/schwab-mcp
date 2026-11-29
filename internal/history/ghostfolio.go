package history

import (
	"cmp"
	"crypto/sha1" //nolint:gosec // G505: UUIDv5 is defined on SHA-1; it names, it does not protect.
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"slices"
	"strings"

	"github.com/dterei/schwab-mcp/internal/nytime"
)

// -format ghostfolio writes the ledger as Ghostfolio's JSON import takes it
// (docs/store.md "Exports"): the accounts, each with its cash at the close
// of each market date that a snapshot holds; the trades, dividends,
// interest, fees and taxes as activities; and a custom (MANUAL) asset
// profile for each security that Yahoo does not know by its ticker, such
// as an option, and for interest, fees and taxes. Ghostfolio has no
// activity for cash in or out: its cash is the accounts' balances.

// The files of -format ghostfolio, in the order written.
const (
	ghostfolioFile        = "ghostfolio.json"
	ghostfolioSkippedFile = "ghostfolio-skipped.txt"
)

// Ghostfolio's activity types and data sources (ghostfolio-format §2.4).
const (
	gfBuy      = "BUY"
	gfSell     = "SELL"
	gfDividend = "DIVIDEND"
	gfInterest = "INTEREST"
	gfFee      = "FEE"
	gfYahoo    = "YAHOO"
	gfManual   = "MANUAL"
)

// The custom profiles of cash items, each written only when used.
const (
	gfInterestSymbol = "GF_SCHWAB_INTEREST"
	gfFeesSymbol     = "GF_SCHWAB_FEES"
	gfTaxesSymbol    = "GF_SCHWAB_TAXES"
)

// gfNamespace is the namespace of the accounts' UUIDs (RFC 4122 version 5),
// made for schwabtx.
var gfNamespace = [16]byte{0x5c, 0x0e, 0x1b, 0x4d, 0x8a, 0x2f, 0x4e, 0x61, 0x9b, 0x37, 0x2d, 0x6a, 0x1f, 0x80, 0xc4, 0x93}

// The file's objects, their keys in the order written.
type (
	gfFile struct {
		Accounts      []gfAccount  `json:"accounts"`
		Activities    []gfActivity `json:"activities"`
		AssetProfiles []gfProfile  `json:"assetProfiles"`
	}
	gfAccount struct {
		Balances   []gfBalance `json:"balances"`
		Comment    string      `json:"comment"`
		Currency   string      `json:"currency"`
		ID         string      `json:"id"`
		Name       string      `json:"name"`
		PlatformID *string     `json:"platformId"`
	}
	gfBalance struct {
		Date  string      `json:"date"`
		Value json.Number `json:"value"`
	}
	gfActivity struct {
		AccountID  string      `json:"accountId"`
		Comment    string      `json:"comment"`
		Currency   string      `json:"currency"`
		DataSource string      `json:"dataSource"`
		Date       string      `json:"date"`
		Fee        json.Number `json:"fee"`
		Quantity   json.Number `json:"quantity"`
		Symbol     string      `json:"symbol"`
		Type       string      `json:"type"`
		UnitPrice  json.Number `json:"unitPrice"`
	}
	gfProfile struct {
		AssetClass    string `json:"assetClass,omitempty"`
		AssetSubClass string `json:"assetSubClass,omitempty"`
		Currency      string `json:"currency"`
		CUSIP         string `json:"cusip,omitempty"`
		DataSource    string `json:"dataSource"`
		Name          string `json:"name"`
		Symbol        string `json:"symbol"`
	}
)

// A gfBuilder makes -format ghostfolio's file of what was read.
type gfBuilder struct {
	p          *portable
	byKey      map[portableKey]*LedgerRow
	events     map[portableKey]*LedgerRow
	taken      map[portableKey]bool
	ids        map[int64]string
	activities []gfEntry
	profiles   map[string]gfProfile
	skipped    []ExportSkip
	notes      map[string]bool
}

// A gfEntry is an activity, with what orders it.
type gfEntry struct {
	day   nytime.Date
	clock string
	label string
	ref   string
	a     gfActivity
}

// ghostfolioFiles makes the files of -format ghostfolio of what was read.
func ghostfolioFiles(p *portable, _ ExportOptions) (portableOut, error) {
	b := &gfBuilder{
		p: p, byKey: map[portableKey]*LedgerRow{}, events: p.twoRowEvents(), taken: map[portableKey]bool{},
		ids: map[int64]string{}, profiles: map[string]gfProfile{}, notes: map[string]bool{},
	}
	for i := range p.rows {
		x := &p.rows[i]
		b.byKey[portableKey{x.AccountID, x.Ref}] = x
	}
	for _, s := range b.events {
		b.taken[portableKey{s.AccountID, s.Ref}] = true
	}
	f := gfFile{Accounts: []gfAccount{}, Activities: []gfActivity{}, AssetProfiles: []gfProfile{}}
	for _, a := range p.accounts {
		id := uuidV5(gfNamespace, fmt.Sprintf("schwabtx account %d %s", a.id, a.masked))
		b.ids[a.id] = id
		acc := gfAccount{
			Balances: []gfBalance{}, Comment: fmt.Sprintf("schwabtx A%d %s", a.id, a.masked), Currency: "USD",
			ID: id, Name: a.label,
		}
		for _, c := range p.cash[a.id] {
			acc.Balances = append(acc.Balances, gfBalance{Date: gfDate(c.day), Value: json.Number(formatCents(c.cents))})
		}
		if len(acc.Balances) == 0 {
			b.notes["Accounts without a snapshot in the export's days have no cash balances: Ghostfolio shows no cash "+
				"for them. Snapshots (schwabtx snapshot) give each day's cash."] = true
		}
		f.Accounts = append(f.Accounts, acc)
	}
	for i := range p.rows {
		b.row(&p.rows[i])
	}
	slices.SortStableFunc(b.activities, func(a, c gfEntry) int {
		return cmp.Or(cmp.Compare(a.day, c.day), cmp.Compare(lastIfEmpty(a.clock), lastIfEmpty(c.clock)),
			cmp.Compare(a.clock, c.clock), cmp.Compare(a.label, c.label), cmp.Compare(a.ref, c.ref))
	})
	for _, e := range b.activities {
		f.Activities = append(f.Activities, e.a)
	}
	for _, s := range slices.Sorted(func(yield func(string) bool) {
		for s := range b.profiles {
			if !yield(s) {
				return
			}
		}
	}) {
		f.AssetProfiles = append(f.AssetProfiles, b.profiles[s])
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return portableOut{}, err
	}
	var out portableOut
	out.skipped = b.skipped
	out.notes = slices.Sorted(func(yield func(string) bool) {
		for n := range b.notes {
			if !yield(n) {
				return
			}
		}
	})
	out.files = []portableFile{
		{name: ghostfolioFile, data: append(data, '\n')},
		{name: ghostfolioSkippedFile, data: b.skippedText(out.notes)},
	}
	return out, nil
}

// row maps one row of the ledger (design §3, §5.4).
func (b *gfBuilder) row(x *LedgerRow) {
	switch {
	case x.AmountCents == nil:
		b.skip(x, "inexact", "the store could not read its amount exactly; see schwabtx status -review")
		return
	case x.PairKind == "sweep":
		return
	case x.PairKind == "reversal":
		if o := b.partner(x); o != nil && opposite(x.AmountCents, o.AmountCents) && opposite(x.QuantityMicros, o.QuantityMicros) {
			if slices.Contains(x.Flags, "reversal_signs") || slices.Contains(o.Flags, "reversal_signs") {
				b.skip(x, "reversal_signs", "the cancel and the trade it cancels have one sign, so its cash counts twice; "+
					"settle it with schwabtx edit")
			}
			return
		}
	case x.PairKind == "journal" && x.PairAccountID == x.AccountID:
		return
	case x.PairKind == "journal" && b.partner(x) != nil:
		if x.QuantityMicros != nil && *x.QuantityMicros != 0 {
			b.shares(x, b.partner(x))
		}
		return // cash moves only in the balances
	}
	switch x.Category {
	case "deposit", "withdrawal", "journal", "transfer_in", "transfer_out":
		if x.QuantityMicros != nil && *x.QuantityMicros != 0 {
			b.shares(x, nil)
		}
		// Cash in or out is in the accounts' balances.
	case "buy", "sell":
		b.trade(x)
	case "dividend":
		switch a := *x.AmountCents; {
		case a < 0:
			b.skip(x, "negative_dividend", "Ghostfolio takes no negative dividend; lower or delete the dividend it reverses")
		case a > 0:
			in, ok := b.p.instrumentOf(x.SecurityKey, x.Symbol)
			if !ok {
				b.skip(x, "no_security", "the store names no security for it, and Ghostfolio needs one for a dividend")
				return
			}
			if slices.Contains(x.Flags, "return_of_capital") {
				b.notes["Returns of capital are written as dividends: Ghostfolio has no activity that lowers the cost of a "+
					"holding; their comments say which."] = true
			}
			b.add(x, gfDividend, in, "1", big.NewRat(a, 100), 0, "")
		}
	case "interest":
		switch a := *x.AmountCents; {
		case a > 0:
			b.cashItem(x, gfInterest, gfInterestSymbol, "Interest (schwabtx)", a)
		case a < 0:
			b.cashItem(x, gfFee, gfFeesSymbol, "Fees (schwabtx)", a)
		}
	case "fee":
		b.charge(x, gfFeesSymbol, "Fees (schwabtx)")
	case "tax":
		b.charge(x, gfTaxesSymbol, "Taxes (schwabtx)")
	default:
		b.other(x)
	}
}

// partner returns the row that x is paired with, when the export holds it.
func (b *gfBuilder) partner(x *LedgerRow) *LedgerRow {
	if x.PairRef == "" {
		return nil
	}
	return b.byKey[portableKey{x.PairAccountID, x.PairRef}]
}

// charge maps a fee or a tax paid as a FEE; a refund, which Ghostfolio has
// no activity for, is listed.
func (b *gfBuilder) charge(x *LedgerRow, symbol, name string) {
	switch a := *x.AmountCents; {
	case a < 0:
		b.cashItem(x, gfFee, symbol, name, a)
	case a > 0:
		b.skip(x, "refund", "Ghostfolio takes no negative fee; lower or delete the fee or tax it refunds")
	}
}

// cashItem adds an activity of cash without a security, interest or a
// fee, on the custom profile symbol.
func (b *gfBuilder) cashItem(x *LedgerRow, typ, symbol, name string, cents int64) {
	b.profiles[symbol] = gfProfile{
		AssetClass: "LIQUIDITY", AssetSubClass: "CASH", Currency: "USD", DataSource: gfManual,
		Name: name, Symbol: symbol,
	}
	in := instrument{kind: kindUnknown, symbol: symbol, multiplier: 1}
	if typ == gfFee {
		b.addOn(x, typ, symbol, gfManual, in, "0", new(big.Rat), abs(cents), "")
		return
	}
	b.addOn(x, typ, symbol, gfManual, in, "1", big.NewRat(abs(cents), 100), 0, "")
}

// trade maps a buy or a sell, by the sign of its quantity; a spread leg by
// leg; the cash of a two-row event with its shares.
func (b *gfBuilder) trade(x *LedgerRow) {
	if x.QuantityMicros == nil && slices.Contains(x.Flags, "mixed_legs") {
		b.spread(x)
		return
	}
	if s := b.events[portableKey{x.AccountID, x.Ref}]; x.QuantityMicros == nil && s != nil {
		x = withQuantity(x, s)
	}
	if x.QuantityMicros == nil || *x.QuantityMicros == 0 {
		if *x.AmountCents != 0 {
			b.other(x)
			return
		}
		b.skip(x, "zero_quantity", "it moves no shares")
		return
	}
	in, ok := b.p.instrumentOf(x.SecurityKey, x.Symbol)
	if !ok {
		b.skip(x, "no_security", "the store names no security for it")
		return
	}
	units, ok := b.units(x, in, *x.QuantityMicros)
	if !ok {
		return
	}
	// The cash of the shares, without the fees: gross, or the amount less
	// a fee charged (a fee credited, rare, is left in the price).
	fees := int64(0)
	if x.FeesCents != nil && *x.FeesCents > 0 {
		fees = *x.FeesCents
	}
	gross := abs(*x.AmountCents)
	if *x.QuantityMicros > 0 {
		gross -= fees
	} else {
		gross += fees
	}
	if gross < 0 {
		b.skip(x, "legs_mismatch", "its fees are more than its amount; see schwabtx show "+x.Ref)
		return
	}
	typ := gfBuy
	if *x.QuantityMicros < 0 {
		typ = gfSell
		b.shorts(x, b.p.legs[portableKey{x.AccountID, x.Ref}])
	}
	b.add(x, typ, in, ratText(units, 6), new(big.Rat).Quo(big.NewRat(gross, 100), units), fees, "")
}

// shorts notes a sale that opens a position: a short sale or a written
// option.
func (b *gfBuilder) shorts(x *LedgerRow, legs []LegRow) {
	kind := strings.ToLower(x.Kind)
	opening := strings.Contains(kind, "sell short") || strings.Contains(kind, "sell to open")
	for _, l := range legs {
		if l.QuantityMicros != nil && *l.QuantityMicros < 0 && l.PositionEffect == "OPENING" && l.AssetType != "CURRENCY" {
			opening = true
		}
	}
	if opening {
		b.notes["Short sales and written options are written as plain sells, and their covers as buys: Ghostfolio "+
			"holds a negative position between the two."] = true
	}
}

// spread maps a trade of several securities leg by leg; the trade's fees
// go on its first leg.
func (b *gfBuilder) spread(x *LedgerRow) {
	var fees, sum int64
	var security []LegRow
	for _, l := range b.p.legs[portableKey{x.AccountID, x.Ref}] {
		switch {
		case l.AssetType == "CURRENCY":
			if l.CashCents != nil {
				fees += *l.CashCents
			}
		case l.QuantityMicros != nil && *l.QuantityMicros != 0:
			if l.CostCents == nil {
				b.skip(x, "inexact", "a leg's cost could not be read exactly")
				return
			}
			security = append(security, l)
			sum += *l.CostCents
		}
	}
	if len(security) == 0 || sum-fees != *x.AmountCents {
		b.skip(x, "legs_mismatch", "its legs' cash does not add up to its amount; see schwabtx show "+x.Ref)
		return
	}
	type leg struct {
		typ   string
		in    instrument
		units *big.Rat
		price *big.Rat
	}
	var legs []leg
	for _, l := range security {
		in, ok := b.p.instrumentOf(l.SecurityKey, l.Symbol)
		if !ok {
			b.skip(x, "no_security", "a leg names no security")
			return
		}
		units, ok := b.units(x, in, *l.QuantityMicros)
		if !ok {
			return
		}
		typ := gfBuy
		if *l.QuantityMicros < 0 {
			typ = gfSell
			b.shorts(x, []LegRow{l})
		}
		legs = append(legs, leg{typ, in, units, new(big.Rat).Quo(big.NewRat(abs(*l.CostCents), 100), units)})
	}
	for i, l := range legs {
		fee := int64(0)
		if i == 0 {
			fee = max(fees, 0)
		}
		b.add(x, l.typ, l.in, ratText(l.units, 6), l.price, fee, fmt.Sprintf(" leg %d", i+1))
	}
}

// shares maps shares moved without cash: a pair of journals between two
// accounts as a SELL from the one that sends them and a BUY into the
// other, an unpaired move as a BUY or a SELL, each at the row's price.
// Without a price, which Ghostfolio needs, the row is listed.
func (b *gfBuilder) shares(x, o *LedgerRow) {
	in, ok := b.p.instrumentOf(x.SecurityKey, x.Symbol)
	if !ok {
		b.skip(x, "no_security", "the store names no security for it")
		return
	}
	price := x.Price
	if (price == nil || *price <= 0) && o != nil {
		price = o.Price
	}
	if price == nil || *price <= 0 {
		b.skip(x, "needs_value", "Ghostfolio needs the shares' price on that day, which the store does not have; "+
			"add the move by hand")
		return
	}
	units, ok := b.units(x, in, *x.QuantityMicros)
	if !ok {
		return
	}
	typ := gfBuy
	if *x.QuantityMicros < 0 {
		typ = gfSell
	}
	b.notes["Shares moved without cash are written as a sale from the account they leave and a buy into the one "+
		"they reach, at the price the store has, which restarts their cost in Ghostfolio."] = true
	b.add(x, typ, in, ratText(units, 6), new(big.Rat).SetFloat64(*price), 0, "")
}

// other maps a row booked other: an option's end in a History file as a
// SELL (or a written option's as a BUY) at 0; the rest listed.
func (b *gfBuilder) other(x *LedgerRow) {
	kind := strings.ToLower(x.Kind)
	in, known := b.p.instrumentOf(x.SecurityKey, x.Symbol)
	switch {
	case b.taken[portableKey{x.AccountID, x.Ref}]:
		return // written with its cash row
	case known && isOptionEnd(x, in):
		units, ok := b.units(x, in, *x.QuantityMicros)
		if !ok {
			return
		}
		typ := gfSell
		if *x.QuantityMicros > 0 {
			typ = gfBuy
		}
		b.add(x, typ, in, ratText(units, 6), new(big.Rat), 0, "")
	case slices.Contains(x.Flags, "awaits_probe"):
		b.skip(x, "awaits_probe", "a kind of row the probes have not settled; set its category with schwabtx edit")
	case isCorporateAction(kind):
		b.skip(x, "corporate_action", "a split, merger or other corporate action: add it by hand in Ghostfolio")
	case kind == "expired" || kind == "assigned" || kind == "exercised" || strings.Contains(kind, "exercise"):
		b.skip(x, "option_event", "an option's expiration, assignment or exercise: add the option's end by hand")
	default:
		b.skip(x, "other", "booked other: set its category with schwabtx edit, or add it by hand")
	}
}

// units returns the units that a quantity of in moves: contracts times the
// multiplier for an option or a future. It lists x and reports false when
// the multiplier is not known.
func (b *gfBuilder) units(x *LedgerRow, in instrument, micros int64) (*big.Rat, bool) {
	if in.multiplier == 0 {
		b.skip(x, "no_multiplier", "the store does not know how many units one contract is")
		return nil, false
	}
	if in.assumedMultiplier {
		b.notes["Options whose multiplier the store does not know are written as 100 units a contract."] = true
	}
	u := new(big.Rat).SetFrac64(abs(micros), 1e6)
	return u.Mul(u, new(big.Rat).SetFloat64(in.multiplier)), true
}

// add adds an activity of x of the security in.
func (b *gfBuilder) add(x *LedgerRow, typ string, in instrument, quantity string, price *big.Rat, fee int64, suffix string) {
	symbol, source := b.symbolOf(in)
	b.addOn(x, typ, symbol, source, in, quantity, price, fee, suffix)
}

// addOn adds an activity of x on symbol, of data source source.
func (b *gfBuilder) addOn(x *LedgerRow, typ, symbol, source string, _ instrument, quantity string, price *big.Rat, fee int64,
	suffix string,
) {
	a := b.p.account(x.AccountID)
	comment := fmt.Sprintf("[schwabtx A%d %s%s]", x.AccountID, x.Ref, suffix)
	if x.Description != "" {
		comment = x.Description + " " + comment
	}
	if typ == gfDividend && slices.Contains(x.Flags, "return_of_capital") {
		comment += " [return of capital]"
	}
	e := gfEntry{day: x.Day, label: a.label, ref: x.Ref, a: gfActivity{
		AccountID: b.ids[x.AccountID], Comment: comment, Currency: "USD", DataSource: source, Date: gfDate(x.Day),
		Fee: json.Number(formatCents(fee)), Quantity: json.Number(quantity), Symbol: symbol, Type: typ,
		UnitPrice: json.Number(ratText(price, 10)),
	}}
	if !x.Time.IsZero() {
		e.clock = x.Time.In(nytime.NewYork()).Format("15:04:05")
	}
	b.activities = append(b.activities, e)
}

// symbolOf returns the symbol and the data source of in: a stock's or a
// fund's Yahoo ticker, or a custom profile's GF_ symbol for anything else,
// whose profile it adds.
func (b *gfBuilder) symbolOf(in instrument) (string, string) {
	if in.kind == kindStock {
		return yahooTicker(in.symbol), gfYahoo
	}
	key, name, class, sub := in.symbol, in.symbol, "", ""
	switch in.kind {
	case kindOption:
		key, name, class = in.occ, in.occ, "EQUITY"
		b.notes["Options, futures, bonds and other securities that Yahoo does not know by their ticker have custom "+
			"profiles: Ghostfolio values them at their last trade's price."] = true
	case kindBond:
		key, class, sub = cmp.Or(in.cusip, in.symbol), "FIXED_INCOME", "BOND"
	case kindFuture, kindFutureOption:
		class = "COMMODITY"
	}
	symbol := "GF_SCHWAB_" + strings.Map(func(r rune) rune {
		switch {
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return r
		case r >= 'a' && r <= 'z':
			return r - 'a' + 'A'
		}
		return -1
	}, key)
	b.profiles[symbol] = gfProfile{
		AssetClass: class, AssetSubClass: sub, Currency: "USD", CUSIP: in.cusip,
		DataSource: gfManual, Name: name + " (schwabtx)", Symbol: symbol,
	}
	b.notes["Options, futures, bonds and other securities that Yahoo does not know by their ticker have custom "+
		"profiles: Ghostfolio values them at their last trade's price."] = true
	return symbol, gfManual
}

// skip lists x as left out.
func (b *gfBuilder) skip(x *LedgerRow, reason, hint string) {
	b.skipped = append(b.skipped, skipOf(b.p, x, reason, hint, false))
}

// skippedText returns ghostfolio-skipped.txt: how to import the file, the
// notes, and the rows left out.
func (b *gfBuilder) skippedText(notes []string) []byte {
	var s strings.Builder
	s.WriteString("Importing this export into Ghostfolio\n\n")
	s.WriteString("1. In Ghostfolio, open Portfolio > Activities > Import, and choose " + ghostfolioFile + ".\n")
	s.WriteString("   It makes the accounts below, with their cash balances, and the custom asset profiles.\n")
	s.WriteString("   Ghostfolio checks each Yahoo ticker as it imports, and refuses the whole file if Yahoo does not\n")
	s.WriteString("   know one, such as a delisted stock's: its dry run names it.\n\n")
	s.WriteString("2. Add by hand the rows listed below.\n\n")
	s.WriteString("Accounts: ")
	var names []string
	for _, a := range b.p.accounts {
		names = append(names, fmt.Sprintf("%q", a.label))
	}
	s.WriteString(strings.Join(names, ", ") + "\n")
	s.WriteString("\nA second import skips the activities it already holds, by their comments, and the accounts it\n")
	s.WriteString("already holds, with their balances: export the new days only (-from) to add activities.\n")
	if len(notes) > 0 {
		s.WriteString("\nNotes\n\n")
		for _, n := range notes {
			s.WriteString("- " + n + "\n")
		}
	}
	fmt.Fprintf(&s, "\nRows left out (%d)\n\n", len(b.skipped))
	for _, x := range b.skipped {
		s.WriteString(x.Line() + "\n")
	}
	return []byte(s.String())
}

// gfDate returns a day as Ghostfolio's export writes dates: midnight UTC.
func gfDate(d nytime.Date) string { return string(d) + "T00:00:00.000Z" }

// uuidV5 returns the version 5 UUID of name in namespace (RFC 4122 4.3).
func uuidV5(namespace [16]byte, name string) string {
	h := sha1.New() //nolint:gosec // G401: as uuidV5's import.
	h.Write(namespace[:])
	h.Write([]byte(name))
	var u [16]byte
	copy(u[:], h.Sum(nil))
	u[6] = u[6]&0x0f | 0x50
	u[8] = u[8]&0x3f | 0x80
	x := hex.EncodeToString(u[:])
	return x[0:8] + "-" + x[8:12] + "-" + x[12:16] + "-" + x[16:20] + "-" + x[20:32]
}
