package history

import (
	"bytes"
	"cmp"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/dterei/schwab-mcp/internal/nytime"
)

// -format pp writes the ledger as Portfolio Performance's CSV import takes
// it (docs/store.md "Exports"): its Account Transactions, which hold every
// move of cash, and its Portfolio Transactions, which hold the moves of
// shares without cash; a template for each, which maps the columns by
// position, and through which each must be imported, so that PP reads them
// alike whatever its language and locale; and a setup text, which names
// the accounts to make in PP and lists the rows left out.

// The files of -format pp, in the order written.
const (
	ppAccountFile       = "pp-account-transactions.csv"
	ppPortfolioFile     = "pp-portfolio-transactions.csv"
	ppAccountTemplate   = "pp-account-transactions.json"
	ppPortfolioTemplate = "pp-portfolio-transactions.json"
	ppSetupFile         = "pp-setup.txt"
)

// The templates' labels, which name them in PP's File > Import > Templates.
const (
	ppAccountLabel   = "schwabtx v1: account transactions"
	ppPortfolioLabel = "schwabtx v1: portfolio transactions"
)

// PP's types in the account file, as its English labels write them
// (pp-format §2.6), and in the portfolio file, as only its template maps
// them: a portfolio file imported as account transactions, or without its
// template, then fails, rather than book shares as cash.
const (
	ppDeposit        = "Deposit"
	ppWithdrawal     = "Withdrawal"
	ppInterest       = "Interest"
	ppInterestCharge = "Interest Charge"
	ppDividend       = "Dividend"
	ppFees           = "Fees"
	ppFeesRefund     = "Fees Refund"
	ppTaxes          = "Taxes"
	ppTaxRefund      = "Tax Refund"
	ppBuy            = "Buy"
	ppSell           = "Sell"
	ppTransferOut    = "Transfer (Outbound)"

	ppSharesIn       = "Shares In"
	ppSharesOut      = "Shares Out"
	ppSharesTransfer = "Shares Transfer"
)

// The two CSVs' headers, in the order that the templates map by position,
// and the fields the templates map them to.
var (
	ppAccountColumns = []string{
		"Date", "Time", "Type", "Value", "Transaction Currency", "Fees", "Taxes", "Shares", "ISIN",
		"WKN", "Ticker Symbol", "Security Name", "Cash Account", "Offset Account", "Securities Account", "Note",
	}
	ppAccountFields = []string{
		"date", "time", "type", "value", "currency", "fees", "taxes", "shares", "isin", "wkn",
		"ticker", "name", "account", "account2nd", "portfolio", "note",
	}
	ppPortfolioColumns = []string{
		"Date", "Time", "Type", "Value", "Transaction Currency", "Fees", "Taxes", "Shares", "ISIN",
		"WKN", "Ticker Symbol", "Security Name", "Cash Account", "Securities Account", "Offset securities account", "Note",
	}
	ppPortfolioFields = []string{
		"date", "time", "type", "value", "currency", "fees", "taxes", "shares", "isin", "wkn",
		"ticker", "name", "account", "portfolio", "portfolio2nd", "note",
	}
	// The Type columns' formats: PP's constants, each with the string the
	// file writes.
	ppAccountTypes = "DEPOSIT=Deposit;REMOVAL=Withdrawal;INTEREST=Interest;INTEREST_CHARGE=Interest Charge;" +
		"DIVIDENDS=Dividend;FEES=Fees;FEES_REFUND=Fees Refund;TAXES=Taxes;TAX_REFUND=Tax Refund;BUY=Buy;SELL=Sell;" +
		"TRANSFER_OUT=Transfer (Outbound)"
	ppPortfolioTypes = "DELIVERY_INBOUND=Shares In;DELIVERY_OUTBOUND=Shares Out;TRANSFER_OUT=Shares Transfer"
)

// A ppRow is a row of one of the two CSVs.
type ppRow struct {
	portfolio                 bool // a row of the portfolio file
	day                       nytime.Date
	clock                     string // HH:mm in New York, "" for none
	typ                       string
	value, fees               string // dollars; fees "" but on a trade
	shares                    string // "" for none
	wkn, ticker, name         string
	cash, offset, securities  string
	offsetSecurities, comment string
}

// A ppRenderer makes -format pp's rows of a plan.
type ppRenderer struct {
	p       *portable
	names   map[string]string
	rows    []ppRow
	skipped []ExportSkip
	notes   map[string]bool
}

