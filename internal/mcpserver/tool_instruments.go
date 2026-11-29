package mcpserver

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/dterei/schwab-mcp/internal/lookup"
	"github.com/dterei/schwab-mcp/internal/mask"
	"github.com/dterei/schwab-mcp/internal/schwab"
)

// search_instruments finds instruments in Schwab's reference data in one
// of three ways. By symbols, as get_quotes pages: each page asks Schwab
// once for as many of the symbols as a page shows, in the order asked, and
// the next asks again from the first not shown. By a pattern, a regular
// expression or a word: each page asks Schwab again for every match,
// sorts them by symbol and a digest of what the row shows, and goes on
// after the last row sent, so that no row is skipped or repeated while
// Schwab's matches stay the same. By a CUSIP: one request, one page.
//
// What the user asked never reaches Schwab, the answer or a log unless it
// cannot hold an account number: symbols pass get_quotes' checks; a
// pattern may hold no run of 8 or more digits, in a row or in groups, nor
// a number the server knows; and a CUSIP, whose 9 characters are often all
// digits, must have a CUSIP's check digit and hold no number the server
// knows, from Schwab and the store, which it reads first, even on a
// session's first call. A CUSIP is never echoed: a row shows Schwab's, and
// a row's symbol or CUSIP that could hold an account number is null.

// The bounds of search_instruments.
const (
	// instrumentPatternMax is the longest pattern it takes.
	instrumentPatternMax = 64
	// instrumentQueryMax is the longest query: 50 symbols of 32
	// characters, with commas and spaces between.
	instrumentQueryMax = 1700
	// instrumentPageMax and instrumentPageDefault are the most rows of a
	// page, and the default: a row without fundamentals is about 130
	// bytes, so a page of 20,000 bytes holds about 150.
	instrumentPageMax     = 100
	instrumentPageDefault = 50
	// instrumentFundsPage and instrumentFundsFull are the most symbols a
	// page asks Schwab for with fundamentals, in compact and in full
	// detail: a compact row with them is about 600 bytes, and a full one
	// about 1,300.
	instrumentFundsPage = 25
	instrumentFundsFull = 12
	// instrumentMany is the count of matches beyond which the first page
	// warns narrow_search.
	instrumentMany = 200
)

// The ways search_instruments searches, as by names them.
const (
	bySymbol            = "symbol"
	bySymbolRegex       = "symbol_regex"
	byDescription       = "description"
	byDescriptionRegex  = "description_regex"
	bySymbolOrDescRegex = "symbol_or_description"
	byCUSIP             = "cusip"
)

// instrumentSearches are Schwab's searches of a pattern, by by.
var instrumentSearches = map[string]schwab.InstrumentSearch{
	bySymbolRegex:       schwab.SearchSymbolRegex,
	byDescription:       schwab.SearchDescription,
	byDescriptionRegex:  schwab.SearchDescriptionRegex,
	bySymbolOrDescRegex: schwab.SearchSymbolOrDescription,
}

// searchInstrumentsDef is search_instruments' definition.
var searchInstrumentsDef = toolDef{
	name:  "search_instruments",
	title: "Schwab instrument search",
	description: "Finds instruments in Schwab's reference data: name, asset type (EQUITY, ETF, INDEX, MUTUAL_FUND, OPTION, " +
		"FUTURE, FOREX), exchange and CUSIP. by symbol, the default: up to 50 exact symbols, comma-separated; fundamentals " +
		"adds P/E, EPS, dividends and their dates, market cap, shares, beta, 52-week range and volumes. by symbol_regex, " +
		"description_regex or symbol_or_description: a regular expression over the whole symbol or name; description: " +
		"one word of the name; cusip: a CUSIP. Paged: pass next_cursor back as cursor.",
	slot: true,
	args: map[string]argRule{
		"query": {
			desc: "What to find, as by says: symbols, comma-separated, in any case (AAPL,$SPX,/ES), a future by its root " +
				"alone, not its month; a regular expression of at most 64 characters, 4 or more for symbol_regex " +
				"(AAPL.*); one word (apple); or a CUSIP of 9 characters (037833100). Never an account number.",
			minLen: new(1), maxLen: new(instrumentQueryMax),
		},
		"by": {
			desc: "symbol (the default), symbol_regex, description, description_regex, symbol_or_description or cusip.",
			enum: []string{bySymbol, bySymbolRegex, byDescription, byDescriptionRegex, bySymbolOrDescRegex, byCUSIP},
		},
		"fundamentals": {desc: "With by symbol only: adds each instrument's fundamentals, as Schwab has them for a stock or " +
			"a fund."},
		"asset_types": {
			desc:     "With a pattern or a word only: keeps the instruments of these asset types, such as EQUITY or ETF.",
			maxItems: new(10), itemPattern: codePattern,
		},
		"detail": {desc: "compact (the default) or full, which adds each row's problems and, with fundamentals, the " +
			"ratios, margins, returns, debt, book value and the year's average volume."},
		"limit": {
			desc: "The most rows of a page, 1 to 100; 50 when left out, and by symbol with fundamentals at most 25, or 12 " +
				"with detail full. A page also stops at about 20,000 bytes.",
			min: new(1.0), max: new(float64(instrumentPageMax)),
		},
	},
}

