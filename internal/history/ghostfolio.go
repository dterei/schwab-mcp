package history

import (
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
// profile for each security that Yahoo would not find by its ticker, such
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

// gfMaxBytes is the largest body Ghostfolio takes (ghostfolio-format §2.1).
const gfMaxBytes = 10 << 20

// gfNamespace is the namespace of the UUIDs (RFC 4122 version 5) of the
// accounts and of the custom profiles, made for schwabtx.
var gfNamespace = [16]byte{0x5c, 0x0e, 0x1b, 0x4d, 0x8a, 0x2f, 0x4e, 0x61, 0x9b, 0x37, 0x2d, 0x6a, 0x1f, 0x80, 0xc4, 0x93}

// The file's objects, their keys in the order written. Each holds only the
// keys Ghostfolio's import takes, which refuses any other.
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

// A gfRenderer makes -format ghostfolio's file of a plan.
type gfRenderer struct {
	p        *portable
	o        ExportOptions
	ids      map[int64]string
	delisted map[string]bool
	// before is the first day of each security's moves before the
	// export's first day, by id (movedBefore).
	before     map[string]nytime.Date
	activities []gfActivity
	profiles   map[string]gfProfile
	yahoo      map[string]bool
	// capital are the comments of the dividends that are returns of
	// capital.
	capital []string
	skipped []ExportSkip
	notes   map[string]bool
}

// ghostfolioFiles makes the files of -format ghostfolio of what was read.
func ghostfolioFiles(p *portable, o ExportOptions) (portableOut, error) {
	pl := planRows(p)
	r := &gfRenderer{
		p: p, o: o, ids: map[int64]string{}, delisted: delisted(p), before: movedBefore(p, o.From),
		profiles: map[string]gfProfile{}, yahoo: map[string]bool{}, notes: pl.notes,
	}
	for _, s := range pl.skips {
		r.skipped = append(r.skipped, skipOf(p, s.x, s.reason, toolHint(s.hint, "Ghostfolio"), false))
	}
	f := gfFile{Accounts: []gfAccount{}, Activities: []gfActivity{}, AssetProfiles: []gfProfile{}}
	for _, a := range p.accounts {
		r.ids[a.id] = uuidV5(gfNamespace, fmt.Sprintf("schwabtx account %d %s", a.id, a.masked))
		f.Accounts = append(f.Accounts, r.account(a))
	}
	for _, m := range pl.moves {
		r.move(m)
	}
	if len(r.capital) > 0 {
		// An activity's comment names only its rows, so that a later import
		// finds it again: the note says which they are.
		r.notes["Returns of capital are written as dividends, as income: neither tool takes an activity that lowers "+
			"a holding's cost. They are the dividends commented "+strings.Join(r.capital, ", ")+"."] = true
	}
	f.Activities = append(f.Activities, r.activities...)
	for _, s := range sortedNotes(func() map[string]bool {
		keys := map[string]bool{}
		for s := range r.profiles {
			keys[s] = true
		}
		return keys
	}()) {
		f.AssetProfiles = append(f.AssetProfiles, r.profiles[s])
	}
	r.notes["Ghostfolio sets an account's cash only when the import makes the account: a later import adds new "+
		"activities, not cash. Update the balances in Ghostfolio, or delete the account's activities and the account "+
		"before importing it again."] = true
	r.notes["A dividend is written as a quantity of 1 at its amount: do not use Ghostfolio's Import dividends on "+
		"these holdings, which would add each dividend again."] = true
	r.notes["Balances are dated midnight UTC, as Ghostfolio writes them: a Ghostfolio server whose time zone is "+
		"behind UTC shows each a day early. Activities are dated about noon UTC, which a server from UTC-11 to UTC+11 "+
		"reads as their day; one at UTC+12 or later reads the next day."] = true
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return portableOut{}, err
	}
	data = append(data, '\n')
	if len(data) > gfMaxBytes {
		r.notes[fmt.Sprintf("The file is %d bytes, over the 10 MB that Ghostfolio takes: export fewer days at once "+
			"(-from, -to).", len(data))] = true
	}
	var out portableOut
	out.skipped = r.skipped
	out.notes = sortedNotes(r.notes)
	out.files = []portableFile{
		{name: ghostfolioFile, data: data},
		{name: ghostfolioSkippedFile, data: r.skippedText(len(f.Activities), out.notes)},
	}
	return out, nil
}

