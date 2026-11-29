package schwab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// OptionChain is one underlying's option chain, from GET
// /marketdata/v1/chains, for the strategy SINGLE, the default, or
// ANALYTICAL, which answers in the same shape. Every key below is sent on
// every chain but those marked otherwise, an empty chain's too, whose
// UnderlyingPrice, InterestRate and Volatility are then 0.
//
// Schwab sends the contracts as two objects, callExpDateMap and
// putExpDateMap, keyed by expiration and then by strike, each strike
// holding a list of contracts: one, or one per root where two roots share
// a date and a strike, as $SPX's SPX and SPXW do. Calls and Puts hold
// them in the order sent, as lists in this record's own shape, so that no
// key is lost or merged; Raw has Schwab's objects.
type OptionChain struct {
	// Symbol is the underlying's symbol, as asked.
	Symbol string `json:"symbol"`
	// Status has been SUCCESS on every chain seen, an empty one's too.
	Status string `json:"status"`
	// Strategy is SINGLE, or ANALYTICAL when asked.
	Strategy string `json:"strategy"`
	// UnderlyingPrice is the price the chain is valued at, which a strike
	// count centers on; 0 on an empty chain.
	UnderlyingPrice float64 `json:"underlyingPrice"`
	IsDelayed       bool    `json:"isDelayed"`
	IsIndex         bool    `json:"isIndex"`
	// AssetMainType is EQUITY or INDEX, and AssetSubType COE, ETF, or ""
	// for an index.
	AssetMainType AssetType `json:"assetMainType"`
	AssetSubType  string    `json:"assetSubType"`
	// NumberOfContracts counts the contracts of both sides.
	NumberOfContracts float64 `json:"numberOfContracts"`
	// IsChainTruncated has been false on every chain of single contracts;
	// Schwab sets it when it cuts a chain of spreads at 1,000 of them.
	IsChainTruncated bool `json:"isChainTruncated"`
	// InterestRate is the rate behind the model values, in percent.
	// Volatility, Interval and DaysToExpiration echo ANALYTICAL's inputs,
	// which Schwab is reported to ignore: Volatility has been 29 on every
	// chain seen, and DaysToExpiration -1 on an ANALYTICAL chain without
	// inputs.
	InterestRate     float64 `json:"interestRate"`
	Volatility       float64 `json:"volatility"`
	Interval         float64 `json:"interval"`
	DaysToExpiration float64 `json:"daysToExpiration"`
	// DividendYield is in percent, -1 when Schwab has none; sent since
	// 2025. EthOptionEligible and HasBinaryOptions have been seen from
	// October 2026. Each is nil when absent.
	DividendYield     *float64 `json:"dividendYield,omitempty"`
	EthOptionEligible *bool    `json:"ethOptionEligible,omitempty"`
	HasBinaryOptions  *bool    `json:"hasBinaryOptions,omitempty"`
	// Underlying is the underlying's quote, which Schwab sends when the
	// request asks for it, and else null or nothing; nil then.
	Underlying *ChainUnderlying `json:"underlying,omitempty"`
	// Calls and Puts are callExpDateMap and putExpDateMap, read by hand in
	// the order sent. A map that is not an object, or is missing, leaves
	// its side nil, with a problem; an empty one leaves it empty.
	Calls []OptionExpiration `json:"callExpDateMap"`
	Puts  []OptionExpiration `json:"putExpDateMap"`

	// Problems and Raw are as the package doc describes. Problems include
	// the underlying's, under "underlying", and the contracts', under
	// "callExpDateMap" or "putExpDateMap", with the expiration and strike
	// keys left out, as array indexes are: "callExpDateMap.volatility".
	Problems []Problem       `json:"problems,omitempty"`
	Raw      json.RawMessage `json:"-"`
}

// The keys of a chain's two maps of contracts.
const (
	callMapKey = "callExpDateMap"
	putMapKey  = "putExpDateMap"
)

