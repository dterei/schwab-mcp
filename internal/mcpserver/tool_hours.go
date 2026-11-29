package mcpserver

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/dterei/schwab-mcp/internal/nyse"
	"github.com/dterei/schwab-mcp/internal/nytime"
	"github.com/dterei/schwab-mcp/internal/schwab"
)

// get_market_hours reads Schwab's hours of markets, one request for each
// date, since Schwab answers one date at a time: a page asks for each of
// its own dates in turn, and the next page asks from the date after its
// last, so each page is as of its own call. Each date shows the NYSE's
// session beside Schwab's hours, from the calendar of package nyse, and a
// warning names the dates where Schwab's equity session is not the
// NYSE's, as Schwab's calendar of the next year has been seen to lack the
// NYSE's holidays. Every argument is the server's own vocabulary or a
// date, and what the answer shows of Schwab's is its times, its codes when
// they are letters alone, and a product's name as free text.

// The bounds of get_market_hours.
const (
	// hoursSpanMax is the most dates one call asks for, from from to to.
	hoursSpanMax = 31
	// hoursPageMax and hoursPageDefault are the most dates of a page, and
	// the default: a date of equity and option is about 1,000 bytes, or
	// 1,300 with detail full, and costs a request of Schwab's.
	hoursPageMax     = 14
	hoursPageDefault = 7
	// hoursAheadYears is how far after today Schwab serves hours.
	hoursAheadYears = 1
)

// hoursMarkets are the markets that get_market_hours takes, in Schwab's
// spec's order, and hoursDefault those it asks for when none is given.
var (
	hoursMarkets = []string{"equity", "option", "bond", "future", "forex"}
	hoursDefault = []string{"equity", "option"}
)

// getMarketHoursDef is get_market_hours' definition.
var getMarketHoursDef = toolDef{
	name:  "get_market_hours",
	title: "Schwab market hours",
	description: "Schwab's trading hours by New York date: for each market and product (equity's EQ; option's EQO, stock " +
		"and ETF options, and IND, index options), whether it has a session that date, and its pre-market, regular and " +
		"post-market intervals; for today, which session is on now. Each date shows the NYSE calendar's session beside " +
		"Schwab's, and the warning calendar_differs names a date where they disagree. Dates from 7 days back to a year " +
		"ahead. detail full adds Schwab's product name and type. Paged: pass next_cursor back as cursor.",
	slot: true,
	args: map[string]argRule{
		"markets": {
			desc: "equity, option, bond, future or forex, each once; equity and option when left out. Forex has been " +
				"reported closed on every date, and no answer of bond or future on a weekday is known.",
			maxItems: new(len(hoursMarkets)), itemEnum: hoursMarkets,
		},
		"from": {desc: "The first New York date, YYYY-MM-DD, at most 7 days before today; today when left out."},
		"to": {desc: fmt.Sprintf("The last New York date, YYYY-MM-DD, included, at most a year after today and %d dates "+
			"after from; from when left out.", hoursSpanMax-1)},
		"detail": {desc: "compact (the default) or full, which adds each product's name and market type as Schwab sends " +
			"them, and its problems."},
		"limit": {
			desc: fmt.Sprintf("The most dates of a page, 1 to %d; %d when left out. Each date is a request of Schwab's. "+
				"A page also stops at about 20,000 bytes.", hoursPageMax, hoursPageDefault),
			min: new(1.0), max: new(float64(hoursPageMax)),
		},
	},
}

// getMarketHoursIn is get_market_hours' arguments.
type getMarketHoursIn struct {
	Markets []string `json:"markets,omitempty"`
	From    string   `json:"from,omitempty"`
	To      string   `json:"to,omitempty"`
	Detail  string   `json:"detail,omitempty"`
	Limit   int      `json:"limit,omitempty"`
	Cursor  string   `json:"cursor,omitempty"`
}

// getMarketHoursOut is get_market_hours' answer.
type getMarketHoursOut struct {
	envelope
	page
	cuts // a date's products, cut to fit the cap: a safety net only
	// Markets are the markets asked, after the default, each once, in the
	// order asked; From and To the dates, both included.
	Markets []Ident `json:"markets"`
	From    Date    `json:"from"`
	To      Date    `json:"to"`
	// Days are this page's dates, in order.
	Days []hoursDay `json:"days"`
}

// dropRaw holds no raw JSON: get_market_hours sends none.
func (o *getMarketHoursOut) dropRaw() bool { return false }

