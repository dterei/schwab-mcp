package history

import (
	"cmp"
	"database/sql"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/dterei/schwab-mcp/internal/history/schwabfile"
	"github.com/dterei/schwab-mcp/internal/mask"
	"github.com/dterei/schwab-mcp/internal/nytime"
	"github.com/dterei/schwab-mcp/internal/schwab"
)

// The portable formats, pp and ghostfolio, map the ledger's counted rows
// onto what another tool imports (docs/store.md "Exports"). Both read the
// same things, in Export's one read: the accounts, the ledger's rows in
// range with their legs, the store's securities and its rows that move
// shares, and, for ghostfolio, each account's cash by market date. The
// files are made from what was read once the read has ended.

// A portable is what a portable format read from the store.
type portable struct {
	// accounts are the accounts exported, by id, each with its label.
	accounts []portableAccount
	// rows are the ledger's rows in range, in the ledger's order.
	rows []LedgerRow
	// legs are each row's legs, in order.
	legs map[portableKey][]LegRow
	// securities are every security of the store, by key, so that a
	// security has the same name in every export (instrumentNames).
	securities map[string]portableSecurity
	// shareRows are the store's counted rows that move shares, of every day
	// and account, in the ledger's order, so that every export of the store
	// tells alike which stocks have left the market (delisted).
	shareRows []LedgerRow
	// given is the account given, when one is.
	given sql.NullInt64
	// cash is each account's cash by market date, for ghostfolio: the
	// latest closed-phase snapshot of each date that has a cash figure, by
	// date.
	cash map[int64][]portableCash
	// newest are the History files, by the prefix of their refs, that list
	// the newest first, as all their rows in the store say (newestFirst).
	newest map[string]bool
}

// A portableKey names a row: a ref is unique only within an account.
type portableKey struct {
	account int64
	ref     string
}

// A portableAccount is an account exported, with its label (labelAccounts):
// Schwab and its masked number, with its ref when the number of an account
// of a lower ref ends the same way; and its nickname, as the files show it
// beside the label (cleanNickname).
type portableAccount struct {
	id                      int64
	masked, nickname, label string
}

// A portableSecurity is a row of the securities view.
type portableSecurity struct {
	key, assetType, typ, symbol, cusip, description string
	putCall                                         string
	strike, multiplier                              *float64
	expiration                                      nytime.Date
	underlying                                      string
}

// A portableCash is an account's cash at a market date's close: its
// cashBalance, which leaves out the cash that a margin account's debit or
// short sales hold (margin).
type portableCash struct {
	day    nytime.Date
	cents  int64
	margin bool
}

