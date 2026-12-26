package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"

	"github.com/dterei/schwab-mcp/internal/history"
)

// runGains prints the gains that accounts realized over a period, by
// account, term and symbol, from the store (docs/store.md "Realized gains").
func runGains(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	return reportCommand[*history.GainsReport]{
		name: "gains",
		about: "Prints the gains that your accounts realized on the lots closed over a period, by\n" +
			"account, term and symbol, from the Realized Gain/Loss exports that you imported.",
		read: (*history.Store).Gains, table: writeGains, json: gainsJSON,
	}.run(ctx, args, stdout, stderr)
}

// termNames name the terms of a report's table.
var termNames = map[string]string{"short": "short term", "long": "long term", "not_said": "term not said"}

// writeGains prints a report as one table, a line for each account, term and
// symbol and for the total, then what a gain and a - are, and the warnings.
func writeGains(w io.Writer, r *history.GainsReport) error {
	if len(r.Accounts) == 0 {
		_, err := fmt.Fprintln(w, r.Warnings[0].Line())
		return err
	}
	fmt.Fprintf(w, "realized gains of the lots closed from %s to %s\n\n", r.From, r.To)
	cols := []column{{head: ""}}
	for _, name := range []string{"lots", "not known", "proceeds", "cost", "disallowed", "gain"} {
		cols = append(cols, column{head: name, right: true})
	}
	var rows [][]string
	row := func(name string, g history.Gains) {
		rows = append(rows, []string{
			plainCell(name), strconv.Itoa(g.Lots), strconv.Itoa(g.NotKnown), cents(g.Proceeds.Value()), cents(g.Cost.Value()),
			cents(g.DisallowedLoss.Value()), cents(g.Gain.Value()),
		})
	}
	for _, a := range r.Accounts {
		row(a.Label, a.Gains)
	}
	if len(r.Terms) > 0 {
		rows = append(rows, nil) // a blank line
	}
	for _, g := range r.Terms {
		row(termNames[g.Name], g.Gains)
	}
	if len(r.Symbols) > 0 {
		rows = append(rows, nil)
	}
	for _, g := range r.Symbols {
		row(cmp.Or(g.Name, "no symbol"), g.Gains)
	}
	rows = append(rows, nil)
	row("total", r.Total)
	if err := writeTable(w, cols, rows); err != nil {
		return err
	}
	fmt.Fprintln(w, "\ngain is proceeds less cost, plus the loss that wash sales disallow; a lot not known is in no sum")
	writeReportWarnings(w, r.Warnings)
	return nil
}

// gainsJSON returns a report as -json prints it: money as dollars with two
// places, as numbers, null when it is not known; and a null symbol for the
// lots that name none. Its field names are documented in docs/store.md
// ("Realized gains").
func gainsJSON(path string, r *history.GainsReport) any {
	type figuresJSON struct {
		Lots           int          `json:"lots"`
		NotKnown       int          `json:"lots_not_known"`
		Proceeds       *json.Number `json:"proceeds"`
		Cost           *json.Number `json:"cost"`
		DisallowedLoss *json.Number `json:"disallowed_loss"`
		Gain           *json.Number `json:"gain"`
	}
	type accountJSON struct {
		ID      int64  `json:"account_id"`
		Account string `json:"account"`
		Label   string `json:"label"`
		figuresJSON
	}
	type termJSON struct {
		Term string `json:"term"`
		figuresJSON
	}
	type symbolJSON struct {
		Symbol *string `json:"symbol"`
		figuresJSON
	}
	figures := func(g history.Gains) figuresJSON {
		return figuresJSON{
			Lots: g.Lots, NotKnown: g.NotKnown, Proceeds: dollars(g.Proceeds.Value()), Cost: dollars(g.Cost.Value()),
			DisallowedLoss: dollars(g.DisallowedLoss.Value()), Gain: dollars(g.Gain.Value()),
		}
	}
	out := struct {
		From     string              `json:"from"`
		To       string              `json:"to"`
		Total    figuresJSON         `json:"total"`
		Accounts []accountJSON       `json:"accounts"`
		Terms    []termJSON          `json:"terms"`
		Symbols  []symbolJSON        `json:"symbols"`
		Warnings []reportWarningJSON `json:"warnings"`
	}{
		From: string(r.From), To: string(r.To), Total: figures(r.Total),
		Accounts: []accountJSON{}, Terms: []termJSON{}, Symbols: []symbolJSON{}, Warnings: reportWarningsJSON(path, r.Warnings),
	}
	for _, a := range r.Accounts {
		out.Accounts = append(out.Accounts, accountJSON{a.ID, a.Masked, a.Label, figures(a.Gains)})
	}
	for _, g := range r.Terms {
		out.Terms = append(out.Terms, termJSON{g.Name, figures(g.Gains)})
	}
	for _, g := range r.Symbols {
		out.Symbols = append(out.Symbols, symbolJSON{orNull(g.Name), figures(g.Gains)})
	}
	return out
}