// UnmarshalJSON decodes one option chain leniently, as the package doc
// describes. It never fails.
func (c *OptionChain) UnmarshalJSON(b []byte) error {
	type plain OptionChain
	var w struct {
		plain
		// The maps are read by hand; these take them from plain's fields.
		Calls    json.RawMessage `json:"callExpDateMap"`
		Puts     json.RawMessage `json:"putExpDateMap"`
		Problems json.RawMessage `json:"problems"` // Schwab's, as decode says
	}
	isObject, err := decode(b, &w)
	*c = OptionChain(w.plain)
	ps := recordProblems(b, c, isObject, err, callMapKey, putMapKey, "problems")
	if isObject && (err == nil || json.Valid(trimSpace(b))) {
		c.Calls = readExpirations(trimSpace(b), callMapKey, "CALL", &ps)
		c.Puts = readExpirations(trimSpace(b), putMapKey, "PUT", &ps)
	}
	c.Problems, c.Raw = ps, copyRaw(b)
	return nil
}

// Contracts returns the chain's contracts, the calls' and then the puts',
// each side's in the order sent.
func (c OptionChain) Contracts() []OptionContract {
	var out []OptionContract
	for _, side := range [][]OptionExpiration{c.Calls, c.Puts} {
		for _, e := range side {
			for _, s := range e.Strikes {
				out = append(out, s.Contracts...)
			}
		}
	}
	return out
}

// OptionExpiration is one key of a chain's map of calls or puts: the
// contracts of one side that expire on one date.
type OptionExpiration struct {
	// Key is the key as sent, such as "2026-12-18:35": the expiration's
	// New York date and its calendar days from the day Schwab answered,
	// which Date and Days hold. A key not of that form leaves them zero,
	// with a problem; its contracts are still read.
	Key     string         `json:"key"`
	Date    Date           `json:"date,omitzero"`
	Days    int            `json:"days"`
	Strikes []OptionStrike `json:"strikes"`
}

// OptionStrike is one strike key of an expiration: its contracts, one,
// or one per root where roots share the date.
type OptionStrike struct {
	// Key is the key as sent, such as "190.0", and Strike its value; 0,
	// with a problem, for a key that is not a plain decimal, digits with or
	// without a point and digits after it.
	Key       string           `json:"key"`
	Strike    float64          `json:"strike"`
	Contracts []OptionContract `json:"contracts"`
}

