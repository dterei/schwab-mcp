package history

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dterei/schwab-mcp/internal/mask"
	"github.com/dterei/schwab-mcp/internal/nyse"
	"github.com/dterei/schwab-mcp/internal/nytime"
	"github.com/dterei/schwab-mcp/internal/schwab"
)

// A PriceHistoryRead is a read of one symbol's daily candles, from GET
// /marketdata/v1/pricehistory, and what came of it. The request is made
// first and recorded after, so that no transaction of the store stays open
// across it.
type PriceHistoryRead struct {
	Read
	// First and Last are the New York days asked for, inside the query's
	// window: a candle is kept only when the day of its session lies
	// between them.
	First, Last nytime.Date
	// Query is the query as it was sent: its symbol, a ticker or a $ index
	// (IsPriceSymbol), its window, and its frequency, which is
	// schwab.DailyBars.
	Query schwab.PriceHistoryQuery
	// Answer is Schwab's answer, with its Raw JSON, when Read.Err is nil;
	// it is not read otherwise.
	Answer *schwab.PriceHistory
}

// A PriceBar is a symbol's candle of one session, as a read served it.
type PriceBar struct {
	// Day is the New York date of the candle's session
	// (schwab.Candle.SessionDay), which keys it, whatever its stamp.
	Day nytime.Date
	// Open, High, Low and Close are its prices as Schwab sent them, and
	// Volume its volume, a whole number; each is NaN where Schwab sent
	// none, or no number, or for Volume no whole number.
	Open, High, Low, Close, Volume float64
	// Stamp is the candle's datetime as Schwab sent it, in Unix
	// milliseconds.
	Stamp int64
}

// Provisional reports whether the candle may yet change, as read by a read
// answered at answered: it is stamped at midnight in New York, as the
// newest candle read on its session's evening is, or the read was answered
// before 06:00 in New York on the day after its session, by when Schwab has
// stamped it again at midnight in Chicago.
func (b PriceBar) Provisional(answered time.Time) bool {
	ny := nytime.NewYork()
	stamp := time.UnixMilli(b.Stamp).In(ny)
	if stamp.Hour() == 0 && stamp.Minute() == 0 && stamp.Second() == 0 && stamp.Nanosecond() == 0 {
		return true
	}
	next := midnight(nextDay(b.Day))
	return answered.Before(time.Date(next.Year(), next.Month(), next.Day(), 6, 0, 0, 0, ny))
}

// same reports whether b and o hold the same figures and stamp, a NaN
// being the same as a NaN.
func (b PriceBar) same(o PriceBar) bool {
	eq := func(x, y float64) bool { return x == y || math.IsNaN(x) && math.IsNaN(y) }
	return b.Day == o.Day && eq(b.Open, o.Open) && eq(b.High, o.High) && eq(b.Low, o.Low) && eq(b.Close, o.Close) &&
		eq(b.Volume, o.Volume) && b.Stamp == o.Stamp
}

// PricesRecorded says what the store made of a read of price history.
type PricesRecorded struct {
	// Ref is the read's ref: P and its number.
	Ref string
	// New counts the candles kept of days that the store held no figures
	// of, Same those whose figures it held as they were, which it does not
	// write again, and Changed those whose figures differ from the latest
	// it held, which it keeps beside them. Absent counts the days from
	// First to Last that the store held figures of, whose session had
	// closed when Schwab answered, and that the answer left out.
	New, Same, Changed, Absent int
	// Unclosed counts the candles of sessions that had not closed when
	// Schwab answered, and Outside those of days outside First to Last:
	// the store keeps neither. Provisional counts the candles kept that
	// may yet change (PriceBar.Provisional).
	Unclosed, Outside, Provisional int
	// First and Last are the first and last days kept; "" when none was.
	First, Last nytime.Date
	// Adjustments are how this read's closes differ from those of the
	// symbol's previous answered read that kept candles, the latest
	// answered at or before it (CompareCloses). They are not stored: the
	// store's evidence gives them again.
	Adjustments []PriceAdjustment
}

