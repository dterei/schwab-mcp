package schwabtest

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dterei/schwab-mcp/internal/nytime"
)

// A chain is one underlying's option chain, as the fake serves it: the
// whole chain that a test or a fixture gave, which each request filters.
type chain struct {
	symbol string
	body   []byte   // as given
	top    []member // body's members
	price  float64  // underlyingPrice, which a strike count centers on
	// sides are the calls and the puts, by expiration in the order given.
	sides [2][]chainExpiration
}

// A chainExpiration is one expiration of one side of a chain.
type chainExpiration struct {
	date    nytime.Date
	strikes []chainStrike
}

// A chainStrike is one strike key of an expiration, and its contracts.
type chainStrike struct {
	key       string
	strike    float64
	contracts []chainContract
}

// A chainContract is one contract, as given, and what the filters read.
type chainContract struct {
	json        []byte
	itm         bool // inTheMoney
	nonStandard bool
}

// chainMapKeys are the keys of a chain's calls and puts.
var chainMapKeys = [2]string{"callExpDateMap", "putExpDateMap"}

// readChain reads body, a whole option chain as Schwab sends one: an
// object with a symbol, a string that is not empty, and callExpDateMap and
// putExpDateMap, each an object of expiration keys such as "2026-12-18:35",
// each an object of strike keys, each a list of contracts. Of each
// contract, inTheMoney and nonStandard are read where they are booleans.
func readChain(body string) (*chain, error) {
	b := []byte(body)
	if !isObject(body) {
		return nil, errors.New("a chain is not a JSON object")
	}
	top, err := members(b, space(b, 0))
	if err != nil {
		return nil, err
	}
	c := &chain{body: b, top: top}
	var maps [2][]byte
	for _, m := range top {
		v := b[m.valStart:m.valEnd]
		switch {
		case keyIs(m, "symbol"):
			c.symbol, _ = jsonText(v)
		case keyIs(m, "underlyingPrice"):
			c.price, _ = strconv.ParseFloat(string(v), 64)
		case keyIs(m, chainMapKeys[0]):
			maps[0] = v
		case keyIs(m, chainMapKeys[1]):
			maps[1] = v
		}
	}
	if c.symbol == "" {
		return nil, errors.New("a chain has no symbol")
	}
	for i, m := range maps {
		if m == nil {
			return nil, fmt.Errorf("the chain of %s has no %s", c.symbol, chainMapKeys[i])
		}
		exps, err := members(m, 0)
		if err != nil {
			return nil, fmt.Errorf("the chain of %s: %s is not an object", c.symbol, chainMapKeys[i])
		}
		for _, e := range exps {
			day, _, _ := strings.Cut(e.key, ":")
			if _, err := time.Parse(time.DateOnly, day); err != nil {
				return nil, fmt.Errorf("the chain of %s: the expiration key %q is no date", c.symbol, e.key)
			}
			ex := chainExpiration{date: nytime.Date(day)}
			strikes, err := members(m, e.valStart)
			if err != nil {
				return nil, fmt.Errorf("the chain of %s: the expiration %s is not an object", c.symbol, e.key)
			}
			for _, s := range strikes {
				k, err := strconv.ParseFloat(s.key, 64)
				if err != nil {
					return nil, fmt.Errorf("the chain of %s: the strike key %q is no number", c.symbol, s.key)
				}
				list, err := elements(m[s.valStart:s.valEnd])
				if err != nil {
					return nil, fmt.Errorf("the chain of %s: the strike %s of %s is not a list", c.symbol, s.key, e.key)
				}
				st := chainStrike{key: s.key, strike: k}
				for _, raw := range list {
					var probe struct {
						InTheMoney  bool `json:"inTheMoney"`
						NonStandard bool `json:"nonStandard"`
					}
					_ = json.Unmarshal(raw, &probe) // a value of another kind reads as false
					st.contracts = append(st.contracts, chainContract{json: raw, itm: probe.InTheMoney, nonStandard: probe.NonStandard})
				}
				ex.strikes = append(ex.strikes, st)
			}
			c.sides[i] = append(c.sides[i], ex)
		}
	}
	return c, nil
}

