package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/mask"
	"github.com/dterei/schwab-mcp/internal/nytime"
	"github.com/dterei/schwab-mcp/internal/perf"
	"github.com/dterei/schwab-mcp/internal/returns"
	"github.com/dterei/schwab-mcp/internal/valuation"
)

// runPerf prints the returns of each account over a period, and the
// total's, from the store (docs/store.md "Performance"): the time-weighted
// return and the money-weighted return, each with its rate a year, or why
// it has none, and the gain, as internal/perf works them out from the
// series that internal/valuation works out of one read of the store, which
// it never changes, and offline. The period is (-from, -to], from the
// value at the end of -from to the value at the end of -to; an end that is
// not given is the first or the last day that the total has a value, and
// an end that is given is never moved, so that a -to that has not ended is
// refused. Under the table, values' summary of each row says what its
// return runs between, and why a return that the store does not support
// is refused.
func runPerf(ctx context.Context, args []string, stdout, stderr io.Writer) (err error) {
	fl := flag.NewFlagSet("schwabtx perf", flag.ContinueOnError)
	fl.SetOutput(stderr)
	store := storeFlag(fl)
	account := fl.String("account", "", "only these accounts, comma-separated: A and its number in the store, the last digits of its number, or its nickname (default: all)")
	from := fl.String("from", "", "the base day: the return runs from the value at the end of this day (YYYY-MM-DD or MM/DD/YYYY; default: the first day "+
		"that the total has a value, or else the first day that a snapshot's holdings reach)")
	to := fl.String("to", "", "the last day (default: the last day that the total has a value, or else the last day that has ended; never a day "+
		"that has not ended)")
	fl.Usage = func() {
		fmt.Fprint(fl.Output(), "Usage of schwabtx perf:\n\n  schwabtx perf [flags]\n\nPrints each account's return over a period, and "+
			"the total's: time-weighted,\nwhich leaves aside when money came in or went out, and money-weighted, which\ncounts it; "+
			"with the gain and the values it runs between. A return that the\nstore does not support has no number, and says why. "+
			"It reads the store only.\n\n")
		fl.PrintDefaults()
	}
	rest, err := parseInterspersed(fl, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return fmt.Errorf("unexpected argument %q", plainCell(mask.Text(rest[0])))
	}
	var q history.ValuationQuery
	for a := range strings.SplitSeq(*account, ",") {
		if a = strings.TrimSpace(a); a != "" {
			q.Accounts = append(q.Accounts, a)
		}
	}
	o := valuation.Options{Now: timeNow()}
	if o.From, err = parseDay("-from", *from); err != nil {
		return err
	}
	if o.To, err = parseDay("-to", *to); err != nil {
		return err
	}
	if o.From != "" && o.To != "" && o.From > o.To {
		return fmt.Errorf("-from %s is after -to %s", o.From, o.To)
	}
	// An end that is given is never moved: a return to a day that has not
	// ended would be of another period than the one asked for.
	last := valuation.LastEnded(o.Now)
	switch {
	case o.From > last:
		return fmt.Errorf("-from %s has not ended yet: the last day that has is %s", o.From, last)
	case o.To > last:
		return fmt.Errorf("-to %s has not ended yet: the last day that has is %s", o.To, last)
	}
	path, err := storePath(*store)
	if err != nil {
		return err
	}
	defer func() { err = errorWithStore(path, err) }()
	s, err := openStore(ctx, path, stderr)
	if err != nil {
		return err
	}
	in, err := s.ValuationInput(ctx, q)
	if cerr := s.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	series, err := valuation.ComputeContext(ctx, in, o)
	if err != nil {
		return err
	}
	var b strings.Builder
	if len(series.Accounts) == 0 {
		b.WriteString("the store holds no account yet; schwabtx import adds the accounts of a snapshot or an export\n")
	} else {
		p := perf.PeriodOf(series, perf.Ask{From: o.From, To: o.To, Narrowed: *account != ""})
		rep, err := perf.Of(ctx, series, p)
		if err != nil {
			return err
		}
		if err := writePerf(&b, rep); err != nil {
			return err
		}
	}
	_, err = io.WriteString(stdout, withStore(path, b.String()))
	return err
}

// basisText says what the returns are after, and what each measures.
const basisText = "returns after the fees and taxes the accounts paid, with dividends and interest counted when paid; " +
	"time-weighted leaves aside when money came in or went out, money-weighted counts it"

