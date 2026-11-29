package mcpserver

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/dterei/schwab-mcp/internal/lookup"
	"github.com/dterei/schwab-mcp/internal/mask"
	"github.com/dterei/schwab-mcp/internal/nytime"
	"github.com/dterei/schwab-mcp/internal/schwab"
)

// get_option_chain reads one underlying's option chain, always bounded: a
// strike count about the price, or one strike, and a window of
// expiration dates whose length the strike count bounds, since Schwab
// answers a chain that is too big, such as $SPX's whole, with an error.
// A page holds whole groups, the contracts of one expiration date and one
// root, in order; the next page asks Schwab again from the last group's
// date, and skips the groups up to it, so each page is as of its own
// call. Every symbol it shows is one that cannot hold an account number:
// the one asked passes get_quotes' checks, and a contract's or a root's
// that would not is null.
//
// get_option_expirations reads the expiration dates of an underlying's
// options, in one request: the list is short.

// The bounds of get_option_chain's strike count, in compact and in full
// detail, so that one group, the most strikes of one date and root, fits
// a page of 20,000 bytes: a compact strike row with a call and a put is
// about 400 bytes, and a full one about 1,500.
const (
	chainStrikesDefault = 10
	chainStrikesMax     = 40
	chainStrikesFull    = 12
	// chainDaysDefault is the days after from that to is when left out.
	chainDaysDefault = 30
	// chainTooBigTries is how many times a page halves its window when
	// Schwab answers that the chain is too big to send.
	chainTooBigTries = 2
)

// getOptionChainDef is get_option_chain's definition.
var getOptionChainDef = toolDef{
	name:  "get_option_chain",
	title: "Schwab option chain",
	description: "One underlying's options by expiration (date, days, root, kind) and strike: each row a call and a put with " +
		"bid, ask, last, mark, volume, open interest, implied volatility, delta, gamma, theta, vega and whether in the " +
		"money. Always bounded: strike_count strikes about the price, 10 by default, or one strike, over from to to, " +
		"today and 30 days on by default. detail full adds sizes, the day's range, change, rho, values, break-even, times, " +
		"contract terms and the underlying's quote. Paged: pass next_cursor back as cursor.",
	slot: true,
	args: map[string]argRule{
		"symbol": {desc: "The underlying, in any case: a stock's or fund's symbol, an index's with its $ ($SPX), a share " +
			"class with a slash (BRK/B, or BRK.B, which is sent so). Not an option's symbol.", maxLen: new(quoteSymbolMax)},
		"contract_type": {desc: "call, put or all (the default).", enum: []string{"call", "put", "all"}},
		"strike_count": {
			desc: fmt.Sprintf("The strikes of each expiration, about half below the underlying's price and half above, 1 to "+
				"%d, %d with detail full; %d when left out. Not with strike.", chainStrikesMax, chainStrikesFull, chainStrikesDefault),
			min: new(1.0), max: new(float64(chainStrikesMax)),
		},
		"strike": {desc: "One strike, exactly as Schwab lists it (272.5, not 272); the expirations without it are left out. " +
			"Not with strike_count.", min: new(0.001), max: new(1e7)},
		"from": {desc: "The first expiration date, a New York date, YYYY-MM-DD, not before today; today when left out."},
		"to": {desc: fmt.Sprintf("The last expiration date, included; %d days after from when left out. from to to spans at "+
			"most 1550 / strike_count days (155 at 10, 38 at 40), or %d with strike.", chainDaysDefault, schwab.MaxChainDays(0))},
		"detail": {desc: "compact (the default) or full, which adds each contract's sizes, the day's open, high, low and " +
			"previous close, change, rho, theoretical, intrinsic and time value, break-even, times and description; each " +
			"expiration's settlement, exercise style, last trading day, multiplier and deliverable; and the underlying's quote."},
	},
}

// getOptionChainIn is get_option_chain's arguments.
type getOptionChainIn struct {
	Symbol       string  `json:"symbol"`
	ContractType string  `json:"contract_type,omitempty"`
	StrikeCount  int     `json:"strike_count,omitempty"`
	Strike       float64 `json:"strike,omitempty"`
	From         string  `json:"from,omitempty"`
	To           string  `json:"to,omitempty"`
	Detail       string  `json:"detail,omitempty"`
	Cursor       string  `json:"cursor,omitempty"`
}

// getOptionChainOut is get_option_chain's answer.
type getOptionChainOut struct {
	envelope
	page
	cuts // a group's strikes, cut to fit the cap: a safety net only
	// Symbol is the underlying, as asked, upper-cased.
	Symbol Ident `json:"symbol"`
	// UnderlyingPrice is the price Schwab values the chain at, which the
	// strike count centers on; null on a chain without contracts.
	UnderlyingPrice lookup.Price `json:"underlying_price"`
	IsIndex         bool         `json:"is_index"`
	Delayed         bool         `json:"delayed"` // delayed quotes, not real-time ones
	// The window asked, after the defaults: the expiration dates, both
	// included; the side; and the strike count or the strike.
	From         Date         `json:"from"`
	To           Date         `json:"to"`
	ContractType Ident        `json:"contract_type"`
	StrikeCount  *int         `json:"strike_count"`
	Strike       lookup.Price `json:"strike"`
	// Expirations are this page's groups: one per expiration date and
	// root, by date and then root, so that $SPX's SPX and SPXW of one date
	// are two.
	Expirations []chainExpiration `json:"expirations"`
	Detail      *chainDetail      `json:"detail,omitempty"`
}

// dropRaw holds no raw JSON: get_option_chain sends none.
func (o *getOptionChainOut) dropRaw() bool { return false }

// lists returns each expiration's strikes.
func (o *getOptionChainOut) lists() []cuttable {
	var ls []cuttable
	for i := range o.Expirations {
		e := &o.Expirations[i]
		ls = append(ls, cuttable{
			path: fmt.Sprintf("expirations.%d.strikes", i), value: e.Strikes,
			count: func() int { return len(e.Strikes) }, keep: func(n int) { e.Strikes = e.Strikes[:n] },
		})
	}
	return ls
}