// searchInstrumentsIn is search_instruments' arguments.
type searchInstrumentsIn struct {
	Query        string   `json:"query"`
	By           string   `json:"by,omitempty"`
	Fundamentals bool     `json:"fundamentals,omitempty"`
	AssetTypes   []string `json:"asset_types,omitempty"`
	Detail       string   `json:"detail,omitempty"`
	Limit        int      `json:"limit,omitempty"`
	Cursor       string   `json:"cursor,omitempty"`
}

// searchInstrumentsOut is search_instruments' answer.
type searchInstrumentsOut struct {
	envelope
	page
	By           Ident `json:"by"` // how it searched, after the default
	Fundamentals bool  `json:"fundamentals"`
	// Total is how many instruments the search found, over every page,
	// after asset_types; null by symbol, whose pages each ask Schwab for
	// their own symbols.
	Total       *int            `json:"total"`
	Instruments []instrumentRow `json:"instruments"`
	// Invalid are this page's symbols, by symbol, that no instrument
	// answers, as asked, upper-cased; [] otherwise.
	Invalid []Ident `json:"invalid"`
}

// An instrumentRow is one instrument.
type instrumentRow struct {
	// Symbol is as Schwab names it; null for one that could hold an
	// account number.
	Symbol *Ident `json:"symbol"`
	// Asked is the symbol asked, when Schwab answered under another, as it
	// answers a future's root, /ES, with a contract, /ESZ26:XCME; null
	// otherwise.
	Asked       *Ident    `json:"asked"`
	AssetType   *Ident    `json:"asset_type"` // EQUITY, ETF, INDEX, MUTUAL_FUND, OPTION, FUTURE, FOREX, ...
	Description *FreeText `json:"description"`
	Exchange    *FreeText `json:"exchange"` // a name, such as NASDAQ or NYSE Arca
	// CUSIP is Schwab's; null for none, and for one that could hold an
	// account number the server knows.
	CUSIP *Ident `json:"cusip"`
	// Fundamentals are a stock's or a fund's, with fundamentals; null
	// without them, or when Schwab sent none, as for an index.
	Fundamentals *instrumentFunds  `json:"fundamentals"`
	Detail       *instrumentDetail `json:"detail,omitempty"`
}

// instrumentDetail is what detail full adds to a row.
type instrumentDetail struct {
	Problems []problem `json:"problems"`
}

// instrumentFunds are an instrument's fundamentals, as of a recent close,
// not live. Percentages are in percent. Schwab sends 0 for a figure it has
// none of, which is null, but for a stock without dividends, whose
// dividend figures are 0.
type instrumentFunds struct {
	High52Weeks lookup.Price `json:"high_52_weeks"`
	Low52Weeks  lookup.Price `json:"low_52_weeks"`
	PERatio     Num          `json:"pe_ratio"` // on eps_ttm
	EPS         Num          `json:"eps"`      // the last fiscal year's
	EPSTTM      Num          `json:"eps_ttm"`  // the trailing twelve months'
	DivYield    Num          `json:"div_yield"`
	// DivAmount is the last payment times the payments a year, per share;
	// DivPayAmount one payment; DivFreq the payments a year, null for none.
	DivAmount      lookup.Price `json:"div_amount"`
	DivPayAmount   lookup.Price `json:"div_pay_amount"`
	DivFreq        *int         `json:"div_freq"`
	DivExDate      *Date        `json:"div_ex_date"`
	DivPayDate     *Date        `json:"div_pay_date"`
	NextDivExDate  *Date        `json:"next_div_ex_date"`  // Schwab's estimate
	NextDivPayDate *Date        `json:"next_div_pay_date"` // Schwab's estimate
	// DeclarationDate need not be div_ex_date's.
	DeclarationDate   *Date      `json:"declaration_date"`
	MarketCap         Num        `json:"market_cap"` // dollars; a fund's is its assets
	SharesOutstanding lookup.Qty `json:"shares_outstanding"`
	Beta              Num        `json:"beta"`
	AvgVolume10Days   lookup.Qty `json:"avg_volume_10_days"`
	AvgVolume3Months  lookup.Qty `json:"avg_volume_3_months"`
	// Detail is what detail full adds.
	Detail *instrumentFundsDetail `json:"detail,omitempty"`
}

