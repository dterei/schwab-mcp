package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/dterei/schwab-mcp/internal/history"
)

// runFlows prints the external cash flows of accounts, from the store
// (docs/store.md "Cash flows"): what came into each account from outside
// it, or left it, and the set's total, in which a journal between two of
// its accounts on one day that nets with its other side cancels; then what
// a return over those days should say.
func runFlows(ctx context.Context, args []string, stdout, stderr io.Writer) (err error) {
	fl := flag.NewFlagSet("schwabtx flows", flag.ContinueOnError)
	fl.SetOutput(stderr)
	store := storeFlag(fl)
	account := fl.String("account", "", "only these accounts, comma-separated: A and its number in the store, the last digits of its number, or its nickname (default: all)")
	from := fl.String("from", "", "only flows of this day or later (YYYY-MM-DD or MM/DD/YYYY)")
	to := fl.String("to", "", "only flows of this day or earlier")
	asJSON := fl.Bool("json", false, "print the flows and warnings as JSON")
	fl.Usage = func() {
		fmt.Fprint(fl.Output(), "Usage of schwabtx flows:\n\n  schwabtx flows [flags]\n\nPrints the external cash flows of "+
			"your accounts: deposits, withdrawals, shares moved in\nor out, and journals between accounts, which cancel in "+
			"the total when both\nare in it on one day and net. Trades, income, fees and taxes are no flows.\n\n")
		fl.PrintDefaults()
	}
	rest, err := parseInterspersed(fl, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return fmt.Errorf("unexpected argument %q", plainCell(rest[0]))
	}
	q := history.FlowQuery{}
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
	path, err := storePath(*store)
	if err != nil {
		return err
	}
	defer func() { err = errorWithStore(path, err) }()
	s, err := openStore(ctx, path, stderr)
	if err != nil {
		return err
	}
	r, err := s.Flows(ctx, q)
	if cerr := s.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if *asJSON {
		return writeFlowsJSON(stdout, r)
	}
	writeFlows(stdout, r)
	return nil
}

// writeFlows prints a report's flows as a table, each account's sums, the
// set's, and the warnings.
func writeFlows(w io.Writer, r *history.FlowReport) {
	labels := map[int64]string{}
	for _, a := range r.Accounts {
		labels[a.ID] = a.Label
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight|tabwriter.Debug)
	fmt.Fprintln(tw, "day\taccount\tref\tcategory\tamount\tshares\tin the total\tdescription\t")
	for _, f := range r.Flows {
		amount, total := "-", "yes"
		if f.Cents != nil {
			amount = money(*f.Cents)
		}
		var shares []string
		for _, s := range f.Shares {
			quantity := "?"
			if s.QuantityMicros != nil {
				quantity = quantityText(*s.QuantityMicros)
			}
			shares = append(shares, quantity+" "+plainCell(s.Symbol))
		}
		if f.Internal {
			total = "no, with " + f.PairRef
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t\n", f.Day, plainCell(f.Account), f.Ref, f.Category, amount,
			strings.Join(shares, ", "), total, plainCell(f.Description))
	}
	_ = tw.Flush()
	fmt.Fprintln(w)
	for _, a := range r.Accounts {
		fmt.Fprintf(w, "%s: in %s, out %s", plainCell(a.Label), money(a.Inflow), money(a.Outflow))
		if a.Unknown > 0 {
			fmt.Fprintf(w, ", and %s of unknown value", plural(a.Unknown, "flow"))
		}
		fmt.Fprintln(w)
	}
	fmt.Fprintf(w, "total: in %s, out %s\n", money(r.Inflow), money(r.Outflow))
	if r.Waiting > 0 {
		fmt.Fprintf(w, "%s waiting for you (schwabtx status -review) hold no flow yet\n", plural(r.Waiting, "file transaction"))
	}
	if len(r.Warnings) > 0 {
		fmt.Fprintf(w, "\nwarnings (%d)\n", len(r.Warnings))
		for _, x := range r.Warnings {
			fmt.Fprintln(w, "  "+plainCell(x.Line(labels[x.AccountID])))
		}
	}
}

// money writes cents as dollars with two places.
func money(c int64) string {
	sign := ""
	if c < 0 {
		sign, c = "-", -c
	}
	return fmt.Sprintf("%s%d.%02d", sign, c/100, c%100)
}

// quantityText writes millionths as a decimal without trailing zeros.
func quantityText(m int64) string {
	sign := ""
	if m < 0 {
		sign, m = "-", -m
	}
	frac := strings.TrimRight(fmt.Sprintf("%06d", m%1_000_000), "0")
	if frac == "" {
		return fmt.Sprintf("%s%d", sign, m/1_000_000)
	}
	return fmt.Sprintf("%s%d.%s", sign, m/1_000_000, frac)
}

