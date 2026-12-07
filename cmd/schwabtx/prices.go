package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/lookup"
	"github.com/dterei/schwab-mcp/internal/mask"
	"github.com/dterei/schwab-mcp/internal/nyse"
	"github.com/dterei/schwab-mcp/internal/nytime"
	"github.com/dterei/schwab-mcp/internal/schwab"
)

// syncLockWait is how long a run of prices waits for the sync's lock of the
// store while another process holds it, unless a test sets storeLockWait.
const syncLockWait = 2 * time.Minute

// runPrices asks Schwab for the daily candles of what the store's accounts
// hold and have held, and of what -symbols names, and records each answer
// in the store (docs/store.md "Fetching prices"). It is the one store
// command that logs in. It holds the sync's lock from before it reads what
// to ask to its end, so that no other run asks at the same time; it reads
// what to ask in one read, then for each symbol makes one request, with no
// transaction of the store open, and records what came of it in a write of
// its own. A login that fails stops the run, and so does Schwab's 401 to an
// app without its Market Data product, once it is recorded; Schwab's
// refusal of a symbol is no failure; any other failure is recorded, the run
// goes on, and it returns an error at its end. A dry run takes no lock,
// logs in to nothing and asks nothing.
func runPrices(ctx context.Context, args []string, stdout, stderr io.Writer) (err error) {
	fl := flag.NewFlagSet("schwabtx prices", flag.ContinueOnError)
	fl.SetOutput(stderr)
	store := storeFlag(fl)
	symbols := fl.String("symbols", "", "symbols to ask for whatever your accounts hold, comma-separated, such as SPY,$SPX")
	from := fl.String("from", "", "start every window on this day at the latest, 2000-01-01 or later (YYYY-MM-DD or MM/DD/YYYY)")
	dryRun := fl.Bool("dry-run", false, "print what would be asked, and why, and ask nothing: no login and no request")
	asJSON := fl.Bool("json", false, "print what was asked, why, and what the store made of each answer, as JSON")
	fl.Usage = func() {
		fmt.Fprint(fl.Output(), "Usage of schwabtx prices:\n\n  schwabtx prices [flags]\n\nAsks Schwab for the daily "+
			"prices of the stocks, ETFs and funds that your\naccounts hold and have held, and keeps them in the store, "+
			"to value each day\nwith. It is the one store command that logs in. It asks only for what can\n"+
			"change a value, and says why it leaves out each symbol it does not ask for.\n\n")
		fl.PrintDefaults()
	}
	rest, err := parseInterspersed(fl, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return fmt.Errorf("unexpected argument %q", plainCell(mask.Text(rest[0])))
	}
	var q history.PriceWantsQuery
	for sym := range strings.SplitSeq(*symbols, ",") {
		sym = strings.ToUpper(strings.TrimSpace(sym))
		switch {
		case sym == "" || slices.Contains(q.Symbols, sym):
		case !history.IsPriceSymbol(sym):
			return fmt.Errorf("-symbols: %q is neither a ticker nor a $ index", plainCell(mask.Text(sym)))
		default:
			q.Symbols = append(q.Symbols, sym)
		}
	}
	if q.From, err = parseDay("-from", *from); err != nil {
		return err
	}
	today := nytime.DateOf(timeNow())
	if q.From != "" && (q.From < nyse.First || q.From > today) {
		return fmt.Errorf("-from %s is not a day from %s, where the NYSE's calendar starts, to today", q.From, nyse.First)
	}
	path, err := storePath(*store)
	if err != nil {
		return err
	}
	defer func() { err = errorWithStore(path, err) }()
	s, err := openStore(ctx, path, stderr)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := s.Close(); err == nil {
			err = cerr
		}
	}()
	if !*dryRun {
		wait := syncLockWait
		if storeLockWait > 0 {
			wait = storeLockWait
		}
		release, err := s.LockSync(ctx, wait)
		if err != nil {
			return err
		}
		defer release()
	}
	wants, err := s.PriceWants(ctx, q)
	if err != nil {
		return err
	}
	width := 0
	for _, w := range slices.Concat(wants.Asked, wants.NotAsked) {
		width = max(width, len(w.Symbol)+2)
	}
	if *dryRun {
		if *asJSON {
			return writePricesJSON(stdout, wants, nil, today, true)
		}
		for _, w := range wants.Asked {
			fmt.Fprintf(stdout, "%-*swould ask %s to %s: %s\n", width, w.Symbol, w.First, today, w.Why)
		}
		writeNotAsked(stdout, wants, width)
		fmt.Fprintf(stdout, "would ask for %s; nothing was asked (-dry-run)\n", plural(len(wants.Asked), "symbol"))
		return nil
	}

	var c *client
	if len(wants.Asked) > 0 {
		cfg, err := loadConfig()
		if err != nil {
			return err
		}
		auth, err := openLogin(cfg, stderr)
		if err != nil {
			return err
		}
		c = newClient(auth)
	}
	var results []priceResult
	var failed []string
	for _, want := range wants.Asked {
		r, err := askPrices(ctx, c, s, want)
		if r.rec.Ref != "" {
			results = append(results, r)
			if !*asJSON {
				writePriceResult(stdout, r, width)
			}
		}
		if err != nil {
			if *asJSON {
				_ = writePricesJSON(stdout, wants, results, today, false)
			}
			return err
		}
		if r.err != nil && !r.refused() {
			failed = append(failed, want.Symbol)
		}
	}
	if *asJSON {
		if err := writePricesJSON(stdout, wants, results, today, false); err != nil {
			return err
		}
	} else {
		writeNotAsked(stdout, wants, width)
		if len(wants.Asked) == 0 {
			fmt.Fprintln(stdout, "nothing to ask")
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("the price history of %s could not be read (%s); each failure is recorded, and the next run asks for "+
			"what it still needs", plural(len(failed), "symbol"), strings.Join(failed, ", "))
	}
	return nil
}

