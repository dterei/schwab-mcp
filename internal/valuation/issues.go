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
// refs that its reasons name, each once, in order of day, its text, in
// words that do not grow with its days (issueText), and the fix that §9
// prints for its code. A cause that a day gives twice, as two reasons or
// one given twice, is one cause of the day. They are in order of account,
// as s holds them, then of the days that give the cause alone, most first,
// then of the days, most first, and then of their first day, code and
// text. It returns, beside them, how many refs it looks at: each ref of
// each missing day's reasons once, as it looks a ref up in the set of its
// issue's refs rather than look at each ref that the issue holds, as a
// scan would. It stops between one day and the next once o's done closes,
// and then returns errStopped.
func issuesOf(s *Series, o Options) ([]Issue, int, error) {
	var out []Issue
	looks := 0
	for _, as := range s.Accounts {
		var issues []*Issue
		index := map[string]*Issue{}
		// reasons are each issue's reasons, one of each text, in order of day,
		// and refs the refs that each holds, so that a cause that names an
		// anchor of each of many days, such as Schwab's mark of 0 at each,
		// adds each ref once in a time that grows with its days alone.
		reasons := map[*Issue][]Reason{}
		refs := map[*Issue]map[string]bool{}
		for _, d := range as.Days {
			if o.stopped() {
				return nil, 0, errStopped
			}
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
					refs[is] = map[string]bool{}
				}
				looks += len(r.Refs)
				for _, ref := range r.Refs {
					if !refs[is][ref] {
						refs[is][ref] = true
						is.Refs = append(is.Refs, ref)
					}
				}
				if !slices.ContainsFunc(reasons[is], func(x Reason) bool { return x.Text == r.Text }) {
					reasons[is] = append(reasons[is], r)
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
			is.Text = issueText(is, reasons[is])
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
	return out, looks, nil
}

// instrumentCauses are the codes of reasons whose cause is an instrument's
// price, which a fix, where there is one, acts on: a snapshot of each day,
// your decision that it was worth nothing from a day (U5), a read of its
// prices, or the securities that share its id.
var instrumentCauses = []string{"zero_mark", "worthless_contradicted", "no_candle", "no_price_read", "unpriced", "fund_unverified", "future", "id_conflict"}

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
//     unknown_row, the anchors of disagrees, the snapshots of no_anchor,
//     or none, of before_calendar.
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

// issueText returns the text of the issue i, whose days' reasons are
// reasons, one of each text, in order of day, in words that do not grow
// with its days: that text when they say one; else, in a list, a clause of
// each kind of reason among them (kindOf), in order: of a kind of one
// reason, its text; of a kind of several, whose reasons each name an
// anchor or a session of their own, their cause once, with the anchors or
// the reads that their refs name (refsText).
func issueText(i *Issue, reasons []Reason) string {
	if len(reasons) == 1 {
		return reasons[0].Text
	}
	var kinds []string
	byKind := map[string][]Reason{}
	for _, r := range reasons {
		k := kindOf(r)
		if byKind[k] == nil {
			kinds = append(kinds, k)
		}
		byKind[k] = append(byKind[k], r)
	}
	clauses := make([]string, len(kinds))
	for n, k := range kinds {
		rs := byKind[k]
		if len(rs) == 1 {
			clauses[n] = rs[0].Text
			continue
		}
		var refs []string
		for _, r := range rs {
			for _, ref := range r.Refs {
				if !slices.Contains(refs, ref) {
					refs = append(refs, ref)
				}
			}
		}
		verb := "value"
		if len(refs) == 1 {
			verb = "values"
		}
		switch k {
		case kindZeroMark:
			clauses[n] = fmt.Sprintf("%s %s %s at 0, which is no price", refsText(refs, "anchors"), verb, joinAnd(i.IDs))
		case kindSign:
			clauses[n] = fmt.Sprintf("%s %s %s at a figure whose sign is not the quantity's, which is no price",
				refsText(refs, "anchors"), verb, joinAnd(i.IDs))
		case kindNoCandle:
			clauses[n] = fmt.Sprintf("%s asked for %s's sessions of these days and served no candle of them with a close above 0, as of a halt, "+
				"and no other session's close stands for them", refsText(refs, "reads"), joinAnd(i.IDs))
		}
	}
	return strings.Join(clauses, "; ")
}

// The kinds of reason that each name an anchor or a session of its own,
// whose clause in an issue's text says their cause once (kindOf).
const (
	kindZeroMark = "zero_mark"
	kindSign     = "sign"
	kindNoCandle = "no_candle"
)

// kindOf returns the kind of r, a reason of an issue's days, by which the
// issue's text says it (issueText): a mark of 0 (zero_mark), or a mark
// whose sign is not the quantity's (unpriced, the one reason of that code
// with a ref, its anchor), each of which names its anchor and the quantity
// it held; a session without a candle with a close above 0 (no_candle),
// which names the session; and any other reason, its own text, which names
// nothing that differs from day to day.
func kindOf(r Reason) string {
	switch {
	case r.Code == "zero_mark":
		return kindZeroMark
	case r.Code == "unpriced" && len(r.Refs) > 0:
		return kindSign
	case r.Code == "no_candle":
		return kindNoCandle
	}
	return "text\x1e" + r.Text
}

// refsText names refs, the anchors or the reads, of noun, that an issue's
// reasons name, in order of day, in words that do not grow with them: each,
// when they are three or fewer; else how many, and the first and the last.
func refsText(refs []string, noun string) string {
	if len(refs) <= 3 {
		return joinAnd(refs)
	}
	return fmt.Sprintf("%d %s from %s to %s", len(refs), noun, refs[0], refs[len(refs)-1])
}

// fix returns what fixes the issue i of s, by its code (§9 of the design):
// the command, with the instrument, row or day that it names; or "none:"
// and why nothing can; or "none yet:" and the rule to come, or the open
// question of docs/ROADMAP.md, named "open question" and its label, that
// would.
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
		// "API rows, until the sync exists"), so that it must hold a row from
		// before the first day that no carrier covers that a path to the
		// missing days crosses: the later of the first day that such a path
		// crosses (crossedFrom) and the first of the days that no carrier
		// covers, when they have one, as a run of days to a date does not.
		return fmt.Sprintf("export the account's History of the days that no carrier covers on schwab.com, of every type and no symbol, "+
			"then schwabtx import -all-types FILE; or schwabtx transactions -json -n 100000 -lookback N > FILE.json, then schwabtx import FILE.json, "+
			"N enough days back that the file holds a row of the account from before %s, the first day that a path to the missing days crosses, "+
			"or from before the first of the days that no carrier covers when that is later: "+
			"such a file covers only the days strictly between its oldest row's day and its newest's", s.crossedFrom(i))
	case "before_history":
		return fmt.Sprintf("export the account's History of the days before on schwab.com, of every type and no symbol, then schwabtx import -all-types FILE; "+
			"or, when the account held nothing before a day, as before it was opened, schwabtx edit A%d -start DATE, DATE that day, "+
			"which values every day before it at 0", i.AccountID)
	case "start_contradicted":
		return fmt.Sprintf("schwabtx edit A%d -start DATE, DATE no later than the first day that the rows and snapshots of the issue's text "+
			"show the account holding something; or schwabtx edit A%d -start auto, which withdraws your decision", i.AccountID, i.AccountID)
	case "end_not_empty":
		return fmt.Sprintf("the issues beside it, so that the day the account ended is exact or rebuilt and holds nothing at its end; "+
			"or schwabtx edit A%d -end DATE, DATE the day the account emptied, from which every day is worth 0; or schwabtx edit A%d -end auto, "+
			"which withdraws your decision", i.AccountID, i.AccountID)
	case "before_calendar":
		return "none: no session's closes price a day before 2000-01-03, the NYSE calendar's first session"
	case "unknown_row":
		return fmt.Sprintf(settles["unknown_row"], ref)
	case "disagrees":
		// A stretch from the account's zero anchor does not agree when your
		// start is too late, as when it held something the day before.
		if len(i.Refs) > 0 && i.Refs[0] == fmt.Sprintf("A%d:start", i.AccountID) {
			return s.settle(i.AccountID, i.Refs) + fmt.Sprintf("; or schwabtx edit A%d -start auto, which withdraws your decision, "+
				"when the account held something before the day it names", i.AccountID)
		}
		return s.settle(i.AccountID, i.Refs)
	case "unpriced", "fund_unverified":
		return "none for the days past; a snapshot of each day from now on prices it by its mark: schwabtx snapshot, then schwabtx import"
	case "zero_mark":
		return fmt.Sprintf("schwabtx edit K:… -worthless DATE, of a key of %s, when it was worth nothing from DATE, as a delisted security "+
			"that Schwab values at 0 may be: DATE on or before %s, the issue's first day; else none: the store holds no other price of it on those days",
			id, i.Runs[0][0])
	case "worthless_contradicted":
		return fmt.Sprintf("schwabtx edit K:… -worthless DATE, of each key of %s whose decision the issue's text names, DATE after the last day "+
			"on which the snapshots and rows that it names value or move it at other than 0; or schwabtx edit K:… -worthless auto, of each of them, "+
			"which withdraws your decision", id)
	case "future":
		return "none: the series does not value a future, or an option on one"
	case "no_price_read":
		return fmt.Sprintf("schwabtx prices -symbols %s -from %s", id, i.Runs[0][0])
	case "no_candle":
		return fmt.Sprintf("schwabtx prices -symbols %s -from %s, which reads the sessions of its days again; none for a halt", id, i.Runs[0][0])
	case "share_event":
		return fmt.Sprintf("schwabtx edit %s -category transfer_in, or -category transfer_out, when the row is a transfer of shares; "+
			"else none yet: a decision of the event's basis, which a later version of the series' rules adds, or open question S6, "+
			"whether Schwab adjusts its daily closes for a stock dividend", ref)
	case "spin_off_parent":
		return fmt.Sprintf("none yet: open question S6, whether Schwab adjusts the daily closes of a spin-off's parent, as %s may be, "+
			"for the spin-off, which MMM's daily bars around its spin-off of 2024-04-01 would show", id)
	case "spin_off_window":
		return "none yet: the spin-off's ex-date, which no row of the store gives (open question S6)"
	case "quantity_basis_unknown":
		return fmt.Sprintf("none yet: a decision of the quantity of %s, which a later version of the series' rules adds; "+
			"schwabtx status -review names the export that gives it another", ref)
	case "id_conflict":
		return fmt.Sprintf("schwabtx edit K:… -same K:…, of two keys of %s that are one security; if they are two, none yet: "+
			"the series joins securities by their ids (open question U3)", id)
	case "waiting_row":
		return fmt.Sprintf("schwabtx edit %s -link T… with the API row that is it, or -link none to count it from the file; "+
			"schwabtx status -review lists it", ref)
	case "linked_api_uncounted":
		return fmt.Sprintf("schwabtx edit %s -link none, which counts it from the file; or schwabtx edit T… -count yes, "+
			"of the API row that it is linked to, if that stands", ref)
	case "doubtful_row":
		// -all lists the flags for information too, not_in_files among them.
		return fmt.Sprintf("schwabtx status -review -all, then the edit of %s that the issue's text names", ref)
	case "pending_row":
		return fmt.Sprintf(settles["pending"]+"; else a stretch over it whose snapshots agree, as, when it is posted after the account's last snapshot, "+
			"one to a snapshot taken after it: schwabtx snapshot, then schwabtx import", ref)
	case "sweep_unpaired":
		return fmt.Sprintf(settles["unpaired_sweep"]+"; else none yet: open question S7, where a swept balance sits in a snapshot", ref)
	case "money_market_cash":
		return "none yet: open question S8, whether a MONEY_MARKET row moves a money market fund's shares"
	case "option_end_sign":
		return "export the account's History of the days of the option's opening trade on schwab.com, of every type and no symbol, then " +
			"schwabtx import -all-types FILE, whose opening row settles its sign; else none yet: open question S3, the sign that History writes of an option's end"
	case "tda_trade":
		// tda_history is a flag for information, which -all lists.
		return fmt.Sprintf("schwabtx status -review -all, which lists %s; none yet for the shares that it traded, which no row of the store moves "+
			"(open question S12)", ref)
	case "symbol_unsure":
		return "schwabtx edit K:… -same K:…, if one security changed its ticker; else schwabtx edit K:… -differ K:…, as schwabtx status -review names the keys"
	case "posting_assumed":
		row := ""
		if len(i.Refs) > 1 {
			row = i.Refs[1]
		}
		return fmt.Sprintf("none: the store does not know when %s was posted, and only a stretch from %s whose snapshots agree, to a snapshot "+
			"whose own rows are placed with certainty, shows it", row, ref)
	case "negative_holding":
		return "export the account's History on schwab.com, of every type and no symbol, then schwabtx import -all-types FILE, for a row that the " +
			"store lacks; schwabtx edit K:… -same K:…, for a key of the same security that a row moves; or, of the event that the issue's text names, " +
			"none yet: an option's end, or a change of identity, which a later version of the series' rules chains"
	case "option_without_end":
		return "export the account's History of the days of the option's end on schwab.com, of every type and no symbol, then " +
			"schwabtx import -all-types FILE, which holds its Expired, Assigned or Exercised row; else none yet: open question S10, " +
			"whether every option's end has a row"
	case "assignment_unaligned":
		return "none yet: aligning an assignment's or an exercise's trade with its option's end waits for a later version of the series' rules (open question S4)"
	case "sweep_split":
		return "none yet: open question S7, where a swept balance sits in a snapshot"
	case "split_ratio_unknown":
		return "none yet: a decision of the split's ratio, which a later version of the series' rules adds; " +
			"or, when the rows around the credit lack one, export the account's History of those days on schwab.com, of every type and no symbol, then schwabtx import -all-types FILE"
	case "split_not_in_prices":
		return fmt.Sprintf("schwabtx prices -symbols %s, run after the fifth session after the split's credit has closed, when the issue's text names it; "+
			"none yet when it says that no later read of its prices can show whether the basis read holds the credit's split: "+
			"a decision of the split, which a later version of the series' rules adds", id)
	case "split_without_row":
		return "export the account's History of the days around the split on schwab.com, of every type and no symbol, then " +
			"schwabtx import -all-types FILE, which holds the row that credits the account's shares; none yet when the account held none of it " +
			"across the split, as when it sold it before, or when the store could not read the day of the row that tells of the split, " +
			"as the issue's text says"
	case "adjustment_unknown":
		return "none yet: open question Q8, whether Schwab adjusts its daily closes for anything but a split; a split's ratio strictly between " +
			"0.8 and 1.25 is taken for a split once a row of the store credits it, as an imported History export's Stock Split row does"
	case "basis_mismatch", "price_check_failed":
		return "export the account's History on schwab.com, of every type and no symbol, then schwabtx import -all-types FILE, for a split " +
			"that the store holds no row of; or schwabtx edit K:… -differ K:…, for a ticker that two companies used"
	}
	return "none yet"
}

// crossedFrom returns the first day that a path to a day of the issue i may
// cross: of its first day, the market date of the latest admitted anchor
// of its account whose market date is on or before it, from which the path
// forward, or the anchor's holdings, cross the days to it and after; or,
// when there is none, the day after it, from which the path back crosses
// the days to the next anchor. The path to a later day of i crosses no
// earlier day: its anchor is no earlier, and the path back from the next
// crosses the days after it.
func (s *Series) crossedFrom(i *Issue) nytime.Date {
	first := i.Runs[0][0]
	from := mustAddDays(first, 1)
	for _, as := range s.Accounts {
		if as.AccountID != i.AccountID {
			continue
		}
		var latest nytime.Date
		for _, x := range as.Anchors {
			if x.Admitted && x.MarketDate <= first {
				latest = max(latest, x.MarketDate)
			}
		}
		if latest != "" {
			from = latest
		}
	}
	return from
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
