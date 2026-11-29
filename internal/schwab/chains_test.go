package schwab

import (
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/schwab/schwabtest"
)

// An option chain's callExpDateMap and putExpDateMap are objects of
// expiration keys, each an object of strike keys, each a list of
// contracts, which OptionChain reads by hand into slices of its own shape.
// The tests that walk a record's type against Schwab's JSON walk such a
// field as the list of its contracts, its two levels of keys, which carry
// data, left out of paths, as array indexes are.

// keyedType is the type of a field that Schwab sends as such objects.
var keyedType = reflect.TypeFor[[]OptionExpiration]()

// keyedDepth is how many levels of keys such a field has above its lists.
const keyedDepth = 2

// leafType returns t, a field's type, or, for keyedType, the type of the
// lists at its leaves.
func leafType(t reflect.Type) reflect.Type {
	if t == keyedType {
		return reflect.TypeFor[[]OptionContract]()
	}
	return t
}

// keyedLeaves returns the lists at the leaves of v, the JSON of a field of
// keyedType decoded as any, each value of each value of an object of
// objects, in the order of their sorted keys; or nil for anything else.
func keyedLeaves(v any) []any {
	var out []any
	m, _ := v.(map[string]any)
	for _, k := range slices.Sorted(maps.Keys(m)) {
		inner, _ := m[k].(map[string]any)
		for _, j := range slices.Sorted(maps.Keys(inner)) {
			out = append(out, inner[j])
		}
	}
	return out
}

// A dataKey is a key of a field of keyedType in a path of keys and array
// indexes, which, like an index, leads to a value but names no field.
type dataKey string

// recordKeys returns path, keys that lead into a record of type t, as
// encoding/json matches them, without the data keys of the fields of
// keyedType; and whether path leads past them, rather than ending at one.
func recordKeys(t reflect.Type, path []string) ([]string, bool) {
	var out []string
	for i := 0; i < len(path); i++ {
		out = append(out, path[i])
		f, _, ok := fieldAt(t, out)
		if !ok || f.Type != keyedType || i == len(path)-1 {
			continue
		}
		if i+keyedDepth >= len(path)-1 {
			return out, false
		}
		i += keyedDepth
	}
	return out, true
}

// schwabShaped returns enc, the encoding of a record of type t decoded as
// any, with each field of keyedType written back in Schwab's shape: an
// object of each expiration's key, holding an object of each strike's key,
// holding its contracts; at any depth through objects and lists.
func schwabShaped(t reflect.Type, enc any) any {
	t = derefType(t)
	switch {
	case t.Kind() == reflect.Slice:
		list, ok := enc.([]any)
		if !ok {
			return enc
		}
		out := make([]any, len(list))
		for i, e := range list {
			out[i] = schwabShaped(t.Elem(), e)
		}
		return out
	case t.Kind() != reflect.Struct || t == timeType:
		return enc
	}
	m, ok := enc.(map[string]any)
	if !ok {
		return enc
	}
	out := maps.Clone(m)
	for f := range t.Fields() {
		name := jsonName(f)
		v, ok := out[name]
		if name == "" || !ok {
			continue
		}
		if f.Type != keyedType {
			out[name] = schwabShaped(f.Type, v)
			continue
		}
		exps, _ := v.([]any)
		obj := &orderedObject{}
		for _, e := range exps {
			em, _ := e.(map[string]any)
			strikes := &orderedObject{}
			ss, _ := em["strikes"].([]any)
			for _, s := range ss {
				sm, _ := s.(map[string]any)
				key, _ := sm["key"].(string)
				strikes.add(key, schwabShaped(reflect.TypeFor[[]OptionContract](), sm["contracts"]))
			}
			key, _ := em["key"].(string)
			obj.add(key, strikes)
		}
		out[name] = obj
	}
	return out
}

// An orderedObject is a JSON object whose members keep their order.
type orderedObject struct {
	keys []string
	vals []any
}

// add adds a member.
func (o *orderedObject) add(key string, v any) {
	o.keys, o.vals = append(o.keys, key), append(o.vals, v)
}