// SetChains adds option chains to the world, each a whole chain as Schwab
// would send it with every expiration and strike and the underlying's
// quote, which replaces the chain of its symbol, if there is one. The
// fake filters each request's answer from it, as chainsAnswer says.
func (s *Server) SetChains(chains ...string) {
	s.t.Helper()
	s.mu.Lock()
	err := s.setChains(chains...)
	s.mu.Unlock()
	if err != nil {
		s.t.Errorf("schwabtest: SetChains: %v", err)
	}
}

// setChains is SetChains. It needs the lock.
func (s *Server) setChains(bodies ...string) error {
	for _, b := range bodies {
		c, err := readChain(b)
		if err != nil {
			return err
		}
		if s.chains == nil {
			s.chains = map[string]*chain{}
		}
		s.chains[c.symbol] = c
	}
	return nil
}

// SetExpirationChain sets what GET /marketdata/v1/expirationchain answers
// for symbol: body, an object whose expirationList is a list of objects,
// each with an expirationDate, a date. The fake sends the expirations from
// its clock's New York date on, with daysToExpiration counted from it.
func (s *Server) SetExpirationChain(symbol, body string) {
	s.t.Helper()
	s.mu.Lock()
	err := s.setExpirationChain(symbol, body)
	s.mu.Unlock()
	if err != nil {
		s.t.Errorf("schwabtest: SetExpirationChain: %v", err)
	}
}

// setExpirationChain is SetExpirationChain. It needs the lock.
func (s *Server) setExpirationChain(symbol, body string) error {
	if _, err := expirationEntries([]byte(body)); err != nil {
		return err
	}
	if s.expirations == nil {
		s.expirations = map[string]string{}
	}
	s.expirations[symbol] = body
	return nil
}

// expirationEntries returns body's members and the elements of its
// expirationList, or what is wrong with it.
func expirationEntries(body []byte) ([][]byte, error) {
	if !isObject(string(body)) {
		return nil, errors.New("an expiration chain is not a JSON object")
	}
	ms, err := members(body, space(body, 0))
	if err != nil {
		return nil, err
	}
	for _, m := range ms {
		if keyIs(m, "expirationList") {
			list, err := elements(body[m.valStart:m.valEnd])
			if err != nil {
				return nil, errors.New("an expiration chain's expirationList is not a list")
			}
			for _, e := range list {
				var probe struct {
					ExpirationDate string `json:"expirationDate"`
				}
				if json.Unmarshal(e, &probe) != nil {
					return nil, errors.New("an expiration is not an object with an expirationDate")
				}
				if _, err := time.Parse(time.DateOnly, probe.ExpirationDate); err != nil {
					return nil, fmt.Errorf("the expirationDate %q is no date", probe.ExpirationDate)
				}
			}
			return list, nil
		}
	}
	return nil, errors.New("an expiration chain has no expirationList")
}

// expirationChainAnswer answers GET /marketdata/v1/expirationchain: the
// expirations that SetExpirationChain or LoadFixtures set for the symbol,
// or else the dates of the chain that SetChains set for it, each as given
// but for its daysToExpiration, counted from the fake's New York date,
// from which date on they are sent; and, for any other symbol, as Schwab
// is reported to answer one without options or that it does not know, an
// empty list and a null status. It needs the lock.
func (s *Server) expirationChainAnswer(q url.Values) answer {
	symbol := q.Get("symbol")
	if symbol == "" {
		return s.badRequest("symbol", "Schwab's answer to a request of an expiration chain without a symbol is not recorded")
	}
	body, ok := s.expirations[symbol]
	if c, has := s.chains[symbol]; !ok && has {
		body, ok = c.expirationChain(), true
	}
	if !ok {
		return s.built(http.StatusOK, []byte(`{"expirationList":[],"status":null}`))
	}
	b := []byte(body)
	list, _ := expirationEntries(b) // checked when it was set
	today := nytime.DateOf(s.now())
	var kept [][]byte
	for _, e := range list {
		var probe struct {
			ExpirationDate nytime.Date `json:"expirationDate"`
		}
		_ = json.Unmarshal(e, &probe)
		if probe.ExpirationDate < today {
			continue
		}
		kept = append(kept, withNumber(e, "daysToExpiration", strconv.Itoa(daysBetween(today, probe.ExpirationDate))))
	}
	ms, _ := members(b, space(b, 0))
	var out []byte
	next := 0
	for _, m := range ms {
		if keyIs(m, "expirationList") {
			out = append(append(out, b[next:m.valStart]...), '[')
			out = append(append(out, bytes.Join(kept, []byte(","))...), ']')
			next = m.valEnd
		}
	}
	return s.built(http.StatusOK, append(out, b[next:]...))
}

