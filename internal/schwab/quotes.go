package schwab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Quote is one symbol's quote, from GET /marketdata/v1/quotes.
//
// Every asset type has the same record, with the blocks that its type
// has: a stock or fund that trades on an exchange (EQUITY) has quote,
// reference, fundamental and regular, and extended at some hours; an
// option has quote and reference, and regular in 2026; an index and a
// mutual fund have quote, reference and fundamental, an index's all zeros;
// a future and a currency pair (FOREX) have quote and reference. A block
// is nil when absent.
//
// Times in the blocks are instants in Unix milliseconds, 0 for none, as
// Schwab sends them; MillisTime reads one. Figures that Schwab sends only
// for some asset types are pointers, nil when absent; 0 is a real price,
// size or change, though Schwab sends 0 too for a price that a closed
// market or a contract that never traded does not have.
type Quote struct {
	// Key is the key that Schwab sent the quote under, which has been its
	// Symbol in every answer seen. Decoding a Quote alone leaves it "".
	Key string `json:"-"`

	// Symbol is the symbol as Schwab names it: a ticker, an index's with
	// its $ ($SPX), an option's OCC symbol (AAPL  240517C00100000), a
	// future's contract (/ESZ24), even when the root (/ES) was asked, or a
	// currency pair (EUR/USD).
	Symbol string `json:"symbol"`
	// AssetMainType is EQUITY, OPTION, INDEX, MUTUAL_FUND, FUTURE, FOREX,
	// or one that Schwab's spec lists and no answer has shown, such as
	// FUTURE_OPTION or BOND. An exchange-traded fund is EQUITY, with
	// AssetSubType ETF.
	AssetMainType AssetType `json:"assetMainType"`
	// AssetSubType is COE, ETF and others for EQUITY, and OEF and others
	// for MUTUAL_FUND; absent for other types.
	AssetSubType string `json:"assetSubType,omitzero"`
	// Realtime is false for a delayed quote, which has also had QuoteType
	// NFL rather than NBBO.
	Realtime  bool   `json:"realtime"`
	QuoteType string `json:"quoteType,omitzero"`
	// SSID is Schwab's number for the security; a currency pair has none.
	SSID int64 `json:"ssid,omitzero"`

	Quote       *QuoteFigures   `json:"quote,omitempty"`
	Reference   *QuoteReference `json:"reference,omitempty"`
	Fundamental *Fundamental    `json:"fundamental,omitempty"`
	Regular     *RegularMarket  `json:"regular,omitempty"`
	Extended    *ExtendedMarket `json:"extended,omitempty"`

	// Problems and Raw are as the package doc describes. Problems include
	// the fundamental block's, under "fundamental".
	Problems []Problem       `json:"problems,omitempty"`
	Raw      json.RawMessage `json:"-"`
}

// UnmarshalJSON decodes one quote leniently, as the package doc describes.
// It never fails.
func (q *Quote) UnmarshalJSON(b []byte) error {
	type plain Quote
	var w struct {
		plain
		Problems json.RawMessage `json:"problems"` // Schwab's, as decode says
	}
	isObject, err := decode(b, &w)
	*q = Quote(w.plain)
	ps := recordProblems(b, q, isObject, err, "problems")
	if f := q.Fundamental; f != nil {
		ps = within(ps, "fundamental", f.problems)
		f.problems = nil
		if f.notObject {
			// Of a value of another kind, as of one absent, there is no
			// block.
			q.Fundamental = nil
		}
	}
	q.Problems, q.Raw = ps, copyRaw(b)
	return nil
}

