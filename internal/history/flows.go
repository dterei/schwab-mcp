package history

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/dterei/schwab-mcp/internal/nytime"
)

// The external cash flows of accounts, from the ledger's counted rows, for
// the returns of milestone 4 (docs/store.md "Cash flows"): what came into
// an account from outside it, or left it, as opposed to what it earned or
// paid. Deposits, withdrawals, transfers of shares in or out, and journals
// between accounts are flows of their account; a journal between two
// accounts of a set, on one day, that nets with its other side is none of
// the set's. Trades, income, fees and taxes are no flows: they are the
// return. Rows that may be flows but that the store cannot tell, or cannot
// value, are said, so that a return over them can say it is not to be
// trusted.

// A FlowQuery says whose flows, over which days.
type FlowQuery struct {
	// Accounts select the accounts of the set, as ExportOptions.Account
	// selects one; none means every account.
	Accounts []string
	// From and To bound the days, each "" for no bound.
	From, To nytime.Date
}

// A CashFlow is an external flow of an account: a row of the ledger.
type CashFlow struct {
	// AccountID is its account, and Account the account's label: Schwab
	// and its masked number.
	AccountID int64
	Account   string
	Ref       string
	Day       nytime.Date
	// Category, Kind and Description are the row's.
	Category, Kind, Description string
	// Cents is the flow, positive into the account: a cash row's amount
	// before its own fees, which are part of the return; shares' value at
	// their prices, with the cash the row moved besides them before its
	// own fees. Nil when it is not known: shares without a price, or of a
	// quantity the store could not read exactly.
	Cents *int64
	// CashCents is the cash it moved besides its shares, before its own
	// fees: all of a cash row's flow, and the cash that came or went with
	// shares, so that the flow can be valued at another price of the
	// shares. Nil when the row's amount is not known.
	CashCents *int64
	// Shares are the shares it moved, one for each security: the row's,
	// or each of its legs' of a security when the ledger has no quantity
	// for it, as for an API row of several. None for cash.
	Shares []FlowShares
	// PairRef and PairAccountID name the other side of a journal between
	// two accounts, "" and 0 for none.
	PairRef       string
	PairAccountID int64
	// Internal says that it is no flow of the set: the other side of its
	// journal is the set's, on the same day, and the two net, so they
	// cancel.
	Internal bool
}

// FlowShares are shares that a flow moved: of a security, by symbol and
// key, a quantity (contracts for an option), nil when the store could not
// read it exactly, and the price per share the row or its leg had, nil for
// none.
type FlowShares struct {
	Symbol, SecurityKey string
	// Instrument is the id of what the shares are, as ValuationInput names
	// it (instrumentID), the same however a row or a position names it: a
	// ticker, an option's OCC symbol or a CUSIP, as the exports name them,
	// which they give even a security of the store that has no symbol when
	// it is a bond with a CUSIP or an option whose fields give its
	// contract; for any other security of the store that has no symbol,
	// which the exports name by nothing, its CUSIP, or its key, such as
	// i:…, when it has no CUSIP either; "" when nothing names it.
	Instrument     string
	QuantityMicros *int64
	Price          *float64
}

// A FlowWarning is what a return over the flows' days should say: a row
// that may move money in or out that the flows leave out, a flow of
// unknown value, or days whose history is not whole.
type FlowWarning struct {
	AccountID int64
	// Ref names the row, "" for one of days.
	Ref string
	// Day is the row's day; From and To the days of a warning of days.
	Day, From, To nytime.Date
	// Code is a word that says what, and Text says it.
	Code, Text string
	// Cents is the money at stake when known.
	Cents *int64
}

// A FlowAccount is an account of the set.
type FlowAccount struct {
	ID              int64
	Masked, Label   string
	Nickname        string
	Inflow, Outflow int64 // the flows of known value, in cents, out as a positive sum
	Unknown         int   // the flows of unknown value
}

// A FlowReport is the external flows of a set of accounts.
type FlowReport struct {
	// From and To are the days asked for, "" for no bound.
	From, To nytime.Date
	// Accounts are the set's, by id.
	Accounts []FlowAccount
	// Flows are every flow of an account of the set, by day, account and
	// ref; those Internal to the set cancel in its total.
	Flows []CashFlow
	// Inflow and Outflow are the set's flows of known value, in cents,
	// out as a positive sum, without those internal to it.
	Inflow, Outflow int64
	// Warnings are what a return over these days should say.
	Warnings []FlowWarning
	// Waiting counts the file transactions of these days that wait for
	// you, which no flow holds.
	Waiting int
}

