package mcpserver

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/lookup"
	"github.com/dterei/schwab-mcp/internal/nytime"
	"github.com/dterei/schwab-mcp/internal/valuation"
)

// get_value_history (design 11.2 of the valuation series) values each
// calendar day of the accounts from the local history alone: one read of
// the store (history.Reader.ValuationInput) and valuation.ComputeContext,
// as schwabtx values works it out, so that both give the same values,
// marks and summary of the same store. It asks Schwab only for the
// accounts' hashes and nicknames, through the account directory, so that
// it takes and names the accounts as list_accounts does; never for values
// or prices: a close that the store does not keep is no evidence of it,
// two calls would differ from each other and from schwabtx values, and a
// call has 45 seconds; when closes are missing, the warning prices_missing
// names schwabtx prices. Each page reads the store and works the series
// out again, and holds the rows that fit; the summary and the gaps, which
// are of every day, come on the first page.

// registerValues registers get_value_history.
func (s *Server) registerValues() {
	addTool(s, getValueHistoryDef, getValueHistory)
}

// maxValueDays is the most days that one call values: twenty years, which
// a store of a few accounts values well within a call's budget. Of the
// store of internal/history's TestVolume, 12,000 rows of a year and daily
// snapshots of three accounts over five years, the read takes 0.9 seconds
// and valuation.Compute 0.4 seconds of twenty years. A call whose budget
// ends first stops the work and fails with timed_out.
const maxValueDays = 7320