// account returns the account a, with its cash at each market date that a
// snapshot holds, but those of a margin account whose cash figure leaves
// out its debit or its short sales.
func (r *gfRenderer) account(a portableAccount) gfAccount {
	acc := gfAccount{
		Balances: []gfBalance{}, Comment: fmt.Sprintf("schwabtx A%d %s", a.id, a.masked), Currency: "USD",
		ID: r.ids[a.id], Name: a.label + " (schwabtx)",
	}
	if a.nickname != "" {
		acc.Comment += ", at Schwab " + a.nickname
	}
	var margin []string
	for _, c := range r.p.cash[a.id] {
		if c.margin {
			margin = append(margin, string(c.day))
			continue
		}
		acc.Balances = append(acc.Balances, gfBalance{Date: gfDate(c.day), Value: json.Number(formatCents(c.cents))})
	}
	if len(margin) > 0 {
		r.notes[fmt.Sprintf("%s: no cash is written for %d %s, whose snapshots' cash leaves out a margin debit or short "+
			"sales: %s.", a.label, len(margin), plural(len(margin), "date", "dates"), strings.Join(margin, ", "))] = true
	}
	if len(acc.Balances) == 0 {
		r.notes[a.label+": no snapshot in the export's days gives its cash, so Ghostfolio shows none. Snapshots "+
			"(schwabtx snapshot) give each day's cash."] = true
	} else {
		r.notes["Ghostfolio's cash comes only from the balances, at the snapshots' dates: none before the first, and "+
			"none of the trades between two until the next, so its value between snapshots is off by those trades."] = true
	}
	return acc
}

// move adds the activities of a move.
func (r *gfRenderer) move(m move) {
	switch m.kind {
	case moveDeposit, moveWithdrawal, moveTransfer:
		// Cash in and out is in the balances.
	case moveBuy, moveSell:
		typ := gfBuy
		if m.kind == moveSell {
			typ = gfSell
			if m.opening {
				r.notes["Short sales and written options are written as plain sales, and their covers as buys: "+
					"Ghostfolio holds a negative position between the two."] = true
			}
		}
		r.add(m, m.x, typ, m.in, ratText(m.units, 6), new(big.Rat).Quo(big.NewRat(m.gross, 100), m.units), m.fees)
	case moveDeliverIn, moveDeliverOut:
		typ := gfBuy
		if m.kind == moveDeliverOut {
			typ = gfSell
		}
		price := m.valuePrice
		if price == nil {
			price = new(big.Rat)
			hint := "written at a price of 0, as Ghostfolio counts the shares' cost: edit it there"
			if m.kind == moveDeliverOut {
				hint = "written as a sale at a price of 0, which Ghostfolio books as a loss of the shares' whole cost: " +
					"edit the price there"
			}
			r.skipped = append(r.skipped, skipOf(r.p, m.x, "needs_value", hint+". An edited activity is no longer "+
				"found again by a later import", true))
		}
		r.add(m, m.x, typ, m.in, ratText(m.units, 6), price, 0)
	case moveShareTransfer:
		if m.valuePrice == nil {
			for _, x := range []*LedgerRow{m.x, m.to} {
				r.skipped = append(r.skipped, skipOf(r.p, x, "needs_value", "shares moved between your accounts, which "+
					"Ghostfolio needs a price for, and the store has none; add the sale and the buy by hand", false))
			}
			return
		}
		r.notes["Shares moved between your accounts are written as a sale from the one they leave and a buy into "+
			"the other, at the price the store has, which restarts their cost in Ghostfolio."] = true
		r.add(m, m.x, gfSell, m.in, ratText(m.units, 6), m.valuePrice, 0)
		r.add(m, m.to, gfBuy, m.in, ratText(m.units, 6), m.valuePrice, 0)
	case moveDividend:
		r.add(m, m.x, gfDividend, m.in, "1", big.NewRat(m.cents, 100), 0)
		if m.capital {
			r.capital = append(r.capital, r.activities[len(r.activities)-1].Comment)
		}
	case moveInterest:
		r.cashItem(m, gfInterest, "interest", "Interest (schwabtx)")
	case moveInterestCharge, moveFee:
		r.cashItem(m, gfFee, "fees", "Fees (schwabtx)")
	case moveTax:
		r.cashItem(m, gfFee, "taxes", "Taxes (schwabtx)")
	case moveFeeRefund, moveTaxRefund:
		r.skipped = append(r.skipped, skipOf(r.p, m.x, "refund", "Ghostfolio takes no negative fee; lower or delete the "+
			"fee or tax it refunds", false))
	}
}

// cashItem adds an activity of cash without a security, interest or a
// fee, on the custom profile of its kind.
func (r *gfRenderer) cashItem(m move, typ, kind, name string) {
	symbol := uuidV5(gfNamespace, "schwabtx "+kind)
	// No asset class: Ghostfolio's own fees and interest have none, and
	// its cash holdings are its own.
	r.profiles[symbol] = gfProfile{Currency: "USD", DataSource: gfManual, Name: name, Symbol: symbol}
	a := r.activity(m, m.x, typ)
	a.DataSource, a.Symbol = gfManual, symbol
	if typ == gfFee {
		a.Fee, a.Quantity, a.UnitPrice = json.Number(formatCents(m.cents)), "0", "0"
	} else {
		a.Fee, a.Quantity, a.UnitPrice = "0.00", "1", json.Number(formatCents(m.cents))
	}
	r.activities = append(r.activities, a)
}