// MarshalJSON writes o's members in order.
func (o *orderedObject) MarshalJSON() ([]byte, error) {
	b := []byte("{")
	for i, k := range o.keys {
		if i > 0 {
			b = append(b, ',')
		}
		key, err := json.Marshal(k)
		if err != nil {
			return nil, err
		}
		v, err := json.Marshal(o.vals[i])
		if err != nil {
			return nil, err
		}
		b = append(append(append(b, key...), ':'), v...)
	}
	return append(b, '}'), nil
}

// baseChain is an option chain without contracts, with every key that
// Schwab sends on every one.
const baseChain = `{"symbol":"AAPL","status":"SUCCESS","strategy":"SINGLE","interval":0.0,"isDelayed":false,"isIndex":false,` +
	`"interestRate":3.882,"underlyingPrice":234.7,"volatility":29.0,"daysToExpiration":0.0,"numberOfContracts":0,` +
	`"assetMainType":"EQUITY","assetSubType":"COE","isChainTruncated":false,"callExpDateMap":{},"putExpDateMap":{}}`

// baseContract is a call of a chain with every key that Schwab sends on
// every contract.
const baseContract = `{"putCall":"CALL","symbol":"AAPL  261218C00200000","description":"AAPL 12/18/2026 200.00 C",` +
	`"exchangeName":"OPR","bid":34.85,"ask":35.5,"last":35.1,"mark":35.175,"bidSize":20,"askSize":62,"bidAskSize":"20X62",` +
	`"lastSize":1,"highPrice":35.3,"lowPrice":33.9,"openPrice":34.0,"closePrice":33.42,"totalVolume":1013,` +
	`"tradeTimeInLong":1794604686917,"quoteTimeInLong":1794604799880,"netChange":1.68,"volatility":28.412,"delta":0.962,` +
	`"gamma":0.001,"theta":-0.041,"vega":0.073,"rho":0.122,"openInterest":1449,"timeValue":0.4,` +
	`"theoreticalOptionValue":35.175,"theoreticalVolatility":29.0,` +
	`"optionDeliverablesList":[{"symbol":"AAPL","assetType":"STOCK","deliverableUnits":100.0,"currencyType":null}],` +
	`"strikePrice":200.0,"expirationDate":"2026-12-18T21:00:00.000+00:00","daysToExpiration":35,"expirationType":"S",` +
	`"lastTradingDay":1797642000000,"multiplier":100.0,"settlementType":"P","deliverableNote":"100 AAPL",` +
	`"percentChange":5.03,"markChange":1.76,"markPercentChange":5.25,"intrinsicValue":34.7,"extrinsicValue":0.4,` +
	`"optionRoot":"AAPL","exerciseType":"A","high52Week":61.4,"low52Week":9.85,"inTheMoney":true,"mini":false,` +
	`"nonStandard":false,"pennyPilot":true}`

// baseExpirationChain is an expiration chain without expirations.
const baseExpirationChain = `{"expirationList":[]}`

// baseExpiration is an expiration with every key that Schwab sends on
// every one.
const baseExpiration = `{"expirationDate":"2026-12-18","daysToExpiration":35,"expirationType":"S","settlementType":"P",` +
	`"optionRoots":"AAPL","standard":true}`

// chainWith returns baseChain whose callExpDateMap is calls and
// putExpDateMap puts, JSON as sent, each {} when "".
func chainWith(calls, puts string) string {
	return withKeys(baseChain, "callExpDateMap", cmpOr(calls, "{}"), "putExpDateMap", cmpOr(puts, "{}"))
}

// cmpOr returns s, or else for "".
func cmpOr(s, or string) string {
	if s == "" {
		return or
	}
	return s
}

