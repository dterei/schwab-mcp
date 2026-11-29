package schwab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"time"
)

// Market is a market whose hours Schwab serves, as GET
// /marketdata/v1/markets names it in its markets parameter and as the
// keys of its answer.
type Market string

// The markets. Schwab's answers seen hold equity's and option's hours;
// forex is reported closed on every date, though its quotes are live; no
// answer of future or bond on a date with a session has been seen.
const (
	MarketEquity Market = "equity"
	MarketOption Market = "option"
	MarketBond   Market = "bond"
	MarketFuture Market = "future"
	MarketForex  Market = "forex"
)

// Markets returns every market, in the spec's order.
func Markets() []Market {
	return []Market{MarketEquity, MarketOption, MarketBond, MarketFuture, MarketForex}
}

// MarketHours is one product's hours on one date, from GET
// /marketdata/v1/markets, or /markets/{market_id}, which answers the same.
//
// On a date with a session, each market has a record for each of its
// products: equity has EQ, and option EQO, stock and ETF options, and IND,
// index options, each with ProductName and SessionHours. On a date without
// one, a weekend or a holiday, a market has a single record whose Product
// is the market's own name, with IsOpen false and neither.
type MarketHours struct {
	// Market and Key are the keys that Schwab sent the record under: the
	// market, such as equity, and the product, which has been the record's
	// Product in every answer seen. Decoding a MarketHours alone leaves
	// them "".
	Market Market `json:"-"`
	Key    string `json:"-"`

	// Date is the New York date that the hours are of, the date asked in
	// every answer seen, read by hand (readDay).
	Date Date `json:"date"`
	// MarketType is the market's name in capitals: EQUITY, OPTION, BOND,
	// FUTURE or FOREX as seen.
	MarketType string `json:"marketType"`
	// Product is EQ, EQO or IND, or the market's own name on a date
	// without a session; ProductName is Schwab's name of it, such as
	// "index option", which a date without a session lacks.
	Product     string `json:"product"`
	ProductName string `json:"productName,omitzero"`
	// IsOpen is whether the product has a session on Date, not whether it
	// is open now: it is true all day long on a date with a session.
	IsOpen bool `json:"isOpen"`
	// SessionHours is nil on a date without a session. Every record with a
	// session seen has had ProductName and a regular session.
	SessionHours *SessionHours `json:"sessionHours,omitempty"`

	// Exchange and Category are in Schwab's spec, whose example sends the
	// string "NULL" for each; no answer has had them.
	Exchange string `json:"exchange,omitzero"`
	Category string `json:"category,omitzero"`

	// Problems and Raw are as the package doc describes. Problems include
	// the intervals', under their session's key, such as
	// "sessionHours.regularMarket.end", and one at "sessionHours" for each
	// session of a name that SessionHours has no field for, which Raw
	// keeps.
	Problems []Problem       `json:"problems,omitempty"`
	Raw      json.RawMessage `json:"-"`
}

// SessionHours is a product's sessions on one date, each the intervals
// that Schwab sent, in its order; every session seen has held one
// interval. Schwab's own windows, not the exchanges': equity's pre-market
// has started at 07:00, and options' has ended at 09:25, five minutes
// before the regular session.
type SessionHours struct {
	PreMarket     []Interval `json:"preMarket,omitzero"`
	RegularMarket []Interval `json:"regularMarket,omitzero"`
	PostMarket    []Interval `json:"postMarket,omitzero"`
}