// OptionContract is one contract of a chain. Every key is sent on every
// contract but BreakEven and SSID, sent since 2026. Prices are per share.
//
// Schwab writes 0 where a figure has no value: Last and TradeTimeInLong
// of a contract that never traded; Bid, Ask, Mark, QuoteTimeInLong and
// LastTradingDay of one listed but never quoted; ClosePrice of a new
// strike; OpenPrice, HighPrice and LowPrice before a trade of the day;
// High52Week and Low52Week without history. It writes -999 where it has
// no volatility or greek, and -999 or -1 for a TheoreticalOptionValue it
// has none of. PercentChange and MarkPercentChange are nonsense where
// ClosePrice is 0.
type OptionContract struct {
	PutCall string `json:"putCall"` // CALL or PUT
	// Symbol is the OCC symbol: the root padded to six characters, the
	// expiration as YYMMDD, C or P, and the strike in thousandths of a
	// dollar, eight digits, as in "AAPL  261218C00200000".
	Symbol string `json:"symbol"`
	// Description is Schwab's, as in "AAPL 12/18/2026 200.00 C".
	Description  string `json:"description"`
	ExchangeName string `json:"exchangeName"` // OPR
	OptionRoot   string `json:"optionRoot"`   // AAPL, SPXW, SPX

	Bid        float64 `json:"bid"`
	Ask        float64 `json:"ask"`
	Last       float64 `json:"last"`
	Mark       float64 `json:"mark"`
	BidSize    float64 `json:"bidSize"`
	AskSize    float64 `json:"askSize"`
	BidAskSize string  `json:"bidAskSize"` // "20X62": BidSize X AskSize
	LastSize   float64 `json:"lastSize"`

	HighPrice         float64 `json:"highPrice"`
	LowPrice          float64 `json:"lowPrice"`
	OpenPrice         float64 `json:"openPrice"`
	ClosePrice        float64 `json:"closePrice"`
	TotalVolume       float64 `json:"totalVolume"`
	NetChange         float64 `json:"netChange"`
	PercentChange     float64 `json:"percentChange"`
	MarkChange        float64 `json:"markChange"`
	MarkPercentChange float64 `json:"markPercentChange"`
	OpenInterest      float64 `json:"openInterest"`
	High52Week        float64 `json:"high52Week"`
	Low52Week         float64 `json:"low52Week"`

	// TradeTimeInLong and QuoteTimeInLong are instants in Unix
	// milliseconds, 0 for none; MillisTime reads one.
	TradeTimeInLong int64 `json:"tradeTimeInLong"`
	QuoteTimeInLong int64 `json:"quoteTimeInLong"`

	// Volatility is the implied volatility in percent; the greeks are
	// rounded to 3 decimals. TheoreticalOptionValue is Schwab's model
	// value at TheoreticalVolatility, which has been 29 on every contract.
	Volatility             float64 `json:"volatility"`
	Delta                  float64 `json:"delta"`
	Gamma                  float64 `json:"gamma"`
	Theta                  float64 `json:"theta"`
	Vega                   float64 `json:"vega"`
	Rho                    float64 `json:"rho"`
	TheoreticalOptionValue float64 `json:"theoreticalOptionValue"`
	TheoreticalVolatility  float64 `json:"theoreticalVolatility"`
	// IntrinsicValue is signed, negative out of the money; ExtrinsicValue
	// is Last less it, and TimeValue Last, or Mark for a contract never
	// traded, less the intrinsic value floored at 0.
	IntrinsicValue float64 `json:"intrinsicValue"`
	ExtrinsicValue float64 `json:"extrinsicValue"`
	TimeValue      float64 `json:"timeValue"`
	InTheMoney     bool    `json:"inTheMoney"`
	// BreakEven is the strike plus Mark for a call, less it for a put,
	// which can be 0 or less; nil when absent.
	BreakEven *float64 `json:"breakEven,omitempty"`

	StrikePrice float64 `json:"strikePrice"`
	// ExpirationDate is 16:00 in New York on the expiration date, whatever
	// the settlement; Day gives the date. LastTradingDay is 20:00 in New
	// York on the last day of trading, in Unix milliseconds, 0 for none.
	ExpirationDate   time.Time `json:"expirationDate"`
	DaysToExpiration int64     `json:"daysToExpiration"`
	LastTradingDay   int64     `json:"lastTradingDay"`
	// ExpirationType is S for a monthly, W for another short-dated
	// series, Q for a quarter's end and M for a month's; SettlementType P
	// for the closing price or A for the opening one; ExerciseType A for
	// American or E for European. Schwab may send others.
	ExpirationType string `json:"expirationType"`
	SettlementType string `json:"settlementType"`
	ExerciseType   string `json:"exerciseType"`

	Multiplier             float64            `json:"multiplier"`
	DeliverableNote        string             `json:"deliverableNote"` // "100 AAPL"
	OptionDeliverablesList []ChainDeliverable `json:"optionDeliverablesList"`
	NonStandard            bool               `json:"nonStandard"`
	Mini                   bool               `json:"mini"`
	PennyPilot             bool               `json:"pennyPilot"`
	// SSID is Schwab's number for the contract, -1 on a new strike.
	SSID int64 `json:"ssid,omitzero"`

	// problems are what UnmarshalJSON could not read, for the chain that
	// holds the contract to report.
	problems []Problem
}

// UnmarshalJSON decodes one contract leniently. It never fails; what it
// cannot read goes to the problems of the chain that holds it.
func (o *OptionContract) UnmarshalJSON(b []byte) error {
	type plain OptionContract
	var w struct {
		plain
		ExpirationDate json.RawMessage `json:"expirationDate"`
	}
	isObject, err := decode(b, &w)
	*o = OptionContract(w.plain)
	ps := recordProblems(b, o, isObject, err, "expirationDate")
	var has bool
	o.ExpirationDate, has = readTime(w.ExpirationDate, "expirationDate", &ps)
	if isObject {
		need(&ps, has, "expirationDate")
	}
	o.problems = ps
	return nil
}

// Day returns the date the contract expires: ExpirationDate's date in
// UTC, which is the New York date of 16:00 there, or "" for the zero
// time.
func (o OptionContract) Day() Date { return DateOf(o.ExpirationDate) }