// instrumentFundsDetail are the fundamentals that detail full adds: P/B,
// P/S and P/CF are at an older price, with the last statement.
type instrumentFundsDetail struct {
	PEGRatio           Num          `json:"peg_ratio"`
	PBRatio            Num          `json:"pb_ratio"`
	PSRatio            Num          `json:"ps_ratio"`
	PCFRatio           Num          `json:"pcf_ratio"`
	GrossMarginTTM     Num          `json:"gross_margin_ttm"`
	GrossMarginMRQ     Num          `json:"gross_margin_mrq"`
	NetMarginTTM       Num          `json:"net_margin_ttm"`
	NetMarginMRQ       Num          `json:"net_margin_mrq"`
	OperatingMarginTTM Num          `json:"operating_margin_ttm"`
	OperatingMarginMRQ Num          `json:"operating_margin_mrq"`
	ReturnOnEquity     Num          `json:"return_on_equity"`
	ReturnOnAssets     Num          `json:"return_on_assets"`
	ReturnOnInvestment Num          `json:"return_on_investment"`
	QuickRatio         Num          `json:"quick_ratio"`
	CurrentRatio       Num          `json:"current_ratio"`
	TotalDebtToCapital Num          `json:"total_debt_to_capital"`
	LTDebtToEquity     Num          `json:"lt_debt_to_equity"`
	TotalDebtToEquity  Num          `json:"total_debt_to_equity"`
	EPSChangeTTM       Num          `json:"eps_change_ttm"`
	RevenueChangeYear  Num          `json:"revenue_change_year"`
	RevenueChangeTTM   Num          `json:"revenue_change_ttm"`
	BookValue          lookup.Price `json:"book_value"` // per share
	// AvgVolume1Year is Schwab's avg1DayVolume, which has equalled a
	// quote's average volume over a year.
	AvgVolume1Year lookup.Qty `json:"avg_volume_1_year"`
}

// instrumentArgs are search_instruments' canonical arguments, whose digest
// a cursor holds: the symbols or the pattern as checked, and never a
// CUSIP, which no cursor follows.
type instrumentArgs struct {
	By           string   `json:"by"`
	Symbols      []string `json:"symbols,omitempty"`
	Pattern      string   `json:"pattern,omitempty"`
	AssetTypes   []string `json:"asset_types,omitempty"`
	Fundamentals bool     `json:"fundamentals"`
	Detail       string   `json:"detail"`
}

// instrumentKey is where a page of a search by a pattern ended: the last
// row's symbol as shown, "" for null, and the digest of what it shows.
type instrumentKey struct {
	Symbol string `json:"s"`
	Digest string `json:"d"`
}

// searchInstruments answers search_instruments.
func searchInstruments(ctx context.Context, c *call, in searchInstrumentsIn) (searchInstrumentsOut, error) {
	by := cmp.Or(in.By, bySymbol)
	switch {
	case in.Fundamentals && by != bySymbol:
		return searchInstrumentsOut{}, c.failf(codeBadArgument, "fundamentals takes by symbol: ask for the fundamentals of "+
			"the symbols that a search found.")
	case len(in.AssetTypes) > 0 && (by == bySymbol || by == byCUSIP):
		return searchInstrumentsOut{}, c.failf(codeBadArgument, "asset_types narrows a search by a pattern or a word, not "+
			"by %s.", Ident(by))
	}
	out := searchInstrumentsOut{
		envelope: envelope{Source: sourceSchwab}, page: page{Complete: true}, By: Ident(by), Fundamentals: in.Fundamentals,
		Instruments: []instrumentRow{}, Invalid: []Ident{},
	}
	full := in.Detail == "full"
	var err error
	switch by {
	case bySymbol:
		err = c.instrumentsBySymbol(ctx, in, full, &out)
	case byCUSIP:
		err = c.instrumentByCUSIP(ctx, in, full, &out)
	default:
		err = c.instrumentsByPattern(ctx, in, by, full, &out)
	}
	if err != nil {
		return searchInstrumentsOut{}, err
	}
	return out, nil
}

// An instrumentEntry is one row of a page, or one asked symbol that no
// instrument answers, with the row's problems and size.
type instrumentEntry struct {
	row      *instrumentRow
	invalid  Ident
	problems []schwab.Problem
	size     int
}

// instrumentsBySymbol answers a search by symbols, as get_quotes pages.
func (c *call) instrumentsBySymbol(ctx context.Context, in searchInstrumentsIn, full bool, out *searchInstrumentsOut) error {
	symbols, err := c.symbolsOf(ctx, strings.Split(in.Query, ","), "query", schwab.MaxInstrumentSymbols, true)
	if err != nil {
		return err
	}
	args := instrumentArgs{By: bySymbol, Symbols: symbols, Fundamentals: in.Fundamentals, Detail: cmp.Or(in.Detail, "compact")}
	from := 0
	if in.Cursor != "" {
		var k quoteKey
		if err := c.readCursor(in.Cursor, args, &k); err != nil {
			return err
		}
		if k.Next <= 0 || k.Next >= len(symbols) {
			return c.badCursor()
		}
		from = k.Next
	}
	limit := cmp.Or(in.Limit, instrumentPageDefault)
	if in.Fundamentals {
		limit = min(limit, instrumentFundsPage)
		if full {
			limit = min(limit, instrumentFundsFull)
		}
	}
	asked := symbols[from:min(len(symbols), from+limit)]
	a, err := ask(ctx, c, func(cl *schwab.Client) (schwab.InstrumentAnswer, error) {
		if in.Fundamentals {
			return cl.InstrumentFundamentals(ctx, asked...)
		}
		return cl.InstrumentsBySymbol(ctx, asked...)
	})
	if err != nil {
		return instrumentError(c, err)
	}
	if err := c.learnNumbers(ctx, a); err != nil {
		return err
	}
	entries := make([]instrumentEntry, len(asked))
	for i, s := range asked {
		m, ok := instrumentFor(a, s)
		if !ok {
			entries[i] = instrumentEntry{invalid: Ident(s), size: len(s) + 3}
			continue
		}
		row := c.instrumentRowOf(m, full)
		if m.Symbol != "" && !strings.EqualFold(m.Symbol, s) {
			row.Asked = new(Ident(s))
		}
		if entries[i], err = entryOf(row, m.Problems); err != nil {
			return err
		}
	}
	// The warnings name only the page's rows: those of every asked symbol,
	// the most they can be, measure the page, and then those of the rows it
	// holds are its own.
	base := len(c.warnings)
	c.warnInstruments(a, entries)
	n, err := c.instrumentPage(out, entries, len(entries))
	if err != nil {
		return err
	}
	c.warnings = c.warnings[:base]
	c.warnInstruments(a, entries[:n])
	for _, e := range entries[:n] {
		if e.row != nil {
			out.Instruments = append(out.Instruments, *e.row)
		} else {
			out.Invalid = append(out.Invalid, e.invalid)
		}
	}
	if next := from + n; next < len(symbols) {
		if out.NextCursor, err = c.newCursor(args, quoteKey{Next: next}); err != nil {
			return err
		}
	}
	return nil
}