// expirationChain returns the expiration chain of c's dates, soonest
// first, as Schwab would send it: of each date, the expirationType and
// settlementType of its first contract, its contracts' optionRoots, each
// once, comma-separated, and standard unless every contract is
// nonStandard; daysToExpiration 0, which the answer counts again.
func (c *chain) expirationChain() string {
	type exp struct {
		Date       nytime.Date `json:"expirationDate"`
		Days       int         `json:"daysToExpiration"`
		Type       string      `json:"expirationType"`
		Settlement string      `json:"settlementType"`
		Roots      string      `json:"optionRoots"`
		Standard   bool        `json:"standard"`
	}
	byDate := map[nytime.Date]*exp{}
	roots := map[nytime.Date][]string{}
	for _, side := range c.sides {
		for _, e := range side {
			for _, st := range e.strikes {
				for _, k := range st.contracts {
					var probe struct {
						ExpirationType string `json:"expirationType"`
						SettlementType string `json:"settlementType"`
						OptionRoot     string `json:"optionRoot"`
					}
					_ = json.Unmarshal(k.json, &probe) // a value of another kind reads as ""
					x := byDate[e.date]
					if x == nil {
						x = &exp{Date: e.date, Type: probe.ExpirationType, Settlement: probe.SettlementType}
						byDate[e.date] = x
					}
					x.Standard = x.Standard || !k.nonStandard
					if probe.OptionRoot != "" && !slices.Contains(roots[e.date], probe.OptionRoot) {
						roots[e.date] = append(roots[e.date], probe.OptionRoot)
					}
				}
			}
		}
	}
	list := []*exp{}
	for _, d := range slices.Sorted(maps.Keys(byDate)) {
		x := byDate[d]
		x.Roots = strings.Join(roots[d], ",")
		list = append(list, x)
	}
	b, err := json.Marshal(map[string]any{"expirationList": list, "status": nil})
	if err != nil {
		panic("schwabtest: encoding an expiration chain: " + err.Error())
	}
	return string(b)
}

// daysBetween returns the calendar days from one date to another.
func daysBetween(from, to nytime.Date) int {
	f, _ := time.Parse(time.DateOnly, string(from))
	t, _ := time.Parse(time.DateOnly, string(to))
	return int(math.Round(t.Sub(f).Hours() / 24))
}

// withNumber returns obj, a JSON object, with the value of every member
// keyed key, in any case, that is a number replaced by value.
func withNumber(obj []byte, key, value string) []byte {
	ms, err := members(obj, space(obj, 0))
	if err != nil {
		return obj
	}
	var out []byte
	next := 0
	for _, m := range ms {
		if c := obj[m.valStart]; !keyIs(m, key) || c != '-' && (c < '0' || c > '9') {
			continue
		}
		out = append(append(out, obj[next:m.valStart]...), value...)
		next = m.valEnd
	}
	return append(out, obj[next:]...)
}

// The values that the fake takes of a request's filters, beside none.
var (
	chainContractTypes = []string{"CALL", "PUT", "ALL"}
	chainRanges        = []string{"ITM", "NTM", "OTM", "SAK", "SBK", "SNK", "ALL"}
	chainMonths        = []string{"JAN", "FEB", "MAR", "APR", "MAY", "JUN", "JUL", "AUG", "SEP", "OCT", "NOV", "DEC", "ALL"}
	chainOptionTypes   = []string{"S", "NS", "ALL"}
)

// chainFilter is what a request of an option chain keeps.
type chainFilter struct {
	sides       [2]bool // the calls, the puts
	from, to    nytime.Date
	month       int // 1 to 12, or 0 for every month
	strikeCount *int
	strike      *float64
	itm, otm    bool
	standard    *bool // only standard contracts, or only the others; nil for both
	underlying  bool
}

