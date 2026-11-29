package schwab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// AssetETF is an exchange-traded fund as Market Data's instruments name
// one; its quotes name it AssetEquity, with the sub-type ETF, and positions
// and transactions AssetCollectiveInvestment.
const AssetETF AssetType = "ETF"

// InstrumentAnswer is Schwab's answer to GET /marketdata/v1/instruments
// and to GET /marketdata/v1/instruments/{cusip}: an object whose
// instruments key lists the instruments found, or {} when none is. Unlike
// QuoteAnswer, it is a record, and decodes leniently as the package doc
// describes.
type InstrumentAnswer struct {
	// Instruments are the instruments found, in the order sent, each a
	// record of its own: in the order asked, for a search by symbols, as
	// far as answers show. An element that is null or not an object is a
	// zero instrument with a problem, so that the list keeps its length.
	Instruments []MarketInstrument `json:"instruments,omitzero"`

	// Problems and Raw are as the package doc describes. Problems are the
	// answer's own, such as a list that is not an array, or one that says
	// so when Schwab sent one instrument bare, without the list around it,
	// as its spec has GET /instruments/{cusip} answer and no answer seen
	// does, which is read as a list of one. Each instrument has its own,
	// as an Account's Positions do.
	Problems []Problem       `json:"problems,omitempty"`
	Raw      json.RawMessage `json:"-"`
}

// instrumentsKey is the key of an answer's list of instruments.
const instrumentsKey = "instruments"

// UnmarshalJSON decodes an answer of instruments leniently, as the package
// doc describes. It never fails.
func (a *InstrumentAnswer) UnmarshalJSON(b []byte) error {
	type plain InstrumentAnswer
	var w struct {
		plain
		Problems json.RawMessage `json:"problems"` // Schwab's, as decode says
	}
	isObject, err := decode(b, &w)
	*a = InstrumentAnswer(w.plain)
	ps := recordProblems(b, a, isObject, err, "problems")
	if isObject && json.Valid(trimSpace(b)) && isBareInstrument(trimSpace(b)) {
		var m MarketInstrument
		_ = m.UnmarshalJSON(b) // an instrument never fails
		a.Instruments = []MarketInstrument{m}
		ps = append(ps, Problem{What: "Schwab sent one instrument without the list of instruments around it; it is read as a list of one"})
	}
	a.Problems, a.Raw = ps, copyRaw(b)
	return nil
}

// isBareInstrument reports whether b, a JSON object, is an instrument sent
// without the list around it: it has no instruments key, in any case, and
// a symbol, an assetType or a cusip, which only an instrument has.
func isBareInstrument(b []byte) bool {
	bare := false
	s := scan(b, '{')
	for k, _, ok := s.member(); ok; k, _, ok = s.member() {
		key := string(k)
		switch {
		case strings.EqualFold(key, instrumentsKey):
			return false
		case strings.EqualFold(key, "symbol"), strings.EqualFold(key, "assetType"), strings.EqualFold(key, "cusip"):
			bare = true
		}
	}
	return bare
}

// MarketInstrument is one instrument as Market Data's instruments
// endpoints send it: what the security is, and, with the fundamental
// projection, its fundamentals. It is not an Instrument, the record of a
// position's or a transaction's security.
//
// Every key below is sent on every instrument seen but those marked
// otherwise. Every instrument seen is a stock's or a fund's; Schwab's
// tests of the endpoint assert only Symbol and AssetType of the other
// kinds.
type MarketInstrument struct {
	// Symbol is as Schwab names it, which can differ from the one asked: a
	// future's root, such as /ES, is answered by a contract, such as
	// /ESZ26:XCME.
	Symbol string `json:"symbol"`
	// AssetType is EQUITY, ETF (unlike a quote's EQUITY), INDEX,
	// MUTUAL_FUND, OPTION, FUTURE or FOREX as seen; the spec adds BOND,
	// FUTURE_OPTION and others, though bonds are reported not served.
	AssetType AssetType `json:"assetType"`
	// Description is the security's name, such as "Apple Inc", in either
	// case: "APPLE INC" has been seen too.
	Description string `json:"description"`
	// Exchange is the listing exchange's name, such as NASDAQ, NYSE or
	// "NYSE Arca", not a quote's one-character code.
	Exchange string `json:"exchange"`
	// CUSIP has been on every instrument seen, but is reported missing on
	// a stock's; an option's may be Schwab's form of 16 characters.
	CUSIP string `json:"cusip,omitzero"`
	// Fundamental is sent with the fundamental projection only; nil
	// otherwise.
	Fundamental *InstrumentFundamental `json:"fundamental,omitempty"`

	// Problems and Raw are as the package doc describes. Problems include
	// the fundamental block's, under "fundamental".
	Problems []Problem       `json:"problems,omitempty"`
	Raw      json.RawMessage `json:"-"`
}