// lists returns each date's products.
func (o *getMarketHoursOut) lists() []cuttable {
	var ls []cuttable
	for i := range o.Days {
		d := &o.Days[i]
		ls = append(ls, cuttable{
			path: fmt.Sprintf("days.%d.products", i), value: d.Products,
			count: func() int { return len(d.Products) }, keep: func(n int) { d.Products = d.Products[:n] },
		})
	}
	return ls
}

// An hoursDay is one date's hours.
type hoursDay struct {
	Date Date `json:"date"`
	// NYSE is the NYSE calendar's regular session that date, to check
	// Schwab's equity hours against.
	NYSE *nyseDay `json:"nyse"`
	// Products are Schwab's records of the markets asked, market by market
	// in the order asked, and each market's products in Schwab's order.
	Products []hoursRow `json:"products"`
}

// nyseDay is the NYSE's regular session on a date.
type nyseDay struct {
	Open  bool     `json:"open"`  // whether the NYSE has a session that date
	Close *Instant `json:"close"` // 16:00, or 13:00 on an early close; null without a session
}

// An hoursRow is one product's hours on one date.
type hoursRow struct {
	Market Ident `json:"market"` // equity, option, bond, future or forex
	// Product is EQ, EQO (stock and ETF options) or IND (index options),
	// or the market's own name on a date without a session; null for a
	// code that is not letters alone.
	Product *Ident `json:"product"`
	// HasSession is whether the product has a session that date, all day
	// long, not whether it is open now; null when Schwab's could not be
	// read.
	HasSession *bool `json:"has_session"`
	// Now is, for today only, the session on at as_of: pre_market,
	// regular, post_market or closed, between sessions too, such as
	// options' 09:25 to 09:30; null on another date.
	Now *Ident `json:"now"`
	// The sessions' intervals, in New York time with their offset; [] for
	// none.
	PreMarket  []hoursInterval `json:"pre_market"`
	Regular    []hoursInterval `json:"regular"`
	PostMarket []hoursInterval `json:"post_market"`
	Detail     *hoursDetail    `json:"detail,omitempty"`
}

// An hoursInterval is one span of a session; an end that could not be
// read is null.
type hoursInterval struct {
	Start *Instant `json:"start"`
	End   *Instant `json:"end"`
}

// hoursDetail is what detail full adds to a product.
type hoursDetail struct {
	ProductName *FreeText `json:"product_name"` // Schwab's, such as "index option"
	MarketType  *Ident    `json:"market_type"`  // EQUITY, OPTION, ...
	Problems    []problem `json:"problems"`
}

// hoursArgs are get_market_hours' canonical arguments, whose digest a
// cursor holds.
type hoursArgs struct {
	Markets []string `json:"markets"`
	From    string   `json:"from"`
	To      string   `json:"to"`
	Detail  string   `json:"detail"`
}

// hoursKey is where a page of get_market_hours ended: the date the next
// page starts from.
type hoursKey struct {
	Date string `json:"d"`
}

// hoursArgsOf checks in, get_market_hours' arguments beyond the cursor,
// and applies their defaults: each market once, in the order asked, and
// dates within the window that Schwab serves, by the New York date of the
// call. Its errors never quote a value.
func (c *call) hoursArgsOf(in getMarketHoursIn) (hoursArgs, error) {
	a := hoursArgs{Detail: cmp.Or(in.Detail, "compact")}
	for _, m := range in.Markets {
		if !slices.Contains(a.Markets, m) {
			a.Markets = append(a.Markets, m)
		}
	}
	if len(a.Markets) == 0 {
		a.Markets = slices.Clone(hoursDefault)
	}
	today := nytime.DateOf(c.now)
	from := today
	if in.From != "" {
		if _, ok := dayOf(nytime.Date(in.From)); !ok {
			return a, c.failf(codeBadArgument, "from takes a New York date, YYYY-MM-DD.")
		}
		from = nytime.Date(in.From)
	}
	to := from
	if in.To != "" {
		if _, ok := dayOf(nytime.Date(in.To)); !ok {
			return a, c.failf(codeBadArgument, "to takes a New York date, YYYY-MM-DD.")
		}
		to = nytime.Date(in.To)
	}
	t, _ := dayOf(today)
	last := nytime.Date(t.AddDate(hoursAheadYears, 0, 0).Format(time.DateOnly))
	switch {
	case from < addDays(today, -schwab.MarketHoursPast):
		return a, c.failf(codeBadArgument, "from comes more than %d days before today, %s in New York; Schwab serves no "+
			"older hours.", schwab.MarketHoursPast, Ident(today))
	case from > last:
		return a, c.failf(codeBadArgument, "from comes after %s, a year after today; Schwab serves no later hours.", Ident(last))
	case to > last:
		return a, c.failf(codeBadArgument, "to comes after %s, a year after today; Schwab serves no later hours.", Ident(last))
	case to < from:
		return a, c.failf(codeBadArgument, "to comes before from; from takes the first date, to the last.")
	case daysFrom(from, to)+1 > hoursSpanMax:
		return a, c.failf(codeBadArgument, "from to to spans at most %d dates; ask for fewer.", hoursSpanMax)
	}
	a.From, a.To = string(from), string(to)
	return a, nil
}