// A PriceAdjustment is a change of a symbol's closes from an older read to
// a newer one, on the days that both served a close of.
type PriceAdjustment struct {
	// Kind is split or dividend when every common day before Before
	// changed, all by one factor to within 1e-5 of it: split when the
	// factor is within 1e-5 of Q/P for whole P and Q of 1 to 50, and
	// dividend when it is no such ratio and lies between 0.9 and 1. Any
	// other change is a revision.
	Kind string
	// Before is the newer read's first day after the last common day
	// that changed, or "" when it served none after it.
	Before nytime.Date
	// Factor is the newer close over the older on the days that changed;
	// 0 for a revision whose days did not all change by one factor.
	Factor float64
	// P and Q are a split's ratio: P new shares for Q old, so that Factor
	// is Q/P. Both are 0 for any other kind.
	P, Q int
	// Days counts the common days that changed.
	Days int
}

// The limits of CompareCloses: sameFactor is how far apart, relatively,
// two factors may be and still be one, and how far a split's factor may be
// from Q/P; maxSplit is the largest P and Q of a split.
const (
	sameFactor = 1e-5
	maxSplit   = 50
)

// CompareCloses returns how the closes of newer, a read of a symbol's
// candles, differ from those of older, an earlier read of it, on the days
// that both hold a close of: none when no close changed; else first, when
// the closes of every common day from the first up to a day that did not
// change, or up to the last, changed by one factor, an adjustment of that
// factor (a split, a dividend or a revision); and then one revision of
// every other day that changed. A split applied to past prices divides
// every close before its effective day by its ratio, and only those; a
// dividend adjustment, which Schwab is not known to make, multiplies them by
// one factor short of 1; a correction changes a day here and there. Neither
// list need be in order of day; each holds a day once.
func CompareCloses(older, newer []PriceBar) []PriceAdjustment {
	was := make(map[nytime.Date]float64, len(older))
	for _, b := range older {
		if !math.IsNaN(b.Close) {
			was[b.Day] = b.Close
		}
	}
	bars := slices.SortedFunc(slices.Values(newer), func(a, b PriceBar) int { return cmp.Compare(a.Day, b.Day) })
	// The common days, in order, with the factor of each and where it is
	// in bars.
	type common struct {
		factor  float64
		changed bool
		at      int
	}
	var days []common
	for i, b := range bars {
		if c, ok := was[b.Day]; ok && !math.IsNaN(b.Close) {
			days = append(days, common{factor: b.Close / c, changed: b.Close != c, at: i})
		}
	}
	after := func(d common) nytime.Date {
		if d.at+1 < len(bars) {
			return bars[d.at+1].Day
		}
		return ""
	}
	one := func(f, g float64) bool { return math.Abs(f/g-1) <= sameFactor }
	n := 0
	for n < len(days) && days[n].changed && one(days[n].factor, days[0].factor) {
		n++
	}
	var out []PriceAdjustment
	rest := days
	if n > 0 && (n == len(days) || !days[n].changed) {
		lo, hi := days[0].factor, days[0].factor
		for _, d := range days[:n] {
			lo, hi = min(lo, d.factor), max(hi, d.factor)
		}
		a := PriceAdjustment{Kind: "revision", Before: after(days[n-1]), Factor: (lo + hi) / 2, Days: n}
		if p, q, ok := splitRatio(a.Factor); ok {
			a.Kind, a.P, a.Q = "split", p, q
		} else if a.Factor > 0.9 && a.Factor < 1 {
			a.Kind = "dividend"
		}
		out = append(out, a)
		rest = days[n:]
	}
	changed := 0
	var last common
	for _, d := range rest {
		if d.changed {
			changed, last = changed+1, d
		}
	}
	if changed > 0 {
		out = append(out, PriceAdjustment{Kind: "revision", Before: after(last), Days: changed})
	}
	return out
}

