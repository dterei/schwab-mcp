package schwabtest

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// An instrument is one instrument of the world, as the fake serves it:
// the record that a test or a fixture gave, with its fundamental block
// and without it, and what the searches read of it.
type instrument struct {
	symbol      string
	assetType   string
	description string
	cusip       string
	plain       []byte // the record without its fundamental block
	full        []byte // the record with its block, as given; nil without one
}

// readInstrument reads body, a JSON object, as the fake serves an
// instrument: its symbol, a string that is not empty, is needed; its
// assetType, description and cusip are read if they are strings, and
// passed over if they are not, so that a test can plant an instrument that
// the client finds problems in; a fundamental member that is an object is
// its block, which the record without it leaves out.
func readInstrument(body string) (*instrument, error) {
	b := []byte(body)
	if !isObject(body) {
		return nil, errors.New("an instrument is not a JSON object")
	}
	ms, err := members(b, space(b, 0))
	if err != nil {
		return nil, err
	}
	in := &instrument{plain: b}
	block := false
	for _, m := range ms {
		v := b[m.valStart:m.valEnd]
		switch {
		case keyIs(m, "symbol"):
			in.symbol, _ = jsonText(v)
		case keyIs(m, "assetType"):
			in.assetType, _ = jsonText(v)
		case keyIs(m, "description"):
			in.description, _ = jsonText(v)
		case keyIs(m, "cusip"):
			in.cusip, _ = jsonText(v)
		case keyIs(m, "fundamental") && v[0] == '{':
			block = true
		}
	}
	if in.symbol == "" {
		return nil, errors.New("an instrument has no symbol")
	}
	if block {
		in.full = b
		in.plain = cut(b, removals(ms, func(m member) bool { return keyIs(m, "fundamental") }))
	}
	return in, nil
}

// SetInstruments adds instruments to the world, each a JSON object with a
// symbol, as Schwab sends one in an answer of GET /marketdata/v1/instruments,
// which replaces the instrument of that symbol, if there is one. One with
// a fundamental block is sent with it for the fundamental projection, and
// without it for the others; one without a block is sent as it is for
// every projection.
func (s *Server) SetInstruments(records ...string) {
	s.t.Helper()
	s.mu.Lock()
	err := s.setInstruments(records...)
	s.mu.Unlock()
	if err != nil {
		s.t.Errorf("schwabtest: SetInstruments: %v", err)
	}
}

// setInstruments is SetInstruments. It needs the lock.
func (s *Server) setInstruments(bodies ...string) error {
	for _, body := range bodies {
		in, err := readInstrument(body)
		if err != nil {
			return err
		}
		if i := slices.IndexFunc(s.instruments, func(x *instrument) bool { return x.symbol == in.symbol }); i >= 0 {
			s.instruments[i] = in
		} else {
			s.instruments = append(s.instruments, in)
		}
	}
	return nil
}

// instrumentElements returns the elements of body, an answer of
// instruments, {"instruments":[...]}, as given.
func instrumentElements(body []byte) ([][]byte, error) {
	ms, err := members(body, space(body, 0))
	if err != nil {
		return nil, err
	}
	for _, m := range ms {
		if keyIs(m, "instruments") {
			return elements(body[m.valStart:m.valEnd])
		}
	}
	return nil, errors.New("an answer of instruments has no instruments")
}

// The projections that GET /marketdata/v1/instruments takes.
const (
	projectSymbols     = "symbol-search"
	projectSymbolRegex = "symbol-regex"
	projectDescription = "desc-search"
	projectDescRegex   = "desc-regex"
	projectSearch      = "search"
	projectFundamental = "fundamental"
)

// instrumentProjections are the projections in the order of Schwab's
// refusal of another.
var instrumentProjections = []string{
	projectSymbols, projectSymbolRegex, projectDescription, projectDescRegex, projectSearch, projectFundamental,
}

// minSymbolRegex is the fewest characters of a pattern of symbol-regex
// that Schwab takes.
const minSymbolRegex = 4

// futureContract is a future's contract as an instrument names it: its
// month's code, its year's two digits and its exchange after a colon, after
// its root, as in /ESZ26:XCME.
var futureContract = regexp.MustCompile(`^[FGHJKMNQUVXZ][0-9]{2}:[A-Z]+$`)

// marketRefusal returns a 400 in the Market Data API's form of error, about
// parameter, whose detail is Schwab's own wording, as an answer kept by a
// client's tests holds it. It needs the lock.
func (s *Server) marketRefusal(parameter, detail string) answer {
	b, err := json.Marshal(map[string]any{"errors": []any{map[string]any{
		"id": s.uuid(), "status": "400", "title": "Bad Request", "detail": detail,
		"source": map[string]any{"parameter": parameter},
	}}})
	if err != nil {
		panic("schwabtest: encoding an error: " + err.Error())
	}
	return s.built(http.StatusBadRequest, b)
}