// ChainDeliverable is what one contract of a chain delivers: on every
// contract seen, 100 shares of the underlying, as STOCK even for a
// cash-settled index.
type ChainDeliverable struct {
	Symbol    string `json:"symbol"`
	AssetType string `json:"assetType"`
	// DeliverableUnits is a number, though Schwab's spec says a string.
	DeliverableUnits float64 `json:"deliverableUnits"`
	// CurrencyType has been null since 2026, and absent before.
	CurrencyType string `json:"currencyType,omitzero"`
}

// ChainUnderlying is the quote of a chain's underlying, which Schwab sends
// when asked. Every key is sent on every underlying seen. ExchangeName is
// a name, such as NASDAQ, Nasdaq, NYSE Arca or Index, not one of the
// spec's codes. An index's sizes are 0, and its bid and ask are no
// market.
type ChainUnderlying struct {
	Symbol            string  `json:"symbol"`
	Description       string  `json:"description"`
	Bid               float64 `json:"bid"`
	Ask               float64 `json:"ask"`
	Last              float64 `json:"last"`
	Mark              float64 `json:"mark"`
	BidSize           float64 `json:"bidSize"`
	AskSize           float64 `json:"askSize"`
	Change            float64 `json:"change"`
	PercentChange     float64 `json:"percentChange"`
	MarkChange        float64 `json:"markChange"`
	MarkPercentChange float64 `json:"markPercentChange"`
	OpenPrice         float64 `json:"openPrice"`
	HighPrice         float64 `json:"highPrice"`
	LowPrice          float64 `json:"lowPrice"`
	Close             float64 `json:"close"`
	TotalVolume       float64 `json:"totalVolume"`
	FiftyTwoWeekHigh  float64 `json:"fiftyTwoWeekHigh"`
	FiftyTwoWeekLow   float64 `json:"fiftyTwoWeekLow"`
	ExchangeName      string  `json:"exchangeName"`
	Delayed           bool    `json:"delayed"`
	// QuoteTime and TradeTime are instants in Unix milliseconds.
	QuoteTime int64 `json:"quoteTime"`
	TradeTime int64 `json:"tradeTime"`
}

// readExpirations reads the member of b, a chain's JSON, keyed name, in
// any case, as encoding/json matches keys: a map of side's contracts,
// CALL or PUT, by expiration and strike. It adds to ps what it cannot
// read, at name: the map missing or not an object, which leaves the side
// nil, or sent twice, of which the last copy is read; a key that is not of
// its form, sent twice, of which the last copy counts in its place, or
// whose value is of the wrong kind, which is passed over; a contract that
// is not an object, which is no contract; and each contract's own
// problems, and a contract that disagrees with its keys or its side.
func readExpirations(b []byte, name, side string, ps *[]Problem) []OptionExpiration {
	var copies [][]byte
	s := scan(b, '{')
	for k, v, ok := s.member(); ok; k, v, ok = s.member() {
		if bytes.EqualFold(k, []byte(name)) {
			copies = append(copies, v)
		}
	}
	set := 0
	for i, v := range copies {
		if isNull(v) {
			continue
		}
		set++
		if i < len(copies)-1 && v[0] != '{' {
			*ps = append(*ps, Problem{Path: name, What: sent(v, "an object")})
		}
	}
	if len(copies) == 0 || isNull(copies[len(copies)-1]) {
		need(ps, false, name)
		return nil
	}
	m := copies[len(copies)-1]
	if m[0] != '{' {
		*ps = append(*ps, Problem{Path: name, What: sent(m, "an object")})
		return nil
	}
	if set > 1 {
		*ps = append(*ps, Problem{Path: name, What: "Schwab sent it more than once, so what it holds is uncertain"})
	}
	add := func(what string) {
		if p := (Problem{Path: name, What: what}); !slices.Contains(*ps, p) {
			*ps = append(*ps, p)
		}
	}
	out := []OptionExpiration{}
	es := scan(m, '{')
	for k, v, ok := es.member(); ok; k, v, ok = es.member() {
		key := string(k)
		if i := slices.IndexFunc(out, func(e OptionExpiration) bool { return e.Key == key }); i >= 0 {
			add("Schwab sent an expiration key more than once; the last copy counts")
			out = slices.Delete(out, i, i+1)
		}
		if v[0] != '{' {
			add(sent(v, "an object of strikes"))
			continue
		}
		e := OptionExpiration{Key: key, Strikes: []OptionStrike{}}
		var dateOK bool
		e.Date, e.Days, dateOK = parseExpirationKey(key)
		if !dateOK {
			add(fmt.Sprintf("Schwab sent the expiration key %q, which is not a date and a count of days", key))
		}
		ss := scan(v, '{')
		for sk, sv, ok := ss.member(); ok; sk, sv, ok = ss.member() {
			skey := string(sk)
			if i := slices.IndexFunc(e.Strikes, func(s OptionStrike) bool { return s.Key == skey }); i >= 0 {
				add("Schwab sent a strike key more than once; the last copy counts")
				e.Strikes = slices.Delete(e.Strikes, i, i+1)
			}
			if sv[0] != '[' {
				add(sent(sv, "an array of contracts"))
				continue
			}
			st := OptionStrike{Key: skey, Contracts: []OptionContract{}}
			strike, strikeOK := parseStrikeKey(skey)
			if strikeOK {
				st.Strike = strike
			} else {
				add(fmt.Sprintf("Schwab sent the strike key %q, which is not a plain decimal", skey))
			}
			cs := scan(sv, '[')
			for c, ok := cs.element(); ok; c, ok = cs.element() {
				if c[0] != '{' {
					add(sent(c, "a contract, an object,"))
					continue
				}
				var o OptionContract
				_ = json.Unmarshal(c, &o) // a contract never fails, and c is JSON
				checkContract(&o, side, e, dateOK, st, strikeOK)
				*ps = within(*ps, name, o.problems)
				o.problems = nil
				st.Contracts = append(st.Contracts, o)
			}
			e.Strikes = append(e.Strikes, st)
		}
		out = append(out, e)
	}
	return out
}

