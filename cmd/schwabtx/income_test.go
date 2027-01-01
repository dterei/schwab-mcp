package main

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
)

// incomeStore makes the store of income's tests in dir: the history of
// ...135 ends on 2026-07-05, and that of ...398 is whole.
func incomeStore(t *testing.T, dir string) {
	t.Helper()
	cash := func(day, action, symbol, amount string) historyRow {
		return historyRow{day, action, symbol, symbol + " NAME", "", "", "", amount}
	}
	mustRun(t, "import", "-account", "29470135", "-all-types",
		writeFile(t, dir, "Individual_XXX135_Transactions_20260706-104500.json", historyJSON("01/01/2026", "07/05/2026",
			historyRow{"06/22/2026", "Sell to Close", "VTI 07/17/2026 330.00 C", "CALL", "1", "$2.00", "$0.65", "$199.35"},
			cash("07/01/2026 as of 06/29/2026", "Credit Interest", "", "$0.50"), cash("06/25/2026", "Cash Dividend", "VTI", "$70.00"),
			cash("06/25/2026", "NRA Tax Adj", "VTI", "-$21.00"), cash("03/30/2026", "Credit Interest", "", "$0.45"),
			cash("03/26/2026", "Cash Dividend", "VTI", "$70.00"), cash("03/26/2026", "NRA Tax Adj", "VTI", "-$21.00"),
			cash("01/29/2026", "Credit Interest", "", "$0.40"), cash("01/08/2026", "Cash Dividend", "VTI", "$60.00"),
			cash("01/08/2026", "NRA Tax Adj", "VTI", "-$18.00"))))
	raw := func(id int, day, status, text string, amount int) string {
		return fmt.Sprintf(`{"activityId":%d,"time":"%sT19:30:00+0000","accountNumber":"61803398","type":"DIVIDEND_OR_INTEREST",`+
			`"status":%q,"tradeDate":"%sT04:00:00+0000","netAmount":%d,"description":%q,"transferItems":[]}`, id, day, status, day, amount, text)
	}
	mustRun(t, "import", "-account", "61803398", "-all-types",
		// The API's row of the return of capital, whose wording no rule
		// knows, counts in place of the History row; its row of a dividend
		// is invalid, so that neither row counts; and the API lacks the
		// History row between the two, which waits as well.
		writeFile(t, dir, "transactions.json", cliJSON(t, raw(1001, "2026-05-12", "VALID", "Return of Capital~VFND", 9),
			raw(1002, "2026-05-18", "INVALID", "Ordinary Dividend~XYZ", 12))),
		// The trade, which the export lacks, is in a file of its own, as one
		// of all three would say that the API lacks the History rows between
		// them.
		writeFile(t, dir, "transactions-2.json", cliJSON(t, `{"activityId":1003,"time":"2026-09-01T19:30:00+0000","accountNumber":"61803398",`+
			`"type":"TRADE","status":"VALID","tradeDate":"2026-09-01T04:00:00+0000","netAmount":-100.65,"transferItems":[`+
			`{"instrument":{"assetType":"CURRENCY","symbol":"CURRENCY_USD","instrumentId":1},"amount":0.65,"cost":-0.65,"feeType":"COMMISSION"},`+
			`{"instrument":{"assetType":"OPTION","symbol":"ABCD  261016P00040000","instrumentId":2,"underlyingSymbol":"ABCD"},`+
			`"amount":1,"cost":-100,"price":1,"positionEffect":"CLOSING"}]}`)),
		writeFile(t, dir, "Options_XXX398_Transactions_20261008-104600.json", historyJSON("01/01/2026", "10/08/2026",
			cash("06/29/2026", "Margin Interest", "", "-$2.79"), cash("06/12/2026", "Wire Fee", "", "-$25.00"),
			cash("06/04/2026", "Cash Dividend", "BND", "$60.00"), cash("06/04/2026", "NRA Tax Adj", "BND", "-$18.00"),
			cash("05/18/2026", "Cash Dividend", "XYZ", "$12.00"), cash("05/15/2026", "Special Dividend", "XYZ", "$3.00"),
			cash("05/12/2026", "Return Of Capital", "VFND", "$9.00"),
			cash("03/30/2026", "Margin Interest", "", "-$3.21"), cash("03/16/2026", "ADR Mgmt Fee", "XYZ", "-$0.10"),
			cash("03/05/2026", "Cash Dividend", "BND", "$50.00"), cash("03/05/2026", "NRA Tax Adj", "BND", "-$15.00"),
			historyRow{"01/12/2026", "Buy to Open", "XYZ 06/19/2026 15.00 C", "CALL", "2", "$0.75", "$1.30", "-$151.30"},
			cash("01/06/2026", "Cash Dividend", "BND", "$40.00"), cash("01/06/2026", "NRA Tax Adj", "BND", "-$12.00"))))
}

