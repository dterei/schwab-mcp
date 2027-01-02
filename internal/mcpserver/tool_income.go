package mcpserver

import (
	"context"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/lookup"
)

// get_income gives the income of a period as schwabtx income adds it up.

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
	args: reportArgs,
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
func (o *getIncomeOut) lists() []cuttable { return symbolsCut(&o.Symbols) }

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

// getIncome answers get_income.
func getIncome(ctx context.Context, c *call, in reportIn) (getIncomeOut, error) {
	r, picked, err := readReport(ctx, c, in, (*history.Reader).Income)
	if err != nil {
		return getIncomeOut{}, err
	}
	out := getIncomeOut{
		envelope: envelope{Source: sourceStore}, From: Date(r.From), To: Date(r.To), Total: incomeFiguresOf(r.Total),
		Accounts: []incomeAccount{}, Months: []incomeMonth{}, Symbols: []incomeSymbol{},
	}
	for _, a := range r.Accounts {
		d, err := c.reportAccount(picked, a.ID)
		if err != nil {
			return getIncomeOut{}, err
		}
		out.Accounts = append(out.Accounts, incomeAccount{c.ref(d), Ident(d.storeRef), incomeFiguresOf(a.Income)})
	}
	for _, g := range r.Months {
		out.Months = append(out.Months, incomeMonth{Ident(g.Name), incomeFiguresOf(g.Income)})
	}
	for _, g := range r.Symbols {
		out.Symbols = append(out.Symbols, incomeSymbol{identPtr(g.Name), incomeFiguresOf(g.Income)})
	}
	c.warnReport(r.Warnings)
	return out, nil
}

// incomeFiguresOf returns in as the figures of a line.
func incomeFiguresOf(in history.Income) incomeFigures {
	of := func(i int) lookup.Money { return moneyCents(in[i].Value()) }
	return incomeFigures{
		Dividends: of(history.Dividends), Interest: of(history.Interest), InterestPaid: of(history.InterestPaid), Tax: of(history.Tax),
		Fees: of(history.Fees), TradeFees: of(history.TradeFees), Net: of(history.Net), ReturnOfCapital: of(history.ReturnOfCapital),
	}
}
