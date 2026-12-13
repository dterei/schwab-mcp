package schwab

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dterei/schwab-mcp/internal/schwab/schwabtest"
)

func TestErrorFormats(t *testing.T) {
	// The page Schwab's edge network, Akamai, sends when it refuses a
	// request, as community clients have logged it: its text is written
	// with character references.
	akamaiPage := string(schwabtest.Fixture(t, "errors/akamai_403.html"))
	// Spring's page for an error without a page of its own, which Schwab
	// sends for an app that is not yet Ready For Use.
	whitelabelPage := string(schwabtest.Fixture(t, "errors/whitelabel_500.html"))
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		header  []string
		correl  string
		message string
		errors  []string
		code    string
		ref     string
		want    string
	}{
		{
			name: "Accounts and Trading", status: 400, header: []string{"Schwab-Client-CorrelId", "c-1"}, correl: "c-1",
			body:    `{"message":"Invalid date range","errors":["startDate must be before endDate"]}`,
			message: "Invalid date range", errors: []string{"startDate must be before endDate"},
			want: "HTTP 400 from Schwab: Invalid date range; startDate must be before endDate (correlation ID c-1)",
		},
		{
			name: "Accounts and Trading, a message alone, with the header spelled CorrelID", status: 400,
			header: []string{"Schwab-Client-CorrelID", "c-2"}, correl: "c-2",
			body:    `{"message":"Invalid account number"}`,
			message: "Invalid account number",
			want:    "HTTP 400 from Schwab: Invalid account number (correlation ID c-2)",
		},
		{
			name: "Accounts and Trading, a message in a list of one", status: 400,
			body:    `[{"message":"Invalid account number"}]`,
			message: "Invalid account number",
			want:    "HTTP 400 from Schwab: Invalid account number",
		},
		{
			name: "Accounts and Trading, a 401 in the Market Data format", status: 401,
			body:   `{"errors":[{"id":"1a2345b6-0000-0000-0000-000000000000","status":401,"title":"Unauthorized","detail":"Client not authorized"}]}`,
			errors: []string{"Client not authorized"},
			want:   "HTTP 401 from Schwab: Client not authorized",
		},
		{
			name: "Market Data, with the status as a string and the header at fault", status: 400,
			body:   `{"errors":[{"id":"6e0c","status":"400","title":"Bad Request","detail":"Missing header","source":{"header":"Authorization"}}]}`,
			errors: []string{"Missing header (header Authorization)"},
			want:   "HTTP 400 from Schwab: Missing header (header Authorization)",
		},
		{
			name: "Market Data, with the parameter at fault", status: 400,
			body:   `{"errors":[{"id":"9","status":"400","title":"Bad Request","detail":"Search combination should not exceed 500.","source":{"parameter":"symbols"}}]}`,
			errors: []string{"Search combination should not exceed 500. (parameter symbols)"},
			want:   "HTTP 400 from Schwab: Search combination should not exceed 500. (parameter symbols)",
		},
		{
			name: "Market Data, with the attributes at fault, as its spec gives them", status: 400,
			body:   `{"errors":[{"id":"a208a739-0000","status":"400","title":"Bad Request","detail":"Search combination should have min of 1.","source":{"pointer":["/data/attributes/symbols","/data/attributes/cusips","/data/attributes/ssids"]}}]}`,
			errors: []string{"Search combination should have min of 1. (at /data/attributes/symbols, /data/attributes/cusips, /data/attributes/ssids)"},
			want:   "HTTP 400 from Schwab: Search combination should have min of 1. (at /data/attributes/symbols, /data/attributes/cusips, /data/attributes/ssids)",
		},
		{
			name: "Market Data, with an entry in another form among the others", status: 400,
			body:   `{"errors":[{"detail":"Bad field","source":{"parameter":"fields"}},42,{"title":"Unauthorized","source":{"header":"Authorization"}}]}`,
			errors: []string{"Bad field (parameter fields)", "Unauthorized (header Authorization)"},
			want:   "HTTP 400 from Schwab: Bad field (parameter fields); Unauthorized (header Authorization)",
		},
		{
			name: "Market Data, with the status as a number and only a title", status: 404,
			body:   `{"errors":[{"id":"7a1","status":404,"title":"Not Found"}]}`,
			errors: []string{"Not Found"},
			want:   "HTTP 404 from Schwab: Not Found",
		},
		{
			name: "the gateway", status: 502,
			body:    `{"fault":{"faultstring":"Body buffer overflow","detail":{"errorcode":"protocol.http.TooBigBody"}}}`,
			message: "Body buffer overflow", code: tooBigCode,
			want: "HTTP 502 from Schwab: Body buffer overflow (protocol.http.TooBigBody)",
		},
		{
			name: "Schwab's rate limit", status: 429, body: " \n",
			header: []string{"Schwab-Client-CorrelId", "c-3"}, correl: "c-3",
			want: "HTTP 429 from Schwab (correlation ID c-3)",
		},
		{
			name: "Akamai's edge page", status: 403, body: akamaiPage,
			ref:  "18.9efa3f17.1792539138.32dec4a",
			want: "HTTP 403 from Schwab: an HTML page, Access Denied (reference #18.9efa3f17.1792539138.32dec4a)",
		},
		{
			name: "an HTML page with a heading but no title", status: 500, body: whitelabelPage,
			want: "HTTP 500 from Schwab: an HTML page, Whitelabel Error Page",
		},
		{
			name: "an HTML page with neither", status: 502,
			body: "<html><head><style>p{}</style></head><body><p>Bad&nbsp;gateway</p>\n<p>try later</p></body></html>",
			want: "HTTP 502 from Schwab: an HTML page, Bad gateway try later",
		},
		{
			name: "an HTML page with a header element and a script", status: 503,
			body: "<html><body><header><img src=logo.png></header><p>Down for maintenance until 6 a.m.</p><script>track()</script></body></html>",
			want: "HTTP 503 from Schwab: an HTML page, Down for maintenance until 6 a.m.",
		},
		{
			name: "an HTML page whose head is not closed", status: 503,
			body: "<html><head><meta charset=utf-8><body><p>Service unavailable</p></body></html>",
			want: "HTTP 503 from Schwab: an HTML page, Service unavailable",
		},
		{
			name: "plain text", status: 500, body: "  oops  ",
			want: "HTTP 500 from Schwab: oops",
		},
		{
			name: "no body", status: 503,
			want: "HTTP 503 from Schwab",
		},
		{
			name: "a message and the same error", status: 400,
			body:    `{"message":"Bad request","errors":["Bad request"]}`,
			message: "Bad request", errors: []string{"Bad request"},
			want: "HTTP 400 from Schwab: Bad request",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			header := http.Header{}
			for i := 0; i+1 < len(tc.header); i += 2 {
				header.Set(tc.header[i], tc.header[i+1])
			}
			e := newError(tc.status, header, []byte(tc.body))
			if e.Message != tc.message || !slices.Equal(e.Errors, tc.errors) || e.CorrelID != tc.correl ||
				e.Code != tc.code || e.Reference != tc.ref || e.Body != tc.body {
				t.Errorf("read %#v", e)
			}
			if got := e.Error(); got != tc.want {
				t.Errorf("Error() = %q, want %q", got, tc.want)
			}
		})
	}

	long := newError(http.StatusInternalServerError, http.Header{}, []byte(strings.Repeat("x", 600)))
	if got := long.Error(); !strings.HasSuffix(got, strings.Repeat("x", 500)+"...") {
		t.Errorf("a long body: %q, want its first 500 bytes", got)
	}
	// Cut where a character begins, so that the text stays UTF-8.
	accents := newError(http.StatusInternalServerError, http.Header{}, []byte("x"+strings.Repeat("é", 300)))
	if got := accents.Error(); !utf8.ValidString(got) || !strings.HasSuffix(got, "é...") {
		t.Errorf("a long body of accents: %q, want it cut before a character", got)
	}
	// A large HTML page is read for what it is about only near its start.
	page := "<html><body><p>Something went wrong</p>" + strings.Repeat("<p>filler</p>", 1<<20) + "<title>Late</title></body></html>"
	if got := newError(http.StatusBadGateway, http.Header{}, []byte(page)).Error(); !strings.HasPrefix(got, "HTTP 502 from Schwab: an HTML page, Something went wrong filler") {
		t.Errorf("a large page: %.100q", got)
	}
	// A style that runs past what is read is not taken for the page's text.
	styled := "<html><head><style>" + strings.Repeat(".c{color:red}", 6<<10) + "</style></head><body><p>Unavailable</p></body></html>"
	if got := newError(http.StatusBadGateway, http.Header{}, []byte(styled)).Error(); got != "HTTP 502 from Schwab: an HTML page" {
		t.Errorf("a page with a long style: %.100q", got)
	}
	if e := newError(http.StatusForbidden, http.Header{}, []byte("<html>Reference #18.abc.</html>")); e.Reference != "18.abc" {
		t.Errorf("a reference at the end of a sentence: %q", e.Reference)
	}
}