// A fetchedDay is one date's answer of Schwab's, with its rows.
type fetchedDay struct {
	date nytime.Date
	hrs  schwab.MarketHoursAnswer
	row  hoursDay
	size int
}

// getMarketHours answers get_market_hours: one request of Schwab's for
// each date of the page, in order, as many as the page's limit and the
// call's time allow, until a date does not fit the page's bytes, which the
// next page asks for again, or until Schwab fails a date after the first,
// which the next page asks from.
func getMarketHours(ctx context.Context, c *call, in getMarketHoursIn) (getMarketHoursOut, error) {
	args, err := c.hoursArgsOf(in)
	if err != nil {
		return getMarketHoursOut{}, err
	}
	start, to := nytime.Date(args.From), nytime.Date(args.To)
	if in.Cursor != "" {
		var k hoursKey
		if err := c.readCursor(in.Cursor, args, &k); err != nil {
			return getMarketHoursOut{}, err
		}
		if d := nytime.Date(k.Date); d <= start || d > to {
			return getMarketHoursOut{}, c.badCursor()
		}
		start = nytime.Date(k.Date)
	}
	out := getMarketHoursOut{
		envelope: envelope{Source: sourceSchwab}, page: page{Complete: true},
		From: Date(args.From), To: Date(args.To), Days: []hoursDay{},
	}
	markets := make([]schwab.Market, len(args.Markets))
	for i, m := range args.Markets {
		out.Markets = append(out.Markets, Ident(m))
		markets[i] = schwab.Market(m)
	}
	full := args.Detail == "full"
	limit := cmp.Or(in.Limit, hoursPageDefault)
	var days []fetchedDay
	for d := start; d <= to && len(days) < limit; d = addDays(d, 1) {
		if len(days) > 0 && !c.roomForMore() {
			out.Complete = false
			c.warn("partial", "The call's time ran out before Schwab was asked for every date of the page; next_cursor "+
				"goes on from the first date not shown.")
			break
		}
		a, err := ask(ctx, c, func(cl *schwab.Client) (schwab.MarketHoursAnswer, error) {
			return cl.MarketHours(ctx, d, markets...)
		})
		if err != nil {
			// A date after the first that Schwab did not answer ends the
			// page, as the call's time does, so that the dates read are not
			// asked for again: the cursor goes on from it.
			if len(days) == 0 || ctx.Err() != nil {
				return getMarketHoursOut{}, hoursError(c, err)
			}
			out.Complete = false
			c.warn("partial", "This page ends before %s, which Schwab did not answer, and next_cursor goes on from it: %s",
				Ident(d), c.errText(c.s.toolError(c.tool, hoursError(c, err))))
			break
		}
		fd := fetchedDay{date: d, hrs: a, row: c.hoursDayOf(d, a, args.Markets, full)}
		b, err := encode(fd.row)
		if err != nil {
			return getMarketHoursOut{}, err
		}
		fd.size = len(b)
		days = append(days, fd)
		// Each date costs a request, so the page stops asking once a date
		// would not fit its bytes: as the dates before it fit with their
		// own warnings, at most one date asked is not shown.
		fit, err := c.hoursFit(out, days, args.Markets)
		if err != nil {
			return getMarketHoursOut{}, err
		}
		if fit < len(days) {
			break
		}
	}
	n, err := c.hoursFit(out, days, args.Markets)
	if err != nil {
		return getMarketHoursOut{}, err
	}
	c.warnHours(days[:n], args.Markets)
	for _, d := range days[:n] {
		out.Days = append(out.Days, d.row)
	}
	if n > 0 {
		if next := addDays(days[n-1].date, 1); next <= to {
			if out.NextCursor, err = c.newCursor(args, hoursKey{Date: string(next)}); err != nil {
				return getMarketHoursOut{}, err
			}
		}
	}
	return out, nil
}

