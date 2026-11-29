package mcpserver

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/dterei/schwab-mcp/internal/lookup"
	"github.com/dterei/schwab-mcp/internal/mask"
	"github.com/dterei/schwab-mcp/internal/schwab"
)

// get_quotes reads Schwab's quotes of up to 500 symbols, in pages: each
// page asks Schwab once, for as many symbols from where it starts as a
// page can show, and shows those that fit its bytes; the next page asks
// again from the first symbol not shown, so each page is as of its own
// call. A symbol is upper-cased and checked before it is sent, so that
// every symbol an answer echoes is one that cannot hold an account number:
// none holds what mask.Text reads as one outside an OCC symbol's strike,
// and no strike holds a number the server knows from Schwab or the store.
// What Schwab sends is checked as the other market data tools check theirs:
// its symbol as an asked one, giving way to the symbol asked, an underlying
// and a future's root as an option root, its codes by their digits, and a
// CUSIP against the numbers the server knows, read first in full detail.

// registerMarket registers the tools of market data.
func (s *Server) registerMarket() {
	addTool(s, getQuotesDef, getQuotes)
	addTool(s, getPriceHistoryDef, getPriceHistory)
	addTool(s, getOptionChainDef, getOptionChain)
	addTool(s, getOptionExpirationsDef, getOptionExpirations)
	addTool(s, searchInstrumentsDef, searchInstruments)
	addTool(s, getMarketHoursDef, getMarketHours)
	addTool(s, getMoversDef, getMovers)
}

// quoteSymbolMax is the longest symbol that get_quotes takes: an OCC
// symbol is 21 characters, and a future's or a pair's far fewer.
const quoteSymbolMax = 32

// quotePageMax and quotePageFull are the most symbols that a page asks
// Schwab for, in compact and in full detail: about what a page of 20,000
// bytes holds, so that few quotes are fetched only to be left out. A
// compact row is about 360 bytes, an option's 540, and a full row 1.2 to
// 1.8 KB.
const (
	quotePageMax  = 50
	quotePageFull = 12
)

// getQuotesDef is get_quotes' definition.
var getQuotesDef = toolDef{
	name:  "get_quotes",
	title: "Schwab quotes",
	description: "Quotes of up to 500 symbols, in the order asked: last, change, bid, ask, the day's range, previous close, " +
		"volume and last trade time; for an option its strike, expiration, greeks, implied volatility and open interest. " +
		"Symbols: AAPL; $SPX for an index; an option's OCC symbol, its root padded to 6 (AAPL  261218C00200000); /ES or " +
		"/ESZ26 for a future; EUR/USD. Unknown symbols are listed in invalid. detail full adds sizes, times, the 52-week " +
		"range, sessions, fundamentals and reference data. Paged: pass next_cursor back as cursor.",
	slot: true,
	args: map[string]argRule{
		"symbols": {
			desc: "The symbols, 1 to 500, in any case; each is asked once, in the order given. A symbol has a letter, " +
				"and is letters, digits, spaces and $ / . _ - only; a future's, as search_instruments shows it with its " +
				"exchange (/ESZ26:XCME), is asked without it.",
			maxItems: new(schwab.MaxQuoteSymbols), itemMaxLen: new(quoteSymbolMax),
		},
		"detail": {desc: "compact (the default) or full, which adds sizes, times, the 52-week range, the regular and " +
			"extended sessions, fundamentals, reference data, an option's other figures and a future's contract."},
		"limit": {
			desc: "The most symbols of a page, 1 to 50; 50 when left out, 12 with detail full. A page also stops at about " +
				"20,000 bytes.",
			min: new(1.0), max: new(float64(quotePageMax)),
		},
	},
}

// getQuotesIn is get_quotes' arguments.
type getQuotesIn struct {
	Symbols []string `json:"symbols"`
	Detail  string   `json:"detail,omitempty"`
	Limit   int      `json:"limit,omitempty"`
	Cursor  string   `json:"cursor,omitempty"`
}

// getQuotesOut is get_quotes' answer.
type getQuotesOut struct {
	envelope
	page
	Quotes []quoteRow `json:"quotes"` // this page's symbols that Schwab quoted, in the order asked
	// Invalid are this page's symbols that Schwab did not quote, as asked,
	// upper-cased.
	Invalid []Ident `json:"invalid"`
}