// add adds an activity of m, in x's account, of the security in.
func (r *gfRenderer) add(m move, x *LedgerRow, typ string, in instrument, quantity string, price *big.Rat, fee int64) {
	a := r.activity(m, x, typ)
	a.Symbol, a.DataSource = r.symbolOf(in)
	a.Quantity, a.UnitPrice, a.Fee = json.Number(quantity), json.Number(priceText(price)), json.Number(formatCents(fee))
	r.activities = append(r.activities, a)
}

// activity returns an activity of m in x's account, of type typ: its
// account, its date, and its comment, which names its rows and nothing
// that a later export could write otherwise, so that Ghostfolio finds it
// again.
func (r *gfRenderer) activity(m move, x *LedgerRow, typ string) gfActivity {
	refs := m.refs
	if x != m.x {
		refs = x.Ref
	}
	return gfActivity{
		AccountID: r.ids[x.AccountID], Comment: fmt.Sprintf("schwabtx A%d %s", x.AccountID, refs),
		Currency: "USD", Date: gfDateTime(x), Type: typ,
	}
}

// symbolOf returns the symbol and the data source of in: a stock's or a
// fund's ticker, as Yahoo writes it, which Ghostfolio checks with Yahoo as
// it imports; for anything else, and for a stock that left the market or
// that -ghostfolio-manual names, a custom profile's UUID, whose profile it
// adds.
func (r *gfRenderer) symbolOf(in instrument) (string, string) {
	if in.kind == kindStock && !r.delisted[in.id()] && !r.manual(in) {
		t := yahooTicker(in.symbol)
		r.yahoo[t] = true
		return t, gfYahoo
	}
	class, sub, name := "", "", in.symbol
	switch in.kind {
	case kindOption:
		class, name = "EQUITY", in.occ
	case kindBond:
		class, sub, name = "FIXED_INCOME", "BOND", in.cusip
	case kindCUSIP:
		name = in.cusip
	case kindStock:
		class = "EQUITY"
	}
	symbol := uuidV5(gfNamespace, "schwabtx security "+in.id())
	r.profiles[symbol] = gfProfile{
		AssetClass: class, AssetSubClass: sub, Currency: "USD", CUSIP: in.cusip,
		DataSource: gfManual, Name: name + " (schwabtx)", Symbol: symbol,
	}
	r.notes["Options, bonds, delisted stocks and other securities that Yahoo would not find by their ticker have "+
		"custom profiles: Ghostfolio values them at their last trade's price."] = true
	if day, ok := r.before[in.id()]; ok && in.kind == kindStock && r.delisted[in.id()] {
		// An export made before the store knew of the stock's removal wrote
		// it on Yahoo's ticker.
		r.notes[fmt.Sprintf("%s is written on a custom profile, as its last move in the store is the removal of its "+
			"shares by a corporate action, and the store holds moves of its shares from %s, before the export's first "+
			"day: activities that an earlier export wrote on its Yahoo ticker, %s, stay there in Ghostfolio. Delete them "+
			"there, and import an export from %s, which writes them on the custom profile.",
			in.symbol, day, yahooTicker(in.symbol), day)] = true
	}
	return symbol, gfManual
}

// manual reports whether -ghostfolio-manual names in, or all.
func (r *gfRenderer) manual(in instrument) bool {
	for _, s := range r.o.Manual {
		if strings.EqualFold(s, "all") || strings.EqualFold(s, in.symbol) || strings.EqualFold(s, yahooTicker(in.symbol)) {
			return true
		}
	}
	return false
}

// delisted returns the securities, by id, whose last move of shares in the
// store, of any day and account, is their removal by a corporate action,
// such as a cash merger's or a reverse split's old shares: Yahoo may no
// longer know their ticker. Every export of the store, whatever its days
// and account, gives such a stock the same profile.
func delisted(p *portable) map[string]bool {
	last := map[string]*LedgerRow{}
	for i := range p.shareRows {
		x := &p.shareRows[i]
		if noShares(x) {
			continue
		}
		if in, ok := p.instrumentOf(x.SecurityKey, x.Symbol); ok {
			last[in.id()] = x
		}
	}
	out := map[string]bool{}
	for id, x := range last {
		if *x.QuantityMicros < 0 && x.Rule == "file.holding" && (isCorporateAction(strings.ToLower(x.Kind)) ||
			slices.Contains(x.Flags, "two_row_event")) {
			out[id] = true
		}
	}
	return out
}