// hoursFit returns how many of days, in order, fit a page's bytes beside
// out's envelope: the most n whose first n dates fit with the warnings of
// those n alone, since the warnings name only the page's dates, and a
// date's, such as calendar_differs, can take the room of the date before
// it. The warnings are taken back, so the caller adds those of the dates
// it holds.
func (c *call) hoursFit(out getMarketHoursOut, days []fetchedDay, markets []string) (int, error) {
	base := len(c.warnings)
	defer func() { c.warnings = c.warnings[:base] }()
	sizes := make([]int, len(days))
	for i, d := range days {
		sizes[i] = d.size
	}
	for n := len(days); n > 1; n-- {
		c.warnings = c.warnings[:base]
		c.warnHours(days[:n], markets)
		out.AsOf, out.Warnings = instantOf(c.now), slices.Clone(c.warnings)
		fixed, err := encode(out)
		if err != nil {
			return 0, err
		}
		if c.pageRows(len(fixed), sizes[:n], n) == n {
			return n, nil
		}
	}
	return min(len(days), 1), nil
}

// hoursError returns err, the failure of a request of market hours, as
// the tool's error: market_data_not_enabled as marketError says, and
// Schwab's 400, which it gives a date outside the window it serves by its
// own date, as bad_argument with Schwab's detail.
func hoursError(c *call, err error) error {
	err = marketError(c, err)
	for e := err; e != nil; e = errors.Unwrap(e) {
		se, ok := e.(*schwab.Error) //nolint:errorlint // single wraps only, as marketError
		if !ok {
			continue
		}
		if se.Status != http.StatusBadRequest {
			return err
		}
		return &toolErr{
			code: codeBadArgument, detail: c.s.mask.schwabDetail(se),
			msg: c.mask.compose("Schwab refused the date: it serves hours from %d days before its own date to a year after "+
				"it, and its date need not be New York's near midnight.", schwab.MarketHoursPast),
		}
	}
	return err
}

// hoursDayOf returns a, Schwab's answer for d, as a date of the answer:
// the records of markets, in the order asked, each market's in Schwab's
// order, beside the NYSE's session.
func (c *call) hoursDayOf(d nytime.Date, a schwab.MarketHoursAnswer, markets []string, full bool) hoursDay {
	day := hoursDay{Date: Date(d), Products: []hoursRow{}}
	if sn, open, err := nyse.On(d); err == nil {
		day.NYSE = &nyseDay{Open: open}
		if open {
			day.NYSE.Close = new(instantOf(sn.Close))
		}
	}
	today := d == nytime.DateOf(c.now)
	for _, m := range markets {
		for _, h := range a.Of(schwab.Market(m)) {
			day.Products = append(day.Products, c.hoursRowOf(h, m, today, full))
		}
	}
	return day
}

// schwabCode is one of Schwab's codes that a row may show as sent:
// letters and underscores, such as EQO or equity, which cannot hold an
// account number.
var schwabCode = regexp.MustCompile(`^[A-Za-z][A-Za-z_]{0,30}$`)

// codeOf returns s as an Ident when it is one of Schwab's codes, or nil.
func codeOf(s string) *Ident {
	if !schwabCode.MatchString(s) {
		return nil
	}
	return new(Ident(s))
}

// hoursRowOf returns h, a record of market's hours, as a row; today says
// whether its date is the call's, whose session now names.
func (c *call) hoursRowOf(h schwab.MarketHours, market string, today, full bool) hoursRow {
	r := hoursRow{
		Market: Ident(market), Product: codeOf(cmp.Or(h.Product, h.Key)),
		PreMarket: []hoursInterval{}, Regular: []hoursInterval{}, PostMarket: []hoursInterval{},
	}
	if !problemAt(h.Problems, "isOpen") {
		r.HasSession = new(h.IsOpen)
	}
	if s := h.SessionHours; s != nil {
		r.PreMarket, r.Regular, r.PostMarket = intervalsOf(s.PreMarket), intervalsOf(s.RegularMarket), intervalsOf(s.PostMarket)
	}
	if today && r.HasSession != nil {
		r.Now = new(Ident(sessionAt(h, c.now)))
	}
	if full {
		r.Detail = &hoursDetail{ProductName: c.freeText(h.ProductName), MarketType: codeOf(h.MarketType), Problems: []problem{}}
		for _, p := range h.Problems {
			r.Detail.Problems = append(r.Detail.Problems, problem{Path: Ident(p.Path), What: c.mask.free(p.What)})
		}
	}
	return r
}

// problemAt reports whether ps holds a problem at path, or of the whole
// record.
func problemAt(ps []schwab.Problem, path string) bool {
	return slices.ContainsFunc(ps, func(p schwab.Problem) bool { return p.Path == path || p.Path == "" })
}

