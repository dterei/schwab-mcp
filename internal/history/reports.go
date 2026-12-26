package history

import (
	"cmp"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dterei/schwab-mcp/internal/nytime"
)

// What a report over a period rests on: its days, what it reads of the
// store, its sums, and its warnings, of the days that may lack rows and of
// the rows in doubt.

// A ReportQuery says whose rows a report sums, over which days.
type ReportQuery struct {
	// Accounts select the accounts, as FlowQuery.Accounts does.
	Accounts []string
	// From and To are the first day and the last.
	From, To nytime.Date
	// last is the last day that an export can cover, which Period sets.
	last nytime.Date
}

// Period returns q with its days settled: To yesterday, New York's, when it
// is left out or later, since no export covers its own day, and From the 1
// January of To's year when it is left out.
func (q ReportQuery) Period(now time.Time) (ReportQuery, error) {
	q.last = dayBefore(nytime.DateOf(now))
	q.To = cmp.Or(q.To, q.last)
	if !isDay(string(q.To)) {
		return q, errors.New("the last day is not a date (YYYY-MM-DD)")
	}
	q.To = min(q.To, q.last)
	q.From = cmp.Or(q.From, q.To[:4]+"-01-01")
	if !isDay(string(q.From)) {
		return q, errors.New("the first day is not a date (YYYY-MM-DD)")
	}
	if q.From > q.To {
		return q, fmt.Errorf("-from %s is after the last day, %s", q.From, q.To)
	}
	return q, nil
}

// lateDays is how many days after its own day a row may be posted
// (matchRules), so that an export may lack rows of its last days.
const lateDays = 5

// A reportInput is what a report reads of the store.
type reportInput struct {
	ReportQuery
	accounts []reportAccount
	coverage []ExportCoverage
	// rows are the days' rows that count, or that wait for you.
	rows []LedgerRow
	// linked are the History rows that API rows are linked to, by the
	// latter: of several, one whose Action says close or cover, else the one
	// with the most cash.
	linked map[portableKey]linkedRow
	// undated are the History files with rows without a date, which make
	// no transaction, by account.
	undated map[int64][]undatedFile
	names   *portable // names the securities
}

// A reportAccount is an account of a report, with the first and the last
// day that must be covered for it to lack no row: the report's days, and
// those after them on which their rows may be posted, but none from before
// the account started or from after it ended, as you decided.
type reportAccount struct {
	portableAccount
	from, to nytime.Date
}

// A linkedRow is what a History row says of the API row linked to it.
type linkedRow struct{ category, action string }

// An undatedFile is a file with a row that may be of any of these days.
type undatedFile struct {
	ref  string
	days [2]nytime.Date
}

// newReportAccount returns a, which you said started and ended on those
// days, "" for none, as an account of the report that q asks for.
func newReportAccount(q ReportQuery, a portableAccount, start, end nytime.Date) reportAccount {
	r := reportAccount{portableAccount: a, from: max(q.From, start), to: q.To}
	if r.from <= q.To {
		r.to = max(q.To, min(shiftDay(q.To, lateDays), q.last))
	}
	if end != "" {
		r.to = min(r.to, end)
	}
	return r
}