// parseExpirationKey reads key, an expiration key such as "2026-12-18:35",
// as its date and days, and reports whether it could.
func parseExpirationKey(key string) (Date, int, bool) {
	day, n, ok := strings.Cut(key, ":")
	if !ok {
		return "", 0, false
	}
	t, err := time.Parse(time.DateOnly, day)
	if err != nil || len(n) == 0 || len(n) > 6 {
		return "", 0, false
	}
	days, err := strconv.Atoi(n)
	if err != nil || n[0] == '+' {
		return "", 0, false
	}
	return Date(t.Format(time.DateOnly)), days, true
}

// parseStrikeKey reads key, a strike key such as "190.0", which must be a
// plain decimal: digits, and a point and digits after them, so that a
// form that strconv.ParseFloat also takes, such as NaN, Inf, 0x1p4 or
// 1_000, is not a strike.
func parseStrikeKey(key string) (float64, bool) {
	whole, frac, point := strings.Cut(key, ".")
	digits := func(s string) bool {
		return s != "" && strings.Trim(s, "0123456789") == ""
	}
	if !digits(whole) || point && !digits(frac) {
		return 0, false
	}
	strike, err := strconv.ParseFloat(key, 64)
	return strike, err == nil && !math.IsInf(strike, 0)
}

// checkContract adds to o's problems where o, read without a problem at
// the key, disagrees with what holds it: putCall with side, its expiration
// date and days with e's key, when dateOK, and strikePrice with st's key,
// when strikeOK.
func checkContract(o *OptionContract, side string, e OptionExpiration, dateOK bool, st OptionStrike, strikeOK bool) {
	read := func(key string) bool {
		return !slices.ContainsFunc(o.problems, func(p Problem) bool { return p.Path == key || p.Path == "" })
	}
	if !read("") {
		return
	}
	if read("putCall") && !strings.EqualFold(o.PutCall, side) {
		o.problems = append(o.problems, Problem{Path: "putCall", What: "a contract's putCall is not the side of the map that holds it"})
	}
	if dateOK && read("expirationDate") && o.Day() != e.Date {
		o.problems = append(o.problems, Problem{Path: "expirationDate", What: "a contract's expirationDate is not the date of its expiration key"})
	}
	if dateOK && read("daysToExpiration") && o.DaysToExpiration != int64(e.Days) {
		o.problems = append(o.problems, Problem{Path: "daysToExpiration", What: "a contract's daysToExpiration is not the days of its expiration key"})
	}
	if strikeOK && read("strikePrice") && o.StrikePrice != st.Strike {
		o.problems = append(o.problems, Problem{Path: "strikePrice", What: "a contract's strikePrice is not its strike key"})
	}
}

