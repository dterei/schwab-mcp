package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/mask"
	"github.com/dterei/schwab-mcp/internal/nytime"
	"github.com/dterei/schwab-mcp/internal/valuation"
)

// runValues prints what each account was worth at the end of each calendar
// day, and the total, from the store (docs/store.md "Values"): each day
// exact, rebuilt or missing, worked out on read by internal/valuation from
// one read of the store, which it never changes, and offline. By default
// it prints a table of the days, each account's runs of marks, the gain of
// each account and of the total over the days, or why there is none, and
// how many gaps there are; -on prints one day in full, -gaps what keeps
// days missing and what fills them, and -json the series itself, with the
// gains.
func runValues(ctx context.Context, args []string, stdout, stderr io.Writer) (err error) {
	fl := flag.NewFlagSet("schwabtx values", flag.ContinueOnError)
	fl.SetOutput(stderr)
	store := storeFlag(fl)
	account := fl.String("account", "", "only these accounts, comma-separated: A and its number in the store, the last digits of its number, or its nickname (default: all)")
	from := fl.String("from", "", "the first day (YYYY-MM-DD or MM/DD/YYYY; default: the first day that a snapshot's holdings reach)")
	to := fl.String("to", "", "the last day (default: the last day that has ended)")
	every := fl.String("every", "", "the table's rows: day, week (each Sunday) or month (each month's last day), with the first and the last day "+
		"(default: day for up to 62 days, else month)")
	on := fl.String("on", "", "one day in full: each account's holdings and prices, and Schwab's own figure beside it")
	gaps := fl.Bool("gaps", false, "list what keeps days missing and what fills each, the stretches between snapshots that do not agree, "+
		"and the snapshots refused")
	asJSON := fl.Bool("json", false, "print the series as JSON: every day, the gains, the stretches and the gaps; with -on, the day's holdings too")
	fl.Usage = func() {
		fmt.Fprint(fl.Output(), "Usage of schwabtx values:\n\n  schwabtx values [flags]\n\nPrints what your accounts were worth "+
			"at the end of each day, and their total:\neach day exact, which a snapshot stands for, rebuilt, from a snapshot "+
			"along\nthe rows, or missing, with why and what fills it. It reads the store only,\nwith the daily prices that "+
			"schwabtx prices keeps there.\n\n")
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
	day, err := parseDay("-on", *on)
	if err != nil {
		return err
	}
	switch {
	case day != "" && (o.From != "" || o.To != "" || *every != "" || *gaps):
		return errors.New("-on values one day: give it without -from, -to, -every and -gaps")
	case *gaps && *asJSON:
		return errors.New("-json holds the gaps: give -gaps or -json")
	case *every != "" && (*gaps || *asJSON):
		return errors.New("-every picks the table's rows: give it without -gaps and -json")
	case *every != "" && *every != "day" && *every != "week" && *every != "month":
		return fmt.Errorf("-every %q is none of day, week and month", plainCell(mask.Text(*every)))
	case o.From != "" && o.To != "" && o.From > o.To:
		return fmt.Errorf("-from %s is after -to %s", o.From, o.To)
	}
	last := valuation.LastEnded(o.Now)
	switch {
	case day > last:
		return fmt.Errorf("-on %s has not ended yet: the last day that has is %s", day, last)
	case o.From > last:
		return fmt.Errorf("-from %s has not ended yet: the last day that has is %s", o.From, last)
	case day != "":
		o.From, o.To, o.Holdings = day, day, []nytime.Date{day}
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
	series, err := valuation.Compute(in, o)
	if err != nil {
		return err
	}
	if *asJSON {
		return writeValuesJSON(stdout, path, in, series)
	}
	var b strings.Builder
	switch {
	case len(series.Accounts) == 0:
		b.WriteString("the store holds no account yet; schwabtx import adds the accounts of a snapshot or an export\n")
	case day != "":
		writeValuesOn(&b, series)
	case *gaps:
		writeGaps(&b, series)
	default:
		// The command names the accounts by their refs, never as -account
		// gave them, which may be a whole account number: a ref is never
		// one, and never fits two accounts.
		again := []string{"schwabtx", "values"}
		if *account != "" {
			var refs []string
			for _, as := range series.Accounts {
				refs = append(refs, fmt.Sprintf("A%d", as.AccountID))
			}
			again = append(again, "-account", strings.Join(refs, ","))
		}
		for _, f := range []struct{ name, value string }{{"-from", string(o.From)}, {"-to", string(o.To)}} {
			if f.value != "" {
				again = append(again, f.name, f.value)
			}
		}
		if err := writeValues(&b, series, *every, strings.Join(append(again, "-gaps"), " ")); err != nil {
			return err
		}
	}
	_, err = io.WriteString(stdout, withStore(path, b.String()))
	return err
}

// cents writes a value of cents as money does, and none as -.
func cents(c *int64) string {
	if c == nil {
		return "-"
	}
	return money(*c)
}

// flowsOf returns what flowed in and out over r's period, in cents, or
// nil and nil unless every flow of it is known (FlowsKnown): a sum with a
// part missing is no sum, and is written as -, never 0, as get_value_history
// gives it as null.
func flowsOf(r valuation.ReturnsInput) (in, out *int64) {
	if !r.FlowsKnown {
		return nil, nil
	}
	return &r.InCents, &r.OutCents
}

// priceText writes a price per unit as a decimal number: with two places
// when it is a whole number of cents; else with as many places, up to six,
// as it needs, unless six places would write it as a whole number, as they
// would a mark of 3,000,000.01 over 30,000 shares or of 0.01 over 100,000,
// when it is written with as many places as it takes to write it exactly.
func priceText(p float64) string {
	s := strconv.FormatFloat(p, 'f', 2, 64)
	if v, err := strconv.ParseFloat(s, 64); err == nil && v == p {
		return s
	}
	if s = strings.TrimRight(strconv.FormatFloat(p, 'f', 6, 64), "0"); !strings.HasSuffix(s, ".") {
		return s
	}
	return strconv.FormatFloat(p, 'f', -1, 64)
}

// ratioText writes a ratio as p/q.
func ratioText(r valuation.Ratio) string {
	return fmt.Sprintf("%d/%d", r.Num, r.Den)
}

// fetchedText writes when an anchor was fetched, in New York.
func fetchedText(t time.Time) string {
	return t.In(nytime.NewYork()).Format("2006-01-02 15:04") + " New York"
}

// shownDays returns the indexes of the days of s that the table shows,
// those that valuation.RowDays gives of its span: the first and the last,
// and between them every day when every is day, each Sunday when it is
// week, and each month's last day when it is month; when every is "",
// every day of a series of up to valuation.DayRows days, else each month's
// last day.
func shownDays(s *valuation.Series, every string) []int {
	days := valuation.RowDays(s.From, s.To, every)
	out := make([]int, 0, len(days))
	for i, d := range s.Total {
		if len(out) < len(days) && d.Day == days[len(out)] {
			out = append(out, i)
		}
	}
	return out
}

// writeValues writes the table of s's days that every picks (shownDays):
// the day, each account's value and mark, and the total's; then each
// account's runs of marks, and the total's; then each account's value at
// either end of the series, what flowed in and out between them and its
// gain, or why a return over them would be refused, and the total's
// (writeSummary); then how many gaps there are, and again, the command
// that lists them.
func writeValues(b *strings.Builder, s *valuation.Series, every, again string) error {
	cols := []column{{head: "day"}}
	for _, as := range s.Accounts {
		cols = append(cols, column{head: plainCell(as.Label), right: true}, column{head: "mark"})
	}
	cols = append(cols, column{head: "total", right: true}, column{head: "mark"})
	var rows [][]string
	for _, i := range shownDays(s, every) {
		row := []string{string(s.Total[i].Day)}
		for _, as := range s.Accounts {
			row = append(row, cents(as.Days[i].Cents), string(as.Days[i].Mark))
		}
		rows = append(rows, append(row, cents(s.Total[i].Cents), string(s.Total[i].Mark)))
	}
	if err := writeTable(b, cols, rows); err != nil {
		return err
	}
	b.WriteString("\n")
	for _, as := range s.Accounts {
		fmt.Fprintf(b, "%s: %s\n", plainCell(as.Label), markRuns(as.Days))
	}
	fmt.Fprintf(b, "total: %s\n", markRuns(s.Total))
	if n := totalWanting(s); n > 0 {
		fmt.Fprintf(b, "the total is missing on %s that an account has a value of, since it needs every account's value: "+
			"-account values fewer accounts\n", plural(n, "day"))
	}
	b.WriteString("\n")
	writeSummary(b, s)
	b.WriteString("\n")
	if len(s.Issues) == 0 {
		b.WriteString("no gaps\n")
		return nil
	}
	fmt.Fprintf(b, "%s; %s says how to fill them\n", plural(len(s.Issues), "gap"), again)
	return nil
}

// writeSummary writes the summary of s over the series' days
// (writeSummaryRows): a row of each account of s and then the total's,
// each what Series.Returns gives of it over those days, with no other line
// under its sentence.
func writeSummary(b *strings.Builder, s *valuation.Series) {
	var rows []summaryRow
	for _, as := range s.Accounts {
		rows = append(rows, summaryRow{label: plainCell(as.Label), in: s.Returns(as.AccountID, s.From, s.To)})
	}
	rows = append(rows, summaryRow{label: "total", in: s.Returns(0, s.From, s.To), total: true})
	writeSummaryRows(b, s.From, s.To, rows)
}

// A summaryRow is one row of a summary, an account's or the total's: its
// label, already made plain as plainCell makes it; what Series.Returns
// gives of it over the summary's days; whether it is the total's; and the
// lines that the caller writes under its sentence, before its refusals.
type summaryRow struct {
	label string
	in    valuation.ReturnsInput
	total bool
	lines []string
}

// writeSummaryRows writes the summary of rows over from to to, the days
// that their inputs run over: of each row, the value and mark of its first
// and last day, what flowed in and out between them, - unless every flow
// of those days is known, those of unknown value counted, and the gain,
// the last day's value less the first's, less what flowed in net of what
// flowed out, or, when a return over them would be refused, no gain; then
// each of the row's lines, after two spaces, made plain as plainCell makes
// it; then each refusal with its fix, and, of a refusal of more than three
// rows (flows_unclassified), whose text counts them and names the first
// and the last only, with its refs; then its notes. Any other refusal is
// written without its refs, however many, since its text names what each
// of them is, as the total's of an end day names by its label each account
// that has no value on it. A refusal of the total that an account's row
// above it printed, as when the account's flows of a day are not known, is
// named by that account.
func writeSummaryRows(b *strings.Builder, from, to nytime.Date, rows []summaryRow) {
	fmt.Fprintf(b, "from %s to %s, the gain is the last day's value less the first's, less what flowed in net of what flowed out:\n", from, to)
	// printed is, of each refusal printed, by its code, text and fix, the
	// label of the row that printed it.
	type refusal struct{ code, text, fix string }
	printed := map[refusal]string{}
	for _, row := range rows {
		label, r := row.label, row.in
		in, out := flowsOf(r)
		fmt.Fprintf(b, "%s: from %s %s to %s %s, in %s, out %s", label, cents(r.Start.Cents), r.Start.Mark, cents(r.End.Cents), r.End.Mark,
			cents(in), cents(out))
		if r.Unknown > 0 {
			fmt.Fprintf(b, ", and %s of unknown value", plural(r.Unknown, "flow"))
		}
		if r.GainCents != nil {
			fmt.Fprintf(b, ", gain %s\n", money(*r.GainCents))
		} else {
			b.WriteString(", no gain\n")
		}
		for _, line := range row.lines {
			fmt.Fprintf(b, "  %s\n", plainCell(line))
		}
		if len(r.Refused) > 0 {
			b.WriteString("  refused:\n")
		}
		for _, x := range r.Refused {
			key := refusal{x.Code, x.Text, x.Fix}
			if of, ok := printed[key]; ok && row.total {
				fmt.Fprintf(b, "    %s: as %s's above\n", x.Code, of)
				continue
			}
			printed[key] = label
			fmt.Fprintf(b, "    %s: %s\n", x.Code, plainCell(x.Text))
			// The text of a refusal of more than three rows
			// (flows_unclassified) says how many, and names the first and
			// the last only, while the fix acts on each of them, so that
			// they are listed here. Any other refusal's text names what
			// each of its refs is, as the accounts that have no value on
			// an end day of the total, each by its label.
			if x.Code == "flows_unclassified" && len(x.Refs) > 3 {
				fmt.Fprintf(b, "      refs: %s\n", strings.Join(x.Refs, ", "))
			}
			fmt.Fprintf(b, "      fix: %s\n", plainCell(x.Fix))
		}
		writeReasons(b, "notes", r.Notes)
	}
}

// markRuns writes the runs of days of one mark in days, in order: the mark,
// and the first and last day of the run, or its one day.
func markRuns(days []valuation.Day) string {
	var runs []string
	for i := 0; i < len(days); {
		j := i
		for j+1 < len(days) && days[j+1].Mark == days[i].Mark {
			j++
		}
		run := string(days[i].Mark) + " " + string(days[i].Day)
		if j > i {
			run += " to " + string(days[j].Day)
		}
		runs = append(runs, run)
		i = j + 1
	}
	return strings.Join(runs, ", ")
}

// totalWanting returns how many days of s the total is missing on that an
// account of it has a value of.
func totalWanting(s *valuation.Series) int {
	n := 0
	for i, d := range s.Total {
		if d.Mark == valuation.Missing && slices.ContainsFunc(s.Accounts, func(as valuation.AccountSeries) bool {
			return as.Days[i].Mark != valuation.Missing
		}) {
			n++
		}
	}
	return n
}

// writeValuesOn writes the one day of s in full: of each account, its
// value and mark, the anchor its holdings come from with the path and, on
// an exact or rebuilt day, what confirms it (pathText), its cash, each
// holding with its price and Schwab's market value, Schwab's own figure
// beside the day and what the difference from it is made of, and the
// reasons and notes; then the total.
func writeValuesOn(b *strings.Builder, s *valuation.Series) {
	fmt.Fprintf(b, "%s\n", s.From)
	for _, as := range s.Accounts {
		d := as.Days[0]
		b.WriteString("\n")
		fmt.Fprintf(b, "%s: %s, %s%s\n", plainCell(as.Label), cents(d.Cents), d.Mark, pathText(d, as.Anchors))
		if d.KnownCents != nil {
			fmt.Fprintf(b, "  known %s: its cash and the holdings priced, which is no value\n", money(*d.KnownCents))
		}
		fmt.Fprintf(b, "  cash %s\n", cents(d.CashCents))
		if len(d.Holdings) > 0 {
			writeHoldings(b, d.Holdings)
		}
		if d.Schwab != nil {
			writeSchwab(b, d)
		}
		writeReasons(b, "reasons", d.Reasons)
		writeReasons(b, "notes", d.Notes)
	}
	d := s.Total[0]
	b.WriteString("\n")
	fmt.Fprintf(b, "total: %s, %s\n", cents(d.Cents), d.Mark)
	if d.KnownCents != nil {
		fmt.Fprintf(b, "  known %s: the accounts' values and known parts, which is no value\n", money(*d.KnownCents))
	}
	writeReasons(b, "reasons", d.Reasons)
	writeReasons(b, "notes", d.Notes)
}

// pathText says where a day's holdings come from: the anchor and when it
// was fetched, how the path reaches the day, and, on an exact or rebuilt
// day, whether anything confirms it; or your decision of the account's
// start or end. The series notes what confirms a path only on an exact or
// rebuilt day, so that of a missing day it says nothing of it. It is "" for
// a day that no path reaches.
func pathText(d valuation.Day, anchors []valuation.Anchor) string {
	fetched := ""
	if i := slices.IndexFunc(anchors, func(x valuation.Anchor) bool { return x.Snapshot == d.Anchor }); i >= 0 && anchors[i].Kind == "snapshot" {
		fetched = ", fetched " + fetchedText(anchors[i].FetchedAt)
	}
	// confirmed says what confirms the path: yes, unless the day's notes
	// hold the code not, when it is no; nothing on a missing day.
	confirmed := func(yes, not, no string) string {
		switch {
		case d.Mark == valuation.Missing:
			return ""
		case slices.ContainsFunc(d.Notes, func(r valuation.Reason) bool { return r.Code == not }):
			return "; " + no
		}
		return "; " + yes
	}
	switch d.Path {
	case "at":
		return fmt.Sprintf(", at %s%s, which stands for the day%s", d.Anchor, fetched, confirmed("confirmed", "unconfirmed", "unconfirmed"))
	case "back", "forward":
		return fmt.Sprintf(", %s from %s%s%s", d.Path, d.Anchor, fetched, confirmed("both paths to it agree", "one_sided", "only this path reaches it"))
	case "start":
		return fmt.Sprintf(", before the day your decision says the account started (%s)", d.Anchor)
	case "end":
		return ", from the day your decision says the account ended"
	}
	return ""
}

// writeHoldings writes a day's holdings as a table: the instrument, the
// quantity held, the price with its basis when it is not 1, where the price
// comes from and of which session, the value, and Schwab's market value on
// an anchor's own day.
func writeHoldings(b *strings.Builder, holdings []valuation.Holding) {
	cols := []column{
		{head: "holding"},
		{head: "quantity", right: true},
		{head: "price", right: true},
		{head: "source"},
		{head: "session"},
		{head: "from"},
		{head: "value", right: true},
		{head: "Schwab's", right: true},
	}
	var rows [][]string
	for _, h := range holdings {
		price, source, session, from := "-", "-", "-", "-"
		if p := h.Price; p != nil {
			price, source, session, from = priceText(p.PerUnit), p.Source, string(p.Session), p.From
			if h.Basis != (valuation.Ratio{Num: 1, Den: 1}) {
				price += " x " + ratioText(h.Basis)
			}
		}
		rows = append(rows, []string{plainCell(h.ID), quantityText(h.Micros), price, source, session, from, cents(h.Cents), cents(h.SchwabCents)})
	}
	writeIndented(b, "  ", func(w *strings.Builder) { _ = writeTable(w, cols, rows) })
}

// writeSchwab writes Schwab's own figure beside an anchor's own day: the
// anchor's liquidation value, and, on an exact day, the day's value less
// it, as the closes against Schwab's marks, an instrument at a time and
// the cash, plus what the rows of the window moved, each named, which add
// up to it (§8.3 of the design); and the next snapshot's initial
// liquidation value. An instrument's price is written with its basis when
// that is not 1, as writeHoldings writes it, so that what the anchor held
// times it is ours; that of one that no observation of the day prices is
// its mark, and that of one whose positions net to 0, which are worth 0,
// is written -.
func writeSchwab(b *strings.Builder, d valuation.Day) {
	f := d.Schwab
	fmt.Fprintf(b, "  Schwab's liquidation value at %s, fetched %s: %s\n", f.Snapshot, fetchedText(f.FetchedAt), cents(f.LiquidationCents))
	switch {
	case f.DiffCents != nil:
		fmt.Fprintf(b, "  ours less Schwab's: %s = %s of the prices + %s of the rows of the window\n",
			money(*f.DiffCents), money(f.PriceCents), money(f.WindowCents))
		cols := []column{
			{head: "the prices"},
			{head: "held", right: true},
			{head: "at", right: true},
			{head: "ours", right: true},
			{head: "Schwab's", right: true},
			{head: "difference", right: true},
		}
		var rows [][]string
		for _, p := range f.Prices {
			at := "its mark"
			switch {
			case p.Price != nil:
				at = priceText(p.Price.PerUnit)
				if p.Basis != (valuation.Ratio{Num: 1, Den: 1}) {
					at += " x " + ratioText(p.Basis)
				}
			case p.Micros == 0:
				at = "-"
			}
			rows = append(rows, []string{plainCell(p.ID), quantityText(p.Micros), at, money(p.Cents), money(p.SchwabCents), money(p.Cents - p.SchwabCents)})
		}
		rows = append(rows, []string{"cash", "", "", "", "", money(f.CashCents)})
		writeIndented(b, "    ", func(w *strings.Builder) { _ = writeTable(w, cols, rows) })
		rowsOf := "no row"
		if len(f.WindowRefs) > 0 {
			rowsOf = strings.Join(f.WindowRefs, ", ")
		}
		fmt.Fprintf(b, "    the rows of the window, %s: %s\n", rowsOf, money(f.WindowCents))
	case d.Mark == valuation.Exact:
		b.WriteString("  ours less Schwab's: none, since it does not fit in cents\n")
	default:
		fmt.Fprintf(b, "  ours less Schwab's: none, since the day is not exact at %s\n", f.Snapshot)
	}
	if f.NextInitialCents != nil {
		fmt.Fprintf(b, "  the next snapshot's initial liquidation value, before the next session opened: %s\n", money(*f.NextInitialCents))
	}
}

// writeReasons writes reasons under a head, each its code and its text, one
// to a line, indented under an account or the total; nothing when there
// are none.
func writeReasons(b *strings.Builder, head string, reasons []valuation.Reason) {
	if len(reasons) == 0 {
		return
	}
	fmt.Fprintf(b, "  %s:\n", head)
	for _, r := range reasons {
		fmt.Fprintf(b, "    %s: %s\n", r.Code, plainCell(r.Text))
	}
}

// writeIndented writes what write writes, each line after indent.
func writeIndented(b *strings.Builder, indent string, write func(w *strings.Builder)) {
	var w strings.Builder
	write(&w)
	for line := range strings.Lines(w.String()) {
		b.WriteString(indent + line)
	}
}

// writeGaps writes what keeps s's days missing: each issue, with its
// account, code, runs of days, how many and how many it alone keeps
// missing, its text, refs and instruments, and its fix; each stretch
// between two snapshots of the series' days that does not agree, with what
// the rows do not explain and the rows that may, each with the command that
// settles it; and each snapshot of the series' days refused, with why.
func writeGaps(b *strings.Builder, s *valuation.Series) {
	labels := map[int64]string{}
	anchors := map[int64]map[string]valuation.Anchor{}
	for _, as := range s.Accounts {
		labels[as.AccountID] = plainCell(as.Label)
		anchors[as.AccountID] = map[string]valuation.Anchor{}
		for _, x := range as.Anchors {
			anchors[as.AccountID][x.Snapshot] = x
		}
	}
	fmt.Fprintf(b, "%s to %s: %s\n", s.From, s.To, plural(len(s.Issues), "gap"))
	for _, is := range s.Issues {
		var runs []string
		for _, r := range is.Runs {
			run := string(r[0])
			if r[1] != r[0] {
				run += " to " + string(r[1])
			}
			runs = append(runs, run)
		}
		b.WriteString("\n")
		fmt.Fprintf(b, "%s: %s, %s, %d with no other reason found: %s\n", labels[is.AccountID], is.Code, plural(is.Days, "day"), is.Recovers,
			strings.Join(runs, ", "))
		fmt.Fprintf(b, "  %s\n", plainCell(is.Text))
		if len(is.IDs) > 0 {
			fmt.Fprintf(b, "  instruments: %s\n", plainCell(strings.Join(is.IDs, ", ")))
		}
		if len(is.Refs) > 0 {
			fmt.Fprintf(b, "  refs: %s\n", strings.Join(is.Refs, ", "))
		}
		fmt.Fprintf(b, "  fix: %s\n", plainCell(is.Fix))
	}

	var failing []valuation.Stretch
	for _, x := range s.Stretches {
		first, second := anchors[x.AccountID][x.From], anchors[x.AccountID][x.To]
		if !x.Agrees && first.MarketDate <= s.To && second.MarketDate >= s.From {
			failing = append(failing, x)
		}
	}
	b.WriteString("\n")
	if len(failing) == 0 {
		b.WriteString("every stretch between two snapshots of these days agrees\n")
	} else {
		fmt.Fprintf(b, "%d %s between two snapshots %s not agree:\n", len(failing), pluralWord(len(failing), "stretch", "stretches"),
			pluralWord(len(failing), "does", "do"))
	}
	for _, x := range failing {
		crossable := "crossable"
		if !x.Crossable {
			crossable = "not crossable"
		}
		fmt.Fprintf(b, "%s: %s to %s, %s; the rows do not explain %s\n", labels[x.AccountID], x.From, x.To, crossable, deltaText(x))
		if len(x.Candidates) == 0 {
			b.WriteString("  no row that the store holds may explain it\n")
			continue
		}
		cols := []column{{head: "candidate"}, {head: "why"}, {head: "explains"}, {head: "settle"}}
		var rows [][]string
		for _, c := range x.Candidates {
			explains := "no"
			if c.Explains {
				explains = "yes"
			}
			rows = append(rows, []string{c.Ref, plainCell(c.Why), explains, plainCell(c.Settle)})
		}
		writeIndented(b, "  ", func(w *strings.Builder) { _ = writeTable(w, cols, rows) })
	}

	type refused struct {
		account int64
		anchor  valuation.Anchor
	}
	var refusals []refused
	for _, as := range s.Accounts {
		for _, x := range as.Anchors {
			if x.Kind == "snapshot" && !x.Admitted && x.MarketDate >= s.From && x.MarketDate <= s.To {
				refusals = append(refusals, refused{as.AccountID, x})
			}
		}
	}
	b.WriteString("\n")
	if len(refusals) == 0 {
		b.WriteString("no snapshot of these days was refused\n")
		return
	}
	fmt.Fprintf(b, "%s of these days refused:\n", plural(len(refusals), "snapshot"))
	for _, r := range refusals {
		fmt.Fprintf(b, "%s: %s, fetched %s\n", labels[r.account], r.anchor.Snapshot, fetchedText(r.anchor.FetchedAt))
		for _, why := range r.anchor.Refused {
			fmt.Fprintf(b, "  %s: %s\n", why.Code, plainCell(why.Text))
		}
	}
}

// deltaText writes what the rows of a stretch do not explain: its cash,
// and each instrument whose quantity differs, by id.
func deltaText(x valuation.Stretch) string {
	parts := []string{"cash " + money(x.CashCents)}
	for _, id := range slices.Sorted(maps.Keys(x.Micros)) {
		parts = append(parts, plainCell(id)+" "+quantityText(x.Micros[id]))
	}
	return strings.Join(parts, ", ")
}

// writeValuesJSON prints s, the series of in, read from the store at path,
// as JSON: money as dollars with two places, from cents, as numbers, and
// null where there is none; a price per unit as priceText writes it, and
// quantities, as decimal numbers; every calendar day of each account and
// of the total; each account's anchors and splits; the summary of each
// account and of the total over the series' days, as the text's
// (writeSummary); the stretches; and the issues. A command in the text of
// a reason, an issue or a refusal, a fix or a settle names the store with
// -store, as the text output's do (withStore), so that it acts on the
// store that values read. Its field names are documented in docs/store.md
// ("Values").
func writeValuesJSON(w io.Writer, path string, in *history.ValuationInput, s *valuation.Series) error {
	type priceJSON struct {
		Source  string      `json:"source"`
		Session string      `json:"session"`
		PerUnit json.Number `json:"per_unit"`
		From    string      `json:"from"`
	}
	type holdingJSON struct {
		Instrument  string       `json:"instrument"`
		Symbol      string       `json:"symbol"`
		Kind        string       `json:"kind"`
		Quantity    json.Number  `json:"quantity"`
		Basis       string       `json:"basis"`
		Price       *priceJSON   `json:"price"`
		Value       *json.Number `json:"value"`
		SchwabValue *json.Number `json:"schwab_value"`
	}
	type schwabPriceJSON struct {
		Instrument  string      `json:"instrument"`
		Quantity    json.Number `json:"quantity"`
		Basis       string      `json:"basis"`
		Price       *priceJSON  `json:"price"`
		Value       json.Number `json:"value"`
		SchwabValue json.Number `json:"schwab_value"`
	}
	type schwabJSON struct {
		Snapshot    string            `json:"snapshot"`
		FetchedAt   string            `json:"fetched_at"`
		Liquidation *json.Number      `json:"liquidation_value"`
		Difference  *json.Number      `json:"difference"`
		Prices      json.Number       `json:"of_prices"`
		Window      json.Number       `json:"of_window"`
		PriceParts  []schwabPriceJSON `json:"prices"`
		Cash        json.Number       `json:"cash"`
		WindowRefs  []string          `json:"window_refs"`
		NextInitial *json.Number      `json:"next_initial_value"`
	}
	type dayJSON struct {
		Day      string        `json:"day"`
		Mark     string        `json:"mark"`
		Value    *json.Number  `json:"value"`
		Known    *json.Number  `json:"known"`
		Cash     *json.Number  `json:"cash"`
		Anchor   string        `json:"anchor,omitempty"`
		Path     string        `json:"path,omitempty"`
		Covered  bool          `json:"covered"`
		Holdings []holdingJSON `json:"holdings,omitempty"`
		Reasons  []reasonJSON  `json:"reasons"`
		Notes    []reasonJSON  `json:"notes"`
		Schwab   *schwabJSON   `json:"schwab,omitempty"`
	}
	type anchorJSON struct {
		Kind              string       `json:"kind"`
		Snapshot          string       `json:"snapshot"`
		FetchedAt         string       `json:"fetched_at"`
		MarketDate        string       `json:"market_date"`
		InSession         bool         `json:"in_session"`
		Admitted          bool         `json:"admitted"`
		Refused           []reasonJSON `json:"refused"`
		Cash              *json.Number `json:"cash"`
		CashFrom          string       `json:"cash_from,omitempty"`
		PrevSessionAgrees *bool        `json:"prev_session_agrees"`
		Notes             []reasonJSON `json:"notes"`
	}
	type splitJSON struct {
		Instrument string   `json:"instrument"`
		Ex         string   `json:"ex,omitempty"`
		Credit     string   `json:"credit,omitempty"`
		Ratio      *string  `json:"ratio"`
		From       string   `json:"from"`
		Refs       []string `json:"refs"`
		Applied    bool     `json:"applied"`
	}
	type accountJSON struct {
		ID      int64        `json:"account_id"`
		Account string       `json:"account"`
		Label   string       `json:"label"`
		Type    string       `json:"type,omitempty"`
		Anchors []anchorJSON `json:"anchors"`
		Splits  []splitJSON  `json:"splits"`
		Days    []dayJSON    `json:"days"`
	}
	type candidateJSON struct {
		Ref      string `json:"ref"`
		Why      string `json:"why"`
		Settle   string `json:"settle"`
		Explains bool   `json:"explains"`
	}
	type stretchJSON struct {
		AccountID  int64                  `json:"account_id"`
		From       string                 `json:"from"`
		To         string                 `json:"to"`
		Crossable  bool                   `json:"crossable"`
		Agrees     bool                   `json:"agrees"`
		Cash       json.Number            `json:"cash"`
		Quantities map[string]json.Number `json:"quantities"`
		Candidates []candidateJSON        `json:"candidates"`
	}
	type issueJSON struct {
		AccountID   int64       `json:"account_id"`
		Code        string      `json:"code"`
		Instruments []string    `json:"instruments"`
		Refs        []string    `json:"refs"`
		Runs        [][2]string `json:"runs"`
		Days        int         `json:"days"`
		Recovers    int         `json:"recovers"`
		Text        string      `json:"text"`
		Fix         string      `json:"fix"`
	}
	price := func(p *valuation.Price) *priceJSON {
		if p == nil {
			return nil
		}
		return &priceJSON{Source: p.Source, Session: string(p.Session), PerUnit: json.Number(priceText(p.PerUnit)), From: p.From}
	}
	days := func(ds []valuation.Day) []dayJSON {
		out := []dayJSON{}
		for _, d := range ds {
			j := dayJSON{
				Day: string(d.Day), Mark: string(d.Mark), Value: dollars(d.Cents), Known: dollars(d.KnownCents), Cash: dollars(d.CashCents),
				Anchor: d.Anchor, Path: d.Path, Covered: d.Covered, Reasons: reasons(path, d.Reasons), Notes: reasons(path, d.Notes),
			}
			for _, h := range d.Holdings {
				j.Holdings = append(j.Holdings, holdingJSON{
					Instrument: h.ID, Symbol: h.Symbol, Kind: h.Kind, Quantity: json.Number(quantityText(h.Micros)), Basis: ratioText(h.Basis),
					Price: price(h.Price), Value: dollars(h.Cents), SchwabValue: dollars(h.SchwabCents),
				})
			}
			if f := d.Schwab; f != nil {
				sj := &schwabJSON{
					Snapshot: f.Snapshot, FetchedAt: f.FetchedAt.UTC().Format(time.RFC3339), Liquidation: dollars(f.LiquidationCents),
					Difference: dollars(f.DiffCents), Prices: json.Number(money(f.PriceCents)), Window: json.Number(money(f.WindowCents)),
					PriceParts: []schwabPriceJSON{}, Cash: json.Number(money(f.CashCents)), WindowRefs: strs(f.WindowRefs),
					NextInitial: dollars(f.NextInitialCents),
				}
				for _, p := range f.Prices {
					sj.PriceParts = append(sj.PriceParts, schwabPriceJSON{
						Instrument: p.ID, Quantity: json.Number(quantityText(p.Micros)), Basis: ratioText(p.Basis), Price: price(p.Price),
						Value: json.Number(money(p.Cents)), SchwabValue: json.Number(money(p.SchwabCents)),
					})
				}
				j.Schwab = sj
			}
			out = append(out, j)
		}
		return out
	}
	masked := map[int64]string{}
	for _, a := range in.Accounts {
		masked[a.ID] = a.Masked
	}
	out := struct {
		Rules     int           `json:"rules"`
		From      string        `json:"from"`
		To        string        `json:"to"`
		Accounts  []accountJSON `json:"accounts"`
		Total     []dayJSON     `json:"total"`
		Summary   []summaryJSON `json:"summary"`
		Stretches []stretchJSON `json:"stretches"`
		Issues    []issueJSON   `json:"issues"`
	}{
		Rules: s.Version, From: string(s.From), To: string(s.To), Accounts: []accountJSON{}, Total: days(s.Total),
		Summary: []summaryJSON{}, Stretches: []stretchJSON{}, Issues: []issueJSON{},
	}
	for _, as := range s.Accounts {
		out.Summary = append(out.Summary, summaryOf(path, as.Label, s.Returns(as.AccountID, s.From, s.To)))
	}
	out.Summary = append(out.Summary, summaryOf(path, "total", s.Returns(0, s.From, s.To)))
	for _, as := range s.Accounts {
		a := accountJSON{
			ID: as.AccountID, Account: masked[as.AccountID], Label: as.Label, Type: as.Type, Anchors: []anchorJSON{}, Splits: []splitJSON{},
			Days: days(as.Days),
		}
		for _, x := range as.Anchors {
			j := anchorJSON{
				Kind: x.Kind, Snapshot: x.Snapshot, FetchedAt: x.FetchedAt.UTC().Format(time.RFC3339), MarketDate: string(x.MarketDate),
				InSession: x.InSession, Admitted: x.Admitted, Refused: reasons(path, x.Refused), CashFrom: x.CashFrom,
				PrevSessionAgrees: x.PrevSessionAgrees, Notes: reasons(path, x.Notes),
			}
			if x.Admitted {
				j.Cash = dollars(&x.CashCents)
			}
			a.Anchors = append(a.Anchors, j)
		}
		for _, sp := range as.Splits {
			j := splitJSON{Instrument: sp.ID, Ex: string(sp.Ex), Credit: string(sp.Credit), From: sp.From, Refs: strs(sp.Refs), Applied: sp.Applied}
			if sp.Ratio != (valuation.Ratio{}) {
				r := ratioText(sp.Ratio)
				j.Ratio = &r
			}
			a.Splits = append(a.Splits, j)
		}
		out.Accounts = append(out.Accounts, a)
	}
	for _, x := range s.Stretches {
		j := stretchJSON{
			AccountID: x.AccountID, From: x.From, To: x.To, Crossable: x.Crossable, Agrees: x.Agrees, Cash: json.Number(money(x.CashCents)),
			Quantities: map[string]json.Number{}, Candidates: []candidateJSON{},
		}
		for id, m := range x.Micros {
			j.Quantities[id] = json.Number(quantityText(m))
		}
		for _, c := range x.Candidates {
			j.Candidates = append(j.Candidates, candidateJSON{Ref: c.Ref, Why: c.Why, Settle: withStore(path, c.Settle), Explains: c.Explains})
		}
		out.Stretches = append(out.Stretches, j)
	}
	for _, is := range s.Issues {
		j := issueJSON{
			AccountID: is.AccountID, Code: is.Code, Instruments: strs(is.IDs), Refs: strs(is.Refs), Runs: [][2]string{}, Days: is.Days,
			Recovers: is.Recovers, Text: withStore(path, is.Text), Fix: withStore(path, is.Fix),
		}
		for _, r := range is.Runs {
			j.Runs = append(j.Runs, [2]string{string(r[0]), string(r[1])})
		}
		out.Issues = append(out.Issues, j)
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

// A reasonJSON is a reason or a note, or why a snapshot was refused, as
// values -json writes it: its code, the instruments and the refs it names,
// and its text.
type reasonJSON struct {
	Code        string   `json:"code"`
	Instruments []string `json:"instruments"`
	Refs        []string `json:"refs"`
	Text        string   `json:"text"`
}

// An endJSON is the first or the last day of a row of values -json's
// summary: the day, its mark and its value, null when it has none.
type endJSON struct {
	Day   string       `json:"day"`
	Mark  string       `json:"mark"`
	Value *json.Number `json:"value"`
}

// A refusalJSON is why a return over a row of values -json's summary would
// be refused: its code, the instruments and the refs it names, its text and
// its fix.
type refusalJSON struct {
	Code        string   `json:"code"`
	Instruments []string `json:"instruments"`
	Refs        []string `json:"refs"`
	Text        string   `json:"text"`
	Fix         string   `json:"fix"`
}

// A summaryJSON is a row of values -json's summary, an account's or the
// total's, as the text's (writeSummaryRows): its first and its last day,
// what flowed in and out between them, null unless every flow of those
// days is known, how many flows are of unknown value, the gain, null when
// a return over the days would be refused, each refusal, and the notes.
type summaryJSON struct {
	AccountID int64         `json:"account_id"`
	Label     string        `json:"label"`
	Start     endJSON       `json:"start"`
	End       endJSON       `json:"end"`
	Inflow    *json.Number  `json:"inflow"`
	Outflow   *json.Number  `json:"outflow"`
	Unknown   int           `json:"unknown"`
	Gain      *json.Number  `json:"gain"`
	Refused   []refusalJSON `json:"refused"`
	Notes     []reasonJSON  `json:"notes"`
}

// dollars writes cents as money does, as a JSON number, or nil, which JSON
// writes as null, for none.
func dollars(c *int64) *json.Number {
	if c == nil {
		return nil
	}
	n := json.Number(money(*c))
	return &n
}

// strs returns s, or an empty list when s is nil, so that JSON writes it as
// [], never null.
func strs(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// reasons returns rs as values -json writes them, an empty list when there
// are none, each command in a text naming the store at path with -store, as
// withStore writes it.
func reasons(path string, rs []valuation.Reason) []reasonJSON {
	out := []reasonJSON{}
	for _, r := range rs {
		out = append(out, reasonJSON{Code: r.Code, Instruments: strs(r.IDs), Refs: strs(r.Refs), Text: withStore(path, r.Text)})
	}
	return out
}

// summaryOf returns the row of values -json's summary of r, labelled label:
// its money as dollars, what flowed in and out as flowsOf gives it, and
// each command in a refusal's text or fix, or in a note's text, naming the
// store at path with -store, as withStore writes it.
func summaryOf(path, label string, r valuation.ReturnsInput) summaryJSON {
	in, out := flowsOf(r)
	j := summaryJSON{
		AccountID: r.AccountID, Label: label,
		Start:  endJSON{Day: string(r.Start.Day), Mark: string(r.Start.Mark), Value: dollars(r.Start.Cents)},
		End:    endJSON{Day: string(r.End.Day), Mark: string(r.End.Mark), Value: dollars(r.End.Cents)},
		Inflow: dollars(in), Outflow: dollars(out), Unknown: r.Unknown, Gain: dollars(r.GainCents),
		Refused: []refusalJSON{}, Notes: reasons(path, r.Notes),
	}
	for _, x := range r.Refused {
		j.Refused = append(j.Refused, refusalJSON{
			Code: x.Code, Instruments: strs(x.IDs), Refs: strs(x.Refs), Text: withStore(path, x.Text), Fix: withStore(path, x.Fix),
		})
	}
	return j
}