// intervalsOf returns ivs as the answer's intervals, [] for none.
func intervalsOf(ivs []schwab.Interval) []hoursInterval {
	out := []hoursInterval{}
	for _, iv := range ivs {
		out = append(out, hoursInterval{Start: instantPtr(iv.Start), End: instantPtr(iv.End)})
	}
	return out
}

// The sessions that now names.
const (
	sessionPre     = "pre_market"
	sessionRegular = "regular"
	sessionPost    = "post_market"
	sessionClosed  = "closed"
)

// sessionAt returns the session of h that holds t, from its start up to
// its end, or closed.
func sessionAt(h schwab.MarketHours, t time.Time) string {
	s := h.SessionHours
	if !h.IsOpen || s == nil {
		return sessionClosed
	}
	for _, session := range []struct {
		name string
		ivs  []schwab.Interval
	}{{sessionPre, s.PreMarket}, {sessionRegular, s.RegularMarket}, {sessionPost, s.PostMarket}} {
		for _, iv := range session.ivs {
			if !iv.Start.IsZero() && !iv.End.IsZero() && !t.Before(iv.Start) && t.Before(iv.End) {
				return session.name
			}
		}
	}
	return sessionClosed
}

// warnHours adds the warnings of days, a page's dates of markets asked:
// the markets that Schwab sent no hours of, the dates where Schwab's
// stock session is not the NYSE's, and the problems of the records and of
// the answers.
func (c *call) warnHours(days []fetchedDay, markets []string) {
	var missing, differs []FreeText
	var problems [][]schwab.Problem
	for _, d := range days {
		var absent []Ident
		for _, m := range markets {
			if len(d.hrs.Of(schwab.Market(m))) == 0 {
				absent = append(absent, Ident(m))
			}
		}
		if len(absent) > 0 {
			missing = append(missing, c.mask.compose("%s on %s", c.mask.join(identTexts(c, absent), " and "), Ident(d.date)))
		}
		if calendarDiffers(d.date, d.hrs) {
			differs = append(differs, c.mask.compose("%s", Ident(d.date)))
		}
		if len(d.hrs.Problems) > 0 {
			problems = append(problems, hoursProblems(d.hrs.Problems))
		}
		for _, h := range d.hrs.Hours {
			if len(h.Problems) > 0 {
				problems = append(problems, h.Problems)
			}
		}
	}
	if len(missing) > 0 {
		c.warn("not_answered", "Schwab sent no hours of %s.", c.mask.join(missing, "; "))
	}
	if len(differs) > 0 {
		c.warn("calendar_differs", "Schwab's stock session is not the NYSE calendar's on %s: Schwab's calendar of the next "+
			"year has been seen without the NYSE's holidays, open with a full session on each; nyse shows the NYSE's.",
			c.mask.join(differs, ", "))
	}
	c.warnProblems(plural(len(problems), "record")+" of hours", problems, "a time or flag that could not be read is null")
}

// hoursProblems returns ps, the problems of an answer of hours, whose
// paths are Schwab's keys of markets and products, with each key that is
// not one of Schwab's codes, and so could hold an account number, written
// as a question mark.
func hoursProblems(ps []schwab.Problem) []schwab.Problem {
	out := slices.Clone(ps)
	for i, p := range out {
		keys := strings.Split(p.Path, ".")
		for j, k := range keys {
			if codeOf(k) == nil {
				keys[j] = "?"
			}
		}
		out[i].Path = strings.Join(keys, ".")
	}
	return out
}

// calendarDiffers reports whether a's stock sessions on d, equity's EQ
// and option's EQO, or a market of them closed, are not the NYSE's: a
// session where the NYSE has none, none where it has one, or a regular
// session that does not open at its open and close at its close. A record
// whose flag or session could not be read is passed over.
func calendarDiffers(d nytime.Date, a schwab.MarketHoursAnswer) bool {
	sn, open, err := nyse.On(d)
	if err != nil {
		return false
	}
	for _, h := range a.Hours {
		stock := h.Market == schwab.MarketEquity && h.Product == "EQ" || h.Market == schwab.MarketOption && h.Product == "EQO"
		closed := (h.Market == schwab.MarketEquity || h.Market == schwab.MarketOption) && !h.IsOpen
		if !stock && !closed || problemAt(h.Problems, "isOpen") {
			continue
		}
		if h.IsOpen != open {
			return true
		}
		if !h.IsOpen || h.SessionHours == nil || len(h.SessionHours.RegularMarket) != 1 {
			continue
		}
		reg := h.SessionHours.RegularMarket[0]
		if !reg.Start.IsZero() && !reg.End.IsZero() && (!reg.Start.Equal(sn.Open) || !reg.End.Equal(sn.Close)) {
			return true
		}
	}
	return false
}