// schwabtx income prints the store's income, every figure under its head,
// and -json gives the same; docs/store.md shows what it prints. No figure
// is 0.00 for want of rows, neither in a store without an account nor over
// days that a row without a date may be of. What you settled is in no
// warning, and a command in one names a store that is not the default one.
func TestIncome(t *testing.T) {
	offline(t)
	store := newStoreFile(t)
	for args, want := range map[string]string{
		"61803398":         `unexpected argument "...398"`,
		"-from 2026-02-30": `-from "...230" is not a date: give YYYY-MM-DD or MM/DD/YYYY`,
		"-to 2026-02-30":   `-to "...230" is not a date: give YYYY-MM-DD or MM/DD/YYYY`,
		"-account 999":     `no account in the store matches -account "999"`,
		"-from 10/08/2026": "-from 2026-10-08 is after the last day, 2026-10-07",
	} {
		if out, _, err := runTx(t, append([]string{"income"}, strings.Fields(args)...)...); err == nil || err.Error() != want || out != "" {
			t.Errorf("income %s: %v, printed %q; want %s", args, err, out, want)
		}
	}
	const none = "the store holds no account yet; schwabtx import adds the accounts of a snapshot or an export"
	if out, _ := mustRun(t, "income"); out != none+"\n" {
		t.Errorf("income of a store without an account printed %q", out)
	}
	js, _ := mustRun(t, "income", "-json")
	want := []string{"2026-01-01 2026-10-07", "total" + strings.Repeat(" -", 8), "? no_account ? ? [] " + none}
	if got := incomeLines(t, js); !slices.Equal(got, want) {
		t.Errorf("income -json of a store without an account gives %q", got)
	}

	dir := t.TempDir()
	incomeStore(t, dir)
	const table = `
               dividends  interest  interest paid      tax    fees  trade fees     net  return of capital
Schwab ...135     200.00      1.35              -   -60.00       -       -0.65  140.70                  -
Schwab ...398     150.00      0.00          -6.00   -45.00  -25.10       -1.95   71.95               9.00

2026-01           100.00      0.40           0.00   -30.00    0.00       -1.30   69.10               0.00
2026-02             0.00      0.00           0.00     0.00    0.00        0.00    0.00               0.00
2026-03           120.00      0.45          -3.21   -36.00   -0.10        0.00   81.14               0.00
2026-04             0.00      0.00           0.00     0.00    0.00        0.00    0.00               0.00
2026-05                -      0.00           0.00     0.00    0.00        0.00       -               9.00
2026-06           130.00      0.50          -2.79   -39.00  -25.00       -0.65   63.06               0.00
2026-07                -         -              -        -       -           -       -                  -
2026-08                -         -              -        -       -           -       -                  -
2026-09                -         -              -        -       -       -0.65   -0.65                  -
2026-10                -         -              -        -       -           -       -                  -

VTI               200.00         -              -   -60.00       -       -0.65  139.35                  -
BND               150.00         -              -   -45.00       -           -  105.00                  -
no symbol              -      1.35          -6.00        -  -25.00           -  -29.65                  -
XYZ                    -         -              -        -   -0.10       -1.30   -1.40                  -
ABCD                   -         -              -        -       -       -0.65   -0.65                  -
VFND                   -         -              -        -       -           -       -               9.00

total             350.00      1.35          -6.00  -105.00  -25.10       -2.60  212.65               9.00
`
	const missing = "no complete History export covers 2026-07-06 to 2026-10-07, so rows of those days, or late ones of the 5 days before, " +
		"may be missing: export as JSON from the last transaction before them on, every type and no symbol, then schwabtx import -all-types FILE"
	const waiting = "waiting for your decision, so in no figure (schwabtx status -review): dividends 15.00 (C03651202.6, C03651202.5)"
	const differ = "counted, though your sources disagree about them (schwabtx status -review -all): trade fees -0.65 (T1003)"
	if out, _ := mustRun(t, "income"); out != "income from 2026-01-01 to 2026-10-07; money received is positive, money paid negative\n"+table+`
net is the sum of the known figures before it
- means not known; the warnings say why

warnings (3)
  Schwab ...135: `+missing+`
  Schwab ...398: `+waiting+`
  Schwab ...398: `+differ+"\n" {
		t.Errorf("income:\n%s", out)
	}
	js, _ = mustRun(t, "income", "-json", "-account", "A1, A2")
	want = want[:1]
	for _, line := range strings.Split(table, "\n")[2:] {
		if line != "" {
			want = append(want, strings.Join(strings.Fields(strings.Replace(line, "no symbol", "-", 1)), " "))
		}
	}
	want[1], want[2] = "1 ...135 "+want[1], "2 ...398 "+want[2]
	want = append(want, "1 not_whole 2026-07-06 2026-10-07 [] "+missing, "2 waiting_row ? ? [C03651202.6 C03651202.5] "+waiting,
		"2 sources_differ ? ? [T1003] "+differ)
	if got := incomeLines(t, js); !slices.Equal(got, want) {
		t.Errorf("income -json gives\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	doc, err := os.ReadFile(filepath.Join("..", "..", "docs", "store.md"))
	if err != nil {
		t.Fatal(err)
	}
	out, _ := mustRun(t, "income", "-account", "A1", "-from", "2026-06-01", "-to", "2026-07-31")
	if !slices.Contains(fencedBlocks(strings.ReplaceAll(string(doc), "\r\n", "\n")), out) {
		t.Errorf("docs/store.md does not show what income prints of ...135 from June to July:\n%s", out)
	}

	// A row without a date may be of any day of its file, and of any at all
	// when the file is a CSV without another row.
	undated := historyRow{"", "Cash Dividend", "VTI", "VTI NAME", "", "", "", "$70.00"}
	mustRun(t, "import", "-all-types",
		writeFile(t, dir, "Individual_XXX135_Transactions_20261008-104500.json", historyJSON("07/01/2026", "10/08/2026",
			undated, historyRow{"07/02/2026", "Return Of Capital", "VFND", "VFND NAME", "", "", "", "$1.005"}, // no whole cents
			historyRow{"07/01/2026 as of 06/29/2026", "Credit Interest", "", " NAME", "", "", "", "$0.50"})),
		writeFile(t, dir, "Options_XXX398_Transactions_20261008-104700.csv", historyCSV(undated)))
	const without = ": rows without a date, which may be of these days, so in no figure: export the file's days again, import that, " +
		"then schwabtx import -forget REF: "
	if out, _ := mustRun(t, "income", "-from", "2026-07-01"); strings.Contains(out, "0.00") || !strings.Contains(out, "  return of capital\n") ||
		!strings.Contains(out, "\nwarnings (4)\n  Schwab ...135"+without+"F3181b913\n") || !strings.Contains(out, "\n  Schwab ...398"+without+"Ff1484707\n") {
		t.Errorf("income of days that a row without a date may be of:\n%s", out)
	}
	if out, _ := mustRun(t, "income", "-account", "A1", "-to", "2026-06-30"); !strings.Contains(out, " 140.70\n") ||
		!strings.HasSuffix(out, "\n\nnet is the sum of the known figures before it\n") {
		t.Errorf("income of the days before the file's, which are whole:\n%s", out)
	}
	mustRun(t, "import", "-forget", "F3181b913")
	mustRun(t, "edit", "C03651202.6", "-count", "no")

	t.Setenv("SCHWAB_STORE_FILE", filepath.Join(dir, "other.db"))
	for _, format := range []string{"-json=false", "-json"} {
		if out, _ := mustRun(t, "income", format, "-store", store); !strings.Contains(out, "(schwabtx status -store ") {
			t.Errorf("income %s of a store that is not the default one does not name it:\n%s", format, out)
		} else if strings.Contains(out, "F3181b913") || !strings.Contains(out, "dividends 12.00 (C03651202.5)") {
			t.Errorf("income %s names a file that you forgot, or a row that you said does not count:\n%s", format, out)
		}
	}
}

// incomeLines returns what income -json printed as lines, null as - and a
// field left out as ?: the days; the table's lines, with one space between
// their cells, an account's after its id and number; and each warning's.
func incomeLines(t *testing.T, js string) []string {
	t.Helper()
	line := func(v any, keys ...string) string {
		var words []string
		for _, k := range keys {
			word := "?"
			if x, ok := v.(map[string]any)[k]; ok && x == nil {
				word = "-"
			} else if ok {
				word = fmt.Sprint(x)
			}
			words = append(words, word)
		}
		return strings.Join(words, " ")
	}
	var figures []string
	for _, name := range history.IncomeNames {
		figures = append(figures, strings.ReplaceAll(name, " ", "_"))
	}
	r := decodeJSON(t, js).(map[string]any)
	lines := []string{line(r, "from", "to")}
	for _, list := range [][]string{{"accounts", "account_id", "account", "label"}, {"months", "month"}, {"symbols", "symbol"}} {
		for _, x := range r[list[0]].([]any) {
			lines = append(lines, line(x, slices.Concat(list[1:], figures)...))
		}
	}
	lines = append(lines, "total "+line(r["total"], figures...))
	for _, x := range r["warnings"].([]any) {
		lines = append(lines, line(x, "account_id", "code", "from", "to", "refs", "text"))
	}
	return lines
}

// The MCP server's get_income gives the days, the figures and the warnings
// of income -json, but for how the server names accounts and codes. A ref of
// Schwab's, longer than an account number, is whole in both.
func TestIncomeAgreesWithMCP(t *testing.T) {
	f, tokenFile := setup(t)
	f.addAccount("29470135", 1000, 0, testNow, time.Hour)
	f.addAccount("61803398", 2000, 0, testNow, time.Hour)
	doLogin(t)
	store, dir := newStoreFile(t), t.TempDir()
	incomeStore(t, dir)
	mustRun(t, "import", "-account", "29470135", "-all-types", writeFile(t, dir, "transactions-3.json", cliJSON(t,
		`{"activityId":73508262001,"time":"2026-08-12T19:30:00+0000","accountNumber":"29470135","type":"DIVIDEND_OR_INTEREST",`+
			`"status":"VALID","tradeDate":"2026-08-12T04:00:00+0000","netAmount":5,"description":"Return of Capital~VFND","transferItems":[]}`)))
	js, _ := mustRun(t, "income", "-json")
	want, got := decodeJSON(t, js).(map[string]any), callTool(t, mcpClient(t, f, tokenFile, store), "get_income", nil)

	labels := map[any]any{}
	for _, x := range want["accounts"].([]any) {
		a := x.(map[string]any)
		labels[a["account_id"]] = a["label"]
		a["store_ref"] = "A" + text(a["account_id"])
		delete(a, "account_id")
		delete(a, "label")
	}
	for _, x := range got["accounts"].([]any) {
		delete(x.(map[string]any), "account_hash")
		delete(x.(map[string]any), "nickname")
	}
	codes := map[any]any{
		"not_whole": "store_coverage_partial", "waiting_row": "store_waiting", "sources_differ": "rows_to_check", "unknown_wording": "rows_to_check",
	}
	warnings := want["warnings"].([]any)
	if len(warnings) != len(codes) {
		t.Errorf("income -json gives %v, want a warning of each code of %v", warnings, codes)
	}
	for i, x := range warnings {
		w := x.(map[string]any)
		warnings[i] = map[string]any{"code": codes[w["code"]], "message": text(labels[w["account_id"]]) + ": " + text(w["text"])}
	}
	for k := range want {
		if !reflect.DeepEqual(got[k], want[k]) {
			t.Errorf("%s:\nget_income gives %v\nincome -json     %v", k, got[k], want[k])
		}
	}
}

// A report without rows has no blank group, and no column of returns of
// capital; and no name or text sends the terminal a control character.
func TestIncomeWithoutRows(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	if err := writeIncome(&b, &history.IncomeReport{
		From: "2026-01-01", To: "2026-01-31", Accounts: []history.IncomeAccount{{Label: "Schwab\x1b...135"}}, Months: []history.IncomeGroup{{Name: "2026-01"}},
		Warnings: []history.ReportWarning{{Text: "one\x1b[2J"}},
	}); err != nil {
		t.Fatal(err)
	}
	if b.String() != `income from 2026-01-01 to 2026-01-31; money received is positive, money paid negative

               dividends  interest  interest paid   tax  fees  trade fees   net
Schwab?...135       0.00      0.00           0.00  0.00  0.00        0.00  0.00

2026-01             0.00      0.00           0.00  0.00  0.00        0.00  0.00

total               0.00      0.00           0.00  0.00  0.00        0.00  0.00

net is the sum of the known figures before it
- means not known; the warnings say why

warnings (1)
  one?[2J
` {
		t.Errorf("%s", b.String())
	}
}
