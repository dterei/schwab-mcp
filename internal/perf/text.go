package perf

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/dterei/schwab-mcp/internal/nytime"
	"github.com/dterei/schwab-mcp/internal/returns"
)

// The texts that perf writes hold codes, dates, refs and percents only: no
// label, no dollars and nothing as the caller gave it, so that a surface
// can pass them on as they are, the MCP server as stored text, whose dates
// stay whole. Every command they name is schwabtx values, its accounts
// named by their refs, A and the account's id.

// Line returns the period's line: its days, and which rules chose its
// ends, as FromIs and ToIs say.
func (p Period) Line() string {
	return fmt.Sprintf("from the end of %s to the end of %s, %s: %s", p.From, p.To, plural(p.Days, "day"), p.chosen())
}

// chosen says which rules chose p's ends.
func (p Period) chosen() string {
	one := p.From == p.To
	switch {
	case p.FromIs == Asked && p.ToIs == Asked:
		return "as -from and -to ask"
	case p.FromIs == FirstValued && p.ToIs == LastValued:
		return "the first and the last day that the total has a value"
	case p.FromIs == FirstReached && p.ToIs == LastEnded && one:
		return fmt.Sprintf("no snapshot's holdings reach a day before %s, the last day that has ended, so the series is that day alone", p.From)
	case p.FromIs == FirstReached && p.ToIs == LastEnded && p.FirstValued == "":
		return "the total has a value on no day, so from the first day that a snapshot's holdings reach to the last day that has ended"
	case p.FromIs == FirstReached && p.ToIs == LastEnded:
		return fmt.Sprintf("the total has a value on %s only, so from the first day that a snapshot's holdings reach to the last day "+
			"that has ended", p.FirstValued)
	case p.FromIs == Asked && p.ToIs == LastValued:
		return "-from as asked, to the last day after it that the total has a value"
	case p.FromIs == Asked && p.ToIs == LastEnded && one:
		return "-from as asked, which is the last day that has ended"
	case p.FromIs == Asked && p.ToIs == LastEnded:
		return "-from as asked; the total has a value on no day after it, so to the last day that has ended"
	case p.FromIs == FirstValued && p.ToIs == Asked:
		return "from the first day before -to that the total has a value, to -to as asked"
	case p.FromIs == FirstReached && p.ToIs == Asked && one:
		return "no snapshot's holdings reach a day before -to, so the series is that day alone"
	case p.FromIs == FirstReached && p.ToIs == Asked:
		return "the total has a value on no day before -to, so from the first day that a snapshot's holdings reach, to -to as asked"
	}
	return fmt.Sprintf("from %s and to %s", p.FromIs, p.ToIs)
}

// The texts of a figure that has no number.
const (
	refusedText        = "the store does not support a return over the period, for what refused says"
	tooLargeText       = "the figures are too large for a rate"
	annualTooLargeText = "the rate a year is too large to give"
	noSignChangeText   = "the cash of the period, its start value put in, its flows and its end value taken out, is all of one sign, " +
		"so no rate fits it"
	// oneDay is why a period of one day has no return.
	oneDay = "a return runs from the end of one day to the end of a later one"
)

// noDaysWhy returns why every row of p, a period of no days, has no
// return, which the rules that chose its ends say: of a set of the
// accounts of refs, which a command names only when p.Narrowed.
func noDaysWhy(p Period, refs []string) Why { return noDaysOf(p, refs, true) }

// benchmarkNoDaysWhy returns why a benchmark's price return over p, a
// period of no days, has none: as noDaysWhy, without the value and flows
// that a row's return needs.
func benchmarkNoDaysWhy(p Period, refs []string) Why { return noDaysOf(p, refs, false) }

// noDaysOf returns noDaysWhy's reason, saying what a row's return needs
// when flows is set.
func noDaysOf(p Period, refs []string, flows bool) Why {
	if !p.Narrowed {
		refs = nil
	}
	d := p.From
	var text string
	switch {
	case p.FromIs == FirstReached:
		text = fmt.Sprintf("no snapshot's holdings reach a day before %s, so the series is that day alone, and %s; %s says what keeps the "+
			"day before without a value", d, oneDay, valuesGaps(refs, dayBefore(d), d))
	case p.ToIs == LastEnded:
		text = fmt.Sprintf("-from %s is the last day that has ended, and %s", d, oneDay)
	default:
		before := dayBefore(d)
		text = fmt.Sprintf("-from and -to are one day, and %s: the return of %s alone runs from the end of %s, as -from %s -to %s",
			oneDay, d, before, before, d)
		if flows {
			text += fmt.Sprintf(", and needs a value on %s and the flows of %s", before, d)
		}
	}
	return Why{NoDays, text}
}

