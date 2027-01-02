package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/dterei/schwab-mcp/internal/history"
)

// runIncome prints the income of accounts over a period, with its taxes and
// fees, by account, month and symbol, from the store (docs/store.md
// "Income").
func runIncome(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	return reportCommand[*history.IncomeReport]{
		name: "income",
		about: "Prints the dividends and interest that your accounts received over a period,\n" +
			"and the interest, taxes and fees that they paid, by account, month and symbol.",
		read: (*history.Store).Income, table: writeIncome, json: incomeJSON,
	}.run(ctx, args, stdout, stderr)
}

// writeIncome prints a report as one table, a line for each account, month
// and symbol and for the total, then what a - is, and the warnings.
func writeIncome(w io.Writer, r *history.IncomeReport) error {
	if len(r.Accounts) == 0 {
		_, err := fmt.Fprintln(w, r.Warnings[0].Line())
		return err
	}
	fmt.Fprintf(w, "income from %s to %s; money received is positive, money paid negative\n\n", r.From, r.To)
	cols := []column{{head: ""}}
	for _, name := range history.IncomeNames {
		cols = append(cols, column{head: name, right: true})
	}
	if !r.Total[history.ReturnOfCapital].Any() {
		cols = cols[:len(cols)-1]
	}
	var rows [][]string
	row := func(name string, in history.Income) {
		cells := []string{plainCell(name)}
		for _, s := range in[:len(cols)-1] {
			cells = append(cells, cents(s.Value()))
		}
		rows = append(rows, cells)
	}
	for _, a := range r.Accounts {
		row(a.Label, a.Income)
	}
	for _, groups := range [][]history.IncomeGroup{r.Months, r.Symbols} {
		if len(groups) > 0 {
			rows = append(rows, nil) // a blank line
		}
		for _, g := range groups {
			row(cmp.Or(g.Name, "no symbol"), g.Income)
		}
	}
	rows = append(rows, nil)
	row("total", r.Total)
	if err := writeTable(w, cols, rows); err != nil {
		return err
	}
	fmt.Fprintln(w, "\nnet is the sum of the known figures before it")
	writeReportWarnings(w, r.Warnings)
	return nil
}

// incomeJSON returns a report as -json prints it: money as dollars with two
// places, as numbers, null when it is not known; and a null symbol for the
// rows that name none. Its field names are documented in docs/store.md
// ("Income").
func incomeJSON(path string, r *history.IncomeReport) any {
	type figuresJSON struct {
		Dividends       *json.Number `json:"dividends"`
		Interest        *json.Number `json:"interest"`
		InterestPaid    *json.Number `json:"interest_paid"`
		Tax             *json.Number `json:"tax"`
		Fees            *json.Number `json:"fees"`
		TradeFees       *json.Number `json:"trade_fees"`
		Net             *json.Number `json:"net"`
		ReturnOfCapital *json.Number `json:"return_of_capital"`
	}
	type accountJSON struct {
		ID      int64  `json:"account_id"`
		Account string `json:"account"`
		Label   string `json:"label"`
		figuresJSON
	}
	type monthJSON struct {
		Month string `json:"month"`
		figuresJSON
	}
	type symbolJSON struct {
		Symbol *string `json:"symbol"`
		figuresJSON
	}
	figures := func(in history.Income) figuresJSON {
		of := func(i int) *json.Number { return dollars(in[i].Value()) }
		return figuresJSON{
			Dividends: of(history.Dividends), Interest: of(history.Interest), InterestPaid: of(history.InterestPaid),
			Tax: of(history.Tax), Fees: of(history.Fees), TradeFees: of(history.TradeFees), Net: of(history.Net),
			ReturnOfCapital: of(history.ReturnOfCapital),
		}
	}
	out := struct {
		From     string              `json:"from"`
		To       string              `json:"to"`
		Total    figuresJSON         `json:"total"`
		Accounts []accountJSON       `json:"accounts"`
		Months   []monthJSON         `json:"months"`
		Symbols  []symbolJSON        `json:"symbols"`
		Warnings []reportWarningJSON `json:"warnings"`
	}{
		From: string(r.From), To: string(r.To), Total: figures(r.Total),
		Accounts: []accountJSON{}, Months: []monthJSON{}, Symbols: []symbolJSON{}, Warnings: reportWarningsJSON(path, r.Warnings),
	}
	for _, a := range r.Accounts {
		out.Accounts = append(out.Accounts, accountJSON{a.ID, a.Masked, a.Label, figures(a.Income)})
	}
	for _, g := range r.Months {
		out.Months = append(out.Months, monthJSON{g.Name, figures(g.Income)})
	}
	for _, g := range r.Symbols {
		out.Symbols = append(out.Symbols, symbolJSON{orNull(g.Name), figures(g.Income)})
	}
	return out
}