// Flows returns the external cash flows of the accounts q selects, over
// its days, in one read.
func (s *Store) Flows(ctx context.Context, q FlowQuery) (*FlowReport, error) {
	o := ExportOptions{From: q.From, To: q.To}
	if _, err := o.tables(); err != nil {
		return nil, err
	}
	var out *FlowReport
	err := s.withRead(ctx, func(r *rtx) error {
		set, all, err := accountSet(r, q.Accounts)
		if err != nil {
			return err
		}
		p, err := readPortable(r, o, sql.NullInt64{}, false)
		if err != nil {
			return err
		}
		coverage, err := exportCoverage(r, sql.NullInt64{})
		if err != nil {
			return err
		}
		out, err = flowReport(r, q, set, all, p, coverage)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// accountSet returns the ids of the accounts that selectors select, as
// FlowQuery.Accounts and ValuationQuery.Accounts say, every account's when
// they select none; and every account of the store, by id, each with its
// label (labelAccounts).
func accountSet(r *rtx, selectors []string) (map[int64]bool, []portableAccount, error) {
	set := map[int64]bool{}
	for _, sel := range selectors {
		id, err := selectAccount(reader(r), sel, false)
		if err != nil {
			return nil, nil, err
		}
		set[id] = true
	}
	var all []portableAccount
	if err := queryEach(reader(r), func(rows *sql.Rows) error {
		var a portableAccount
		var nickname sql.NullString
		err := rows.Scan(&a.id, &a.masked, &nickname)
		a.nickname = cleanNickname(nickname.String)
		all = append(all, a)
		return err
	}, `SELECT account_id, account, nickname FROM accounts ORDER BY account_id`); err != nil {
		return nil, nil, err
	}
	labelAccounts(all)
	if len(set) == 0 {
		for _, a := range all {
			set[a.id] = true
		}
	}
	return set, all, nil
}

// flowReport returns the flows of the accounts of set over q's days: of p,
// what readPortable read of those days in the read r, with coverage, every
// account's, and all, every account of the store with its label. It holds
// the flows, the warnings, and how many file transactions of the days wait
// for you.
func flowReport(r *rtx, q FlowQuery, set map[int64]bool, all []portableAccount, p *portable, coverage []ExportCoverage) (*FlowReport, error) {
	out := &FlowReport{From: q.From, To: q.To}
	for _, a := range all {
		if set[a.id] {
			out.Accounts = append(out.Accounts, FlowAccount{ID: a.id, Masked: a.masked, Label: a.label, Nickname: a.nickname})
		}
	}
	p.accounts = all
	flowsOf(p, set, out)
	out.Warnings = append(out.Warnings, coverageWarnings(out, coverage, p)...)
	where, args := exportFilter(exportTable{day: "day"}, ExportOptions{From: q.From, To: q.To}, sql.NullInt64{})
	var ids []int64
	for id := range set {
		ids = append(ids, id)
	}
	args = append([]any{mustJSON(ids)}, args...)
	err := r.queryRow(`SELECT count(*) FROM entries v WHERE v.source = 'file' AND v.counted_why IN ('held_out', 'uncertain')
		AND v.account_id IN (SELECT value FROM json_each(?))`+strings.Replace(where, " WHERE ", " AND ", 1), args...).Scan(&out.Waiting)
	return out, err
}

// flowsOf adds to out the flows of the rows read of the accounts of set,
// and the warnings of the rows that may be flows.
func flowsOf(p *portable, set map[int64]bool, out *FlowReport) {
	byKey := map[portableKey]*LedgerRow{}
	for i := range p.rows {
		byKey[portableKey{p.rows[i].AccountID, p.rows[i].Ref}] = &p.rows[i]
	}
	warn := func(x *LedgerRow, code, text string, cents *int64) {
		out.Warnings = append(out.Warnings, FlowWarning{
			AccountID: x.AccountID, Ref: x.Ref, Day: x.Day, Code: code,
			Text: text, Cents: cents,
		})
	}
	for i := range p.rows {
		x := &p.rows[i]
		if !set[x.AccountID] {
			continue
		}
		if slices.Contains(x.Flags, "late_api_row") {
			warn(x, "late_api_row", "a file row that may be an API row that counts too: its money may count twice", x.AmountCents)
		}
		switch x.Category {
		case "deposit", "withdrawal", "transfer_in", "transfer_out", "journal":
		case "other":
			otherWarning(p, x, warn)
			continue
		default:
			continue // trades, income, fees and taxes are the return
		}
		o := byKey[portableKey{x.PairAccountID, x.PairRef}]
		if x.PairKind == "journal" && x.PairAccountID == x.AccountID && journalNets(x, o) {
			continue // a journal within one account that nets: nothing moved in or out
		}
		f := CashFlow{
			AccountID: x.AccountID, Account: p.account(x.AccountID).label, Ref: x.Ref, Day: x.Day,
			Category: x.Category, Kind: x.Kind, Description: x.Description,
		}
		if x.PairKind == "journal" && x.PairAccountID != x.AccountID {
			f.PairRef, f.PairAccountID = x.PairRef, x.PairAccountID
			f.Internal = journalNets(x, o) && set[o.AccountID] && o.Day == x.Day
		}
		shares := sharesOf(p, x)
		switch {
		case x.AmountCents == nil:
			warn(x, "unknown_amount", "a flow whose amount the store could not read exactly", nil)
		case len(shares) > 0:
			f.Shares = shares
			var partner []FlowShares
			if o != nil {
				partner = sharesOf(p, o)
			}
			cash := shareCash(p, x)
			f.CashCents = &cash
			if value := sharesValue(p, shares, partner); value != nil {
				v := *value + cash
				f.Cents = &v
			} else {
				warn(x, "unvalued_shares", "shares moved in or out, whose value the store does not know: the account's "+
					"return over this day counts them as gain or loss", nil)
			}
			if cash != 0 {
				warn(x, "shares_with_cash", "shares moved in or out with cash: the flow is both", &cash)
			}
		default:
			cents := *x.AmountCents
			if x.GrossCents != nil {
				cents = *x.GrossCents // the row's own fees are part of the return
			}
			if cents == 0 {
				continue
			}
			f.Cents, f.CashCents = &cents, &cents
		}
		if slices.Contains(x.Flags, "unexpected_sign") {
			warn(x, "unexpected_sign", "a "+x.Category+" of the other sign, counted by its sign", f.Cents)
		}
		if x.Category == "journal" && x.PairKind == "" {
			warn(x, "unpaired_journal", "a journal booked by you without its other side: counted by its sign", f.Cents)
		}
		out.Flows = append(out.Flows, f)
	}
	slices.SortStableFunc(out.Flows, func(a, b CashFlow) int {
		return cmp.Or(cmp.Compare(a.Day, b.Day), cmp.Compare(a.AccountID, b.AccountID), cmp.Compare(a.Ref, b.Ref))
	})
	for i, a := range out.Accounts {
		for _, f := range out.Flows {
			if f.AccountID != a.ID {
				continue
			}
			switch {
			case f.Cents == nil:
				out.Accounts[i].Unknown++
			case *f.Cents > 0:
				out.Accounts[i].Inflow += *f.Cents
			default:
				out.Accounts[i].Outflow -= *f.Cents
			}
		}
	}
	for _, f := range out.Flows {
		switch {
		case f.Internal || f.Cents == nil:
		case *f.Cents > 0:
			out.Inflow += *f.Cents
		default:
			out.Outflow -= *f.Cents
		}
	}
}

// journalNets reports whether x and o, the two sides of a journal, net as
// the export plan's pair requires: of opposite cash and no shares, or of
// opposite shares of one security and no cash.
func journalNets(x, o *LedgerRow) bool {
	if o == nil || x.AmountCents == nil || o.AmountCents == nil {
		return false
	}
	cash := noShares(x) && noShares(o) && *x.AmountCents != 0 && opposite(x.AmountCents, o.AmountCents)
	shares := !noShares(x) && opposite(x.QuantityMicros, o.QuantityMicros) && *x.AmountCents == 0 && *o.AmountCents == 0 &&
		sameSecurity(x, o)
	return cash || shares
}

// sharesOf returns the shares x moved: its quantity of its security, or,
// when the ledger has none, as for an API row of several securities, the
// shares of each of its legs of a security whose quantity is not 0, which
// is nil when the store could not read it exactly. A History file row of a
// quantity off the grid, which has no leg of a security, moves its
// security's shares of a quantity nil. None for cash.
func sharesOf(p *portable, x *LedgerRow) []FlowShares {
	if x.QuantityMicros != nil {
		if *x.QuantityMicros == 0 {
			return nil
		}
		return []FlowShares{{
			Symbol: x.Symbol, SecurityKey: x.SecurityKey, Instrument: p.instrumentID(x.SecurityKey, x.Symbol),
			QuantityMicros: x.QuantityMicros, Price: x.Price,
		}}
	}
	if x.Source == "file" && x.GrossCents != nil && slices.Contains(x.Flags, "inexact") {
		// Its amount and fees were read, so what is off the grid is its
		// quantity.
		return []FlowShares{{Symbol: x.Symbol, SecurityKey: x.SecurityKey, Instrument: p.instrumentID(x.SecurityKey, x.Symbol), Price: x.Price}}
	}
	var shares []FlowShares
	for _, l := range p.legs[portableKey{x.AccountID, x.Ref}] {
		if l.AssetType != "CURRENCY" && (l.QuantityMicros == nil || *l.QuantityMicros != 0) {
			shares = append(shares, FlowShares{
				Symbol: l.Symbol, SecurityKey: l.SecurityKey, Instrument: p.instrumentID(l.SecurityKey, l.Symbol),
				QuantityMicros: l.QuantityMicros, Price: l.Price,
			})
		}
	}
	return shares
}

// shareCash returns the cash that x, a row that moves shares, moved
// besides them, before its own fees, which are part of the return: a
// History file row's gross, its amount before its Fees & Comm; an API
// row's amount with the fees of its legs of a fee type added back, so that
// the cash of its other legs of cash stays part of it.
func shareCash(p *portable, x *LedgerRow) int64 {
	cash := *x.AmountCents
	if x.Source == "file" {
		if x.GrossCents != nil {
			cash = *x.GrossCents
		}
		return cash
	}
	for _, l := range p.legs[portableKey{x.AccountID, x.Ref}] {
		if l.AssetType == "CURRENCY" && l.FeeType != "" && l.CostCents != nil {
			cash -= *l.CostCents // a fee leg's cost is minus its fee
		}
	}
	return cash
}

// sharesValue returns the value in cents of shares, a row's: the sum of
// each one's (shareFlowValue), with partner the shares of the row's other
// side. Nil when one of them has no value.
func sharesValue(p *portable, shares, partner []FlowShares) *int64 {
	var sum int64
	for _, s := range shares {
		v := shareFlowValue(p, s, partner)
		if v == nil {
			return nil
		}
		sum += *v
	}
	return &sum
}

// shareFlowValue returns the value in cents of the shares s, at their
// price, or at that of the shares of their security in partner, times
// their units; a bond's price is a percent of its face. Nil when neither
// has a price, or when s's quantity is not known.
func shareFlowValue(p *portable, s FlowShares, partner []FlowShares) *int64 {
	if s.QuantityMicros == nil {
		return nil
	}
	in, ok := p.instrumentOf(s.SecurityKey, s.Symbol)
	if !ok || in.multiplier == 0 {
		return nil
	}
	units := new(big.Rat).SetFrac64(*s.QuantityMicros, 1e6)
	units.Mul(units, new(big.Rat).SetFloat64(in.multiplier))
	prices := []*float64{s.Price}
	for _, o := range partner {
		// One security as sameSecurity names it: by key, or by symbol when
		// neither has a key.
		if s.SecurityKey != "" || o.SecurityKey != "" {
			if s.SecurityKey == o.SecurityKey {
				prices = append(prices, o.Price)
			}
		} else if s.Symbol != "" && strings.EqualFold(s.Symbol, o.Symbol) {
			prices = append(prices, o.Price)
		}
	}
	if units.Sign() < 0 {
		v, _ := shareValue(in, new(big.Rat).Neg(units), prices...)
		if v != nil {
			n := -*v
			return &n
		}
		return nil
	}
	v, _ := shareValue(in, units, prices...)
	return v
}

// movesNothing reports whether x, a row booked other, is by its rule one
// that moves nothing in or out: a sweep, a History file's holding or
// corporate action, or a trade that the rules could not read, which is the
// return.
func movesNothing(x *LedgerRow) bool {
	return x.Rule == "journal.sweep" || x.Rule == "file.sweep" || x.Rule == "file.holding" || strings.HasPrefix(x.Rule, "trade.")
}

// otherWarning warns of a row booked other that may move money or shares
// in or out: one that moves shares, by its quantity or a leg's, or a
// journal or transfer of shares of a quantity the store could not read
// exactly, and cash that nothing classifies.
func otherWarning(p *portable, x *LedgerRow, warn func(*LedgerRow, string, string, *int64)) {
	switch {
	case movesNothing(x):
	case x.AmountCents == nil:
		warn(x, "unknown_amount", "a row whose amount the store could not read exactly, booked other", nil)
	case x.QuantityMicros == nil && slices.Contains(x.Flags, "inexact") && (x.Rule == "file.shares" || x.Rule == "journal.shares"):
		warn(x, "unclassified_shares", "shares moved in or out, of a quantity the store could not read exactly, by a "+
			"row booked other: if it is a transfer, a return over this day is not to be trusted", nil)
	case slices.ContainsFunc(sharesOf(p, x), func(s FlowShares) bool { return s.QuantityMicros != nil }):
		warn(x, "unclassified_shares", "shares moved in or out by a row booked other: if it is a transfer, set its "+
			"category (schwabtx edit), or a return over this day is not to be trusted", nil)
	case *x.AmountCents != 0:
		warn(x, "unclassified_cash", "cash that nothing classifies, booked other: counted as part of the return; "+
			"set its category with schwabtx edit if it came in or went out", x.AmountCents)
	}
}

// coverageWarnings returns, for each account of the report, the runs of
// days, from its first row or From to its last or To, that neither the API
// nor a complete History file covers: their flows may be missing.
func coverageWarnings(out *FlowReport, coverage []ExportCoverage, p *portable) []FlowWarning {
	var warnings []FlowWarning
	for _, a := range out.Accounts {
		// The days asked for, or, without a bound, the account's first or
		// last row's.
		var first, last nytime.Date
		for _, x := range p.rows {
			if x.AccountID == a.ID && x.Day != "" {
				if first == "" || x.Day < first {
					first = x.Day
				}
				last = max(last, x.Day)
			}
		}
		from, to := cmp.Or(out.From, first), cmp.Or(out.To, last)
		if from == "" || to == "" {
			continue
		}
		for _, gap := range coverageGaps(coverage, a.ID, from, to, "api", "file") {
			warnings = append(warnings, FlowWarning{
				AccountID: a.ID, From: gap[0], To: gap[1], Code: "not_whole",
				Text: fmt.Sprintf("%s's history from %s to %s is not whole: neither the API nor a complete History file "+
					"covers it, so flows may be missing", a.Label, gap[0], gap[1]),
			})
		}
	}
	return warnings
}

// coverageGaps returns the runs of days in [from, to] that no coverage of
// the account by one of sources holds.
func coverageGaps(coverage []ExportCoverage, account int64, from, to nytime.Date, sources ...string) [][2]nytime.Date {
	var runs [][2]nytime.Date
	for _, c := range coverage {
		if c.AccountID == account && slices.Contains(sources, c.Source) {
			runs = append(runs, [2]nytime.Date{c.From, c.To})
		}
	}
	return uncovered(from, to, runs)
}

// uncovered returns the runs of days in [from, to] that no run of runs
// holds.
func uncovered(from, to nytime.Date, runs [][2]nytime.Date) [][2]nytime.Date {
	slices.SortFunc(runs, func(a, b [2]nytime.Date) int { return cmp.Compare(a[0], b[0]) })
	var out [][2]nytime.Date
	next := from
	for _, r := range runs {
		if r[1] < next {
			continue
		}
		if r[0] > next {
			end := min(dayBefore(r[0]), to)
			if next <= end {
				out = append(out, [2]nytime.Date{next, end})
			}
		}
		next = max(next, dayAfter(r[1]))
		if next > to {
			return out
		}
	}
	if next <= to {
		out = append(out, [2]nytime.Date{next, to})
	}
	return out
}

// dayAfter and dayBefore return the next and the previous calendar day.
func dayAfter(d nytime.Date) nytime.Date  { return shiftDay(d, 1) }
func dayBefore(d nytime.Date) nytime.Date { return shiftDay(d, -1) }

// shiftDay returns d moved by n calendar days.
func shiftDay(d nytime.Date, n int) nytime.Date {
	t, err := time.Parse(time.DateOnly, string(d))
	if err != nil {
		return d
	}
	return nytime.Date(t.AddDate(0, 0, n).Format(time.DateOnly))
}

// Line returns the warning as a line of a list.
func (w FlowWarning) Line(label string) string {
	var parts []string
	if w.Day != "" {
		parts = append(parts, string(w.Day))
	}
	parts = append(parts, label)
	if w.Ref != "" {
		parts = append(parts, w.Ref)
	}
	if w.Cents != nil {
		parts = append(parts, formatCents(*w.Cents))
	}
	return strings.Join(parts, "  ") + ": " + w.Code + ": " + w.Text
}