// UnmarshalJSON decodes one instrument leniently, as the package doc
// describes. It never fails. Null decodes to a zero instrument with a
// problem, since an instrument is an element of a list, which no key of
// the answer reports missing.
func (m *MarketInstrument) UnmarshalJSON(b []byte) error {
	if isNull(b) {
		*m = MarketInstrument{Problems: []Problem{{What: sent(trimSpace(b), "an object")}}, Raw: copyRaw(b)}
		return nil
	}
	type plain MarketInstrument
	var w struct {
		plain
		Problems json.RawMessage `json:"problems"` // Schwab's, as decode says
	}
	isObject, err := decode(b, &w)
	*m = MarketInstrument(w.plain)
	ps := recordProblems(b, m, isObject, err, "problems")
	if f := m.Fundamental; f != nil {
		ps = within(ps, "fundamental", f.problems)
		f.problems = nil
		if f.notObject {
			// Of a value of another kind, as of one absent, there is no
			// block.
			m.Fundamental = nil
		} else if !problemAt(ps, "symbol") && !problemAt(ps, "fundamental.symbol") && f.Symbol != "" && m.Symbol != "" &&
			!strings.EqualFold(f.Symbol, m.Symbol) {
			ps = append(ps, Problem{Path: "fundamental.symbol", What: "a fundamental block's symbol is not its instrument's"})
		}
	}
	m.Problems, m.Raw = ps, copyRaw(b)
	return nil
}

// problemAt reports whether ps holds a problem at path, or at the record
// itself.
func problemAt(ps []Problem, path string) bool {
	for _, p := range ps {
		if p.Path == path || p.Path == "" {
			return true
		}
	}
	return false
}