// A chain reads its maps in the order sent into Calls and Puts, each
// expiration's date and days and each strike's value from their keys, and
// names, at the map's key, what it cannot read: a map missing, null, of
// another kind or sent twice; a key not of its form or sent twice, whose
// last copy counts in its place; a value of the wrong kind, and a contract
// that is no object, which are passed over; and a contract that disagrees
// with its keys or its side. A contract's own problems come at the map's
// key, each once.
func TestDecodeOptionChain(t *testing.T) {
	put := withKeys(baseContract, "putCall", `"PUT"`, "symbol", `"AAPL  261218P00200000"`, "inTheMoney", "false")
	for _, tc := range []struct {
		name, body string
		calls      []string // each expiration's key, date and days, and strikes
		puts       []string
		problems   []string
	}{
		{"empty", baseChain, []string{}, []string{}, nil},
		{
			"in order", chainWith(`{"2026-12-18:35":{"200.0":[`+baseContract+`]},"2026-11-20:7":{}}`, `{"2026-12-18:35":{"200.0":[`+put+`]}}`),
			[]string{"2026-12-18:35 2026-12-18 35 200.0=200", "2026-11-20:7 2026-11-20 7"},
			[]string{"2026-12-18:35 2026-12-18 35 200.0=200"},
			nil,
		},
		{"maps missing", withKeys(baseChain, "callExpDateMap", "", "putExpDateMap", "null"), nil, nil, missing("callExpDateMap", "putExpDateMap")},
		{"maps of other kinds", chainWith(`[]`, `5`), nil, nil, []string{
			"callExpDateMap: Schwab sent an array where an object was expected",
			"putExpDateMap: Schwab sent a number where an object was expected",
		}},
		{
			"a map sent twice", `{"callExpDateMap":5,"CALLEXPDATEMAP":{},` + chainWith(`{"2026-12-18:35":{}}`, "")[1:],
			[]string{"2026-12-18:35 2026-12-18 35"},
			[]string{},
			[]string{
				"callExpDateMap: Schwab sent a number where an object was expected",
				"callExpDateMap: Schwab sent it more than once, so what it holds is uncertain",
			},
		},
		{"a map whose last copy is null", `{"putExpDateMap":{},` + withKeys(baseChain, "putExpDateMap", "null")[1:], []string{}, nil, missing("putExpDateMap")},
		{
			"keys not of their form", chainWith(`{"2026-12-18":{"two":[],"NaN":[],"inf":[],"0x1p4":[],"1_000":[],"1e3":[],"-5.0":[],"5.":[],".5":[]},`+
				`"2026-02-30:1":{},"2026-12-18:x":{},"2026-12-18:+1":{}}`, ""),
			[]string{"2026-12-18  two= NaN= inf= 0x1p4= 1_000= 1e3= -5.0= 5.= .5=", "2026-02-30:1 ", "2026-12-18:x ", "2026-12-18:+1 "},
			[]string{},
			[]string{
				`callExpDateMap: Schwab sent the expiration key "2026-12-18", which is not a date and a count of days`,
				`callExpDateMap: Schwab sent the strike key "two", which is not a plain decimal`,
				`callExpDateMap: Schwab sent the strike key "NaN", which is not a plain decimal`,
				`callExpDateMap: Schwab sent the strike key "inf", which is not a plain decimal`,
				`callExpDateMap: Schwab sent the strike key "0x1p4", which is not a plain decimal`,
				`callExpDateMap: Schwab sent the strike key "1_000", which is not a plain decimal`,
				`callExpDateMap: Schwab sent the strike key "1e3", which is not a plain decimal`,
				`callExpDateMap: Schwab sent the strike key "-5.0", which is not a plain decimal`,
				`callExpDateMap: Schwab sent the strike key "5.", which is not a plain decimal`,
				`callExpDateMap: Schwab sent the strike key ".5", which is not a plain decimal`,
				`callExpDateMap: Schwab sent the expiration key "2026-02-30:1", which is not a date and a count of days`,
				`callExpDateMap: Schwab sent the expiration key "2026-12-18:x", which is not a date and a count of days`,
				`callExpDateMap: Schwab sent the expiration key "2026-12-18:+1", which is not a date and a count of days`,
			},
		},
		{
			"keys sent twice", chainWith(`{"2026-12-18:35":{"200.0":[],"210.0":[],"200.0":[`+baseContract+`]},"2026-11-20:7":{},"2026-12-18:35":{"210.0":[]}}`, ""),
			[]string{"2026-11-20:7 2026-11-20 7", "2026-12-18:35 2026-12-18 35 210.0="},
			[]string{},
			[]string{
				"callExpDateMap: Schwab sent a strike key more than once; the last copy counts",
				"callExpDateMap: Schwab sent an expiration key more than once; the last copy counts",
			},
		},
		{
			"values of other kinds", chainWith(`{"2026-12-18:35":{"200.0":{},"210.0":[null,5,`+baseContract+`]},"2026-11-20:7":[]}`, ""),
			[]string{"2026-12-18:35 2026-12-18 35 210.0=200"},
			[]string{},
			[]string{
				"callExpDateMap: Schwab sent an object where an array of contracts was expected",
				"callExpDateMap: Schwab sent null where a contract, an object, was expected",
				"callExpDateMap: Schwab sent a number where a contract, an object, was expected",
				"callExpDateMap.strikePrice: a contract's strikePrice is not its strike key",
				"callExpDateMap: Schwab sent an array where an object of strikes was expected",
			},
		},
		{
			"contracts that disagree with their keys", chainWith("", `{"2026-12-19:36":{"210.0":[`+withKeys(baseContract, "strikePrice", `"x"`)+`,`+baseContract+`]}}`),
			[]string{},
			[]string{"2026-12-19:36 2026-12-19 36 210.0=0,200"},
			[]string{
				"putExpDateMap.strikePrice: Schwab sent a string where a number was expected",
				"putExpDateMap.putCall: a contract's putCall is not the side of the map that holds it",
				"putExpDateMap.expirationDate: a contract's expirationDate is not the date of its expiration key",
				"putExpDateMap.daysToExpiration: a contract's daysToExpiration is not the days of its expiration key",
				"putExpDateMap.strikePrice: a contract's strikePrice is not its strike key",
			},
		},
		{
			"contracts' problems, each once", chainWith(`{"2026-12-18:35":{"200.0":[`+withKeys(baseContract, "bid", `"x"`, "expirationDate", "")+`,`+
				withKeys(baseContract, "bid", "true", "expirationDate", "")+`]}}`, ""),
			[]string{"2026-12-18:35 2026-12-18 35 200.0=200,200"},
			[]string{},
			[]string{
				"callExpDateMap.bid: Schwab sent a string where a number was expected",
				"callExpDateMap.expirationDate: missing, though Schwab sends it on every record of its kind",
				"callExpDateMap.bid: Schwab sent a boolean where a number was expected",
			},
		},
	} {
		var c OptionChain
		if err := json.Unmarshal([]byte(tc.body), &c); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := problemStrings(c.Problems); !slices.Equal(got, tc.problems) {
			t.Errorf("%s: problems\n got %q\nwant %q", tc.name, got, tc.problems)
		}
		if got := expirationsText(c.Calls); !slices.Equal(got, tc.calls) || (c.Calls == nil) != (tc.calls == nil) {
			t.Errorf("%s: calls %q, want %q", tc.name, got, tc.calls)
		}
		if got := expirationsText(c.Puts); !slices.Equal(got, tc.puts) || (c.Puts == nil) != (tc.puts == nil) {
			t.Errorf("%s: puts %q, want %q", tc.name, got, tc.puts)
		}
		for _, k := range c.Contracts() {
			if k.problems != nil {
				t.Errorf("%s: a contract keeps its problems: %q", tc.name, k.problems)
			}
		}
	}
}

