package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/mask"
	"github.com/dterei/schwab-mcp/internal/nytime"
	"github.com/dterei/schwab-mcp/internal/perf"
	"github.com/dterei/schwab-mcp/internal/returns"
	"github.com/dterei/schwab-mcp/internal/valuation"
)

// testPerf runs schwabtx perf, through run, which keeps what it printed for
// TestValues' scan, on TestValues' store and its twin. ...135 alone runs
// over its first and last valued days, 2026-10-26 to 2026-11-10, its
// returns over 15 days with no rate a year, and its total the same; with
// -json, each rate is a percent to 6 places, 1.305218 and 1.403358, beside
// the days of each measure and values -json's summary of each row. What
// -json prints of every account, of ...135 given by its full number over no
// days, and of the twin's ...135 from 2026-11-05, is what perf.Of gives of
// the store over the period that the same flags ask for (samePerfJSON). Of
// every account, the total has a value on no day, so the period is the
// series' own, and only ...135 has a return; ...398 and ...783 are refused,
// as the total is. With ...398, whose snapshots start on 2026-11-06, the
// period is 2026-11-06 to 2026-11-10, and ...398 and the total are refused
// for flows not known. The twin's ...135 from 2026-11-05 is refused as
// crossing the stretch whose 250.00 the flows do not explain, and prints no
// return of 3.8%, as the math would make of it. ...783, whose series is its
// one day 2026-11-10, has no return, and since every row is refused, no
// line under the table says why a period of no days has none. -to
// 2026-10-26, the first day that a snapshot's holdings reach, makes the
// series that day alone, so that the period has no days and ...135 no
// return, which the line under the table says, with the command of values
// that says what keeps 2026-10-25 without a value: of every account, a
// command that names no -account; of ...135, which -account chose by its
// full number, one that names it -account A1. -benchmark VTI adds VTI's
// block between ...135's table and its summary, the table as it is
// without: 2.59% from P4's closes of 305.10 and 313.00, beside ...135 and
// the total too, which docs/store.md shows; and -json, of -benchmark
// " vti ", which perf trims and upper-cases, what perf.Of gives of VTI,
// whose benchmark docs/store.md shows (benchmarkDocsJSON). SPY, which the
// store never read, has no figure, which one line says. Every - of a table
// has a line that says why; a full number that no account of the store has
// is refused, and said back masked, as values refuses it.
func testPerf(t *testing.T, run func(t *testing.T, args ...string) (string, error), twin string) {
	// known masks the store's account numbers in what a failure writes of
	// the arguments, which may hold one.
	var known mask.Known
	known.Add(cashNumber, marginNumber, emptyNumber)
	// golden checks that perf with args prints want, written after a
	// newline, the twin's path written TWIN, and that each - of its table,
	// and of a benchmark's block, has a line that says why.
	golden := func(t *testing.T, want string, args ...string) string {
		t.Helper()
		name := "perf " + known.Text(strings.Join(args, " "))
		got, err := run(t, args...)
		got = strings.ReplaceAll(got, quoteArg(twin), "TWIN")
		if want = strings.TrimPrefix(want, "\n"); err != nil || got != want {
			t.Errorf("%s: %v\n%s\nwant\n%s", name, err, got, want)
		}
		dashesSaid(t, name, got)
		benchSaid(t, name, got)
		return got
	}
	oneAccount := `
from the end of 2026-10-26 to the end of 2026-11-10, 15 days: the first and the last day that the total has a value
returns after the fees and taxes the accounts paid, with dividends and interest counted when paid; time-weighted leaves aside when money came in or went out, money-weighted counts it

account        time-weighted  a year  money-weighted  a year   gain
Schwab ...135          1.31%       -           1.40%       -  91.36
total                  1.31%       -           1.40%       -  91.36
no rate a year over 15 days: a rate a year needs 365 days or more

from 2026-10-26 to 2026-11-10, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...135: from 4912.33 rebuilt to 7003.69 exact, in 2000.00, out 0.00, gain 91.36
  notes:
    history_not_established: Schwab ...135: the flows of 2026-10-27 to 2026-11-10 are those that only schwabtx transactions -json files give, which the sync has not established whole
total: from 4912.33 rebuilt to 7003.69 exact, in 2000.00, out 0.00, gain 91.36
  notes:
    history_not_established: Schwab ...135: the flows of 2026-10-27 to 2026-11-10 are those that only schwabtx transactions -json files give, which the sync has not established whole
`
	t.Run("one account", func(t *testing.T) {
		t.Parallel()
		golden(t, oneAccount, "-account", "...135")
	})
	t.Run("one account, as JSON", func(t *testing.T) {
		t.Parallel()
		got, err := run(t, "-account", "...135", "-json")
		if want := strings.TrimPrefix(`
{
  "rules": 1,
  "return_rules": 1,
  "from": "2026-10-26",
  "to": "2026-11-10",
  "days": 15,
  "from_is": "first_valued",
  "to_is": "last_valued",
  "last_ended": "2026-11-10",
  "accounts": [
    {
      "account_id": 1,
      "account": "...135",
      "label": "Schwab ...135"
    }
  ],
  "results": [
    {
      "account_id": 1,
      "label": "Schwab ...135",
      "start": {
        "day": "2026-10-26",
        "mark": "rebuilt",
        "value": 4912.33
      },
      "end": {
        "day": "2026-11-10",
        "mark": "exact",
        "value": 7003.69
      },
      "inflow": 2000.00,
      "outflow": 0.00,
      "unknown": 0,
      "gain": 91.36,
      "refused": [],
      "notes": [
        {
          "code": "history_not_established",
          "instruments": [],
          "refs": [
            "A1"
          ],
          "text": "Schwab ...135: the flows of 2026-10-27 to 2026-11-10 are those that only schwabtx transactions -json files give, which the sync has not established whole"
        }
      ],
      "start_notes": [],
      "end_notes": [],
      "time_weighted": {
        "cumulative_pct": 1.305218,
        "annual_pct": null,
        "none": null,
        "annual_none": {
          "code": "under_a_year",
          "text": "over 15 days: a rate a year needs 365 days or more"
        },
        "from": "2026-10-26",
        "to": "2026-11-10",
        "days": 15,
        "held_days": 15,
        "approximate": false,
        "gaps": []
      },
      "money_weighted": {
        "cumulative_pct": 1.403358,
        "annual_pct": null,
        "none": null,
        "annual_none": {
          "code": "under_a_year",
          "text": "over 15 days: a rate a year needs 365 days or more"
        },
        "from": "2026-10-26",
        "to": "2026-11-10",
        "days": 15,
        "roots_cumulative_pct": [],
        "roots_annual_pct": []
      },
      "benchmark": null
    },
    {
      "account_id": 0,
      "label": "total",
      "start": {
        "day": "2026-10-26",
        "mark": "rebuilt",
        "value": 4912.33
      },
      "end": {
        "day": "2026-11-10",
        "mark": "exact",
        "value": 7003.69
      },
      "inflow": 2000.00,
      "outflow": 0.00,
      "unknown": 0,
      "gain": 91.36,
      "refused": [],
      "notes": [
        {
          "code": "history_not_established",
          "instruments": [],
          "refs": [
            "A1"
          ],
          "text": "Schwab ...135: the flows of 2026-10-27 to 2026-11-10 are those that only schwabtx transactions -json files give, which the sync has not established whole"
        }
      ],
      "start_notes": [],
      "end_notes": [],
      "time_weighted": {
        "cumulative_pct": 1.305218,
        "annual_pct": null,
        "none": null,
        "annual_none": {
          "code": "under_a_year",
          "text": "over 15 days: a rate a year needs 365 days or more"
        },
        "from": "2026-10-26",
        "to": "2026-11-10",
        "days": 15,
        "held_days": 15,
        "approximate": false,
        "gaps": []
      },
      "money_weighted": {
        "cumulative_pct": 1.403358,
        "annual_pct": null,
        "none": null,
        "annual_none": {
          "code": "under_a_year",
          "text": "over 15 days: a rate a year needs 365 days or more"
        },
        "from": "2026-10-26",
        "to": "2026-11-10",
        "days": 15,
        "roots_cumulative_pct": [],
        "roots_annual_pct": []
      },
      "benchmark": null
    }
  ],
  "benchmark": null
}
`, "\n"); err != nil || got != want {
			t.Errorf("perf -account ...135 -json: %v\n%s\nwant\n%s", err, got, want)
		}
	})
	t.Run("JSON is what perf.Of gives", func(t *testing.T) {
		t.Parallel()
		store, err := storePath("")
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			name, store string
			args        []string
			// accounts, from, to and benchmark are what args ask for.
			accounts  []string
			from, to  nytime.Date
			benchmark string
		}{
			{"every account", store, nil, nil, "", "", ""},
			{"no days", store, []string{"-account", cashNumber, "-to", "2026-10-26"}, []string{cashNumber}, "", "2026-10-26", ""},
			{"twin", twin, []string{"-store", twin, "-account", "...135", "-from", "2026-11-05"}, []string{"...135"}, "2026-11-05", "", ""},
			{"a benchmark", store, []string{"-account", "...135", "-benchmark", " vti "}, []string{"...135"}, "", "", "VTI"},
		} {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				name := "perf " + known.Text(strings.Join(c.args, " ")) + " -json"
				got, err := run(t, append(c.args, "-json")...)
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				s, err := openStore(t.Context(), c.store, io.Discard)
				if err != nil {
					t.Fatal(err)
				}
				in, err := s.ValuationInput(t.Context(), history.ValuationQuery{Accounts: c.accounts, Benchmark: c.benchmark})
				if cerr := s.Close(); err == nil {
					err = cerr
				}
				if err != nil {
					t.Fatal(err)
				}
				series, err := valuation.ComputeContext(t.Context(), in, valuation.Options{Now: valuesNow, From: c.from, To: c.to})
				if err != nil {
					t.Fatal(err)
				}
				rep, err := perf.Of(t.Context(), series, perf.PeriodOf(series, perf.Ask{From: c.from, To: c.to, Narrowed: c.accounts != nil}))
				if err != nil {
					t.Fatal(err)
				}
				samePerfJSON(t, name, got, c.store, in, series.Version, valuation.LastEnded(valuesNow), rep)
				if c.benchmark != "" {
					benchmarkDocsJSON(t, got)
				}
			})
		}
	})
	everyAccount := `
from the end of 2026-10-26 to the end of 2026-11-10, 15 days: the total has a value on no day, so from the first day that a snapshot's holdings reach to the last day that has ended
returns after the fees and taxes the accounts paid, with dividends and interest counted when paid; time-weighted leaves aside when money came in or went out, money-weighted counts it

account        time-weighted  a year  money-weighted  a year   gain
Schwab ...135          1.31%       -           1.40%       -  91.36
Schwab ...398              -       -               -       -      -
Schwab ...783              -       -               -       -      -
total                      -       -               -       -      -
no rate a year over 15 days: a rate a year needs 365 days or more

from 2026-10-26 to 2026-11-10, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...135: from 4912.33 rebuilt to 7003.69 exact, in 2000.00, out 0.00, gain 91.36
  notes:
    history_not_established: Schwab ...135: the flows of 2026-10-27 to 2026-11-10 are those that only schwabtx transactions -json files give, which the sync has not established whole
Schwab ...398: from - missing to 5505.94 exact, in -, out -, no gain
  refused:
    period_end_missing: Schwab ...398 has no value on 2026-10-26, the period's first day: the nearest day of the series that has one is 2026-11-06, after it; none before it has one
      fix: what schwabtx values -from 2026-10-26 -to 2026-10-26 -gaps names, which fills the day; or a period whose first day has a value, such as -from 2026-11-06
    flows_unknown: Schwab ...398: no carrier covers 2026-10-27 to 2026-11-10 of the period, so the flows of those days are not known
      fix: export the account's History of those days on schwab.com, of every type and no symbol, then schwabtx import -all-types FILE; or schwabtx transactions -json -n 100000 -lookback N > FILE.json, then schwabtx import FILE.json, N enough days back that the file holds a row of the account from before 2026-10-27: such a file covers only the days strictly between its oldest row's day and its newest's; or schwabtx edit F… -completeness complete, of a History file of those days whose completeness nothing established, if it holds every type and symbol
Schwab ...783: from - missing to - missing, in -, out -, no gain
  refused:
    period_end_missing: Schwab ...783 has no value on 2026-10-26, the period's first day: no day of the series has one
      fix: what schwabtx values -from 2026-10-26 -to 2026-10-26 -gaps names, which fills the day
    period_end_missing: Schwab ...783 has no value on 2026-11-10, the period's last day: no day of the series has one
      fix: what schwabtx values -from 2026-11-10 -to 2026-11-10 -gaps names, which fills the day
    flows_unknown: Schwab ...783: no carrier covers 2026-10-27 to 2026-11-10 of the period, so the flows of those days are not known
      fix: export the account's History of those days on schwab.com, of every type and no symbol, then schwabtx import -all-types FILE; or schwabtx transactions -json -n 100000 -lookback N > FILE.json, then schwabtx import FILE.json, N enough days back that the file holds a row of the account from before 2026-10-27: such a file covers only the days strictly between its oldest row's day and its newest's; or schwabtx edit F… -completeness complete, of a History file of those days whose completeness nothing established, if it holds every type and symbol
total: from - missing to - missing, in -, out -, no gain
  refused:
    period_end_missing: the set's total has no value on 2026-10-26, the period's first day: no day of the series has one; Schwab ...398 and Schwab ...783 have no value on the day, which the set's total needs
      fix: what schwabtx values -from 2026-10-26 -to 2026-10-26 -gaps names, which fills the day; or fewer accounts, those that have a value on the day: -account
    period_end_missing: the set's total has no value on 2026-11-10, the period's last day: no day of the series has one; Schwab ...783 has no value on the day, which the set's total needs
      fix: what schwabtx values -from 2026-11-10 -to 2026-11-10 -gaps names, which fills the day; or fewer accounts, those that have a value on the day: -account
    flows_unknown: as Schwab ...398's above
    flows_unknown: as Schwab ...783's above
  notes:
    history_not_established: Schwab ...135: the flows of 2026-10-27 to 2026-11-10 are those that only schwabtx transactions -json files give, which the sync has not established whole
`
	t.Run("every account", func(t *testing.T) {
		t.Parallel()
		golden(t, everyAccount)
	})
	// A benchmark's block comes between the table and the summary, which
	// are as they are without it.
	t.Run("a benchmark", func(t *testing.T) {
		t.Parallel()
		block := `VTI over the period: 2.59%, from its close of 2026-10-26, 305.10, to that of 2026-11-10, 313.00, as P4 served them
a price return, taking Schwab's daily closes to be adjusted for splits alone (open question Q8): VTI's dividends are not counted, while the accounts' returns count theirs
beside each row, over the days of its time-weighted return:
account        VTI price return  a year
Schwab ...135             2.59%       -
total                     2.59%       -
`
		golden(t, withBlock(oneAccount, block), "-account", "...135", "-benchmark", "VTI")
		benchmarkDocsBlock(t, block)
	})
	t.Run("a benchmark never read", func(t *testing.T) {
		t.Parallel()
		golden(t, withBlock(everyAccount, `SPY over the period: -
a price return, taking Schwab's daily closes to be adjusted for splits alone (open question Q8): SPY's dividends are not counted, while the accounts' returns count theirs
beside each row, over the days of its time-weighted return:
account        SPY price return  a year
Schwab ...135                 -       -
Schwab ...398                 -       -
Schwab ...783                 -       -
total                         -       -
no SPY price return: the store holds no read of SPY's daily prices that served candles: schwabtx prices -symbols SPY
`), "-benchmark", "SPY")
	})
	t.Run("two accounts", func(t *testing.T) {
		t.Parallel()
		golden(t, `
from the end of 2026-11-06 to the end of 2026-11-10, 4 days: the first and the last day that the total has a value
returns after the fees and taxes the accounts paid, with dividends and interest counted when paid; time-weighted leaves aside when money came in or went out, money-weighted counts it

account        time-weighted  a year  money-weighted  a year  gain
Schwab ...135          0.13%       -           0.13%       -  9.44
Schwab ...398              -       -               -       -     -
total                      -       -               -       -     -
no rate a year over 4 days: a rate a year needs 365 days or more

from 2026-11-06 to 2026-11-10, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...135: from 6994.25 exact to 7003.69 exact, in 0.00, out 0.00, gain 9.44
  notes:
    history_not_established: Schwab ...135: the flows of 2026-11-07 to 2026-11-10 are those that only schwabtx transactions -json files give, which the sync has not established whole
Schwab ...398: from 5500.44 exact to 5505.94 exact, in -, out -, no gain
  refused:
    flows_unknown: Schwab ...398: no carrier covers 2026-11-07 to 2026-11-10 of the period, so the flows of those days are not known
      fix: export the account's History of those days on schwab.com, of every type and no symbol, then schwabtx import -all-types FILE; or schwabtx transactions -json -n 100000 -lookback N > FILE.json, then schwabtx import FILE.json, N enough days back that the file holds a row of the account from before 2026-11-07: such a file covers only the days strictly between its oldest row's day and its newest's; or schwabtx edit F… -completeness complete, of a History file of those days whose completeness nothing established, if it holds every type and symbol
total: from 12494.69 exact to 12509.63 exact, in -, out -, no gain
  refused:
    flows_unknown: as Schwab ...398's above
  notes:
    history_not_established: Schwab ...135: the flows of 2026-11-07 to 2026-11-10 are those that only schwabtx transactions -json files give, which the sync has not established whole
`, "-account", "...135,...398")
	})
	t.Run("twin", func(t *testing.T) {
		t.Parallel()
		got := golden(t, `
from the end of 2026-11-05 to the end of 2026-11-10, 5 days: -from as asked, to the last day after it that the total has a value
returns after the fees and taxes the accounts paid, with dividends and interest counted when paid; time-weighted leaves aside when money came in or went out, money-weighted counts it

account        time-weighted  a year  money-weighted  a year  gain
Schwab ...135              -       -               -       -     -
total                      -       -               -       -     -
no rate a year over 5 days: a rate a year needs 365 days or more

from 2026-11-05 to 2026-11-10, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...135: from 6986.41 rebuilt to 7253.69 exact, in -, out -, no gain
  refused:
    values_unexplained: Schwab ...135: S4 to S7 does not agree: the rows posted between them leave 250.00 of cash unexplained, which its candidates may explain; the values of the period hold it and its flows do not, so that a return across the stretch would count it as gain or loss
      fix: schwabtx edit -store TWIN Cb51d23a9.1 -link none, if no API row is it
  notes:
    history_not_established: Schwab ...135: the flows of 2026-11-06 to 2026-11-10 are those that only schwabtx transactions -json files give, which the sync has not established whole
total: from 6986.41 rebuilt to 7253.69 exact, in -, out -, no gain
  refused:
    values_unexplained: as Schwab ...135's above
  notes:
    history_not_established: Schwab ...135: the flows of 2026-11-06 to 2026-11-10 are those that only schwabtx transactions -json files give, which the sync has not established whole
`, "-store", twin, "-account", "...135", "-from", "2026-11-05")
		if strings.Contains(got, "3.8") {
			t.Errorf("perf -store TWIN -account ...135 -from 2026-11-05 prints a return across the stretch:\n%s", got)
		}
	})
	t.Run("one day", func(t *testing.T) {
		t.Parallel()
		golden(t, `
from the end of 2026-11-10 to the end of 2026-11-10, 0 days: no snapshot's holdings reach a day before 2026-11-10, the last day that has ended, so the series is that day alone
returns after the fees and taxes the accounts paid, with dividends and interest counted when paid; time-weighted leaves aside when money came in or went out, money-weighted counts it

account        time-weighted  a year  money-weighted  a year  gain
Schwab ...783              -       -               -       -     -
total                      -       -               -       -     -

from 2026-11-10 to 2026-11-10, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...783: from - missing to - missing, in 0.00, out 0.00, no gain
  refused:
    period_end_missing: Schwab ...783 has no value on 2026-11-10, the period's first and last day: no day of the series has one
      fix: what schwabtx values -from 2026-11-10 -to 2026-11-10 -gaps names, which fills the day
total: from - missing to - missing, in 0.00, out 0.00, no gain
  refused:
    period_end_missing: the set's total has no value on 2026-11-10, the period's first and last day: no day of the series has one; Schwab ...783 has no value on the day, which the set's total needs
      fix: what schwabtx values -from 2026-11-10 -to 2026-11-10 -gaps names, which fills the day
`, "-account", "...783")
	})
	t.Run("the first day reached", func(t *testing.T) {
		t.Parallel()
		golden(t, `
from the end of 2026-10-26 to the end of 2026-10-26, 0 days: no snapshot's holdings reach a day before -to, so the series is that day alone
returns after the fees and taxes the accounts paid, with dividends and interest counted when paid; time-weighted leaves aside when money came in or went out, money-weighted counts it

account        time-weighted  a year  money-weighted  a year  gain
Schwab ...135              -       -               -       -  0.00
Schwab ...398              -       -               -       -     -
Schwab ...783              -       -               -       -     -
total                      -       -               -       -     -
no return: no snapshot's holdings reach a day before 2026-10-26, so the series is that day alone, and a return runs from the end of one day to the end of a later one; schwabtx values -from 2026-10-25 -to 2026-10-26 -gaps says what keeps the day before without a value

from 2026-10-26 to 2026-10-26, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...135: from 4912.33 rebuilt to 4912.33 rebuilt, in 0.00, out 0.00, gain 0.00
Schwab ...398: from - missing to - missing, in 0.00, out 0.00, no gain
  refused:
    period_end_missing: Schwab ...398 has no value on 2026-10-26, the period's first and last day: no day of the series has one
      fix: what schwabtx values -from 2026-10-26 -to 2026-10-26 -gaps names, which fills the day
Schwab ...783: from - missing to - missing, in 0.00, out 0.00, no gain
  refused:
    period_end_missing: Schwab ...783 has no value on 2026-10-26, the period's first and last day: no day of the series has one
      fix: what schwabtx values -from 2026-10-26 -to 2026-10-26 -gaps names, which fills the day
total: from - missing to - missing, in 0.00, out 0.00, no gain
  refused:
    period_end_missing: the set's total has no value on 2026-10-26, the period's first and last day: no day of the series has one; Schwab ...398 and Schwab ...783 have no value on the day, which the set's total needs
      fix: what schwabtx values -from 2026-10-26 -to 2026-10-26 -gaps names, which fills the day; or fewer accounts, those that have a value on the day: -account
`, "-to", "2026-10-26")
	})
	t.Run("the first day reached, of a set", func(t *testing.T) {
		t.Parallel()
		golden(t, `
from the end of 2026-10-26 to the end of 2026-10-26, 0 days: no snapshot's holdings reach a day before -to, so the series is that day alone
returns after the fees and taxes the accounts paid, with dividends and interest counted when paid; time-weighted leaves aside when money came in or went out, money-weighted counts it

account        time-weighted  a year  money-weighted  a year  gain
Schwab ...135              -       -               -       -  0.00
total                      -       -               -       -  0.00
no return: no snapshot's holdings reach a day before 2026-10-26, so the series is that day alone, and a return runs from the end of one day to the end of a later one; schwabtx values -account A1 -from 2026-10-25 -to 2026-10-26 -gaps says what keeps the day before without a value

from 2026-10-26 to 2026-10-26, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...135: from 4912.33 rebuilt to 4912.33 rebuilt, in 0.00, out 0.00, gain 0.00
total: from 4912.33 rebuilt to 4912.33 rebuilt, in 0.00, out 0.00, gain 0.00
`, "-account", cashNumber, "-to", "2026-10-26")
	})
	t.Run("refused", func(t *testing.T) {
		t.Parallel()
		want := `no account in the store matches -account "...999"`
		if out, err := run(t, "-account", "11119999"); err == nil || err.Error() != want || out != "" {
			t.Errorf("perf -account 11119999: %v, printed %q; want %s", err, out, want)
		}
	})
}