// InstrumentFundamental is an instrument's fundamental block, which the
// fundamental projection adds: its 52-week range, valuation, margins,
// returns, debt, earnings, dividends, size and volume. It is not a quote's
// Fundamental, whose figures it repeats under other names.
//
// Every key below is sent on every block seen but the dates, which a stock
// without dividends lacks, and those marked otherwise. Percentages are in
// percent; figures per share are in dollars. Schwab sends 0 where it has
// no figure: on every block seen for InterestCoverage, EPSChangeYear,
// EPSChange, RevChangeIn, MarketCapFloat, ShortIntToFloat,
// ShortIntDayToCover, DivGrowthRate3Year, the three VolNAvg and
// FundLeverageFactor, and on some for Beta, PCFRatio and the debt ratios.
// The figures are not live, nor all of one price: P/E has been on trailing
// earnings at a recent close, and P/B, P/S and P/CF at an older price,
// with the last statement. A fund's company figures, its margins, EPS and
// MarketCap, are not a company's.
type InstrumentFundamental struct {
	// Symbol has always been the instrument's.
	Symbol string `json:"symbol"`

	High52 float64 `json:"high52"`
	Low52  float64 `json:"low52"`

	// DividendAmount is the last payment times the payments a year, an
	// indicated annual rate per share; DividendPayAmount is one payment,
	// and DividendFreq the payments a year. Each is 0 without dividends.
	DividendAmount    float64 `json:"dividendAmount"`
	DividendYield     float64 `json:"dividendYield"`
	DividendPayAmount float64 `json:"dividendPayAmount"`
	DividendFreq      int     `json:"dividendFreq"`

	// PERatio is on EPSTTM; PRRatio is price to revenue (P/S).
	PERatio  float64 `json:"peRatio"`
	PEGRatio float64 `json:"pegRatio"`
	PBRatio  float64 `json:"pbRatio"`
	PRRatio  float64 `json:"prRatio"`
	PCFRatio float64 `json:"pcfRatio"`

	GrossMarginTTM     float64 `json:"grossMarginTTM"`
	GrossMarginMRQ     float64 `json:"grossMarginMRQ"`
	NetProfitMarginTTM float64 `json:"netProfitMarginTTM"`
	NetProfitMarginMRQ float64 `json:"netProfitMarginMRQ"`
	OperatingMarginTTM float64 `json:"operatingMarginTTM"`
	OperatingMarginMRQ float64 `json:"operatingMarginMRQ"`
	ReturnOnEquity     float64 `json:"returnOnEquity"`
	ReturnOnAssets     float64 `json:"returnOnAssets"`
	ReturnOnInvestment float64 `json:"returnOnInvestment"`
	QuickRatio         float64 `json:"quickRatio"`
	CurrentRatio       float64 `json:"currentRatio"`
	InterestCoverage   float64 `json:"interestCoverage"`
	TotalDebtToCapital float64 `json:"totalDebtToCapital"`
	LTDebtToEquity     float64 `json:"ltDebtToEquity"`
	TotalDebtToEquity  float64 `json:"totalDebtToEquity"`

	// EPS is the last fiscal year's, EPSTTM the trailing twelve months'.
	EPS                 float64 `json:"eps"`
	EPSTTM              float64 `json:"epsTTM"`
	EPSChangePercentTTM float64 `json:"epsChangePercentTTM"`
	EPSChangeYear       float64 `json:"epsChangeYear"`
	EPSChange           float64 `json:"epsChange"`
	RevChangeYear       float64 `json:"revChangeYear"`
	RevChangeTTM        float64 `json:"revChangeTTM"`
	RevChangeIn         float64 `json:"revChangeIn"`

	// SharesOutstanding and MarketCap, in dollars, reach 1e10 and 3.5e12;
	// a fund's MarketCap is its assets, not its price times its shares.
	SharesOutstanding  float64 `json:"sharesOutstanding"`
	MarketCap          float64 `json:"marketCap"`
	MarketCapFloat     float64 `json:"marketCapFloat"`
	BookValuePerShare  float64 `json:"bookValuePerShare"`
	ShortIntToFloat    float64 `json:"shortIntToFloat"`
	ShortIntDayToCover float64 `json:"shortIntDayToCover"`
	DivGrowthRate3Year float64 `json:"divGrowthRate3Year"`
	Beta               float64 `json:"beta"`
	FundLeverageFactor float64 `json:"fundLeverageFactor"`

	// Volumes, in shares, which have come as whole numbers, though large
	// doubles have come with an exponent in other answers of Market Data.
	// Avg1DayVolume has equalled a quote's avg1YearVolume, so it is taken
	// for the year's average; what DTNVolume counts is not known: it has
	// not been the day's volume.
	Avg10DaysVolume float64 `json:"avg10DaysVolume"`
	Avg1DayVolume   float64 `json:"avg1DayVolume"`
	Avg3MonthVolume float64 `json:"avg3MonthVolume"`
	Vol1DayAvg      float64 `json:"vol1DayAvg"`
	Vol10DayAvg     float64 `json:"vol10DayAvg"`
	Vol3MonthAvg    float64 `json:"vol3MonthAvg"`
	DTNVolume       float64 `json:"dtnVolume"`

	// The dates, days in New York that Schwab writes as midnight with a
	// tenth of a second, 2024-08-12 00:00:00.0, read by hand (readDay); ""
	// when absent, as for a stock without dividends. DividendDate is the
	// last ex-date, and NextDividendDate and NextDividendPayDate Schwab's
	// estimates of the next, three months on. DeclarationDate need not be
	// the last ex-date's.
	DividendDate        Date `json:"dividendDate,omitzero"`
	DividendPayDate     Date `json:"dividendPayDate,omitzero"`
	DeclarationDate     Date `json:"declarationDate,omitzero"`
	NextDividendDate    Date `json:"nextDividendDate,omitzero"`
	NextDividendPayDate Date `json:"nextDividendPayDate,omitzero"`

	// In Schwab's spec, and in no answer seen.
	CorpActionDate Date   `json:"corpactionDate,omitzero"`
	FundStrategy   string `json:"fundStrategy,omitzero"`

	// problems are what UnmarshalJSON could not read, for the instrument
	// that holds the block to report, and notObject whether Schwab sent a
	// value that is not an object, which is no block.
	problems  []Problem
	notObject bool
}