// ppFiles makes the files of -format pp of what was read.
func ppFiles(p *portable, _ ExportOptions) (portableOut, error) {
	pl := planRows(p)
	r := &ppRenderer{p: p, names: instrumentNames(p), notes: pl.notes}
	for _, s := range pl.skips {
		r.skipped = append(r.skipped, skipOf(p, s.x, s.reason, toolHint(s.hint, "Portfolio Performance"), false))
	}
	for _, m := range pl.moves {
		r.move(m)
	}
	var out portableOut
	account, portfolio, err := r.csvs()
	if err != nil {
		return out, err
	}
	accountTemplate, err := ppTemplate(ppAccountLabel, "account-transaction", ppAccountColumns, ppAccountFields, ppAccountTypes)
	if err != nil {
		return out, err
	}
	portfolioTemplate, err := ppTemplate(ppPortfolioLabel, "portfolio-transaction", ppPortfolioColumns, ppPortfolioFields,
		ppPortfolioTypes)
	if err != nil {
		return out, err
	}
	out.skipped = r.skipped
	out.notes = sortedNotes(r.notes)
	out.files = []portableFile{
		{name: ppAccountFile, data: account},
		{name: ppPortfolioFile, data: portfolio},
		{name: ppAccountTemplate, data: accountTemplate},
		{name: ppPortfolioTemplate, data: portfolioTemplate},
		{name: ppSetupFile, data: r.setup(pl, out.notes)},
	}
	return out, nil
}

// toolHint returns a plan's hint with the format's tool named where it
// says %s.
func toolHint(hint, tool string) string {
	return strings.ReplaceAll(hint, "%s", tool)
}

// move adds the row of a move.
func (r *ppRenderer) move(m move) {
	a := r.p.account(m.x.AccountID)
	row := ppRow{
		day: m.x.Day, clock: clockOf(m.x, "15:04"), value: formatCents(m.cents), cash: a.label + " Cash",
		comment: r.note(m),
	}
	switch m.kind {
	case moveDeposit:
		row.typ = ppDeposit
	case moveWithdrawal:
		row.typ = ppWithdrawal
	case moveTransfer:
		row.typ, row.offset = ppTransferOut, r.p.account(m.to.AccountID).label+" Cash"
	case moveBuy, moveSell:
		row.typ, row.fees, row.shares, row.securities = ppBuy, formatCents(m.fees), ratText(m.units, 6), a.label
		if m.kind == moveSell {
			row.typ = ppSell
		}
		if m.opening {
			r.notes["Short sales and written options are written as plain sells, and their covers as buys: Portfolio "+
				"Performance shows a negative holding between the two, and its check of holdings warns of it."] = true
		}
	case moveDeliverIn, moveDeliverOut, moveShareTransfer:
		row.portfolio, row.cash, row.shares, row.securities = true, "", ratText(m.units, 6), a.label
		switch m.kind {
		case moveDeliverIn:
			row.typ = ppSharesIn
		case moveDeliverOut:
			row.typ = ppSharesOut
		default:
			row.typ, row.offsetSecurities = ppSharesTransfer, r.p.account(m.to.AccountID).label
		}
		if m.value == nil {
			row.value = "0.00"
			r.skipped = append(r.skipped, skipOf(r.p, m.x, "needs_value", "set the value of the shares in Portfolio "+
				"Performance: the store has no price for them", true))
		} else {
			row.value = formatCents(*m.value)
		}
	case moveDividend:
		row.typ = ppDividend
		if m.capital {
			r.notes["Returns of capital are written as dividends, as income: neither tool takes an activity that lowers "+
				"a holding's cost. Their notes say which."] = true
		}
	case moveInterest:
		row.typ = ppInterest
	case moveInterestCharge:
		row.typ = ppInterestCharge
	case moveFee:
		row.typ = ppFees
	case moveFeeRefund:
		row.typ = ppFeesRefund
	case moveTax:
		row.typ = ppTaxes
	case moveTaxRefund:
		row.typ = ppTaxRefund
	}
	if m.sec && m.kind != moveInterest && m.kind != moveInterestCharge {
		r.security(&row, m.in)
	}
	r.rows = append(r.rows, row)
}