// QuoteFigures is a quote's quote block: prices, sizes and times, and an
// option's greeks.
//
// Percentages are in percent: NetPercentChange 1.5 is a change of 1.5%.
// Sizes and volumes are in shares, or contracts for options and futures,
// and come as whole numbers, though they are float64 here, as Schwab's
// spec has some of them, so that none can overflow. An option's greeks and
// volatility have been -999 where Schwab has none.
type QuoteFigures struct {
	// ClosePrice is the previous session's close, and NetChange the change
	// from it to LastPrice.
	ClosePrice float64 `json:"closePrice"`
	NetChange  float64 `json:"netChange"`
	// SecurityStatus is Normal, Closed, Halted or Unknown.
	SecurityStatus string `json:"securityStatus"`
	// TradeTime is the last trade's instant in Unix milliseconds, or 0 for
	// a contract that has not traded.
	TradeTime int64 `json:"tradeTime"`

	LastPrice        *float64 `json:"lastPrice,omitempty"`
	NetPercentChange *float64 `json:"netPercentChange,omitempty"`
	// FuturePercentChange is a future's change in percent, which it sends
	// in place of NetPercentChange.
	FuturePercentChange *float64 `json:"futurePercentChange,omitempty"`
	BidPrice            *float64 `json:"bidPrice,omitempty"`
	AskPrice            *float64 `json:"askPrice,omitempty"`
	// Mark is Schwab's price for the security, the middle of bid and ask
	// for most.
	Mark              *float64 `json:"mark,omitempty"`
	MarkChange        *float64 `json:"markChange,omitempty"`
	MarkPercentChange *float64 `json:"markPercentChange,omitempty"`
	OpenPrice         *float64 `json:"openPrice,omitempty"`
	HighPrice         *float64 `json:"highPrice,omitempty"`
	LowPrice          *float64 `json:"lowPrice,omitempty"`
	Week52High        *float64 `json:"52WeekHigh,omitempty"`
	Week52Low         *float64 `json:"52WeekLow,omitempty"`
	// NAV is a mutual fund's net asset value.
	NAV                     *float64 `json:"nAV,omitempty"`
	PostMarketChange        *float64 `json:"postMarketChange,omitempty"`
	PostMarketPercentChange *float64 `json:"postMarketPercentChange,omitempty"`

	BidSize      *float64 `json:"bidSize,omitempty"`
	AskSize      *float64 `json:"askSize,omitempty"`
	LastSize     *float64 `json:"lastSize,omitempty"`
	TotalVolume  *float64 `json:"totalVolume,omitempty"`
	OpenInterest *float64 `json:"openInterest,omitempty"`

	// The venues of the best bid and ask and of the last trade, as market
	// identifier codes, such as XNAS.
	BidMICID  string `json:"bidMICId,omitzero"`
	AskMICID  string `json:"askMICId,omitzero"`
	LastMICID string `json:"lastMICId,omitzero"`

	// Instants in Unix milliseconds, 0 or absent for none.
	QuoteTime    int64 `json:"quoteTime,omitzero"`
	BidTime      int64 `json:"bidTime,omitzero"`
	AskTime      int64 `json:"askTime,omitzero"`
	IndQuoteTime int64 `json:"indQuoteTime,omitzero"`
	SettleTime   int64 `json:"settleTime,omitzero"`

	// An option's figures. Volatility is implied volatility in percent;
	// MoneyIntrinsicValue is negative out of the money, and TimeValue can
	// be negative too.
	Delta                  *float64 `json:"delta,omitempty"`
	Gamma                  *float64 `json:"gamma,omitempty"`
	Theta                  *float64 `json:"theta,omitempty"`
	Vega                   *float64 `json:"vega,omitempty"`
	Rho                    *float64 `json:"rho,omitempty"`
	Volatility             *float64 `json:"volatility,omitempty"`
	ImpliedYield           *float64 `json:"impliedYield,omitempty"`
	TheoreticalOptionValue *float64 `json:"theoreticalOptionValue,omitempty"`
	MoneyIntrinsicValue    *float64 `json:"moneyIntrinsicValue,omitempty"`
	TimeValue              *float64 `json:"timeValue,omitempty"`
	UnderlyingPrice        *float64 `json:"underlyingPrice,omitempty"`
	IndBidPrice            *float64 `json:"indBidPrice,omitempty"`
	IndAskPrice            *float64 `json:"indAskPrice,omitempty"`

	// A future's and a currency pair's figures.
	Tick            *float64 `json:"tick,omitempty"`
	TickAmount      *float64 `json:"tickAmount,omitempty"`
	QuotedInSession *bool    `json:"quotedInSession,omitempty"`
}