// cutHint says how to see the strikes that were cut.
func (o *getOptionChainOut) cutHint() string {
	return "Ask for fewer strikes (strike_count) to see each expiration whole."
}

// A chainExpiration is the contracts of one expiration date and root.
type chainExpiration struct {
	Date *Date `json:"date"` // the New York date; null when Schwab's could not be read
	// Days is Schwab's count of calendar days to it, from the day it
	// answered: 0 on the day itself.
	Days *int   `json:"days"`
	Root *Ident `json:"root"` // AAPL; SPX or SPXW for $SPX
	// Kind is monthly (Schwab's S), weekly (W, dailies too), quarterly
	// (Q), end_of_month (M), or another code as Schwab sent it.
	Kind    *Ident                 `json:"kind"`
	Strikes []chainStrike          `json:"strikes"` // ascending
	Detail  *chainExpirationDetail `json:"detail,omitempty"`
}

// chainExpirationDetail is what detail full adds to an expiration: its
// contracts' terms, as its first contract has them.
type chainExpirationDetail struct {
	Settlement     *Ident     `json:"settlement"` // PM, or AM for the opening price, as $SPX's SPX monthlies
	Exercise       *Ident     `json:"exercise"`   // american or european
	LastTradingDay *Date      `json:"last_trading_day"`
	Multiplier     lookup.Qty `json:"multiplier"`
	Deliverable    *FreeText  `json:"deliverable"` // such as "100 AAPL"
	NonStandard    *bool      `json:"non_standard"`
}

// A chainStrike is one strike of an expiration: its call and its put,
// each null when not asked for or not listed.
type chainStrike struct {
	Strike lookup.Price   `json:"strike"`
	Call   *chainContract `json:"call"`
	Put    *chainContract `json:"put"`
}

// A chainContract is one contract's quote. Prices are per share. Schwab's
// 0 for a price it has none of, as for a contract never traded or never
// quoted, and its -999 for a greek or volatility it has none of, are null;
// a greek of 0 is real.
type chainContract struct {
	// Symbol is the OCC symbol, AAPL  261218C00200000; null for one that
	// could hold an account number.
	Symbol       *Ident               `json:"symbol"`
	Bid          lookup.Price         `json:"bid"`
	Ask          lookup.Price         `json:"ask"`
	Last         lookup.Price         `json:"last"`
	Mark         lookup.Price         `json:"mark"`
	Volume       lookup.Qty           `json:"volume"` // contracts traded today
	OpenInterest lookup.Qty           `json:"open_interest"`
	IV           Num                  `json:"iv"` // implied volatility, in percent
	Delta        Num                  `json:"delta"`
	Gamma        Num                  `json:"gamma"`
	Theta        Num                  `json:"theta"`
	Vega         Num                  `json:"vega"`
	ITM          *bool                `json:"itm"` // in the money
	Detail       *chainContractDetail `json:"detail,omitempty"`
}

// chainContractDetail is what detail full adds to a contract.
type chainContractDetail struct {
	Description *FreeText  `json:"description"` // Schwab's, AAPL 12/18/2026 200.00 C
	BidSize     lookup.Qty `json:"bid_size"`
	AskSize     lookup.Qty `json:"ask_size"`
	LastSize    lookup.Qty `json:"last_size"`
	// The day's open, high and low, and the previous close, prev_close as
	// get_quotes names it; null when Schwab has none, as before a trade of
	// the day or for a new strike.
	Open      lookup.Price `json:"open"`
	High      lookup.Price `json:"high"`
	Low       lookup.Price `json:"low"`
	PrevClose lookup.Price `json:"prev_close"`
	// Change and MarkChange are from the previous close, in dollars and
	// percent; null without one.
	Change        lookup.Price `json:"change"`
	ChangePct     Num          `json:"change_pct"`
	MarkChange    lookup.Price `json:"mark_change"`
	MarkChangePct Num          `json:"mark_change_pct"`
	Rho           Num          `json:"rho"`
	// TheoreticalValue is Schwab's model value, at a volatility of 29%;
	// IntrinsicValue is signed, negative out of the money; TimeValue is the
	// last trade, which may be stale, less the intrinsic value floored at
	// 0; both TimeValue and BreakEven are null for a contract never quoted.
	TheoreticalValue lookup.Price `json:"theoretical_value"`
	IntrinsicValue   lookup.Price `json:"intrinsic_value"`
	TimeValue        lookup.Price `json:"time_value"`
	BreakEven        lookup.Price `json:"break_even"` // the strike plus the mark for a call, less it for a put
	High52Weeks      lookup.Price `json:"high_52_weeks"`
	Low52Weeks       lookup.Price `json:"low_52_weeks"`
	QuoteTime        *Instant     `json:"quote_time"`
	TradeTime        *Instant     `json:"trade_time"`
	PennyPilot       *bool        `json:"penny_pilot"`
	Mini             *bool        `json:"mini"`
}

// chainDetail is what detail full adds to the chain.
type chainDetail struct {
	InterestRate  Num        `json:"interest_rate"`  // in percent, behind Schwab's model values
	DividendYield Num        `json:"dividend_yield"` // in percent; null when Schwab has none
	Contracts     lookup.Qty `json:"contracts"`      // Schwab's count of the contracts it sent for this page's request
	AssetType     *Ident     `json:"asset_type"`     // EQUITY or INDEX
	SubType       *Ident     `json:"sub_type"`       // COE, ETF, ...
	// Underlying is the underlying's quote; null when Schwab sent none.
	Underlying *chainUnderlying `json:"underlying"`
	Problems   []problem        `json:"problems"`
}

