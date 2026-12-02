package mcpserver

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/lookup"
	"github.com/dterei/schwab-mcp/internal/nytime"
	"github.com/dterei/schwab-mcp/internal/schwab"
	"github.com/dterei/schwab-mcp/internal/valuation"
)

// get_value_history (design 11.2 of the valuation series) values each
// calendar day of the accounts from the local history alone: one read of
// the store (history.Reader.ValuationInput) and valuation.Compute, as
// schwabtx values works it out, so that both give the same values, marks
// and summary of the same store. It never asks Schwab, for prices neither:
// a close that the store does not keep is no evidence of it, two calls
// would differ from each other and from schwabtx values, and a call has 45
// seconds; when closes are missing, the warning prices_missing names
// schwabtx prices. Each page reads the store and works the series out
// again, and holds the rows that fit; the summary and the gaps, which are
// of every day, come on the first page.

// registerValues registers get_value_history.
func (s *Server) registerValues() {
	addTool(s, getValueHistoryDef, getValueHistory)
}

// maxValueDays is the most days that one call values: twenty years, which
// a store of a few accounts values in well under a call's budget (30
// accounts, each from its own snapshot, in under half a second).
const maxValueDays = 7320

// fullRowBytes is less than any row of detail full takes: its day, its
// total, and an account's value, mark and detail, which hold its keys
// even when they are null and empty.
const fullRowBytes = 200

// getValueHistoryDef is get_value_history's definition. Its description is
// the design's, word for word.
var getValueHistoryDef = toolDef{
	name:  "get_value_history",
	title: "Schwab value history",
	description: "Daily value of each account and in total from the local history, at each day's closing prices: each " +
		"day marked exact (a Schwab snapshot stands for it), rebuilt (from a snapshot through the transactions between, " +
		"checked against the next snapshot where there is one) or missing, with why and how to fill it in gaps. summary " +
		"gives each account's value at both ends, the deposits and withdrawals between and the gain. Prices come from the " +
		"store; schwabtx prices fetches them.",
	slot: true,
	args: map[string]argRule{
		"accounts": {
			desc: "Only these accounts of the local history, each by its store ref (A1), the last 3 or more digits of its " +
				"number (135 or ...135), its nickname, or its account_hash as the local history last saw it; every account " +
				"when left out. The total is theirs.",
			maxItems: new(50), itemMaxLen: new(100),
		},
		"from": {desc: "The first New York date, YYYY-MM-DD; 365 days before to when left out. One call values at most " +
			"7320 days."},
		"to": {desc: "The last New York date, YYYY-MM-DD, included; the last day that has ended when left out, or when " +
			"later: today once its session has closed, or when it has none, else yesterday."},
		"every": {
			desc: "The rows: day, week (each Sunday) or month (each month's last day), with from and to rows too; when left " +
				"out, day for up to 62 days, else month.",
			enum: []string{"day", "week", "month"},
		},
		"detail": {desc: "compact (the default) or full, which adds each account's cash, its known part, the snapshot and " +
			"path its holdings come from, its notes, Schwab's own figures beside the day, and its holdings, each with its " +
			"price and value."},
	},
}

// getValueHistoryIn is get_value_history's arguments.
type getValueHistoryIn struct {
	Accounts []string `json:"accounts,omitempty"`
	From     string   `json:"from,omitempty"`
	To       string   `json:"to,omitempty"`
	Every    string   `json:"every,omitempty"`
	Detail   string   `json:"detail,omitempty"`
	Cursor   string   `json:"cursor,omitempty"`
}

// getValueHistoryOut is get_value_history's answer.
type getValueHistoryOut struct {
	envelope
	page
	cuts        // the gaps, the summary's accounts and refusals, and with detail full a day's holdings
	Rules int   `json:"rules"` // the version of valuation's rules that worked it out
	From  Date  `json:"from"`  // the days asked, after the defaults
	To    Date  `json:"to"`
	Every Ident `json:"every"` // day, week or month, after the default
	// Accounts are the accounts valued, the store's, by store ref, with how
	// many of the days from from to to are of each mark.
	Accounts []valueAccount `json:"accounts"`
	Rows     []valueRow     `json:"rows"` // this page's, oldest first
	// Summary and Gaps are of every day from from to to, on the first page
	// only; null on the others, and Summary on the first too when there is
	// no account.
	Summary *valueSummary `json:"summary"`
	Gaps    []valueGap    `json:"gaps"`
}

// dropRaw holds no raw JSON: get_value_history sends none.
func (o *getValueHistoryOut) dropRaw() bool { return false }