// Interval is one span of a session, its ends instants in UTC, which
// Schwab writes in New York's time with its offset, as in
// 2026-11-13T09:30:00-05:00, read by hand. Both are on every interval
// seen, and the end has come after the start.
type Interval struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`

	// problems are what UnmarshalJSON could not read, for the record that
	// holds the interval to report.
	problems []Problem
}

// The keys of a record of hours that it reads by hand.
const (
	hoursDateKey    = "date"
	sessionHoursKey = "sessionHours"
)

// UnmarshalJSON decodes one record of hours leniently, as the package doc
// describes. It never fails.
func (m *MarketHours) UnmarshalJSON(b []byte) error {
	type plain MarketHours
	var w struct {
		plain
		Date     json.RawMessage `json:"date"`
		Problems json.RawMessage `json:"problems"` // Schwab's, as decode says
	}
	isObject, err := decode(b, &w)
	*m = MarketHours(w.plain)
	ps := recordProblems(b, m, isObject, err, hoursDateKey, "problems")
	m.Date, _ = readDay(w.Date, hoursDateKey, &ps)
	if h := m.SessionHours; h != nil {
		for _, s := range []struct {
			key  string
			list []Interval
		}{{"preMarket", h.PreMarket}, {"regularMarket", h.RegularMarket}, {"postMarket", h.PostMarket}} {
			for i := range s.list {
				ps = within(ps, sessionHoursKey+"."+s.key, s.list[i].problems)
				s.list[i].problems = nil
			}
		}
	}
	if isObject {
		need(&ps, m.Date != "", hoursDateKey)
		need(&ps, m.MarketType != "", "marketType")
		need(&ps, m.Product != "", "product")
		if json.Valid(trimSpace(b)) {
			ps = append(ps, unknownSessions(trimSpace(b))...)
		}
	}
	m.Problems, m.Raw = ps, copyRaw(b)
	return nil
}

// unknownSessions returns a problem for each session of b, a record of
// hours, whose name SessionHours has no field for, matched as
// encoding/json matches a key to a field: a session that the record would
// lose, as it passes over any other key it does not know, though it changes
// when the market trades. The last copy of sessionHours counts.
func unknownSessions(b []byte) []Problem {
	var hours []byte
	s := scan(b, '{')
	for k, v, ok := s.member(); ok; k, v, ok = s.member() {
		if strings.EqualFold(string(k), sessionHoursKey) {
			hours = v
		}
	}
	if len(hours) == 0 || hours[0] != '{' {
		return nil
	}
	si := infoOf(reflect.TypeFor[SessionHours]())
	var ps []Problem
	hs := scan(hours, '{')
	for k, _, ok := hs.member(); ok; k, _, ok = hs.member() {
		if si.field(k) >= 0 {
			continue
		}
		p := Problem{Path: sessionHoursKey, What: "Schwab sent the session " + quoted(string(k)) + ", which the record does not know; Raw has it"}
		if !slices.Contains(ps, p) {
			ps = append(ps, p)
		}
	}
	return ps
}

// UnmarshalJSON decodes an interval leniently. It never fails; what it
// cannot read goes to the problems of the record that holds it. Null
// leaves the interval zero, with a problem, since an interval is an
// element of a list, which no key of the record's reports missing.
func (iv *Interval) UnmarshalJSON(b []byte) error {
	if isNull(b) {
		*iv = Interval{problems: []Problem{{What: sent(trimSpace(b), "an object")}}}
		return nil
	}
	type plain Interval
	var w struct {
		plain
		Start json.RawMessage `json:"start"`
		End   json.RawMessage `json:"end"`
	}
	isObject, err := decode(b, &w)
	*iv = Interval(w.plain)
	ps := recordProblems(b, iv, isObject, err, "start", "end")
	var hasStart, hasEnd bool
	iv.Start, hasStart = readTime(w.Start, "start", &ps)
	iv.End, hasEnd = readTime(w.End, "end", &ps)
	if isObject {
		need(&ps, hasStart, "start")
		need(&ps, hasEnd, "end")
		if !iv.Start.IsZero() && !iv.End.IsZero() && !iv.End.After(iv.Start) {
			ps = append(ps, Problem{Path: "end", What: "an interval's end is not after its start"})
		}
	}
	iv.problems = ps
	return nil
}

// MarketHoursAnswer is Schwab's answer to GET /marketdata/v1/markets: an
// object keyed by market, each an object keyed by product, each value a
// record of hours. It is not a record: its Problems are the answer's own.
type MarketHoursAnswer struct {
	// Hours are the records in the order of the answer's keys, which is
	// not the order asked: option has come before equity in most answers.
	// Each one's Market and Key are the keys it came under.
	Hours []MarketHours
	// Problems are the answer's own: a market or a product sent twice, of
	// which the last copy counts, in its place; a market whose value is
	// not an object; a product whose value is not an object, which is no
	// record; a record whose product is not its key, or whose marketType is
	// not its market's; and, from MarketHours, a record of a date other
	// than the one asked. A path is a market's key, or a market's and a
	// product's joined by a dot. Each MarketHours has its own.
	Problems []Problem
}

// Of returns the records of market m, in Schwab's order.
func (a MarketHoursAnswer) Of(m Market) []MarketHours {
	var out []MarketHours
	for _, h := range a.Hours {
		if h.Market == m {
			out = append(out, h)
		}
	}
	return out
}

// decodeMarketHours decodes body, an answer of hours, two objects deep:
// each market's value an object of records by product. A key sent twice
// keeps its last copy, in that copy's place. Only an answer that is not a
// JSON object is an error.
func decodeMarketHours(body []byte) (MarketHoursAnswer, error) {
	b := trimSpace(body)
	if len(b) == 0 || b[0] != '{' {
		return MarketHoursAnswer{}, fmt.Errorf("the answer is %s, not an object", describeJSON(b))
	}
	if !json.Valid(b) {
		var v any
		return MarketHoursAnswer{}, json.Unmarshal(b, &v)
	}
	var a MarketHoursAnswer
	seen := map[string]bool{}
	s := scan(b, '{')
	for k, value, ok := s.member(); ok; k, value, ok = s.member() {
		market := string(k)
		if seen[market] {
			a.Problems = append(a.Problems, Problem{Path: market, What: "Schwab sent it more than once; the last copy counts"})
			a.Hours = slices.DeleteFunc(a.Hours, func(h MarketHours) bool { return string(h.Market) == market })
		}
		seen[market] = true
		if value[0] != '{' {
			a.Problems = append(a.Problems, Problem{Path: market, What: sent(value, "an object")})
			continue
		}
		products := map[string]bool{}
		ps := scan(value, '{')
		for pk, pv, ok := ps.member(); ok; pk, pv, ok = ps.member() {
			key := string(pk)
			at := market + "." + key
			if products[key] {
				a.Problems = append(a.Problems, Problem{Path: at, What: "Schwab sent it more than once; the last copy counts"})
				a.Hours = slices.DeleteFunc(a.Hours, func(h MarketHours) bool { return string(h.Market) == market && h.Key == key })
			}
			products[key] = true
			if pv[0] != '{' {
				a.Problems = append(a.Problems, Problem{Path: at, What: sent(pv, "an object")})
				continue
			}
			var h MarketHours
			_ = json.Unmarshal(pv, &h) // a MarketHours never fails, and pv is JSON
			h.Market, h.Key = Market(market), key
			a.Hours = append(a.Hours, h)
		}
	}
	for _, h := range a.Hours {
		at := string(h.Market) + "." + h.Key
		if h.Product != "" && h.Product != h.Key && !problemAt(h.Problems, "product") {
			a.Problems = append(a.Problems, Problem{Path: at, What: "Schwab sent a record whose product is not the key it came under"})
		}
		if h.MarketType != "" && !strings.EqualFold(h.MarketType, string(h.Market)) && !problemAt(h.Problems, "marketType") {
			a.Problems = append(a.Problems, Problem{Path: at, What: "Schwab sent a record whose marketType is not the market it came under"})
		}
	}
	return a, nil
}

// MarketHoursPast is how many days before today Schwab serves hours for:
// it refuses an earlier date, as one more than a year after today, by a
// date in the United States whose zone is not known. The Client checks
// only a date's form; a caller with a clock checks the window.
const MarketHoursPast = 7

// MarketHours returns the hours of markets on date, a New York date, or
// today, by Schwab's clock, when date is "". It refuses no market, a
// market that is none of Markets(), and a date not written 2006-01-02
// without sending; each market is asked once, in the order given. A
// record of another date than the one asked is a problem of the answer's.
func (c *Client) MarketHours(ctx context.Context, date Date, markets ...Market) (MarketHoursAnswer, error) {
	if len(markets) == 0 {
		return MarketHoursAnswer{}, errors.New("a request for market hours needs a market")
	}
	var names []string
	for _, m := range markets {
		if !slices.Contains(Markets(), m) {
			return MarketHoursAnswer{}, fmt.Errorf("the market %q is none of %v", m, Markets())
		}
		if !slices.Contains(names, string(m)) {
			names = append(names, string(m))
		}
	}
	query := url.Values{"markets": {strings.Join(names, ",")}}
	if date != "" {
		if _, err := time.Parse(time.DateOnly, string(date)); err != nil {
			return MarketHoursAnswer{}, errors.New("a date of market hours is written 2006-01-02")
		}
		query.Set("date", string(date))
	}
	r, err := c.get(ctx, "/marketdata/v1/markets", query)
	if err != nil {
		return MarketHoursAnswer{}, err
	}
	a, err := decodeMarketHours(r.body)
	if err != nil {
		return MarketHoursAnswer{}, &decodeError{what: "the market hours", correlID: r.header.Get(correlationHeader), err: err}
	}
	if date != "" {
		for _, h := range a.Hours {
			if h.Date != "" && h.Date != date {
				a.Problems = append(a.Problems, Problem{
					Path: string(h.Market) + "." + h.Key, What: "Schwab sent hours of another date than the one asked",
				})
			}
		}
	}
	return a, nil
}