// chainUnderlying is the quote of a chain's underlying. An index's bid,
// ask, mark and mark changes are null, as in get_quotes, since Schwab's
// are no market, and so are its sizes of 0.
type chainUnderlying struct {
	Description   *FreeText    `json:"description"`
	Exchange      *FreeText    `json:"exchange"` // a name, such as NASDAQ or NYSE Arca
	Bid           lookup.Price `json:"bid"`
	Ask           lookup.Price `json:"ask"`
	Last          lookup.Price `json:"last"`
	Mark          lookup.Price `json:"mark"`
	BidSize       lookup.Qty   `json:"bid_size"`
	AskSize       lookup.Qty   `json:"ask_size"`
	Change        lookup.Price `json:"change"`
	ChangePct     Num          `json:"change_pct"`
	Open          lookup.Price `json:"open"`
	High          lookup.Price `json:"high"`
	Low           lookup.Price `json:"low"`
	PrevClose     lookup.Price `json:"prev_close"` // the previous close, as get_quotes names it
	Volume        lookup.Qty   `json:"volume"`
	High52Weeks   lookup.Price `json:"high_52_weeks"`
	Low52Weeks    lookup.Price `json:"low_52_weeks"`
	QuoteTime     *Instant     `json:"quote_time"`
	TradeTime     *Instant     `json:"trade_time"`
	Delayed       bool         `json:"delayed"`
	MarkChange    lookup.Price `json:"mark_change"`
	MarkChangePct Num          `json:"mark_change_pct"`
}

// chainArgs are get_option_chain's canonical arguments, whose digest a
// cursor holds.
type chainArgs struct {
	Symbol       string  `json:"symbol"`
	ContractType string  `json:"contract_type"`
	StrikeCount  int     `json:"strike_count"`
	Strike       float64 `json:"strike"`
	From         string  `json:"from"`
	To           string  `json:"to"`
	Detail       string  `json:"detail"`
}

// chainKey is where a page of get_option_chain ended: the date to ask
// Schwab from, and the root of the last group of that date sent, or ""
// for none.
type chainKey struct {
	Date string `json:"d"`
	Root string `json:"r"`
}

// shareClass is a share class written with a dot, BRK.B, which Schwab's
// chains take only with a slash.
var shareClass = regexp.MustCompile(`^[A-Z]{1,5}\.[A-Z]{1,2}$`)

// underlyingOf returns s, an underlying's symbol as asked, checked as
// get_quotes checks a symbol, upper-cased, with a share class's dot made a
// slash, or the error that names arg, the argument, without quoting it.
func (c *call) underlyingOf(ctx context.Context, s, arg string) (string, error) {
	symbols, err := c.quoteSymbolsOf(ctx, []string{s})
	if te, ok := errors.AsType[*toolErr](err); ok && te.code == codeBadArgument {
		return "", c.failf(codeBadArgument, "%s must have a letter, hold only letters, digits, spaces and $ / . _ -, and no "+
			"account number, nor 8 or more digits in a row or in groups.", Ident(arg))
	} else if err != nil {
		return "", err
	}
	symbol := symbols[0]
	if isOCC(symbol) || strings.Contains(symbol, " ") {
		return "", c.failf(codeBadArgument, "%s takes an underlying's symbol, such as AAPL or $SPX, not an option's.", Ident(arg))
	}
	if shareClass.MatchString(symbol) {
		symbol = strings.Replace(symbol, ".", "/", 1)
	}
	return symbol, nil
}

// chainArgsOf checks in, get_option_chain's arguments beyond the cursor,
// and applies their defaults. Its errors never quote a value.
func (c *call) chainArgsOf(ctx context.Context, in getOptionChainIn) (chainArgs, error) {
	symbol, err := c.underlyingOf(ctx, in.Symbol, "symbol")
	if err != nil {
		return chainArgs{}, err
	}
	a := chainArgs{Symbol: symbol, ContractType: cmp.Or(in.ContractType, "all"), Detail: cmp.Or(in.Detail, "compact")}
	most := chainStrikesMax
	if a.Detail == "full" {
		most = chainStrikesFull
	}
	switch {
	case in.Strike != 0 && in.StrikeCount != 0:
		return a, c.failf(codeBadArgument, "strike_count and strike: give one or the other, since Schwab ignores a strike "+
			"beside a strike count.")
	case in.Strike != 0:
		if math.IsNaN(in.Strike) || in.Strike <= 0 {
			return a, c.failf(codeBadArgument, "strike takes a positive price.")
		}
		a.Strike = in.Strike
	case in.StrikeCount > most:
		return a, c.failf(codeBadArgument, "strike_count takes 1 to %d with detail %s; ask for fewer strikes.", most, Ident(a.Detail))
	default:
		a.StrikeCount = cmp.Or(in.StrikeCount, min(chainStrikesDefault, most))
	}
	today := nytime.DateOf(c.now)
	from := today
	if in.From != "" {
		if _, ok := dayOf(nytime.Date(in.From)); !ok {
			return a, c.failf(codeBadArgument, "from takes a New York date, YYYY-MM-DD.")
		}
		from = nytime.Date(in.From)
	}
	to := addDays(from, chainDaysDefault)
	if in.To != "" {
		if _, ok := dayOf(nytime.Date(in.To)); !ok {
			return a, c.failf(codeBadArgument, "to takes a New York date, YYYY-MM-DD.")
		}
		to = nytime.Date(in.To)
	}
	days := schwab.MaxChainDays(a.StrikeCount)
	switch {
	case from < today:
		return a, c.failf(codeBadArgument, "from comes before today, %s in New York; Schwab lists no expiration past.", Ident(today))
	case to < from:
		return a, c.failf(codeBadArgument, "to comes before from; from takes the first expiration date, to the last.")
	case daysFrom(from, to)+1 > days:
		return a, c.failf(codeBadArgument, "to: one call spans at most %d days of expirations at %s; ask for fewer days, "+
			"or fewer strikes.", days, Ident(chainBound(a)))
	}
	a.From, a.To = string(from), string(to)
	return a, nil
}