// writePerf writes rep: the period's line, which says which rules chose
// its ends, and the basis of the returns; a table of each account's row
// and the total's, each rate a figure, ~ and a figure when it is
// approximate, or - when it has none, and the gain; under it, why no rate
// a year is given over a period of some days but under 365, and why a
// period of no days has no return; and then values' summary of each row
// over the period (writeSummaryRows), with perf's lines under each row's
// sentence (perfLines), so that every - of the table has a line that says
// why.
func writePerf(b *strings.Builder, rep perf.Report) error {
	p := rep.Period
	fmt.Fprintf(b, "%s\n%s\n\n", p.Line(), basisText)
	results := append(append([]perf.Result(nil), rep.Accounts...), rep.Total)
	cols := []column{
		{head: "account"},
		{head: "time-weighted", right: true},
		{head: "a year", right: true},
		{head: "money-weighted", right: true},
		{head: "a year", right: true},
		{head: "gain", right: true},
	}
	var rows [][]string
	for _, r := range results {
		approximate := ""
		if r.TWR.Approximate() {
			approximate = "~"
		}
		rows = append(rows, []string{
			plainCell(r.Label), rateCell(r.TWR.Cumulative, approximate), rateCell(r.TWR.Annual, approximate),
			rateCell(r.MWR.Cumulative, ""), rateCell(r.MWR.Annual, ""), cents(r.In.GainCents),
		})
	}
	if err := writeTable(b, cols, rows); err != nil {
		return err
	}
	if p.Days > 0 && p.Days < 365 {
		fmt.Fprintf(b, "no rate a year over %s: a rate a year needs 365 days or more\n", plural(p.Days, "day"))
	}
	// A period of no days has no return, which a row that is refused says
	// in its own way, by what refused says.
	for _, r := range results {
		if w := r.TWR.None; w != nil && w.Code == perf.NoDays {
			fmt.Fprintf(b, "no return: %s\n", w.Text)
			break
		}
	}
	b.WriteString("\n")
	// A command of an account's row names the account by its ref; one of
	// the total's names the set's accounts only when -account chose them.
	var summary []summaryRow
	var refs []string
	for _, r := range rep.Accounts {
		ref := accountRef(r.AccountID)
		summary = append(summary, summaryRow{label: plainCell(r.Label), in: r.In, lines: perfLines(r, p, []string{ref})})
		if p.Narrowed {
			refs = append(refs, ref)
		}
	}
	summary = append(summary, summaryRow{label: "total", in: rep.Total.In, total: true, lines: perfLines(rep.Total, p, refs)})
	writeSummaryRows(b, p.From, p.To, summary)
	return nil
}

// rateCell writes a rate of the table: its figure as perf.PctText writes
// it, after mark, or - when it has none.
func rateCell(x *float64, mark string) string {
	if x == nil {
		return "-"
	}
	return mark + perf.PctText(*x)
}

// accountRef returns the ref of the account of the id, A and its id.
func accountRef(id int64) string { return fmt.Sprintf("A%d", id) }

