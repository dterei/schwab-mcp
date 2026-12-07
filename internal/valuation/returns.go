package valuation

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nytime"
	"github.com/dterei/schwab-mcp/internal/returns"
)

// A ReturnsInput is what internal/returns takes of an account, or of the
// set, over a period (D32): its values and its flows, in dollars, what
// flowed in and out and the gain, in cents, and why a return over it would
// be refused, when one would.
type ReturnsInput struct {
	// AccountID is the account's id, 0 for the set's total. From and To
	// are the period's first and last days: its return is over (From, To],
	// as internal/returns takes it, from the value at the end of From,
	// which holds that day's flows.
	AccountID int64
	From, To  nytime.Date
	// Start and End are the series' days From and To, of the account or of
	// the total; each missing, with no reason, when the series does not
	// hold it.
	Start, End Day
	// Values are the exact and rebuilt days of [From, To], in dollars.
	Values []returns.Value
	// Flows are the flows of (From, To] whose value is known, in dollars,
	// positive in: an account's every flow, those internal to the set among
	// them, or the set's, but those, whose two sides cancel in its total.
	// Shares moved in or out are valued at the series' own price of their
	// day, as its holdings are, with the cash that moved with them, and not
	// at the row's price, so that a return counts no difference of the two
	// as gain or loss (flow_valued).
	Flows []returns.Flow
	// InCents and OutCents are what Flows moved in and out, in cents, out
	// as a sum above 0; Unknown counts the flows of (From, To] whose value
	// is not known, each refused flow_unvalued. FlowsKnown says that
	// InCents and OutCents are what every flow of the period moved: false
	// whenever a refusal other than period_end_missing says that a flow
	// may be missing from them, or not counted at its value: when no
	// carrier covers some of the period's days, so that their flows are
	// not known (flows_unknown); when the values either side of a stretch
	// that does not agree differ by what its rows do not explain, such as
	// a deposit that the store holds out (values_unexplained); when a row
	// may be a flow that the flows do not count (flows_unclassified); when
	// Unknown is above 0; or when a sum does not fit in cents, which
	// leaves both at 0 (flow_unvalued).
	InCents, OutCents int64
	Unknown           int
	FlowsKnown        bool
	// GainCents is End's value less Start's, less what flowed in net of
	// what flowed out, in cents; nil whenever a return would be refused.
	GainCents *int64
	// Refused say why a return over the period would be refused, none when
	// it would not: each end that has no value (period_end_missing); the
	// days whose flows are not known (flows_unknown); the stretches that do
	// not agree that the period crosses or enters, whose difference the
	// values may hold and the flows do not (values_unexplained); the rows
	// that the values count and the flows may not (flows_unclassified); and
	// each flow whose value is not known (flow_unvalued). They come in that
	// order, an account's after another's in the series' order, and a
	// stretch's after the one before it.
	Refused []Refusal
	// Notes say what a return over it rests on, and do not refuse it: the
	// flows of shares valued at the series' prices (flow_valued); the days
	// whose flows only transactions -json files give
	// (history_not_established); and the flows that Store.Flows warns of,
	// of a sign their category does not have (unexpected_sign) or journals
	// without their other side (unpaired_journal).
	Notes []Reason
}

// A Refusal is why a return over a period would be refused, and what
// settles it.
type Refusal struct {
	// Code is the cause: period_end_missing, flows_unknown,
	// values_unexplained, flows_unclassified or flow_unvalued.
	Code string
	// IDs are the instruments it is about, and Refs the rows, the anchors
	// of a stretch, or the accounts, A and their ids.
	IDs, Refs []string
	// Text says it in a sentence, of identifiers and masked text only, in
	// words that do not grow with the period; Fix is the command that
	// settles it, or "none:" or "none yet:" and why.
	Text, Fix string
}