// cellSeparator separates the cells of a row of a table that writeTable
// writes: two spaces or more; and nextSentence starts the line after a
// row's lines in a summary.
var (
	cellSeparator = regexp.MustCompile(` {2,}`)
	nextSentence  = regexp.MustCompile(`\n[^ ]`)
)

// dashesSaid checks that each - of the table in out, what perf printed,
// has a line that says why: a measure's, a line of its row's sentence in
// the summary that says why it has no return, or that the row is refused,
// or, of a period of no days, the line under the table that says why it
// has none; a rate a year's, its measure's, or the line under the table
// that says why a period of some days but under 365 has none, or a line of
// its row that says why the measure has none; and the gain's, its row's
// sentence, which says no gain.
func dashesSaid(t *testing.T, name, out string) {
	t.Helper()
	parts := strings.SplitN(out, "\n\n", 3)
	if len(parts) != 3 {
		t.Errorf("%s: no table and summary in:\n%s", name, out)
		return
	}
	lines := strings.Split(parts[1], "\n")
	var noRate, noReturn bool
	for _, l := range lines[1:] {
		noRate = noRate || strings.HasPrefix(l, "no rate a year over ")
		noReturn = noReturn || strings.HasPrefix(l, "no return: ")
	}
	for _, l := range lines[1:] {
		cells := cellSeparator.Split(strings.TrimSpace(l), -1)
		if len(cells) != 6 || strings.HasPrefix(l, "no ") {
			continue
		}
		label := cells[0]
		i := strings.Index(parts[2], "\n"+label+": from ")
		if i < 0 {
			t.Errorf("%s: no sentence of %s in:\n%s", name, label, out)
			continue
		}
		block := parts[2][i+1:]
		if j := nextSentence.FindStringIndex(block); j != nil {
			block = block[:j[0]+1]
		}
		said := func(line string) bool { return strings.Contains(block, "\n  "+line) }
		refused := said("refused:\n") || noReturn
		for _, m := range []struct {
			measure, rate int
			name          string
		}{{1, 2, "time-weighted"}, {3, 4, "money-weighted"}} {
			if cells[m.measure] == "-" && !refused && !said("no "+m.name+" return: ") {
				t.Errorf("%s: %s's %s - has no line that says why:\n%s", name, label, m.name, out)
			}
			if cells[m.rate] == "-" && cells[m.measure] != "-" && !noRate && !said("no "+m.name+" rate a year: ") {
				t.Errorf("%s: %s's %s rate a year - has no line that says why:\n%s", name, label, m.name, out)
			}
		}
		if cells[5] == "-" && !strings.HasSuffix(strings.SplitN(block, "\n", 2)[0], ", no gain") {
			t.Errorf("%s: %s's gain - has no line that says why:\n%s", name, label, out)
		}
	}
}

// withBlock returns want, what perf prints, with block, a benchmark's,
// between its table and its summary, as a paragraph of its own.
func withBlock(want, block string) string {
	parts := strings.SplitN(want, "\n\n", 3)
	return parts[0] + "\n\n" + parts[1] + "\n\n" + block + "\n" + parts[2]
}

// benchHead is the first line of a benchmark's block: its symbol, and its
// figure over the period.
var benchHead = regexp.MustCompile(`^(\S+) over the period: `)

// benchSaid checks that each - of the benchmark's block in out, what perf
// printed, has a line that says why, as dashesSaid checks the table's: of
// the period's figure, a line of the block that says why a price return
// has none, or the line under the table that says why a period of no days
// has none; of its rate a year, a line of the block that says why a rate a
// year has none; of a row's figure, its row's own time-weighted -, whose
// line says why, or a line of the block; and of a row's rate a year beside
// a figure, the line under the table that says why a period of some days
// but under 365 has none, its row's own line that says why its
// time-weighted return has no rate a year, or a line of the block. A line
// of the block that says why a price return has none is there only for a -
// that no line of its row, or under the table, says.
func benchSaid(t *testing.T, name, out string) {
	t.Helper()
	parts := strings.SplitN(out, "\n\n", 4)
	if len(parts) < 4 {
		return
	}
	m := benchHead.FindStringSubmatch(parts[2])
	if m == nil {
		return
	}
	sym := m[1]
	var noRate, noReturn bool
	twr := map[string]string{}
	for _, l := range strings.Split(parts[1], "\n")[1:] {
		noRate = noRate || strings.HasPrefix(l, "no rate a year over ")
		noReturn = noReturn || strings.HasPrefix(l, "no return: ")
		if cells := cellSeparator.Split(strings.TrimSpace(l), -1); len(cells) == 6 && !strings.HasPrefix(l, "no ") {
			twr[cells[0]] = cells[1]
		}
	}
	lines := strings.Split(parts[2], "\n")
	var noPrice, noAnnual int
	for _, l := range lines {
		switch {
		case strings.HasPrefix(l, "no "+sym+" price return: "):
			noPrice++
		case strings.HasPrefix(l, "no "+sym+" rate a year: "):
			noAnnual++
		}
	}
	// unsaid counts the - that only a line of the block can say why of.
	unsaid := 0
	first := lines[0]
	if strings.HasSuffix(first, " over the period: -") && !noReturn {
		unsaid++
		if noPrice == 0 {
			t.Errorf("%s: %s's figure over the period - has no line that says why:\n%s", name, sym, out)
		}
	}
	if strings.HasSuffix(first, ", a year -") && noAnnual == 0 {
		t.Errorf("%s: %s's rate a year over the period - has no line that says why:\n%s", name, sym, out)
	}
	if len(lines) < 4 || !strings.HasPrefix(lines[3], "account ") || !strings.HasSuffix(lines[3], " "+sym+" price return  a year") {
		t.Errorf("%s: no table of %s beside each row in:\n%s", name, sym, out)
		return
	}
	for _, l := range lines[4:] {
		cells := cellSeparator.Split(strings.TrimSpace(l), -1)
		if len(cells) != 3 || strings.HasPrefix(l, "no ") || strings.HasPrefix(l, "  ") {
			break
		}
		label, figure, rate := cells[0], cells[1], cells[2]
		own, ok := twr[label]
		if !ok {
			t.Errorf("%s: %s beside %s, which the table has no row of:\n%s", name, sym, label, out)
			continue
		}
		if figure == "-" && own != "-" {
			unsaid++
			if noPrice == 0 {
				t.Errorf("%s: %s beside %s, - has no line that says why:\n%s", name, sym, label, out)
			}
		}
		if rate == "-" && figure != "-" && !noRate && noAnnual == 0 {
			sentence := ""
			if i := strings.Index(parts[3], "\n"+label+": from "); i >= 0 {
				sentence = parts[3][i+1:]
				if j := nextSentence.FindStringIndex(sentence); j != nil {
					sentence = sentence[:j[0]+1]
				}
			}
			if !strings.Contains(sentence, "\n  no time-weighted rate a year: ") {
				t.Errorf("%s: %s beside %s, its rate a year - has no line that says why:\n%s", name, sym, label, out)
			}
		}
	}
	if noPrice > unsaid {
		t.Errorf("%s: %d lines say why %s has no price return, of %d - that no other line says:\n%s", name, noPrice, sym, unsaid, out)
	}
}

// benchmarkDocsBlock checks that docs/store.md's example of a benchmark's
// block under "What perf prints" is block, what perf prints of ...135 with
// -benchmark VTI, and that its line that says what kind of return it is
// names open question Q8.
func benchmarkDocsBlock(t *testing.T, block string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "store.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, doc, _ := strings.Cut(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n### What perf prints\n")
	doc, _, _ = strings.Cut(doc, "\n### ")
	var shown string
	for _, b := range fencedBlocks(doc) {
		if strings.HasPrefix(b, "VTI over the period: ") {
			shown = b
		}
	}
	if shown != block {
		t.Errorf("docs/store.md's example of a benchmark's block under What perf prints:\n%s\nis not what perf prints:\n%s", shown, block)
	}
	if label := strings.SplitN(shown, "\n", 3); len(label) < 2 || !strings.Contains(label[1], "(open question Q8)") {
		t.Errorf("docs/store.md's example of a benchmark's block says what kind of return it is without naming open question Q8:\n%s", shown)
	}
}

// benchmarkDocsJSON checks that the two blocks of docs/store.md under
// "perf -json" that show a benchmark, the report's and a result's, are
// what out, what perf -json printed of ...135 with -benchmark " vti ", gives
// at the top and in its first result; and that the list of its fields
// names each key of either.
func benchmarkDocsJSON(t *testing.T, out string) {
	t.Helper()
	read := func(name, s string) map[string]any {
		d := json.NewDecoder(strings.NewReader(s))
		d.UseNumber()
		var v map[string]any
		if err := d.Decode(&v); err != nil {
			t.Fatalf("%s is not JSON: %v\n%s", name, err, s)
		}
		return v
	}
	got := read("perf -json", out)
	results, _ := got["results"].([]any)
	if len(results) == 0 {
		t.Fatalf("perf -json has no result:\n%s", out)
	}
	first, _ := results[0].(map[string]any)
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "store.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, doc, _ := strings.Cut(strings.ReplaceAll(string(raw), "\r\n", "\n"), "### `perf -json`")
	doc, _, _ = strings.Cut(doc, "\n## ")
	keys := map[string]bool{}
	var walk func(v any)
	walk = func(v any) {
		if m, ok := v.(map[string]any); ok {
			for k, x := range m {
				keys[k] = true
				walk(x)
			}
		}
	}
	for _, c := range []struct {
		name, first string
		want        any
	}{
		{"the report's", `"symbol"`, got["benchmark"]},
		{"a result's", `"price_return"`, first["benchmark"]},
	} {
		_, block, _ := strings.Cut(doc, "```json\n\"benchmark\": {\n  "+c.first)
		block, _, _ = strings.Cut(block, "```")
		shown := read("docs/store.md's block of "+c.name+" benchmark", "{\"benchmark\": {"+c.first+block+"}")["benchmark"]
		if !reflect.DeepEqual(shown, c.want) {
			t.Errorf("docs/store.md's block of %s benchmark under perf -json:\n%v\nis not what perf -json writes:\n%v", c.name, shown, c.want)
		}
		walk(c.want)
	}
	_, entries, _ := strings.Cut(doc, "\n- a result's `benchmark`:")
	entries, _, _ = strings.Cut(entries, "\n\n")
	for k := range keys {
		if !strings.Contains(entries, "`"+k+"`") {
			t.Errorf("docs/store.md's entries of a benchmark under perf -json do not name %s; they say:\n%s", k, entries)
		}
	}
}