// maxFullAccounts is the most accounts that detail full shows: a day of a
// snapshot of each, each account's holdings, notes and window_refs cut to
// none, fits the cap at this many.
const maxFullAccounts = 25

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
				"number (135 or ...135), its nickname, or its account_hash, as list_accounts gives them; every account when " +
				"left out. The total is theirs.",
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
			"price and value. full shows at most 25 accounts; name them in accounts when the local history holds more."},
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
	cuts        // the gaps and the summary's lists, and with detail full each day's holdings, notes and window_refs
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
// refusal's refs, and each account's holdings, notes and window_refs of
// each day, which detail full adds. The rows and the accounts are never
// cut. A list whose items hold lists is measured by its items without
// them, so that the longest list is the one whose own items take the most:
// a gap of many runs has its runs cut, and not the other gaps.
func (o *getValueHistoryOut) lists() []cuttable {
	var ls []cuttable
	gaps := make([]valueGap, len(o.Gaps))
	for i, g := range o.Gaps {
		g.Runs, g.Refs = nil, nil
		gaps[i] = g
	}
	ls = append(ls, cuttable{
		path: "gaps", value: gaps, count: func() int { return len(o.Gaps) },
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
		accounts := make([]accountReturn, len(s.Accounts))
		for i, a := range s.Accounts {
			a.Refused, a.Notes = nil, nil
			accounts[i] = a
		}
		ls = append(ls, cuttable{
			path: "summary.accounts", value: accounts, count: func() int { return len(s.Accounts) },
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
			at := fmt.Sprintf("rows.%d.accounts.%d.detail", i, j)
			ls = append(ls,
				cuttable{
					path: at + ".holdings", value: d.Holdings,
					count: func() int { return len(d.Holdings) }, keep: func(n int) { d.Holdings = d.Holdings[:n] },
				},
				cuttable{
					path: at + ".notes", value: d.Notes,
					count: func() int { return len(d.Notes) }, keep: func(n int) { d.Notes = d.Notes[:n] },
				})
			if x := d.Schwab; x != nil {
				ls = append(ls, cuttable{
					path: at + ".schwab.window_refs", value: x.WindowRefs,
					count: func() int { return len(x.WindowRefs) }, keep: func(n int) { x.WindowRefs = x.WindowRefs[:n] },
				})
			}
		}
	}
	return ls
}

// cutHint says how to see what was cut.
func (o *getValueHistoryOut) cutHint() string {
	return "Fewer accounts, or fewer days, shows more of each; the user's schwabtx values -gaps lists every gap."
}

// A valueAccount is an account that the answer values: its number,
// masked, its hash and its nickname, as list_accounts gives them, or, for
// an account that Schwab does not list, no hash and the nickname that the
// local history keeps; and its store ref.
type valueAccount struct {
	accountRef
	StoreRef Ident      `json:"store_ref"` // "A1", which accounts takes
	Days     markCounts `json:"days"`      // of every day from from to to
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
	// MissingAccounts names by their store refs, no_account or unpriced; []
	// when it is not.
	Reasons         []Ident `json:"reasons"`
	MissingAccounts []Ident `json:"missing_accounts"`
}

// valueCell is one account's value of a day.
type valueCell struct {
	Account  MaskedNumber `json:"account"`
	StoreRef Ident        `json:"store_ref"`
	Value    lookup.Money `json:"value"` // null on a missing day, never 0
	Mark     Ident        `json:"mark"`
	Reasons  []Ident      `json:"reasons"` // why it is missing, by code; gaps says more of each
	Detail   *valueDetail `json:"detail,omitempty"`
}

// valueDetail is what detail full adds to an account's day.
type valueDetail struct {
	Cash lookup.Money `json:"cash"` // at the end of the day; null when not known
	// Known is, on a missing day whose cash is known, the cash and every
	// holding priced: shown, and never a value.
	Known lookup.Money `json:"known"`
	// Anchor is the snapshot that the holdings come from, S and its number,
	// and Path how: at (a snapshot that stands for the day), back (from a
	// later one) or forward (from an earlier one). Before the day that the
	// user's decision says the account started, Path is start and Anchor
	// the zero anchor, A, the account's id and :start; from the day it
	// ended, Path is end and Anchor null. Both are null on a day that no
	// path reaches.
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
	Account  MaskedNumber `json:"account"`
	StoreRef Ident        `json:"store_ref"`
	valueReturn
}

// valueReturn is the summary of an account or of the total: the value at
// either end, what flowed in and out between them, and the gain, or why a
// return over the days would be refused.
type valueReturn struct {
	Start valueEnd `json:"start"`
	End   valueEnd `json:"end"`
	// Inflow and Outflow are what the flows after the first day and to the
	// last moved in and out, each a sum at least 0; null, never 0, unless
	// every flow of those days is known (ReturnsInput.FlowsKnown): a day
	// that no carrier covers, values either side of a stretch that differ
	// by what its rows do not explain, a row that may be a flow that the
	// flows do not count, a flow whose value is not known, or a sum that
	// does not fit makes them null, and Refused says which. UnknownFlows
	// counts the flows whose value is not known, each refused flow_unvalued.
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

// lists returns the lists of r, at path, that may be cut: its refusals,
// measured without their refs, which may be cut on their own, and notes,
// and each refusal's refs.
func (r *valueReturn) lists(path string) []cuttable {
	refused := make([]valueRefusal, len(r.Refused))
	for i, x := range r.Refused {
		x.Refs = nil
		refused[i] = x
	}
	ls := []cuttable{
		{
			path: path + ".refused", value: refused, count: func() int { return len(r.Refused) },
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
	StoreRef    Ident        `json:"store_ref"`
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
	// picked are the accounts asked, by store id, all of the store's when
	// none was.
	picked   []dirAccount
	from, to nytime.Date
	// every is as asked, "" when left out until getValueHistory knows the
	// days, the cursor's on a later page.
	every string
	full  bool
	args  valueArgs
}

// valueQueryOf checks in, get_value_history's arguments beyond the cursor,
// applies their defaults, and picks the accounts of the store, which the
// account directory names as list_accounts does. The days of a later page
// are its cursor's, which getValueHistory checks, so that a day that ends
// between pages changes none of them. Its errors never quote a value but
// as an account argument is shown.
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
	picked, err := c.storeAccountsOf(ctx, in.Accounts)
	if err != nil {
		return q, err
	}
	q.picked = picked
	if q.full && len(q.picked) > maxFullAccounts {
		return q, c.failf(codeBadArgument, "detail full shows at most %d accounts, and these are %d; name at most %d in accounts.",
			maxFullAccounts, len(q.picked), maxFullAccounts)
	}
	if len(in.Accounts) > 0 {
		for _, a := range q.picked {
			q.args.Accounts = append(q.args.Accounts, a.storeRef)
		}
	}
	return q, nil
}

// storeAccountsOf returns the accounts of the store that args name, by
// store id, which the account directory names as list_accounts does. When
// args is empty it returns all of them, and warns of each account that
// Schwab shares and the store lacks, unless the store holds none.
func (c *call) storeAccountsOf(ctx context.Context, args []string) (picked []dirAccount, err error) {
	v, err := c.accounts.learn(ctx, c)
	if err != nil {
		return nil, err
	}
	c.warnDirectory(v)
	err = v.storeErr
	if err == nil {
		err = c.store.read(ctx, func(*history.Reader) error { return nil })
	}
	if err != nil {
		return nil, c.storeError(err)
	}
	var accounts []dirAccount
	for _, a := range v.accounts {
		if a.storeID != 0 {
			accounts = append(accounts, a)
		}
	}
	byID := func(x, y dirAccount) int { return cmp.Compare(x.storeID, y.storeID) }
	slices.SortFunc(accounts, byID)
	if len(args) == 0 {
		picked = accounts
		for _, a := range v.accounts {
			if a.storeID == 0 && len(accounts) > 0 {
				c.warn("store_coverage_partial", "The local history does not know %s (account_hash %s), so this answer and its "+
					"totals leave it out.", c.mask.masked(a.number), Ident(a.hash))
			}
		}
	}
	for _, arg := range args {
		got, err := c.valueAccountOf(accounts, arg)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(picked, func(a dirAccount) bool { return a.storeID == got.storeID }) {
			picked = append(picked, got)
		}
	}
	slices.SortFunc(picked, byID)
	return picked, nil
}

// valueAccountOf returns the account of the store, of accounts, that arg
// names, or an error that lists them by their store refs, which tell apart
// even accounts whose numbers end in the same digits: an account is never
// guessed.
func (c *call) valueAccountOf(accounts []dirAccount, arg string) (dirAccount, error) {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		return dirAccount{}, c.failf(codeBadArgument, "accounts takes accounts, none of them empty.")
	}
	got, _ := matched(accounts, arg)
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
	names := make([]FreeText, len(got))
	for i, a := range got {
		names[i] = c.mask.compose("%s (store_ref %s)", c.mask.masked(a.number), Ident(a.storeRef))
	}
	return dirAccount{}, c.failf(codeAccountAmbiguous, `"%s" matches %d accounts, %s; pass the store_ref of the one meant instead.`,
		c.shown(arg), len(got), c.andList(names))
}

// valueNames name the accounts of an answer, by id: number, the masked
// number, and ref, the store ref, as its fields name them; and label, as
// its warnings' text does, the masked number, with the store ref when
// another account of the answer's masked number is the same.
type valueNames struct {
	number map[int64]MaskedNumber
	ref    map[int64]Ident
	label  map[int64]FreeText
	// byRef are the ids, by store ref.
	byRef map[string]int64
}

// valueNamesOf returns the names of picked, the accounts of an answer.
func (c *call) valueNamesOf(picked []dirAccount) valueNames {
	n := valueNames{number: map[int64]MaskedNumber{}, ref: map[int64]Ident{}, label: map[int64]FreeText{}, byRef: map[string]int64{}}
	shared := map[MaskedNumber]int{}
	for _, a := range picked {
		n.number[a.storeID], n.ref[a.storeID], n.byRef[a.storeRef] = c.mask.masked(a.number), Ident(a.storeRef), a.storeID
		shared[n.number[a.storeID]]++
	}
	for id, number := range n.number {
		n.label[id] = c.mask.compose("%s", number)
		if shared[number] > 1 {
			n.label[id] = c.mask.compose("%s (%s)", number, n.ref[id])
		}
	}
	return n
}

// getValueHistory answers get_value_history: the series of the accounts,
// worked out from one read of the store, and a page of its rows. The work
// runs on a goroutine of its own (valueWork), so that the call fails with
// timed_out once its budget ends, whatever step the work is at, and keeps
// the call's slot until it stops.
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
	// w is the call that the work answers on, whose warnings the call takes
	// once the work has ended, so that the call shares nothing that the
	// work changes while it runs.
	w := *c
	w.warnings = slices.Clone(c.warnings)
	if err := c.valueWork(ctx, func(ctx context.Context) error { return w.valuePage(ctx, q, days, start, &out) }); err != nil {
		return getValueHistoryOut{}, err
	}
	c.warnings = w.warnings
	return out, nil
}

// valueWork runs work, a call's of get_value_history or get_performance,
// on a goroutine of its own, and returns its failure, or, once the call's
// budget ends first, timed_out, whatever step the work is at, so that the
// call answers by its deadline. The work checks ctx between its steps, and
// stops at the next; until it stops, it keeps the call's hold, its slot
// and its place among the running calls that Close waits for, so that no
// more works run at once than the slots allow.
func (c *call) valueWork(ctx context.Context, work func(ctx context.Context) error) error {
	stopped := c.hold.keep()
	done := safeGo(ctx, "valuing the days", func(ctx context.Context) error {
		defer stopped()
		return work(ctx)
	})
	select {
	case err := <-done:
		if err != nil {
			return c.valueTimedOut(ctx, err)
		}
		return nil
	case <-ctx.Done():
		return c.valueTimedOut(ctx, ctx.Err())
	}
}

// valuePage fills out, the answer to q, with its accounts, the page of its
// rows that begins with days[start], its cursor, and, on the first page,
// the summary and the gaps: the series worked out from one read of the
// store, and what Series.Returns gives of it. It stops between its steps,
// and between one row and the next, once ctx ends, and returns ctx's
// error.
func (c *call) valuePage(ctx context.Context, q valueQuery, days []nytime.Date, start int, out *getValueHistoryOut) error {
	// shown are the days that the page may show. With detail full, a row
	// takes more than fullRowBytes, so a page shows fewer than PageBytes /
	// fullRowBytes rows, and the series keeps the holdings of those alone.
	shown := days[start:]
	if q.full {
		shown = shown[:min(len(shown), c.s.o.PageBytes/fullRowBytes+1)]
	}
	c.valueStep("read")
	in, err := c.valueInput(ctx, q.picked)
	if err != nil {
		return err
	}
	c.valueStep("series")
	s, err := c.valueSeries(ctx, in, q, shown)
	if err != nil {
		return err
	}
	names := c.valueNamesOf(q.picked)
	for _, as := range s.Accounts {
		if _, ok := names.number[as.AccountID]; !ok {
			return fmt.Errorf("the series values the account A%d, which the store did not list", as.AccountID)
		}
	}
	for _, a := range q.picked {
		k := slices.IndexFunc(s.Accounts, func(as valuation.AccountSeries) bool { return as.AccountID == a.storeID })
		if k < 0 {
			return fmt.Errorf("the series does not value the account %s", a.storeRef)
		}
		out.Accounts = append(out.Accounts, valueAccount{accountRef: c.ref(a), StoreRef: Ident(a.storeRef), Days: countMarks(s.Accounts[k].Days)})
	}
	c.valueStep("returns")
	rs, err := c.valueReturns(ctx, s)
	if err != nil {
		return err
	}
	c.warnValues(s, names, rs)
	if start == 0 {
		out.Summary = c.valueSummaryOf(s, names, rs)
		out.Gaps = c.valueGapsOf(s, names)
	}
	c.valueStep("rows")
	rows, sizes, err := c.valueRowsOf(ctx, s, shown, names, q.full)
	if err != nil {
		return err
	}
	c.valueStep("page")
	out.AsOf, out.Warnings = instantOf(c.now), slices.Clone(c.warnings)
	fixed, err := encode(out)
	if err != nil {
		return err
	}
	n := c.pageRows(len(fixed), sizes, len(sizes))
	out.Rows = append(out.Rows, rows[:n]...)
	if start+n < len(days) {
		key := valueKey{Day: days[start+n-1], From: q.from, To: q.to}
		if out.NextCursor, err = c.newCursor(q.args, key); err != nil {
			return err
		}
	}
	return nil
}

// valueStep tells the tests' hook, when the server has one, that the step
// of the work named step begins: of valuePage, read, series, returns,
// rows, or page, which measures the page and makes its cursor; of
// performance, read, series, returns or rows; of readReport, read.
func (c *call) valueStep(step string) {
	if f := c.s.o.onValueStep; f != nil {
		f(step)
	}
}

// valueInput reads from the store what the series of picked is worked out
// of, in one read.
func (c *call) valueInput(ctx context.Context, picked []dirAccount) (*history.ValuationInput, error) {
	return c.inputOf(ctx, picked, "")
}

// inputOf is valueInput with the prices of benchmark too, a symbol that
// history.IsPriceSymbol takes, or "" for none.
func (c *call) inputOf(ctx context.Context, picked []dirAccount, benchmark string) (*history.ValuationInput, error) {
	refs := make([]string, len(picked))
	for i, a := range picked {
		refs[i] = a.storeRef
	}
	var in *history.ValuationInput
	newer := false
	err := c.store.read(ctx, func(r *history.Reader) error {
		var err error
		in, err = r.ValuationInput(ctx, history.ValuationQuery{Accounts: refs, Benchmark: benchmark})
		newer = r.NewerRules()
		return err
	})
	if err != nil {
		return nil, c.valueTimedOut(ctx, c.storeError(err))
	}
	if newer {
		c.warn("store_newer_rules", "A newer schwabtx derived the local history; ask the user to update schwab-mcp to the same version.")
	}
	return in, nil
}

// valueSeries works out the series of in, q's accounts as the store holds
// them, from q's first day to its last, with the holdings of holdings, the
// days that the page may show, when q asks for the detail. The work stops
// once ctx ends.
func (c *call) valueSeries(ctx context.Context, in *history.ValuationInput, q valueQuery, holdings []nytime.Date) (*valuation.Series, error) {
	o := valuation.Options{From: q.from, To: q.to, Now: c.now}
	if q.full {
		o.Holdings = holdings
	}
	s, err := valuation.ComputeContext(ctx, in, o)
	if err != nil {
		return nil, c.valueTimedOut(ctx, err)
	}
	if s.From != q.from || s.To != q.to {
		return nil, fmt.Errorf("the series runs from %s to %s, not from %s to %s", s.From, s.To, q.from, q.to)
	}
	return s, nil
}

// valueTimedOut returns err, a failure of the work of get_value_history or
// get_performance or of a report's read (readReport), or, when the call's
// budget has ended, the failure timed_out, which says that the local
// history, and not Schwab, took the time.
func (c *call) valueTimedOut(ctx context.Context, err error) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return c.failf(codeTimedOut, "Working out these days' values from the local history took longer than a call's %s; "+
			"ask for fewer days or fewer accounts.", c.budget)
	}
	return err
}