// QuoteReference is a quote's reference block: what the security is.
type QuoteReference struct {
	// Description is the security's name, such as "Apple Inc", or an
	// option's, such as "NVDA 03/07/2025 95.00 P".
	Description string `json:"description"`
	// Exchange is Schwab's one-character code of the listing exchange, and
	// ExchangeName its name, such as NASDAQ, OPR for options or Index.
	Exchange     string `json:"exchange"`
	ExchangeName string `json:"exchangeName"`
	// CUSIP is a stock's or fund's.
	CUSIP string `json:"cusip,omitzero"`

	// A stock's lending and options.
	IsHardToBorrow *bool    `json:"isHardToBorrow,omitempty"`
	IsShortable    *bool    `json:"isShortable,omitempty"`
	HTBRate        *float64 `json:"htbRate,omitempty"`
	HTBQuantity    *float64 `json:"htbQuantity,omitempty"`
	Optionable     *bool    `json:"optionable,omitempty"`
	OTCMarketTier  string   `json:"otcMarketTier,omitzero"`
	FSIDesc        string   `json:"fsiDesc,omitzero"`

	// An option's contract. ContractType is C or P; the expiration is in
	// ExpirationYear, ExpirationMonth and ExpirationDay, and LastTradingDay
	// is 8 PM in New York on its last day of trading, in Unix
	// milliseconds. Deliverables is text, such as "100 AAPL".
	ContractType        string   `json:"contractType,omitzero"`
	Underlying          string   `json:"underlying,omitzero"`
	UnderlyingAssetType string   `json:"underlyingAssetType,omitzero"`
	StrikePrice         *float64 `json:"strikePrice,omitempty"`
	Multiplier          *float64 `json:"multiplier,omitempty"`
	ExpirationYear      int      `json:"expirationYear,omitzero"`
	ExpirationMonth     int      `json:"expirationMonth,omitzero"`
	ExpirationDay       int      `json:"expirationDay,omitzero"`
	DaysToExpiration    *int     `json:"daysToExpiration,omitempty"`
	LastTradingDay      int64    `json:"lastTradingDay,omitzero"`
	ExerciseType        string   `json:"exerciseType,omitzero"`
	ExpirationType      string   `json:"expirationType,omitzero"`
	SettlementType      string   `json:"settlementType,omitzero"`
	UVExpirationType    string   `json:"uvExpirationType,omitzero"`
	Deliverables        string   `json:"deliverables,omitzero"`
	IsPennyPilot        *bool    `json:"isPennyPilot,omitempty"`

	// A future's contract. FutureExpirationDate is midnight in New York on
	// the day of expiration, in Unix milliseconds. FutureTradingHours is a
	// code of Schwab's for its sessions.
	Product               string   `json:"product,omitzero"`
	FutureActiveSymbol    string   `json:"futureActiveSymbol,omitzero"`
	FutureExpirationDate  int64    `json:"futureExpirationDate,omitzero"`
	FutureIsActive        *bool    `json:"futureIsActive,omitempty"`
	FutureIsTradable      *bool    `json:"futureIsTradable,omitempty"`
	FutureMultiplier      *float64 `json:"futureMultiplier,omitempty"`
	FutureSettlementPrice *float64 `json:"futureSettlementPrice,omitempty"`
	FuturePriceFormat     string   `json:"futurePriceFormat,omitzero"`
	FutureTradingHours    string   `json:"futureTradingHours,omitzero"`

	// A currency pair's.
	IsTradable   *bool  `json:"isTradable,omitempty"`
	MarketMaker  string `json:"marketMaker,omitzero"`
	TradingHours string `json:"tradingHours,omitzero"`
}

