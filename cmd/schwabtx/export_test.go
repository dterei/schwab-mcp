package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/schwab"
)

// -format pp writes several files, so it is refused without -dir, and so is
// -ghostfolio-manual without -format ghostfolio, both before the store is
// opened; and both portable formats, which map the ledger's counted rows
// and write no account number, refuse a -what other than the ledger, -all,
// -raw and -show-accounts. A refused export writes nothing.
func TestExportPortableRefuses(t *testing.T) {
	offline(t)
	// No store: a refusal that came once the store was opened would say so.
	missing := filepath.Join(t.TempDir(), "none", "history.db")
	t.Setenv("SCHWAB_STORE_FILE", missing)
	out := filepath.Join(t.TempDir(), "out")
	for _, tc := range []struct {
		args []string
		err  string
	}{
		{[]string{"-format", "pp"}, "-format pp writes 5 files; give -dir"},
		{[]string{"-format", "pp", "-o", filepath.Join(out, "pp.csv")}, "-format pp writes 5 files; give -dir"},
		{[]string{"-ghostfolio-manual", "AAPL"}, "-ghostfolio-manual is for -format ghostfolio"},
		{[]string{"-format", "pp", "-dir", out, "-ghostfolio-manual", "AAPL"}, "-ghostfolio-manual is for -format ghostfolio"},
	} {
		if _, _, err := runTx(t, append([]string{"export"}, tc.args...)...); err == nil || err.Error() != tc.err {
			t.Errorf("export %q: %v, want %s", tc.args, err, tc.err)
		}
	}
	if _, err := os.Stat(filepath.Dir(missing)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a refused export made the store's folder: %v", err)
	}

	newStoreFile(t)
	for _, format := range []string{"pp", "ghostfolio"} {
		numbers := "-format " + format + " writes no account numbers; -raw and -show-accounts do not apply"
		for _, tc := range []struct{ args, err string }{
			{"-what transactions", "-format " + format + " maps the ledger; -what transactions does not apply"},
			{"-what ledger,legs", "-format " + format + " maps the ledger; -what legs does not apply"},
			{"-what all", "-format " + format + " maps the ledger; -what all does not apply"},
			{"-all", "-format " + format + " maps the ledger's counted rows; -all does not apply"},
			{"-raw", numbers},
			{"-show-accounts", numbers},
		} {
			args := append([]string{"export", "-format", format, "-dir", out}, strings.Fields(tc.args)...)
			if _, _, err := runTx(t, args...); err == nil || err.Error() != tc.err {
				t.Errorf("%q: %v, want %s", args, err, tc.err)
			}
		}
	}
	if _, err := os.Stat(out); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a refused export made %s: %v", out, err)
	}
}

// A file of Ghostfolio's import, as -format ghostfolio writes it: what the
// tests read of it.
type (
	gfFile struct {
		Accounts      []gfAccount  `json:"accounts"`
		Activities    []gfActivity `json:"activities"`
		AssetProfiles []gfProfile  `json:"assetProfiles"`
	}
	gfAccount struct {
		Balances []struct {
			Date  string      `json:"date"`
			Value json.Number `json:"value"`
		} `json:"balances"`
		Comment string `json:"comment"`
		Name    string `json:"name"`
	}
	gfActivity struct {
		Comment    string      `json:"comment"`
		DataSource string      `json:"dataSource"`
		Date       string      `json:"date"`
		Quantity   json.Number `json:"quantity"`
		Symbol     string      `json:"symbol"`
		Type       string      `json:"type"`
		UnitPrice  json.Number `json:"unitPrice"`
	}
	gfProfile struct {
		DataSource string `json:"dataSource"`
		Name       string `json:"name"`
		Symbol     string `json:"symbol"`
	}
)

// gfRead returns the file that -format ghostfolio wrote, failing the test
// if it is not one.
func gfRead(t *testing.T, data string) gfFile {
	t.Helper()
	var f gfFile
	if err := json.Unmarshal([]byte(data), &f); err != nil {
		t.Fatalf("-format ghostfolio wrote no JSON: %v\n%s", err, data)
	}
	return f
}