// lists returns the lists that may be cut: the gaps, each gap's runs and
// refs, the summary's accounts, each refusal and note list and each
// refusal's refs, and each day's holdings, which detail full adds. The rows
// and the accounts are never cut.
func (o *getValueHistoryOut) lists() []cuttable {
	var ls []cuttable
	ls = append(ls, cuttable{
		path: "gaps", value: o.Gaps, count: func() int { return len(o.Gaps) },
		keep: func(n int) { o.Gaps = o.Gaps[:n] },
	})
	for i := range o.Gaps {
		g := &o.Gaps[i]
		ls = append(ls,
			cuttable{
				path: fmt.Sprintf("gaps.%d.runs", i), value: g.Runs, count: func() int { return len(g.Runs) },
				keep: func(n int) { g.Runs = g.Runs[:n] },
			},
			cuttable{
				path: fmt.Sprintf("gaps.%d.refs", i), value: g.Refs, count: func() int { return len(g.Refs) },
				keep: func(n int) { g.Refs = g.Refs[:n] },
			})
	}
	if s := o.Summary; s != nil {
		ls = append(ls, cuttable{
			path: "summary.accounts", value: s.Accounts, count: func() int { return len(s.Accounts) },
			keep: func(n int) { s.Accounts = s.Accounts[:n] },
		})
		ls = append(ls, s.Total.lists("summary.total")...)
		for i := range s.Accounts {
			ls = append(ls, s.Accounts[i].lists(fmt.Sprintf("summary.accounts.%d", i))...)
		}
	}
	for i := range o.Rows {
		for j := range o.Rows[i].Accounts {
			d := o.Rows[i].Accounts[j].Detail
			if d == nil {
				continue
			}
			ls = append(ls, cuttable{
				path: fmt.Sprintf("rows.%d.accounts.%d.detail.holdings", i, j), value: d.Holdings,
				count: func() int { return len(d.Holdings) }, keep: func(n int) { d.Holdings = d.Holdings[:n] },
			})
		}
	}
	return ls
}

// cutHint says how to see what was cut.
func (o *getValueHistoryOut) cutHint() string {
	return "Fewer accounts, or fewer days, shows more of each; the user's schwabtx values -gaps lists every gap."
}

// A valueAccount is an account that the answer values.
type valueAccount struct {
	Account  MaskedNumber `json:"account"`   // "...135"
	StoreRef Ident        `json:"store_ref"` // "A1", which accounts takes
	Nickname *FreeText    `json:"nickname"`  // as the local history keeps it
	Days     markCounts   `json:"days"`      // of every day from from to to
}

// markCounts count days by their mark.
type markCounts struct {
	Exact   int `json:"exact"`
	Rebuilt int `json:"rebuilt"`
	Missing int `json:"missing"`
}

// A valueRow is one day: the total's value and each account's.
type valueRow struct {
	Day      Date        `json:"day"`
	Total    valueTotal  `json:"total"`
	Accounts []valueCell `json:"accounts"` // in the order of accounts
}

// valueTotal is the total of a day.
type valueTotal struct {
	Value lookup.Money `json:"value"` // null on a missing day, never 0
	Mark  Ident        `json:"mark"`  // exact, rebuilt or missing
	// Known is, on a missing day, the sum of each account's value or known
	// part, when each has one: shown, and never a value; null otherwise.
	Known lookup.Money `json:"known"`
	// Reasons are why it is missing, by code: account_missing, which
	// MissingAccounts names, no_account or unpriced; [] when it is not.
	Reasons         []Ident        `json:"reasons"`
	MissingAccounts []MaskedNumber `json:"missing_accounts"`
}

// valueCell is one account's value of a day.
type valueCell struct {
	Account MaskedNumber `json:"account"`
	Value   lookup.Money `json:"value"` // null on a missing day, never 0
	Mark    Ident        `json:"mark"`
	Reasons []Ident      `json:"reasons"` // why it is missing, by code; gaps says more of each
	Detail  *valueDetail `json:"detail,omitempty"`
}

// valueDetail is what detail full adds to an account's day.
type valueDetail struct {
	Cash lookup.Money `json:"cash"` // at the end of the day; null when not known
	// Known is, on a missing day whose cash is known, the cash and every
	// holding priced: shown, and never a value.
	Known lookup.Money `json:"known"`
	// Anchor is the snapshot that the holdings come from, S and its number,
	// and Path how: at (a snapshot that stands for the day), back (from a
	// later one) or forward (from an earlier one); or start, before the
	// day the user's decision says the account started, or end, from the
	// day it ended. Null for a day that no path reaches.
	Anchor *Ident `json:"anchor"`
	Path   *Ident `json:"path"`
	// Notes say what an exact or rebuilt day rests on, by code, such as
	// unconfirmed, one_sided or close_provisional.
	Notes []Ident `json:"notes"`
	// Schwab is Schwab's own figure beside a day that is a snapshot's own;
	// null on any other day.
	Schwab *valueSchwab `json:"schwab"`
	// Holdings are what was held at the end of the day.
	Holdings []valueHolding `json:"holdings"`
}