// instrumentsAnswer answers GET /marketdata/v1/instruments from the
// instruments that SetInstruments or LoadFixtures set, as Schwab is
// reported to: symbol-search and fundamental find each of the symbols
// asked, comma-separated, in the order asked and each once, exactly, in
// their case, a future's root, such as /ES, finding the world's first
// contract of it, such as /ESZ26:XCME, and fundamental sends each one's
// block, where it has one; symbol-regex matches a whole symbol, and
// refuses a pattern of fewer than 4 characters with Schwab's 400;
// desc-search finds one word of a description, in any case, and nothing
// for words; desc-regex matches a whole description, in its case; search
// matches a whole symbol or a whole description. A pattern that Go's
// regexp cannot read gets a 400 that says it is a guess. Matches come in
// the world's order. An answer without one is {}. A symbol missing or
// empty, and a projection missing or not Schwab's, get Schwab's 400s. It
// needs the lock.
func (s *Server) instrumentsAnswer(q url.Values) answer {
	symbol, projection := q.Get("symbol"), q.Get("projection")
	switch {
	case strings.TrimSpace(symbol) == "":
		return s.marketRefusal("symbol", "Symbol cannot be null or empty.")
	case !slices.Contains(instrumentProjections, projection):
		return s.marketRefusal("projection", "Projection has to be one of following: "+strings.Join(instrumentProjections, ","))
	}
	var found []*instrument
	switch projection {
	case projectSymbols, projectFundamental:
		for p := range strings.SplitSeq(symbol, ",") {
			if in := s.instrumentOf(strings.TrimSpace(p)); in != nil && !slices.Contains(found, in) {
				found = append(found, in)
			}
		}
	case projectDescription:
		if strings.ContainsAny(strings.TrimSpace(symbol), " \t") {
			break
		}
		for _, in := range s.instruments {
			if slices.ContainsFunc(descriptionWords(in.description), func(w string) bool { return strings.EqualFold(w, strings.TrimSpace(symbol)) }) {
				found = append(found, in)
			}
		}
	default:
		if projection == projectSymbolRegex && len([]rune(symbol)) < minSymbolRegex {
			return s.marketRefusal("symbol", "Symbol length should be atleast : "+strconv.Itoa(max(3, len([]rune(symbol))+1)))
		}
		// The pattern is read alone first: a ')' that it does not open
		// would otherwise close the group that anchors it.
		_, err := regexp.Compile(symbol)
		var re *regexp.Regexp
		if err == nil {
			re, err = regexp.Compile(`^(?:` + symbol + `)$`)
		}
		if err != nil {
			return s.badRequest("symbol", "Schwab's answer to a pattern that is no regular expression is not recorded")
		}
		for _, in := range s.instruments {
			bySymbol := projection != projectDescRegex && re.MatchString(in.symbol)
			byDescription := projection != projectSymbolRegex && re.MatchString(in.description)
			if bySymbol || byDescription {
				found = append(found, in)
			}
		}
	}
	records := make([][]byte, len(found))
	for i, in := range found {
		records[i] = in.plain
		if projection == projectFundamental && in.full != nil {
			records[i] = in.full
		}
	}
	return s.built(http.StatusOK, instrumentList(records))
}

// instrumentOf returns the instrument that a search by symbol finds for
// symbol: the one of that symbol, or else, for a future's root, the first
// contract of it; or nil. It needs the lock.
func (s *Server) instrumentOf(symbol string) *instrument {
	if symbol == "" {
		return nil
	}
	for _, in := range s.instruments {
		if in.symbol == symbol {
			return in
		}
	}
	if !strings.HasPrefix(symbol, "/") {
		return nil
	}
	for _, in := range s.instruments {
		if rest, ok := strings.CutPrefix(in.symbol, symbol); ok && in.assetType == "FUTURE" && futureContract.MatchString(rest) {
			return in
		}
	}
	return nil
}

// descriptionWords returns the words of a description, split at spaces
// and commas.
func descriptionWords(d string) []string {
	return strings.FieldsFunc(d, func(r rune) bool { return r == ' ' || r == ',' })
}

// instrumentList returns the answer of instruments that holds records,
// as they are, or {} for none.
func instrumentList(records [][]byte) []byte {
	if len(records) == 0 {
		return []byte("{}")
	}
	return slices.Concat([]byte(`{"instruments":[`), bytes.Join(records, []byte(",")), []byte("]}"))
}

// instrumentByCUSIP answers GET /marketdata/v1/instruments/{cusip}: the
// instrument whose cusip it is, exactly, as an answer of one, without its
// fundamental block; or, for any other, as Schwab is reported to answer a
// CUSIP it does not know, a bond's among them, 400 with an error whose
// status is "404", whose words are a guess and say so. It needs the lock.
func (s *Server) instrumentByCUSIP(cusip string) answer {
	for _, in := range s.instruments {
		if in.cusip != "" && in.cusip == cusip {
			return s.built(http.StatusOK, instrumentList([][]byte{in.plain}))
		}
	}
	b, err := json.Marshal(map[string]any{"errors": []any{map[string]any{
		"id": s.uuid(), "status": "404", "title": "Not Found",
		"detail": "a guess: Schwab's words for a CUSIP it does not know are not recorded",
	}}})
	if err != nil {
		panic("schwabtest: encoding an error: " + err.Error())
	}
	return s.built(http.StatusBadRequest, b)
}