// The values that a ChainQuery's fields take, beside "", which sends
// none.
var (
	chainContractTypes = []string{"CALL", "PUT", "ALL"}
	chainRanges        = []string{"ITM", "NTM", "OTM", "SAK", "SBK", "SNK", "ALL"}
	chainMonths        = []string{"JAN", "FEB", "MAR", "APR", "MAY", "JUN", "JUL", "AUG", "SEP", "OCT", "NOV", "DEC", "ALL"}
	chainOptionTypes   = []string{"S", "NS", "ALL"}
)

// MaxChainStrikes is the most strikes of each expiration that a
// ChainQuery may ask for.
const MaxChainStrikes = 50

// MaxChainDays returns the most days, the first and the last included,
// that a ChainQuery of strikeCount strikes may span: 1550 / strikeCount,
// 31 at 50 strikes and 155 at 10, which keeps a chain of $SPX, the
// densest, near 3 MB, under the gateway's limit, which has passed an
// answer of 8.95 MB and refused a whole chain of SPY; or, for a query of
// one strike (strikeCount 0), 1100.
func MaxChainDays(strikeCount int) int {
	if strikeCount <= 0 {
		return 1100
	}
	return 1550 / strikeCount
}

// ChainQuery asks for one underlying's option chain of single contracts,
// always bounded: Schwab answers an unbounded chain of a dense symbol with
// 502, as too big to send, which the Client returns as ErrResponseTooBig.
type ChainQuery struct {
	// Symbol is a stock's or a fund's, or an index's with its $, such as
	// $SPX; Schwab refuses lower case, and a share class takes a slash, as
	// BRK/B.
	Symbol string
	// ContractType is CALL, PUT or ALL, the default.
	ContractType string
	// StrikeCount is how many strikes of each expiration to send, about
	// half below the underlying's price and half above, 1 to
	// MaxChainStrikes; or 0 with Strike, which asks for that one strike, as
	// listed. Schwab ignores a Strike sent beside a StrikeCount, so a query
	// has one or the other.
	StrikeCount int
	Strike      float64
	// From and To are the first and last expiration dates, both needed,
	// spanning at most MaxChainDays(StrikeCount) days. Schwab refuses a
	// From before its day.
	From, To Date
	// Range is ITM or OTM, which keep the contracts in or out of the
	// money; NTM, which keeps fewer than the whole chain, near the money,
	// by a rule not known; or SAK, SBK, SNK or ALL, the default, which are
	// reported to change nothing. ExpMonth is JAN to DEC or ALL; OptionType
	// is S for standard contracts, NS for the others, or ALL.
	Range, ExpMonth, OptionType string
	// IncludeUnderlyingQuote asks for the underlying's quote.
	IncludeUnderlyingQuote bool
}

