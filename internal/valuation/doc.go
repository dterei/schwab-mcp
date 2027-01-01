// Package valuation is the engine of the valuation series: from one read of
// the store, a history.ValuationInput, it works out what each account held
// at the end of each calendar day, its cash and what that was worth at the
// day's closes, each day marked exact, rebuilt or missing, with the reasons
// for a missing day and the command that fills it. Nothing it works out is
// stored: it is computed on read, and its outputs carry Version, the
// version of its rules.
//
// Holdings rest on anchors: the snapshots that prove themselves, whose
// positions Schwab's own holding figures confirm (A1-A6 of the design,
// admit). An anchor's cash is its liquidation value less its positions'
// market values, or Schwab's cashBalance when that lies within a cent a
// position of it. What an account held at the end of a day D, from an
// anchor fetched at t, is the anchor's opening holdings O, what it held
// less what every counted row posted at or before t moved, plus L(D), what
// the counted rows of every day up to D moved: the posting-time rule,
// which takes a row posted after the snapshot but booked on an earlier day,
// as an "as of" dividend, or interest posted in the evening, where it
// belongs. A row of the API is posted at its time; any other at its posted
// date, inside a window that the anchor's fetch can fall in, and then by
// assumption (posting_assumed). Between two consecutive anchors of an
// account, the difference of their opening holdings is what the rows do
// not explain: the stretch between them agrees when that is 0, within what
// History's four places and the rounding of market values allow, and when
// it does not, the rows that may explain it are listed, each with the
// command that settles it; it is crossable, so that a rebuild can cross
// it, when every day of it is covered, no counted row of unknown amount or
// quantity was posted between its anchors, and its account has no counted
// row of unknown day.
//
// A day's holdings come from an anchor that stands for it, one taken
// after the close of the day's last session, so that a Friday evening's
// stands for the weekend; else along the rows from the anchors either
// side of it, back from the later or forward from the earlier, across
// days that a carrier covers: the API's coverage, a History export's
// established complete, or a transactions -json file's, which the store
// takes for the API's until the sync. An anchor taken on a session's day
// from 04:00, before the session opens, as on Monday morning, holds the
// rows posted that morning, such as a dividend, so its days, and the paths
// from it, cross that day too; one taken at 00:05, as a schedule in
// Pacific time takes it, does not. A day that no carrier covers breaks a
// path that would cross it, as does a row of unknown amount, quantity or
// day that would enter the day's holdings, or may, posted on either side
// of the fetch of an anchor inside its posting window; a crossable stretch
// that does not agree leaves its days to no path, its first anchor's among
// them, even when they are its second's too. Each day is then exact,
// rebuilt or missing by the prices of what it held, an exact day noted
// unconfirmed when nothing confirms the rows posted between its anchor's
// fetch and its end.
//
// Your decision of when an account started or ended (D30, as revision F2
// has it: schwabtx edit A… -start DATE, -end DATE) says what it held
// outside its life. A start is a zero anchor: one fetched an instant
// before 00:00 New York on the day, holding nothing, of the last session
// before it, which stands for no day; every day before it is then exact
// and 0 (account_start), its flows known, and the paths run forward from
// it as from any anchor. It holds the rows booked before the day and none
// booked from it, whenever they were posted, so that a row booked from the
// day enters the days from its own by those paths, its amount not read or
// its doubt with it, though it was posted the evening before. A counted
// row booked before the day that moved something, or whose amount or
// quantity the store could not read, or a snapshot whose holdings are of a
// day before it, as one fetched at 00:05 on the day is, that holds
// something, contradicts it: every day before it is then missing
// (start_contradicted), naming them, and no other day changes. A stretch
// from it to the next anchor, crossable, that does not agree holds in
// doubt the days before the start from its market date, as it holds those
// after (disagrees), since the account may then have held something before
// the day; no other stretch holds a day before the start in doubt, though
// the days of a later anchor reach back before it, as those of one fetched
// at 00:05 on the day do. An end stands when a path reaches 0 by it: the
// day itself, as the paths give it, is exact or rebuilt and holds nothing
// at its end, no counted row booked after it moved something or is of an
// amount or quantity not read, and no snapshot fetched from the next day
// holds something, the rows of the day, which emptied the account, being
// its flows; or, as when no carrier covers the day once the account's
// history stops, the day before is so, and nothing is booked from the day
// itself nor held by a snapshot fetched from its start. Cash within the
// rounding of the anchor that such a day comes from, a cent a position of
// one whose cash is its liquidation value less its positions' market
// values, is taken as 0 (cash_rounding). Every day from it is then exact
// and 0 (account_end), and else missing (end_not_empty), saying what keeps
// it from standing: what the day itself held at its end, the rows and
// snapshots after it, or that the day is missing, beside its reasons, so
// that what fills that day fills them too. The two days are placed, and
// priced, whatever days the series asks for. Neither decision changes how a
// row counts, and Schwab's figure is beside no day that one gives.
//
// A row that the store counts one way and that may be the other is a doubt
// (D27): a row held out, or waiting for you, that may count (waiting_row),
// or linked to an API row that does not count (linked_api_uncounted); a
// counted row that a flag of the store questions (doubtful_row), that is
// PENDING (pending_row), a sweep without its opposite (sweep_unpaired), a
// MONEY_MARKET row of cash and no fund's shares, whatever its category
// (money_market_cash), a TD Ameritrade row whose description is a trade and
// that moved no shares (tda_trade), or a row of shares whose exports name
// two symbols (symbol_unsure); a History row that ends an option, Expired,
// Assigned or Exercised, whose sign neither its opening row on the account's
// rows nor an anchor holding it before its expiration settles
// (option_end_sign, D29); and a row that an anchor fetched inside its
// posting window places by assumption (posting_assumed), which leaves every
// path from the anchor in doubt. The values count each as the store counts
// it, as Store.Flows does, and a stretch that a carrier covers whole and
// whose snapshots agree settles each of its doubts that, taken otherwise,
// alone or with any of its other doubts, would leave it not agreeing:
// Schwab's own snapshots agree with the store's counting of it, and with no
// other. So two doubts that offset each other, as a sweep out and its
// opposite back that the store does not pair, or two anchors that place one
// row by assumption alike, settle nothing, nor does a stretch that may hold
// a row in doubt whose amount is not known; but a doubt that one stretch
// settles is no longer one of another, which may then settle what it
// offset, and the stretches settle again until none settles more. A doubt
// that nothing settles breaks each path that rests on it, as a row of
// unknown amount does, so that a day of a one-sided path, or an anchor's
// own day, that it enters is missing, while each day of a stretch that
// agrees has the path that it does not enter.
//
// The holdings that a path gives are checked (D28), on every day that it
// gives, whichever of them the series asks for: one below 0 by more than
// History's places, on a run from a day on which no row opens a short that
// holds the market date of no anchor holding it short as much as the path
// does, voids every day of that path from its anchor, back, at or forward,
// and of the anchor's own days, each whose window holds a row of it that
// the path crosses (negative_holding), naming the likely cause; an option
// held on a day of a path after its expiration, an anchor's own day apart,
// leaves that day missing, as does, of every day of a path to the
// expiration, an opening sale of it while the path holds it long, or an
// opening buy while short, as a row of its end missing leaves a path back
// from after it (option_without_end, R2), naming each row of it in doubt or
// of an unknown quantity that what the path holds rests on, which may be
// that row; and a day that one of two rows that should move the account
// together enters and the other does not is missing: an option's end and
// its underlying's trade at the strike that History books days later
// (assignment_unaligned), or a sweep and its opposite booked on two days
// (sweep_split). Cash below 0 at the end of a day of a CASH account is
// noted (negative_cash).
//
// A holding is priced by an observation of its day, and by nothing else: a
// stock's or an ETF's close of the day's last session, as the latest read
// of its daily prices that served candles served it, used even when Schwab
// may yet change it (close_provisional), and never another session's; a
// fund's close likewise, once every trade of it and every anchor's mark of
// it is within half a cent a share of its close; a money market fund's
// unit, 1, when its anchors value it at its quantity and its trades are at
// 1.00; or, on a day that an anchor stands for, the anchor's market value
// of it, to the cent, over its quantity, its mark, which prices an option,
// a bond, a security known by its CUSIP alone, a fund whose closes nothing
// has verified, and a stock on a session that its read served no candle
// of, as of a halt, but within five sessions of a split's credit of it. A
// market value of 0, as Schwab sent it, is no price (zero_mark), unless
// your decision says that the security was worth nothing by then; a future
// is never priced, and no trade's price is ever used. A dividend counts on
// the day that its row is booked, its pay date, as the cash that it paid
// (cash basis), since the store keeps no ex-dates: from its ex-date, on
// which the close drops by it, to its pay date, a day's value is short of
// it, and a period that ends between the two has a gain short of it, which
// the next period's holds.
//
// A close is the price of a share on the basis of its read, which Schwab
// adjusts for every split it has applied, and a holding is worth its
// quantity as held times the close times B: the ratios of the splits that
// the account's rows credited after the day and that the read holds, over
// those credited on or before it that the read lacks. A split's credit is
// a History Stock Split row. Its ratio is what a change of the closes from
// one read to the next by one factor shows (history.CompareCloses), or
// what the credit took the account's holding from and to, by the rows from
// an anchor that places the credit with certainty and whose rows rest on
// no row in doubt of the instrument that no stretch settles, nor on one
// whose quantity may be restated, a ratio of p and q up to 50, or, with a
// Cash In Lieu row, the one likely split that falls short of it by less
// than a share; a History row has no time, so that another row of the
// instrument booked on the credit's day may come before it or after it,
// and the rows give a ratio only when every order of up to eight such rows
// gives the same one, but the split of the closes that shows the credit is
// one whose ratio they fit in any one order, or, of more than eight, in the
// one that books each before the credit. A change of the closes about the
// credit's day other than the split of them that shows it, if one does,
// whether from earlier reads or later ones, and so a split of them whose
// ratio the credit's rows fit in no order, leaves whether the read holds
// the split in doubt, and every day of the instrument in the account
// unpriced, however late the read was answered, since the store keeps the
// reads that show the change. Else a read holds it when a split of the
// closes from one read to the next shows it, when it was answered after
// the fifth session after the credit had closed, or when the checks of
// prices before the credit that one choice alone fits agree; a read that
// lacks it may serve the closes from its first day on the new basis on as
// they happened, so that only its days before the credit's window are
// priced. Every trade's price and every anchor's mark of an instrument
// that takes closes is checked against its close times B, from 0.8 to
// 1.25, but within five sessions of a split's or a share event's credit,
// or of a spin-off; a failure leaves its days unpriced up to an anchor
// whose mark passes. What is not known
// leaves days unpriced: a ratio (split_ratio_unknown), whether the read
// holds a split (split_not_in_prices), a split known from the closes or
// another account's credit that an account holding the instrument holds no
// credit of (split_without_row), a change of every close before a day by
// one factor that is no split, or a split whose ratio is strictly between
// 0.8 and 1.25, as 0.98 is, which CompareCloses takes for a split of 50 for
// 49, with no row that credits it (adjustment_unknown), and a check that
// fails (basis_mismatch, near a split's ratio, else price_check_failed).
// The store may lack the credit of a split_without_row or
// adjustment_unknown split too, and a path forward from an anchor that
// lacks it holds the old quantity, which a sale of the new shares may take
// to 0 while the account still held the rest; so a day whose path holds
// none of the instrument, but held some on a day that the credit may be
// booked on, is unpriced as well. The path's holding on another day
// differs from the day's by the rows of the instrument booked between
// them, so that a day is unpriced so: of a split that adds shares, when a
// row of it is booked from the first day that the credit may be booked on
// to the day, as a sale of the new shares, and the day's anchor was fetched
// before History posted a credit booked as of the row's day, or as of the
// last day that it may be booked on, whichever is earlier; of one that
// takes shares away, when a row of it is booked after the day and on or
// before that last day and the anchor's market date, as a purchase before
// the credit; and of a ratio not known, either. A path that holds none of
// the instrument on the day holds none as the account did when no row of
// it is booked between the credit and the day, since it then holds what
// the account held, or that times the split's ratio, which is none only
// when that is. Another account's credit tells of such a split whatever
// prices the instrument, though no close does: a day whose path holds none
// of it is unpriced as above. A split's credit, or a share event, whose day
// the store could not read breaks every path of its account (unknown_row),
// and tells the other accounts of a split, or an event, of a day and a
// ratio not known: in each that holds the instrument, whatever credits of
// it the account holds, which may be of other splits, every day of it is
// unpriced (split_without_row, or share_event), and, of a credit, a day
// whose path holds none of it as above, the credit being one that may be
// booked on any day.
//
// A share event (D23), a History Stock Div Dist row or an API row of a kind
// that the probes have not settled, RECEIVE_AND_DELIVER, MEMORANDUM,
// MARGIN_CALL, MONEY_MARKET or SMA_ADJUSTMENT, that moves shares and no cash
// and that you booked no trade, transfer or journal, whatever its flags,
// moves what an account holds without cash, and the closes before it may be
// on the basis of the shares before it, B 1, or after it, B its ratio, what
// it took the holding from and to, which another row of the instrument
// booked on its day whose order with it the store does not know leaves
// not known, so that nothing settles it. A check of a price before it settles
// which, when exactly one of the two puts it in the band and they are
// farther apart than the band is wide, below 16/25 or above 25/16 (R8); else
// its days of the instrument before the end of its window are unpriced
// (share_event). Its first session on the basis after it, as its ex-date is,
// may be any of its window's, on either side of it (DC 6.10), so that
// settled to the basis before it, the days of its window are unpriced,
// however late its read was answered; settled to the basis after it, it is a
// split's credit (D21), which another account that held the instrument
// across it must credit too, by a credit or a share event so settled of its
// own (split_without_row); and not settled, it leaves such an account's days
// of the instrument before the end of its window unpriced too. Into a
// holding of 0 it has no question of basis (R1), and credits none of the
// shares held before it; nor does one that is not settled to the basis
// after it credit a split whose window it meets, since it may be another
// event, as a stock dividend of a few percent would be. The
// band cannot see a missing row of a ratio below 1.25, as a split of 5 for 4
// or a stock dividend of a few percent is: a check of a price fits both
// bases, or neither by a day's move, so that such an event is never settled,
// and a split of such a ratio that the store holds no row of passes every
// check, as does the price of a counted row whose quantity a later split of
// such a ratio restates, which then settles that quantity. A History
// Spin-off row names only the new security (R6): every holding that takes
// closes and that the account held across its day, by the rows from the
// anchor before it or from the one after it, either of which a path to the
// day before it may come from, or may have held when rows in doubt, or
// rows whose quantity may be restated, leave what it held so, may be its
// parent, whose closes Schwab may adjust for it by a factor that the store
// cannot measure (open question S6 of docs/ROADMAP.md), so that its days
// before it are unpriced (spin_off_parent); and the new shares' days within
// five sessions either side of it, where the parent's drop and their
// arrival may fall on different days (spin_off_window). A counted row whose
// quantity another export gives otherwise may be on the basis of a later
// split (quantity_basis_unknown): its own price, checked against its day's
// close times B, settles it, or a stretch whose snapshots agree, and else
// the days it enters are unpriced, those whose path holds none of its
// instrument too, since they may hold some; nor does its own price settle
// what the account held when a credit's ratio is worked out from the rows,
// nor whether the read holds a credit's split, nor on which basis a share
// event's closes before it are, on each of which B rests: it fits the
// close times the B of whichever basis its quantity is on, so that its
// check, which would settle B by the basis that it is in doubt of, takes
// no part in deciding them. A money market fund's unit checks its price as
// a close of B 1 would, and settles it, since every row of one that gives
// a price trades it at 1.00 (D25). Of any other instrument that takes no
// close, as one of no read or a fund whose closes nothing else verifies,
// only a stretch settles it, and its price, in doubt as its quantity is,
// verifies no fund's closes. A History row linked to an API row never
// counts, so that the API row's quantity is the one used, which RS §3.3
// shows on its day's basis, though whether the API restates one is still
// open (open question S2 of docs/ROADMAP.md). A change of identity, as a
// reverse split, is two rows of two securities (D24), which the uniform
// rule applies to, and whose old CUSIP a path holds below 0. An id that two
// securities may share, which your decision or two CUSIPs say, is never
// priced (id_conflict).
//
// Your decision that a security was worth nothing from a day (U5, as
// revision F3 has it: schwabtx edit K:… -worthless DATE), as a delisted
// one that Schwab values at 0 may be, prices its instrument at 0 on each
// day from then, in every account: a unit of 0, noted worthless, naming
// the decision, in place of every other observation and of whatever
// leaves the basis of its closes in doubt, since a holding of it is then
// worth 0 whatever its quantity. A decision on any key of a security whose
// instrument it is applies to the instrument, and of the decisions on two
// of its keys the earliest day holds, the note naming both. A mark of 0
// before the day is still no price. An admitted anchor of a market date on
// or after the day that values a position of it at other than 0, to the
// cent, or a counted row booked on or after it that moves it at a price
// other than 0, contradicts the decision: no day from then that holds the
// instrument is priced (worthless_contradicted), naming them, and the days
// before are as they were. A close contradicts nothing, since a delisted
// security's ticker may be another's by then, nor does a row without a
// day. An id that two securities may share is still never priced, nor is
// a future.
//
// Compute gives, of the set of accounts that the input was read for, every
// calendar day of each account, with where its holdings come from, their
// prices and its mark:
//
//   - exact: an anchor stands for the day, and every holding is priced by
//     an observation of it; noted unconfirmed when nothing confirms the
//     rows posted between the anchor's fetch and the day's end;
//   - rebuilt: the rows rebuild the day's holdings from an anchor, across
//     covered days only, and every holding is priced; noted one_sided when
//     only one anchor's path reaches it;
//   - missing: anything else, with every reason, and the known part, its
//     cash and the holdings priced, which is shown and never a value.
//
// Beside each of an anchor's own days, those whose last session is its
// market date, of an anchor taken outside a session, is Schwab's figure,
// whether or not the anchor stands for the day, as when a stretch from it
// that does not agree, a row of unknown amount or a day that no carrier
// covers keeps it from that: the anchor's liquidation value, and, on an
// exact day, the difference from it, which is the closes against Schwab's
// marks, an instrument's part at a time and the cash's, and what the rows
// posted in the window between the fetch and the day's end moved, each
// row named, to the cent. The set's total of each day is the sum of its
// accounts' values, exact when every one is, rebuilt when none is missing,
// and else missing, naming the accounts that are; its flows are the set's,
// but the journals between its accounts, which cancel. The issues group
// the reasons of each account's missing days by cause, the code and what
// its fix acts on: an instrument whose price is wanting, whichever anchors
// or sessions say so; a run of days that no carrier covers; a row of
// unknown amount, quantity or day, or a stretch that does not agree; the
// account's snapshots, none of which anchors it; your decision of its start
// or end; or the days before the calendar's first session. Each has its
// runs of days, the days that give its cause alone, a text that says its
// cause in words that do not grow with its days, and its fix; a day that no
// path reaches is never priced, so that fixing what keeps a path from it
// may bring other reasons of the day to light. The stretches say what the
// rows do not explain between each pair of anchors. Of each admitted
// snapshot, the quantities of the session before its market date that
// Schwab sent in its positions are compared with what the rows rebuild
// back from it at the end of that session's day, within 50 millionths for
// each History row of an instrument on that path, unless something breaks
// that path, as a day that no carrier covers or a row of unknown amount,
// quantity or day does, or a crossable stretch that does not agree lies on
// it or holds that day in doubt, and a difference is noted
// (prev_session_differs): the data of open question S13 of
// docs/ROADMAP.md, on which no day's value, mark or reasons rest.
//
// Returns gives internal/returns what a return over a period takes, of an
// account or of the set (D32, as revision R1/F1 has it): the values of
// its exact and rebuilt days, and the flows of the days after its first,
// an account's every flow and the set's but the journals between its
// accounts, which cancel; shares moved in or out are valued at the
// series' own price of their day, as its holdings are, and not at the
// row's, so that the return counts no difference of the two as gain or
// loss. A return is refused, and its gain, the end's value less the
// start's less what flowed in net of what flowed out, is none, when an end
// of the period has no value, naming the nearest days that have one; when
// a day after its first is not covered for an account of the set, so that
// its flows are not known; when its values come from anchors either side of
// a stretch that does not agree, crossable or not, or such a day is missing
// because one does not agree, whose difference the values either side hold,
// or may, and the flows do not, so that the return would count it as gain
// or loss, as it would a deposit that the store holds out; when such a day
// holds a row that the values count and the flows may not, shares or cash
// moved by a row booked other, a History row that may be an API row that
// counts too, or a row of unknown amount, until you classify it; or when a
// flow's value, or its amount, is not known. It changes no day's value,
// mark or reasons.
//
// A Benchmark is a symbol that the input names besides, a ticker or a $
// index, to compare the accounts with; it changes no day of the series.
// The close of a day is its last session's, by the rule of a held
// ticker's close; a symbol that the store knows as a mutual fund has none
// (fund_unverified). A change of a ticker's closes between reads that an
// adjustment for a dividend could be is evidence of open question Q8, and
// leaves no return over two sessions or more known; a change that raises
// every close before a day by one factor and is no trusted split, and a
// change of a $ index's closes by one factor, leave a return across the
// days it took effect within unknown; and a change of a $ index's closes
// by more than one factor leaves unknown a return over two sessions or
// more that starts before the last of the days it took effect within
// (adjustment_unknown). A correction of some days leaves none unknown, as
// the basis read holds it.
// A jump of a ticker's close of 0.8 or less, or 1.25 or more, while the
// basis read may yet lack a split that would explain it, leaves a return
// across it unknown (close_jump). A split of a ratio strictly between 0.8
// and 1.25 that the basis read lacks is missed until a later read shows
// it.
//
// The rules do not yet value an option at 0 from its expiration, move an
// assignment's stock trade to its option's end, or chain a reverse split's
// old shares to the new ones (D24), which leave those days missing.
//
// Every row that counts moves cash by its amount and each instrument by
// its legs, whatever its category. Instruments are named by their ids,
// which the input gives every row and position. Money is integer cents and
// quantities integer millionths; a value is a product of a quantity and a
// price taken exactly, in big.Rat, and rounded half away from zero once per
// holding.
//
// The package is pure: it reads no store and reaches no network. Of this
// module it imports no package but internal/history, for its input's
// types, internal/nyse, internal/nytime and internal/returns.
package valuation

// Version is the version of the rules by which the series is worked out.
// It changes with any rule that changes a day's value, mark or reasons, so
// that a report kept from an earlier version says by which rules it was
// made.
const Version = 1