// A flowValue is the value of a flow that moved shares, at the series'
// prices of its day: of each instrument it moved, its quantity, times B,
// at the price that a holding of it is priced at on the day, rounded once,
// with the cash that moved with them (D32, D35).
type flowValue struct {
	// cents is the value, nil when it is not known; why says why not.
	cents *int64
	why   []Reason
}

// flowValues returns the value of each of a's flows that moved shares, by
// ref, at the prices of its day as pr says (flowValue); places are a's
// places of the series' days, in order, and ends those of its eve and of
// the day that your decision says it ended on, nil when the series holds
// no end.
func (a *account) flowValues(flows []history.CashFlow, places, ends []place, pr *prices) map[string]flowValue {
	var out map[string]flowValue
	for _, f := range flows {
		if len(f.Shares) == 0 {
			continue
		}
		if out == nil {
			out = map[string]flowValue{}
		}
		out[f.Ref] = a.flowValue(f, places, ends, pr)
	}
	return out
}

// flowValue returns the value of f, a flow of a that moved shares, at the
// prices of its day as pr says: each instrument's quantity times B, at the
// day's price of a holding of it in a, with the holdings of the day's
// place, of places, or, on the day that your decision says a ended, of
// ends, as the paths give it, whose rows emptied the account. A flow whose
// cash, or the quantity or instrument of one of its shares, is not known,
// or of an instrument that the day prices no holding of, has no value, nor
// has one whose value does not fit in cents.
func (a *account) flowValue(f history.CashFlow, places, ends []place, pr *prices) flowValue {
	var v flowValue
	j, found := slices.BinarySearchFunc(places, f.Day, func(p place, d nytime.Date) int { return cmp.Compare(p.day, d) })
	if !found {
		v.why = append(v.why, Reason{Code: "unpriced", Text: "the series holds no price of its day"})
		return v
	}
	p := places[j]
	if p.decided == pathEnd && f.Day == a.End && ends != nil {
		p = ends[1]
	}
	var parts []int64
	if f.CashCents == nil {
		v.why = append(v.why, Reason{Code: "unknown_amount", Text: "the store could not read the cash it moved exactly"})
	} else {
		parts = append(parts, *f.CashCents)
	}
	for _, sh := range f.Shares {
		switch {
		case sh.Instrument == "":
			v.why = append(v.why, Reason{Code: "unpriced", Text: "nothing names what its shares are"})
			continue
		case sh.QuantityMicros == nil:
			v.why = append(v.why, Reason{
				Code: "unknown_quantity", IDs: []string{sh.Instrument},
				Text: "the store could not read its quantity of " + sh.Instrument + " exactly",
			})
			continue
		}
		o := pr.observe(a.ID, sh.Instrument, p.calendarDay, p.from)
		if o.price == nil {
			v.why = append(v.why, o.reasons...)
			continue
		}
		cents, ok := o.cents(*sh.QuantityMicros, o.basis)
		if !ok {
			v.why = append(v.why, Reason{
				Code: "unpriced", IDs: []string{sh.Instrument}, Text: "the value of its shares of " + sh.Instrument + " does not fit in cents",
			})
			continue
		}
		parts = append(parts, cents)
	}
	if len(v.why) > 0 {
		return v
	}
	if sum, ok := sumCents(parts); ok {
		v.cents = new(sum)
	} else {
		v.why = append(v.why, Reason{Code: "unpriced", Text: "its value, the cash and the shares', does not fit in cents"})
	}
	return v
}