// readReport reads what the report that q asks for needs.
func readReport(r *rtx, q ReportQuery) (*reportInput, error) {
	w := reader(r)
	in := &reportInput{ReportQuery: q, linked: map[portableKey]linkedRow{}, undated: map[int64][]undatedFile{}, names: &portable{}}
	set, all, err := accountSet(r, q.Accounts)
	if err != nil {
		return nil, err
	}
	lives, err := accountLives(w)
	if err != nil {
		return nil, err
	}
	for _, a := range all {
		if set[a.id] {
			in.accounts = append(in.accounts, newReportAccount(q, a, lives[lifeSubject(a.id, "start")], lives[lifeSubject(a.id, "end")]))
		}
	}
	if in.coverage, err = exportCoverage(r, sql.NullInt64{}); err != nil {
		return nil, err
	}
	if in.names.securities, err = readSecurities(w); err != nil {
		return nil, err
	}
	if err := queryEach(w, func(rows *sql.Rows) error {
		x, err := scanLedgerRow(rows)
		in.rows = append(in.rows, x)
		return err
	}, entrySelect+` WHERE (e.counted = 1 OR e.counted_why IN ('held_out', 'uncertain') OR e.flags LIKE '%linked_api_uncounted%')
		AND e.day BETWEEN ? AND ? AND e.account_id IN (SELECT value FROM json_each(?)) ORDER BY e.day, e.account_id, e.ref`,
		string(q.From), string(q.To), in.ids()); err != nil {
		return nil, err
	}
	if err := queryEach(w, func(rows *sql.Rows) error {
		var k portableKey
		var l linkedRow
		err := rows.Scan(&k.account, &k.ref, &l.category, &l.action)
		in.linked[k] = l
		return err
	}, `SELECT m.account_id, m.api_ref, e.category, coalesce(e.kind, '') FROM matches m
		JOIN entries e ON e.account_id = m.account_id AND e.ref = m.file_ref
		ORDER BY coalesce(lower(e.kind) IN ('buy to close', 'sell to close', 'buy to cover'), 0), abs(e.amount_cents), m.file_ref`); err != nil {
		return nil, err
	}
	err = queryEach(w, func(rows *sql.Rows) error {
		var account int64
		var f undatedFile
		err := rows.Scan(&account, &f.ref, &f.days[0], &f.days[1])
		in.undated[account] = append(in.undated[account], f)
		return err
	}, `SELECT account_id, ref, max(coalesce(covers_from, ?1), ?1) AS a, min(coalesce(covers_to, ?2), ?2) AS b FROM files
		WHERE warnings LIKE '%undated_rows%' AND kind <> 'realized_csv' AND forgotten = 0 AND a <= b ORDER BY ref`,
		string(q.From), string(q.To))
	return in, err
}

// ids returns the accounts' ids as a list for json_each.
func (in *reportInput) ids() string {
	var ids []int64
	for _, a := range in.accounts {
		ids = append(ids, a.id)
	}
	return mustJSON(ids)
}

// action returns the Action, normalized, of the History row that x is or is
// linked to, "" for none.
func (in *reportInput) action(x *LedgerRow) string {
	if x.Source == "file" {
		return normalAction(x.Kind)
	}
	return normalAction(in.linked[portableKey{x.AccountID, x.Ref}].action)
}

// underlying names the instrument of a key and a symbol as instrumentID
// does, but an option by its underlying.
func (in *reportInput) underlying(key, symbol string) string {
	i, _ := in.names.instrumentOf(key, symbol)
	return cmp.Or(in.names.securities[key].underlying, i.contract.Root, in.names.instrumentID(key, symbol))
}

// missing returns the runs of a's days that may lack rows, nil for none,
// and the warnings that say so.
func (in *reportInput) missing(a reportAccount) (runs [][2]nytime.Date, warnings []ReportWarning) {
	warn := func(days [2]nytime.Date, format string) {
		warnings = append(warnings, notWhole(a, days, format))
	}
	for _, gap := range coverageGaps(in.coverage, a.id, a.from, a.to, "api", "file") {
		runs = append(runs, [2]nytime.Date{max(a.from, shiftDay(gap[0], -lateDays)), gap[1]})
		none := coverageGaps(in.coverage, a.id, gap[0], gap[1], "file_unknown")
		for _, days := range uncovered(gap[0], gap[1], none) {
			warn(days, "rows of %s to %s may be missing, as nothing says that the History export of those days holds every type "+
				"and symbol: if it does, schwabtx edit F… -completeness complete")
		}
		for _, days := range none {
			text := "no complete History export covers %s to %s, so rows of those days, or late ones of the 5 days before, may be " +
				"missing: export as JSON from the last transaction before them on, every type and no symbol, then schwabtx import " +
				"-all-types FILE"
			if days[0] == a.from {
				text += fmt.Sprintf("; if the account opened in the period, export from its first transaction on, and schwabtx edit A%d "+
					"-start its day", a.id)
			}
			warn(days, text)
		}
	}
	return runs, warnings
}

