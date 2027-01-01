package mcpserver

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/lookup"
	"github.com/dterei/schwab-mcp/internal/nyse"
	"github.com/dterei/schwab-mcp/internal/nytime"
	"github.com/dterei/schwab-mcp/internal/perf"
	"github.com/dterei/schwab-mcp/internal/valuation"
)

// get_performance gives the returns of one period as schwabtx perf works
// them out: one read of the store, valuation.ComputeContext, perf.PeriodOf
// and perf.Of. It asks Schwab only for the accounts' hashes and nicknames,
// through the account directory, and picks, names and masks the accounts
// as get_value_history does.

// registerPerformance registers get_performance.
func (s *Server) registerPerformance() {
	addTool(s, getPerformanceDef, getPerformance)
}

// getPerformanceDef is get_performance's definition.
var getPerformanceDef = toolDef{
	name:  "get_performance",
	title: "Schwab performance",
	description: "Each account's and the total's return over one period, from the local history alone, as schwabtx perf gives " +
		"it: time-weighted (of the investments, whatever came in or went out) and money-weighted (of the user's own money, " +
		"its timing counted), each a percent with its rate a year over 365 days or more, or null with a code and a text that " +
		"say why. Beside them, the values at either end, the flows, the gain and, asked, a benchmark's price return. The " +
		"period runs from the end of from to the end of to; left out, the first and the last day on which the total has a " +
		"value, or else the series' own ends.",
	slot: true,
	args: map[string]argRule{
		"accounts": {
			desc: "Only these accounts of the local history, each by its store ref (A1), the last 3 or more digits of its " +
				"number (135 or ...135), its nickname, or its account_hash, as list_accounts gives them; every account when " +
				"left out. The total is theirs, and has a value only on a day on which each of them has one.",
			maxItems: new(50), itemMaxLen: new(100),
		},
		"benchmark": {
			desc: "One symbol to compare with, in any case: an ETF, such as SPY, or an index with its $, such as $SPX, whose " +
				"daily closes the user's schwabtx prices -symbols keeps in the local history; not a mutual fund, whose closes are " +
				"not verified. Its price return over the period and beside each row over the days of its time-weighted return, " +
				"taking Schwab's daily closes to be adjusted for splits alone (open question Q8 of the roadmap), so that its " +
				"dividends are not counted; an index's level counts none. Null with a code and a text when the history does not " +
				"support a figure. Left out, none.",
			minLen: new(1), maxLen: new(quoteSymbolMax),
		},
		"from": {desc: "The base day, a New York date, YYYY-MM-DD: the return runs from the value at the end of this day, so " +
			"this year's runs from the last day of last year. Left out, the first day on which the total has a value (the " +
			"first before to, when to is given), or else the first day that a snapshot's holdings reach: when there is no " +
			"such day, or when to is left out too and the total has a value on fewer than two days. from_is says which. " +
			"From 2000-01-01 on; never a day that has not ended."},
		"to": {desc: "The last New York date, YYYY-MM-DD, included: the return runs to the value at the end of it. Left out, " +
			"the last day on which the total has a value (the last after from, when from is given), or else the last day " +
			"that has ended: when there is no such day, or when from is left out too and the total has a value on fewer " +
			"than two days. to_is says which. From 2000-01-01 on; never a day that has not ended."},
	},
}

// getPerformanceIn is get_performance's arguments.
type getPerformanceIn struct {
	Accounts  []string `json:"accounts,omitempty"`
	Benchmark string   `json:"benchmark,omitempty"`
	From      string   `json:"from,omitempty"`
	To        string   `json:"to,omitempty"`
}