// readPortable reads what a portable format needs, of the account given
// (or every account) and the days o bounds, with the store's securities
// and its rows that move shares, of every day and account; withCash reads
// the accounts' cash by market date too.
func readPortable(r *rtx, o ExportOptions, account sql.NullInt64, withCash bool) (*portable, error) {
	w := reader(r)
	p := &portable{
		legs: map[portableKey][]LegRow{}, cash: map[int64][]portableCash{},
		given: account,
	}
	where, args := exportFilter(exportTable{day: "day", counted: true}, o, account)
	where = strings.ReplaceAll(where, "v.", "e.")
	if err := queryEach(w, func(rows *sql.Rows) error {
		x, err := scanLedgerRow(rows)
		p.rows = append(p.rows, x)
		return err
	}, entrySelect+where+" ORDER BY e.day, e.time, e.account_id, e.ref", args...); err != nil {
		return nil, err
	}
	// A file's order is that of all its rows, by the day each was posted,
	// not only of those in the days exported: those may be of one day, or
	// "as of" days listed above rows posted before them.
	var files []*LedgerRow
	if err := queryEach(w, func(rows *sql.Rows) error {
		x := &LedgerRow{}
		var day string
		err := rows.Scan(&x.Ref, &day)
		x.Day = nytime.Date(day)
		files = append(files, x)
		return err
	}, `SELECT e.ref, coalesce(e.posted_date, e.day, '') FROM entries e WHERE e.source = 'file'`); err != nil {
		return nil, err
	}
	p.newest = newestFirst(files)
	// Whether a stock has left the market is told by its last move in the
	// store, not only in the days exported.
	if err := queryEach(w, func(rows *sql.Rows) error {
		x, err := scanLedgerRow(rows)
		p.shareRows = append(p.shareRows, x)
		return err
	}, entrySelect+" WHERE e.counted = 1 AND e.quantity_micros <> 0 ORDER BY e.day, e.time, e.account_id, e.ref"); err != nil {
		return nil, err
	}
	where, args = exportFilter(exportTable{day: "day", counted: true}, o, account)
	if err := queryEach(w, func(rows *sql.Rows) error {
		k, l, err := scanLeg(rows)
		p.legs[k] = append(p.legs[k], l)
		return err
	}, legSelect+where+` ORDER BY v.account_id, v.ref, v.leg`, args...); err != nil {
		return nil, err
	}

	ids := map[int64]bool{}
	if account.Valid {
		ids[account.Int64] = true
	}
	for _, x := range p.rows {
		ids[x.AccountID] = true
	}
	// Every security of the store is read, so that a security's name is
	// the same in every export, whatever it exports.
	var err error
	if p.securities, err = readSecurities(w); err != nil {
		return nil, err
	}

	if withCash {
		where, args := exportFilter(exportTable{day: "market_date"}, o, account)
		cond := " WHERE "
		if where != "" {
			cond = " AND "
		}
		if err := queryEach(w, func(rows *sql.Rows) error {
			var id int64
			var c portableCash
			var day string
			if err := rows.Scan(&id, &day, &c.cents, &c.margin); err != nil {
				return err
			}
			c.day = nytime.Date(day)
			ids[id] = true
			list := p.cash[id]
			if n := len(list); n > 0 && list[n-1].day == c.day {
				list[n-1] = c // a later snapshot of the same date
			} else {
				list = append(list, c)
			}
			p.cash[id] = list
			return nil
		}, `SELECT v.account_id, v.market_date, v.cash_cents,
			EXISTS (SELECT 1 FROM balances b WHERE b.snapshot_id = v.snapshot_id AND b.balance_set = 'current'
				AND b.figure IN ('marginBalance', 'shortBalance') AND CAST(b.value_as_sent AS REAL) <> 0) AS margin
			FROM snapshots v`+where+cond+
			`v.in_session_date IS NULL AND v.cash_cents IS NOT NULL
			ORDER BY v.account_id, v.market_date, v.fetched_at, v.snapshot_id`, args...); err != nil {
			return nil, err
		}
	}

	// Every account of the store is read, so that an account's label is
	// the same in every export of the store, whatever it exports.
	var all []portableAccount
	if err := queryEach(w, func(rows *sql.Rows) error {
		var a portableAccount
		var nickname sql.NullString
		err := rows.Scan(&a.id, &a.masked, &nickname)
		a.nickname = cleanNickname(nickname.String)
		all = append(all, a)
		return err
	}, `SELECT account_id, account, nickname FROM accounts ORDER BY account_id`); err != nil {
		return nil, err
	}
	labelAccounts(all)
	for _, a := range all {
		if ids[a.id] {
			p.accounts = append(p.accounts, a)
		}
	}
	return p, nil
}

// legSelect selects the legs view's columns that a LegRow holds, after
// the leg's account and ref, of the legs view as v.
const legSelect = `SELECT v.account_id, v.ref, v.leg, v.asset_type, v.symbol, v.security_key, v.instrument_id, v.item_issue_id,
	v.quantity_micros, v.cash_cents, v.cost_cents, v.price, v.fee_type, v.position_effect, v.put_call, v.strike,
	v.expiration_day, v.multiplier, v.underlying_symbol
	FROM legs v`