func TestErrorIs(t *testing.T) {
	for _, tc := range []struct {
		e               *Error
		limited, tooBig bool
	}{
		{newError(http.StatusTooManyRequests, http.Header{}, nil), true, false},
		{newError(http.StatusBadGateway, http.Header{}, []byte(`{"fault":{"faultstring":"x","detail":{"errorcode":"protocol.http.TooBigBody"}}}`)), false, true},
		{newError(http.StatusBadGateway, http.Header{}, []byte(`{"fault":{"faultstring":"x","detail":{"errorcode":"other"}}}`)), false, false},
		{newError(http.StatusServiceUnavailable, http.Header{}, nil), false, false},
	} {
		if got := errors.Is(tc.e, ErrRateLimited); got != tc.limited {
			t.Errorf("%v: Is(ErrRateLimited) = %v", tc.e, got)
		}
		if got := errors.Is(tc.e, ErrResponseTooBig); got != tc.tooBig {
			t.Errorf("%v: Is(ErrResponseTooBig) = %v", tc.e, got)
		}
	}
}

// The error keeps the response's header, without its cookies, and what
// Retry-After asked.
func TestErrorKeepsTheHeader(t *testing.T) {
	header := http.Header{}
	header.Set("Retry-After", "12")
	header.Set("Set-Cookie", "session=secret")
	header.Set("X-Request-Id", "r-1")
	e := newError(http.StatusTooManyRequests, header, nil)
	if e.RetryAfter != 12*time.Second || e.Header.Get("X-Request-Id") != "r-1" || e.Header.Get("Set-Cookie") != "" {
		t.Errorf("RetryAfter %v, header %v", e.RetryAfter, e.Header)
	}
	if header.Get("Set-Cookie") == "" {
		t.Error("the response's own header lost its cookie")
	}
}

