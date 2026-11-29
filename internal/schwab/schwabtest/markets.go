package schwabtest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dterei/schwab-mcp/internal/nyse"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// The markets whose hours GET /marketdata/v1/markets serves, in the spec's
// order.
var hoursMarkets = []string{"equity", "option", "bond", "future", "forex"}

// hoursOrder is the order in which the fake sends the markets asked: not
// the order asked, as Schwab's answers do not come in it, but option
// before equity, as most of them have it, and the rest after, in the
// spec's.
var hoursOrder = []string{"option", "equity", "bond", "future", "forex"}

// HoursMarkets returns the markets whose hours the fake serves, in the
// spec's order.
func HoursMarkets() []string { return slices.Clone(hoursMarkets) }

// MarketHoursPast is how many days before its New York date the fake
// serves hours for, as Schwab does; it serves them up to a year after it,
// both ends included.
const MarketHoursPast = 7

// Schwab's words for a date outside the window, which it sends in a 400.
const (
	hoursTooOld = "Date cannot be more than 7 days in the past."
	hoursTooFar = "Date cannot be beyond 1 year from today."
)

// marketHoursAnswer answers GET /marketdata/v1/markets: the hours of each
// market asked, a list split by commas, on the date asked, the fake's New
// York date when it is left out. A date more than 7 days before the
// fake's date, or more than a year after it, gets Schwab's 400s; a
// markets parameter that is missing, empty, or holds a market that is
// none of the five, in lower case, or one twice, and a date not written
// 2006-01-02, get 400s that say they are guesses. It needs the lock.
func (s *Server) marketHoursAnswer(q url.Values) answer {
	var asked []string
	for m := range strings.SplitSeq(q.Get("markets"), ",") {
		switch m = strings.TrimSpace(m); {
		case m == "":
		case !slices.Contains(hoursMarkets, m):
			return s.badRequest("markets", "Schwab's answer to a market it does not know is not recorded")
		case slices.Contains(asked, m):
			return s.badRequest("markets", "Schwab's answer to a market asked twice is not recorded")
		default:
			asked = append(asked, m)
		}
	}
	if len(asked) == 0 {
		return s.badRequest("markets", "Schwab's answer to a request of hours without markets is not recorded")
	}
	return s.hoursOf(asked, q)
}

// marketHourAnswer answers GET /marketdata/v1/markets/{market_id} as
// marketHoursAnswer answers its one market; a market that is none of the
// five gets a 404, as Schwab's spec has it, whose words say they are a
// guess. It needs the lock.
func (s *Server) marketHourAnswer(market string, q url.Values) answer {
	if !slices.Contains(hoursMarkets, market) {
		return s.marketError(http.StatusNotFound, "Not Found", "", "a guess: Schwab's answer to a market it does not know is not recorded")
	}
	return s.hoursOf([]string{market}, q)
}

// marketError returns an error in the Market Data API's form, of status,
// with title and detail, about parameter, if not "". It needs the lock.
func (s *Server) marketError(status int, title, parameter, detail string) answer {
	e := map[string]any{"id": s.uuid(), "status": strconv.Itoa(status), "title": title, "detail": detail}
	if parameter != "" {
		e["source"] = map[string]any{"parameter": parameter}
	}
	b, err := json.Marshal(map[string]any{"errors": []any{e}})
	if err != nil {
		panic("schwabtest: encoding an error: " + err.Error())
	}
	return s.built(status, b)
}

// hoursOf answers the hours of markets on q's date. It needs the lock.
func (s *Server) hoursOf(markets []string, q url.Values) answer {
	today := nytime.DateOf(s.now())
	day := today
	if d := q.Get("date"); d != "" {
		if _, err := time.Parse(time.DateOnly, d); err != nil {
			return s.badRequest("date", "Schwab's answer to a date not written 2006-01-02 is not recorded")
		}
		day = nytime.Date(d)
	}
	t, _ := time.Parse(time.DateOnly, string(today))
	switch {
	case string(day) < t.AddDate(0, 0, -MarketHoursPast).Format(time.DateOnly):
		return s.marketRefusal("date", hoursTooOld)
	case string(day) > t.AddDate(1, 0, 0).Format(time.DateOnly):
		return s.marketRefusal("date", hoursTooFar)
	}
	body, err := MarketHoursBody(day, markets...)
	if err != nil {
		return s.badRequest("date", err.Error())
	}
	return s.built(http.StatusOK, body)
}