// getPerformanceOut is get_performance's answer: the period and the
// fields of schwabtx perf -json, the accounts and the total apart.
type getPerformanceOut struct {
	envelope
	cuts              // the accounts, and each row's lists
	Rules       int   `json:"rules"`        // the version of valuation's rules
	ReturnRules int   `json:"return_rules"` // the version of perf's
	From        Date  `json:"from"`         // the base day
	To          Date  `json:"to"`
	Days        int   `json:"days"`    // of (from, to]; 0 when from is to
	FromIs      Ident `json:"from_is"` // asked, first_valued or first_reached
	ToIs        Ident `json:"to_is"`   // asked, last_valued or last_ended
	LastEnded   Date  `json:"last_ended"`
	// Accounts are the rows of the accounts, by store id; Total is null
	// when the store holds no account, and Benchmark then too, or when
	// none is asked.
	Accounts  []perfAccount  `json:"accounts"`
	Total     *perfRow       `json:"total"`
	Benchmark *perfBenchmark `json:"benchmark"`
}

// dropRaw holds no raw JSON: get_performance sends none.
func (o *getPerformanceOut) dropRaw() bool { return false }

// lists returns the lists that may be cut: the accounts, measured without
// their own lists, and each row's refusals, notes, start and end notes,
// time-weighted gaps and refusals' refs. The total and the period are
// never cut, nor the benchmark.
func (o *getPerformanceOut) lists() []cuttable {
	accounts := make([]perfAccount, len(o.Accounts))
	for i, a := range o.Accounts {
		a.Refused, a.Notes, a.StartNotes, a.EndNotes, a.TimeWeighted.Gaps = nil, nil, nil, nil, nil
		accounts[i] = a
	}
	ls := []cuttable{{
		path: "accounts", value: accounts, count: func() int { return len(o.Accounts) },
		keep: func(n int) { o.Accounts = o.Accounts[:n] },
	}}
	if o.Total != nil {
		ls = append(ls, o.Total.lists("total")...)
	}
	for i := range o.Accounts {
		ls = append(ls, o.Accounts[i].lists(fmt.Sprintf("accounts.%d", i))...)
	}
	return ls
}

// cutHint says how to see what was cut.
func (o *getPerformanceOut) cutHint() string {
	return "Fewer accounts shows more of each; the total is of every account asked, and the user's schwabtx perf -json " +
		"gives every list whole."
}

// A perfAccount is an account's row, named as get_value_history names it.
type perfAccount struct {
	accountRef
	StoreRef Ident `json:"store_ref"`
	perfRow
}

// A perfRow is a row of perf -json: get_value_history's summary over the
// period, what its first and last day rest on, both returns, and the
// benchmark's beside them, null when none is asked.
type perfRow struct {
	valueReturn
	StartNotes    []valueNote       `json:"start_notes"` // close_provisional and unconfirmed; the total's its accounts'
	EndNotes      []valueNote       `json:"end_notes"`
	TimeWeighted  perfTimeWeighted  `json:"time_weighted"`
	MoneyWeighted perfMoneyWeighted `json:"money_weighted"`
	Benchmark     *perfRowBenchmark `json:"benchmark"`
}

// lists returns the lists of r, at path, that may be cut.
func (r *perfRow) lists(path string) []cuttable {
	tw := &r.TimeWeighted
	return append(r.valueReturn.lists(path),
		cuttable{
			path: path + ".start_notes", value: r.StartNotes, count: func() int { return len(r.StartNotes) },
			keep: func(n int) { r.StartNotes = r.StartNotes[:n] },
		},
		cuttable{
			path: path + ".end_notes", value: r.EndNotes, count: func() int { return len(r.EndNotes) },
			keep: func(n int) { r.EndNotes = r.EndNotes[:n] },
		},
		cuttable{
			path: path + ".time_weighted.gaps", value: tw.Gaps, count: func() int { return len(tw.Gaps) },
			keep: func(n int) { tw.Gaps = tw.Gaps[:n] },
		})
}

// perfWhy says why a figure is null.
type perfWhy struct {
	Code Ident    `json:"code"`
	Text FreeText `json:"text"`
}