// instrumentFor returns the instrument of a, Schwab's answer, that symbol
// asked for: the one of that symbol, in any case, or else, for a future's
// root, such as /ES, its contract, /ESZ26:XCME, as Schwab answers a root;
// and whether there is one.
func instrumentFor(a schwab.InstrumentAnswer, symbol string) (schwab.MarketInstrument, bool) {
	for _, m := range a.Instruments {
		if strings.EqualFold(m.Symbol, symbol) {
			return m, true
		}
	}
	if !strings.HasPrefix(symbol, "/") {
		return schwab.MarketInstrument{}, false
	}
	for _, m := range a.Instruments {
		rest, ok := strings.CutPrefix(asciiUpper(m.Symbol), symbol)
		if ok && m.AssetType == schwab.AssetFuture && futureContract.MatchString(rest) {
			return m, true
		}
	}
	return schwab.MarketInstrument{}, false
}

// futureContract is what follows a future's root in its contract's
// symbol: the month's code, the year's two digits, and the exchange after
// a colon, or none.
var futureContract = regexp.MustCompile(`^[FGHJKMNQUVXZ][0-9]{2}(?::[A-Z]+)?$`)

// entryOf returns row, with the problems ps of its instrument, as an
// entry of a page, measured.
func entryOf(row instrumentRow, ps []schwab.Problem) (instrumentEntry, error) {
	b, err := encode(row)
	if err != nil {
		return instrumentEntry{}, err
	}
	return instrumentEntry{row: &row, problems: ps, size: len(b)}, nil
}

// instrumentPage returns how many of entries a page of out holds, at most
// limit: as many as fit its bytes, with the warnings so far.
func (c *call) instrumentPage(out *searchInstrumentsOut, entries []instrumentEntry, limit int) (int, error) {
	out.AsOf, out.Warnings = instantOf(c.now), slices.Clone(c.warnings)
	fixed, err := encode(out)
	if err != nil {
		return 0, err
	}
	sizes := make([]int, len(entries))
	for i, e := range entries {
		sizes[i] = e.size
	}
	return c.pageRows(len(fixed), sizes, limit), nil
}

// instrumentsByPattern answers a search by a pattern or a word: every
// match, asked of Schwab on each page, sorted, the page's from after the
// cursor's row.
func (c *call) instrumentsByPattern(ctx context.Context, in searchInstrumentsIn, by string, full bool, out *searchInstrumentsOut) error {
	pattern, err := c.patternOf(ctx, in.Query, by)
	if err != nil {
		return err
	}
	var types []string
	for _, t := range in.AssetTypes {
		if t = asciiUpper(t); !slices.Contains(types, t) {
			types = append(types, t)
		}
	}
	slices.Sort(types)
	args := instrumentArgs{By: by, Pattern: pattern, AssetTypes: types, Detail: cmp.Or(in.Detail, "compact")}
	var after *instrumentKey
	if in.Cursor != "" {
		after = &instrumentKey{}
		if err := c.readCursor(in.Cursor, args, after); err != nil {
			return err
		}
	}
	a, err := ask(ctx, c, func(cl *schwab.Client) (schwab.InstrumentAnswer, error) {
		return cl.SearchInstruments(ctx, instrumentSearches[by], pattern)
	})
	if err != nil {
		return instrumentError(c, err)
	}
	if err := c.learnNumbers(ctx, a); err != nil {
		return err
	}
	type sorted struct {
		key   instrumentKey
		entry instrumentEntry
	}
	var rows []sorted
	seen := map[instrumentKey]bool{}
	for _, m := range a.Instruments {
		if err := ctx.Err(); err != nil {
			return err
		}
		if isZeroInstrument(m) || len(types) > 0 && !slices.Contains(types, asciiUpper(string(m.AssetType))) {
			continue
		}
		row := c.instrumentRowOf(m, full)
		key, err := rowKey(row)
		if err != nil {
			return err
		}
		if seen[key] {
			continue // the same row, as the answer shows it, sent twice
		}
		seen[key] = true
		e, err := entryOf(row, m.Problems)
		if err != nil {
			return err
		}
		rows = append(rows, sorted{key: key, entry: e})
	}
	slices.SortFunc(rows, func(x, y sorted) int {
		return cmp.Or(cmp.Compare(x.key.Symbol, y.key.Symbol), cmp.Compare(x.key.Digest, y.key.Digest))
	})
	out.Total = new(len(rows))
	if after != nil {
		rows = slices.DeleteFunc(rows, func(r sorted) bool {
			return cmp.Or(cmp.Compare(r.key.Symbol, after.Symbol), cmp.Compare(r.key.Digest, after.Digest)) <= 0
		})
	} else {
		if len(rows) == 0 {
			c.warnNoInstruments(by, len(types) > 0)
		}
		if *out.Total > instrumentMany {
			c.warn("narrow_search", "Schwab found %d instruments; a narrower pattern, or asset_types, finds fewer in fewer pages.", *out.Total)
		}
	}
	entries := make([]instrumentEntry, len(rows))
	for i, r := range rows {
		entries[i] = r.entry
	}
	base := len(c.warnings)
	c.warnInstruments(a, entries)
	n, err := c.instrumentPage(out, entries, cmp.Or(in.Limit, instrumentPageDefault))
	if err != nil {
		return err
	}
	c.warnings = c.warnings[:base]
	c.warnInstruments(a, entries[:n])
	for _, e := range entries[:n] {
		out.Instruments = append(out.Instruments, *e.row)
	}
	if n < len(rows) {
		if out.NextCursor, err = c.newCursor(args, rows[n-1].key); err != nil {
			return err
		}
	}
	return nil
}