// Returns returns what internal/returns takes of the account of the id, or
// of the set's total when it is 0, over the period from from to to, from
// on or before to (D32, as revision R1/F1 has it):
//
//   - the values of the exact and rebuilt days of [from, to], in dollars,
//     which a return bridges where days are missing;
//   - the flows of (from, to]: of an account, its every flow, those
//     internal to the set among them; of the set, those not internal to
//     it, whose two sides cancel in its total; a flow of shares valued at
//     the series' price of its day, as the day's holdings are, in place of
//     the row's, so that the return counts no difference of the two as gain
//     or loss (flow_valued);
//   - the gain, the end's value less the start's, less what flowed in net
//     of what flowed out, in cents.
//
// A return over the period is refused, and the gain is nil, when:
//
//   - from or to has no value (period_end_missing), naming the nearest
//     days of the series that have one, either side;
//   - a day of (from, to] is not covered for an account of the set, as
//     Day.Covered says, so that its flows are not known (flows_unknown);
//   - for an account of the set, the period crosses a stretch that does
//     not agree, crossable or not, its exact and rebuilt days coming from
//     anchors either side of it, or enters one, crossable, a day of (from,
//     to] being missing because it does not agree (disagrees): the values
//     either side of the stretch differ by what its rows do not explain, or
//     may, when a row of unknown amount or quantity or a day that no
//     carrier covers keeps a rebuild from crossing it, and the flows, the
//     rows', do not, so that a return across it would count the
//     difference, such as a deposit that the store holds out, as gain or
//     loss (values_unexplained), naming the stretch and the commands of its
//     candidates;
//   - a day of (from, to], or no day, holds, for an account of the set, a
//     row that Store.Flows warns of that the values count and the flows may
//     not: shares or cash that moved by a row booked other
//     (unclassified_shares, unclassified_cash), a History row that may be
//     an API row that counts too (late_api_row), or a row booked other
//     whose amount the store could not read (unknown_amount)
//     (flows_unclassified), naming the rows and the edit that classifies
//     each;
//   - the value of a flow is not known, or its amount (flow_unvalued).
//
// Its notes pass on the flows that Store.Flows warns of, of a sign their
// category does not have (unexpected_sign) or journals without their other
// side (unpaired_journal), but those internal to the set of the set's; and
// the days of (from, to] that api_file alone covers, whose flows only
// transactions -json files give, which the sync has not established whole
// (history_not_established).
func (s *Series) Returns(account int64, from, to nytime.Date) ReturnsInput {
	out := ReturnsInput{AccountID: account, From: from, To: to}
	label, days, flows, set := "the set's total", s.Total, s.TotalFlows, s.Accounts
	if account != 0 {
		label, days, flows, set = "A"+strconv.FormatInt(account, 10), nil, nil, nil
		if k := slices.IndexFunc(s.Accounts, func(as AccountSeries) bool { return as.AccountID == account }); k >= 0 {
			as := &s.Accounts[k]
			label, days, flows, set = as.Label, as.Days, as.Flows, s.Accounts[k:k+1]
		}
	}
	byID := map[int64]*AccountSeries{}
	for k := range s.Accounts {
		byID[s.Accounts[k].AccountID] = &s.Accounts[k]
	}
	out.Start, out.End = dayIn(days, from), dayIn(days, to)
	for _, d := range days {
		if from <= d.Day && d.Day <= to && d.Mark != Missing && d.Cents != nil {
			out.Values = append(out.Values, returns.Value{Day: d.Day, Amount: float64(*d.Cents) / 100})
		}
	}
	ends := []struct {
		d     Day
		which string
	}{{out.Start, "first"}, {out.End, "last"}}
	if from == to {
		ends = ends[:1]
		ends[0].which = "first and last"
	}
	for _, end := range ends {
		if end.d.Cents == nil {
			out.Refused = append(out.Refused, endMissing(label, days, end.d, end.which, from, to, len(set)))
		}
	}
	if from > to {
		out.Refused = append(out.Refused, Refusal{
			Code: "period_end_missing", Text: fmt.Sprintf("the period from %s to %s has no days: its first day is after its last", from, to),
			Fix: "a period whose first day is on or before its last: -from, -to",
		})
	}
	for _, as := range set {
		if r, ok := unknownFlows(as, from, to); ok {
			out.Refused = append(out.Refused, r)
		}
	}
	for _, as := range set {
		out.Refused = append(out.Refused, s.unexplained(as, from, to)...)
	}
	for _, as := range set {
		out.Refused = append(out.Refused, s.unclassified(as, from, to)...)
	}
	var valuedRefs, valuedIDs []string
	var inCents, outCents []int64
	for _, f := range flows {
		if f.Day <= from || f.Day > to {
			continue
		}
		cents, why := byID[f.AccountID].valueOf(f)
		if cents == nil {
			out.Unknown++
			out.Refused = append(out.Refused, s.unvalued(byID[f.AccountID], f, why))
			continue
		}
		out.Flows = append(out.Flows, returns.Flow{Day: f.Day, Amount: float64(*cents) / 100})
		if *cents > 0 {
			inCents = append(inCents, *cents)
		} else {
			outCents = append(outCents, -*cents)
		}
		if len(f.Shares) > 0 {
			valuedRefs = append(valuedRefs, f.Ref)
			for _, sh := range f.Shares {
				if !slices.Contains(valuedIDs, sh.Instrument) {
					valuedIDs = append(valuedIDs, sh.Instrument)
				}
			}
		}
	}
	inSum, inFits := sumCents(inCents)
	outSum, outFits := sumCents(outCents)
	if inFits && outFits {
		out.InCents, out.OutCents = inSum, outSum
	} else {
		out.Refused = append(out.Refused, Refusal{
			Code: "flow_unvalued",
			Text: label + ": the sum of the period's flows in, or of those out, does not fit in cents",
			Fix:  "none: a shorter period: -from, -to",
		})
	}
	if len(valuedRefs) > 0 {
		slices.Sort(valuedIDs)
		text := "moved shares in or out, valued at the series' prices of their days, as the holdings are, and not at the rows' own prices"
		if len(valuedRefs) == 1 {
			text = "moved shares in or out, valued at the series' prices of its day, as the holdings are, and not at the row's own prices"
		}
		out.Notes = append(out.Notes, Reason{
			Code: "flow_valued", IDs: valuedIDs, Refs: valuedRefs,
			Text: fmt.Sprintf("%s %s, so that the return counts no difference of the two as gain or loss", refsText(valuedRefs, "flows"), text),
		})
	}
	for _, as := range set {
		if w := as.weak.within(nextDay(from), to); len(w.runs) > 0 {
			out.Notes = append(out.Notes, Reason{
				Code: "history_not_established", Refs: []string{"A" + strconv.FormatInt(as.AccountID, 10)},
				Text: fmt.Sprintf("%s: the flows of %s are those that only schwabtx transactions -json files give, which the sync "+
					"has not established whole", as.Label, runsText(w.runs)),
			})
		}
	}
	out.Notes = append(out.Notes, passedOn(set, s.FlowWarnings, from, to, account == 0)...)
	out.FlowsKnown = !slices.ContainsFunc(out.Refused, func(r Refusal) bool { return r.Code != "period_end_missing" })
	if len(out.Refused) == 0 {
		if gain, ok := netCents([]int64{*out.End.Cents, out.OutCents}, []int64{*out.Start.Cents, out.InCents}); ok {
			out.GainCents = new(gain)
		}
	}
	return out
}