// scanLeg reads a row of legSelect: the leg's row, by account and ref,
// and the leg.
func scanLeg(rows *sql.Rows) (portableKey, LegRow, error) {
	var k portableKey
	var l LegRow
	var asset, symbol, security, item, fee, effect, putCall, expiration, underlying sql.NullString
	var instrument, quantity, cash, cost sql.NullInt64
	var price, strike, multiplier sql.NullFloat64
	if err := rows.Scan(&k.account, &k.ref, &l.Leg, &asset, &symbol, &security, &instrument, &item, &quantity, &cash,
		&cost, &price, &fee, &effect, &putCall, &strike, &expiration, &multiplier, &underlying); err != nil {
		return k, l, err
	}
	l.AssetType, l.Symbol, l.SecurityKey, l.ItemIssueID = asset.String, symbol.String, security.String, item.String
	l.InstrumentID, l.QuantityMicros, l.CashCents, l.CostCents = nullInt(instrument), nullInt(quantity), nullInt(cash), nullInt(cost)
	l.Price, l.Strike, l.Multiplier = nullFloat(price), nullFloat(strike), nullFloat(multiplier)
	l.FeeType, l.PositionEffect, l.PutCall = fee.String, effect.String, putCall.String
	l.ExpirationDay, l.UnderlyingSymbol = nytime.Date(expiration.String), underlying.String
	return k, l, nil
}

// securitiesQuery gives the columns of the securities view that a
// portableSecurity holds. For each security, the view goes through every
// symbol, CUSIP and description in the store; here CROSS JOIN has SQLite
// start from the security's own keys.
const securitiesQuery = `SELECT s.canonical_key, s.asset_type, s.type,
	(SELECT n.value FROM instrument_key k CROSS JOIN key_name n ON n.key = k.key
		WHERE k.security_id = s.security_id AND n.kind = 'symbol' ORDER BY n.last_seen_at DESC, n.value LIMIT 1),
	(SELECT n.value FROM instrument_key k CROSS JOIN key_name n ON n.key = k.key
		WHERE k.security_id = s.security_id AND n.kind = 'cusip' ORDER BY n.last_seen_at DESC, n.value LIMIT 1),
	(SELECT n.value FROM instrument_key k CROSS JOIN key_name n ON n.key = k.key
		WHERE k.security_id = s.security_id AND n.kind = 'description' ORDER BY n.last_seen_at DESC, n.value LIMIT 1),
	s.put_call, s.strike, s.expiration_day, s.multiplier, s.underlying_symbol
	FROM security s`

// readSecurities returns every security of the store, by key, as
// instrumentOf reads them.
func readSecurities(w *wtx) (map[string]portableSecurity, error) {
	out := map[string]portableSecurity{}
	err := queryEach(w, func(rows *sql.Rows) error {
		var s portableSecurity
		var asset, typ, symbol, cusip, description, putCall, expiration, underlying sql.NullString
		var strike, multiplier sql.NullFloat64
		if err := rows.Scan(&s.key, &asset, &typ, &symbol, &cusip, &description, &putCall, &strike, &expiration,
			&multiplier, &underlying); err != nil {
			return err
		}
		s.assetType, s.typ, s.symbol, s.cusip, s.description = asset.String, typ.String, symbol.String, cusip.String, description.String
		s.putCall, s.strike, s.multiplier = putCall.String, nullFloat(strike), nullFloat(multiplier)
		s.expiration, s.underlying = nytime.Date(expiration.String), underlying.String
		out[s.key] = s
		return nil
	}, securitiesQuery)
	return out, err
}

// labelAccounts gives each account its label: Schwab and its masked
// number, with its ref when the number of an account of a lower ref ends
// the same way. Refs only grow, and no account is ever removed, so an
// account that the store learns later never changes an earlier one's
// label. Nicknames, which you can change at Schwab, name no account: the
// files would then name it otherwise from one export to the next.
func labelAccounts(accounts []portableAccount) {
	first := map[string]int64{}
	for i := range accounts {
		a := &accounts[i]
		a.label = "Schwab " + a.masked
		if id, seen := first[a.label]; !seen || a.id < id {
			first[a.label] = a.id
		}
	}
	for i := range accounts {
		a := &accounts[i]
		if first[a.label] != a.id {
			a.label = fmt.Sprintf("%s (A%d)", a.label, a.id)
		}
	}
}

// cleanNickname returns a nickname as the files show it, beside its
// account's label: its spaces made one, without control characters; ""
// when it holds a run of 8 digits or more once its other characters are
// taken out, which could be an account number that masking missed, such
// as one written 2947.0135.
func cleanNickname(s string) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
	if len(digits) >= 8 {
		return ""
	}
	return s
}

