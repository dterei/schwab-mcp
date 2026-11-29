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
	"github.com/dterei/schwab-mcp/internal/schwab"
)

// get_quotes reads Schwab's quotes of up to 500 symbols, in pages: each
// page asks Schwab once, for its own symbols only, so each page is as of
// its own call. A symbol is upper-cased and checked before it is sent, so
// that every symbol an answer echoes is one that cannot hold an account
// number.

// registerMarket registers the tools of market data.
func (s *Server) registerMarket() {
	addTool(s, getQuotesDef, getQuotes)
	addTool(s, getPriceHistoryDef, getPriceHistory)
}

// quoteSymbolMax is the longest symbol that get_quotes takes: an OCC
// symbol is 21 characters, and a future's or a pair's far fewer.
const quoteSymbolMax = 32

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
				"and is letters, digits, spaces and $ / . _ - only.",
			maxItems: new(schwab.MaxQuoteSymbols), itemMaxLen: new(quoteSymbolMax),
		},
		"detail": {desc: "compact (the default) or full, which adds sizes, times, the 52-week range, the regular and " +
			"extended sessions, fundamentals, reference data, an option's other figures and a future's contract."},
		"limit": {
			desc: "The most symbols of a page, 1 to 100; 50 when left out. A page also stops at about 20,000 bytes.",
			min:  new(1.0), max: new(100.0),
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
	Symbol Ident `json:"symbol"` // as Schwab names it
	// Asked is the symbol asked, when Schwab answered under another, as it
	// answers a future's root under its contract; null otherwise.
	Asked       *Ident    `json:"asked"`
	AssetType   *Ident    `json:"asset_type"` // EQUITY (ETFs too), OPTION, INDEX, MUTUAL_FUND, FUTURE, FOREX, ...
	SubType     *Ident    `json:"sub_type"`   // COE, ETF, OEF, ...
	Description *FreeText `json:"description"`
	Delayed     bool      `json:"delayed"` // a delayed quote, not a real-time one
	Status      *Ident    `json:"status"`  // Normal, Closed, Halted, Unknown
	// Last is the last trade's price, a mutual fund's net asset value; null
	// for none, as for a contract that has not traded.
	Last      lookup.Price `json:"last"`
	Change    lookup.Price `json:"change"`     // from the previous close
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
	BidSize             lookup.Qty     `json:"bid_size"`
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
	PERatio            Num          `json:"pe_ratio"`       // null for 0
	EPS                Num          `json:"eps"`            // null for 0
	DivYield           Num          `json:"div_yield"`      // in percent
	DivAmount          lookup.Price `json:"div_amount"`     // a year's, per share
	DivPayAmount       lookup.Price `json:"div_pay_amount"` // one payment's
	DivFreq            *int         `json:"div_freq"`       // payments a year; null for 0
	DivExDate          *Date        `json:"div_ex_date"`
	DivPayDate         *Date        `json:"div_pay_date"`
	NextDivExDate      *Date        `json:"next_div_ex_date"`
	NextDivPayDate     *Date        `json:"next_div_pay_date"`
	DeclarationDate    *Date        `json:"declaration_date"`
	LastEarningsDate   *Date        `json:"last_earnings_date"`
	AvgVolume10Days    lookup.Qty   `json:"avg_volume_10_days"`
	AvgVolume1Year     lookup.Qty   `json:"avg_volume_1_year"`
	SharesOutstanding  lookup.Qty   `json:"shares_outstanding"`
	FundLeverageFactor Num          `json:"fund_leverage_factor"` // null for 0
	FundStrategy       *Ident       `json:"fund_strategy"`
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

// longDigits matches a run of 8 or more digits, as an account number is.
var longDigits = regexp.MustCompile(`[0-9]{8,}`)

// quoteSymbolsOf returns in's symbols, trimmed, upper-cased and each once,
// in order, or the error of the first that get_quotes does not take: one
// without a letter, of other characters, or that could hold an account
// number, a run of 8 or more digits outside an OCC symbol's strike, or a
// number the server knows. The error never quotes a symbol.
func (c *call) quoteSymbolsOf(in []string) ([]string, error) {
	if len(in) == 0 {
		return nil, c.failf(codeBadArgument, "symbols takes 1 to %d symbols.", schwab.MaxQuoteSymbols)
	}
	var out []string
	for i, s := range in {
		s = asciiUpper(strings.TrimSpace(s))
		n := i + 1
		switch {
		case s == "" || len(s) > quoteSymbolMax:
			return nil, c.failf(codeBadArgument, "symbols: symbol %d is empty or longer than %d characters.", n, quoteSymbolMax)
		case !quoteSymbolChars.MatchString(s) || !strings.ContainsAny(s, "ABCDEFGHIJKLMNOPQRSTUVWXYZ"):
			return nil, c.failf(codeBadArgument, "symbols: symbol %d must have a letter, and hold only letters, digits, "+
				"spaces and $ / . _ -.", n)
		case c.mask.known.Contains(s) || longDigits.MatchString(s) && !isOCC(s):
			return nil, c.failf(codeBadArgument, "symbols: symbol %d holds 8 or more digits in a row, as an account "+
				"number does; only an option's OCC symbol may.", n)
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

// quoteKey is where a page of get_quotes ended: how many of the symbols
// it and the pages before it took.
type quoteKey struct {
	Next int `json:"n"`
}

// getQuotes answers get_quotes: the quotes of a page's symbols, asked of
// Schwab in one request, in the order asked.
func getQuotes(ctx context.Context, c *call, in getQuotesIn) (getQuotesOut, error) {
	symbols, err := c.quoteSymbolsOf(in.Symbols)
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
	asked := symbols[from:min(len(symbols), from+cmp.Or(in.Limit, 50))]
	a, err := ask(ctx, c, func(cl *schwab.Client) (schwab.QuoteAnswer, error) { return cl.Quotes(ctx, asked...) })
	if err != nil {
		return getQuotesOut{}, marketError(c, err)
	}

	out := getQuotesOut{envelope: envelope{Source: sourceSchwab}, page: page{Complete: true}, Quotes: []quoteRow{}, Invalid: []Ident{}}
	// Each asked symbol is a row or an invalid symbol, in the order asked;
	// sizes are their encodings' sizes, for the page's budget.
	type entry struct {
		row     *quoteRow
		invalid Ident
	}
	entries := make([]entry, len(asked))
	sizes := make([]int, len(asked))
	var problems [][]schwab.Problem
	if len(a.Problems) > 0 {
		problems = append(problems, a.Problems)
	}
	var unanswered, delayed []Ident
	for i, s := range asked {
		q, ok := quoteFor(a, s)
		if !ok {
			entries[i].invalid = Ident(s)
			sizes[i] = len(s) + 3
			if !slices.ContainsFunc(a.Invalid, func(v string) bool { return strings.EqualFold(strings.TrimSpace(v), s) }) {
				unanswered = append(unanswered, Ident(s))
			}
			continue
		}
		row := c.quoteRowOf(q, s, full)
		if len(q.Problems) > 0 {
			problems = append(problems, q.Problems)
		}
		if row.Delayed {
			delayed = append(delayed, row.Symbol)
		}
		b, err := encode(row)
		if err != nil {
			return getQuotesOut{}, err
		}
		entries[i].row, sizes[i] = &row, len(b)
	}
	if len(delayed) > 0 {
		c.warn("delayed", "Schwab sent delayed quotes, not real-time ones, of %s.", c.mask.join(identTexts(c, delayed), ", "))
	}
	if len(unanswered) > 0 {
		c.warn("not_answered", "Schwab neither quoted nor named invalid %s; they are listed in invalid.",
			c.mask.join(identTexts(c, unanswered), ", "))
	}
	c.warnProblems(plural(len(problems), "quote"), problems, "a figure that could not be read is null")

	out.AsOf, out.Warnings = instantOf(c.now), slices.Clone(c.warnings)
	fixed, err := encode(out)
	if err != nil {
		return getQuotesOut{}, err
	}
	n := c.pageRows(len(fixed), sizes, len(sizes))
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

// identTexts returns ids as free text, for a warning to join.
func identTexts(c *call, ids []Ident) []FreeText {
	out := make([]FreeText, len(ids))
	for i, id := range ids {
		out[i] = c.mask.compose("%s", id)
	}
	return out
}

// quoteFor returns the quote of a, Schwab's answer, that symbol asked for:
// the one under its key, in any case, or else the future whose root it is;
// and whether there is one.
func quoteFor(a schwab.QuoteAnswer, symbol string) (schwab.Quote, bool) {
	for _, q := range a.Quotes {
		if strings.EqualFold(q.Key, symbol) {
			return q, true
		}
	}
	for _, q := range a.Quotes {
		if r := q.Reference; r != nil && r.Product != "" && strings.EqualFold(r.Product, symbol) {
			return q, true
		}
	}
	return schwab.Quote{}, false
}

// marketError returns err, the failure of a request of market data, as
// the tool's error: a 401 that Schwab sends once the client has a new
// token is an app without Schwab's Market Data product, since the login
// works, or the client would have said so.
func marketError(c *call, err error) error {
	if se, ok := errors.AsType[*schwab.Error](err); ok && se.Status == http.StatusUnauthorized && !errors.Is(err, schwab.ErrLoginExpired) {
		e := c.s.errorFor(codeMarketDataNotEnabled)
		e.detail = c.s.mask.schwabDetail(se)
		return e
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

// greek returns *p, or none for nil or -999, which Schwab sends for a
// figure that it does not have.
func greek(p *float64) Num {
	if p == nil || *p == -999 {
		return Num{}
	}
	return NumOf(p)
}

// millisInstant returns ms, Unix milliseconds, as an Instant, or nil for
// 0, which is none.
func millisInstant(ms int64) *Instant {
	return instantPtr(schwab.MillisTime(ms))
}

// quoteRowOf returns q, the quote that the symbol asked asked for, as a
// row of an answer.
func (c *call) quoteRowOf(q schwab.Quote, asked string, full bool) quoteRow {
	f := q.Quote
	if f == nil {
		f = &schwab.QuoteFigures{}
	}
	r := quoteRow{
		Symbol: Ident(q.Symbol), AssetType: identPtr(string(q.AssetMainType)), SubType: identPtr(q.AssetSubType),
		Delayed: !q.Realtime && !unread(q.Problems, "realtime", 0), Status: identPtr(f.SecurityStatus),
		Last: priceNonZero(f.LastPrice), ChangePct: NumOf(cmp.Or(f.NetPercentChange, f.FuturePercentChange)),
		Bid: priceNonZero(f.BidPrice), Ask: priceNonZero(f.AskPrice), Mark: priceNonZero(f.Mark),
		Open: priceNonZero(f.OpenPrice), High: priceNonZero(f.HighPrice), Low: priceNonZero(f.LowPrice),
		Volume: qtyAt(f.TotalVolume), TradeTime: millisInstant(f.TradeTime),
	}
	if q.Symbol == "" {
		r.Symbol = Ident(asked)
	} else if !strings.EqualFold(q.Symbol, asked) {
		r.Asked = new(Ident(asked))
	}
	if q.Quote != nil {
		if !unread(q.Problems, "quote.netChange", f.NetChange) {
			r.Change = lookup.PriceOf(f.NetChange)
		}
		if !unread(q.Problems, "quote.closePrice", f.ClosePrice) && f.ClosePrice != 0 {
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
			Underlying: identPtr(ref.Underlying), Strike: priceAt(ref.StrikePrice), Expiration: datePtr(ref.Expiration()),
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
		if occ, ok := schwab.ParseOCC(q.Symbol); ok {
			o.Underlying = cmp.Or(o.Underlying, identPtr(occ.Root))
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
		BidVenue: identPtr(f.BidMICID), AskVenue: identPtr(f.AskMICID), LastVenue: identPtr(f.LastMICID),
		MarkChange: priceAt(f.MarkChange), MarkChangePct: NumOf(f.MarkPercentChange),
		High52Weeks: priceNonZero(f.Week52High), Low52Weeks: priceNonZero(f.Week52Low),
		PostMarketChange: priceAt(f.PostMarketChange), PostMarketChangePct: NumOf(f.PostMarketPercentChange),
		Problems: []problem{},
	}
	for _, p := range q.Problems {
		d.Problems = append(d.Problems, problem{Path: Ident(p.Path), What: c.mask.free(p.What)})
	}
	if g := q.Regular; g != nil {
		d.Regular = &quoteRegular{
			Last: priceNonZero(&g.LastPrice), LastSize: lookup.QtyOf(g.LastSize), Change: lookup.PriceOf(g.NetChange),
			ChangePct: NumValue(g.PercentChange), TradeTime: millisInstant(g.TradeTime),
		}
	}
	if x := q.Extended; x != nil {
		d.Extended = &quoteExtended{
			Bid: priceNonZero(x.BidPrice), Ask: priceNonZero(x.AskPrice), Last: priceNonZero(x.LastPrice),
			Mark: priceNonZero(x.Mark), BidSize: qtyAt(x.BidSize), AskSize: qtyAt(x.AskSize), LastSize: qtyAt(x.LastSize),
			Volume: qtyAt(x.TotalVolume), QuoteTime: millisInstant(x.QuoteTime), TradeTime: millisInstant(x.TradeTime),
		}
	}
	if fu := q.Fundamental; fu != nil && q.AssetMainType != schwab.AssetIndex {
		day := func(t schwab.Date) *Date { return datePtr(t) }
		d.Fundamentals = &quoteFunds{
			PERatio: NumNonZero(fu.PERatio), EPS: NumNonZero(fu.EPS), DivYield: NumValue(fu.DivYield),
			DivAmount: lookup.PriceOf(fu.DivAmount), DivPayAmount: lookup.PriceOf(fu.DivPayAmount),
			DivExDate: day(schwab.DateOf(fu.DivExDate)), DivPayDate: day(schwab.DateOf(fu.DivPayDate)),
			NextDivExDate: day(schwab.DateOf(fu.NextDivExDate)), NextDivPayDate: day(schwab.DateOf(fu.NextDivPayDate)),
			DeclarationDate: day(schwab.DateOf(fu.DeclarationDate)), LastEarningsDate: day(schwab.DateOf(fu.LastEarningsDate)),
			AvgVolume10Days: lookup.QtyOf(fu.Avg10DaysVolume), AvgVolume1Year: lookup.QtyOf(fu.Avg1YearVolume),
			SharesOutstanding: qtyAt(fu.SharesOutstanding), FundLeverageFactor: NumNonZero(fu.FundLeverageFactor),
			FundStrategy: identPtr(fu.FundStrategy),
		}
		if fu.DivFreq != 0 {
			d.Fundamentals.DivFreq = new(fu.DivFreq)
		}
	}
	if q.Reference != nil {
		d.Reference = &quoteRef{
			CUSIP: identPtr(ref.CUSIP), Exchange: identPtr(ref.Exchange), ExchangeName: c.freeText(ref.ExchangeName),
			Shortable: ref.IsShortable, HardToBorrow: ref.IsHardToBorrow, HTBRate: NumOf(ref.HTBRate),
			HTBQuantity: qtyAt(ref.HTBQuantity), Optionable: ref.Optionable, OTCMarketTier: identPtr(ref.OTCMarketTier),
			Tradable: ref.IsTradable,
		}
	}
	if q.AssetMainType == schwab.AssetOption {
		d.Option = &quoteOptRef{
			Multiplier: qtyAt(ref.Multiplier), Deliverables: c.freeText(ref.Deliverables),
			ExerciseType: identPtr(ref.ExerciseType), SettlementType: identPtr(ref.SettlementType),
			ExpirationType: identPtr(ref.ExpirationType), DaysToExpiration: ref.DaysToExpiration,
			Rho: greek(f.Rho), TheoreticalValue: priceAt(f.TheoreticalOptionValue),
			IntrinsicValue: priceAt(f.MoneyIntrinsicValue), TimeValue: priceAt(f.TimeValue), PennyPilot: ref.IsPennyPilot,
		}
		if ref.LastTradingDay != 0 {
			d.Option.LastTradingDay = datePtr(schwab.DateInNewYork(schwab.MillisTime(ref.LastTradingDay)))
		}
	}
	if q.AssetMainType == schwab.AssetFuture {
		d.Future = &quoteFuture{
			Product: identPtr(ref.Product), Multiplier: qtyAt(ref.FutureMultiplier),
			SettlementPrice: priceNonZero(ref.FutureSettlementPrice), SettleTime: millisInstant(f.SettleTime),
			OpenInterest: qtyAt(f.OpenInterest), Tick: NumOf(f.Tick), TickAmount: NumOf(f.TickAmount),
			PriceFormat: identPtr(ref.FuturePriceFormat), Active: ref.FutureIsActive, QuotedInSession: f.QuotedInSession,
		}
		if ref.FutureExpirationDate != 0 {
			d.Future.Expiration = datePtr(schwab.DateInNewYork(schwab.MillisTime(ref.FutureExpirationDate)))
		}
	}
	return d
}
