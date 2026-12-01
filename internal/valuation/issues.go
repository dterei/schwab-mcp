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
// as causeOf names it, one issue for each cause that its days give, with
// the runs of days it holds, how many, and how many give it alone; with the
// refs that its reasons name, each once, in order of day, its text
// (issueText) and the fix that §9 prints for its code. A cause that a day
// gives twice, as two reasons or one given twice, is one cause of the day.
// They are in order of account, as s holds them, then of the days that give
// the cause alone, most first, then of the days, most first, and then of
// their first day, code and text.
func issuesOf(s *Series) []Issue {
	var out []Issue
	for _, as := range s.Accounts {
		var issues []*Issue
		index := map[string]*Issue{}
		// texts are the texts of each issue's reasons, each once, in order of
		// day.
		texts := map[*Issue][]string{}
		for _, d := range as.Days {
			if d.Mark != Missing {
				continue
			}
			var causes []*Issue
			for _, r := range d.Reasons {
				key := causeOf(r)
				is := index[key]
				if is == nil {
					is = &Issue{AccountID: as.AccountID, Code: r.Code, IDs: r.IDs}
					index[key] = is
					issues = append(issues, is)
				}
				for _, ref := range r.Refs {
					if !slices.Contains(is.Refs, ref) {
						is.Refs = append(is.Refs, ref)
					}
				}
				if !slices.Contains(texts[is], r.Text) {
					texts[is] = append(texts[is], r.Text)
				}
				if !slices.Contains(causes, is) {
					causes = append(causes, is)
				}
			}
			for _, is := range causes {
				if n := len(is.Runs); n > 0 && mustAddDays(is.Runs[n-1][1], 1) == d.Day {
					is.Runs[n-1][1] = d.Day
				} else {
					is.Runs = append(is.Runs, [2]nytime.Date{d.Day, d.Day})
				}
				is.Days++
				if len(causes) == 1 {
					is.Recovers++
				}
			}
		}
		for _, is := range issues {
			is.Text = issueText(is, texts[is])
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

// instrumentCauses are the codes of reasons whose cause is an instrument's
// price, which a fix, where there is one, acts on: a snapshot of each day,
// the worthless decision of U5, a read of its prices, or a later version
// of the rules.
var instrumentCauses = []string{"zero_mark", "no_candle", "no_price_read", "unpriced", "fund_unverified", "future", "basis_unhandled"}

// causeOf returns a key that names r's cause, by which its issue groups
// the reasons of an account's days (§8.2 step 12 of the design: by code
// and ids or refs):
//
//   - of an instrument's price, its code and the instrument, whichever
//     anchors, reads or sessions its reasons name, so that Schwab's marks
//     of 0 at each anchor are one cause, as are the sessions of a halt;
//   - of a run of days that no carrier covers (not_whole, before_history),
//     its code and its text, which names the run, since it names no
//     instrument or ref;
//   - of any other, its code, instruments and refs, such as the row of
//     unknown_row or the anchors of disagrees.
func causeOf(r Reason) string {
	key := []string{r.Code, strings.Join(r.IDs, "\x1f")}
	switch {
	case slices.Contains(instrumentCauses, r.Code):
	case r.Code == "not_whole" || r.Code == "before_history":
		key = append(key, r.Text)
	default:
		key = append(key, strings.Join(r.Refs, "\x1f"))
	}
	return strings.Join(key, "\x1e")
}

// issueText returns the text of the issue i, whose reasons say texts, each
// once, in order of day: that text when they say one; else, of a mark of 0
// or a session without a candle, the cause, of the anchors or the read
// that i's refs name, and of any other cause, as of an instrument unpriced
// for two reasons, the texts, in a list.
func issueText(i *Issue, texts []string) string {
	if len(texts) == 1 {
		return texts[0]
	}
	switch i.Code {
	case "zero_mark":
		verb := "values"
		if len(i.Refs) > 1 {
			verb = "value"
		}
		return fmt.Sprintf("%s %s %s at 0, which is no price", joinAnd(i.Refs), verb, joinAnd(i.IDs))
	case "no_candle":
		return fmt.Sprintf("%s asked for %s's sessions of these days and served no candle of them with a close above 0, as of a halt, "+
			"and no other session's close stands for them", joinAnd(i.Refs), joinAnd(i.IDs))
	}
	return strings.Join(texts, "; ")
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
		// A transactions -json file covers the days strictly inside the span
		// of its rows of the account, whatever its lookback (docs/store.md,
		// "API rows, until the sync exists"), so that one that reaches only
		// the day before the days covers their first day only when the
		// account has a row of that day.
		return "export the account's History of the days that no carrier covers on schwab.com, of every type and no symbol, " +
			"then schwabtx import -all-types FILE; or schwabtx transactions -json -n 100000 -lookback N > f.json, then schwabtx import f.json, " +
			"N enough days back that the file holds a row of the account from before those days: " +
			"such a file covers only the days strictly between its oldest row's day and its newest's"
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
		return fmt.Sprintf("schwabtx prices -symbols %s -from %s, which reads the sessions of its days again; none for a halt", id, i.Runs[0][0])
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
