package schwab

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dterei/schwab-mcp/internal/schwab/schwabtest"
)

// The app and the login that the fake takes.
const (
	testKey    = schwabtest.AppKey
	testSecret = schwabtest.AppSecret
	testCode   = schwabtest.Code
)

// fakeOAuth is the fake Schwab of package schwabtest: its token endpoint,
// and the API behind it, which answers only a working access token. As
// Schwab does, a login retires the refresh tokens of earlier ones, while a
// refresh keeps the refresh token. It can also rotate refresh tokens and
// retire older access tokens, which Schwab is not known to do, to check that
// the coordination would cope.
type fakeOAuth = schwabtest.Server

// newFakeOAuth starts a fake over HTTP, which the end of the test closes.
func newFakeOAuth(t *testing.T) *fakeOAuth { return schwabtest.New(t) }

// newFakeOAuthH2 is newFakeOAuth over HTTPS with HTTP/2, which a client
// gets from f.Client().
func newFakeOAuthH2(t *testing.T) *fakeOAuth { return schwabtest.NewTLS(t) }

// answer returns a script entry that answers with status, headers in pairs,
// and body.
var answer = schwabtest.Answer

// tooMany is a script entry that answers as Schwab does when it rate
// limits: 429, a body of white space, and no Retry-After.
var tooMany = schwabtest.TooMany

// cut closes the connection without an answer, as a network failure would,
// even after part of an answer is written.
func cut(w http.ResponseWriter) { schwabtest.Cut(w, nil) }

// lastToken returns the access token of the last API request that carried a
// working one, or "" before the first.
func lastToken(f *fakeOAuth) string {
	rs := f.Requests()
	if len(rs) == 0 {
		return ""
	}
	return rs[len(rs)-1].Token
}

// An answerShape is how an answer holds its records.
type answerShape int

const (
	// oneRecord is one object, or a list of one, which Schwab's spec has
	// some endpoints send.
	oneRecord answerShape = iota
	// recordList is a list of objects.
	recordList
	// keyedRecords is one object whose members are records, each under
	// its key, but for an errors entry, as quotes come by symbol.
	keyedRecords
	// twiceKeyedRecords is one object whose members are objects whose
	// members are records, each under its two keys, as hours come by
	// market and product.
	twiceKeyedRecords
)

// String names the shape, for a test's report.
func (s answerShape) String() string {
	return [...]string{"one record", "a list", "records by key", "records by two keys"}[s]
}

// testdataKinds are the records that the endpoints answer with, in the
// order of their routes.
var testdataKinds = []struct {
	route schwabtest.Route
	typ   reflect.Type // the record's type
	shape answerShape  // how the answer holds them
}{
	{schwabtest.AccountNumbersRoute, reflect.TypeFor[AccountNumber](), recordList},
	{schwabtest.AccountsRoute, reflect.TypeFor[Account](), recordList},
	{schwabtest.AccountRoute, reflect.TypeFor[Account](), oneRecord},
	{schwabtest.TransactionsRoute, reflect.TypeFor[Transaction](), recordList},
	{schwabtest.TransactionRoute, reflect.TypeFor[Transaction](), oneRecord},
	{schwabtest.OrdersRoute, reflect.TypeFor[Order](), recordList},
	{schwabtest.OrderRoute, reflect.TypeFor[Order](), oneRecord},
	{schwabtest.AllOrdersRoute, reflect.TypeFor[Order](), recordList},
	{schwabtest.UserPreferenceRoute, reflect.TypeFor[UserPreference](), oneRecord},
	{schwabtest.QuotesRoute, reflect.TypeFor[Quote](), keyedRecords},
	{schwabtest.PriceHistoryRoute, reflect.TypeFor[PriceHistory](), oneRecord},
	{schwabtest.ChainsRoute, reflect.TypeFor[OptionChain](), oneRecord},
	{schwabtest.ExpirationChainRoute, reflect.TypeFor[ExpirationChain](), oneRecord},
	{schwabtest.InstrumentsRoute, reflect.TypeFor[InstrumentAnswer](), oneRecord},
	{schwabtest.InstrumentRoute, reflect.TypeFor[InstrumentAnswer](), oneRecord},
	{schwabtest.MarketsRoute, reflect.TypeFor[MarketHours](), twiceKeyedRecords},
	{schwabtest.MarketRoute, reflect.TypeFor[MarketHours](), twiceKeyedRecords},
	{schwabtest.MoversRoute, reflect.TypeFor[Movers](), oneRecord},
}