// noCapitalText says why a time-weighted return has none when the capital
// invested over its sub-period from from to to is 0 or less.
func noCapitalText(from, to nytime.Date) string {
	return fmt.Sprintf("the capital invested from the end of %s to the end of %s is 0 or less, so the time-weighted return has no meaning",
		from, to)
}

// lostAllText says why a time-weighted return has none when its
// sub-period from from to to lost more than all of its capital.
func lostAllText(from, to nytime.Date) string {
	return fmt.Sprintf("from the end of %s to the end of %s the portfolio lost more than all of its capital, so the time-weighted "+
		"return has no meaning", from, to)
}

// nothingHeldText says why a time-weighted return has none when nothing
// was held over its period from from to to.
func nothingHeldText(from, to nytime.Date) string {
	return fmt.Sprintf("nothing was held from the end of %s to the end of %s, so there is no time-weighted return", from, to)
}

// noCashText says why a money-weighted return has none over a period from
// from to to that starts from nothing and whose days' cash each nets to 0.
func noCashText(from, to nytime.Date) string {
	return fmt.Sprintf("nothing was held at the end of %s, and each day's flows, with the value at the end of %s, net to 0, so there "+
		"is no cash to weigh and no money-weighted return", from, to)
}

// noRootText says why a money-weighted return has none when no rate fits
// its cash from base to last.
func noRootText(base, last nytime.Date) string {
	return fmt.Sprintf("no rate fits the cash from the end of %s to the end of %s", base, last)
}

// multipleRootsText says why a money-weighted return has none when n
// rates fit its cash from base to last.
func multipleRootsText(n int, base, last nytime.Date) string {
	return fmt.Sprintf("%d rates fit the cash from the end of %s to the end of %s, so the money-weighted return is not one number",
		n, base, last)
}

// underAYearText says why a measure has no rate a year over a span of
// days under 365; fromNothing when the span counts the day of a first
// deposit into nothing, as a money-weighted return's that starts from 0
// does.
func underAYearText(days int, fromNothing bool) string {
	with := ""
	if fromNothing {
		with = ", with the day of its first deposit"
	}
	return fmt.Sprintf("over %s%s: a rate a year needs 365 days or more", plural(days, "day"), with)
}

// heldNothingText says why a time-weighted return over days days has no
// rate a year when nothing was held on idle of them.
func heldNothingText(idle, days int) string {
	return fmt.Sprintf("it held nothing on %d of its %d days, which a rate a year would count", idle, days)
}

// largeGapText says why a time-weighted return has none when it would
// bridge large, the Large runs of days without a value that it holds, in
// their order: the days of each, up to three, or past three how many runs
// there are, from the first's From to the last's To; that each run, or the
// day of the value after it, its To, holds a flow of 10% or more of the
// capital, across which Modified Dietz may be far from the true
// time-weighted return, so that a value is needed on the run's days; and
// the command that says what fills them, over the same days, which names
// -account with refs when there are any.
func largeGapText(large []returns.Gap, refs []string) string {
	first, last := large[0].From, large[len(large)-1].To
	var runs string
	switch n := len(large); {
	case n == 1:
		runs = fmt.Sprintf("the days between %s and %s have no value, and they, or %s, hold", first, last, last)
	case n <= 3:
		between := make([]string, n)
		for i, g := range large {
			between[i] = fmt.Sprintf("between %s and %s", g.From, g.To)
		}
		runs = fmt.Sprintf("the days %s and %s have no value, and each run, or the day of the value after it, holds",
			strings.Join(between[:n-1], ", "), between[n-1])
	default:
		runs = fmt.Sprintf("%d runs of days, from %s to %s, have no value, and each, or the day of the value after it, holds", n, first, last)
	}
	return fmt.Sprintf("%s a flow of 10%% or more of the capital, across which Modified Dietz may be far from the true time-weighted "+
		"return, so a value is needed on them; %s says what fills them", runs, valuesGaps(refs, first, last))
}

// valuesGaps returns the command schwabtx values -from from -to to -gaps,
// which names what keeps those days without a value and what fills them,
// with -account and refs when there are any.
func valuesGaps(refs []string, from, to nytime.Date) string {
	cmd := []string{"schwabtx", "values"}
	if len(refs) > 0 {
		cmd = append(cmd, "-account", strings.Join(refs, ","))
	}
	return strings.Join(append(cmd, "-from", string(from), "-to", string(to), "-gaps"), " ")
}

// ref returns the ref of the account of the id, A and its id.
func ref(id int64) string { return "A" + strconv.FormatInt(id, 10) }

// plural writes n and the noun, with an s unless n is 1.
func plural(n int, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return strconv.Itoa(n) + " " + noun
}

// dayBefore returns the day before d, or d itself when it is no date.
func dayBefore(d nytime.Date) nytime.Date {
	t, err := time.Parse(time.DateOnly, string(d))
	if err != nil {
		return d
	}
	return nytime.Date(t.AddDate(0, 0, -1).Format(time.DateOnly))
}
