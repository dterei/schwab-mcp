package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dterei/schwab-mcp/internal/history"
)

// lotsCSV returns a Realized Gain/Loss export's Lot Details with lots:
// symbol, closed date, quantity, proceeds, cost, gain, term and, of a wash
// sale, its disallowed loss. title is what the title says after the account's
// name, "" for a file without one.
func lotsCSV(title string, lots ...[8]string) string {
	var b strings.Builder
	if title != "" {
		b.WriteString(`"Realized Gain/Loss - Lot Details for Individual ` + title + `"` + strings.Repeat(`,""`, 24) + "\n")
	}
	b.WriteString(`"Symbol","Name","Closed Date","Opened Date","Quantity","Proceeds Per Share","Cost Per Share","Proceeds","Cost Basis (CB)",` +
		`"Gain/Loss ($)","Gain/Loss (%)","Long Term Gain/Loss","Short Term Gain/Loss","Term","Unadjusted Cost Basis","Wash Sale?",` +
		`"Disallowed Loss","Transaction Closed Date","Transaction Cost Basis","Total Transaction Gain/Loss ($)",` +
		`"Total Transaction Gain/Loss (%)","LT Transaction Gain/Loss ($)","LT Transaction Gain/Loss (%)",` +
		`"ST Transaction Gain/Loss ($)","ST Transaction Gain/Loss (%)"` + "\n")
	for _, l := range lots {
		wash := "No"
		if l[7] != "" {
			wash = "Yes"
		}
		fmt.Fprintf(&b, `%q,"%s NAME",%q,"01/05/2024",%q,"","",%q,%q,%q,"","","",%q,"",%q,%q,%q,"","","","","","",""`+"\n",
			l[0], l[0], l[1], l[2], l[3], l[4], l[5], l[6], wash, l[7], l[1])
	}
	return b.String()
}

// gainsStore makes the store of gains' tests in dir: income's, an export of
// each account's lots to 2026-07-05, and a newer one of a day of ...398,
// which has the lot of 10 ABCD as one of 4, a wash sale, and one of 6, and
// lacks that of QRS.
func gainsStore(t *testing.T, dir string) {
	t.Helper()
	incomeStore(t, dir)
	mustRun(t, "import",
		writeFile(t, dir, "lots-1.csv", lotsCSV("XXXX-0135 as of Mon Jul 06  10:47:11 EDT 2026 from 01/01/2026 to 07/06/2026",
			[8]string{"VTI", "06/10/2026", "5", "$1,500.00", "$1,200.00", "$300.00", "Long Term"},
			[8]string{"VTI", "02/10/2026", "4", "$1,000.00", "$800.00", "$200.00", "Long Term"},
			[8]string{"WXYZ", "04/10/2026", "8", "$250.00", "--", "--", "Short Term"})),
		writeFile(t, dir, "lots-2.csv", lotsCSV("XXXX-3398 as of Mon Jul 06  10:47:11 EDT 2026 from 01/01/2026 to 07/06/2026",
			[8]string{"ABCD", "05/22/2026", "10", "$300.00", "$400.00", "-$100.00", "Short Term"},
			[8]string{"QRS", "05/22/2026", "3", "$90.00", "$60.00", "$30.00", "Short Term"},
			[8]string{"ABCD", "03/20/2026", "12", "$500.00", "$520.00", "$0.00", "Short Term", "$20.00"},
			[8]string{"XYZ 06/19/2026 15.00 C", "06/18/2026", "2", "$200.00", "$151.30", "$48.70", "Short Term"})),
		writeFile(t, dir, "lots-3.csv", lotsCSV("XXXX-3398 as of Mon Jul 20  10:47:12 EDT 2026 from 05/22/2026 to 05/22/2026",
			[8]string{"ABCD", "05/22/2026", "4", "$120.00", "$160.00", "$0.00", "Short Term", "$40.00"},
			[8]string{"ABCD", "05/22/2026", "6", "$180.00", "$240.00", "-$60.00", "Short Term"})))
}