// A quoteRow is one symbol's quote.
type quoteRow struct {
	Symbol Ident `json:"symbol"` // as Schwab names it, or as asked when Schwab's could hold an account number
	// Asked is the symbol asked, when Schwab answered under another, as it
	// answers a future's root under its contract; null otherwise.
	Asked       *Ident    `json:"asked"`
	AssetType   *Ident    `json:"asset_type"` // EQUITY (ETFs too), OPTION, INDEX, MUTUAL_FUND, FUTURE, FOREX, ...
	SubType     *Ident    `json:"sub_type"`   // COE, ETF, OEF, ...
	Description *FreeText `json:"description"`
	Delayed     bool      `json:"delayed"` // a delayed quote, not a real-time one
	Status      *Ident    `json:"status"`  // Normal, Closed, Halted, Unknown
	// Last is the last trade's price, at any hour, a mutual fund's net asset
	// value; null for none, as for a contract that has not traded. A stock's
	// last trade outside the regular session is warned of, extended_hours.
	Last lookup.Price `json:"last"`
	// Change is from the previous close, null without a trade: an option's
	// is its mark's, since its last trade can be weeks old, and null without
	// a previous close.
	Change    lookup.Price `json:"change"`
	ChangePct Num          `json:"change_pct"` // in percent: 1.5 is 1.5%
	Bid       lookup.Price `json:"bid"`
	Ask       lookup.Price `json:"ask"`
	Mark      lookup.Price `json:"mark"` // Schwab's price, the middle of bid and ask for most
	Open      lookup.Price `json:"open"`
	High      lookup.Price `json:"high"`
	Low       lookup.Price `json:"low"`
	PrevClose lookup.Price `json:"prev_close"`
	Volume    lookup.Qty   `json:"volume"` // shares, or contracts
	TradeTime *Instant     `json:"trade_time"`
	Option    *quoteOption `json:"option"` // an option's contract and figures; null for anything else
	Detail    *quoteDetail `json:"detail,omitempty"`
}

// quoteOption is an option's contract and figures.
type quoteOption struct {
	Underlying      *Ident       `json:"underlying"`
	PutCall         *Ident       `json:"put_call"` // CALL or PUT
	Strike          lookup.Price `json:"strike"`
	Expiration      *Date        `json:"expiration"`
	UnderlyingPrice lookup.Price `json:"underlying_price"`
	// The greeks, and implied volatility in percent; null where Schwab has
	// none, which it sends as -999.
	Delta        Num        `json:"delta"`
	Gamma        Num        `json:"gamma"`
	Theta        Num        `json:"theta"`
	Vega         Num        `json:"vega"`
	IV           Num        `json:"iv"`
	OpenInterest lookup.Qty `json:"open_interest"`
}

// quoteDetail is what detail full adds to a quote.
type quoteDetail struct {
	QuoteTime           *Instant       `json:"quote_time"`
	BidTime             *Instant       `json:"bid_time"`
	AskTime             *Instant       `json:"ask_time"`
	BidSize             lookup.Qty     `json:"bid_size"` // shares, or contracts; Schwab sent lots of 100 before late 2025
	AskSize             lookup.Qty     `json:"ask_size"`
	LastSize            lookup.Qty     `json:"last_size"`
	BidVenue            *Ident         `json:"bid_venue"` // a market identifier code, such as XNAS
	AskVenue            *Ident         `json:"ask_venue"`
	LastVenue           *Ident         `json:"last_venue"`
	MarkChange          lookup.Price   `json:"mark_change"`
	MarkChangePct       Num            `json:"mark_change_pct"`
	High52Weeks         lookup.Price   `json:"high_52_weeks"`
	Low52Weeks          lookup.Price   `json:"low_52_weeks"`
	PostMarketChange    lookup.Price   `json:"post_market_change"`
	PostMarketChangePct Num            `json:"post_market_change_pct"`
	Regular             *quoteRegular  `json:"regular"`      // the regular session's last trade; null when not sent
	Extended            *quoteExtended `json:"extended"`     // outside the regular session; null when not sent
	Fundamentals        *quoteFunds    `json:"fundamentals"` // a stock's or fund's; null for an index's, all zeros
	Reference           *quoteRef      `json:"reference"`
	Option              *quoteOptRef   `json:"option"` // an option's contract terms
	Future              *quoteFuture   `json:"future"` // a future's contract
	Problems            []problem      `json:"problems"`
}

// quoteRegular is the regular session's last trade.
type quoteRegular struct {
	Last      lookup.Price `json:"last"`
	LastSize  lookup.Qty   `json:"last_size"`
	Change    lookup.Price `json:"change"`
	ChangePct Num          `json:"change_pct"`
	TradeTime *Instant     `json:"trade_time"`
}

// quoteExtended is the market outside the regular session.
type quoteExtended struct {
	Bid       lookup.Price `json:"bid"`
	Ask       lookup.Price `json:"ask"`
	Last      lookup.Price `json:"last"`
	Mark      lookup.Price `json:"mark"`
	BidSize   lookup.Qty   `json:"bid_size"`
	AskSize   lookup.Qty   `json:"ask_size"`
	LastSize  lookup.Qty   `json:"last_size"`
	Volume    lookup.Qty   `json:"volume"`
	QuoteTime *Instant     `json:"quote_time"`
	TradeTime *Instant     `json:"trade_time"`
}

// quoteFunds are a stock's or fund's fundamentals.
type quoteFunds struct {
	PERatio           Num          `json:"pe_ratio"`       // null for 0
	EPS               Num          `json:"eps"`            // null for 0
	DivYield          Num          `json:"div_yield"`      // in percent
	DivAmount         lookup.Price `json:"div_amount"`     // a year's, per share
	DivPayAmount      lookup.Price `json:"div_pay_amount"` // one payment's
	DivFreq           *int         `json:"div_freq"`       // payments a year; null for 0
	DivExDate         *Date        `json:"div_ex_date"`
	DivPayDate        *Date        `json:"div_pay_date"`
	NextDivExDate     *Date        `json:"next_div_ex_date"`
	NextDivPayDate    *Date        `json:"next_div_pay_date"`
	DeclarationDate   *Date        `json:"declaration_date"`
	LastEarningsDate  *Date        `json:"last_earnings_date"`
	AvgVolume10Days   lookup.Qty   `json:"avg_volume_10_days"`
	AvgVolume1Year    lookup.Qty   `json:"avg_volume_1_year"`
	SharesOutstanding lookup.Qty   `json:"shares_outstanding"`
	FundStrategy      *Ident       `json:"fund_strategy"`
}