// A Sum is what the rows of a figure add up to.
type Sum struct {
	cents int64
	// added says that a row that counts adds to it, waits that a row that
	// waits for you, or a lot without a known gain, would, and unknown that it
	// is not known.
	added, waits, unknown bool
}

// Value returns the sum in cents, nil when it is not known: when one of its
// rows could not be read exactly, or when it has none, but one waits or may
// be missing.
func (s Sum) Value() *int64 {
	if s.unknown {
		return nil
	}
	return &s.cents
}

// Any reports whether a row adds to the sum, or waits to.
func (s Sum) Any() bool { return s.added || s.waits }

func (s *Sum) add(o Sum) {
	*s = Sum{s.cents + o.cents, s.added || o.added, s.waits || o.waits, s.unknown || o.unknown}
}

// settle makes the sum not known when it has no row but may lack one: one
// that waits, or, unless whole, one that the store does not hold.
func (s *Sum) settle(whole bool) {
	s.unknown = s.unknown || !s.added && (s.waits || !whole)
}

// A ReportWarning is what to know of an account's figures, days that may
// lack rows or rows in doubt, and what settles it.
type ReportWarning struct {
	AccountID  int64  // 0 for a store without an account
	Account    string // its label, as CashFlow.Account
	Code, Text string
	From, To   nytime.Date // the days, "" for rows
	Refs       []string    // the rows, or their files, nil for days
}

// notWhole returns the warning of days of a that may lack rows: format, of
// the first and the last.
func notWhole(a reportAccount, days [2]nytime.Date, format string) ReportWarning {
	return ReportWarning{
		AccountID: a.id, Account: a.label, Code: "not_whole", Text: fmt.Sprintf(format, days[0], days[1]), From: days[0], To: days[1],
	}
}

// noAccount is the one warning of a store without an account.
var noAccount = ReportWarning{
	Code: "no_account", Text: "the store holds no account yet; schwabtx import adds the accounts of a snapshot or an export",
}

// Line returns the warning as a line of a list.
func (w ReportWarning) Line() string {
	if w.Account == "" {
		return w.Text
	}
	return w.Account + ": " + w.Text
}

// doubts are the rows in doubt, by account and code.
type doubts map[doubtKey]doubt

type doubtKey struct {
	account int64
	code    string
}

// A doubt is the rows of an account that are in doubt for one reason, and
// the sums of their money, by name.
type doubt struct {
	refs  []string
	money []namedCents
}

type namedCents struct {
	name  string
	cents int64
}

// add adds the row ref, with its money, to the account's of code.
func (d doubts) add(account int64, code, ref string, money ...namedCents) {
	k := doubtKey{account, code}
	o := d[k]
	o.refs = append(o.refs, ref)
	for _, m := range money {
		i := slices.IndexFunc(o.money, func(n namedCents) bool { return n.name == m.name })
		if i < 0 {
			o.money = append(o.money, m)
			continue
		}
		o.money[i].cents += m.cents
	}
	d[k] = o
}

// A doubtText is what the warning of the rows of a code says.
type doubtText struct{ code, text string }

// warnings returns a's warnings, one for each code of texts that has a row:
// its text, the money, and the first five refs.
func (d doubts) warnings(a reportAccount, texts []doubtText) []ReportWarning {
	var out []ReportWarning
	for _, t := range texts {
		o, ok := d[doubtKey{a.id, t.code}]
		if !ok {
			continue
		}
		rows := strings.Join(o.refs[:min(len(o.refs), 5)], ", ")
		if n := len(o.refs) - 5; n > 0 {
			rows += fmt.Sprintf(" and %d more", n)
		}
		if o.money != nil {
			var sums []string
			for _, m := range o.money {
				sums = append(sums, m.name+" "+formatCents(m.cents))
			}
			rows = strings.Join(sums, ", ") + " (" + rows + ")"
		}
		out = append(out, ReportWarning{AccountID: a.id, Account: a.label, Code: t.code, Text: t.text + ": " + rows, Refs: o.refs})
	}
	return out
}