// valueReturns returns what Series.Returns gives of each account of s, in
// its order, and then of the total, over every day of s, which the summary
// and the warnings show. It stops between one and the next once ctx ends.
func (c *call) valueReturns(ctx context.Context, s *valuation.Series) ([]valuation.ReturnsInput, error) {
	rs := make([]valuation.ReturnsInput, 0, len(s.Accounts)+1)
	for k := range len(s.Accounts) + 1 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		account := int64(0)
		if k < len(s.Accounts) {
			account = s.Accounts[k].AccountID
		}
		rs = append(rs, s.Returns(account, s.From, s.To))
	}
	return rs, nil
}

// valueRowsOf returns the rows of days, days of s, whose accounts names
// names, while they may fit a page, and how many bytes each takes; full
// adds each account's detail. It stops between one row and the next once
// ctx ends.
func (c *call) valueRowsOf(ctx context.Context, s *valuation.Series, days []nytime.Date, names valueNames, full bool) ([]valueRow, []int, error) {
	rows := make([]valueRow, 0, len(days))
	sizes := make([]int, 0, len(days))
	total := 0
	for _, d := range days {
		if total > c.s.o.PageBytes {
			break // pageRows takes no more
		}
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		row := c.valueRowOf(s, daysFrom(s.From, d), names, full)
		b, err := encode(row)
		if err != nil {
			return nil, nil, err
		}
		rows, sizes, total = append(rows, row), append(sizes, len(b)), total+len(b)+1
	}
	return rows, sizes, nil
}

