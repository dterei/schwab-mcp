package mcpserver

import (
	"context"
	"slices"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// A tool that gives a report of the local history over a period, as a
// command of schwabtx adds it up (get_income, get_realized_gains), takes
// these arguments and makes this one read of the store. It asks Schwab only
// for the accounts' hashes and nicknames, through the account directory, and
// picks, names and masks the accounts as get_value_history does.

// reportArgs are the arguments of a report.
var reportArgs = map[string]argRule{
	"accounts": {
		desc: "Only these accounts of the local history, each by its store ref (A1), the last 3 or more digits of its " +
			"number (135 or ...135), its nickname, or its account_hash, as list_accounts gives them; every account when " +
			"left out.",
		maxItems: new(50), itemMaxLen: new(100),
	},
	"from": {desc: "The first New York date, YYYY-MM-DD, included. Left out, 1 January of to's year."},
	"to": {desc: "The last New York date, YYYY-MM-DD, included. Left out, or later than yesterday, it is yesterday: no " +
		"export holds a day that has not ended."},
}

// reportIn is a report's arguments.
type reportIn struct {
	Accounts []string `json:"accounts,omitempty"`
	From     string   `json:"from,omitempty"`
	To       string   `json:"to,omitempty"`
}

// symbolsCut returns the one list of a report that may be cut, the symbols.
func symbolsCut[S any](symbols *[]S) []cuttable {
	return []cuttable{{
		path: "symbols", value: *symbols, count: func() int { return len(*symbols) },
		keep: func(n int) { *symbols = (*symbols)[:n] },
	}}
}

// readReport checks a report's days and accounts, and returns the accounts
// and what read reads of the store for them.
func readReport[R any](ctx context.Context, c *call, in reportIn,
	read func(*history.Reader, context.Context, history.ReportQuery) (R, error),
) (r R, picked []dirAccount, err error) {
	q, err := history.ReportQuery{From: nytime.Date(in.From), To: nytime.Date(in.To)}.Period(c.now)
	if err != nil {
		return r, nil, c.failf(codeBadArgument, "from and to take New York dates, YYYY-MM-DD, and from is no later than to, "+
			"which is yesterday when left out or later.")
	}
	picked, err = c.storeAccountsOf(ctx, in.Accounts)
	if err != nil {
		return r, nil, err
	}
	if len(in.Accounts) == 0 && len(picked) > 0 {
		if err := c.warnNotHeld(ctx, picked); err != nil {
			return r, nil, err
		}
	}
	for _, a := range picked {
		q.Accounts = append(q.Accounts, a.storeRef)
	}
	c.valueStep("read")
	newer := false
	if err := c.store.read(ctx, func(sr *history.Reader) (err error) {
		r, err = read(sr, ctx, q)
		newer = sr.NewerRules()
		return err
	}); err != nil {
		return r, nil, c.valueTimedOut(ctx, c.storeError(err))
	}
	if newer {
		c.warn("store_newer_rules", "A newer schwabtx derived the local history; ask the user to update schwab-mcp to the same version.")
	}
	return r, picked, nil
}

// warnNotHeld warns of each account that Schwab shares and the store does
// not hold; picked are all that it holds.
func (c *call) warnNotHeld(ctx context.Context, picked []dirAccount) error {
	v, err := c.accounts.learn(ctx, c)
	if err != nil {
		return err
	}
	for _, a := range v.shared() {
		if !slices.ContainsFunc(picked, func(p dirAccount) bool { return p.number == a.number }) {
			c.warn("store_coverage_partial", "The local history does not know %s, so this answer holds none of its rows.", c.mask.masked(a.number))
		}
	}
	return nil
}

// reportAccount returns the account of picked whose id in the store is id.
func (c *call) reportAccount(picked []dirAccount, id int64) (dirAccount, error) {
	i := slices.IndexFunc(picked, func(d dirAccount) bool { return d.storeID == id })
	if i < 0 {
		// The read of an empty pick is of every account, so of one that an
		// import added since the pick.
		return dirAccount{}, c.failf(codeStoreBusy, "Another schwabtx added an account to the local history while this call read it. Try again shortly.")
	}
	return picked[i], nil
}

// warnReport gives a report's warnings.
func (c *call) warnReport(warnings []history.ReportWarning) {
	for _, w := range warnings {
		line := c.mask.stored(w.Line())
		switch w.Code {
		case "no_account":
			c.warn("values_missing", "%s", line)
		case "not_whole":
			c.warn("store_coverage_partial", "%s", line)
		case "waiting_row":
			c.warn("store_waiting", "%s", line)
		default:
			c.warn("rows_to_check", "%s", line)
		}
	}
}
