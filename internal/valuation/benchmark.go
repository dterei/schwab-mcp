package valuation

import (
	"cmp"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nyse"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// A Benchmark is what the store holds of a symbol's daily prices, to
// compare the accounts with.
type Benchmark struct {
	symbol string
	prices *history.ValPrices
	// closes are those that its basis read served, nil when it has none;
	// fund is why none of them is taken, when the store knows it as a
	// mutual fund, nil when it does not.
	closes *basisCloses
	fund   *Reason
	// q8 is the earliest change of its closes, by its first day, that is
	// evidence of open question Q8, which leaves every return over two
	// sessions or more unknown, nil for none; and breaks are the changes
	// and the jumps that leave a return across them unknown, by first day.
	q8     *benchmarkBreak
	breaks []benchmarkBreak
}

// A BenchmarkClose is the close of a day's last session, from the basis
// read, or why it has none.
type BenchmarkClose struct {
	Day, Session nytime.Date // Session "" when no session is on or before Day
	Price        *Price      // nil when None is set
	Notes        []Reason    // close_provisional
	None         *Reason
}

// A BenchmarkSpan is what a return over (From, To] rests on, and why it
// has none: its start's none, its end's, evidence of Q8, or a break
// between them.
type BenchmarkSpan struct {
	Start, End BenchmarkClose
	Why        *Reason
}

// A benchmarkBreak is a change of a benchmark's closes, or a jump of them,
// whose first day on the new basis lies from first to last, and why a
// return across it is not known. A return whose closes are of the
// sessions sa and sb crosses it when sa < sb, sa < last and first <= sb;
// one that starts before it is when sa < sb and sa < last.
type benchmarkBreak struct {
	first, last nytime.Date
	starts      bool
	reason      Reason
}

// spoils reports whether k leaves unknown a return from the close of the
// session sa to that of sb.
func (k benchmarkBreak) spoils(sa, sb nytime.Date) bool {
	return sa < sb && sa < k.last && (k.starts || k.first <= sb)
}

// benchmarkOf returns the benchmark that v holds, nil when v is nil: its
// closes, the changes of them between reads and their jumps, and whether
// the store knows it as a mutual fund.
func benchmarkOf(v *history.ValBenchmark) *Benchmark {
	if v == nil {
		return nil
	}
	id := v.Symbol
	b := &Benchmark{symbol: id, prices: v.Prices}
	if slices.Contains(v.AssetTypes, mutualFund) {
		b.fund = &Reason{
			Code: "fund_unverified", IDs: []string{id},
			Text: fmt.Sprintf("%s is a mutual fund, as Schwab's asset type of it in the store says, whose daily closes the series takes only "+
				"once its trades and anchors' marks verify them, and a benchmark rests on no account's: name an ETF or a $ index", id),
		}
	}
	if v.Prices != nil && v.Prices.Basis.Ref != "" {
		b.closes = basisClosesOf(id, v.Prices)
	}
	index := strings.HasPrefix(id, "$")
	for _, x := range changesOf(v.Prices) {
		b.change(x, index)
	}
	if !index && b.closes != nil {
		b.jumps()
	}
	slices.SortStableFunc(b.breaks, func(x, y benchmarkBreak) int { return cmp.Compare(x.first, y.first) })
	return b
}

// change adds x, a change of b's closes from one read to the next, to what
// keeps a return from being known. Of a ticker, a change that an
// adjustment for a dividend could be is evidence of open question Q8; a
// change that raises the closes leaves a return across it unknown; and a
// split of 0.8 or less, or 1.25 or more, is trusted. Of a $ index, which
// pays no dividends and never splits, every change leaves a return across
// it unknown, and a Stacked one a return over two sessions or more that
// starts before it.
func (b *Benchmark) change(x *revision, index bool) {
	id := b.symbol
	// A last day of no session, the day the newer read was answered, is
	// taken as the session after it, as a return from it starts at the
	// session before it.
	last := x.last
	if _, open, err := nyse.On(last); err == nil && !open {
		if s, ok := session(last, 1); ok {
			last = s
		}
	}
	k := benchmarkBreak{first: x.first, last: last, reason: Reason{Code: "adjustment_unknown", IDs: []string{id}, Refs: []string{x.Older, x.Newer}}}
	across := fmt.Sprintf("a return across the days from %s to %s, within which it took effect, is not known; a period that ends before %s, "+
		"or starts on or after %s, has a figure", x.first, last, x.first, last)
	inBand := "a ratio strictly between 0.8 and 1.25, which the series takes for a split only with a row that credits it, and a benchmark has none"
	q8 := func(what string) {
		k.reason.Text = fmt.Sprintf("%s, which Schwab is not known to make (open question Q8): if it is one, each read of %s holds every dividend "+
			"paid before Schwab answered it, on days that the store does not know, so that no return from its closes is known to be a price return; "+
			"none yet: open question Q8", what, id)
		if b.q8 == nil || x.first < b.q8.first {
			b.q8 = &k
		}
	}
	switch {
	case index && x.Stacked:
		k.starts = true
		k.reason.Text = fmt.Sprintf("%s, and %s is an index, which pays no dividends and never splits: a return over two sessions or more that "+
			"starts before %s is not known; a period that starts on or after %s has a figure", stackedText(x, id), id, last, last)
		b.breaks = append(b.breaks, k)
	case index:
		k.reason.Text = fmt.Sprintf("%s, and %s is an index, which pays no dividends and never splits: %s", x.describe(id), id, across)
		b.breaks = append(b.breaks, k)
	case x.split() && x.trusted:
	case x.Stacked:
		q8(stackedText(x, id) + ", as successive adjustments for dividends would make them")
	case x.split() && x.Q < x.P:
		q8(fmt.Sprintf("%s, %s, or as an adjustment for a dividend would be", x.describe(id), inBand))
	case x.Factor < 1:
		q8(x.describe(id) + ", which is no split's ratio, as an adjustment for a dividend would be")
	case x.split():
		k.reason.Text = fmt.Sprintf("%s, %s: %s", x.describe(id), inBand, across)
		b.breaks = append(b.breaks, k)
	default:
		k.reason.Text = fmt.Sprintf("%s, which is no split's ratio, and raises them, as no adjustment that Schwab is known to make does "+
			"(open question Q8): %s", x.describe(id), across)
		b.breaks = append(b.breaks, k)
	}
}

// stackedText says what x, a Stacked change of the closes of id, shows.
func stackedText(x *revision, id string) string {
	if x.Before == "" {
		return fmt.Sprintf("%s's closes of %s on every day that both served are %s's times more than one factor, each between 0.9 and 1",
			x.Newer, id, x.Older)
	}
	return fmt.Sprintf("%s's closes of %s before %s are %s's times more than one factor, each between 0.9 and 1", x.Newer, id, x.Before, x.Older)
}

// jumps adds to b's breaks each session s of the closes that its basis
// read served whose close over that of the session before it that the
// read served is 0.8 or less, or 1.25 or more, while the read was answered
// before the close of the tenth session after s (close_jump): a split that
// Schwab had not yet applied to the closes before it would give such a
// jump, since its shares may be credited up to five sessions after it, and
// Schwab may apply it up to five sessions after the credit. The scan runs
// back from the last close, and stops at the first s whose tenth session
// had closed.
func (b *Benchmark) jumps() {
	c := b.closes
	var served []history.PriceBar
	for _, x := range b.prices.Bars {
		if c.served(x) {
			served = append(served, x)
		}
	}
	slices.SortFunc(served, func(x, y history.PriceBar) int { return cmp.Compare(x.Day, y.Day) })
	for i := len(served) - 1; i > 0; i-- {
		s, p := served[i], served[i-1]
		tenth, ok := session(s.Day, 2*splitSessions)
		if ok {
			if t, _, err := nyse.On(tenth); err == nil && !c.read.AnsweredAt.Before(t.Close) {
				return
			}
		}
		if math.IsInf(s.Close, 0) || math.IsInf(p.Close, 0) {
			continue
		}
		r := new(big.Rat).Quo(decimal(s.Close), decimal(p.Close))
		if r.Cmp(bandLow) > 0 && r.Cmp(bandHigh) < 0 {
			continue
		}
		f, _ := r.Float64()
		after := string(tenth)
		if !ok {
			after = fmt.Sprintf("the tenth session after %s", s.Day)
		}
		b.breaks = append(b.breaks, benchmarkBreak{first: s.Day, last: s.Day, reason: Reason{
			Code: "close_jump", IDs: []string{b.symbol}, Refs: []string{c.read.Ref},
			Text: fmt.Sprintf("%s's close of %s, %s, is %s times its close of %s, %s, as %s served them, a ratio of 0.8 or less, or 1.25 or more, as a split's would be "+
				"that Schwab had not yet applied to the closes before it: a split's shares may be credited up to five sessions after it, and "+
				"Schwab may apply it to past closes up to five sessions after the credit: schwabtx prices -symbols %s, run after the close of %s, "+
				"reads them again", b.symbol, s.Day, formatDollars(s.Close), formatFactor(f), p.Day, formatDollars(p.Close), c.read.Ref,
				commandSymbol(b.symbol), after),
		}})
	}
}

// decimal returns x, a close, as the decimal that Schwab served, the
// shortest that reads back as x, so that a ratio of two closes that is 0.8
// or 1.25 as served is that, whatever their binary values give.
func decimal(x float64) *big.Rat {
	r, _ := new(big.Rat).SetString(strconv.FormatFloat(x, 'g', -1, 64))
	return r
}

// Symbol returns the benchmark's symbol.
func (b *Benchmark) Symbol() string {
	return b.symbol
}

// Read returns the ref of its basis read, "" for none.
func (b *Benchmark) Read() string {
	if b.prices == nil {
		return ""
	}
	return b.prices.Basis.Ref
}

// Over returns what a return over (from, to] rests on: the closes of the
// two days' last sessions, and why it has none, the first of: the start's
// none, the end's, the earliest evidence of Q8 when the two sessions
// differ, and the earliest break between them. Of two days of one session
// no change of the closes spoils the ratio, which is 1.
func (b *Benchmark) Over(from, to nytime.Date) BenchmarkSpan {
	sp := BenchmarkSpan{Start: b.closeOn(from), End: b.closeOn(to)}
	sa, sb := sp.Start.Session, sp.End.Session
	switch {
	case sp.Start.None != nil:
		sp.Why = sp.Start.None
	case sp.End.None != nil:
		sp.Why = sp.End.None
	case b.q8 != nil && sa < sb:
		sp.Why = new(b.q8.reason)
	default:
		for _, k := range b.breaks {
			if k.spoils(sa, sb) {
				sp.Why = new(k.reason)
				break
			}
		}
	}
	return sp
}

// closeOn returns the close of the day d, of its last session, by the rule
// of a held ticker's close, or why it has none: the store knows the
// symbol as a mutual fund (fund_unverified); no session is on or before d
// (before_calendar); the store holds no read of it that served candles, or
// its basis read did not serve the session (no_price_read); or the read
// served no candle of the session, or none with a close above 0
// (no_candle). No other session's close stands for it.
func (b *Benchmark) closeOn(d nytime.Date) BenchmarkClose {
	c := BenchmarkClose{Day: d}
	s, ok := sessionOf(d)
	if ok {
		c.Session = s
	}
	switch {
	case b.fund != nil:
		c.None = new(*b.fund)
	case !ok:
		c.None = new(beforeCalendar)
	case b.closes == nil:
		c.None = new(noRead(b.symbol, b.prices))
	case !b.closes.within(s):
		c.None = new(b.closes.outside())
	default:
		o := b.closes.at(s)
		if o.price == nil {
			c.None = &o.reasons[0]
		} else {
			c.Price, c.Notes = o.price, o.notes
		}
	}
	return c
}