// perfGap is a run of days without a value that a time-weighted return
// bridges, as (from, to]: the days without a value are those between.
type perfGap struct {
	From  Date `json:"from"`
	To    Date `json:"to"`
	Large bool `json:"large"`
}

// perfTimeWeighted is a row's time-weighted return, as perf -json writes
// it: each figure null, never 0, when none, and the why beside it set.
type perfTimeWeighted struct {
	CumulativePct Num      `json:"cumulative_pct"`
	AnnualPct     Num      `json:"annual_pct"`
	None          *perfWhy `json:"none"`
	AnnualNone    *perfWhy `json:"annual_none"`
	// From, To, Days and HeldDays are null when it has no figure.
	From        *Date     `json:"from"`
	To          *Date     `json:"to"`
	Days        *int      `json:"days"`
	HeldDays    *int      `json:"held_days"`
	Approximate bool      `json:"approximate"`
	Gaps        []perfGap `json:"gaps"` // kept under large_gap
}

// perfMoneyWeighted is a row's money-weighted return, as perf -json
// writes it.
type perfMoneyWeighted struct {
	CumulativePct Num      `json:"cumulative_pct"`
	AnnualPct     Num      `json:"annual_pct"`
	None          *perfWhy `json:"none"`
	AnnualNone    *perfWhy `json:"annual_none"`
	// From, To and Days are the days of its cash, null when it has no
	// figure, but of no_root and multiple_roots.
	From               *Date `json:"from"`
	To                 *Date `json:"to"`
	Days               *int  `json:"days"`
	RootsCumulativePct []Num `json:"roots_cumulative_pct"`
	RootsAnnualPct     []Num `json:"roots_annual_pct"`
}

// perfPriceReturn is a benchmark's price return, as perf -json writes it:
// each figure null, never 0, when none, and the why beside it set.
type perfPriceReturn struct {
	CumulativePct Num      `json:"cumulative_pct"`
	AnnualPct     Num      `json:"annual_pct"`
	None          *perfWhy `json:"none"`
	AnnualNone    *perfWhy `json:"annual_none"`
}

// perfBenchmark is a benchmark's price return over the period, with the
// closes it rests on, as perf -json writes it.
type perfBenchmark struct {
	Symbol Ident  `json:"symbol"`
	Read   *Ident `json:"read"` // the basis read, null when the store holds none
	// Start and End are the closes of the period's first and last day,
	// each null when it has none.
	Start       *perfClose      `json:"start"`
	End         *perfClose      `json:"end"`
	StartNotes  []valueNote     `json:"start_notes"` // close_provisional
	EndNotes    []valueNote     `json:"end_notes"`
	PriceReturn perfPriceReturn `json:"price_return"`
}

// perfClose is a close, of its session.
type perfClose struct {
	Session Date         `json:"session"`
	Close   lookup.Price `json:"close"`
}

// perfRowBenchmark is a benchmark's price return beside a row's
// time-weighted return, over the days that return counts.
type perfRowBenchmark struct {
	PriceReturn perfPriceReturn `json:"price_return"`
	Notes       []valueNote     `json:"notes"` // close_provisional
}

// getPerformance answers get_performance: its days and accounts checked
// on the call, then the work, on a goroutine of its own (valueWork), as
// get_value_history's runs.
func getPerformance(ctx context.Context, c *call, in getPerformanceIn) (getPerformanceOut, error) {
	ask, benchmark, err := c.perfAskOf(in)
	if err != nil {
		return getPerformanceOut{}, err
	}
	picked, err := c.storeAccountsOf(ctx, in.Accounts)
	if err != nil {
		return getPerformanceOut{}, err
	}
	out := getPerformanceOut{
		envelope: envelope{Source: sourceStore}, ReturnRules: perf.Version, LastEnded: Date(valuation.LastEnded(c.now)),
		Accounts: []perfAccount{},
	}
	// w is the call that the work answers on, as getValueHistory's.
	w := *c
	w.warnings = slices.Clone(c.warnings)
	if err := c.valueWork(ctx, func(ctx context.Context) error { return w.performance(ctx, ask, benchmark, picked, &out) }); err != nil {
		return getPerformanceOut{}, err
	}
	c.warnings = w.warnings
	return out, nil
}