// MarketHoursBody returns the answer of GET /marketdata/v1/markets that
// the fake sends for markets on day, compact, whatever its clock: the
// hours of the NYSE's calendar (package nyse), in Schwab's windows of
// 2026, as its answers since 2026-10-20 have them. On a date with a
// session, equity's EQ has a pre-market from 07:00, the regular session
// from 09:30 to the close, 16:00 or 13:00 on an early close, and a
// post-market of four hours after it; option's EQO a pre-market from 07:30
// to 09:25, the regular session, and a post-market of 15 minutes after the
// close, and its IND the same pre-market and a regular session to 15
// minutes after the close. On a date without one, and for forex, bond and
// future on every date, each market has one record, named by the market,
// closed. The markets come option first, then equity, then the others in
// the spec's order, whatever the order asked. It fails for a market that
// is none of the five, or a day the calendar does not answer.
func MarketHoursBody(day nytime.Date, markets ...string) ([]byte, error) {
	sn, open, err := nyse.On(day)
	if err != nil {
		return nil, err
	}
	for _, m := range markets {
		if !slices.Contains(hoursMarkets, m) {
			return nil, fmt.Errorf("no market is called %q", m)
		}
	}
	var b bytes.Buffer
	b.WriteByte('{')
	first := true
	for _, m := range hoursOrder {
		if !slices.Contains(markets, m) {
			continue
		}
		if !first {
			b.WriteByte(',')
		}
		first = false
		fmt.Fprintf(&b, "%q:{", m)
		switch {
		case open && m == "equity":
			writeProduct(&b, day, "EQUITY", "EQ", "equity", [3][]span{
				{{sn.Open.Add(-150 * time.Minute), sn.Open}}, {{sn.Open, sn.Close}}, {{sn.Close, sn.Close.Add(4 * time.Hour)}},
			})
		case open && m == "option":
			pre := []span{{sn.Open.Add(-120 * time.Minute), sn.Open.Add(-5 * time.Minute)}}
			writeProduct(&b, day, "OPTION", "EQO", "equity option", [3][]span{
				pre, {{sn.Open, sn.Close}}, {{sn.Close, sn.Close.Add(15 * time.Minute)}},
			})
			b.WriteByte(',')
			writeProduct(&b, day, "OPTION", "IND", "index option", [3][]span{pre, {{sn.Open, sn.Close.Add(15 * time.Minute)}}, nil})
		default:
			fmt.Fprintf(&b, `%q:{"date":%q,"marketType":%q,"product":%q,"isOpen":false}`, m, day, strings.ToUpper(m), m)
		}
		b.WriteByte('}')
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// A span is one interval of a session.
type span struct{ start, end time.Time }

// writeProduct writes a product's record of hours on day, with its
// pre-market, regular and post-market sessions, each left out when it has
// no interval, in New York's time with its offset.
func writeProduct(b *bytes.Buffer, day nytime.Date, marketType, product, name string, sessions [3][]span) {
	fmt.Fprintf(b, `%q:{"date":%q,"marketType":%q,"product":%q,"productName":%q,"isOpen":true,"sessionHours":{`,
		product, day, marketType, product, name)
	first := true
	for i, key := range []string{"preMarket", "regularMarket", "postMarket"} {
		if len(sessions[i]) == 0 {
			continue
		}
		if !first {
			b.WriteByte(',')
		}
		first = false
		fmt.Fprintf(b, "%q:[", key)
		for j, sp := range sessions[i] {
			if j > 0 {
				b.WriteByte(',')
			}
			fmt.Fprintf(b, `{"start":%q,"end":%q}`, nyTime(sp.start), nyTime(sp.end))
		}
		b.WriteByte(']')
	}
	b.WriteString("}}")
}

// nyTime writes t in New York's time with its offset, to the second, as
// Schwab writes the ends of a session.
func nyTime(t time.Time) string { return t.In(nytime.NewYork()).Format(time.RFC3339) }

// The indexes whose movers GET /marketdata/v1/movers/{symbol_id} ranks,
// the sorts it takes and its frequencies, as Schwab's spec lists them.
var (
	moverIndexes = []string{
		"$DJI", "$COMPX", "$SPX", "NYSE", "NASDAQ", "OTCBB", "INDEX_ALL", "EQUITY_ALL", "OPTION_ALL", "OPTION_PUT", "OPTION_CALL",
	}
	moverSorts       = []string{"VOLUME", "TRADES", "PERCENT_CHANGE_UP", "PERCENT_CHANGE_DOWN"}
	moverFrequencies = []string{"0", "1", "5", "10", "30", "60"}
)

// MoverIndexes returns the indexes whose movers the fake serves, in the
// spec's order.
func MoverIndexes() []string { return slices.Clone(moverIndexes) }

// noMovers is Schwab's answer of movers on a date without a session.
const noMovers = `{"screeners":[]}`

// SetMovers sets what GET /marketdata/v1/movers/{index} sends for index,
// one of the eleven that Schwab's spec lists, on a date with a session:
// body, a JSON object, as given, such as {"screeners":[...]}. "" takes the
// index's movers out of the world.
func (s *Server) SetMovers(index, body string) {
	s.t.Helper()
	s.mu.Lock()
	err := s.setMovers(index, body)
	s.mu.Unlock()
	if err != nil {
		s.t.Errorf("schwabtest: SetMovers: %v", err)
	}
}

// setMovers is SetMovers. It needs the lock.
func (s *Server) setMovers(index, body string) error {
	switch {
	case !slices.Contains(moverIndexes, index):
		return fmt.Errorf("no index of movers is called %q", index)
	case body != "" && !isObject(body):
		return errors.New("an answer of movers is not a JSON object")
	}
	if s.movers == nil {
		s.movers = map[string]string{}
	}
	if body == "" {
		delete(s.movers, index)
	} else {
		s.movers[index] = body
	}
	return nil
}

// moversAnswer answers GET /marketdata/v1/movers/{symbol_id}: on a date of
// the fake's clock that the NYSE has no session on, no movers, as Schwab
// sent in 2026 for every index on such a date; on a date with a session,
// at any hour, the movers that SetMovers or LoadFixtures set for the
// index, as given, whatever the sort and frequency asked, as Schwab is
// reported to ignore both, or none when the world has none. An index that
// is none of the spec's gets a 404, as the spec has it, and a sort or a
// frequency that is none of its a 400, each in words that say they are a
// guess. It needs the lock.
func (s *Server) moversAnswer(index string, q url.Values) answer {
	switch {
	case !slices.Contains(moverIndexes, index):
		return s.marketError(http.StatusNotFound, "Not Found", "", "a guess: Schwab's answer to an index it does not rank is not recorded")
	case q.Has("sort") && !slices.Contains(moverSorts, q.Get("sort")):
		return s.badRequest("sort", "Schwab's answer to a sort that is none of its spec's is not recorded")
	case q.Has("frequency") && !slices.Contains(moverFrequencies, q.Get("frequency")):
		return s.badRequest("frequency", "Schwab's answer to a frequency that is none of its spec's is not recorded")
	}
	if _, open, err := nyse.On(nytime.DateOf(s.now())); err != nil || !open {
		return s.built(http.StatusOK, []byte(noMovers))
	}
	if body, ok := s.movers[index]; ok {
		return s.built(http.StatusOK, []byte(body))
	}
	return s.built(http.StatusOK, []byte(noMovers))
}