// dayIn returns the day d of days, missing with no reason when days does
// not hold it.
func dayIn(days []Day, d nytime.Date) Day {
	if j, ok := slices.BinarySearchFunc(days, d, func(x Day, d nytime.Date) int { return cmp.Compare(x.Day, d) }); ok {
		return days[j]
	}
	return Day{Day: d, Mark: Missing}
}

// nextDay returns the day after d, d itself when it is no date, as "" is
// not.
func nextDay(d nytime.Date) nytime.Date {
	if next, ok := addDays(d, 1); ok {
		return next
	}
	return d
}

// runsText writes runs of days as covered.String does, each when they are
// three or fewer, else how many and the first and the last day.
func runsText(runs []dayRun) string {
	if len(runs) <= 3 {
		return covered{runs: runs}.String()
	}
	return fmt.Sprintf("%d runs of days from %s to %s", len(runs), runs[0].From, runs[len(runs)-1].To)
}

// endMissing returns the refusal period_end_missing of d, the first or
// last day, or both (which), of the period from from to to, that has no
// value in days, an account's whose label is label or the total's of a set
// of set accounts: the nearest days of days either side of it that have
// one; and, of the total, the accounts that have none on the day, or that
// the set holds none.
func endMissing(label string, days []Day, d Day, which string, from, to nytime.Date, set int) Refusal {
	r := Refusal{Code: "period_end_missing"}
	var before, next nytime.Date
	for _, x := range days {
		switch {
		case x.Cents == nil:
		case x.Day < d.Day:
			before = x.Day
		case x.Day > d.Day && next == "":
			next = x.Day
		}
	}
	var near string
	switch {
	case before != "" && next != "":
		near = fmt.Sprintf("the nearest days of the series that have one are %s, before it, and %s, after it", before, next)
	case before != "":
		near = fmt.Sprintf("the nearest day of the series that has one is %s, before it; none after it has one", before)
	case next != "":
		near = fmt.Sprintf("the nearest day of the series that has one is %s, after it; none before it has one", next)
	default:
		near = "no day of the series has one"
	}
	switch {
	case len(days) == 0 || d.Day < days[0].Day || d.Day > days[len(days)-1].Day:
		r.Text = fmt.Sprintf("%s has no value on %s, the period's %s day, which the series does not hold: %s", label, d.Day, which, near)
	default:
		r.Text = fmt.Sprintf("%s has no value on %s, the period's %s day: %s", label, d.Day, which, near)
	}
	// fewer says that an account of the set has a value on the day, which
	// a total of fewer accounts may have too.
	fewer := false
	for _, x := range d.Reasons {
		switch x.Code {
		case "no_account":
			r.Text += "; " + x.Text
			r.Fix = "schwabtx import FILE, which adds the accounts of a snapshot or an export"
			return r
		case "account_missing":
			r.Refs = append(r.Refs, x.Refs...)
			r.Text += "; " + x.Text
			fewer = len(x.Refs) < set
		}
	}
	// A run over the day alone lists what keeps it missing, whatever days
	// and accounts the run that refused the period took.
	r.Fix = fmt.Sprintf("what schwabtx values -from %s -to %s -gaps names, which fills the day", d.Day, d.Day)
	// Moving the first day later, or the last earlier, keeps the period
	// within the days asked for, when a day of it has a value; else the
	// nearest day that has one the other way widens it. A period of one day
	// has no other day to move to, and no day is suggested that would put
	// the first after the last.
	flag, toward, away := "-from", next, before
	if which == "last" {
		flag, toward, away = "-to", before, next
	}
	keeps := func(day nytime.Date) bool {
		return day != "" && (which == "first" && day <= to || which == "last" && day >= from)
	}
	for _, day := range []nytime.Date{toward, away} {
		if keeps(day) {
			r.Fix += fmt.Sprintf("; or a period whose %s day has a value, such as %s %s", which, flag, day)
			break
		}
	}
	if fewer {
		r.Fix += "; or fewer accounts, those that have a value on the day: -account"
	}
	return r
}