// rowKey returns row's place in the order of a search by a pattern: its
// symbol as shown, and the first 16 hex digits of the SHA-256 of what it
// shows of the instrument, which is no secret.
func rowKey(row instrumentRow) (instrumentKey, error) {
	b, err := encode(struct {
		Symbol      *Ident    `json:"s"`
		AssetType   *Ident    `json:"t"`
		Description *FreeText `json:"n"`
		Exchange    *FreeText `json:"e"`
		CUSIP       *Ident    `json:"c"`
	}{row.Symbol, row.AssetType, row.Description, row.Exchange, row.CUSIP})
	if err != nil {
		return instrumentKey{}, err
	}
	sum := sha256.Sum256(b)
	k := instrumentKey{Digest: hex.EncodeToString(sum[:8])}
	if row.Symbol != nil {
		k.Symbol = string(*row.Symbol)
	}
	return k, nil
}

// isZeroInstrument reports whether m holds nothing of an instrument, as one
// that Schwab sent as null or as no object.
func isZeroInstrument(m schwab.MarketInstrument) bool {
	return m.Symbol == "" && m.AssetType == "" && m.Description == "" && m.Exchange == "" && m.CUSIP == "" && m.Fundamental == nil
}

// patternChars are what a pattern may hold: printable ASCII.
var patternChars = regexp.MustCompile(`^[ -~]+$`)

// patternOf returns q, a pattern or a word of a search by by, trimmed, or
// the error of what search_instruments does not take: one empty, longer
// than 64 characters or not printable ASCII; one shorter than Schwab's
// floor for symbol_regex; and one that could hold an account number, digits
// in a run of 8 or more or in groups, as mask.Text reads them, or a number
// the server knows from Schwab or the store, which it reads first when the
// pattern holds digits enough. The error never quotes it.
func (c *call) patternOf(ctx context.Context, q, by string) (string, error) {
	p := strings.TrimSpace(q)
	switch {
	case p == "" || len(p) > instrumentPatternMax || !patternChars.MatchString(p):
		return "", c.failf(codeBadArgument, "query, by %s, takes 1 to %d characters of printable ASCII.", Ident(by), instrumentPatternMax)
	case by == bySymbolRegex && len(p) < schwab.MinSymbolRegex:
		return "", c.failf(codeBadArgument, "query, by symbol_regex, takes %d characters or more, as Schwab does; AAPL.* "+
			"finds AAPL and every symbol that starts with it, mostly structured notes; get_option_chain lists options.",
			schwab.MinSymbolRegex)
	case mask.Text(p) != p:
		return "", c.failf(codeBadArgument, "query holds 8 or more digits, in a row or in groups, as an account number does.")
	}
	if err := c.refuseKnown(ctx, p); err != nil {
		return "", err
	}
	return p, nil
}

// refuseKnown returns the error for s, an argument, when it holds a number
// that the server knows: where mask.Known masks one, its digits whole or in
// groups that mask.Text would join, or anywhere in a run of digits; reading
// the numbers of Schwab and the store first when s holds digits enough for
// one, in a run or in groups.
func (c *call) refuseKnown(ctx context.Context, s string) error {
	if !hasDigits(s, knownDigits) {
		return nil
	}
	if _, err := c.accounts.learn(ctx, c); err != nil {
		return err
	}
	if c.mask.known.Contains(s) || c.holdsKnown(s) {
		return c.failf(codeBadArgument, "query holds an account number.")
	}
	return nil
}

// knownDigits is the fewest digits of a number that mask.Known holds.
const knownDigits = 6