// expirationsText writes es as text: each one's key, date and days, and
// its strikes' keys and values, the contracts' strike prices after =.
func expirationsText(es []OptionExpiration) []string {
	out := []string{}
	if es == nil {
		return nil
	}
	for _, e := range es {
		var b strings.Builder
		b.WriteString(e.Key + " " + string(e.Date))
		if e.Date != "" {
			b.WriteString(" " + itoa(e.Days))
		}
		for _, st := range e.Strikes {
			var prices []string
			for _, k := range st.Contracts {
				prices = append(prices, ftoa(k.StrikePrice))
			}
			b.WriteString(" " + st.Key + "=" + strings.Join(prices, ","))
		}
		out = append(out, b.String())
	}
	return out
}

// itoa and ftoa write numbers for a test's text.
func itoa(n int) string     { b, _ := json.Marshal(n); return string(b) }
func ftoa(f float64) string { b, _ := json.Marshal(f); return string(b) }

// chains.json reads without problems: six expirations a side, in the
// order sent, with the contracts, the underlying's quote, Schwab's zeros
// and -999s as sent, and the figures that 2026 added.
func TestOptionChainFixture(t *testing.T) {
	c, err := decodeOne[OptionChain](readTestdata(t, "chains.json"))
	if err != nil || len(c.Problems) > 0 {
		t.Fatalf("%q, %v", c.Problems, err)
	}
	if len(c.Calls) != 6 || len(c.Puts) != 6 || c.Calls[0].Key != "2026-11-13:0" || c.Calls[5].Date != "2026-12-18" || c.Calls[5].Days != 35 ||
		len(c.Contracts()) != int(c.NumberOfContracts) || c.Underlying == nil || c.Underlying.Last != 234.7 || c.DividendYield == nil {
		t.Fatalf("the chain: %d calls, %d puts, %d contracts, %+v", len(c.Calls), len(c.Puts), len(c.Contracts()), c.Underlying)
	}
	var found int
	for _, k := range c.Contracts() {
		switch k.Symbol {
		case "AAPL  261218C00200000":
			found++
			if k.Day() != "2026-12-18" || k.DaysToExpiration != 35 || !k.InTheMoney || k.BreakEven == nil || k.SSID == 0 ||
				len(k.OptionDeliverablesList) != 1 || k.OptionDeliverablesList[0].CurrencyType != "" {
				t.Errorf("the deep call: %+v", k)
			}
		case "AAPL  261113C00225000":
			found++
			if k.Volatility != -999 || k.TheoreticalOptionValue != -999 || k.DaysToExpiration != 0 {
				t.Errorf("the call on its last day: %+v", k)
			}
		case "AAPL  261218P00260000":
			found++
			if k.Bid != 0 || k.QuoteTimeInLong != 0 || k.Delta != -999 || k.TheoreticalOptionValue != -1 || k.SSID != -1 ||
				k.LastTradingDay != 0 || !MillisTime(k.TradeTimeInLong).IsZero() {
				t.Errorf("the put never quoted: %+v", k)
			}
		}
	}
	if found != 3 {
		t.Errorf("found %d of the three contracts", found)
	}
}

