package main

import (
	"cmp"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/mask"
)

// runIncome prints the income of accounts over a period, with its taxes and
// fees, by account, month and symbol, from the store (docs/store.md
// "Income").
func runIncome(ctx context.Context, args []string, stdout, stderr io.Writer) (err error) {
	fl := flag.NewFlagSet("schwabtx income", flag.ContinueOnError)
	fl.SetOutput(stderr)
	store := storeFlag(fl)
	account := fl.String("account", "", "only these accounts, comma-separated: A and its number in the store, the last digits of its number, or its nickname (default: all)")
	from := fl.String("from", "", "the first day (YYYY-MM-DD or MM/DD/YYYY; default: 1 January of the last day's year)")
	to := fl.String("to", "", "the last day (default: yesterday; a later day is taken as yesterday)")
	asJSON := fl.Bool("json", false, "print the figures and warnings as JSON")
	fl.Usage = func() {
		fmt.Fprint(fl.Output(), "Usage of schwabtx income:\n\n  schwabtx income [flags]\n\nPrints the dividends and interest that your "+
			"accounts received over a period,\nand the interest, taxes and fees that they paid, by account, month and symbol.\n"+
			"It reads the store only.\n\n")
		fl.PrintDefaults()
	}
	rest, err := parseInterspersed(fl, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return fmt.Errorf("unexpected argument %q", plainCell(mask.Text(rest[0])))
	}
	var q history.ReportQuery
	for a := range strings.SplitSeq(*account, ",") {
		if a = strings.TrimSpace(a); a != "" {
			q.Accounts = append(q.Accounts, a)
		}
	}
	if q.From, err = parseDay("-from", *from); err != nil {
		return err
	}
	if q.To, err = parseDay("-to", *to); err != nil {
		return err
	}
	if q, err = q.Period(timeNow()); err != nil {
		return err
	}
	path, err := storePath(*store)
	if err != nil {
		return err
	}
	defer func() { err = errorWithStore(path, err) }()
	s, err := openStore(ctx, path, stderr)
	if err != nil {
		return err
	}
	r, err := s.Income(ctx, q)
	if cerr := s.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if *asJSON {
		return writeIncomeJSON(stdout, path, r)
	}
	var b strings.Builder
	if err := writeIncome(&b, r); err != nil {
		return err
	}
	_, err = io.WriteString(stdout, withStore(path, b.String()))
	return err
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
	if len(r.Warnings) > 0 {
		fmt.Fprintf(w, "- means not known; the warnings say why\n\nwarnings (%d)\n", len(r.Warnings))
		for _, x := range r.Warnings {
			fmt.Fprintln(w, "  "+plainCell(x.Line()))
		}
	}
	return nil
}

// writeIncomeJSON prints a report as JSON: money as dollars with two
// places, as numbers, null when it is not known; and a null symbol for the
// rows that name none. A command in a warning names the store at path with
// -store, as withStore writes it. Its field names are documented in
// docs/store.md ("Income").
func writeIncomeJSON(w io.Writer, path string, r *history.IncomeReport) error {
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
	type warningJSON struct {
		AccountID int64    `json:"account_id,omitempty"`
		Code      string   `json:"code"`
		From      string   `json:"from,omitempty"`
		To        string   `json:"to,omitempty"`
		Refs      []string `json:"refs"`
		Text      string   `json:"text"`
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
		From     string        `json:"from"`
		To       string        `json:"to"`
		Total    figuresJSON   `json:"total"`
		Accounts []accountJSON `json:"accounts"`
		Months   []monthJSON   `json:"months"`
		Symbols  []symbolJSON  `json:"symbols"`
		Warnings []warningJSON `json:"warnings"`
	}{
		From: string(r.From), To: string(r.To), Total: figures(r.Total),
		Accounts: []accountJSON{}, Months: []monthJSON{}, Symbols: []symbolJSON{}, Warnings: []warningJSON{},
	}
	for _, a := range r.Accounts {
		out.Accounts = append(out.Accounts, accountJSON{a.ID, a.Masked, a.Label, figures(a.Income)})
	}
	for _, g := range r.Months {
		out.Months = append(out.Months, monthJSON{g.Name, figures(g.Income)})
	}
	for _, g := range r.Symbols {
		symbol := &g.Name
		if g.Name == "" {
			symbol = nil
		}
		out.Symbols = append(out.Symbols, symbolJSON{symbol, figures(g.Income)})
	}
	for _, x := range r.Warnings {
		out.Warnings = append(out.Warnings, warningJSON{
			AccountID: x.AccountID, Code: x.Code, From: string(x.From), To: string(x.To), Refs: strs(x.Refs), Text: withStore(path, x.Text),
		})
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}
