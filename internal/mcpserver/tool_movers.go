package mcpserver

import (
	"cmp"
	"context"
	"math"
	"slices"

	"github.com/dterei/schwab-mcp/internal/lookup"
	"github.com/dterei/schwab-mcp/internal/schwab"
)

// get_movers reads the top movers of an index, in one request: Schwab
// sends at most ten. Schwab is reported to rank them by volume whatever
// sort asks, so the rows are sorted again by the sort asked, and a warning
// says when Schwab's order was not it. A row's symbol passes the checks
// that a symbol Schwab sends passes elsewhere, and its description is free
// text; the arguments are the server's own vocabulary.

// moverIndexes and moverSorts are the indexes and the sorts that
// get_movers takes, as Schwab names them.
var (
	moverIndexes = func() []string {
		var out []string
		for _, i := range schwab.MoverIndexes() {
			out = append(out, string(i))
		}
		return out
	}()
	moverSorts = func() []string {
		var out []string
		for _, s := range schwab.MoverSorts() {
			out = append(out, string(s))
		}
		return out
	}()
)

// moverShareSlack is how far Schwab's market share, which it rounds to 2
// places, may be from a mover's volume as a percent of the total for the
// share to be taken as of the total volume.
const moverShareSlack = 0.01

// getMoversDef is get_movers' definition.
var getMoversDef = toolDef{
	name:  "get_movers",
	title: "Schwab top movers",
	description: "The top movers of an index or a market, at most ten, by volume: each one's symbol, name, last price, " +
		"change and change in percent from the previous close, volume, trades and share of the index's volume, with the " +
		"index's total volume; an option's contract for the option indexes. Schwab ranks by volume whatever sort asks, " +
		"and is reported to send none on a date without a session. detail full adds each row's problems.",
	slot: true,
	args: map[string]argRule{
		"index": {
			desc: "What to rank: $DJI, $COMPX or $SPX, an index's members; NYSE, NASDAQ or OTCBB, an exchange's " +
				"listings; INDEX_ALL or EQUITY_ALL; OPTION_ALL, OPTION_PUT or OPTION_CALL, options.",
			enum: moverIndexes,
		},
		"sort": {
			desc: "VOLUME (the default), TRADES, PERCENT_CHANGE_UP or PERCENT_CHANGE_DOWN. Sent to Schwab, which is " +
				"reported to rank by volume whatever it is sent, and the rows sorted by it here: they are still the ones " +
				"Schwab chose, so they may leave out the biggest movers in percent.",
			enum: moverSorts,
		},
		"detail": {desc: "compact (the default) or full, which adds each row's problems."},
	},
}

