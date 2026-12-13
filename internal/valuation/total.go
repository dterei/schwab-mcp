package valuation

import (
	"fmt"
	"strconv"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// totalOf returns the total of the set of accounts, whose days are each of
// days, of each of them (D31):
//
//   - when no account is missing, the sum of their values, exact when
//     every account is exact and else rebuilt, the worst of their marks;
//   - else missing, with the reason account_missing, which names the
//     accounts that are missing by their refs, A and their ids; and, when
//     each account has a value or a known part, their sum, the known part,
//     which is shown and never a value.
//
// So the total is missing on every day before the eve of its youngest
// account's history, as that account is, unless your decision says when
// that account started (D30), which makes each day before it exact and 0
// for the account, but for the days that the account is missing on still,
// as the total is: every day before the start, when something before it
// contradicts the decision (start_contradicted), and those from the zero
// anchor's market date, the session before the start, when the stretch
// from the zero anchor, crossable, does not agree (disagrees). Its cash is
// the accounts' cash, when every one's is known, and a carrier covers its
// day when one covers every account's. A set of no account has no total:
// each of its days is missing, no_account. A sum that does not fit in
// cents leaves the day missing, unpriced.
func totalOf(accounts []AccountSeries, days []calendarDay) []Day {
	out := make([]Day, len(days))
	for j, c := range days {
		d := Day{Day: c.day, Mark: Exact, Covered: len(accounts) > 0}
		var values, cash []int64
		var missing []AccountSeries
		known, cashKnown := true, true
		for _, as := range accounts {
			x := as.Days[j]
			d.Covered = d.Covered && x.Covered
			switch x.Mark {
			case Missing:
				missing = append(missing, as)
			case Rebuilt:
				d.Mark = Rebuilt
			}
			switch {
			case x.Cents != nil:
				values = append(values, *x.Cents)
			case x.KnownCents != nil:
				values = append(values, *x.KnownCents)
			default:
				known = false
			}
			if x.CashCents == nil {
				cashKnown = false
			} else {
				cash = append(cash, *x.CashCents)
			}
		}
		if sum, ok := sumCents(cash); cashKnown && ok && len(accounts) > 0 {
			d.CashCents = new(sum)
		}
		sum, fits := sumCents(values)
		switch {
		case len(accounts) == 0:
			d.Mark = Missing
			d.Reasons = []Reason{{Code: "no_account", Text: "the set holds no account, so it has no total"}}
		case len(missing) > 0:
			d.Mark = Missing
			d.Reasons = []Reason{accountMissing(missing)}
			if known && fits {
				d.KnownCents = new(sum)
			}
		case !fits:
			d.Mark = Missing
			d.Reasons = []Reason{{Code: "unpriced", Text: "the total of the accounts' values does not fit"}}
		default:
			d.Cents = new(sum)
		}
		out[j] = d
	}
	return out
}

// accountMissing returns the reason account_missing of a total's day whose
// accounts missing are missing: their refs, A and their ids, and their
// labels.
func accountMissing(missing []AccountSeries) Reason {
	r := Reason{Code: "account_missing"}
	names := make([]string, len(missing))
	for i, as := range missing {
		ref := "A" + strconv.FormatInt(as.AccountID, 10)
		r.Refs = append(r.Refs, ref)
		names[i] = as.Label
		if names[i] == "" {
			names[i] = ref
		}
	}
	verb := "has"
	if len(missing) > 1 {
		verb = "have"
	}
	r.Text = fmt.Sprintf("%s %s no value on the day, which the set's total needs", joinAnd(names), verb)
	return r
}

// flowsOf returns the flows of report, the input's, that keep says to
// keep, of the days from from to to, in its order; none when the input
// holds no flows.
func flowsOf(report *history.FlowReport, from, to nytime.Date, keep func(history.CashFlow) bool) []history.CashFlow {
	if report == nil {
		return nil
	}
	var out []history.CashFlow
	for _, f := range report.Flows {
		if from <= f.Day && f.Day <= to && keep(f) {
			out = append(out, f)
		}
	}
	return out
}