// note returns a move's note: the refs of its rows and of its other side,
// the row's description, what the move says of itself, and the row's
// flags that need attention.
func (r *ppRenderer) note(m move) string {
	n := fmt.Sprintf("schwabtx A%d %s", m.x.AccountID, m.refs)
	if m.to != nil {
		n += fmt.Sprintf(" / A%d %s", m.to.AccountID, m.to.Ref)
	}
	if m.x.Description != "" {
		n += ": " + m.x.Description
	}
	if m.note != "" {
		n += " [" + m.note + "]"
	}
	if flags := noteFlags(m.x); flags != "" {
		n += " [flags: " + flags + "]"
	}
	return n
}

// noteFlags returns x's flags that need attention, joined by commas.
func noteFlags(x *LedgerRow) string {
	var flags []string
	for _, f := range x.Flags {
		if flagSeverity(f) == attention {
			flags = append(flags, f)
		}
	}
	return strings.Join(flags, ",")
}

// security fills a row's security columns: a stock's or a fund's ticker as
// Yahoo writes it, since PP cuts a ticker at its first dot; an option's
// OCC symbol; in WKN, which PP takes as it is, a future option's symbol,
// whose strike may hold a dot, and a CUSIP, for what is known by nothing
// else, where PP would check an ISIN. Each security has one name in every
// row, so that the first row that makes it in PP names it rightly.
func (r *ppRenderer) security(row *ppRow, in instrument) {
	switch in.kind {
	case kindStock:
		row.ticker = yahooTicker(in.symbol)
	case kindOption:
		row.ticker = in.occ
	case kindFutureOption:
		row.wkn = in.symbol
	case kindBond, kindCUSIP:
		row.wkn = in.cusip
		r.notes["Securities known only by a CUSIP, such as bonds, carry it in the WKN column: keep it, so that a later "+
			"import finds them."] = true
		if in.kind == kindBond {
			r.notes["A bond's shares are its face value: a price you give it in Portfolio Performance is per 1 of face, "+
				"its percent price over 100."] = true
		}
	default:
		row.wkn = in.symbol
	}
	row.name = cmp.Or(r.names[in.id()], in.occ, in.symbol)
}

// instrumentNames returns each security's name, by its id: its
// description in the store, that of the first by key of the store's
// securities of that id that has one, so that it is the same in every
// export; else that of a History file's row of a trade or a move of its
// shares, which names the security; else nothing, for its symbol to name
// it.
func instrumentNames(p *portable) map[string]string {
	names := map[string]string{}
	for _, key := range slices.Sorted(maps.Keys(p.securities)) {
		if in, ok := p.instrumentOf(key, ""); ok && in.id() != "" && names[in.id()] == "" {
			names[in.id()] = in.description
		}
	}
	for i := range p.rows {
		x := &p.rows[i]
		// A security that the store knows without a symbol has the row's
		// symbol for its id.
		if in, ok := p.instrumentOf(x.SecurityKey, x.Symbol); ok && names[in.id()] == "" {
			names[in.id()] = in.description
		}
		for _, l := range p.legs[portableKey{x.AccountID, x.Ref}] {
			if in, ok := p.instrumentOf(l.SecurityKey, l.Symbol); ok && l.AssetType != "CURRENCY" && names[in.id()] == "" {
				names[in.id()] = in.description
			}
		}
	}
	for i := range p.rows {
		x := &p.rows[i]
		if in, ok := p.instrumentOf(x.SecurityKey, x.Symbol); ok && names[in.id()] == "" && x.Source == "file" &&
			slices.Contains([]string{"buy", "sell", "journal", "transfer_in", "transfer_out", "other"}, x.Category) {
			names[in.id()] = x.Description
		}
	}
	return names
}

