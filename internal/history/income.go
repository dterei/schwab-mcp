package history

import (
	"cmp"
	"context"
	"slices"

	"github.com/dterei/schwab-mcp/internal/nytime"
)

// The income of accounts over a period, with its taxes and fees, from the
// ledger's counted rows (docs/store.md "Income"). Every figure is signed as
// its cash moved: in positive, out negative.

// The figures of an Income: Net is the sum of those before it, and a return
// of capital, which is no income, stands apart.
const (
	Dividends = iota
	Interest
	InterestPaid
	Tax
	Fees
	TradeFees
	Net
	ReturnOfCapital
)

// IncomeNames are the figures' names.
var IncomeNames = [...]string{"dividends", "interest", "interest paid", "tax", "fees", "trade fees", "net", "return of capital"}

// An Income is the figures of a group of rows.
type Income [len(IncomeNames)]Sum

// A Sum is what the rows of a figure add up to.
type Sum struct {
	cents int64
	// added says that a row that counts adds to it, waits that a row that
	// waits for you would, and unknown that it is not known.
	added, waits, unknown bool
}

// Value returns the sum in cents, nil when it is not known: when one of its
// rows could not be read exactly, or when it has none, but one waits for
// you or may be missing.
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

// sumOf returns what a row of cents adds: nothing when they are 0, and a sum
// that is not known when they are nil.
func sumOf(cents *int64) Sum {
	if cents == nil {
		return Sum{added: true, unknown: true}
	}
	return Sum{cents: *cents, added: *cents != 0}
}

func (in *Income) add(o Income) {
	for i := range in {
		in[i].add(o[i])
	}
}

// settle makes the figures not known that have no row but may lack one: one
// that waits, or, unless whole, one that the store does not hold.
func (in *Income) settle(whole bool) {
	for i, s := range in {
		in[i].unknown = s.unknown || !s.added && (s.waits || !whole)
	}
}

// An IncomeReport is the income of accounts over days: by account, by month,
// by symbol, the largest net first, whatever its sign, and in total.
type IncomeReport struct {
	From, To        nytime.Date
	Accounts        []IncomeAccount
	Months, Symbols []IncomeGroup
	Total           Income
	Warnings        []ReportWarning
}

// An IncomeAccount is an account's income.
type IncomeAccount struct {
	ID            int64
	Masked, Label string
	Income
}

// An IncomeGroup is the income of a month, such as 2026-01, or of a symbol:
// an option's is its underlying's, and "" that of the rows that name none.
type IncomeGroup struct {
	Name string
	Income
}

// Income returns the income of the accounts and days of q, which Period
// settles, in one read.
func (s *Store) Income(ctx context.Context, q ReportQuery) (out *IncomeReport, err error) {
	err = s.withRead(ctx, func(r *rtx) error { out, err = readIncome(r, q); return err })
	return out, err
}

// Income returns the income of the accounts and days of q as Store.Income
// does.
func (r *Reader) Income(ctx context.Context, q ReportQuery) (out *IncomeReport, err error) {
	err = r.read(ctx, func(t *rtx) error { out, err = readIncome(t, q); return err })
	return out, err
}

func readIncome(r *rtx, q ReportQuery) (*IncomeReport, error) {
	in, err := readReport(r, q)
	if err != nil {
		return nil, err
	}
	return incomeOf(in), nil
}

// incomeOf makes the report of what was read: it sums the rows, and says of
// each group whether a figure without a row is 0 or not known.
func incomeOf(in *reportInput) *IncomeReport {
	out := &IncomeReport{From: in.From, To: in.To}
	if len(in.accounts) == 0 {
		out.Total.settle(false)
		out.Warnings = []ReportWarning{noAccount}
		return out
	}
	sums := sumIncome(in)
	var gaps [][2]nytime.Date // the runs of days that may lack rows of an account
	for _, a := range in.accounts {
		missing, warnings := in.missing(a)
		for _, f := range in.undated[a.id] {
			missing = append(missing, f.days)
			sums.doubts.add(a.id, "undated_rows", f.ref)
		}
		income := sums.accounts[a.id]
		income.settle(missing == nil)
		out.Accounts = append(out.Accounts, IncomeAccount{ID: a.id, Masked: a.masked, Label: a.label, Income: income})
		out.Warnings = slices.Concat(out.Warnings, warnings, sums.doubts.warnings(a, incomeDoubts))
		gaps = append(gaps, missing...)
	}
	for m := in.From[:7]; m <= in.To[:7]; m = shiftDay(m+"-01", 31)[:7] {
		income := sums.months[m]
		income.settle(!slices.ContainsFunc(gaps, func(g [2]nytime.Date) bool { return g[0][:7] <= m && m <= g[1][:7] }))
		out.Months = append(out.Months, IncomeGroup{string(m), income})
	}
	for symbol, income := range sums.symbols {
		income.settle(gaps == nil)
		out.Symbols = append(out.Symbols, IncomeGroup{symbol, income})
	}
	slices.SortFunc(out.Symbols, func(a, b IncomeGroup) int {
		return cmp.Or(cmp.Compare(abs(b.Income[Net].cents), abs(a.Income[Net].cents)), cmp.Compare(a.Name, b.Name))
	})
	out.Total = sums.total
	out.Total.settle(gaps == nil)
	return out
}

// incomeSums are the rows of a report, summed by group, and those in doubt.
type incomeSums struct {
	accounts map[int64]Income
	months   map[nytime.Date]Income
	symbols  map[string]Income
	total    Income
	doubts   doubts
}