// chainBound names a's bound, for an error.
func chainBound(a chainArgs) string {
	if a.StrikeCount == 0 {
		return "one strike"
	}
	return fmt.Sprintf("%d strikes", a.StrikeCount)
}

// getOptionChain answers get_option_chain: one request to Schwab for the
// page's window, grouped by expiration date and root, and as many whole
// groups as fit the page.
func getOptionChain(ctx context.Context, c *call, in getOptionChainIn) (getOptionChainOut, error) {
	args, err := c.chainArgsOf(ctx, in)
	if err != nil {
		return getOptionChainOut{}, err
	}
	start, after := nytime.Date(args.From), chainKey{}
	if in.Cursor != "" {
		if err := c.readCursor(in.Cursor, args, &after); err != nil {
			return getOptionChainOut{}, err
		}
		if d := nytime.Date(after.Date); after.Date == "" || d < start || d > nytime.Date(args.To) {
			return getOptionChainOut{}, c.badCursor()
		}
		start = nytime.Date(after.Date)
	}
	full := args.Detail == "full"
	q := schwab.ChainQuery{
		Symbol: args.Symbol, ContractType: strings.ToUpper(args.ContractType), StrikeCount: args.StrikeCount, Strike: args.Strike,
		From: max(start, nytime.DateOf(c.now)), To: nytime.Date(args.To), IncludeUnderlyingQuote: full,
	}
	chain, err := c.askChain(ctx, &q)
	if err != nil {
		return getOptionChainOut{}, err
	}
	out := getOptionChainOut{
		envelope: envelope{Source: sourceSchwab}, page: page{Complete: true},
		Symbol: Ident(args.Symbol), IsIndex: chain.IsIndex, Delayed: chain.IsDelayed,
		From: Date(args.From), To: Date(args.To), ContractType: Ident(args.ContractType), Expirations: []chainExpiration{},
	}
	if chain.UnderlyingPrice != 0 && !chainUnread(chain.Problems, "underlyingPrice", chain.UnderlyingPrice) {
		out.UnderlyingPrice = lookup.PriceOf(chain.UnderlyingPrice)
	}
	if args.StrikeCount > 0 {
		out.StrikeCount = new(args.StrikeCount)
	} else {
		out.Strike = lookup.PriceOf(args.Strike)
	}
	groups, err := c.chainGroups(ctx, chain, args, full)
	if err != nil {
		return getOptionChainOut{}, err
	}
	groups = slices.DeleteFunc(groups, func(g chainGroup) bool {
		return g.date < start || g.date == start && after.Root != "" && g.root <= after.Root
	})
	if full {
		out.Detail = c.chainDetailOf(chain)
	}
	if chain.IsDelayed {
		c.warn("delayed", "Schwab sent delayed quotes, not real-time ones, of %s's options.", Ident(args.Symbol))
	}
	if len(chain.Problems) > 0 {
		c.warnProblems("the option chain", [][]schwab.Problem{chain.Problems}, "a figure that could not be read is null")
	}
	if len(groups) == 0 && in.Cursor == "" && q.To == nytime.Date(args.To) {
		c.warnNoContracts(args)
	}
	sizes := make([]int, len(groups))
	for i, g := range groups {
		b, err := encode(g.row)
		if err != nil {
			return getOptionChainOut{}, err
		}
		sizes[i] = len(b)
	}
	out.AsOf, out.Warnings = instantOf(c.now), slices.Clone(c.warnings)
	fixed, err := encode(out)
	if err != nil {
		return getOptionChainOut{}, err
	}
	n := c.pageRows(len(fixed), sizes, len(sizes))
	for _, g := range groups[:n] {
		out.Expirations = append(out.Expirations, g.row)
	}
	var next *chainKey
	switch {
	case n < len(groups):
		next = &chainKey{Date: string(groups[n-1].date), Root: groups[n-1].root}
	case q.To < nytime.Date(args.To):
		// The window was halved, and the rest of it is still to ask for.
		next = &chainKey{Date: string(addDays(q.To, 1))}
	}
	if next != nil {
		if out.NextCursor, err = c.newCursor(args, *next); err != nil {
			return getOptionChainOut{}, err
		}
	}
	return out, nil
}

// askChain asks Schwab for q's chain. Should Schwab answer that it is too
// big to send, it halves q's window, at most chainTooBigTries times, and
// asks again; q ends as asked. Its errors are the tool's.
func (c *call) askChain(ctx context.Context, q *schwab.ChainQuery) (schwab.OptionChain, error) {
	for try := 0; ; try++ {
		chain, err := ask(ctx, c, func(cl *schwab.Client) (schwab.OptionChain, error) { return cl.OptionChain(ctx, *q) })
		if err == nil {
			return chain, nil
		}
		if !errors.Is(err, schwab.ErrResponseTooBig) {
			return schwab.OptionChain{}, symbolError(c, err)
		}
		days := daysFrom(q.From, q.To)
		if try == chainTooBigTries || days == 0 {
			return schwab.OptionChain{}, c.failf(codeTooBig, "Schwab found the chain of %s too big to send, even over %d days of "+
				"expirations; ask for fewer strikes (strike_count), or fewer days (to).", Ident(q.Symbol), days+1)
		}
		q.To = addDays(q.From, days/2)
	}
}

// symbolError returns err, the failure of a request of market data about
// one symbol, as the tool's error: market_data_not_enabled as marketError
// says, and Schwab's 400 and 404, which it gives a symbol it does not
// know, as bad_argument and not_found, with Schwab's detail.
func symbolError(c *call, err error) error {
	err = marketError(c, err)
	for e := err; e != nil; e = errors.Unwrap(e) {
		se, ok := e.(*schwab.Error) //nolint:errorlint // single wraps only, as marketError
		if !ok {
			continue
		}
		te := &toolErr{detail: c.s.mask.schwabDetail(se)}
		switch se.Status {
		case http.StatusBadRequest:
			te.code, te.msg = codeBadArgument, c.mask.compose("Schwab refused the request: it does not know the symbol, or "+
				"takes no such date. An index takes a $, as $SPX, and a share class a slash, as BRK/B.")
		case http.StatusNotFound:
			te.code, te.msg = codeNotFound, c.mask.compose("Schwab does not know the symbol. An index takes a $, as $SPX, "+
				"and a share class a slash, as BRK/B.")
		default:
			return err
		}
		return te
	}
	return err
}