// unknownFlows returns the refusal flows_unknown of as over (from, to],
// and whether it has one: the runs of its days that are not covered, whose
// flows are not known.
func unknownFlows(as AccountSeries, from, to nytime.Date) (Refusal, bool) {
	var runs []dayRun
	for _, d := range as.Days {
		if d.Day <= from || d.Day > to || d.Covered {
			continue
		}
		if n := len(runs); n > 0 && mustAddDays(runs[n-1].To, 1) == d.Day {
			runs[n-1].To = d.Day
		} else {
			runs = append(runs, dayRun{d.Day, d.Day})
		}
	}
	if len(runs) == 0 {
		return Refusal{}, false
	}
	return Refusal{
		Code: "flows_unknown", Refs: []string{"A" + strconv.FormatInt(as.AccountID, 10)},
		Text: fmt.Sprintf("%s: no carrier covers %s of the period, so the flows of those days are not known", as.Label, runsText(runs)),
		Fix: fmt.Sprintf("export the account's History of those days on schwab.com, of every type and no symbol, then schwabtx import -all-types FILE; "+
			"or schwabtx transactions -json -n 100000 -lookback N > FILE.json, then schwabtx import FILE.json, N enough days back that the file "+
			"holds a row of the account from before %s: such a file covers only the days strictly between its oldest row's day and its newest's; "+
			"or schwabtx edit F… -completeness complete, of a History file of those days whose completeness nothing established, "+
			"if it holds every type and symbol", runs[0].From),
	}, true
}