// chainFilterOf reads q, a request of an option chain, as the fake's
// clock, now, has it, or returns the 400 that Schwab answers it with. It
// needs the lock.
func (s *Server) chainFilterOf(q url.Values) (chainFilter, *answer) {
	f := chainFilter{sides: [2]bool{true, true}}
	bad := func(parameter, what string) (chainFilter, *answer) {
		a := s.badRequest(parameter, what)
		return chainFilter{}, &a
	}
	one := func(name string, list []string) (string, bool) {
		v := q.Get(name)
		return v, v == "" || slices.Contains(list, v)
	}
	switch v, ok := one("contractType", chainContractTypes); {
	case !ok:
		return bad("contractType", "valid values are CALL, PUT and ALL")
	case v == "CALL":
		f.sides[1] = false
	case v == "PUT":
		f.sides[0] = false
	}
	switch v, ok := one("range", chainRanges); {
	case !ok:
		return bad("range", "valid values are ITM, NTM, OTM, SAK, SBK, SNK and ALL")
	case v == "ITM":
		f.itm = true
	case v == "OTM":
		f.otm = true
	case v == "NTM":
		return bad("range", "the fake does not serve NTM, which Schwab answers with a window near the money whose width is not known")
	}
	switch v, ok := one("expMonth", chainMonths); {
	case !ok:
		return bad("expMonth", "valid values are JAN to DEC and ALL")
	case v != "" && v != "ALL":
		f.month = slices.Index(chainMonths, v) + 1
	}
	switch v, ok := one("optionType", chainOptionTypes); {
	case !ok:
		return bad("optionType", "valid values are S, NS and ALL")
	case v == "S":
		f.standard = new(true)
	case v == "NS":
		f.standard = new(false)
	}
	if v := q.Get("strategy"); v != "" && v != "SINGLE" && v != "ANALYTICAL" {
		return bad("strategy", "the fake serves only the strategies SINGLE and ANALYTICAL")
	}
	today := nytime.DateOf(s.now())
	for _, p := range []struct {
		name string
		to   *nytime.Date
	}{{"fromDate", &f.from}, {"toDate", &f.to}} {
		v := q.Get(p.name)
		if v == "" {
			continue
		}
		if _, err := time.Parse(time.DateOnly, v); err != nil {
			return bad(p.name, "dates are yyyy-MM-dd")
		}
		*p.to = nytime.Date(v)
	}
	switch {
	case f.from != "" && f.from < today:
		return bad("fromDate", "fromDate is not earlier than the current date")
	case f.from != "" && f.to != "" && f.to < f.from:
		return bad("toDate", "toDate is not earlier than fromDate")
	}
	if v := q.Get("strikeCount"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return bad("strikeCount", "strikeCount is an integer")
		}
		f.strikeCount = &n
	} else if v := q.Get("strike"); v != "" {
		k, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return bad("strike", "strike is a number")
		}
		f.strike = &k
	}
	f.underlying = q.Get("includeUnderlyingQuote") == "true"
	return f, nil
}