// hasDigits reports whether s holds n or more digits, in a run or not.
func hasDigits(s string, n int) bool {
	for i := 0; i < len(s) && n > 0; i++ {
		if s[i] >= '0' && s[i] <= '9' {
			n--
		}
	}
	return n <= 0
}

// holdsKnown reports whether s holds a number that the server knows
// anywhere in a run of digits, even within a longer run, where mask.Known
// would not mask it: a CUSIP of 9 digits can hold an account number of 8
// and its check digit.
func (c *call) holdsKnown(s string) bool {
	for i := 0; i < len(s); {
		j := i
		for j < len(s) && s[j] >= '0' && s[j] <= '9' {
			j++
		}
		for from := i; from+knownDigits <= j; from++ {
			for to := from + knownDigits; to <= j; to++ {
				if c.mask.known.HasNumber(json.Number(s[from:to])) {
					return true
				}
			}
		}
		i = max(j, i+1)
	}
	return false
}

// cusipValues are the values of a CUSIP's characters for its check digit.
const cusipValues = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ*@#"

// isCUSIP reports whether s, upper-case, is a CUSIP: 9 digits and
// letters, the last its check digit.
func isCUSIP(s string) bool {
	if len(s) != 9 {
		return false
	}
	sum := 0
	for i := range 8 {
		v := strings.IndexByte(cusipValues[:36], s[i])
		if v < 0 {
			return false
		}
		if i%2 == 1 {
			v *= 2
		}
		sum += v/10 + v%10
	}
	return s[8] == byte('0'+(10-sum%10)%10)
}

// instrumentByCUSIP answers a search by CUSIP: one request, one page. The
// CUSIP is checked against the numbers the server knows, read first, and
// never echoed.
func (c *call) instrumentByCUSIP(ctx context.Context, in searchInstrumentsIn, full bool, out *searchInstrumentsOut) error {
	cusip := asciiUpper(strings.TrimSpace(in.Query))
	switch {
	case in.Cursor != "":
		return c.badCursor()
	case !isCUSIP(cusip):
		return c.failf(codeBadArgument, "query, by cusip, takes a CUSIP: 9 digits and capital letters, the last its check digit.")
	}
	if _, err := c.accounts.learn(ctx, c); err != nil {
		return err
	}
	if c.holdsKnown(cusip) {
		return c.failf(codeBadArgument, "query holds an account number.")
	}
	a, err := ask(ctx, c, func(cl *schwab.Client) (schwab.InstrumentAnswer, error) { return cl.InstrumentByCUSIP(ctx, cusip) })
	if err != nil {
		return instrumentError(c, err)
	}
	var entries []instrumentEntry
	for _, m := range a.Instruments {
		if isZeroInstrument(m) {
			continue
		}
		e, err := entryOf(c.instrumentRowOf(m, full), m.Problems)
		if err != nil {
			return err
		}
		entries = append(entries, e)
	}
	out.Total = new(len(entries))
	if len(entries) == 0 {
		c.warnNoInstruments(byCUSIP, false)
	}
	c.warnInstruments(a, entries)
	for _, e := range entries {
		out.Instruments = append(out.Instruments, *e.row)
	}
	return nil
}

// learnNumbers reads the numbers of Schwab and the store before a's
// symbols and CUSIPs are checked, when it has an instrument, so that the
// check holds on a session's first call.
func (c *call) learnNumbers(ctx context.Context, a schwab.InstrumentAnswer) error {
	if len(a.Instruments) == 0 {
		return nil
	}
	_, err := c.accounts.learn(ctx, c)
	return err
}

// instrumentError returns err, the failure of a search of instruments, as
// the tool's error: market_data_not_enabled as marketError says; Schwab's
// 400, its refusal of a pattern, as bad_argument with its words; and an
// answer too big for Schwab's gateway as too_big.
func instrumentError(c *call, err error) error {
	err = marketError(c, err)
	if errors.Is(err, schwab.ErrResponseTooBig) {
		return c.failf(codeTooBig, "Schwab found too many instruments to send; narrow the pattern, or use asset_types.")
	}
	for e := err; e != nil; e = errors.Unwrap(e) {
		se, ok := e.(*schwab.Error) //nolint:errorlint // single wraps only, as marketError
		if !ok {
			continue
		}
		if se.Status != http.StatusBadRequest {
			return err
		}
		te := &toolErr{code: codeBadArgument, detail: c.s.mask.schwabDetail(se)}
		te.msg = c.mask.compose("Schwab refused the search: a pattern it cannot read, or one too short, as its words " +
			"say; symbol_regex takes 4 characters or more.")
		return te
	}
	return err
}

// instrumentRowOf returns m as a row.
func (c *call) instrumentRowOf(m schwab.MarketInstrument, full bool) instrumentRow {
	row := instrumentRow{
		Symbol: c.safeInstrumentSymbol(m.Symbol), AssetType: codeWord(nil, string(m.AssetType)),
		Description: c.freeText(m.Description), Exchange: c.freeText(strings.TrimSpace(m.Exchange)),
		CUSIP: c.safeCUSIP(strings.TrimSpace(m.CUSIP)),
	}
	if f := m.Fundamental; f != nil {
		row.Fundamentals = instrumentFundsOf(f, m.Problems, full)
	}
	if full {
		row.Detail = &instrumentDetail{Problems: []problem{}}
		for _, p := range m.Problems {
			row.Detail.Problems = append(row.Detail.Problems, problem{Path: Ident(p.Path), What: c.mask.free(p.What)})
		}
	}
	return row
}