// Expiration returns an option's day of expiration, or "" for a quote that
// gives none.
func (r QuoteReference) Expiration() Date {
	if r.ExpirationYear > 0 && r.ExpirationMonth >= 1 && r.ExpirationMonth <= 12 && r.ExpirationDay >= 1 && r.ExpirationDay <= 31 {
		d := time.Date(r.ExpirationYear, time.Month(r.ExpirationMonth), r.ExpirationDay, 12, 0, 0, 0, time.UTC)
		if d.Day() == r.ExpirationDay && r.ExpirationYear <= 9999 {
			return Date(d.Format(time.DateOnly))
		}
	}
	if r.LastTradingDay != 0 {
		return DateInNewYork(MillisTime(r.LastTradingDay))
	}
	return ""
}

// Fundamental is a quote's fundamental block: a stock's or fund's earnings,
// dividends and average volume. An index's is all zeros.
//
// DivYield is in percent, and DivAmount the year's dividends per share,
// DivPayAmount one payment's, DivFreq the payments a year. The dates are
// days, which Schwab sends as instants: midnight in New York written in
// UTC through 2025, and midnight in UTC since; DateOf reads either.
type Fundamental struct {
	Avg10DaysVolume    float64 `json:"avg10DaysVolume"`
	Avg1YearVolume     float64 `json:"avg1YearVolume"`
	DivAmount          float64 `json:"divAmount"`
	DivFreq            int     `json:"divFreq"`
	DivPayAmount       float64 `json:"divPayAmount"`
	DivYield           float64 `json:"divYield"`
	EPS                float64 `json:"eps"`
	FundLeverageFactor float64 `json:"fundLeverageFactor"`
	PERatio            float64 `json:"peRatio"`

	SharesOutstanding *float64 `json:"sharesOutstanding,omitempty"`
	FundStrategy      string   `json:"fundStrategy,omitzero"`

	DeclarationDate  time.Time `json:"declarationDate,omitzero"`
	DivExDate        time.Time `json:"divExDate,omitzero"`
	DivPayDate       time.Time `json:"divPayDate,omitzero"`
	NextDivExDate    time.Time `json:"nextDivExDate,omitzero"`
	NextDivPayDate   time.Time `json:"nextDivPayDate,omitzero"`
	LastEarningsDate time.Time `json:"lastEarningsDate,omitzero"`

	// problems are what UnmarshalJSON could not read, for the quote that
	// holds the block to report, and notObject whether Schwab sent a value
	// that is not an object, which is no block.
	problems  []Problem
	notObject bool
}

// fundamentalDates are the keys of Fundamental's dates, which it reads by
// hand.
var fundamentalDates = []string{
	"declarationDate", "divExDate", "divPayDate", "nextDivExDate", "nextDivPayDate", "lastEarningsDate",
}

// UnmarshalJSON decodes a fundamental block leniently. It never fails;
// what it cannot read goes to the problems of the quote that holds it.
// Null leaves the block zero.
func (f *Fundamental) UnmarshalJSON(b []byte) error {
	if isNull(b) {
		*f = Fundamental{}
		return nil
	}
	type plain Fundamental
	var w struct {
		plain
		DeclarationDate  json.RawMessage `json:"declarationDate"`
		DivExDate        json.RawMessage `json:"divExDate"`
		DivPayDate       json.RawMessage `json:"divPayDate"`
		NextDivExDate    json.RawMessage `json:"nextDivExDate"`
		NextDivPayDate   json.RawMessage `json:"nextDivPayDate"`
		LastEarningsDate json.RawMessage `json:"lastEarningsDate"`
	}
	isObject, err := decode(b, &w)
	*f = Fundamental(w.plain)
	ps := recordProblems(b, f, isObject, err, fundamentalDates...)
	f.DeclarationDate, _ = readTime(w.DeclarationDate, "declarationDate", &ps)
	f.DivExDate, _ = readTime(w.DivExDate, "divExDate", &ps)
	f.DivPayDate, _ = readTime(w.DivPayDate, "divPayDate", &ps)
	f.NextDivExDate, _ = readTime(w.NextDivExDate, "nextDivExDate", &ps)
	f.NextDivPayDate, _ = readTime(w.NextDivPayDate, "nextDivPayDate", &ps)
	f.LastEarningsDate, _ = readTime(w.LastEarningsDate, "lastEarningsDate", &ps)
	f.problems, f.notObject = ps, !isObject
	return nil
}

