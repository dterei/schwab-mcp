package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// No command prints back in full an account number typed where it does not
// belong, in one run or in two groups: as its first or second argument, as
// a flag, or as the value of any of its flags. The commands are read from
// run's switch and store's usage, and the flags from each command's -h, so
// that none added later is left out. Only -store is: messages name the
// store by its path in full, as they do a file that a command writes. No
// store is opened, which takes long: TestTypedNumbersAreMaskedInAStore
// holds what is read only then.
func TestTypedNumbersAreMasked(t *testing.T) {
	offline(t)
	// all returns what the group of re matches in text.
	all := func(re, text string) []string {
		var found []string
		for _, m := range regexp.MustCompile(re).FindAllStringSubmatch(text, -1) {
			found = append(found, m[1])
		}
		return found
	}
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	commands := [][]string{nil} // without a name, the transactions
	for _, names := range all(`(?m)^\tcase "(.*)":`, string(src)) {
		for name := range strings.SplitSeq(names, `", "`) {
			commands = append(commands, []string{name})
		}
	}
	_, usage, _ := runTx(t, "store", "-h")
	for _, name := range all(`(?m)^  schwabtx store \[-store PATH\] ([a-z]+)`, usage) {
		commands = append(commands, []string{"store", name})
	}
	help, _ := mustRun(t, "help")
	for _, name := range append(all(`(?m)^  schwabtx ([a-z]+)`, help), "store restore") {
		if !slices.ContainsFunc(commands, func(c []string) bool { return strings.Join(c, " ") == name }) {
			t.Errorf("schwabtx %s is not among the commands found, %q", name, commands)
		}
	}

	whole := regexp.MustCompile("6180.*3398") // with an escape between, perhaps
	dir := t.TempDir()
	t.Chdir(dir) // where a command would write a file of that name
	file := writeFile(t, dir, "snapshots.jsonl", snapshotFile(t, []time.Time{testNow}, "29470135"))
	flags := 0
	for _, command := range commands {
		_, usage, _ := runTx(t, append(slices.Clip(command), "-h")...)
		names := slices.DeleteFunc(all(`(?m)^  (-\S+)`, usage), func(name string) bool { return name == "-store" })
		flags += len(names)
		var given [][]string
		for _, number := range []string{"61803398", "6180\u00a03398"} {
			given = append(given, []string{number}, []string{file, number},
				[]string{"-" + number}, []string{"--" + number}, []string{"-" + number + "=1"}, []string{"---" + number})
			for _, name := range names {
				given = append(given, []string{name, number}, []string{name + "=" + number}, []string{name, number + ",x"})
			}
		}
		for _, args := range given {
			args = append(slices.Clip(command), args...)
			stdout, stderr, err := runTx(t, args...)
			for line := range strings.Lines(stdout + stderr + fmt.Sprintln("error:", err)) {
				if whole.MatchString(line) {
					t.Errorf("schwabtx %q printed %q", args, line)
				}
			}
		}
	}
	if flags < len(commands) {
		t.Errorf("found only %d flags of %d commands", flags, len(commands))
	}
}

// A number that a command reads only once the store is open, as a ref or as
// the value of a flag, is not printed back in full either.
func TestTypedNumbersAreMaskedInAStore(t *testing.T) {
	offline(t)
	newStoreFile(t)
	const number = "61803398"
	dir := t.TempDir()
	raw, _ := dividendRaw(1001, "29470135", "2026-09-01", "ABCD", 3.21)
	out, _ := mustRun(t, "import", "-account", "A1", writeFile(t, dir, "snapshots.jsonl", snapshotFile(t, []time.Time{testNow}, "29470135")),
		writeFile(t, dir, "transactions.json", cliJSON(t, raw)),
		writeFile(t, dir, "history.csv", historyCSV(historyRow{"09/02/2026", "Journal", "", "JOURNAL", "", "", "", "-$5.00"})))
	file := refIn(t, out, `F[0-9a-f]{8,}`)
	row := "C" + file[1:] + ".1"
	for _, args := range [][]string{
		{"status", number},
		{"status", "-account", number},
		{"flows", "-account", number},
		{"export", "-account", number},
		{"export", "-format", number},
		{"export", "-what", number},
		{"export", "-format", "pp", "-dir", dir, "-what", number},
		{"import", "-forget", number},
		{"import", "-forget", "x" + number},
		{"edit", row, "-category", number},
		{"edit", row, "-count", number},
		{"edit", "T1001", "-pair", number},
		{"edit", file, "-completeness", number},
		{"edit", file, "-account", number},
		{"edit", "-action", number, "-policy", "count"},
		{"edit", "-action", "Journal", "-policy", number},
	} {
		stdout, stderr, err := runTx(t, args...)
		if said := stdout + stderr + fmt.Sprint(err); err == nil || strings.Contains(said, number) || !strings.Contains(said, "...398") {
			t.Errorf("schwabtx %q said %q", args, said)
		}
	}
}

