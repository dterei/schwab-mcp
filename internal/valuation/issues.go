package valuation

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/dterei/schwab-mcp/internal/nytime"
)

// issuesOf returns the issues of s's accounts (§8.2 step 12 of the design,
// DU §4.11): each account's reasons of its missing days grouped by cause,
// one issue for each reason that its days give, as sameReason tells two
// apart, with the runs of days it holds, how many, and how many a fix of
// it alone would recover, the days whose only reason it is; with the
// reason's text and the fix that §9 prints for its code. A reason that a
// day gives twice is one reason of the day. They are in order of account,
// as s holds them, then of the days recovered, most first, then of the
// days, most first, and then of their first day, code and text.
func issuesOf(s *Series) []Issue {
	var out []Issue
	for _, as := range s.Accounts {
		var issues []*Issue
		index := map[string]*Issue{}
		for _, d := range as.Days {
			if d.Mark != Missing {
				continue
			}
			var reasons []Reason
			for _, r := range d.Reasons {
				if !slices.ContainsFunc(reasons, func(o Reason) bool { return sameReason(o, r) }) {
					reasons = append(reasons, r)
				}
			}
			for _, r := range reasons {
				key := causeOf(r)
				is := index[key]
				if is == nil {
					is = &Issue{AccountID: as.AccountID, Code: r.Code, IDs: r.IDs, Refs: r.Refs, Text: r.Text}
					index[key] = is
					issues = append(issues, is)
				}
				if n := len(is.Runs); n > 0 && mustAddDays(is.Runs[n-1][1], 1) == d.Day {
					is.Runs[n-1][1] = d.Day
				} else {
					is.Runs = append(is.Runs, [2]nytime.Date{d.Day, d.Day})
				}
				is.Days++
				if len(reasons) == 1 {
					is.Recovers++
				}
			}
		}
		slices.SortStableFunc(issues, func(a, b *Issue) int {
			return cmp.Or(
				cmp.Compare(b.Recovers, a.Recovers), cmp.Compare(b.Days, a.Days), cmp.Compare(a.Runs[0][0], b.Runs[0][0]),
				strings.Compare(a.Code, b.Code), strings.Compare(a.Text, b.Text),
			)
		})
		for _, is := range issues {
			is.Fix = s.fix(is)
			out = append(out, *is)
		}
	}
	return out
}

// causeOf returns a key that names r's cause: its code, IDs, refs and
// text, as sameReason compares them.
func causeOf(r Reason) string {
	return strings.Join([]string{r.Code, strings.Join(r.IDs, "\x1f"), strings.Join(r.Refs, "\x1f"), r.Text}, "\x1e")
}

// fix returns what fixes the issue i of s, by its code (§9 of the design):
// the command, with the instrument, row or day that it names; or "none:"
// and why nothing can; or "none yet:" and the open question, or the rule
// to come, that would.
func (s *Series) fix(i *Issue) string {
	id, ref := "", ""
	if len(i.IDs) > 0 {
		id = i.IDs[0]
	}
	if len(i.Refs) > 0 {
		ref = i.Refs[0]
	}
	switch i.Code {
	case "no_anchor":
		return "a snapshot with current balances: schwabtx snapshot, then schwabtx import"
	case "not_whole":
		return "export the account's History of the days that no carrier covers on schwab.com, of every type and no symbol, " +
			"then schwabtx import -all-types FILE; or schwabtx transactions -json -n 100000 -lookback N > f.json, " +
			"N the days back to the day before the first of them, then schwabtx import f.json"
	case "before_history":
		return "export the account's History of the days before on schwab.com, of every type and no symbol, then schwabtx import -all-types FILE"
	case "before_calendar":
		return "none: no session's closes price a day before 2000-01-03, the NYSE calendar's first session"
	case "unknown_row":
		return fmt.Sprintf(settles["unknown_row"], ref)
	case "disagrees":
		return s.settle(i.AccountID, i.Refs)
	case "unpriced", "fund_unverified":
		return "none for the days past; a snapshot of each day from now on prices it by its mark: schwabtx snapshot, then schwabtx import"
	case "zero_mark":
		return "none yet: open question U5, whether a holding that Schwab values at 0 is worth 0"
	case "future":
		return "none: the series does not value a future, or an option on one"
	case "no_price_read":
		return fmt.Sprintf("schwabtx prices -symbols %s -from %s", id, i.Runs[0][0])
	case "no_candle":
		return fmt.Sprintf("schwabtx prices -symbols %s -from %s, which reads the session again; none for a halt", id, i.Runs[0][0])
	case "basis_unhandled":
		return fmt.Sprintf("none yet: a later version of the series' rules works out the basis of %s's closes across a split or a share event; "+
			"when its read of prices may not hold one yet, schwabtx prices -symbols %s, run after the fifth session after it", id, id)
	}
	return "none yet"
}

// settle returns the fix of the stretch of the account of the id between
// the anchors refs, which does not agree: the commands of its candidates
// that explain what the rows do not, or, when none does, of every one,
// each its Settle as the stretch gives it; or, when it has none, the
// import of a History export of its days, which may hold the row that the
// store lacks.
func (s *Series) settle(account int64, refs []string) string {
	i := slices.IndexFunc(s.Stretches, func(x Stretch) bool {
		return x.AccountID == account && len(refs) == 2 && x.From == refs[0] && x.To == refs[1]
	})
	if i < 0 || len(s.Stretches[i].Candidates) == 0 {
		return "no row that the store holds may explain it: export the account's History of its days on schwab.com, " +
			"of every type and no symbol, then schwabtx import -all-types FILE"
	}
	cs := s.Stretches[i].Candidates
	if slices.ContainsFunc(cs, func(c Candidate) bool { return c.Explains }) {
		cs = slices.DeleteFunc(slices.Clone(cs), func(c Candidate) bool { return !c.Explains })
	}
	commands := make([]string, len(cs))
	for k, c := range cs {
		commands[k] = c.Settle
	}
	return strings.Join(commands, "; or ")
}