// instrumentDates are the keys of InstrumentFundamental's dates, which it
// reads by hand.
var instrumentDates = []string{
	"dividendDate", "dividendPayDate", "declarationDate", "nextDividendDate", "nextDividendPayDate", "corpactionDate",
}

// UnmarshalJSON decodes a fundamental block leniently. It never fails;
// what it cannot read goes to the problems of the instrument that holds
// it. Null leaves the block zero.
func (f *InstrumentFundamental) UnmarshalJSON(b []byte) error {
	if isNull(b) {
		*f = InstrumentFundamental{}
		return nil
	}
	type plain InstrumentFundamental
	var w struct {
		plain
		DividendDate        json.RawMessage `json:"dividendDate"`
		DividendPayDate     json.RawMessage `json:"dividendPayDate"`
		DeclarationDate     json.RawMessage `json:"declarationDate"`
		NextDividendDate    json.RawMessage `json:"nextDividendDate"`
		NextDividendPayDate json.RawMessage `json:"nextDividendPayDate"`
		CorpActionDate      json.RawMessage `json:"corpactionDate"`
	}
	isObject, err := decode(b, &w)
	*f = InstrumentFundamental(w.plain)
	ps := recordProblems(b, f, isObject, err, instrumentDates...)
	f.DividendDate, _ = readDay(w.DividendDate, "dividendDate", &ps)
	f.DividendPayDate, _ = readDay(w.DividendPayDate, "dividendPayDate", &ps)
	f.DeclarationDate, _ = readDay(w.DeclarationDate, "declarationDate", &ps)
	f.NextDividendDate, _ = readDay(w.NextDividendDate, "nextDividendDate", &ps)
	f.NextDividendPayDate, _ = readDay(w.NextDividendPayDate, "nextDividendPayDate", &ps)
	f.CorpActionDate, _ = readDay(w.CorpActionDate, "corpactionDate", &ps)
	f.problems, f.notObject = ps, !isObject
	return nil
}

// instrumentDayForm is a day as the instruments write one: its date, and
// a time, midnight in every answer seen, with a fraction of a second, as
// in 2024-08-12 00:00:00.0.
var instrumentDayForm = regexp.MustCompile(`^([0-9]{4}-[0-9]{2}-[0-9]{2}) ([0-9]{2}:[0-9]{2}:[0-9]{2})(?:\.[0-9]{1,9})?$`)