// Said is what Error shows of Schwab's words: the message and errors, what
// a page is about or the start of the body, and never an OAuth error's
// description, which may quote a digest of the token.
func TestSaid(t *testing.T) {
	for _, tc := range []struct {
		name, body, said string
		status           int
	}{
		{
			"a message and errors", `{"message":"Invalid date range","errors":["startDate must be before endDate"]}`,
			"Invalid date range; startDate must be before endDate", http.StatusBadRequest,
		},
		{
			"Market Data's errors", `{"errors":[{"status":"400","detail":"Missing header","source":{"header":"Authorization"}}]}`,
			"Missing header (header Authorization)", http.StatusBadRequest,
		},
		{"an OAuth error", `{"error":"invalid_grant","error_description":"Exception [tokenDigest=abc]"}`, "", http.StatusBadRequest},
		{"a message beside an OAuth code", `{"error":"invalid_client","message":"Unauthorized"}`, "Unauthorized", http.StatusUnauthorized},
		{"an HTML page", string(schwabtest.Fixture(t, "errors/akamai_403.html")), "an HTML page, Access Denied", http.StatusForbidden},
		{"plain text", "  oops  ", "oops", http.StatusInternalServerError},
		{"no body", "", "", http.StatusServiceUnavailable},
	} {
		e := newError(tc.status, http.Header{}, []byte(tc.body))
		if got := e.Said(); got != tc.said {
			t.Errorf("%s: Said() = %q, want %q", tc.name, got, tc.said)
		}
		if tc.said != "" && !strings.HasPrefix(e.Error(), fmt.Sprintf("HTTP %d from Schwab: %s", tc.status, tc.said)) {
			t.Errorf("%s: Error() = %q, which does not show %q", tc.name, e.Error(), tc.said)
		}
	}
}

// Compose applies its function to Schwab's own words alone, what Said
// returns, the code and the nested code, and keeps the status, the tries,
// the correlation ID and the reference as sent; with the words as they
// are, it writes what Error does.
func TestErrorCompose(t *testing.T) {
	marked := func(s string) string { return "<" + s + ">" }
	for _, tc := range []struct {
		e    *Error
		want string
	}{
		{
			&Error{Status: 403, Tries: 2, Message: "denied 61803398", CorrelID: "00000000-0000-4000-8000-000000000003", Reference: "18.9efa3f17.1792539138.32dec4a"},
			"HTTP 403 from Schwab after 2 tries: <denied 61803398> (correlation ID 00000000-0000-4000-8000-000000000003) (reference #18.9efa3f17.1792539138.32dec4a)",
		},
		{&Error{Status: 401, Code: "invalid_client", Message: "Unauthorized"}, "HTTP 401 from Schwab: <Unauthorized> (<invalid_client>)"},
		{&Error{Status: 400, Code: "unsupported_token_type", Detail: "invalid_grant"}, "HTTP 400 from Schwab: <unsupported_token_type> (<invalid_grant>)"},
		{&Error{Status: 502, Code: "protocol.http.TooBigBody"}, "HTTP 502 from Schwab: <protocol.http.TooBigBody>"},
		{&Error{Status: 503, CorrelID: "c-1"}, "HTTP 503 from Schwab (correlation ID c-1)"},
	} {
		if got := tc.e.Compose(marked); got != tc.want {
			t.Errorf("Compose: %q\nwant %q", got, tc.want)
		}
		if got, want := tc.e.Compose(func(s string) string { return s }), tc.e.Error(); got != want || got != strings.NewReplacer("<", "", ">", "").Replace(tc.want) {
			t.Errorf("Compose with the words as they are: %q, Error: %q", got, want)
		}
	}
}