// quoteRef is a quote's reference data.
type quoteRef struct {
	CUSIP         *Ident     `json:"cusip"`
	Exchange      *Ident     `json:"exchange"` // Schwab's code of the listing exchange
	ExchangeName  *FreeText  `json:"exchange_name"`
	Shortable     *bool      `json:"shortable"`
	HardToBorrow  *bool      `json:"hard_to_borrow"`
	HTBRate       Num        `json:"htb_rate"`
	HTBQuantity   lookup.Qty `json:"htb_quantity"`
	Optionable    *bool      `json:"optionable"`
	OTCMarketTier *Ident     `json:"otc_market_tier"`
	Tradable      *bool      `json:"tradable"` // a currency pair's
}

// quoteOptRef is an option's contract terms and its other figures.
type quoteOptRef struct {
	Multiplier       lookup.Qty   `json:"multiplier"`
	Deliverables     *FreeText    `json:"deliverables"` // such as "100 AAPL"
	ExerciseType     *Ident       `json:"exercise_type"`
	SettlementType   *Ident       `json:"settlement_type"`
	ExpirationType   *Ident       `json:"expiration_type"`
	LastTradingDay   *Date        `json:"last_trading_day"`
	DaysToExpiration *int         `json:"days_to_expiration"`
	Rho              Num          `json:"rho"`
	TheoreticalValue lookup.Price `json:"theoretical_value"`
	IntrinsicValue   lookup.Price `json:"intrinsic_value"` // negative out of the money
	TimeValue        lookup.Price `json:"time_value"`
	PennyPilot       *bool        `json:"penny_pilot"`
}

// quoteFuture is a future's contract.
type quoteFuture struct {
	Product         *Ident       `json:"product"` // its root, such as /ES
	Expiration      *Date        `json:"expiration"`
	Multiplier      lookup.Qty   `json:"multiplier"`
	SettlementPrice lookup.Price `json:"settlement_price"`
	SettleTime      *Instant     `json:"settle_time"`
	OpenInterest    lookup.Qty   `json:"open_interest"`
	Tick            Num          `json:"tick"`
	TickAmount      Num          `json:"tick_amount"`
	PriceFormat     *Ident       `json:"price_format"`
	Active          *bool        `json:"active"`
	QuotedInSession *bool        `json:"quoted_in_session"`
}

// quoteArgs are get_quotes' canonical arguments, whose digest a cursor
// holds: the symbols as asked, after their checks, and the detail.
type quoteArgs struct {
	Symbols []string `json:"symbols"`
	Detail  string   `json:"detail"`
}

// quoteSymbolChars is what a symbol may hold.
var quoteSymbolChars = regexp.MustCompile(`^[A-Z0-9 $/._-]+$`)

// futureExchange is a future's symbol as search_instruments shows it,
// with its exchange's code after a colon, such as /ESZ26:XCME: the
// symbol, then the code.
var futureExchange = regexp.MustCompile(`^(/[A-Z0-9_.]+):([A-Z0-9]{4})$`)

// quoteSymbolsOf returns in's symbols, trimmed, upper-cased and each once,
// in order, or the error of the first that get_quotes does not take: one
// without a letter, of other characters, or that could hold an account
// number: what mask.Text reads as one, digits in a run of 8 or more or in
// groups, anywhere but in an OCC symbol's strike, or a number the server
// knows. A strike of 8 digits is checked against the account numbers of
// Schwab and the store, read first when no tool of the call has. The error
// never quotes a symbol.
//
// A future's symbol as search_instruments shows it, with its exchange,
// such as /ESZ26:XCME, is taken without the exchange, /ESZ26, as quotes
// take a contract.
func (c *call) quoteSymbolsOf(ctx context.Context, in []string) ([]string, error) {
	return c.symbolsOf(ctx, in, "symbols", schwab.MaxQuoteSymbols, false)
}