// A testdataAnswer is a fixture that answers an endpoint of testdataKinds
// with 200, and so holds that endpoint's records.
type testdataAnswer struct {
	file    string            // as readTestdata takes it
	typ     reflect.Type      // the records' type
	records []json.RawMessage // its records, as they are in the file
}

// testdataAnswers returns every fixture that the fake's index says answers
// an endpoint of testdataKinds with 200, a recording as well as the hand-made ones:
// by route, in testdataKinds' order, and within a route in the index's. A
// fixture whose records cannot be read as the client reads them fails the
// test, and is left out.
func testdataAnswers(t testing.TB) []testdataAnswer {
	t.Helper()
	index := schwabtest.Index()
	var answers []testdataAnswer
	for _, kind := range testdataKinds {
		for _, e := range index {
			if route, ok := e.Route(); !ok || route != kind.route || e.Response.Status != http.StatusOK {
				continue
			}
			records, err := answerRecords(readTestdata(t, e.File), kind.shape)
			if err != nil {
				t.Errorf("%s, an answer of %s: %v", e.File, kind.route, err)
				continue
			}
			answers = append(answers, testdataAnswer{file: e.File, typ: kind.typ, records: records})
		}
	}
	return answers
}

// answerRecords returns the records of an answer of shape as the client
// reads them: each element of a list, for an endpoint that answers with a
// list; the value of each member of an object but its errors entry, for one
// that answers with records by key, in the order sent; the value of each
// member of each member's value, for one that answers with records by two
// keys, in the order sent; or one object, which a list of one may hold,
// since Schwab's spec has some endpoints answer so. Each record must be an
// object.
func answerRecords(b []byte, shape answerShape) ([]json.RawMessage, error) {
	list := shape == recordList
	var records []json.RawMessage
	switch trimmed := bytes.TrimSpace(b); {
	case shape == keyedRecords || shape == twiceKeyedRecords:
		if len(trimmed) == 0 || trimmed[0] != '{' {
			return nil, errors.New("not an object")
		}
		keys, values, ok := jsonMembers(trimmed)
		if !ok || !json.Valid(trimmed) {
			return nil, errors.New("not JSON")
		}
		records = []json.RawMessage{}
		for i, k := range keys {
			switch {
			case shape == keyedRecords && k != "errors":
				records = append(records, values[i])
			case shape == twiceKeyedRecords:
				_, inner, ok := jsonMembers(bytes.TrimSpace(values[i]))
				if !ok {
					return nil, fmt.Errorf("the value of %q is not an object", k)
				}
				records = append(records, inner...)
			}
		}
	case len(trimmed) > 0 && trimmed[0] == '[':
		if err := json.Unmarshal(trimmed, &records); err != nil {
			return nil, err
		}
		if !list && len(records) != 1 {
			return nil, fmt.Errorf("a list of %d, where one record was expected", len(records))
		}
	case list:
		return nil, errors.New("not a list")
	case !json.Valid(trimmed):
		return nil, errors.New("not JSON")
	default:
		records = []json.RawMessage{b}
	}
	for i, r := range records {
		if r = bytes.TrimSpace(r); len(r) == 0 || r[0] != '{' {
			return nil, fmt.Errorf("record %d is not an object", i)
		}
	}
	return records, nil
}