// unexplained returns the refusals values_unexplained of as over the
// period from from to to: one of each of its stretches that does not
// agree, crossable or not, that the period crosses or enters, in order.
// The period crosses one when its exact and rebuilt days come from anchors
// either side of it, its first or an earlier one and its second or a later
// one, as Day.Anchor names them; it enters one, crossable, when a day of it
// after its first is missing because the stretch does not agree
// (disagrees), as the days' reasons say. The values either side of the
// stretch differ by what its rows do not explain, or, when a row of unknown
// amount or quantity, or a day that no carrier covers, keeps a rebuild from
// crossing it, may, and the flows of the period, which are the rows', do
// not hold it, so that a return across the stretch would count it as gain
// or loss, as it would a deposit that the store holds out.
func (s *Series) unexplained(as AccountSeries, from, to nytime.Date) []Refusal {
	var stretches []Stretch
	for _, st := range s.Stretches {
		if st.AccountID == as.AccountID {
			stretches = append(stretches, st)
		}
	}
	// chain is the index of each of as's admitted anchors in order, which
	// its stretches join one to the next, stretch k from anchor k.
	chain := map[string]int{}
	for k, st := range stretches {
		chain[st.From], chain[st.To] = k, k+1
	}
	refused := make([]bool, len(stretches))
	first, last := len(stretches), 0
	for _, d := range as.Days {
		if d.Day < from || d.Day > to {
			continue
		}
		if k, ok := chain[d.Anchor]; ok && d.Mark != Missing && d.Cents != nil {
			first, last = min(first, k), max(last, k)
		}
		for _, x := range d.Reasons {
			if d.Day > from && x.Code == "disagrees" {
				if k, ok := chain[x.Refs[0]]; ok && k < len(stretches) {
					refused[k] = true
				}
			}
		}
	}
	for k := first; k < last; k++ {
		refused[k] = refused[k] || !stretches[k].Agrees
	}
	var out []Refusal
	for k, st := range stretches {
		if !refused[k] {
			continue
		}
		ids, delta := deltaText(st)
		var unknown []string
		for _, c := range st.Candidates {
			if c.Why == "unknown_row" {
				unknown = append(unknown, c.Ref)
			}
		}
		var text string
		switch {
		case st.Crossable:
			text = disagreeing(st).Text + "; the values of the period hold it and its flows do not, so that a return across the stretch " +
				"would count it as gain or loss"
		case len(unknown) == 0:
			text = fmt.Sprintf("%s to %s does not agree, and a day of it that no carrier covers keeps a rebuild from crossing it: "+
				"the rows posted between them leave %s unexplained", st.From, st.To, delta)
		case delta == "":
			text = fmt.Sprintf("%s to %s does not agree, and a row of unknown amount or quantity keeps a rebuild from crossing it: "+
				"the rows posted between them leave nothing unexplained but what the store could not read of %s", st.From, st.To, refsText(unknown, "rows"))
		default:
			text = fmt.Sprintf("%s to %s does not agree, and a row of unknown amount or quantity keeps a rebuild from crossing it: "+
				"the rows posted between them leave %s unexplained, what the store could not read of %s taken as none",
				st.From, st.To, delta, refsText(unknown, "rows"))
		}
		if !st.Crossable {
			text += "; the values of the period come from either side of it, and its flows, which are the rows', may not hold " +
				"what they differ by, so that a return across the stretch may count it as gain or loss"
		}
		refs := []string{st.From, st.To}
		out = append(out, Refusal{
			Code: "values_unexplained", IDs: ids, Refs: refs, Text: as.Label + ": " + text,
			Fix: s.fix(&Issue{AccountID: as.AccountID, Code: "disagrees", IDs: ids, Refs: refs}),
		})
	}
	return out
}

