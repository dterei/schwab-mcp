package schwab

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
)

// MoverIndex is what GET /marketdata/v1/movers/{symbol_id} ranks the
// movers of: an index's members, an exchange's listings, or all of a kind.
type MoverIndex string

// The indexes that every client lists. Schwab's streamer names $SPX and
// INDEX_ALL otherwise ($SPX.X, INDEX_AL); these are the REST names.
const (
	MoversDJI        MoverIndex = "$DJI"
	MoversCOMPX      MoverIndex = "$COMPX"
	MoversSPX        MoverIndex = "$SPX"
	MoversNYSE       MoverIndex = "NYSE"
	MoversNASDAQ     MoverIndex = "NASDAQ"
	MoversOTCBB      MoverIndex = "OTCBB"
	MoversIndexAll   MoverIndex = "INDEX_ALL"
	MoversEquityAll  MoverIndex = "EQUITY_ALL"
	MoversOptionAll  MoverIndex = "OPTION_ALL"
	MoversOptionPut  MoverIndex = "OPTION_PUT"
	MoversOptionCall MoverIndex = "OPTION_CALL"
)

// MoverIndexes returns every index, in the spec's order.
func MoverIndexes() []MoverIndex {
	return []MoverIndex{
		MoversDJI, MoversCOMPX, MoversSPX, MoversNYSE, MoversNASDAQ, MoversOTCBB,
		MoversIndexAll, MoversEquityAll, MoversOptionAll, MoversOptionPut, MoversOptionCall,
	}
}

// MoverSort is how Schwab is asked to rank movers. Schwab is reported to
// ignore it in 2026, ranking by volume whatever is asked.
type MoverSort string

// The sorts.
const (
	MoversByVolume      MoverSort = "VOLUME"
	MoversByTrades      MoverSort = "TRADES"
	MoversByPercentUp   MoverSort = "PERCENT_CHANGE_UP"
	MoversByPercentDown MoverSort = "PERCENT_CHANGE_DOWN"
)

// MoverSorts returns every sort, in the spec's order.
func MoverSorts() []MoverSort {
	return []MoverSort{MoversByVolume, MoversByTrades, MoversByPercentUp, MoversByPercentDown}
}

// moverFrequencies are the frequencies that Schwab's spec lists.
var moverFrequencies = []int{0, 1, 5, 10, 30, 60}

// MaxMovers is the most movers that Schwab sends: its top 10, which every
// answer seen with movers held.
const MaxMovers = 10

// MoversQuery asks for an index's movers.
type MoversQuery struct {
	Index MoverIndex
	// Sort is sent as given; "" sends none.
	Sort MoverSort
	// Frequency is, by Schwab's streamer guide of the same screener, the
	// window in minutes that Volume and Trades count over: 1, 5, 10, 30 or
	// 60, or 0, the whole day, which sends none. Schwab is reported to
	// ignore it in 2026.
	Frequency int
}

// values returns the query parameters of q, or an error for a query that
// Schwab would refuse.
func (q MoversQuery) values() (url.Values, error) {
	switch {
	case !slices.Contains(MoverIndexes(), q.Index):
		return nil, fmt.Errorf("a query of movers' index %q is none of %v", q.Index, MoverIndexes())
	case q.Sort != "" && !slices.Contains(MoverSorts(), q.Sort):
		return nil, fmt.Errorf("a query of movers' sort %q is none of %v", q.Sort, MoverSorts())
	case !slices.Contains(moverFrequencies, q.Frequency):
		return nil, fmt.Errorf("a query of movers' frequency %d is none of %v", q.Frequency, moverFrequencies)
	}
	v := url.Values{}
	if q.Sort != "" {
		v.Set("sort", string(q.Sort))
	}
	if q.Frequency != 0 {
		v.Set("frequency", strconv.Itoa(q.Frequency))
	}
	return v, nil
}

// Movers is Schwab's answer to GET /marketdata/v1/movers/{symbol_id}: at
// most MaxMovers, by volume, largest first, in every answer seen. On a
// date without a session Schwab sends none (2026); read after the close
// in 2024, it sent rows whose change was their last price, which
// Mover.NoPreviousClose tells.
type Movers struct {
	// Screeners are the movers, in the order sent, each a record of its
	// own. An element that is null or not an object is a zero mover with a
	// problem, so that the list keeps its length.
	Screeners []Mover `json:"screeners"`

	// Problems and Raw are as the package doc describes. Problems are the
	// answer's own; each mover has its own.
	Problems []Problem       `json:"problems,omitempty"`
	Raw      json.RawMessage `json:"-"`
}