// writeFlowsJSON prints a report as JSON: money as dollars with two
// places, from cents, as numbers; each flow's cash besides its shares,
// null when its amount is not known; and its shares as a list, empty for
// cash, each with its instrument's id and a quantity null when the store
// could not read it exactly.
func writeFlowsJSON(w io.Writer, r *history.FlowReport) error {
	type shares struct {
		Symbol      string       `json:"symbol"`
		SecurityKey string       `json:"security_key"`
		Instrument  string       `json:"instrument"`
		Quantity    *json.Number `json:"quantity"`
		Price       *float64     `json:"price"`
	}
	type flowJSON struct {
		Account     string       `json:"account"`
		AccountID   int64        `json:"account_id"`
		Ref         string       `json:"ref"`
		Day         string       `json:"day"`
		Category    string       `json:"category"`
		Kind        string       `json:"kind"`
		Description string       `json:"description"`
		Amount      *json.Number `json:"amount"`
		Cash        *json.Number `json:"cash"`
		Shares      []shares     `json:"shares"`
		PairRef     string       `json:"pair_ref,omitempty"`
		PairAccount int64        `json:"pair_account_id,omitempty"`
		InTotal     bool         `json:"in_total"`
	}
	type accountJSON struct {
		ID       int64       `json:"account_id"`
		Account  string      `json:"account"`
		Label    string      `json:"label"`
		Inflow   json.Number `json:"inflow"`
		Outflow  json.Number `json:"outflow"`
		Unknown  int         `json:"unknown"`
		Nickname string      `json:"nickname,omitempty"`
	}
	type warningJSON struct {
		AccountID int64        `json:"account_id"`
		Ref       string       `json:"ref,omitempty"`
		Day       string       `json:"day,omitempty"`
		From      string       `json:"from,omitempty"`
		To        string       `json:"to,omitempty"`
		Code      string       `json:"code"`
		Text      string       `json:"text"`
		Amount    *json.Number `json:"amount,omitempty"`
	}
	out := struct {
		From     string        `json:"from,omitempty"`
		To       string        `json:"to,omitempty"`
		Accounts []accountJSON `json:"accounts"`
		Flows    []flowJSON    `json:"flows"`
		Inflow   json.Number   `json:"inflow"`
		Outflow  json.Number   `json:"outflow"`
		Waiting  int           `json:"waiting"`
		Warnings []warningJSON `json:"warnings"`
	}{
		From: string(r.From), To: string(r.To), Accounts: []accountJSON{}, Flows: []flowJSON{}, Warnings: []warningJSON{},
		Inflow: json.Number(money(r.Inflow)), Outflow: json.Number(money(r.Outflow)), Waiting: r.Waiting,
	}
	cents := func(c *int64) *json.Number {
		if c == nil {
			return nil
		}
		n := json.Number(money(*c))
		return &n
	}
	for _, a := range r.Accounts {
		out.Accounts = append(out.Accounts, accountJSON{
			ID: a.ID, Account: a.Masked, Label: a.Label, Inflow: json.Number(money(a.Inflow)),
			Outflow: json.Number(money(a.Outflow)), Unknown: a.Unknown, Nickname: a.Nickname,
		})
	}
	for _, f := range r.Flows {
		j := flowJSON{
			Account: f.Account, AccountID: f.AccountID, Ref: f.Ref, Day: string(f.Day), Category: f.Category,
			Kind: f.Kind, Description: f.Description, Amount: cents(f.Cents), Cash: cents(f.CashCents), PairRef: f.PairRef,
			PairAccount: f.PairAccountID, InTotal: !f.Internal, Shares: []shares{},
		}
		for _, s := range f.Shares {
			var quantity *json.Number
			if s.QuantityMicros != nil {
				n := json.Number(quantityText(*s.QuantityMicros))
				quantity = &n
			}
			j.Shares = append(j.Shares, shares{
				Symbol: s.Symbol, SecurityKey: s.SecurityKey, Instrument: s.Instrument, Quantity: quantity, Price: s.Price,
			})
		}
		out.Flows = append(out.Flows, j)
	}
	for _, x := range r.Warnings {
		out.Warnings = append(out.Warnings, warningJSON{
			AccountID: x.AccountID, Ref: x.Ref, Day: string(x.Day),
			From: string(x.From), To: string(x.To), Code: x.Code, Text: x.Text, Amount: cents(x.Cents),
		})
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}