// What a command refuses of a flag is said on stderr, before the usage, and
// again as the error: an account number in it masked, and any other word as
// it was typed. The usage, which names refs, is whole.
func TestRefusedFlags(t *testing.T) {
	offline(t)
	usage := map[string]string{}
	for command, text := range map[string]string{"transactions": "-show-accounts", "status": "T73508261941"} {
		stdout, stderr, err := runTx(t, command, "-h")
		if !errors.Is(err, flag.ErrHelp) || stdout != "" || strings.Count(stderr, "Usage of schwabtx") != 1 || !strings.Contains(stderr, text) {
			t.Errorf("%s -h: %v, printed %q, warned\n%s\nwant the usage once, with %s", command, err, stdout, stderr, text)
		}
		usage[command] = stderr
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"status", "-61803398"}, "flag provided but not defined: -...398"},
		{[]string{"status", "T1", "--6180-3398=1"}, "flag provided but not defined: -...398"},
		{[]string{"status", "---61803398"}, "bad flag syntax: ---...398"},
		{[]string{"status", "-all=61803398"}, `invalid boolean value "...398" for -all: parse error`},
		{[]string{"status", "-nope"}, "flag provided but not defined: -nope"},
		{[]string{"status", "-account"}, "flag needs an argument: -account"},
		{[]string{"transactions", "-n", "61803398x"}, `invalid value "...398x" for flag -n: parse error`},
		{[]string{"transactions", "-n", "6180\t3398"}, `invalid value "...398" for flag -n: parse error`},
		{[]string{"transactions", "-n", "ten\t"}, `invalid value "ten\t" for flag -n: parse error`},
	} {
		stdout, stderr, err := runTx(t, c.args...)
		if err == nil || err.Error() != c.want || stderr != c.want+"\n"+usage[c.args[0]] || stdout != "" {
			t.Errorf("%q: %v, printed %q, warned\n%s\nwant %s, then the usage", c.args, err, stdout, stderr, c.want)
		}
	}
}

// What else a command refuses is said back masked too, but a ref, and the
// time in the name of a file that schwab.com exports, as they were typed.
func TestRefusedArguments(t *testing.T) {
	offline(t)
	t.Chdir(t.TempDir())
	const ref, export = "T73508261949", "Joint_XXX398_Transactions_20261001-120000.csv"
	for _, c := range []struct {
		args []string
		want string // in the error
	}{
		{[]string{"61803398"}, `unknown command "...398"`},
		{[]string{"transactions", "6180\t3398"}, `unexpected argument "...398"`},
		{[]string{"snapshot", "now"}, `unexpected argument "now"`},
		{[]string{"edit", ref, "61803398"}, `unexpected argument "...398": edit takes one REF`},
		{[]string{"edit", "A1", ref}, `unexpected argument "` + ref + `": edit takes one REF`},
		{[]string{"status", "A1", ref}, `unexpected argument "` + ref + `"`},
		{[]string{"edit", "Joint 61803398"}, "edit Joint ...398 needs an option that says what you decide; schwabtx edit -h lists them"},
		{[]string{"edit", ref}, "edit " + ref + " needs an option that says what you decide; schwabtx edit -h lists them"},
		{[]string{"store", "61803398"}, `unknown store command "...398"; it is check, rebuild, backup FILE or restore BACKUP`},
		{[]string{"-types", "trade,61803398"}, `unknown transaction type "...398" in -types; valid types: TRADE, `},
		{[]string{"export", "-what", "ledger,61803398"}, "-what ledger,...398 needs -dir"},
		{[]string{"import", "61803398"}, "reading open ...398: "},
		{[]string{"import", export}, "reading open " + export + ": "},
		{[]string{"store", "restore", "61803398"}, "...398: "},
		{[]string{"store", "restore", export}, export + ": "},
		{[]string{"store", "restore", "2026-10-01/61803398"}, filepath.FromSlash("2026-10-01/...398: ")},
	} {
		if _, _, err := runTx(t, c.args...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v, want %q", c.args, err, c.want)
		}
	}
}