// account returns the exported account whose id is id: every row's
// account is exported.
func (p *portable) account(id int64) portableAccount {
	i, ok := slices.BinarySearchFunc(p.accounts, id, func(a portableAccount, id int64) int { return cmp.Compare(a.id, id) })
	if !ok {
		return portableAccount{id: id, label: fmt.Sprintf("A%d", id)}
	}
	return p.accounts[i]
}

// An instrumentKind is what kind of thing a security is, as the portable
// formats tell them apart.
type instrumentKind int

const (
	kindUnknown      instrumentKind = iota
	kindStock                       // a stock, an ETF or a fund: a plain ticker
	kindOption                      // an option on a stock or an index
	kindFuture                      // a future
	kindFutureOption                // an option on a future
	kindBond                        // a bond, known by its CUSIP, priced in percent of its face
	kindCUSIP                       // a stock or a fund known only by its CUSIP, as a delisted one
)

// name returns the kind as the store's outputs name it: stock, option,
// future, future_option, bond, cusip or unknown.
func (k instrumentKind) name() string {
	switch k {
	case kindStock:
		return "stock"
	case kindOption:
		return "option"
	case kindFuture:
		return "future"
	case kindFutureOption:
		return "future_option"
	case kindBond:
		return "bond"
	case kindCUSIP:
		return "cusip"
	}
	return "unknown"
}

// An instrument is a security as a portable format names it.
type instrument struct {
	kind instrumentKind
	// symbol is the latest symbol, or the row's; occ an option's OCC
	// symbol without its padding, such as XYZ260918C00050000.
	symbol, occ string
	// cusip is its CUSIP, "" when none is known.
	cusip string
	// description is its name, "" when none is known.
	description string
	// multiplier is what one contract or unit of it stands for, 1 for a
	// stock; 0 when not known (a future's or a future option's).
	multiplier float64
	// assumedMultiplier says that an option's multiplier of 100 was not
	// read but assumed.
	assumedMultiplier bool
	// contract is an option's contract, as its symbol or its security's
	// fields give it; zero for anything else.
	contract schwab.OCC
}

// id names the instrument, the same however a row names it: an option by
// its OCC symbol, a bond by its CUSIP, anything else by its symbol.
func (in instrument) id() string {
	switch {
	case in.kind == kindOption && in.occ != "":
		return in.occ
	case (in.kind == kindBond || in.kind == kindCUSIP) && in.cusip != "":
		return in.cusip
	}
	return strings.ToUpper(in.symbol)
}

// instrumentOf returns the instrument that a security key, or failing that
// a symbol, names: the security's own fields when the store knows the key,
// what the symbol says otherwise. ok is false for neither.
func (p *portable) instrumentOf(key, symbol string) (instrument, bool) {
	s, known := p.securities[key]
	if !known && symbol == "" {
		return instrument{}, false
	}
	in := instrument{symbol: cmp.Or(s.symbol, symbol), cusip: s.cusip, description: s.description, multiplier: 1}
	if !known {
		in.symbol = symbol
	}
	if s.multiplier != nil {
		in.multiplier = *s.multiplier
	}
	switch {
	case s.assetType == "OPTION" || isOptionSymbol(in.symbol):
		occ, ok := schwab.ParseOCC(in.symbol)
		if !ok {
			occ, ok = schwabfile.ParseOption(in.symbol)
		}
		switch {
		case ok:
			in.kind, in.occ, in.contract = kindOption, occSymbol(occ), occ
			if s.multiplier == nil {
				in.multiplier, in.assumedMultiplier = 100, true
			}
		case strings.HasPrefix(in.symbol, "/") || strings.HasPrefix(in.symbol, "."):
			in.kind = kindFutureOption // /ESH25_P5050:XCME
			if s.multiplier == nil {
				in.multiplier = 0
			}
		case s.putCall != "" && s.strike != nil && s.expiration != "" && s.underlying != "":
			strike := int64(*s.strike*1000 + 0.5)
			in.kind = kindOption
			in.contract = schwab.OCC{Root: s.underlying, Expiration: s.expiration, PutCall: s.putCall, StrikeThousandths: strike}
			in.occ = occSymbol(in.contract)
			if s.multiplier == nil {
				in.multiplier, in.assumedMultiplier = 100, true
			}
		default:
			in.kind = kindUnknown
		}
	case s.assetType == "FUTURE" || strings.HasPrefix(in.symbol, "/"):
		in.kind = kindFuture
		if s.multiplier == nil {
			in.multiplier = 0
		}
	case s.assetType == "FIXED_INCOME" || s.assetType == "" && schwab.IsCUSIP(in.symbol):
		// A History file names a bond by its CUSIP, and says nothing of its
		// asset type.
		in.kind = kindBond
		if in.cusip == "" && schwab.IsCUSIP(in.symbol) {
			in.cusip = in.symbol
		}
	case schwab.IsCUSIP(in.symbol):
		in.kind, in.cusip = kindCUSIP, cmp.Or(in.cusip, in.symbol)
	case ticker.MatchString(in.symbol) && (s.assetType == "" || s.assetType == "EQUITY" || s.assetType == "COLLECTIVE_INVESTMENT" ||
		s.assetType == "MUTUAL_FUND" || s.assetType == "ETF"):
		in.kind = kindStock
	default:
		in.kind = kindUnknown
	}
	return in, true
}