// perfAskOf checks in's days and then its benchmark, before the store is
// read, and returns the ask and the benchmark in upper case, "" for none.
func (c *call) perfAskOf(in getPerformanceIn) (perf.Ask, string, error) {
	ask, err := c.perfDaysOf(in)
	if err != nil || in.Benchmark == "" {
		return ask, "", err
	}
	// The refusal never quotes the symbol.
	sym := asciiUpper(strings.TrimSpace(in.Benchmark))
	if !history.IsPriceSymbol(sym) {
		return ask, "", c.failf(codeBadArgument, "benchmark takes one ticker, such as SPY, or an index with its $, such as $SPX.")
	}
	return ask, sym, nil
}

// perfDaysOf checks in's days, in schwabtx perf's order, and returns the
// ask: an end that is given is never moved, so one that has not ended is
// refused.
func (c *call) perfDaysOf(in getPerformanceIn) (perf.Ask, error) {
	ask := perf.Ask{From: nytime.Date(in.From), To: nytime.Date(in.To), Narrowed: len(in.Accounts) > 0}
	if _, ok := dayOf(ask.From); in.From != "" && !ok {
		return ask, c.failf(codeBadArgument, "from takes a New York date, YYYY-MM-DD.")
	}
	if _, ok := dayOf(ask.To); in.To != "" && !ok {
		return ask, c.failf(codeBadArgument, "to takes a New York date, YYYY-MM-DD.")
	}
	if in.From != "" && in.To != "" && ask.From > ask.To {
		return ask, c.failf(codeBadArgument, "from %s comes after to %s: from is the base day, and the return runs from the end "+
			"of it to the end of to.", Date(ask.From), Date(ask.To))
	}
	last := valuation.LastEnded(c.now)
	switch {
	case ask.From > last:
		return ask, c.failf(codeBadArgument, "from %s has not ended yet: the last day that has is %s.", Date(ask.From), Date(last))
	case ask.To > last:
		return ask, c.failf(codeBadArgument, "to %s has not ended yet: the last day that has is %s, and an end that is given is "+
			"never moved; leave to out for the last day on which the total has a value, or else the last day that has ended.",
			Date(ask.To), Date(last))
	case in.From != "" && ask.From < nyse.First:
		return ask, c.failf(codeBadArgument, "from takes a day from %s on, where the NYSE's calendar starts.", Date(nyse.First))
	case in.To != "" && ask.To < nyse.First:
		return ask, c.failf(codeBadArgument, "to takes a day from %s on, where the NYSE's calendar starts.", Date(nyse.First))
	}
	return ask, nil
}