// valueSchwab is Schwab's own figure beside a day: the snapshot's
// liquidation value, and, on an exact day, the difference between the
// day's value and it, and what that is made of.
type valueSchwab struct {
	Snapshot    Ident        `json:"snapshot"`
	FetchedAt   Instant      `json:"fetched_at"`
	Liquidation lookup.Money `json:"liquidation"`
	// Difference is the day's value less Liquidation; null unless the day
	// is exact. Prices is its part of the day's closes against Schwab's
	// marks, and of the snapshot's cash, and Window its part of the rows
	// that the day holds and the snapshot does not, or the other way, those
	// of WindowRefs; they sum to it.
	Difference lookup.Money `json:"difference"`
	Prices     lookup.Money `json:"prices"`
	Window     lookup.Money `json:"window"`
	WindowRefs []Ident      `json:"window_refs"`
}

// valueHolding is what was held of one instrument at the end of a day.
type valueHolding struct {
	Instrument Ident      `json:"instrument"` // a symbol, an option's OCC symbol, or a CUSIP
	Kind       Ident      `json:"kind"`       // stock, option, future, future_option, bond, cusip or unknown
	Quantity   lookup.Qty `json:"quantity"`   // as held, negative when short
	// Basis is the ratio of the splits between the day and the prices'
	// read, by which the quantity is multiplied at Price, such as 2/1;
	// null when there are none.
	Basis *Ident       `json:"basis"`
	Price lookup.Price `json:"price"` // per share, or per contract of a mark; null when not priced
	// Source is close (the session's close), mark (a snapshot's market
	// value over the quantity) or unit (1 of a money market fund, or 0 by
	// the user's decision that it was worthless), of Session, from
	// PriceFrom: a read of prices, P and its number, a snapshot, S and its
	// number, or the decision, K and its key.
	Source      *Ident       `json:"source"`
	Session     *Date        `json:"session"`
	PriceFrom   *Ident       `json:"price_from"`
	Value       lookup.Money `json:"value"`        // null when not priced
	SchwabValue lookup.Money `json:"schwab_value"` // the snapshot's market value, on a day that is its own
}

// valueSummary is what Series.Returns gives of each account and of the
// total, over every day from from to to.
type valueSummary struct {
	Accounts []accountReturn `json:"accounts"`
	Total    valueReturn     `json:"total"`
}

// accountReturn is the summary of one account.
type accountReturn struct {
	Account MaskedNumber `json:"account"`
	valueReturn
}

// valueReturn is the summary of an account or of the total: the value at
// either end, what flowed in and out between them, and the gain, or why a
// return over the days would be refused.
type valueReturn struct {
	Start valueEnd `json:"start"`
	End   valueEnd `json:"end"`
	// Inflow and Outflow are what the flows after the first day and to the
	// last moved in and out, each a sum at least 0, of those whose value is
	// known; UnknownFlows counts the others, each refused flow_unvalued.
	Inflow       lookup.Money `json:"inflow"`
	Outflow      lookup.Money `json:"outflow"`
	UnknownFlows int          `json:"unknown_flows"`
	// Gain is End's value less Start's, less what flowed in net of what
	// flowed out; null whenever a return over the days would be refused,
	// and Refused says why.
	Gain    lookup.Money   `json:"gain"`
	Refused []valueRefusal `json:"refused"`
	Notes   []valueNote    `json:"notes"` // what the summary rests on, which refuses nothing
}

// lists returns the lists of r, at path, that may be cut.
func (r *valueReturn) lists(path string) []cuttable {
	ls := []cuttable{
		{
			path: path + ".refused", value: r.Refused, count: func() int { return len(r.Refused) },
			keep: func(n int) { r.Refused = r.Refused[:n] },
		},
		{
			path: path + ".notes", value: r.Notes, count: func() int { return len(r.Notes) },
			keep: func(n int) { r.Notes = r.Notes[:n] },
		},
	}
	for i := range r.Refused {
		x := &r.Refused[i]
		ls = append(ls, cuttable{
			path: fmt.Sprintf("%s.refused.%d.refs", path, i), value: x.Refs,
			count: func() int { return len(x.Refs) }, keep: func(n int) { x.Refs = x.Refs[:n] },
		})
	}
	return ls
}

// valueEnd is a summary's first or last day.
type valueEnd struct {
	Day   Date         `json:"day"`
	Value lookup.Money `json:"value"`
	Mark  Ident        `json:"mark"`
}

// valueRefusal is why a return over the days would be refused, and what
// settles it.
type valueRefusal struct {
	// Code is period_end_missing, flows_unknown, values_unexplained,
	// flows_unclassified or flow_unvalued.
	Code        Ident    `json:"code"`
	Instruments []Ident  `json:"instruments"`
	Refs        []Ident  `json:"refs"` // the rows, the snapshots of a stretch, or the accounts, A and their ids
	Text        FreeText `json:"text"`
	// Fix is the user's command that settles it, or "none:" or "none yet:"
	// and why.
	Fix FreeText `json:"fix"`
}