// symbolsOf is quoteSymbolsOf for arg, the argument that holds in, which
// takes at most most symbols; its errors name arg. With exchange, a
// future's symbol keeps its exchange, as the instruments that Schwab
// sends name it.
func (c *call) symbolsOf(ctx context.Context, in []string, arg Ident, most int, exchange bool) ([]string, error) {
	if len(in) == 0 || len(in) > most {
		return nil, c.failf(codeBadArgument, "%s takes 1 to %d symbols.", arg, most)
	}
	loaded := false
	var out []string
	for i, s := range in {
		s = asciiUpper(strings.TrimSpace(s))
		base := s
		if m := futureExchange.FindStringSubmatch(s); m != nil {
			if base = m[1]; !exchange {
				s = base
			}
		}
		n := i + 1
		switch {
		case s == "" || len(s) > quoteSymbolMax:
			return nil, c.failf(codeBadArgument, "%s: symbol %d is empty or longer than %d characters.", arg, n, quoteSymbolMax)
		case !quoteSymbolChars.MatchString(base) || !strings.ContainsAny(base, "ABCDEFGHIJKLMNOPQRSTUVWXYZ"):
			return nil, c.failf(codeBadArgument, "%s: symbol %d must have a letter, and hold only letters, digits, "+
				"spaces and $ / . _ -.", arg, n)
		case mayHoldNumber(s):
			return nil, c.failf(codeBadArgument, "%s: symbol %d holds 8 or more digits, in a row or in groups, as "+
				"an account number does; only an option's OCC symbol may, in its strike.", arg, n)
		}
		if isOCC(s) && !loaded {
			// The strike may be an account number: learn the numbers of
			// Schwab and the store, which the directory reads at most once a
			// while, before the masker is asked.
			if _, err := c.accounts.learn(ctx, c); err != nil {
				return nil, err
			}
			loaded = true
		}
		if c.mask.known.Contains(s) {
			return nil, c.failf(codeBadArgument, "%s: symbol %d holds an account number.", arg, n)
		}
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out, nil
}

// isOCC reports whether s is an option's OCC symbol.
func isOCC(s string) bool {
	_, ok := schwab.ParseOCC(s)
	return ok
}

// mayHoldNumber reports whether s holds what mask.Text reads as an account
// number, digits in one run of 8 or more or in groups joined by spaces or
// a dash, outside an OCC symbol's strike, its last 8 characters, which the
// C or P before it parts from the rest.
func mayHoldNumber(s string) bool {
	if isOCC(s) {
		s = s[:len(s)-8]
	}
	return mask.Text(s) != s
}

// quoteKey is where a page of get_quotes ended: how many of the symbols
// it and the pages before it took.
type quoteKey struct {
	Next int `json:"n"`
}

// getQuotes answers get_quotes: the quotes of a page's symbols, asked of
// Schwab in one request, in the order asked.
func getQuotes(ctx context.Context, c *call, in getQuotesIn) (getQuotesOut, error) {
	symbols, err := c.quoteSymbolsOf(ctx, in.Symbols)
	if err != nil {
		return getQuotesOut{}, err
	}
	full := in.Detail == "full"
	args := quoteArgs{Symbols: symbols, Detail: cmp.Or(in.Detail, "compact")}
	from := 0
	if in.Cursor != "" {
		var k quoteKey
		if err := c.readCursor(in.Cursor, args, &k); err != nil {
			return getQuotesOut{}, err
		}
		if k.Next <= 0 || k.Next >= len(symbols) {
			return getQuotesOut{}, c.badCursor()
		}
		from = k.Next
	}
	limit := cmp.Or(in.Limit, quotePageMax)
	if full {
		limit = min(limit, quotePageFull)
	}
	asked := symbols[from:min(len(symbols), from+limit)]
	a, err := ask(ctx, c, func(cl *schwab.Client) (schwab.QuoteAnswer, error) { return cl.Quotes(ctx, asked...) })
	if err != nil {
		return getQuotesOut{}, marketError(c, err)
	}
	if full && slices.ContainsFunc(a.Quotes, func(q schwab.Quote) bool { return q.Reference != nil && q.Reference.CUSIP != "" }) {
		// A CUSIP is often nine digits, which no pattern judges: learn the
		// numbers of Schwab and the store before the masker is asked, even
		// on a session's first call, as search_instruments does.
		if _, err := c.accounts.learn(ctx, c); err != nil {
			return getQuotesOut{}, err
		}
	}
	a.Problems = c.quoteAnswerProblems(a.Problems, asked)

	out := getQuotesOut{envelope: envelope{Source: sourceSchwab}, page: page{Complete: true}, Quotes: []quoteRow{}, Invalid: []Ident{}}
	// Each asked symbol is a row or an invalid symbol, in the order asked;
	// sizes are their encodings' sizes, for the page's budget.
	entries := make([]quoteEntry, len(asked))
	sizes := make([]int, len(asked))
	for i, s := range asked {
		q, ok := quoteFor(a, s, asked)
		if !ok {
			entries[i] = quoteEntry{invalid: Ident(s), unanswered: !slices.ContainsFunc(a.Invalid, func(v string) bool {
				return strings.EqualFold(strings.TrimSpace(v), s)
			})}
			sizes[i] = len(s) + 3
			continue
		}
		row := c.quoteRowOf(q, s, full)
		b, err := encode(row)
		if err != nil {
			return getQuotesOut{}, err
		}
		entries[i], sizes[i] = quoteEntry{row: &row, problems: q.Problems, extended: tradedOutsideSession(q)}, len(b)
	}
	// The warnings name only the page's symbols: those of every asked
	// symbol, the most they can be, measure the page, and then those of the
	// symbols it holds, no longer, are its own.
	base := len(c.warnings)
	c.warnQuotes(a, entries)
	out.AsOf, out.Warnings = instantOf(c.now), slices.Clone(c.warnings)
	fixed, err := encode(out)
	if err != nil {
		return getQuotesOut{}, err
	}
	n := c.pageRows(len(fixed), sizes, len(sizes))
	c.warnings = c.warnings[:base]
	c.warnQuotes(a, entries[:n])
	for _, e := range entries[:n] {
		if e.row != nil {
			out.Quotes = append(out.Quotes, *e.row)
		} else {
			out.Invalid = append(out.Invalid, e.invalid)
		}
	}
	if next := from + n; next < len(symbols) {
		if out.NextCursor, err = c.newCursor(args, quoteKey{Next: next}); err != nil {
			return getQuotesOut{}, err
		}
	}
	return out, nil
}

// A quoteEntry is one asked symbol of a page of get_quotes: its row, or
// the symbol as invalid, and whether Schwab neither quoted it nor named it
// invalid; and whether its last trade was outside the regular session
// (tradedOutsideSession).
type quoteEntry struct {
	row        *quoteRow
	problems   []schwab.Problem
	invalid    Ident
	unanswered bool
	extended   bool
}

// tradedOutsideSession reports whether q, a stock's or an ETF's quote,
// last traded after its regular block's last trade: before or after a
// regular session, so that its last price and the change to it are at an
// extended-hours price, and the regular block holds the last session's.
func tradedOutsideSession(q schwab.Quote) bool {
	return q.AssetMainType == schwab.AssetEquity && q.Quote != nil && q.Regular != nil &&
		q.Regular.TradeTime != 0 && q.Quote.TradeTime > q.Regular.TradeTime
}

// warnQuotes adds the warnings of es, entries of a page of a, Schwab's
// answer: the delayed quotes, those whose last trade was outside the
// regular session, the symbols that Schwab did not answer, the funds whose
// fundamentals it shows, and the problems of the quotes and of the answer
// itself.
func (c *call) warnQuotes(a schwab.QuoteAnswer, es []quoteEntry) {
	var delayed, extended, unanswered, funds []Ident
	var problems [][]schwab.Problem
	if len(a.Problems) > 0 {
		problems = append(problems, a.Problems)
	}
	for _, e := range es {
		switch {
		case e.row != nil && e.row.Delayed:
			delayed = append(delayed, e.row.Symbol)
		case e.unanswered:
			unanswered = append(unanswered, e.invalid)
		}
		if r := e.row; r != nil && r.Detail != nil && r.Detail.Fundamentals != nil && quoteIsFund(r) {
			funds = append(funds, r.Symbol)
		}
		if e.row != nil && e.extended {
			extended = append(extended, e.row.Symbol)
		}
		if len(e.problems) > 0 {
			problems = append(problems, e.problems)
		}
	}
	if len(delayed) > 0 {
		c.warn("delayed", "Schwab sent delayed quotes, not real-time ones, of %s.", c.mask.join(identTexts(c, delayed), ", "))
	}
	if len(extended) > 0 {
		c.warn("extended_hours", "The last price and change of %s are of a trade outside the regular session, at an "+
			"extended-hours price; detail full's regular holds the last regular session's.",
			c.mask.join(identTexts(c, extended), ", "))
	}
	if len(unanswered) > 0 {
		c.warn("not_answered", "Schwab neither quoted nor named invalid %s; they are listed in invalid.",
			c.mask.join(identTexts(c, unanswered), ", "))
	}
	c.warnFundFigures(identTexts(c, funds))
	c.warnProblems(plural(len(problems), "quote"), problems, "a figure that could not be read is null")
}

// quoteIsFund reports whether r is a fund's quote, as search_instruments'
// fundTypes are funds: an ETF, which quotes call EQUITY, or a mutual fund.
func quoteIsFund(r *quoteRow) bool {
	return r.SubType != nil && *r.SubType == Ident(schwab.AssetETF) ||
		r.AssetType != nil && slices.Contains(fundTypes, schwab.AssetType(*r.AssetType))
}

// quoteAnswerProblems returns ps, the problems of Schwab's answer of
// quotes to asked, whose paths are Schwab's keys, with each key that could
// hold an account number written as a question mark, as hoursProblems
// does: a key is shown only as one of asked, which were checked before
// they were sent; as the errors entry or one of its lists, of letters
// alone; or as a symbol that safeSymbol shows and that holds no run of 8
// digits anywhere, an OCC strike included, such as a future's contract,
// so that the masker alone, without the numbers the server knows, keeps
// a number out.
func (c *call) quoteAnswerProblems(ps []schwab.Problem, asked []string) []schwab.Problem {
	out := slices.Clone(ps)
	for i, p := range out {
		j := slices.IndexFunc(asked, func(s string) bool { return strings.EqualFold(s, p.Path) })
		switch {
		case j >= 0:
			out[i].Path = asked[j]
		case p.Path != "" && strings.Trim(p.Path, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ.") == "":
		case mask.Text(p.Path) != p.Path || c.safeSymbol(p.Path) == nil:
			out[i].Path = "?"
		}
	}
	return out
}

// identTexts returns ids as free text, for a warning to join.
func identTexts(c *call, ids []Ident) []FreeText {
	out := make([]FreeText, len(ids))
	for i, id := range ids {
		out[i] = c.mask.compose("%s", id)
	}
	return out
}

// quoteFor returns the quote of a, Schwab's answer, that symbol, one of
// asked, asked for: the one under its key, in any case, or else a future
// whose root it is, as Schwab answers a root under its contract: the
// active contract of the root, else the first that no other symbol asked
// names by its key, else the first; and whether there is one.
func quoteFor(a schwab.QuoteAnswer, symbol string, asked []string) (schwab.Quote, bool) {
	for _, q := range a.Quotes {
		if strings.EqualFold(q.Key, symbol) {
			return q, true
		}
	}
	best, rank := -1, 3
	for i, q := range a.Quotes {
		r := q.Reference
		if r == nil || r.Product == "" || !strings.EqualFold(r.Product, symbol) {
			continue
		}
		n := 2
		switch {
		case r.FutureIsActive != nil && *r.FutureIsActive || r.FutureActiveSymbol != "" && strings.EqualFold(r.FutureActiveSymbol, q.Symbol):
			n = 0
		case !slices.ContainsFunc(asked, func(s string) bool { return strings.EqualFold(s, q.Key) }):
			n = 1
		}
		if n < rank {
			best, rank = i, n
		}
	}
	if best < 0 {
		return schwab.Quote{}, false
	}
	return a.Quotes[best], true
}

// marketError returns err, the failure of a request of market data, as
// the tool's error. Schwab's own 401, as the client returns it once a new
// token was refused the same, or Schwab refused the token it had just
// issued, is an app without Schwab's Market Data product, since the login
// works; a 401 that the client wraps with why it could not get a new
// token, such as a lapsed login or a rejected app, is that failure's, for
// toolError to word.
func marketError(c *call, err error) error {
	for e := err; e != nil; e = errors.Unwrap(e) {
		// Not errors.As, which would look into an error that wraps several,
		// such as a failed refresh beside the 401 it was for.
		if se, ok := e.(*schwab.Error); ok { //nolint:errorlint // single wraps only, on purpose
			if se.Status == http.StatusUnauthorized {
				te := c.s.errorFor(codeMarketDataNotEnabled)
				te.detail = c.s.mask.schwabDetail(se)
				return te
			}
			break
		}
	}
	return err
}

// priceNonZero returns *p as a price, or none for nil or 0, which Schwab
// sends in market data for a price that it does not have.
func priceNonZero(p *float64) lookup.Price {
	if p == nil || *p == 0 {
		return lookup.Price{}
	}
	return lookup.PriceOf(*p)
}

// readPrice, readQty and readNum return v, a figure at path of a record
// with the problems ps, or none when it is unread (unread).
func readPrice(ps []schwab.Problem, path string, v float64) lookup.Price {
	if unread(ps, path, v) {
		return lookup.Price{}
	}
	return lookup.PriceOf(v)
}

func readQty(ps []schwab.Problem, path string, v float64) lookup.Qty {
	if unread(ps, path, v) {
		return lookup.Qty{}
	}
	return lookup.QtyOf(v)
}

func readNum(ps []schwab.Problem, path string, v float64) Num {
	if unread(ps, path, v) {
		return Num{}
	}
	return NumValue(v)
}

// qtyNonZero returns *p as a quantity, or none for nil or 0, which Schwab
// sends in a quote's extended block for a volume it has none of.
func qtyNonZero(p *float64) lookup.Qty {
	if p == nil || *p == 0 {
		return lookup.Qty{}
	}
	return lookup.QtyOf(*p)
}

// greek returns *p, or none for nil or -999, which Schwab sends for a
// figure that it does not have. A greek of 0 is real: a deep put's
// gamma, theta, vega and rho are 0.
func greek(p *float64) Num {
	if p == nil || *p == -999 {
		return Num{}
	}
	return NumOf(p)
}

// modelValue returns *p, an option's model value, or none for nil, -999
// and -1, which Schwab sends for one that it does not have, as
// get_option_chain reads them.
func modelValue(p *float64) lookup.Price {
	if p == nil || *p == -999 || *p == -1 {
		return lookup.Price{}
	}
	return lookup.PriceOf(*p)
}

// hasClose reports whether q, whose quote block is f, has a previous
// close: one read, and not 0, which Schwab sends for none.
func hasClose(q schwab.Quote, f *schwab.QuoteFigures) bool {
	return !unread(q.Problems, "quote.closePrice", f.ClosePrice) && f.ClosePrice != 0
}

// millisInstant returns ms, Unix milliseconds, as an Instant, or nil for
// 0, which is none.
func millisInstant(ms int64) *Instant {
	return instantPtr(schwab.MillisTime(ms))
}

// quoteCode returns s, one of Schwab's codes in a quote, as an Ident, or
// nil for "" and for one that holds 6 or more digits, as many as the
// shortest number the server knows, so that none can hold an account
// number, read or not. A quote's codes are not all letters, as codeWord
// takes them: an exchange's may be a digit or a sign, as a fund's 3 or a
// future's @, and a future's price format holds a comma, as D,D does.
func quoteCode(s string) *Ident {
	if s == "" || hasDigits(s, knownDigits) {
		return nil
	}
	return new(Ident(s))
}

// quoteRowOf returns q, the quote that the symbol asked asked for, as a
// row of an answer.
func (c *call) quoteRowOf(q schwab.Quote, asked string, full bool) quoteRow {
	f := q.Quote
	if f == nil {
		f = &schwab.QuoteFigures{}
	}
	r := quoteRow{
		AssetType: quoteCode(string(q.AssetMainType)), SubType: quoteCode(q.AssetSubType),
		Delayed: !q.Realtime && !unread(q.Problems, "realtime", 0), Status: quoteCode(f.SecurityStatus),
		Last: priceNonZero(f.LastPrice), ChangePct: NumOf(cmp.Or(f.NetPercentChange, f.FuturePercentChange)),
		Bid: priceNonZero(f.BidPrice), Ask: priceNonZero(f.AskPrice), Mark: priceNonZero(f.Mark),
		Open: priceNonZero(f.OpenPrice), High: priceNonZero(f.HighPrice), Low: priceNonZero(f.LowPrice),
		Volume: qtyAt(f.TotalVolume), TradeTime: millisInstant(f.TradeTime),
	}
	// Schwab's symbol is checked as an asked one is; the symbol asked, which
	// was, stands for none and for one that could hold an account number.
	if s := c.safeSymbol(q.Symbol); s == nil {
		r.Symbol = Ident(asked)
	} else if r.Symbol = *s; !strings.EqualFold(q.Symbol, asked) {
		r.Asked = new(Ident(asked))
	}
	if q.Quote != nil {
		noTrade := f.TradeTime == 0 && !unread(q.Problems, "quote.tradeTime", 0)
		switch {
		case q.AssetMainType == schwab.AssetOption && !hasClose(q, f):
			// Against no previous close, as of a new strike, Schwab's
			// change of the mark is the whole mark.
			r.ChangePct = Num{}
		case q.AssetMainType == schwab.AssetOption:
			// An option's last trade, and the change to it, can be weeks old,
			// so its change is its mark's, from the close.
			r.Change, r.ChangePct = priceAt(f.MarkChange), NumOf(f.MarkPercentChange)
		case noTrade:
			// Without a trade, Schwab's change of 0 is none.
			r.ChangePct = Num{}
		default:
			r.Change = readPrice(q.Problems, "quote.netChange", f.NetChange)
		}
		if hasClose(q, f) {
			r.PrevClose = lookup.PriceOf(f.ClosePrice)
		}
	}
	if q.AssetMainType == schwab.AssetMutualFund && f.NAV != nil && *f.NAV != 0 {
		r.Last = lookup.PriceOf(*f.NAV)
	}
	ref := q.Reference
	if ref == nil {
		ref = &schwab.QuoteReference{}
	}
	r.Description = c.freeText(ref.Description)
	if q.AssetMainType == schwab.AssetOption {
		o := &quoteOption{
			Underlying: c.safeRoot(ref.Underlying), Strike: priceAt(ref.StrikePrice), Expiration: datePtr(ref.Expiration()),
			UnderlyingPrice: priceNonZero(f.UnderlyingPrice), Delta: greek(f.Delta), Gamma: greek(f.Gamma),
			Theta: greek(f.Theta), Vega: greek(f.Vega), IV: greek(f.Volatility), OpenInterest: qtyAt(f.OpenInterest),
		}
		switch ref.ContractType {
		case "C":
			o.PutCall = new(Ident("CALL"))
		case "P":
			o.PutCall = new(Ident("PUT"))
		}
		// Without the reference block, the OCC symbol names the contract.
		if occ, ok := schwab.ParseOCC(string(r.Symbol)); ok {
			o.Underlying = cmp.Or(o.Underlying, c.safeRoot(occ.Root))
			o.PutCall = cmp.Or(o.PutCall, identPtr(occ.PutCall))
			o.Expiration = cmp.Or(o.Expiration, datePtr(occ.Expiration))
			if ref.StrikePrice == nil {
				o.Strike = lookup.PriceOf(float64(occ.StrikeThousandths) / 1000)
			}
		}
		r.Option = o
	}
	if full {
		r.Detail = c.quoteDetailOf(q, f, ref)
	}
	return r
}

// quoteDetailOf returns what detail full adds to q's row, whose quote and
// reference blocks are f and ref, or zero ones when q has none.
func (c *call) quoteDetailOf(q schwab.Quote, f *schwab.QuoteFigures, ref *schwab.QuoteReference) *quoteDetail {
	d := &quoteDetail{
		QuoteTime: millisInstant(f.QuoteTime), BidTime: millisInstant(f.BidTime), AskTime: millisInstant(f.AskTime),
		BidSize: qtyAt(f.BidSize), AskSize: qtyAt(f.AskSize), LastSize: qtyAt(f.LastSize),
		BidVenue: quoteCode(f.BidMICID), AskVenue: quoteCode(f.AskMICID), LastVenue: quoteCode(f.LastMICID),
		MarkChange: priceAt(f.MarkChange), MarkChangePct: NumOf(f.MarkPercentChange),
		High52Weeks: priceNonZero(f.Week52High), Low52Weeks: priceNonZero(f.Week52Low),
		Problems: []problem{},
	}
	// The change after the regular session is the last price less the
	// regular session's, so it means something only beside a regular block:
	// an option's is its last price.
	if q.Regular != nil && q.AssetMainType != schwab.AssetOption {
		d.PostMarketChange, d.PostMarketChangePct = priceAt(f.PostMarketChange), NumOf(f.PostMarketPercentChange)
	}
	if q.AssetMainType == schwab.AssetOption && !hasClose(q, f) {
		d.MarkChange, d.MarkChangePct = lookup.Price{}, Num{}
	}
	for _, p := range q.Problems {
		d.Problems = append(d.Problems, problem{Path: Ident(p.Path), What: c.mask.free(p.What)})
	}
	ps := q.Problems
	if g := q.Regular; g != nil {
		d.Regular = &quoteRegular{
			Last: priceNonZero(&g.LastPrice), LastSize: readQty(ps, "regular.regularMarketLastSize", g.LastSize),
			Change:    readPrice(ps, "regular.regularMarketNetChange", g.NetChange),
			ChangePct: readNum(ps, "regular.regularMarketPercentChange", g.PercentChange), TradeTime: millisInstant(g.TradeTime),
		}
	}
	if x := q.Extended; x != nil {
		d.Extended = &quoteExtended{
			Bid: priceNonZero(x.BidPrice), Ask: priceNonZero(x.AskPrice), Last: priceNonZero(x.LastPrice),
			Mark: priceNonZero(x.Mark), BidSize: qtyAt(x.BidSize), AskSize: qtyAt(x.AskSize), LastSize: qtyAt(x.LastSize),
			Volume: qtyNonZero(x.TotalVolume), QuoteTime: millisInstant(x.QuoteTime), TradeTime: millisInstant(x.TradeTime),
		}
	}
	if fu := q.Fundamental; fu != nil && q.AssetMainType != schwab.AssetIndex {
		day := datePtr
		d.Fundamentals = &quoteFunds{
			PERatio: NumNonZero(fu.PERatio), EPS: NumNonZero(fu.EPS), DivYield: readNum(ps, "fundamental.divYield", fu.DivYield),
			DivAmount:    readPrice(ps, "fundamental.divAmount", fu.DivAmount),
			DivPayAmount: readPrice(ps, "fundamental.divPayAmount", fu.DivPayAmount),
			DivExDate:    day(schwab.DateOf(fu.DivExDate)), DivPayDate: day(schwab.DateOf(fu.DivPayDate)),
			NextDivExDate: day(schwab.DateOf(fu.NextDivExDate)), NextDivPayDate: day(schwab.DateOf(fu.NextDivPayDate)),
			DeclarationDate: day(schwab.DateOf(fu.DeclarationDate)), LastEarningsDate: day(schwab.DateOf(fu.LastEarningsDate)),
			AvgVolume10Days:   readQty(ps, "fundamental.avg10DaysVolume", fu.Avg10DaysVolume),
			AvgVolume1Year:    readQty(ps, "fundamental.avg1YearVolume", fu.Avg1YearVolume),
			SharesOutstanding: qtyAt(fu.SharesOutstanding),
			FundStrategy:      quoteCode(fu.FundStrategy),
		}
		if fu.DivFreq != 0 {
			d.Fundamentals.DivFreq = new(fu.DivFreq)
		}
	}
	if q.Reference != nil {
		d.Reference = &quoteRef{
			CUSIP: c.safeCUSIP(strings.TrimSpace(ref.CUSIP)), Exchange: quoteCode(ref.Exchange),
			ExchangeName: c.freeText(ref.ExchangeName), Shortable: ref.IsShortable, HardToBorrow: ref.IsHardToBorrow,
			HTBRate: NumOf(ref.HTBRate), HTBQuantity: qtyAt(ref.HTBQuantity), Optionable: ref.Optionable,
			OTCMarketTier: quoteCode(ref.OTCMarketTier), Tradable: ref.IsTradable,
		}
	}
	if q.AssetMainType == schwab.AssetOption {
		d.Option = &quoteOptRef{
			Multiplier: qtyAt(ref.Multiplier), Deliverables: c.freeText(ref.Deliverables),
			ExerciseType: quoteCode(ref.ExerciseType), SettlementType: quoteCode(ref.SettlementType),
			ExpirationType: quoteCode(ref.ExpirationType), DaysToExpiration: ref.DaysToExpiration,
			Rho: greek(f.Rho), TheoreticalValue: modelValue(f.TheoreticalOptionValue),
			IntrinsicValue: priceAt(f.MoneyIntrinsicValue), TimeValue: priceAt(f.TimeValue), PennyPilot: ref.IsPennyPilot,
		}
		if ref.LastTradingDay != 0 {
			d.Option.LastTradingDay = datePtr(schwab.DateInNewYork(schwab.MillisTime(ref.LastTradingDay)))
		}
	}
	if q.AssetMainType == schwab.AssetFuture {
		d.Future = &quoteFuture{
			Product: c.safeRoot(ref.Product), Multiplier: qtyAt(ref.FutureMultiplier),
			SettlementPrice: priceNonZero(ref.FutureSettlementPrice), SettleTime: millisInstant(f.SettleTime),
			OpenInterest: qtyAt(f.OpenInterest), Tick: NumOf(f.Tick), TickAmount: NumOf(f.TickAmount),
			PriceFormat: quoteCode(ref.FuturePriceFormat), Active: ref.FutureIsActive, QuotedInSession: f.QuotedInSession,
		}
		if ref.FutureExpirationDate != 0 {
			d.Future.Expiration = datePtr(schwab.DateInNewYork(schwab.MillisTime(ref.FutureExpirationDate)))
		}
	}
	return d
}