// gainsLines returns the reportLines of what gains -json prints with args.
func gainsLines(t *testing.T, args ...string) []string {
	t.Helper()
	js, _ := mustRun(t, append([]string{"gains", "-json"}, args...)...)
	return reportLines(t, js, "lots", "lots_not_known", "proceeds", "cost", "disallowed_loss", "gain")
}

// withoutTexts returns lines with each warning's cut after its refs.
func withoutTexts(lines []string) []string {
	for i, l := range lines {
		if k := strings.Index(l, "]"); k >= 0 {
			lines[i] = l[:k+1]
		}
	}
	return lines
}

// checkGains checks the total and the warnings, each cut after its refs, of
// what gains -json prints with args.
func checkGains(t *testing.T, args string, want ...string) {
	t.Helper()
	got := withoutTexts(gainsLines(t, strings.Fields(args)...))
	got = got[slices.IndexFunc(got, func(l string) bool { return strings.HasPrefix(l, "total ") }):]
	if !slices.Equal(got, want) {
		t.Errorf("gains %s gives %q, want %q", args, got, want)
	}
}

// schwabtx gains prints the store's realized gains, every figure under its
// head, and -json gives the same. A lot that a newer export restates is in no
// figure, one that it lacks is counted and named, and one without a cost is in
// no sum; and no sum is 0.00 in a store without an account.
func TestGains(t *testing.T) {
	offline(t)
	newStoreFile(t)
	const none = "the store holds no account yet; schwabtx import adds the accounts of a snapshot or an export"
	if out, _ := mustRun(t, "gains"); out != none+"\n" {
		t.Errorf("gains of a store without an account printed %q", out)
	}
	want := []string{"2026-01-01 2026-10-07", "total 0 0 - - - -", "? no_account ? ? [] " + none}
	if got := gainsLines(t); !slices.Equal(got, want) {
		t.Errorf("gains -json of a store without an account gives %q", got)
	}

	gainsStore(t, t.TempDir())
	const table = `
               lots  not known  proceeds     cost  disallowed    gain
Schwab ...135     3          1   2500.00  2000.00        0.00  500.00
Schwab ...398     5          0   1090.00  1131.30       60.00   18.70

short term        6          1   1090.00  1131.30       60.00   18.70
long term         2          0   2500.00  2000.00        0.00  500.00

VTI               2          0   2500.00  2000.00        0.00  500.00
ABCD              3          0    800.00   920.00       60.00  -60.00
XYZ               1          0    200.00   151.30        0.00   48.70
QRS               1          0     90.00    60.00        0.00   30.00
WXYZ              1          1         -        -           -       -

total             8          1   3590.00  3131.30       60.00  518.70
`
	const missing = "no Realized Gain/Loss export covers 2026-07-06 to 2026-10-07, when holdings may have closed, so lots may be missing: " +
		"export the Lot Details of those days, or of a longer period if they have none, then schwabtx import FILE"
	const unknown = "gain not known, so in no sum: the export lacks the proceeds, the cost or a wash sale's disallowed loss, or that loss " +
		"does not fit them: proceeds 250.00 (La423ab32.3)"
	const lacked = "counted, though a newer export of its day lacks it: export the days of each file that has it (schwabtx status REF " +
		"names them) again, import that, and if it lacks the lot too, schwabtx import -forget each of those files: proceeds 90.00, " +
		"gain 30.00 (L8af303c3.2)"
	if out, _ := mustRun(t, "gains"); out != "realized gains of the lots closed from 2026-01-01 to 2026-10-07\n"+table+`
gain is proceeds less cost, plus the loss that wash sales disallow; a lot not known is in no sum
- means not known; the warnings say why

warnings (4)
  Schwab ...135: `+missing+`
  Schwab ...135: `+unknown+`
  Schwab ...398: `+missing+`
  Schwab ...398: `+lacked+"\n" {
		t.Errorf("gains:\n%s", out)
	}
	want = want[:1]
	for _, line := range strings.Split(table, "\n")[2:] {
		if line != "" {
			want = append(want, strings.Join(strings.Fields(strings.Replace(line, " term ", " ", 1)), " "))
		}
	}
	want[1], want[2] = "1 ...135 "+want[1], "2 ...398 "+want[2]
	want = append(want, "1 not_whole 2026-07-06 2026-10-07 [] "+missing, "1 no_gain ? ? [La423ab32.3] "+unknown,
		"2 not_whole 2026-07-06 2026-10-07 [] "+missing, "2 not_in_newer ? ? [L8af303c3.2] "+lacked)
	if got := gainsLines(t, "-account", "A1, A2"); !slices.Equal(got, want) {
		t.Errorf("gains -json gives\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	checkGains(t, "-account A2", "total 5 0 1090.00 1131.30 60.00 18.70", "2 not_whole 2026-07-06 2026-10-07 []",
		"2 not_in_newer ? ? [L8af303c3.2]")
	mustRun(t, "edit", "F52f99e6f", "-account", "A1") // the newer export is another account's
	checkGains(t, "-account A2", "total 4 0 1090.00 1131.30 20.00 -21.30", "2 not_whole 2026-07-06 2026-10-07 []")
}

// What a warning asks for settles it. An export of just the missing days that
// has no lot covers none of them, and one of a longer period does, and gives
// the cost that another lacked. A lot without a date leaves the sums of its
// file's days not known, never 0.00, until that file is set aside.
func TestGainsSettled(t *testing.T) {
	offline(t)
	newStoreFile(t)
	dir, vti := t.TempDir(), [8]string{"VTI", "06/10/2026", "5", "$1,500.00", "$1,200.00", "$300.00", "Long Term"}
	export := func(title string, lots ...[8]string) {
		t.Helper()
		mustRun(t, "import", "-account", "29470135", writeFile(t, dir, "lots.csv", lotsCSV("XXXX-0135 as of "+title, lots...)))
	}
	export("Mon Jul 06 10:47:11 EDT 2026 from 01/01/2026 to 07/06/2026", vti,
		[8]string{"WXYZ", "04/10/2026", "8", "$250.00", "--", "--", "Short Term"})
	export("Thu Oct 08 10:47:11 EDT 2026 from 07/06/2026 to 10/08/2026")
	checkGains(t, "", "total 2 1 1500.00 1200.00 0.00 300.00", "1 not_whole 2026-07-06 2026-10-07 []", "1 no_gain ? ? [L53fff084.2]")
	export("Thu Oct 08 10:48:11 EDT 2026 from 04/01/2026 to 10/08/2026", vti,
		[8]string{"WXYZ", "04/10/2026", "8", "$250.00", "$300.00", "-$50.00", "Short Term"})
	checkGains(t, "", "total 2 0 1750.00 1500.00 0.00 250.00")

	export("Thu Oct 08 10:49:11 EDT 2026 from 08/01/2026 to 10/08/2026", [8]string{"WXYZ", "", "1", "$5.00", "$4.00", "$1.00", "Short Term"})
	checkGains(t, "-from 2026-08-01", "total 0 0 - - - -", "1 undated_rows ? ? [Ff53b46c9]")
	mustRun(t, "import", "-forget", "Ff53b46c9")
	checkGains(t, "-from 2026-08-01", "total 0 0 0.00 0.00 0.00 0.00")
}

// A lot that a newer export of its day lacks goes when each file that has it
// is set aside, and an older export is no newer for being imported later.
// docs/store.md shows what is left.
func TestGainsTakenBack(t *testing.T) {
	offline(t)
	newStoreFile(t)
	dir := t.TempDir()
	export := func(name, title string, lots ...[8]string) string {
		return writeFile(t, dir, name, lotsCSV("XXXX-3398 as of "+title, lots...))
	}
	xyz := [8]string{"XYZ 06/19/2026 15.00 C", "06/18/2026", "2", "$200.00", "$151.30", "$48.70", "Short Term"}
	qrs := [8]string{"QRS", "05/22/2026", "3", "$90.00", "$60.00", "$30.00", "Short Term"}
	abcd := [8]string{"ABCD", "05/22/2026", "10", "$300.00", "$400.00", "-$100.00", "Short Term"}
	wash := [8]string{"ABCD", "03/20/2026", "12", "$500.00", "$520.00", "$0.00", "Short Term", "$20.00"}
	mustRun(t, "import", "-account", "61803398",
		export("lots-1.csv", "Mon Jul 06 10:47:11 EDT 2026 from 01/01/2026 to 07/06/2026", abcd, qrs, wash, xyz),
		export("lots-2.csv", "Thu Oct 08 10:47:11 EDT 2026 from 01/01/2026 to 10/08/2026", xyz, wash,
			[8]string{"ABCD", "05/22/2026", "4", "$120.00", "$160.00", "$0.00", "Short Term", "$40.00"},
			[8]string{"ABCD", "05/22/2026", "6", "$180.00", "$240.00", "-$60.00", "Short Term"}),
		export("lots-3.csv", "Thu Oct 08 10:46:11 EDT 2026 from 05/01/2026 to 07/10/2026", xyz, qrs, abcd))
	for _, ref := range []string{"Leda70aa0.2", "Lf1570b58.2"} { // named by the first file that has it
		// From the day of the first lot to that of the last.
		checkGains(t, "-from 2026-03-20 -to 2026-06-18", "total 5 0 1090.00 1131.30 60.00 18.70", "1 not_in_newer ? ? ["+ref+"]")
		out, _ := mustRun(t, "status", ref)
		mustRun(t, "import", "-forget", refIn(t, out, `\bF[0-9a-f]{8}\b`))
	}
	doc, err := os.ReadFile(filepath.Join("..", "..", "docs", "store.md"))
	if err != nil {
		t.Fatal(err)
	}
	out, _ := mustRun(t, "gains")
	if !slices.Contains(fencedBlocks(strings.ReplaceAll(string(doc), "\r\n", "\n")), out) {
		t.Errorf("docs/store.md does not show what gains prints without those files:\n%s", out)
	}
}

// An export that does not say when it was made is as new as its import, and of
// two imported at once the later is the newer. Days may lack lots for an
// expiration that only Schwab's API says, and not when the ledger holds them
// whole and nothing closed. Each doubt about a lot is said, and status shows
// it; saying that a ticker changed settles one, and joins its lots.
func TestGainsInDoubt(t *testing.T) {
	offline(t)
	store, dir := newStoreFile(t), t.TempDir()
	trade := func(id int, day, net, legs string) string {
		return fmt.Sprintf(`{"activityId":%d,"time":"%sT19:30:00+0000","accountNumber":"29470135","type":"TRADE","status":"VALID",`+
			`"tradeDate":"%[2]sT04:00:00+0000","netAmount":%s,"transferItems":[%s]}`, id, day, net, legs)
	}
	leg := func(symbol string, amount, cost int, effect string) string {
		return fmt.Sprintf(`{"instrument":{"assetType":"OPTION","symbol":%q,"underlyingSymbol":"XYZ"},"amount":%d,"cost":%d,"price":1,`+
			`"positionEffect":%q}`, symbol, amount, cost, effect)
	}
	mustRun(t, "import", "-account", "29470135", "-all-types",
		writeFile(t, dir, "transactions.json", cliJSON(t, `{"activityId":2001,"time":"2026-08-21T21:30:00+0000","accountNumber":"29470135",`+
			`"type":"RECEIVE_AND_DELIVER","status":"VALID","description":"Removed due to Expiration XYZ 08/21/2026 15.00 C",`+
			`"tradeDate":"2026-08-21T04:00:00+0000","netAmount":0,"transferItems":[{"instrument":{"assetType":"OPTION",`+
			`"symbol":"XYZ   260821C00015000","instrumentId":2,"underlyingSymbol":"XYZ"},"amount":-2,"cost":0,"price":0}]}`,
			trade(2002, "2026-08-14", "50", leg("XYZ   260821C00020000", 1, -100, "")+","+leg("XYZ   260918C00020000", -1, 150, "")),
			trade(2003, "2026-08-17", "-300", leg("XYZ   260918C00025000", -1, 100, "")+","+leg("XYZ   261016C00025000", 1, -400, "")),
			trade(2004, "2026-08-18", "100", leg("XYZ   260918C00015000", -1, 100, "OPENING")),
			trade(2005, "2026-08-19", "50", leg("XYZ   260918C00015000", 1, -100, "CLOSING")+","+leg("XYZ   261016C00015000", -1, 150, "OPENING")))),
		writeFile(t, dir, "history.json", historyJSON("01/01/2026", "10/08/2026",
			historyRow{"08/17/2026", "Sell to Close", "XYZ 09/18/2026 25.00 C", "CALL", "1", "$1.00", "", "$100.00"},
			historyRow{"08/17/2026", "Buy to Open", "XYZ 10/16/2026 25.00 C", "CALL", "1", "$4.00", "", "-$400.00"},
			historyRow{"08/14/2026", "Buy to Close", "XYZ 08/21/2026 20.00 C", "CALL", "1", "$1.00", "", "-$100.00"},
			historyRow{"08/14/2026", "Sell to Open", "XYZ 09/18/2026 20.00 C", "CALL", "1", "$1.50", "", "$150.00"},
			historyRow{"01/08/2026", "Cash Dividend", "VTI", "VTI NAME", "", "", "", "$60.00"})),
		writeFile(t, dir, "lots-1.csv", lotsCSV("XXXX-0135 as of Mon Jul 06 10:47:11 EDT 2026 from 05/21/2026 to 06/18/2026",
			[8]string{"XYZ 06/19/2026 15.00 C", "06/18/2026", "2", "$0.00", "$151.30", "-$151.30", "Short Term"},
			[8]string{"OLDC", "06/10/2026", "5", "$1,500.00", "$1,200.00", "$300.00", "Long Term"},
			[8]string{"ABCD", "05/22/2026", "10", "$300.00", "$400.00", "-$100.00", "Short Term"},
			[8]string{"OLDC", "05/21/2026", "1", "$20.00", "$15.00", "$5.00", "Long Term"})),
		writeFile(t, dir, "lots-2.csv", lotsCSV("",
			[8]string{"ABCD", "05/22/2026", "4", "$120.00", "$160.00", "-$40.00", "Short Term"}, // the next has it too
			[8]string{"ABCD", "05/22/2026", "6", "$179.00", "$240.00", "-$61.00", "Short Term"})),
		writeFile(t, dir, "lots-3.csv", lotsCSV("",
			[8]string{"XYZ 06/19/2026 20.00 C", "06/18/2026", "2", "$0.00", "$100.30", "-$100.30", "Short Term"},
			[8]string{"NEWC", "06/10/2026", "5", "$1,500.00", "$1,200.00", "$300.00", "Long Term"},
			[8]string{"ABCD", "06/02/2026", "1", "$30.00", "$35.00", "-$5.00", "Short Term", "--"},
			[8]string{"", "06/01/2026", "1", "$10.00", "$9.00", "$1.00"},
			[8]string{"ABCD", "05/22/2026", "4", "$120.00", "$160.00", "$0.00", "Short Term", "$40.00"},
			[8]string{"ABCD", "05/22/2026", "6", "$180.00", "$240.00", "-$50.00", "Short Term"})))
	if got, want := withoutTexts(gainsLines(t)), []string{
		"2026-01-01 2026-10-07",
		"1 ...135 Schwab ...135 8 1 1830.00 1875.60 40.00 -5.60",
		"short 5 1 300.00 651.60 40.00 -311.60",
		"long 2 0 1520.00 1215.00 0.00 305.00",
		"not_said 1 0 10.00 9.00 0.00 1.00",
		"NEWC 1 0 1500.00 1200.00 0.00 300.00",
		"XYZ 2 0 0.00 251.60 0.00 -251.60",
		"ABCD 3 1 300.00 400.00 40.00 -60.00",
		"OLDC 1 0 20.00 15.00 0.00 5.00",
		"- 1 0 10.00 9.00 0.00 1.00",
		"total 8 1 1830.00 1875.60 40.00 -5.60",
		"1 not_whole 2026-06-19 2026-10-07 []",
		"1 no_gain ? ? [L1de7fdbb.3]",
		"1 not_in_newer ? ? [L5651204d.1]",
		"1 sources_differ ? ? [L5651204d.2 L1de7fdbb.1]",
		"1 gain_differs ? ? [L1de7fdbb.6]",
	}; !slices.Equal(got, want) {
		t.Errorf("gains -json gives\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for ref, want := range map[string]string{
		"L5651204d.2": "\n  symbol_unsure: F5651204d: OLDC; F1de7fdbb: NEWC\n",
		"L1de7fdbb.1": "\n  split_by_security: its security differs from that of another file's lot of its dates, quantity and proceeds\n",
		"L1de7fdbb.6": "  proceeds 180.00  cost 240.00  gain -50.00  (shown)\n",
	} {
		if out, _ := mustRun(t, "status", ref); !strings.Contains(out, want) {
			t.Errorf("status %s does not show %q:\n%s", ref, want, out)
		}
	}

	if out, _ := mustRun(t, "gains"); !strings.Contains(out, "\nterm not said     1 ") || !strings.Contains(out, "\nno symbol         1 ") {
		t.Errorf("gains does not say which lots name no term or no symbol:\n%s", out)
	}

	// An option written closes nothing; one rolled does, whether its legs or
	// only its linked History rows say so, and one that expires.
	checkGains(t, "-from 2026-08-18 -to 2026-08-18", "total 0 0 0.00 0.00 0.00 0.00")
	for _, day := range []string{"2026-08-14", "2026-08-17", "2026-08-19", "2026-08-21"} {
		checkGains(t, "-from "+day+" -to "+day, "total 0 0 - - - -", "1 not_whole "+day+" "+day+" []")
	}

	mustRun(t, "edit", "K:s:FILE:OLDC@2026-07-06", "-same", "K:s:FILE:NEWC@2026-10-08")
	got := withoutTexts(gainsLines(t))
	for _, want := range []string{"NEWC 2 0 1520.00 1215.00 0.00 305.00", "1 sources_differ ? ? [L1de7fdbb.1]"} {
		if !slices.Contains(got, want) {
			t.Errorf("once OLDC is said to be NEWC, gains -json lacks %q:\n%s", want, strings.Join(got, "\n"))
		}
	}

	t.Setenv("SCHWAB_STORE_FILE", filepath.Join(dir, "other.db"))
	for _, format := range []string{"-json=false", "-json"} {
		if out, _ := mustRun(t, "gains", format, "-store", store); strings.Count(out, "schwabtx ") != 5 || strings.Count(out, " -store ") != 5 {
			t.Errorf("a command in gains %s of a store that is not the default one does not name it:\n%s", format, out)
		}
	}
}

// The MCP server's get_realized_gains gives what gains -json does.
func TestGainsAgreesWithMCP(t *testing.T) {
	agreesWithMCP(t, "gains", "get_realized_gains", map[any]any{
		"not_whole": "store_coverage_partial", "no_gain": "rows_to_check", "not_in_newer": "rows_to_check",
	}, func(dir string) {
		gainsStore(t, dir)
		mustRun(t, "import", writeFile(t, dir, "lots-4.csv", lotsCSV("XXXX-0135 as of Mon Jul 20  10:47:12 EDT 2026 from 06/01/2026 to 06/01/2026",
			[8]string{"", "06/01/2026", "1", "$10.00", "$9.00", "$1.00"}))) // it names no symbol and no term
	})
}

// A report without lots has no blank group; and no name or text sends the
// terminal a control character.
func TestGainsWithoutLots(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	if err := writeGains(&b, &history.GainsReport{
		From: "2026-01-01", To: "2026-01-31", Accounts: []history.GainsAccount{{Label: "Schwab\x1b...135"}},
		Warnings: []history.ReportWarning{{Text: "one\x1b[2J"}},
	}); err != nil {
		t.Fatal(err)
	}
	if b.String() != `realized gains of the lots closed from 2026-01-01 to 2026-01-31

               lots  not known  proceeds  cost  disallowed  gain
Schwab?...135     0          0      0.00  0.00        0.00  0.00

total             0          0      0.00  0.00        0.00  0.00

gain is proceeds less cost, plus the loss that wash sales disallow; a lot not known is in no sum
- means not known; the warnings say why

warnings (1)
  one?[2J
` {
		t.Errorf("%s", b.String())
	}
}