// A query is sent with its filters, strategy SINGLE and always the
// underlying's choice, and refused before it is sent when Schwab would
// refuse it or send it unbounded: without a symbol, a strike count or a
// strike, both, dates, or in order; with a count out of range, a window
// longer than MaxChainDays, or a value of no list.
func TestChainQueryValues(t *testing.T) {
	base := ChainQuery{Symbol: "AAPL", StrikeCount: 10, From: "2026-11-13", To: "2026-12-13"}
	v, err := base.values()
	if err != nil || v.Encode() != "fromDate=2026-11-13&includeUnderlyingQuote=false&strategy=SINGLE&strikeCount=10&symbol=AAPL&toDate=2026-12-13" {
		t.Errorf("%s, %v", v.Encode(), err)
	}
	full := ChainQuery{
		Symbol: "$SPX", ContractType: "PUT", Strike: 5660.5, From: "2026-11-13", To: "2026-11-13", Range: "OTM",
		ExpMonth: "NOV", OptionType: "S", IncludeUnderlyingQuote: true,
	}
	if v, err := full.values(); err != nil || v.Encode() != "contractType=PUT&expMonth=NOV&fromDate=2026-11-13&includeUnderlyingQuote=true&"+
		"optionType=S&range=OTM&strategy=SINGLE&strike=5660.5&symbol=%24SPX&toDate=2026-11-13" {
		t.Errorf("%s, %v", v.Encode(), err)
	}
	edit := func(f func(q *ChainQuery)) ChainQuery { q := base; f(&q); return q }
	if _, err := edit(func(q *ChainQuery) { q.StrikeCount, q.To = 50, "2026-12-13" }).values(); err != nil {
		t.Errorf("50 strikes over 31 days: %v", err)
	}
	if _, err := edit(func(q *ChainQuery) { q.StrikeCount, q.Strike, q.To = 0, 200, "2029-11-16" }).values(); err != nil {
		t.Errorf("one strike over 1100 days: %v", err)
	}
	for name, q := range map[string]ChainQuery{
		"no symbol":            edit(func(q *ChainQuery) { q.Symbol = "" }),
		"no count nor strike":  edit(func(q *ChainQuery) { q.StrikeCount = 0 }),
		"a negative count":     edit(func(q *ChainQuery) { q.StrikeCount = -1 }),
		"too many strikes":     edit(func(q *ChainQuery) { q.StrikeCount = MaxChainStrikes + 1 }),
		"a count and a strike": edit(func(q *ChainQuery) { q.Strike = 200 }),
		"a negative strike":    edit(func(q *ChainQuery) { q.StrikeCount, q.Strike = 0, -5 }),
		"no from":              edit(func(q *ChainQuery) { q.From = "" }),
		"a to of no date":      edit(func(q *ChainQuery) { q.To = "2026-13-01" }),
		"to before from":       edit(func(q *ChainQuery) { q.To = "2026-11-12" }),
		"too long at 10":       edit(func(q *ChainQuery) { q.To = "2027-04-17" }),
		"too long at 50":       edit(func(q *ChainQuery) { q.StrikeCount, q.To = 50, "2026-12-14" }),
		"too long, one strike": edit(func(q *ChainQuery) { q.StrikeCount, q.Strike, q.To = 0, 200, "2029-11-17" }),
		"a contract type":      edit(func(q *ChainQuery) { q.ContractType = "call" }),
		"a range":              edit(func(q *ChainQuery) { q.Range = "ATM" }),
		"a month":              edit(func(q *ChainQuery) { q.ExpMonth = "DECEMBER" }),
		"an option type":       edit(func(q *ChainQuery) { q.OptionType = "X" }),
	} {
		if v, err := q.values(); err == nil {
			t.Errorf("%s: %s", name, v.Encode())
		}
	}
	if MaxChainDays(10) != 155 || MaxChainDays(50) != 31 || MaxChainDays(0) != 1100 {
		t.Errorf("MaxChainDays: %d, %d, %d", MaxChainDays(10), MaxChainDays(50), MaxChainDays(0))
	}
}