// values returns the query parameters of q, or an error for a query that
// Schwab would refuse or answer unbounded.
func (q ChainQuery) values() (url.Values, error) {
	choice := func(name, v string, list []string) error {
		if v != "" && !slices.Contains(list, v) {
			return fmt.Errorf("an option chain query's %s %q is none of %v", name, v, list)
		}
		return nil
	}
	if err := errors.Join(choice("contract type", q.ContractType, chainContractTypes), choice("range", q.Range, chainRanges),
		choice("month", q.ExpMonth, chainMonths), choice("option type", q.OptionType, chainOptionTypes)); err != nil {
		return nil, err
	}
	from, errFrom := time.Parse(time.DateOnly, string(q.From))
	to, errTo := time.Parse(time.DateOnly, string(q.To))
	switch {
	case q.Symbol == "":
		return nil, errors.New("an option chain query needs a symbol")
	case q.StrikeCount < 0 || q.StrikeCount > MaxChainStrikes:
		return nil, fmt.Errorf("an option chain query asks for %d strikes, not 1 to %d", q.StrikeCount, MaxChainStrikes)
	case q.StrikeCount > 0 && q.Strike != 0:
		return nil, errors.New("an option chain query asks for a strike count and a strike, of which Schwab ignores the strike")
	case q.StrikeCount == 0 && (q.Strike <= 0 || math.IsInf(q.Strike, 0) || math.IsNaN(q.Strike)):
		return nil, errors.New("an option chain query needs a strike count or a strike, without which Schwab sends every strike")
	case errFrom != nil || errTo != nil:
		return nil, errors.New("an option chain query needs a first and a last expiration date, as 2006-01-02")
	case to.Before(from):
		return nil, fmt.Errorf("an option chain query ends on %s, before its start, %s", q.To, q.From)
	case int(to.Sub(from).Hours()/24)+1 > MaxChainDays(q.StrikeCount):
		return nil, fmt.Errorf("an option chain query spans %d days, more than the %d that %s may", int(to.Sub(from).Hours()/24)+1,
			MaxChainDays(q.StrikeCount), chainBound(q.StrikeCount))
	}
	v := url.Values{
		"symbol":                 {q.Symbol},
		"strategy":               {"SINGLE"},
		"includeUnderlyingQuote": {strconv.FormatBool(q.IncludeUnderlyingQuote)},
		"fromDate":               {string(q.From)},
		"toDate":                 {string(q.To)},
	}
	if q.StrikeCount > 0 {
		v.Set("strikeCount", strconv.Itoa(q.StrikeCount))
	} else {
		v.Set("strike", strconv.FormatFloat(q.Strike, 'f', -1, 64))
	}
	for name, value := range map[string]string{
		"contractType": q.ContractType, "range": q.Range, "expMonth": q.ExpMonth, "optionType": q.OptionType,
	} {
		if value != "" {
			v.Set(name, value)
		}
	}
	return v, nil
}

// chainBound names what a query of strikeCount strikes asks for, for an
// error.
func chainBound(strikeCount int) string {
	if strikeCount == 0 {
		return "a query of one strike"
	}
	return "a query of " + strconv.Itoa(strikeCount) + " strikes"
}

// OptionChain returns the option chain that q asks for, the contracts of
// each expiration in its window, as Schwab sends them. An expiration
// without contracts in the window, a symbol without options, and a strike
// that is not listed give a chain without contracts, not an error; a
// symbol that Schwab does not know has been seen to give a 400.
func (c *Client) OptionChain(ctx context.Context, q ChainQuery) (OptionChain, error) {
	query, err := q.values()
	if err != nil {
		return OptionChain{}, err
	}
	r, err := c.get(ctx, "/marketdata/v1/chains", query)
	if err != nil {
		return OptionChain{}, err
	}
	return one[OptionChain](r, "the option chain")
}

// ExpirationChain is the expiration dates of the options on one
// underlying, from GET /marketdata/v1/expirationchain, soonest first.
//
// Every answer seen is an object holding expirationList; since 2025 it
// has also held status, as null. A symbol without options, or one that
// Schwab does not know, is reported to give an empty list with HTTP 200.
type ExpirationChain struct {
	// Expirations are the dates, each once in every answer seen. An empty
	// list is an answer; a missing or null one is a problem.
	Expirations []Expiration `json:"expirationList"`
	// Status is a string in Schwab's spec; it has been null or absent.
	Status string `json:"status,omitzero"`

	// Problems and Raw are as the package doc describes. Problems include
	// those of the expirations, under "expirationList".
	Problems []Problem       `json:"problems,omitempty"`
	Raw      json.RawMessage `json:"-"`
}

// UnmarshalJSON decodes one expiration chain leniently, as the package
// doc describes. It never fails.
func (e *ExpirationChain) UnmarshalJSON(b []byte) error {
	type plain ExpirationChain
	var w struct {
		plain
		Problems json.RawMessage `json:"problems"` // Schwab's, as decode says
	}
	isObject, err := decode(b, &w)
	*e = ExpirationChain(w.plain)
	ps := recordProblems(b, e, isObject, err, "problems")
	for i := range e.Expirations {
		x := &e.Expirations[i]
		ps = within(ps, "expirationList", x.problems)
		x.problems = nil
	}
	e.Problems, e.Raw = ps, copyRaw(b)
	return nil
}