// warnNoContracts says why the first page holds no contract. Schwab's
// chain without contracts has sent an underlying price of 0 for a window
// without an expiration as for a symbol without options, so nothing in it
// tells the two apart; a query of one strike may also name a strike not
// listed.
func (c *call) warnNoContracts(args chainArgs) {
	if args.StrikeCount == 0 {
		c.warn("no_contracts", "Schwab sent no contract of %s at that strike from %s to %s: it lists no such strike, "+
			"no options on the symbol, or none that expire in these days. Give a strike exactly as listed, or a "+
			"strike_count; get_option_expirations lists the dates.", Ident(args.Symbol), Ident(args.From), Ident(args.To))
		return
	}
	c.warn("no_contracts", "Schwab sent no contract of %s from %s to %s: it lists no options on the symbol, or none "+
		"that expire in these days; get_option_expirations lists the dates.", Ident(args.Symbol), Ident(args.From), Ident(args.To))
}

// A chainGroup is one expiration date and root of a chain, as a row.
type chainGroup struct {
	date nytime.Date
	root string
	row  chainExpiration
}

// The key paths of a chain's maps, under which the contracts' problems
// come.
const (
	callsPath = "callExpDateMap"
	putsPath  = "putExpDateMap"
)

// chainGroups returns chain's contracts as rows, one per expiration date
// and root, by date and then root, each with its strikes ascending, at
// most args' strike count of them, those nearest the price. A contract's
// symbol and root are checked as an asked symbol is, against the account
// numbers of Schwab and the store, which it reads first when there are
// contracts.
func (c *call) chainGroups(ctx context.Context, chain schwab.OptionChain, args chainArgs, full bool) ([]chainGroup, error) {
	if len(chain.Contracts()) > 0 {
		if _, err := c.accounts.learn(ctx, c); err != nil {
			return nil, err
		}
	}
	type at struct {
		date nytime.Date
		root string
	}
	byKey := map[at]*chainGroup{}
	strikes := map[at]map[float64]*chainStrike{}
	var order []at
	for i, side := range [][]schwab.OptionExpiration{chain.Calls, chain.Puts} {
		path := callsPath
		if i == 1 {
			path = putsPath
		}
		for _, e := range side {
			for _, st := range e.Strikes {
				for _, k := range st.Contracts {
					date := e.Date
					if date == "" {
						date = k.Day()
					}
					if date == "" {
						// Neither its key nor the contract says when it
						// expires, which the problems say: it has no place in
						// the window or on a page.
						continue
					}
					// A root that could hold an account number is none, and
					// never goes into a cursor.
					root := ""
					if occ, ok := schwab.ParseOCC(k.Symbol); c.safeRoot(k.OptionRoot) != nil {
						root = k.OptionRoot
					} else if ok && c.safeRoot(occ.Root) != nil {
						root = occ.Root
					}
					key := at{date, cmp.Or(root, args.Symbol)}
					if _, ok := byKey[key]; !ok {
						g := &chainGroup{date: date, root: key.root, row: c.chainExpirationOf(chain, e, k, path, full)}
						g.row.Date = new(Date(date))
						if root != "" {
							g.row.Root = new(Ident(root))
						}
						byKey[key], strikes[key] = g, map[float64]*chainStrike{}
						order = append(order, key)
					}
					strike := st.Strike
					if st.Key == "" || strike == 0 {
						strike = k.StrikePrice
					}
					row, ok := strikes[key][strike]
					if !ok {
						row = &chainStrike{Strike: lookup.PriceOf(strike)}
						strikes[key][strike] = row
					}
					contract := c.chainContractOf(chain.Problems, path, k, full)
					if i == 0 && row.Call == nil {
						row.Call = contract
					} else if i == 1 && row.Put == nil {
						row.Put = contract
					}
				}
			}
		}
	}
	slices.SortFunc(order, func(a, b at) int { return cmp.Or(cmp.Compare(a.date, b.date), cmp.Compare(a.root, b.root)) })
	groups := make([]chainGroup, len(order))
	for i, key := range order {
		g := byKey[key]
		values := keptStrikes(slices.Collect(mapsKeys(strikes[key])), args.StrikeCount, chain.UnderlyingPrice)
		g.row.Strikes = []chainStrike{}
		for _, v := range values {
			g.row.Strikes = append(g.row.Strikes, *strikes[key][v])
		}
		groups[i] = *g
	}
	return groups, nil
}