// valueNote is something a summary rests on that refuses nothing: flows of
// shares valued at the series' prices (flow_valued), days whose flows only
// transactions -json files give (history_not_established), or flows of a
// sign their category does not have (unexpected_sign) or journals without
// their other side (unpaired_journal).
type valueNote struct {
	Code        Ident    `json:"code"`
	Instruments []Ident  `json:"instruments"`
	Refs        []Ident  `json:"refs"`
	Text        FreeText `json:"text"`
}

// valueGap is one cause of an account's missing days, with the days it
// makes missing and what fills them.
type valueGap struct {
	Code        Ident        `json:"code"`
	Account     MaskedNumber `json:"account"`
	Instruments []Ident      `json:"instruments"`
	Runs        []span       `json:"runs"` // the runs of days it makes missing, in order
	Days        int          `json:"days"` // how many days the runs hold
	Refs        []Ident      `json:"refs"` // the rows, snapshots and reads that its days' reasons name
	Text        FreeText     `json:"text"`
	// Fix is the user's command that fills them, or "none:" or "none yet:"
	// and why.
	Fix FreeText `json:"fix"`
}

// valueArgs are get_value_history's canonical arguments, whose digest a
// cursor holds: the accounts by their store refs, never their numbers,
// and from, to and every as asked, "" when left out, since the defaults of
// from and to move with the clock; the key holds the days that the first
// page took.
type valueArgs struct {
	Accounts []string `json:"accounts"`
	From     string   `json:"from"`
	To       string   `json:"to"`
	Every    string   `json:"every"`
	Detail   string   `json:"detail"`
}

// valueKey is where a page of get_value_history ended: the last row's day,
// and the first and last days of the series as the first page took them.
type valueKey struct {
	Day  nytime.Date `json:"d"`
	From nytime.Date `json:"f"`
	To   nytime.Date `json:"t"`
}

// fits reports whether k is a key that a page of the call could have
// written: its days are dates, from to at most maxValueDays later; to is
// no later than q's, the last day that has ended now, or to when that is
// earlier; from is the call's, or 365 days before to when the call gave
// none; and the last row's day is from or later and before to.
func (k valueKey) fits(q valueQuery, in getValueHistoryIn) bool {
	_, fromOK := dayOf(k.From)
	_, toOK := dayOf(k.To)
	switch {
	case !fromOK || !toOK || k.From > k.To || daysFrom(k.From, k.To)+1 > maxValueDays || k.To > q.to:
		return false
	case in.From != "" && k.From != nytime.Date(in.From), in.From == "" && k.From != addDays(k.To, -365):
		return false
	}
	return k.From <= k.Day && k.Day < k.To
}

// A valueQuery is get_value_history's arguments, checked, with the
// defaults applied.
type valueQuery struct {
	// accounts are the store's accounts, by id, and picked those asked,
	// all of them when none was.
	accounts, picked []dirAccount
	from, to         nytime.Date
	// every is as asked, "" when left out until getValueHistory knows the
	// days, the cursor's on a later page.
	every string
	full  bool
	args  valueArgs
}

// valueQueryOf checks in, get_value_history's arguments beyond the cursor,
// applies their defaults, and picks the accounts of the store. The days of
// a later page are its cursor's, which getValueHistory checks, so that a
// day that ends between pages changes none of them. Its errors never quote
// a value but as an account argument is shown.
func (c *call) valueQueryOf(ctx context.Context, in getValueHistoryIn) (valueQuery, error) {
	q := valueQuery{full: in.Detail == "full", every: in.Every}
	q.args = valueArgs{Accounts: []string{}, From: in.From, To: in.To, Every: in.Every, Detail: "compact"}
	if q.full {
		q.args.Detail = "full"
	}
	last := valuation.LastEnded(c.now)
	q.to = last
	if in.To != "" {
		if _, ok := dayOf(nytime.Date(in.To)); !ok {
			return q, c.failf(codeBadArgument, "to takes a New York date, YYYY-MM-DD.")
		}
		q.to = min(nytime.Date(in.To), last)
	}
	q.from = addDays(q.to, -365)
	if in.From != "" {
		if _, ok := dayOf(nytime.Date(in.From)); !ok {
			return q, c.failf(codeBadArgument, "from takes a New York date, YYYY-MM-DD.")
		}
		q.from = nytime.Date(in.From)
	}
	switch {
	case in.Cursor != "":
	case q.from > q.to:
		return q, c.failf(codeBadArgument, "from comes after to, or after %s, the last day that has ended, when to is "+
			"later or left out; from takes the first day asked, to the last.", Date(last))
	case daysFrom(q.from, q.to)+1 > maxValueDays:
		return q, c.failf(codeBadArgument, "from: one call values at most %d days; ask for fewer.", maxValueDays)
	}
	numbered, views, err := c.store.accounts(ctx)
	if err != nil {
		return q, c.storeError(err)
	}
	viewOf := map[int64]history.ReaderAccount{}
	for _, v := range views {
		viewOf[v.ID] = v
	}
	for _, n := range numbered {
		v := viewOf[n.ID]
		q.accounts = append(q.accounts, dirAccount{
			number: n.Number, hash: schwab.AccountHash(v.Hash), nickname: v.Nickname, storeNickname: true,
			storeID: n.ID, storeRef: v.Ref, kind: v.Kind, storeType: v.Type, notSharedSince: v.NotSharedSince,
		})
	}
	byID := func(x, y dirAccount) int { return cmp.Compare(x.storeID, y.storeID) }
	slices.SortFunc(q.accounts, byID)
	if len(in.Accounts) == 0 {
		q.picked = q.accounts
	}
	for _, arg := range in.Accounts {
		got, err := c.valueAccountOf(q.accounts, arg)
		if err != nil {
			return q, err
		}
		if !slices.ContainsFunc(q.picked, func(a dirAccount) bool { return a.storeID == got.storeID }) {
			q.picked = append(q.picked, got)
		}
	}
	slices.SortFunc(q.picked, byID)
	if len(in.Accounts) > 0 {
		for _, a := range q.picked {
			q.args.Accounts = append(q.args.Accounts, a.storeRef)
		}
	}
	return q, nil
}