// readDay reads raw, the value at path, a day as the instruments write
// one, and reports whether the key was there and not null. The date of
// the instruments' form is the day, whatever its time; a date alone, or an
// instant that readTime reads, as a quote's dates come, is read too, the
// instant as DateOf reads it, in case Schwab changes its form. An empty
// string is none, as the streamer sends a date that a security lacks;
// anything else is "" and a problem.
func readDay(raw json.RawMessage, path string, ps *[]Problem) (Date, bool) {
	if len(raw) == 0 || isNull(raw) {
		return "", false
	}
	var s string
	if raw[0] != '"' || json.Unmarshal(raw, &s) != nil {
		*ps = append(*ps, Problem{Path: path, What: sent(raw, "a date")})
		return "", true
	}
	if s == "" {
		return "", true
	}
	if m := instrumentDayForm.FindStringSubmatch(s); m != nil {
		_, errDate := time.Parse(time.DateOnly, m[1])
		_, errTime := time.Parse(time.TimeOnly, m[2])
		if errDate == nil && errTime == nil {
			return Date(m[1]), true
		}
	} else {
		var tps []Problem
		if t, _ := readTime(raw, path, &tps); len(tps) == 0 && !t.IsZero() {
			return DateOf(t), true
		}
	}
	*ps = append(*ps, Problem{Path: path, What: fmt.Sprintf("Schwab sent %q, which is not a date", s)})
	return "", true
}

// InstrumentSearch is how SearchInstruments searches: a projection of GET
// /marketdata/v1/instruments.
type InstrumentSearch string

// The searches. A regular expression is matched against the whole symbol
// or description, by Schwab's rules, which are Java's as far as answers
// show.
const (
	// SearchSymbolRegex matches symbols of every asset type; Schwab refuses
	// a pattern of fewer than MinSymbolRegex characters.
	SearchSymbolRegex InstrumentSearch = "symbol-regex"
	// SearchDescription finds one word in descriptions, in any case: two
	// words have found nothing.
	SearchDescription InstrumentSearch = "desc-search"
	// SearchDescriptionRegex matches descriptions, in their case.
	SearchDescriptionRegex InstrumentSearch = "desc-regex"
	// SearchSymbolOrDescription matches symbols or descriptions.
	SearchSymbolOrDescription InstrumentSearch = "search"
)

// instrumentSearches are the searches SearchInstruments takes.
var instrumentSearches = []InstrumentSearch{SearchSymbolRegex, SearchDescription, SearchDescriptionRegex, SearchSymbolOrDescription}

// MinSymbolRegex is the fewest characters of a pattern that Schwab
// matches against symbols: it refuses a shorter one with 400.
const MinSymbolRegex = 4

// MaxInstrumentSymbols is the most symbols that one search by symbols
// asks for: a bound of this package's, which keeps the request's address
// short, since Schwab documents none.
const MaxInstrumentSymbols = 50

// InstrumentsBySymbol returns the instruments of symbols, exact symbols
// in Schwab's forms: AAPL, $SPX for an index, /ES for a future's root, which
// a contract answers, an option's OCC symbol, EUR/USD. A symbol that Schwab
// does not know is left out of the answer, which is empty when it knows
// none, not an error. Symbols are sent as given; none may be empty or hold
// a comma.
func (c *Client) InstrumentsBySymbol(ctx context.Context, symbols ...string) (InstrumentAnswer, error) {
	return c.instrumentsOf(ctx, "symbol-search", symbols)
}

// InstrumentFundamentals returns the instruments of symbols, as
// InstrumentsBySymbol does, each with its fundamental block where Schwab
// has one, as for a stock or a fund.
func (c *Client) InstrumentFundamentals(ctx context.Context, symbols ...string) (InstrumentAnswer, error) {
	return c.instrumentsOf(ctx, "fundamental", symbols)
}

// instrumentsOf asks for the instruments of symbols in the projection
// given, symbol-search or fundamental.
func (c *Client) instrumentsOf(ctx context.Context, projection string, symbols []string) (InstrumentAnswer, error) {
	switch {
	case len(symbols) == 0:
		return InstrumentAnswer{}, errors.New("a request for instruments needs a symbol")
	case len(symbols) > MaxInstrumentSymbols:
		return InstrumentAnswer{}, fmt.Errorf("a request for instruments asks for %d symbols, more than %d", len(symbols), MaxInstrumentSymbols)
	}
	for _, s := range symbols {
		if strings.TrimSpace(s) == "" || strings.Contains(s, ",") {
			return InstrumentAnswer{}, fmt.Errorf("the symbol %q is empty or holds a comma", s)
		}
	}
	return c.instruments(ctx, url.Values{"symbol": {strings.Join(symbols, ",")}, "projection": {projection}})
}