// instrumentID returns the id of the instrument that a security key, or
// failing that a symbol, names (instrumentOf), the same however a row or a
// position names it: its id as the exports give it, which a security of
// the store that has no symbol has too when it is a bond with a CUSIP or
// an option whose fields give its contract; or, for any other security of
// the store that has no symbol, and so no such id, its CUSIP, which a
// History row that names it by its CUSIP gives too, or its key when it has
// no CUSIP either; "" when neither names one.
func (p *portable) instrumentID(key, symbol string) string {
	in, ok := p.instrumentOf(key, symbol)
	if !ok {
		return ""
	}
	return cmp.Or(in.id(), in.cusip, key)
}

// isOptionSymbol reports whether s is an option's symbol as Schwab's API
// (OCC) or a History file writes it.
func isOptionSymbol(s string) bool {
	if _, ok := schwab.ParseOCC(s); ok {
		return true
	}
	_, ok := schwabfile.ParseOption(s)
	return ok
}

// yahooTicker returns a plain ticker as Yahoo writes it: a share class
// after a dash, BRK-B for BRK/B and BRK.B.
func yahooTicker(s string) string {
	return strings.NewReplacer("/", "-", ".", "-").Replace(s)
}

// occSymbol returns an option's OCC symbol without the root's padding:
// the root, the expiration as YYMMDD, C or P, and the strike in
// thousandths of a dollar as eight digits, XYZ260918C00050000.
func occSymbol(o schwab.OCC) string {
	pc := "C"
	if o.PutCall == "PUT" {
		pc = "P"
	}
	exp := strings.ReplaceAll(string(o.Expiration), "-", "")
	if len(exp) == 8 {
		exp = exp[2:]
	}
	return fmt.Sprintf("%s%s%s%08d", o.Root, exp, pc, o.StrikeThousandths)
}

// portableFormats are the portable formats, by name, each the function
// that makes its files of what was read.
var portableFormats = map[string]func(*portable, ExportOptions) (portableOut, error){
	"pp":         ppFiles,
	"ghostfolio": ghostfolioFiles,
}

// portableOut is what a portable format made: its files, in order, the
// rows it left out or could not value, and its notes.
type portableOut struct {
	files   []portableFile
	skipped []ExportSkip
	notes   []string
}

// A portableFile is a file of a portable format: its name in a directory
// and its bytes.
type portableFile struct {
	name string
	data []byte
}

// PortableFiles returns the names of the files that the portable format
// format writes in a directory, so that a caller can check them before it
// exports; nil for a format that is not portable.
func PortableFiles(format string) []string {
	switch format {
	case "pp":
		return []string{ppAccountFile, ppPortfolioFile, ppAccountTemplate, ppPortfolioTemplate, ppSetupFile}
	case "ghostfolio":
		return []string{ghostfolioFile, ghostfolioSkippedFile}
	}
	return nil
}