// -format pp -dir writes its five files, each readable only by you, in a
// folder it makes readable only by you, and nothing else there; the
// summary names them, counts the rows left out by reason and the rows
// written without a value, and names the file that lists them, which
// pp-setup.txt does, with the accounts to make. -format ghostfolio writes
// its JSON to stdout, with each row left out listed on stderr, or with -dir
// the same JSON and the list beside it; -ghostfolio-manual gives a stock a
// custom profile in place of Yahoo's. An account is named by its masked
// number, and a nickname that may hold a number that masking missed is
// shown nowhere.
func TestExportPortable(t *testing.T) {
	offline(t)
	store := newStoreFile(t)
	in := t.TempDir()
	const number, other = "61803398", "29470135"
	mustRun(t, "import", writeFile(t, in, "snapshots.jsonl", snapshotFile(t, []time.Time{testNow}, number, other)))
	s, err := history.Open(t.Context(), history.Options{Path: store})
	if err != nil {
		t.Fatal(err)
	}
	// Masking misses a number written with a dot in it.
	err = s.RecordPreferences(t.Context(), history.Read{SentAt: testNow, AnsweredAt: testNow}, schwab.UserPreference{
		Accounts: []schwab.PreferenceAccount{{AccountNumber: number, NickName: "Brokerage"}, {AccountNumber: other, NickName: "Trust 2947.0135"}},
	})
	if cerr := s.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		t.Fatal(err)
	}
	mustRun(t, "import",
		writeFile(t, in, "Individual_XXX398_Transactions_20261001-120000.csv", historyCSV(
			historyRow{"09/09/2026", "Misc Cash Entry", "", "MISC CREDIT", "", "", "", "$1.00"},
			historyRow{"09/08/2026", "Stock Split", "AAPL", "APPLE INC", "10", "", "", ""},
			historyRow{"09/04/2026", "Security Transfer", "MSFT", "MICROSOFT CORP", "4", "", "", ""},
			historyRow{"09/03/2026", "Qualified Dividend", "AAPL", "APPLE INC", "", "", "", "$2.40"},
			historyRow{"09/02/2026", "Buy", "AAPL", "APPLE INC", "10", "$150.00", "$0.65", "-$1500.65"},
			historyRow{"09/01/2026", "MoneyLink Transfer", "", "Tfr BANK", "", "", "", "$2000.00"},
		)),
		writeFile(t, in, "Individual_XXX135_Transactions_20261001-120000.csv", historyCSV(
			historyRow{"09/01/2026", "MoneyLink Transfer", "", "Tfr BANK", "", "", "", "$100.00"},
		)))
	var outputs []string
	keep := func(name, s string) { outputs = append(outputs, name+"\n"+s) }
	ref := `C[0-9a-f]{8,}\.[0-9]+`
	misc := regexp.MustCompile(`  2026-09-09  Schwab \.\.\.398  ` + ref + `  other  Misc Cash Entry  amount 1\.00: other: ` +
		`booked other: set its category with schwabtx edit, or book it by hand\n`)
	split := regexp.MustCompile(`  2026-09-08  Schwab \.\.\.398  ` + ref + `  other  Stock Split  AAPL  amount 0\.00  quantity 10: ` +
		`corporate_action: a split, merger or other corporate action, which (Portfolio Performance|Ghostfolio) cannot import; `)
	unvalued := regexp.MustCompile(`  2026-09-04  Schwab \.\.\.398  ` + ref + `  transfer_in  Security Transfer  MSFT  amount 0\.00  ` +
		`quantity 4: needs_value: `)
	private := func(path string, want os.FileMode) {
		t.Helper()
		if info, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != want {
			t.Errorf("%s: %v, %v; want it readable only by you", path, info, err)
		}
	}

	// Portfolio Performance.
	pp := filepath.Join(t.TempDir(), "pp")
	stdout, stderr := mustRun(t, "export", "-format", "pp", "-dir", pp)
	keep("export -format pp", stdout+stderr)
	setup := filepath.Join(pp, "pp-setup.txt")
	for _, want := range []string{
		"wrote pp-account-transactions.csv, pp-portfolio-transactions.csv, pp-account-transactions.json, " +
			"pp-portfolio-transactions.json, pp-setup.txt to " + pp + "\n",
		"\nleft out 2 rows (listed in " + setup + "): 1 corporate_action, 1 other\n",
		"\nwrote 1 row of shares moved without cash at a value of 0, which the store does not know (listed in " + setup + ")\n",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("export -format pp said no %q:\n%s", want, stderr)
		}
	}
	if stdout != "" || strings.Contains(stderr, "Misc Cash Entry") {
		t.Errorf("export -format pp -dir printed %q, and said\n%s\nwhere its rows left out are in %s", stdout, stderr, setup)
	}
	private(pp, 0o700)
	entries, err := os.ReadDir(pp)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	files := map[string]string{}
	for _, e := range entries {
		names = append(names, e.Name())
		b, err := os.ReadFile(filepath.Join(pp, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		files[e.Name()] = string(b)
		keep(e.Name(), string(b))
		private(filepath.Join(pp, e.Name()), 0o600)
	}
	if want := slices.Sorted(slices.Values(history.PortableFiles("pp"))); !slices.Equal(names, want) {
		t.Errorf("export -format pp -dir wrote %q, want %q", names, want)
	}
	for file, want := range map[string]string{
		"pp-account-transactions.csv": `\n2026-09-02,,Buy,1500\.65,USD,0\.65,,10,,,AAPL,APPLE INC,Schwab \.\.\.398 Cash,,Schwab \.\.\.398,` +
			`schwabtx A1 ` + ref + `: APPLE INC\n`,
		"pp-portfolio-transactions.csv": `\n2026-09-04,,Shares In,0\.00,USD,,,4,,,MSFT,MICROSOFT CORP,,Schwab \.\.\.398,,` +
			`schwabtx A1 ` + ref + `: MICROSOFT CORP`,
		"pp-setup.txt": `\n   deposit account "Schwab \.\.\.398 Cash", securities account "Schwab \.\.\.398" \(at Schwab: Brokerage\)\n` +
			`   deposit account "Schwab \.\.\.135 Cash", securities account "Schwab \.\.\.135"\n`,
	} {
		if !regexp.MustCompile(want).MatchString(files[file]) {
			t.Errorf("%s has nothing like %s:\n%s", file, want, files[file])
		}
	}
	for _, re := range []*regexp.Regexp{misc, split, unvalued} {
		if !re.MatchString("\n  " + strings.ReplaceAll(files["pp-setup.txt"], "\n", "\n  ")) {
			t.Errorf("pp-setup.txt does not list a row like %s:\n%s", re, files["pp-setup.txt"])
		}
	}

	// Ghostfolio, to stdout: the rows left out are on stderr.
	gf, stderr := mustRun(t, "export", "-format", "ghostfolio")
	keep("export -format ghostfolio", gf+stderr)
	for _, want := range []string{
		"wrote ghostfolio.json\n", "\nleft out 2 rows: 1 corporate_action, 1 other\n",
		"\nwrote 1 row of shares moved without cash at a value of 0, which the store does not know\n",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("export -format ghostfolio said no %q:\n%s", want, stderr)
		}
	}
	for _, re := range []*regexp.Regexp{misc, split, unvalued} {
		if !re.MatchString(stderr) {
			t.Errorf("export -format ghostfolio lists no row like %s on stderr:\n%s", re, stderr)
		}
	}
	f := gfRead(t, gf)
	var accounts []string
	for _, a := range f.Accounts {
		var balances []string
		for _, b := range a.Balances {
			balances = append(balances, b.Date+" "+b.Value.String())
		}
		accounts = append(accounts, a.Name+": "+a.Comment+": "+strings.Join(balances, ", "))
	}
	if want := []string{
		"Schwab ...398 (schwabtx): schwabtx A1 ...398, at Schwab Brokerage: 2026-10-07T00:00:00.000Z 10.50",
		"Schwab ...135 (schwabtx): schwabtx A2 ...135: 2026-10-07T00:00:00.000Z 10.50",
	}; !slices.Equal(accounts, want) {
		t.Errorf("the accounts are\n%s\nwant\n%s", strings.Join(accounts, "\n"), strings.Join(want, "\n"))
	}
	var activities []string
	for _, a := range f.Activities {
		activities = append(activities, strings.Join([]string{a.Date, a.Type, a.Symbol, a.DataSource, a.Quantity.String(), a.UnitPrice.String()}, " "))
	}
	if want := []string{
		"2026-09-02T00:00:00.000Z BUY AAPL YAHOO 10 150",
		"2026-09-03T00:00:00.000Z DIVIDEND AAPL YAHOO 1 2.4",
		"2026-09-04T00:00:00.000Z BUY MSFT YAHOO 4 0",
	}; !slices.Equal(activities, want) {
		t.Errorf("the activities are\n%s\nwant\n%s", strings.Join(activities, "\n"), strings.Join(want, "\n"))
	}

	// Ghostfolio, to a folder: the same JSON, and the list beside it.
	dir := filepath.Join(t.TempDir(), "ghostfolio")
	stdout, stderr = mustRun(t, "export", "-format", "ghostfolio", "-dir", dir)
	keep("export -format ghostfolio -dir", stdout+stderr)
	skipped := filepath.Join(dir, "ghostfolio-skipped.txt")
	for _, want := range []string{
		"wrote ghostfolio.json, ghostfolio-skipped.txt to " + dir + "\n",
		"\nleft out 2 rows (listed in " + skipped + "): 1 corporate_action, 1 other\n",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("export -format ghostfolio -dir said no %q:\n%s", want, stderr)
		}
	}
	if stdout != "" || strings.Contains(stderr, "Misc Cash Entry") {
		t.Errorf("export -format ghostfolio -dir printed %q, and said\n%s\nwhere its rows left out are in %s", stdout, stderr, skipped)
	}
	entries, err = os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names = nil
	for _, e := range entries {
		names = append(names, e.Name())
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		files[e.Name()] = string(b)
		keep(e.Name(), string(b))
		private(filepath.Join(dir, e.Name()), 0o600)
	}
	if want := []string{"ghostfolio-skipped.txt", "ghostfolio.json"}; !slices.Equal(names, want) {
		t.Errorf("export -format ghostfolio -dir wrote %q, want %q", names, want)
	}
	if files["ghostfolio.json"] != gf {
		t.Errorf("ghostfolio.json is not what the export wrote to stdout:\n%s\nwant\n%s", files["ghostfolio.json"], gf)
	}
	for _, re := range []*regexp.Regexp{misc, split, unvalued} {
		if !re.MatchString("\n  " + strings.ReplaceAll(files["ghostfolio-skipped.txt"], "\n", "\n  ")) {
			t.Errorf("ghostfolio-skipped.txt does not list a row like %s:\n%s", re, files["ghostfolio-skipped.txt"])
		}
	}
	if want := "\nYahoo tickers (2): AAPL MSFT\n"; !strings.Contains(files["ghostfolio-skipped.txt"], want) {
		t.Errorf("ghostfolio-skipped.txt has no %q:\n%s", want, files["ghostfolio-skipped.txt"])
	}

	// -ghostfolio-manual AAPL: AAPL's activities, and only they, are on a
	// custom profile of AAPL's.
	manual, stderr := mustRun(t, "export", "-format", "ghostfolio", "-ghostfolio-manual", "AAPL")
	keep("export -format ghostfolio -ghostfolio-manual AAPL", manual+stderr)
	m := gfRead(t, manual)
	i := slices.IndexFunc(m.AssetProfiles, func(p gfProfile) bool { return p.Name == "AAPL (schwabtx)" })
	if i < 0 || m.AssetProfiles[i].DataSource != "MANUAL" {
		t.Fatalf("-ghostfolio-manual AAPL gave AAPL no custom profile: %+v", m.AssetProfiles)
	}
	aapl := m.AssetProfiles[i].Symbol
	if len(m.Activities) != len(f.Activities) {
		t.Fatalf("-ghostfolio-manual AAPL wrote %d activities, want %d", len(m.Activities), len(f.Activities))
	}
	for j, a := range m.Activities {
		was := f.Activities[j]
		switch {
		case was.Symbol == "AAPL" && (a.Symbol != aapl || a.DataSource != "MANUAL"):
			t.Errorf("-ghostfolio-manual AAPL left %s on %s %s", a.Comment, a.Symbol, a.DataSource)
		case was.Symbol != "AAPL" && (a.Symbol != was.Symbol || a.DataSource != was.DataSource):
			t.Errorf("-ghostfolio-manual AAPL moved %s to %s %s", a.Comment, a.Symbol, a.DataSource)
		case a.Comment != was.Comment || a.Type != was.Type || a.Quantity != was.Quantity || a.UnitPrice != was.UnitPrice:
			t.Errorf("-ghostfolio-manual AAPL wrote %+v where it wrote %+v", a, was)
		}
	}
	if !strings.Contains(stderr, "note: Options, bonds, delisted stocks and other securities that Yahoo would not find by their ticker have custom profiles") {
		t.Errorf("-ghostfolio-manual AAPL does not say how Ghostfolio values a custom profile:\n%s", stderr)
	}

	for _, o := range outputs {
		for _, n := range []string{number, other, "2947.0135", "Trust"} {
			if strings.Contains(o, n) {
				t.Errorf("an output holds %s:\n%s", n, o)
			}
		}
	}
}