// splitRatio returns the split of p new shares for q old, each from 1 to
// maxSplit and with no common factor, whose q/p is within sameFactor of
// factor, and whether there is one. Two such ratios are further apart than
// that, so there is at most one.
func splitRatio(factor float64) (p, q int, ok bool) {
	if !(factor > 0) || math.IsInf(factor, 0) {
		return 0, 0, false
	}
	for q := 1; q <= maxSplit; q++ {
		p := int(math.Round(float64(q) / factor))
		if p < 1 || p > maxSplit || p == q || gcd(p, q) != 1 {
			continue
		}
		if math.Abs(factor/(float64(q)/float64(p))-1) <= sameFactor {
			return p, q, true
		}
	}
	return 0, 0, false
}

// gcd returns the greatest common divisor of two positive numbers.
func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

// IsPriceSymbol reports whether the store records price history of symbol,
// and so whether it may be sent for it: a ticker as Schwab writes a
// stock's, a fund's or an index's (the exports' ticker rule), with a $
// before it for an index, that masking leaves as it is. A CUSIP, an
// option's or a future's symbol, and anything that could be an account
// number, are not.
func IsPriceSymbol(symbol string) bool {
	return ticker.MatchString(strings.TrimPrefix(symbol, "$")) && mask.Text(symbol) == symbol
}