// clockOf returns x's time of day in New York, in layout, when it falls on
// x's day; "" when x has no time, or one of another day.
func clockOf(x *LedgerRow, layout string) string {
	if x.Time.IsZero() {
		return ""
	}
	t := x.Time.In(nytime.NewYork())
	if nytime.DateOf(t) != x.Day {
		return ""
	}
	return t.Format(layout)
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

// sortedNotes returns notes in order.
func sortedNotes(notes map[string]bool) []string {
	out := make([]string, 0, len(notes))
	for n := range notes {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// csvs returns the two CSVs.
func (r *ppRenderer) csvs() ([]byte, []byte, error) {
	var account, portfolio bytes.Buffer
	aw, pw := csv.NewWriter(&account), csv.NewWriter(&portfolio)
	if err := aw.Write(ppAccountColumns); err != nil {
		return nil, nil, err
	}
	if err := pw.Write(ppPortfolioColumns); err != nil {
		return nil, nil, err
	}
	for _, x := range r.rows {
		head := []string{string(x.day), x.clock, x.typ, x.value, "USD", x.fees, "", x.shares, "", x.wkn, x.ticker, x.name}
		var err error
		if x.portfolio {
			err = pw.Write(append(head, x.cash, x.securities, x.offsetSecurities, x.comment))
		} else {
			err = aw.Write(append(head, x.cash, x.offset, x.securities, x.comment))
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
// column has a format, without which PP fails.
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
func (r *ppRenderer) setup(pl *plan, notes []string) []byte {
	var s strings.Builder
	s.WriteString("Importing this export into Portfolio Performance (read against its version 0.90)\n\n")
	s.WriteString("1. Open or make a Portfolio Performance file; its base currency can be USD or another.\n\n")
	s.WriteString("2. Make these accounts, with exactly these names. Make each deposit account with currency USD,\n")
	s.WriteString("   then each securities account with its deposit account as its reference account. A row\n")
	s.WriteString("   whose account PP does not find goes, without a word, to the account its import page shows.\n\n")
	for _, a := range r.p.accounts {
		fmt.Fprintf(&s, "   deposit account %q, securities account %q", a.label+" Cash", a.label)
		if a.nickname != "" {
			fmt.Fprintf(&s, " (at Schwab: %s)", a.nickname)
		}
		s.WriteString("\n")
	}
	s.WriteString("\n3. Once: open File > Import > CSV files, choose " + ppAccountFile + ", then the gear button >\n")
	s.WriteString("   Import configuration..., once for " + ppAccountTemplate + " and once for\n")
	s.WriteString("   " + ppPortfolioTemplate + ". They then sit in File > Import > Templates. PP keeps them only\n")
	s.WriteString("   once it has been closed normally: close it, and open it again.\n\n")
	s.WriteString("4. Import " + ppAccountFile + " with File > Import > Templates > \"" + ppAccountLabel + "\",\n")
	s.WriteString("   then " + ppPortfolioFile + " with \"" + ppPortfolioLabel + "\". Only the templates\n")
	s.WriteString("   read the numbers alike in every language and locale. If the import page shows another type\n")
	s.WriteString("   than the template's, or a Value other than the file's, cancel.\n\n")
	s.WriteString("5. On the review page, leave \"Convert buy/sell transactions into deliveries\" unticked and\n")
	s.WriteString("   \"Import notes\" ticked; leave unticked the rows marked \"Transaction does already exist\"; and\n")
	s.WriteString("   check the account columns before Finish. When PP then offers quote providers for the new\n")
	s.WriteString("   securities, choose \"Do not change configuration\": a provider it picks may change a ticker,\n")
	s.WriteString("   and the next import would then make the security again. Until both files are in, PP may warn\n")
	s.WriteString("   that an account holds fewer shares than it sells.\n\n")
	s.WriteString("6. Book by hand, or apply with Portfolio Performance's tools, the rows listed below.\n\n")
	s.WriteString("Later exports: export only the days after the last import (-from), and import each day once. A pair\n")
	s.WriteString("of journals that one export's days cut in two is written as cash or shares in and out, which add up\n")
	s.WriteString("to the transfer.\n")
	if len(notes) > 0 {
		s.WriteString("\nNotes\n\n")
		for _, n := range notes {
			s.WriteString("- " + n + "\n")
		}
	}
	var left, unvalued []string
	for _, x := range r.skipped {
		if x.Written {
			unvalued = append(unvalued, x.Line())
		} else {
			left = append(left, x.Line())
		}
	}
	if pl.sweeps+pl.reversed+pl.internal+pl.zero > 0 {
		fmt.Fprintf(&s, "\nLeft out, as they move nothing in or out of an account: %d %s within an account, %d %s and the "+
			"trades they cancel, %d %s within one account, %d %s of nothing.\n",
			pl.sweeps, plural(pl.sweeps, "sweep", "sweeps"), pl.reversed, plural(pl.reversed, "cancel", "cancels"),
			pl.internal, plural(pl.internal, "journal", "journals"), pl.zero, plural(pl.zero, "row", "rows"))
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

// abs returns |v|.
func abs(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}