// perfLines returns the lines that perf writes under r's sentence in the
// summary, r a row of a report over p, each when it applies, in this
// order: why a measure has no number, but when it is refused or the
// period has no days, which what refused says and the line under the
// table say; with the rates that fit the cash, when several do and each is
// in range; the days of a measure's figure, when they are not the
// period's; each run of days without a value that the time-weighted return
// bridges, with the command that says what fills them, which names
// -account with refs when there are any, or, past three runs, how many
// there are; why a measure that has a figure has no rate a year, over a
// period of 365 days or more, under which the line under the table does
// not say it; and, of a row that has a figure, the notes of its first and
// last day that say the day's value may yet change.
func perfLines(r perf.Result, p perf.Period, refs []string) []string {
	var lines []string
	tw, mw := r.TWR, r.MWR
	if w := tw.None; w != nil && w.Code != perf.Refused && w.Code != perf.NoDays {
		lines = append(lines, "no time-weighted return: "+w.Text)
	}
	if w := mw.None; w != nil && w.Code != perf.Refused && w.Code != perf.NoDays {
		line := "no money-weighted return: " + w.Text
		if len(mw.RootsCumulative) > 0 {
			line += "; over those days they are " + ratesText(mw.RootsCumulative)
			if len(mw.RootsAnnual) > 0 {
				line += " (" + ratesText(mw.RootsAnnual) + " a year)"
			}
		}
		lines = append(lines, line)
	}
	if tw.Cumulative != nil && (tw.From != p.From || tw.To != p.To) {
		var when []string
		if tw.From != p.From {
			when = append(when, "before")
		}
		if tw.To != p.To {
			when = append(when, "after")
		}
		lines = append(lines, fmt.Sprintf("time-weighted from the end of %s to the end of %s: it held nothing %s", tw.From, tw.To, andList(when)))
	}
	if mw.Cumulative != nil && (mw.From != p.From || mw.To != p.To) {
		lines = append(lines, fmt.Sprintf("money-weighted from the end of %s to the end of %s, the first and the last day of its cash", mw.From, mw.To))
	}
	lines = append(lines, gapLines(tw.Gaps, refs)...)
	if p.Days >= 365 {
		if w := tw.AnnualNone; tw.Cumulative != nil && w != nil {
			lines = append(lines, "no time-weighted rate a year: "+w.Text)
		}
		if w := mw.AnnualNone; mw.Cumulative != nil && w != nil {
			lines = append(lines, "no money-weighted rate a year: "+w.Text)
		}
	}
	if tw.Cumulative != nil || mw.Cumulative != nil {
		lines = append(lines, notesLines("the start rests on:", r.StartNotes)...)
		lines = append(lines, notesLines("the end rests on:", r.EndNotes)...)
	}
	return lines
}

// gapLines returns the lines of the runs of days without a value that a
// time-weighted return bridges: one of each, up to three, which names its
// days and says when it is large; else one that counts them, and the large
// among them. Each names the command that says what fills the days,
// schwabtx values -gaps over them, with -account and refs when there are
// any.
func gapLines(gaps []returns.Gap, refs []string) []string {
	const far = "the return may be far from the true time-weighted return"
	if len(gaps) > 3 {
		large := 0
		for _, g := range gaps {
			if g.Large {
				large++
			}
		}
		of := "none of them large"
		if large > 0 {
			of = fmt.Sprintf("%d of them large", large)
		}
		first, last := gaps[0].From, gaps[len(gaps)-1].To
		line := fmt.Sprintf("time-weighted approximate: %d runs of days without a value hold a flow, %s, from %s to %s; ", len(gaps), of, first, last)
		if large > 0 {
			line += "with a large one, " + far + "; "
		}
		return []string{line + gapsCommand(refs, first, last) + " says what fills them"}
	}
	var lines []string
	for _, g := range gaps {
		flow := "a flow, which Modified Dietz bridges"
		if g.Large {
			flow = "a flow of 10% or more of the capital (large), which Modified Dietz bridges, and " + far
		}
		lines = append(lines, fmt.Sprintf("time-weighted approximate: the days between %s and %s have no value and hold %s; %s says what fills them",
			g.From, g.To, flow, gapsCommand(refs, g.From, g.To)))
	}
	return lines
}

// gapsCommand returns schwabtx values -from from -to to -gaps, which says
// what keeps those days without a value and what fills them, with -account
// and the refs when there are any: it names the accounts by their refs,
// never as -account gave them, which may be a whole account number.
func gapsCommand(refs []string, from, to nytime.Date) string {
	cmd := []string{"schwabtx", "values"}
	if len(refs) > 0 {
		cmd = append(cmd, "-account", strings.Join(refs, ","))
	}
	return strings.Join(append(cmd, "-from", string(from), "-to", string(to), "-gaps"), " ")
}

// notesLines returns head and each note under it, its code and its text,
// as writeReasons writes notes, or nothing when there are none.
func notesLines(head string, notes []valuation.Reason) []string {
	if len(notes) == 0 {
		return nil
	}
	lines := []string{head}
	for _, n := range notes {
		lines = append(lines, fmt.Sprintf("  %s: %s", n.Code, n.Text))
	}
	return lines
}

// ratesText writes rates as perf.PctText writes each, joined as a list.
func ratesText(rates []float64) string {
	words := make([]string, len(rates))
	for i, x := range rates {
		words[i] = perf.PctText(x)
	}
	return andList(words)
}

// andList joins words as a list in a sentence: a, b and c.
func andList(words []string) string {
	if n := len(words); n > 1 {
		return strings.Join(words[:n-1], ", ") + " and " + words[n-1]
	}
	return strings.Join(words, "")
}