// sumIncome sums the rows of in, and finds those in doubt.
func sumIncome(in *reportInput) *incomeSums {
	out := &incomeSums{accounts: map[int64]Income{}, months: map[nytime.Date]Income{}, symbols: map[string]Income{}, doubts: doubts{}}
	for _, x := range in.rows {
		doubt := func(code string, money ...namedCents) { out.doubts.add(x.AccountID, code, x.Ref, money...) }
		ruled := x.Rule != "user" // booked by a rule, not by you
		guess := ruled && slices.Contains(x.Flags, "unknown_wording")
		if h, ok := in.linked[portableKey{x.AccountID, x.Ref}]; ok && ruled && (guess || x.Category == "other" || h.category == "fee") {
			// The API's words do not say what the row is, or that it is a fee,
			// but its History row does.
			x.Category, guess = h.category, false
		}
		if ruled && x.Category == "other" && !movesNothing(&x) {
			switch {
			case x.AmountCents == nil:
				doubt("unclassified_cash")
			case *x.AmountCents != 0:
				doubt("unclassified_cash", namedCents{"cash", *x.AmountCents})
			}
		}
		action := in.action(&x)
		row := incomeOfRow(&x, action)
		if row == (Income{}) {
			if !x.Counted && fileActions[action].family == "reversal" || slices.Contains(x.Flags, "unpaired_reversal") {
				doubt("waiting_row") // the fee of the trade that it cancels counts until you decide
			}
			continue
		}
		var money []namedCents
		for i, s := range row {
			if i != Net && s.added && !s.unknown {
				money = append(money, namedCents{IncomeNames[i], s.cents})
			}
		}
		if x.Counted {
			if row[Net].unknown || row[ReturnOfCapital].unknown {
				doubt("unknown_amount")
			}
			if slices.ContainsFunc(x.Flags, func(f string) bool {
				// Your decision on its count settles all but late_api_row, which comes after it.
				return slices.Contains(sourcesDiffer, f) && (x.CountedWhy != "user" || f == "late_api_row")
			}) {
				doubt("sources_differ", money...)
			}
			if guess {
				doubt("unknown_wording", money...)
			}
		} else {
			doubt("waiting_row", money...)
			for i, s := range row {
				row[i] = Sum{waits: s.added}
			}
		}
		out.total.add(row)
		addTo(out.accounts, x.AccountID, row)
		addTo(out.months, x.Day[:7], row)
		addTo(out.symbols, in.underlying(x.SecurityKey, x.Symbol), row)
	}
	return out
}

func addTo[K comparable](groups map[K]Income, k K, row Income) {
	in := groups[k]
	in.add(row)
	groups[k] = in
}

// sourcesDiffer are the flags of a row that another source of its day
// lacks, or has more than once or otherwise.
var sourcesDiffer = []string{
	"absent_earlier", "counts_differ", "late_api_row", "missing_from_later", "near_duplicate", "not_in_files",
	"split_by_security", "symbol_unsure",
}

// incomeDoubts are what the warnings of rows say, in their order.
var incomeDoubts = []doubtText{
	{"undated_rows", "rows without a date, which may be of these days, so in no figure: export the file's days again, import that, " +
		"then schwabtx import -forget REF"},
	{"unknown_amount", "an amount or a fee that the store could not read exactly, so its figures and net are not known"},
	{"waiting_row", "waiting for your decision, so in no figure (schwabtx status -review)"},
	{"sources_differ", "counted, though your sources disagree about them (schwabtx status -review -all)"},
	{"unknown_wording", "counted by a guess at Schwab's wording: import a History export of the day, which says what it is, or " +
		"schwabtx edit REF -category NAME"},
	{"unclassified_cash", "cash that nothing classifies, so in no figure: if it is income, tax or a fee, schwabtx edit REF -category NAME"},
}

// incomeOfRow returns what a row adds to each figure, given the Action of
// its History row (reportInput.action).
func incomeOfRow(x *LedgerRow, action string) (in Income) {
	// The amount before the row's own fee, and that fee. A fee row that holds
	// its amount as both comes to 0 and the fee.
	money, fee := sumOf(x.GrossCents), sumOf(x.FeesCents)
	if x.Source == "api" && x.Kind != "TRADE" {
		// An event has no fee: what its legs give as one is its own cash.
		money, fee = sumOf(x.AmountCents), Sum{}
	}
	fee.cents = -fee.cents
	switch x.Category {
	case "dividend":
		if action == "returnofcapital" {
			in[ReturnOfCapital] = money
		} else {
			in[Dividends] = money
		}
	case "interest":
		// Its Action says whether it was paid or earned, or else its sign.
		paid, earned := action == "margininterest", action == "creditinterest" || action == "bankinterest" || action == "bondinterest"
		if !paid && !earned {
			paid, earned = money.unknown || money.cents < 0, money.unknown || money.cents >= 0
		}
		if paid {
			in[InterestPaid] = money
		}
		if earned {
			in[Interest] = money
		}
	case "tax":
		in[Tax] = money
	case "fee":
		in[Fees] = money
	}
	switch {
	case x.PairKind == "reversal" || x.Source == "file" && fileActions[action].family == "reversal":
		// A trade that was cancelled, or its cancel: the fee came back. An
		// API cancel gives it back itself.
	case x.Category == "buy" || x.Category == "sell" || x.Category == "other":
		in[TradeFees] = fee
	default:
		in[Fees].add(fee)
	}
	for _, s := range in[:Net] {
		in[Net].add(s)
	}
	return in
}