// A priceResult is what came of asking Schwab for a symbol's daily candles.
type priceResult struct {
	want history.PriceWant
	// last is the last day asked, the New York date when it was asked.
	last nytime.Date
	// answered is when the answer, or the failure, came, and empty whether
	// Schwab said the answer was empty.
	answered time.Time
	empty    bool
	// err is why the request failed, nil when Schwab answered; rec is what
	// the store made of the read, which it records either way.
	err error
	rec history.PricesRecorded
}

// refused reports whether Schwab refused the request for its symbol, with
// a 4xx other than 401, 403 and 429, which answer for the app, the network
// and the rate of requests: a symbol that Schwab has no price history of,
// which is no failure.
func (r priceResult) refused() bool {
	e, ok := errors.AsType[*schwab.Error](r.err)
	return ok && e.Status >= 400 && e.Status < 500 && e.Status != http.StatusUnauthorized &&
		e.Status != http.StatusForbidden && e.Status != http.StatusTooManyRequests
}

// askPrices asks for want's daily candles, from the start of its first day
// in New York to now, and records what came of it in a write of its own,
// whatever it was, and returns it. When the run must stop (stopPrices), it
// returns the error that stops it: having recorded nothing when the run
// was cancelled or the login failed, since no answer of Schwab's came; and
// having recorded Schwab's own 401, which it returns beside the error. It
// returns an error too when the store refused the record.
func askPrices(ctx context.Context, c *client, s *history.Store, want history.PriceWant) (priceResult, error) {
	start, err := time.ParseInLocation(time.DateOnly, string(want.First), nytime.NewYork())
	if err != nil {
		return priceResult{}, err
	}
	sent := timeNow()
	q := schwab.PriceHistoryQuery{Symbol: want.Symbol, Frequency: schwab.DailyBars, Start: start, End: sent}
	answer, err := c.api.PriceHistory(ctx, q)
	r := priceResult{want: want, last: nytime.DateOf(sent), answered: timeNow(), empty: answer.Empty, err: err}
	var stop error
	if err != nil {
		var record bool
		if record, stop = stopPrices(ctx, err); stop != nil && !record {
			return priceResult{}, stop
		}
	}
	read := history.PriceHistoryRead{
		Read:  history.Read{SentAt: sent, AnsweredAt: r.answered, Err: err},
		First: want.First, Last: r.last, Query: q,
	}
	if err == nil {
		read.Answer = &answer
	}
	if r.rec, err = s.RecordPriceHistory(ctx, read); err != nil {
		return priceResult{}, errors.Join(stop, err)
	}
	return r, stop
}