// performance fills out with the report of picked over the period that ask
// asks for, beside benchmark, "" for none, worked out as schwabtx perf
// works it out. It stops between its steps once ctx ends.
func (c *call) performance(ctx context.Context, ask perf.Ask, benchmark string, picked []dirAccount, out *getPerformanceOut) error {
	c.valueStep("read")
	in, err := c.inputOf(ctx, picked, benchmark)
	if err != nil {
		return err
	}
	// The read of an empty pick is of every account: one that an import
	// added since the pick would be valued unpicked.
	if len(picked) == 0 && len(in.Accounts) > 0 {
		return c.failf(codeStoreBusy, "Another schwabtx added an account to the local history while this call read it. Try again shortly.")
	}
	c.valueStep("series")
	s, err := valuation.ComputeContext(ctx, in, valuation.Options{From: ask.From, To: ask.To, Now: c.now})
	if err != nil {
		return c.valueTimedOut(ctx, err)
	}
	if ask.From != "" && s.From != ask.From || ask.To != "" && s.To != ask.To {
		return fmt.Errorf("the series runs from %s to %s, not from the %q and to the %q asked", s.From, s.To, ask.From, ask.To)
	}
	c.valueStep("returns")
	p := perf.PeriodOf(s, ask)
	out.Rules, out.From, out.To, out.Days = s.Version, Date(p.From), Date(p.To), p.Days
	out.FromIs, out.ToIs = Ident(p.FromIs), Ident(p.ToIs)
	if len(picked) == 0 {
		c.warn("values_missing", "The local history holds no account yet, so there is nothing to value; `schwabtx import` "+
			"adds the accounts of a snapshot or an export.")
		return nil
	}
	byID := map[int64]dirAccount{}
	for _, a := range picked {
		byID[a.storeID] = a
	}
	for _, as := range s.Accounts {
		if _, ok := byID[as.AccountID]; !ok {
			return fmt.Errorf("the series values the account A%d, which the store did not list", as.AccountID)
		}
	}
	for _, a := range picked {
		if !slices.ContainsFunc(s.Accounts, func(as valuation.AccountSeries) bool { return as.AccountID == a.storeID }) {
			return fmt.Errorf("the series does not value the account %s", a.storeRef)
		}
	}
	rep, err := perf.Of(ctx, s, p)
	if err != nil {
		return c.valueTimedOut(ctx, err)
	}
	c.valueStep("rows")
	for _, r := range rep.Accounts {
		row, err := c.perfRowOf(r)
		if err != nil {
			return err
		}
		a := byID[r.AccountID]
		out.Accounts = append(out.Accounts, perfAccount{accountRef: c.ref(a), StoreRef: Ident(a.storeRef), perfRow: row})
	}
	total, err := c.perfRowOf(rep.Total)
	if err != nil {
		return err
	}
	out.Total = &total
	out.Benchmark, err = c.perfBenchmarkOf(rep.Benchmark)
	return err
}

// perfRowOf returns r as a row: its summary as get_value_history's, its
// notes and texts masked as the store's, and each rate as perf.Pct writes
// it.
func (c *call) perfRowOf(r perf.Result) (perfRow, error) {
	row := perfRow{valueReturn: c.valueReturnOf(r.In), StartNotes: c.perfNotesOf(r.StartNotes), EndNotes: c.perfNotesOf(r.EndNotes)}
	tw, mw := r.TWR, r.MWR
	t := perfTimeWeighted{
		None: c.perfWhyOf(tw.None), AnnualNone: c.perfWhyOf(tw.AnnualNone), Approximate: tw.Approximate(), Gaps: []perfGap{},
	}
	if tw.From != "" {
		t.From, t.To, t.Days, t.HeldDays = datePtr(tw.From), datePtr(tw.To), new(tw.Days), new(tw.Held)
	}
	for _, g := range tw.Gaps {
		t.Gaps = append(t.Gaps, perfGap{From: Date(g.From), To: Date(g.To), Large: g.Large})
	}
	m := perfMoneyWeighted{None: c.perfWhyOf(mw.None), AnnualNone: c.perfWhyOf(mw.AnnualNone)}
	if mw.From != "" {
		m.From, m.To, m.Days = datePtr(mw.From), datePtr(mw.To), new(mw.Days)
	}
	var err error
	if t.CumulativePct, err = pctPtrOf(tw.Cumulative); err != nil {
		return perfRow{}, err
	}
	if t.AnnualPct, err = pctPtrOf(tw.Annual); err != nil {
		return perfRow{}, err
	}
	if m.CumulativePct, err = pctPtrOf(mw.Cumulative); err != nil {
		return perfRow{}, err
	}
	if m.AnnualPct, err = pctPtrOf(mw.Annual); err != nil {
		return perfRow{}, err
	}
	if m.RootsCumulativePct, err = pctsOf(mw.RootsCumulative); err != nil {
		return perfRow{}, err
	}
	if m.RootsAnnualPct, err = pctsOf(mw.RootsAnnual); err != nil {
		return perfRow{}, err
	}
	row.TimeWeighted, row.MoneyWeighted = t, m
	if x := r.Benchmark; x != nil {
		pr, err := c.perfPriceReturnOf(x.Price)
		if err != nil {
			return perfRow{}, err
		}
		row.Benchmark = &perfRowBenchmark{PriceReturn: pr, Notes: c.perfNotesOf(x.Notes)}
	}
	return row, nil
}