// instrumentSymbolChars are what an instrument's symbol may hold: a
// quote's symbol's characters, and the colon before a future contract's
// exchange, as in /ESZ26:XCME.
var instrumentSymbolChars = regexp.MustCompile(`^[A-Z0-9 $/._:-]+$`)

// safeInstrumentSymbol returns s, a symbol that Schwab sent, as safeSymbol
// does, a future contract's exchange allowed.
func (c *call) safeInstrumentSymbol(s string) *Ident {
	if s == "" || len(s) > quoteSymbolMax || !instrumentSymbolChars.MatchString(s) || mayHoldNumber(s) || c.mask.known.Contains(s) {
		return nil
	}
	return new(Ident(s))
}

// cusipChars are what a CUSIP that Schwab sends may hold: a CUSIP's
// characters, and the dots of Schwab's form for an option.
var cusipChars = regexp.MustCompile(`^[0-9A-Z.*@#]{1,16}$`)

// safeCUSIP returns s, a CUSIP that Schwab sent, as an Ident, or nil for
// "", for one of other characters, and for one that holds a number the
// server knows anywhere in a run of its digits. A CUSIP is often all
// digits, which no mask reads.
func (c *call) safeCUSIP(s string) *Ident {
	if !cusipChars.MatchString(s) || c.holdsKnown(s) {
		return nil
	}
	return new(Ident(s))
}

// instrumentFundsOf returns f, the fundamental block of an instrument with
// the problems ps, as its row's fundamentals.
func instrumentFundsOf(f *schwab.InstrumentFundamental, ps []schwab.Problem, full bool) *instrumentFunds {
	const at = "fundamental."
	// nonZero is a figure that is none when 0, and price and qty such
	// prices and quantities; each is none when it could not be read.
	nonZero := func(key string, v float64) Num {
		if unread(ps, at+key, v) {
			return Num{}
		}
		return NumNonZero(v)
	}
	price := func(key string, v float64) lookup.Price {
		if v == 0 || unread(ps, at+key, v) {
			return lookup.Price{}
		}
		return lookup.PriceOf(v)
	}
	qty := func(key string, v float64) lookup.Qty {
		if v == 0 || unread(ps, at+key, v) {
			return lookup.Qty{}
		}
		return lookup.QtyOf(v)
	}
	r := &instrumentFunds{
		High52Weeks: price("high52", f.High52), Low52Weeks: price("low52", f.Low52),
		PERatio: nonZero("peRatio", f.PERatio), EPS: nonZero("eps", f.EPS), EPSTTM: nonZero("epsTTM", f.EPSTTM),
		DivYield:     readNum(ps, at+"dividendYield", f.DividendYield),
		DivAmount:    readPrice(ps, at+"dividendAmount", f.DividendAmount),
		DivPayAmount: readPrice(ps, at+"dividendPayAmount", f.DividendPayAmount),
		DivExDate:    datePtr(f.DividendDate), DivPayDate: datePtr(f.DividendPayDate),
		NextDivExDate: datePtr(f.NextDividendDate), NextDivPayDate: datePtr(f.NextDividendPayDate),
		DeclarationDate: datePtr(f.DeclarationDate), MarketCap: nonZero("marketCap", f.MarketCap),
		SharesOutstanding: qty("sharesOutstanding", f.SharesOutstanding), Beta: nonZero("beta", f.Beta),
		AvgVolume10Days: qty("avg10DaysVolume", f.Avg10DaysVolume), AvgVolume3Months: qty("avg3MonthVolume", f.Avg3MonthVolume),
	}
	if f.DividendFreq != 0 {
		r.DivFreq = new(f.DividendFreq)
	}
	if !full {
		return r
	}
	r.Detail = &instrumentFundsDetail{
		PEGRatio: nonZero("pegRatio", f.PEGRatio), PBRatio: nonZero("pbRatio", f.PBRatio), PSRatio: nonZero("prRatio", f.PRRatio),
		PCFRatio: nonZero("pcfRatio", f.PCFRatio), GrossMarginTTM: nonZero("grossMarginTTM", f.GrossMarginTTM),
		GrossMarginMRQ: nonZero("grossMarginMRQ", f.GrossMarginMRQ), NetMarginTTM: nonZero("netProfitMarginTTM", f.NetProfitMarginTTM),
		NetMarginMRQ:       nonZero("netProfitMarginMRQ", f.NetProfitMarginMRQ),
		OperatingMarginTTM: nonZero("operatingMarginTTM", f.OperatingMarginTTM),
		OperatingMarginMRQ: nonZero("operatingMarginMRQ", f.OperatingMarginMRQ),
		ReturnOnEquity:     nonZero("returnOnEquity", f.ReturnOnEquity), ReturnOnAssets: nonZero("returnOnAssets", f.ReturnOnAssets),
		ReturnOnInvestment: nonZero("returnOnInvestment", f.ReturnOnInvestment), QuickRatio: nonZero("quickRatio", f.QuickRatio),
		CurrentRatio:       nonZero("currentRatio", f.CurrentRatio),
		TotalDebtToCapital: nonZero("totalDebtToCapital", f.TotalDebtToCapital),
		LTDebtToEquity:     nonZero("ltDebtToEquity", f.LTDebtToEquity), TotalDebtToEquity: nonZero("totalDebtToEquity", f.TotalDebtToEquity),
		EPSChangeTTM:      nonZero("epsChangePercentTTM", f.EPSChangePercentTTM),
		RevenueChangeYear: nonZero("revChangeYear", f.RevChangeYear), RevenueChangeTTM: nonZero("revChangeTTM", f.RevChangeTTM),
		BookValue: price("bookValuePerShare", f.BookValuePerShare), AvgVolume1Year: qty("avg1DayVolume", f.Avg1DayVolume),
	}
	return r
}