// stopPrices returns whether a run of prices records a request that failed
// with err before it stops, and the error that stops it, or nil when the
// run records the failure and goes on. The run stops when it was
// cancelled, and when the login failed, saying what to do, with nothing to
// record; and on Schwab's own 401, which it sends to an app without its
// Market Data product, since the login works, and which the run records,
// as it does any answer of Schwab's. The error that stops the run on a
// failed login or a 401 shows err as a symbol's line does (failureText),
// Schwab's own words masked, and wraps it.
func stopPrices(ctx context.Context, err error) (record bool, stop error) {
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	shown := &shownError{err: err}
	switch lookup.Classify(err) {
	case lookup.NotLoggedIn, lookup.LoginExpired, lookup.AppRejected, lookup.TokenRefused:
		return false, hint(shown)
	}
	for e := err; e != nil; e = errors.Unwrap(e) {
		// Not errors.As, which would look into an error that wraps several,
		// such as a failed refresh beside the 401 it was for.
		if se, ok := e.(*schwab.Error); ok { //nolint:errorlint // single wraps only, on purpose
			if se.Status == http.StatusUnauthorized {
				return true, fmt.Errorf("%w; Schwab refuses market data to this app: add the Market Data Production product to it "+
					"on developer.schwab.com, and once Schwab has approved it, run `schwabtx login` again", shown)
			}
			break
		}
	}
	return false, nil
}

// shownError is why a request of a run of prices failed, shown as a
// symbol's line shows it (failureText), with Schwab's own words and the
// text around them masked, so that the error that stops the run, like the
// line, shows no account number. It wraps the failure, so that what failed
// stays known to lookup.Classify, errors.Is and errors.As.
type shownError struct{ err error }

func (e *shownError) Error() string { return failureText(e.err) }

func (e *shownError) Unwrap() error { return e.err }

// failureText returns what a run of prices shows of err, why a request
// failed: its text, masked as free text (mask.Text), but for the text of a
// *schwab.Error in it, of which only Schwab's own words are masked, its
// status, tries, correlation ID and reference shown as sent, so that the
// user can quote them to Schwab (schwab.Error.Compose).
func failureText(err error) string {
	text := err.Error()
	if e, ok := errors.AsType[*schwab.Error](err); ok {
		if before, after, found := strings.Cut(text, e.Error()); found {
			return mask.Text(before) + e.Compose(mask.Text) + mask.Text(after)
		}
	}
	return mask.Text(text)
}