// chainsAnswer answers GET /marketdata/v1/chains from the chain of the
// symbol that SetChains or LoadFixtures set, as Schwab is reported to:
// the symbol as sent, in its case; contractType's side, the other's map
// {}; the expirations from fromDate to toDate, both included, of
// expMonth's month, and from the fake's New York date on, each key's days
// and each contract's daysToExpiration counted from that date; of each
// expiration, strikeCount strikes, half of them, rounded down, below the
// chain's underlyingPrice and the rest at or above it, without taking more
// on one side where the other runs short, every strike for a negative
// count and none for 0; or, without a strikeCount, strike's alone;
// range's ITM or OTM contracts, SAK, SBK, SNK and ALL changing nothing,
// and NTM, whose rule is not known, refused with a 400; optionType's
// standard or other contracts; the underlying's quote with
// includeUnderlyingQuote=true, and null without; and numberOfContracts
// counted again. An expiration that keeps no contract is left out, and a
// chain that keeps none sends underlyingPrice, interestRate, volatility,
// daysToExpiration and dividendYield as 0.0, as Schwab's one empty chain
// seen did. A symbol that the world has a quote of but no chain gets a
// chain without contracts, if it is a stock's, a fund's or an index's,
// such as a mutual fund's, and Schwab's 400 otherwise, as a future's, a
// currency pair's or an option's does; any other symbol gets Schwab's 400.
// Every other member of the chain is sent as given. It needs the lock.
func (s *Server) chainsAnswer(q url.Values) answer {
	symbol := q.Get("symbol")
	if symbol == "" {
		return s.badRequest("symbol", "Schwab's answer to a request of a chain without a symbol is not recorded")
	}
	f, refused := s.chainFilterOf(q)
	if refused != nil {
		return *refused
	}
	c, ok := s.chains[symbol]
	if !ok {
		qt := s.quoteFor(symbol)
		if qt == nil || qt.symbol != symbol {
			return s.badRequest("symbol", "Bad Request: Schwab does not know the symbol")
		}
		if !slices.Contains([]string{"", "EQUITY", "MUTUAL_FUND", "INDEX"}, qt.assetType) {
			return s.badRequest("symbol", "Bad Request: Schwab lists no chain of a "+qt.assetType)
		}
		return s.built(http.StatusOK, emptyChain(qt, f.underlying))
	}
	today := nytime.DateOf(s.now())
	var maps [2][]byte
	count := 0
	for i, side := range c.sides {
		var exps [][]byte
		for _, e := range side {
			t, _ := time.Parse(time.DateOnly, string(e.date))
			switch {
			case !f.sides[i], e.date < today, f.from != "" && e.date < f.from, f.to != "" && e.date > f.to,
				f.month != 0 && int(t.Month()) != f.month:
				continue
			}
			days := strconv.Itoa(daysBetween(today, e.date))
			var strikes [][]byte
			for _, st := range c.keptStrikes(e, f) {
				var kept [][]byte
				for _, k := range st.contracts {
					switch {
					case f.itm && !k.itm, f.otm && k.itm, f.standard != nil && *f.standard == k.nonStandard:
						continue
					}
					kept = append(kept, withNumber(k.json, "daysToExpiration", days))
				}
				if len(kept) == 0 {
					continue
				}
				count += len(kept)
				key, _ := json.Marshal(st.key)
				strikes = append(strikes, slices.Concat(key, []byte(":["), bytes.Join(kept, []byte(",")), []byte("]")))
			}
			if len(strikes) == 0 {
				continue
			}
			key, _ := json.Marshal(string(e.date) + ":" + days)
			exps = append(exps, slices.Concat(key, []byte(":{"), bytes.Join(strikes, []byte(",")), []byte("}")))
		}
		maps[i] = slices.Concat([]byte("{"), bytes.Join(exps, []byte(",")), []byte("}"))
	}
	var out []byte
	next := 0
	for _, m := range c.top {
		var v []byte
		switch {
		case keyIs(m, chainMapKeys[0]):
			v = maps[0]
		case keyIs(m, chainMapKeys[1]):
			v = maps[1]
		case keyIs(m, "numberOfContracts"):
			v = []byte(strconv.Itoa(count))
		case keyIs(m, "underlying") && !f.underlying:
			v = []byte("null")
		case count == 0 && slices.ContainsFunc(emptyChainZeros, func(k string) bool { return keyIs(m, k) }):
			v = []byte("0.0")
		default:
			continue
		}
		out = append(append(out, c.body[next:m.valStart]...), v...)
		next = m.valEnd
	}
	return s.built(http.StatusOK, append(out, c.body[next:]...))
}

// keptStrikes returns the strikes of e that f keeps: by f's strike count,
// of the strikes that e's date has on either side of c, or f's strike.
func (c *chain) keptStrikes(e chainExpiration, f chainFilter) []chainStrike {
	switch {
	case f.strikeCount != nil && *f.strikeCount < 0:
		return e.strikes
	case f.strikeCount != nil:
		var all []float64
		for _, side := range c.sides {
			for _, x := range side {
				if x.date != e.date {
					continue
				}
				for _, st := range x.strikes {
					if !slices.Contains(all, st.strike) {
						all = append(all, st.strike)
					}
				}
			}
		}
		slices.Sort(all)
		at := sortSearch(all, c.price)
		n := *f.strikeCount
		below, above := all[max(0, at-n/2):at], all[at:min(len(all), at+n-n/2)]
		keep := slices.Concat(below, above)
		return slices.DeleteFunc(slices.Clone(e.strikes), func(st chainStrike) bool { return !slices.Contains(keep, st.strike) })
	case f.strike != nil:
		return slices.DeleteFunc(slices.Clone(e.strikes), func(st chainStrike) bool { return st.strike != *f.strike })
	}
	return e.strikes
}