// mapsKeys yields the keys of m.
func mapsKeys[K comparable, V any](m map[K]V) func(yield func(K) bool) {
	return func(yield func(K) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// keptStrikes returns values, the strikes of one group, ascending: every
// one for a query of one strike, or else the count nearest price, as a
// safety net under Schwab's own count, since it counts the strikes of a
// date, not of a root.
func keptStrikes(values []float64, count int, price float64) []float64 {
	if count > 0 && len(values) > count {
		slices.SortFunc(values, func(a, b float64) int {
			return cmp.Or(cmp.Compare(math.Abs(a-price), math.Abs(b-price)), cmp.Compare(a, b))
		})
		values = values[:count]
	}
	slices.Sort(values)
	return values
}

// expirationKinds are the words of Schwab's expiration types.
var expirationKinds = map[string]string{"S": "monthly", "W": "weekly", "Q": "quarterly", "M": "end_of_month"}

// schwabWord is one of Schwab's codes, which a row may show as it was
// sent: capitals and underscores, such as S, COE or MUTUAL_FUND.
var schwabWord = regexp.MustCompile(`^[A-Z][A-Z_]{0,30}$`)

// codeWord returns code as words gives it, or as it was sent when it is
// one of Schwab's codes and words has none, or nil.
func codeWord(words map[string]string, code string) *Ident {
	if w, ok := words[code]; ok {
		return new(Ident(w))
	}
	if schwabWord.MatchString(code) {
		return new(Ident(code))
	}
	return nil
}

// chainExpirationOf returns the row of an expiration of chain, e, whose
// first contract is k, under the map at path, without its strikes.
func (c *call) chainExpirationOf(chain schwab.OptionChain, e schwab.OptionExpiration, k schwab.OptionContract, path string, full bool) chainExpiration {
	row := chainExpiration{Kind: codeWord(expirationKinds, k.ExpirationType)}
	if e.Date != "" {
		row.Days = new(e.Days)
	} else if !chainUnread(chain.Problems, path+".daysToExpiration", float64(k.DaysToExpiration)) {
		row.Days = new(int(k.DaysToExpiration))
	}
	if !full {
		return row
	}
	d := &chainExpirationDetail{
		Settlement:  codeWord(map[string]string{"P": "PM", "A": "AM"}, k.SettlementType),
		Multiplier:  readChainQty(chain.Problems, path+".multiplier", k.Multiplier),
		Deliverable: c.freeText(k.DeliverableNote),
	}
	switch k.ExerciseType {
	case "A":
		d.Exercise = new(Ident("american"))
	case "E":
		d.Exercise = new(Ident("european"))
	}
	if k.LastTradingDay != 0 {
		d.LastTradingDay = datePtr(schwab.DateInNewYork(schwab.MillisTime(k.LastTradingDay)))
	}
	if !chainUnread(chain.Problems, path+".nonStandard", 0) {
		d.NonStandard = new(k.NonStandard)
	}
	row.Detail = d
	return row
}

// chainUnread reports whether v, a figure of a chain's contract at path,
// with the chain's problems ps, may not be what Schwab sent: a 0 with a
// problem at its path, or any figure of a chain that could not be read.
// Unlike unread, a problem of a map, such as a key sent twice, leaves its
// contracts' figures read.
func chainUnread(ps []schwab.Problem, path string, v float64) bool {
	for _, p := range ps {
		if p.Path == path && v == 0 || p.Path == "" {
			return true
		}
	}
	return false
}

// readChainQty returns v, a chain's figure at path, as a quantity, or
// none when it is unread.
func readChainQty(ps []schwab.Problem, path string, v float64) lookup.Qty {
	if chainUnread(ps, path, v) {
		return lookup.Qty{}
	}
	return lookup.QtyOf(v)
}

// readChainPrice returns v as a price, or none when it is unread.
func readChainPrice(ps []schwab.Problem, path string, v float64) lookup.Price {
	if chainUnread(ps, path, v) {
		return lookup.Price{}
	}
	return lookup.PriceOf(v)
}

// chainFigure returns v, a contract's greek, volatility or ratio, or none
// when it is unread or -999, which Schwab sends for none. Schwab's -0.0,
// as on a deep put's delta, is 0.
func chainFigure(ps []schwab.Problem, path string, v float64) Num {
	if v == -999 || chainUnread(ps, path, v) {
		return Num{}
	}
	if v == 0 {
		v = 0 // not -0
	}
	return NumValue(v)
}

// nonZero returns v as a price, or none for 0, which Schwab sends in
// market data for a price it has none of.
func nonZero(v float64) lookup.Price { return priceNonZero(&v) }

// chainContractOf returns k, a contract of the map at path of a chain with
// the problems ps, as a row.
func (c *call) chainContractOf(ps []schwab.Problem, path string, k schwab.OptionContract, full bool) *chainContract {
	r := &chainContract{
		Symbol: c.safeSymbol(k.Symbol), Bid: nonZero(k.Bid), Ask: nonZero(k.Ask), Last: nonZero(k.Last), Mark: nonZero(k.Mark),
		Volume: readChainQty(ps, path+".totalVolume", k.TotalVolume), OpenInterest: readChainQty(ps, path+".openInterest", k.OpenInterest),
		IV: chainFigure(ps, path+".volatility", k.Volatility), Delta: chainFigure(ps, path+".delta", k.Delta),
		Gamma: chainFigure(ps, path+".gamma", k.Gamma), Theta: chainFigure(ps, path+".theta", k.Theta),
		Vega: chainFigure(ps, path+".vega", k.Vega),
	}
	if !chainUnread(ps, path+".inTheMoney", 0) {
		r.ITM = new(k.InTheMoney)
	}
	if !full {
		return r
	}
	d := &chainContractDetail{
		Description: c.freeText(k.Description), BidSize: readChainQty(ps, path+".bidSize", k.BidSize),
		AskSize: readChainQty(ps, path+".askSize", k.AskSize), LastSize: readChainQty(ps, path+".lastSize", k.LastSize),
		Open: nonZero(k.OpenPrice), High: nonZero(k.HighPrice), Low: nonZero(k.LowPrice), PrevClose: nonZero(k.ClosePrice),
		Rho:            chainFigure(ps, path+".rho", k.Rho),
		IntrinsicValue: readChainPrice(ps, path+".intrinsicValue", k.IntrinsicValue),
		High52Weeks:    nonZero(k.High52Week), Low52Weeks: nonZero(k.Low52Week),
		QuoteTime: millisInstant(k.QuoteTimeInLong), TradeTime: millisInstant(k.TradeTimeInLong),
	}
	if k.ClosePrice != 0 {
		// Against no previous close, Schwab's changes are nonsense.
		d.Change, d.ChangePct = readChainPrice(ps, path+".netChange", k.NetChange), chainFigure(ps, path+".percentChange", k.PercentChange)
		d.MarkChange = readChainPrice(ps, path+".markChange", k.MarkChange)
		d.MarkChangePct = chainFigure(ps, path+".markPercentChange", k.MarkPercentChange)
	}
	if v := k.TheoreticalOptionValue; v != -1 && v != -999 && !chainUnread(ps, path+".theoreticalOptionValue", v) {
		d.TheoreticalValue = lookup.PriceOf(v)
	}
	if k.QuoteTimeInLong != 0 {
		// Of a contract never quoted, Schwab's time value is the intrinsic
		// value's opposite, and its break-even the strike.
		d.TimeValue = readChainPrice(ps, path+".timeValue", k.TimeValue)
		if b := k.BreakEven; b != nil && *b > 0 {
			d.BreakEven = lookup.PriceOf(*b)
		}
	}
	if !chainUnread(ps, path+".pennyPilot", 0) {
		d.PennyPilot = new(k.PennyPilot)
	}
	if !chainUnread(ps, path+".mini", 0) {
		d.Mini = new(k.Mini)
	}
	r.Detail = d
	return r
}

// safeSymbol returns s, a symbol that Schwab sent, as an Ident, or nil for
// "" and for one that get_quotes would not take as asked: of other
// characters, or that could hold an account number, as mask.Text reads
// one outside an OCC symbol's strike, or one that the server knows.
func (c *call) safeSymbol(s string) *Ident {
	if s == "" || len(s) > quoteSymbolMax || !quoteSymbolChars.MatchString(s) || mayHoldNumber(s) || c.mask.known.Contains(s) {
		return nil
	}
	return new(Ident(s))
}

// safeRoot returns s, an option root that Schwab sent, as safeSymbol
// does, or nil for one that holds a space, as no root does, or digits that
// could be an account number's anywhere: a root is no OCC symbol, whose
// strike safeSymbol passes over, so that the masker alone, without the
// numbers the server knows, keeps a planted one out.
func (c *call) safeRoot(s string) *Ident {
	if strings.ContainsRune(s, ' ') || mask.Text(s) != s {
		return nil
	}
	return c.safeSymbol(s)
}

// chainDetailOf returns what detail full adds to the answer of chain.
func (c *call) chainDetailOf(chain schwab.OptionChain) *chainDetail {
	ps := chain.Problems
	d := &chainDetail{
		InterestRate: chainFigure(ps, "interestRate", chain.InterestRate),
		Contracts:    readChainQty(ps, "numberOfContracts", chain.NumberOfContracts),
		AssetType:    codeWord(nil, string(chain.AssetMainType)), SubType: codeWord(nil, chain.AssetSubType),
		Problems: []problem{},
	}
	if y := chain.DividendYield; y != nil && *y != -1 {
		d.DividendYield = NumValue(*y)
	}
	for _, p := range ps {
		d.Problems = append(d.Problems, problem{Path: Ident(p.Path), What: c.mask.free(p.What)})
	}
	if u := chain.Underlying; u != nil {
		index := chain.IsIndex
		size := func(v float64) lookup.Qty {
			if index && v == 0 {
				return lookup.Qty{}
			}
			return lookup.QtyOf(v)
		}
		d.Underlying = &chainUnderlying{
			Description: c.freeText(u.Description), Exchange: c.freeText(u.ExchangeName),
			Bid: nonZero(u.Bid), Ask: nonZero(u.Ask), Last: nonZero(u.Last), Mark: nonZero(u.Mark),
			BidSize: size(u.BidSize), AskSize: size(u.AskSize),
			Change: readChainPrice(ps, "underlying.change", u.Change), ChangePct: chainFigure(ps, "underlying.percentChange", u.PercentChange),
			MarkChange:    readChainPrice(ps, "underlying.markChange", u.MarkChange),
			MarkChangePct: chainFigure(ps, "underlying.markPercentChange", u.MarkPercentChange),
			Open:          nonZero(u.OpenPrice), High: nonZero(u.HighPrice), Low: nonZero(u.LowPrice), PrevClose: nonZero(u.Close),
			Volume:      readChainQty(ps, "underlying.totalVolume", u.TotalVolume),
			High52Weeks: nonZero(u.FiftyTwoWeekHigh), Low52Weeks: nonZero(u.FiftyTwoWeekLow),
			QuoteTime: millisInstant(u.QuoteTime), TradeTime: millisInstant(u.TradeTime), Delayed: u.Delayed,
		}
		if index {
			// An index is quoted without a market, as get_quotes shows it:
			// Schwab's bid and ask lie tens of points about its last, its
			// mark is its last, and its mark's change has been 0 beside a
			// change of 21.
			x := d.Underlying
			x.Bid, x.Ask, x.Mark, x.MarkChange, x.MarkChangePct = lookup.Price{}, lookup.Price{}, lookup.Price{}, lookup.Price{}, Num{}
		}
	}
	return d
}

// getOptionExpirationsDef is get_option_expirations' definition.
var getOptionExpirationsDef = toolDef{
	name:  "get_option_expirations",
	title: "Schwab option expirations",
	description: "The expiration dates of the listed options on one underlying (a stock, an ETF, or an index as $SPX), " +
		"soonest first: each date's days to expiration as Schwab counts them, its kind (monthly, on the third Friday or " +
		"the Thursday before a holiday; weekly, dailies too; quarterly; end_of_month), settlement (PM, or AM on the " +
		"opening price), option roots (such as SPX and SPXW) and whether the series is standard. from (today by default) " +
		"and to filter the dates. detail full adds each weekday and Schwab's code.",
	slot: true,
	args: map[string]argRule{
		"symbol": {desc: "The underlying, in any case: a stock's or fund's symbol, an index's with its $ ($SPX), a share " +
			"class with a slash (BRK/B, or BRK.B, which is sent so).", maxLen: new(quoteSymbolMax)},
		"from":   {desc: "The first date to list, a New York date, YYYY-MM-DD; today when left out, which drops a date past."},
		"to":     {desc: "The last date to list, included; every date from from on when left out."},
		"detail": {desc: "compact (the default) or full, which adds each date's weekday and Schwab's code of its kind."},
	},
}

// getOptionExpirationsIn is get_option_expirations' arguments.
type getOptionExpirationsIn struct {
	Symbol string `json:"symbol"`
	From   string `json:"from,omitempty"`
	To     string `json:"to,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// getOptionExpirationsOut is get_option_expirations' answer.
type getOptionExpirationsOut struct {
	envelope
	cuts               // the expirations, cut to fit the cap: a safety net only
	Symbol Ident       `json:"symbol"` // as asked, upper-cased
	From   Date        `json:"from"`   // the dates listed, after the default
	To     *Date       `json:"to"`     // null for every date from from on
	Roots  []Ident     `json:"roots"`  // every root listed, in order of first appearance; [] for none
	List   []expiryRow `json:"expirations"`
}

// dropRaw holds no raw JSON: get_option_expirations sends none.
func (o *getOptionExpirationsOut) dropRaw() bool { return false }

// lists returns the expirations.
func (o *getOptionExpirationsOut) lists() []cuttable {
	return []cuttable{{
		path: "expirations", value: o.List,
		count: func() int { return len(o.List) }, keep: func(n int) { o.List = o.List[:n] },
	}}
}

// An expiryRow is one expiration date.
type expiryRow struct {
	Date *Date `json:"date"` // the New York date; null when it could not be read
	// Days is Schwab's count of calendar days to it, from the day it
	// answered: 0 on the day itself; null when it could not be read.
	Days       *int         `json:"days"`
	Kind       *Ident       `json:"kind"`       // monthly, weekly, quarterly, end_of_month, or Schwab's code
	Settlement *Ident       `json:"settlement"` // PM, or AM
	Roots      []Ident      `json:"roots"`      // such as AAPL, or SPXW; [] for none
	Standard   *bool        `json:"standard"`   // a series with a standard deliverable
	Detail     *expiryExtra `json:"detail,omitempty"`
}

// expiryExtra is what detail full adds to an expiration.
type expiryExtra struct {
	Weekday *Ident `json:"weekday"` // Mon to Fri: a holiday's Thursday shows
	Type    *Ident `json:"type"`    // Schwab's code: S, W, Q or M
}

// getOptionExpirations answers get_option_expirations: one request to
// Schwab, filtered by date.
func getOptionExpirations(ctx context.Context, c *call, in getOptionExpirationsIn) (getOptionExpirationsOut, error) {
	symbol, err := c.underlyingOf(ctx, in.Symbol, "symbol")
	if err != nil {
		return getOptionExpirationsOut{}, err
	}
	from, to := nytime.DateOf(c.now), nytime.Date("")
	for _, d := range []struct {
		name, v string
		to      *nytime.Date
	}{{"from", in.From, &from}, {"to", in.To, &to}} {
		if d.v == "" {
			continue
		}
		if _, ok := dayOf(nytime.Date(d.v)); !ok {
			return getOptionExpirationsOut{}, c.failf(codeBadArgument, "%s takes a New York date, YYYY-MM-DD.", Ident(d.name))
		}
		*d.to = nytime.Date(d.v)
	}
	if to != "" && to < from {
		return getOptionExpirationsOut{}, c.failf(codeBadArgument, "to comes before from, which is today when left out.")
	}
	chain, err := ask(ctx, c, func(cl *schwab.Client) (schwab.ExpirationChain, error) { return cl.ExpirationChain(ctx, symbol) })
	if err != nil {
		return getOptionExpirationsOut{}, symbolError(c, err)
	}
	if len(chain.Expirations) > 0 {
		// A root may be an account number's digits: learn the numbers of
		// Schwab and the store before the masker is asked.
		if _, err := c.accounts.learn(ctx, c); err != nil {
			return getOptionExpirationsOut{}, err
		}
	}
	out := getOptionExpirationsOut{
		envelope: envelope{Source: sourceSchwab}, Symbol: Ident(symbol), From: Date(from), To: datePtr(to),
		Roots: []Ident{}, List: []expiryRow{},
	}
	full := in.Detail == "full"
	ps := chain.Problems
	for _, x := range chain.Expirations {
		day := x.Day()
		if day != "" && (day < from || to != "" && day > to) {
			continue
		}
		if day == "" && x.DaysToExpiration == 0 && x.ExpirationType == "" && x.SettlementType == "" && x.OptionRoots == "" && !x.Standard {
			// Nothing of it could be read, as of a null or a number in the
			// list, which the problems say: it is no expiration.
			continue
		}
		row := expiryRow{
			Date: datePtr(day), Kind: codeWord(expirationKinds, x.ExpirationType),
			Settlement: codeWord(map[string]string{"P": "PM", "A": "AM"}, x.SettlementType), Roots: []Ident{},
		}
		if !chainUnread(ps, "expirationList.daysToExpiration", float64(x.DaysToExpiration)) {
			row.Days = new(x.DaysToExpiration)
		}
		if !chainUnread(ps, "expirationList.standard", 0) {
			row.Standard = new(x.Standard)
		}
		for _, r := range x.Roots() {
			if id := c.safeRoot(r); id != nil {
				row.Roots = append(row.Roots, *id)
				if !slices.Contains(out.Roots, *id) {
					out.Roots = append(out.Roots, *id)
				}
			}
		}
		if full {
			row.Detail = &expiryExtra{Type: codeWord(nil, x.ExpirationType)}
			if t, ok := dayOf(day); ok {
				row.Detail.Weekday = new(Ident(t.Weekday().String()[:3]))
			}
		}
		out.List = append(out.List, row)
	}
	if len(chain.Expirations) == 0 {
		c.warn("no_expirations", "Schwab lists no options on %s: it has none, or does not know the symbol; an index takes "+
			"a $, as $SPX, and a share class a slash, as BRK/B.", Ident(symbol))
	}
	if len(ps) > 0 {
		c.warnProblems("the expiration chain", [][]schwab.Problem{ps}, "a date or figure that could not be read is null")
	}
	return out, nil
}