// getMoversIn is get_movers' arguments.
type getMoversIn struct {
	Index  string `json:"index"`
	Sort   string `json:"sort,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// getMoversOut is get_movers' answer.
type getMoversOut struct {
	envelope
	cuts        // the movers, cut to fit the cap: a safety net only
	Index Ident `json:"index"` // as asked
	Sort  Ident `json:"sort"`  // as asked, after the default
	// TotalVolume is the index's or the market's volume for the day, which
	// each mover's share is of; null without movers, when the rows
	// disagree, or when Schwab sent 0, as for none.
	TotalVolume lookup.Qty `json:"total_volume"`
	Movers      []moverRow `json:"movers"` // [] when Schwab sent none
}

// dropRaw holds no raw JSON: get_movers sends none.
func (o *getMoversOut) dropRaw() bool { return false }

// lists returns the movers.
func (o *getMoversOut) lists() []cuttable {
	return []cuttable{{
		path: "movers", value: o.Movers,
		count: func() int { return len(o.Movers) }, keep: func(n int) { o.Movers = o.Movers[:n] },
	}}
}

// A moverRow is one mover.
type moverRow struct {
	// Symbol is as Schwab names it; null for one that could hold an
	// account number.
	Symbol      *Ident       `json:"symbol"`
	Description *FreeText    `json:"description"` // Schwab's short name
	Last        lookup.Price `json:"last"`
	// Change and ChangePct are from the previous close, ChangePct in
	// percent, as get_quotes' change_pct: Schwab's fraction times 100.
	// Both are null when Schwab sent a change equal to the last price, as
	// though the previous close were 0.
	Change    lookup.Price `json:"change"`
	ChangePct Num          `json:"change_pct"`
	Volume    lookup.Qty   `json:"volume"` // the day's, in shares or contracts
	Trades    lookup.Qty   `json:"trades"` // the day's
	// SharePct is the mover's volume as a percent of total_volume, as
	// Schwab sends it, to 2 places; null when Schwab's share is not that,
	// as it would be of another total if Schwab ranked by trades.
	SharePct Num `json:"share_pct"`
	// Option is an option's contract, read from its OCC symbol, whose
	// description masking may cut, even when the symbol is null; null for
	// anything else.
	Option *moverOption `json:"option"`
	Detail *moverDetail `json:"detail,omitempty"`
}

// moverOption is an option mover's contract. Its OCC symbol names the
// option's root, not its underlying: an index option's root is not the
// index ($SPX's are SPX and SPXW), and get_option_chain takes the index.
type moverOption struct {
	Root       *Ident       `json:"root"`     // AAPL; SPX or SPXW for $SPX
	PutCall    *Ident       `json:"put_call"` // CALL or PUT
	Strike     lookup.Price `json:"strike"`
	Expiration *Date        `json:"expiration"`
}

// moverDetail is what detail full adds to a mover.
type moverDetail struct {
	Problems []problem `json:"problems"`
}

// getMovers answers get_movers: one request of Schwab's, its rows sorted
// by the sort asked.
func getMovers(ctx context.Context, c *call, in getMoversIn) (getMoversOut, error) {
	sort := cmp.Or(in.Sort, string(schwab.MoversByVolume))
	q := schwab.MoversQuery{Index: schwab.MoverIndex(in.Index), Sort: schwab.MoverSort(sort)}
	a, err := ask(ctx, c, func(cl *schwab.Client) (schwab.Movers, error) { return cl.Movers(ctx, q) })
	if err != nil {
		return getMoversOut{}, marketError(c, err)
	}
	if slices.ContainsFunc(a.Screeners, func(m schwab.Mover) bool { return isOCC(m.Symbol) }) {
		// An option's strike may be an account number's digits, which
		// mask.Text passes over: learn the numbers of Schwab and the store
		// before the masker is asked, even on a session's first call.
		if _, err := c.accounts.learn(ctx, c); err != nil {
			return getMoversOut{}, err
		}
	}
	out := getMoversOut{envelope: envelope{Source: sourceSchwab}, Index: Ident(in.Index), Sort: Ident(sort), Movers: []moverRow{}}
	full := in.Detail == "full"
	type entry struct {
		row      moverRow
		mover    schwab.Mover
		position int
	}
	var entries []entry
	var problems [][]schwab.Problem
	var noClose, offShare []Ident
	totals := map[float64]bool{}
	for i, m := range a.Screeners {
		if isZeroMover(m) {
			// Nothing of it could be read, as of a null or a number in the
			// list, which the problems say: it is no mover.
			problems = append(problems, m.Problems)
			continue
		}
		row := c.moverRowOf(m, full)
		if m.NoPreviousClose() && !unread(m.Problems, "netChange", m.NetChange) {
			row.Change, row.ChangePct = lookup.Price{}, Num{}
			noClose = append(noClose, nameOf(row))
		}
		// A share is checked against a total that Schwab sent, not 0, which
		// it may send for none, as for an index's volume.
		totalRead := !unread(m.Problems, "totalVolume", m.TotalVolume) && m.TotalVolume > 0
		if share, ok := row.SharePct.Value(); ok && totalRead && !unread(m.Problems, "volume", m.Volume) &&
			math.Abs(m.Volume/m.TotalVolume*100-share) > moverShareSlack {
			row.SharePct = Num{}
			offShare = append(offShare, nameOf(row))
		}
		if totalRead {
			totals[m.TotalVolume] = true
		}
		if len(m.Problems) > 0 {
			problems = append(problems, m.Problems)
		}
		entries = append(entries, entry{row: row, mover: m, position: i})
	}
	if len(totals) == 1 {
		for t := range totals {
			out.TotalVolume = lookup.QtyOf(t)
		}
	}
	sorted := slices.Clone(entries)
	slices.SortStableFunc(sorted, func(x, y entry) int {
		a, okA := moverRank(sort, x.mover, x.row)
		b, okB := moverRank(sort, y.mover, y.row)
		return compareMovers(sort, a, okA, b, okB)
	})
	for _, e := range sorted {
		out.Movers = append(out.Movers, e.row)
	}
	// Schwab's order is the sort's when the rows that have its figure came
	// in it; a row without the figure, which goes last, says nothing of it.
	ranked := func(es []entry) []int {
		var out []int
		for _, e := range es {
			if _, ok := moverRank(sort, e.mover, e.row); ok {
				out = append(out, e.position)
			}
		}
		return out
	}
	if !slices.Equal(ranked(sorted), ranked(entries)) {
		c.warn("sort_ignored", "Schwab's movers did not come in the order of %s, so they are sorted by it here; they are "+
			"still the ones Schwab chose, by volume, and may leave out the biggest movers by %s.", Ident(sort), Ident(sort))
	}
	if len(a.Screeners) == 0 {
		c.warn("no_movers", "Schwab sent no movers of %s, which it has done on dates without a session.", Ident(in.Index))
	}
	if len(noClose) > 0 {
		c.warn("figures_missing", "Schwab sent a change equal to the last price of %s, as though the previous close were "+
			"0, so change and change_pct are null.", c.mask.join(identTexts(c, noClose), ", "))
	}
	if len(offShare) > 0 {
		c.warn("figures_missing", "Schwab's market share of %s is not the volume's share of the total, so share_pct is null.",
			c.mask.join(identTexts(c, offShare), ", "))
	}
	if len(a.Problems) > 0 {
		problems = append(problems, a.Problems)
	}
	c.warnProblems(plural(len(problems), "mover"), problems, "a figure that could not be read is null")
	return out, nil
}

// isZeroMover reports whether nothing of m could be read: it has no
// symbol and no figure.
func isZeroMover(m schwab.Mover) bool {
	return m.Symbol == "" && m.Description == "" && m.LastPrice == 0 && m.Volume == 0 && m.TotalVolume == 0 && m.Trades == 0
}

// nameOf returns how a warning names row: its symbol, or (no symbol).
func nameOf(row moverRow) Ident {
	if row.Symbol != nil {
		return *row.Symbol
	}
	return "(no symbol)"
}

// moverRowOf returns m as a row.
func (c *call) moverRowOf(m schwab.Mover, full bool) moverRow {
	ps := m.Problems
	r := moverRow{
		Symbol: c.safeSymbol(m.Symbol), Description: c.freeText(m.Description),
		Last: readPrice(ps, "lastPrice", m.LastPrice), Change: readPrice(ps, "netChange", m.NetChange),
		Volume: readQty(ps, "volume", m.Volume), Trades: readQty(ps, "trades", m.Trades),
		SharePct: readNum(ps, "marketShare", m.MarketShare),
	}
	if !unread(ps, "netPercentChange", m.NetPercentChange) {
		// In percent, rounded to a millionth, which Schwab's 4 places, or
		// its streamer's 8, keep whole.
		r.ChangePct = NumValue(math.Round(m.NetPercentChange*100*1e6) / 1e6)
	}
	if m.LastPrice == 0 {
		r.Last = lookup.Price{}
	}
	if occ, ok := schwab.ParseOCC(m.Symbol); ok {
		// Even when the symbol is withheld: a strike is a price, which
		// holds no account number, as get_option_chain shows it.
		r.Option = &moverOption{
			Root: c.safeRoot(occ.Root), PutCall: identPtr(occ.PutCall),
			Strike: lookup.PriceOf(float64(occ.StrikeThousandths) / 1000), Expiration: datePtr(occ.Expiration),
		}
	}
	if full {
		r.Detail = &moverDetail{Problems: []problem{}}
		for _, p := range ps {
			r.Detail.Problems = append(r.Detail.Problems, problem{Path: Ident(p.Path), What: c.mask.free(p.What)})
		}
	}
	return r
}

// moverRank returns the figure of m, whose row is row, that sort ranks
// by: its volume or trades, or its change in percent; and whether it has
// one.
func moverRank(sort string, m schwab.Mover, row moverRow) (float64, bool) {
	switch schwab.MoverSort(sort) {
	case schwab.MoversByTrades:
		return m.Trades, !unread(m.Problems, "trades", m.Trades)
	case schwab.MoversByPercentUp, schwab.MoversByPercentDown:
		return row.ChangePct.Value()
	}
	return m.Volume, !unread(m.Problems, "volume", m.Volume)
}

// compareMovers orders x, of figure a, before y, of figure b, as sort
// ranks them: by volume or trades, largest first; by change in percent,
// largest first for PERCENT_CHANGE_UP and smallest first for
// PERCENT_CHANGE_DOWN. A row without the figure comes last.
func compareMovers(sort string, a float64, okA bool, b float64, okB bool) int {
	switch {
	case !okA || !okB:
		return cmp.Compare(boolRank(okA), boolRank(okB))
	case schwab.MoverSort(sort) == schwab.MoversByPercentDown:
		return cmp.Compare(a, b)
	}
	return cmp.Compare(b, a)
}

// boolRank ranks a row with a figure, 0, before one without, 1.
func boolRank(ok bool) int {
	if ok {
		return 0
	}
	return 1
}