// portableCheck refuses the options that a portable format does not take:
// it maps the ledger's counted rows, and writes no account number.
func (o ExportOptions) portableCheck() error {
	for _, w := range o.What {
		if w = strings.TrimSpace(w); w != "" && w != "ledger" {
			return fmt.Errorf("-format %s maps the ledger; -what %s does not apply", o.Format, mask.Text(w))
		}
	}
	switch {
	case o.All:
		return fmt.Errorf("-format %s maps the ledger's counted rows; -all does not apply", o.Format)
	case o.Raw || o.ShowAccounts:
		return fmt.Errorf("-format %s writes no account numbers; -raw and -show-accounts do not apply", o.Format)
	}
	return nil
}

// writePortableDir writes a portable format's files to dir, made readable
// only by you if it is missing, each as WriteFile writes one.
func (e *Export) writePortableDir(dir string) error {
	for _, f := range e.files {
		if err := e.notTheStore(filepath.Join(dir, f.name)); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("making %s: %w", dir, err)
	}
	for _, f := range e.files {
		if err := writePrivate(filepath.Join(dir, f.name), func(w io.Writer) error {
			_, err := w.Write(f.data)
			return err
		}); err != nil {
			return err
		}
	}
	return nil
}

// Line returns the row as a line of a list of skipped rows: its day,
// account, ref, category and kind, its symbol, amount and quantity when it
// has them, and why, with what you can do.
func (s ExportSkip) Line() string {
	parts := []string{string(s.Day), s.Account, s.Ref, s.Category}
	if s.Kind != "" {
		parts = append(parts, s.Kind)
	}
	if s.Symbol != "" {
		parts = append(parts, s.Symbol)
	}
	if s.AmountCents != nil {
		parts = append(parts, "amount "+formatCents(*s.AmountCents))
	}
	if s.QuantityMicros != nil {
		parts = append(parts, "quantity "+formatMicros(*s.QuantityMicros))
	}
	line := strings.Join(parts, "  ") + ": " + s.Reason
	if s.Hint != "" {
		line += ": " + s.Hint
	}
	return line
}

// twoRowEvents pairs the two rows that a History file writes for one event
// in which shares leave for cash, such as a cash merger or a redemption
// (flag two_row_event): a sell of the cash without shares, and a row
// booked other that takes the shares out on the same day, of the same
// symbol. It returns each cash row's share row, by key, when it has
// exactly one such row and that row no other cash row.
func (p *portable) twoRowEvents() map[portableKey]*LedgerRow {
	type day struct {
		account int64
		day     nytime.Date
		symbol  string
	}
	cash, shares := map[day][]*LedgerRow{}, map[day][]*LedgerRow{}
	for i := range p.rows {
		x := &p.rows[i]
		if !slices.Contains(x.Flags, "two_row_event") || slices.Contains(x.Flags, "late_api_row") ||
			slices.Contains(x.Flags, "inexact") || x.PairKind != "" || x.Symbol == "" || x.AmountCents == nil {
			continue
		}
		d := day{x.AccountID, x.Day, strings.ToUpper(x.Symbol)}
		switch {
		case x.Rule == "file.proceeds" && x.QuantityMicros == nil && *x.AmountCents > 0:
			cash[d] = append(cash[d], x)
		case x.Rule == "file.holding" && x.QuantityMicros != nil && *x.QuantityMicros < 0 && *x.AmountCents == 0:
			shares[d] = append(shares[d], x)
		}
	}
	out := map[portableKey]*LedgerRow{}
	for d, c := range cash {
		if s := shares[d]; len(c) == 1 && len(s) == 1 {
			out[portableKey{c[0].AccountID, c[0].Ref}] = s[0]
		}
	}
	return out
}

// isOptionEnd reports whether x is a History file's row that ends an
// option without cash: its expiration, or its assignment or exercise,
// whose trade of the stock is a row of its own.
func isOptionEnd(x *LedgerRow, in instrument) bool {
	if x.Source != "file" || in.kind != kindOption || x.QuantityMicros == nil || *x.QuantityMicros == 0 ||
		x.AmountCents == nil || *x.AmountCents != 0 {
		return false
	}
	switch strings.ToLower(x.Kind) {
	case "expired", "assigned", "exercised", "exchange or exercise":
		return true
	}
	return false
}