// RecordPriceHistory records a read of a symbol's daily candles, in one
// write: the read itself, whatever its outcome, with its error masked;
// and, when Schwab answered, each candle of the days asked for whose
// session had closed when it answered, keyed by that day. A candle whose
// figures differ from the latest that the store holds of its day is kept
// beside them; one whose figures are the same writes nothing. A day that
// the store holds figures of, inside the days asked for, whose session had
// closed, and of which the answer held no candle, is recorded as left out
// by this read. A symbol that is not one IsPriceSymbol takes is refused,
// and nothing is recorded.
func (s *Store) RecordPriceHistory(ctx context.Context, r PriceHistoryRead) (PricesRecorded, error) {
	if err := checkRead(r.Read); err != nil {
		return PricesRecorded{}, err
	}
	if err := checkPriceRead(r); err != nil {
		return PricesRecorded{}, fmt.Errorf("recording a read of price history: %w", err)
	}
	var in priceAnswer
	if r.Err == nil {
		var err error
		if in, err = readPriceAnswer(r); err != nil {
			return PricesRecorded{}, fmt.Errorf("recording a read of %s's price history: %w", r.Query.Symbol, err)
		}
	}
	symbol := r.Query.Symbol
	op := fmt.Sprintf("recording a read of %s's price history", symbol)
	var rec PricesRecorded
	err := s.withWrite(ctx, op, func(w *wtx) error {
		rec = PricesRecorded{Unclosed: in.unclosed, Outside: in.outside}
		id, err := insertPriceRead(w, r, in)
		if err != nil {
			return err
		}
		if rec.Ref = fmt.Sprintf("P%d", id); r.Err != nil {
			return nil // a refused or failed read is recorded, and that is all
		}
		stored, err := servedBars(w, symbol, r.First, r.Last, id)
		if err != nil {
			return err
		}
		held := make(map[nytime.Date]PriceBar, len(stored))
		for _, b := range stored {
			held[b.Day] = b
		}
		insertBar, err := w.tx.PrepareContext(w.ctx, `INSERT INTO price_bar (symbol, day, read_id, open, high, low, close, volume, stamp_ms)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer insertBar.Close()
		for _, b := range in.kept {
			was, ok := held[b.Day]
			switch {
			case !ok:
				rec.New++
			case was.same(b):
				rec.Same++
				continue
			default:
				rec.Changed++
			}
			if _, err := insertBar.ExecContext(w.ctx, symbol, string(b.Day), id, bindPrice(b.Open), bindPrice(b.High), bindPrice(b.Low),
				bindPrice(b.Close), bindVolume(b.Volume), b.Stamp); err != nil {
				return err
			}
		}
		var insertAbsent *sql.Stmt
		for _, b := range stored {
			if in.served[b.Day] || !closedBy(b.Day, r.AnsweredAt) {
				continue
			}
			if insertAbsent == nil {
				if insertAbsent, err = w.tx.PrepareContext(w.ctx, "INSERT INTO price_absent (symbol, day, read_id) VALUES (?, ?, ?)"); err != nil {
					return err
				}
				defer insertAbsent.Close()
			}
			rec.Absent++
			if _, err := insertAbsent.ExecContext(w.ctx, symbol, string(b.Day), id); err != nil {
				return err
			}
		}
		if len(in.kept) == 0 {
			return nil
		}
		rec.First, rec.Last = in.kept[0].Day, in.kept[len(in.kept)-1].Day
		for _, b := range in.kept {
			if b.Provisional(r.AnsweredAt) {
				rec.Provisional++
			}
		}
		var prev int64
		var first, last string
		err = w.tx.QueryRowContext(w.ctx, `SELECT price_read_id, first_day, last_day FROM price_read
			WHERE symbol = ? AND outcome = 'answered' AND candles > 0 AND price_read_id <> ? AND answered_at <= ?
			ORDER BY answered_at DESC, price_read_id DESC LIMIT 1`, symbol, id, instant(r.AnsweredAt)).Scan(&prev, &first, &last)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		older, err := servedBars(w, symbol, nytime.Date(first), nytime.Date(last), prev)
		rec.Adjustments = CompareCloses(older, in.kept)
		return err
	})
	return rec, err
}

// checkPriceRead refuses a read of price history that the store cannot
// record: of a symbol that IsPriceSymbol does not take, of another
// frequency than daily candles, without a window that ends at or after
// it starts, or whose days asked for are not days in order inside the
// window's.
func checkPriceRead(r PriceHistoryRead) error {
	q := r.Query
	day := func(d nytime.Date) bool {
		_, err := time.Parse(time.DateOnly, string(d))
		return err == nil
	}
	switch {
	case !IsPriceSymbol(q.Symbol):
		return fmt.Errorf("%q is neither a ticker nor a $ index", mask.Text(q.Symbol))
	case q.Frequency != schwab.DailyBars:
		return fmt.Errorf("the store keeps daily candles, not %q", mask.Text(string(q.Frequency)))
	case q.Start.IsZero() || q.End.IsZero():
		return errors.New("its query has no window")
	case q.End.Before(q.Start):
		return fmt.Errorf("its window, %s to %s, ends before it starts", instant(q.Start), instant(q.End))
	case !day(r.First) || !day(r.Last) || r.Last < r.First:
		return fmt.Errorf("the days asked for, %q to %q, are not days in order", mask.Text(string(r.First)), mask.Text(string(r.Last)))
	case r.First < nytime.DateOf(q.Start) || r.Last > nytime.DateOf(q.End):
		return fmt.Errorf("the days asked for, %s to %s, are not inside its window's, %s to %s",
			r.First, r.Last, nytime.DateOf(q.Start), nytime.DateOf(q.End))
	}
	return nil
}

// A priceAnswer is what an answer of price history gives the store,
// worked out before the write.
type priceAnswer struct {
	// kept are the candles that the store keeps, in order of day.
	kept []PriceBar
	// served are the days that a candle of the answer named, kept or not.
	served map[nytime.Date]bool
	// unclosed and outside count the candles not kept (PricesRecorded).
	unclosed, outside int
	empty             bool
	// symbol is the answer's symbol, masked, when it is not the one sent.
	symbol   sql.NullString
	digest   [32]byte
	problems []schwab.Problem
	// raw is the answer's JSON, kept only when it has problems or a key
	// that the records do not know.
	raw sql.NullString
}

// readPriceAnswer works out what r's answer gives the store. A candle of
// a day that came before in the answer is a problem, and not kept. A
// candle whose datetime is not a number has no day, and is counted outside
// the days asked for.
func readPriceAnswer(r PriceHistoryRead) (priceAnswer, error) {
	a := r.Answer
	if a == nil || len(bytes.TrimSpace(a.Raw)) == 0 {
		return priceAnswer{}, errors.New("it has no answer with its raw JSON, though it has no error either")
	}
	p := priceAnswer{served: map[nytime.Date]bool{}, empty: a.Empty, digest: sha256.Sum256(a.Raw), problems: slices.Clone(a.Problems)}
	if a.Symbol != r.Query.Symbol {
		p.symbol = free(a.Symbol)
	}
	figures, unknown := rawCandles(a.Raw)
	if len(figures) != len(a.Candles) {
		figures = nil
	}
	for i, c := range a.Candles {
		if figures != nil && !isNumber(figures[i].Datetime) {
			p.outside++
			continue
		}
		day := c.SessionDay()
		if p.served[day] {
			p.problems = append(p.problems, schwab.Problem{Path: "candles", What: "a second candle of " + string(day) + ", which the store does not keep"})
			continue
		}
		p.served[day] = true
		switch {
		case day < r.First || day > r.Last:
			p.outside++
			continue
		case !closedBy(day, r.AnsweredAt):
			p.unclosed++
			continue
		}
		b := PriceBar{Day: day, Open: c.Open, High: c.High, Low: c.Low, Close: c.Close, Volume: c.Volume, Stamp: c.Datetime}
		if figures != nil {
			f := figures[i]
			for _, x := range []struct {
				raw json.RawMessage
				to  *float64
			}{{f.Open, &b.Open}, {f.High, &b.High}, {f.Low, &b.Low}, {f.Close, &b.Close}, {f.Volume, &b.Volume}} {
				if !isNumber(x.raw) {
					*x.to = math.NaN()
				}
			}
		}
		if v := b.Volume; !math.IsNaN(v) && (v != math.Trunc(v) || v < math.MinInt64 || v >= math.MaxInt64) {
			p.problems = append(p.problems, schwab.Problem{Path: "candles.volume", What: fmt.Sprintf("%s's volume, %v, is not a whole number; the store keeps none", day, v)})
			b.Volume = math.NaN()
		}
		p.kept = append(p.kept, b)
	}
	slices.SortFunc(p.kept, func(a, b PriceBar) int { return cmp.Compare(a.Day, b.Day) })
	if len(p.problems) > 0 || unknown {
		p.raw = sql.NullString{String: string(a.Raw), Valid: true}
	}
	return p, nil
}

// rawCandle is a candle as an answer's raw JSON holds it: each figure's
// JSON, empty where the candle has none.
type rawCandle struct {
	Open     json.RawMessage `json:"open"`
	High     json.RawMessage `json:"high"`
	Low      json.RawMessage `json:"low"`
	Close    json.RawMessage `json:"close"`
	Volume   json.RawMessage `json:"volume"`
	Datetime json.RawMessage `json:"datetime"`
}

// isNumber reports whether raw, a value of JSON, is a number that a float64
// holds: not absent, null, a string or any other value, all of which
// schwab.Candle reads as 0.
func isNumber(raw json.RawMessage) bool {
	if len(raw) == 0 || raw[0] != '-' && (raw[0] < '0' || raw[0] > '9') {
		return false
	}
	_, err := strconv.ParseFloat(string(raw), 64)
	return err == nil
}

// rawCandles returns the candles of raw, an answer of price history, in
// order, and whether raw holds a key that schwab.PriceHistory and
// schwab.Candle do not read, or a value that it could not read, which
// the record's problems name too.
func rawCandles(raw []byte) ([]rawCandle, bool) {
	var w struct {
		Symbol            json.RawMessage `json:"symbol"`
		Empty             json.RawMessage `json:"empty"`
		Candles           []rawCandle     `json:"candles"`
		PreviousClose     json.RawMessage `json:"previousClose"`
		PreviousCloseDate json.RawMessage `json:"previousCloseDate"`
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	err := d.Decode(&w)
	return w.Candles, err != nil
}

// closedBy reports whether the session of day had closed at t: on a day
// that the NYSE's calendar gives a session, at its close; on any other
// day, or one before the calendar, at the day's end in New York.
func closedBy(day nytime.Date, t time.Time) bool {
	if s, ok, err := nyse.On(day); err == nil && ok {
		return !s.Close.After(t)
	}
	return !midnight(nextDay(day)).After(t)
}

// bindPrice returns a price as the store binds it: NULL for NaN.
func bindPrice(f float64) sql.NullFloat64 {
	return sql.NullFloat64{Float64: f, Valid: !math.IsNaN(f)}
}

// bindVolume returns a volume as the store binds it: NULL for NaN.
func bindVolume(f float64) sql.NullInt64 {
	if math.IsNaN(f) {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: int64(f), Valid: true}
}

// insertPriceRead records a read of price history and returns its id,
// with its outcome (readOutcome) and, when Schwab answered, what in says
// of the answer.
func insertPriceRead(w *wtx, r PriceHistoryRead, in priceAnswer) (int64, error) {
	outcome, status, correl, text := readOutcome(r.Read)
	var empty sql.NullBool
	var digest []byte
	problems := "[]"
	if r.Err == nil {
		empty, digest = sql.NullBool{Bool: in.empty, Valid: true}, in.digest[:]
		b, err := json.Marshal(append([]schwab.Problem{}, in.problems...))
		if err != nil {
			return 0, err
		}
		problems = string(b)
	}
	var id int64
	err := w.tx.QueryRowContext(w.ctx, `INSERT INTO price_read (symbol, first_day, last_day, window_start, window_end, sent_at,
		answered_at, outcome, http_status, correlation_id, error, answered_symbol, empty, candles, unclosed, outside, digest,
		problems, raw)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING price_read_id`,
		r.Query.Symbol, string(r.First), string(r.Last), instant(r.Query.Start), instant(r.Query.End), instant(r.SentAt),
		instant(r.AnsweredAt), outcome, status, correl, text, in.symbol, empty, len(in.kept), in.unclosed, in.outside, digest,
		problems, in.raw).Scan(&id)
	return id, err
}

// servedBars returns the candles of symbol that read readID served of the
// days from first to last, in order of day: the latest figures of each day
// recorded up to that read, but on the days that it left out. Of a read
// being recorded, which has left nothing out yet, they are the latest
// figures that the store holds.
func servedBars(w *wtx, symbol string, first, last nytime.Date, readID int64) ([]PriceBar, error) {
	var out []PriceBar
	err := queryEach(w, func(rows *sql.Rows) error {
		var b PriceBar
		var open, high, low, closing sql.NullFloat64
		var volume sql.NullInt64
		if err := rows.Scan(&b.Day, &open, &high, &low, &closing, &volume, &b.Stamp); err != nil {
			return err
		}
		b.Open, b.High, b.Low, b.Close = readPrice(open), readPrice(high), readPrice(low), readPrice(closing)
		b.Volume = math.NaN()
		if volume.Valid {
			b.Volume = float64(volume.Int64)
		}
		out = append(out, b)
		return nil
	}, `SELECT v.day, v.open, v.high, v.low, v.close, v.volume, v.stamp_ms FROM price_bar v
		WHERE v.symbol = ?1 AND v.day BETWEEN ?2 AND ?3
		  AND v.read_id = (SELECT max(x.read_id) FROM price_bar x WHERE x.symbol = v.symbol AND x.day = v.day AND x.read_id <= ?4)
		  AND NOT EXISTS (SELECT 1 FROM price_absent a WHERE a.symbol = v.symbol AND a.day = v.day AND a.read_id = ?4)
		ORDER BY v.day`, symbol, string(first), string(last), readID)
	return out, err
}

// readPrice returns a price as the store reads it: NaN for NULL.
func readPrice(f sql.NullFloat64) float64 {
	if !f.Valid {
		return math.NaN()
	}
	return f.Float64
}