// unclassifiedCodes are the warnings of Store.Flows of rows that the
// values count and the flows may not, in the order that a refusal names
// them, each with what its text says of one row and of several, and the
// edit that settles each, its ref in place of the %s.
var unclassifiedCodes = []struct{ code, one, many, fix string }{
	{
		"unclassified_shares",
		"moved shares in or out, booked other, which the values count and the flows do not, so that a transfer's value would be gain or loss",
		"moved shares in or out, booked other, which the values count and the flows do not, so that a transfer's value would be gain or loss",
		"schwabtx edit %s -category transfer_in or -category transfer_out, if it moved them in or out; else -category of what it is, such as buy, sell or dividend",
	},
	{
		"unclassified_cash",
		"moved cash that nothing classifies, booked other, which the values count and the flows do not, so that a deposit or a withdrawal would be gain or loss",
		"moved cash that nothing classifies, booked other, which the values count and the flows do not, so that a deposit or a withdrawal would be gain or loss",
		"schwabtx edit %s -category deposit or -category withdrawal, if it came in or went out; else -category of what it is, such as interest or fee",
	},
	{
		"late_api_row",
		"may be an API row that counts too, so that its money may count twice",
		"may be API rows that count too, so that their money may count twice",
		"schwabtx edit %s -link T… with the API row that is it, and -count auto if you gave -count yes; else -reject T…",
	},
	{
		"unknown_amount",
		"moved an amount that the store could not read exactly, booked other, which may have come in or gone out",
		"moved amounts that the store could not read exactly, booked other, which may have come in or gone out",
		settles["unknown_row"],
	},
}

// unclassified returns the refusals flows_unclassified of as over (from,
// to], one of each code of unclassifiedCodes that the warnings of s name a
// row of as of: of a day of the period or of none. A row of unknown amount
// that is a flow is one whose value is not known (flow_unvalued) instead.
func (s *Series) unclassified(as AccountSeries, from, to nytime.Date) []Refusal {
	var out []Refusal
	for _, c := range unclassifiedCodes {
		var refs []string
		for _, w := range s.FlowWarnings {
			switch {
			case w.AccountID != as.AccountID || w.Code != c.code || w.Day != "" && (w.Day <= from || w.Day > to):
			case c.code == "unknown_amount" && slices.ContainsFunc(as.Flows, func(f history.CashFlow) bool { return f.Ref == w.Ref }):
			case !slices.Contains(refs, w.Ref):
				refs = append(refs, w.Ref)
			}
		}
		if len(refs) == 0 {
			continue
		}
		text, fix := c.one, fmt.Sprintf(c.fix, refs[0])
		if len(refs) > 1 {
			text, fix = c.many, fmt.Sprintf(c.fix, "REF")+", of each of them"
		}
		out = append(out, Refusal{
			Code: "flows_unclassified", Refs: refs,
			Text: fmt.Sprintf("%s: %s %s (%s)", as.Label, refsText(refs, "rows"), text, c.code),
			Fix:  fix,
		})
	}
	return out
}

// valueOf returns the value of f, a flow of as, in cents, and why it is
// not known when it is not: a flow of shares at the series' prices of its
// day (flowValue), and any other at its amount. A series that values no
// flow, as one written by hand, values no flow of shares.
func (as *AccountSeries) valueOf(f history.CashFlow) (*int64, []Reason) {
	if len(f.Shares) == 0 {
		if f.Cents == nil {
			return nil, []Reason{{Code: "unknown_amount", Text: "the store could not read its amount exactly"}}
		}
		return f.Cents, nil
	}
	if as != nil {
		if v, ok := as.valued[f.Ref]; ok {
			return v.cents, v.why
		}
	}
	return nil, []Reason{{Code: "unpriced", Text: "the series values no flow of shares"}}
}