// valueAccountOf returns the account of the store, of accounts, that arg
// names, or an error that lists them by their store refs: an account is
// never guessed.
func (c *call) valueAccountOf(accounts []dirAccount, arg string) (dirAccount, error) {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		return dirAccount{}, c.failf(codeBadArgument, "accounts takes accounts, none of them empty.")
	}
	got, err := matches(c, accounts, arg)
	if err != nil {
		return dirAccount{}, err
	}
	switch len(got) {
	case 1:
		return got[0], nil
	case 0:
		if len(accounts) == 0 {
			return dirAccount{}, c.failf(codeAccountNotFound, `No account matches "%s": the local history holds none yet; `+
				"`schwabtx import` adds the accounts of a snapshot or an export.", c.shown(arg))
		}
		var known []FreeText
		for _, a := range accounts {
			r := c.ref(a)
			name := c.mask.compose("")
			if r.Nickname != nil {
				name = c.mask.compose(` "%s"`, *r.Nickname)
			}
			known = append(known, c.mask.compose("%s%s (store_ref %s)", r.Account, name, Ident(a.storeRef)))
		}
		return dirAccount{}, c.failf(codeAccountNotFound, `No account of the local history matches "%s". It holds %s. Pass `+
			"one of those.", c.shown(arg), c.mask.join(known, ", "))
	}
	return dirAccount{}, c.ambiguous(arg, got, "pass the store_ref or more of the last digits instead")
}

