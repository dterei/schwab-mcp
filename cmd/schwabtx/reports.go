package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/mask"
)

// A reportCommand is a command that prints a report R of the store over a
// period.
type reportCommand[R any] struct {
	name, about string // about says in its usage what it prints
	read        func(*history.Store, context.Context, history.ReportQuery) (R, error)
	table       func(io.Writer, R) error
	json        func(path string, r R) any // what -json prints, for the store at path
}

// run runs the command with args.
func (c reportCommand[R]) run(ctx context.Context, args []string, stdout, stderr io.Writer) (err error) {
	fl := flag.NewFlagSet("schwabtx "+c.name, flag.ContinueOnError)
	fl.SetOutput(stderr)
	store := storeFlag(fl)
	account := fl.String("account", "", "only these accounts, comma-separated: A and its number in the store, the last digits of its number, or its nickname (default: all)")
	from := fl.String("from", "", "the first day (YYYY-MM-DD or MM/DD/YYYY; default: 1 January of the last day's year)")
	to := fl.String("to", "", "the last day (default: yesterday; a later day is taken as yesterday)")
	asJSON := fl.Bool("json", false, "print the figures and warnings as JSON")
	fl.Usage = func() {
		fmt.Fprintf(fl.Output(), "Usage of schwabtx %s:\n\n  schwabtx %[1]s [flags]\n\n%s\nIt reads the store only.\n\n", c.name, c.about)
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
	r, err := c.read(s, ctx, q)
	if cerr := s.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		return enc.Encode(c.json(path, r))
	}
	var b strings.Builder
	if err := c.table(&b, r); err != nil {
		return err
	}
	_, err = io.WriteString(stdout, withStore(path, b.String()))
	return err
}

// writeReportWarnings prints the warnings under a report's table, if any,
// after what a - in it is.
func writeReportWarnings(w io.Writer, warnings []history.ReportWarning) {
	if len(warnings) == 0 {
		return
	}
	fmt.Fprintf(w, "- means not known; the warnings say why\n\nwarnings (%d)\n", len(warnings))
	for _, x := range warnings {
		fmt.Fprintln(w, "  "+plainCell(x.Line()))
	}
}

// A reportWarningJSON is a report's warning as -json prints it.
type reportWarningJSON struct {
	AccountID int64    `json:"account_id,omitempty"`
	Code      string   `json:"code"`
	From      string   `json:"from,omitempty"`
	To        string   `json:"to,omitempty"`
	Refs      []string `json:"refs"`
	Text      string   `json:"text"`
}

// reportWarningsJSON returns warnings as -json prints them: a command in
// one names the store at path with -store, as withStore writes it.
func reportWarningsJSON(path string, warnings []history.ReportWarning) []reportWarningJSON {
	out := []reportWarningJSON{}
	for _, x := range warnings {
		out = append(out, reportWarningJSON{
			AccountID: x.AccountID, Code: x.Code, From: string(x.From), To: string(x.To), Refs: strs(x.Refs), Text: withStore(path, x.Text),
		})
	}
	return out
}

// orNull returns a symbol, or nil, which JSON writes as null, for none.
func orNull(symbol string) *string {
	if symbol == "" {
		return nil
	}
	return &symbol
}