// unvalued returns the refusal flow_unvalued of f, a flow of as, whose
// value is not known for the reasons why: what each says, and what
// settles each, as it would settle a day missing for it on the flow's day.
func (s *Series) unvalued(as *AccountSeries, f history.CashFlow, why []Reason) Refusal {
	r := Refusal{Code: "flow_unvalued", Refs: []string{f.Ref}}
	var texts, fixes []string
	for _, x := range why {
		for _, id := range x.IDs {
			if !slices.Contains(r.IDs, id) {
				r.IDs = append(r.IDs, id)
			}
		}
		if !slices.Contains(texts, x.Text) {
			texts = append(texts, x.Text)
		}
		var fix string
		switch x.Code {
		case "unknown_amount", "unknown_quantity":
			fix = fmt.Sprintf(settles["unknown_row"], f.Ref)
		default:
			fix = s.fix(&Issue{AccountID: f.AccountID, Code: x.Code, IDs: x.IDs, Refs: x.Refs, Runs: [][2]nytime.Date{{f.Day, f.Day}}})
		}
		if !slices.Contains(fixes, fix) {
			fixes = append(fixes, fix)
		}
	}
	label := f.Account
	if as != nil {
		label = as.Label
	}
	r.Text = fmt.Sprintf("%s: %s, a flow of %s, has no value: %s", label, f.Ref, f.Day, strings.Join(texts, "; "))
	r.Fix = strings.Join(fixes, "; and ")
	return r
}

// passedOn returns the notes of the warnings of Store.Flows that a return
// over (from, to] passes on, of the accounts of set: of each code, the
// rows of the period, or of no day, that it names; of the set's total
// (total), but those of flows internal to it, which it leaves out.
func passedOn(set []AccountSeries, warnings []history.FlowWarning, from, to nytime.Date, total bool) []Reason {
	of := map[int64]bool{}
	for _, as := range set {
		of[as.AccountID] = true
	}
	internal := map[string]bool{}
	if total {
		for _, as := range set {
			for _, f := range as.Flows {
				if f.Internal {
					internal[f.Ref] = true
				}
			}
		}
	}
	var out []Reason
	for _, c := range []struct{ code, one, many string }{
		{
			"unexpected_sign",
			"is a flow of a sign that its category does not have, as a deposit out, counted by its sign",
			"are flows of a sign that their category does not have, as a deposit out, counted by their sign",
		},
		{
			"unpaired_journal",
			"is a journal that you booked without its other side, counted by its sign",
			"are journals that you booked without their other side, counted by their sign",
		},
	} {
		var refs []string
		for _, w := range warnings {
			switch {
			case !of[w.AccountID] || w.Code != c.code || w.Day != "" && (w.Day <= from || w.Day > to) || internal[w.Ref]:
			case !slices.Contains(refs, w.Ref):
				refs = append(refs, w.Ref)
			}
		}
		switch len(refs) {
		case 0:
		case 1:
			out = append(out, Reason{Code: c.code, Refs: refs, Text: refs[0] + " " + c.one})
		default:
			out = append(out, Reason{Code: c.code, Refs: refs, Text: refsText(refs, "flows") + " " + c.many})
		}
	}
	return out
}

// warningsOf returns the warnings of report, the input's, of the days from
// from to to: of a row of one of them or of none, and of days that hold one
// of them; none when the input holds no flows.
func warningsOf(report *history.FlowReport, from, to nytime.Date) []history.FlowWarning {
	if report == nil {
		return nil
	}
	var out []history.FlowWarning
	for _, w := range report.Warnings {
		switch {
		case w.From != "" || w.To != "":
			if w.From <= to && w.To >= from {
				out = append(out, w)
			}
		case w.Day == "" || from <= w.Day && w.Day <= to:
			out = append(out, w)
		}
	}
	return out
}