// getValueHistory answers get_value_history: the series of the accounts,
// worked out from one read of the store, and a page of its rows.
func getValueHistory(ctx context.Context, c *call, in getValueHistoryIn) (getValueHistoryOut, error) {
	q, err := c.valueQueryOf(ctx, in)
	if err != nil {
		return getValueHistoryOut{}, err
	}
	var after *nytime.Date
	if in.Cursor != "" {
		var key valueKey
		if err := c.readCursor(in.Cursor, q.args, &key); err != nil {
			return getValueHistoryOut{}, err
		}
		if !key.fits(q, in) {
			return getValueHistoryOut{}, c.badCursor()
		}
		q.from, q.to, after = key.From, key.To, &key.Day
	}
	if q.every == "" {
		q.every = "month"
		if daysFrom(q.from, q.to)+1 <= valuation.DayRows {
			q.every = "day"
		}
	}
	days := valuation.RowDays(q.from, q.to, q.every)
	start := 0
	if after != nil {
		start = slices.Index(days, *after) + 1
		if start == 0 {
			return getValueHistoryOut{}, c.badCursor()
		}
	}
	out := getValueHistoryOut{
		envelope: envelope{Source: sourceStore}, page: page{Complete: true}, Rules: valuation.Version,
		From: Date(q.from), To: Date(q.to), Every: Ident(q.every), Accounts: []valueAccount{}, Rows: []valueRow{},
	}
	if start == 0 {
		out.Gaps = []valueGap{}
	}
	if len(q.picked) == 0 {
		// The store holds no account: nothing to value, and no total.
		if err := c.store.read(ctx, func(r *history.Reader) error {
			if r.NewerRules() {
				c.warn("store_newer_rules", "A newer schwabtx derived the local history; ask the user to update schwab-mcp to the same version.")
			}
			return nil
		}); err != nil {
			return getValueHistoryOut{}, c.storeError(err)
		}
		c.warn("values_missing", "The local history holds no account yet, so there is nothing to value; `schwabtx import` "+
			"adds the accounts of a snapshot or an export.")
		return out, nil
	}
	// shown are the days that the page may show. With detail full, a row
	// takes more than fullRowBytes, so a page shows fewer than PageBytes /
	// fullRowBytes rows, and the series keeps the holdings of those alone.
	shown := days[start:]
	if q.full {
		shown = shown[:min(len(shown), c.s.o.PageBytes/fullRowBytes+1)]
	}
	s, err := c.valueSeries(ctx, q, shown)
	if err != nil {
		return getValueHistoryOut{}, err
	}
	names := map[int64]MaskedNumber{}
	byRef := map[string]MaskedNumber{}
	for _, a := range q.picked {
		names[a.storeID] = c.mask.masked(a.number)
		byRef[a.storeRef] = names[a.storeID]
	}
	for _, as := range s.Accounts {
		if _, ok := names[as.AccountID]; !ok {
			return getValueHistoryOut{}, fmt.Errorf("the series values the account A%d, which the store did not list", as.AccountID)
		}
	}
	for _, a := range q.picked {
		k := slices.IndexFunc(s.Accounts, func(as valuation.AccountSeries) bool { return as.AccountID == a.storeID })
		if k < 0 {
			return getValueHistoryOut{}, fmt.Errorf("the series does not value the account %s", a.storeRef)
		}
		r := c.ref(a)
		out.Accounts = append(out.Accounts, valueAccount{
			Account: r.Account, StoreRef: Ident(a.storeRef), Nickname: r.Nickname,
			Days: countMarks(s.Accounts[k].Days),
		})
	}
	c.warnValues(s, names)
	if start == 0 {
		out.Summary = c.valueSummaryOf(s, names)
		for _, is := range s.Issues {
			out.Gaps = append(out.Gaps, valueGap{
				Code: Ident(is.Code), Account: names[is.AccountID], Instruments: identList(is.IDs), Runs: spans(is.Runs),
				Days: is.Days, Refs: c.mask.refList(is.Refs), Text: c.mask.stored(is.Text), Fix: c.mask.stored(is.Fix),
			})
		}
	}

	rows := make([]valueRow, 0, len(shown))
	sizes := make([]int, 0, len(shown))
	total := 0
	for _, d := range shown {
		if total > c.s.o.PageBytes {
			break // pageRows takes no more
		}
		row := c.valueRowOf(s, daysFrom(s.From, d), names, byRef, q.full)
		b, err := encode(row)
		if err != nil {
			return getValueHistoryOut{}, err
		}
		rows, sizes, total = append(rows, row), append(sizes, len(b)), total+len(b)+1
	}
	out.AsOf, out.Warnings = instantOf(c.now), slices.Clone(c.warnings)
	fixed, err := encode(out)
	if err != nil {
		return getValueHistoryOut{}, err
	}
	n := c.pageRows(len(fixed), sizes, len(sizes))
	out.Rows = append(out.Rows, rows[:n]...)
	if start+n < len(days) {
		key := valueKey{Day: days[start+n-1], From: q.from, To: q.to}
		if out.NextCursor, err = c.newCursor(q.args, key); err != nil {
			return getValueHistoryOut{}, err
		}
	}
	return out, nil
}