// writePriceResult prints, on a line of its own, what came of asking for a
// symbol: the days whose candles the store kept, how many, and how they
// compare with what it held, with a line for each way its closes changed
// since its basis read; or that Schwab served no candles, refused the
// symbol, or that the request failed.
func writePriceResult(w io.Writer, r priceResult, width int) {
	line := fmt.Sprintf("%-*s", width, r.want.Symbol)
	rec := r.rec
	switch e, _ := errors.AsType[*schwab.Error](r.err); {
	case r.refused():
		line += fmt.Sprintf("no price history at Schwab (%s, HTTP %d): priced only where a snapshot stands", rec.Ref, e.Status)
	case r.err != nil:
		text := failureText(r.err)
		if h, ok := errors.AsType[*hinted](hint(r.err)); ok {
			text += "; " + h.hint
		}
		line += fmt.Sprintf("failed (%s): %s", rec.Ref, plainCell(text))
	case rec.First == "":
		empty := ""
		if r.empty {
			empty = ", empty"
		}
		line += fmt.Sprintf("Schwab served no price history (%s%s): priced only where a snapshot stands", rec.Ref, empty)
	default:
		parts := []string{thousands(rec.New+rec.Same+rec.Changed) + " kept"}
		for _, n := range []struct {
			n    int
			what string
		}{
			{rec.New, "new"},
			{rec.Changed, "changed"},
			{rec.Same, "the same"},
			{rec.Absent, "left out"},
			{rec.Unclosed, "of a session still open, not kept"},
			{rec.Provisional, "provisional (the evening's candle; run again after 06:00 New York)"},
		} {
			if n.n > 0 {
				parts = append(parts, thousands(n.n)+" "+n.what)
			}
		}
		line += fmt.Sprintf("%s to %s: %s", rec.First, rec.Last, strings.Join(parts, ", "))
	}
	fmt.Fprintln(w, line)
	between := "since its last read"
	if r.want.Basis != "" {
		between = fmt.Sprintf("between %s (%s) and %s (%s)", r.want.Basis, nytime.DateOf(r.want.BasisAt), rec.Ref,
			nytime.DateOf(r.answered))
	}
	for _, a := range rec.Adjustments {
		fmt.Fprintf(w, "%*s%s\n", width, "", adjustmentText(a, between))
	}
}

// adjustmentText says how a read's closes changed from those of an older
// read: by the ratio of a split, and which split; by a factor like a
// dividend's, which Schwab is not known to apply; or by a revision.
func adjustmentText(a history.PriceAdjustment, between string) string {
	closes := "every close"
	if a.Before != "" {
		closes = "closes before " + string(a.Before)
	}
	factor := strconv.FormatFloat(a.Factor, 'g', 6, 64)
	switch {
	case a.Kind == "split":
		return fmt.Sprintf("%s by %d/%d, a %d-for-%d split Schwab applied %s", closes, a.Q, a.P, a.P, a.Q, between)
	case a.Kind == "dividend":
		return fmt.Sprintf("%s by %s, as for a dividend, which Schwab is not known to adjust for, %s", closes, factor, between)
	case a.Factor != 0:
		return fmt.Sprintf("%s by %s, a revision %s", closes, factor, between)
	case a.Before != "":
		return fmt.Sprintf("%s revised %s, the last of them before %s", plural(a.Days, "close"), between, a.Before)
	}
	return fmt.Sprintf("%s revised %s", plural(a.Days, "close"), between)
}

// unpricedWords name each kind of instrument that Schwab serves no price
// history of, one and many.
var unpricedWords = map[string][2]string{
	"option":        {"option", "options"},
	"future":        {"future", "futures"},
	"future_option": {"option on a future", "options on futures"},
	"bond":          {"bond", "bonds"},
	"cusip":         {"security known only by its CUSIP", "securities known only by their CUSIPs"},
	"unknown":       {"security of another kind", "securities of other kinds"},
}

// writeNotAsked prints each symbol that a run does not ask for, with why,
// and how many instruments of each kind that Schwab serves no price history
// of the store names.
func writeNotAsked(w io.Writer, wants history.PriceWants, width int) {
	for _, x := range wants.NotAsked {
		fmt.Fprintf(w, "%-*snot asked: %s\n", width, x.Symbol, x.Why)
	}
	if len(wants.Unpriced) == 0 {
		return
	}
	var kinds []string
	for _, u := range wants.Unpriced {
		words := unpricedWords[u.Kind]
		kinds = append(kinds, strconv.Itoa(u.Count)+" "+pluralWord(u.Count, words[0], words[1]))
	}
	fmt.Fprintf(w, "not asked: %s (no price history at Schwab)\n", strings.Join(kinds, ", "))
}