// fundTypes are the asset types of a fund, whose company figures are not
// a company's.
var fundTypes = []schwab.AssetType{schwab.AssetETF, schwab.AssetMutualFund, schwab.AssetCollectiveInvestment}

// answerProblems returns the problems of a, Schwab's answer, that no row
// shows: its own, and those of each element that is no instrument, as a
// null, which is no row.
func answerProblems(a schwab.InstrumentAnswer) [][]schwab.Problem {
	var out [][]schwab.Problem
	if len(a.Problems) > 0 {
		out = append(out, a.Problems)
	}
	for _, m := range a.Instruments {
		if isZeroInstrument(m) && len(m.Problems) > 0 {
			out = append(out, m.Problems)
		}
	}
	return out
}

// futureMonth is a future's contract named by its month, without its
// exchange, as quotes name it, /ESZ26: Schwab's search by symbol finds
// nothing of it, only of its root.
var futureMonth = regexp.MustCompile(`^/[A-Z0-9]+[FGHJKMNQUVXZ][0-9]{2}$`)

// warnInstruments adds the warnings of es, the entries of a page of a,
// Schwab's answer: the futures' contracts named by their month that it
// found nothing of, the funds whose fundamentals it shows, and the
// problems of the rows and those of the answer that no row shows.
func (c *call) warnInstruments(a schwab.InstrumentAnswer, es []instrumentEntry) {
	var funds, months []FreeText
	problems := answerProblems(a)
	for _, e := range es {
		if e.row == nil {
			if futureMonth.MatchString(string(e.invalid)) {
				months = append(months, c.mask.compose("%s", e.invalid))
			}
			continue
		}
		if r := e.row; r.Fundamentals != nil && r.AssetType != nil && slices.Contains(fundTypes, schwab.AssetType(*r.AssetType)) {
			name := c.mask.compose("a fund")
			if r.Symbol != nil {
				name = c.mask.compose("%s", *r.Symbol)
			}
			funds = append(funds, name)
		}
		if len(e.problems) > 0 {
			problems = append(problems, e.problems)
		}
	}
	if len(months) > 0 {
		c.warn("no_instruments", "Schwab finds no future's contract named by its month, as %s, though get_quotes takes "+
			"one: ask for its root, as /ES, which Schwab answers with the active contract.", c.mask.join(months, ", "))
	}
	c.warnFundFigures(funds)
	c.warnProblems(plural(len(problems), "instrument"), problems, "a figure that could not be read is null")
}

// warnFundFigures warns that the fundamentals of funds, the funds whose
// fundamentals a page of search_instruments or get_quotes shows, are a
// fund's.
func (c *call) warnFundFigures(funds []FreeText) {
	if len(funds) > 0 {
		c.warn("fund_figures", "The fundamentals of %s are a fund's: its P/E, EPS, margins and market cap are Schwab's "+
			"figures for the fund as a whole, not a company's.", c.mask.join(funds, ", "))
	}
}

// warnNoInstruments says why a search by by found nothing; filtered says
// that asset_types may have left out what it found.
func (c *call) warnNoInstruments(by string, filtered bool) {
	also := Ident("")
	if filtered {
		also = ", or none of the asset types asked"
	}
	switch by {
	case byCUSIP:
		c.warn("no_instruments", "Schwab knows no instrument of that CUSIP; it serves no bond's.")
	case byDescription:
		c.warn("no_instruments", "Schwab found no instrument with that word in its name%s: description takes one word, in "+
			"any case, as apple.", also)
	case byDescriptionRegex:
		c.warn("no_instruments", "Schwab found no instrument whose whole name matches the pattern%s: it matches in the "+
			"name's case, so .*Apple.* finds the names that hold Apple.", also)
	case bySymbolRegex:
		c.warn("no_instruments", "Schwab found no instrument whose whole symbol matches the pattern%s: AAPL finds AAPL "+
			"alone, AAPL.* every symbol that starts with it, and [$]SPX the index, whose $ a pattern writes in brackets, "+
			"since a $ alone is an anchor.", also)
	default:
		c.warn("no_instruments", "Schwab found no instrument whose whole symbol or name matches the pattern%s.", also)
	}
}