// OptionChain sends its query and reads the fake's answer of the
// fixture's chain; a symbol that Schwab does not know is its 400, a fund
// without options a chain without contracts, and a refused query is not
// sent.
func TestClientOptionChain(t *testing.T) {
	cl, f := fixturesClient(t)
	f.SetNow(func() time.Time { return time.Date(2026, 11, 13, 21, 40, 0, 0, time.UTC) })
	c, err := cl.OptionChain(t.Context(), ChainQuery{Symbol: "AAPL", StrikeCount: 4, From: "2026-11-13", To: "2026-11-20", IncludeUnderlyingQuote: true})
	if err != nil || len(c.Problems) > 0 || len(c.Calls) != 2 || len(c.Puts) != 2 || len(c.Contracts()) != 16 || c.NumberOfContracts != 16 ||
		c.Underlying == nil {
		t.Fatalf("AAPL's two weeks of four strikes: %d calls, %d puts, %q, %v", len(c.Calls), len(c.Puts), c.Problems, err)
	}
	if r := f.Requests(); r[len(r)-1].Route != schwabtest.ChainsRoute {
		t.Errorf("the request: %+v", r[len(r)-1])
	}
	c, err = cl.OptionChain(t.Context(), ChainQuery{Symbol: "SWPPX", StrikeCount: 4, From: "2026-11-13", To: "2026-11-20"})
	if err != nil || len(c.Problems) > 0 || len(c.Calls) != 0 || c.Calls == nil || c.Underlying != nil {
		t.Errorf("a fund: %+v, %v", c, err)
	}
	var se *Error
	if _, err := cl.OptionChain(t.Context(), ChainQuery{Symbol: "ZQZQZ", StrikeCount: 4, From: "2026-11-13", To: "2026-11-20"}); !errors.As(err, &se) ||
		se.Status != 400 {
		t.Errorf("an unknown symbol: %v", err)
	}
	f.Override(schwabtest.ChainsRoute, schwabtest.TooBigBody)
	if _, err := cl.OptionChain(t.Context(), ChainQuery{Symbol: "AAPL", StrikeCount: 4, From: "2026-11-13", To: "2026-11-20"}); !errors.Is(err, ErrResponseTooBig) {
		t.Errorf("a chain too big to send: %v", err)
	}
	calls := f.APICalls()
	if _, err := cl.OptionChain(t.Context(), ChainQuery{Symbol: "AAPL", From: "2026-11-13", To: "2026-11-20"}); err == nil {
		t.Error("an unbounded query was taken")
	}
	if f.APICalls() != calls {
		t.Error("a refused query was sent")
	}
}