// valueSeries reads the store and works out the series of q's accounts,
// with the holdings of holdings, the days that the page may show, when q
// asks for the detail. valuation.Compute takes no context, so it runs on
// its own goroutine, and the call ends with its budget though it does not.
func (c *call) valueSeries(ctx context.Context, q valueQuery, holdings []nytime.Date) (*valuation.Series, error) {
	refs := make([]string, len(q.picked))
	for i, a := range q.picked {
		refs[i] = a.storeRef
	}
	var in *history.ValuationInput
	newer := false
	err := c.store.read(ctx, func(r *history.Reader) error {
		var err error
		in, err = r.ValuationInput(ctx, history.ValuationQuery{Accounts: refs})
		newer = r.NewerRules()
		return err
	})
	if err != nil {
		return nil, c.storeError(err)
	}
	if newer {
		c.warn("store_newer_rules", "A newer schwabtx derived the local history; ask the user to update schwab-mcp to the same version.")
	}
	o := valuation.Options{From: q.from, To: q.to, Now: c.now}
	if q.full {
		o.Holdings = holdings
	}
	var s *valuation.Series
	done := safeGo(ctx, "valuing the days", func(context.Context) error {
		var err error
		s, err = valuation.Compute(in, o)
		return err
	})
	select {
	case err := <-done:
		if err != nil {
			return nil, err
		}
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if s.From != q.from || s.To != q.to {
		return nil, fmt.Errorf("the series runs from %s to %s, not from %s to %s", s.From, s.To, q.from, q.to)
	}
	return s, nil
}

// valueRowOf returns the row of the day i of s, the accounts named by
// names, by id, and by byRef, by ref; full adds each account's detail.
func (c *call) valueRowOf(s *valuation.Series, i int, names map[int64]MaskedNumber, byRef map[string]MaskedNumber, full bool) valueRow {
	t := s.Total[i]
	row := valueRow{
		Day: Date(t.Day),
		Total: valueTotal{
			Value: moneyCents(t.Cents), Mark: Ident(t.Mark), Known: moneyCents(t.KnownCents), Reasons: reasonCodes(t.Reasons),
			MissingAccounts: []MaskedNumber{},
		},
		Accounts: make([]valueCell, len(s.Accounts)),
	}
	for _, r := range t.Reasons {
		if r.Code != "account_missing" {
			continue
		}
		for _, ref := range r.Refs {
			if name, ok := byRef[ref]; ok {
				row.Total.MissingAccounts = append(row.Total.MissingAccounts, name)
			}
		}
	}
	for k, as := range s.Accounts {
		d := as.Days[i]
		cell := valueCell{Account: names[as.AccountID], Value: moneyCents(d.Cents), Mark: Ident(d.Mark), Reasons: reasonCodes(d.Reasons)}
		if full {
			cell.Detail = c.valueDetailOf(d)
		}
		row.Accounts[k] = cell
	}
	return row
}

// valueDetailOf returns what detail full adds of d, an account's day.
func (c *call) valueDetailOf(d valuation.Day) *valueDetail {
	v := &valueDetail{
		Cash: moneyCents(d.CashCents), Known: moneyCents(d.KnownCents), Anchor: identPtr(d.Anchor), Path: identPtr(d.Path),
		Notes: reasonCodes(d.Notes), Holdings: make([]valueHolding, len(d.Holdings)),
	}
	if x := d.Schwab; x != nil {
		v.Schwab = &valueSchwab{
			Snapshot: Ident(x.Snapshot), FetchedAt: instantOf(x.FetchedAt), Liquidation: moneyCents(x.LiquidationCents),
			Difference: moneyCents(x.DiffCents), WindowRefs: c.mask.refList(x.WindowRefs),
		}
		if x.DiffCents != nil {
			v.Schwab.Prices, v.Schwab.Window = lookup.FromCents(x.PriceCents), lookup.FromCents(x.WindowCents)
		}
	}
	for i, h := range d.Holdings {
		vh := valueHolding{
			Instrument: Ident(h.ID), Kind: Ident(h.Kind), Quantity: lookup.QtyFromMicros(h.Micros),
			Value: moneyCents(h.Cents), SchwabValue: moneyCents(h.SchwabCents),
		}
		if b := h.Basis; b.Den > 0 && b.Num != b.Den {
			vh.Basis = new(Ident(strconv.FormatInt(b.Num, 10) + "/" + strconv.FormatInt(b.Den, 10)))
		}
		if p := h.Price; p != nil {
			vh.Price, vh.Source, vh.Session, vh.PriceFrom = lookup.PriceOf(p.PerUnit), identPtr(p.Source), datePtr(p.Session), identPtr(p.From)
		}
		v.Holdings[i] = vh
	}
	return v
}

// valueSummaryOf returns the summary of s: what Series.Returns gives of
// each account, named by names, by id, and of the total, over every day of
// s, as schwabtx values gives it.
func (c *call) valueSummaryOf(s *valuation.Series, names map[int64]MaskedNumber) *valueSummary {
	sum := &valueSummary{Accounts: make([]accountReturn, len(s.Accounts))}
	for k, as := range s.Accounts {
		sum.Accounts[k] = accountReturn{Account: names[as.AccountID], valueReturn: c.valueReturnOf(s.Returns(as.AccountID, s.From, s.To))}
	}
	sum.Total = c.valueReturnOf(s.Returns(0, s.From, s.To))
	return sum
}

// valueReturnOf returns r as a summary: its texts and fixes masked as the
// store's, which name rows by refs and instruments by ids, and no number
// that is not masked.
func (c *call) valueReturnOf(r valuation.ReturnsInput) valueReturn {
	end := func(d valuation.Day) valueEnd {
		return valueEnd{Day: Date(d.Day), Value: moneyCents(d.Cents), Mark: Ident(d.Mark)}
	}
	v := valueReturn{
		Start: end(r.Start), End: end(r.End), Inflow: lookup.FromCents(r.InCents), Outflow: lookup.FromCents(r.OutCents),
		UnknownFlows: r.Unknown, Gain: moneyCents(r.GainCents),
		Refused: make([]valueRefusal, len(r.Refused)), Notes: make([]valueNote, len(r.Notes)),
	}
	for i, x := range r.Refused {
		v.Refused[i] = valueRefusal{
			Code: Ident(x.Code), Instruments: identList(x.IDs), Refs: c.mask.refList(x.Refs),
			Text: c.mask.stored(x.Text), Fix: c.mask.stored(x.Fix),
		}
	}
	for i, x := range r.Notes {
		v.Notes[i] = valueNote{Code: Ident(x.Code), Instruments: identList(x.IDs), Refs: c.mask.refList(x.Refs), Text: c.mask.stored(x.Text)}
	}
	return v
}

// warnValues adds the warnings of s, whose accounts names names, by id:
// days missing, closes the store lacks or may yet change, days rebuilt
// across days that only transactions -json files cover, and flows whose
// value is not known. Each is of every day of s, the same on every page.
func (c *call) warnValues(s *valuation.Series, names map[int64]MaskedNumber) {
	var missing []FreeText
	for _, as := range s.Accounts {
		if n := countMarks(as.Days).Missing; n > 0 {
			missing = append(missing, c.mask.compose("%s on %d of the %d days", names[as.AccountID], n, len(as.Days)))
		}
	}
	switch total := countMarks(s.Total).Missing; {
	case len(missing) > 0:
		c.warn("values_missing", "Values are missing of %s, and so of the total on %d of the %d days, as it needs every "+
			"account's value. A missing value is null, never 0; gaps says why each is missing and what fills it.",
			c.shortList(missing, "accounts"), total, len(s.Total))
	case total > 0:
		c.warn("values_missing", "The total is missing on %d of the %d days: the sum of the accounts' values does not fit.",
			total, len(s.Total))
	}

	var noPrices, provisional []string
	var weak []FreeText
	for _, is := range s.Issues {
		if is.Code == "no_price_read" || is.Code == "no_candle" {
			noPrices = appendNew(noPrices, is.IDs...)
		}
	}
	for _, as := range s.Accounts {
		rested := false
		for _, d := range as.Days {
			for _, r := range d.Notes {
				switch r.Code {
				case "close_provisional":
					provisional = appendNew(provisional, r.IDs...)
				case "history_not_established":
					rested = true
				}
			}
		}
		if rested {
			weak = append(weak, c.mask.compose("%s", names[as.AccountID]))
		}
	}
	if len(noPrices) > 0 {
		c.warn("prices_missing", "The local history holds no daily close of %s on some of these days, which are missing; ask "+
			"the user to run schwabtx prices, which fetches them (gaps gives the command of each), and call again.",
			c.shortList(identTexts(c, identList(noPrices)), "symbols"))
	}
	if len(provisional) > 0 {
		c.warn("prices_provisional", "The closes of %s used here were read before Schwab settled their candles, which it "+
			"does by 06:00 New York the next day, so they may yet change; schwabtx prices reads them again.",
			c.shortList(identTexts(c, identList(provisional)), "symbols"))
	}
	if len(weak) > 0 {
		c.warn("history_not_established", "Days of %s are rebuilt across days whose transactions only schwabtx "+
			"transactions -json files give, which nothing has established whole; a file made with -types holds some types "+
			"only, and would leave them wrong.", c.shortList(weak, "accounts"))
	}

	var unvalued []FreeText
	for _, as := range s.Accounts {
		if r := s.Returns(as.AccountID, s.From, s.To); r.Unknown > 0 {
			unvalued = append(unvalued, c.mask.compose("%d of %s", r.Unknown, names[as.AccountID]))
		}
	}
	if len(unvalued) > 0 {
		c.warn("flows_unvalued", "The value of flows is not known (%s), so the gain over these days is null; summary's "+
			"refused names each flow, and what would value it.", c.shortList(unvalued, "accounts"))
	}
}

// shortList joins names, each already safe, as a list of at most ten, the
// rest counted as more of what.
func (c *call) shortList(names []FreeText, what string) FreeText {
	const most = 10
	if len(names) <= most {
		return c.andList(names)
	}
	return c.mask.compose("%s and %d more %s", c.mask.join(names[:most], ", "), len(names)-most, Ident(what))
}

// appendNew appends to xs each of ys that it does not hold.
func appendNew(xs []string, ys ...string) []string {
	for _, y := range ys {
		if !slices.Contains(xs, y) {
			xs = append(xs, y)
		}
	}
	return xs
}

// countMarks counts days by their mark.
func countMarks(days []valuation.Day) markCounts {
	var n markCounts
	for _, d := range days {
		switch d.Mark {
		case valuation.Exact:
			n.Exact++
		case valuation.Rebuilt:
			n.Rebuilt++
		default:
			n.Missing++
		}
	}
	return n
}

// reasonCodes returns the codes of rs, each once, in order; [] for none.
func reasonCodes(rs []valuation.Reason) []Ident {
	out := []Ident{}
	for _, r := range rs {
		if !slices.Contains(out, Ident(r.Code)) {
			out = append(out, Ident(r.Code))
		}
	}
	return out
}

// spans returns runs, each a first and a last day, as spans.
func spans(runs [][2]nytime.Date) []span {
	out := make([]span, len(runs))
	for i, r := range runs {
		out[i] = span{From: Date(r[0]), To: Date(r[1])}
	}
	return out
}