// DateOf returns the day that t, one of Fundamental's dates, stands for:
// its date in UTC, which is the day whether Schwab wrote midnight in New
// York or in UTC. It returns "" for the zero time.
func DateOf(t time.Time) Date {
	if t.IsZero() {
		return ""
	}
	return Date(t.UTC().Format(time.DateOnly))
}

// RegularMarket is a quote's regular block: the regular session's last
// trade, and the change to it.
type RegularMarket struct {
	LastPrice     float64 `json:"regularMarketLastPrice"`
	LastSize      float64 `json:"regularMarketLastSize"`
	NetChange     float64 `json:"regularMarketNetChange"`
	PercentChange float64 `json:"regularMarketPercentChange"`
	// TradeTime is in Unix milliseconds.
	TradeTime int64 `json:"regularMarketTradeTime"`
}

// ExtendedMarket is a quote's extended block: the market outside the
// regular session, which Schwab sends at some hours only.
type ExtendedMarket struct {
	BidPrice    *float64 `json:"bidPrice,omitempty"`
	AskPrice    *float64 `json:"askPrice,omitempty"`
	LastPrice   *float64 `json:"lastPrice,omitempty"`
	Mark        *float64 `json:"mark,omitempty"`
	BidSize     *float64 `json:"bidSize,omitempty"`
	AskSize     *float64 `json:"askSize,omitempty"`
	LastSize    *float64 `json:"lastSize,omitempty"`
	TotalVolume *float64 `json:"totalVolume,omitempty"`
	// In Unix milliseconds.
	QuoteTime int64 `json:"quoteTime,omitzero"`
	TradeTime int64 `json:"tradeTime,omitzero"`
}