// SearchInstruments returns the instruments that pattern finds, as by
// says, in Schwab's order: every match, which can be over a thousand
// instruments, mostly structured notes, for a broad pattern, or an answer
// too big for Schwab's gateway to send, ErrResponseTooBig. None is an
// empty answer, not an error. A symbol-regex pattern under MinSymbolRegex
// characters, which Schwab refuses with 400, is refused before it is sent;
// what Schwab answers to a regular expression it cannot read is not
// recorded.
func (c *Client) SearchInstruments(ctx context.Context, by InstrumentSearch, pattern string) (InstrumentAnswer, error) {
	switch {
	case !slices.Contains(instrumentSearches, by):
		return InstrumentAnswer{}, fmt.Errorf("a search of instruments by %q is none of %v", by, instrumentSearches)
	case strings.TrimSpace(pattern) == "":
		return InstrumentAnswer{}, errors.New("a search of instruments needs a pattern")
	case by == SearchSymbolRegex && len([]rune(pattern)) < MinSymbolRegex:
		return InstrumentAnswer{}, fmt.Errorf("a search of symbols by a regular expression needs %d characters or more, which Schwab refuses fewer of", MinSymbolRegex)
	}
	return c.instruments(ctx, url.Values{"symbol": {pattern}, "projection": {string(by)}})
}

// instruments asks GET /marketdata/v1/instruments with query.
func (c *Client) instruments(ctx context.Context, query url.Values) (InstrumentAnswer, error) {
	r, err := c.get(ctx, "/marketdata/v1/instruments", query)
	if err != nil {
		return InstrumentAnswer{}, err
	}
	return one[InstrumentAnswer](r, "the instruments")
}

// cusipChars is what InstrumentByCUSIP takes: nine characters, as a CUSIP
// has, of digits, letters, and the *, @ and # of a private placement's.
var cusipChars = regexp.MustCompile(`^[0-9A-Za-z*@#]{9}$`)

// InstrumentByCUSIP returns the instrument of cusip, nine characters, sent
// as given, leading zeros kept, from GET /marketdata/v1/instruments/{cusip}.
// One that Schwab does not know, as it is reported not to know a bond's,
// is an empty answer, not an error: Schwab is reported to answer it with
// 400 and an error whose status is "404", and its spec with 404.
func (c *Client) InstrumentByCUSIP(ctx context.Context, cusip string) (InstrumentAnswer, error) {
	if !cusipChars.MatchString(cusip) {
		return InstrumentAnswer{}, errors.New("a CUSIP is 9 characters, digits, letters, *, @ and #")
	}
	r, err := c.get(ctx, "/marketdata/v1/instruments/"+url.PathEscape(cusip), nil)
	if err != nil {
		if notFound(err) {
			return InstrumentAnswer{}, nil
		}
		return InstrumentAnswer{}, err
	}
	return one[InstrumentAnswer](r, "the instrument")
}

// notFound reports whether err is Schwab's answer that it has nothing at
// the path asked: 404, or 400 whose Market Data error says 404, as its
// status, a string or a number, or as its title, Not Found.
func notFound(err error) bool {
	se, ok := errors.AsType[*Error](err)
	switch {
	case !ok:
		return false
	case se.Status == http.StatusNotFound:
		return true
	case se.Status != http.StatusBadRequest:
		return false
	}
	var body struct {
		Errors []struct {
			Status json.RawMessage `json:"status"`
			Title  string          `json:"title"`
		} `json:"errors"`
	}
	if json.Unmarshal([]byte(se.Body), &body) != nil {
		return false
	}
	for _, e := range body.Errors {
		status := strings.Trim(string(e.Status), `"`)
		if status == "404" || strings.EqualFold(strings.TrimSpace(e.Title), "Not Found") {
			return true
		}
	}
	return false
}