// perfBenchmarkOf returns b, a benchmark over the period, as perf -json
// writes it, or nil.
func (c *call) perfBenchmarkOf(b *perf.Benchmark) (*perfBenchmark, error) {
	if b == nil {
		return nil, nil
	}
	pr, err := c.perfPriceReturnOf(b.Price)
	if err != nil {
		return nil, err
	}
	out := &perfBenchmark{Symbol: Ident(b.Symbol), Read: c.mask.refPtr(b.Read), PriceReturn: pr}
	out.Start, out.StartNotes = c.perfCloseOf(b.Start)
	out.End, out.EndNotes = c.perfCloseOf(b.End)
	return out, nil
}

// perfCloseOf returns x's close as get_value_history writes a holding's
// price, nil when it has none, and its notes.
func (c *call) perfCloseOf(x *valuation.BenchmarkClose) (*perfClose, []valueNote) {
	if x == nil {
		return nil, []valueNote{}
	}
	notes := c.perfNotesOf(x.Notes)
	if x.Price == nil {
		return nil, notes
	}
	return &perfClose{Session: Date(x.Session), Close: lookup.PriceOf(x.Price.PerUnit)}, notes
}

// perfPriceReturnOf returns x with its texts masked as the store's, and
// each rate as perf.Pct writes it.
func (c *call) perfPriceReturnOf(x perf.BenchmarkReturn) (perfPriceReturn, error) {
	out := perfPriceReturn{None: c.perfWhyOf(x.None), AnnualNone: c.perfWhyOf(x.AnnualNone)}
	var err error
	if out.CumulativePct, err = pctPtrOf(x.Cumulative); err != nil {
		return perfPriceReturn{}, err
	}
	if out.AnnualPct, err = pctPtrOf(x.Annual); err != nil {
		return perfPriceReturn{}, err
	}
	return out, nil
}

// perfNotesOf returns rs as notes, [] for none.
func (c *call) perfNotesOf(rs []valuation.Reason) []valueNote {
	out := make([]valueNote, len(rs))
	for i, x := range rs {
		out[i] = c.valueNoteOf(x)
	}
	return out
}

// perfWhyOf returns w with its text masked as the store's, or nil.
func (c *call) perfWhyOf(w *perf.Why) *perfWhy {
	if w == nil {
		return nil
	}
	return &perfWhy{Code: Ident(w.Code), Text: c.mask.stored(w.Text)}
}

// pctOf returns x, a fraction, as the percent that perf.Pct writes, whose
// digits Num writes back as they are; a rate that Pct does not write is a
// bug of perf's, and an error.
func pctOf(x float64) (Num, error) {
	s, ok := perf.Pct(x)
	if !ok {
		return Num{}, fmt.Errorf("perf gave the rate %v, which is no percent that it writes", x)
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return Num{}, err
	}
	return NumValue(v), nil
}

// pctPtrOf returns pctOf(*x), or none for nil.
func pctPtrOf(x *float64) (Num, error) {
	if x == nil {
		return Num{}, nil
	}
	return pctOf(*x)
}

// pctsOf returns pctOf of each of xs, [] for none.
func pctsOf(xs []float64) ([]Num, error) {
	out := make([]Num, len(xs))
	for i, x := range xs {
		var err error
		if out[i], err = pctOf(x); err != nil {
			return nil, err
		}
	}
	return out, nil
}
