package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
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
// is refused; -json prints the same as JSON, with values' summary of each
// row as values -json writes it. -benchmark adds a symbol's price return,
// from the store's closes, over the period and beside each row.
func runPerf(ctx context.Context, args []string, stdout, stderr io.Writer) (err error) {
	fl := flag.NewFlagSet("schwabtx perf", flag.ContinueOnError)
	fl.SetOutput(stderr)
	store := storeFlag(fl)
	account := fl.String("account", "", "only these accounts, comma-separated: A and its number in the store, the last digits of its number, or its nickname (default: all)")
	from := fl.String("from", "", "the base day: the return runs from the value at the end of this day (YYYY-MM-DD or MM/DD/YYYY; default: the first day "+
		"that the total has a value, or else the first day that a snapshot's holdings reach)")
	to := fl.String("to", "", "the last day (default: the last day that the total has a value, or else the last day that has ended; never a day "+
		"that has not ended)")
	benchmark := fl.String("benchmark", "", "a symbol to compare with, an ETF such as SPY or a $ index such as '$SPX': its price "+
		"return over the period and beside each row's time-weighted return, from the closes that schwabtx prices -symbols keeps")
	asJSON := fl.Bool("json", false, "print the returns as JSON")
	fl.Usage = func() {
		fmt.Fprint(fl.Output(), "Usage of schwabtx perf:\n\n  schwabtx perf [flags]\n\nPrints each account's return over a period, and "+
			"the total's: time-weighted,\nwhich leaves aside when money came in or went out, and money-weighted, which\ncounts it; "+
			"with the gain and the values it runs between. With -benchmark, an\nETF's or an index's price return beside them, from "+
			"the store's closes. A\nreturn that the store does not support has no number, and says why. It reads\nthe store only.\n\n")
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
	// A shell reads $SPX as a variable, so that -benchmark "$SPX", or
	// -benchmark=$SPX, gives it nothing: given empty, it is refused rather
	// than taken as none.
	given := false
	fl.Visit(func(f *flag.Flag) { given = given || f.Name == "benchmark" })
	if sym := strings.ToUpper(strings.TrimSpace(*benchmark)); given {
		switch {
		case sym == "":
			return errors.New("-benchmark is empty: a shell may have read an index's $ as a variable; write it '$SPX'")
		case !history.IsPriceSymbol(sym):
			return fmt.Errorf("-benchmark: %q is neither a ticker nor a $ index", plainCell(mask.Text(sym)))
		}
		q.Benchmark = sym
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
	// A store that holds no account has no row, not even the total's.
	rep := perf.Report{Period: perf.PeriodOf(series, perf.Ask{From: o.From, To: o.To, Narrowed: *account != ""})}
	if len(series.Accounts) > 0 {
		if rep, err = perf.Of(ctx, series, rep.Period); err != nil {
			return err
		}
	}
	if *asJSON {
		return writePerfJSON(stdout, path, in, series, rep, last)
	}
	var b strings.Builder
	if len(rep.Accounts) == 0 {
		b.WriteString("the store holds no account yet; schwabtx import adds the accounts of a snapshot or an export\n")
	} else if err := writePerf(&b, rep); err != nil {
		return err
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
// approximate, or - when it has none, as a time-weighted return that
// would bridge a large run of days without a value has, and the gain;
// under it, why no rate a year is given over a period of some days but
// under 365, and why a period of no days has no return; and then values'
// summary of each row over the period (writeSummaryRows), with perf's
// lines under each row's sentence (perfLines), so that every - of the
// table has a line that says why. A benchmark's block, when rep has one,
// comes between the table and the summary (writePerfBlock).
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
	noReturn := ""
	for _, r := range results {
		if w := r.TWR.None; w != nil && w.Code == perf.NoDays {
			noReturn = w.Text
			fmt.Fprintf(b, "no return: %s\n", w.Text)
			break
		}
	}
	b.WriteString("\n")
	if err := writePerfBlock(b, rep, noReturn); err != nil {
		return err
	}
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

// writePerfBlock writes rep's benchmark, when it has one, as a paragraph
// of its own: its price return over the period, with the closes it rests
// on, and over 365 days or more its rate a year; what kind of return it
// is; and a table of its price return beside each row, over the days of
// the row's time-weighted return. Under the table, each once: why a figure
// has none, but when it carries its row's own reason, which the row's line
// says, or noReturn's, which the line under the main table says; over 365
// days or more, why a figure's rate a year has none, but when its row's
// own has none for the same reason; that it counts no growth on the days
// that a row held nothing; and what the closes of its figures rest on. So
// every - of it has a line that says why.
func writePerfBlock(b *strings.Builder, rep perf.Report, noReturn string) error {
	bm := rep.Benchmark
	if bm == nil {
		return nil
	}
	p, sym := rep.Period, bm.Symbol
	if x := bm.Price.Cumulative; x != nil {
		fmt.Fprintf(b, "%s over the period: %s, from its close of %s, %s, to that of %s, %s, as %s served them", sym, perf.PctText(*x),
			bm.Start.Session, priceText(bm.Start.Price.PerUnit), bm.End.Session, priceText(bm.End.Price.PerUnit), bm.Read)
		if p.Days >= 365 {
			b.WriteString(", a year " + rateCell(bm.Price.Annual, ""))
		}
		b.WriteString("\n")
	} else {
		fmt.Fprintf(b, "%s over the period: -\n", sym)
	}
	if strings.HasPrefix(sym, "$") {
		fmt.Fprintf(b, "a price return: %s is an index's level, which counts no dividends, while the accounts' returns count theirs\n", sym)
	} else {
		fmt.Fprintf(b, "a price return, taking Schwab's daily closes to be adjusted for splits alone (open question Q8): %s's dividends are "+
			"not counted, while the accounts' returns count theirs\n", sym)
	}
	b.WriteString("beside each row, over the days of its time-weighted return:\n")
	results := append(append([]perf.Result(nil), rep.Accounts...), rep.Total)
	cols := []column{{head: "account"}, {head: sym + " price return", right: true}, {head: "a year", right: true}}
	var rows [][]string
	for _, r := range results {
		var x perf.BenchmarkReturn
		if r.Benchmark != nil {
			x = r.Benchmark.Price
		}
		rows = append(rows, []string{plainCell(r.Label), rateCell(x.Cumulative, ""), rateCell(x.Annual, "")})
	}
	if err := writeTable(b, cols, rows); err != nil {
		return err
	}
	// none and annual are the texts of each - of the block, each once,
	// in the order of the rows, the period's first; held is whether a row
	// that held nothing on some of its days has a figure; and notes are
	// those of the closes that its figures rest on.
	var none, annual []string
	var held bool
	var notes []valuation.Reason
	add := func(texts []string, w *perf.Why) []string {
		if w == nil || slices.Contains(texts, w.Text) {
			return texts
		}
		return append(texts, w.Text)
	}
	if w := bm.Price.None; w != nil && w.Text != noReturn {
		none = add(none, w)
	}
	if bm.Price.Cumulative != nil && p.Days >= 365 {
		annual = add(annual, bm.Price.AnnualNone)
	}
	if bm.Price.Cumulative != nil {
		notes = append(append(notes, bm.Start.Notes...), bm.End.Notes...)
	}
	for _, r := range results {
		if r.Benchmark == nil {
			continue
		}
		x, tw := r.Benchmark.Price, r.TWR
		switch w := x.None; {
		case w == nil:
		case tw.None != nil && *tw.None == *w, w.Text == noReturn:
		default:
			none = add(none, w)
		}
		if x.Cumulative == nil {
			continue
		}
		if w := x.AnnualNone; p.Days >= 365 && w != nil && (tw.AnnualNone == nil || *tw.AnnualNone != *w) {
			annual = add(annual, w)
		}
		held = held || tw.Held < tw.Days
		notes = append(notes, r.Benchmark.Notes...)
	}
	for _, text := range none {
		fmt.Fprintf(b, "no %s price return: %s\n", sym, text)
	}
	for _, text := range annual {
		fmt.Fprintf(b, "no %s rate a year: %s\n", sym, text)
	}
	if held {
		fmt.Fprintf(b, "beside a row that held nothing on some of its days, %s counts no growth on them, as its time-weighted return does\n", sym)
	}
	var once []valuation.Reason
	for _, n := range notes {
		if !slices.ContainsFunc(once, func(o valuation.Reason) bool { return o.Code == n.Code && o.Text == n.Text }) {
			once = append(once, n)
		}
	}
	for _, l := range notesLines(sym+"'s closes rest on:", once) {
		b.WriteString(l + "\n")
	}
	b.WriteString("\n")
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
// table say, so that a time-weighted return that would bridge a large run
// of days without a value names its days and the command that says what
// fills them; with the rates that fit the cash, when several do and each
// is in range; the days of a measure's figure, when they are not the
// period's; each run of days without a value that the time-weighted
// return's figure bridges, none of them large, with the command that says
// what fills them, which names -account with refs when there are any, or,
// past three runs, how many there are; why a measure that has a figure
// has no rate a year, over a period of 365 days or more, under which the
// line under the table does not say it; and, of a row that has a figure,
// the notes of its first and last day that say the day's value may yet
// change.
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
	if tw.Cumulative != nil {
		lines = append(lines, gapLines(tw.Gaps, refs)...)
	}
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
// time-weighted return's figure bridges, none of which is large, since a
// large one leaves the return without a figure (perf.LargeGap): one of
// each, up to three, which names its days, (From, To], and says that they,
// or To, the day of the value after them, hold a flow; else one that
// counts them. Each names the command that says what fills the days,
// schwabtx values -gaps over them, with -account and refs when there are
// any.
func gapLines(gaps []returns.Gap, refs []string) []string {
	if len(gaps) > 3 {
		first, last := gaps[0].From, gaps[len(gaps)-1].To
		return []string{fmt.Sprintf("time-weighted approximate: %d runs of days, from %s to %s, have no value, and each, or the day of the "+
			"value after it, holds a flow, none of them large, so Modified Dietz bridges them; %s says what fills them",
			len(gaps), first, last, gapsCommand(refs, first, last))}
	}
	var lines []string
	for _, g := range gaps {
		lines = append(lines, fmt.Sprintf("time-weighted approximate: the days between %s and %s have no value, and they, or %s, hold a flow, "+
			"so Modified Dietz bridges them; %s says what fills them", g.From, g.To, g.To, gapsCommand(refs, g.From, g.To)))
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

// writePerfJSON writes rep, worked out of s, the series of in, as JSON:
// the versions of the valuation's rules and of perf's, the period, which
// rules chose its ends, and lastEnded, the last day that has ended; the
// accounts, each with its masked number; and of each account, then of the
// total, the row of values -json's summary (summaryOf), what its first
// and last day rest on that may yet change it, and its time-weighted and
// money-weighted returns. Each rate is a percent as perf.Pct writes it,
// null, never 0, when there is none, with why beside it; the days that a
// measure runs over are null when it has no figure, but those of a
// money-weighted return that no rate fits, or that several do, which are
// the days of its cash; and the runs of days without a value that a
// time-weighted return bridges are given when it has a figure, and when
// it has none for a large one among them, which is then not approximate.
// A benchmark's price return over the period, with the closes it rests on,
// is at the top, and its price return beside each row in the row, each
// null when none is asked. A report of no account, of a store that holds
// none, has no row, not even the total's, and no benchmark. A command in
// a text names the store with -store, as withStore writes it. Its field
// names are documented in docs/store.md ("perf -json").
func writePerfJSON(w io.Writer, path string, in *history.ValuationInput, s *valuation.Series, rep perf.Report, lastEnded nytime.Date) error {
	type whyJSON struct {
		Code string `json:"code"`
		Text string `json:"text"`
	}
	// A gapJSON is a returns.Gap: the days without a value that it bridges
	// are those between From and To, the day of the value after them.
	type gapJSON struct {
		From  string `json:"from"`
		To    string `json:"to"`
		Large bool   `json:"large"`
	}
	type timeWeightedJSON struct {
		Cumulative  *json.Number `json:"cumulative_pct"`
		Annual      *json.Number `json:"annual_pct"`
		None        *whyJSON     `json:"none"`
		AnnualNone  *whyJSON     `json:"annual_none"`
		From        *string      `json:"from"`
		To          *string      `json:"to"`
		Days        *int         `json:"days"`
		Held        *int         `json:"held_days"`
		Approximate bool         `json:"approximate"`
		Gaps        []gapJSON    `json:"gaps"`
	}
	type moneyWeightedJSON struct {
		Cumulative      *json.Number  `json:"cumulative_pct"`
		Annual          *json.Number  `json:"annual_pct"`
		None            *whyJSON      `json:"none"`
		AnnualNone      *whyJSON      `json:"annual_none"`
		From            *string       `json:"from"`
		To              *string       `json:"to"`
		Days            *int          `json:"days"`
		RootsCumulative []json.Number `json:"roots_cumulative_pct"`
		RootsAnnual     []json.Number `json:"roots_annual_pct"`
	}
	type priceReturnJSON struct {
		Cumulative *json.Number `json:"cumulative_pct"`
		Annual     *json.Number `json:"annual_pct"`
		None       *whyJSON     `json:"none"`
		AnnualNone *whyJSON     `json:"annual_none"`
	}
	type rowBenchmarkJSON struct {
		PriceReturn priceReturnJSON `json:"price_return"`
		Notes       []reasonJSON    `json:"notes"`
	}
	type resultJSON struct {
		summaryJSON
		StartNotes    []reasonJSON      `json:"start_notes"`
		EndNotes      []reasonJSON      `json:"end_notes"`
		TimeWeighted  timeWeightedJSON  `json:"time_weighted"`
		MoneyWeighted moneyWeightedJSON `json:"money_weighted"`
		Benchmark     *rowBenchmarkJSON `json:"benchmark"`
	}
	// A closeJSON is a close that a benchmark's figure over the period
	// rests on, of its session.
	type closeJSON struct {
		Session string      `json:"session"`
		Close   json.Number `json:"close"`
	}
	type benchmarkJSON struct {
		Symbol      string          `json:"symbol"`
		Read        *string         `json:"read"`
		Start       *closeJSON      `json:"start"`
		End         *closeJSON      `json:"end"`
		StartNotes  []reasonJSON    `json:"start_notes"`
		EndNotes    []reasonJSON    `json:"end_notes"`
		PriceReturn priceReturnJSON `json:"price_return"`
	}
	type accountJSON struct {
		ID      int64  `json:"account_id"`
		Account string `json:"account"`
		Label   string `json:"label"`
	}
	// A rate that perf gives is always one that Pct writes; one that it
	// does not would be a bug, and is an error rather than a number that
	// is not the rate.
	var bad error
	rates := func(xs ...float64) []json.Number {
		out := []json.Number{}
		for _, x := range xs {
			v, ok := perf.Pct(x)
			if !ok && bad == nil {
				bad = fmt.Errorf("perf gave the rate %v, which is no percent that it writes", x)
			}
			out = append(out, json.Number(v))
		}
		return out
	}
	rate := func(x *float64) *json.Number {
		if x == nil {
			return nil
		}
		return &rates(*x)[0]
	}
	why := func(w *perf.Why) *whyJSON {
		if w == nil {
			return nil
		}
		return &whyJSON{Code: w.Code, Text: withStore(path, w.Text)}
	}
	priceReturn := func(x perf.BenchmarkReturn) priceReturnJSON {
		return priceReturnJSON{Cumulative: rate(x.Cumulative), Annual: rate(x.Annual), None: why(x.None), AnnualNone: why(x.AnnualNone)}
	}
	// closeOf returns c's close, nil when it has none, and its notes.
	closeOf := func(c *valuation.BenchmarkClose) (*closeJSON, []reasonJSON) {
		if c == nil {
			return nil, reasons(path, nil)
		}
		notes := reasons(path, c.Notes)
		if c.Price == nil {
			return nil, notes
		}
		return &closeJSON{Session: string(c.Session), Close: json.Number(priceText(c.Price.PerUnit))}, notes
	}
	// span returns the days of a measure, each nil when it has none.
	span := func(from, to nytime.Date, days int) (*string, *string, *int) {
		if from == "" {
			return nil, nil, nil
		}
		f, t := string(from), string(to)
		return &f, &t, &days
	}
	masked := map[int64]string{}
	for _, a := range in.Accounts {
		masked[a.ID] = a.Masked
	}
	p := rep.Period
	out := struct {
		Rules       int            `json:"rules"`
		ReturnRules int            `json:"return_rules"`
		From        string         `json:"from"`
		To          string         `json:"to"`
		Days        int            `json:"days"`
		FromIs      string         `json:"from_is"`
		ToIs        string         `json:"to_is"`
		LastEnded   string         `json:"last_ended"`
		Accounts    []accountJSON  `json:"accounts"`
		Results     []resultJSON   `json:"results"`
		Benchmark   *benchmarkJSON `json:"benchmark"`
	}{
		Rules: s.Version, ReturnRules: perf.Version, From: string(p.From), To: string(p.To), Days: p.Days, FromIs: p.FromIs, ToIs: p.ToIs,
		LastEnded: string(lastEnded), Accounts: []accountJSON{}, Results: []resultJSON{},
	}
	for _, r := range rep.Accounts {
		out.Accounts = append(out.Accounts, accountJSON{ID: r.AccountID, Account: masked[r.AccountID], Label: r.Label})
	}
	results := rep.Accounts
	if len(results) > 0 {
		results = append(append([]perf.Result(nil), results...), rep.Total)
	}
	for _, r := range results {
		tw, mw := r.TWR, r.MWR
		j := resultJSON{
			summaryJSON: summaryOf(path, r.Label, r.In), StartNotes: reasons(path, r.StartNotes), EndNotes: reasons(path, r.EndNotes),
			TimeWeighted: timeWeightedJSON{
				Cumulative: rate(tw.Cumulative), Annual: rate(tw.Annual), None: why(tw.None), AnnualNone: why(tw.AnnualNone),
				Approximate: tw.Approximate(), Gaps: []gapJSON{},
			},
			MoneyWeighted: moneyWeightedJSON{
				Cumulative: rate(mw.Cumulative), Annual: rate(mw.Annual), None: why(mw.None), AnnualNone: why(mw.AnnualNone),
				RootsCumulative: rates(mw.RootsCumulative...), RootsAnnual: rates(mw.RootsAnnual...),
			},
		}
		j.TimeWeighted.From, j.TimeWeighted.To, j.TimeWeighted.Days = span(tw.From, tw.To, tw.Days)
		if tw.From != "" {
			j.TimeWeighted.Held = &tw.Held
		}
		for _, g := range tw.Gaps {
			j.TimeWeighted.Gaps = append(j.TimeWeighted.Gaps, gapJSON{From: string(g.From), To: string(g.To), Large: g.Large})
		}
		j.MoneyWeighted.From, j.MoneyWeighted.To, j.MoneyWeighted.Days = span(mw.From, mw.To, mw.Days)
		if x := r.Benchmark; x != nil {
			j.Benchmark = &rowBenchmarkJSON{PriceReturn: priceReturn(x.Price), Notes: reasons(path, x.Notes)}
		}
		out.Results = append(out.Results, j)
	}
	if x := rep.Benchmark; x != nil {
		out.Benchmark = &benchmarkJSON{Symbol: x.Symbol, PriceReturn: priceReturn(x.Price)}
		if x.Read != "" {
			out.Benchmark.Read = &x.Read
		}
		out.Benchmark.Start, out.Benchmark.StartNotes = closeOf(x.Start)
		out.Benchmark.End, out.Benchmark.EndNotes = closeOf(x.End)
	}
	if bad != nil {
		return bad
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}