// An expiration chain reads each expiration's date as a New York date,
// and names, under expirationList, an expiration that lacks a key, is
// null, or has a date that is not one, each once; the spec's expiration
// is read too, and Day falls back on it.
func TestDecodeExpirationChain(t *testing.T) {
	list := func(es ...string) string { return `{"expirationList":[` + strings.Join(es, ",") + `],"status":null}` }
	for _, tc := range []struct {
		name, body string
		days       []Date
		problems   []string
	}{
		{"empty", baseExpirationChain, []Date{}, nil},
		{"two", list(baseExpiration, withKeys(baseExpiration, "expirationDate", `"2027-06-17"`, "daysToExpiration", "216")), []Date{"2026-12-18", "2027-06-17"}, nil},
		{"no list", `{"status":null}`, nil, missing("expirationList")},
		{"a null list", `{"expirationList":null}`, nil, missing("expirationList")},
		{"a list of another kind", `{"expirationList":{}}`, nil, []string{"expirationList: Schwab sent an object where an array was expected"}},
		{
			"problems, each once", list(withKeys(baseExpiration, "expirationDate", ""), withKeys(baseExpiration, "expirationDate", "", "standard", `"yes"`), "null",
				withKeys(baseExpiration, "expirationDate", `"soon"`)),
			[]Date{"", "", "", ""},
			[]string{
				"expirationList.expirationDate: missing, though Schwab sends it on every record of its kind",
				"expirationList.standard: Schwab sent a string where a boolean was expected",
				"expirationList: Schwab sent null where an object was expected",
				`expirationList.expirationDate: Schwab sent "soon", which is not a time`,
			},
		},
		{
			"the spec's name alone", list(withKeys(baseExpiration, "expirationDate", "", "expiration", `"2026-12-18"`)),
			[]Date{"2026-12-18"},
			missing("expirationList.expirationDate"),
		},
		{"a status", `{"expirationList":[],"status":"SUCCESS"}`, []Date{}, nil},
	} {
		var e ExpirationChain
		if err := json.Unmarshal([]byte(tc.body), &e); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := problemStrings(e.Problems); !slices.Equal(got, tc.problems) {
			t.Errorf("%s: problems\n got %q\nwant %q", tc.name, got, tc.problems)
		}
		var days []Date
		if e.Expirations != nil {
			days = []Date{}
		}
		for _, x := range e.Expirations {
			days = append(days, x.Day())
			if x.problems != nil {
				t.Errorf("%s: an expiration keeps its problems", tc.name)
			}
		}
		if !slices.Equal(days, tc.days) {
			t.Errorf("%s: days %q, want %q", tc.name, days, tc.days)
		}
	}
	if got := (Expiration{OptionRoots: " SPX, SPXW ,"}).Roots(); !slices.Equal(got, []string{"SPX", "SPXW"}) {
		t.Errorf("Roots: %q", got)
	}
	if got := (Expiration{}).Roots(); got != nil {
		t.Errorf("Roots of none: %q", got)
	}
}

// expirationchain.json reads without problems, soonest first, its dates
// the days they name.
func TestExpirationChainFixture(t *testing.T) {
	e, err := decodeOne[ExpirationChain](readTestdata(t, "expirationchain.json"))
	if err != nil || len(e.Problems) > 0 || len(e.Expirations) != 15 || e.Status != "" {
		t.Fatalf("%+v, %v", e, err)
	}
	first, june := e.Expirations[0], e.Expirations[11]
	if first.Day() != "2026-11-13" || first.DaysToExpiration != 0 || first.ExpirationType != "W" || !first.Standard ||
		!slices.Equal(first.Roots(), []string{"AAPL"}) || june.Day() != "2027-06-17" || june.ExpirationDate.Weekday() != time.Thursday {
		t.Errorf("the first, %+v, and June's, %+v", first, june)
	}
}