// sortSearch returns the index of the first of sorted, an ascending list,
// at or above p.
func sortSearch(sorted []float64, p float64) int {
	i, _ := slices.BinarySearch(sorted, p)
	return i
}

// emptyChainZeros are the members that Schwab's one empty chain seen, of
// SPY for a window without an expiration, sent as 0.0.
var emptyChainZeros = []string{"underlyingPrice", "interestRate", "volatility", "daysToExpiration", "dividendYield"}

// emptyChain returns the chain without contracts that Schwab sends for a
// symbol it knows without options, such as SWPPX: its zeros, its asset
// type as qt, the world's quote of it, has it, and, with underlying, the
// underlying's quote made from qt.
func emptyChain(qt *quote, underlying bool) []byte {
	key, _ := json.Marshal(qt.symbol)
	assetType, _ := json.Marshal(cmp.Or(qt.assetType, "EQUITY"))
	u := []byte("null")
	if underlying {
		u = chainUnderlying(qt)
	}
	return fmt.Appendf(nil, `{"symbol":%s,"status":"SUCCESS","underlying":%s,"strategy":"SINGLE","interval":0.0,`+
		`"isDelayed":false,"isIndex":%t,"interestRate":0.0,"underlyingPrice":0.0,"volatility":0.0,"daysToExpiration":0.0,`+
		`"dividendYield":0.0,"numberOfContracts":0,"assetMainType":%s,"assetSubType":"","isChainTruncated":false,`+
		`"callExpDateMap":{},"putExpDateMap":{}}`, key, u, strings.HasPrefix(qt.symbol, "$"), assetType)
}

// chainUnderlying returns a chain's underlying, its 23 keys, made from qt,
// the world's quote of it: each figure from the quote's figure of its
// meaning, and 0 where the quote has none, since Schwab sends every key.
func chainUnderlying(qt *quote) []byte {
	var q struct {
		Realtime  bool                       `json:"realtime"`
		Quote     map[string]json.RawMessage `json:"quote"`
		Reference map[string]json.RawMessage `json:"reference"`
	}
	_ = json.Unmarshal([]byte(qt.json), &q) // what is not of its kind reads as 0
	figure := func(from map[string]json.RawMessage, key string) json.RawMessage {
		if v, ok := from[key]; ok {
			var f float64
			if json.Unmarshal(v, &f) == nil {
				return v
			}
		}
		return json.RawMessage("0")
	}
	text := func(key string) string {
		s, _ := jsonText(q.Reference[key])
		return s
	}
	u := []struct {
		key   string
		value any
	}{
		{"symbol", qt.symbol},
		{"description", text("description")},
		{"change", figure(q.Quote, "netChange")},
		{"percentChange", figure(q.Quote, "netPercentChange")},
		{"close", figure(q.Quote, "closePrice")},
		{"quoteTime", figure(q.Quote, "quoteTime")},
		{"tradeTime", figure(q.Quote, "tradeTime")},
		{"bid", figure(q.Quote, "bidPrice")},
		{"ask", figure(q.Quote, "askPrice")},
		{"last", figure(q.Quote, "lastPrice")},
		{"mark", figure(q.Quote, "mark")},
		{"markChange", figure(q.Quote, "markChange")},
		{"markPercentChange", figure(q.Quote, "markPercentChange")},
		{"bidSize", figure(q.Quote, "bidSize")},
		{"askSize", figure(q.Quote, "askSize")},
		{"highPrice", figure(q.Quote, "highPrice")},
		{"lowPrice", figure(q.Quote, "lowPrice")},
		{"openPrice", figure(q.Quote, "openPrice")},
		{"totalVolume", figure(q.Quote, "totalVolume")},
		{"exchangeName", text("exchangeName")},
		{"fiftyTwoWeekHigh", figure(q.Quote, "52WeekHigh")},
		{"fiftyTwoWeekLow", figure(q.Quote, "52WeekLow")},
		{"delayed", !q.Realtime},
	}
	var b bytes.Buffer
	b.WriteByte('{')
	for i, m := range u {
		if i > 0 {
			b.WriteByte(',')
		}
		k, _ := json.Marshal(m.key)
		v, _ := json.Marshal(m.value)
		b.Write(k)
		b.WriteByte(':')
		b.Write(v)
	}
	b.WriteByte('}')
	return b.Bytes()
}
