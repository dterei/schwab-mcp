package valuation

import (
	"cmp"
	"flag"
	"fmt"
	"maps"
	"math"
	"math/big"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nyse"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// seeds is how many truths TestSoundness draws: 4 in CI; make volume
// draws many more.
var seeds = flag.Int("valuation.seeds", 4, "TestSoundness: how many seeds to run")

// The soundness test (DC §9.3 of the design) draws histories as they
// happened, truths, renders each into what the store would read of it, and
// checks the engine's every claim against the truth: on the history as it
// is, and on the history with each error that the engine claims to detect
// made in it, a perturbation. Each rule that the engine gains adds its
// perturbations and its properties.
//
// The rules of the design, D12 to D31 as R1 to R8 and F2 of its revisions
// change them, that claim to detect something, and the note that gives the
// data of open question S13, what each finds, and what draws it: the
// history as it is (drawn), checked by checkAnchors, checkStretches,
// checkDays and checkTruth, or a perturbation of it, by its function. A
// rule that the history draws only where the store is right, so that no
// day would be wrong without it, is held only by how many days it leaves
// missing (liveness), or by the unit test that the table names; and a rule
// that no seed reaches is held by its unit test alone.
//
//	rule               finds                                    drawn by
//	D12 guards         id_conflict                              idConflict
//	D13, R4 posting    posting_assumed, an anchor fetched       drawn: interest of the evening, "as of" dividends,
//	                   inside a row's posting window            split credits, snapshots at 00:05, 09:00 and 20:30;
//	                                                            what the stretches settle, checkDays (stretchSettled)
//	D14 A1             no_account_number                        refuseSnapshot
//	D14 A2             no_liquidation_value                     drawn (trueSnapshot.refuse)
//	D14 A3             position_unread                          refuseSnapshot
//	D14 A4             positions_incomplete                     drawn: a position left out
//	                   positions_unchecked                      refuseSnapshot
//	D14 A5             conflict                                 refuseSnapshot
//	D14 A6             before_calendar                          none: truths start in 2001 (TestAnchorAdmission)
//	D14 cash           cash_from_liquidation                    drawn: answers without a cashBalance
//	D15, R5 carriers   not_whole of file_unknown, file_filtered cutCoverage
//	                   history_not_established                  drawn: runs of api_file
//	D16 breaks         not_whole, before_history                cutCoverage, drawn: a few days left out
//	                   unknown_row, of amount or quantity       perturbations, unknownAmount
//	                   unknown_row, of day                      undated
//	D17 stretches      disagrees                                perturbations, dropInside
//	                   candidates that explain                  perturbations (a row held out), checkStretches
//	                   candidates of rows flagged or PENDING    phantoms
//	D18 paths          no_anchor                                refuseSnapshot, of every answer of an account
//	D19 confirmation   unconfirmed                              unconfirmed
//	D20 calendar       before_calendar of days                  none: truths start in 2001 (TestCalendarDays)
//	D21 basis          B of a split                             drawn: splits credited before, on and after the ex-date
//	D22 splits         split_without_row                        dropCredit, and of a store whose last snapshot of the
//	                                                            account may lack the credit
//	                   split_without_row of another account's   undated (TestSplitWithoutRow)
//	                   credit of no day
//	                   split_without_row of a day that holds    dropCredit, of a path that takes the stock to none
//	                   none of the stock (emptyIn)              (TestSplitWithoutRow, TestHeldNone); and of a stock
//	                                                            that takes no close, as another account's credit tells
//	                                                            of a split: dropCredit with the read taken away too;
//	                                                            unread and idConflict, of a day that holds none, which
//	                                                            may become so missing, the credit's days unnarrowed by
//	                                                            closes, and stays so but of a split that the closes
//	                                                            alone told of (closesAlone) (TestSplitWithoutRow)
//	                   split_not_in_prices                      beforeOnly, undoSplit
//	                   split_ratio_unknown                      drawn: credits of less than a share, and of rows from
//	                                                            anchors that place a row of the stock by assumption;
//	                                                            dropInside, heldOut, flagged, of rows in doubt that the
//	                                                            rows from every anchor rest on; restatedCredit, of a
//	                                                            purchase before the credit, with no anchor after it,
//	                                                            restated so that the rows from every anchor fit
//	                                                            another ratio within the band (TestCreditRatio)
//	                   split_ratio_unknown of a credit whose    none: the truth books no row of the split's stock from
//	                   day books other rows of the stock        its credit to its ex-date; nor a split of the closes
//	                                                            that they fit in one order alone (TestCreditRatio)
//	                   adjustment_unknown, a ratio between      adjusted, of 6 for 5 that no row credits; with a credit,
//	                   0.8 and 1.25 that no row credits         none (TestBasis)
//	D23 share events   share_event of the account's days        shareEvent, whose closes the truth never adjusts, so that
//	                                                            no day would be wrong without it (TestShareEvents)
//	                   share_event of other accounts' days      none: no truth adjusts closes for a share event
//	                                                            (TestShareEvents)
//	                   a share event into a holding of 0, R1    none (TestShareEvents)
//	D23, R6 spin-offs  spin_off_parent, spin_off_window         spunOff, whose parent's closes the truth never adjusts
//	D23 restated       quantity_basis_unknown                   restatedRow, of a stock, and of the split's stock before
//	                                                            its credit, as the split restates it too; restatedCredit,
//	                                                            of a purchase of it before its credit; restatedFund, of
//	                                                            the money market fund, whose unit settles it
//	D24 identity       negative_holding, disagrees, unpriced    renamed
//	D25 observations   no_candle, a halt's mark                 dropCandle
//	                   a candle of a session not closed when    beforeOnly, liveness (TestCloses)
//	                   its read was answered
//	                   zero_mark                                zeroMark; but basis_mismatch or price_check_failed, of
//	                                                            the mark that ended a failed check's days (endsFailure)
//	                   no_price_read                            unread
//	                   close_provisional                        provisionalCandle
//	                   fund_unverified, a fund's closes off     fundOff
//	                   fund_unverified, of no observation       unseenFund
//	                   a money market fund's unit               unitOff, unitWithheld; and fund_unverified of a money
//	                                                            market fund that no admitted anchor holds, drawn, and
//	                                                            in another account, of every answer of the account
//	                                                            whose anchors alone hold it refused (refuseSnapshot)
//	                   unpriced, of no close off its anchors    drawn: options, bonds, securities of a CUSIP alone
//	                   future, never priced                     none: no future drawn (TestFutures)
//	D26 checks         price_check_failed, basis_mismatch       reusedTicker, restatedRow
//	                   adjustment_unknown                       adjusted, and of a day that holds none (emptyIn)
//	D27, R3, R7 doubts waiting_row, held out or uncertain       heldOut, phantoms
//	                   linked_api_uncounted                     heldOut, phantoms
//	                   tda_trade                                phantoms
//	                   doubtful_row, pending_row,               flagged, phantoms; and dropInside, of the opposite of a
//	                   sweep_unpaired                           dropped sweep
//	                   money_market_cash, symbol_unsure         mistaken; flagged, of rows that the store counts rightly
//	                   option_end_sign                          unsettledSign
//	D28 checks         negative_holding                         soldBefore, dropCredit, renamed
//	                   option_without_end, R2                   endless; heldOut, of an option's end held out, which the
//	                                                            path's holding rests on and its days name
//	                   assignment_unaligned                     liveness: drawn, and parted, where the truth holds what
//	                                                            the rows say (TestAssignmentWindow)
//	                   sweep_split                              liveness: drawn, and parted, where the swept cash leaves
//	                                                            the account's value (TestSweepSplit); of either, a row
//	                                                            of a pair dropped (dropInside) leaves its days to the
//	                                                            paths that reach them then
//	                   negative_cash, a note                    drawn: CASH accounts
//	D29 signs          the sign of an option's end              wrongSign, unsettledSign, drawn: ends of either sign;
//	                                                            unknownAmount, of an end whose amount is not known
//	D30 history        empty_before_history, before_history     drawn
//	D30, F2 start      account_start, its zero anchor           drawn: an account opened later, which your decision says
//	                                                            started the day before its first event
//	                   start_contradicted                       lateStart; phantoms, of a row before a start
//	                   disagrees, of the zero anchor's stretch  firstDropped, of an account's first row, which leaves
//	                                                            the days before its start that the stretch has missing
//	D30, F2 end        account_end                              drawn: an account that ends holding nothing, on the day
//	                                                            whose rows emptied it, or the next day; endUncovered, of
//	                                                            an end the next day that no carrier covers, which rests
//	                                                            on the day before
//	                   cash_rounding                            drawn: of an anchor whose cash is its liquidation value
//	                                                            less its positions' market values (follows)
//	                   end_not_empty                            refuseSnapshot, and of any perturbation that leaves the
//	                                                            days an end may rest on missing, or holding something
//	                                                            (follows)
//	D31 total          account_missing                          checkSeries, of every series
//	U5, F3 worthless   worthless, a unit of 0 from a day        drawn: a security of a CUSIP alone, delisted (delist)
//	                   worthless_contradicted                   earlyWorthless
//	R8 small ratios    share_event unsettled                    none: no check lies within a day's move of the band's
//	                                                            edge (TestChecks); a missing row of a ratio below 1.25
//	                                                            is a limit of the band, which no check sees, as is a
//	                                                            quantity restated by a factor within it, whose own
//	                                                            price passes its check: restatedRow and restatedCredit
//	                                                            restate by factors beyond it
//	S13 data           prev_session_differs, of quantities of   drawn: snapshots whose quantities of the session before
//	                   the session before that the rows do not  are those they hold (trueSnapshot.stale);
//	                   rebuild                                  checkPrevSessions, of every anchor: whether it compares
//	                                                            them, and the instruments that its note names
//
// R1 refuses returns over flows that are not classified, which this
// package's series does not give yet (§14 commit 11 of the design); D18,
// D20 and the rest of D19 say which path gives each day, which the
// properties of liveness hold (checkDays). What no rule can see, the
// limits of the design, is said where TestSoundness says what it does not
// check, and where a perturbation meets it (soldBefore, unconfirmed); 3,000
// seeds found no other.

// A truth is a history of a set of accounts as it happened, over days of
// the NYSE's calendar: what each account held before its history, every
// event that moved its cash or shares, booked on a day and posted by
// Schwab at an instant, and the instants its snapshots were taken. render
// gives what the store would read of it.
type truth struct {
	// from and to are its first and last days, and sessions the NYSE's
	// sessions of them, by date.
	from, to nytime.Date
	sessions map[nytime.Date]nyse.Session
	// ids are its stocks, and closes each one's close of each session from
	// 14 days before from to 14 after to, as it happened, on the basis of
	// its session; priced are those sessions, in order.
	ids    []string
	closes map[string]map[nytime.Date]float64
	priced []nytime.Date
	// split is a split of one of its stocks, nil for none; fund is one of
	// its stocks that is a fund, and no money market fund, "" for none.
	split *trueSplit
	fund  string
	// quiet is one of its stocks besides fund that is a fund, which no
	// trade and no snapshot observes, "" for none: only unseenFund adds one.
	quiet string
	// etf is one of its stocks that is an ETF, priced by its closes as a
	// stock is, "" for none; mmf is its money market fund, worth 1 a share
	// on every day, "" for none; and marked are its instruments that take
	// no close, by id: options, bonds and securities known by their CUSIP
	// alone, which an anchor's mark prices on the days it stands for.
	etf, mmf string
	marked   map[string]*markedInstrument
	// delisted is one of marked, a security known by its CUSIP alone, that
	// was delisted on the session worthless, from whose close Schwab values
	// it at 0 and no row moves it at a price other than 0, as your decision
	// says (U5, revision F3); "" for none.
	delisted  string
	worthless nytime.Date
	// accounts are its accounts, by id.
	accounts []*trueAccount
	// now is when it is valued: just after the last of its events was
	// posted and the last of its snapshots taken, or at noon the day after
	// an account's end, when that is later, so that the series holds the
	// day it ended.
	now time.Time
}

// A trueAccount is an account of a truth.
type trueAccount struct {
	id int64
	// opening is what it held before its first event.
	opening holdings
	// events are what moved its cash or shares, by day.
	events []*event
	// snapshots are its snapshots, by when they were taken.
	snapshots []*trueSnapshot
	// coverage is what the coverages view holds of it, runs of api, file
	// and api_file, which carry a path, and of file_unknown, which does
	// not; covered are the runs of those that carry one, whose rows the
	// store holds whole. gap is the days, if any, that its coverage leaves
	// out between its runs, which a History file of unknown completeness
	// covers when unknown says so.
	coverage []history.ExportCoverage
	covered  []dayRun
	gap      dayRun
	unknown  bool
	// credit is the day of the History row that credited its shares on the
	// truth's split, "" for none, as when it held none of the stock then.
	credit nytime.Date
	// cash says that it is a CASH account, else a MARGIN one.
	cash bool
	// start is the day your decision says that it started, before which it
	// held nothing, and end the day from which it held nothing, by your
	// decision; "" for none (D30, revision F2).
	start, end nytime.Date
}

// A markedInstrument is an instrument of a truth that takes no close: as
// the input gives it, the asset type of its positions and Schwab's figure
// that holds their market values; and what a unit of it was worth at the
// close of each session, in dollars, a contract's of an option and a
// dollar of face's of a bond.
type markedInstrument struct {
	v           history.ValInstrument
	assetType   string
	long, short string
	unit        map[nytime.Date]float64
}

// A trueSplit is a split of a stock of a truth, id: from the session ex
// on, each share of before is ratio shares, more than one, and the close
// is on the new basis. Each account that holds the stock then has its
// shares credited by a History row booked on the day that credits gives
// it: any session from the fifth before ex, as on a payable day, to the
// fifth after it, late; posted, as History writes it, "as of" that day
// on the next session's day, at the instant that posted gives as a part
// of the time from 16:00 on its day to the next session's open; no other
// row of the stock is booked between the row and ex. Schwab applies the
// split to the closes of before ex at applied, from ex's open to the close
// of the fifth session after the earliest of the credits, so that a read
// of the stock's prices answered then or later serves them divided by the
// ratio, and one answered before serves every close as it happened, those
// from ex on on the new basis; but undone, the ref of a read that serves
// them so whenever it was answered, as if Schwab had undone the split,
// "" for none. A read answered before applied is answered at before, at
// 20:00 on a session from the third before ex; twoReads says that the
// store holds it, beside the read answered after the truth's last day,
// which then shows the split against it.
type trueSplit struct {
	id       string
	ex       nytime.Date
	applied  time.Time
	ratio    Ratio
	credits  map[int64]nytime.Date
	posted   map[int64]float64
	before   time.Time
	twoReads bool
	undone   string
}

// An event is something that moved an account's cash or shares, rendered
// as a counted row.
type event struct {
	ref, kind string
	// day is the day it is booked on, posted when Schwab posted it, and
	// dated the date History gives as its posted date: posted's, or, for
	// interest posted in the evening, the next session's.
	day, dated nytime.Date
	posted     time.Time
	// moved is what it moved, to the millionth, and price its price a
	// share, 0 for none.
	moved holdings
	price float64
	// api says that it is rendered as an API row, with posted as its time
	// when timed; else as a History row, posted on dated, "as of" day when
	// that is earlier, its quantities written to four places.
	api, timed bool
	// category is its category, "" for its kind's in lower case; effect is
	// the positionEffect of its moves, "" for none, and opensShort says
	// that it may open a short position of what it sold; pair is the ref of
	// its opposite, of a sweep; and written is what History wrote of each
	// instrument it moved, when that is not what it moved, as of an
	// option's end, whose sign History writes as the file wrote it.
	category, effect string
	opensShort       bool
	pair             string
	written          map[string]int64
}

// A trueSnapshot is a snapshot of an account: when it was taken, how far
// its prices are from the closes, as an evening's are, whether Schwab sent
// a cashBalance, and what Schwab's answer left out, for which the engine
// refuses it: its liquidation value (no_liquidation_value) or a position,
// with its figures intact (positions_incomplete); "" for nothing. Schwab
// sends with each position the quantity that the account held at the end
// of the session before the one whose holdings the snapshot holds, or,
// when stale says so, the quantity that it holds, as an answer of no to
// open question S13 would have it.
type trueSnapshot struct {
	ref           string
	at            time.Time
	drift         float64
	noCashBalance bool
	refuse        string
	stale         bool
}

// dateOf returns the calendar date of t, a date at midnight in UTC.
func dateOf(t time.Time) nytime.Date { return nytime.Date(t.Format(time.DateOnly)) }

// mustDays returns n days after d.
func mustDays(t *testing.T, d nytime.Date, n int) nytime.Date {
	out, ok := addDays(d, n)
	if !ok {
		t.Helper()
		t.Fatalf("%q is not a date", d)
	}
	return out
}

// newTruth returns a truth that rnd draws: one to three accounts over 30 to
// 90 days from a day of 2001 to mid-2026, holidays and all, holding two or
// three stocks whose closes walk at random, most times one of them split,
// half the time one of them a fund that trades and is valued at its close
// (drawSplit), each account's shares of it credited by a History row
// booked on the payable day, the ex-date or two days late, "as of" it on
// the next session's day. Each account holds cash and some shares before
// its history, or now and then nothing; trades, deposits and withdrawals,
// dividends, transfers of shares, some of them of less than a hundred
// millionths, and interest move them, in millionths of a share, as API rows
// with a time and without one, and as History rows, "as of" an earlier day
// when posted later, which write four places of a quantity, 0.0000 for less
// than 50 millionths; snapshots are taken at 16:05 New York, at 00:05 the
// next day, as a schedule in Pacific time takes them, and now and then in
// session, at 20:30, before interest posted in the evening, and before the
// open, after a dividend posted that morning, and now and then Schwab's
// answer leaves out the liquidation value or a position, and one time in
// four it sends as the quantities of the session before those that the
// account holds (trueSnapshot.stale); and the store's
// coverage holds every day whole, as runs of api, file and api_file, but,
// now and then, a few days, which a History file of unknown completeness
// covers half the time.
func newTruth(t *testing.T, rnd *rand.Rand) *truth {
	t.Helper()
	start := time.Date(2001, time.January, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, rnd.IntN(9280))
	tr := &truth{
		from: dateOf(start), to: dateOf(start.AddDate(0, 0, 29+rnd.IntN(61))),
		sessions: map[nytime.Date]nyse.Session{}, closes: map[string]map[nytime.Date]float64{},
	}
	sessions, err := nyse.Between(mustDays(t, tr.from, -14), mustDays(t, tr.to, 14))
	if err != nil {
		t.Fatal(err)
	}
	tr.ids = []string{"AAA", "BBB", "CCC"}[:2+rnd.IntN(2)]
	tr.drawSplit(t, sessions, rand.New(rand.NewPCG(uint64(start.Unix()), 7)), rand.New(rand.NewPCG(uint64(start.Unix()), 11)))
	for _, id := range tr.ids {
		tr.closes[id] = map[nytime.Date]float64{}
		p := 20 + rnd.Float64()*280
		for _, s := range sessions {
			p *= 1 + (rnd.Float64()-0.5)*0.04
			if sp := tr.split; sp != nil && id == sp.id && s.Date == sp.ex {
				p = p * float64(sp.ratio.Den) / float64(sp.ratio.Num)
			}
			tr.closes[id][s.Date] = math.Round(p*100) / 100
		}
	}
	for _, s := range sessions {
		tr.priced = append(tr.priced, s.Date)
		if tr.from <= s.Date && s.Date <= tr.to {
			tr.sessions[s.Date] = s
		}
	}
	snapshots := 0
	for id := range int64(1 + rnd.IntN(2)) {
		tr.accounts = append(tr.accounts, tr.account(t, rnd, id+1, &snapshots, ""))
	}
	// Now and then one account more, drawn from a stream of its own, seeded
	// by the first day, so that each seed draws the history it drew before
	// it was added, with it.
	if more := rand.New(rand.NewPCG(uint64(start.Unix()), 3)); more.IntN(3) == 0 {
		tr.accounts = append(tr.accounts, tr.account(t, more, int64(len(tr.accounts)+1), &snapshots, ""))
	}
	// The kinds of instrument besides stocks, and what each account holds
	// of them, its transfers and sweeps, and the journals between accounts,
	// are drawn last, from streams of their own, seeded by the first day,
	// so that each seed draws the history it drew before they were added,
	// with them.
	kinds := rand.New(rand.NewPCG(uint64(start.Unix()), 17))
	tr.drawKinds(kinds)
	for _, a := range tr.accounts {
		tr.extras(t, rand.New(rand.NewPCG(uint64(start.Unix()), 100+uint64(a.id))), a)
	}
	tr.journal(t, kinds)
	// Your decisions of when an account started and ended are drawn last,
	// each from a stream of its own, seeded by the first day, so that each
	// seed draws the history it drew before they were added, with them:
	// half the time, of a truth of one account, one account more, opened on
	// a session of the second half of the truth's days, which held nothing
	// before, as RM example 5's young account, of stocks and cash alone, and
	// which your decision says started on the day before its first event;
	// and, one time in five, that an account ended, once it held nothing
	// (end). The young account is drawn beside one account alone, and
	// opened late, to keep the seeds of CI within their time.
	life := rand.New(rand.NewPCG(uint64(start.Unix()), 59))
	if len(tr.accounts) < 2 && life.IntN(2) == 0 {
		days := slices.Sorted(maps.Keys(tr.sessions))
		a := tr.account(t, life, int64(len(tr.accounts)+1), &snapshots, days[len(days)/2+life.IntN(len(days)-len(days)/2)])
		if len(a.events) > 0 {
			// Your decision covers the days before the start, which no row
			// moved, and so the days of its gap among them.
			a.start = mustDays(t, a.events[0].day, -1)
			a.covered = append(a.covered, dayRun{firstDay, mustDays(t, a.start, -1)})
			if a.gap != (dayRun{}) && a.gap.From < a.start {
				if a.gap.From = a.start; a.gap.From > a.gap.To {
					a.gap = dayRun{}
				}
			}
		}
		tr.accounts = append(tr.accounts, a)
	}
	// A security delisted, and your decision that it was worth nothing from
	// then, is drawn from a stream of its own too, before the ends, so that
	// an account that ends sells it, at 0 once it is delisted.
	tr.delist(t, rand.New(rand.NewPCG(uint64(start.Unix()), 71)))
	ends := rand.New(rand.NewPCG(uint64(start.Unix()), 67))
	for _, a := range tr.accounts {
		tr.end(t, ends, a)
	}
	// Which snapshots Schwab sent stale quantities of the session before
	// with is drawn last, from a stream of its own, seeded by the first
	// day, so that each seed draws the history it drew before it was
	// added, with it.
	stale := rand.New(rand.NewPCG(uint64(start.Unix()), 79))
	for _, a := range tr.accounts {
		for _, s := range a.snapshots {
			s.stale = stale.IntN(4) == 0
		}
	}
	for _, a := range tr.accounts {
		for _, e := range a.events {
			tr.now = later(tr.now, e.posted)
		}
		for _, s := range a.snapshots {
			tr.now = later(tr.now, s.at)
		}
	}
	tr.now = tr.now.Add(time.Minute)
	for _, a := range tr.accounts {
		if a.end != "" {
			tr.now = later(tr.now, nyAt(t, mustDays(t, a.end, 1), 12, 0))
		}
	}
	return tr
}

// end draws from rnd, one time in five, your decision that the account a
// of tr ended (D30, revision F2). On the first or second session after
// tr's last day and every day that a's events were booked or posted on, a
// then sells what it holds, by API rows, each at the session's close, or
// its unit's worth then, and withdraws its cash, so that it holds nothing
// at the end of that day, from which every day is worth 0: the day it
// ended is, half the time, that session's, whose rows emptied it, and else
// the next day. An account that holds an option then does not end, nor
// does one whose session tr prices no close of.
func (tr *truth) end(t *testing.T, rnd *rand.Rand, a *trueAccount) {
	t.Helper()
	if rnd.IntN(5) > 0 {
		return
	}
	last := tr.to
	for _, e := range a.events {
		last = max(last, e.day, nytime.DateOf(e.posted))
	}
	s := sessionAfter(t, last, 1+rnd.IntN(2))
	held := a.endOf(s.Date)
	if !slices.Contains(tr.priced, s.Date) || slices.ContainsFunc(slices.Collect(maps.Keys(held.micros)), func(id string) bool { return tr.kindOf(id) == "option" }) {
		return
	}
	at := s.Open
	for _, id := range slices.Sorted(maps.Keys(held.micros)) {
		q := held.micros[id]
		// unit is what a unit of it was worth at the session's close, in
		// dollars, and price its price as the row gives it, of a bond a
		// hundred of face's.
		unit := tr.closes[id][s.Date]
		price := unit
		if m := tr.marked[id]; m != nil {
			unit, price = m.unit[s.Date], m.unit[s.Date]
			if m.v.Kind == "bond" {
				price = unit * 100
			}
		} else if id == tr.mmf {
			unit, price = 1, 1
		}
		cents, _ := holdingCents(abs(q), unit, Ratio{1, 1})
		moved, kind := holdings{cash: cents}, "Sell"
		if q < 0 {
			moved.cash, kind = -cents, "Buy"
		}
		moved.addMicros(id, -q)
		at = at.Add(time.Minute)
		a.appendEvent(kind, s.Date, at, moved, price, true, true)
		held.add(moved, 1)
	}
	if held.cash != 0 {
		kind := "Withdrawal"
		if held.cash < 0 {
			kind = "Deposit"
		}
		a.appendEvent(kind, s.Date, at.Add(time.Minute), holdings{cash: -held.cash}, 0, true, true)
	}
	a.end = mustDays(t, s.Date, rnd.IntN(2))
}

// delist draws from rnd, one time in three, of one of tr's accounts that
// held something before its history, a security known by its CUSIP alone,
// held from before its history and traded by no row but the sale of an
// account that ends, that was delisted on one of tr's sessions after its
// first: Schwab values it at 0 from that session's close on, as that sale
// does, and its unit walks before as another's does. Your decision says
// that it was worth nothing from that day (U5, revision F3), on the key of
// its CUSIP.
func (tr *truth) delist(t *testing.T, rnd *rand.Rand) {
	t.Helper()
	held := slices.DeleteFunc(slices.Clone(tr.accounts), func(a *trueAccount) bool { return a.opening.equal(holdings{}) })
	if rnd.IntN(3) > 0 || len(held) == 0 {
		return
	}
	days := slices.Sorted(maps.Keys(tr.sessions))
	a := held[rnd.IntN(len(held))]
	id := fmt.Sprintf("00507W%d09", a.id)
	tr.delisted, tr.worthless = id, days[1+rnd.IntN(len(days)-1)]
	m := &markedInstrument{
		v: history.ValInstrument{
			ID: id, Kind: "cusip", Symbol: id, AssetType: "EQUITY", Multiplier: 1,
			Worthless: []history.ValWorthless{{Key: "c:" + id, Day: tr.worthless}},
		},
		assetType: "EQUITY", long: "longMarketValue", short: "shortMarketValue",
	}
	m.unit = tr.walk(rnd, days[0], 0.5+rnd.Float64()*4.5, 0.02)
	for s := range m.unit {
		if s >= tr.worthless {
			m.unit[s] = 0
		}
	}
	tr.marked[id] = m
	a.opening.addMicros(id, int64(10+rnd.IntN(490))*1_000_000)
}

// drawSplit draws, from extra, a stream of its own, seeded by tr's first
// day, so that each seed draws the history it drew before but for the
// closes after the split and what follows from them, and from when,
// another, the instants that the credits were posted and the split
// applied at: three times in four, a split of one of tr's stocks, of 2, 3,
// 3/2 or 4 for 1, whose ex-date is one of sessions, those from 14 days
// before tr's first day to 14 after its last, from the fourth of tr's days
// to the fourth before its last, each account's credit booked on any of
// tr's sessions from the fifth before it to the fifth after it, the window
// that the engine allows a credit, and posted from 16:00 that day to the
// next session's open; applied to the closes before it at its open half
// the time, and else at an instant up to the close of the fifth session
// after the earliest credit; a read of its prices answered at 20:00 on a
// session from the third before it, before the split was applied, which the
// store holds half the time; and, half the time, one of tr's other stocks a
// fund. A reverse split is not drawn: History writes it as two rows of two
// securities (D24), whose basis the series leaves to a later version of its
// rules (TestBasisUnhandled).
func (tr *truth) drawSplit(t *testing.T, sessions []nyse.Session, extra, when *rand.Rand) {
	t.Helper()
	var inside []nyse.Session
	for _, s := range sessions {
		if tr.from <= s.Date && s.Date <= tr.to {
			inside = append(inside, s)
		}
	}
	if extra.IntN(4) > 0 && len(inside) > 8 {
		k := 3 + extra.IntN(len(inside)-6)
		ratios := []Ratio{{2, 1}, {3, 1}, {3, 2}, {4, 1}}
		sp := &trueSplit{
			id: tr.ids[extra.IntN(len(tr.ids))], ex: inside[k].Date, applied: inside[k].Open, ratio: ratios[extra.IntN(len(ratios))],
			credits: map[int64]nytime.Date{}, posted: map[int64]float64{},
		}
		lo, hi := max(k-splitSessions, 0), min(k+splitSessions, len(inside)-1)
		first := inside[hi].Date
		for id := range int64(3) {
			sp.credits[id+1] = inside[lo+extra.IntN(hi-lo+1)].Date
			sp.posted[id+1] = when.Float64()
			first = min(first, sp.credits[id+1])
		}
		if when.IntN(2) == 0 {
			// Schwab applies it later than the ex-date's open, but by the close
			// of the fifth session after each credit, by when the engine takes
			// a read to hold it.
			limit := sessionAfter(t, first, splitSessions).Close
			sp.applied = sp.applied.Add(time.Duration(when.Int64N(int64(limit.Sub(sp.applied)))))
		}
		var evenings []time.Time
		for j := k - 3; j < len(inside) && nyAt(t, inside[j].Date, 20, 0).Before(sp.applied); j++ {
			evenings = append(evenings, nyAt(t, inside[j].Date, 20, 0))
		}
		sp.before = evenings[extra.IntN(len(evenings))]
		sp.twoReads = extra.IntN(2) == 0
		tr.split = sp
	}
	if extra.IntN(2) == 0 {
		others := slices.DeleteFunc(slices.Clone(tr.ids), func(id string) bool { return tr.split != nil && id == tr.split.id })
		tr.fund = others[extra.IntN(len(others))]
	}
}

// later returns the later of a and b.
func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// sessionAfter returns the nth session after the date d.
func sessionAfter(t *testing.T, d nytime.Date, n int) nyse.Session {
	t.Helper()
	for {
		d = mustDays(t, d, 1)
		s, ok, err := nyse.On(d)
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			if n--; n == 0 {
				return s
			}
		}
	}
}

// account draws an account of tr, of the id, whose snapshots are numbered
// after the n that tr holds: one opened on the day opened, which held
// nothing before and whose events and snapshots start that day, or, ""
// for none, one whose history starts on tr's first day.
func (tr *truth) account(t *testing.T, rnd *rand.Rand, id int64, n *int, opened nytime.Date) *trueAccount {
	t.Helper()
	a := &trueAccount{id: id}
	if rnd.IntN(4) > 0 && opened == "" {
		a.opening.cash = int64(5_000+rnd.IntN(45_000)) * 100
		for _, x := range tr.ids {
			if rnd.IntN(2) == 0 {
				a.opening.addMicros(x, int64(10+rnd.IntN(190))*1_000_000)
			}
		}
	}
	// holding is what a holds after the events drawn so far.
	holding := a.opening.clone()
	apiRefs, fileRefs := 0, 0
	// add adds an event of the day d, posted at, of moved at price, as an
	// API row (timed or not) or a History row, which History dates on the
	// date it was posted.
	add := func(kind string, d nytime.Date, at time.Time, moved holdings, price float64, api, timed bool) *event {
		e := &event{kind: kind, day: d, posted: at, dated: nytime.DateOf(at), moved: moved, price: price, api: api, timed: timed}
		if api {
			apiRefs++
			e.ref = fmt.Sprintf("T%d%04d", id, apiRefs)
		} else {
			fileRefs++
			e.ref = fmt.Sprintf("C%d.%d", id, fileRefs)
		}
		a.events = append(a.events, e)
		holding.add(moved, 1)
		return e
	}
	// source draws whether an event is an API row, and whether it has a
	// time.
	source := func() (api, timed bool) {
		api = rnd.IntN(10) < 6
		return api, api && rnd.IntN(10) > 0
	}
	ny := nytime.NewYork()
	at := func(d nytime.Date, hour, minute int) time.Time {
		day, _ := time.Parse(time.DateOnly, string(d))
		return time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, ny)
	}
	// shoot adds a snapshot taken at when, what Schwab's answer holds drawn
	// from r.
	shoot := func(r *rand.Rand, when time.Time) {
		s := &trueSnapshot{at: when, drift: (r.Float64() - 0.5) * 0.02, noCashBalance: r.IntN(10) == 0}
		switch r.IntN(40) {
		case 0:
			s.refuse = "no_liquidation_value"
		case 1:
			s.refuse = "positions_incomplete"
		}
		a.snapshots = append(a.snapshots, s)
	}
	// more draws the snapshots taken at 20:30 and before the open from a
	// stream of their own, seeded by the account and its first day, so that
	// each seed draws the history it drew before they were added, with them.
	first, _ := time.Parse(time.DateOnly, string(tr.from))
	more := rand.New(rand.NewPCG(uint64(first.Unix()), uint64(id)))
	for d := max(tr.from, opened); d <= tr.to; d = mustDays(t, d, 1) {
		s, ok := tr.sessions[d]
		if !ok {
			if rnd.IntN(20) == 0 {
				api, timed := source()
				add("Deposit", d, at(d, 10+rnd.IntN(6), rnd.IntN(60)), holdings{cash: int64(100+rnd.IntN(4900)) * 100}, 0, api, timed)
			}
			continue
		}
		// morning says that a dividend of the day was posted in its morning.
		morning := false
		// Events of the session are posted in order through it.
		cursor := s.Open
		during := func() time.Time {
			cursor = cursor.Add(time.Duration(1+rnd.IntN(40)) * time.Minute)
			if !cursor.Before(s.Close) {
				cursor = s.Close.Add(-time.Minute)
			}
			return cursor
		}
		// split says that x is the stock of the truth's split and the day is
		// from its credit to its ex-date, or from its ex-date to its credit,
		// on which no row of it is booked: a row of it there would trade or
		// move old shares that the split credits, or new shares, as a due
		// bill does, which the truth does not draw. Its draws are made, so
		// that the stream draws what it would.
		split := func(x string) bool {
			sp := tr.split
			return sp != nil && x == sp.id && min(sp.ex, sp.credits[id]) <= d && d <= max(sp.ex, sp.credits[id])
		}
		if sp := tr.split; sp != nil && d == sp.credits[id] && holding.micros[sp.id] != 0 {
			// History books the credit "as of" its day and posts it on the next
			// session's day; Schwab posted it from 16:00 on its day to that
			// session's open.
			var moved holdings
			moved.addMicros(sp.id, holding.micros[sp.id]*(sp.ratio.Num-sp.ratio.Den)/sp.ratio.Den)
			next, evening := sessionAfter(t, d, 1), at(d, 16, 0)
			posted := evening.Add(time.Duration(sp.posted[id] * float64(next.Open.Sub(evening))))
			add("Stock Split", d, posted, moved, 0, false, false).dated = next.Date
			a.credit = d
		}
		for range rnd.IntN(3) {
			x := tr.ids[rnd.IntN(len(tr.ids))]
			api, timed := source()
			q := int64(1+rnd.IntN(50)) * 1_000_000
			if rnd.IntN(3) == 0 {
				q += rnd.Int64N(1_000_000)
			}
			sell := holding.micros[x] > 0 && rnd.IntN(3) == 0
			if sell {
				q = holding.micros[x] * int64(1+rnd.IntN(100)) / 100
			}
			if q == 0 {
				continue
			}
			price := math.Round(tr.closes[x][d]*(1+(rnd.Float64()-0.5)*0.01)*10_000) / 10_000
			if x == tr.fund {
				// A fund trades at its net asset value, its close.
				price = tr.closes[x][d]
			}
			cents, _ := holdingCents(q, price, Ratio{1, 1})
			moved, kind := holdings{cash: -cents}, "Buy"
			moved.addMicros(x, q)
			if sell {
				moved, kind = holdings{cash: cents}, "Sell"
				moved.addMicros(x, -q)
			}
			if rnd.IntN(3) == 0 {
				moved.cash -= 65
			}
			if posted := during(); !split(x) {
				add(kind, d, posted, moved, price, api, timed)
			}
		}
		if rnd.IntN(7) == 0 {
			api, timed := source()
			cents := int64(100+rnd.IntN(4900)) * 100
			kind := "Deposit"
			if rnd.IntN(3) == 0 {
				cents, kind = -cents, "Withdrawal"
			}
			add(kind, d, during(), holdings{cash: cents}, 0, api, timed)
		}
		if owned := slices.DeleteFunc(slices.Clone(tr.ids), func(x string) bool { return holding.micros[x] <= 0 }); len(owned) > 0 && rnd.IntN(10) == 0 {
			x := owned[rnd.IntN(len(owned))]
			cents, _ := holdingCents(holding.micros[x], 0.05+rnd.Float64()*0.95, Ratio{1, 1})
			api, timed := source()
			posted := at(d, 7, rnd.IntN(120))
			if !api && rnd.IntN(2) == 0 {
				// "As of" its day, posted in a later session's day.
				posted = at(sessionAfter(t, d, 1+rnd.IntN(3)).Date, 8+rnd.IntN(7), rnd.IntN(60))
			}
			add("Dividend", d, posted, holdings{cash: cents}, 0, api, timed)
			morning = nytime.DateOf(posted) == d
		}
		if rnd.IntN(16) == 0 {
			x := tr.ids[rnd.IntN(len(tr.ids))]
			api, timed := source()
			q := int64(1+rnd.IntN(20)) * 1_000_000
			switch {
			case rnd.IntN(4) == 0:
				q = 1 + rnd.Int64N(99)
			case holding.micros[x] > 0 && rnd.IntN(2) == 0:
				q = -(holding.micros[x] / 2)
			}
			if q != 0 {
				var moved holdings
				moved.addMicros(x, q)
				if posted := during(); !split(x) {
					add("Journal", d, posted, moved, 0, api, timed)
				}
			}
		}
		evening := false
		if rnd.IntN(16) == 0 {
			// Interest, posted in the evening; History dates it on the next
			// session, "as of" its day.
			api, timed := source()
			e := add("Credit Interest", d, at(d, 21, rnd.IntN(30)), holdings{cash: int64(1 + rnd.IntN(2000))}, 0, api, timed)
			e.dated = sessionAfter(t, d, 1).Date
			evening = true
		}
		var shots []time.Time
		if rnd.IntN(10) < 4 {
			shots = append(shots, at(d, 16, 5))
		}
		if rnd.IntN(10) < 2 {
			shots = append(shots, at(mustDays(t, d, 1), 0, 5))
		}
		if rnd.IntN(20) == 0 {
			shots = append(shots, s.Open.Add(30*time.Minute+time.Duration(rnd.Int64N(int64(s.Close.Sub(s.Open)-time.Hour)))))
		}
		for _, when := range shots {
			shoot(rnd, when)
		}
		shots = nil
		if morning && more.IntN(2) == 0 || !morning && more.IntN(20) == 0 {
			// Before the open, as a run missed in the evening is made when the
			// computer wakes: half the time on a day whose dividend was posted
			// that morning, which it then holds, else now and then.
			shots = append(shots, at(d, 9, more.IntN(30)))
		}
		if evening && more.IntN(2) == 0 || !evening && more.IntN(20) == 0 {
			// At 20:30: half the time on a day of interest posted in the
			// evening, which comes after it, else now and then.
			shots = append(shots, at(d, 20, 30))
		}
		if a.credit == d && more.IntN(2) == 0 {
			// Before the open of the session after the account's credit,
			// which may be posted after it, half the time: at 00:05, or now
			// and then at 09:00 on that session's day.
			when := at(mustDays(t, d, 1), 0, 5)
			if more.IntN(4) == 0 {
				when = at(sessionAfter(t, d, 1).Date, 9, 0)
			}
			shots = append(shots, when)
		}
		for _, when := range shots {
			shoot(more, when)
		}
	}
	if len(a.snapshots) < 2 {
		dates := slices.Sorted(maps.Keys(tr.sessions))
		for _, d := range []nytime.Date{dates[0], dates[len(dates)-1]} {
			a.snapshots = append(a.snapshots, &trueSnapshot{at: at(d, 16, 5)})
		}
	}
	slices.SortStableFunc(a.snapshots, func(x, y *trueSnapshot) int { return x.at.Compare(y.at) })
	a.snapshots = slices.CompactFunc(a.snapshots, func(x, y *trueSnapshot) bool { return x.at.Equal(y.at) })
	for _, s := range a.snapshots {
		*n++
		s.ref = fmt.Sprintf("S%d", *n)
	}
	// The coverage runs from a week before the history to two weeks after
	// it, past every posting, cut into runs of api, file and api_file at up
	// to two days.
	before, after := mustDays(t, tr.from, -7), mustDays(t, tr.to, 14)
	cuts := []nytime.Date{before}
	for range rnd.IntN(3) {
		cuts = append(cuts, mustDays(t, tr.from, rnd.IntN(30)))
	}
	slices.Sort(cuts)
	cuts = slices.Compact(cuts)
	masked := fmt.Sprintf("...%03d", id)
	for i, from := range cuts {
		to := after
		if i+1 < len(cuts) {
			to = mustDays(t, cuts[i+1], -1)
		}
		source := []string{sourceAPI, sourceFile, sourceAPIFile}[rnd.IntN(3)]
		a.coverage = append(a.coverage, history.ExportCoverage{AccountID: id, Account: masked, Source: source, From: from, To: to})
	}
	if rnd.IntN(3) == 0 {
		start := mustDays(t, tr.from, 1+rnd.IntN(25))
		a.gap = dayRun{start, mustDays(t, start, rnd.IntN(4))}
		a.coverage = uncover(t, a.coverage, id, a.gap)
		if a.unknown = rnd.IntN(2) == 0; a.unknown {
			a.coverage = append(a.coverage, history.ExportCoverage{
				AccountID: id, Account: masked, Source: sourceFileUnknown, From: a.gap.From, To: a.gap.To,
			})
		}
	}
	for _, c := range a.coverage {
		if c.Source != sourceFileUnknown {
			a.covered = append(a.covered, dayRun{c.From, c.To})
		}
	}
	return a
}

// uncover returns cov without the days of g in the account's runs.
func uncover(t *testing.T, cov []history.ExportCoverage, account int64, g dayRun) []history.ExportCoverage {
	t.Helper()
	var out []history.ExportCoverage
	for _, c := range cov {
		if c.AccountID != account || c.To < g.From || c.From > g.To {
			out = append(out, c)
			continue
		}
		if c.From < g.From {
			x := c
			x.To = mustDays(t, g.From, -1)
			out = append(out, x)
		}
		if c.To > g.To {
			x := c
			x.From = mustDays(t, g.To, 1)
			out = append(out, x)
		}
	}
	return out
}

// drawKinds draws from rnd the kinds of instrument of tr besides its
// stocks: half the time, one of its stocks that is neither the split's
// nor the fund an ETF; and half the time a money market fund.
func (tr *truth) drawKinds(rnd *rand.Rand) {
	tr.marked = map[string]*markedInstrument{}
	if plain := tr.plain(); len(plain) > 0 && rnd.IntN(2) == 0 {
		tr.etf = plain[rnd.IntN(len(plain))]
	}
	if rnd.IntN(2) == 0 {
		tr.mmf = "SWVXX"
	}
}

// plain returns tr's stocks that are neither its split's nor its fund, in
// order: those that an option may be of.
func (tr *truth) plain() []string {
	return slices.DeleteFunc(slices.Clone(tr.ids), func(id string) bool { return id == tr.fund || tr.split != nil && id == tr.split.id })
}

// appendEvent adds to a an event of the kind, booked on the day d and
// posted at at, of moved at price a unit, as an API row (timed or not) or
// a History row, which History dates on the date it was posted; its ref
// follows those of a's events of its source.
func (a *trueAccount) appendEvent(kind string, d nytime.Date, at time.Time, moved holdings, price float64, api, timed bool) *event {
	e := &event{kind: kind, day: d, posted: at, dated: nytime.DateOf(at), moved: moved, price: price, api: api, timed: timed}
	n := 1
	for _, o := range a.events {
		if o.api == api {
			n++
		}
	}
	e.ref = fmt.Sprintf("C%d.%d", a.id, n)
	if api {
		e.ref = fmt.Sprintf("T%d%04d", a.id, n)
	}
	a.events = append(a.events, e)
	return e
}

// walk returns a price of each session that tr prices, from p on the
// session from on, each moved from the one before by up to step either
// way, as rnd draws, and back from it before, rounded to the cent.
func (tr *truth) walk(rnd *rand.Rand, from nytime.Date, p, step float64) map[nytime.Date]float64 {
	out := map[nytime.Date]float64{}
	k := slices.Index(tr.priced, from)
	for i, q := k, p; i < len(tr.priced); i++ {
		out[tr.priced[i]] = math.Round(q*100) / 100
		q *= 1 + (rnd.Float64()-0.5)*2*step
	}
	for i, q := k-1, p; i >= 0; i-- {
		q *= 1 + (rnd.Float64()-0.5)*2*step
		out[tr.priced[i]] = math.Round(q*100) / 100
	}
	return out
}

// extras draws from rnd what the account a of tr holds besides its
// stocks, and its transfers and sweeps, as events among its others:
//
//   - a third of the time a CASH account;
//   - half the time, of tr's money market fund, shares before its history,
//     when it held anything then, and, now and then, purchases and sales of
//     it at 1.00, of whole cents;
//   - now and then a call or two on one of tr's plain stocks, bought to
//     open, or written to open, by an API row whose positionEffect says so
//     or a History Buy to Open or Sell to Open row, and ended a few
//     sessions later: by a closing trade before its expiration; by a
//     History Expired row on its expiration, which History writes of
//     either sign, as the file wrote it; or, of one bought, by a History
//     Exercised row on its expiration, of either sign, and a purchase of
//     its shares at its strike on that session or one of the next three;
//   - now and then a bond, bought and, three times in four, sold some
//     sessions later, at a price a hundred of face;
//   - now and then, of an account that held something before its history,
//     shares of a security known by its CUSIP alone, held from before its
//     history and sold in its first half;
//   - now and then shares of a stock but the split's transferred in, by an
//     API RECEIVE_AND_DELIVER row or a History Security Transfer row; and
//   - now and then a sweep of cash out and back, on one day or, half the
//     time, on the next calendar day, each row the other's opposite.
//
// The events are then in order of day, as the rest are.
func (tr *truth) extras(t *testing.T, rnd *rand.Rand, a *trueAccount) {
	t.Helper()
	days := slices.Sorted(maps.Keys(tr.sessions))
	n := len(days)
	a.cash = rnd.IntN(3) == 0
	// during returns an instant of the session of d, drawn by rnd.
	during := func(d nytime.Date) time.Time {
		s := tr.sessions[d]
		return s.Open.Add(time.Duration(1+rnd.Int64N(int64(s.Close.Sub(s.Open)/time.Minute)-2)) * time.Minute)
	}
	source := func() bool { return rnd.IntN(10) < 6 }
	if tr.mmf != "" && rnd.IntN(2) == 0 {
		held := int64(0)
		if !a.opening.equal(holdings{}) {
			held = int64(1_000+rnd.IntN(19_000)) * 1_000_000
			a.opening.addMicros(tr.mmf, held)
		}
		for _, d := range days {
			if rnd.IntN(8) > 0 {
				continue
			}
			cents := int64(100+rnd.IntN(4900)) * 100
			kind := "Buy"
			if held > 0 && rnd.IntN(2) == 0 {
				cents, kind = -min(cents, held/10_000), "Sell"
			}
			moved := holdings{cash: -cents}
			moved.addMicros(tr.mmf, cents*10_000)
			api := source()
			a.appendEvent(kind, d, during(d), moved, 1, api, api)
			held += cents * 10_000
		}
	}
	plain := tr.plain()
	for range rnd.IntN(3) {
		if n < 3 || len(plain) == 0 || rnd.IntN(2) == 0 {
			continue
		}
		tr.option(t, rnd, a, plain[rnd.IntN(len(plain))], days, during)
	}
	if n > 2 && rnd.IntN(6) == 0 {
		i := rnd.IntN(n - 1)
		j := i + 1 + rnd.IntN(n-1-i)
		id := fmt.Sprintf("912828%d%02d", a.id, rnd.IntN(100))
		face := int64(1+rnd.IntN(20)) * 1_000
		m := &markedInstrument{
			v:         history.ValInstrument{ID: id, Kind: "bond", Symbol: id, AssetType: "FIXED_INCOME", Multiplier: 1},
			assetType: "FIXED_INCOME", long: "bondValue", short: "bondValue",
		}
		percent := tr.walk(rnd, days[i], 95+rnd.Float64()*10, 0.002)
		m.unit = map[nytime.Date]float64{}
		for s, p := range percent {
			m.unit[s] = p / 100
		}
		tr.marked[id] = m
		var moved holdings
		moved.addMicros(id, face*1_000_000)
		moved.cash = -int64(math.Round(float64(face) * percent[days[i]]))
		a.appendEvent("Buy", days[i], during(days[i]), moved, percent[days[i]], true, true)
		if rnd.IntN(4) > 0 {
			moved = holdings{cash: int64(math.Round(float64(face) * percent[days[j]]))}
			moved.addMicros(id, -face*1_000_000)
			a.appendEvent("Sell", days[j], during(days[j]), moved, percent[days[j]], true, true)
		}
	}
	if n > 2 && rnd.IntN(6) == 0 && !a.opening.equal(holdings{}) {
		id := fmt.Sprintf("00507V%d09", a.id)
		q := int64(10+rnd.IntN(490)) * 1_000_000
		a.opening.addMicros(id, q)
		m := &markedInstrument{
			v:         history.ValInstrument{ID: id, Kind: "cusip", Symbol: id, AssetType: "EQUITY", Multiplier: 1},
			assetType: "EQUITY", long: "longMarketValue", short: "shortMarketValue",
		}
		j := rnd.IntN(n/2 + 1)
		m.unit = tr.walk(rnd, days[j], 0.5+rnd.Float64()*4.5, 0.02)
		tr.marked[id] = m
		moved, _ := holdingCents(q, m.unit[days[j]], Ratio{1, 1})
		sold := holdings{cash: moved}
		sold.addMicros(id, -q)
		api := source()
		a.appendEvent("Sell", days[j], during(days[j]), sold, m.unit[days[j]], api, api)
	}
	if stocks := slices.DeleteFunc(slices.Clone(tr.ids), func(id string) bool { return tr.split != nil && id == tr.split.id }); len(stocks) > 0 && rnd.IntN(4) == 0 {
		d := days[rnd.IntN(n)]
		var moved holdings
		moved.addMicros(stocks[rnd.IntN(len(stocks))], int64(1+rnd.IntN(30))*1_000_000)
		api := source()
		kind := "Security Transfer"
		if api {
			kind = "RECEIVE_AND_DELIVER"
		}
		a.appendEvent(kind, d, during(d), moved, 0, api, api).category = "transfer_in"
	}
	for range rnd.IntN(3) {
		if rnd.IntN(2) == 0 {
			continue
		}
		d := days[rnd.IntN(n)]
		cents := int64(100+rnd.IntN(4900)) * 100
		out := a.appendEvent("JOURNAL", d, nyAt(t, d, 10, rnd.IntN(60)), holdings{cash: -cents}, 0, true, true)
		next := d
		if rnd.IntN(2) == 0 {
			next = mustDays(t, d, 1)
		}
		back := a.appendEvent("JOURNAL", next, nyAt(t, next, 14, rnd.IntN(60)), holdings{cash: cents}, 0, true, true)
		out.category, back.category, out.pair, back.pair = "other", "other", back.ref, out.ref
	}
	slices.SortStableFunc(a.events, func(x, y *event) int { return cmp.Compare(x.day, y.day) })
}

// option draws from rnd a call on the stock u in the account a of tr, as
// extras says, on the sessions days, its rows in each at an instant that
// during draws, and adds it to tr's marked instruments, unless a call of
// its id is there already.
func (tr *truth) option(t *testing.T, rnd *rand.Rand, a *trueAccount, u string, days []nytime.Date, during func(nytime.Date) time.Time) {
	t.Helper()
	n := len(days)
	i := rnd.IntN(n - 2)
	j := i + 1 + rnd.IntN(min(8, n-1-i))
	end, side := rnd.IntN(3), int64(1)
	if rnd.IntN(3) == 0 {
		side = -1
		end = min(end, 1)
	}
	exp := days[j]
	if end == 0 {
		exp = mustDays(t, days[j], 1+rnd.IntN(40))
	}
	strike := math.Round(tr.closes[u][days[j]]*(0.95+rnd.Float64()*0.04)*100) / 100
	expiry, _ := time.Parse(time.DateOnly, string(exp))
	id := fmt.Sprintf("%s%sC%08d", u, expiry.Format("060102"), int64(math.Round(strike*1000)))
	if tr.marked[id] != nil {
		return
	}
	m := &markedInstrument{
		v: history.ValInstrument{
			ID: id, Kind: "option", Symbol: id, AssetType: "OPTION", Multiplier: 100, Expiration: exp, PutCall: "CALL", Underlying: u, Strike: strike,
		},
		assetType: "OPTION", long: "longOptionMarketValue", short: "shortOptionMarketValue",
	}
	m.unit = tr.walk(rnd, days[i], (0.5+rnd.Float64()*7.5)*100, 0.05)
	tr.marked[id] = m
	contracts := int64(1 + rnd.IntN(3))
	// trade adds a trade of the call on the session d, of q millionths of a
	// contract, at its price on d, with the effect and the kind History
	// gives it.
	trade := func(d nytime.Date, q int64, effect, kind string) {
		price := m.unit[d] / 100
		cents, _ := holdingCents(q*100, price, Ratio{1, 1})
		moved := holdings{cash: -cents}
		moved.addMicros(id, q)
		api := rnd.IntN(10) < 7
		if api {
			kind = "TRADE"
		}
		e := a.appendEvent(kind, d, during(d), moved, price, api, api)
		e.effect, e.opensShort = effect, effect == "OPENING" && q < 0
		if !api {
			e.effect = ""
		}
		e.category = "buy"
		if q < 0 {
			e.category = "sell"
		}
	}
	q := side * contracts * 1_000_000
	opening := "Buy to Open"
	if side < 0 {
		opening = "Sell to Open"
	}
	trade(days[i], q, "OPENING", opening)
	if end == 0 {
		closing := "Sell to Close"
		if side < 0 {
			closing = "Buy to Close"
		}
		trade(days[j], -q, "CLOSING", closing)
		return
	}
	var moved holdings
	moved.addMicros(id, -q)
	kind := "Expired"
	if end == 2 {
		kind = "Exercised"
	}
	e := a.appendEvent(kind, days[j], nyAt(t, days[j], 16, 0), moved, 0, false, false)
	e.category = "other"
	if rnd.IntN(2) == 0 {
		e.written = map[string]int64{id: q}
	}
	if end == 2 {
		k := days[min(n-1, j+rnd.IntN(4))]
		shares := contracts * 100 * 1_000_000
		cents, _ := holdingCents(shares, strike, Ratio{1, 1})
		bought := holdings{cash: -cents}
		bought.addMicros(u, shares)
		api := rnd.IntN(2) == 0
		a.appendEvent("Buy", k, during(k), bought, strike, api, api).category = "buy"
	}
}

// journal draws from rnd, half the time, of a truth of two accounts or
// more, a journal of cash from one of them to another on one of its
// sessions, by an API row of each posted at one instant.
func (tr *truth) journal(t *testing.T, rnd *rand.Rand) {
	t.Helper()
	if len(tr.accounts) < 2 || rnd.IntN(2) > 0 {
		return
	}
	days := slices.Sorted(maps.Keys(tr.sessions))
	d := days[rnd.IntN(len(days))]
	at := nyAt(t, d, 11, rnd.IntN(60))
	k := rnd.IntN(len(tr.accounts))
	from, to := tr.accounts[k], tr.accounts[(k+1+rnd.IntN(len(tr.accounts)-1))%len(tr.accounts)]
	cents := int64(100+rnd.IntN(4900)) * 100
	from.appendEvent("JOURNAL", d, at, holdings{cash: -cents}, 0, true, true).category = "journal"
	to.appendEvent("JOURNAL", d, at, holdings{cash: cents}, 0, true, true).category = "journal"
	for _, a := range []*trueAccount{from, to} {
		slices.SortStableFunc(a.events, func(x, y *event) int { return cmp.Compare(x.day, y.day) })
	}
}

// heldAt returns what a held at the instant t: its opening holdings and
// what every event posted at or before t moved.
func (a *trueAccount) heldAt(t time.Time) holdings {
	h := a.opening.clone()
	for _, e := range a.events {
		if !e.posted.After(t) {
			h.add(e.moved, 1)
		}
	}
	return h
}

// heldAtSnapshots returns what a held at the instant of each of its
// snapshots, in their order, as heldAt does, adding each event once in
// order of posting.
func (a *trueAccount) heldAtSnapshots() []holdings {
	events := slices.SortedStableFunc(slices.Values(a.events), func(x, y *event) int { return x.posted.Compare(y.posted) })
	h, next := a.opening.clone(), 0
	out := make([]holdings, len(a.snapshots))
	for k, s := range a.snapshots {
		for ; next < len(events) && !events[next].posted.After(s.at); next++ {
			h.add(events[next].moved, 1)
		}
		out[k] = h.clone()
	}
	return out
}

// dayEnds gives what an account held at the end of each of a run of days,
// in turn, as endOf does, adding each of its events once, in order of day,
// while the days follow one another.
type dayEnds struct {
	opening holdings
	events  []*event
	h       holdings
	next    int
	last    nytime.Date
}

// dayEnds returns a's dayEnds, at no day yet.
func (a *trueAccount) dayEnds() *dayEnds {
	events := slices.SortedStableFunc(slices.Values(a.events), func(x, y *event) int { return cmp.Compare(x.day, y.day) })
	return &dayEnds{opening: a.opening, events: events, h: a.opening.clone()}
}

// at returns what the account held at the end of d.
func (e *dayEnds) at(d nytime.Date) holdings {
	if d < e.last {
		e.h, e.next = e.opening.clone(), 0
	}
	for ; e.next < len(e.events) && e.events[e.next].day <= d; e.next++ {
		e.h.add(e.events[e.next].moved, 1)
	}
	e.last = d
	return e.h.clone()
}

// render returns what the store would read of tr, and your decisions of
// when its accounts started and ended, those that hold of it: a copy of a
// truth that a perturbation changes may hold something before an
// account's start, or at the end of the day it ended, or book an event
// after that day, which you would not decide.
func (tr *truth) render(t *testing.T) *history.ValuationInput {
	t.Helper()
	in := &history.ValuationInput{Instruments: map[string]history.ValInstrument{}, Prices: map[string]*history.ValPrices{}}
	for i, id := range tr.ids {
		in.Instruments[id] = history.ValInstrument{ID: id, Kind: "stock", Symbol: id, AssetType: tr.assetType(id), Multiplier: 1}
		in.Prices[id] = tr.reads(t, i, id, tr.split != nil && id == tr.split.id && tr.split.twoReads)
	}
	if tr.mmf != "" {
		in.Instruments[tr.mmf] = history.ValInstrument{ID: tr.mmf, Kind: "stock", Symbol: tr.mmf, AssetType: mutualFund, Multiplier: 1}
	}
	for id, m := range tr.marked {
		in.Instruments[id] = m.v
	}
	for _, a := range tr.accounts {
		masked := fmt.Sprintf("...%03d", a.id)
		typ := "MARGIN"
		if a.cash {
			typ = "CASH"
		}
		start, end := a.start, a.end
		if !a.opening.equal(holdings{}) || slices.ContainsFunc(a.events, func(e *event) bool { return e.day < start }) {
			start = ""
		}
		if end != "" && (!a.endOf(end).equal(holdings{}) || slices.ContainsFunc(a.events, func(e *event) bool { return e.day > end })) {
			end = ""
		}
		in.Accounts = append(in.Accounts, history.ValAccount{ID: a.id, Masked: masked, Label: "Schwab " + masked, Type: typ, Start: start, End: end})
		for _, e := range a.events {
			in.Rows = append(in.Rows, e.row(a.id))
		}
		held, ends := a.heldAtSnapshots(), a.dayEnds()
		for k, s := range a.snapshots {
			in.Snapshots = append(in.Snapshots, tr.snapshot(t, a, s, held[k], ends))
		}
		in.Coverage = append(in.Coverage, a.coverage...)
	}
	slices.SortStableFunc(in.Rows, func(x, y history.ValRow) int {
		return cmp.Or(strings.Compare(string(x.Day), string(y.Day)), x.Time.Compare(y.Time), cmp.Compare(x.AccountID, y.AccountID),
			strings.Compare(x.Ref, y.Ref))
	})
	return in
}

// reads returns the prices of the stock id, the ith of tr's, as the store
// reads them: its read answered after tr's last day, P and i+1, the basis
// read; and, when before says so, the read of the split's stock answered
// before Schwab applied the split, P and one more than tr's stocks, which
// the basis read shows the split against, as history.CompareCloses gives
// it.
func (tr *truth) reads(t *testing.T, i int, id string, before bool) *history.ValPrices {
	t.Helper()
	after := tr.readAt(t, fmt.Sprintf("P%d", i+1), id, tr.answered(t))
	if !before {
		return after
	}
	return revised(tr.readAt(t, fmt.Sprintf("P%d", len(tr.ids)+1), id, tr.split.before), after)
}

// answered returns when each read of tr's stocks answered after its last
// day was answered: at 07:00 New York on the day after the last session
// that tr prices, when Schwab had settled each candle.
func (tr *truth) answered(t *testing.T) time.Time {
	t.Helper()
	return nyAt(t, mustDays(t, tr.priced[len(tr.priced)-1], 1), 7, 0)
}

// readAt returns the closes of the stock id as the store reads one read of
// its prices, of the ref, that asked for every day from 14 days before tr's
// first day to 14 after its last and that Schwab answered at answered: of
// tr's sessions of those days that had closed by then, the closes as the
// read served them (served), each stamped at midnight in Chicago, 01:00
// New York, on its session's day.
func (tr *truth) readAt(t *testing.T, ref, id string, answered time.Time) *history.ValPrices {
	t.Helper()
	return tr.readFrom(t, ref, id, mustDays(t, tr.from, -14), answered)
}

// readFrom returns the closes of the stock id as readAt does, of a read
// that asked for the days from first on.
func (tr *truth) readFrom(t *testing.T, ref, id string, first nytime.Date, answered time.Time) *history.ValPrices {
	t.Helper()
	last, err := nyse.LastClosed(answered)
	if err != nil {
		t.Fatal(err)
	}
	closes := map[nytime.Date]float64{}
	for _, s := range tr.priced {
		if first <= s && s <= last.Date {
			closes[s] = tr.served(id, s, tr.holds(ref, answered))
		}
	}
	return readOf(t, ref, first, mustDays(t, tr.to, 14), answered, closes)
}

// holds reports whether the read of the ref, answered at answered, of the
// prices of the truth's split's stock holds the split: it was answered
// from the instant Schwab applied it on, and is not the read that undoes
// it.
func (tr *truth) holds(ref string, answered time.Time) bool {
	sp := tr.split
	return sp != nil && !answered.Before(sp.applied) && ref != sp.undone
}

// served returns the close of the session s of the stock id as a read of
// its prices serves it, which holds the split of the truth when holds says
// so: the truth's, divided by the ratio of the split of id when s is before
// its ex-date and the read holds the split, since Schwab adjusts its closes
// for splits (RP §2.4).
func (tr *truth) served(id string, s nytime.Date, holds bool) float64 {
	c := tr.closes[id][s]
	if sp := tr.split; sp != nil && id == sp.id && s < sp.ex && holds {
		return c * float64(sp.ratio.Den) / float64(sp.ratio.Num)
	}
	return c
}

// basis returns B of the truth (D21) of what the account a held of the
// stock id at the end of the day d, its prices read by a read that holds
// the split of the truth when holds says so: what, times the quantity as
// held and the close as the read serves it, is what the account held worth
// at the close as it happened. Of the split's stock, the quantity is on
// the new basis from the day of a's credit on, or, of an account with no
// credit, which held none of the stock then, from the day that it would
// have had it on; the close as it happened from the ex-date on; and the
// close as the read serves it of a session before the ex-date is on the
// new basis when the read holds the split. B is the ratio for a quantity
// on the old basis and a close on the new, and its inverse for the other
// way round; else 1.
func (tr *truth) basis(t *testing.T, a *trueAccount, id string, d nytime.Date, holds bool) Ratio {
	t.Helper()
	sp := tr.split
	if sp == nil || id != sp.id {
		return Ratio{1, 1}
	}
	credit := cmp.Or(a.credit, sp.credits[a.id])
	oldQuantity, oldClose := d < credit, tr.sessionOf(t, d) < sp.ex && !holds
	switch {
	case oldQuantity && !oldClose:
		return sp.ratio
	case !oldQuantity && oldClose:
		return Ratio{sp.ratio.Den, sp.ratio.Num}
	}
	return Ratio{1, 1}
}

// row returns e as a counted row of the account: of an API row, what it
// moved; of a History row, its quantities written to four places, rounded
// half away from zero.
func (e *event) row(account int64) history.ValRow {
	x := history.ValRow{
		AccountID: account, Ref: e.ref, Kind: e.kind, Day: e.day, AmountCents: new(e.moved.cash),
		Source: "file", CountedWhy: "file", Category: cmp.Or(e.category, strings.ToLower(e.kind)),
	}
	if e.api {
		x.Source, x.CountedWhy, x.Status = "api", "api", "VALID"
		if e.timed {
			x.Time = e.posted
		}
	} else {
		x.PostedDay = e.dated
	}
	if e.pair != "" {
		x.PairKind, x.PairRef, x.PairAccountID = "sweep", e.pair, account
	}
	for _, id := range slices.Sorted(maps.Keys(e.moved.micros)) {
		q := e.moved.micros[id]
		if w, ok := e.written[id]; ok {
			q = w
		}
		if !e.api {
			// The remainder of a hundred, added again, carries to the next
			// hundred away from zero when it is half of one or more.
			q = (q + q%100) / 100 * 100
		}
		m := history.ValMove{Instrument: id, Micros: new(q), PositionEffect: e.effect, OpensShort: e.opensShort && q < 0}
		if e.price > 0 {
			m.Price = new(e.price)
		}
		x.Moves = append(x.Moves, m)
	}
	return x
}

// snapshot returns s, of a, which held h at its instant, as the store
// reads a snapshot: its market date and session from the calendar; a
// position of each instrument of h (position), with the quantity of it
// that a held at the end of the session before the one whose holdings s
// holds, which ends gives, or, of a snapshot stale, the quantity of h, as
// its quantities of that session; its cash; and Schwab's
// figures of them, each rounded to the cent once from the sum of the
// market values before they were rounded, so that the positions' market
// values sum to the holding figures, and the liquidation value less them
// to the cash, within a cent a position. What s's answer leaves out is
// left out: the liquidation value, or the position of the largest market
// value, when that is at least 2 cents a position, so that Schwab's
// figures show it.
func (tr *truth) snapshot(t *testing.T, a *trueAccount, s *trueSnapshot, h holdings, ends *dayEnds) history.ValSnapshot {
	v := history.ValSnapshot{Ref: s.ref, AccountID: a.id, FetchedAt: s.at.UTC()}
	last, err := nyse.LastClosed(s.at)
	if err != nil {
		t.Helper()
		t.Fatal(err)
	}
	v.MarketDate = last.Date
	session := last.Date
	if during, ok := nyse.During(s.at); ok {
		v.InSessionDate, session = during.Date, during.Date
	}
	i, _ := slices.BinarySearch(tr.priced, session)
	if i == 0 {
		t.Helper()
		t.Fatalf("the truth prices no session before %s", session)
	}
	prev := ends.at(tr.priced[i-1])
	if s.stale {
		prev = h
	}
	// values are the positions' market values in cents, before they are
	// rounded, by the figure of Schwab's that holds them, and largest the
	// position of the largest, in cents rounded.
	values := map[string]float64{}
	var all float64
	largest, largestCents := -1, int64(0)
	for _, id := range slices.Sorted(maps.Keys(h.micros)) {
		p, value, figure := tr.position(id, h.micros[id], session, s.drift)
		q := prev.micros[id]
		p.PrevLongMicros, p.PrevShortMicros = new(max(q, 0)), new(max(-q, 0))
		values[figure] += value
		all += value
		if cents := abs(int64(math.Round(value))); cents > largestCents {
			largest, largestCents = len(v.Positions), cents
		}
		v.Positions = append(v.Positions, p)
	}
	v.LiquidationCents = new(h.cash + int64(math.Round(all)))
	v.Figures = map[string]*int64{"liquidationValue": v.LiquidationCents, "moneyMarketFund": new(int64(0)), "savings": new(int64(0))}
	for _, f := range holdingFigures {
		v.Figures[f] = new(int64(math.Round(values[f])))
	}
	if !s.noCashBalance {
		v.CashBalanceCents = new(h.cash)
		v.Figures["cashBalance"] = v.CashBalanceCents
	}
	switch s.refuse {
	case "no_liquidation_value":
		v.LiquidationCents = nil
		delete(v.Figures, "liquidationValue")
	case "positions_incomplete":
		if largest >= 0 && largestCents >= 2*int64(len(v.Positions)) {
			v.Positions = slices.Delete(v.Positions, largest, largest+1)
		}
	}
	return v
}

// assetType returns the asset type of tr's stock id: a fund's
// MUTUAL_FUND, an ETF's COLLECTIVE_INVESTMENT, and any other's EQUITY.
func (tr *truth) assetType(id string) string {
	switch id {
	case tr.fund, tr.quiet:
		return mutualFund
	case tr.etf:
		return "COLLECTIVE_INVESTMENT"
	}
	return "EQUITY"
}

// position returns a position of q millionths of the instrument id of tr,
// long or short, as a snapshot taken in or after the session holds it,
// and its market value in cents, before it is rounded, and the figure of
// Schwab's that holds it: a stock's or an ETF's at its close, moved by the
// snapshot's drift, as an evening's market values are; a fund's, a
// MUTUAL_FUND's, at its close, its net asset value, and the money market
// fund's at 1 a share, exactly, both in mutualFundValue; and an instrument
// that takes no close at its unit's worth of the session, moved by the
// drift.
func (tr *truth) position(id string, q int64, session nytime.Date, drift float64) (history.ValPosition, float64, string) {
	var value float64
	figure := "longMarketValue"
	p := history.ValPosition{Instrument: id, Symbol: id, AssetType: tr.assetType(id)}
	switch m := tr.marked[id]; {
	case m != nil:
		value = float64(q) / 1e6 * m.unit[session] * (1 + drift) * 100
		p.AssetType, figure = m.assetType, m.long
		if q < 0 {
			figure = m.short
		}
	case id == tr.mmf:
		value, p.AssetType, figure = float64(q)/10_000, mutualFund, "mutualFundValue"
	case id == tr.fund:
		value, figure = float64(q)/1e6*tr.closes[id][session]*100, "mutualFundValue"
	default:
		value = float64(q) / 1e6 * tr.closes[id][session] * (1 + drift) * 100
		if q < 0 {
			figure = "shortMarketValue"
		}
	}
	p.MarketValue = new(math.Round(value) / 100)
	p.LongMicros, p.ShortMicros = new(max(q, 0)), new(max(-q, 0))
	return p, value, figure
}

// refusal returns the code by which the engine refuses x, the anchor of s,
// a snapshot of a, or "" when it admits it: what snapshot left out of the
// store's view of s.
func refusal(a *trueAccount, s *trueSnapshot, x *anchor) string {
	switch {
	case s.refuse == "no_liquidation_value",
		s.refuse == "positions_incomplete" && len(x.snap.Positions) < len(a.heldAt(s.at).micros):
		return s.refuse
	}
	return ""
}

// An outcome is what the engine makes of an input: the input, its
// accounts, each one's stretches, by id, and the series of its days, which
// options asked for; and the truth that the input renders, when it has one.
type outcome struct {
	input     *history.ValuationInput
	accounts  map[int64]*account
	stretches map[int64][]Stretch
	series    *Series
	options   Options
	truth     *truth
}

// stretchOutcome returns what the engine makes of in but its days: its
// accounts and stretches.
func stretchOutcome(t *testing.T, in *history.ValuationInput) *outcome {
	t.Helper()
	o := &outcome{input: in, accounts: accounts(t, in), stretches: map[int64][]Stretch{}}
	for id, a := range o.accounts {
		o.stretches[id] = a.stretches
	}
	return o
}

// outcomeOf returns what the engine makes of in, a rendering of tr, with
// its series from 10 days before tr's first day to the last day ended at
// tr's now, priced by the prices step from in's reads of prices and its
// snapshots, every day's holdings kept, as Compute works it out, the
// accounts that it works it out of, and tr.
func outcomeOf(t *testing.T, tr *truth, in *history.ValuationInput) *outcome {
	t.Helper()
	from := mustDays(t, tr.from, -10)
	var keep []nytime.Date
	for d := from; d <= LastEnded(tr.now); d = mustDays(t, d, 1) {
		keep = append(keep, d)
	}
	o := &outcome{input: in, accounts: map[int64]*account{}, stretches: map[int64][]Stretch{}, options: Options{From: from, Now: tr.now, Holdings: keep}, truth: tr}
	series, accounts, err := compute(in, o.options, nil)
	if err != nil {
		t.Fatal(err)
	}
	o.series = series
	for _, a := range accounts {
		o.accounts[a.ID], o.stretches[a.ID] = a, a.stretches
	}
	return o
}

// misplaced returns the events of a that the engine, whose counted rows
// are rows, places on the other side of the instant t from where Schwab
// posted them, and what that puts the opening holdings of an anchor
// fetched at t off by. An event of no row, one dropped, is placed nowhere.
func (a *trueAccount) misplaced(rows map[string]*row, t time.Time) ([]*event, holdings) {
	var out []*event
	var off holdings
	for _, e := range a.events {
		r := rows[e.ref]
		if r == nil {
			continue
		}
		before, _ := r.postedBy(t)
		if truly := !e.posted.After(t); before == truly {
			continue
		} else if truly {
			off.add(e.moved, 1)
		} else {
			off.add(e.moved, -1)
		}
		out = append(out, e)
	}
	return out, off
}

// standsFor returns the session whose holdings a snapshot taken at holds:
// the session under way, or else the last closed.
func standsFor(t *testing.T, at time.Time) nytime.Date {
	if s, ok := nyse.During(at); ok {
		return s.Date
	}
	s, err := nyse.LastClosed(at)
	if err != nil {
		t.Helper()
		t.Fatal(err)
	}
	return s.Date
}

// heldThrough returns the last day whose rows a snapshot taken at may
// hold: the day it was taken, when that is a session's day and it was
// taken from 04:00, before the session opened, whose rows posted before
// then it holds; else the session it stands for. Before 04:00 only fills
// of the overnight session may have posted that day, which the truth does
// not draw.
func heldThrough(t *testing.T, at time.Time) nytime.Date {
	t.Helper()
	day, taken := standsFor(t, at), nytime.DateOf(at)
	if _, ok, err := nyse.On(taken); err != nil {
		t.Fatal(err)
	} else if ok && taken > day && at.In(nytime.NewYork()).Hour() >= 4 {
		return taken
	}
	return day
}

// carried returns the runs of the coverage of the account of the id, in
// o's input, that carry a path: api, file and api_file; and the days before
// the day that your decision says it started, which no row moved, when
// nothing contradicts that (decidedStart).
func carried(o *outcome, id int64) []dayRun {
	var out []dayRun
	for _, c := range o.input.Coverage {
		if c.AccountID == id && (c.Source == sourceAPI || c.Source == sourceFile || c.Source == sourceAPIFile) {
			out = append(out, dayRun{c.From, c.To})
		}
	}
	if start := decidedStart(o.accounts[id]); start != "" {
		out = append(out, dayRun{firstDay, mustAddDays(start, -1)})
	}
	return out
}

// decidedStart returns the day that your decision says that a started, when
// nothing contradicts that, its zero anchor admitted; "" for none.
func decidedStart(a *account) nytime.Date {
	if a.start == nil || !a.start.Admitted {
		return ""
	}
	return a.Start
}

// coversAll reports whether runs cover every day from from to to, day by
// day.
func coversAll(t *testing.T, runs []dayRun, from, to nytime.Date) bool {
	t.Helper()
	for d := from; d <= to; d = mustDays(t, d, 1) {
		if !slices.ContainsFunc(runs, func(r dayRun) bool { return r.From <= d && d <= r.To }) {
			return false
		}
	}
	return true
}

// rowsOf returns a's counted rows by ref.
func rowsOf(a *account) map[string]*row {
	out := map[string]*row{}
	for _, r := range slices.Concat(a.rows, a.unknown) {
		out[r.Ref] = r
	}
	return out
}

// A perturbation is an error that the store can hold of a truth, made at
// one counted row: the stretch whose anchors' fetches the row was posted
// between must show it, when it can, and every other stretch must be as
// it was.
type perturbation struct {
	name string
	// fits reports whether it can be made at e's row.
	fits func(e *event) bool
	// make makes it in in, at in.Rows[i], drawing from rnd, and returns
	// what it adds to Δ of the row's stretch: what the row's counted moves
	// that the store reads exactly no longer take from it.
	make func(rnd *rand.Rand, in *history.ValuationInput, i int) holdings
	// always says that the stretch shows it whatever it adds to Δ; else
	// the stretch shows it only when Δ is then beyond its tolerance.
	always bool
	// shows says what s, the stretch over the row of ref, whose tolerance
	// is tol, lacks to show it; "" when it shows it.
	shows func(s Stretch, ref string, tol tolerance) string
}

// disagrees is what a stretch shows of an error in what its rows moved.
func disagrees(s Stretch, _ string, _ tolerance) string {
	if s.Agrees {
		return "it agrees"
	}
	return ""
}

// unknownRow is what a stretch shows of a row of unknown amount or
// quantity posted inside it.
func unknownRow(s Stretch, ref string, _ tolerance) string {
	if s.Crossable || s.Agrees {
		return "it is crossable or agrees"
	}
	if !slices.ContainsFunc(s.Candidates, func(c Candidate) bool { return c.Ref == ref && c.Why == "unknown_row" }) {
		return "the row is no candidate"
	}
	return ""
}

// sign returns 1 or -1, as rnd draws.
func sign(rnd *rand.Rand) int64 { return int64(1 - 2*rnd.IntN(2)) }

// movedOf returns what x moves that the store reads exactly.
func movedOf(x history.ValRow) holdings {
	var h holdings
	if x.AmountCents != nil {
		h.cash = *x.AmountCents
	}
	for _, m := range x.Moves {
		if m.Micros != nil {
			h.addMicros(m.Instrument, *m.Micros)
		}
	}
	return h
}

// perturbations are the errors that the engine claims to detect.
var perturbations = []perturbation{
	{
		name: "a row dropped",
		fits: func(*event) bool { return true },
		make: func(_ *rand.Rand, in *history.ValuationInput, i int) holdings {
			added := movedOf(in.Rows[i])
			in.Rows = slices.Delete(in.Rows, i, i+1)
			return added
		},
		shows: disagrees,
	},
	{
		name: "a row doubled",
		fits: func(*event) bool { return true },
		make: func(_ *rand.Rand, in *history.ValuationInput, i int) holdings {
			x := in.Rows[i]
			x.Ref += "x"
			in.Rows = slices.Insert(in.Rows, i+1, x)
			return negated(movedOf(x))
		},
		shows: disagrees,
	},
	{
		name: "a wrong amount",
		fits: func(*event) bool { return true },
		make: func(rnd *rand.Rand, in *history.ValuationInput, i int) holdings {
			wrong := sign(rnd) * (100 + rnd.Int64N(100_000))
			in.Rows[i].AmountCents = new(*in.Rows[i].AmountCents + wrong)
			return holdings{cash: -wrong}
		},
		shows: disagrees,
	},
	{
		name: "a wrong quantity",
		fits: func(e *event) bool { return len(e.moved.micros) > 0 },
		make: func(rnd *rand.Rand, in *history.ValuationInput, i int) holdings {
			moves := slices.Clone(in.Rows[i].Moves)
			wrong := sign(rnd) * (10_000 + rnd.Int64N(5_000_000))
			moves[0].Micros = new(*moves[0].Micros + wrong)
			in.Rows[i].Moves = moves
			var added holdings
			added.addMicros(moves[0].Instrument, -wrong)
			return added
		},
		shows: disagrees,
	},
	{
		name: "an unknown amount",
		fits: func(*event) bool { return true },
		make: func(_ *rand.Rand, in *history.ValuationInput, i int) holdings {
			added := holdings{cash: *in.Rows[i].AmountCents}
			in.Rows[i].AmountCents = nil
			return added
		},
		always: true,
		shows:  unknownRow,
	},
	{
		name: "an unknown quantity",
		fits: func(e *event) bool { return len(e.moved.micros) > 0 },
		make: func(_ *rand.Rand, in *history.ValuationInput, i int) holdings {
			moves := slices.Clone(in.Rows[i].Moves)
			var added holdings
			added.addMicros(moves[0].Instrument, *moves[0].Micros)
			moves[0].Micros = nil
			in.Rows[i].Moves = moves
			return added
		},
		always: true,
		shows:  unknownRow,
	},
	{
		// Beside the row held out, its mirror, of the opposite sign, is held
		// out too: counting it would take Δ further from 0.
		name: "a row held out",
		fits: func(e *event) bool { return !e.api },
		make: func(_ *rand.Rand, in *history.ValuationInput, i int) holdings {
			x := in.Rows[i]
			x.CountedWhy, x.Flags = "held_out", []string{"held_out"}
			in.Rows = slices.Delete(in.Rows, i, i+1)
			mirror := x
			mirror.Ref += "-"
			mirror.AmountCents = new(-*x.AmountCents)
			mirror.Moves = slices.Clone(x.Moves)
			for k, m := range mirror.Moves {
				mirror.Moves[k].Micros = new(-*m.Micros)
			}
			in.Uncounted = append(in.Uncounted, x, mirror)
			return movedOf(x)
		},
		shows: func(s Stretch, ref string, tol tolerance) string {
			if s.Agrees {
				return "it agrees"
			}
			if !slices.ContainsFunc(s.Candidates, func(c Candidate) bool { return c.Ref == ref && c.Why == "held_out" && c.Explains }) {
				return "the row is no candidate that explains it"
			}
			// With no other candidate, and Δ beyond the cash tolerance by the
			// row's cash, neither the mirror alone nor the two together can
			// explain Δ.
			if len(s.Candidates) == 2 && abs(s.CashCents) > tol.cash &&
				slices.ContainsFunc(s.Candidates, func(c Candidate) bool { return c.Ref == ref+"-" && c.Explains }) {
				return "its mirror, of the opposite sign, explains it"
			}
			return ""
		},
	},
}

// The engine is sound on histories drawn at random (DC §9.3): what it
// claims of a truth rendered as the store would read it is the truth's.
//
// On the history as it is, every snapshot is admitted, for the session it
// holds, with what the account held when it was taken, its cash exact
// when Schwab sent a cashBalance and within a cent a position of it when
// not, but for one whose answer left out its liquidation value, or a
// position that Schwab's figures show, which is refused for it. Each
// anchor's opening holdings are what the account held before its history,
// their cash off by as much as the anchor's, and each instrument within 50
// millionths for each History row of it that the anchor places before its
// fetch: but for rows that the anchor places by assumption, posted inside
// their window on the other side of its fetch than they were, which it
// notes as posting_assumed, by exactly what they moved. Those are rows
// posted in the evening (R4's interest "as of" the day before a 00:05
// snapshot, or posted after a 16:05 one, and a split's credit "as of" its
// day, posted before the next session's open), or anchors taken in session:
// one taken at or after 16:00 New York, or before 09:30, misplaces no row
// posted in the session of its posted date. The stretches join the admitted
// anchors, a refused snapshot's neighbours among them. A stretch is
// crossable when every day is covered from its first anchor's market date
// to the last day whose rows its second may hold, the day that one was
// taken when it was taken from 04:00 before a session opened, and only
// then; what its rows do not explain is what its anchors' misplaced rows
// put them off by, within its tolerance, so that it agrees when neither
// misplaces one; when it does not agree, the rows misplaced are its
// candidates, and when one or two of them put it off, each explains it.
//
// Of each day of the series, from 10 days before the history to the last
// day ended when it is valued, priced by the prices step from one read of
// each stock's daily prices that served the truth's closes, those of the
// split's stock before its ex-date divided by its ratio, and, half the
// time, beside it a read answered before Schwab applied the split, which
// the split of its closes shows the split against, every exact and rebuilt
// day rests on the rows of covered days only, those its path
// crosses and, from an anchor taken from 04:00 before a session opened,
// every day after it to that session's, as on a dividend posted that
// morning; an exact day's anchor was taken outside a session, and stands
// for the day's last session. Every exact and rebuilt day holds what the
// account held at the end of the day, each instrument within 50 millionths
// for each History row of it on its path from the anchor to the day, and
// the truth's cash, off by exactly what the anchor's cash is off, a cent a
// position at most when it is the liquidation value less the positions'
// market values; its value is the truth's within those bounds at the day's
// closes, as the read served them, times B of the truth (D21), each rounded
// up to the cent, so that an exact day's, whose path holds no row but
// those of its window, posted between its anchor's fetch and its end, as a
// split's credit posted that evening is, is the truth's to the cent when
// that window holds no History row of a stock. Each stock or ETF that it
// holds is priced by the close of its last session, never another's, at
// the truth's B, nor by an anchor's mark while the read served that close,
// but a fund's whose closes are not verified; the money market fund by its
// unit, 1; the security delisted, from the day it was delisted, by a unit
// of 0, by your decision; and an option, a bond or a security known by its
// CUSIP alone, as the security delisted is before that day, by the mark of
// the anchor that stands for the day, and on no other day. A
// day of a CASH account is noted negative_cash when its cash is below 0,
// and only then. A holding that the day takes as 0 (dust) is within those
// bounds of 0 as the path rebuilt it, its note naming that many History
// rows, and is held to the truth as the path rebuilt it: the truth may be
// up to twice the bounds from 0, as a few partial sales by History rows
// leave it. An exact or rebuilt day is noted history_not_established when
// its path crosses a day that api_file alone covers, and only then. A day
// whose anchor misplaces a row is held to the truth as well, and is
// missing: its doubt of R4, posting_assumed, which no stretch settles,
// leaves every path from the anchor to none. Of an account whose coverage
// leaves out no day, no day from the day before its first covered day to
// the last is missing but the days of a crossable stretch that does not
// agree because an anchor misplaces a row, the days of the paths from an
// anchor that places a row by assumption that no stretch settles,
// posting_assumed: none beside the anchor that agrees would not, were the
// row on the other side of its fetch, however its other doubts that no
// stretch settles were taken (stretchSettled, as the stretches say apart
// from the engine's verdict); and every day when none of its snapshots is
// admitted; that first day is noted empty_before_history when the account
// held nothing before its history and its anchor's cash is the truth's, and
// only then, and the days before it are before_history. Of an account whose
// coverage leaves out a few days, every missing day is not_whole, naming
// those days, with the edit that says complete the History file of unknown
// completeness that covers them, if one does; before_history; disagrees or
// posting_assumed, as before. And by design (liveness), with every kind of
// instrument that the engine prices, stocks, ETFs, funds, a money market
// fund, calls with their ends, bonds and securities known by their CUSIP
// alone, and with splits, transfers, journals between accounts, sweeps and
// snapshots of the morning and the evening, a day may be missing only as
// checkDays names: unpriced, for an instrument that takes no close on a day
// that no anchor stands for; fund_unverified, for the money market fund
// when no admitted anchor holds it; and sweep_split or
// assignment_unaligned, for one row of a sweep and its opposite on two
// days, or of an exercise and the purchase of its shares sessions later,
// that an anchor's path takes without the other, which the truth draws as
// the rows book them, so that the days that they leave missing, which
// parted draws in every seed too, are counted, and not held to a truth that
// the rows would get wrong. And a day may be missing for the basis of the
// split's stock of an account that held it only before the split, which
// needs no credit and whose B leaves its old shares on the old basis
// (split_without_row, or a check that fails); for the ratio of a credit of
// less than a share, which more than one ratio fits, or between the anchors
// either side of it that place it with certainty, whose rows do not explain
// what they held of the stock, or with none that does
// (split_ratio_unknown); or for a fund that no trade and no snapshot
// verifies (fund_unverified).
//
// And your decisions of when an account started and ended (D30, as
// revision F2 has it) are drawn: half the time, a truth of one account
// holds one more, opened on a session of its second half and holding
// nothing before, which your decision says started on the day before its
// first event; and one time in five an account sells what it holds and
// withdraws its cash, so that it holds nothing at the end of a day, which
// your decision says it ended on, that day or the next. A start's zero
// anchor is admitted, holding nothing, fetched an instant before the day
// began; every day before the start is exact and 0, noted account_start,
// but those that the stretch from the zero anchor leaves to no path when
// it does not agree, as one whose anchors misplace a row, and the paths
// from the zero anchor are held to the truth as any anchor's. A start
// moved to the day of the account's first event, whose row is dropped,
// leaves the stretch from the zero anchor disagreeing, and its days, those
// before the start among them, missing, in an issue that offers to
// withdraw the start (firstDropped). Every day from an end is as the day
// itself and the day before it, its eve, leave it (follows): exact and 0
// when the day itself, or the eve when nothing is booked from the day
// itself, is exact or rebuilt and holds what the truth held, nothing, but
// for the rounding of its anchor's cash, else missing, end_not_empty,
// beside the reasons of the day itself when it is missing, so that a
// perturbation that changes those days changes the days from the end so,
// and they are held to them. An end moved to the day after the account
// emptied, with no carrier covering the account from it, as when its
// history stops, can rest only on the day before, which the truth says
// held nothing, and every day from it is as follows says, an exact one
// covered, whichever day the truth drew the end on (endUncovered). A copy
// of the truth that a perturbation changes so that the account holds
// something before its start, or at the end of the day it ended, or books
// an event after that day, keeps neither decision, as you would make
// neither. A start set after an account's first event, which a row booked
// before it contradicts, leaves every day before it missing,
// start_contradicted alone, naming the row, in an issue whose fix edits
// the start, and changes no other day, nor any stretch (lateStart).
//
// And your decision that a security was worth nothing from a day (U5, as
// revision F3 has it) is drawn: one time in three, an account holds, from
// before its history, a security known by its CUSIP alone that is delisted
// on a session after the first, from whose close Schwab values it at 0 and
// no row moves it at a price other than 0, and your decision says that it
// was worth nothing from that day (delist). Every exact or rebuilt day
// from then that holds it prices it at 0, a unit noted worthless, and the
// days before at its anchors' marks, as any security of a CUSIP alone. The
// decision moved to an admitted anchor's market date before the delisting,
// or up to two days before it, which that anchor's mark of other than 0
// contradicts, leaves every day from then that holds the security missing,
// worthless_contradicted, naming the anchor, beside the reasons of its
// other holdings, in an issue whose fix edits the decision, and changes no
// other day, nor any stretch (earlyWorthless).
//
// Each perturbation, made at a row posted between the anchors of a
// crossable stretch that agrees, and placed by neither by assumption,
// moves that stretch's Δ by what it adds to it, shows in that stretch,
// and leaves every other as it was: a row dropped, doubled, of a wrong
// amount or of a wrong quantity makes it disagree; a row of unknown amount
// or of unknown quantity makes it uncrossable, with the row a candidate; a
// History row held out makes it disagree, the row a candidate that
// explains it, and its mirror, held out beside it, none that does. A
// perturbation that leaves Δ within the stretch's tolerance cannot show,
// so it is not counted as made: a dividend of a few cents, or a sale of a
// few millionths.
//
// Then the days show what breaks or voids a path (D15-D18), and no day of
// a perturbed history that shows the error is wrong. A few days of an
// account whose coverage leaves out none, left out of it, or covered by a
// History file of unknown completeness alone, make missing only days that
// they cut off, each not_whole naming them, with the edit that says the
// file complete when one covers them, and leave no day among them but the
// last, whose end a path back from a later anchor may reach, that no
// anchor stands for rebuilt. A row dropped from inside a crossable stretch
// that agrees, booked on or after its first anchor's market date, makes
// missing, disagrees, when it shows in the stretch, every day from that
// date to the day before the last day whose rows its second anchor may
// hold, and every day that the first, taken outside a session, would stand
// for, though the second, of the same market date, would stand for them
// too, those before an account's start, by your decision, only when the
// first is its zero anchor; and it changes no other day's mark or value,
// but that a row of the split's stock may leave its credit's ratio not
// known, or whether the basis read holds a split of the closes that the
// credit's rows then do not fit (split_not_in_prices). A row of any day
// whose amount is made unknown makes missing only days that name it,
// unknown_row, all before its day or all from its day on; one whose day is
// taken away makes every day of its account missing, each that was valued
// naming it, and every stretch of its account uncrossable. A History file
// filtered by type or symbol covers no day, as one of unknown completeness
// does not (R5). A snapshot's answer of no account number, with a position
// unread or a figure that is no number, or beside another of its instant
// that differs, is refused (A1, A3, A4, A5), and no day rests on it; every
// answer of an account refused leaves it no anchor, and every day of it
// missing, no_anchor (D18). A row of an exact day's window posted before
// the day ended, dropped with its day's coverage, leaves the day noted
// unconfirmed when its anchor stands for it still, and no exact day that is
// not so noted is wrong (D19). A sale dropped before an account's first
// anchor, of more than it held on a day before, leaves every day of the
// path back from that anchor missing, negative_holding (D28, DC example A);
// and a change of identity that History writes as two rows of two
// securities leaves no day wrong, the days that it changes missing for a
// path below 0, a stretch that does not agree or a CUSIP that no anchor
// prices (D24).
//
// And the days show what leaves a holding unpriced (D25), and no day is
// wrong. A candle dropped from a stock's read, as of a halt, leaves its
// session's days that hold the stock to the mark of the anchor that stands
// for each, when that anchor holds the stock, and else missing, no_candle,
// never priced by another session's close; with the anchor's market value
// of the stock made 0 as well, its days are missing, zero_mark. A stock
// whose read is taken away, or refused, leaves each day that holds it
// missing, no_price_read, an anchor's days too, and a day that holds none
// of it, whose path a credit of a split that the store lacks may have
// taken to none, missing split_without_row while a row credits a split of
// it. A candle stamped at midnight in New York, as Schwab stamps an
// evening's, notes the days that its close prices close_provisional, and
// changes no mark or value. No other day changes.
//
// And the days show what leaves the basis of a price in doubt (D21-D26),
// and no day is wrong. A split's credit row dropped, the split known from
// its closes, leaves the account's days that it changes missing,
// split_without_row, basis_mismatch, price_check_failed or disagrees, and
// another account's only missing split_without_row; with the read of the
// split's stock taken away too, the other accounts' credits tell of it,
// and no day is wrong. A read of the split's stock answered before Schwab
// applied the split, alone, leaves the days that it changes missing
// split_not_in_prices, or no_price_read, but for the days before a
// credit's window when a check before it shows the read to lack the split,
// which it prices at B 1, the days from the window on staying missing
// since the read may serve the closes from the ex-date on as they
// happened; one that asked for no day before the credit's window is
// split_not_in_prices. A basis read that undoes the split, serving the
// closes before the ex-date as they happened after a read that held it,
// leaves every day of an account that credits the split that holds the
// stock missing split_not_in_prices. A ticker whose read is another
// company's, of every account that holds the stock has a check of it,
// leaves every day that held it missing, price_check_failed or
// basis_mismatch. A fund's closes a cent off its net asset value leave its
// days to its anchors' marks, else missing fund_unverified; and so do a
// trade of the money market fund at 1.01, snapshots that value it at more
// than its quantity, and its positions of another asset type than
// MUTUAL_FUND, no day priced by its unit; and a fund that no trade and no
// snapshot observes, held from after an account's last snapshot, is priced
// by its closes on no day. A later read whose closes before a session are
// all one factor off, as for a dividend, leaves every day that held the
// stock priced by an earlier session's close missing, adjustment_unknown;
// and one whose factor is a split of 6 for 5, which no row credits, so too,
// and the days that hold it before the fifth session after it, or whose
// anchor was fetched before the end of the session after that. A History
// trade flagged restated_quantity whose own price checks changes no day,
// nor does a purchase of the money market fund at 1.00 so flagged, which
// its unit checks; one whose quantity is restated as by a later split,
// twice at half the price, leaves no day wrong, the days that it changes
// missing for it, for a stretch over it, for the check of its price or for
// a path below 0. One of the split's stock before its credit, as it is or
// restated as the split restates it, leaves no day wrong, the days that it
// changes missing for those reasons or for the split's ratio, which the
// rows that it may enter give none of, or whether the read holds the
// split.
//
// And the days show what the doubts of a row leave unknown (D27, D29), and
// what the checks of a path's holdings find (D28), and no day is wrong. A
// row of the truth flagged near_duplicate, one that is PENDING, and one of
// cash flagged unpaired_sweep, which the store counts rightly, leave
// missing only days that name them, the days that they enter by a
// one-sided path, and none when a stretch settles them: posted between the
// anchors of a crossable stretch that agrees, which would not were they not
// counted; and so do a row of cash of the API's MONEY_MARKET kind and a
// History row of shares flagged symbol_unsure. A purchase of the money
// market fund that the store holds as a MONEY_MARKET row of its cash alone,
// and a journal of one stock's shares in that the store names another
// stock, flagged symbol_unsure, both posted after the account's last
// snapshot, which a day that counted them as the store does would get
// wrong, leave missing only days that name them by their doubts, or a
// stretch that does not agree. Rows of no event of the truth, a History
// deposit held out, one linked to an API row that does not count, counted
// deposits that are near_duplicate, PENDING or an unpaired sweep, a payment
// of TD Ameritrade's history whose description is a trade, and a sweep out
// and back of one account, each unpaired, which offset each other in a
// stretch that holds both, leave missing only days that name them, or a
// stretch that does not agree; the uncounted ones are named by no day when
// a stretch settles them; and the counted ones in doubt that a stretch that
// does not agree holds between its fetches are its candidates. A row of the
// truth held out, waiting for you or linked to an API row that does not
// count leaves missing only days that name it, waiting_row or
// linked_api_uncounted, or a stretch that does not agree, or, of a row of
// the split's stock, the split's ratio or whether the read holds a split of
// the closes (split_ratio_unknown, split_not_in_prices). A call bought on a
// session and expired days later, with no snapshot between, whose History
// Expired row writes +1, is settled to -1 by its opening row (D29): no day
// changes but those that hold the call, which no mark prices; one held from
// before the history, which no row opens, is settled by an anchor that
// holds it before its end, and else leaves the days that the row enters
// missing, option_end_sign, or for a path that holds it below 0. A call
// without the row of its end, bought after the account's last snapshot that
// is kept, leaves missing the days of the path forward that hold it after
// its expiration (option_without_end); a covered call written before its
// first snapshot that is kept leaves missing the days of the path back to
// its expiration, which holds it long before the opening sale (R2); and
// each day that is not missing holds of the call what the truth, which
// holds it from its opening to its expiration, holds. A journal of shares
// booked as a share event, as an API row of the RECEIVE_AND_DELIVER kind,
// or else a History Stock Div Dist row, whose basis the truth's closes take
// as the shares' before it, leaves missing only days of the stock,
// share_event, or fund_unverified of a fund whose checks fall in its window
// (D23). A spin-off of a stock in a copy of the truth leaves no exact or
// rebuilt day of the account before it holding a stock that it held then, a
// parent that Schwab may adjust the closes of (spin_off_parent), nor any
// whose last session is within five sessions of it holding the new shares
// (spin_off_window, R6). A stock of two securities that share its id leaves
// each day that held it missing, id_conflict alone, and no other day
// changes (D12), but those that hold none of it as of a stock unread. A
// perturbation that takes a row or a day's coverage away from a stretch
// that settled the rows that its anchors place by assumption leaves the
// days of the paths from them missing, posting_assumed, or to another
// anchor or path.
//
// And of every series, the history's and each perturbed one's, the total
// of each day is the sum of the accounts' values, exact when every one is
// and rebuilt when none is missing, else missing, naming by their refs the
// accounts that are and no other (D31): a truth holds one to three
// accounts, so that the totals sum several and are missing for one while
// another has a value. Each missing day of an account lies in exactly one
// run of one of its issues for the cause of each of its reasons, no issue
// holds a day that does not give its cause, and each counts its days and
// the days of its cause alone, in order. Beside each of an anchor's own
// days, and no other, whether or not the anchor stands for it, is
// Schwab's figure, whose parts, on an exact day, sum to the day's value
// less the anchor's liquidation value, and the closes against Schwab's
// marks to its instruments' parts and its cash's, and whose window names
// the rows that a scan of every row finds to enter the day's holdings by
// the anchor's path. The same input, valued twice, gives the same series.
//
// What no stretch can see is not checked: a row missing before the first
// anchor or after the last, which looks like holdings before the history,
// or coverage that holds a day whole without all its rows, where a
// missing row's day is in no stretch; and, of the days, a row posted
// inside a stretch but booked before its first anchor's market date,
// which neither anchor of the stretch before it saw, so that it agrees,
// while the days from the row's day to that market date lack it. Nor is a
// row posted before a snapshot and booked after the last day whose rows
// it may hold, as a fill of the overnight session may be (probe Q2), which
// the engine takes as the store holds it: the truth draws none. Nor is a
// row booked on or before an exact day and posted after the day ended, as a
// dividend "as of" it posted days later, that the store lacks: a stretch
// from the day's anchor to one fetched after the day ended and before the
// row was posted agrees without it, and confirms the day (D19 confirms the
// rows posted before the day's end), so that unconfirmed drops none such.
// Nor does a truth adjust the closes before a share event for it, or
// before a spin-off for its parent, so that a share event that nothing
// settles, which leaves the days before it unpriced in the account and in
// every other that holds the stock across it, makes no day right that
// would be wrong, nor does a check lie within a day's move of the edge of
// R8's band, where one candidate basis of a share event fits it and the
// other does not: TestShareEvents and TestChecks hold those rules. Nor is a
// row's quantity restated by a factor within the band other than 1, whose
// own price would pass its check and settle a quantity that is not the
// truth's: restatedRow and restatedCredit restate by factors beyond it.
func TestSoundness(t *testing.T) {
	t.Parallel()
	made := make([]atomic.Int64, len(perturbations))
	var misplaced, clean, rounded, joined atomic.Int64
	var held, empty, later, cut, unknownFile, voided, unknownRows atomic.Int64
	var halted, noCandle, zeroMarks, unreadDays, provisional atomic.Int64
	var summed, named, issues, windowed atomic.Int64
	var based, withoutRow, notInPrices, lacked, undone, reused, unverified atomic.Int64
	var doubted, settled, phantom, heldOutDays, signed, forwardEnd, backEnd, shareDays, parentDays, windowDays, conflicted atomic.Int64
	var unanchoredDays, sweepDays, assignedDays, filteredFile atomic.Int64
	var refused, undatedDays, unconfirmedDays, adjustedDays, restatedDays, endSign, unitDays, soldDays, renamedDays atomic.Int64
	var noAnchorDays, smallSplitDays, fundWrong, symbolWrong, valuedOff, typedOff, unseenDays, restatedFunds, restatedCredits atomic.Int64
	var startedDays, endedDays, emptiedDays, uncoveredDays, contradictedDays, firstDays, worthlessDays, earlyDays atomic.Int64
	var prevAgreed, prevDiffered, prevUncovered, prevBroken, prevDisagreeing atomic.Int64
	kinds := []string{"etf", "fund", "money market fund", "option", "bond", "cusip"}
	kindDays := map[string]*atomic.Int64{}
	for _, k := range kinds {
		kindDays[k] = &atomic.Int64{}
	}
	t.Run("seeds", func(t *testing.T) {
		for seed := range uint64(*seeds) {
			t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) {
				t.Parallel()
				rnd := rand.New(rand.NewPCG(seed, 5))
				tr := newTruth(t, rnd)
				// A seed that fails logs its truth once all of its checks
				// have ended, those that beside runs apart among them, even
				// when one of them stopped it; and one whose checks panic
				// logs it as the panic ends the test binary (logTruth).
				defer logTruth(t, tr, true)
				o := outcomeOf(t, tr, tr.render(t))
				// What draws nothing from rnd is checked beside what does, in
				// a subtest of its own, so that a seed's checks take the CPUs
				// that the seeds that end first leave idle, and rnd draws for
				// each perturbation what it drew before.
				beside(t, func(t *testing.T) {
					defer logTruth(t, tr, false)
					if again, err := Compute(o.input, o.options); err != nil || !reflect.DeepEqual(again, o.series) {
						t.Errorf("the same input, valued again, gives another series (%v)", err)
					}
					based.Add(int64(rebased(o)))
					withoutRow.Add(int64(dropCredit(t, tr)))
					b, l := beforeOnly(t, tr, o)
					notInPrices.Add(int64(b))
					lacked.Add(int64(l))
					undone.Add(int64(undoSplit(t, tr, o)))
					unverified.Add(int64(fundOff(t, tr, o)))
					mf, sy := mistaken(t, tr, o)
					fundWrong.Add(int64(mf))
					symbolWrong.Add(int64(sy))
					sw, ex := parted(t, tr, o)
					sweepDays.Add(int64(sw))
					assignedDays.Add(int64(ex))
					vo, to := unitWithheld(t, tr, o)
					valuedOff.Add(int64(vo))
					typedOff.Add(int64(to))
					unseenDays.Add(int64(unseenFund(t, tr, o)))
					restatedFunds.Add(int64(restatedFund(t, tr, o)))
					restatedCredits.Add(int64(restatedCredit(t, tr)))
					contradictedDays.Add(int64(lateStart(t, rand.New(rand.NewPCG(seed, 61)), tr, o)))
					firstDays.Add(int64(firstDropped(t, tr, o)))
					uncoveredDays.Add(int64(endUncovered(t, tr, o)))
					earlyDays.Add(int64(earlyWorthless(t, rand.New(rand.NewPCG(seed, 73)), tr, o)))
					pc := checkPrevSessions(t, tr, o)
					prevAgreed.Add(int64(pc.agreed))
					prevDiffered.Add(int64(pc.differed))
					prevUncovered.Add(int64(pc.uncovered))
					prevBroken.Add(int64(pc.broken))
					prevDisagreeing.Add(int64(pc.disagreeing))
				}, func() {
					sm, nm, is, ws := checkSeries(t, o, "")
					summed.Add(int64(sm))
					named.Add(int64(nm))
					issues.Add(int64(is))
					windowed.Add(int64(ws))
					misplaced.Add(int64(checkAnchors(t, tr, o)))
					c, r, j := checkStretches(t, tr, o)
					clean.Add(int64(c))
					rounded.Add(int64(r))
					joined.Add(int64(j))
					live := checkDays(t, tr, o)
					held.Add(int64(live.held))
					empty.Add(int64(live.empty))
					startedDays.Add(int64(live.started))
					endedDays.Add(int64(live.ended))
					emptiedDays.Add(int64(live.emptied))
					worthlessDays.Add(int64(live.worthless))
					later.Add(int64(live.later))
					unanchoredDays.Add(int64(live.unanchored))
					sweepDays.Add(int64(live.paired["sweep_split"]))
					assignedDays.Add(int64(live.paired["assignment_unaligned"]))
					for _, k := range kinds {
						kindDays[k].Add(int64(live.kinds[k]))
					}
					for i, p := range perturbations {
						made[i].Add(int64(perturb(t, rnd, tr, o, p)))
					}
					cut.Add(int64(cutCoverage(t, rnd, tr, o, "")))
					unknownFile.Add(int64(cutCoverage(t, rnd, tr, o, sourceFileUnknown)))
					filteredFile.Add(int64(cutCoverage(t, rnd, tr, o, sourceFileFiltered)))
					voided.Add(int64(dropInside(t, rnd, tr, o)))
					unknownRows.Add(int64(unknownAmount(t, rnd, tr, o)))
					m, c := dropCandle(t, rnd, tr, o)
					halted.Add(int64(m))
					noCandle.Add(int64(c))
					zeroMarks.Add(int64(zeroMark(t, rnd, tr, o)))
					unreadDays.Add(int64(unread(t, rnd, tr, o)))
					provisional.Add(int64(provisionalCandle(t, rnd, tr, o)))
					reused.Add(int64(reusedTicker(t, rnd, tr, o)))
					m, st := flagged(t, rnd, tr, o)
					doubted.Add(int64(m))
					settled.Add(int64(st))
					phantom.Add(int64(phantoms(t, rnd, tr, o)))
					heldOutDays.Add(int64(heldOut(t, rnd, tr, o)))
					signed.Add(int64(wrongSign(t, rnd, tr, o)))
					f, b := endless(t, rnd, tr)
					forwardEnd.Add(int64(f))
					backEnd.Add(int64(b))
					shareDays.Add(int64(shareEvent(t, rnd, tr, o)))
					pd, wd := spunOff(t, rnd, tr)
					parentDays.Add(int64(pd))
					windowDays.Add(int64(wd))
					conflicted.Add(int64(idConflict(t, rnd, tr, o)))
					rf, na := refuseSnapshot(t, rnd, tr, o)
					refused.Add(int64(rf))
					noAnchorDays.Add(int64(na))
					undatedDays.Add(int64(undated(t, rnd, tr, o)))
					unconfirmedDays.Add(int64(unconfirmed(t, rnd, tr, o)))
					ad, ss := adjusted(t, rnd, tr, o)
					adjustedDays.Add(int64(ad))
					smallSplitDays.Add(int64(ss))
					restatedDays.Add(int64(restatedRow(t, rnd, tr, o)))
					endSign.Add(int64(unsettledSign(t, rnd, tr, o)))
					unitDays.Add(int64(unitOff(t, rnd, tr, o)))
					soldDays.Add(int64(soldBefore(t, rnd, tr)))
					renamedDays.Add(int64(renamed(t, rnd, tr, o)))
				})
			})
		}
	})
	for _, c := range []struct {
		n    int64
		what string
	}{
		{misplaced.Load(), "anchors that misplace a row"},
		{clean.Load(), "stretches with nothing misplaced"},
		{rounded.Load(), "stretches that agree with something unexplained"},
		{joined.Load(), "stretches across a refused snapshot"},
		{held.Load(), "exact or rebuilt days held to the truth"},
		{empty.Load(), "accounts whose history starts empty"},
		{startedDays.Load(), "days before an account's start, by your decision, exact and 0"},
		{endedDays.Load(), "days from an account's end, by your decision, exact and 0"},
		{emptiedDays.Load(), "days from an account's end, by your decision, on the day whose rows emptied it, exact and 0"},
		{uncoveredDays.Load(), "days from an account's end, by your decision, that no carrier covers, resting on the day before, exact and 0"},
		{contradictedDays.Load(), "days missing start_contradicted for a start after an account's first event"},
		{firstDays.Load(), "days before an account's start, by your decision, missing for its first row dropped"},
		{worthlessDays.Load(), "rebuilt days that no anchor stands for holding a security delisted, at 0 by your decision"},
		{earlyDays.Load(), "days missing worthless_contradicted for a decision before a mark of the security delisted that is not 0"},
		{later.Load(), "days held to the truth whose anchor holds a row booked after its market date"},
		{prevAgreed.Load(), "anchors whose quantities of the session before, as Schwab sent them, agree with the rows"},
		{prevDiffered.Load(), "anchors noted prev_session_differs for quantities of the session before that are those they hold"},
		{prevUncovered.Load(), "anchors that do not compare their quantities of the session before for a day that no carrier covers on the way"},
		{prevBroken.Load(), "anchors that do not compare their quantities of the session before for a row or a doubt that breaks the way"},
		{prevDisagreeing.Load(), "anchors that do not compare their quantities of the session before for a crossable stretch that does not agree on the way"},
		{cut.Load(), "days cut off by days left out of the coverage"},
		{unknownFile.Load(), "days cut off by days that a History file of unknown completeness covers"},
		{filteredFile.Load(), "days cut off by days that a History file filtered by type or symbol covers"},
		{voided.Load(), "days voided by a dropped row"},
		{unknownRows.Load(), "days missing for a row of unknown amount"},
		{halted.Load(), "days of a dropped candle that an anchor's mark prices"},
		{noCandle.Load(), "days missing for a dropped candle"},
		{zeroMarks.Load(), "days missing for a mark of 0"},
		{unreadDays.Load(), "days missing for a stock unread"},
		{provisional.Load(), "days noted for a provisional candle"},
		{based.Load(), "exact or rebuilt days holding a stock at a basis that is not 1"},
		{withoutRow.Load(), "days missing for a split's credit dropped"},
		{notInPrices.Load(), "days missing split_not_in_prices with a read from before the split only"},
		{lacked.Load(), "days before a credit's window priced by a read from before the split that a check shows to lack it"},
		{undone.Load(), "days missing for a split that the basis read undoes"},
		{reused.Load(), "days missing for a ticker of another company"},
		{unverified.Load(), "days missing for a fund's closes a cent off"},
		{doubted.Load(), "days missing for rows in doubt that count rightly"},
		{settled.Load(), "rows in doubt that a stretch settles"},
		{phantom.Load(), "days missing for rows of no event of the truth"},
		{heldOutDays.Load(), "days missing for a row of the truth held out, waiting for you or linked to an API row that does not count"},
		{fundWrong.Load(), "days missing for a purchase of the money market fund by a MONEY_MARKET row of its cash alone"},
		{symbolWrong.Load(), "days missing for a row of one stock that the store names another, flagged symbol_unsure"},
		{signed.Load(), "days missing for a call whose Expired row is written +1"},
		{forwardEnd.Load(), "days missing option_without_end for a call without its end"},
		{backEnd.Load(), "days missing option_without_end for a covered call without its end"},
		{shareDays.Load(), "days missing for a journal booked as a share event"},
		{parentDays.Load(), "days missing spin_off_parent"},
		{windowDays.Load(), "days missing spin_off_window"},
		{conflicted.Load(), "days missing for an id of two securities"},
		{refused.Load(), "answers of a snapshot refused, of no account number, a position unread, a figure unread or a conflict"},
		{noAnchorDays.Load(), "days missing no_anchor for every answer of an account refused"},
		{undatedDays.Load(), "days missing for a row without its day"},
		{unconfirmedDays.Load(), "exact days noted unconfirmed for a row of their window dropped"},
		{adjustedDays.Load(), "days missing for closes adjusted as for a dividend"},
		{smallSplitDays.Load(), "days missing for a split of the closes of 6 for 5 that no row credits"},
		{restatedDays.Load(), "days missing for a restated quantity"},
		{restatedFunds.Load(), "days valued from a purchase of the money market fund flagged restated_quantity, which its unit settles"},
		{restatedCredits.Load(), "days missing for a purchase before a credit flagged restated_quantity at a quantity that the credit's rows fit to another ratio"},
		{endSign.Load(), "days missing option_end_sign"},
		{unitDays.Load(), "days missing for a money market fund traded at 1.01"},
		{valuedOff.Load(), "days missing for a money market fund that every snapshot values at more than its quantity"},
		{typedOff.Load(), "days missing for a money market fund whose positions are no MUTUAL_FUND's"},
		{unseenDays.Load(), "days missing for a fund that no trade and no snapshot observes"},
		{soldDays.Load(), "days missing negative_holding for a sale dropped before an account's first anchor"},
		{renamedDays.Load(), "days missing for a change of identity written as two rows of two securities"},
		{unanchoredDays.Load(), "days missing, by design, for an instrument that takes no close on a day that no anchor stands for"},
		{sweepDays.Load(), "days missing, by design, sweep_split, for one row of a sweep that a path takes without its opposite, drawn or parted"},
		{assignedDays.Load(), "days missing, by design, assignment_unaligned, for an exercise that a path takes without the purchase of its shares, drawn or parted"},
		{kindDays["etf"].Load(), "exact or rebuilt days holding an ETF"},
		{kindDays["fund"].Load(), "exact or rebuilt days holding a fund"},
		{kindDays["money market fund"].Load(), "exact or rebuilt days holding a money market fund"},
		{kindDays["option"].Load(), "exact days holding an option"},
		{kindDays["bond"].Load(), "exact days holding a bond"},
		{kindDays["cusip"].Load(), "exact days holding a security known by its CUSIP alone"},
		{summed.Load(), "total days that sum two accounts' values or more"},
		{named.Load(), "total days missing for an account while another has a value"},
		{issues.Load(), "issues of missing days"},
		{windowed.Load(), "exact days whose window names a row"},
	} {
		t.Logf("%d %s", c.n, c.what)
		if c.n == 0 {
			t.Errorf("the seeds drew no %s: draw more", c.what)
		}
	}
	for i, p := range perturbations {
		if made[i].Load() == 0 {
			t.Errorf("no seed made %s: draw more", p.name)
		}
	}
}

// beside runs apart in a subtest of t named "apart" while rest runs on t's
// own goroutine, and returns once both have ended. Its wait is deferred, so
// that it waits for apart even when rest stops t, as t.Fatal does, which
// ends t's function, running only its deferred calls: testing requires
// every call of t.Run to return before the function of the t it was called
// on does. A subtest that fails after that panics the test binary, which
// without -v reports the panic and not the failure; one that passes after
// that is not reported; and one still running when the binary exits is
// never reported at all.
func beside(t *testing.T, apart func(t *testing.T), rest func()) {
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() { t.Run("apart", apart) })
	rest()
}

// logTruth, deferred by a function that checks tr on t, logs tr on t when
// the function panics, and, when failures says so, when t has failed; and
// then panics again with what it recovered, inside the frames that
// panicked, so that testing reports the panic and its stack as it would
// have. testing marks t failed by a panic only after the deferred calls of
// t's function have run, so that t.Failed misses it there; and a panic of
// the checks that beside runs apart ends the test binary on their own
// goroutine, before the deferred calls of the seed's function run. So the
// checks apart defer logTruth too, for their panics alone: a failure of
// theirs fails the seed, which logs tr once they have ended.
func logTruth(t testing.TB, tr *truth, failures bool) {
	r := recover()
	if r != nil || failures && t.Failed() {
		t.Logf("the truth: %d accounts from %s to %s, %s", len(tr.accounts), tr.from, tr.to, tr.describe())
	}
	if r != nil {
		panic(r)
	}
}

// A seed that one of its own checks stops, as t.Fatal stops it, does not
// end before the checks that beside runs apart have ended, so that a
// failure of theirs reaches a seed still running. The rest stops the seed
// with t.SkipNow, which ends it as t.FailNow does without failing the test,
// and the checks apart then take a while, as slow ones would: a seed that
// did not wait for them would end within it.
func TestBeside(t *testing.T) {
	t.Parallel()
	stopped := make(chan struct{})
	var ended atomic.Bool
	t.Run("seed", func(t *testing.T) {
		defer func() {
			if !ended.Load() {
				t.Error("the seed ended before the checks apart did")
			}
		}()
		beside(t, func(*testing.T) {
			<-stopped
			time.Sleep(20 * time.Millisecond)
			ended.Store(true)
		}, func() {
			defer close(stopped)
			t.SkipNow()
		})
	})
}

// A seed logs its truth when a check of it panics, which testing reports as
// a failure only after the seed's deferred calls have run, as it does when
// the seed has failed, and then panics again with what it recovered; the
// checks that beside runs apart log it when they panic, and not when they
// fail, since the seed that their failure fails logs it then. A seed that
// passes logs nothing.
func TestLogTruth(t *testing.T) {
	t.Parallel()
	tr := &truth{from: "2026-06-01", to: "2026-06-30"}
	for _, c := range []struct {
		what                             string
		failures, failed, panics, logged bool
	}{
		{what: "a seed whose check panics", failures: true, panics: true, logged: true},
		{what: "a seed that has failed", failures: true, failed: true, logged: true},
		{what: "a seed that passes", failures: true},
		{what: "checks apart that panic", panics: true, logged: true},
		{what: "checks apart that have failed", failed: true},
	} {
		l := &logs{TB: t, failed: c.failed}
		var r any
		func() {
			defer func() { r = recover() }()
			defer logTruth(l, tr, c.failures)
			if c.panics {
				panic("a check panicked")
			}
		}()
		var panicked any
		if c.panics {
			panicked = "a check panicked"
		}
		if r != panicked {
			t.Errorf("%s: panics with %v, want %v", c.what, r, panicked)
		}
		var logged []string
		if c.logged {
			logged = []string{"the truth: 0 accounts from 2026-06-01 to 2026-06-30, "}
		}
		if !slices.Equal(l.lines, logged) {
			t.Errorf("%s: logs %q, want %q", c.what, l.lines, logged)
		}
	}
}

// logs is a testing.TB that keeps what is logged on it, and that has failed
// when failed says so.
type logs struct {
	testing.TB
	failed bool
	lines  []string
}

func (l *logs) Logf(format string, args ...any) {
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *logs) Failed() bool { return l.failed }

// describe writes tr's accounts' events and snapshots, for a failure.
func (tr *truth) describe() string {
	var b strings.Builder
	for _, a := range tr.accounts {
		fmt.Fprintf(&b, "\naccount %d, opening %+v", a.id, a.opening)
		for _, e := range a.events {
			fmt.Fprintf(&b, "\n  %s %s %s posted %s api %v timed %v %+v", e.ref, e.kind, e.day, e.posted.In(nytime.NewYork()).Format(time.DateTime),
				e.api, e.timed, e.moved)
		}
		for _, s := range a.snapshots {
			fmt.Fprintf(&b, "\n  %s at %s no cashBalance %v refused %q", s.ref, s.at.In(nytime.NewYork()).Format(time.DateTime),
				s.noCashBalance, s.refuse)
		}
		fmt.Fprintf(&b, "\n  coverage %v, started %q, ended %q", a.coverage, a.start, a.end)
	}
	return b.String()
}

// checkAnchors checks o's anchors against tr, the zero anchor of an
// account that your decision says started on a day among them, admitted,
// holding nothing, and returns how many misplace a row.
func checkAnchors(t *testing.T, tr *truth, o *outcome) int {
	t.Helper()
	n := 0
	for _, ta := range tr.accounts {
		a := o.accounts[ta.id]
		rows := rowsOf(a)
		if len(a.anchors) != len(ta.snapshots) {
			t.Errorf("account %d has %d anchors of %d snapshots", ta.id, len(a.anchors), len(ta.snapshots))
		}
		// The zero anchor of your decision that it started on a day, which
		// nothing before the day contradicts, is admitted, holding nothing.
		if z := a.start; (z != nil) != (ta.start != "") || z != nil && (!z.Admitted || z.Kind != KindStart || !z.open.equal(holdings{}) ||
			!z.held.equal(holdings{}) || z.MarketDate != standsFor(t, z.FetchedAt)) {
			t.Errorf("account %d, started on %q: its zero anchor is %+v", ta.id, ta.start, z)
		}
		for _, s := range ta.snapshots {
			x := anchorOf(t, a, s.ref)
			if code := refusal(ta, s, x); code != "" {
				if x.Admitted || !slices.Equal(codes(x.Refused), []string{code}) {
					t.Errorf("%s: %+v; want refused %s", s.ref, x.Anchor, code)
				}
				continue
			}
			// Its cash is its cashBalance, exact, or, when Schwab sent none,
			// its liquidation value less its positions' market values, within
			// a cent a position of the truth's.
			held, day := ta.heldAt(s.at), standsFor(t, s.at)
			from, slack := cashFromBalance, int64(0)
			if s.noCashBalance {
				from, slack = cashFromLiquidation, int64(x.positions)
			}
			if !x.Admitted || !sameMicros(x.held.micros, held.micros) || x.CashFrom != from || abs(x.held.cash-held.cash) > slack ||
				x.MarketDate != day {
				t.Errorf("%s: %+v, holding %+v; want admitted for %s, holding %+v, its cash from %s", s.ref, x.Anchor, x.held, day, held, from)
				continue
			}
			wrong, off := ta.misplaced(rows, s.at)
			if len(wrong) > 0 {
				n++
			}
			local := s.at.In(nytime.NewYork())
			evening := local.Hour() >= 16 || local.Hour()*60+local.Minute() < 9*60+30
			for _, e := range wrong {
				if !slices.ContainsFunc(x.assumed, func(r *row) bool { return r.Ref == e.ref }) {
					t.Errorf("%s places %s, posted at %v, on the wrong side of its fetch, at %v, without noting it", s.ref, e.ref, e.posted, s.at)
				}
				if session, ok := tr.sessions[e.dated]; ok && evening && e.dated == nytime.DateOf(e.posted) &&
					!e.posted.Before(session.Open) && e.posted.Before(session.Close) {
					t.Errorf("%s, fetched at %v, outside a session, misplaces %s, posted at %v in the session of its posted date", s.ref, s.at, e.ref, e.posted)
				}
			}
			// The opening holdings are what the account held before its
			// history, off by the misplaced rows and by the anchor's cash, and
			// within what History's four places round off the rows that the
			// anchor places before its fetch.
			want := ta.opening.clone()
			want.add(off, 1)
			want.cash += x.held.cash - held.cash
			places := tolerance{micros: map[string]int64{}}
			for _, e := range ta.events {
				if before, _ := rows[e.ref].postedBy(s.at); before && !e.api {
					for id := range e.moved.micros {
						places.micros[id] += historyTolerance
					}
				}
			}
			diff := x.open.clone()
			diff.add(want, -1)
			if !places.within(diff) {
				t.Errorf("%s's opening holdings are %+v, want %+v within %v: the account's before its history, %+v, off by its misplaced rows' %+v",
					s.ref, x.open, want, places.micros, ta.opening, off)
			}
		}
	}
	return n
}

// prevCounts counts what checkPrevSessions finds of a truth's anchors: of
// those that compare their quantities of the session before, how many
// agree and how many differ; and of the admitted snapshots whose positions
// each carry such a quantity, how many do not compare them for a day that
// no carrier covers on the path back to that session's day, for a row or a
// doubt that breaks that path otherwise, and for a crossable stretch that
// does not agree on it.
type prevCounts struct {
	agreed, differed, uncovered, broken, disagreeing int
}

// checkPrevSessions checks against tr what o's anchors make of the
// quantities of the session before their market dates that Schwab sent
// (Anchor.PrevSessionAgrees), and counts them (prevCounts). An anchor
// compares them exactly when nothing that its doc names keeps it from
// that: a snapshot refused, with no position, or with a position that
// carries neither quantity; a day that no carrier covers on the path back
// from the snapshot to the end of that session's day, by the truth's
// coverage, from the day after it to the last day whose rows the snapshot
// may hold; a row of unknown amount, quantity or day, or a doubt that no
// stretch settles, that may enter that path (back); or a crossable
// stretch that does not agree, as checkStretches holds them, on that path
// or holding that day in doubt: one that ends at the snapshot or before
// it, and either ends at an anchor that may hold rows of a later day or
// starts from an anchor of that market date fetched outside a session, as
// inDoubt has it.
//
// The rows rebuild what the account held at the end of that session's
// day, off by the rows that the anchor places on the wrong side of its
// fetch (misplaced), as its opening holdings are, and within 50 millionths
// for each History row of an instrument that enters the path by where the
// anchor places it. So an anchor that compares them agrees when Schwab
// sent what the rows rebuild, before History's four places, and differs,
// noting each instrument of which Schwab sent a quantity further from that
// than twice those places, as of a snapshot whose quantities of the
// session before are those it holds (trueSnapshot.stale), and none of
// which Schwab sent what the rows rebuild, nor one that no position holds.
func checkPrevSessions(t *testing.T, tr *truth, o *outcome) prevCounts {
	t.Helper()
	var counts prevCounts
	for _, ta := range tr.accounts {
		a := o.accounts[ta.id]
		rows := rowsOf(a)
		for _, s := range ta.snapshots {
			x := anchorOf(t, a, s.ref)
			if refusal(ta, s, x) != "" || len(x.snap.Positions) == 0 ||
				slices.ContainsFunc(x.snap.Positions, func(p history.ValPosition) bool { return p.PrevLongMicros == nil && p.PrevShortMicros == nil }) {
				if x.PrevSessionAgrees != nil {
					t.Errorf("%s, refused %q, of %d positions: its quantities of the session before agree %v; want them not compared",
						s.ref, refusal(ta, s, x), len(x.snap.Positions), *x.PrevSessionAgrees)
				}
				continue
			}
			d := tr.sessionOf(t, mustDays(t, x.MarketDate, -1))
			k := slices.IndexFunc(a.chain, func(y *anchor) bool { return y.FetchedAt.Equal(s.at) && y.Kind == KindSnapshot })
			if k < 0 {
				t.Errorf("%s is admitted, and no anchor of the account's chain was fetched at its instant", s.ref)
				continue
			}
			// keeps says what keeps the anchor from comparing them, "" for
			// nothing.
			keeps := ""
			switch {
			case !coversAll(t, ta.covered, mustDays(t, d, 1), heldThrough(t, s.at)):
				keeps = "a day that no carrier covers"
				counts.uncovered++
			case len(a.unknownIn(a.chain[k], d)) > 0 || len(a.doubtsIn(a.chain[k], d)) > 0:
				keeps = "a row or a doubt that may enter it"
				counts.broken++
			case slices.ContainsFunc(o.stretches[ta.id], func(st Stretch) bool {
				from, to := anchorOf(t, a, st.From), anchorOf(t, a, st.To)
				return st.Crossable && !st.Agrees && !to.FetchedAt.After(s.at) &&
					(d < heldThrough(t, to.FetchedAt) || from.MarketDate == d && !from.InSession)
			}):
				keeps = "a crossable stretch that does not agree"
				counts.disagreeing++
			}
			if keeps != "" {
				if x.PrevSessionAgrees != nil {
					t.Errorf("%s: its quantities of the session before agree %v, though %s, on the path back to %s, keeps them from "+
						"that; want them not compared", s.ref, *x.PrevSessionAgrees, keeps, d)
				}
				continue
			}
			if x.PrevSessionAgrees == nil {
				t.Errorf("%s: its quantities of the session before are not compared, and nothing on the path back to %s keeps them from that",
					s.ref, d)
				continue
			}
			_, off := ta.misplaced(rows, s.at)
			rebuilt, sent := ta.endOf(d), ta.endOf(d)
			rebuilt.add(off, 1)
			if s.stale {
				sent = ta.heldAt(s.at)
			}
			// gaps are how far from what the rows rebuild Schwab sent the
			// quantity of each instrument of the snapshot's positions.
			same, apart, gaps := true, []string(nil), map[string]int64{}
			for _, p := range x.snap.Positions {
				id := p.Instrument
				gap := abs(sent.micros[id] - rebuilt.micros[id])
				gaps[id] = gap
				var n int64
				for _, e := range ta.events {
					if r := rows[e.ref]; r != nil && !e.api && e.moved.micros[id] != 0 {
						if before, _ := r.postedBy(s.at); before && e.day > d || !before && e.day <= d {
							n++
						}
					}
				}
				same = same && gap == 0
				if gap > 2*historyTolerance*n && !slices.Contains(apart, id) {
					apart = append(apart, id)
				}
			}
			var noted []string
			for _, r := range x.Notes {
				if r.Code == "prev_session_differs" {
					noted = append(noted, r.IDs...)
				}
			}
			switch {
			case *x.PrevSessionAgrees != (len(noted) == 0):
				t.Errorf("%s: its quantities of the session before agree %v, noted %v", s.ref, *x.PrevSessionAgrees, x.Notes)
			case same && !*x.PrevSessionAgrees:
				t.Errorf("%s, stale %v: Schwab sent its quantities of %s as the rows rebuild them, %+v, and it notes %v",
					s.ref, s.stale, d, rebuilt, x.Notes)
			case slices.ContainsFunc(noted, func(id string) bool { gap, ok := gaps[id]; return !ok || gap == 0 }):
				// The engine's difference of such an instrument is within the
				// places of the History rows on its path.
				t.Errorf("%s, stale %v: Schwab sent its quantities of %s as %+v, the rows rebuild %+v, and it notes %v, naming an "+
					"instrument that no position holds or that Schwab sent as the rows rebuild it", s.ref, s.stale, d, sent, rebuilt, x.Notes)
			case same:
				counts.agreed++
			case slices.ContainsFunc(apart, func(id string) bool { return !slices.Contains(noted, id) }):
				t.Errorf("%s, stale %v: Schwab sent its quantities of %s as %+v, the rows rebuild %+v, and it notes %v; want %v noted",
					s.ref, s.stale, d, sent, rebuilt, x.Notes, apart)
			case len(apart) > 0:
				counts.differed++
			}
		}
	}
	return counts
}

// checkStretches checks o's stretches against tr, those from the zero
// anchor of an account that your decision says started on a day among
// them, and returns how many have nothing misplaced, how many of those
// leave something unexplained, and how many join two admitted anchors
// across a refused snapshot.
func checkStretches(t *testing.T, tr *truth, o *outcome) (clean, rounded, joined int) {
	t.Helper()
	for _, ta := range tr.accounts {
		a := o.accounts[ta.id]
		rows := rowsOf(a)
		// admitted are the anchors that the engine admits, in order of fetch:
		// the snapshots' and the zero anchor of your decision that the
		// account started on a day, if any; and refused when the snapshots
		// that it refuses were fetched.
		var admitted []*anchor
		var refused []time.Time
		for _, s := range ta.snapshots {
			if x := anchorOf(t, a, s.ref); refusal(ta, s, x) == "" {
				admitted = append(admitted, x)
			} else {
				refused = append(refused, s.at)
			}
		}
		if z := a.start; z != nil {
			i, _ := slices.BinarySearchFunc(admitted, z.FetchedAt, func(x *anchor, t time.Time) int { return x.FetchedAt.Compare(t) })
			admitted = slices.Insert(admitted, i, z)
		}
		ss := o.stretches[ta.id]
		if len(ss) != max(len(admitted)-1, 0) {
			t.Errorf("account %d has %d stretches between %d admitted anchors", ta.id, len(ss), len(admitted))
			continue
		}
		for i, s := range ss {
			x, y := admitted[i], admitted[i+1]
			if slices.ContainsFunc(refused, func(at time.Time) bool { return at.After(x.FetchedAt) && at.Before(y.FetchedAt) }) {
				joined++
			}
			wrongX, offX := ta.misplaced(rows, x.FetchedAt)
			wrongY, offY := ta.misplaced(rows, y.FetchedAt)
			want := offY.clone()
			want.add(offX, -1)
			if s.From != x.Snapshot || s.To != y.Snapshot {
				t.Errorf("stretch %d of account %d is %s to %s, want %s to %s", i, ta.id, s.From, s.To, x.Snapshot, y.Snapshot)
			}
			if crossable := coversAll(t, ta.covered, x.MarketDate, heldThrough(t, y.FetchedAt)); s.Crossable != crossable {
				t.Errorf("%s to %s: crossable %v, want %v", s.From, s.To, s.Crossable, crossable)
			}
			// What the rows do not explain is what the misplaced rows put
			// the anchors off by, within the stretch's tolerance: the
			// rounding of market values and History's four places.
			tol := toleranceOf(x, y, a.postedIn(x, y))
			rest := holdings{cash: s.CashCents, micros: maps.Clone(s.Micros)}
			rest.add(want, -1)
			if !tol.within(rest) {
				t.Errorf("%s to %s leaves %d cents and %v unexplained, want %+v within %+v", s.From, s.To, s.CashCents, s.Micros, want, tol)
			}
			if want.equal(holdings{}) {
				clean++
				if !s.Agrees {
					t.Errorf("%s to %s has nothing misplaced, and does not agree: %+v", s.From, s.To, s)
				} else if s.CashCents != 0 || len(s.Micros) > 0 {
					rounded++
				}
			}
			if s.Agrees {
				continue
			}
			// Δ less what the misplaced rows put the anchors off by is within
			// the tolerance, so that when one or two rows put it off, each
			// explains it: a row that moved something, misplaced by one
			// anchor; one that both misplace, on the same side, leaves Δ as
			// it is.
			var off []string
			for _, e := range slices.Concat(wrongX, wrongY) {
				if !e.moved.equal(holdings{}) && slices.Contains(wrongX, e) != slices.Contains(wrongY, e) {
					off = append(off, e.ref)
				}
			}
			for _, e := range slices.Concat(wrongX, wrongY) {
				explains := len(off) <= 2 && slices.Contains(off, e.ref)
				if !slices.ContainsFunc(s.Candidates, func(c Candidate) bool {
					return c.Ref == e.ref && c.Why == "posting_assumed" && (c.Explains || !explains)
				}) {
					t.Errorf("%s to %s does not agree, and %s, which an anchor misplaces, of the %d that put it off, is no candidate that explains it: %+v",
						s.From, s.To, e.ref, len(off), s.Candidates)
				}
			}
		}
	}
	return clean, rounded, joined
}

// perturb makes p at up to three rows of tr that fit it, each posted
// between the anchors of a crossable stretch of o, the outcome of tr as it
// is, that agrees, and placed by neither anchor by assumption; checks that
// each moves its stretch's Δ by what it adds to it, shows in its stretch
// when it can, and leaves every other as it was; and returns how many it
// made that can show. A row of an option is not perturbed here: the sign
// of the option's end follows from its opening row (D29), so that taking
// either away, or making the end's amount other than 0, moves Δ of the
// stretch of the other too; wrongSign and endless perturb them.
func perturb(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome, p perturbation) int {
	t.Helper()
	type target struct {
		account int64
		s       Stretch
		ref     string
	}
	var targets []target
	for _, ta := range tr.accounts {
		a := o.accounts[ta.id]
		events := map[string]*event{}
		for _, e := range ta.events {
			events[e.ref] = e
		}
		for _, s := range o.stretches[ta.id] {
			if !s.Crossable || !s.Agrees {
				continue
			}
			x, y := anchorOf(t, a, s.From), anchorOf(t, a, s.To)
			for _, r := range a.postedIn(x, y) {
				option := slices.ContainsFunc(r.Moves, func(m history.ValMove) bool { return o.input.Instruments[m.Instrument].Kind == "option" })
				if !slices.Contains(x.assumed, r) && !slices.Contains(y.assumed, r) && !option && p.fits(events[r.Ref]) {
					targets = append(targets, target{ta.id, s, r.Ref})
				}
			}
		}
	}
	rnd.Shuffle(len(targets), func(i, j int) { targets[i], targets[j] = targets[j], targets[i] })
	targets = targets[:min(3, len(targets))]
	made := 0
	for _, at := range targets {
		in := tr.render(t)
		i := slices.IndexFunc(in.Rows, func(x history.ValRow) bool { return x.Ref == at.ref })
		added := p.make(rnd, in, i)
		after := stretchOutcome(t, in)
		for id, ss := range o.stretches {
			for k, s := range ss {
				got := after.stretches[id][k]
				if id == at.account && s.From == at.s.From {
					want := holdings{cash: s.CashCents, micros: maps.Clone(s.Micros)}
					want.add(added, 1)
					if got.CashCents != want.cash || !sameMicros(got.Micros, want.micros) {
						t.Errorf("%s at %s, between %s and %s, leaves %d cents and %v unexplained, want %+v",
							p.name, at.ref, s.From, s.To, got.CashCents, got.Micros, want)
					}
					a := after.accounts[id]
					x, y := anchorOf(t, a, s.From), anchorOf(t, a, s.To)
					tol := toleranceOf(x, y, a.postedIn(x, y))
					if !p.always && tol.within(want) {
						continue
					}
					made++
					if why := p.shows(got, at.ref, tol); why != "" {
						t.Errorf("%s at %s, between %s and %s: %s: %+v", p.name, at.ref, s.From, s.To, why, got)
					}
					continue
				}
				if got.From != s.From || got.Crossable != s.Crossable || got.Agrees != s.Agrees || got.CashCents != s.CashCents ||
					!sameMicros(got.Micros, s.Micros) {
					t.Errorf("%s at %s, between %s and %s, changes the stretch from %s to %s:\n%+v\nwas\n%+v",
						p.name, at.ref, at.s.From, at.s.To, s.From, s.To, got, s)
				}
			}
		}
	}
	return made
}

// byID returns tr's account of the id.
func (tr *truth) byID(id int64) *trueAccount { return tr.accounts[id-1] }

// lateStart records, in tr rendered, your decision that one of its
// accounts of no start started on a day from one to ten days after the day
// of its first event that moved cash, up to tr's last day, which that
// event's row contradicts, as may other rows booked before that day and
// snapshots of a day before it that hold something (start_contradicted, D30
// as revision F2 has it): each day of the account before that day is
// missing for that alone, naming the row, and the issue of the days names
// the edit of the start; and no other day changes, nor does a stretch. It
// returns how many days are missing for it.
func lateStart(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) int {
	t.Helper()
	// firstOf returns the first event of ta, by day, that moved cash, which
	// its row moves as the event did, whatever places History writes its
	// quantities to, as a journal of a few millionths of a share moves none
	// in four; nil for none.
	firstOf := func(ta *trueAccount) *event {
		var first *event
		for _, e := range ta.events {
			if e.moved.cash != 0 && (first == nil || e.day < first.day) {
				first = e
			}
		}
		return first
	}
	var unstarted []*trueAccount
	for _, ta := range tr.accounts {
		if first := firstOf(ta); ta.start == "" && first != nil && first.day < tr.to {
			unstarted = append(unstarted, ta)
		}
	}
	if len(unstarted) == 0 {
		return 0
	}
	ta := unstarted[rnd.IntN(len(unstarted))]
	first := firstOf(ta)
	day := min(mustDays(t, first.day, 1+rnd.IntN(10)), tr.to)
	in := tr.render(t)
	in.Accounts[ta.id-1].Start = day
	after := outcomeOf(t, tr, in)
	what := fmt.Sprintf("account %d started on %s, after its first event %s", ta.id, day, first.ref)
	checkSeries(t, after, what)
	n := 0
	for _, as := range o.series.Accounts {
		now := seriesOf(t, after, as.AccountID)
		for k, was := range as.Days {
			d := now.Days[k]
			if as.AccountID != ta.id || d.Day >= day {
				if !reflect.DeepEqual(d, was) {
					t.Errorf("%s: account %d's %s is %s %s %v, was %s %s %v", what, as.AccountID, d.Day, d.Mark, worth(d.Cents), d.Reasons,
						was.Mark, worth(was.Cents), was.Reasons)
				}
				continue
			}
			n++
			if d.Mark != Missing || len(d.Reasons) != 1 || d.Reasons[0].Code != "start_contradicted" || !slices.Contains(d.Reasons[0].Refs, first.ref) {
				t.Errorf("%s: its %s is %s %v; want missing start_contradicted naming %s", what, d.Day, d.Mark, d.Reasons, first.ref)
			}
		}
	}
	for id, ss := range o.stretches {
		if !reflect.DeepEqual(after.stretches[id], ss) {
			t.Errorf("%s: account %d's stretches change", what, id)
		}
	}
	if i := slices.IndexFunc(after.series.Issues, func(is Issue) bool { return is.Code == "start_contradicted" }); n > 0 &&
		(i < 0 || !strings.HasPrefix(after.series.Issues[i].Fix, fmt.Sprintf("schwabtx edit A%d -start DATE", ta.id))) {
		t.Errorf("%s: the issues are %+v; want one of start_contradicted whose fix edits the start", what, after.series.Issues)
	}
	return n
}

// earlyWorthless records, in tr rendered, your decision that its security
// delisted was worth nothing from a day before it was delisted: the market
// date of an admitted anchor of any account that values it at other than 0
// to the cent, or up to two days before, which that anchor's mark
// contradicts, as may other anchors' marks from then (worthless_contradicted,
// U5 as revision F3 has it). Each day of every account from that day that
// holds the security, by a path, is then missing for it, naming the anchor,
// beside the reasons of its other holdings, as they were; the issue of the
// days names the edit of the decision; and no other day changes, nor does a
// stretch. It returns how many days are missing for it.
func earlyWorthless(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) int {
	t.Helper()
	id := tr.delisted
	if id == "" {
		return 0
	}
	var marks []*anchor
	for _, ta := range tr.accounts {
		for _, x := range o.accounts[ta.id].anchors {
			if v := x.marketValue(id); x.Admitted && x.MarketDate < tr.worthless && v != nil && *v != 0 {
				marks = append(marks, x)
			}
		}
	}
	if len(marks) == 0 {
		return 0
	}
	x := marks[rnd.IntN(len(marks))]
	early := mustDays(t, x.MarketDate, -rnd.IntN(3))
	in := tr.render(t)
	v := in.Instruments[id]
	v.Worthless = []history.ValWorthless{{Key: "c:" + id, Day: early}}
	in.Instruments[id] = v
	after := outcomeOf(t, tr, in)
	what := fmt.Sprintf("%s worth nothing from %s, though it was delisted on %s and %s values it at other than 0", id, early, tr.worthless, x.Snapshot)
	checkSeries(t, after, what)
	n := 0
	for _, as := range o.series.Accounts {
		now := seriesOf(t, after, as.AccountID)
		for k, was := range as.Days {
			d := now.Days[k]
			if h := heldOn(was, id); d.Day < early || h == nil || h.Micros == 0 {
				if !reflect.DeepEqual(d, was) {
					t.Errorf("%s: account %d's %s is %s %s %v, was %s %s %v", what, as.AccountID, d.Day, d.Mark, worth(d.Cents), d.Reasons,
						was.Mark, worth(was.Cents), was.Reasons)
				}
				continue
			}
			n++
			contradicted, rest := false, []Reason(nil)
			for _, r := range d.Reasons {
				if r.Code != "worthless_contradicted" {
					rest = append(rest, r)
				} else if slices.Equal(r.IDs, []string{id}) && slices.Contains(r.Refs, x.Snapshot) {
					contradicted = true
				}
			}
			// The reasons that were the security's alone, as unpriced, give
			// way to the contradiction; a day that had no other has none.
			others := slices.DeleteFunc(slices.Clone(was.Reasons), func(r Reason) bool { return slices.Equal(r.IDs, []string{id}) })
			same := slices.EqualFunc(rest, others, func(a, b Reason) bool { return reflect.DeepEqual(a, b) })
			if d.Mark != Missing || !contradicted || !same || d.Anchor != was.Anchor || d.Path != was.Path {
				t.Errorf("%s: account %d's %s is %s %s %s %v; want missing worthless_contradicted naming %s, beside %v, from %s %s",
					what, as.AccountID, d.Day, d.Mark, d.Path, d.Anchor, d.Reasons, x.Snapshot, others, was.Path, was.Anchor)
			}
		}
	}
	for account, ss := range o.stretches {
		if !reflect.DeepEqual(after.stretches[account], ss) {
			t.Errorf("%s: account %d's stretches change", what, account)
		}
	}
	if i := slices.IndexFunc(after.series.Issues, func(is Issue) bool { return is.Code == "worthless_contradicted" }); n > 0 &&
		(i < 0 || !strings.HasPrefix(after.series.Issues[i].Fix, "schwabtx edit K:… -worthless DATE, of each key of "+id)) {
		t.Errorf("%s: the issues are %+v; want one of worthless_contradicted whose fix edits the decision", what, after.series.Issues)
	}
	return n
}

// firstDropped records, in tr rendered, for each account that your
// decision says started and whose first event's row the anchor after its
// zero anchor holds, your decision that it started on the day of that
// event, which is as true, since it held nothing before that day either,
// and drops the row (D30, as revision F2 has it, and D18). The anchor after
// the zero anchor then stands for the start day itself when it was taken
// at the end of that day, so that every day that the stretch between them
// leaves to no path is before the start. The drop moves what the rows do
// not explain of the stretch by what the row moved, as the input writes
// it, when the anchor holds it; when that leaves it within the stretch's
// tolerance, as when the event moved fewer shares than History's four
// places may hide in the rows of the stretch, the input is one that a
// history in which the event moved nothing gives too, which no engine
// tells apart: the days that the zero anchor's path gives from the start
// lack what the event moved, and are not held to the truth, while every
// other day is (checkTruthBut), and the stretch is not checked further.
// Else no day is wrong (checkTruth), and the stretch, when it is
// crossable, does not agree, and every day from the zero anchor's market
// date to the day before the start, and to the day before the last day
// whose rows the anchor after it may hold, is missing, disagrees, naming
// the two: your decision does not take the days before the start from the
// stretch. The issue of the days offers to withdraw the decision. It
// returns how many days before a start are missing so.
func firstDropped(t *testing.T, tr *truth, o *outcome) int {
	t.Helper()
	n := 0
	for _, ta := range tr.accounts {
		z := o.accounts[ta.id].start
		if decidedStart(o.accounts[ta.id]) == "" || len(ta.events) == 0 {
			continue
		}
		k := slices.Index(o.accounts[ta.id].chain, z)
		if k+1 >= len(o.accounts[ta.id].chain) || ta.events[0].moved.equal(holdings{}) {
			continue
		}
		next := o.accounts[ta.id].chain[k+1]
		if ta.events[0].posted.After(next.FetchedAt) {
			continue
		}
		first := ta.events[0]
		// was is the stretch from the zero anchor before the drop, and moved
		// what the drop adds to what its rows do not explain: what the row
		// moved, as the input writes it, when the anchor after it holds it.
		was, moved := o.accounts[ta.id].stretches[k], holdings{}
		if r := rowsOf(o.accounts[ta.id])[first.ref]; r != nil {
			moved.add(r.moved, r.between(z, next))
		}
		in := tr.render(t)
		in.Accounts[ta.id-1].Start = first.day
		in.Rows = slices.DeleteFunc(in.Rows, func(x history.ValRow) bool { return x.AccountID == ta.id && x.Ref == first.ref })
		after := outcomeOf(t, tr, in)
		what := fmt.Sprintf("account %d started on %s, the day of its first event %s, which is dropped", ta.id, first.day, first.ref)
		a := after.accounts[ta.id]
		if decidedStart(a) != first.day {
			checkTruth(t, tr, after, what)
			t.Errorf("%s: its start is not kept, %v", what, a.start.Notes)
			continue
		}
		z = a.start
		k = slices.Index(a.chain, z)
		s, y := a.stretches[k], a.chain[k+1]
		if y.Snapshot == next.Snapshot {
			want := holdings{cash: was.CashCents, micros: maps.Clone(was.Micros)}
			want.add(moved, 1)
			if s.CashCents != want.cash || !sameMicros(s.Micros, want.micros) {
				t.Errorf("%s: %s to %s leaves %d cents and %v unexplained, want %+v", what, z.Snapshot, y.Snapshot, s.CashCents, s.Micros, want)
			}
			if toleranceOf(z, y, a.postedIn(z, y)).within(want) {
				hidden := map[nytime.Date]bool{}
				for _, d := range seriesOf(t, after, ta.id).Days {
					hidden[d.Day] = d.Day >= first.day && d.Anchor == z.Snapshot
				}
				checkTruthBut(t, tr, after, what, func(id int64, d nytime.Date) bool { return id == ta.id && hidden[d] })
				continue
			}
		}
		checkTruth(t, tr, after, what)
		if !s.Crossable {
			continue
		}
		if s.Agrees {
			t.Errorf("%s: %s to %s agrees, though %s holds what %s moved", what, z.Snapshot, y.Snapshot, y.Snapshot, first.ref)
			continue
		}
		start := 0
		for _, d := range seriesOf(t, after, ta.id).Days {
			if d.Day < z.MarketDate || d.Day >= first.day && d.Day >= y.through {
				continue
			}
			if d.Mark != Missing || !slices.ContainsFunc(d.Reasons, func(r Reason) bool {
				return r.Code == "disagrees" && slices.Equal(r.Refs, []string{z.Snapshot, y.Snapshot})
			}) {
				t.Errorf("%s: its %s is %s %s %v; want missing, %s to %s disagrees", what, d.Day, d.Mark, d.Path, d.Reasons, z.Snapshot, y.Snapshot)
			} else if d.Day < first.day {
				start++
			}
		}
		suffix := fmt.Sprintf("; or schwabtx edit A%d -start auto, which withdraws your decision, when the account held something before the day it names", ta.id)
		if start > 0 && !slices.ContainsFunc(after.series.Issues, func(is Issue) bool {
			return is.Code == "disagrees" && slices.Equal(is.Refs, []string{z.Snapshot, y.Snapshot}) && strings.HasSuffix(is.Fix, suffix)
		}) {
			t.Errorf("%s: the issues are %+v; want one of %s to %s disagrees whose fix offers to withdraw the start", what, after.series.Issues, z.Snapshot, y.Snapshot)
		}
		n += start
	}
	return n
}

// endUncovered values tr rendered again, for each account that your
// decision says ended, with its end on the day after the day whose rows
// emptied it, and no carrier covering the account from the end, as when
// its history stops once it has emptied (D30, as revision F2 has it). No
// path then gives the day itself, which is missing, so that the end may
// rest only on the day before, its eve, which the truth says held nothing
// and after which nothing is booked, as it checks first. Every day from
// the end is as follows says, and one that is exact rests on the eve and
// is covered, its flows known, beyond every carrier. It is valued until
// the day after the end, so that the series holds the end's day, whatever
// day tr drew. It returns how many days from such an end are exact.
func endUncovered(t *testing.T, tr *truth, o *outcome) int {
	t.Helper()
	n := 0
	for _, ta := range tr.accounts {
		if o.accounts[ta.id].End == "" {
			continue
		}
		end := ta.end
		if !ta.endOf(mustDays(t, end, -1)).equal(holdings{}) {
			end = mustDays(t, end, 1)
		}
		what := fmt.Sprintf("account %d ended on %s, the day after it emptied, which no carrier covers", ta.id, end)
		eve := mustDays(t, end, -1)
		if !ta.endOf(eve).equal(holdings{}) || slices.ContainsFunc(ta.events, func(e *event) bool { return e.day > eve }) {
			t.Errorf("%s: the truth holds %+v at the end of %s, the day before, or books something after it; want it to hold nothing and book nothing after it",
				what, ta.endOf(eve), eve)
			continue
		}
		in := tr.render(t)
		in.Accounts[ta.id-1].End = end
		in.Coverage = uncover(t, in.Coverage, ta.id, dayRun{end, "9999-12-31"})
		valued := *tr
		valued.now = later(tr.now, nyAt(t, mustDays(t, end, 1), 12, 0))
		after := outcomeOf(t, &valued, in)
		a := after.accounts[ta.id]
		if len(a.ends) != 2 || a.ends[1].Mark != Missing {
			t.Errorf("%s: the day before and the day itself are %s; want the day itself missing", what, endsText(a))
			continue
		}
		for _, d := range seriesOf(t, after, ta.id).Days {
			switch {
			case d.Day < end:
			case !follows(t, after, ta.id, d):
				t.Errorf("%s: its %s is %s %s %v; the day before and the day itself are %s", what, d.Day, d.Mark, d.Path, d.Reasons, endsText(a))
			case d.Mark != Exact:
			case a.endRest != 0 || !d.Covered:
				t.Errorf("%s: its %s is exact, covered %v, the end resting on %s; want it resting on %s, the day before, and covered",
					what, d.Day, d.Covered, a.ends[a.endRest].Day, a.ends[0].Day)
			default:
				n++
			}
		}
	}
	return n
}

// sessionOf returns the last session on or before d of those tr prices.
func (tr *truth) sessionOf(t *testing.T, d nytime.Date) nytime.Date {
	i, found := slices.BinarySearch(tr.priced, d)
	if !found {
		i--
	}
	if i < 0 {
		t.Helper()
		t.Fatalf("the truth prices no session on or before %s", d)
	}
	return tr.priced[i]
}

// endOf returns what a held at the end of the day d: its opening holdings
// and what every event booked on or before d moved.
func (a *trueAccount) endOf(d nytime.Date) holdings {
	h := a.opening.clone()
	for _, e := range a.events {
		if e.day <= d {
			h.add(e.moved, 1)
		}
	}
	return h
}

// historyRows counts a's events rendered as History rows that move the
// instrument id and enter what a held at the end of d by the path of an
// anchor fetched at at, by when Schwab posted them: those posted at or
// before at and booked after d, and those posted after at and booked on or
// before d.
func (a *trueAccount) historyRows(at time.Time, d nytime.Date, id string) int64 {
	var n int64
	for _, e := range a.events {
		if e.api || e.moved.micros[id] == 0 {
			continue
		}
		if before := !e.posted.After(at); before && e.day > d || !before && e.day <= d {
			n++
		}
	}
	return n
}

// placedRows counts a's events rendered as History rows that move the
// instrument id and enter what a held at the end of d by the path of an
// anchor fetched at at, by when the posting rule takes each as posted, at
// 16:00 New York on its posted date (D13, as R4 revises it): a row whose
// posting window holds at, which the rule places by assumption, is on the
// path on the side of at that the rule places it, whatever the truth's,
// and any other is on the truth's side, since the truth posts each inside
// its window. A path holds what such a row moved, as the store reads it,
// on the side that the rule places it, so that a holding that it rebuilds
// may be what History's four places of these rows hide.
func (a *trueAccount) placedRows(t *testing.T, at time.Time, d nytime.Date, id string) int64 {
	var n int64
	for _, e := range a.events {
		if e.api || e.moved.micros[id] == 0 {
			continue
		}
		posted, err := clock(e.dated, 16)
		if err != nil {
			t.Helper()
			t.Fatal(err)
		}
		if before := !posted.After(at); before && e.day > d || !before && e.day <= d {
			n++
		}
	}
	return n
}

// weak reports whether api_file alone covers the day d of a.
func (a *trueAccount) weak(d nytime.Date) bool {
	weak := false
	for _, c := range a.coverage {
		if c.From <= d && d <= c.To {
			switch c.Source {
			case sourceAPI, sourceFile:
				return false
			case sourceAPIFile:
				weak = true
			}
		}
	}
	return weak
}

// seriesOf returns o's series of the account of the id.
func seriesOf(t *testing.T, o *outcome, id int64) AccountSeries {
	t.Helper()
	for _, as := range o.series.Accounts {
		if as.AccountID == id {
			return as
		}
	}
	t.Fatalf("the series holds no account %d", id)
	return AccountSeries{}
}

// ceilCents returns micros millionths at price, in dollars a unit, in
// cents, rounded up.
func ceilCents(micros int64, price *big.Rat) int64 {
	r := new(big.Rat).Mul(price, big.NewRat(micros, 10_000))
	q, m := new(big.Int).QuoRem(r.Num(), r.Denom(), new(big.Int))
	if m.Sign() > 0 {
		q.Add(q, big.NewInt(1))
	}
	return q.Int64()
}

// checkTruth checks each exact and rebuilt day of o's series, what the
// engine makes of tr rendered and perturbed by what ("" for none), against
// tr. Its path rests on the rows of days that a carrier covers only: the
// days it crosses, and, from an anchor taken on a session's day from
// 04:00, before the session opened, every day after the day to that one,
// whose rows posted before the fetch the anchor holds. An exact day's
// anchor was taken outside a session, and stands for the day's last
// session. An exact or rebuilt day is noted history_not_established when
// its path crosses a day that api_file alone covers, and only then. Each
// holding that it prices is priced by the close of the day's last session,
// never another's, as the basis read of the stock's prices would serve it,
// the truth's, divided by the ratio of a split that the read holds of a
// session before the split's ex-date, times B of the truth (truth.basis);
// or, times 1, on a day that an anchor stands for, of a session that the
// read served no close above 0 of, of a fund whose closes are not
// verified, or of an instrument that takes no close, by the anchor's mark:
// the market values of its positions of it, each to the cent, over their
// quantity; or, the money market fund, by its unit, 1, and the security
// delisted, from the day it was delisted, by a unit of 0 from the key of
// your decision. A day of a CASH account is noted negative_cash when its
// cash is below 0, and only then.
//
// Its holdings are what the account held at the end of the day, each
// instrument within 50 millionths for each History row of it on the path
// from the day's anchor; its cash the truth's, off by what the anchor's
// cash is off; it holds nothing that the truth's closes, or an anchor's
// mark, do not price, of which the truth holds as little, an option among
// them; and its value the truth's at the prices of the day, the
// close and B, or the mark, that price the holding as the truth would, off
// by as much, and within those bounds, each rounded up to the cent; an
// exact day's to the cent when its window, the rows posted between its
// anchor's fetch and its end, holds no History row of a stock. A holding
// that the day takes as 0, noted dust, is within those bounds of 0 as the
// path rebuilt it, and its note names that many History rows; it is held
// to the truth as the path rebuilt it, since the truth may be up to twice
// the bounds from 0, as a few partial sales by History rows leave it. A
// day whose anchor misplaces a row is held to the truth as well: the
// doubts of R4, posting_assumed, which no stretch settles when the anchor
// misplaces it, leave such a day to no path.
//
// It returns how many days it held to the truth, and how many of those
// days stand on an anchor that holds a row booked after its market date.
func checkTruth(t *testing.T, tr *truth, o *outcome, what string) (n, later int) {
	t.Helper()
	return checkTruthBut(t, tr, o, what, nil)
}

// checkTruthBut checks the days of o against tr as checkTruth does, but the
// days that skip says to skip, by account id and day; nil for none. A day
// that your decision of the account's start or end gives is exact and 0,
// and the truth held nothing then.
func checkTruthBut(t *testing.T, tr *truth, o *outcome, what string, skip func(int64, nytime.Date) bool) (n, later int) {
	t.Helper()
	if what != "" {
		checkSeries(t, o, what)
		what += ": "
	}
	for _, as := range o.series.Accounts {
		ta, a := tr.byID(as.AccountID), o.accounts[as.AccountID]
		runs := carried(o, as.AccountID)
		// offs are what each anchor's cash is off by, and throughs the last
		// day whose rows each may hold.
		offs, throughs := map[*anchor]int64{}, map[*anchor]nytime.Date{}
		for _, x := range a.chain {
			offs[x], throughs[x] = x.held.cash-ta.heldAt(x.FetchedAt).cash, heldThrough(t, x.FetchedAt)
		}
		// ended is what the account held at the end of each day in turn,
		// its events being in order of day, and next the first event that it
		// does not hold yet.
		ended, next := ta.opening.clone(), 0
		if !slices.IsSortedFunc(ta.events, func(x, y *event) int { return cmp.Compare(x.day, y.day) }) {
			t.Fatalf("account %d's events are not in order of day", ta.id)
		}
		for _, day := range as.Days {
			for ; next < len(ta.events) && ta.events[next].day <= day.Day; next++ {
				ended.add(ta.events[next].moved, 1)
			}
			if day.Mark == Missing || skip != nil && skip(as.AccountID, day.Day) {
				continue
			}
			if day.Path == pathStart || day.Path == pathEnd {
				// A day that your decision of the account's start or end gives
				// holds nothing, and the truth held nothing then.
				if day.Mark != Exact || *day.Cents != 0 || *day.CashCents != 0 || len(day.Holdings) > 0 || !ended.equal(holdings{}) {
					t.Errorf("%saccount %d's %s, %s %s, worth %s, holds %+v; the truth held %+v", what, ta.id, day.Day, day.Mark, day.Path,
						worth(day.Cents), day.Holdings, ended)
				}
				n++
				continue
			}
			x := anchorOf(t, a, day.Anchor)
			// The days whose rows the path takes are from from to to, none when
			// to is before from.
			through, session := throughs[x], tr.sessionOf(t, day.Day)
			from, to := mustDays(t, day.Day, 1), through
			switch day.Path {
			case pathAt:
				if x.InSession || x.MarketDate != session {
					t.Errorf("%saccount %d's %s is exact at %s, of %s, in session %v; want an anchor taken outside a session, of %s",
						what, ta.id, day.Day, x.Snapshot, x.MarketDate, x.InSession, session)
				}
			case pathForward:
				from, to = x.MarketDate, max(day.Day, through)
			}
			if !coversAll(t, runs, from, to) {
				t.Errorf("%saccount %d's %s, %s from %s, rests on the rows of %s to %s, which no carrier covers whole",
					what, ta.id, day.Day, day.Path, day.Anchor, from, to)
			}
			// A day before the account's start, by your decision, which says
			// that no row moved it, is not one of api_file alone, when nothing
			// contradicts the decision.
			crosses := false
			for d := max(from, decidedStart(a)); d <= to; d = mustDays(t, d, 1) {
				crosses = crosses || ta.weak(d)
			}
			if noted := slices.Contains(codes(day.Notes), "history_not_established"); noted != crosses {
				t.Errorf("%saccount %d's %s, %s from %s: noted history_not_established %v, its path crossing a day of api_file alone %v",
					what, ta.id, day.Day, day.Path, day.Anchor, noted, crosses)
			}
			// price is what each stock is worth a share at the end of the day:
			// the anchor's mark of it, when that prices the holding, else the
			// truth's close of the day's last session as the basis read would
			// serve it, times B of the truth, which closeOf works out of a
			// stock when the day needs it, and not again.
			price, basis := map[string]*big.Rat{}, map[string]Ratio{}
			closeOf := func(id string) {
				if _, ok := price[id]; ok || !slices.Contains(tr.ids, id) {
					return
				}
				read := o.input.Prices[id].Basis
				holds := tr.holds(read.Ref, read.AnsweredAt)
				basis[id] = tr.basis(t, ta, id, day.Day, holds)
				price[id] = new(big.Rat).SetFloat64(tr.served(id, session, holds))
				price[id].Mul(price[id], big.NewRat(basis[id].Num, basis[id].Den))
			}
			for _, h := range day.Holdings {
				switch p := h.Price; {
				case p == nil:
					t.Errorf("%saccount %d's %s, %s, holds %s unpriced", what, ta.id, day.Day, day.Mark, h.ID)
				case p.Source == priceClose:
					closeOf(h.ID)
					read := o.input.Prices[h.ID].Basis
					want := tr.served(h.ID, session, tr.holds(read.Ref, read.AnsweredAt))
					if p.Session != session || p.PerUnit != want || p.From != read.Ref || h.Basis != basis[h.ID] {
						t.Errorf("%saccount %d's %s prices %s at %v, the close of %s as %s served it, times %v; want %v, the close of %s as %s served it, times %v",
							what, ta.id, day.Day, h.ID, p.PerUnit, p.Session, p.From, h.Basis, want, session, read.Ref, basis[h.ID])
					}
				case p.Source == priceMark:
					if day.Path != pathAt || p.From != day.Anchor || p.Session != session || h.Basis != (Ratio{1, 1}) {
						t.Errorf("%saccount %d's %s, %s from %s, prices %s by the mark of %s of the session %s, times %v; want its anchor's, of %s, times 1",
							what, ta.id, day.Day, day.Path, day.Anchor, h.ID, p.From, p.Session, h.Basis, session)
						continue
					}
					if v := o.input.Prices[h.ID]; v != nil && h.ID != tr.fund &&
						slices.ContainsFunc(v.Bars, func(b history.PriceBar) bool { return b.Day == session && b.Close > 0 }) {
						t.Errorf("%saccount %d's %s prices %s by the mark of %s, though %s served its close of %s",
							what, ta.id, day.Day, h.ID, p.From, v.Basis.Ref, session)
						continue
					}
					price[h.ID] = markPrice(x, h.ID)
				case p.Source == priceUnit && h.ID == tr.delisted:
					if day.Day < tr.worthless || p.PerUnit != 0 || p.Session != session || p.From != "K:c:"+h.ID || h.Basis != (Ratio{1, 1}) {
						t.Errorf("%saccount %d's %s prices %s at %v a unit from %s, of the session %s, times %v; want 0 from K:c:%s, of %s, times 1, "+
							"from %s, the day it was delisted", what, ta.id, day.Day, h.ID, p.PerUnit, p.From, p.Session, h.Basis, h.ID, session, tr.worthless)
					}
					price[h.ID] = new(big.Rat)
				case p.Source == priceUnit:
					if h.ID != tr.mmf || p.PerUnit != 1 || p.Session != session || h.Basis != (Ratio{1, 1}) {
						t.Errorf("%saccount %d's %s prices %s at %v a unit, of the session %s, times %v; want the money market fund at 1, of %s, times 1",
							what, ta.id, day.Day, h.ID, p.PerUnit, p.Session, h.Basis, session)
					}
					price[h.ID] = big.NewRat(1, 1)
				default:
					t.Errorf("%saccount %d's %s prices %s by its %s", what, ta.id, day.Day, h.ID, p.Source)
				}
			}
			off := offs[x]
			n++
			if slices.ContainsFunc(ta.events, func(e *event) bool { return e.day > x.MarketDate && !e.posted.After(x.FetchedAt) }) {
				later++
			}
			want, got := ended.clone(), holdings{cash: *day.CashCents}
			for _, h := range day.Holdings {
				got.addMicros(h.ID, h.Micros)
			}
			// A holding taken as 0 is within 50 millionths of 0 for each
			// History row of it on the path, as the posting rule places each
			// (placedRows), as its note says, and is held to the truth as the
			// path rebuilt it, and so is its value.
			cents := *day.Cents
			for _, r := range day.Notes {
				if r.Code != "dust" {
					continue
				}
				id := r.IDs[0]
				m, onPath := x.open.micros[id]+a.sums.at(day.Day).micros[id], ta.placedRows(t, x.FetchedAt, day.Day, id)
				note := fmt.Sprintf("a holding of %s %s, within 50 millionths of 0 for each of the %d History rows of it on the path from %s, is taken as 0",
					formatMicros(m), id, onPath, x.Snapshot)
				if abs(m) > historyTolerance*onPath || r.Text != note {
					t.Errorf("%saccount %d's %s takes %s %s as dust, %s from %s, noted %q; its bound is %s, for its %d History rows on the path",
						what, ta.id, day.Day, formatMicros(m), id, day.Path, day.Anchor, r.Text, formatMicros(historyTolerance*onPath), onPath)
				}
				got.addMicros(id, m)
				closeOf(id)
				dust, _ := valueCents(got.micros[id], price[id], Ratio{1, 1})
				cents += dust
			}
			// ids are the truth's stocks and whatever else the day or the
			// truth holds, as an option, which nothing but an anchor's mark
			// prices.
			ids := slices.Clone(tr.ids)
			for _, h := range []holdings{want, got} {
				for _, id := range slices.Sorted(maps.Keys(h.micros)) {
					if !slices.Contains(ids, id) {
						ids = append(ids, id)
					}
				}
			}
			value, slack := want.cash+off, int64(0)
			for _, id := range ids {
				bound := historyTolerance * ta.historyRows(x.FetchedAt, day.Day, id)
				if abs(got.micros[id]-want.micros[id]) > bound {
					t.Errorf("%saccount %d holds %s %s at the end of %s, %s from %s; want %s within %s",
						what, ta.id, formatMicros(got.micros[id]), id, day.Day, day.Path, day.Anchor, formatMicros(want.micros[id]), formatMicros(bound))
				}
				// A stock that neither holds, of no row on the path, adds
				// nothing to the value or its slack, whatever its price.
				if got.micros[id] == 0 && want.micros[id] == 0 && bound == 0 {
					continue
				}
				closeOf(id)
				if price[id] == nil {
					if got.micros[id] != 0 {
						t.Errorf("%saccount %d holds %s %s at the end of %s, %s from %s, which nothing prices",
							what, ta.id, formatMicros(got.micros[id]), id, day.Day, day.Path, day.Anchor)
					}
					continue
				}
				cents, _ := valueCents(want.micros[id], price[id], Ratio{1, 1})
				value += cents
				slack += ceilCents(bound, price[id])
			}
			if got.cash != want.cash+off {
				t.Errorf("%saccount %d holds %s of cash at the end of %s, %s from %s; want %s, the truth's %s and its anchor's %s",
					what, ta.id, formatCents(got.cash), day.Day, day.Path, day.Anchor, formatCents(want.cash+off), formatCents(want.cash), formatCents(off))
			}
			if noted := slices.Contains(codes(day.Notes), "negative_cash"); noted != (ta.cash && got.cash < 0) {
				t.Errorf("%saccount %d's %s, its cash %s, is noted negative_cash %v; it is a CASH account %v", what, ta.id, day.Day, formatCents(got.cash), noted, ta.cash)
			}
			if abs(cents-value) > slack {
				t.Errorf("%saccount %d is worth %s at the end of %s, %s from %s; want %s within %s",
					what, ta.id, formatCents(cents), day.Day, day.Path, day.Anchor, formatCents(value), formatCents(slack))
			}
		}
	}
	return n, later
}

// checkSeries checks what o's series says of its days as a whole, o being
// what the engine makes of a truth rendered and perturbed by what ("" for
// none), and returns how many total days sum the values of two accounts or
// more, how many are missing for an account while another has a value, how
// many issues the series holds, and how many exact days have a window that
// names a row:
//
//   - the total of each day is the sum of the accounts' values, exact when
//     every account is and rebuilt when none is missing (D31); else it is
//     missing, for the one reason account_missing, which names by their
//     refs the accounts that are missing, and no other;
//   - each missing day of an account lies in exactly one run of one of its
//     issues for the cause of each reason that it gives (causeOf), and no
//     issue holds a day that does not give its cause; each issue counts the
//     days of its runs, which are in order, apart and not adjacent, and the
//     days that give its cause alone, and has a fix; and the issues are in
//     order of account, then of the days of their cause alone and of the
//     days, most first;
//   - Schwab's figure stands beside each of an anchor's own days, and no
//     other (a day that your decision of the account's start or end gives
//     is no anchor's own, and a zero anchor has none): of the anchor that
//     stands for it, at, as it does too of a day that a check of its
//     holdings then leaves to no path, or else of the first by fetch of the
//     account's admitted anchors fetched outside a session whose market
//     date is the day's last session, with the anchor's liquidation value; and, on an exact day, the day's value less it,
//     which its parts sum to exactly (§8.3), the closes against Schwab's
//     marks the sum of its instruments' parts and its cash's, and the
//     window 0 when it names no row, and naming the rows that a scan of
//     every counted row finds to enter the day's holdings by the anchor's
//     path (row.enters), in order; and no difference, nor its parts, on
//     any other day.
func checkSeries(t *testing.T, o *outcome, what string) (summed, named, issues, windows int) {
	t.Helper()
	if what != "" {
		what += ": "
	}
	s := o.series
	cal, err := calendar(s.From, s.To)
	if err != nil {
		t.Fatal(err)
	}
	for j, d := range s.Total {
		var missing []string
		mark, sum, valued := Exact, int64(0), 0
		for _, as := range s.Accounts {
			x := as.Days[j]
			switch x.Mark {
			case Missing:
				missing = append(missing, fmt.Sprintf("A%d", as.AccountID))
				continue
			case Rebuilt:
				mark = Rebuilt
			}
			sum += *x.Cents
			valued++
		}
		switch {
		case d.Day != s.Accounts[0].Days[j].Day:
			t.Errorf("%sthe total's day %d is %s, the accounts' %s", what, j, d.Day, s.Accounts[0].Days[j].Day)
		case len(missing) > 0:
			if d.Mark != Missing || d.Cents != nil || len(d.Reasons) != 1 || d.Reasons[0].Code != "account_missing" || !slices.Equal(d.Reasons[0].Refs, missing) {
				t.Errorf("%sthe total of %s is %s %s %v; want missing, account_missing naming %v", what, d.Day, d.Mark, worth(d.Cents), d.Reasons, missing)
			}
			if valued > 0 {
				named++
			}
		case d.Mark != mark || d.Cents == nil || *d.Cents != sum || len(d.Reasons) > 0:
			t.Errorf("%sthe total of %s is %s %s %v; want %s %s, the sum of the accounts' values", what, d.Day, d.Mark, worth(d.Cents), d.Reasons,
				mark, formatCents(sum))
		case valued > 1:
			summed++
		}
	}
	// seen are the accounts whose issues have come.
	seen := map[int64]bool{}
	for k, is := range s.Issues {
		if k > 0 && s.Issues[k-1].AccountID != is.AccountID && seen[is.AccountID] {
			t.Errorf("%saccount %d's issues are not together", what, is.AccountID)
		}
		seen[is.AccountID] = true
	}
	for _, as := range s.Accounts {
		var mine []Issue
		for _, is := range s.Issues {
			if is.AccountID == as.AccountID {
				mine = append(mine, is)
			}
		}
		issues += len(mine)
		// on are the issues, by index in mine, whose runs hold each day.
		on := map[nytime.Date][]int{}
		for k, is := range mine {
			if k > 0 && cmp.Or(cmp.Compare(mine[k-1].Recovers, is.Recovers), cmp.Compare(mine[k-1].Days, is.Days)) < 0 {
				t.Errorf("%saccount %d's issue %s (%d days, %d recovered) comes after %s (%d, %d)", what, as.AccountID, is.Code, is.Days, is.Recovers,
					mine[k-1].Code, mine[k-1].Days, mine[k-1].Recovers)
			}
			days := 0
			for r, run := range is.Runs {
				if run[0] > run[1] || r > 0 && run[0] <= mustDays(t, is.Runs[r-1][1], 1) {
					t.Errorf("%saccount %d's issue %s has the runs %v, not in order, apart and not adjacent", what, as.AccountID, is.Code, is.Runs)
					break
				}
				for d := run[0]; d <= run[1]; d = mustDays(t, d, 1) {
					on[d] = append(on[d], k)
					days++
				}
			}
			if is.Days != days || is.Fix == "" {
				t.Errorf("%saccount %d's issue %s counts %d days, its runs %v hold %d; its fix is %q", what, as.AccountID, is.Code, is.Days, is.Runs, days, is.Fix)
			}
		}
		// cause reports whether the issue at k is of r's cause.
		cause := func(k int, r Reason) bool {
			is := mine[k]
			return causeOf(r) == causeOf(Reason{Code: is.Code, IDs: is.IDs, Refs: is.Refs, Text: is.Text})
		}
		recovers := make([]int, len(mine))
		for _, d := range as.Days {
			if d.Mark != Missing {
				if len(on[d.Day]) > 0 {
					t.Errorf("%saccount %d's %s is %s, and in its issue %s", what, as.AccountID, d.Day, d.Mark, mine[on[d.Day][0]].Code)
				}
				continue
			}
			var reasons []Reason
			for _, r := range d.Reasons {
				if !slices.ContainsFunc(reasons, func(x Reason) bool { return sameReason(x, r) }) {
					reasons = append(reasons, r)
				}
				if n := len(slices.DeleteFunc(slices.Clone(on[d.Day]), func(k int) bool { return !cause(k, r) })); n != 1 {
					t.Errorf("%saccount %d's %s, missing %s, is in %d runs of its issues of that reason's cause", what, as.AccountID, d.Day, r.Code, n)
				}
			}
			for _, k := range on[d.Day] {
				if !slices.ContainsFunc(reasons, func(r Reason) bool { return cause(k, r) }) {
					t.Errorf("%saccount %d's %s is in its issue %s, which is of none of its reasons %v", what, as.AccountID, d.Day, mine[k].Code, codes(d.Reasons))
				}
			}
			// The day's causes are its issues, one for each.
			if len(on[d.Day]) == 1 {
				recovers[on[d.Day][0]]++
			}
		}
		for k, is := range mine {
			if is.Recovers != recovers[k] {
				t.Errorf("%saccount %d's issue %s recovers %d days, want %d", what, as.AccountID, is.Code, is.Recovers, recovers[k])
			}
		}
		for j, d := range as.Days {
			// own is the anchor whose own day it is, "" for none: one that
			// stands for it, though a check of its holdings may leave the day
			// to no path (check), else the first of its market date.
			own := ""
			switch c := cal[j]; {
			case d.Path == pathStart || d.Path == pathEnd:
				// A day that your decision of the account's start or end gives
				// is no anchor's own.
			case d.Path == pathAt:
				own = d.Anchor
			case c.session != "":
				a := o.accounts[as.AccountID]
				if e, _ := a.standing(c); d.Mark == Missing && d.Path == "" && e >= 0 && len(a.inDoubt(a.latest(c.day), c)) == 0 {
					own = a.chain[e].Snapshot
				} else if k := slices.IndexFunc(as.Anchors, func(x Anchor) bool {
					return x.Admitted && !x.InSession && x.Kind == KindSnapshot && x.MarketDate == c.session
				}); k >= 0 {
					own = as.Anchors[k].Snapshot
				}
			}
			f := d.Schwab
			if (own != "") != (f != nil) || f != nil && f.Snapshot != own {
				t.Errorf("%saccount %d's %s, %s from %s, %q's own day, has Schwab's figure %+v", what, as.AccountID, d.Day, d.Path, d.Anchor, own, f)
				continue
			}
			if f == nil {
				continue
			}
			x := anchorOf(t, o.accounts[as.AccountID], own)
			if !f.FetchedAt.Equal(x.FetchedAt) || !sameCents(f.LiquidationCents, x.snap.LiquidationCents) {
				t.Errorf("%saccount %d's %s, %s's own day, has Schwab's figure %+v", what, as.AccountID, d.Day, own, f)
			}
			parts := f.CashCents
			for _, x := range f.Prices {
				parts += x.Cents - x.SchwabCents
			}
			switch {
			case d.Mark != Exact:
				if f.DiffCents != nil || f.PriceCents != 0 || f.WindowCents != 0 || f.Prices != nil || f.CashCents != 0 || f.WindowRefs != nil {
					t.Errorf("%saccount %d's %s, %s, differs from Schwab's figure by %s, of %d and %d, of %v, %d and %v", what, as.AccountID, d.Day, d.Mark,
						worth(f.DiffCents), f.PriceCents, f.WindowCents, f.Prices, f.CashCents, f.WindowRefs)
				}
			case f.DiffCents == nil || *f.DiffCents != *d.Cents-*f.LiquidationCents || *f.DiffCents != f.PriceCents+f.WindowCents ||
				parts != f.PriceCents || len(f.WindowRefs) == 0 && f.WindowCents != 0:
				t.Errorf("%saccount %d's %s, worth %s, differs from Schwab's %s by %s, of %s in prices, %v and %s of cash, and %s in the window %v",
					what, as.AccountID, d.Day, formatCents(*d.Cents), worth(f.LiquidationCents), worth(f.DiffCents), formatCents(f.PriceCents),
					f.Prices, formatCents(f.CashCents), formatCents(f.WindowCents), f.WindowRefs)
			default:
				var window []string
				for _, r := range o.accounts[as.AccountID].rows {
					if r.enters(x, d.Day) {
						window = append(window, r.Ref)
					}
				}
				if !slices.Equal(f.WindowRefs, window) {
					t.Errorf("%saccount %d's %s, at %s, has the window %v; the rows that enter it are %v", what, as.AccountID, d.Day, own, f.WindowRefs, window)
				}
				if len(window) > 0 {
					windows++
				}
			}
		}
	}
	return summed, named, issues, windows
}

// checkDays checks o's days against tr, the truth o is of: each exact and
// rebuilt day against the truth (checkTruth); and, of each account, the
// day before its first covered day empty_before_history when the account
// held nothing before its history and the day's anchor misplaces no row
// and its cash is the truth's, and only then, the days before it
// missing before_history, or not_whole when its coverage leaves out a few
// days, beside the doubts of the rows that the first anchor places by
// assumption (assumedBy), and every day from it on but the days of a
// crossable stretch that does not agree because an anchor misplaces a row,
// which are disagrees, the days of the paths from an anchor that places a
// row by assumption, which no stretch settles (posting_assumed, R4), as the
// stretches say, apart from the engine's verdict (stretchSettled), and,
// when its coverage leaves out a few days, those that the days left out
// cut off, which are not_whole, naming them, and the edit that says
// complete the History file of unknown completeness that covers them, if
// one does; all of them no_anchor when no snapshot of it is admitted. But
// the days before the day that your decision says the account started are
// exact and 0, noted account_start, unless the stretch from its zero anchor
// does not agree because an anchor misplaces a row, which leaves those that
// it stands for disagrees; and those from the day it ended follow that day
// and the day before (follows), each counted when exact, and those from an
// end on the day whose rows emptied the account apart; and the day before
// the end is the same day as the end takes it (D30, revision F2). And by
// design, as the rules of D18 to D28 leave them (liveness): the days that
// hold an instrument that takes no close, an option, a bond or a security
// known by its CUSIP alone, which no anchor stands for, unpriced
// (unanchored), but not those that hold the security delisted from the day
// that your decision says it was worth nothing, which the decision prices
// whether an anchor stands for them or not (revision F3), so that they are
// held to the truth as any other; the days of the money market fund, when
// no admitted anchor holds it, fund_unverified; and the days that one row
// of a pair enters by an anchor's path and the other does not, a sweep and
// its opposite booked on two days (sweep_split) or an exercise and the
// purchase of its shares sessions later (assignment_unaligned). It returns
// what it finds.
func checkDays(t *testing.T, tr *truth, o *outcome) liveness {
	t.Helper()
	var live liveness
	live.held, live.later = checkTruth(t, tr, o, "")
	live.kinds, live.paired = map[string]int{}, map[string]int{}
	for _, as := range o.series.Accounts {
		ta, a := tr.byID(as.AccountID), o.accounts[as.AccountID]
		rows := rowsOf(a)
		first := mustDays(t, tr.from, -8)
		// gapped reports whether r is not_whole, naming the days that ta's
		// coverage leaves out.
		gapped := func(r Reason) bool {
			return r.Code == "not_whole" && ta.gap != (dayRun{}) && strings.Contains(r.Text, "no carrier covers "+ta.gap.String()+",") &&
				(!ta.unknown || strings.Contains(r.Text, "schwabtx edit F… -completeness complete"))
		}
		// assumed reports whether r, a reason of the day d, is posting_assumed
		// of a doubt that the engine leaves unsettled (assumedBy), and checks
		// that no stretch settles it, as the stretches and the rows say
		// (stretchSettled).
		settled := stretchSettled(a)
		assumed := func(d nytime.Date, r Reason) bool {
			if !assumedBy(a, r) {
				return false
			}
			if settled[assumedOf(a, r)] {
				t.Errorf("account %d on %s: missing %v, though a stretch beside %s settles it", ta.id, d, r, r.Refs[0])
			}
			return true
		}
		// disagrees checks r, a reason disagrees of the day d, against the
		// truth: one of the two anchors of its stretch misplaces a row.
		disagrees := func(d nytime.Date, r Reason) {
			x, y := anchorOf(t, a, r.Refs[0]), anchorOf(t, a, r.Refs[1])
			wrongX, _ := ta.misplaced(rows, x.FetchedAt)
			wrongY, _ := ta.misplaced(rows, y.FetchedAt)
			if len(wrongX)+len(wrongY) == 0 {
				t.Errorf("account %d on %s: %v, though neither anchor misplaces a row", ta.id, d, r)
			}
		}
		// The day before the end, which the end may rest on, is the same
		// day, priced alike, whether the series holds it or not.
		if len(a.ends) > 0 {
			if i := slices.IndexFunc(as.Days, func(d Day) bool { return d.Day == a.ends[0].Day }); i >= 0 && !reflect.DeepEqual(as.Days[i], a.ends[0]) {
				t.Errorf("account %d's %s, the day before its end, is %+v in the series, and %+v as the end takes it", ta.id, a.ends[0].Day, as.Days[i], a.ends[0])
			}
		}
		for _, day := range as.Days {
			switch {
			case day.Day < ta.start && day.Mark == Missing && len(day.Reasons) > 0 && !slices.ContainsFunc(day.Reasons, func(r Reason) bool {
				return r.Code != "disagrees" || r.Refs[0] != fmt.Sprintf("A%d:start", ta.id)
			}):
				// The stretch from the zero anchor to the anchor after it is
				// one like any other: when it does not agree, the days of its
				// first anchor, those before the start among them, are
				// missing.
				for _, r := range day.Reasons {
					disagrees(day.Day, r)
				}
			case day.Day < ta.start:
				if day.Mark != Exact || day.Path != pathStart || !slices.Equal(codes(day.Notes), []string{"account_start"}) {
					t.Errorf("account %d on %s, before the day %s that your decision says it started: %s %s %v %v, want exact and 0 from its start",
						ta.id, day.Day, ta.start, day.Mark, day.Path, day.Reasons, day.Notes)
				}
				live.started++
			case ta.end != "" && day.Day >= ta.end:
				// The end stands when the day itself, or the day before when
				// nothing is booked from it, holds nothing; else each day from
				// it is missing, end_not_empty, beside the reasons of the day
				// itself when that is missing.
				if !follows(t, o, ta.id, day) {
					t.Errorf("account %d on %s, from the day %s that your decision says it ended: %s %s %v; the day before and the day itself are %s",
						ta.id, day.Day, ta.end, day.Mark, day.Path, day.Reasons, endsText(a))
				} else if day.Mark == Exact {
					live.ended++
					if !ta.endOf(mustDays(t, ta.end, -1)).equal(holdings{}) {
						live.emptied++
					}
				}
			case len(a.chain) == 0:
				if !slices.Equal(codes(day.Reasons), []string{"no_anchor"}) {
					t.Errorf("account %d, of no admitted snapshot, on %s: %s %v, want missing no_anchor", ta.id, day.Day, day.Mark, day.Reasons)
				}
			case day.Day < first:
				rest := slices.DeleteFunc(slices.Clone(day.Reasons), func(r Reason) bool { return assumed(day.Day, r) })
				if day.Mark != Missing || len(rest) != 1 || rest[0].Code != "before_history" && !gapped(rest[0]) {
					t.Errorf("account %d on %s, before its first covered day's eve: %s %v, want missing before_history", ta.id, day.Day, day.Mark, day.Reasons)
				}
			case day.Mark != Missing:
				// A cent a position off, the cash of an anchor that is its
				// liquidation value less its positions' market values leaves
				// the account holding a few cents before its history.
				x := anchorOf(t, a, day.Anchor)
				if wrong, _ := ta.misplaced(rows, x.FetchedAt); len(wrong) > 0 {
					continue
				}
				startsEmpty := ta.opening.equal(holdings{}) && x.held.cash == ta.heldAt(x.FetchedAt).cash
				if noted := slices.Contains(codes(day.Notes), "empty_before_history"); noted != (day.Day == first && startsEmpty) {
					t.Errorf("account %d on %s: noted empty_before_history %v; it is the eve of its first covered day %v, "+
						"and it held nothing before, %s's cash the truth's, %v", ta.id, day.Day, noted, day.Day == first, x.Snapshot, startsEmpty)
				} else if noted {
					live.empty++
				}
				for _, h := range day.Holdings {
					if k := tr.kindOf(h.ID); k != "" {
						live.kinds[k]++
					}
					if h.ID == tr.delisted && h.Price != nil && h.Price.Source == priceUnit && day.Path != pathAt {
						live.worthless++
					}
				}
			default:
				for _, r := range day.Reasons {
					switch {
					case r.Code == "disagrees":
						disagrees(day.Day, r)
					case slices.Contains([]string{"split_without_row", "basis_mismatch", "price_check_failed"}, r.Code):
						// An account that held the split's stock only before the
						// split needs no credit, and B of its credits leaves what it
						// held then on the old basis, which the split, known from the
						// closes or another account's credit, or a check of a price
						// before it, shows.
						if tr.split == nil || ta.credit != "" || !slices.Equal(r.IDs, []string{tr.split.id}) {
							t.Errorf("account %d on %s: missing %v, though it credits the split, or holds none", ta.id, day.Day, r)
						}
					case r.Code == "split_ratio_unknown":
						// Of a holding of less than a share, more than one ratio
						// fits the credit within History's places; the rows
						// between the anchors either side of it that place it
						// with certainty, when they do not explain what those
						// held of the stock, as an anchor that misplaces a row of
						// it leaves them, give none; and nor does an account none
						// of whose anchors places it so.
						if tr.split == nil || ta.credit == "" {
							t.Errorf("account %d on %s: missing %v, though it credits no split", ta.id, day.Day, r)
							continue
						}
						if abs(ta.endOf(mustDays(t, ta.credit, -1)).micros[tr.split.id]) >= 1_000_000 && !tr.unexplained(ta, a, rows) {
							t.Errorf("account %d on %s: missing %v, though it held a share or more of the split's stock before its credit", ta.id, day.Day, r)
						}
					case r.Code == "fund_unverified" && tr.mmf != "" && slices.Equal(r.IDs, []string{tr.mmf}):
						// A money market fund that no admitted anchor holds is not
						// known to be one.
						if anchored(o, tr.mmf) {
							t.Errorf("account %d on %s: missing %v, though an admitted anchor holds the money market fund", ta.id, day.Day, r)
						}
					case r.Code == "fund_unverified":
						if tr.fund == "" || tr.observed(tr.fund) {
							t.Errorf("account %d on %s: missing %v, though a trade or a snapshot verifies the fund's closes", ta.id, day.Day, r)
						}
					case unanchored(o.input, day, r):
						live.unanchored++
					case r.Code == "sweep_split" || r.Code == "assignment_unaligned":
						// One row of a pair enters the day by an anchor's path and
						// the other not: a sweep and its opposite on two days, or an
						// exercise and the purchase of its shares sessions later.
						if !ta.paired(r.Refs) || !slices.ContainsFunc(a.chain, func(x *anchor) bool {
							return rows[r.Refs[0]].enters(x, day.Day) != rows[r.Refs[1]].enters(x, day.Day)
						}) {
							t.Errorf("account %d on %s: missing %v, though no anchor's path takes one of the two rows and not the other", ta.id, day.Day, r)
						}
						live.paired[r.Code]++
					case assumed(day.Day, r):
					case !gapped(r):
						t.Errorf("account %d on %s: missing %v, want disagrees, or not_whole naming %v", ta.id, day.Day, r, ta.gap)
					}
				}
			}
		}
	}
	return live
}

// liveness is what checkDays finds of a truth's days.
type liveness struct {
	// held are the exact and rebuilt days held to the truth, and later
	// those of them whose anchor holds a row booked after its market date;
	// empty are the accounts whose history starts empty; started the days
	// before an account's start, by your decision, and ended those from its
	// end that it stands by, each exact and 0, and emptied those of them
	// from an end on the day whose rows emptied the account.
	held, later, empty, started, ended, emptied int
	// kinds count the instruments besides plain stocks that the exact and
	// rebuilt days hold, by kind (kindOf), a day once for each; and
	// worthless the rebuilt days that no anchor stands for that hold the
	// security delisted, at 0 by your decision, which alone prices it there.
	kinds     map[string]int
	worthless int
	// unanchored are the days missing for an instrument that takes no close
	// on a day that no anchor stands for, before any day from which your
	// decision says that it was worth nothing; and paired those missing for
	// one row of a pair that enters the day by an anchor's path and the
	// other that does not, by code, sweep_split and assignment_unaligned,
	// which the history as it is draws only as the rows book it, so that the
	// days are missing by design and none would be wrong without the rule:
	// these counts alone, each of which must not be 0, show that the rules
	// still leave them missing.
	unanchored int
	paired     map[string]int
}

// kindOf returns the kind of tr's instrument id besides a plain stock: an
// ETF, the fund, the money market fund, or the kind of one that takes no
// close, as the input gives it; "" for a plain stock.
func (tr *truth) kindOf(id string) string {
	switch {
	case id == tr.etf:
		return "etf"
	case id == tr.fund:
		return "fund"
	case id == tr.mmf:
		return "money market fund"
	case tr.marked[id] != nil:
		return tr.marked[id].v.Kind
	}
	return ""
}

// unanchored reports whether r, a reason of the day d, of an input in, is
// what an instrument that takes no close, an option, a bond or a security
// known by its CUSIP alone, leaves of a day that no anchor stands for: it
// is unpriced, since only an anchor's mark prices it (D25). But from the
// day that your decision says that it was worth nothing, the decision
// prices it, or a contradiction leaves it worthless_contradicted (revision
// F3), so that no day from then is unpriced for it by design.
func unanchored(in *history.ValuationInput, d Day, r Reason) bool {
	if d.Path == "" || d.Path == pathAt || r.Code != "unpriced" || len(r.IDs) != 1 {
		return false
	}
	v := in.Instruments[r.IDs[0]]
	return slices.Contains([]string{"option", "bond", "cusip"}, v.Kind) && (len(v.Worthless) == 0 || d.Day < v.Worthless[0].Day)
}

// follows reports whether d, a day of the account of the id of o, is one
// from the day that your decision says that the account ended, as that day
// and the day before it, its eve, each as the paths give it (endPlaces),
// leave it: exact and 0 when the end may rest on either; else missing,
// end_not_empty, beside the reasons of the day itself when it is missing.
// The end may rest on a day that is exact or rebuilt, at whose end the
// truth held nothing, which holds what the truth held, but for the
// rounding of its anchor's cash, a cent a position of one whose cash is
// its liquidation value less its positions' market values, and after which
// no row booked moved something or is of what the store could not read,
// nor does a snapshot fetched from 00:00 New York of the next day hold
// something. A perturbation that changes those two days changes the days
// from the end so, and is held to them as to any day.
func follows(t *testing.T, o *outcome, id int64, d Day) bool {
	t.Helper()
	a := o.accounts[id]
	if a.End == "" || d.Day < a.End {
		return false
	}
	if len(a.ends) != 2 {
		t.Fatalf("account %d, which your decision says ended on %s, valued to %s: its end placed no days", id, a.End, o.series.To)
	}
	ta := o.truth.byID(id)
	rests := func(e Day) bool {
		if e.Mark == Missing || len(e.Holdings) > 0 || !ta.endOf(e.Day).equal(holdings{}) {
			return false
		}
		slack := int64(0)
		if x := anchorOf(t, a, e.Anchor); x.CashFrom == cashFromLiquidation {
			slack = int64(x.positions)
		}
		if e.CashCents == nil || abs(*e.CashCents) > slack {
			return false
		}
		next := mustDays(t, e.Day, 1)
		at := nyAt(t, next, 0, 0)
		for _, r := range a.rows {
			if r.Day >= next && (!r.moved.equal(holdings{}) || r.unknown()) {
				return false
			}
		}
		return !slices.ContainsFunc(o.input.Snapshots, func(v history.ValSnapshot) bool {
			return v.AccountID == id && !v.FetchedAt.Before(at) && holdsSomething(&v)
		})
	}
	if rests(a.ends[1]) || rests(a.ends[0]) {
		return d.Mark == Exact && d.Path == pathEnd
	}
	if d.Mark != Missing || len(d.Reasons) == 0 || d.Reasons[0].Code != "end_not_empty" {
		return false
	}
	rest := d.Reasons[1:]
	if day := a.ends[1]; day.Mark == Missing {
		if len(rest) < len(day.Reasons) || !reflect.DeepEqual(rest[:len(day.Reasons)], day.Reasons) {
			return false
		}
		rest = rest[len(day.Reasons):]
	}
	return !slices.ContainsFunc(rest, func(r Reason) bool { return r.Code != "end_not_empty" })
}

// endsText writes the two days that a's end may rest on, the day before it
// and the day itself, as the paths give them.
func endsText(a *account) string {
	var parts []string
	for _, e := range a.ends {
		held := []string{worth(e.CashCents) + " of cash"}
		for _, h := range e.Holdings {
			held = append(held, formatMicros(h.Micros)+" "+h.ID)
		}
		parts = append(parts, fmt.Sprintf("%s %s %s from %s %v, holding %s", e.Day, e.Mark, e.Path, e.Anchor, e.Reasons, strings.Join(held, ", ")))
	}
	return strings.Join(parts, "; ")
}

// byDesign reports whether d, a day of an input in, is missing only for
// what the rules leave missing by design on the path that gives it, or
// would: an instrument that takes no close on a day that no anchor stands
// for (unanchored), or one row of a pair that should move the account
// together entering the day by the path and the other not (sweep_split,
// assignment_unaligned). A perturbation that leaves a day to another path
// than the one it had, as when it keeps the anchor that stood for it from
// doing so, leaves such a day as the history as it is would on that path.
func byDesign(in *history.ValuationInput, d Day) bool {
	return d.Mark == Missing && len(d.Reasons) > 0 && !slices.ContainsFunc(d.Reasons, func(r Reason) bool {
		return !unanchored(in, d, r) && r.Code != "sweep_split" && r.Code != "assignment_unaligned"
	})
}

// anchored reports whether an admitted anchor of o, what the engine makes
// of a truth, holds the instrument id.
func anchored(o *outcome, id string) bool {
	for _, a := range o.accounts {
		if slices.ContainsFunc(a.chain, func(x *anchor) bool { return x.held.micros[id] != 0 }) {
			return true
		}
	}
	return false
}

// paired reports whether refs are the refs of a pair of a's events that
// should move it together: a sweep and its opposite, or an option's
// exercise and the purchase of its shares at its strike.
func (a *trueAccount) paired(refs []string) bool {
	if len(refs) != 2 {
		return false
	}
	var x, y *event
	for _, e := range a.events {
		switch e.ref {
		case refs[0]:
			x = e
		case refs[1]:
			y = e
		}
	}
	return x != nil && y != nil && (x.pair == y.ref && y.pair == x.ref || x.kind == "Exercised" && y.kind == "Buy")
}

// assumedBy reports whether r is the reason posting_assumed of an anchor of
// a that places the row it names by assumption, which the engine leaves
// unsettled (doubt.settled): what checkDays holds to the stretches on each
// history as it is (stretchSettled), and the perturbations take as it is.
func assumedBy(a *account, r Reason) bool {
	d := assumedOf(a, r)
	return d != nil && !d.settled
}

// assumedOf returns the doubt of posting_assumed that r names, of an anchor
// of a that places a row by assumption, nil when r names none.
func assumedOf(a *account, r Reason) *doubt {
	if r.Code != "posting_assumed" || len(r.Refs) != 2 {
		return nil
	}
	for _, x := range a.chain {
		if x.Snapshot != r.Refs[0] {
			continue
		}
		if i := slices.IndexFunc(x.doubts, func(d *doubt) bool { return d.r.Ref == r.Refs[1] }); i >= 0 {
			return x.doubts[i]
		}
	}
	return nil
}

// assumedIn reports whether d is missing for a doubt of posting_assumed, of
// an anchor of a that places a row by assumption, which no stretch settles
// (assumedBy), among others: what a perturbation that leaves a stretch
// that settled it uncrossable, or not agreeing, leaves of the days of the
// paths from the anchor, which other paths, broken as they were, may not
// reach.
func assumedIn(a *account, d Day) bool {
	return d.Mark == Missing && slices.ContainsFunc(d.Reasons, func(r Reason) bool { return assumedBy(a, r) })
}

// observed reports whether a trade or a snapshot of tr's accounts holds the
// stock id: what verifies a fund's closes, but for a snapshot refused.
func (tr *truth) observed(id string) bool {
	for _, a := range tr.accounts {
		if slices.ContainsFunc(a.events, func(e *event) bool { return e.price > 0 && e.moved.micros[id] != 0 }) ||
			slices.ContainsFunc(a.snapshots, func(s *trueSnapshot) bool { return s.refuse == "" && a.heldAt(s.at).micros[id] != 0 }) {
			return true
		}
	}
	return false
}

// unexplained reports whether what ta's account, a as the engine works it
// out, its counted rows by ref rows, held of the truth's split's stock
// before and after the History row that credited the split is not known
// by the rows from an anchor: another counted row of the stock is booked
// on the credit's day, which may come before it or after it; none of a's
// anchors places the row with certainty, its fetch outside the row's
// posting window, while what the rows from it give of the stock rests on
// no row in doubt that no stretch settles, as the stretches and the rows
// say (stretchSettled), on no counted row of an unknown quantity of it,
// and on none whose quantity may be restated, which no stretch is taken to
// settle, as account.heldInDoubt takes them: a row of it that the anchor
// places by assumption, or one in doubt or restated that may enter the
// credit's day by the anchor's path; or of those that do, the latest of a
// market date on or before the credit's day and the first after it, the
// rows between them do not explain what they held of the stock. It takes
// no doubt as settled because the engine says so, which would let a doubt
// that the engine wrongly leaves unsettled explain the ratio as unknown.
func (tr *truth) unexplained(ta *trueAccount, a *account, rows map[string]*row) bool {
	i := slices.IndexFunc(ta.events, func(e *event) bool { return e.day == ta.credit && e.moved.micros[tr.split.id] != 0 && !e.api })
	r, id := rows[ta.events[i].ref], tr.split.id
	settled := stretchSettled(a)
	// doubted reports whether what the rows from x give of the stock on the
	// credit's day rests on a row in doubt that no stretch settles, or on
	// one of an unknown quantity of it.
	doubted := func(x *anchor) bool {
		for _, d := range x.doubts {
			if !settled[d] && (d.r.moved.micros[id] != 0 || slices.Contains(d.r.idsUnknown, id)) {
				return true
			}
		}
		for _, d := range a.doubts {
			if !settled[d] && (d.r.moved.micros[id] != 0 || d.alt.micros[id] != 0 || slices.Contains(d.r.idsUnknown, id)) && d.r.mayEnter(x, ta.credit) {
				return true
			}
		}
		for _, d := range a.restated {
			if !settled[d] && d.r.moved.micros[id] != 0 && d.r.mayEnter(x, ta.credit) {
				return true
			}
		}
		return slices.ContainsFunc(a.unknown, func(u *row) bool { return slices.Contains(u.idsUnknown, id) && u.mayEnter(x, ta.credit) })
	}
	// A row of the stock booked on the credit's day besides it may come
	// before it or after it, since a History row has no time, which leaves
	// what the account held just before it and just after it not known.
	if slices.ContainsFunc(a.rows, func(o *row) bool { return o != r && o.Day == ta.credit && o.moved.micros[id] != 0 }) {
		return true
	}
	var before, after *anchor
	for _, x := range a.chain {
		switch {
		case slices.Contains(x.assumed, r) || doubted(x):
		case x.MarketDate <= ta.credit:
			before = x
		case after == nil:
			after = x
		}
	}
	return before == nil && after == nil || before != nil && after != nil && !a.explains(before, after, id)
}

// rebased counts the exact and rebuilt days of o that hold a stock priced
// by a close times a B that is not 1.
func rebased(o *outcome) int {
	n := 0
	for _, as := range o.series.Accounts {
		for _, d := range as.Days {
			if d.Mark != Missing && slices.ContainsFunc(d.Holdings, func(h Holding) bool { return h.Price != nil && h.Basis != (Ratio{1, 1}) }) {
				n++
			}
		}
	}
	return n
}

// withReads returns tr rendered with the read of its split's stock answered
// before Schwab applied the split, beside the read after it, which shows
// the split against it, when before says so, and without it otherwise. It
// renders a copy of tr whose split says so, so that tr, which other checks
// of its seed read meanwhile, does not change.
func (tr *truth) withReads(t *testing.T, before bool) *history.ValuationInput {
	t.Helper()
	c, sp := *tr, *tr.split
	sp.twoReads, c.split = before, &sp
	return c.render(t)
}

// dropCredit drops, each in turn, the credit row of the truth's split of
// each account that has one, of tr rendered with the read of the split's
// stock answered before Schwab applied the split, so that the split of the
// closes from it to the read after shows the split (D22). It checks the
// days against those of tr so rendered: no day is wrong; each day of the
// account that becomes missing names split_without_row, basis_mismatch,
// price_check_failed, disagrees of a stretch whose rows lack the credit,
// negative_holding of a path that carries the old quantity past the split
// into sales of the new, or posting_assumed of an anchor that such a
// stretch no longer settles; and every day of the other accounts is as it
// was, but for days that become missing split_without_row, of an account
// that holds no credit of the split, since the credit narrowed the days
// that the split may take effect on. It checks the days of the store
// without the credit and without the read of the split's stock too against
// the truth, when another account's credit of the split is left, which
// tells of it with no close: a path forward from an anchor before the split
// that a sale of the new shares takes to none, while the account still
// held some, is in doubt (account.emptyIn); with no such credit, nothing
// tells of the split. And it checks the days of the store without the
// credit whose last snapshot of the account is the first fetched after the
// credit's day had ended, as of a history that ends there, against the
// truth: the path forward from it, which may lack the credit, then meets
// no later anchor whose stretch from it the credit's absence makes
// disagree. It returns how many days become missing.
func dropCredit(t *testing.T, tr *truth) int {
	t.Helper()
	if tr.split == nil {
		return 0
	}
	o := outcomeOf(t, tr, tr.withReads(t, true))
	// credited returns the index of the event of ta that credits the split, -1
	// for none.
	credited := func(ta *trueAccount) int {
		if ta.credit == "" {
			return -1
		}
		return slices.IndexFunc(ta.events, func(e *event) bool { return e.day == ta.credit && e.moved.micros[tr.split.id] != 0 && !e.api })
	}
	n := 0
	for _, ta := range tr.accounts {
		i := credited(ta)
		if i < 0 {
			continue
		}
		ref := ta.events[i].ref
		in := tr.withReads(t, true)
		in.Rows = slices.DeleteFunc(in.Rows, func(x history.ValRow) bool { return x.AccountID == ta.id && x.Ref == ref })
		after := outcomeOf(t, tr, in)
		what := ref + ", the credit of the split, dropped"
		checkTruth(t, tr, after, what)
		if slices.ContainsFunc(tr.accounts, func(other *trueAccount) bool { return other != ta && credited(other) >= 0 }) {
			bare := *in
			bare.Prices = maps.Clone(in.Prices)
			bare.Prices[tr.split.id] = &history.ValPrices{}
			checkTruth(t, tr, outcomeOf(t, tr, &bare), fmt.Sprintf("%s, and %s unread", what, tr.split.id))
		}
		for _, as := range o.series.Accounts {
			now := seriesOf(t, after, as.AccountID)
			for k, was := range as.Days {
				d := now.Days[k]
				if follows(t, after, as.AccountID, d) {
					continue
				}
				switch {
				case as.AccountID != ta.id:
					// The credits of the split narrow the days that it may take
					// effect on, which another account that holds no credit of it
					// takes its days before as of the old basis from.
					if (d.Mark != was.Mark || !sameCents(d.Cents, was.Cents)) &&
						(d.Mark != Missing || !slices.ContainsFunc(d.Reasons, func(r Reason) bool { return r.Code == "split_without_row" })) {
						t.Errorf("%s: account %d's %s is %s %v, was %s %v", what, as.AccountID, d.Day, d.Mark, d.Cents, was.Mark, was.Cents)
					}
				case was.Mark != Missing && d.Mark == Missing:
					n++
					if !slices.ContainsFunc(d.Reasons, func(r Reason) bool {
						return slices.Contains([]string{"split_without_row", "basis_mismatch", "price_check_failed", "disagrees", "negative_holding"}, r.Code)
					}) && !assumedIn(after.accounts[as.AccountID], d) && !byDesign(after.input, d) {
						t.Errorf("%s: account %d's %s becomes missing %v", what, as.AccountID, d.Day, d.Reasons)
					}
				}
			}
		}
		end, err := clock(ta.credit, 24)
		if err != nil {
			t.Fatal(err)
		}
		if k := slices.IndexFunc(ta.snapshots, func(s *trueSnapshot) bool { return !s.at.Before(end) }); k >= 0 {
			last := ta.snapshots[k]
			in.Snapshots = slices.DeleteFunc(in.Snapshots, func(s history.ValSnapshot) bool { return s.AccountID == ta.id && s.FetchedAt.After(last.at) })
			checkTruth(t, tr, outcomeOf(t, tr, in), fmt.Sprintf("%s, and the account's snapshots after %s", what, last.ref))
		}
	}
	return n
}

// beforeOnly gives the store of tr only a read of its split's stock
// answered before Schwab applied the split, which lacks it, each in turn:
// the read of its whole days; and one that asked for the days from the
// session that it was answered on only, which serves no close of a session
// before the window of a credit of the split, so that no check of a price
// before it shows whether the read holds the split. It checks the days
// against o, what the engine makes of tr: no day is wrong; and each day
// that becomes missing is split_not_in_prices, when nothing shows whether
// the read holds the split of an account's credit, or of a day from the
// credit's window on when a check shows the read to lack it, since the
// read may serve the closes from the ex-date on on the new basis;
// no_price_read, of a session that the read did not serve;
// split_ratio_unknown, of a credit of less than a share that more than one
// ratio fits, which the split of the closes gave its ratio; or
// split_without_row, of an account that credits no split, since the split
// of the closes from the read before to the read after, when the read
// before served the ex-date, narrows the days that the split may take
// effect on to that date, more than another account's credit does. It
// returns how many days are split_not_in_prices, and how many of an account
// whose credit's split a check before its window shows the read to lack are
// priced, those before the window, at B 1.
func beforeOnly(t *testing.T, tr *truth, o *outcome) (missing, lacked int) {
	t.Helper()
	sp := tr.split
	if sp == nil {
		return 0, 0
	}
	ref, i := fmt.Sprintf("P%d", len(tr.ids)+1), slices.Index(tr.ids, sp.id)
	for _, first := range []nytime.Date{mustDays(t, tr.from, -14), nytime.DateOf(sp.before)} {
		in := tr.render(t)
		in.Prices[sp.id] = tr.readFrom(t, ref, sp.id, first, sp.before)
		after := outcomeOf(t, tr, in)
		what := fmt.Sprintf("only %s's read before Schwab applied its split, of %s on, not P%d", sp.id, first, i+1)
		checkTruth(t, tr, after, what)
		for _, as := range o.series.Accounts {
			now, allowed := seriesOf(t, after, as.AccountID), []string{"split_not_in_prices", "no_price_read", "split_ratio_unknown"}
			if tr.byID(as.AccountID).credit == "" {
				allowed = append(allowed, "split_without_row")
			}
			lacking := slices.ContainsFunc(now.Splits, func(s Split) bool { return s.ID == sp.id && s.Credit != "" && !s.Applied })
			for k, was := range as.Days {
				d := now.Days[k]
				if follows(t, after, as.AccountID, d) {
					continue
				}
				if d.Mark != Missing {
					if h := heldOn(d, sp.id); lacking && h != nil && h.Price != nil && h.Price.Source == priceClose {
						lacked++
					}
					continue
				}
				if slices.ContainsFunc(d.Reasons, func(r Reason) bool { return r.Code == "split_not_in_prices" }) {
					missing++
				}
				if was.Mark != Missing && slices.ContainsFunc(d.Reasons, func(r Reason) bool {
					return !slices.Contains(allowed, r.Code) || !slices.Equal(r.IDs, []string{sp.id})
				}) {
					t.Errorf("%s: account %d's %s becomes missing %v", what, as.AccountID, d.Day, d.Reasons)
				}
			}
		}
	}
	return missing, lacked
}

// undoSplit gives the store of tr three reads of its split's stock: the
// read answered before Schwab applied the split, which lacks it; the read
// answered after tr's last day, which holds it; and, the basis read, one
// answered a day later that serves every close as it happened, as if
// Schwab had undone the split, which changes the closes before the
// ex-date back by the inverse of its ratio (D22.1). It checks the days
// against o, what the engine makes of tr: no day is wrong; each day of an
// account that credits the split that holds the stock is missing
// split_not_in_prices of it, since whether the basis read holds the split
// is not known; each other day that becomes missing is so for a reason of
// the stock, split_without_row, basis_mismatch or price_check_failed; and a
// day that holds no stock of it is as it was, but that one whose path may
// have held some of it when a credit of a split was booked may become
// missing, or valued, as the cuts of the split that the reads now show, a
// split of the inverse ratio, leave in doubt that it held none (emptied). It returns how many days are missing
// split_not_in_prices.
func undoSplit(t *testing.T, tr *truth, o *outcome) int {
	t.Helper()
	if tr.split == nil {
		return 0
	}
	// A copy of tr whose split is undone, so that tr, which other checks of
	// its seed read meanwhile, does not change.
	c, sp := *tr, *tr.split
	tr = &c
	tr.split = &sp
	ref, answered := fmt.Sprintf("P%d", len(tr.ids)+2), tr.answered(t)
	sp.undone = ref
	in := tr.render(t)
	in.Prices[sp.id] = revised(tr.readAt(t, fmt.Sprintf("P%d", len(tr.ids)+1), sp.id, sp.before),
		tr.readAt(t, fmt.Sprintf("P%d", slices.Index(tr.ids, sp.id)+1), sp.id, answered), tr.readAt(t, ref, sp.id, answered.Add(24*time.Hour)))
	after := outcomeOf(t, tr, in)
	what := fmt.Sprintf("%s's split undone by %s, its basis read", sp.id, ref)
	checkTruth(t, tr, after, what)
	n := 0
	for _, as := range o.series.Accounts {
		ta, now := tr.byID(as.AccountID), seriesOf(t, after, as.AccountID)
		for k, was := range as.Days {
			d := now.Days[k]
			if follows(t, after, as.AccountID, d) {
				continue
			}
			switch {
			case heldOn(d, sp.id) == nil:
				if (d.Mark != was.Mark || !sameCents(d.Cents, was.Cents)) && !emptied(t, after, as.AccountID, d, sp.id) && !emptied(t, o, as.AccountID, was, sp.id) {
					t.Errorf("%s: account %d's %s, which holds none of it, is %s %v, was %s %v", what, as.AccountID, d.Day, d.Mark, d.Cents, was.Mark, was.Cents)
				}
			case ta.credit != "":
				n++
				if d.Mark != Missing || !slices.ContainsFunc(d.Reasons, func(r Reason) bool {
					return r.Code == "split_not_in_prices" && slices.Equal(r.IDs, []string{sp.id})
				}) {
					t.Errorf("%s: account %d's %s, which credits the split, is %s %v; want missing split_not_in_prices", what, as.AccountID, d.Day, d.Mark, d.Reasons)
				}
			case d.Mark == Missing && was.Mark != Missing && slices.ContainsFunc(d.Reasons, func(r Reason) bool {
				return !slices.Contains([]string{"split_without_row", "basis_mismatch", "price_check_failed"}, r.Code) || !slices.Equal(r.IDs, []string{sp.id})
			}):
				t.Errorf("%s: account %d's %s becomes missing %v", what, as.AccountID, d.Day, d.Reasons)
			}
		}
	}
	return n
}

// reusedTicker gives the read of a stock of tr, but the split's and the
// fund, the closes of another company that used its ticker, 3.7 times its
// own on every session, when every account that holds it on a day of o,
// what the engine makes of tr, holds a check of it: an admitted anchor that
// holds it, or a trade of it. It checks the days: no day is wrong, priced
// by the other company's closes; and each day that held it priced is
// missing, price_check_failed or basis_mismatch of it. It returns how many
// days become missing.
func reusedTicker(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) int {
	t.Helper()
	var ids []string
	for _, id := range tr.ids {
		if id == tr.fund || tr.split != nil && id == tr.split.id {
			continue
		}
		checked := true
		for _, as := range o.series.Accounts {
			a := o.accounts[as.AccountID]
			holds := slices.ContainsFunc(as.Days, func(d Day) bool { return heldOn(d, id) != nil })
			seen := slices.ContainsFunc(a.chain, func(x *anchor) bool { return x.held.micros[id] != 0 }) ||
				slices.ContainsFunc(a.rows, func(r *row) bool {
					return slices.ContainsFunc(r.Moves, func(m history.ValMove) bool { return m.Instrument == id && m.Price != nil })
				})
			checked = checked && (!holds || seen)
		}
		if checked {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return 0
	}
	id := ids[rnd.IntN(len(ids))]
	in := tr.render(t)
	v := *in.Prices[id]
	v.Bars = slices.Clone(v.Bars)
	for k := range v.Bars {
		v.Bars[k].Close *= 3.7
	}
	in.Prices[id] = &v
	after := outcomeOf(t, tr, in)
	what := id + "'s ticker of another company, its closes 3.7 times"
	checkTruth(t, tr, after, what)
	n := 0
	for _, as := range o.series.Accounts {
		now := seriesOf(t, after, as.AccountID)
		for k, was := range as.Days {
			if d := now.Days[k]; was.Mark != Missing && heldOn(was, id) != nil {
				n++
				if !onlyReasons(d, "price_check_failed", id) && !onlyReasons(d, "basis_mismatch", id) {
					t.Errorf("%s: account %d's %s is %s %v; want missing, its checks failing", what, as.AccountID, d.Day, d.Mark, d.Reasons)
				}
			}
		}
	}
	return n
}

// fundOff gives the read of tr's fund, when a trade of it verifies its
// closes, closes a cent above its net asset value on every session, more
// than half a cent a share from every trade of it, and checks the days: no
// day is wrong; and each day that held the fund priced by a close is
// missing, fund_unverified of it alone, but a day that an anchor holding it
// stands for, which its mark prices, or leaves missing, zero_mark, when it
// values a few millionths of a share at 0. It returns how many days become
// missing.
func fundOff(t *testing.T, tr *truth, o *outcome) int {
	t.Helper()
	traded := slices.ContainsFunc(tr.accounts, func(a *trueAccount) bool {
		return slices.ContainsFunc(a.events, func(e *event) bool { return e.price > 0 && e.moved.micros[tr.fund] != 0 })
	})
	if tr.fund == "" || !traded {
		return 0
	}
	in := tr.render(t)
	v := *in.Prices[tr.fund]
	v.Bars = slices.Clone(v.Bars)
	for k := range v.Bars {
		v.Bars[k].Close += 0.01
	}
	in.Prices[tr.fund] = &v
	after := outcomeOf(t, tr, in)
	what := tr.fund + "'s closes a cent above its net asset value"
	checkTruth(t, tr, after, what)
	n := 0
	for _, as := range o.series.Accounts {
		now := seriesOf(t, after, as.AccountID)
		for k, was := range as.Days {
			d := now.Days[k]
			if h := heldOn(was, tr.fund); was.Mark == Missing || h == nil || h.Price == nil || h.Price.Source != priceClose {
				continue
			}
			if p := heldOn(d, tr.fund).Price; d.Mark != Missing && (p == nil || p.Source != priceMark) {
				t.Errorf("%s: account %d's %s is %s, %s priced %+v; want its mark, or missing fund_unverified", what, as.AccountID, d.Day, d.Mark, tr.fund, p)
			} else if d.Mark == Missing {
				n++
				if !onlyReasons(d, "fund_unverified", tr.fund) && (d.Path != pathAt || !onlyReasons(d, "zero_mark", tr.fund)) {
					t.Errorf("%s: account %d's %s is missing %v; want fund_unverified of %s, or its anchor's mark of 0", what, as.AccountID, d.Day, d.Reasons, tr.fund)
				}
			}
		}
	}
	return n
}

// cutCoverage leaves a few days of an account of tr whose coverage leaves
// out none, o being what the engine makes of it, out of its coverage, or
// covers them by a History file of the source alone, file_unknown, of
// unknown completeness, or file_filtered, filtered by type or symbol (R5);
// "" for none. It checks the days: no day is wrong; each day that becomes
// missing is not_whole, naming them, but those before the account's start,
// by your decision, which covers them, and, of such a file, the edit that
// says the file complete, or posting_assumed of an anchor that a stretch
// over them no longer settles, or, of a day whose path now may have held
// some of a stock that it holds none of when a credit of a split of it was
// booked, split_without_row or adjustment_unknown of it alone (emptied);
// and no day among them but the last, whose end a path back from a later
// anchor may reach (D16), that no anchor stands for is rebuilt. It draws
// up to three such runs, in turn, until one cuts off a day, and returns how
// many days that one cuts off.
func cutCoverage(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome, source string) int {
	t.Helper()
	var whole []*trueAccount
	for _, ta := range tr.accounts {
		if ta.gap == (dayRun{}) {
			whole = append(whole, ta)
		}
	}
	n := 0
	for range 3 {
		if len(whole) == 0 || n > 0 {
			break
		}
		n = cutRun(t, rnd, tr, o, whole[rnd.IntN(len(whole))], source)
	}
	return n
}

// cutRun leaves a few days of ta, an account of tr whose coverage leaves
// out none, out of its coverage, as cutCoverage says, and returns how many
// days they cut off.
func cutRun(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome, ta *trueAccount, source string) int {
	t.Helper()
	start := mustDays(t, tr.from, rnd.IntN(30))
	g := dayRun{start, mustDays(t, start, rnd.IntN(4))}
	in := tr.render(t)
	in.Coverage = uncover(t, in.Coverage, ta.id, g)
	what := fmt.Sprintf("%v left out of account %d's coverage", g, ta.id)
	// file is what not_whole says of the file that covers them, if one does.
	file := ""
	switch source {
	case sourceFileUnknown:
		what += ", which a History file of unknown completeness covers"
		file = "History files whose completeness nothing established cover"
	case sourceFileFiltered:
		what += ", which a History file filtered by type or symbol covers"
		file = "History files filtered by type or symbol cover"
	}
	if source != "" {
		in.Coverage = append(in.Coverage, history.ExportCoverage{
			AccountID: ta.id, Account: fmt.Sprintf("...%03d", ta.id), Source: source, From: g.From, To: g.To,
		})
	}
	after := outcomeOf(t, tr, in)
	checkTruth(t, tr, after, what)
	// Your decision that the account started on a day covers the days
	// before it, which the run then leaves in.
	left := g
	left.From = max(left.From, decidedStart(after.accounts[ta.id]))
	before, now := seriesOf(t, o, ta.id), seriesOf(t, after, ta.id)
	n := 0
	for i, d := range now.Days {
		if follows(t, after, ta.id, d) {
			continue
		}
		if before.Days[i].Mark != Missing && d.Mark == Missing {
			n++
			if !slices.ContainsFunc(d.Reasons, func(r Reason) bool {
				return r.Code == "not_whole" && strings.Contains(r.Text, "no carrier covers "+left.String()+",") &&
					(file == "" || strings.Contains(r.Text, file) && strings.Contains(r.Text, "schwabtx edit F… -completeness complete"))
			}) && !assumedIn(after.accounts[ta.id], d) && !byDesign(after.input, d) && !slices.ContainsFunc(tr.ids, func(id string) bool { return emptied(t, after, ta.id, d, id) }) {
				t.Errorf("%s: %s becomes missing, %v, without not_whole naming them", what, d.Day, d.Reasons)
			}
		}
		if g.From <= d.Day && d.Day < g.To && d.Mark == Rebuilt {
			t.Errorf("%s: %s, which no anchor stands for, is rebuilt %s from %s", what, d.Day, d.Path, d.Anchor)
		}
	}
	return n
}

// dropInside drops, each in turn, rows of tr, o being what the engine makes
// of it, each posted between the anchors of a crossable stretch that
// agrees, placed by neither by assumption and booked on or after the
// first's market date, but a split's credit, which dropCredit drops, and a
// row of an option, whose end's sign follows its opening row (perturb): up
// to three drawn at random, and every one between two anchors of one market
// date, such as interest posted at 21:00 between snapshots taken at 20:30
// and at 00:05; the opposite of a dropped sweep is then flagged
// unpaired_sweep, as the store flags a sweep without its opposite. It
// checks the days: no other day's mark, cash or value changes, but that the
// days that a path took one row of a pair of D28 on without the other, the
// dropped row, missing sweep_split or assignment_unaligned, are left to the
// paths that reach them now, held to the truth, and the days that the
// opposite of a dropped sweep enters may be missing sweep_unpaired (D27),
// and that a row of the split's stock may leave the split's ratio not known
// (split_ratio_unknown), and whether the basis read holds a split of the
// closes whose ratio the credit's rows then do not fit
// (split_not_in_prices, basisOfSplit), and that a stretch that no longer
// settles the rows that its anchors place by assumption leaves the days of
// the paths from them missing, posting_assumed, or to another anchor or
// path, held to the truth; and when the stretch shows it, every day from
// the first anchor's market date, a zero anchor's among them, whose days
// before the account's start your decision does not take from the stretch,
// to the day before the last day whose rows the second may hold, the day it
// was taken when that was from 04:00 before a session opened, and, when the
// first was taken outside a session, every day that it would stand for,
// which, when the two anchors are of one market date, as one taken at 16:05
// on Friday and one at 00:05 on Saturday, the second would stand for too,
// is missing, disagrees, naming the stretch among any others that do not
// agree, and no day is wrong. Of those days, the ones before the account's
// start, by your decision, are missing only when the first anchor is its
// zero anchor: no later stretch holds them in doubt, though the first
// anchor's days reach back before the start, as those of one taken on a
// Monday before the session opened do to the Friday before, when the
// account started on the Sunday; they are exact and 0 still. A drop that
// leaves what the stretch's rows do not explain within its tolerance, as
// of a few millionths, shows nowhere, and leaves its days off by as much,
// which alone are not held to the truth. It returns how many days the drops
// make missing.
func dropInside(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) int {
	t.Helper()
	type target struct {
		account int64
		k       int
		ref     string
	}
	// targets are the rows that may be dropped, and shared those of them
	// between two anchors of one market date.
	var targets, shared []target
	for _, ta := range tr.accounts {
		a := o.accounts[ta.id]
		for k, s := range a.stretches {
			x, y := a.chain[k], a.chain[k+1]
			if !s.Crossable || !s.Agrees {
				continue
			}
			for _, r := range a.postedIn(x, y) {
				option := slices.ContainsFunc(r.Moves, func(m history.ValMove) bool { return o.input.Instruments[m.Instrument].Kind == "option" })
				if r.Day >= x.MarketDate && !slices.Contains(x.assumed, r) && !slices.Contains(y.assumed, r) && !slices.Contains(splitActions, strings.ToLower(r.Kind)) &&
					!option {
					targets = append(targets, target{ta.id, k, r.Ref})
					if x.MarketDate == y.MarketDate {
						shared = append(shared, target{ta.id, k, r.Ref})
					}
				}
			}
		}
	}
	rnd.Shuffle(len(targets), func(i, j int) { targets[i], targets[j] = targets[j], targets[i] })
	targets = targets[:min(3, len(targets))]
	for _, x := range shared {
		if !slices.Contains(targets, x) {
			targets = append(targets, x)
		}
	}
	n := 0
	for _, at := range targets {
		in := tr.render(t)
		dropped := in.Rows[slices.IndexFunc(in.Rows, func(x history.ValRow) bool { return x.AccountID == at.account && x.Ref == at.ref })]
		split := tr.split != nil && slices.ContainsFunc(dropped.Moves, func(m history.ValMove) bool { return m.Instrument == tr.split.id })
		in.Rows = slices.DeleteFunc(in.Rows, func(x history.ValRow) bool { return x.AccountID == at.account && x.Ref == at.ref })
		// The store pairs a sweep with its opposite, and flags one without it
		// unpaired_sweep, as the opposite of a dropped sweep is then.
		opposite := ""
		if i := slices.IndexFunc(in.Rows, func(x history.ValRow) bool {
			return dropped.PairKind == "sweep" && x.AccountID == dropped.PairAccountID && x.Ref == dropped.PairRef
		}); i >= 0 {
			x := &in.Rows[i]
			x.PairKind, x.PairRef, x.PairAccountID, x.Flags = "", "", 0, append(slices.Clone(x.Flags), "unpaired_sweep")
			opposite = x.Ref
		}
		after := outcomeOf(t, tr, in)
		what := at.ref + " dropped"
		a := after.accounts[at.account]
		s, x, y := a.stretches[at.k], a.chain[at.k], a.chain[at.k+1]
		through := heldThrough(t, y.FetchedAt)
		// inside reports whether the day d of the account of the id is one of
		// the stretch's days, which a drop that leaves what its rows do not
		// explain within its tolerance leaves off by as much, those before the
		// account's start, by your decision, among them only when the stretch
		// is from its zero anchor.
		inside := func(id int64, d nytime.Date) bool {
			return id == at.account && x.MarketDate <= d && (d < through || !x.InSession && tr.sessionOf(t, d) == x.MarketDate) &&
				(d >= a.Start || x.Kind == KindStart)
		}
		if s.Agrees {
			checkTruthBut(t, tr, after, what, inside)
		} else {
			checkTruth(t, tr, after, what)
		}
		before, now := seriesOf(t, o, at.account), seriesOf(t, after, at.account)
		for i, d := range now.Days {
			was := before.Days[i]
			if follows(t, after, at.account, d) {
				continue
			}
			inside := inside(at.account, d.Day)
			switch {
			case inside && !s.Agrees:
				n++
				if d.Mark != Missing || slices.ContainsFunc(d.Reasons, func(r Reason) bool { return r.Code != "disagrees" }) ||
					!slices.ContainsFunc(d.Reasons, func(r Reason) bool { return slices.Equal(r.Refs, []string{x.Snapshot, y.Snapshot}) }) {
					t.Errorf("%s, between %s and %s, which does not agree: %s is %s %v, want missing disagrees", what, x.Snapshot, y.Snapshot, d.Day, d.Mark, d.Reasons)
				}
			case !inside:
				// A row of the split's stock dropped before its credit leaves what
				// the rows from an anchor give of the stock before and after the
				// credit off by the row, and the split's ratio not known, nor
				// whether the read holds a split of the closes that the credit's
				// rows then do not fit; a row of another instrument leaves both
				// as they were. A stretch that no longer settles the rows that
				// its anchors place by assumption leaves the days of the paths
				// from them to others, which checkTruth holds, or to none
				// (assumedIn). A row of a pair of D28 dropped, as a sweep, leaves
				// the days that a path took the other of the two on without it,
				// missing sweep_split or assignment_unaligned, to the paths that
				// reach them now, which checkTruth holds; and the days that the
				// opposite of a dropped sweep, flagged unpaired_sweep, enters
				// missing sweep_unpaired, but where a stretch settles it (D27).
				changed := d.Mark != was.Mark || !sameCents(d.Cents, was.Cents) || !sameCents(d.CashCents, was.CashCents)
				moved := d.Anchor != was.Anchor || d.Path != was.Path
				parted := was.Mark == Missing && slices.ContainsFunc(was.Reasons, func(r Reason) bool {
					return (r.Code == "sweep_split" || r.Code == "assignment_unaligned") && slices.Contains(r.Refs, at.ref)
				})
				unpaired := slices.ContainsFunc(d.Reasons, func(r Reason) bool { return r.Code == "sweep_unpaired" && slices.Equal(r.Refs, []string{opposite}) })
				if changed && !parted && (d.Mark != Missing && !moved ||
					d.Mark == Missing && !unpaired && !assumedIn(a, d) && !byDesign(after.input, d) && (!split || !basisOfSplit(d, tr.split.id))) {
					t.Errorf("%s, between %s and %s: %s, outside them, is %s %v %v, was %s %v", what, x.Snapshot, y.Snapshot, d.Day, d.Mark, d.Cents, d.Reasons, was.Mark, was.Cents)
				}
			}
		}
	}
	return n
}

// basisOfSplit reports whether d is missing only for what a row of the
// split's stock id taken away from the rows between the anchors either
// side of a credit leaves unknown of the split: its ratio
// (split_ratio_unknown), and, of a split of the closes whose ratio the
// credit's rows then do not fit, whether the basis read holds it
// (split_not_in_prices).
func basisOfSplit(d Day, id string) bool {
	return d.Mark == Missing && len(d.Reasons) > 0 && !slices.ContainsFunc(d.Reasons, func(r Reason) bool {
		return r.Code != "split_ratio_unknown" && r.Code != "split_not_in_prices" || !slices.Equal(r.IDs, []string{id})
	})
}

// unknownAmount makes the amount of up to three rows of tr unknown, each in
// turn, o being what the engine makes of it: two drawn from all of them,
// and one posted after its account's last snapshot, when one is, which
// enters the one path that reaches its days, those from its day on; and
// checks the days: no day is wrong; and each day that becomes missing
// names the row, unknown_row, all of them before its day or all from its
// day on, unless an anchor fetched inside its posting window, which may
// hold it or not, places it by assumption, and but those missing
// posting_assumed of an anchor that the stretch over the row no longer
// settles. A day missing before names it too when the row enters every
// path that reaches it. It returns how many days become missing.
func unknownAmount(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) int {
	t.Helper()
	rows := tr.render(t).Rows
	picks := rnd.Perm(len(rows))[:min(2, len(rows))]
	posted := map[string]time.Time{}
	for _, ta := range tr.accounts {
		for _, e := range ta.events {
			posted[e.ref] = e.posted
		}
	}
	var late []int
	for i, x := range rows {
		snapshots := tr.byID(x.AccountID).snapshots
		if posted[x.Ref].After(snapshots[len(snapshots)-1].at) {
			late = append(late, i)
		}
	}
	if len(late) > 0 {
		if i := late[rnd.IntN(len(late))]; !slices.Contains(picks, i) {
			picks = append(picks, i)
		}
	}
	n := 0
	for _, i := range picks {
		in := tr.render(t)
		x := in.Rows[i]
		in.Rows[i].AmountCents = nil
		after := outcomeOf(t, tr, in)
		what := "the amount of " + x.Ref + " unknown"
		checkTruth(t, tr, after, what)
		before, now := seriesOf(t, o, x.AccountID), seriesOf(t, after, x.AccountID)
		var earlier, later bool
		for k, d := range now.Days {
			if follows(t, after, x.AccountID, d) {
				continue
			}
			if before.Days[k].Mark == Missing || d.Mark != Missing {
				continue
			}
			if assumedIn(after.accounts[x.AccountID], d) || byDesign(after.input, d) {
				continue
			}
			n++
			earlier, later = earlier || d.Day < x.Day, later || d.Day >= x.Day
			if !slices.ContainsFunc(d.Reasons, func(r Reason) bool { return r.Code == "unknown_row" && slices.Equal(r.Refs, []string{x.Ref}) }) {
				t.Errorf("%s: %s becomes missing, %v, without naming it", what, d.Day, d.Reasons)
			}
		}
		// An anchor fetched inside the row's posting window may hold it or
		// not, so that it may enter every day of the anchor's paths.
		assumed := slices.ContainsFunc(after.accounts[x.AccountID].chain, func(a *anchor) bool {
			return slices.ContainsFunc(a.assumed, func(r *row) bool { return r.Ref == x.Ref })
		})
		if earlier && later && !assumed {
			t.Errorf("%s: days both before its day, %s, and from it on become missing", what, x.Day)
		}
	}
	return n
}

// sameCents reports whether a and b are both nil or the same amount.
func sameCents(a, b *int64) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }

// markPrice returns x's mark of the instrument id: the market values of its
// positions of id, each rounded to the cent, over their quantity, long less
// short, a unit's, exactly.
func markPrice(x *anchor, id string) *big.Rat {
	value, micros := new(big.Rat), int64(0)
	for _, p := range x.snap.Positions {
		if p.Instrument == id {
			cents, _ := dollarCents(*p.MarketValue)
			value.Add(value, big.NewRat(cents, 100))
			micros += *p.LongMicros - *p.ShortMicros
		}
	}
	return value.Mul(value, big.NewRat(1_000_000, micros))
}

// heldOn returns d's holding of the instrument id, nil when it keeps none.
func heldOn(d Day, id string) *Holding {
	for i := range d.Holdings {
		if d.Holdings[i].ID == id {
			return &d.Holdings[i]
		}
	}
	return nil
}

// A pricePick is a stock that an exact or rebuilt day of an account holds,
// priced by the close of the day's last session.
type pricePick struct {
	account int64
	day     nytime.Date
	id      string
	session nytime.Date
	ref     string
}

// pricePicks returns the stocks that the exact and rebuilt days of o, what
// the engine makes of tr, hold priced by a close, with their days: all of
// them, and those of days that an anchor stands for that holds a position
// of the stock.
func pricePicks(t *testing.T, o *outcome) (all, anchored []pricePick) {
	t.Helper()
	for _, as := range o.series.Accounts {
		a := o.accounts[as.AccountID]
		for _, d := range as.Days {
			if d.Mark == Missing {
				continue
			}
			for _, h := range d.Holdings {
				if h.Price == nil || h.Price.Source != priceClose {
					continue
				}
				p := pricePick{as.AccountID, d.Day, h.ID, h.Price.Session, h.Price.From}
				all = append(all, p)
				if d.Path == pathAt && anchorOf(t, a, d.Anchor).held.micros[h.ID] != 0 {
					anchored = append(anchored, p)
				}
			}
		}
	}
	return all, anchored
}

// drawPicks returns up to two of picks, drawn by rnd: one of first, when
// there is one, and one of all, of another stock or session.
func drawPicks(rnd *rand.Rand, all, first []pricePick) []pricePick {
	var out []pricePick
	for _, from := range [][]pricePick{first, all} {
		if len(from) == 0 {
			continue
		}
		p := from[rnd.IntN(len(from))]
		if !slices.ContainsFunc(out, func(q pricePick) bool { return q.id == p.id && q.session == p.session }) {
			out = append(out, p)
		}
	}
	return out
}

// onlyReasons reports whether d is missing for the reason of the code alone,
// about the instrument id alone, once or more.
func onlyReasons(d Day, code, id string) bool {
	return d.Mark == Missing && len(d.Reasons) > 0 && !slices.ContainsFunc(d.Reasons, func(r Reason) bool {
		return r.Code != code || !slices.Equal(r.IDs, []string{id})
	})
}

// emptied reports whether d, a day of the account of the id account in o,
// is missing split_without_row or adjustment_unknown of the stock id alone
// though it holds none of it, since its path may have held some of it when
// a credit of a split that the store lacks was booked (account.emptyIn): a
// counted row of it is booked on or before d, on a day whose next session
// had not ended when d's anchor was fetched, so that the anchor may lack a
// credit that adds shares booked as of the row's day or before it; or one
// is booked after d and on or before the anchor's market date, so that the
// anchor may hold one that takes shares away booked as of the row's day or
// after d. A path from an anchor that lacks a credit of a split, which the
// store lacks too, may hold none of the stock while the account held some,
// so that a perturbation that moves a day onto such a path, or that changes
// the cuts of the stock, may make it missing so, and one that moves it off,
// or that takes away its cuts, may leave it valued, which checkTruth holds.
func emptied(t *testing.T, o *outcome, account int64, d Day, id string) bool {
	t.Helper()
	if d.Mark != Missing || d.Anchor == "" || heldOn(d, id) != nil || len(d.Reasons) == 0 || slices.ContainsFunc(d.Reasons, func(r Reason) bool {
		return r.Code != "split_without_row" && r.Code != "adjustment_unknown" || !slices.Equal(r.IDs, []string{id})
	}) {
		return false
	}
	a := o.accounts[account]
	x := anchorOf(t, a, d.Anchor)
	return slices.ContainsFunc(a.rows, func(r *row) bool {
		if r.Day == "" || !slices.ContainsFunc(r.Moves, func(m history.ValMove) bool { return m.Instrument == id }) {
			return false
		}
		if r.Day > d.Day {
			return r.Day <= x.MarketDate
		}
		next, ok := session(r.Day, 1)
		end, err := clock(next, 24)
		return !ok || err != nil || x.FetchedAt.Before(end)
	})
}

// closesAlone reports whether no counted row of in credits a split of the
// stock id, of a day or of none, so that only its closes tell of one: a
// stock that takes no close then has no split known (account.emptyIn).
func closesAlone(in *history.ValuationInput, id string) bool {
	return !slices.ContainsFunc(in.Rows, func(x history.ValRow) bool {
		return x.Kind == "Stock Split" && slices.ContainsFunc(x.Moves, func(m history.ValMove) bool { return m.Instrument == id })
	})
}

// window reports whether the last session of the day d is within five
// sessions either side of the credit of the truth's split in the account of
// the id, when the stock id is the split's, where no mark of a halt prices
// it: the mark may be of the old basis and the quantity of the new.
func (tr *truth) window(t *testing.T, account int64, id string, d nytime.Date) bool {
	t.Helper()
	credit := tr.byID(account).credit
	if tr.split == nil || id != tr.split.id || credit == "" {
		return false
	}
	from, okFrom := session(credit, -splitSessions)
	to, okTo := session(credit, splitSessions)
	s := tr.sessionOf(t, d)
	return okFrom && okTo && from <= s && s <= to
}

// dropCandle drops, each in turn, the candle of a session from the read of
// a stock that an exact or rebuilt day of o, what the engine makes of tr,
// holds priced by it: of a day that an anchor holding the stock stands for,
// as of a halt, and of any day. It checks the days: no day is wrong, and
// none is priced by another session's close; a day whose last session it
// is, which held the stock priced, is exact, the stock priced by the mark
// of the anchor that stands for it, when that anchor holds the stock at a
// market value that is not 0, and the day is not within five sessions of
// its account's credit of the truth's split of the stock (truth.window);
// missing zero_mark when it holds it at 0; and else missing no_candle,
// naming the stock alone; and every other day is as it was. It returns how
// many days a mark prices, and how many become missing.
func dropCandle(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) (marked, missing int) {
	t.Helper()
	all, anchored := pricePicks(t, o)
	for _, at := range drawPicks(rnd, all, anchored) {
		in := tr.render(t)
		v := in.Prices[at.id]
		v.Bars = slices.DeleteFunc(v.Bars, func(b history.PriceBar) bool { return b.Day == at.session })
		after := outcomeOf(t, tr, in)
		what := fmt.Sprintf("%s's candle of %s dropped", at.id, at.session)
		checkTruth(t, tr, after, what)
		for _, as := range o.series.Accounts {
			a, now := after.accounts[as.AccountID], seriesOf(t, after, as.AccountID)
			for i, was := range as.Days {
				d := now.Days[i]
				if follows(t, after, as.AccountID, d) {
					continue
				}
				if was.Mark == Missing || heldOn(was, at.id) == nil || tr.sessionOf(t, d.Day) != at.session {
					if d.Mark != was.Mark || !sameCents(d.Cents, was.Cents) {
						t.Errorf("%s: account %d's %s is %s %v, was %s %v", what, as.AccountID, d.Day, d.Mark, d.Cents, was.Mark, was.Cents)
					}
					continue
				}
				x := anchorOf(t, a, d.Anchor)
				var worth *big.Rat
				if d.Path == pathAt && x.held.micros[at.id] != 0 && !tr.window(t, as.AccountID, at.id, d.Day) {
					worth = new(big.Rat).Mul(markPrice(x, at.id), big.NewRat(x.held.micros[at.id], 1_000_000))
				}
				switch {
				case worth != nil && worth.Sign() != 0:
					if p := heldOn(d, at.id).Price; d.Mark != Exact || p == nil || p.Source != priceMark {
						t.Errorf("%s: account %d's %s, which %s holding %s stands for, is %s %v; want exact, priced by its mark",
							what, as.AccountID, d.Day, x.Snapshot, at.id, d.Mark, d.Reasons)
					}
					marked++
				case worth != nil:
					missing++
					if !onlyReasons(d, "zero_mark", at.id) {
						t.Errorf("%s: account %d's %s, which %s, holding %s at 0, stands for, is %s %v; want missing zero_mark",
							what, as.AccountID, d.Day, x.Snapshot, at.id, d.Mark, d.Reasons)
					}
				default:
					missing++
					if !onlyReasons(d, "no_candle", at.id) || !slices.Equal(d.Reasons[0].Refs, []string{at.ref}) {
						t.Errorf("%s: account %d's %s, %s from %s, is %s %v; want missing no_candle of %s, naming %s",
							what, as.AccountID, d.Day, d.Path, d.Anchor, d.Mark, d.Reasons, at.id, at.ref)
					}
				}
			}
		}
	}
	return marked, missing
}

// zeroMark makes, each in turn, the market value of a stock 0 in the
// snapshot of an anchor that stands for a day of o, what the engine makes
// of tr, that holds the stock priced by a close, its holding figures and
// liquidation value less by as much, so that its cash is as it was; and
// drops the stock's candle of the day's session, as of a halt, so that the
// mark would price it: up to two such, drawn by rnd, of days outside the
// window of a credit of the truth's split, where no mark of a halt prices
// the stock (truth.window). It checks the days: no day is wrong; the anchor
// is admitted still; and each day that it stands for whose last session
// that is and that holds the stock is missing, zero_mark naming the stock
// and the anchor, never valued at 0. But when the account holds no credit
// of the truth's split of the stock, so that the check of a price that it
// traded the stock at before the split fails, and the anchor's mark was
// the check that ended the days that the failure left unpriced
// (endsFailure), each such day may be missing basis_mismatch or
// price_check_failed of the stock alone instead, since a mark of 0 checks
// nothing. It returns how many days become missing so.
func zeroMark(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) int {
	t.Helper()
	_, anchored := pricePicks(t, o)
	anchored = slices.DeleteFunc(anchored, func(p pricePick) bool { return tr.window(t, p.account, p.id, p.day) })
	n := 0
	for _, at := range drawPicks(rnd, anchored, anchored) {
		days := seriesOf(t, o, at.account).Days
		day := days[slices.IndexFunc(days, func(d Day) bool { return d.Day == at.day })]
		ends := tr.split != nil && at.id == tr.split.id && tr.byID(at.account).credit == "" && endsFailure(days, at.id, at.day)
		in := tr.render(t)
		v := in.Prices[at.id]
		v.Bars = slices.DeleteFunc(v.Bars, func(b history.PriceBar) bool { return b.Day == at.session })
		s := &in.Snapshots[slices.IndexFunc(in.Snapshots, func(v history.ValSnapshot) bool { return v.Ref == day.Anchor })]
		for i, p := range s.Positions {
			if p.Instrument != at.id {
				continue
			}
			cents, _ := dollarCents(*p.MarketValue)
			figure := "longMarketValue"
			if *p.ShortMicros > 0 {
				figure = "shortMarketValue"
			}
			s.Positions[i].MarketValue = new(0.0)
			s.Figures[figure] = new(*s.Figures[figure] - cents)
			s.LiquidationCents = new(*s.LiquidationCents - cents)
			s.Figures["liquidationValue"] = s.LiquidationCents
		}
		after := outcomeOf(t, tr, in)
		what := fmt.Sprintf("%s's value of %s 0, and its candle of %s dropped", day.Anchor, at.id, at.session)
		checkTruth(t, tr, after, what)
		if x := anchorOf(t, after.accounts[at.account], day.Anchor); !x.Admitted {
			t.Errorf("%s: %s is refused, %v", what, x.Snapshot, x.Refused)
		}
		for _, d := range seriesOf(t, after, at.account).Days {
			if d.Path != pathAt || d.Anchor != day.Anchor || heldOn(d, at.id) == nil || tr.sessionOf(t, d.Day) != at.session {
				continue
			}
			n++
			if ends && (onlyReasons(d, "basis_mismatch", at.id) || onlyReasons(d, "price_check_failed", at.id)) {
				continue
			}
			if !onlyReasons(d, "zero_mark", at.id) || !slices.Equal(d.Reasons[0].Refs, []string{day.Anchor}) {
				t.Errorf("%s: account %d's %s is %s %v; want missing zero_mark of %s, naming %s", what, at.account, d.Day, d.Mark, d.Reasons, at.id, day.Anchor)
			}
		}
	}
	return n
}

// endsFailure reports whether the mark of the stock id of an anchor that
// stands for the day d of days, an account's days, and holds the stock is
// the check that ends the days that a failed check of it leaves unpriced
// (D26, facts.check): a day before d is missing basis_mismatch or
// price_check_failed of the stock, and no day between the last such and d
// holds it priced, so that no anchor's mark of it checked between them.
func endsFailure(days []Day, id string, d nytime.Date) bool {
	failed := func(day Day) bool {
		return slices.ContainsFunc(day.Reasons, func(r Reason) bool {
			return (r.Code == "basis_mismatch" || r.Code == "price_check_failed") && slices.Equal(r.IDs, []string{id})
		})
	}
	last := -1
	for i, day := range days {
		if day.Day < d && failed(day) {
			last = i
		}
	}
	if last < 0 {
		return false
	}
	return !slices.ContainsFunc(days[last+1:], func(day Day) bool {
		return day.Day < d && day.Mark != Missing && heldOn(day, id) != nil
	})
}

// unread takes away, each in turn, the reads of up to two stocks that an
// exact or rebuilt day of o, what the engine makes of tr, holds priced, as
// the input gives a ticker that schwabtx prices has not read, or whose one
// read Schwab refused: of stocks but the fund, whose closes, unread, are
// not verified (fundOff). It checks the days: no day is wrong; each day
// that held the stock priced is missing, no_price_read naming it alone, a
// day that an anchor holding it stands for too; and every other day is as
// it was, but that one that holds none of the stock while its path may
// have held some when a credit of a split was booked (emptied) may become
// missing split_without_row of it, since another account's credit of the
// split, which no closes narrow now, may be booked on more days; and one
// so missing may be valued only when no counted row credits a split of the
// stock, which its closes alone told of (closesAlone). It returns how many
// days become missing.
func unread(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) int {
	t.Helper()
	all, _ := pricePicks(t, o)
	var ids []string
	for _, p := range all {
		if !slices.Contains(ids, p.id) && p.id != tr.fund {
			ids = append(ids, p.id)
		}
	}
	rnd.Shuffle(len(ids), func(i, j int) { ids[i], ids[j] = ids[j], ids[i] })
	n := 0
	for k, id := range ids[:min(2, len(ids))] {
		in := tr.render(t)
		r := in.Prices[id].Basis
		in.Prices[id] = &history.ValPrices{}
		what := id + " unread"
		if k == 1 {
			r.Outcome, r.HTTPStatus, r.Candles = "refused", 400, 0
			in.Prices[id].Reads = []history.ValPriceRead{r}
			what = id + "'s one read refused"
		}
		after := outcomeOf(t, tr, in)
		checkTruth(t, tr, after, what)
		for _, as := range o.series.Accounts {
			now := seriesOf(t, after, as.AccountID)
			for i, was := range as.Days {
				d := now.Days[i]
				if follows(t, after, as.AccountID, d) {
					continue
				}
				if was.Mark != Missing && heldOn(was, id) != nil {
					n++
					if !onlyReasons(d, "no_price_read", id) {
						t.Errorf("%s: account %d's %s is %s %v; want missing no_price_read of %s", what, as.AccountID, d.Day, d.Mark, d.Reasons, id)
					}
				} else if (d.Mark != was.Mark || !sameCents(d.Cents, was.Cents)) && !emptied(t, after, as.AccountID, d, id) &&
					(!closesAlone(in, id) || !emptied(t, o, as.AccountID, was, id)) {
					t.Errorf("%s: account %d's %s is %s %v, was %s %v", what, as.AccountID, d.Day, d.Mark, d.Cents, was.Mark, was.Cents)
				}
			}
		}
	}
	return n
}

// provisionalCandle stamps, each in turn, the candle of a session of a
// stock that an exact or rebuilt day of o, what the engine makes of tr,
// holds priced by it at midnight in New York, as Schwab stamps the newest
// candle on its session's evening: up to two such. It checks the days:
// none changes its mark or value; and those whose last session it is that
// hold the stock priced by its close are noted close_provisional, naming
// it, and no others. It returns how many days are noted.
func provisionalCandle(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) int {
	t.Helper()
	all, _ := pricePicks(t, o)
	n := 0
	for _, at := range drawPicks(rnd, all, all) {
		in := tr.render(t)
		bars := in.Prices[at.id].Bars
		bars[slices.IndexFunc(bars, func(b history.PriceBar) bool { return b.Day == at.session })].Stamp = nyAt(t, at.session, 0, 0).UnixMilli()
		after := outcomeOf(t, tr, in)
		what := fmt.Sprintf("%s's candle of %s stamped at midnight", at.id, at.session)
		checkSeries(t, after, what)
		for _, as := range o.series.Accounts {
			now := seriesOf(t, after, as.AccountID)
			for i, was := range as.Days {
				d := now.Days[i]
				if d.Mark != was.Mark || !sameCents(d.Cents, was.Cents) {
					t.Errorf("%s: account %d's %s is %s %v, was %s %v", what, as.AccountID, d.Day, d.Mark, d.Cents, was.Mark, was.Cents)
				}
				h := heldOn(was, at.id)
				want := was.Mark != Missing && h != nil && h.Price.Source == priceClose && h.Price.Session == at.session
				noted := slices.ContainsFunc(d.Notes, func(r Reason) bool { return r.Code == "close_provisional" })
				if want {
					n++
				}
				if noted != want || noted && !slices.ContainsFunc(d.Notes, func(r Reason) bool {
					return r.Code == "close_provisional" && slices.Equal(r.IDs, []string{at.id}) && slices.Equal(r.Refs, []string{at.ref})
				}) {
					t.Errorf("%s: account %d's %s is noted %v; want close_provisional of %s %v", what, as.AccountID, d.Day, d.Notes, at.id, want)
				}
			}
		}
	}
	return n
}

// changedFor checks the days of after, what the engine makes of tr rendered
// and perturbed by what, against o, what it makes of tr as it is: each day
// that o values and after does not is missing for a reason that allowed
// says, or for a doubt of posting_assumed that a stretch no longer settles
// (assumedIn); and each day that both value but differently comes from
// another anchor or by another path, as when a stretch no longer settles a
// row that an anchor places by assumption, or prices a holding from another
// source, as an anchor's mark of a fund whose closes are no longer
// verified, which checkTruth holds to the truth. The days from an
// account's end follow the day before it (follows); and a day from its
// start that a path from its zero anchor gave, which the perturbation
// contradicts (start_contradicted), is left to the paths that reach it
// now, as checkTruth holds it. It returns how many days become missing.
func changedFor(t *testing.T, o, after *outcome, what string, allowed func(Reason) bool) int {
	t.Helper()
	n := 0
	for _, as := range o.series.Accounts {
		now := seriesOf(t, after, as.AccountID)
		z := after.accounts[as.AccountID].start
		for k, was := range as.Days {
			d := now.Days[k]
			if follows(t, after, as.AccountID, d) || z != nil && !z.Admitted && was.Anchor == z.Snapshot && was.Path != pathStart {
				continue
			}
			switch {
			case was.Mark == Missing:
			case d.Mark == Missing:
				n++
				if !slices.ContainsFunc(d.Reasons, allowed) && !assumedIn(after.accounts[as.AccountID], d) && !byDesign(after.input, d) {
					t.Errorf("%s: account %d's %s becomes missing %v", what, as.AccountID, d.Day, d.Reasons)
				}
			case (d.Mark != was.Mark || !sameCents(d.Cents, was.Cents)) && d.Anchor == was.Anchor && d.Path == was.Path && !repriced(was, d):
				t.Errorf("%s: account %d's %s is %s %s, %s from %s, was %s %s", what, as.AccountID, d.Day, d.Mark, worth(d.Cents), d.Path, d.Anchor,
					was.Mark, worth(was.Cents))
			}
		}
	}
	return n
}

// repriced reports whether a holding of the day d is priced from another
// source than it was on was, the same day of another series, or from
// another read or anchor.
func repriced(was, d Day) bool {
	return slices.ContainsFunc(d.Holdings, func(h Holding) bool {
		w := heldOn(was, h.ID)
		return h.Price != nil && w != nil && w.Price != nil && (h.Price.Source != w.Price.Source || h.Price.From != w.Price.From)
	})
}

// naming returns a test of a reason: whether it is of one of the codes and
// names the row of the ref.
func naming(ref string, codes ...string) func(Reason) bool {
	return func(r Reason) bool { return slices.Contains(codes, r.Code) && slices.Contains(r.Refs, ref) }
}

// stretchSettled returns the doubts of a, what the engine makes of an
// account, that its stretches settle (D27, and R4 of its revisions), as
// the stretches and the rows say, apart from the engine's own verdict
// (doubt.settled). A stretch that is crossable and agrees holds a doubt of
// a row that may have been posted between its anchors' fetches, its
// posting window holding neither, either or both, and each that either
// anchor places by assumption. Taken otherwise, a row's doubt adds its alt
// to what the stretch's rows do not explain, the second anchor's opening
// holdings less the first's; and an anchor's doubt, the row posted on the
// other side of the anchor's fetch, adds to the anchor's opening holdings
// what the row moved when the anchor places it at or before its fetch, and
// takes it away when after. The stretch settles each of them of a
// row posted between the fetches, with neither inside its window, or
// placed by assumption, which, were it taken otherwise, would leave the
// stretch beyond its tolerance, widened by 50 millionths of each instrument
// that its History row moves, with any set of the stretch's other doubts
// that it does not settle yet taken otherwise too, each widening the
// tolerance as much. A doubt that a stretch settles offsets no other, so
// that the stretches settle again until none settles more. A stretch that
// holds more than maxFlips doubts, or one of a row whose amount or
// quantity is not known, settles none; and a quantity that may be
// restated, which the engine settles only when no other doubt moves its
// instrument, is taken as settled by none, so that what this returns is
// what the engine settles at least.
func stretchSettled(a *account) map[*doubt]bool {
	settled := map[*doubt]bool{}
	for more := true; more; {
		more = false
		for k, s := range a.stretches {
			if !s.Crossable || !s.Agrees {
				continue
			}
			x, y := a.chain[k], a.chain[k+1]
			// flips are the stretch's doubts that it does not settle yet, each
			// with what taking it otherwise adds to delta, and whether the
			// stretch may settle it.
			type flip struct {
				d       *doubt
				effect  holdings
				settles bool
			}
			var flips []flip
			open := false
			for _, d := range slices.Concat(a.doubts, a.restated) {
				_, atX := d.r.postedBy(x.FetchedAt)
				_, atY := d.r.postedBy(y.FetchedAt)
				between := !d.r.undated && d.r.at.After(x.FetchedAt) && !d.r.at.After(y.FetchedAt)
				if settled[d] || !between && !atX && !atY && !d.r.undated {
					continue
				}
				open = open || d.open
				flips = append(flips, flip{d, d.alt, between && !atX && !atY && d.reason.Code != "quantity_basis_unknown"})
			}
			for _, z := range []*anchor{x, y} {
				for _, d := range z.doubts {
					if settled[d] {
						continue
					}
					before, _ := d.r.postedBy(z.FetchedAt)
					var effect holdings
					if before == (z == y) {
						effect.add(d.r.moved, 1)
					} else {
						effect.add(d.r.moved, -1)
					}
					flips = append(flips, flip{d, effect, true})
				}
			}
			if open || len(flips) > maxFlips {
				continue
			}
			for i, f := range flips {
				if !f.settles {
					continue
				}
				// beyond reports whether f, with every set of the others, taken
				// otherwise leaves the stretch beyond its tolerance.
				beyond := true
				for set := 0; set < 1<<len(flips) && beyond; set++ {
					if set&(1<<i) == 0 {
						continue
					}
					delta := holdings{cash: s.CashCents, micros: maps.Clone(s.Micros)}
					tol := toleranceOf(x, y, a.postedIn(x, y))
					for j, o := range flips {
						if set&(1<<j) != 0 {
							delta.add(o.effect, 1)
							tol = tol.widened(o.d.r)
						}
					}
					beyond = !tol.within(delta)
				}
				if beyond {
					settled[f.d], more = true, true
				}
			}
		}
	}
	return settled
}

// doubtOf returns the doubt of a's row r, nil for none.
func doubtOf(a *account, r *row) *doubt {
	for _, d := range slices.Concat(a.doubts, a.restated) {
		if d.r == r {
			return d
		}
	}
	return nil
}

// rowOf returns a's row, counted or not, of the ref, nil for none.
func rowOf(a *account, ref string) *row {
	for _, r := range slices.Concat(a.rows, a.uncounted) {
		if r.Ref == ref {
			return r
		}
	}
	return nil
}

// flagged marks rows of tr, rendered, that the store counts rightly as
// rows in doubt (D27, and R3 and R7 of its revisions), each drawn by rnd
// from the counted rows that moved more than a dollar of cash: one flagged
// near_duplicate (doubtful_row), posted after its account's last snapshot
// when one is, which only the path forward from it then reaches; one of
// the API that is PENDING (pending_row); and one of cash alone flagged
// unpaired_sweep (sweep_unpaired); and, drawn from a stream of their own,
// so that rnd draws what it drew before they were added, one of the API of
// cash alone of the kind MONEY_MARKET (money_market_cash), and a History
// row of shares, of any cash, flagged symbol_unsure (symbol_unsure). It
// checks the days: no day is wrong; each day that becomes missing names one
// of them by its code; and each that a stretch settles, posted between the
// anchors of a crossable stretch that agrees, which would not were it taken
// otherwise, as the engine's doubt of it takes it, is named by no day. It
// returns how many days become missing, and how many rows a stretch
// settles.
func flagged(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) (missing, settled int) {
	t.Helper()
	in := tr.render(t)
	var picked []int
	pickBy := func(rnd *rand.Rand, fits func(history.ValRow) bool) int {
		var fit []int
		for i, x := range in.Rows {
			if fits(x) && !slices.Contains(picked, i) {
				fit = append(fit, i)
			}
		}
		if len(fit) == 0 {
			return -1
		}
		i := fit[rnd.IntN(len(fit))]
		picked = append(picked, i)
		return i
	}
	pick := func(fits func(history.ValRow) bool) int {
		return pickBy(rnd, func(x history.ValRow) bool { return abs(*x.AmountCents) > 100 && fits(x) })
	}
	// late reports whether x was posted after the last snapshot of its
	// account, so that only the path forward from that snapshot gives the
	// days that it enters, which no stretch settles.
	posted := map[string]time.Time{}
	for _, ta := range tr.accounts {
		for _, e := range ta.events {
			posted[e.ref] = e.posted
		}
	}
	late := func(x history.ValRow) bool {
		snapshots := tr.byID(x.AccountID).snapshots
		return posted[x.Ref].After(snapshots[len(snapshots)-1].at)
	}
	codes := map[string]string{}
	i := pick(late)
	if i < 0 {
		i = pick(func(history.ValRow) bool { return true })
	}
	if i >= 0 {
		in.Rows[i].Flags, codes[in.Rows[i].Ref] = []string{"near_duplicate"}, "doubtful_row"
	}
	if i := pick(func(x history.ValRow) bool { return x.Source == "api" }); i >= 0 {
		in.Rows[i].Status, codes[in.Rows[i].Ref] = "PENDING", "pending_row"
	}
	if i := pick(func(x history.ValRow) bool { return len(x.Moves) == 0 }); i >= 0 {
		in.Rows[i].Flags, codes[in.Rows[i].Ref] = []string{"unpaired_sweep"}, "sweep_unpaired"
	}
	first, _ := time.Parse(time.DateOnly, string(tr.from))
	more := rand.New(rand.NewPCG(uint64(first.Unix()), 19))
	if i := pickBy(more, func(x history.ValRow) bool {
		return x.Source == "api" && len(x.Moves) == 0 && abs(*x.AmountCents) > 100
	}); i >= 0 {
		in.Rows[i].Kind, codes[in.Rows[i].Ref] = "MONEY_MARKET", "money_market_cash"
	}
	if i := pickBy(more, func(x history.ValRow) bool { return x.Source == "file" && slices.ContainsFunc(x.Moves, shares) }); i >= 0 {
		in.Rows[i].Flags, codes[in.Rows[i].Ref] = []string{"symbol_unsure"}, "symbol_unsure"
	}
	after := outcomeOf(t, tr, in)
	what := fmt.Sprintf("rows in doubt that count rightly, %v", codes)
	checkTruth(t, tr, after, what)
	missing = changedFor(t, o, after, what, func(r Reason) bool { return len(r.Refs) == 1 && codes[r.Refs[0]] == r.Code })
	for _, x := range in.Rows {
		code, ok := codes[x.Ref]
		if !ok {
			continue
		}
		a := after.accounts[x.AccountID]
		if !stretchSettled(a)[doubtOf(a, rowOf(a, x.Ref))] {
			continue
		}
		settled++
		for _, d := range seriesOf(t, after, x.AccountID).Days {
			if slices.ContainsFunc(d.Reasons, naming(x.Ref, code)) {
				t.Errorf("%s: account %d's %s names %s, which a stretch settles", what, x.AccountID, d.Day, x.Ref)
			}
		}
	}
	return missing, settled
}

// phantoms adds to tr, rendered, rows of no event of the truth, each of
// 100.00 to 5,000.00, in an account and posted at an instant of a session
// that rnd draws: a History deposit held out (waiting_row), which the
// store rightly does not count; and counted rows that the store wrongly
// counts, each in doubt: a deposit flagged near_duplicate (doubtful_row),
// an API deposit that is PENDING (pending_row), and a sweep of cash without
// its opposite (sweep_unpaired); and a sweep of an account out on a
// session and back on one of the next two, each without its opposite,
// which offset each other in a stretch that holds both, so that it settles
// neither (D27); and, drawn from a stream of their own, so that each seed
// draws what it drew before they were added, a History deposit linked to
// an API row that does not count (linked_api_uncounted, R7), which the
// store rightly does not count, and a counted payment of TD Ameritrade's
// history whose description is a purchase of shares that no row moves
// (tda_trade, R3). It checks the days: no day is wrong, as the doubts of
// the counted ones leave each day that they enter by a one-sided path to
// none, and a stretch over one does not agree, or, over the two sweeps,
// agrees either way; each day that becomes missing names one of them by
// its code, or a stretch that does not agree, or, of a counted one booked
// before the day that your decision says its account started, names it
// among what contradicts that (start_contradicted), the days from the start
// that the paths from its zero anchor gave left to the paths that reach
// them then (changedFor); each uncounted one, when a stretch settles it,
// is named by no day; and each counted one that is
// flagged or PENDING, which the posting rule places between the fetches of
// a stretch that does not agree, is a candidate of it (D17). It returns
// how many days become missing.
func phantoms(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) int {
	t.Helper()
	in := tr.render(t)
	days := slices.Sorted(maps.Keys(tr.sessions))
	codes := map[string]string{}
	// addOn adds a row of the code, of the account ta, the session s and
	// cents, which mark marks; and add one of an account, a session and
	// cents that rnd draws.
	addOn := func(code string, ta *trueAccount, s nyse.Session, cents int64, mark func(*history.ValRow)) history.ValRow {
		x := history.ValRow{
			AccountID: ta.id, Ref: fmt.Sprintf("X%d", len(codes)+1), Source: "file", Kind: "MoneyLink Deposit", Category: "deposit",
			CountedWhy: "file", Day: s.Date, PostedDay: s.Date, AmountCents: new(cents),
		}
		mark(&x)
		codes[x.Ref] = code
		return x
	}
	add := func(code string, mark func(*history.ValRow)) history.ValRow {
		ta := tr.accounts[rnd.IntN(len(tr.accounts))]
		s := tr.sessions[days[rnd.IntN(len(days))]]
		return addOn(code, ta, s, int64(10_000+rnd.IntN(490_000)), mark)
	}
	heldOut := add("waiting_row", func(x *history.ValRow) { x.CountedWhy, x.Flags = "held_out", []string{"held_out"} })
	in.Uncounted = append(in.Uncounted, heldOut)
	in.Rows = append(in.Rows,
		add("doubtful_row", func(x *history.ValRow) { x.Flags = []string{"near_duplicate"} }),
		add("pending_row", func(x *history.ValRow) {
			x.Source, x.Kind, x.CountedWhy, x.Status, x.PostedDay = "api", "ACH_RECEIPT", "api", "PENDING", ""
			x.Time = nyAt(t, x.Day, 11, rnd.IntN(60))
		}),
		add("sweep_unpaired", func(x *history.ValRow) {
			x.Kind, x.Category, x.Flags = "Futures MM Sweep", "other", []string{"unpaired_sweep"}
			x.AmountCents = new(-*x.AmountCents)
		}))
	first, _ := time.Parse(time.DateOnly, string(tr.from))
	more := rand.New(rand.NewPCG(uint64(first.Unix()), 23))
	session := func() nyse.Session { return tr.sessions[days[more.IntN(len(days))]] }
	linked := addOn("linked_api_uncounted", tr.accounts[more.IntN(len(tr.accounts))], session(), int64(10_000+more.IntN(490_000)), func(x *history.ValRow) {
		x.CountedWhy, x.Flags = "linked", []string{"linked"}
	})
	in.Uncounted = append(in.Uncounted, linked)
	in.Rows = append(in.Rows, addOn("tda_trade", tr.accounts[more.IntN(len(tr.accounts))], session(), -int64(10_000+more.IntN(490_000)),
		func(x *history.ValRow) {
			x.Kind, x.Category, x.Flags, x.Description = "TDA TRAN", "other", []string{"tda_history"}, "TDA TRAN - Bought 10 (ZZZ) @12.3400"
		}))
	if len(days) > 2 {
		// The pair is drawn from a stream of its own, seeded by the first
		// day, so that each seed draws what it drew before it was added.
		pair := rand.New(rand.NewPCG(uint64(first.Unix()), 13))
		ta, i := tr.accounts[pair.IntN(len(tr.accounts))], pair.IntN(len(days)-2)
		cents := int64(10_000 + pair.IntN(490_000))
		for _, x := range []struct {
			day   nytime.Date
			cents int64
		}{{days[i], -cents}, {days[i+1+pair.IntN(2)], cents}} {
			in.Rows = append(in.Rows, addOn("sweep_unpaired", ta, tr.sessions[x.day], x.cents, func(x *history.ValRow) {
				x.Kind, x.Category, x.Flags = "Futures MM Sweep", "other", []string{"unpaired_sweep"}
			}))
		}
	}
	after := outcomeOf(t, tr, in)
	what := fmt.Sprintf("rows of no event of the truth, %v", codes)
	checkTruth(t, tr, after, what)
	n := changedFor(t, o, after, what, func(r Reason) bool {
		return r.Code == "disagrees" || len(r.Refs) == 1 && codes[r.Refs[0]] == r.Code ||
			r.Code == "start_contradicted" && slices.ContainsFunc(r.Refs, func(ref string) bool { return codes[ref] != "" })
	})
	for _, x := range []history.ValRow{heldOut, linked} {
		a := after.accounts[x.AccountID]
		if stretchSettled(a)[doubtOf(a, rowOf(a, x.Ref))] {
			for _, d := range seriesOf(t, after, x.AccountID).Days {
				if slices.ContainsFunc(d.Reasons, naming(x.Ref, codes[x.Ref])) {
					t.Errorf("%s: account %d's %s names %s, which a stretch settles", what, x.AccountID, d.Day, x.Ref)
				}
			}
		}
	}
	// A counted row in doubt that the posting rule places between the
	// fetches of a stretch that does not agree is a candidate of it, which
	// taken as not counted may explain it (D17).
	for _, x := range in.Rows {
		if c := codes[x.Ref]; c != "doubtful_row" && c != "pending_row" && c != "sweep_unpaired" {
			continue
		}
		a := after.accounts[x.AccountID]
		for k, s := range a.stretches {
			if !s.Agrees && slices.Contains(a.postedIn(a.chain[k], a.chain[k+1]), rowOf(a, x.Ref)) &&
				!slices.ContainsFunc(s.Candidates, func(c Candidate) bool { return c.Ref == x.Ref }) {
				t.Errorf("%s: %s to %s, which does not agree, lists no candidate %s, posted between its fetches: %+v", what, s.From, s.To, x.Ref, s.Candidates)
			}
		}
	}
	return n
}

// mistaken adds to a copy of tr, each in turn, in an account and of an
// amount drawn from a stream of its own, so that rnd draws what it drew
// before it was added, an event posted in the first session that opens
// after the account's last snapshot, which only the path forward from that
// snapshot reaches, and that the store holds wrongly, as each doubt of a
// row that counts (D27, and R7 of its revisions) exists for: a purchase of
// the money market fund by an API MONEY_MARKET row of its cash alone,
// whose shares no row moves (money_market_cash, RH S8); and History's
// journal of shares in of a plain stock, which the store names another of
// the truth's stocks, but the split's, flagged symbol_unsure, since its
// exports name two symbols (R7). It checks the days against the copy: no
// day is wrong, though one that took the row as the store counts it would
// be, by the fund's shares or by the stock's; and each day that becomes
// missing names the row by the code of its doubt, or a stretch that does
// not agree. It returns how many days become missing for the fund's
// purchase, and how many for the journal.
func mistaken(t *testing.T, tr *truth, o *outcome) (fund, symbol int) {
	t.Helper()
	first, _ := time.Parse(time.DateOnly, string(tr.from))
	rnd := rand.New(rand.NewPCG(uint64(first.Unix()), 29))
	ta := tr.accounts[rnd.IntN(len(tr.accounts))]
	s := sessionAfterAt(t, ta.snapshots[len(ta.snapshots)-1].at)
	at := s.Open.Add(time.Duration(1+rnd.IntN(300)) * time.Minute)
	n := map[string]int{}
	for _, code := range []string{"money_market_cash", "symbol_unsure"} {
		c := tr.copied()
		ca := c.byID(ta.id)
		var e *event
		var named string
		switch code {
		case "money_market_cash":
			c.mmf = cmp.Or(tr.mmf, "SWVXX")
			cents := int64(100+rnd.IntN(4900)) * 100
			moved := holdings{cash: -cents}
			moved.addMicros(c.mmf, cents*10_000)
			e = ca.appendEvent("MONEY_MARKET", s.Date, at, moved, 0, true, true)
			e.category = "other"
		case "symbol_unsure":
			plain := tr.plain()
			if len(plain) == 0 {
				continue
			}
			x := plain[rnd.IntN(len(plain))]
			others := slices.DeleteFunc(slices.Clone(tr.ids), func(id string) bool { return id == x || tr.split != nil && id == tr.split.id })
			if len(others) == 0 {
				continue
			}
			named = others[rnd.IntN(len(others))]
			var moved holdings
			moved.addMicros(x, int64(1+rnd.IntN(20))*1_000_000)
			e = ca.appendEvent("Journal", s.Date, at, moved, 0, false, false)
		}
		slices.SortStableFunc(ca.events, func(x, y *event) int { return cmp.Compare(x.day, y.day) })
		c.now = later(c.now, s.Close.Add(time.Minute))
		in := c.render(t)
		x := &in.Rows[slices.IndexFunc(in.Rows, func(x history.ValRow) bool { return x.AccountID == ta.id && x.Ref == e.ref })]
		if code == "money_market_cash" {
			x.Moves = nil
		} else {
			x.Moves = slices.Clone(x.Moves)
			x.Moves[0].Instrument, x.Flags = named, []string{"symbol_unsure"}
		}
		after := outcomeOf(t, c, in)
		what := fmt.Sprintf("%s, %s, held wrongly", e.ref, code)
		checkTruth(t, c, after, what)
		n[code] = changedFor(t, o, after, what, func(r Reason) bool { return r.Code == "disagrees" || naming(e.ref, code)(r) })
	}
	return n["money_market_cash"], n["symbol_unsure"]
}

// parted adds to a copy of tr, each in turn, in an account and of amounts
// drawn from a stream of its own, so that rnd draws what it drew before it
// was added, a pair of rows that should move the account together, booked
// on two days from the first session that opens after the account's last
// snapshot, which only the path forward from that snapshot reaches, as
// the truth moved it (D28): a sweep of cash out by an API row and back by
// its opposite on the next session (sweep_split); and a call on a plain
// stock bought to open on that session, exercised on the next by a
// History Exercised row, and its shares bought at its strike two sessions
// after (assignment_unaligned), as History books the stock on the day of
// settlement. The history as it is draws such pairs only now and then,
// and here, as there, the truth holds what the rows say on the days
// between, so that the rule that leaves those days missing makes no day
// right that would be wrong: what this counts shows that the rule still
// leaves them missing. It checks the days against the copy: no day is
// wrong; and each day that becomes missing names the pair by its code,
// or is missing by design (byDesign). It returns how many days are missing
// for the sweep, sweep_split, and how many for the exercise,
// assignment_unaligned.
func parted(t *testing.T, tr *truth, o *outcome) (sweeps, exercises int) {
	t.Helper()
	first, _ := time.Parse(time.DateOnly, string(tr.from))
	rnd := rand.New(rand.NewPCG(uint64(first.Unix()), 37))
	ta := tr.accounts[rnd.IntN(len(tr.accounts))]
	s := sessionAfterAt(t, ta.snapshots[len(ta.snapshots)-1].at)
	next, settled := sessionAfter(t, s.Date, 1), sessionAfter(t, s.Date, 3)
	n := map[string]int{}
	for _, code := range []string{"sweep_split", "assignment_unaligned"} {
		c := tr.copied()
		ca := c.byID(ta.id)
		var x, y *event
		switch code {
		case "sweep_split":
			cents := int64(100+rnd.IntN(4900)) * 100
			x = ca.appendEvent("JOURNAL", s.Date, s.Open.Add(30*time.Minute), holdings{cash: -cents}, 0, true, true)
			y = ca.appendEvent("JOURNAL", next.Date, next.Open.Add(4*time.Hour), holdings{cash: cents}, 0, true, true)
			x.category, y.category, x.pair, y.pair = "other", "other", y.ref, x.ref
		case "assignment_unaligned":
			plain := tr.plain()
			if len(plain) == 0 {
				continue
			}
			u := plain[rnd.IntN(len(plain))]
			strike := math.Round(tr.closes[u][next.Date]*0.97*100) / 100
			expiry, _ := time.Parse(time.DateOnly, string(next.Date))
			id := fmt.Sprintf("%s%sC%08d", u, expiry.Format("060102"), int64(math.Round(strike*1000)))
			m := &markedInstrument{
				v: history.ValInstrument{
					ID: id, Kind: "option", Symbol: id, AssetType: "OPTION", Multiplier: 100, Expiration: next.Date, PutCall: "CALL", Underlying: u, Strike: strike,
				},
				assetType: "OPTION", long: "longOptionMarketValue", short: "shortOptionMarketValue",
			}
			m.unit = tr.walk(rnd, s.Date, (0.5+rnd.Float64()*7.5)*100, 0.05)
			c.marked = maps.Clone(tr.marked)
			c.marked[id] = m
			price := m.unit[s.Date] / 100
			cents, _ := holdingCents(100*1_000_000, price, Ratio{1, 1})
			opened := holdings{cash: -cents}
			opened.addMicros(id, 1_000_000)
			open := ca.appendEvent("TRADE", s.Date, s.Open.Add(30*time.Minute), opened, price, true, true)
			open.effect, open.category = "OPENING", "buy"
			var ended holdings
			ended.addMicros(id, -1_000_000)
			x = ca.appendEvent("Exercised", next.Date, next.Close, ended, 0, false, false)
			x.category = "other"
			cents, _ = holdingCents(100*1_000_000, strike, Ratio{1, 1})
			bought := holdings{cash: -cents}
			bought.addMicros(u, 100*1_000_000)
			y = ca.appendEvent("Buy", settled.Date, settled.Open.Add(time.Hour), bought, strike, true, true)
			y.category = "buy"
		}
		slices.SortStableFunc(ca.events, func(x, y *event) int { return cmp.Compare(x.day, y.day) })
		c.now = later(c.now, settled.Close.Add(time.Minute))
		after := outcomeOf(t, c, c.render(t))
		what := fmt.Sprintf("%s and %s, a pair booked on two days", x.ref, y.ref)
		checkTruth(t, c, after, what)
		was := seriesOf(t, o, ta.id)
		for k, d := range seriesOf(t, after, ta.id).Days[:len(was.Days)] {
			if follows(t, after, ta.id, d) {
				continue
			}
			if was.Days[k].Mark != Missing && d.Mark == Missing && !slices.ContainsFunc(d.Reasons, naming(x.ref, code)) &&
				!assumedIn(after.accounts[ta.id], d) && !byDesign(after.input, d) {
				t.Errorf("%s: account %d's %s becomes missing %v", what, ta.id, d.Day, d.Reasons)
			}
		}
		for _, d := range seriesOf(t, after, ta.id).Days {
			if slices.ContainsFunc(d.Reasons, func(r Reason) bool { return r.Code == code && slices.Equal(r.Refs, []string{x.ref, y.ref}) }) {
				n[code]++
			}
		}
	}
	return n["sweep_split"], n["assignment_unaligned"]
}

// shares reports whether m moves shares of an instrument, by a quantity
// known and not 0.
func shares(m history.ValMove) bool { return m.Instrument != "" && m.Micros != nil && *m.Micros != 0 }

// heldOut holds out a row of tr, rendered, drawn by rnd from its History
// rows that moved more than a dollar of cash or a share, but a split's
// credit, which dropCredit drops, each way in turn that the store leaves a
// row it does not count that may count (D27, R7): held out, as the store
// holds out a History row inside the API's coverage that no API row is, or
// waiting for you, since more than one API row may be it, as a stream of
// its own draws (waiting_row); and linked to an API row that does not
// count, so that neither counts (linked_api_uncounted). It checks the days:
// no day is wrong; and each day that becomes missing names it, by that
// code, or a stretch that does not agree, as one over it does, or, of a row
// of the split's stock, which leaves what the rows between the anchors
// either side of the credit give of the stock off by the row, as a row
// dropped does, the split's ratio (split_ratio_unknown), or whether the
// read holds a split of the closes that the credit's rows then do not fit
// (split_not_in_prices). It returns how many days become missing.
func heldOut(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) int {
	t.Helper()
	rows := tr.render(t).Rows
	var fit []int
	for i, x := range rows {
		if x.Source == "file" && !slices.Contains(splitActions, strings.ToLower(x.Kind)) &&
			(abs(*x.AmountCents) > 100 || slices.ContainsFunc(x.Moves, func(m history.ValMove) bool { return abs(*m.Micros) >= 1_000_000 })) {
			fit = append(fit, i)
		}
	}
	if len(fit) == 0 {
		return 0
	}
	i := fit[rnd.IntN(len(fit))]
	// Held out or waiting for you, which leave it alike but for the words of
	// its reason, are drawn from a stream of their own, so that rnd draws
	// what it drew before.
	first, _ := time.Parse(time.DateOnly, string(tr.from))
	waiting := []string{"held_out", "uncertain"}[rand.New(rand.NewPCG(uint64(first.Unix()), 41)).IntN(2)]
	n := 0
	for _, c := range []struct{ why, code string }{{waiting, "waiting_row"}, {"linked", "linked_api_uncounted"}} {
		in := tr.render(t)
		x := in.Rows[i]
		x.CountedWhy, x.Flags = c.why, []string{c.why}
		in.Rows = slices.Delete(in.Rows, i, i+1)
		in.Uncounted = append(in.Uncounted, x)
		after := outcomeOf(t, tr, in)
		what := fmt.Sprintf("%s, of the truth, %s", x.Ref, c.why)
		checkTruth(t, tr, after, what)
		split := tr.split != nil && slices.ContainsFunc(x.Moves, func(m history.ValMove) bool { return m.Instrument == tr.split.id })
		n += changedFor(t, o, after, what, func(r Reason) bool {
			return r.Code == "disagrees" || naming(x.Ref, c.code)(r) || split && basisOfSplit(Day{Mark: Missing, Reasons: []Reason{r}}, tr.split.id)
		})
	}
	return n
}

// optionID returns the id of a call of tr's stock id expiring on exp, at a
// strike of 0.01, which no trade of the stock is at, and its instrument.
func optionID(id string, exp nytime.Date) (string, history.ValInstrument) {
	day, _ := time.Parse(time.DateOnly, string(exp))
	option := fmt.Sprintf("%s%sC00000010", id, day.Format("060102"))
	return option, history.ValInstrument{
		ID: option, Kind: "option", Symbol: option, AssetType: "OPTION", Multiplier: 100, Expiration: exp, PutCall: "CALL", Underlying: id, Strike: 0.01,
	}
}

// optionRows returns the rows of a call of 0 premium of the stock id of the
// account of the id, bought to open, or written when written says so, on
// the session open, at 10:00 New York, by an API row whose positionEffect
// is OPENING, and, unless ended is false, a History Expired row of it on
// the session exp, its expiration, which writes +1 contract as History may
// write a long's end, whatever its side; and the call's instrument.
func optionRows(t *testing.T, account int64, id string, open, exp nytime.Date, written, ended bool) ([]history.ValRow, string, history.ValInstrument) {
	t.Helper()
	option, v := optionID(id, exp)
	q := int64(1_000_000)
	if written {
		q = -q
	}
	buy := history.ValRow{
		AccountID: account, Ref: "X1", Source: "api", Kind: "TRADE", Category: "buy", CountedWhy: "api", Status: "VALID", Day: open,
		Time: nyAt(t, open, 10, 0), AmountCents: new(int64(0)),
		Moves: []history.ValMove{{Instrument: option, Micros: new(q), Price: new(0.0), PositionEffect: "OPENING", OpensShort: written}},
	}
	if written {
		buy.Category = "sell"
	}
	rows := []history.ValRow{buy}
	if ended {
		rows = append(rows, history.ValRow{
			AccountID: account, Ref: "X2", Source: "file", Kind: "Expired", Category: "other", CountedWhy: "file", Day: exp, PostedDay: exp,
			AmountCents: new(int64(0)), Moves: []history.ValMove{{Instrument: option, Micros: new(int64(1_000_000))}},
		})
	}
	return rows, option, v
}

// holding returns a copy of tr whose account of the id holds side, 1 or
// -1, of the option from its purchase or writing on the session open, at
// 10:00 New York, as an API row, to its end on the session exp, its
// expiration, by a History row posted that day, as optionRows renders
// them.
func (tr *truth) holding(t *testing.T, account int64, option string, open, exp nytime.Date, side int64) *truth {
	t.Helper()
	c := tr.copied()
	ca := c.byID(account)
	var opened, ended holdings
	opened.addMicros(option, side*1_000_000)
	ended.addMicros(option, -side*1_000_000)
	ca.events = append(ca.events,
		&event{ref: "X1", kind: "Trade", day: open, dated: open, posted: nyAt(t, open, 10, 0), moved: opened, api: true, timed: true},
		&event{ref: "X2", kind: "Expired", day: exp, dated: exp, posted: nyAt(t, exp, 16, 0), moved: ended})
	slices.SortStableFunc(ca.events, func(x, y *event) int { return cmp.Compare(x.day, y.day) })
	return c
}

// gapOf returns, of the account ta of tr, two sessions of tr from the
// first to the second of which, and to the end of the second, no snapshot
// of it was taken, the first after a snapshot of it, a session at least
// before the second, drawn by rnd; and whether there are any.
func gapOf(t *testing.T, rnd *rand.Rand, tr *truth, ta *trueAccount) (open, exp nytime.Date, ok bool) {
	t.Helper()
	days := slices.Sorted(maps.Keys(tr.sessions))
	type gap struct{ open, exp nytime.Date }
	var gaps []gap
	for i := range days {
		for j := i + 1; j < len(days) && j <= i+3; j++ {
			from, to := nyAt(t, days[i], 0, 0), nyAt(t, mustDays(t, days[j], 1), 0, 0)
			if !slices.ContainsFunc(ta.snapshots, func(s *trueSnapshot) bool { return !s.at.Before(from) && s.at.Before(to) }) &&
				slices.ContainsFunc(ta.snapshots, func(s *trueSnapshot) bool { return s.at.Before(from) }) {
				gaps = append(gaps, gap{days[i], days[j]})
			}
		}
	}
	if len(gaps) == 0 {
		return "", "", false
	}
	g := gaps[rnd.IntN(len(gaps))]
	return g.open, g.exp, true
}

// wrongSign adds to tr, rendered, a call of 0 premium bought to open and
// expired days later, between two snapshots of an account, with no
// snapshot taken from the session it was bought on to the end of its
// expiration: its History Expired row writes +1, as History may write a
// long's end, which D29 settles to -1 by its opening row. It checks the
// days against a copy of tr that holds the call from the purchase to the
// expiration: no day is wrong; and no day changes but those from the
// purchase to the day before the expiration, which hold the call, missing,
// since no mark prices it, and those it leaves to other anchors or paths,
// as changedFor allows, and, before the day that your decision says the
// account started, those that its rows contradict that by
// (start_contradicted). A sign left as written would leave the path back
// from a later anchor holding -2 calls before the purchase, and void it.
// It returns how many days become missing.
func wrongSign(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) int {
	t.Helper()
	ta := tr.accounts[rnd.IntN(len(tr.accounts))]
	open, exp, ok := gapOf(t, rnd, tr, ta)
	if !ok {
		return 0
	}
	in := tr.render(t)
	rows, option, v := optionRows(t, ta.id, tr.ids[0], open, exp, false, true)
	in.Rows, in.Instruments[option] = append(in.Rows, rows...), v
	after := outcomeOf(t, tr, in)
	what := fmt.Sprintf("a call bought on %s in account %d, its Expired row of %s written +1", open, ta.id, exp)
	checkTruth(t, tr.holding(t, ta.id, option, open, exp, 1), after, what)
	return changedFor(t, o, after, what, func(r Reason) bool {
		return r.Code == "unpriced" && slices.Equal(r.IDs, []string{option}) ||
			r.Code == "start_contradicted" && slices.ContainsFunc(rows, func(x history.ValRow) bool { return slices.Contains(r.Refs, x.Ref) })
	})
}

// endless drops the snapshots of an account of tr, rendered, taken on
// or after the session five sessions before the last that tr values, or
// on or before the fifth of its first, so that a path forward, or back,
// gives the account's days there one-sided, and adds a call of 0 premium
// there with no row of its end: bought to open on the first of them,
// expiring on the next session, going forward, which the path holds after
// its expiration (option_without_end); and, going back, written to open on
// the second of tr's sessions, expiring on the third, as a covered call,
// which the path back from after it holds long before its writing, an
// opening sale while long (option_without_end, R2). It checks the days
// against a copy of tr that holds the call from its opening to its
// expiration, when it expired: no day is wrong, nor holds of the call what
// the truth does not. It returns how many days are missing
// option_without_end each way.
func endless(t *testing.T, rnd *rand.Rand, tr *truth) (forward, back int) {
	t.Helper()
	days := slices.Sorted(maps.Keys(tr.sessions))
	if len(days) < 12 {
		return 0, 0
	}
	ta := tr.accounts[rnd.IntN(len(tr.accounts))]
	for _, written := range []bool{false, true} {
		in := tr.render(t)
		var open, exp nytime.Date
		var keep func(time.Time) bool
		if written {
			open, exp = days[1], days[2]
			cut := tr.sessions[days[4]].Open
			keep = func(at time.Time) bool { return !at.Before(cut) }
		} else {
			open, exp = days[len(days)-5], days[len(days)-4]
			cut := tr.sessions[open].Open
			keep = func(at time.Time) bool { return at.Before(cut) }
		}
		in.Snapshots = slices.DeleteFunc(in.Snapshots, func(v history.ValSnapshot) bool { return v.AccountID == ta.id && !keep(v.FetchedAt) })
		if !slices.ContainsFunc(in.Snapshots, func(v history.ValSnapshot) bool { return v.AccountID == ta.id }) {
			continue
		}
		rows, option, v := optionRows(t, ta.id, tr.ids[0], open, exp, written, false)
		in.Rows, in.Instruments[option] = append(in.Rows, rows...), v
		after := outcomeOf(t, tr, in)
		what := fmt.Sprintf("a call of account %d without its end, bought on %s", ta.id, open)
		side := int64(1)
		if written {
			what, side = fmt.Sprintf("a covered call of account %d written on %s without its end", ta.id, open), -1
		}
		checkTruth(t, tr.holding(t, ta.id, option, open, exp, side), after, what)
		for _, d := range seriesOf(t, after, ta.id).Days {
			if !slices.ContainsFunc(d.Reasons, func(r Reason) bool { return r.Code == "option_without_end" && slices.Equal(r.IDs, []string{option}) }) {
				continue
			}
			if written {
				back++
			} else {
				forward++
			}
		}
	}
	return forward, back
}

// shareEvent books a journal of shares of tr, rendered, drawn by rnd, an
// API row when one is, as a share event (D23): an API row of the
// RECEIVE_AND_DELIVER kind that the probes have not settled, or a History
// Stock Div Dist row, which the truth's closes, adjusted for splits alone,
// take on the basis before it. It checks the days: no day is
// wrong; and each day that becomes missing is so for share_event of the
// stock, or, of a fund, for fund_unverified, as no trade or mark within
// five sessions of the event verifies its closes. It returns how many days
// become missing.
func shareEvent(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) int {
	t.Helper()
	in := tr.render(t)
	var fit []int
	for i, x := range in.Rows {
		if x.Kind == "Journal" && len(x.Moves) > 0 {
			fit = append(fit, i)
		}
	}
	if api := slices.DeleteFunc(slices.Clone(fit), func(i int) bool { return in.Rows[i].Source != "api" }); len(api) > 0 {
		fit = api
	}
	if len(fit) == 0 {
		return 0
	}
	x := &in.Rows[fit[rnd.IntN(len(fit))]]
	x.Kind, x.Category, x.Flags = "RECEIVE_AND_DELIVER", "other", []string{"awaits_probe"}
	if x.Source == "file" {
		x.Kind, x.Flags = "Stock Div Dist", nil
	}
	id := x.Moves[0].Instrument
	after := outcomeOf(t, tr, in)
	what := fmt.Sprintf("%s, a journal of %s, booked as a share event", x.Ref, id)
	checkTruth(t, tr, after, what)
	return changedFor(t, o, after, what, func(r Reason) bool {
		return (r.Code == "share_event" || r.Code == "fund_unverified" && id == tr.fund) && slices.Equal(r.IDs, []string{id})
	})
}

// spunOff adds to a copy of tr a spin-off, drawn by rnd: a History
// Spin-off row of 1 to 20 shares of one of its stocks, as the new shares,
// in an account that holds another at the end of the session before, on a
// session from the eighth of tr's to the eighth before its last, posted at
// noon, and taken on by every snapshot from then on (R6). The copy's
// closes, as tr's, are not adjusted for it. It checks the days of the copy:
// no day is wrong; no exact or rebuilt day of the account before the
// spin-off holds a stock that it held at the end of the session before,
// other than the new one, which Schwab may adjust the closes of a parent
// of for it (spin_off_parent); and none whose last session is within five
// sessions either side of it holds the new shares (spin_off_window). It
// returns how many days are missing spin_off_parent and spin_off_window.
func spunOff(t *testing.T, rnd *rand.Rand, tr *truth) (parent, window int) {
	t.Helper()
	days := slices.Sorted(maps.Keys(tr.sessions))
	if len(days) < 17 {
		return 0, 0
	}
	d := days[8+rnd.IntN(len(days)-16)]
	ta := tr.accounts[rnd.IntN(len(tr.accounts))]
	before := ta.endOf(mustDays(t, d, -1))
	var parents []string
	for _, id := range tr.ids {
		if abs(before.micros[id]) >= 1_000 && id != tr.fund {
			parents = append(parents, id)
		}
	}
	spun := tr.ids[rnd.IntN(len(tr.ids))]
	parents = slices.DeleteFunc(parents, func(id string) bool { return id == spun })
	if len(parents) == 0 || tr.split != nil && spun == tr.split.id {
		return 0, 0
	}
	copied := tr.copied()
	var moved holdings
	moved.addMicros(spun, int64(1+rnd.IntN(20))*1_000_000)
	ca := copied.byID(ta.id)
	ca.events = append(ca.events, &event{ref: "X1", kind: "Spin-off", day: d, dated: d, posted: nyAt(t, d, 12, 0), moved: moved})
	slices.SortStableFunc(ca.events, func(x, y *event) int { return cmp.Compare(x.day, y.day) })
	after := outcomeOf(t, copied, copied.render(t))
	what := fmt.Sprintf("a spin-off of %s in account %d on %s", spun, ta.id, d)
	checkTruth(t, copied, after, what)
	from, to := mustSession(t, d, -splitSessions), mustSession(t, d, splitSessions)
	for _, day := range seriesOf(t, after, ta.id).Days {
		if day.Mark == Missing {
			for _, r := range day.Reasons {
				switch {
				case r.Code == "spin_off_parent" && slices.Equal(r.Refs, []string{"X1"}):
					parent++
				case r.Code == "spin_off_window" && slices.Equal(r.Refs, []string{"X1"}):
					window++
				}
			}
			continue
		}
		for _, h := range day.Holdings {
			session := copied.sessionOf(t, day.Day)
			if day.Day < d && slices.Contains(parents, h.ID) || h.ID == spun && from <= session && session <= to {
				t.Errorf("%s: account %d's %s, %s, holds %s %s", what, ta.id, day.Day, day.Mark, formatMicros(h.Micros), h.ID)
			}
		}
	}
	return parent, window
}

// copied returns a copy of tr whose accounts' events and snapshots can be
// added to without changing tr's.
func (tr *truth) copied() *truth {
	c := *tr
	c.accounts = make([]*trueAccount, len(tr.accounts))
	for i, a := range tr.accounts {
		x := *a
		x.events, x.snapshots = slices.Clone(a.events), slices.Clone(a.snapshots)
		c.accounts[i] = &x
	}
	return &c
}

// mustSession returns the nth session after the date d, or the -nth before
// it.
func mustSession(t *testing.T, d nytime.Date, n int) nytime.Date {
	t.Helper()
	s, ok := session(d, n)
	if !ok {
		t.Fatalf("no %dth session from %s", n, d)
	}
	return s
}

// idConflict gives a stock of tr, rendered, that a day of o, what the engine
// makes of tr, holds priced, drawn by rnd, a conflict of two securities
// that share its id (D12). It checks the days: no day is wrong; each day
// that held it priced is missing, id_conflict of it alone; and every other
// day is as it was, but that one that holds none of the stock while its
// path may have held some when a credit of a split was booked (emptied) may
// become missing split_without_row of it, and one so missing be valued
// only when no counted row credits a split of it, as unread says. It
// returns how many days become missing.
func idConflict(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) int {
	t.Helper()
	all, _ := pricePicks(t, o)
	if len(all) == 0 {
		return 0
	}
	id := all[rnd.IntN(len(all))].id
	in := tr.render(t)
	v := in.Instruments[id]
	v.Conflict = "its securities hold different CUSIPs: 000000001, 000000002"
	in.Instruments[id] = v
	after := outcomeOf(t, tr, in)
	what := id + " of two securities"
	checkTruth(t, tr, after, what)
	n := 0
	for _, as := range o.series.Accounts {
		now := seriesOf(t, after, as.AccountID)
		for k, was := range as.Days {
			d := now.Days[k]
			if follows(t, after, as.AccountID, d) {
				continue
			}
			if was.Mark != Missing && heldOn(was, id) != nil {
				n++
				if !onlyReasons(d, "id_conflict", id) {
					t.Errorf("%s: account %d's %s is %s %v; want missing id_conflict of %s", what, as.AccountID, d.Day, d.Mark, d.Reasons, id)
				}
			} else if (d.Mark != was.Mark || !sameCents(d.Cents, was.Cents)) && !emptied(t, after, as.AccountID, d, id) &&
				(!closesAlone(in, id) || !emptied(t, o, as.AccountID, was, id)) {
				t.Errorf("%s: account %d's %s is %s %v, was %s %v", what, as.AccountID, d.Day, d.Mark, d.Cents, was.Mark, was.Cents)
			}
		}
	}
	return n
}

// refuseSnapshot makes the answer of an admitted snapshot of tr, drawn by
// rnd, one that the engine must refuse (D14), each in turn, as the store
// would read it: of no readable account number (no_account_number, A1);
// with a position whose market value Schwab did not send (position_unread,
// A3), when it holds one; with a holding figure of Schwab's that is no
// number (positions_unchecked, A4); and beside a second answer of the same
// instant whose cash is a dollar more (conflict, A5), refused too. It
// checks the days: no day is wrong; the snapshot, and the second answer,
// are refused for that code, and no day takes its holdings from either;
// and each day that changes comes from another anchor or by another path,
// or is missing. Then it makes every answer of the snapshot's account one
// of no readable account number, which leaves the account no anchor: no
// day is wrong; every day of the account is missing, no_anchor alone
// (D18), with end_not_empty before it from the day that your decision says
// that the account ended; and no day of another account changes, but one
// that becomes missing fund_unverified of the truth's money market fund or
// its fund: a fund is a money market fund when an admitted anchor of any
// account holds it as a MUTUAL_FUND, and a fund's closes are verified by
// the trades and anchors of every account (D25), so that another account's
// holding of a fund that only the account's anchors held so, or observed,
// takes no unit or close then. An account that your decision says started
// on a day keeps its zero anchor, which its paths run from; of it, as of
// one answer, no day is wrong, and each that changes comes from another
// anchor or by another path, or is missing. It returns how many answers it
// refuses one by one, and how many days become missing when it refuses
// every answer of an account of no start.
func refuseSnapshot(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) (refused, unanchored int) {
	t.Helper()
	type pick struct {
		account int64
		ref     string
	}
	var picks []pick
	for _, as := range o.series.Accounts {
		for _, x := range o.accounts[as.AccountID].chain {
			if x.Kind == KindSnapshot {
				picks = append(picks, pick{as.AccountID, x.Snapshot})
			}
		}
	}
	if len(picks) == 0 {
		return 0, 0
	}
	p := picks[rnd.IntN(len(picks))]
	n := 0
	for _, code := range []string{"no_account_number", "position_unread", "positions_unchecked", "conflict"} {
		in := tr.render(t)
		i := slices.IndexFunc(in.Snapshots, func(v history.ValSnapshot) bool { return v.Ref == p.ref })
		v := &in.Snapshots[i]
		refs := []string{p.ref}
		switch code {
		case "no_account_number":
			v.Flags = append(slices.Clone(v.Flags), "no_account_number")
		case "position_unread":
			if len(v.Positions) == 0 {
				continue
			}
			v.Positions = slices.Clone(v.Positions)
			v.Positions[rnd.IntN(len(v.Positions))].MarketValue = nil
		case "positions_unchecked":
			v.Figures = maps.Clone(v.Figures)
			v.Figures["bondValue"] = nil
		case "conflict":
			twin := *v
			twin.Ref = v.Ref + "c"
			twin.LiquidationCents = new(*v.LiquidationCents + 100)
			twin.Figures = maps.Clone(v.Figures)
			twin.Figures["liquidationValue"] = twin.LiquidationCents
			if v.CashBalanceCents != nil {
				twin.CashBalanceCents = new(*v.CashBalanceCents + 100)
				twin.Figures["cashBalance"] = twin.CashBalanceCents
			}
			in.Snapshots = slices.Insert(in.Snapshots, i+1, twin)
			refs = append(refs, twin.Ref)
		}
		after := outcomeOf(t, tr, in)
		what := fmt.Sprintf("%s's answer refused, %s", p.ref, code)
		checkTruth(t, tr, after, what)
		a := after.accounts[p.account]
		for _, ref := range refs {
			if x := anchorOf(t, a, ref); x.Admitted || !slices.Contains(codes(x.Refused), code) {
				t.Errorf("%s: %s is %+v; want refused %s", what, ref, x.Anchor, code)
			}
		}
		for _, d := range seriesOf(t, after, p.account).Days {
			if slices.Contains(refs, d.Anchor) {
				t.Errorf("%s: account %d's %s takes its holdings from %s, %s", what, p.account, d.Day, d.Anchor, d.Path)
			}
		}
		changedFor(t, o, after, what, func(Reason) bool { return true })
		n++
	}
	// Every answer of the account of no readable account number leaves it
	// no anchor (D18).
	in := tr.render(t)
	for i, v := range in.Snapshots {
		if v.AccountID == p.account {
			in.Snapshots[i].Flags = append(slices.Clone(v.Flags), "no_account_number")
		}
	}
	after := outcomeOf(t, tr, in)
	what := fmt.Sprintf("every answer of account %d refused, no_account_number", p.account)
	checkTruth(t, tr, after, what)
	if ta := tr.byID(p.account); ta.start != "" {
		// The zero anchor of your decision that the account started on a
		// day anchors it still.
		changedFor(t, o, after, what, func(Reason) bool { return true })
		return n, 0
	}
	for _, d := range seriesOf(t, after, p.account).Days {
		want := []string{"no_anchor"}
		if ta := tr.byID(p.account); ta.end != "" && d.Day >= ta.end {
			want = []string{"end_not_empty", "no_anchor"}
		}
		if !slices.Equal(codes(d.Reasons), want) {
			t.Errorf("%s: its %s is %s %v, want missing %v", what, d.Day, d.Mark, d.Reasons, want)
		}
	}
	return n, changedFor(t, o, after, what, func(r Reason) bool {
		return r.Code == "no_anchor" || r.Code == "fund_unverified" && slices.ContainsFunc(r.IDs, func(id string) bool { return id == tr.mmf || id == tr.fund })
	})
}

// undated takes away the day of a row of tr, drawn by rnd, as of a row
// whose day the store could not read: of an API row, its time kept, and of
// a History row, its posted date too. Nothing places it, so that it may
// enter any day (D16, and the rule of this build that such a row breaks
// every path of its account, as a row of unknown amount does). It checks
// the days: no day is wrong; every stretch of its account is uncrossable,
// does not agree and names it a candidate, unknown_row; every day of its
// account is missing, and each that was valued names it, unknown_row, but
// the days before the account's start, by your decision, which a row of no
// day does not contradict, and which stay exact and 0; and no day of
// another account changes, but, of a split's credit, one that becomes
// missing split_without_row of a stock that the credit moved, and of no
// other, and the days from that account's end, which follow the day before
// it (follows): a credit of no day tells of a split of a day and a ratio not
// known, which another account that holds the stock may have held across
// without a row of it (split_without_row), and it no longer narrows a split
// that the closes show to its window. A share event of no day would leave
// such days missing share_event alike (TestShareEvents), but no truth
// draws a share event as it is: only shareEvent books one, and undated
// draws its row from the truth as it is. It returns how many days become
// missing.
func undated(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) int {
	t.Helper()
	in := tr.render(t)
	if len(in.Rows) == 0 {
		return 0
	}
	x := &in.Rows[rnd.IntN(len(in.Rows))]
	var told []string
	if x.Source == "file" && slices.Contains(splitActions, strings.ToLower(x.Kind)) {
		for _, m := range x.Moves {
			told = append(told, m.Instrument)
		}
	}
	// basis reports whether d is missing split_without_row of a stock that
	// the credit moved, and of no other.
	basis := func(d Day) bool {
		return d.Mark == Missing && slices.ContainsFunc(told, func(id string) bool {
			return len(d.Reasons) > 0 && !slices.ContainsFunc(d.Reasons, func(r Reason) bool {
				return r.Code != "split_without_row" || !slices.Equal(r.IDs, []string{id})
			})
		})
	}
	x.Day, x.PostedDay = "", ""
	ref, account := x.Ref, x.AccountID
	after := outcomeOf(t, tr, in)
	what := ref + " without its day"
	checkTruth(t, tr, after, what)
	for _, s := range after.stretches[account] {
		if s.Crossable || s.Agrees || !slices.ContainsFunc(s.Candidates, func(c Candidate) bool { return c.Ref == ref && c.Why == "unknown_row" }) {
			t.Errorf("%s: %s to %s is crossable %v, agrees %v, its candidates %v; want neither, and the row a candidate", what, s.From, s.To,
				s.Crossable, s.Agrees, s.Candidates)
		}
	}
	n := 0
	for _, as := range o.series.Accounts {
		now := seriesOf(t, after, as.AccountID)
		for k, was := range as.Days {
			d := now.Days[k]
			switch {
			case as.AccountID != account:
				if (d.Mark != was.Mark || !sameCents(d.Cents, was.Cents)) && !basis(d) && !follows(t, after, as.AccountID, d) {
					t.Errorf("%s: account %d's %s is %s %v %v, was %s %v %v", what, as.AccountID, d.Day, d.Mark, d.Cents, d.Reasons, was.Mark, was.Cents,
						was.Reasons)
				}
			case d.Day < tr.byID(account).start:
				// Your decision that the account started on a day says that
				// no row moved it before, so that the row of no day moved it
				// on none of those days.
				if d.Mark != Exact || d.Path != pathStart {
					t.Errorf("%s: account %d's %s, before its start, is %s %v", what, account, d.Day, d.Mark, d.Reasons)
				}
			case d.Mark != Missing:
				t.Errorf("%s: account %d's %s is %s, %s from %s", what, account, d.Day, d.Mark, d.Path, d.Anchor)
			case was.Mark != Missing:
				n++
				if !slices.ContainsFunc(d.Reasons, naming(ref, "unknown_row")) {
					t.Errorf("%s: account %d's %s becomes missing %v, without naming it", what, account, d.Day, d.Reasons)
				}
			}
		}
	}
	return n
}

// unconfirmed drops a row of tr, o being what the engine makes of it, from
// the window of an exact day whose anchor was fetched before the day
// ended, drawn by rnd: a row posted after the fetch and before the day's
// end, booked on or after the anchor's market date and on or before the
// day, as interest posted at 21:00 after a snapshot taken at 16:05, of
// more than a dollar or a share, so that a stretch over it would not agree
// without it, and of no price, which a check or a fund's verification
// would take, and no split's credit, which dropCredit drops; and
// leaves the day it was booked on out of the account's coverage, as the
// store would that lacks it, so that no carrier confirms the window (D19).
// It checks the days: the day, when the anchor stands for it still, is
// noted unconfirmed, though another may give it, as a later anchor's path
// back, when the stretch from the anchor, now uncrossable, no longer
// settles a row that it places by assumption; no exact day not noted
// unconfirmed, and no rebuilt day, is wrong, an exact day noted
// unconfirmed being one that may lack such a row; and no day of another
// account changes. It returns how many exact days are noted unconfirmed
// that were not.
func unconfirmed(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) int {
	t.Helper()
	type pick struct {
		ta     *trueAccount
		day    nytime.Date
		anchor string
		e      *event
	}
	var picks []pick
	for _, as := range o.series.Accounts {
		ta, a := tr.byID(as.AccountID), o.accounts[as.AccountID]
		events := map[string]*event{}
		for _, e := range ta.events {
			events[e.ref] = e
		}
		for _, d := range as.Days {
			if d.Mark != Exact || d.Schwab == nil {
				continue
			}
			x, end := anchorOf(t, a, d.Anchor), nyAt(t, mustDays(t, d.Day, 1), 0, 0)
			if !x.FetchedAt.Before(end) {
				continue
			}
			for _, ref := range d.Schwab.WindowRefs {
				if e := events[ref]; e != nil && e.posted.After(x.FetchedAt) && e.posted.Before(end) && x.MarketDate <= e.day && e.day <= d.Day &&
					e.price == 0 && e.kind != "Stock Split" && (abs(e.moved.cash) > 100 || slices.ContainsFunc(slices.Collect(maps.Values(e.moved.micros)),
					func(m int64) bool { return abs(m) >= 1_000_000 })) {
					picks = append(picks, pick{ta, d.Day, d.Anchor, e})
				}
			}
		}
	}
	if len(picks) == 0 {
		return 0
	}
	p := picks[rnd.IntN(len(picks))]
	in := tr.render(t)
	in.Rows = slices.DeleteFunc(in.Rows, func(x history.ValRow) bool { return x.AccountID == p.ta.id && x.Ref == p.e.ref })
	in.Coverage = uncover(t, in.Coverage, p.ta.id, dayRun{p.e.day, p.e.day})
	after := outcomeOf(t, tr, in)
	what := fmt.Sprintf("%s, in the window of %s, dropped, and %s left out of account %d's coverage", p.e.ref, p.day, p.e.day, p.ta.id)
	// noted reports whether d is exact and noted unconfirmed.
	noted := func(d Day) bool { return d.Mark == Exact && slices.Contains(codes(d.Notes), "unconfirmed") }
	now := seriesOf(t, after, p.ta.id)
	checkTruthBut(t, tr, after, what, func(id int64, d nytime.Date) bool {
		return id == p.ta.id && noted(now.Days[slices.IndexFunc(now.Days, func(x Day) bool { return x.Day == d })])
	})
	n := 0
	for _, as := range o.series.Accounts {
		now := seriesOf(t, after, as.AccountID)
		for k, was := range as.Days {
			d := now.Days[k]
			if follows(t, after, as.AccountID, d) {
				continue
			}
			switch {
			case as.AccountID != p.ta.id:
				if d.Mark != was.Mark || !sameCents(d.Cents, was.Cents) {
					t.Errorf("%s: account %d's %s is %s %v, was %s %v", what, as.AccountID, d.Day, d.Mark, d.Cents, was.Mark, was.Cents)
				}
			case d.Day == p.day && d.Mark == Exact && d.Anchor == p.anchor && !noted(d):
				t.Errorf("%s: %s is exact at %s %v; want it noted unconfirmed", what, d.Day, d.Anchor, d.Notes)

			case noted(d) && !noted(was):
				n++
			}
		}
	}
	return n
}

// adjusted gives a plain stock of tr that a day of o, what the engine makes
// of it, holds priced by a close, drawn by rnd, a second read of its
// prices, answered a day after its read, whose closes of the sessions
// before one of tr's, drawn by rnd, are the read's times a factor, the
// basis read, which history.CompareCloses shows against the first, each
// factor in turn: 0.9731, as an adjustment for a dividend would leave
// them, which Schwab is not known to make (D26); and 5/6, a split of 6 for
// 5, which no row credits and whose ratio, strictly between 0.8 and 1.25,
// the series takes for a split only with a row that credits it (D22, D26).
// It checks the days: no day is wrong; each day that held the stock
// priced by the close of a session before that one is missing,
// adjustment_unknown of it alone; and every other day is as it was, but,
// of the split, for days that hold the stock before the fifth session
// after it, or whose anchor was fetched before the end of the session
// after that, which may hold the old quantity, and days that hold none of
// it whose path may have held some when a credit of the split was booked
// (emptied), missing adjustment_unknown of it alone too, and the days from
// an account's end, which follow the day before it (follows). It returns
// how many days become missing for the dividend's factor, and how many for
// the split's.
func adjusted(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) (dividend, split int) {
	t.Helper()
	all, _ := pricePicks(t, o)
	plain := tr.plain()
	all = slices.DeleteFunc(all, func(p pricePick) bool { return !slices.Contains(plain, p.id) })
	if len(all) == 0 {
		return 0, 0
	}
	id := all[rnd.IntN(len(all))].id
	days := slices.Sorted(maps.Keys(tr.sessions))
	first := days[rnd.IntN(len(days))]
	n := map[bool]int{}
	for _, small := range []bool{false, true} {
		factor, what := 0.9731, fmt.Sprintf("%s's closes before %s adjusted by 0.9731 in a later read", id, first)
		if small {
			factor, what = 5.0/6, fmt.Sprintf("%s's closes before %s split 6 for 5 in a later read, which no row credits", id, first)
		}
		in := tr.render(t)
		older := in.Prices[id]
		newer := *older
		newer.Basis.Ref = fmt.Sprintf("P%d", len(tr.ids)+3)
		newer.Basis.SentAt, newer.Basis.AnsweredAt = older.Basis.SentAt.Add(24*time.Hour), older.Basis.AnsweredAt.Add(24*time.Hour)
		newer.Reads = []history.ValPriceRead{newer.Basis}
		newer.Bars = slices.Clone(older.Bars)
		for k := range newer.Bars {
			if newer.Bars[k].Day < first {
				newer.Bars[k].Close *= factor
			}
		}
		in.Prices[id] = revised(older, &newer)
		after := outcomeOf(t, tr, in)
		checkTruth(t, tr, after, what)
		for _, as := range o.series.Accounts {
			now := seriesOf(t, after, as.AccountID)
			for k, was := range as.Days {
				d := now.Days[k]
				if h := heldOn(was, id); was.Mark != Missing && h != nil && h.Price != nil && h.Price.Source == priceClose && h.Price.Session < first {
					n[small]++
					if !onlyReasons(d, "adjustment_unknown", id) {
						t.Errorf("%s: account %d's %s is %s %v; want missing adjustment_unknown of %s", what, as.AccountID, d.Day, d.Mark, d.Reasons, id)
					}
					continue
				}
				if d.Mark == was.Mark && sameCents(d.Cents, was.Cents) || follows(t, after, as.AccountID, d) {
					continue
				}
				if !small || was.Mark == Missing || heldOn(was, id) == nil && !emptied(t, after, as.AccountID, d, id) || !onlyReasons(d, "adjustment_unknown", id) {
					t.Errorf("%s: account %d's %s is %s %v %v, was %s %v", what, as.AccountID, d.Day, d.Mark, d.Cents, d.Reasons, was.Mark, was.Cents)
				}
				n[small]++
			}
		}
	}
	return n[false], n[true]
}

// unitWithheld makes each in turn what keeps tr's money market fund, which
// an admitted anchor of o, what the engine makes of tr, holds, from being
// one (D25), as the store would read it: every snapshot that holds it
// values each position of it at a cent a share more, or two cents when
// that is more, beyond the cent that its check allows, its figures with
// it, as of a fund worth that; and its positions are of an asset type other
// than MUTUAL_FUND, EQUITY, though its instrument is one. It checks the
// days: no day is wrong; no day prices the fund by a unit; and each day
// that becomes missing is fund_unverified of it. It returns how many days
// become missing for the values, and how many for the asset type.
func unitWithheld(t *testing.T, tr *truth, o *outcome) (valued, typed int) {
	t.Helper()
	if tr.mmf == "" || !anchored(o, tr.mmf) {
		return 0, 0
	}
	n := map[bool]int{}
	for _, values := range []bool{true, false} {
		in := tr.render(t)
		for i := range in.Snapshots {
			v := &in.Snapshots[i]
			v.Positions = slices.Clone(v.Positions)
			for k, p := range v.Positions {
				if p.Instrument != tr.mmf {
					continue
				}
				if !values {
					v.Positions[k].AssetType = "EQUITY"
					continue
				}
				more := max(2, int64(math.Round(float64(*p.LongMicros-*p.ShortMicros)/1e6)))
				cents, _ := dollarCents(*p.MarketValue)
				v.Positions[k].MarketValue = new(float64(cents+more) / 100)
				v.Figures = maps.Clone(v.Figures)
				v.Figures["mutualFundValue"] = new(*v.Figures["mutualFundValue"] + more)
				if v.LiquidationCents != nil {
					v.LiquidationCents = new(*v.LiquidationCents + more)
					v.Figures["liquidationValue"] = v.LiquidationCents
				}
			}
		}
		after := outcomeOf(t, tr, in)
		what := tr.mmf + ", of positions of the asset type EQUITY"
		if values {
			what = tr.mmf + ", valued by every snapshot at more than its quantity"
		}
		checkTruth(t, tr, after, what)
		for _, as := range after.series.Accounts {
			for _, d := range as.Days {
				if h := heldOn(d, tr.mmf); h != nil && h.Price != nil && h.Price.Source == priceUnit {
					t.Errorf("%s: account %d's %s prices it by a unit", what, as.AccountID, d.Day)
				}
			}
		}
		n[values] = changedFor(t, o, after, what, func(r Reason) bool { return r.Code == "fund_unverified" && slices.Equal(r.IDs, []string{tr.mmf}) })
	}
	return n[true], n[false]
}

// unseenFund adds to a copy of tr a fund, FNDQ, whose closes walk at
// random, that no trade of it and no snapshot holding it observes: History's
// journal of its shares in, of an account and an amount drawn from a
// stream of its own, posted in the first session that opens after the
// account's last snapshot (D25). It checks the days against the copy: no
// day is wrong; no day prices the fund by a close, which nothing verifies;
// and each day that becomes missing is fund_unverified of it. It returns
// how many days become missing.
func unseenFund(t *testing.T, tr *truth, o *outcome) int {
	t.Helper()
	first, _ := time.Parse(time.DateOnly, string(tr.from))
	rnd := rand.New(rand.NewPCG(uint64(first.Unix()), 31))
	ta := tr.accounts[rnd.IntN(len(tr.accounts))]
	s := sessionAfterAt(t, ta.snapshots[len(ta.snapshots)-1].at)
	const id = "FNDQ"
	c := tr.copied()
	c.ids, c.quiet = append(slices.Clone(tr.ids), id), id
	c.closes = maps.Clone(tr.closes)
	c.closes[id] = tr.walk(rnd, tr.priced[0], 20+rnd.Float64()*80, 0.01)
	ca := c.byID(ta.id)
	var moved holdings
	moved.addMicros(id, int64(1+rnd.IntN(100))*1_000_000)
	e := ca.appendEvent("Journal", s.Date, s.Open.Add(time.Duration(1+rnd.IntN(300))*time.Minute), moved, 0, false, false)
	slices.SortStableFunc(ca.events, func(x, y *event) int { return cmp.Compare(x.day, y.day) })
	c.now = later(c.now, s.Close.Add(time.Minute))
	after := outcomeOf(t, c, c.render(t))
	what := fmt.Sprintf("%s, a fund that nothing observes, in by %s", id, e.ref)
	checkTruth(t, c, after, what)
	for _, as := range after.series.Accounts {
		for _, d := range as.Days {
			if h := heldOn(d, id); h != nil && h.Price != nil && h.Price.Source == priceClose {
				t.Errorf("%s: account %d's %s prices it by a close", what, as.AccountID, d.Day)
			}
		}
	}
	return changedFor(t, o, after, what, func(r Reason) bool { return r.Code == "fund_unverified" && slices.Equal(r.IDs, []string{id}) })
}

// sessionAfterAt returns the first session that opens after the instant at.
func sessionAfterAt(t *testing.T, at time.Time) nyse.Session {
	t.Helper()
	s, ok, err := nyse.On(nytime.DateOf(at))
	if err != nil {
		t.Fatal(err)
	}
	if !ok || !s.Open.After(at) {
		s = sessionAfter(t, nytime.DateOf(at), 1)
	}
	return s
}

// restatedRow flags a History trade of a plain stock of tr, drawn by rnd,
// restated_quantity (D23), as when another export gives its quantity
// otherwise: once as it is, which its own price, within the band of its
// close, settles, so that no day changes; once as a split of 2 for 1 after
// its day would restate it, twice its quantity at half its price, its
// amount as it was, which the store then holds; and, of a sale of two
// thirds or less of what the account held before it, once as every share
// that it held, at its price times the quantity over that, as a split of
// that ratio, 1.5 or more, beyond the band of a check, would restate it, so
// that the path forward from an anchor before it holds none of the stock
// after it. The trade is a sale posted after its account's last snapshot,
// when there is one, which only the path forward then reaches, and no
// stretch shows. It checks the days: no day is wrong, not even one whose
// path holds none of the stock; and each day that becomes missing is so
// for the row, quantity_basis_unknown naming it, for a stretch over it that
// does not agree, for the check of its price, which fails, or for a path
// that it takes below 0. So it flags a History trade of the split's stock
// booked before its account's credit of the split, drawn from a stream of
// its own, so that rnd draws for each perturbation after it what it drew
// before, each in turn as above, and once as the split itself restates it,
// its quantity times the split's ratio at its price over that, when that
// is a whole number of millionths; and each day that becomes missing, as it
// is too, may be so for the split's ratio or for whether the read holds the
// split (split_ratio_unknown, split_not_in_prices), since what the rows
// give its credit may rest on it (account.heldInDoubt). That rule changes
// what the rows give only of a trade after the last anchor before the
// credit, which such a trade seldom is; and the rows would give a wrong
// ratio without it only with no anchor after the credit to give one, and
// only were the quantity that the trade leaves them to fit another ratio,
// which it seldom does: restatedCredit draws a trade that does. It returns
// how many days become missing.
func restatedRow(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) int {
	t.Helper()
	plain := tr.plain()
	in := tr.render(t)
	posted := map[string]time.Time{}
	for _, ta := range tr.accounts {
		for _, e := range ta.events {
			posted[e.ref] = e.posted
		}
	}
	var fit, late, split []int
	for i, x := range in.Rows {
		if x.Source != "file" || len(x.Moves) != 1 || x.Moves[0].Price == nil {
			continue
		}
		switch id := x.Moves[0].Instrument; {
		case slices.Contains(plain, id):
			fit = append(fit, i)
			snapshots := tr.byID(x.AccountID).snapshots
			if *x.Moves[0].Micros < 0 && posted[x.Ref].After(snapshots[len(snapshots)-1].at) {
				late = append(late, i)
			}
		case tr.split != nil && id == tr.split.id && x.Day < tr.byID(x.AccountID).credit:
			split = append(split, i)
		}
	}
	if len(late) > 0 {
		fit = late
	}
	n := 0
	if len(fit) > 0 {
		i := fit[rnd.IntN(len(fit))]
		n += restate(t, tr, o, i, in.Rows[i])
	}
	if len(split) > 0 {
		first, _ := time.Parse(time.DateOnly, string(tr.from))
		i := split[rand.New(rand.NewPCG(uint64(first.Unix()), 47)).IntN(len(split))]
		n += restate(t, tr, o, i, in.Rows[i])
	}
	return n
}

// restate flags x, the History trade of tr rendered whose index among its
// rows is i, restated_quantity, each in turn as restatedRow says, and
// checks the days against o. It returns how many days become missing.
func restate(t *testing.T, tr *truth, o *outcome, i int, x history.ValRow) int {
	t.Helper()
	ref, id, account, day := x.Ref, x.Moves[0].Instrument, x.AccountID, x.Day
	// split's codes are those that a trade of the split's stock before its
	// credit may leave days missing for, as it is too.
	var split []string
	if tr.split != nil && id == tr.split.id {
		split = []string{"split_ratio_unknown", "split_not_in_prices"}
	}
	n := 0
	for _, how := range []string{"", "twice", "whole", "split"} {
		in := tr.render(t)
		x := &in.Rows[i]
		x.Flags = append(slices.Clone(x.Flags), "restated_quantity")
		what := ref + ", flagged restated_quantity"
		m := x.Moves[0]
		switch how {
		case "twice":
			m.Micros, m.Price = new(*m.Micros*2), new(*m.Price/2)
			what += ", twice its quantity at half its price"
		case "whole":
			held := tr.byID(account).endOf(mustDays(t, day, -1)).micros[id]
			sold := -*m.Micros
			if sold <= 0 || 2*held < 3*sold {
				continue
			}
			m.Micros, m.Price = new(-held), new(*m.Price*float64(sold)/float64(held))
			what += ", every share held before it"
		case "split":
			if split == nil || *m.Micros*tr.split.ratio.Num%tr.split.ratio.Den != 0 {
				continue
			}
			r := tr.split.ratio
			m.Micros, m.Price = new(*m.Micros*r.Num/r.Den), new(*m.Price*float64(r.Den)/float64(r.Num))
			what += fmt.Sprintf(", its quantity times the split's ratio, %d/%d, at its price over it", r.Num, r.Den)
		}
		x.Moves = []history.ValMove{m}
		after := outcomeOf(t, tr, in)
		checkTruth(t, tr, after, what)
		if how == "" && split == nil {
			for _, as := range o.series.Accounts {
				now := seriesOf(t, after, as.AccountID)
				for k, was := range as.Days {
					if d := now.Days[k]; (d.Mark != was.Mark || !sameCents(d.Cents, was.Cents)) && !follows(t, after, as.AccountID, d) {
						t.Errorf("%s: account %d's %s is %s %v %v, was %s %v", what, as.AccountID, d.Day, d.Mark, d.Cents, d.Reasons, was.Mark, was.Cents)
					}
				}
			}
			continue
		}
		codes := split
		if how != "" {
			codes = append(slices.Clone(split), "basis_mismatch", "price_check_failed", "negative_holding")
		}
		n += changedFor(t, o, after, what, func(r Reason) bool {
			return naming(ref, "quantity_basis_unknown")(r) || how != "" && r.Code == "disagrees" ||
				slices.Contains(codes, r.Code) && slices.Equal(r.IDs, []string{id})
		})
	}
	return n
}

// restatedCredit adds to a copy of tr, when an account of it holds a credit
// of tr's split, drawn from a stream of its own, a History purchase of the
// split's stock at its close, booked on the first session after the
// account's last snapshot whose first session after it is before both the
// credit and the ex-date, of a whole number of shares more than twenty
// times what the account held of the stock just before the credit, which
// the credit then multiplies by the split's ratio too; and takes the
// account's snapshots after the purchase away, so that only the rows from
// the anchors before it tell what the account held around the credit. It
// flags the purchase restated_quantity (D23), as a later split would
// restate it: at the quantity, to four places, at which those rows take
// what the account held from just before the credit to just after it by
// another ratio than the split's, within the band of a check of it, 7/4 of
// a split of 2 for 1, 5/2 of 3 for 1, 5/3 of 3 for 2 and 10/3 of 4 for 1;
// at its price over that quantity's factor; and at its amount as it was.
// That factor is beyond the band, so that the purchase's own price,
// checked against its close times the split's B, fails and does not settle
// its quantity, as it would were the factor within the band, where no
// check can tell the restated price from a true one. Were the credit's
// ratio worked out from those rows, every check of a price before the
// credit would pass at that ratio, the purchase's own among them, which
// would settle its quantity; and every day of the stock before the credit,
// and after it by the path that takes the purchase, would be priced at
// another basis than the truth's. What the rows give rests on the
// purchase, which leaves the ratio not known (account.heldInDoubt). It
// checks the days of the copy against the copy, as it is and as the
// purchase is restated: no day is wrong; and each day that the restatement
// makes missing is so for the purchase, quantity_basis_unknown naming it,
// for the split's ratio or whether the read holds the split, or for the
// failed check of the purchase's price. It returns how many days become
// missing.
func restatedCredit(t *testing.T, tr *truth) int {
	t.Helper()
	sp := tr.split
	if sp == nil {
		return 0
	}
	var credited []*trueAccount
	for _, ta := range tr.accounts {
		if ta.credit != "" {
			credited = append(credited, ta)
		}
	}
	if len(credited) == 0 {
		return 0
	}
	first, _ := time.Parse(time.DateOnly, string(tr.from))
	rnd := rand.New(rand.NewPCG(uint64(first.Unix()), 53))
	ta := credited[rnd.IntN(len(credited))]
	// kept is how many of the account's snapshots the copy keeps, and s the
	// session that the purchase is booked on: no row of the stock is booked
	// from the credit to the ex-date, or from the ex-date to the credit.
	kept := len(ta.snapshots)
	var s nyse.Session
	for ; kept > 0; kept-- {
		if s = sessionAfterAt(t, ta.snapshots[kept-1].at); s.Date < min(ta.credit, sp.ex) {
			break
		}
	}
	if kept == 0 {
		return 0
	}
	id, ratio := sp.id, sp.ratio
	before := ta.endOf(mustDays(t, ta.credit, -1)).micros[id]
	bought := (before*20/1_000_000 + 1) * 1_000_000
	c := tr.copied()
	ca := c.byID(ta.id)
	ca.snapshots = ca.snapshots[:kept]
	k := slices.IndexFunc(ca.events, func(e *event) bool { return e.kind == "Stock Split" && e.day == ta.credit })
	credit := *ca.events[k]
	credit.moved = credit.moved.clone()
	credit.moved.addMicros(id, bought*(ratio.Num-ratio.Den)/ratio.Den)
	ca.events[k] = &credit
	price := tr.closes[id][s.Date]
	cents, _ := holdingCents(bought, price, Ratio{1, 1})
	moved := holdings{cash: -cents}
	moved.addMicros(id, bought)
	e := ca.appendEvent("Buy", s.Date, s.Open.Add(time.Duration(1+rnd.IntN(120))*time.Minute), moved, price, false, false)
	slices.SortStableFunc(ca.events, func(x, y *event) int { return cmp.Compare(x.day, y.day) })
	what := fmt.Sprintf("%s, a purchase of %s %s in account %d before its credit of the split, with no snapshot after it", e.ref, formatMicros(bought), id, ta.id)
	o := outcomeOf(t, c, c.render(t))
	checkTruth(t, c, o, what)

	// other is the ratio that the restated purchase gives the credit by the
	// rows, which take what the account held just before the credit, as
	// History writes the credit, to it over other less 1.
	other := map[Ratio]Ratio{{2, 1}: {7, 4}, {3, 1}: {5, 2}, {3, 2}: {5, 3}, {4, 1}: {10, 3}}[ratio]
	in := c.render(t)
	x := &in.Rows[slices.IndexFunc(in.Rows, func(x history.ValRow) bool { return x.AccountID == ta.id && x.Ref == e.ref })]
	added := *in.Rows[slices.IndexFunc(in.Rows, func(x history.ValRow) bool { return x.AccountID == ta.id && x.Ref == credit.ref })].Moves[0].Micros
	restated := (added*other.Den/(other.Num-other.Den) - before + 50) / 100 * 100
	m := x.Moves[0]
	m.Micros, m.Price = new(restated), new(price*float64(bought)/float64(restated))
	x.Moves, x.Flags = []history.ValMove{m}, append(slices.Clone(x.Flags), "restated_quantity")
	what += fmt.Sprintf(", flagged restated_quantity at %s, which the rows take to a ratio of %s", formatMicros(restated), formatRatio(other))
	after := outcomeOf(t, c, in)
	checkTruth(t, c, after, what)
	return changedFor(t, o, after, what, func(r Reason) bool {
		codes := []string{"split_ratio_unknown", "split_not_in_prices", "basis_mismatch", "price_check_failed"}
		return naming(e.ref, "quantity_basis_unknown")(r) || slices.Contains(codes, r.Code) && slices.Equal(r.IDs, []string{id})
	})
}

// restatedFund adds to a copy of tr, when an anchor holds tr's money market
// fund, in an account and of an amount drawn from a stream of its own, a
// History purchase of the fund at 1.00, flagged restated_quantity (D23),
// posted in the first session of a date after the account's last snapshot,
// which only the path forward reaches and no stretch shows. The fund's
// unit, 1 on every day, checks its price as a close would, and settles it.
// It checks the days against the copy: no day is wrong; and no day that o,
// what the engine makes of tr, values changes its mark or value, the
// purchase being worth what it cost. It returns how many days from the
// purchase on are valued.
func restatedFund(t *testing.T, tr *truth, o *outcome) int {
	t.Helper()
	if tr.mmf == "" || !anchored(o, tr.mmf) {
		return 0
	}
	first, _ := time.Parse(time.DateOnly, string(tr.from))
	rnd := rand.New(rand.NewPCG(uint64(first.Unix()), 43))
	ta := tr.accounts[rnd.IntN(len(tr.accounts))]
	s := sessionAfter(t, nytime.DateOf(ta.snapshots[len(ta.snapshots)-1].at), 1)
	c := tr.copied()
	ca := c.byID(ta.id)
	cents := int64(100+rnd.IntN(4900)) * 100
	moved := holdings{cash: -cents}
	moved.addMicros(c.mmf, cents*10_000)
	e := ca.appendEvent("Buy", s.Date, s.Open.Add(time.Duration(1+rnd.IntN(300))*time.Minute), moved, 1, false, false)
	slices.SortStableFunc(ca.events, func(x, y *event) int { return cmp.Compare(x.day, y.day) })
	c.now = later(c.now, s.Close.Add(time.Minute))
	in := c.render(t)
	x := &in.Rows[slices.IndexFunc(in.Rows, func(x history.ValRow) bool { return x.AccountID == ta.id && x.Ref == e.ref })]
	x.Flags = append(slices.Clone(x.Flags), "restated_quantity")
	after := outcomeOf(t, c, in)
	what := fmt.Sprintf("%s, a purchase of %s at 1.00, flagged restated_quantity", e.ref, c.mmf)
	checkTruth(t, c, after, what)
	changedFor(t, o, after, what, func(Reason) bool { return false })
	n := 0
	for _, d := range seriesOf(t, after, ta.id).Days {
		if d.Day >= s.Date && d.Mark != Missing {
			n++
		}
	}
	return n
}

// unsettledSign gives an account of tr, drawn by rnd among those that your
// decision says started on no day, as one that did held nothing before, in
// a copy of tr, a call held from before its history, which no row opens,
// worth what its marks say, and ended on its expiration, a session drawn by
// rnd, before the account's first snapshot when one is, by a History
// Expired row that writes +1, as History may write a long's end. D29
// settles its sign against an anchor that holds the call before the row's
// posting window, when one does; else it is in doubt (option_end_sign,
// D27). It checks the days against the copy: no day is wrong; and each day
// that becomes missing, that o, what the engine makes of tr, did not leave
// missing, is so for the doubt of the row, for a stretch over it that does
// not agree with its sign as History wrote it, for a path that holds the
// call below 0, for the call on a day that no anchor stands for, or for a
// doubt of posting_assumed that a stretch no longer settles. It returns how
// many days are missing option_end_sign.
func unsettledSign(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) int {
	t.Helper()
	days := slices.Sorted(maps.Keys(tr.sessions))
	// An account that your decision says started on a day held no call
	// before it.
	unstarted := slices.DeleteFunc(slices.Clone(tr.accounts), func(a *trueAccount) bool { return a.start != "" })
	ta := unstarted[rnd.IntN(len(unstarted))]
	before := slices.DeleteFunc(slices.Clone(days), func(d nytime.Date) bool { return !nyAt(t, d, 16, 0).Before(ta.snapshots[0].at) })
	if len(before) == 0 {
		before = days
	}
	exp := before[rnd.IntN(len(before))]
	option, v := optionID(tr.ids[0], exp)
	c := tr.copied()
	c.marked = maps.Clone(tr.marked)
	m := &markedInstrument{v: v, assetType: "OPTION", long: "longOptionMarketValue", short: "shortOptionMarketValue"}
	m.unit = c.walk(rnd, exp, 50+rnd.Float64()*500, 0.05)
	c.marked[option] = m
	ca := c.byID(ta.id)
	ca.opening = ta.opening.clone()
	ca.opening.addMicros(option, 1_000_000)
	var ended holdings
	ended.addMicros(option, -1_000_000)
	ca.events = append(ca.events, &event{
		ref: "X2", kind: "Expired", category: "other", day: exp, dated: exp, posted: nyAt(t, exp, 16, 0), moved: ended,
		written: map[string]int64{option: 1_000_000},
	})
	slices.SortStableFunc(ca.events, func(x, y *event) int { return cmp.Compare(x.day, y.day) })
	after := outcomeOf(t, c, c.render(t))
	what := fmt.Sprintf("a call held by account %d before its history, its Expired row of %s written +1", ta.id, exp)
	checkTruth(t, c, after, what)
	n := 0
	was, now := seriesOf(t, o, ta.id), seriesOf(t, after, ta.id)
	for k, d := range now.Days {
		if follows(t, after, ta.id, d) {
			continue
		}
		if slices.ContainsFunc(d.Reasons, naming("X2", "option_end_sign")) {
			n++
		}
		if d.Mark != Missing || was.Days[k].Mark == Missing || assumedIn(after.accounts[ta.id], d) || byDesign(after.input, d) {
			continue
		}
		if slices.ContainsFunc(d.Reasons, func(r Reason) bool {
			return !naming("X2", "option_end_sign")(r) && r.Code != "disagrees" && (r.Code != "negative_holding" || !slices.Equal(r.IDs, []string{option}))
		}) {
			t.Errorf("%s: account %d's %s becomes missing %v", what, ta.id, d.Day, d.Reasons)
		}
	}
	return n
}

// unitOff gives a trade of tr's money market fund, drawn by rnd, the price
// 1.01, its amount as it was, so that the fund is not known to be one of
// a money market (D25): it takes no unit, and, with no read of its prices,
// is priced by its anchors' marks alone (fund_unverified). It checks the
// days: no day is wrong; each day that held the fund priced by its unit is
// exact, priced by its anchor's mark, or missing, fund_unverified of it
// alone; and every other day is as it was. It returns how many days become
// missing.
func unitOff(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) int {
	t.Helper()
	if tr.mmf == "" {
		return 0
	}
	in := tr.render(t)
	var fit []int
	for i, x := range in.Rows {
		if len(x.Moves) == 1 && x.Moves[0].Instrument == tr.mmf && x.Moves[0].Price != nil {
			fit = append(fit, i)
		}
	}
	if len(fit) == 0 {
		return 0
	}
	x := &in.Rows[fit[rnd.IntN(len(fit))]]
	x.Moves = []history.ValMove{x.Moves[0]}
	x.Moves[0].Price = new(1.01)
	after := outcomeOf(t, tr, in)
	what := fmt.Sprintf("%s, a trade of %s, at 1.01", x.Ref, tr.mmf)
	checkTruth(t, tr, after, what)
	n := 0
	for _, as := range o.series.Accounts {
		now := seriesOf(t, after, as.AccountID)
		for k, was := range as.Days {
			d := now.Days[k]
			if follows(t, after, as.AccountID, d) {
				continue
			}
			if h := heldOn(was, tr.mmf); was.Mark == Missing || h == nil || h.Price == nil {
				if d.Mark != was.Mark || !sameCents(d.Cents, was.Cents) {
					t.Errorf("%s: account %d's %s is %s %v, was %s %v", what, as.AccountID, d.Day, d.Mark, d.Cents, was.Mark, was.Cents)
				}
				continue
			}
			if d.Mark == Missing {
				n++
				if !onlyReasons(d, "fund_unverified", tr.mmf) {
					t.Errorf("%s: account %d's %s is missing %v; want fund_unverified of %s", what, as.AccountID, d.Day, d.Reasons, tr.mmf)
				}
			} else if p := heldOn(d, tr.mmf).Price; d.Mark != Exact || p == nil || p.Source != priceMark {
				t.Errorf("%s: account %d's %s is %s, %s priced %+v; want exact, priced by its mark", what, as.AccountID, d.Day, d.Mark, tr.mmf, p)
			}
		}
	}
	return n
}

// soldBefore drops a row that took shares of a plain stock of tr away, a
// sale or a journal out, posted before the first admitted anchor of an
// account whose coverage leaves out no day, the coverage left whole: what
// DC's example A of the design holds, a sale that the store lacks before a
// snapshot. So that rows come before that anchor, the account's snapshots
// taken before the open of the middle session of tr are dropped first, in
// a copy that it is checked against. Of such rows, it draws by rnd one
// that took away more than the account held of the stock on a day from the
// eve of its history to the day before the row's, so that the path back
// from the anchor holds the stock below 0 there, by more than History's
// places allow, on a day that it gives, and so gives none
// (negative_holding, D28). It checks the days: no day is wrong; each day
// that the path back from that anchor gave is missing, negative_holding of
// the stock among its reasons; and every other day is as it was, missing
// for it, or given by another anchor or path, as an anchor's own day that
// the row's place kept from it. A row that took less than the account
// held on each of those days would leave the path holding less of the
// stock before the row than the account did, on days that it values: the
// store holds no row that shows it, and its coverage says that it holds
// those days whole, which no check can see (§15 risk 4 of the design). It
// returns how many days become missing.
func soldBefore(t *testing.T, rnd *rand.Rand, tr *truth) int {
	t.Helper()
	days := slices.Sorted(maps.Keys(tr.sessions))
	cut := tr.sessions[days[len(days)/2]].Open
	ta := tr.accounts[rnd.IntN(len(tr.accounts))]
	if ta.gap != (dayRun{}) {
		return 0
	}
	c := tr.copied()
	ca := c.byID(ta.id)
	ca.snapshots = slices.DeleteFunc(ca.snapshots, func(s *trueSnapshot) bool { return s.at.Before(cut) })
	if len(ca.snapshots) == 0 {
		return 0
	}
	o := outcomeOf(t, c, c.render(t))
	a := o.accounts[ta.id]
	if len(a.chain) == 0 {
		return 0
	}
	x := a.chain[0]
	var picks []*event
	for _, e := range ta.events {
		if e.posted.After(x.FetchedAt) || len(e.moved.micros) != 1 {
			continue
		}
		for id, q := range e.moved.micros {
			if q >= 0 || !slices.Contains(tr.plain(), id) {
				continue
			}
			// least is the least that the account held of the stock at the end
			// of a day from the eve of its history to the day before the row's.
			least := ta.opening.micros[id]
			for d := tr.from; d < e.day; d = mustDays(t, d, 1) {
				least = min(least, ta.endOf(d).micros[id])
			}
			if least+q < -2*historyTolerance*int64(len(a.history[id])+1) {
				picks = append(picks, e)
			}
		}
	}
	if len(picks) == 0 {
		return 0
	}
	e := picks[rnd.IntN(len(picks))]
	var id string
	for k := range e.moved.micros {
		id = k
	}
	in := c.render(t)
	in.Rows = slices.DeleteFunc(in.Rows, func(x history.ValRow) bool { return x.AccountID == ta.id && x.Ref == e.ref })
	after := outcomeOf(t, c, in)
	what := fmt.Sprintf("%s, of %s, before %s, account %d's first anchor, dropped", e.ref, id, x.Snapshot, ta.id)
	checkTruth(t, c, after, what)
	negative := func(r Reason) bool { return r.Code == "negative_holding" && slices.Equal(r.IDs, []string{id}) }
	n := 0
	for _, as := range o.series.Accounts {
		now := seriesOf(t, after, as.AccountID)
		for k, was := range as.Days {
			d := now.Days[k]
			if follows(t, after, as.AccountID, d) {
				continue
			}
			switch {
			case as.AccountID == ta.id && was.Mark != Missing && was.Path == pathBack && was.Anchor == x.Snapshot:
				n++
				if d.Mark != Missing || !slices.ContainsFunc(d.Reasons, negative) {
					t.Errorf("%s: account %d's %s is %s %v; want missing negative_holding of %s", what, as.AccountID, d.Day, d.Mark, d.Reasons, id)
				}
			case d.Mark != Missing && was.Mark != Missing && (d.Anchor != was.Anchor || d.Path != was.Path):
				// Another anchor gives it, or another path, which checkTruth holds
				// to the truth: one that the row's place kept from it before.
			case d.Mark != was.Mark || !sameCents(d.Cents, was.Cents):
				if d.Mark != Missing || !slices.ContainsFunc(d.Reasons, negative) {
					t.Errorf("%s: account %d's %s is %s %s %v, %s from %s, was %s %s, %s from %s", what, as.AccountID, d.Day, d.Mark, worth(d.Cents),
						d.Reasons, d.Path, d.Anchor, was.Mark, worth(was.Cents), was.Path, was.Anchor)
				}
			}
		}
	}
	return n
}

// renamed changes, in a copy of tr, the identity of a plain stock that an
// account of tr, drawn by rnd, holds a share of or more at the end of the
// day before a session of the middle third of tr's, drawn by rnd: from that
// session on the account holds the shares under a new ticker, whose closes
// are the old one's, and its rows of them name the new ticker; and History
// writes the change as two rows of two securities (D24), X0 of the new
// ticker's shares in, and X1 of the old ones out under their CUSIP, which
// no other row names, both posted at 16:00 on the session's day. The series
// takes the new ticker and the CUSIP for two instruments, and the old
// ticker for a third, which no row takes the shares out of: a path back
// from after the change holds the CUSIP before it, which nothing but an
// anchor's mark prices and no anchor holds, and the old ticker short by
// the shares that its rows moved; a path forward from before it holds the
// CUSIP short; and a stretch across it does not agree. It checks the days
// against the copy: no day is wrong; and each day that becomes missing is
// so for a path that holds one of the three below 0 (negative_holding), a
// stretch that does not agree, the CUSIP on a day that no anchor stands
// for, or a doubt of posting_assumed of the change's rows that a stretch no
// longer settles. It returns how many days become missing.
func renamed(t *testing.T, rnd *rand.Rand, tr *truth, o *outcome) int {
	t.Helper()
	days := slices.Sorted(maps.Keys(tr.sessions))
	if len(days) < 6 {
		return 0
	}
	d := days[len(days)/3+rnd.IntN(len(days)/3)]
	ta := tr.accounts[rnd.IntN(len(tr.accounts))]
	before := ta.endOf(mustDays(t, d, -1))
	held := slices.DeleteFunc(tr.plain(), func(id string) bool { return before.micros[id] < 1_000_000 })
	if len(held) == 0 {
		return 0
	}
	old := held[rnd.IntN(len(held))]
	m, renamedTo, cusip := before.micros[old], old+"N", "009"+old+"101"
	c := tr.copied()
	c.ids = append(slices.Clone(tr.ids), renamedTo)
	c.closes = maps.Clone(tr.closes)
	c.closes[renamedTo] = tr.closes[old]
	ca := c.byID(ta.id)
	for i, e := range ca.events {
		if q := e.moved.micros[old]; e.day >= d && q != 0 {
			x := *e
			x.moved = e.moved.clone()
			x.moved.addMicros(old, -q)
			x.moved.addMicros(renamedTo, q)
			ca.events[i] = &x
		}
	}
	var in, out holdings
	in.addMicros(renamedTo, m)
	out.addMicros(old, -m)
	for _, e := range []*event{{ref: "X0", moved: in}, {ref: "X1", moved: out}} {
		e.kind, e.category, e.day, e.dated, e.posted = "Name Change", "other", d, d, nyAt(t, d, 16, 0)
		ca.events = append(ca.events, e)
	}
	slices.SortStableFunc(ca.events, func(x, y *event) int { return cmp.Compare(x.day, y.day) })
	rendered := c.render(t)
	x := &rendered.Rows[slices.IndexFunc(rendered.Rows, func(x history.ValRow) bool { return x.AccountID == ta.id && x.Ref == "X1" })]
	x.Moves = slices.Clone(x.Moves)
	x.Moves[0].Instrument = cusip
	rendered.Instruments[cusip] = history.ValInstrument{ID: cusip, Kind: "cusip", Symbol: cusip, AssetType: "EQUITY", Multiplier: 1}
	after := outcomeOf(t, c, rendered)
	what := fmt.Sprintf("%s renamed %s in account %d on %s, its old shares out under %s", old, renamedTo, ta.id, d, cusip)
	checkTruth(t, c, after, what)
	return changedFor(t, o, after, what, func(r Reason) bool {
		return r.Code == "disagrees" || r.Code == "negative_holding" && len(r.IDs) == 1 && slices.Contains([]string{old, renamedTo, cusip}, r.IDs[0])
	})
}