// ExpirationChain asks for the symbol as given, and reads the fake's
// answer: the fixture's expirations from the fake's day on, or an empty
// list for a symbol that it does not know; an empty symbol is not sent.
func TestClientExpirationChain(t *testing.T) {
	cl, f := fixturesClient(t)
	f.SetNow(func() time.Time { return time.Date(2026, 11, 20, 15, 0, 0, 0, time.UTC) })
	e, err := cl.ExpirationChain(t.Context(), "AAPL")
	if err != nil || len(e.Problems) > 0 || len(e.Expirations) != 14 || e.Expirations[0].Day() != "2026-11-20" || e.Expirations[0].DaysToExpiration != 0 {
		t.Fatalf("AAPL a week on: %+v, %v", e, err)
	}
	if r := f.Requests(); r[len(r)-1].Route != schwabtest.ExpirationChainRoute || r[len(r)-1].Query != "symbol=AAPL" {
		t.Errorf("the request: %+v", r[len(r)-1])
	}
	for _, symbol := range []string{"SWPPX", "ZQZQZ"} {
		if e, err := cl.ExpirationChain(t.Context(), symbol); err != nil || len(e.Problems) > 0 || len(e.Expirations) != 0 || e.Expirations == nil {
			t.Errorf("%s, a fund without options or a symbol unknown: %+v, %v", symbol, e, err)
		}
	}
	calls := f.APICalls()
	if _, err := cl.ExpirationChain(t.Context(), " "); err == nil {
		t.Error("an empty symbol was taken")
	}
	if f.APICalls() != calls {
		t.Error("a refused request was sent")
	}
}

// recordKeys leaves out a chain's expiration and strike keys, and says
// when a path ends at one; schwabShaped writes a chain's encoding back
// in Schwab's shape.
func TestKeyedHelpers(t *testing.T) {
	chain := reflect.TypeFor[OptionChain]()
	for _, tc := range []struct {
		path []string
		want string
		past bool
	}{
		{[]string{"callExpDateMap", "2026-12-18:35", "200.0", "bid"}, "callExpDateMap.bid", true},
		{[]string{"PUTEXPDATEMAP", "k", "s", "optionDeliverablesList", "symbol"}, "PUTEXPDATEMAP.optionDeliverablesList.symbol", true},
		{[]string{"callExpDateMap", "2026-12-18:35", "200.0"}, "callExpDateMap", false},
		{[]string{"callExpDateMap", "2026-12-18:35"}, "callExpDateMap", false},
		{[]string{"underlying", "bid"}, "underlying.bid", true},
		{[]string{"callExpDateMap"}, "callExpDateMap", true},
	} {
		got, past := recordKeys(chain, tc.path)
		if strings.Join(got, ".") != tc.want || past != tc.past {
			t.Errorf("recordKeys(%q) = %q, %v", tc.path, got, past)
		}
	}
	c, err := decodeOne[OptionChain](readTestdata(t, "chains.json"))
	if err != nil {
		t.Fatal(err)
	}
	enc, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	var v any
	if err := json.Unmarshal(enc, &v); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(schwabShaped(chain, v))
	if err != nil {
		t.Fatal(err)
	}
	back, err := decodeOne[OptionChain](b)
	c.Raw, back.Raw = nil, nil
	if err != nil || len(back.Problems) > 0 || len(back.Contracts()) != len(c.Contracts()) || !reflect.DeepEqual(back, c) {
		t.Errorf("the chain in Schwab's shape again: %q, %v", back.Problems, err)
	}
	if got := len(keyedLeaves(map[string]any{"a": map[string]any{"1": []any{}, "2": []any{}}, "b": 5})); got != 2 {
		t.Errorf("keyedLeaves: %d", got)
	}
}