// UnmarshalJSON decodes an answer of movers leniently, as the package doc
// describes. It never fails.
func (a *Movers) UnmarshalJSON(b []byte) error {
	type plain Movers
	var w struct {
		plain
		Problems json.RawMessage `json:"problems"` // Schwab's, as decode says
	}
	isObject, err := decode(b, &w)
	*a = Movers(w.plain)
	a.Problems, a.Raw = recordProblems(b, a, isObject, err, "problems"), copyRaw(b)
	return nil
}

// Mover is one of an index's movers. Every key below is sent on every
// mover seen but those marked otherwise; there are no times, so an answer
// is as of its request.
type Mover struct {
	// Symbol is a stock's or fund's, and for the option indexes, by the
	// streamer's screener, an OCC symbol.
	Symbol string `json:"symbol"`
	// Description is Schwab's short name of the security, in either case,
	// often cut near 20 characters with a class after, as in "PALANTIR
	// TECHNOLOGIE A"; an option's spells out its contract.
	Description string  `json:"description"`
	LastPrice   float64 `json:"lastPrice"`
	// NetChange is the change from the previous close, and
	// NetPercentChange that change as a fraction, to 4 places: 0.0257 is
	// 2.57%, unlike a quote's, which is in percent. It has differed from
	// NetChange / (LastPrice - NetChange) by more than rounding, as
	// though read at another moment.
	NetChange        float64 `json:"netChange"`
	NetPercentChange float64 `json:"netPercentChange"`
	// Volume and Trades are the symbol's, over the query's frequency, the
	// day by default; TotalVolume is the index's or the market's for the
	// day, the same on every mover of an answer; MarketShare is the
	// mover's share, in percent, to 2 places, of the ranking field's
	// total: of TotalVolume while Schwab ranks by volume. Whole numbers,
	// float64 as a quote's volumes are.
	Volume      float64 `json:"volume"`
	Trades      float64 `json:"trades"`
	TotalVolume float64 `json:"totalVolume"`
	MarketShare float64 `json:"marketShare"`

	// Direction, up or down, Last and Change are the spec's, which no
	// answer has had.
	Direction string   `json:"direction,omitzero"`
	Last      *float64 `json:"last,omitempty"`
	Change    *float64 `json:"change,omitempty"`

	// Problems and Raw are as the package doc describes.
	Problems []Problem       `json:"problems,omitempty"`
	Raw      json.RawMessage `json:"-"`
}

// UnmarshalJSON decodes one mover leniently, as the package doc describes.
// It never fails. Null decodes to a zero mover with a problem, since a
// mover is an element of a list, which no key of the answer reports
// missing.
func (m *Mover) UnmarshalJSON(b []byte) error {
	if isNull(b) {
		*m = Mover{Problems: []Problem{{What: sent(trimSpace(b), "an object")}}, Raw: copyRaw(b)}
		return nil
	}
	type plain Mover
	var w struct {
		plain
		Problems json.RawMessage `json:"problems"` // Schwab's, as decode says
	}
	isObject, err := decode(b, &w)
	*m = Mover(w.plain)
	ps := recordProblems(b, m, isObject, err, "problems")
	if isObject {
		need(&ps, m.Symbol != "", "symbol")
	}
	m.Problems, m.Raw = ps, copyRaw(b)
	return nil
}

// NoPreviousClose reports whether Schwab sent a change equal to the last
// price, as it did for every mover read after the close or on a weekend
// in 2024, as though the previous close were 0, with NetPercentChange 1:
// NetChange and NetPercentChange then mean nothing.
func (m Mover) NoPreviousClose() bool { return m.LastPrice != 0 && m.NetChange == m.LastPrice }

// Movers returns the movers that q asks for. None is an answer, not an
// error. The index is sent as Schwab names it, its $ unescaped.
func (c *Client) Movers(ctx context.Context, q MoversQuery) (Movers, error) {
	query, err := q.values()
	if err != nil {
		return Movers{}, err
	}
	r, err := c.get(ctx, "/marketdata/v1/movers/"+url.PathEscape(string(q.Index)), query)
	if err != nil {
		return Movers{}, err
	}
	return one[Movers](r, "the movers")
}
