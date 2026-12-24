package valuation

import (
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// A Mark says how a day's value is known.
type Mark string

const (
	// Exact is a day that an admitted anchor stands for, whose holdings
	// are all priced by observations of the day.
	Exact Mark = "exact"
	// Rebuilt is a day whose holdings the rows rebuild from an anchor,
	// all priced, with nothing in doubt on the way.
	Rebuilt Mark = "rebuilt"
	// Missing is any other day: it has no value, only its reasons.
	Missing Mark = "missing"
)

// Options say which days to value, and as of when.
type Options struct {
	// From and To are the first and last days to value; "" for the first
	// day a path reaches, and for the last day that has ended at Now, which
	// To is never after.
	From, To nytime.Date
	// Now is the time of the valuation, which says which days have ended.
	Now time.Time
	// Holdings are the days whose holdings each Day keeps.
	Holdings []nytime.Date
	// done, once it is closed, stops the work: ComputeContext sets it to
	// its context's.
	done <-chan struct{}
	// grouping, when set, is called once every day is marked, as the
	// issues begin to be grouped, so that a test can end the work there.
	grouping func()
}

// stopped reports whether o's done has closed, so that the work stops.
func (o Options) stopped() bool {
	select {
	case <-o.done:
		return true
	default:
		return false
	}
}

// A Series is the value of each calendar day of a set of accounts, and of
// their total.
type Series struct {
	// Version is the version of the rules it was worked out by.
	Version int
	// From and To are its first and last days.
	From, To nytime.Date
	// Accounts are the set's accounts, by id: those of the input, which
	// the query that read it selected.
	Accounts []AccountSeries
	// Total is the set's total of each day, of AccountID 0 (D31): the sum
	// of its accounts' values, exact when every account is, rebuilt when
	// none is missing, and else missing, naming the accounts that are.
	Total []Day
	// TotalFlows are the total's flows of the series' days: the set's
	// external cash flows, as Store.Flows gives them, but those internal
	// to the set, whose two sides cancel in its total.
	TotalFlows []history.CashFlow
	// FlowWarnings are what Store.Flows warns of, of the series' days: of
	// a row of one of them or of none, and of days that hold one of them,
	// of every account of the set, which Returns reads.
	FlowWarnings []history.FlowWarning
	// Stretches are the stretches between each account's consecutive
	// admitted anchors, by account and then by time.
	Stretches []Stretch
	// Issues are the reasons of the accounts' missing days grouped by
	// cause, each with its runs of days and what fixes it, by account and
	// then by the days that give that cause alone, most first.
	Issues []Issue
	// Benchmark is the benchmark that the input names, whose closes a
	// return of the accounts is compared with; nil when it names none.
	Benchmark *Benchmark
}

// An AccountSeries is the value of each calendar day of one account.
type AccountSeries struct {
	AccountID int64
	// Label names the account as the exports and the flows do.
	Label string
	// Type is CASH or MARGIN, as its latest snapshot gives it; "" when
	// none does.
	Type string
	// Anchors are its snapshots, admitted or refused, by when they were
	// fetched.
	Anchors []Anchor
	// Splits are the splits of what it held, by instrument: each of its
	// credits of a split, and each split known from a change of the closes
	// or from another account's credit that it holds no credit of, of an
	// instrument that a counted row or an admitted anchor of it names.
	Splits []Split
	// Days are every calendar day from the series' From to its To.
	Days []Day
	// Flows are its external cash flows of the series' days, as
	// Store.Flows gives them, those internal to the set among them (D32).
	Flows []history.CashFlow
	// valued are, by ref, the values of its flows that moved shares at the
	// series' prices of their days, which Returns takes in place of the
	// rows' (flowValue); and weak are its days that api_file alone covers,
	// whose flows only transactions -json files give.
	valued map[string]flowValue
	weak   covered
}

// A Day is the value of an account, or of the total, at the end of a
// calendar day.
type Day struct {
	Day  nytime.Date
	Mark Mark
	// Cents is the value, nil when the day is missing.
	Cents *int64
	// KnownCents is, on a missing day whose cash is known, the cash and
	// every holding that is priced: shown, never used as a value.
	KnownCents *int64
	// CashCents is the cash at the end of the day, nil when not known.
	CashCents *int64
	// Anchor is the snapshot, S and its number, that the holdings come
	// from, and Path how: at (an anchor that stands for the day), back
	// (from a later anchor) or forward (from an earlier one). A day that
	// your decision of the account's start or end gives is exact and 0, of
	// the Path start, before the day it started, its Anchor the zero
	// anchor, A, the account's id and :start; or end, from the day it
	// ended, of no Anchor.
	Anchor, Path string
	// Holdings are what was held, on the days of Options.Holdings.
	Holdings []Holding
	// Reasons say why the day is missing, at least one; Notes say what an
	// exact or rebuilt day rests on, and never change its mark.
	Reasons, Notes []Reason
	// Schwab holds Schwab's own figures, on an account's day that is an
	// anchor's own, one whose last session is the market date of an
	// admitted anchor fetched outside a session: of the anchor that stands
	// for it, or, when none does, of the first such by fetch, which a
	// crossable stretch from it that does not agree, a row of unknown
	// amount, quantity or day, or a day that no carrier covers keeps from
	// standing for it. Nil on any other day, and on a day that your
	// decision of the account's start or end gives, whose value is no
	// anchor's.
	Schwab *Schwab
	// Covered says that the day's flows are known: a carrier covers it,
	// or your decision of the account's start or end, which says that no
	// row moved it, gives it; but the day that an end rests on, whose rows
	// emptied the account, which is covered as a carrier covers it.
	Covered bool
}

// A Holding is what was held of one instrument at the end of a day, and
// its value.
type Holding struct {
	// ID is the instrument's id, Symbol its symbol and Kind its kind, as
	// the input's instrument gives them.
	ID, Symbol, Kind string
	// Micros is the quantity as held, in millionths of a share or a
	// contract.
	Micros int64
	// Basis is B, by which a quantity as held is multiplied to be on the
	// basis of the price's read: the splits credited after the day and
	// applied in the read, and the share events after it whose closes
	// before them are on the basis after them, divided by the splits
	// credited on or before it and not applied; 1 of a mark, which is of the
	// quantity as held, of a unit, and of a holding not priced.
	Basis Ratio
	// Price is its price, nil when it is not priced, and Cents its value,
	// nil then too.
	Price *Price
	Cents *int64
	// SchwabCents is, on an anchor's own day, the market value of that
	// anchor's positions of it, when it holds any: Schwab's figure of the
	// holding, beside Day.Schwab.
	SchwabCents *int64
}

// A Ratio is a ratio of two whole numbers, Num/Den, each above 0: a
// split's, 2/1 for a 2-for-1 split, or a product of them.
type Ratio struct {
	Num, Den int64
}

// A Price is what a holding is priced at on a day.
type Price struct {
	// Source is close (the session's close, as a read of daily prices
	// served it), mark (an anchor's market value of the position, per
	// unit) or unit (1, a money market fund's, or 0, by your decision that
	// the security was worth nothing from a day on or before the day's).
	Source string
	// Session is the session it is of: the day's, or the last before it.
	Session nytime.Date
	// PerUnit is the price of a share; of a contract, its multiplier in
	// it, for a mark; 1 or 0 for a unit. A mark's is the nearest float to
	// its market value, each position's rounded to the cent, over its
	// quantity, which values the holding exactly.
	PerUnit float64
	// From is where it comes from: a read of prices, P and its number, or
	// a snapshot, S and its number: the anchor of a mark, or, of a unit of
	// 1, the first admitted anchor that holds the fund as a MUTUAL_FUND;
	// or, of a unit of 0, K and the key whose decision it is, the earliest
	// of the instrument's keys' decisions (schwabtx edit K:… -worthless
	// DATE).
	From string
}

// Schwab is Schwab's own figure of an anchor's own day, beside the day's
// value: the anchor's liquidation value, and, on an exact day, which the
// anchor stands for, the difference between them and what it is made of
// (§8.3 of the design): the closes against Schwab's marks, PriceCents, an
// instrument's part of it at a time, and what the rows that the posting
// rule moves to the day moved, WindowCents, each row named, which sum to
// it exactly.
type Schwab struct {
	// Snapshot is the anchor, S and its number, and FetchedAt when it was
	// fetched.
	Snapshot  string
	FetchedAt time.Time
	// LiquidationCents is its liquidation value at FetchedAt, at the
	// prices of then, an evening's for a snapshot taken after the close.
	LiquidationCents *int64
	// DiffCents is the day's value less LiquidationCents; nil when the day
	// is not exact, as when it is missing or the anchor does not stand for
	// it, or when it or one of its parts does not fit in cents, and then its
	// parts are 0 and none. Of it:
	//
	//   - PriceCents is the closes against Schwab's marks: what the anchor
	//     held, each instrument at the day's price as the day's holding of
	//     it is priced, rounded once, less Schwab's market value of it, to
	//     the cent, each instrument's part in Prices; and, when the anchor's
	//     cash is its cashBalance, by how much that cash is above its
	//     liquidation value less its positions' market values, within a cent
	//     a position (D14), CashCents. A holding priced by its mark adds 0
	//     to it, and so does an instrument that the anchor held and the day
	//     does not, when no observation of the day prices it: it is taken at
	//     its mark.
	//   - WindowCents is what the rows of WindowRefs changed: the day's
	//     holdings at its prices less the anchor's at the same prices, and
	//     the day's cash less the anchor's.
	DiffCents   *int64
	PriceCents  int64
	WindowCents int64
	// Prices are the parts of PriceCents of the instruments that the
	// anchor's positions name, one for each, by id, and CashCents its part
	// of the anchor's cash: its cash less its liquidation value less its
	// positions' market values, 0 when its cash is that. They sum to
	// PriceCents.
	Prices    []SchwabPrice
	CashCents int64
	// WindowRefs are the refs of the rows that WindowCents is of, the
	// counted rows that the posting rule moves to the day from the anchor,
	// in order: those posted after its fetch and booked on or before the
	// day, which the day holds and the anchor does not, as interest posted
	// that evening; and those posted at or before its fetch and booked after
	// the day, which the anchor holds and the day does not, as a dividend
	// posted on Monday morning before a fetch that stands for Friday.
	WindowRefs []string
	// NextInitialCents is the initial liquidation value of the account's
	// next snapshot, when it was fetched before the next session opened,
	// which probe Q3 would compare with the day's value; nil when there is
	// none, or Schwab sent none.
	NextInitialCents *int64
}

// A SchwabPrice is an instrument's part of Schwab.PriceCents: what the
// anchor held of it at the day's price, Cents, less Schwab's market value
// of it, SchwabCents.
type SchwabPrice struct {
	// ID is the instrument's id, and Micros what the anchor held of it, its
	// positions' long less short.
	ID     string
	Micros int64
	// Price is the day's observation of it, at which the day's holding of
	// it is priced; nil when none prices it, as of a stock that the rows
	// posted after the fetch sold and that no close prices, or the anchor's
	// quantity at it does not fit in cents, and it is then taken at its
	// market value; or when its positions net to 0, which are worth 0.
	// Basis is the day's B at Price, by which Micros is multiplied for it,
	// as the day's holding of it is (Holding.Basis); 1 when Price is nil.
	Price *Price
	Basis Ratio
	// Cents is what the anchor held of it, times Basis, at Price, rounded
	// once, and SchwabCents its positions' market values, each to the cent.
	Cents, SchwabCents int64
}

// An Anchor is a snapshot of an account, and whether its holdings and
// cash can anchor the account's (A1-A6); or the zero anchor of your
// decision that the account started on a day.
type Anchor struct {
	// Kind is what it is: snapshot, a snapshot of the store; or start, the
	// zero anchor of your decision that the account started on a day
	// (schwabtx edit A… -start DATE), fetched, as it were, an instant
	// before 00:00 New York on that day, holding nothing, no cash and no
	// instrument. A zero anchor stands for no day, so that no day has a
	// Schwab figure of it; the paths run forward from it as from any
	// anchor, and the stretch from it to the next anchor is one like any
	// other, whose days before the day are in doubt too when it does not
	// agree (disagrees). Something before the day that holds or moved
	// something refuses it (start_contradicted).
	Kind string
	// Snapshot is its ref, S and its number, or, of a zero anchor, A, the
	// account's id and :start; and FetchedAt when it was fetched.
	Snapshot  string
	FetchedAt time.Time
	// MarketDate is the session whose holdings it holds: the last session
	// closed when it was fetched, or, InSession, the session under way
	// then. One taken in session anchors holdings and stands for no day.
	MarketDate nytime.Date
	InSession  bool
	// Admitted says that it anchors the account; Refused says why not, at
	// least one reason when it does not.
	Admitted bool
	Refused  []Reason
	// CashCents is its cash, when admitted, and CashFrom where it comes
	// from: cash_balance (Schwab's cashBalance) or liquidation (its
	// liquidation value less its positions' market values); "" of a zero
	// anchor, whose cash your decision says is 0.
	CashCents int64
	CashFrom  string
	// PrevSessionAgrees says, of an admitted snapshot, whether the
	// quantities of the session before its market date that Schwab sent in
	// its positions, previousSessionLongQuantity less
	// previousSessionShortQuantity, are what the rows rebuild back from it
	// at the end of that session's day, of each instrument that they name,
	// within 50 millionths for each History row of it on that path: the
	// data of open question S13, which nothing reads. It is nil when they
	// are not compared: of a zero anchor or a snapshot refused, one with no
	// position or with a position that carries neither quantity, when
	// something breaks the path back to that day, as a day that no carrier
	// covers or a row of unknown amount, quantity or day does, or when a
	// crossable stretch that does not agree lies on that path or holds that
	// day in doubt.
	PrevSessionAgrees *bool
	// Notes say what its cash and holdings rest on: its cash from its
	// liquidation value (cash_from_liquidation), the rows that its fetch
	// fell inside the posting window of, placed by assumption
	// (posting_assumed), or, of a zero anchor, your decision
	// (account_start); and, when PrevSessionAgrees is false, the
	// instruments whose quantities of the session before differ, with both
	// (prev_session_differs).
	Notes []Reason
}

// A Split is a split of an instrument: from Ex on, each share of before is
// Ratio shares.
type Split struct {
	// ID is the instrument's id.
	ID string
	// Ex is the first session on the new basis, "" when not known, as when
	// the older of two reads that show it served no session on or after it,
	// or the newer none after the last day that changed; and Credit the day
	// of the row that credited the account's shares, "" for none.
	Ex, Credit nytime.Date
	// Ratio is its ratio, {0, 0} when not known (split_ratio_unknown).
	Ratio Ratio
	// From is how it is known: revision (two reads of prices whose closes
	// differ by its ratio), credit (its credit row, the account's or, when
	// Credit is "", another account's) or decision (yours).
	From string
	// Refs are the credit row and the reads that show it.
	Refs []string
	// Applied says that the basis read of the instrument's prices holds it,
	// as far as the series knows: false too when nothing shows whether it
	// does, or when a change of the closes about it other than the split of
	// them that shows it, if one does, leaves that in doubt, whether from
	// earlier reads than that split's or later ones; of a credit, that may
	// be a split of the closes whose ratio does not take what the account
	// held before the credit to what it held after (split_not_in_prices).
	Applied bool
}

// A Stretch is the days between two consecutive admitted anchors of an
// account, and what the rows do not explain of the difference between
// them.
type Stretch struct {
	AccountID int64
	// From and To are the two anchors, S and their numbers.
	From, To string
	// Crossable says that a rebuild can cross it: every day from the first
	// anchor's market date to the second's is covered, and, when the second
	// was fetched on a later session's day from 04:00, before that session
	// opened, to that day; no counted row of unknown amount or quantity was
	// posted between them, after the first's fetch and at or before the
	// second's, or, between the zero anchor of your decision that the
	// account started on a day and a snapshot, booked from that day and
	// held by the snapshot; and the account has no counted row of unknown
	// day, which may have been posted between any two of its anchors.
	Crossable bool
	// Agrees says that what the rows do not explain is within the
	// tolerance: 0 cents, but a cent a position of each anchor whose cash
	// is its liquidation value less its positions' market values, and 0
	// millionths of each instrument, but 50 for each History row of it
	// posted between them.
	Agrees bool
	// CashCents and Micros are what the rows do not explain, Δ: the
	// second anchor's opening holdings less the first's, of cash and of
	// each instrument whose difference is not 0, by id.
	CashCents int64
	Micros    map[string]int64
	// Candidates are, when it does not agree, the rows that may explain
	// it.
	Candidates []Candidate
}

// A Candidate is a row that may explain a stretch that does not agree.
type Candidate struct {
	// Ref is the row's ref; Why is why it may: how it does not count
	// (held_out, uncertain, gone, invalid, linked, user), the flag that
	// questions it, pending, posting_assumed or unknown_row; Settle is
	// the command that settles it, or why there is none.
	Ref, Why, Settle string
	// Explains says that it would leave nothing unexplained, alone or with
	// one other candidate, were each otherwise than the stretch takes it:
	// an uncounted row counted and posted between the anchors, which takes
	// its cash and quantities from what the rows do not explain; a counted
	// row that a flag or PENDING questions not counted, which adds them to
	// it; and a row that an anchor places by assumption posted on that
	// anchor's other side, which does either. It does not say that Settle
	// would settle the stretch. Counted, an uncounted row that the posting
	// rule places outside the anchors, its posting window holding the fetch
	// of one of them, is placed outside them still, as its Settle says,
	// which leaves what the rows do not explain as it was; and Settle has a
	// row flagged reversal_signs, unpaired_reversal or unpaired_sweep
	// reviewed or paired, which may leave it counted.
	Explains bool
}

// A Reason says why a day is missing or an anchor refused, or notes what
// a day or an anchor rests on.
type Reason struct {
	// Code is what it is, such as no_liquidation_value or one_sided.
	Code string
	// IDs are the instruments it is about, and Refs the rows, snapshots
	// and reads.
	IDs, Refs []string
	// Text says it in a sentence, of identifiers and masked text only.
	Text string
}

// An Issue is one cause of missing days of an account, with the days it
// makes missing and what fixes it. The cause is a reason's code and what
// its fix acts on (§8.2 step 12 of the design): of an instrument's price
// (zero_mark, worthless_contradicted, no_candle, no_price_read, unpriced,
// fund_unverified, future, id_conflict), the instrument, whichever
// anchors, reads or sessions its days' reasons name, so that Schwab's
// marks of 0 of one instrument at each anchor are one issue, as are the
// sessions of a halt; of a run of days that no carrier covers (not_whole,
// before_history), the run that the reason's text names, so that two runs
// are two issues; and of any other, the reason's IDs and Refs, such as the
// row of unknown_row or of a doubt, the anchor and the row of
// posting_assumed, the instrument of negative_holding, the anchors of
// disagrees, the snapshots of no_anchor, or none, of before_calendar.
type Issue struct {
	AccountID int64
	Code      string
	// IDs are the instruments of its cause, and Refs the rows, snapshots
	// and reads that its days' reasons name, each once, in order of day.
	IDs, Refs []string
	// Runs are the runs of days it makes missing, first and last day of
	// each, in order, apart and not adjacent, a weekend's days among them;
	// and Days how many days they hold.
	Runs [][2]nytime.Date
	Days int
	// Recovers counts the days whose only reason found is this issue's
	// cause. It is not what fixing it would recover. A day that no path
	// reaches is never priced, so that fixing what keeps a path from it,
	// such as not_whole, unknown_row, before_history, disagrees or
	// no_anchor, may bring other reasons of the day to light; and a day
	// missing for two causes counts for neither, though fixing one may
	// recover it, as of two breaks of its two paths, or fixing both may be
	// needed.
	Recovers int
	// Text says what it is, in words that do not grow with its days: the
	// text of its days' reasons when they say one; else a clause of each
	// kind of reason among them, as of an instrument unpriced between its
	// anchors' days and on them, in a list. A clause of the reasons that
	// each name an anchor or a session of their own, marks of 0, marks whose
	// sign is not the quantity's, or sessions without a candle, says their
	// cause once, naming the anchors or the reads of Refs: each when they
	// are three or fewer, else how many and the first and the last. Fix is
	// the command that fixes it, or "none:" and why, or "none yet:" and the
	// rule to come, or the open question of docs/ROADMAP.md, that would
	// (§9 of the design).
	Text, Fix string
}