// MillisTime returns ms, an instant in Unix milliseconds as Market Data
// sends one, in UTC, or the zero time for 0, which Schwab sends for none.
func MillisTime(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

// QuoteAnswer is Schwab's answer to GET /marketdata/v1/quotes: one object
// with a key for each symbol that it quotes, and an errors entry that
// lists those that it does not know.
type QuoteAnswer struct {
	// Quotes are the quotes in the order of the answer's keys, which has
	// been the order asked. Each one's Key is the key it came under.
	Quotes []Quote
	// Invalid are the symbols that Schwab named invalid, as it echoed them.
	// A symbol asked for that is neither here nor a quote's key, such as a
	// future's root, whose quote comes under its contract's symbol, has
	// been answered under another key.
	Invalid []string
	// Problems are the answer's own: a key sent twice, of which the last
	// copy counts; one whose value is not an object, which is no quote; or
	// an errors entry that is not an object of lists of symbols. Each
	// Quote has its own.
	Problems []Problem
}

// quoteErrorLists are the lists of the errors entry of an answer of
// quotes, by their keys.
var quoteErrorLists = []string{"invalidSymbols", "invalidCusips", "invalidSSIDs"}

// decodeQuotes decodes body, an answer of quotes. Each member's value
// decodes as a Quote, but for the errors entry; a key sent twice keeps its
// last copy, in that copy's place. Only an answer that is not a JSON
// object is an error.
func decodeQuotes(body []byte) (QuoteAnswer, error) {
	b := trimSpace(body)
	if len(b) == 0 || b[0] != '{' {
		return QuoteAnswer{}, fmt.Errorf("the answer is %s, not an object", describeJSON(b))
	}
	if !json.Valid(b) {
		var v any
		return QuoteAnswer{}, json.Unmarshal(b, &v)
	}
	var a QuoteAnswer
	seen := map[string]bool{}
	s := scan(b, '{')
	for k, value, ok := s.member(); ok; k, value, ok = s.member() {
		key := string(k)
		if seen[key] {
			a.Problems = append(a.Problems, Problem{Path: key, What: "Schwab sent it more than once; the last copy counts"})
			if key == "errors" {
				a.Invalid = nil
			} else {
				for i, q := range a.Quotes {
					if q.Key == key {
						a.Quotes = append(a.Quotes[:i], a.Quotes[i+1:]...)
						break
					}
				}
			}
		}
		seen[key] = true
		if key == "errors" {
			a.Invalid = append(a.Invalid, quoteErrors(value, &a.Problems)...)
			continue
		}
		if value[0] != '{' {
			a.Problems = append(a.Problems, Problem{Path: key, What: sent(value, "an object")})
			continue
		}
		var q Quote
		_ = json.Unmarshal(value, &q) // a Quote never fails, and value is JSON
		q.Key = key
		a.Quotes = append(a.Quotes, q)
	}
	return a, nil
}

// quoteErrors returns the symbols that raw, the errors entry of an answer
// of quotes, lists, adding to ps what is wrong with it. Keys other than
// the lists are passed over, as a record passes over a key that no field
// takes.
func quoteErrors(raw []byte, ps *[]Problem) []string {
	if raw[0] != '{' {
		*ps = append(*ps, Problem{Path: "errors", What: sent(raw, "an object")})
		return nil
	}
	var symbols []string
	s := scan(raw, '{')
	for k, value, ok := s.member(); ok; k, value, ok = s.member() {
		key := string(k)
		if !containsFold(quoteErrorLists, key) || isNull(value) {
			continue
		}
		at := "errors." + key
		if value[0] != '[' {
			*ps = append(*ps, Problem{Path: at, What: sent(value, "an array")})
			continue
		}
		es := scan(value, '[')
		for e, ok := es.element(); ok; e, ok = es.element() {
			var symbol string
			switch {
			case e[0] == '"' && json.Unmarshal(e, &symbol) == nil:
				symbols = append(symbols, symbol)
			case e[0] == '-' || e[0] >= '0' && e[0] <= '9':
				// An SSID, a number in Schwab's spec.
				symbols = append(symbols, string(e))
			default:
				*ps = append(*ps, Problem{Path: at, What: sent(e, "a symbol")})
			}
		}
	}
	return symbols
}

// containsFold reports whether list holds s, in any case.
func containsFold(list []string, s string) bool {
	return slices.ContainsFunc(list, func(l string) bool { return strings.EqualFold(l, s) })
}

// MaxQuoteSymbols is the most symbols that one request for quotes may
// ask for, by Schwab's spec.
const MaxQuoteSymbols = 500

// Quotes returns the quotes of symbols, with every block that each one's
// asset type has. A symbol that Schwab does not know is in the answer's
// Invalid, not an error. Symbols are sent as given, so an option's OCC
// symbol keeps its spaces; none may be empty or hold a comma.
func (c *Client) Quotes(ctx context.Context, symbols ...string) (QuoteAnswer, error) {
	switch {
	case len(symbols) == 0:
		return QuoteAnswer{}, errors.New("a request for quotes needs a symbol")
	case len(symbols) > MaxQuoteSymbols:
		return QuoteAnswer{}, fmt.Errorf("a request for quotes asks for %d symbols, more than %d", len(symbols), MaxQuoteSymbols)
	}
	for _, s := range symbols {
		if strings.TrimSpace(s) == "" || strings.Contains(s, ",") {
			return QuoteAnswer{}, fmt.Errorf("the symbol %q is empty or holds a comma", s)
		}
	}
	r, err := c.get(ctx, "/marketdata/v1/quotes", url.Values{"symbols": {strings.Join(symbols, ",")}})
	if err != nil {
		return QuoteAnswer{}, err
	}
	a, err := decodeQuotes(r.body)
	if err != nil {
		return QuoteAnswer{}, &decodeError{what: "the quotes", correlID: r.header.Get(correlationHeader), err: err}
	}
	return a, nil
}