// samePerfJSON checks that out, what perf -json printed, holds rep as
// perf -json says it writes it: rules, the version of the valuation's
// rules; the period, and lastEnded as the last day that has ended; the
// accounts, each with the masked number that in gives it; and of each
// account, then of the total, the row of values -json's summary of it
// (summaryOf), the notes of its first and last day that it rests on, and
// its two returns, each rate as perf.Pct writes it, why beside each rate
// that has none, and the days that a measure runs over null unless it has
// a figure, or is a money-weighted return that no rate fits or several
// do, and a time-weighted return approximate only when it has a figure
// and gaps, which it lists all the same when a large one leaves it none;
// every field there, a list with nothing in it [] and a figure that there
// is none of null; a benchmark's, null when rep has none: at the top, its
// symbol, the ref of its basis read, null when there is none, the close
// of each end, its session and its figure as values -json writes a price,
// null when the end has none, the notes of each, and its price return;
// and in each result, its price return beside the row and the notes of
// the closes that it rests on; and each command in a text naming the
// store at path, as withStore writes it. The order of the fields is not
// checked: the golden of perf -json holds it.
func samePerfJSON(t *testing.T, name, out, path string, in *history.ValuationInput, rules int, lastEnded nytime.Date, rep perf.Report) {
	t.Helper()
	// generic returns v as encoding/json reads it back, its numbers as
	// json.Number, and canonical writes that, the fields of each object in
	// the order of their names, so that two that hold the same are written
	// the same.
	generic := func(v any) any {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		d := json.NewDecoder(bytes.NewReader(b))
		d.UseNumber()
		var g any
		if err := d.Decode(&g); err != nil {
			t.Fatal(err)
		}
		return g
	}
	canonical := func(v any) string {
		b, err := json.MarshalIndent(generic(v), "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	d := json.NewDecoder(strings.NewReader(out))
	d.UseNumber()
	var got map[string]any
	if err := d.Decode(&got); err != nil {
		t.Errorf("%s is not JSON: %v\n%s", name, err, out)
		return
	}
	pct := func(x *float64) any {
		if x == nil {
			return nil
		}
		v, _ := perf.Pct(*x)
		return json.Number(v)
	}
	pcts := func(xs []float64) []any {
		out := []any{}
		for i := range xs {
			out = append(out, pct(&xs[i]))
		}
		return out
	}
	why := func(w *perf.Why) any {
		if w == nil {
			return nil
		}
		return map[string]any{"code": w.Code, "text": withStore(path, w.Text)}
	}
	masked := map[int64]string{}
	for _, a := range in.Accounts {
		masked[a.ID] = a.Masked
	}
	accounts := []any{}
	for _, r := range rep.Accounts {
		accounts = append(accounts, map[string]any{"account_id": r.AccountID, "account": masked[r.AccountID], "label": r.Label})
	}
	priceReturn := func(x perf.BenchmarkReturn) map[string]any {
		return map[string]any{"cumulative_pct": pct(x.Cumulative), "annual_pct": pct(x.Annual), "none": why(x.None), "annual_none": why(x.AnnualNone)}
	}
	closeOf := func(c *valuation.BenchmarkClose) (any, any) {
		if c == nil {
			return nil, reasons(path, nil)
		}
		if c.Price == nil {
			return nil, reasons(path, c.Notes)
		}
		return map[string]any{"session": c.Session, "close": json.Number(priceText(c.Price.PerUnit))}, reasons(path, c.Notes)
	}
	p := rep.Period
	want := map[string]any{
		"rules": rules, "return_rules": perf.Version, "from": p.From, "to": p.To, "days": p.Days, "from_is": p.FromIs, "to_is": p.ToIs,
		"last_ended": lastEnded, "accounts": accounts, "benchmark": nil,
	}
	if b := rep.Benchmark; b != nil {
		bj := map[string]any{"symbol": b.Symbol, "read": nil, "price_return": priceReturn(b.Price)}
		if b.Read != "" {
			bj["read"] = b.Read
		}
		bj["start"], bj["start_notes"] = closeOf(b.Start)
		bj["end"], bj["end_notes"] = closeOf(b.End)
		want["benchmark"] = bj
	}
	var results []any
	rows := rep.Accounts
	if len(rows) > 0 {
		rows = append(slices.Clone(rows), rep.Total)
	}
	for _, r := range rows {
		row := generic(summaryOf(path, r.Label, r.In)).(map[string]any)
		row["start_notes"], row["end_notes"] = reasons(path, r.StartNotes), reasons(path, r.EndNotes)
		tw, mw := r.TWR, r.MWR
		gaps := []any{}
		for _, g := range tw.Gaps {
			gaps = append(gaps, map[string]any{"from": g.From, "to": g.To, "large": g.Large})
		}
		twj := map[string]any{
			"cumulative_pct": pct(tw.Cumulative), "annual_pct": pct(tw.Annual), "none": why(tw.None), "annual_none": why(tw.AnnualNone),
			"from": nil, "to": nil, "days": nil, "held_days": nil, "approximate": tw.Cumulative != nil && len(tw.Gaps) > 0, "gaps": gaps,
		}
		if tw.Cumulative != nil {
			twj["from"], twj["to"], twj["days"], twj["held_days"] = tw.From, tw.To, tw.Days, tw.Held
		}
		mwj := map[string]any{
			"cumulative_pct": pct(mw.Cumulative), "annual_pct": pct(mw.Annual), "none": why(mw.None), "annual_none": why(mw.AnnualNone),
			"from": nil, "to": nil, "days": nil, "roots_cumulative_pct": pcts(mw.RootsCumulative), "roots_annual_pct": pcts(mw.RootsAnnual),
		}
		if mw.Cumulative != nil || mw.None != nil && (mw.None.Code == returns.NoRoot || mw.None.Code == returns.MultipleRoots) {
			mwj["from"], mwj["to"], mwj["days"] = mw.From, mw.To, mw.Days
		}
		row["time_weighted"], row["money_weighted"], row["benchmark"] = twj, mwj, nil
		if b := r.Benchmark; b != nil {
			row["benchmark"] = map[string]any{"price_return": priceReturn(b.Price), "notes": reasons(path, b.Notes)}
		}
		results = append(results, row)
	}
	gotResults, _ := got["results"].([]any)
	delete(got, "results")
	if g, w := canonical(got), canonical(want); g != w {
		t.Errorf("%s:\n%s\nwant\n%s", name, g, w)
	}
	if len(gotResults) != len(results) {
		t.Errorf("%s has %d results, want %d:\n%s", name, len(gotResults), len(results), out)
		return
	}
	for i := range results {
		if g, w := canonical(gotResults[i]), canonical(results[i]); g != w {
			t.Errorf("%s, result %d:\n%s\nwant\n%s", name, i, g, w)
		}
	}
}

// perfIn returns what Series.Returns gives of the row of id over from to
// to, nothing refused: its first and last days exact, of start and end,
// what flowed in and out, and the gain, all in cents.
func perfIn(id int64, from, to nytime.Date, start, end, in, out int64) valuation.ReturnsInput {
	return valuation.ReturnsInput{
		AccountID: id, From: from, To: to,
		Start:   valuation.Day{Day: from, Mark: valuation.Exact, Cents: new(start)},
		End:     valuation.Day{Day: to, Mark: valuation.Exact, Cents: new(end)},
		InCents: in, OutCents: out, FlowsKnown: true, GainCents: new(end - start - in + out),
	}
}

// why returns a Why of a figure that has no number.
func why(code, text string) *perf.Why { return &perf.Why{Code: code, Text: text} }

// noTWR and noMWR return a measure that has no number, nor a rate a year,
// for the reason of code and text.
func noTWR(code, text string) perf.TimeWeighted {
	w := why(code, text)
	return perf.TimeWeighted{None: w, AnnualNone: w}
}

func noMWR(code, text string) perf.MoneyWeighted {
	w := why(code, text)
	return perf.MoneyWeighted{None: w, AnnualNone: w}
}

// largeGap returns a time-weighted return that has no number, nor a rate a
// year, for a Large run among gaps, large_gap, as perf gives it: its text,
// runs and what follows them, says that the runs, or the days of the
// values after them, hold a flow of 10% or more of the capital, and names
// the command of values with args.
func largeGap(runs, args string, gaps ...returns.Gap) perf.TimeWeighted {
	w := why(perf.LargeGap, runs+" a flow of 10% or more of the capital, across which Modified Dietz may be far from the true "+
		"time-weighted return, so a value is needed on them; schwabtx values "+args+" -gaps says what fills them")
	return perf.TimeWeighted{None: w, AnnualNone: w, Gaps: gaps}
}

// under returns why a measure over the days of over has no rate a year.
func under(over string) *perf.Why {
	return why(perf.UnderAYear, "over "+over+": a rate a year needs 365 days or more")
}

// writePerf writes reports, built here as perf.Of gives them, each figure
// as perf works it out of the values and flows of its row, but those that
// no input gives: the period's line and the basis; the table, each rate as
// PctText writes it, a time-weighted figure that bridges a run of days
// without a value after ~, its rate a year's as its return's, and a cell
// with no figure -, as a time-weighted return that would bridge a large run
// has, and the gain; under it, why a period of some days but under 365 has
// no rate a year, which a period of exactly 365 days has no line of, and
// why a period of no days has no return, unless every row is refused; then
// values' summary of each row, with perf's lines under its sentence, in
// their order: why a measure that is not refused has no return, the rates
// that fit the cash when several do, and each is in range, and a year only
// when a rate a year would be given; the days of a measure's figure that
// are not the period's; each run of days without a value that the
// time-weighted return's figure bridges, up to three, whose days, or the
// day of the value after them, hold a flow, with the command of values that
// says what fills it, which names an account's ref, and the total's set
// only when -account chose it, or, past three runs, how many there are; of
// a time-weighted return that would bridge a run whose flow is 10% of the
// capital or more, which has no figure, the days of each such run, up to
// three, or past three how many, and the command of values that says what
// fills them, beside runs that are not large too; over a period of 365 days
// or more, exactly 365 among them, why a measure that has a figure has no
// rate a year; and what the first and last day of a row that has a figure
// of either measure rest on, which may yet change it, though not of a row
// that is refused. Every - of a table has a line that says why. With a
// benchmark, its block sits between the table and the summary, the table
// as it is without one: its figure over the period, with its closes, and a
// rate a year over 365 days or more, exactly 365 among them, but not over
// 364; what kind of return it is, an index's without Q8; its figure beside
// each row; and its lines, each once: why a figure has none, but a row's
// that carries its row's reason, or the reason of the line under the
// table; why a rate a year has none, over 365 days or more, but a row's
// whose own has none for that reason; that it counts no growth on the days
// a row held nothing; and what the closes of its figures rest on. Every -
// of the block has a line that says why (benchSaid).
// writePerfJSON writes each report as perf -json says it does
// (samePerfJSON), its texts' commands naming the store with -store when it
// is not the one that a command opens without it.
func TestPerfWriters(t *testing.T) {
	t.Parallel()
	store := filepath.Join(t.TempDir(), "history.db")
	provisional := valuation.Reason{
		Code: "close_provisional", IDs: []string{"VTI"}, Refs: []string{"P4"},
		Text: "VTI's close of 2026-11-10, as P4 served it, may yet change: P4 was answered before Schwab settled the candle, " +
			"which it does by 06:00 New York the next day; schwabtx prices -symbols VTI reads it again",
	}
	// unconfirmed returns the note of day, exact as of snapshot, which was
	// fetched before the day's end, after the session of market.
	unconfirmed := func(snapshot string, day, market nytime.Date) valuation.Reason {
		return valuation.Reason{
			Code: "unconfirmed", Refs: []string{snapshot},
			Text: fmt.Sprintf("%s was fetched before the end of %s, and nothing confirms the rows posted from then to the end of the day: "+
				"no carrier covers every day from %s to it, and no snapshot fetched after it is reached through stretches that agree",
				snapshot, day, market),
		}
	}
	// R1 is ...135's ends, the first of them unconfirmed and the last
	// resting on a close that may yet change, and its deposit of 2000.00 on
	// 2026-10-29, with every day between them missing, which is 30% of its
	// capital, so that ...135 and the total have no time-weighted return;
	// and ...783 funded on 2026-10-29 and emptied on 2026-11-08, of a set
	// that -account chose.
	r1 := perf.Period{
		From: "2026-10-26", To: "2026-11-10", Days: 15, FromIs: perf.FirstValued, ToIs: perf.LastValued, FirstValued: "2026-10-26",
		LastValued: "2026-11-10", Narrowed: true,
	}
	whole := []returns.Gap{{From: "2026-10-26", To: "2026-11-10", Large: true}}
	started := []valuation.Reason{unconfirmed("S1", r1.From, "2026-10-23")}
	// R2 is a month whose rows bridge runs of days without a value: two,
	// the second of them large; four, none large; and five, the first and
	// the fourth large; and the total's one, large, which holds them all.
	// Only the row of four has a time-weighted return.
	r2 := perf.Period{From: "2026-03-01", To: "2026-03-31", Days: 30, FromIs: perf.Asked, ToIs: perf.Asked}
	under30 := under("30 days")
	// R3 is three years, over which each row has none of a figure for
	// another reason; ...102, which has a money-weighted figure alone, and
	// ...107, which has a time-weighted one alone, end on a day that may yet
	// change, as ...109 does.
	r3 := perf.Period{
		From: "2021-01-01", To: "2024-01-01", Days: 1095, FromIs: perf.FirstValued, ToIs: perf.LastValued, FirstValued: "2021-01-01",
		LastValued: "2024-01-01",
	}
	unexplained := valuation.Refusal{
		Code: "values_unexplained", Refs: []string{"S8", "S9"},
		Text: "Schwab ...109: S8 to S9 does not agree: the rows posted between them leave 250.00 of cash unexplained, which its " +
			"candidates may explain; the values of the period hold it and its flows do not, so that a return across the stretch would " +
			"count it as gain or loss",
		Fix: "schwabtx edit Cb51d23a9.1 -link none, if no API row is it",
	}
	ended3 := func(snapshot string) []valuation.Reason {
		return []valuation.Reason{unconfirmed(snapshot, r3.To, "2023-12-29")}
	}
	refusedIn := func(id int64) valuation.ReturnsInput {
		in := perfIn(id, r3.From, r3.To, 100_000, 110_000, 0, 0)
		in.FlowsKnown, in.InCents, in.GainCents, in.Refused = false, 0, nil, []valuation.Refusal{unexplained}
		return in
	}
	refused := why(perf.Refused, "the store does not support a return over the period, for what refused says")
	// R4 is 400 days: the research's MD-C, 1000.00 flat, then 100,000.00
	// put in on the last day, which a run of 30 days without a value
	// holds, so that the account, and the total, have no time-weighted
	// return, where Modified Dietz would give 11.54% against a true 0.495%,
	// and 10.48% a year; an account emptied on 2026-01-01 and funded again
	// 40 days later; and one funded on 2026-04-24, its first deposit.
	r4 := perf.Period{
		From: "2025-10-06", To: "2026-11-10", Days: 400, FromIs: perf.FirstValued, ToIs: perf.LastValued, FirstValued: "2025-10-06",
		LastValued: "2026-11-10",
	}
	// R5 are periods of no days, each of a pair of the rules that can
	// choose one.
	day := func(fromIs, toIs string, d nytime.Date) perf.Period {
		return perf.Period{From: d, To: d, FromIs: fromIs, ToIs: toIs, Narrowed: true}
	}
	asked := noTWR(perf.NoDays, "-from and -to are one day, and a return runs from the end of one day to the end of a later one: the "+
		"return of 2026-11-10 alone runs from the end of 2026-11-09, as -from 2026-11-09 -to 2026-11-10, and needs a value on 2026-11-09 "+
		"and the flows of 2026-11-10")
	askedM := perf.MoneyWeighted{None: asked.None, AnnualNone: asked.None}
	missing := func(text string) valuation.ReturnsInput {
		return valuation.ReturnsInput{
			From: "2026-11-10", To: "2026-11-10", FlowsKnown: true,
			Start:   valuation.Day{Day: "2026-11-10", Mark: valuation.Missing},
			End:     valuation.Day{Day: "2026-11-10", Mark: valuation.Missing},
			Refused: []valuation.Refusal{{Code: "period_end_missing", Text: text, Fix: "what schwabtx values -from 2026-11-10 -to 2026-11-10 -gaps names, which fills the day"}},
		}
	}
	ended := noTWR(perf.NoDays, "-from 2026-11-10 is the last day that has ended, and a return runs from the end of one day to the end "+
		"of a later one")
	reached := noTWR(perf.NoDays, "no snapshot's holdings reach a day before 2026-10-26, so the series is that day alone, and a return "+
		"runs from the end of one day to the end of a later one; schwabtx values -account A1 -from 2026-10-25 -to 2026-10-26 -gaps says "+
		"what keeps the day before without a value")
	// R6 is ...135 from 2026-11-09 to 2026-11-10, a loss.
	r6 := perf.Period{From: "2026-11-09", To: "2026-11-10", Days: 1, FromIs: perf.Asked, ToIs: perf.Asked, Narrowed: true}
	r6In := perfIn(1, r6.From, r6.To, 702_074, 700_369, 0, 0)
	r6In.Start.Mark = valuation.Rebuilt
	r6In.Notes = []valuation.Reason{{
		Code: "history_not_established",
		Text: "Schwab ...135: the flows of 2026-11-10 are those that only schwabtx transactions -json files give, which the sync has not " +
			"established whole",
	}}
	loss := perf.Result{
		AccountID: 1, Label: "Schwab ...135", In: r6In,
		TWR: perf.TimeWeighted{Cumulative: new(-0.002428518931052892), AnnualNone: under("1 day"), From: r6.From, To: r6.To, Days: 1, Held: 1},
		MWR: perf.MoneyWeighted{Cumulative: new(-0.0024285189310529285), AnnualNone: under("1 day"), From: r6.From, To: r6.To, Days: 1},
	}
	lossTotal := loss
	lossTotal.AccountID, lossTotal.Label, lossTotal.In.AccountID = 0, "total", 0
	// R7 is R2's month of one account whose cash two rates fit, as X-1's
	// does: 100.00, 2.00 put in on 2026-03-03 and on 2026-03-08, 239.00
	// taken out on 2026-03-16, which empties it, and 137.00 put in on
	// 2026-03-31 and lost that day; its time-weighted return bridges two
	// runs of days without a value, each too little to be large, and each
	// day from 2026-03-12 to the withdrawal has a value, so that no run
	// holds the withdrawal, which would be large.
	roots := why(returns.MultipleRoots, "2 rates fit the cash from the end of 2026-03-01 to the end of 2026-03-31, so the money-weighted "+
		"return is not one number")
	three := perf.Result{
		AccountID: 1, Label: "Schwab ...301", In: perfIn(1, r2.From, r2.To, 10_000, 0, 14_100, 23_900),
		TWR: perf.TimeWeighted{
			Cumulative: new(-1.0), AnnualNone: under30, From: r2.From, To: r2.To, Days: 30, Held: 16,
			Gaps: []returns.Gap{{From: "2026-03-01", To: "2026-03-05"}, {From: "2026-03-05", To: "2026-03-12"}},
		},
		MWR: perf.MoneyWeighted{
			None: roots, AnnualNone: roots, From: r2.From, To: r2.To, Days: 30,
			RootsCumulative: []float64{0.17766257856379855, 0.5111428558271685},
		},
	}
	threeTotal := three
	threeTotal.AccountID, threeTotal.Label, threeTotal.In.AccountID = 0, "total", 0
	// R8 is a year of exactly 365 days. ...401 puts 50.00 in on
	// 2025-01-02, which a run of days without a value holds, too little to
	// be large, so that its time-weighted return and its rate a year are
	// both approximate; ...402 is emptied on 2025-01-02 and funded again on
	// 2025-07-02, so that it held nothing on 180 of the year's days and its
	// time-weighted return has no rate a year; and the total, which has a
	// value on the year's ends alone, bridges the whole year, its flows too
	// little to be large.
	r8 := perf.Period{
		From: "2025-01-01", To: "2026-01-01", Days: 365, FromIs: perf.FirstValued, ToIs: perf.LastValued, FirstValued: "2025-01-01",
		LastValued: "2026-01-01",
	}
	// R9 is R1 beside VTI, whose close of 2026-11-10, which the period's
	// figure rests on, may yet change, as R1's end does: ...135 and the
	// total, which have no time-weighted return, carry its reason; ...783
	// held nothing on 4 of its 11 days, emptied on 2026-10-31 and funded
	// again on 2026-11-05, so that VTI is chained over the 7 that it held
	// something on; and ...784, funded on 2026-11-03, has a time-weighted
	// return from the end of 2026-11-02, whose session P4 served no candle
	// of.
	closeOf := func(day, session nytime.Date, perUnit float64, ref string, notes ...valuation.Reason) *valuation.BenchmarkClose {
		return &valuation.BenchmarkClose{
			Day: day, Session: session, Price: &valuation.Price{Source: "close", Session: session, PerUnit: perUnit, From: ref}, Notes: notes,
		}
	}
	priced := func(x float64, annual *float64, w *perf.Why) perf.BenchmarkReturn {
		return perf.BenchmarkReturn{Cumulative: &x, Annual: annual, AnnualNone: w}
	}
	noPrice := func(w *perf.Why) perf.BenchmarkReturn { return perf.BenchmarkReturn{None: w, AnnualNone: w} }
	carried := func(t perf.TimeWeighted) *perf.RowBenchmark { return &perf.RowBenchmark{Price: noPrice(t.None)} }
	vti := &perf.Benchmark{
		Symbol: "VTI", Read: "P4", Start: closeOf(r1.From, r1.From, 305.10, "P4"), End: closeOf(r1.To, r1.To, 313.00, "P4", provisional),
		Price: priced(0.025893149786955005, nil, under("15 days")),
	}
	gap9 := largeGap("the days between 2026-10-26 and 2026-11-10 have no value, and they, or 2026-11-10, hold",
		"-account A1 -from 2026-10-26 -to 2026-11-10", whole...)
	gap9Total := largeGap("the days between 2026-10-26 and 2026-11-10 have no value, and they, or 2026-11-10, hold",
		"-account A1,A3,A4 -from 2026-10-26 -to 2026-11-10", whole...)
	halt := why("no_candle", "P4 asked for VTI's session of 2026-11-02 and served no candle of it, as of a halt, and no other session's "+
		"close stands for it")
	r9 := []perf.Result{
		{
			AccountID: 1, Label: "Schwab ...135", In: perfIn(1, r1.From, r1.To, 491_233, 700_369, 200_000, 0), EndNotes: []valuation.Reason{provisional},
			TWR: gap9, MWR: perf.MoneyWeighted{Cumulative: new(0.01403358477080693), AnnualNone: under("15 days"), From: r1.From, To: r1.To, Days: 15},
			Benchmark: carried(gap9),
		},
		{
			AccountID: 3, Label: "Schwab ...783", In: perfIn(3, r1.From, r1.To, 0, 0, 200_000, 202_000),
			TWR: perf.TimeWeighted{Cumulative: new(0.010025), AnnualNone: under("11 days"), From: "2026-10-28", To: "2026-11-08", Days: 11, Held: 7},
			MWR: perf.MoneyWeighted{
				Cumulative: new(0.010031), AnnualNone: under("11 days, with the day of its first deposit"), From: "2026-10-29", To: "2026-11-08",
				Days: 10,
			},
			Benchmark: &perf.RowBenchmark{Price: priced(0.01734082505646417, nil, under("11 days"))},
		},
		{
			AccountID: 4, Label: "Schwab ...784", In: perfIn(4, r1.From, r1.To, 0, 51_000, 50_000, 0),
			TWR: perf.TimeWeighted{Cumulative: new(0.02), AnnualNone: under("8 days"), From: "2026-11-02", To: r1.To, Days: 8, Held: 8},
			MWR: perf.MoneyWeighted{
				Cumulative: new(0.020000000000000018), AnnualNone: under("8 days, with the day of its first deposit"), From: "2026-11-03",
				To: r1.To, Days: 7,
			},
			Benchmark: &perf.RowBenchmark{Price: noPrice(halt)},
		},
	}
	r9Total := perf.Result{
		Label: "total", In: perfIn(0, r1.From, r1.To, 491_233, 751_369, 450_000, 202_000), EndNotes: []valuation.Reason{provisional},
		TWR: gap9Total, MWR: perf.MoneyWeighted{Cumulative: new(0.014126614368229082), AnnualNone: under("15 days"), From: r1.From, To: r1.To, Days: 15},
		Benchmark: carried(gap9Total),
	}
	// R10 is R4's 400 days beside $SPX, an index: ...201 and the total
	// carry their reason; ...202, which held nothing on 39 of its days, and
	// ...203, from the eve of its first deposit, have no rate a year beside
	// them, for the reason that their own has none; and the period's
	// figure, and that beside ...204, which has a rate a year of its own,
	// have none, too large to give, as no close over 365 days or more gives
	// and a report built by hand may.
	tooLarge := why(perf.TooLarge, "the rate a year is too large to give")
	spx := &perf.Benchmark{
		Symbol: "$SPX", Read: "P7", Start: closeOf(r4.From, r4.From, 6740.28, "P7"), End: closeOf(r4.To, r4.To, 7012.55, "P7"),
		Price: priced(0.04039446432492433, nil, tooLarge),
	}
	gap10 := largeGap("the days between 2026-10-11 and 2026-11-10 have no value, and they, or 2026-11-10, hold",
		"-account A1 -from 2026-10-11 -to 2026-11-10", returns.Gap{From: "2026-10-11", To: r4.To, Large: true})
	gap10Total := largeGap("the days between 2025-10-06 and 2026-11-10 have no value, and they, or 2026-11-10, hold",
		"-from 2025-10-06 -to 2026-11-10", returns.Gap{From: r4.From, To: r4.To, Large: true})
	heldNothing := why(perf.HeldNothing, "it held nothing on 39 of its 400 days, which a rate a year would count")
	r10 := []perf.Result{
		{
			AccountID: 1, Label: "Schwab ...201", In: perfIn(1, r4.From, r4.To, 100_000, 10_149_995, 10_000_000, 0), TWR: gap10,
			MWR:       perf.MoneyWeighted{Cumulative: new(0.49994999999999706), Annual: new(0.44767163085519285), From: r4.From, To: r4.To, Days: 400},
			Benchmark: carried(gap10),
		},
		{
			AccountID: 2, Label: "Schwab ...202", In: perfIn(2, r4.From, r4.To, 500_000, 540_000, 500_000, 550_000),
			TWR:       perf.TimeWeighted{Cumulative: new(0.18800000000000017), AnnualNone: heldNothing, From: r4.From, To: r4.To, Days: 400, Held: 361},
			MWR:       perf.MoneyWeighted{Cumulative: new(0.2198033283707889), Annual: new(0.1987799077772006), From: r4.From, To: r4.To, Days: 400},
			Benchmark: &perf.RowBenchmark{Price: priced(0.03763251540318091, nil, heldNothing)},
		},
		{
			AccountID: 3, Label: "Schwab ...203", In: perfIn(3, r4.From, r4.To, 0, 216_000, 200_000, 0),
			TWR: perf.TimeWeighted{Cumulative: new(0.08000000000000007), AnnualNone: under("201 days"), From: "2026-04-23", To: r4.To, Days: 201, Held: 201},
			MWR: perf.MoneyWeighted{
				Cumulative: new(0.08000000000000003), AnnualNone: under("201 days, with the day of its first deposit"), From: "2026-04-24",
				To: r4.To, Days: 200,
			},
			Benchmark: &perf.RowBenchmark{Price: priced(0.030988992571051366, nil, under("201 days"))},
		},
		{
			AccountID: 4, Label: "Schwab ...204", In: perfIn(4, r4.From, r4.To, 100_000, 110_000, 0, 0),
			TWR:       perf.TimeWeighted{Cumulative: new(0.1), Annual: new(0.09093424758781578), From: r4.From, To: r4.To, Days: 400, Held: 400},
			MWR:       perf.MoneyWeighted{Cumulative: new(0.1), Annual: new(0.09093424758781578), From: r4.From, To: r4.To, Days: 400},
			Benchmark: &perf.RowBenchmark{Price: priced(0.04039446432492433, nil, tooLarge)},
		},
	}
	r10Total := perf.Result{
		Label: "total", In: perfIn(0, r4.From, r4.To, 700_000, 11_015_995, 10_700_000, 550_000), TWR: gap10Total,
		MWR:       perf.MoneyWeighted{Cumulative: new(0.2584831095480411), Annual: new(0.233419313122317), From: r4.From, To: r4.To, Days: 400},
		Benchmark: carried(gap10Total),
	}
	// R11 is R1 beside VTI, whose closes P5, answered on 2026-11-11, raised
	// by a factor before 2026-11-05: the period's figure, and those of
	// ...135 and the total, which run across it, have none, for one reason,
	// while ...783's, which ends on 2026-11-03, has a figure; P5's close of
	// 2026-11-10, which may yet change, is that of no figure, and has no
	// line.
	raised := why("adjustment_unknown", "P5's closes of VTI before 2026-11-05 are P4's times 1.03, which is no split's ratio, and raises them, "+
		"as no adjustment that Schwab is known to make does (open question Q8): a return across the days from 2026-11-05 to 2026-11-09, "+
		"within which it took effect, is not known; a period that ends before 2026-11-05, or starts on or after 2026-11-09, has a figure")
	r11 := []perf.Result{
		{
			AccountID: 1, Label: "Schwab ...135", In: perfIn(1, r1.From, r1.To, 491_233, 700_369, 200_000, 0),
			TWR:       perf.TimeWeighted{Cumulative: new(0.013052183755), AnnualNone: under("15 days"), From: r1.From, To: r1.To, Days: 15, Held: 15},
			MWR:       perf.MoneyWeighted{Cumulative: new(0.01403358477080693), AnnualNone: under("15 days"), From: r1.From, To: r1.To, Days: 15},
			Benchmark: &perf.RowBenchmark{Price: noPrice(raised)},
		},
		{
			AccountID: 3, Label: "Schwab ...783", In: perfIn(3, r1.From, r1.To, 0, 0, 100_000, 101_000),
			TWR: perf.TimeWeighted{Cumulative: new(0.010000000000000009), AnnualNone: under("6 days"), From: "2026-10-28", To: "2026-11-03", Days: 6, Held: 6},
			MWR: perf.MoneyWeighted{
				Cumulative: new(0.010000000000000005), AnnualNone: under("6 days, with the day of its first deposit"), From: "2026-10-29",
				To: "2026-11-03", Days: 5,
			},
			Benchmark: &perf.RowBenchmark{Price: priced(0.020170547720564258, nil, under("6 days"))},
		},
	}
	r11Total := perf.Result{
		Label: "total", In: perfIn(0, r1.From, r1.To, 491_233, 700_369, 300_000, 101_000),
		TWR:       perf.TimeWeighted{Cumulative: new(0.013105), AnnualNone: under("15 days"), From: r1.From, To: r1.To, Days: 15, Held: 15},
		MWR:       perf.MoneyWeighted{Cumulative: new(0.014126614368229082), AnnualNone: under("15 days"), From: r1.From, To: r1.To, Days: 15},
		Benchmark: &perf.RowBenchmark{Price: noPrice(raised)},
	}
	vtiRaised := &perf.Benchmark{
		Symbol: "VTI", Read: "P5", Start: closeOf(r1.From, r1.From, 305.10, "P5"), End: closeOf(r1.To, r1.To, 313.00, "P5", valuation.Reason{
			Code: "close_provisional", IDs: []string{"VTI"}, Refs: []string{"P5"},
			Text: "VTI's close of 2026-11-10, as P5 served it, may yet change: P5 was answered before Schwab settled the candle, " +
				"which it does by 06:00 New York the next day; schwabtx prices -symbols VTI reads it again",
		}),
		Price: noPrice(raised),
	}
	// SPY, never read, has no figure, over the period nor beside a row.
	noRead := why("no_price_read", "the store holds no read of SPY's daily prices that served candles: schwabtx prices -symbols SPY")
	neverRead := append(slices.Clone(r11), r11Total)
	for i := range neverRead {
		neverRead[i].Benchmark = &perf.RowBenchmark{Price: noPrice(noRead)}
	}
	// benchAsked is asked's reason of a benchmark's price return, which
	// needs no value or flows.
	benchAsked := &perf.Why{Code: perf.NoDays, Text: "-from and -to are one day, and a return runs from the end of one day to the end " +
		"of a later one: the return of 2026-11-10 alone runs from the end of 2026-11-09, as -from 2026-11-09 -to 2026-11-10"}
	// noDays returns VTI over a period of no days, which has no figure for
	// the period's reason, w, and looks up no close.
	noDays := func(w *perf.Why) *perf.Benchmark {
		return &perf.Benchmark{Symbol: "VTI", Read: "P4", Price: noPrice(w)}
	}
	refusedTWR := perf.TimeWeighted{None: refused, AnnualNone: refused}
	// R12 is R1's days, from -from 2026-10-26, before the first session that
	// P4 served, 2026-10-28, beside VTI, whose close of 2026-11-10 may yet
	// change: the period's figure has none, so that the note under the
	// block, once, is that of the figures beside ...101 and the total, which
	// run from the eve of ...101's first deposit, apart from ...101's own end
	// note; ...102, funded on 2026-11-03, and ...103, which held nothing on
	// 2026-10-31 and 2026-11-01 and was emptied on 2026-11-04, have none,
	// each for its own session that P4 served no candle of, each its own
	// line, and no line of a row that held nothing.
	r12 := perf.Period{
		From: "2026-10-26", To: "2026-11-10", Days: 15, FromIs: perf.Asked, ToIs: perf.LastValued, LastValued: "2026-11-10",
	}
	window := why("no_price_read", "P4, the latest read of VTI's daily prices that served candles, asked for 2026-10-28 to 2026-11-10 and "+
		"was answered at 2026-11-11 05:30 EST, so that it holds no close of a session outside those days or after then: schwabtx prices "+
		"-symbols VTI, with -from DAY for a day before 2026-10-28")
	halt4 := why("no_candle", "P4 asked for VTI's session of 2026-11-04 and served no candle of it, as of a halt, and no other session's "+
		"close stands for it")
	fetched := []valuation.Reason{unconfirmed("S2", r12.To, r12.To)}
	beside101 := &perf.RowBenchmark{Price: priced(313.00/306.86-1, nil, under("13 days")), Notes: []valuation.Reason{provisional}}
	r12Rows := []perf.Result{
		{
			AccountID: 1, Label: "Schwab ...101", In: perfIn(1, r12.From, r12.To, 0, 102_000, 100_000, 0), EndNotes: fetched,
			TWR: perf.TimeWeighted{Cumulative: new(0.02), AnnualNone: under("13 days"), From: "2026-10-28", To: r12.To, Days: 13, Held: 13},
			MWR: perf.MoneyWeighted{
				Cumulative: new(0.020000000000000018), AnnualNone: under("13 days, with the day of its first deposit"), From: "2026-10-29",
				To: r12.To, Days: 12,
			},
			Benchmark: beside101,
		},
		{
			AccountID: 2, Label: "Schwab ...102", In: perfIn(2, r12.From, r12.To, 0, 51_000, 50_000, 0),
			TWR: perf.TimeWeighted{Cumulative: new(0.02), AnnualNone: under("8 days"), From: "2026-11-02", To: r12.To, Days: 8, Held: 8},
			MWR: perf.MoneyWeighted{
				Cumulative: new(0.020000000000000018), AnnualNone: under("8 days, with the day of its first deposit"), From: "2026-11-03",
				To: r12.To, Days: 7,
			},
			Benchmark: &perf.RowBenchmark{Price: noPrice(halt)},
		},
		{
			AccountID: 3, Label: "Schwab ...103", In: perfIn(3, r12.From, r12.To, 0, 0, 200_000, 201_000),
			TWR: perf.TimeWeighted{Cumulative: new(0.005), AnnualNone: under("7 days"), From: "2026-10-28", To: "2026-11-04", Days: 7, Held: 5},
			MWR: perf.MoneyWeighted{
				Cumulative: new(0.005000000000000004), AnnualNone: under("7 days, with the day of its first deposit"), From: "2026-10-29",
				To: "2026-11-04", Days: 6,
			},
			Benchmark: &perf.RowBenchmark{Price: noPrice(halt4)},
		},
	}
	r12Total := perf.Result{
		Label: "total", In: perfIn(0, r12.From, r12.To, 0, 153_000, 350_000, 201_000), EndNotes: fetched,
		TWR: perf.TimeWeighted{Cumulative: new(0.014), AnnualNone: under("13 days"), From: "2026-10-28", To: r12.To, Days: 13, Held: 13},
		MWR: perf.MoneyWeighted{
			Cumulative: new(0.014000000000000012), AnnualNone: under("13 days, with the day of its first deposit"), From: "2026-10-29",
			To: r12.To, Days: 12,
		},
		Benchmark: beside101,
	}
	vtiWindow := &perf.Benchmark{
		Symbol: "VTI", Read: "P4", Start: &valuation.BenchmarkClose{Day: r12.From, Session: r12.From, None: &valuation.Reason{
			Code: window.Code, IDs: []string{"VTI"}, Refs: []string{"P4"}, Text: window.Text,
		}},
		End: closeOf(r12.To, r12.To, 313.00, "P4", provisional), Price: noPrice(window),
	}
	// R13 is R4's 400 days beside VTI, whose figures, over the period and
	// beside ...211 and the total, each have a rate a year.
	vti400 := 313.00/300.00 - 1
	beside211 := &perf.RowBenchmark{Price: priced(vti400, new(returns.PerAnnum(vti400, r4.Days)), nil)}
	r13 := perf.Result{
		AccountID: 1, Label: "Schwab ...211", In: perfIn(1, r4.From, r4.To, 100_000, 110_000, 0, 0),
		TWR:       perf.TimeWeighted{Cumulative: new(0.1), Annual: new(0.09093424758781578), From: r4.From, To: r4.To, Days: 400, Held: 400},
		MWR:       perf.MoneyWeighted{Cumulative: new(0.1), Annual: new(0.09093424758781578), From: r4.From, To: r4.To, Days: 400},
		Benchmark: beside211,
	}
	r13Total := r13
	r13Total.AccountID, r13Total.Label, r13Total.In.AccountID = 0, "total", 0
	vtiYear := &perf.Benchmark{
		Symbol: "VTI", Read: "P4", Start: closeOf(r4.From, r4.From, 300.00, "P4"), End: closeOf(r4.To, r4.To, 313.00, "P4"), Price: beside211.Price,
	}
	// R14 is R8's year of exactly 365 days beside VTI, from its close of
	// 2024-12-31, the session before the holiday of 2025-01-01, to that of
	// 2025-12-31, the session before that of 2026-01-01; R15 is the 364
	// days to 2025-12-31, on the same closes, which have no rate a year.
	// Over R14, a rate a year too large to give, over the period or beside
	// the total while ...411's own has one, is as a report built by hand
	// may have and no close gives.
	r15 := perf.Period{
		From: "2025-01-01", To: "2025-12-31", Days: 364, FromIs: perf.FirstValued, ToIs: perf.LastValued, FirstValued: "2025-01-01",
		LastValued: "2025-12-31",
	}
	vti365 := 327.45/289.50 - 1
	vtiOver := func(p perf.Period, price perf.BenchmarkReturn) *perf.Benchmark {
		return &perf.Benchmark{
			Symbol: "VTI", Read: "P4", Start: closeOf(p.From, "2024-12-31", 289.50, "P4"), End: closeOf(p.To, "2025-12-31", 327.45, "P4"),
			Price: price,
		}
	}
	vtiAYear := priced(vti365, new(returns.PerAnnum(vti365, r8.Days)), nil)
	r14 := perf.Result{
		AccountID: 1, Label: "Schwab ...411", In: perfIn(1, r8.From, r8.To, 100_000, 110_000, 0, 0),
		TWR:       perf.TimeWeighted{Cumulative: new(0.1), Annual: new(returns.PerAnnum(0.1, r8.Days)), From: r8.From, To: r8.To, Days: 365, Held: 365},
		MWR:       perf.MoneyWeighted{Cumulative: new(0.1), Annual: new(returns.PerAnnum(0.1, r8.Days)), From: r8.From, To: r8.To, Days: 365},
		Benchmark: &perf.RowBenchmark{Price: vtiAYear},
	}
	r14Total := r14
	r14Total.AccountID, r14Total.Label, r14Total.In.AccountID = 0, "total", 0
	r14TooLarge := r14Total
	r14TooLarge.Benchmark = &perf.RowBenchmark{Price: priced(vti365, nil, tooLarge)}
	under364 := under("364 days")
	r15Row := perf.Result{
		AccountID: 1, Label: "Schwab ...411", In: perfIn(1, r15.From, r15.To, 100_000, 110_000, 0, 0),
		TWR:       perf.TimeWeighted{Cumulative: new(0.1), AnnualNone: under364, From: r15.From, To: r15.To, Days: 364, Held: 364},
		MWR:       perf.MoneyWeighted{Cumulative: new(0.1), AnnualNone: under364, From: r15.From, To: r15.To, Days: 364},
		Benchmark: &perf.RowBenchmark{Price: priced(vti365, nil, under364)},
	}
	r15Total := r15Row
	r15Total.AccountID, r15Total.Label, r15Total.In.AccountID = 0, "total", 0

	for _, c := range []struct {
		name string
		rep  perf.Report
		want string
	}{
		{
			"a time-weighted return over a large run of days without a value, an inception and a through, and an end that may yet change",
			perf.Report{
				Period: r1,
				Accounts: []perf.Result{
					{
						AccountID: 1, Label: "Schwab ...135", In: perfIn(1, r1.From, r1.To, 491_233, 700_369, 200_000, 0),
						StartNotes: started, EndNotes: []valuation.Reason{provisional},
						TWR: largeGap("the days between 2026-10-26 and 2026-11-10 have no value, and they, or 2026-11-10, hold",
							"-account A1 -from 2026-10-26 -to 2026-11-10",
							whole...),
						MWR: perf.MoneyWeighted{Cumulative: new(0.01403358477080693), AnnualNone: under("15 days"), From: r1.From, To: r1.To, Days: 15},
					},
					{
						AccountID: 3, Label: "Schwab ...783", In: perfIn(3, r1.From, r1.To, 0, 0, 100_000, 101_000),
						TWR: perf.TimeWeighted{
							Cumulative: new(0.010000000000000009), AnnualNone: under("11 days"), From: "2026-10-28", To: "2026-11-08", Days: 11,
							Held: 11,
						},
						MWR: perf.MoneyWeighted{
							Cumulative: new(0.010000000000000005), AnnualNone: under("11 days, with the day of its first deposit"),
							From: "2026-10-29", To: "2026-11-08", Days: 10,
						},
					},
				},
				Total: perf.Result{
					Label: "total", In: perfIn(0, r1.From, r1.To, 491_233, 700_369, 300_000, 101_000), StartNotes: started,
					EndNotes: []valuation.Reason{provisional},
					TWR: largeGap("the days between 2026-10-26 and 2026-11-10 have no value, and they, or 2026-11-10, hold",
						"-account A1,A3 -from 2026-10-26 -to 2026-11-10", whole...),
					MWR: perf.MoneyWeighted{Cumulative: new(0.014126614368229082), AnnualNone: under("15 days"), From: r1.From, To: r1.To, Days: 15},
				},
			},
			`
from the end of 2026-10-26 to the end of 2026-11-10, 15 days: the first and the last day that the total has a value
returns after the fees and taxes the accounts paid, with dividends and interest counted when paid; time-weighted leaves aside when money came in or went out, money-weighted counts it

account        time-weighted  a year  money-weighted  a year    gain
Schwab ...135              -       -           1.40%       -   91.36
Schwab ...783          1.00%       -           1.00%       -   10.00
total                      -       -           1.41%       -  101.36
no rate a year over 15 days: a rate a year needs 365 days or more

from 2026-10-26 to 2026-11-10, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...135: from 4912.33 exact to 7003.69 exact, in 2000.00, out 0.00, gain 91.36
  no time-weighted return: the days between 2026-10-26 and 2026-11-10 have no value, and they, or 2026-11-10, hold a flow of 10% or more of the capital, across which Modified Dietz may be far from the true time-weighted return, so a value is needed on them; schwabtx values -account A1 -from 2026-10-26 -to 2026-11-10 -gaps says what fills them
  the start rests on:
    unconfirmed: S1 was fetched before the end of 2026-10-26, and nothing confirms the rows posted from then to the end of the day: no carrier covers every day from 2026-10-23 to it, and no snapshot fetched after it is reached through stretches that agree
  the end rests on:
    close_provisional: VTI's close of 2026-11-10, as P4 served it, may yet change: P4 was answered before Schwab settled the candle, which it does by 06:00 New York the next day; schwabtx prices -symbols VTI reads it again
Schwab ...783: from 0.00 exact to 0.00 exact, in 1000.00, out 1010.00, gain 10.00
  time-weighted from the end of 2026-10-28 to the end of 2026-11-08: it held nothing before and after
  money-weighted from the end of 2026-10-29 to the end of 2026-11-08, the first and the last day of its cash
total: from 4912.33 exact to 7003.69 exact, in 3000.00, out 1010.00, gain 101.36
  no time-weighted return: the days between 2026-10-26 and 2026-11-10 have no value, and they, or 2026-11-10, hold a flow of 10% or more of the capital, across which Modified Dietz may be far from the true time-weighted return, so a value is needed on them; schwabtx values -account A1,A3 -from 2026-10-26 -to 2026-11-10 -gaps says what fills them
  the start rests on:
    unconfirmed: S1 was fetched before the end of 2026-10-26, and nothing confirms the rows posted from then to the end of the day: no carrier covers every day from 2026-10-23 to it, and no snapshot fetched after it is reached through stretches that agree
  the end rests on:
    close_provisional: VTI's close of 2026-11-10, as P4 served it, may yet change: P4 was answered before Schwab settled the candle, which it does by 06:00 New York the next day; schwabtx prices -symbols VTI reads it again
`,
		},
		{
			"runs of days without a value, past three, and large ones beside runs that are not, of a set that -account did not choose",
			perf.Report{
				Period: r2,
				Accounts: []perf.Result{
					{
						AccountID: 1, Label: "Schwab ...135", In: perfIn(1, r2.From, r2.To, 1_000_000, 1_228_000, 205_000, 0),
						TWR: largeGap("the days between 2026-03-20 and 2026-03-24 have no value, and they, or 2026-03-24, hold",
							"-account A1 -from 2026-03-20 -to 2026-03-24",
							returns.Gap{From: "2026-03-02", To: "2026-03-05"}, returns.Gap{From: "2026-03-20", To: "2026-03-24", Large: true}),
						MWR: perf.MoneyWeighted{Cumulative: new(0.021612175183001077), AnnualNone: under30, From: r2.From, To: r2.To, Days: 30},
					},
					{
						AccountID: 2, Label: "Schwab ...398", In: perfIn(2, r2.From, r2.To, 500_000, 506_500, 3_500, 1_500),
						TWR: perf.TimeWeighted{
							Cumulative: new(0.008972853857661445), AnnualNone: under30, From: r2.From, To: r2.To, Days: 30, Held: 30,
							Gaps: []returns.Gap{
								{From: "2026-03-06", To: "2026-03-09"},
								{From: "2026-03-10", To: "2026-03-13"},
								{From: "2026-03-14", To: "2026-03-17"},
								{From: "2026-03-25", To: "2026-03-28"},
							},
						},
						MWR: perf.MoneyWeighted{Cumulative: new(0.008972818226033727), AnnualNone: under30, From: r2.From, To: r2.To, Days: 30},
					},
					{
						AccountID: 3, Label: "Schwab ...783", In: perfIn(3, r2.From, r2.To, 200_000, 275_000, 72_000, 1_000),
						TWR: largeGap("the days between 2026-03-01 and 2026-03-04 and between 2026-03-10 and 2026-03-13 have no value, "+
							"and each run, or the day of the value after it, holds",
							"-account A3 -from 2026-03-01 -to 2026-03-13",
							returns.Gap{From: "2026-03-01", To: "2026-03-04", Large: true},
							returns.Gap{From: "2026-03-04", To: "2026-03-07"},
							returns.Gap{From: "2026-03-07", To: "2026-03-10"},
							returns.Gap{From: "2026-03-10", To: "2026-03-13", Large: true},
							returns.Gap{From: "2026-03-13", To: "2026-03-16"},
						),
						MWR: perf.MoneyWeighted{Cumulative: new(0.015585022686203539), AnnualNone: under30, From: r2.From, To: r2.To, Days: 30},
					},
				},
				Total: perf.Result{
					Label: "total", In: perfIn(0, r2.From, r2.To, 1_700_000, 2_009_500, 279_500, 1_500),
					TWR: largeGap("the days between 2026-03-01 and 2026-03-31 have no value, and they, or 2026-03-31, hold",
						"-from 2026-03-01 -to 2026-03-31",
						returns.Gap{From: r2.From, To: r2.To, Large: true}),
					MWR: perf.MoneyWeighted{Cumulative: new(0.01728427543234311), AnnualNone: under30, From: r2.From, To: r2.To, Days: 30},
				},
			},
			`
from the end of 2026-03-01 to the end of 2026-03-31, 30 days: as -from and -to ask
returns after the fees and taxes the accounts paid, with dividends and interest counted when paid; time-weighted leaves aside when money came in or went out, money-weighted counts it

account        time-weighted  a year  money-weighted  a year    gain
Schwab ...135              -       -           2.16%       -  230.00
Schwab ...398         ~0.90%       -           0.90%       -   45.00
Schwab ...783              -       -           1.56%       -   40.00
total                      -       -           1.73%       -  315.00
no rate a year over 30 days: a rate a year needs 365 days or more

from 2026-03-01 to 2026-03-31, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...135: from 10000.00 exact to 12280.00 exact, in 2050.00, out 0.00, gain 230.00
  no time-weighted return: the days between 2026-03-20 and 2026-03-24 have no value, and they, or 2026-03-24, hold a flow of 10% or more of the capital, across which Modified Dietz may be far from the true time-weighted return, so a value is needed on them; schwabtx values -account A1 -from 2026-03-20 -to 2026-03-24 -gaps says what fills them
Schwab ...398: from 5000.00 exact to 5065.00 exact, in 35.00, out 15.00, gain 45.00
  time-weighted approximate: 4 runs of days, from 2026-03-06 to 2026-03-28, have no value, and each, or the day of the value after it, holds a flow, none of them large, so Modified Dietz bridges them; schwabtx values -account A2 -from 2026-03-06 -to 2026-03-28 -gaps says what fills them
Schwab ...783: from 2000.00 exact to 2750.00 exact, in 720.00, out 10.00, gain 40.00
  no time-weighted return: the days between 2026-03-01 and 2026-03-04 and between 2026-03-10 and 2026-03-13 have no value, and each run, or the day of the value after it, holds a flow of 10% or more of the capital, across which Modified Dietz may be far from the true time-weighted return, so a value is needed on them; schwabtx values -account A3 -from 2026-03-01 -to 2026-03-13 -gaps says what fills them
total: from 17000.00 exact to 20095.00 exact, in 2795.00, out 15.00, gain 315.00
  no time-weighted return: the days between 2026-03-01 and 2026-03-31 have no value, and they, or 2026-03-31, hold a flow of 10% or more of the capital, across which Modified Dietz may be far from the true time-weighted return, so a value is needed on them; schwabtx values -from 2026-03-01 -to 2026-03-31 -gaps says what fills them
`,
		},
		{
			"each reason that a figure has none, over three years",
			perf.Report{
				Period: r3,
				Accounts: []perf.Result{
					{
						AccountID: 1, Label: "Schwab ...101", In: perfIn(1, r3.From, r3.To, 100_000, 10_000, 0, 200_000),
						TWR: noTWR(returns.NoCapital, "the capital invested from the end of 2021-01-01 to the end of 2024-01-01 is 0 or less, so the "+
							"time-weighted return has no meaning"),
						MWR: perf.MoneyWeighted{
							None: why(returns.NoRoot, "no rate fits the cash from the end of 2021-01-01 to the end of 2024-01-01"), From: r3.From,
							To: r3.To, Days: 1095,
						},
					},
					{
						AccountID: 2, Label: "Schwab ...102", In: perfIn(2, r3.From, r3.To, 100_000, 10_000, 0, 0), EndNotes: ended3("S2"),
						TWR: noTWR(returns.LostAll, "from the end of 2021-01-01 to the end of 2021-01-02 the portfolio lost more than all of its "+
							"capital, so the time-weighted return has no meaning"),
						MWR: perf.MoneyWeighted{
							Cumulative: new(-0.8999999999999999), Annual: new(-0.535841116638722), From: r3.From, To: r3.To, Days: 1095,
						},
					},
					{
						AccountID: 3, Label: "Schwab ...103", In: perfIn(3, r3.From, r3.To, 0, 0, 0, 0),
						TWR: noTWR(returns.NothingHeld, "nothing was held from the end of 2021-01-01 to the end of 2024-01-01, so there is no "+
							"time-weighted return"),
						MWR: noMWR(returns.NoCash, "nothing was held at the end of 2021-01-01, and each day's flows, with the value at the end of "+
							"2024-01-01, net to 0, so there is no cash to weigh and no money-weighted return"),
					},
					{
						AccountID: 4, Label: "Schwab ...104", In: perfIn(4, r3.From, r3.To, 1, 20_000_000, 0, 0),
						TWR: noTWR(perf.TooLarge, "the figures are too large for a rate"),
						MWR: noMWR(perf.TooLarge, "the figures are too large for a rate"),
					},
					{
						AccountID: 5, Label: "Schwab ...105", In: perfIn(5, r3.From, r3.To, 10_000, 0, 13_200, 23_000),
						TWR: largeGap("the days between 2021-01-01 and 2022-01-01 have no value, and they, or 2022-01-01, hold",
							"-account A5 -from 2021-01-01 -to 2022-01-01",
							returns.Gap{From: r3.From, To: "2022-01-01", Large: true}),
						MWR: perf.MoneyWeighted{
							None: why(returns.MultipleRoots, "2 rates fit the cash from the end of 2021-01-01 to the end of 2023-01-01, so the "+
								"money-weighted return is not one number"), From: r3.From, To: "2023-01-01", Days: 730,
							RootsCumulative: []float64{0.21000000000000546, 0.4400000000000033},
							RootsAnnual:     []float64{0.10000000000000246, 0.20000000000000132},
						},
					},
					{
						AccountID: 6, Label: "Schwab ...106", In: perfIn(6, r3.From, r3.To, 100_000, 115_000, 100_000, 102_500),
						TWR: perf.TimeWeighted{
							Cumulative: new(0.17874999999999974), AnnualNone: why(perf.HeldNothing, "it held nothing on 364 of its 1095 days, which "+
								"a rate a year would count"), From: r3.From, To: r3.To, Days: 1095, Held: 731,
						},
						MWR: perf.MoneyWeighted{
							None: why(returns.MultipleRoots, "3 rates fit the cash from the end of 2021-01-01 to the end of 2024-01-01, so the "+
								"money-weighted return is not one number"), From: r3.From, To: r3.To, Days: 1095,
						},
					},
					{
						AccountID: 7, Label: "Schwab ...107", In: perfIn(7, r3.From, r3.To, 100_000, 0, 0, 0), EndNotes: ended3("S7"),
						TWR: perf.TimeWeighted{Cumulative: new(-1.0), Annual: new(-1.0), From: r3.From, To: r3.To, Days: 1095, Held: 1095},
						MWR: noMWR(returns.NoSignChange, "the cash of the period, its start value put in, its flows and its end value taken out, "+
							"is all of one sign, so no rate fits it"),
					},
					// No input that the engine takes gives a money-weighted
					// rate a year past 1e7 over 365 days or more; perf's
					// rule gives none of one all the same.
					{
						AccountID: 8, Label: "Schwab ...108", In: perfIn(8, r3.From, r3.To, 100_000, 150_000, 0, 0),
						TWR: perf.TimeWeighted{
							Cumulative: new(0.5), Annual: new(0.14471424255333187), From: r3.From, To: r3.To, Days: 1095, Held: 1095,
						},
						MWR: perf.MoneyWeighted{
							Cumulative: new(0.49999999999999917), AnnualNone: why(perf.TooLarge, "the rate a year is too large to give"),
							From: r3.From, To: r3.To, Days: 1095,
						},
					},
					{
						AccountID: 9, Label: "Schwab ...109", In: refusedIn(9), EndNotes: ended3("S9"),
						TWR: perf.TimeWeighted{None: refused, AnnualNone: refused}, MWR: perf.MoneyWeighted{None: refused, AnnualNone: refused},
					},
				},
				Total: perf.Result{
					Label: "total", In: refusedIn(0), EndNotes: append(append(ended3("S2"), ended3("S7")...), ended3("S9")...),
					TWR: perf.TimeWeighted{None: refused, AnnualNone: refused}, MWR: perf.MoneyWeighted{None: refused, AnnualNone: refused},
				},
			},
			`
from the end of 2021-01-01 to the end of 2024-01-01, 1095 days: the first and the last day that the total has a value
returns after the fees and taxes the accounts paid, with dividends and interest counted when paid; time-weighted leaves aside when money came in or went out, money-weighted counts it

account        time-weighted    a year  money-weighted   a year       gain
Schwab ...101              -         -               -        -    1100.00
Schwab ...102              -         -         -90.00%  -53.58%    -900.00
Schwab ...103              -         -               -        -       0.00
Schwab ...104              -         -               -        -  199999.99
Schwab ...105              -         -               -        -      -2.00
Schwab ...106         17.88%         -               -        -     175.00
Schwab ...107       -100.00%  -100.00%               -        -   -1000.00
Schwab ...108         50.00%    14.47%          50.00%        -     500.00
Schwab ...109              -         -               -        -          -
total                      -         -               -        -          -

from 2021-01-01 to 2024-01-01, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...101: from 1000.00 exact to 100.00 exact, in 0.00, out 2000.00, gain 1100.00
  no time-weighted return: the capital invested from the end of 2021-01-01 to the end of 2024-01-01 is 0 or less, so the time-weighted return has no meaning
  no money-weighted return: no rate fits the cash from the end of 2021-01-01 to the end of 2024-01-01
Schwab ...102: from 1000.00 exact to 100.00 exact, in 0.00, out 0.00, gain -900.00
  no time-weighted return: from the end of 2021-01-01 to the end of 2021-01-02 the portfolio lost more than all of its capital, so the time-weighted return has no meaning
  the end rests on:
    unconfirmed: S2 was fetched before the end of 2024-01-01, and nothing confirms the rows posted from then to the end of the day: no carrier covers every day from 2023-12-29 to it, and no snapshot fetched after it is reached through stretches that agree
Schwab ...103: from 0.00 exact to 0.00 exact, in 0.00, out 0.00, gain 0.00
  no time-weighted return: nothing was held from the end of 2021-01-01 to the end of 2024-01-01, so there is no time-weighted return
  no money-weighted return: nothing was held at the end of 2021-01-01, and each day's flows, with the value at the end of 2024-01-01, net to 0, so there is no cash to weigh and no money-weighted return
Schwab ...104: from 0.01 exact to 200000.00 exact, in 0.00, out 0.00, gain 199999.99
  no time-weighted return: the figures are too large for a rate
  no money-weighted return: the figures are too large for a rate
Schwab ...105: from 100.00 exact to 0.00 exact, in 132.00, out 230.00, gain -2.00
  no time-weighted return: the days between 2021-01-01 and 2022-01-01 have no value, and they, or 2022-01-01, hold a flow of 10% or more of the capital, across which Modified Dietz may be far from the true time-weighted return, so a value is needed on them; schwabtx values -account A5 -from 2021-01-01 -to 2022-01-01 -gaps says what fills them
  no money-weighted return: 2 rates fit the cash from the end of 2021-01-01 to the end of 2023-01-01, so the money-weighted return is not one number; over those days they are 21.00% and 44.00% (10.00% and 20.00% a year)
Schwab ...106: from 1000.00 exact to 1150.00 exact, in 1000.00, out 1025.00, gain 175.00
  no money-weighted return: 3 rates fit the cash from the end of 2021-01-01 to the end of 2024-01-01, so the money-weighted return is not one number
  no time-weighted rate a year: it held nothing on 364 of its 1095 days, which a rate a year would count
Schwab ...107: from 1000.00 exact to 0.00 exact, in 0.00, out 0.00, gain -1000.00
  no money-weighted return: the cash of the period, its start value put in, its flows and its end value taken out, is all of one sign, so no rate fits it
  the end rests on:
    unconfirmed: S7 was fetched before the end of 2024-01-01, and nothing confirms the rows posted from then to the end of the day: no carrier covers every day from 2023-12-29 to it, and no snapshot fetched after it is reached through stretches that agree
Schwab ...108: from 1000.00 exact to 1500.00 exact, in 0.00, out 0.00, gain 500.00
  no money-weighted rate a year: the rate a year is too large to give
Schwab ...109: from 1000.00 exact to 1100.00 exact, in -, out -, no gain
  refused:
    values_unexplained: Schwab ...109: S8 to S9 does not agree: the rows posted between them leave 250.00 of cash unexplained, which its candidates may explain; the values of the period hold it and its flows do not, so that a return across the stretch would count it as gain or loss
      fix: schwabtx edit Cb51d23a9.1 -link none, if no API row is it
total: from 1000.00 exact to 1100.00 exact, in -, out -, no gain
  refused:
    values_unexplained: as Schwab ...109's above
`,
		},
		{
			"a period of 400 days: a large run of days without a value, days that held nothing, and an inception",
			perf.Report{
				Period: r4,
				Accounts: []perf.Result{
					{
						AccountID: 1, Label: "Schwab ...201", In: perfIn(1, r4.From, r4.To, 100_000, 10_149_995, 10_000_000, 0),
						TWR: largeGap("the days between 2026-10-11 and 2026-11-10 have no value, and they, or 2026-11-10, hold",
							"-account A1 -from 2026-10-11 -to 2026-11-10",
							returns.Gap{From: "2026-10-11", To: r4.To, Large: true}),
						MWR: perf.MoneyWeighted{
							Cumulative: new(0.49994999999999706), Annual: new(0.44767163085519285), From: r4.From, To: r4.To, Days: 400,
						},
					},
					{
						AccountID: 2, Label: "Schwab ...202", In: perfIn(2, r4.From, r4.To, 500_000, 540_000, 500_000, 550_000),
						TWR: perf.TimeWeighted{
							Cumulative: new(0.18800000000000017), AnnualNone: why(perf.HeldNothing, "it held nothing on 39 of its 400 days, which "+
								"a rate a year would count"), From: r4.From, To: r4.To, Days: 400, Held: 361,
						},
						MWR: perf.MoneyWeighted{
							Cumulative: new(0.2198033283707889), Annual: new(0.1987799077772006), From: r4.From, To: r4.To, Days: 400,
						},
					},
					{
						AccountID: 3, Label: "Schwab ...203", In: perfIn(3, r4.From, r4.To, 0, 216_000, 200_000, 0),
						TWR: perf.TimeWeighted{
							Cumulative: new(0.08000000000000007), AnnualNone: under("201 days"), From: "2026-04-23", To: r4.To, Days: 201, Held: 201,
						},
						MWR: perf.MoneyWeighted{
							Cumulative: new(0.08000000000000003), AnnualNone: under("201 days, with the day of its first deposit"),
							From: "2026-04-24", To: r4.To, Days: 200,
						},
					},
				},
				Total: perf.Result{
					Label: "total", In: perfIn(0, r4.From, r4.To, 600_000, 10_905_995, 10_700_000, 550_000),
					TWR: largeGap("the days between 2025-10-06 and 2026-11-10 have no value, and they, or 2026-11-10, hold",
						"-from 2025-10-06 -to 2026-11-10",
						returns.Gap{From: r4.From, To: r4.To, Large: true}),
					MWR: perf.MoneyWeighted{Cumulative: new(0.2584831095480411), Annual: new(0.233419313122317), From: r4.From, To: r4.To, Days: 400},
				},
			},
			`
from the end of 2025-10-06 to the end of 2026-11-10, 400 days: the first and the last day that the total has a value
returns after the fees and taxes the accounts paid, with dividends and interest counted when paid; time-weighted leaves aside when money came in or went out, money-weighted counts it

account        time-weighted  a year  money-weighted  a year     gain
Schwab ...201              -       -          50.00%  44.77%   499.95
Schwab ...202         18.80%       -          21.98%  19.88%   900.00
Schwab ...203          8.00%       -           8.00%       -   160.00
total                      -       -          25.85%  23.34%  1559.95

from 2025-10-06 to 2026-11-10, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...201: from 1000.00 exact to 101499.95 exact, in 100000.00, out 0.00, gain 499.95
  no time-weighted return: the days between 2026-10-11 and 2026-11-10 have no value, and they, or 2026-11-10, hold a flow of 10% or more of the capital, across which Modified Dietz may be far from the true time-weighted return, so a value is needed on them; schwabtx values -account A1 -from 2026-10-11 -to 2026-11-10 -gaps says what fills them
Schwab ...202: from 5000.00 exact to 5400.00 exact, in 5000.00, out 5500.00, gain 900.00
  no time-weighted rate a year: it held nothing on 39 of its 400 days, which a rate a year would count
Schwab ...203: from 0.00 exact to 2160.00 exact, in 2000.00, out 0.00, gain 160.00
  time-weighted from the end of 2026-04-23 to the end of 2026-11-10: it held nothing before
  money-weighted from the end of 2026-04-24 to the end of 2026-11-10, the first and the last day of its cash
  no time-weighted rate a year: over 201 days: a rate a year needs 365 days or more
  no money-weighted rate a year: over 201 days, with the day of its first deposit: a rate a year needs 365 days or more
total: from 6000.00 exact to 109059.95 exact, in 107000.00, out 5500.00, gain 1559.95
  no time-weighted return: the days between 2025-10-06 and 2026-11-10 have no value, and they, or 2026-11-10, hold a flow of 10% or more of the capital, across which Modified Dietz may be far from the true time-weighted return, so a value is needed on them; schwabtx values -from 2025-10-06 -to 2026-11-10 -gaps says what fills them
`,
		},
		{
			"a period of exactly 365 days: approximate rates a year, and a time-weighted return that held nothing on some days",
			perf.Report{
				Period: r8,
				Accounts: []perf.Result{
					{
						AccountID: 1, Label: "Schwab ...401", In: perfIn(1, r8.From, r8.To, 100_000, 116_600, 5_000, 0),
						TWR: perf.TimeWeighted{
							Cumulative: new(0.11047619047619062), Annual: new(0.11047619047619062), From: r8.From, To: r8.To, Days: 365,
							Held: 365, Gaps: []returns.Gap{{From: "2025-01-01", To: "2025-01-04"}},
						},
						MWR: perf.MoneyWeighted{
							Cumulative: new(0.11049137190742096), Annual: new(0.11049137190742093), From: r8.From, To: r8.To, Days: 365,
						},
					},
					{
						AccountID: 2, Label: "Schwab ...402", In: perfIn(2, r8.From, r8.To, 1_000, 1_100, 1_000, 1_000),
						TWR: perf.TimeWeighted{
							Cumulative: new(0.10000000000000009), AnnualNone: why(perf.HeldNothing, "it held nothing on 180 of its 365 days, "+
								"which a rate a year would count"), From: r8.From, To: r8.To, Days: 365, Held: 185,
						},
						MWR: perf.MoneyWeighted{
							Cumulative: new(0.207999311847459), Annual: new(0.207999311847459), From: r8.From, To: r8.To, Days: 365,
						},
					},
				},
				Total: perf.Result{
					Label: "total", In: perfIn(0, r8.From, r8.To, 101_000, 117_700, 6_000, 1_000),
					TWR: perf.TimeWeighted{
						Cumulative: new(0.11089327447416264), Annual: new(0.11089327447416264), From: r8.From, To: r8.To, Days: 365, Held: 365,
						Gaps: []returns.Gap{{From: r8.From, To: r8.To}},
					},
					MWR: perf.MoneyWeighted{
						Cumulative: new(0.110924993622732), Annual: new(0.11092499362273199), From: r8.From, To: r8.To, Days: 365,
					},
				},
			},
			`
from the end of 2025-01-01 to the end of 2026-01-01, 365 days: the first and the last day that the total has a value
returns after the fees and taxes the accounts paid, with dividends and interest counted when paid; time-weighted leaves aside when money came in or went out, money-weighted counts it

account        time-weighted   a year  money-weighted  a year    gain
Schwab ...401        ~11.05%  ~11.05%          11.05%  11.05%  116.00
Schwab ...402         10.00%        -          20.80%  20.80%    1.00
total                ~11.09%  ~11.09%          11.09%  11.09%  117.00

from 2025-01-01 to 2026-01-01, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...401: from 1000.00 exact to 1166.00 exact, in 50.00, out 0.00, gain 116.00
  time-weighted approximate: the days between 2025-01-01 and 2025-01-04 have no value, and they, or 2025-01-04, hold a flow, so Modified Dietz bridges them; schwabtx values -account A1 -from 2025-01-01 -to 2025-01-04 -gaps says what fills them
Schwab ...402: from 10.00 exact to 11.00 exact, in 10.00, out 10.00, gain 1.00
  no time-weighted rate a year: it held nothing on 180 of its 365 days, which a rate a year would count
total: from 1010.00 exact to 1177.00 exact, in 60.00, out 10.00, gain 117.00
  time-weighted approximate: the days between 2025-01-01 and 2026-01-01 have no value, and they, or 2026-01-01, hold a flow, so Modified Dietz bridges them; schwabtx values -from 2025-01-01 -to 2026-01-01 -gaps says what fills them
`,
		},
		{
			"-from and -to one day, with a row refused",
			perf.Report{
				Period: day(perf.Asked, perf.Asked, "2026-11-10"),
				Accounts: []perf.Result{
					{
						AccountID: 1, Label: "Schwab ...135", In: perfIn(1, "2026-11-10", "2026-11-10", 700_369, 700_369, 0, 0),
						EndNotes: []valuation.Reason{provisional}, TWR: asked, MWR: askedM,
					},
					{
						AccountID: 3, Label: "Schwab ...783", In: missing("Schwab ...783 has no value on 2026-11-10, the period's first and last day: " +
							"no day of the series has one"),
						TWR: perf.TimeWeighted{None: refused, AnnualNone: refused}, MWR: perf.MoneyWeighted{None: refused, AnnualNone: refused},
					},
				},
				Total: perf.Result{
					Label: "total", In: missing("the set's total has no value on 2026-11-10, the period's first and last day: no day of the " +
						"series has one; Schwab ...783 has no value on the day, which the set's total needs"),
					EndNotes: []valuation.Reason{provisional},
					TWR:      perf.TimeWeighted{None: refused, AnnualNone: refused}, MWR: perf.MoneyWeighted{None: refused, AnnualNone: refused},
				},
			},
			`
from the end of 2026-11-10 to the end of 2026-11-10, 0 days: as -from and -to ask
returns after the fees and taxes the accounts paid, with dividends and interest counted when paid; time-weighted leaves aside when money came in or went out, money-weighted counts it

account        time-weighted  a year  money-weighted  a year  gain
Schwab ...135              -       -               -       -  0.00
Schwab ...783              -       -               -       -     -
total                      -       -               -       -     -
no return: -from and -to are one day, and a return runs from the end of one day to the end of a later one: the return of 2026-11-10 alone runs from the end of 2026-11-09, as -from 2026-11-09 -to 2026-11-10, and needs a value on 2026-11-09 and the flows of 2026-11-10

from 2026-11-10 to 2026-11-10, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...135: from 7003.69 exact to 7003.69 exact, in 0.00, out 0.00, gain 0.00
Schwab ...783: from - missing to - missing, in 0.00, out 0.00, no gain
  refused:
    period_end_missing: Schwab ...783 has no value on 2026-11-10, the period's first and last day: no day of the series has one
      fix: what schwabtx values -from 2026-11-10 -to 2026-11-10 -gaps names, which fills the day
total: from - missing to - missing, in 0.00, out 0.00, no gain
  refused:
    period_end_missing: the set's total has no value on 2026-11-10, the period's first and last day: no day of the series has one; Schwab ...783 has no value on the day, which the set's total needs
      fix: what schwabtx values -from 2026-11-10 -to 2026-11-10 -gaps names, which fills the day
`,
		},
		{
			"-from the last day that has ended",
			perf.Report{
				Period: day(perf.Asked, perf.LastEnded, "2026-11-10"),
				Accounts: []perf.Result{{
					AccountID: 1, Label: "Schwab ...135", In: perfIn(1, "2026-11-10", "2026-11-10", 700_369, 700_369, 0, 0),
					TWR: ended, MWR: perf.MoneyWeighted{None: ended.None, AnnualNone: ended.None},
				}},
				Total: perf.Result{
					Label: "total", In: perfIn(0, "2026-11-10", "2026-11-10", 700_369, 700_369, 0, 0),
					TWR: ended, MWR: perf.MoneyWeighted{None: ended.None, AnnualNone: ended.None},
				},
			},
			`
from the end of 2026-11-10 to the end of 2026-11-10, 0 days: -from as asked, which is the last day that has ended
returns after the fees and taxes the accounts paid, with dividends and interest counted when paid; time-weighted leaves aside when money came in or went out, money-weighted counts it

account        time-weighted  a year  money-weighted  a year  gain
Schwab ...135              -       -               -       -  0.00
total                      -       -               -       -  0.00
no return: -from 2026-11-10 is the last day that has ended, and a return runs from the end of one day to the end of a later one

from 2026-11-10 to 2026-11-10, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...135: from 7003.69 exact to 7003.69 exact, in 0.00, out 0.00, gain 0.00
total: from 7003.69 exact to 7003.69 exact, in 0.00, out 0.00, gain 0.00
`,
		},
		{
			"a series of one day, to -to",
			perf.Report{
				Period: day(perf.FirstReached, perf.Asked, "2026-10-26"),
				Accounts: []perf.Result{{
					AccountID: 1, Label: "Schwab ...135", In: perfIn(1, "2026-10-26", "2026-10-26", 491_233, 491_233, 0, 0),
					TWR: reached, MWR: perf.MoneyWeighted{None: reached.None, AnnualNone: reached.None},
				}},
				Total: perf.Result{
					Label: "total", In: perfIn(0, "2026-10-26", "2026-10-26", 491_233, 491_233, 0, 0),
					TWR: reached, MWR: perf.MoneyWeighted{None: reached.None, AnnualNone: reached.None},
				},
			},
			`
from the end of 2026-10-26 to the end of 2026-10-26, 0 days: no snapshot's holdings reach a day before -to, so the series is that day alone
returns after the fees and taxes the accounts paid, with dividends and interest counted when paid; time-weighted leaves aside when money came in or went out, money-weighted counts it

account        time-weighted  a year  money-weighted  a year  gain
Schwab ...135              -       -               -       -  0.00
total                      -       -               -       -  0.00
no return: no snapshot's holdings reach a day before 2026-10-26, so the series is that day alone, and a return runs from the end of one day to the end of a later one; schwabtx values -account A1 -from 2026-10-25 -to 2026-10-26 -gaps says what keeps the day before without a value

from 2026-10-26 to 2026-10-26, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...135: from 4912.33 exact to 4912.33 exact, in 0.00, out 0.00, gain 0.00
total: from 4912.33 exact to 4912.33 exact, in 0.00, out 0.00, gain 0.00
`,
		},
		{
			"a loss",
			perf.Report{Period: r6, Accounts: []perf.Result{loss}, Total: lossTotal},
			`
from the end of 2026-11-09 to the end of 2026-11-10, 1 day: as -from and -to ask
returns after the fees and taxes the accounts paid, with dividends and interest counted when paid; time-weighted leaves aside when money came in or went out, money-weighted counts it

account        time-weighted  a year  money-weighted  a year    gain
Schwab ...135         -0.24%       -          -0.24%       -  -17.05
total                 -0.24%       -          -0.24%       -  -17.05
no rate a year over 1 day: a rate a year needs 365 days or more

from 2026-11-09 to 2026-11-10, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...135: from 7020.74 rebuilt to 7003.69 exact, in 0.00, out 0.00, gain -17.05
  notes:
    history_not_established: Schwab ...135: the flows of 2026-11-10 are those that only schwabtx transactions -json files give, which the sync has not established whole
total: from 7020.74 rebuilt to 7003.69 exact, in 0.00, out 0.00, gain -17.05
  notes:
    history_not_established: Schwab ...135: the flows of 2026-11-10 are those that only schwabtx transactions -json files give, which the sync has not established whole
`,
		},
		{
			"two runs of days without a value, and rates that fit the cash over under a year",
			perf.Report{Period: r2, Accounts: []perf.Result{three}, Total: threeTotal},
			`
from the end of 2026-03-01 to the end of 2026-03-31, 30 days: as -from and -to ask
returns after the fees and taxes the accounts paid, with dividends and interest counted when paid; time-weighted leaves aside when money came in or went out, money-weighted counts it

account        time-weighted  a year  money-weighted  a year   gain
Schwab ...301      ~-100.00%       -               -       -  -2.00
total              ~-100.00%       -               -       -  -2.00
no rate a year over 30 days: a rate a year needs 365 days or more

from 2026-03-01 to 2026-03-31, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...301: from 100.00 exact to 0.00 exact, in 141.00, out 239.00, gain -2.00
  no money-weighted return: 2 rates fit the cash from the end of 2026-03-01 to the end of 2026-03-31, so the money-weighted return is not one number; over those days they are 17.77% and 51.11%
  time-weighted approximate: the days between 2026-03-01 and 2026-03-05 have no value, and they, or 2026-03-05, hold a flow, so Modified Dietz bridges them; schwabtx values -account A1 -from 2026-03-01 -to 2026-03-05 -gaps says what fills them
  time-weighted approximate: the days between 2026-03-05 and 2026-03-12 have no value, and they, or 2026-03-12, hold a flow, so Modified Dietz bridges them; schwabtx values -account A1 -from 2026-03-05 -to 2026-03-12 -gaps says what fills them
total: from 100.00 exact to 0.00 exact, in 141.00, out 239.00, gain -2.00
  no money-weighted return: 2 rates fit the cash from the end of 2026-03-01 to the end of 2026-03-31, so the money-weighted return is not one number; over those days they are 17.77% and 51.11%
  time-weighted approximate: the days between 2026-03-01 and 2026-03-05 have no value, and they, or 2026-03-05, hold a flow, so Modified Dietz bridges them; schwabtx values -from 2026-03-01 -to 2026-03-05 -gaps says what fills them
  time-weighted approximate: the days between 2026-03-05 and 2026-03-12 have no value, and they, or 2026-03-12, hold a flow, so Modified Dietz bridges them; schwabtx values -from 2026-03-05 -to 2026-03-12 -gaps says what fills them
`,
		},
		{
			"beside VTI: a figure over the period on a close that may yet change, rows that carry their reason, one chained over the days it held something, and one with a reason of its own",
			perf.Report{Period: r1, Accounts: r9, Total: r9Total, Benchmark: vti},
			`
from the end of 2026-10-26 to the end of 2026-11-10, 15 days: the first and the last day that the total has a value
returns after the fees and taxes the accounts paid, with dividends and interest counted when paid; time-weighted leaves aside when money came in or went out, money-weighted counts it

account        time-weighted  a year  money-weighted  a year    gain
Schwab ...135              -       -           1.40%       -   91.36
Schwab ...783          1.00%       -           1.00%       -   20.00
Schwab ...784          2.00%       -           2.00%       -   10.00
total                      -       -           1.41%       -  121.36
no rate a year over 15 days: a rate a year needs 365 days or more

VTI over the period: 2.59%, from its close of 2026-10-26, 305.10, to that of 2026-11-10, 313.00, as P4 served them
a price return, taking Schwab's daily closes to be adjusted for splits alone (open question Q8): VTI's dividends are not counted, while the accounts' returns count theirs
beside each row, over the days of its time-weighted return:
account        VTI price return  a year
Schwab ...135                 -       -
Schwab ...783             1.73%       -
Schwab ...784                 -       -
total                         -       -
no VTI price return: P4 asked for VTI's session of 2026-11-02 and served no candle of it, as of a halt, and no other session's close stands for it
beside a row that held nothing on some of its days, VTI counts no growth on them, as its time-weighted return does
VTI's closes rest on:
  close_provisional: VTI's close of 2026-11-10, as P4 served it, may yet change: P4 was answered before Schwab settled the candle, which it does by 06:00 New York the next day; schwabtx prices -symbols VTI reads it again

from 2026-10-26 to 2026-11-10, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...135: from 4912.33 exact to 7003.69 exact, in 2000.00, out 0.00, gain 91.36
  no time-weighted return: the days between 2026-10-26 and 2026-11-10 have no value, and they, or 2026-11-10, hold a flow of 10% or more of the capital, across which Modified Dietz may be far from the true time-weighted return, so a value is needed on them; schwabtx values -account A1 -from 2026-10-26 -to 2026-11-10 -gaps says what fills them
  the end rests on:
    close_provisional: VTI's close of 2026-11-10, as P4 served it, may yet change: P4 was answered before Schwab settled the candle, which it does by 06:00 New York the next day; schwabtx prices -symbols VTI reads it again
Schwab ...783: from 0.00 exact to 0.00 exact, in 2000.00, out 2020.00, gain 20.00
  time-weighted from the end of 2026-10-28 to the end of 2026-11-08: it held nothing before and after
  money-weighted from the end of 2026-10-29 to the end of 2026-11-08, the first and the last day of its cash
Schwab ...784: from 0.00 exact to 510.00 exact, in 500.00, out 0.00, gain 10.00
  time-weighted from the end of 2026-11-02 to the end of 2026-11-10: it held nothing before
  money-weighted from the end of 2026-11-03 to the end of 2026-11-10, the first and the last day of its cash
total: from 4912.33 exact to 7513.69 exact, in 4500.00, out 2020.00, gain 121.36
  no time-weighted return: the days between 2026-10-26 and 2026-11-10 have no value, and they, or 2026-11-10, hold a flow of 10% or more of the capital, across which Modified Dietz may be far from the true time-weighted return, so a value is needed on them; schwabtx values -account A1,A3,A4 -from 2026-10-26 -to 2026-11-10 -gaps says what fills them
  the end rests on:
    close_provisional: VTI's close of 2026-11-10, as P4 served it, may yet change: P4 was answered before Schwab settled the candle, which it does by 06:00 New York the next day; schwabtx prices -symbols VTI reads it again
`,
		},
		{
			"beside $SPX over 400 days: rates a year that have none beside rows that have one, and a row that held nothing on some days",
			perf.Report{Period: r4, Accounts: r10, Total: r10Total, Benchmark: spx},
			`
from the end of 2025-10-06 to the end of 2026-11-10, 400 days: the first and the last day that the total has a value
returns after the fees and taxes the accounts paid, with dividends and interest counted when paid; time-weighted leaves aside when money came in or went out, money-weighted counts it

account        time-weighted  a year  money-weighted  a year     gain
Schwab ...201              -       -          50.00%  44.77%   499.95
Schwab ...202         18.80%       -          21.98%  19.88%   900.00
Schwab ...203          8.00%       -           8.00%       -   160.00
Schwab ...204         10.00%   9.09%          10.00%   9.09%   100.00
total                      -       -          25.85%  23.34%  1659.95

$SPX over the period: 4.04%, from its close of 2025-10-06, 6740.28, to that of 2026-11-10, 7012.55, as P7 served them, a year -
a price return: $SPX is an index's level, which counts no dividends, while the accounts' returns count theirs
beside each row, over the days of its time-weighted return:
account        $SPX price return  a year
Schwab ...201                  -       -
Schwab ...202              3.76%       -
Schwab ...203              3.10%       -
Schwab ...204              4.04%       -
total                          -       -
no $SPX rate a year: the rate a year is too large to give
beside a row that held nothing on some of its days, $SPX counts no growth on them, as its time-weighted return does

from 2025-10-06 to 2026-11-10, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...201: from 1000.00 exact to 101499.95 exact, in 100000.00, out 0.00, gain 499.95
  no time-weighted return: the days between 2026-10-11 and 2026-11-10 have no value, and they, or 2026-11-10, hold a flow of 10% or more of the capital, across which Modified Dietz may be far from the true time-weighted return, so a value is needed on them; schwabtx values -account A1 -from 2026-10-11 -to 2026-11-10 -gaps says what fills them
Schwab ...202: from 5000.00 exact to 5400.00 exact, in 5000.00, out 5500.00, gain 900.00
  no time-weighted rate a year: it held nothing on 39 of its 400 days, which a rate a year would count
Schwab ...203: from 0.00 exact to 2160.00 exact, in 2000.00, out 0.00, gain 160.00
  time-weighted from the end of 2026-04-23 to the end of 2026-11-10: it held nothing before
  money-weighted from the end of 2026-04-24 to the end of 2026-11-10, the first and the last day of its cash
  no time-weighted rate a year: over 201 days: a rate a year needs 365 days or more
  no money-weighted rate a year: over 201 days, with the day of its first deposit: a rate a year needs 365 days or more
Schwab ...204: from 1000.00 exact to 1100.00 exact, in 0.00, out 0.00, gain 100.00
total: from 7000.00 exact to 110159.95 exact, in 107000.00, out 5500.00, gain 1659.95
  no time-weighted return: the days between 2025-10-06 and 2026-11-10 have no value, and they, or 2026-11-10, hold a flow of 10% or more of the capital, across which Modified Dietz may be far from the true time-weighted return, so a value is needed on them; schwabtx values -from 2025-10-06 -to 2026-11-10 -gaps says what fills them
`,
		},
		{
			"beside SPY, never read",
			perf.Report{Period: r1, Accounts: neverRead[:2], Total: neverRead[2], Benchmark: &perf.Benchmark{Symbol: "SPY", Price: noPrice(noRead)}},
			`
from the end of 2026-10-26 to the end of 2026-11-10, 15 days: the first and the last day that the total has a value
returns after the fees and taxes the accounts paid, with dividends and interest counted when paid; time-weighted leaves aside when money came in or went out, money-weighted counts it

account        time-weighted  a year  money-weighted  a year    gain
Schwab ...135          1.31%       -           1.40%       -   91.36
Schwab ...783          1.00%       -           1.00%       -   10.00
total                  1.31%       -           1.41%       -  101.36
no rate a year over 15 days: a rate a year needs 365 days or more

SPY over the period: -
a price return, taking Schwab's daily closes to be adjusted for splits alone (open question Q8): SPY's dividends are not counted, while the accounts' returns count theirs
beside each row, over the days of its time-weighted return:
account        SPY price return  a year
Schwab ...135                 -       -
Schwab ...783                 -       -
total                         -       -
no SPY price return: the store holds no read of SPY's daily prices that served candles: schwabtx prices -symbols SPY

from 2026-10-26 to 2026-11-10, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...135: from 4912.33 exact to 7003.69 exact, in 2000.00, out 0.00, gain 91.36
Schwab ...783: from 0.00 exact to 0.00 exact, in 1000.00, out 1010.00, gain 10.00
  time-weighted from the end of 2026-10-28 to the end of 2026-11-03: it held nothing before and after
  money-weighted from the end of 2026-10-29 to the end of 2026-11-03, the first and the last day of its cash
total: from 4912.33 exact to 7003.69 exact, in 3000.00, out 1010.00, gain 101.36
`,
		},
		{
			"beside VTI, whose closes were raised: no figure over the period, nor beside the rows that run across it, for one reason",
			perf.Report{Period: r1, Accounts: r11, Total: r11Total, Benchmark: vtiRaised},
			`
from the end of 2026-10-26 to the end of 2026-11-10, 15 days: the first and the last day that the total has a value
returns after the fees and taxes the accounts paid, with dividends and interest counted when paid; time-weighted leaves aside when money came in or went out, money-weighted counts it

account        time-weighted  a year  money-weighted  a year    gain
Schwab ...135          1.31%       -           1.40%       -   91.36
Schwab ...783          1.00%       -           1.00%       -   10.00
total                  1.31%       -           1.41%       -  101.36
no rate a year over 15 days: a rate a year needs 365 days or more

VTI over the period: -
a price return, taking Schwab's daily closes to be adjusted for splits alone (open question Q8): VTI's dividends are not counted, while the accounts' returns count theirs
beside each row, over the days of its time-weighted return:
account        VTI price return  a year
Schwab ...135                 -       -
Schwab ...783             2.02%       -
total                         -       -
no VTI price return: P5's closes of VTI before 2026-11-05 are P4's times 1.03, which is no split's ratio, and raises them, as no adjustment that Schwab is known to make does (open question Q8): a return across the days from 2026-11-05 to 2026-11-09, within which it took effect, is not known; a period that ends before 2026-11-05, or starts on or after 2026-11-09, has a figure

from 2026-10-26 to 2026-11-10, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...135: from 4912.33 exact to 7003.69 exact, in 2000.00, out 0.00, gain 91.36
Schwab ...783: from 0.00 exact to 0.00 exact, in 1000.00, out 1010.00, gain 10.00
  time-weighted from the end of 2026-10-28 to the end of 2026-11-03: it held nothing before and after
  money-weighted from the end of 2026-10-29 to the end of 2026-11-03, the first and the last day of its cash
total: from 4912.33 exact to 7003.69 exact, in 3000.00, out 1010.00, gain 101.36
`,
		},
		{
			"beside VTI, before the first session it served: rows with reasons of their own, and a note that only rows' figures rest on",
			perf.Report{Period: r12, Accounts: r12Rows, Total: r12Total, Benchmark: vtiWindow},
			`
from the end of 2026-10-26 to the end of 2026-11-10, 15 days: -from as asked, to the last day after it that the total has a value
returns after the fees and taxes the accounts paid, with dividends and interest counted when paid; time-weighted leaves aside when money came in or went out, money-weighted counts it

account        time-weighted  a year  money-weighted  a year   gain
Schwab ...101          2.00%       -           2.00%       -  20.00
Schwab ...102          2.00%       -           2.00%       -  10.00
Schwab ...103          0.50%       -           0.50%       -  10.00
total                  1.40%       -           1.40%       -  40.00
no rate a year over 15 days: a rate a year needs 365 days or more

VTI over the period: -
a price return, taking Schwab's daily closes to be adjusted for splits alone (open question Q8): VTI's dividends are not counted, while the accounts' returns count theirs
beside each row, over the days of its time-weighted return:
account        VTI price return  a year
Schwab ...101             2.00%       -
Schwab ...102                 -       -
Schwab ...103                 -       -
total                     2.00%       -
no VTI price return: P4, the latest read of VTI's daily prices that served candles, asked for 2026-10-28 to 2026-11-10 and was answered at 2026-11-11 05:30 EST, so that it holds no close of a session outside those days or after then: schwabtx prices -symbols VTI, with -from DAY for a day before 2026-10-28
no VTI price return: P4 asked for VTI's session of 2026-11-02 and served no candle of it, as of a halt, and no other session's close stands for it
no VTI price return: P4 asked for VTI's session of 2026-11-04 and served no candle of it, as of a halt, and no other session's close stands for it
VTI's closes rest on:
  close_provisional: VTI's close of 2026-11-10, as P4 served it, may yet change: P4 was answered before Schwab settled the candle, which it does by 06:00 New York the next day; schwabtx prices -symbols VTI reads it again

from 2026-10-26 to 2026-11-10, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...101: from 0.00 exact to 1020.00 exact, in 1000.00, out 0.00, gain 20.00
  time-weighted from the end of 2026-10-28 to the end of 2026-11-10: it held nothing before
  money-weighted from the end of 2026-10-29 to the end of 2026-11-10, the first and the last day of its cash
  the end rests on:
    unconfirmed: S2 was fetched before the end of 2026-11-10, and nothing confirms the rows posted from then to the end of the day: no carrier covers every day from 2026-11-10 to it, and no snapshot fetched after it is reached through stretches that agree
Schwab ...102: from 0.00 exact to 510.00 exact, in 500.00, out 0.00, gain 10.00
  time-weighted from the end of 2026-11-02 to the end of 2026-11-10: it held nothing before
  money-weighted from the end of 2026-11-03 to the end of 2026-11-10, the first and the last day of its cash
Schwab ...103: from 0.00 exact to 0.00 exact, in 2000.00, out 2010.00, gain 10.00
  time-weighted from the end of 2026-10-28 to the end of 2026-11-04: it held nothing before and after
  money-weighted from the end of 2026-10-29 to the end of 2026-11-04, the first and the last day of its cash
total: from 0.00 exact to 1530.00 exact, in 3500.00, out 2010.00, gain 40.00
  time-weighted from the end of 2026-10-28 to the end of 2026-11-10: it held nothing before
  money-weighted from the end of 2026-10-29 to the end of 2026-11-10, the first and the last day of its cash
  the end rests on:
    unconfirmed: S2 was fetched before the end of 2026-11-10, and nothing confirms the rows posted from then to the end of the day: no carrier covers every day from 2026-11-10 to it, and no snapshot fetched after it is reached through stretches that agree
`,
		},
		{
			"beside VTI over 400 days: its rates a year, over the period and beside each row",
			perf.Report{Period: r4, Accounts: []perf.Result{r13}, Total: r13Total, Benchmark: vtiYear},
			`
from the end of 2025-10-06 to the end of 2026-11-10, 400 days: the first and the last day that the total has a value
returns after the fees and taxes the accounts paid, with dividends and interest counted when paid; time-weighted leaves aside when money came in or went out, money-weighted counts it

account        time-weighted  a year  money-weighted  a year    gain
Schwab ...211         10.00%   9.09%          10.00%   9.09%  100.00
total                 10.00%   9.09%          10.00%   9.09%  100.00

VTI over the period: 4.33%, from its close of 2025-10-06, 300.00, to that of 2026-11-10, 313.00, as P4 served them, a year 3.95%
a price return, taking Schwab's daily closes to be adjusted for splits alone (open question Q8): VTI's dividends are not counted, while the accounts' returns count theirs
beside each row, over the days of its time-weighted return:
account        VTI price return  a year
Schwab ...211             4.33%   3.95%
total                     4.33%   3.95%

from 2025-10-06 to 2026-11-10, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...211: from 1000.00 exact to 1100.00 exact, in 0.00, out 0.00, gain 100.00
total: from 1000.00 exact to 1100.00 exact, in 0.00, out 0.00, gain 100.00
`,
		},
		{
			"beside VTI over exactly 365 days: its rate a year over the period, and none beside the total, too large to give",
			perf.Report{Period: r8, Accounts: []perf.Result{r14}, Total: r14TooLarge, Benchmark: vtiOver(r8, vtiAYear)},
			`
from the end of 2025-01-01 to the end of 2026-01-01, 365 days: the first and the last day that the total has a value
returns after the fees and taxes the accounts paid, with dividends and interest counted when paid; time-weighted leaves aside when money came in or went out, money-weighted counts it

account        time-weighted  a year  money-weighted  a year    gain
Schwab ...411         10.00%  10.00%          10.00%  10.00%  100.00
total                 10.00%  10.00%          10.00%  10.00%  100.00

VTI over the period: 13.11%, from its close of 2024-12-31, 289.50, to that of 2025-12-31, 327.45, as P4 served them, a year 13.11%
a price return, taking Schwab's daily closes to be adjusted for splits alone (open question Q8): VTI's dividends are not counted, while the accounts' returns count theirs
beside each row, over the days of its time-weighted return:
account        VTI price return  a year
Schwab ...411            13.11%  13.11%
total                    13.11%       -
no VTI rate a year: the rate a year is too large to give

from 2025-01-01 to 2026-01-01, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...411: from 1000.00 exact to 1100.00 exact, in 0.00, out 0.00, gain 100.00
total: from 1000.00 exact to 1100.00 exact, in 0.00, out 0.00, gain 100.00
`,
		},
		{
			"beside VTI over exactly 365 days: no rate a year over the period, too large to give",
			perf.Report{Period: r8, Accounts: []perf.Result{r14}, Total: r14Total, Benchmark: vtiOver(r8, priced(vti365, nil, tooLarge))},
			`
from the end of 2025-01-01 to the end of 2026-01-01, 365 days: the first and the last day that the total has a value
returns after the fees and taxes the accounts paid, with dividends and interest counted when paid; time-weighted leaves aside when money came in or went out, money-weighted counts it

account        time-weighted  a year  money-weighted  a year    gain
Schwab ...411         10.00%  10.00%          10.00%  10.00%  100.00
total                 10.00%  10.00%          10.00%  10.00%  100.00

VTI over the period: 13.11%, from its close of 2024-12-31, 289.50, to that of 2025-12-31, 327.45, as P4 served them, a year -
a price return, taking Schwab's daily closes to be adjusted for splits alone (open question Q8): VTI's dividends are not counted, while the accounts' returns count theirs
beside each row, over the days of its time-weighted return:
account        VTI price return  a year
Schwab ...411            13.11%  13.11%
total                    13.11%  13.11%
no VTI rate a year: the rate a year is too large to give

from 2025-01-01 to 2026-01-01, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...411: from 1000.00 exact to 1100.00 exact, in 0.00, out 0.00, gain 100.00
total: from 1000.00 exact to 1100.00 exact, in 0.00, out 0.00, gain 100.00
`,
		},
		{
			"beside VTI over 364 days, on the closes of exactly 365: no rate a year, nor a line that says why but the table's",
			perf.Report{Period: r15, Accounts: []perf.Result{r15Row}, Total: r15Total, Benchmark: vtiOver(r15, priced(vti365, nil, under364))},
			`
from the end of 2025-01-01 to the end of 2025-12-31, 364 days: the first and the last day that the total has a value
returns after the fees and taxes the accounts paid, with dividends and interest counted when paid; time-weighted leaves aside when money came in or went out, money-weighted counts it

account        time-weighted  a year  money-weighted  a year    gain
Schwab ...411         10.00%       -          10.00%       -  100.00
total                 10.00%       -          10.00%       -  100.00
no rate a year over 364 days: a rate a year needs 365 days or more

VTI over the period: 13.11%, from its close of 2024-12-31, 289.50, to that of 2025-12-31, 327.45, as P4 served them
a price return, taking Schwab's daily closes to be adjusted for splits alone (open question Q8): VTI's dividends are not counted, while the accounts' returns count theirs
beside each row, over the days of its time-weighted return:
account        VTI price return  a year
Schwab ...411            13.11%       -
total                    13.11%       -

from 2025-01-01 to 2025-12-31, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...411: from 1000.00 exact to 1100.00 exact, in 0.00, out 0.00, gain 100.00
total: from 1000.00 exact to 1100.00 exact, in 0.00, out 0.00, gain 100.00
`,
		},
		{
			"beside VTI over no days, every row refused",
			perf.Report{
				Period: day(perf.Asked, perf.Asked, "2026-11-10"),
				Accounts: []perf.Result{{
					AccountID: 3, Label: "Schwab ...783", In: missing("Schwab ...783 has no value on 2026-11-10, the period's first and last day: " +
						"no day of the series has one"),
					TWR: refusedTWR, MWR: perf.MoneyWeighted{None: refused, AnnualNone: refused}, Benchmark: carried(refusedTWR),
				}},
				Total: perf.Result{
					Label: "total", In: missing("the set's total has no value on 2026-11-10, the period's first and last day: no day of the " +
						"series has one; Schwab ...783 has no value on the day, which the set's total needs"),
					TWR: refusedTWR, MWR: perf.MoneyWeighted{None: refused, AnnualNone: refused}, Benchmark: carried(refusedTWR),
				},
				Benchmark: noDays(benchAsked),
			},
			`
from the end of 2026-11-10 to the end of 2026-11-10, 0 days: as -from and -to ask
returns after the fees and taxes the accounts paid, with dividends and interest counted when paid; time-weighted leaves aside when money came in or went out, money-weighted counts it

account        time-weighted  a year  money-weighted  a year  gain
Schwab ...783              -       -               -       -     -
total                      -       -               -       -     -

VTI over the period: -
a price return, taking Schwab's daily closes to be adjusted for splits alone (open question Q8): VTI's dividends are not counted, while the accounts' returns count theirs
beside each row, over the days of its time-weighted return:
account        VTI price return  a year
Schwab ...783                 -       -
total                         -       -
no VTI price return: -from and -to are one day, and a return runs from the end of one day to the end of a later one: the return of 2026-11-10 alone runs from the end of 2026-11-09, as -from 2026-11-09 -to 2026-11-10

from 2026-11-10 to 2026-11-10, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...783: from - missing to - missing, in 0.00, out 0.00, no gain
  refused:
    period_end_missing: Schwab ...783 has no value on 2026-11-10, the period's first and last day: no day of the series has one
      fix: what schwabtx values -from 2026-11-10 -to 2026-11-10 -gaps names, which fills the day
total: from - missing to - missing, in 0.00, out 0.00, no gain
  refused:
    period_end_missing: the set's total has no value on 2026-11-10, the period's first and last day: no day of the series has one; Schwab ...783 has no value on the day, which the set's total needs
      fix: what schwabtx values -from 2026-11-10 -to 2026-11-10 -gaps names, which fills the day
`,
		},
		{
			"beside VTI over no days, which the line under the table says",
			perf.Report{
				Period: day(perf.Asked, perf.LastEnded, "2026-11-10"),
				Accounts: []perf.Result{{
					AccountID: 1, Label: "Schwab ...135", In: perfIn(1, "2026-11-10", "2026-11-10", 700_369, 700_369, 0, 0),
					TWR: ended, MWR: perf.MoneyWeighted{None: ended.None, AnnualNone: ended.None}, Benchmark: carried(ended),
				}},
				Total: perf.Result{
					Label: "total", In: perfIn(0, "2026-11-10", "2026-11-10", 700_369, 700_369, 0, 0),
					TWR: ended, MWR: perf.MoneyWeighted{None: ended.None, AnnualNone: ended.None}, Benchmark: carried(ended),
				},
				Benchmark: noDays(ended.None),
			},
			`
from the end of 2026-11-10 to the end of 2026-11-10, 0 days: -from as asked, which is the last day that has ended
returns after the fees and taxes the accounts paid, with dividends and interest counted when paid; time-weighted leaves aside when money came in or went out, money-weighted counts it

account        time-weighted  a year  money-weighted  a year  gain
Schwab ...135              -       -               -       -  0.00
total                      -       -               -       -  0.00
no return: -from 2026-11-10 is the last day that has ended, and a return runs from the end of one day to the end of a later one

VTI over the period: -
a price return, taking Schwab's daily closes to be adjusted for splits alone (open question Q8): VTI's dividends are not counted, while the accounts' returns count theirs
beside each row, over the days of its time-weighted return:
account        VTI price return  a year
Schwab ...135                 -       -
total                         -       -

from 2026-11-10 to 2026-11-10, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...135: from 7003.69 exact to 7003.69 exact, in 0.00, out 0.00, gain 0.00
total: from 7003.69 exact to 7003.69 exact, in 0.00, out 0.00, gain 0.00
`,
		},
	} {
		var b strings.Builder
		if err := writePerf(&b, c.rep); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got, want := b.String(), strings.TrimPrefix(c.want, "\n"); got != want {
			t.Errorf("%s:\n%s\nwant\n%s", c.name, got, want)
		}
		dashesSaid(t, c.name, b.String())
		benchSaid(t, c.name, b.String())
		in := &history.ValuationInput{}
		for _, r := range c.rep.Accounts {
			in.Accounts = append(in.Accounts, history.ValAccount{ID: r.AccountID, Masked: strings.TrimPrefix(r.Label, "Schwab ")})
		}
		var j bytes.Buffer
		if err := writePerfJSON(&j, store, in, &valuation.Series{Version: valuation.Version}, c.rep, "2026-11-10"); err != nil {
			t.Fatalf("%s, as JSON: %v", c.name, err)
		}
		samePerfJSON(t, c.name+", as JSON", j.String(), store, in, valuation.Version, "2026-11-10", c.rep)
	}
}

// perf -json gives each gap of a time-weighted return as docs/store.md
// says, (from, to]: to, the day of the value after a run of days without a
// value, whose flows the gap holds, even when they fall on that day alone;
// from, the day of the value before the run, or, when nothing was held on
// that day, the day before the run's first flow; so that the days without a
// value that the gap bridges are those between from and to. Of a series
// whose days from 2026-03-02 to 2026-03-09 have no value, but ...005's
// 2026-03-05, ...001 puts 1,000.00 in on 2026-03-05; so does ...002, which
// held nothing on 2026-03-01; ...003 puts 50.00 in on 2026-03-10, and
// ...004 50.00 on 2026-03-05, each too little to be large; ...005 puts
// 50.00 in on 2026-03-03 and 1,000.00 on 2026-03-08; and the total holds
// all six flows. A row whose gaps hold a large one, ...001's, ...002's,
// ...005's beside its run that is not large, and the total's, has no
// time-weighted return, large_gap, and is not approximate, while -json
// lists its gaps all the same and its money-weighted return keeps its
// figure; ...003 and ...004 have their figures, approximate. The table
// writes the same: - and the line that names the large runs' days and the
// command that fills them, or the figure after ~ and the line of its run,
// which says that its days, or the day of the value after them, hold a
// flow, since ...003's falls on that day, 2026-03-10, and on none of its
// days. docs/store.md's list of perf -json's fields gives a gap its own
// entry, nested under time_weighted's, which names from, to and large as
// its fields and says what each is, and that a large one leaves the return
// with no figure, which is never approximate; that the gaps of large_gap
// stop at a large run over which the one rate loses more than all of the
// capital, as TestLargeGap of internal/perf holds; the rules' table of
// codes has large_gap's row; the JSON of a gap that the section shows is
// what -json writes of ...004; and what the list says that the table writes
// of a row's gaps is what gapLines writes: a line of each of up to three
// runs, and past three, one line that counts them, from the first run's
// from to the last run's to.
func TestPerfJSONGaps(t *testing.T) {
	t.Parallel()
	// days returns the days of an account, or of the total, worth start
	// cents on 2026-03-01 and end on 2026-03-10, and between them the
	// values of between, by day, with no value on any other day, each day
	// covered.
	days := func(start, end int64, between map[int]int64) []valuation.Day {
		var out []valuation.Day
		for i := 1; i <= 10; i++ {
			d := valuation.Day{Day: nytime.Date(fmt.Sprintf("2026-03-%02d", i)), Mark: valuation.Missing, Covered: true}
			cents, ok := between[i]
			switch {
			case i == 1:
				d.Mark, d.Cents = valuation.Exact, new(start)
			case i == 10:
				d.Mark, d.Cents = valuation.Exact, new(end)
			case ok:
				d.Mark, d.Cents = valuation.Exact, new(cents)
			}
			out = append(out, d)
		}
		return out
	}
	deposit := func(id int64, ref string, day nytime.Date, cents int64) history.CashFlow {
		return history.CashFlow{AccountID: id, Ref: ref, Day: day, Cents: new(cents), CashCents: new(cents)}
	}
	flows := []history.CashFlow{
		deposit(1, "C1", "2026-03-05", 100_000), deposit(2, "C2", "2026-03-05", 100_000), deposit(3, "C3", "2026-03-10", 5_000),
		deposit(4, "C4", "2026-03-05", 5_000), deposit(5, "C5", "2026-03-03", 5_000), deposit(5, "C6", "2026-03-08", 100_000),
	}
	s := &valuation.Series{
		Version: valuation.Version, From: "2026-03-01", To: "2026-03-10",
		Accounts: []valuation.AccountSeries{
			{AccountID: 1, Label: "Schwab ...001", Days: days(100_000, 201_000, nil), Flows: flows[:1]},
			{AccountID: 2, Label: "Schwab ...002", Days: days(0, 101_000, nil), Flows: flows[1:2]},
			{AccountID: 3, Label: "Schwab ...003", Days: days(100_000, 110_000, nil), Flows: flows[2:3]},
			{AccountID: 4, Label: "Schwab ...004", Days: days(100_000, 106_000, nil), Flows: flows[3:4]},
			{AccountID: 5, Label: "Schwab ...005", Days: days(100_000, 207_000, map[int]int64{5: 106_000}), Flows: flows[4:]},
		},
		Total: days(400_000, 725_000, nil), TotalFlows: flows,
	}
	rep, err := perf.Of(context.Background(), s, perf.PeriodOf(s, perf.Ask{}))
	if err != nil {
		t.Fatal(err)
	}
	in := &history.ValuationInput{Accounts: []history.ValAccount{
		{ID: 1, Masked: "...001"}, {ID: 2, Masked: "...002"}, {ID: 3, Masked: "...003"}, {ID: 4, Masked: "...004"}, {ID: 5, Masked: "...005"},
	}}
	var b bytes.Buffer
	if err := writePerfJSON(&b, filepath.Join(t.TempDir(), "history.db"), in, s, rep, "2026-03-10"); err != nil {
		t.Fatal(err)
	}
	var out struct {
		Results []struct {
			Label        string `json:"label"`
			TimeWeighted struct {
				Cumulative  *json.Number `json:"cumulative_pct"`
				None        *struct{ Code string }
				Approximate bool `json:"approximate"`
				Gaps        []struct {
					From  string `json:"from"`
					To    string `json:"to"`
					Large bool   `json:"large"`
				} `json:"gaps"`
			} `json:"time_weighted"`
			MoneyWeighted struct {
				Cumulative *json.Number `json:"cumulative_pct"`
			} `json:"money_weighted"`
		} `json:"results"`
	}
	if err := json.Unmarshal(b.Bytes(), &out); err != nil {
		t.Fatalf("perf -json is not JSON: %v\n%s", err, b.String())
	}
	var got []string
	for _, r := range out.Results {
		tw := r.TimeWeighted
		figure := "null"
		if tw.Cumulative != nil {
			figure = tw.Cumulative.String()
		}
		if tw.None != nil {
			figure += " " + tw.None.Code
		}
		mw := "null"
		if r.MoneyWeighted.Cumulative != nil {
			mw = r.MoneyWeighted.Cumulative.String()
		}
		line := []string{fmt.Sprintf("%s: time-weighted %s, approximate %v, money-weighted %s:", r.Label, figure, tw.Approximate, mw)}
		for _, g := range tw.Gaps {
			line = append(line, fmt.Sprintf("(%s, %s]", g.From, g.To))
			if g.Large {
				line = append(line, "large")
			}
		}
		got = append(got, strings.Join(line, " "))
	}
	if want := []string{
		"Schwab ...001: time-weighted null large_gap, approximate false, money-weighted 0.643184: (2026-03-01, 2026-03-10] large",
		"Schwab ...002: time-weighted null large_gap, approximate false, money-weighted 1: (2026-03-04, 2026-03-10] large",
		"Schwab ...003: time-weighted 4.972376, approximate true, money-weighted 5: (2026-03-01, 2026-03-10]",
		"Schwab ...004: time-weighted 0.967742, approximate true, money-weighted 0.97303: (2026-03-01, 2026-03-10]",
		"Schwab ...005: time-weighted null large_gap, approximate false, money-weighted 1.5877: (2026-03-01, 2026-03-05] (2026-03-05, 2026-03-10] large",
		"total: time-weighted null large_gap, approximate false, money-weighted 1.85402: (2026-03-01, 2026-03-10] large",
	}; !slices.Equal(got, want) {
		t.Errorf("perf -json's gaps:\n%s\nwant\n%s\nin:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"), b.String())
	}
	var text strings.Builder
	if err := writePerf(&text, rep); err != nil {
		t.Fatal(err)
	}
	if want := strings.TrimPrefix(`
from the end of 2026-03-01 to the end of 2026-03-10, 9 days: the first and the last day that the total has a value
returns after the fees and taxes the accounts paid, with dividends and interest counted when paid; time-weighted leaves aside when money came in or went out, money-weighted counts it

account        time-weighted  a year  money-weighted  a year    gain
Schwab ...001              -       -           0.64%       -   10.00
Schwab ...002              -       -           1.00%       -   10.00
Schwab ...003         ~4.97%       -           5.00%       -   50.00
Schwab ...004         ~0.97%       -           0.97%       -   10.00
Schwab ...005              -       -           1.59%       -   20.00
total                      -       -           1.85%       -  100.00
no rate a year over 9 days: a rate a year needs 365 days or more

from 2026-03-01 to 2026-03-10, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...001: from 1000.00 exact to 2010.00 exact, in 1000.00, out 0.00, gain 10.00
  no time-weighted return: the days between 2026-03-01 and 2026-03-10 have no value, and they, or 2026-03-10, hold a flow of 10% or more of the capital, across which Modified Dietz may be far from the true time-weighted return, so a value is needed on them; schwabtx values -account A1 -from 2026-03-01 -to 2026-03-10 -gaps says what fills them
Schwab ...002: from 0.00 exact to 1010.00 exact, in 1000.00, out 0.00, gain 10.00
  no time-weighted return: the days between 2026-03-04 and 2026-03-10 have no value, and they, or 2026-03-10, hold a flow of 10% or more of the capital, across which Modified Dietz may be far from the true time-weighted return, so a value is needed on them; schwabtx values -account A2 -from 2026-03-04 -to 2026-03-10 -gaps says what fills them
  money-weighted from the end of 2026-03-05 to the end of 2026-03-10, the first and the last day of its cash
Schwab ...003: from 1000.00 exact to 1100.00 exact, in 50.00, out 0.00, gain 50.00
  time-weighted approximate: the days between 2026-03-01 and 2026-03-10 have no value, and they, or 2026-03-10, hold a flow, so Modified Dietz bridges them; schwabtx values -account A3 -from 2026-03-01 -to 2026-03-10 -gaps says what fills them
Schwab ...004: from 1000.00 exact to 1060.00 exact, in 50.00, out 0.00, gain 10.00
  time-weighted approximate: the days between 2026-03-01 and 2026-03-10 have no value, and they, or 2026-03-10, hold a flow, so Modified Dietz bridges them; schwabtx values -account A4 -from 2026-03-01 -to 2026-03-10 -gaps says what fills them
Schwab ...005: from 1000.00 exact to 2070.00 exact, in 1050.00, out 0.00, gain 20.00
  no time-weighted return: the days between 2026-03-05 and 2026-03-10 have no value, and they, or 2026-03-10, hold a flow of 10% or more of the capital, across which Modified Dietz may be far from the true time-weighted return, so a value is needed on them; schwabtx values -account A5 -from 2026-03-05 -to 2026-03-10 -gaps says what fills them
total: from 4000.00 exact to 7250.00 exact, in 3150.00, out 0.00, gain 100.00
  no time-weighted return: the days between 2026-03-01 and 2026-03-10 have no value, and they, or 2026-03-10, hold a flow of 10% or more of the capital, across which Modified Dietz may be far from the true time-weighted return, so a value is needed on them; schwabtx values -from 2026-03-01 -to 2026-03-10 -gaps says what fills them
`, "\n"); text.String() != want {
		t.Errorf("perf's table:\n%s\nwant\n%s", text.String(), want)
	}
	dashesSaid(t, "perf's table", text.String())
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "store.md"))
	if err != nil {
		t.Fatal(err)
	}
	whole := strings.ReplaceAll(string(raw), "\r\n", "\n")
	if !strings.Contains(whole, "\n| `large_gap` | time-weighted | ") {
		t.Errorf("docs/store.md's table of the codes of a return has no row of large_gap, of the time-weighted return")
	}
	_, doc, _ := strings.Cut(whole, "### `perf -json`")
	doc, _, _ = strings.Cut(doc, "\n## ")
	// A gap has its own entry, nested under time_weighted's, so that its
	// fields read as a gap's and not as time_weighted's.
	_, entry, _ := strings.Cut(doc, "\n- `time_weighted`:")
	entry, _, _ = strings.Cut(entry, "\n- `money_weighted`:")
	if !strings.Contains(entry, "\n  - a gap: `from`, `to` and `large`.") {
		t.Errorf("docs/store.md's list of perf -json's fields has no entry of a gap under time_weighted's that names from, to and large; it says:\n%s", entry)
	}
	// fields is time_weighted's entry, the gap's with it, its words joined
	// by single spaces.
	fields := strings.Join(strings.Fields(entry), " ")
	for _, says := range []string{
		"It is the run as (`from`, `to`]: `to` is the day of the value after the run, whose flows the gap holds,",
		"and `from` the day of the value before the run, or, when nothing was held on that day, the day before the run's first flow,",
		"so that the days without a value that the gap bridges are those between `from` and `to`.",
		"`large` is true when one of its flows was 10% or more of its capital, and then the time-weighted return has no figure, `large_gap`.",
		"or, of `large_gap`, would bridge, up to and including a large run over which the one rate loses more than all of the capital, " +
			"when it does, at which the return stops;",
		"`approximate`, which covers both `cumulative_pct` and `annual_pct`, true when it has a figure and `gaps` holds any;",
		"Of a row that has a figure, with three runs or fewer, the table writes a line of each, `the days between FROM and TO have no value`, " +
			"and of a row with more, one line that counts them, `N runs of days, from FROM to TO, have no value`, " +
			"FROM the first run's `from` and TO the last run's `to`;",
	} {
		if !strings.Contains(fields, says) {
			t.Errorf("docs/store.md's list of the time-weighted return's fields under perf -json does not say %q; it says:\n%s", says, fields)
		}
	}
	// The JSON of a gap that the doc shows is what -json writes of ...004,
	// nested as -json nests a result's time_weighted.
	_, example, _ := strings.Cut(doc, "```json\n\"approximate\": true,\n")
	example, _, _ = strings.Cut(example, "```")
	shown := "\"approximate\": true,\n" + example
	var nested []string
	for line := range strings.Lines(shown) {
		nested = append(nested, "        "+line)
	}
	_, of004, _ := strings.Cut(b.String(), `"results": [`)
	_, of004, _ = strings.Cut(of004, `"label": "Schwab ...004"`)
	of004, _, _ = strings.Cut(of004, `"money_weighted"`)
	if example == "" || !strings.Contains(of004, strings.Join(nested, "")) {
		t.Errorf("docs/store.md's JSON of a gap:\n%s\nis not what perf -json writes of ...004:\n%s", shown, of004)
	}
	// What the doc says the table writes of a row's gaps, which are none of
	// them large when the row has a figure: a line of each of up to three,
	// with the days between from and to; past three, one line that counts
	// them, from the first's from to the last's to.
	gaps := []returns.Gap{rep.Accounts[4].TWR.Gaps[0], rep.Accounts[2].TWR.Gaps[0], rep.Accounts[3].TWR.Gaps[0], {From: "2026-03-10", To: "2026-03-13"}}
	for n := 1; n <= 3; n++ {
		lines := gapLines(gaps[:n], nil)
		for i, g := range gaps[:n] {
			if day := fmt.Sprintf("the days between %s and %s have no value", g.From, g.To); i >= len(lines) || !strings.Contains(lines[i], day) {
				t.Errorf("of %d gaps, the table writes %q; want a line of each, line %d saying %q", n, lines, i+1, day)
			}
		}
	}
	count := "4 runs of days, from 2026-03-01 to 2026-03-13, have no value, and each, or the day of the value after it, holds a flow, " +
		"none of them large, so Modified Dietz bridges them;"
	if lines := gapLines(gaps, nil); len(lines) != 1 || !strings.Contains(lines[0], count) || strings.Contains(lines[0], "the days between") {
		t.Errorf("of 4 gaps, the table writes %q; want one line that says %q", lines, count)
	}
}