// movedBefore returns, by id, the first day of the store's moves of each
// security's shares before from, in the account given or in any account:
// those that an earlier export may have written. It returns none for no
// from.
func movedBefore(p *portable, from nytime.Date) map[string]nytime.Date {
	out := map[string]nytime.Date{}
	if from == "" {
		return out
	}
	for i := range p.shareRows {
		x := &p.shareRows[i]
		if x.Day == "" || x.Day >= from || p.given.Valid && x.AccountID != p.given.Int64 {
			continue
		}
		if in, ok := p.instrumentOf(x.SecurityKey, x.Symbol); ok {
			if day, seen := out[in.id()]; !seen || x.Day < day {
				out[in.id()] = x.Day
			}
		}
	}
	return out
}

// skippedText returns ghostfolio-skipped.txt: how to import the file, the
// Yahoo tickers it holds, the notes, and the rows left out.
func (r *gfRenderer) skippedText(activities int, notes []string) []byte {
	var s strings.Builder
	s.WriteString("Importing this export into Ghostfolio\n\n")
	fmt.Fprintf(&s, "1. In Ghostfolio, open Portfolio > Activities > Import, and choose %s (%d %s). It makes\n",
		ghostfolioFile, activities, plural(activities, "activity", "activities"))
	s.WriteString("   the accounts below, with their cash, and the custom asset profiles. Its first step checks the\n")
	s.WriteString("   file without importing it.\n\n")
	s.WriteString("2. Ghostfolio asks Yahoo for each ticker below as it imports, and refuses the whole file if Yahoo\n")
	s.WriteString("   does not know one, saying 'activities.N.symbol (\"X\") cannot be resolved'. Export again with\n")
	s.WriteString("   -ghostfolio-manual X (or all) to give it a custom profile instead.\n\n")
	s.WriteString("3. Add by hand the rows listed below.\n\n")
	s.WriteString("Accounts:\n")
	for _, a := range r.p.accounts {
		fmt.Fprintf(&s, "  %q", a.label+" (schwabtx)")
		if a.nickname != "" {
			fmt.Fprintf(&s, " (at Schwab: %s)", a.nickname)
		}
		s.WriteString("\n")
	}
	yahoo := sortedNotes(r.yahoo)
	fmt.Fprintf(&s, "\nYahoo tickers (%d): %s\n", len(yahoo), strings.Join(yahoo, " "))
	s.WriteString("\nA second import skips the activities it already holds, by their comments, and the accounts it\n")
	s.WriteString("already holds, with their balances: export the new days only (-from) to add activities.\n")
	if len(notes) > 0 {
		s.WriteString("\nNotes\n\n")
		for _, n := range notes {
			s.WriteString("- " + n + "\n")
		}
	}
	var left, zero []string
	for _, x := range r.skipped {
		if x.Written {
			zero = append(zero, x.Line())
		} else {
			left = append(left, x.Line())
		}
	}
	fmt.Fprintf(&s, "\nRows left out (%d)\n\n", len(left))
	for _, l := range left {
		s.WriteString(l + "\n")
	}
	fmt.Fprintf(&s, "\nRows written at a price of 0, which the store does not know (%d)\n\n", len(zero))
	for _, l := range zero {
		s.WriteString(l + "\n")
	}
	return []byte(s.String())
}

// priceText writes a price, not negative, with at most ten places, without
// trailing zeros or an exponent.
func priceText(r *big.Rat) string {
	if r.Sign() == 0 {
		return "0"
	}
	return ratText(r, 10)
}

// gfDate returns a day as Ghostfolio's export writes dates: midnight UTC.
func gfDate(d nytime.Date) string { return string(d) + "T00:00:00.000Z" }

// gfDateTime returns x's date as an activity's: its day, at noon UTC,
// and for a row with a time on that day, its New York time of day over 24
// after noon, in milliseconds, so that one day's activities keep their
// order, which Ghostfolio would otherwise draw by lot, and rows a second
// apart stay apart. Ghostfolio gives an activity the day its server's time
// zone reads, so an hour about noon UTC is the same day from UTC-11 to
// UTC+11, where midnight is the day before behind UTC.
func gfDateTime(x *LedgerRow) string {
	ms := 12 * 3600 * 1000
	if !x.Time.IsZero() {
		if t := x.Time.In(nytime.NewYork()); nytime.DateOf(t) == x.Day {
			ms += (t.Hour()*3600 + t.Minute()*60 + t.Second()) * 1000 / 24
		}
	}
	return fmt.Sprintf("%sT%02d:%02d:%02d.%03dZ", x.Day, ms/3600000, ms/60000%60, ms/1000%60, ms%1000)
}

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