// valueRowOf returns the row of the day i of s, whose accounts names
// names; full adds each account's detail.
func (c *call) valueRowOf(s *valuation.Series, i int, names valueNames, full bool) valueRow {
	t := s.Total[i]
	row := valueRow{
		Day: Date(t.Day),
		Total: valueTotal{
			Value: moneyCents(t.Cents), Mark: Ident(t.Mark), Known: moneyCents(t.KnownCents), Reasons: reasonCodes(t.Reasons),
			MissingAccounts: []Ident{},
		},
		Accounts: make([]valueCell, len(s.Accounts)),
	}
	for _, r := range t.Reasons {
		if r.Code != "account_missing" {
			continue
		}
		for _, ref := range r.Refs {
			if id, ok := names.byRef[ref]; ok {
				row.Total.MissingAccounts = append(row.Total.MissingAccounts, names.ref[id])
			}
		}
	}
	for k, as := range s.Accounts {
		d := as.Days[i]
		cell := valueCell{
			Account: names.number[as.AccountID], StoreRef: names.ref[as.AccountID], Value: moneyCents(d.Cents), Mark: Ident(d.Mark),
			Reasons: reasonCodes(d.Reasons),
		}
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

// valueSummaryOf returns the summary of s: rs, what Series.Returns gives
// of each account, which names names, and then of the total, over every
// day of s, as schwabtx values gives it.
func (c *call) valueSummaryOf(s *valuation.Series, names valueNames, rs []valuation.ReturnsInput) *valueSummary {
	sum := &valueSummary{Accounts: make([]accountReturn, len(s.Accounts))}
	for k, as := range s.Accounts {
		sum.Accounts[k] = accountReturn{
			Account: names.number[as.AccountID], StoreRef: names.ref[as.AccountID], valueReturn: c.valueReturnOf(rs[k]),
		}
	}
	sum.Total = c.valueReturnOf(rs[len(s.Accounts)])
	return sum
}

// valueGapsOf returns the gaps of s, one of each of its issues, of the
// accounts that names names, each with its refs as an answer shows them.
func (c *call) valueGapsOf(s *valuation.Series, names valueNames) []valueGap {
	gaps := make([]valueGap, len(s.Issues))
	for i, is := range s.Issues {
		gaps[i] = valueGap{
			Code: Ident(is.Code), Account: names.number[is.AccountID], StoreRef: names.ref[is.AccountID], Instruments: identList(is.IDs),
			Runs: spans(is.Runs), Days: is.Days, Refs: c.mask.refList(is.Refs), Text: c.mask.stored(is.Text), Fix: c.mask.stored(is.Fix),
		}
	}
	return gaps
}

// valueReturnOf returns r as a summary: its texts and fixes masked as the
// store's, which name rows by refs and instruments by ids, and no number
// that is not masked; its inflow and outflow null unless every flow of its
// days is known.
func (c *call) valueReturnOf(r valuation.ReturnsInput) valueReturn {
	end := func(d valuation.Day) valueEnd {
		return valueEnd{Day: Date(d.Day), Value: moneyCents(d.Cents), Mark: Ident(d.Mark)}
	}
	v := valueReturn{
		Start: end(r.Start), End: end(r.End), UnknownFlows: r.Unknown, Gain: moneyCents(r.GainCents),
		Refused: make([]valueRefusal, len(r.Refused)), Notes: make([]valueNote, len(r.Notes)),
	}
	if r.FlowsKnown {
		v.Inflow, v.Outflow = lookup.FromCents(r.InCents), lookup.FromCents(r.OutCents)
	}
	for i, x := range r.Refused {
		v.Refused[i] = valueRefusal{
			Code: Ident(x.Code), Instruments: identList(x.IDs), Refs: c.mask.refList(x.Refs),
			Text: c.mask.stored(x.Text), Fix: c.mask.stored(x.Fix),
		}
	}
	for i, x := range r.Notes {
		v.Notes[i] = c.valueNoteOf(x)
	}
	return v
}

// valueNoteOf returns x as a note, its text masked as the store's.
func (c *call) valueNoteOf(x valuation.Reason) valueNote {
	return valueNote{Code: Ident(x.Code), Instruments: identList(x.IDs), Refs: c.mask.refList(x.Refs), Text: c.mask.stored(x.Text)}
}

// warnValues adds the warnings of s, whose accounts names names and of
// which rs are what Series.Returns gives, as valueReturns gives them: days
// missing, closes the store lacks or may yet change, days rebuilt across
// days that only transactions -json files cover, flows whose value is not
// known, and flows not known, so that what flowed in and out is not. Each
// is of every day of s, the same on every page.
func (c *call) warnValues(s *valuation.Series, names valueNames, rs []valuation.ReturnsInput) {
	var missing []FreeText
	for _, as := range s.Accounts {
		if n := countMarks(as.Days).Missing; n > 0 {
			missing = append(missing, c.mask.compose("%s on %d of the %d days", names.label[as.AccountID], n, len(as.Days)))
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
			weak = append(weak, names.label[as.AccountID])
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

	var unvalued, unknown []FreeText
	for k, as := range s.Accounts {
		r := rs[k]
		if r.Unknown > 0 {
			unvalued = append(unvalued, c.mask.compose("%d of %s", r.Unknown, names.label[as.AccountID]))
		}
		if !r.FlowsKnown {
			unknown = append(unknown, names.label[as.AccountID])
		}
	}
	if len(unvalued) > 0 {
		c.warn("flows_unvalued", "The value of flows is not known (%s), so the gain over these days is null; summary's "+
			"refused names each flow, and what would value it.", c.shortList(unvalued, "accounts"))
	}
	totalKnown := rs[len(s.Accounts)].FlowsKnown
	switch {
	case len(unknown) > 0 && !totalKnown:
		c.warn("flows_unknown", "Not every flow of %s over these days is known, so what flowed in and out of each, and of the "+
			"total, is not known: summary's inflow and outflow are null, never 0, and its refused says why.", c.shortList(unknown, "accounts"))
	case len(unknown) > 0:
		c.warn("flows_unknown", "Not every flow of %s over these days is known, so what flowed in and out of each is not known: "+
			"summary's inflow and outflow are null, never 0, and its refused says why.", c.shortList(unknown, "accounts"))
	case !totalKnown:
		c.warn("flows_unknown", "Not every flow of the total over these days is known, so what flowed in and out of it is not "+
			"known: summary's inflow and outflow are null, never 0, and its refused says why.")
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