// Each argument that perf refuses is refused before the store opens, with
// why, a day or an argument that holds a number masked, as values refuses
// it: here, with no store, which perf would refuse otherwise, and leaves
// uncreated. -benchmark is checked after the days: given empty, as a shell
// gives -benchmark "$SPX", with how to quote it; and upper-cased, unless it
// is a ticker or a $ index, as prices -symbols refuses one, so that two
// symbols with a comma between them are refused too. perf -h names
// -benchmark. A store that holds no account says so, as values does; with
// -json, it has no account and no result, not even the total's, and no
// benchmark, over the series' one day, the last that has ended.
func TestPerfFlags(t *testing.T) {
	offline(t)
	none := filepath.Join(t.TempDir(), "none.db")
	t.Setenv("SCHWAB_STORE_FILE", none)
	for _, c := range []struct {
		args []string
		err  string
	}{
		{[]string{emptyNumber}, `unexpected argument "...783"`},
		{[]string{"-from", marginNumber}, `-from "...398" is not a date: give YYYY-MM-DD or MM/DD/YYYY`},
		{[]string{"-from", "2026-10-07", "-to", "2026-10-01"}, "-from 2026-10-07 is after -to 2026-10-01"},
		{[]string{"-from", "2026-10-08"}, "-from 2026-10-08 has not ended yet: the last day that has is 2026-10-07"},
		{[]string{"-from", "2026-10-01", "-to", "10/08/2026"}, "-to 2026-10-08 has not ended yet: the last day that has is 2026-10-07"},
		{[]string{"-benchmark", "", "-from", "2026-10-08"}, "-from 2026-10-08 has not ended yet: the last day that has is 2026-10-07"},
		{[]string{"-benchmark", ""}, "-benchmark is empty: a shell may have read an index's $ as a variable; write it '$SPX'"},
		{[]string{"-benchmark", " "}, "-benchmark is empty: a shell may have read an index's $ as a variable; write it '$SPX'"},
		{[]string{"-benchmark", "S&P"}, `-benchmark: "S&P" is neither a ticker nor a $ index`},
		{[]string{"-benchmark", "spy,vti"}, `-benchmark: "SPY,VTI" is neither a ticker nor a $ index`},
		{[]string{"-benchmark", marginNumber}, `-benchmark: "...398" is neither a ticker nor a $ index`},
	} {
		out, _, err := runTx(t, append([]string{"perf"}, c.args...)...)
		if err == nil || err.Error() != c.err || out != "" {
			t.Errorf("perf %s: %v, printed %q; want %s", strings.Join(c.args, " "), err, out, c.err)
		}
	}
	out, help, err := runTx(t, "perf", "-h")
	for _, says := range []string{
		"With -benchmark, an\nETF's or an index's price return beside them, from the store's closes.",
		"\n  -benchmark string\n    \ta symbol to compare with, an ETF such as SPY or a $ index such as '$SPX': its price return over the " +
			"period and beside each row's time-weighted return, from the closes that schwabtx prices -symbols keeps\n",
	} {
		if !errors.Is(err, flag.ErrHelp) || out != "" || !strings.Contains(help, says) {
			t.Errorf("perf -h: %v, printed %q and\n%s\nwhich does not say %q", err, out, help, says)
		}
	}
	if _, err := os.Stat(none); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("perf refused its arguments, or printed its help, and %s: %v", none, err)
	}
	t.Setenv("SCHWAB_STORE_FILE", newStoreFile(t))
	out, _, err = runTx(t, "perf")
	if want := "the store holds no account yet; schwabtx import adds the accounts of a snapshot or an export\n"; err != nil || out != want {
		t.Errorf("perf on an empty store: %v, printed %q; want %q", err, out, want)
	}
	want := strings.TrimPrefix(`
{
  "rules": 1,
  "return_rules": 1,
  "from": "2026-10-07",
  "to": "2026-10-07",
  "days": 0,
  "from_is": "first_reached",
  "to_is": "last_ended",
  "last_ended": "2026-10-07",
  "accounts": [],
  "results": [],
  "benchmark": null
}
`, "\n")
	for _, args := range [][]string{{"perf", "-json"}, {"perf", "-json", "-benchmark", "SPY"}} {
		if out, _, err = runTx(t, args...); err != nil || out != want {
			t.Errorf("%s on an empty store: %v\n%s\nwant\n%s", strings.Join(args, " "), err, out, want)
		}
	}
}