// Expiration is one date on which options on the underlying expire, of
// one option root, or of several (see Roots).
type Expiration struct {
	// ExpirationDate is the expiration's date, which Schwab sends alone, as
	// "2026-12-18", and which reads as midnight in New York; Day gives the
	// date. Schwab's spec names the key expiration; its example and every
	// answer name it expirationDate.
	ExpirationDate time.Time `json:"expirationDate"`
	// DaysToExpiration is the calendar days from the day Schwab counted
	// from, the day it answered as seen, to the date: 0 on the day itself.
	DaysToExpiration int `json:"daysToExpiration"`
	// ExpirationType is S for a monthly, on the third Friday or the
	// Thursday before it when that Friday is a holiday; W for any other
	// short-dated series, dailies and a month's end on a Friday included;
	// Q for a quarter's last business day; M for a month's. Schwab may
	// send others.
	ExpirationType string `json:"expirationType"`
	// SettlementType is P, settled on the closing price, or A, on the
	// opening price, as $SPX's monthlies are. Only P has been seen here.
	SettlementType string `json:"settlementType"`
	// OptionRoots is the root of the options that expire then, such as
	// AAPL or SPXW. It has always been the underlying's own symbol; whether
	// it can name several roots, comma-separated, is not known.
	OptionRoots string `json:"optionRoots"`
	// Standard has been true on every expiration seen, weeklies and
	// quarterlies included; it is taken to say that the series'
	// deliverable is standard.
	Standard bool `json:"standard"`
	// Expiration is the spec's name for ExpirationDate, which no answer
	// has held.
	Expiration time.Time `json:"expiration,omitzero"`

	// problems are what UnmarshalJSON could not read, for the chain that
	// holds the expiration to report.
	problems []Problem
}

// UnmarshalJSON decodes one expiration leniently. It never fails; what it
// cannot read goes to the problems of the chain that holds it. Null
// leaves the expiration zero, with a problem, since an expiration is an
// element of a list, which no key of the chain's reports missing.
func (x *Expiration) UnmarshalJSON(b []byte) error {
	if isNull(b) {
		*x = Expiration{problems: []Problem{{What: sent(trimSpace(b), "an object")}}}
		return nil
	}
	type plain Expiration
	var w struct {
		plain
		ExpirationDate json.RawMessage `json:"expirationDate"`
		Expiration     json.RawMessage `json:"expiration"`
	}
	isObject, err := decode(b, &w)
	*x = Expiration(w.plain)
	ps := recordProblems(b, x, isObject, err, "expirationDate", "expiration")
	var has bool
	x.ExpirationDate, has = readTime(w.ExpirationDate, "expirationDate", &ps)
	x.Expiration, _ = readTime(w.Expiration, "expiration", &ps)
	if isObject {
		// Even beside expiration, so that a change of name shows.
		need(&ps, has, "expirationDate")
	}
	x.problems = ps
	return nil
}

// Day returns the expiration's date: ExpirationDate's, or Expiration's
// when Schwab sent only that, as DateOf reads either; "" for none.
func (x Expiration) Day() Date {
	if d := DateOf(x.ExpirationDate); d != "" {
		return d
	}
	return DateOf(x.Expiration)
}

// Roots returns the roots that OptionRoots names, split at commas and
// trimmed, or none.
func (x Expiration) Roots() []string {
	var out []string
	for r := range strings.SplitSeq(x.OptionRoots, ",") {
		if r = strings.TrimSpace(r); r != "" {
			out = append(out, r)
		}
	}
	return out
}

// ExpirationChain returns the expiration dates of the options on symbol:
// a stock's or a fund's, or an index's with its $, such as $SPX. A symbol
// without options, or that Schwab does not know, has been seen to give an
// empty list, not an error; Schwab's spec documents a 404 as well. The
// symbol is sent as given.
func (c *Client) ExpirationChain(ctx context.Context, symbol string) (ExpirationChain, error) {
	if strings.TrimSpace(symbol) == "" {
		return ExpirationChain{}, errors.New("a request for an expiration chain needs a symbol")
	}
	r, err := c.get(ctx, "/marketdata/v1/expirationchain", url.Values{"symbol": {symbol}})
	if err != nil {
		return ExpirationChain{}, err
	}
	return one[ExpirationChain](r, "the expiration chain")
}