// An answer's records are read as the client reads them, a list of one
// taken for one record, and an answer whose records are not objects is
// refused, so that no census meets one.
func TestAnswerRecords(t *testing.T) {
	for _, tc := range []struct {
		body  string
		shape answerShape
		want  []string // nil when the answer is refused
	}{
		{`[{"a":1}, {"b":2}]`, recordList, []string{`{"a":1}`, `{"b":2}`}},
		{` [] `, recordList, []string{}},
		{"{\"a\":1}\n", oneRecord, []string{"{\"a\":1}\n"}},
		{"[\n  {\"a\":1}\n]\n", oneRecord, []string{`{"a":1}`}},
		{`{"a":1}`, recordList, nil},
		{`[{"a":1},{"b":2}]`, oneRecord, nil},
		{`[]`, oneRecord, nil},
		{`[1]`, oneRecord, nil},
		{`[{"a":1},2]`, recordList, nil},
		{`"a"`, oneRecord, nil},
		{`{"a":`, oneRecord, nil},
		{`[{"a":1}`, recordList, nil},
		{``, oneRecord, nil},
		{`{"B":{"b":2}, "A":{"a":1},"errors":{"invalidSymbols":["C"]}}`, keyedRecords, []string{`{"b":2}`, `{"a":1}`}},
		{`{"errors":{"invalidSymbols":["C"]}}`, keyedRecords, []string{}},
		{` {} `, keyedRecords, []string{}},
		{`{"A":5}`, keyedRecords, nil},
		{`[{"a":1}]`, keyedRecords, nil},
		{`{"A":{"a":1}`, keyedRecords, nil},
		{`{"B":{"b":{"b":2},"c":{"c":3}}, "A":{"a":{"a":1}}}`, twiceKeyedRecords, []string{`{"b":2}`, `{"c":3}`, `{"a":1}`}},
		{` {} `, twiceKeyedRecords, []string{}},
		{`{"A":{}}`, twiceKeyedRecords, []string{}},
		{`{"A":{"a":5}}`, twiceKeyedRecords, nil},
		{`{"A":[{"a":1}]}`, twiceKeyedRecords, nil},
		{`{"A":{"a":1}}`, twiceKeyedRecords, nil},
		{`[{"a":1}]`, twiceKeyedRecords, nil},
	} {
		records, err := answerRecords([]byte(tc.body), tc.shape)
		got := []string{}
		for _, r := range records {
			got = append(got, string(r))
		}
		if tc.want == nil && err == nil || tc.want != nil && (err != nil || !slices.Equal(got, tc.want)) {
			t.Errorf("answerRecords(%q, %v) = %q, %v, want %q", tc.body, tc.shape, got, err, tc.want)
		}
	}
}

// The hand-made fixtures that answer the account endpoints are read as
// their endpoints' records, lists split, in the Routes' order, which keeps
// a list's records ahead of the one-record answers of its kind; an answer
// that is not a 200, such as an error body on an account path, is not read.
func TestTestdataAnswers(t *testing.T) {
	var got []string
	for _, a := range testdataAnswers(t) {
		if !strings.HasPrefix(a.file, "recorded/") {
			got = append(got, fmt.Sprintf("%s: %d %s", a.file, len(a.records), a.typ.Name()))
		}
	}
	want := []string{
		"account_numbers.json: 3 AccountNumber",
		"accounts.json: 3 Account",
		"transactions.json: 14 Transaction",
		"transaction.json: 1 Transaction",
		"orders.json: 8 Order",
		"order.json: 1 Order",
		"user_preference.json: 1 UserPreference",
		"quotes.json: 7 Quote",
		"pricehistory.json: 1 PriceHistory",
		"chains.json: 1 OptionChain",
		"expirationchain.json: 1 ExpirationChain",
		"instruments.json: 1 InstrumentAnswer",
		"instruments_fundamental.json: 1 InstrumentAnswer",
		"markets.json: 3 MarketHours",
		"markets_2027_holiday.json: 3 MarketHours",
		"markets_closed.json: 5 MarketHours",
		"markets_early_close.json: 3 MarketHours",
		"markets_equity.json: 1 MarketHours",
		"movers.json: 1 Movers",
		"movers_closed.json: 1 Movers",
	}
	if !slices.Equal(got, want) {
		t.Errorf("read %q, want %q", got, want)
	}
}