// writePricesJSON prints what a run asked, why, and what the store made of
// each answer, or with dryRun what it would ask; what it does not ask, and
// why; and how many instruments of each kind that Schwab serves no price
// history of the store names. Of a run that stopped, a symbol of which it
// recorded no read has none.
func writePricesJSON(w io.Writer, wants history.PriceWants, results []priceResult, today nytime.Date, dryRun bool) error {
	type adjustmentJSON struct {
		Kind   string  `json:"kind"`
		Before string  `json:"before,omitempty"`
		Factor float64 `json:"factor,omitempty"`
		P      int     `json:"p,omitempty"`
		Q      int     `json:"q,omitempty"`
		Days   int     `json:"days"`
	}
	type readJSON struct {
		Ref         string           `json:"ref"`
		Outcome     string           `json:"outcome"`
		HTTPStatus  int              `json:"http_status,omitempty"`
		Error       string           `json:"error,omitempty"`
		Empty       bool             `json:"empty"`
		New         int              `json:"new"`
		Same        int              `json:"same"`
		Changed     int              `json:"changed"`
		Absent      int              `json:"absent"`
		Unclosed    int              `json:"unclosed"`
		Outside     int              `json:"outside"`
		Provisional int              `json:"provisional"`
		FirstKept   string           `json:"first_kept,omitempty"`
		LastKept    string           `json:"last_kept,omitempty"`
		Basis       string           `json:"basis,omitempty"`
		Adjustments []adjustmentJSON `json:"adjustments"`
	}
	type askedJSON struct {
		Symbol   string    `json:"symbol"`
		FirstDay string    `json:"first_day"`
		LastDay  string    `json:"last_day"`
		Why      string    `json:"why"`
		Read     *readJSON `json:"read"`
	}
	type notAskedJSON struct {
		Symbol string `json:"symbol"`
		Why    string `json:"why"`
	}
	type unpricedJSON struct {
		Kind  string `json:"kind"`
		Count int    `json:"count"`
	}
	out := struct {
		DryRun   bool           `json:"dry_run"`
		Asked    []askedJSON    `json:"asked"`
		NotAsked []notAskedJSON `json:"not_asked"`
		Unpriced []unpricedJSON `json:"unpriced"`
	}{DryRun: dryRun, Asked: []askedJSON{}, NotAsked: []notAskedJSON{}, Unpriced: []unpricedJSON{}}
	for i, want := range wants.Asked {
		a := askedJSON{Symbol: want.Symbol, FirstDay: string(want.First), LastDay: string(today), Why: want.Why}
		if i < len(results) {
			r := results[i]
			rec := r.rec
			j := &readJSON{
				Ref: rec.Ref, Outcome: "answered", Empty: r.empty, New: rec.New, Same: rec.Same, Changed: rec.Changed,
				Absent: rec.Absent, Unclosed: rec.Unclosed, Outside: rec.Outside, Provisional: rec.Provisional,
				FirstKept: string(rec.First), LastKept: string(rec.Last), Basis: want.Basis, Adjustments: []adjustmentJSON{},
			}
			if r.err != nil {
				// As the store records it: refused for a 4xx, else failed.
				j.Outcome, j.Error = "failed", failureText(r.err)
				if e, ok := errors.AsType[*schwab.Error](r.err); ok {
					j.HTTPStatus = e.Status
					if e.Status >= 400 && e.Status < 500 {
						j.Outcome = "refused"
					}
				}
			}
			for _, x := range rec.Adjustments {
				j.Adjustments = append(j.Adjustments, adjustmentJSON{Kind: x.Kind, Before: string(x.Before), Factor: x.Factor, P: x.P, Q: x.Q, Days: x.Days})
			}
			a.LastDay, a.Read = string(r.last), j
		}
		out.Asked = append(out.Asked, a)
	}
	for _, x := range wants.NotAsked {
		out.NotAsked = append(out.NotAsked, notAskedJSON{Symbol: x.Symbol, Why: x.Why})
	}
	for _, u := range wants.Unpriced {
		out.Unpriced = append(out.Unpriced, unpricedJSON{Kind: u.Kind, Count: u.Count})
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}
