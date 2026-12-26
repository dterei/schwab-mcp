package mcpserver

import (
	"context"
	"slices"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/lookup"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// get_income gives the income of a period as schwabtx income adds it up, by
// one read of the store (history.Reader.Income). It asks Schwab only for the
// accounts' hashes and nicknames, through the account directory, and picks,
// names and masks the accounts as get_value_history does.

// registerIncome registers get_income.
func (s *Server) registerIncome() {
	addTool(s, getIncomeDef, getIncome)
}

// getIncomeDef is get_income's definition.
var getIncomeDef = toolDef{
	name:  "get_income",
	title: "Schwab income",
	description: "Dividends, interest, taxes, fees and trade commissions of the accounts over a period, by account, month and " +
		"symbol, from the local history alone, as schwabtx income gives them. Money received is positive, money paid negative. " +
		"net adds dividends, interest, interest_paid, tax, fees and trade_fees; return_of_capital stands apart, as it is not " +
		"income. Realized gains are after trade fees too, so do not add them to net. Where a warning names missing days, a " +
		"figure counts only the days held, and is null when it has none; get_transactions can read those days from Schwab.",
	slot: true,
	args: map[string]argRule{
		"accounts": {
			desc: "Only these accounts of the local history, each by its store ref (A1), the last 3 or more digits of its " +
				"number (135 or ...135), its nickname, or its account_hash, as list_accounts gives them; every account when " +
				"left out.",
			maxItems: new(50), itemMaxLen: new(100),
		},
		"from": {desc: "The first New York date, YYYY-MM-DD, included. Left out, 1 January of to's year."},
		"to": {desc: "The last New York date, YYYY-MM-DD, included. Left out, or later than yesterday, it is yesterday: no " +
			"export holds a day that has not ended."},
	},
}

// getIncomeIn is get_income's arguments.
type getIncomeIn struct {
	Accounts []string `json:"accounts,omitempty"`
	From     string   `json:"from,omitempty"`
	To       string   `json:"to,omitempty"`
}

// getIncomeOut is get_income's answer: the days and the figures of schwabtx
// income -json.
type getIncomeOut struct {
	envelope
	cuts                     // the symbols
	From     Date            `json:"from"`
	To       Date            `json:"to"`
	Total    incomeFigures   `json:"total"`
	Accounts []incomeAccount `json:"accounts"`
	Months   []incomeMonth   `json:"months"`
	Symbols  []incomeSymbol  `json:"symbols"` // the largest net first, whatever its sign
}

// dropRaw holds no raw JSON: get_income sends none.
func (o *getIncomeOut) dropRaw() bool { return false }

// lists returns the one list that may be cut, the symbols.
func (o *getIncomeOut) lists() []cuttable {
	return []cuttable{{
		path: "symbols", value: o.Symbols, count: func() int { return len(o.Symbols) },
		keep: func(n int) { o.Symbols = o.Symbols[:n] },
	}}
}

// cutHint says what the cut left out, and how to see more.
func (o *getIncomeOut) cutHint() string {
	return "The symbols left out have the smallest net, or one that is not known; every other figure counts them. Fewer accounts, " +
		"or a shorter period, shows more."
}

// incomeFigures are the figures of a line, null, never 0, when not known.
type incomeFigures struct {
	Dividends       lookup.Money `json:"dividends"`
	Interest        lookup.Money `json:"interest"`
	InterestPaid    lookup.Money `json:"interest_paid"`
	Tax             lookup.Money `json:"tax"`
	Fees            lookup.Money `json:"fees"`
	TradeFees       lookup.Money `json:"trade_fees"`
	Net             lookup.Money `json:"net"`
	ReturnOfCapital lookup.Money `json:"return_of_capital"`
}

// An incomeAccount is an account's line, named as get_value_history names
// it.
type incomeAccount struct {
	accountRef
	StoreRef Ident `json:"store_ref"`
	incomeFigures
}

// An incomeMonth is a month's line.
type incomeMonth struct {
	Month Ident `json:"month"` // such as 2026-01
	incomeFigures
}

// An incomeSymbol is a symbol's line, an option's under its underlying;
// null is that of the rows that name none.
type incomeSymbol struct {
	Symbol *Ident `json:"symbol"`
	incomeFigures
}

// getIncome answers get_income: its days and accounts checked, then one
// read of the store.
func getIncome(ctx context.Context, c *call, in getIncomeIn) (getIncomeOut, error) {
	q, err := history.ReportQuery{From: nytime.Date(in.From), To: nytime.Date(in.To)}.Period(c.now)
	if err != nil {
		return getIncomeOut{}, c.failf(codeBadArgument, "from and to take New York dates, YYYY-MM-DD, and from is no later than to, "+
			"which is yesterday when left out or later.")
	}
	picked, err := c.storeAccountsOf(ctx, in.Accounts)
	if err != nil {
		return getIncomeOut{}, err
	}
	if len(in.Accounts) == 0 && len(picked) > 0 {
		if err := c.warnNotHeld(ctx, picked); err != nil {
			return getIncomeOut{}, err
		}
	}
	for _, a := range picked {
		q.Accounts = append(q.Accounts, a.storeRef)
	}
	c.valueStep("read")
	var r *history.IncomeReport
	newer := false
	err = c.store.read(ctx, func(sr *history.Reader) error {
		var err error
		r, err = sr.Income(ctx, q)
		newer = sr.NewerRules()
		return err
	})
	if err != nil {
		return getIncomeOut{}, c.valueTimedOut(ctx, c.storeError(err))
	}
	if newer {
		c.warn("store_newer_rules", "A newer schwabtx derived the local history; ask the user to update schwab-mcp to the same version.")
	}
	out := getIncomeOut{
		envelope: envelope{Source: sourceStore}, From: Date(r.From), To: Date(r.To), Total: incomeFiguresOf(r.Total),
		Accounts: []incomeAccount{}, Months: []incomeMonth{}, Symbols: []incomeSymbol{},
	}
	for _, a := range r.Accounts {
		i := slices.IndexFunc(picked, func(d dirAccount) bool { return d.storeID == a.ID })
		if i < 0 {
			// The read of an empty pick is of every account, so of one that
			// an import added since the pick.
			return getIncomeOut{}, c.failf(codeStoreBusy, "Another schwabtx added an account to the local history while this call read it. Try again shortly.")
		}
		out.Accounts = append(out.Accounts, incomeAccount{c.ref(picked[i]), Ident(picked[i].storeRef), incomeFiguresOf(a.Income)})
	}
	for _, g := range r.Months {
		out.Months = append(out.Months, incomeMonth{Ident(g.Name), incomeFiguresOf(g.Income)})
	}
	for _, g := range r.Symbols {
		out.Symbols = append(out.Symbols, incomeSymbol{identPtr(g.Name), incomeFiguresOf(g.Income)})
	}
	for _, w := range r.Warnings {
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
	return out, nil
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

// incomeFiguresOf returns in as the figures of a line.
func incomeFiguresOf(in history.Income) incomeFigures {
	of := func(i int) lookup.Money { return moneyCents(in[i].Value()) }
	return incomeFigures{
		Dividends: of(history.Dividends), Interest: of(history.Interest), InterestPaid: of(history.InterestPaid), Tax: of(history.Tax),
		Fees: of(history.Fees), TradeFees: of(history.TradeFees), Net: of(history.Net), ReturnOfCapital: of(history.ReturnOfCapital),
	}
}
