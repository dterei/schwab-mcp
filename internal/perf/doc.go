// Package perf works out the returns of a period of a valuation series: of
// each account of the set and of their total, the time-weighted return and
// the money-weighted return that internal/returns computes, each with its
// rate a year, or why it has none. It composes what the series gives,
// Series.Returns, with the math, and decides in one place what is refused,
// what has no number, what is given a rate a year and how a rate is
// rounded, so that schwabtx perf and the MCP server say the same.
//
// A period is (From, To]: its return runs from the value at the end of
// From, which holds that day's flows, to the value at the end of To, as
// Series.Returns takes it. PeriodOf picks its days. An end that the caller
// gives is never moved. An end left to its default is the first or the
// last day on which the set's total has a value, the first before a given
// To or the last after a given From; and the series' own end, the first
// day that a snapshot's holdings reach or the last day that has ended,
// when there is no such day, or when neither end is given and the total
// has a value on fewer than two days. The total has a value only on a day
// on which every account of the set has one, so that the default gives
// every row a value at both ends when the total has one; and a default end
// never falls on the other end, so that a period has no days only when the
// caller gives one day for both, or the series is one day.
//
// The math never sees an input that Series.Returns refuses: values and
// flows that it refuses still make a number, one that looks right and is
// not, as when a deposit that the store holds out counts as gain. Each of
// a row's two measures has one of three outcomes. It is refused (refused)
// when its input is, and then the math is not run. It has no number, and
// a code says why: no_days over a period of no days; too_large when its
// gain does not fit in cents, or its figure is not finite or not under
// 1e7 as a fraction; the engine's causes, no_capital, lost_all and
// nothing_held of a time-weighted return, and no_sign_change, no_cash,
// no_root and multiple_roots of a money-weighted one; and large_gap of a
// time-weighted return that would bridge a Large run of days without a
// value, whether the engine gives it a number or finds that it lost more
// than all of the capital over that run, which no chain of valued days
// does while no value is below 0, so that the engine's causes come first
// but for that loss, and the figure's range is checked after. Or it has a
// number. The two are decided apart, so that one can have a number and
// the other none: a loss of more than all of the capital has no
// time-weighted return and has a money-weighted one.
//
// A rate a year is given only over 365 days or more of the measure's own
// span, which GIPS asks of an annual rate, so that a short period's rate a
// year, which is noise, is never shown (under_a_year). A time-weighted
// return's span is (Inception or From, Through or To], from the first day
// on which anything was held to the last; it has no rate a year either
// when nothing was held on some days of its span (held_nothing), which the
// rate would count. A money-weighted return's span is (Base, Last], the
// first and the last day of its cash, counted with Base's own day when the
// period starts from a value of 0, as the time-weighted return counts a
// deposit into nothing from the start of its day, so that such a deposit
// opens both spans on one day. A year is 365 days, as the XIRR counts it,
// so that 10% over a leap year is 9.97% a year. A rate a year that is
// given and is not under 1e7 has none (too_large), its measure's figure
// kept.
//
// A time-weighted return that bridges, by Modified Dietz, runs of days
// without a value whose days, or the day of the value after them, hold a
// flow is approximate, and so is its rate a year: it is given, with its
// Gaps, when no such flow was 10% or more of its run's capital. When one
// was, its run is Large, at which GIPS would ask for a value, and the
// return has no number (large_gap), its Gaps kept: Modified Dietz takes one
// rate over the whole run and the day of the value after it, which a large
// flow may leave far from the true time-weighted return, as 11.54% against
// 0.495% when 1,000.00 is held for 29 days without a value and 100,000.00
// put in on the 30th, which has one and earns 0.495%: the flow falls on no
// day of the run, and the run is Large all the same. Its text names the
// days of each Large run that the engine reaches, up to three, or past
// three how many there are, says that a value is needed on them, and names
// the schwabtx values -gaps that says what fills them. Of such a return,
// the engine reaches every run of the period but when the one rate loses
// more than all of the capital over a Large run: it stops at that run, so
// that the runs after it are in neither the text nor Gaps until that run's
// days have a value. A run of days without a value that holds no flow, on
// its days or on the day of the value after it, leaves a return exact, and
// the money-weighted return, which needs no value between the period's
// ends, is given whatever the days between them hold.
//
// The total is one portfolio: the set's total value, and the flows that
// are not internal to the set. It is never an average of the accounts'
// returns, and its gain is the sum of theirs only when every row has one
// and no shares moved between two accounts of the set, each side of which
// is valued at its own account's price of the day; Of checks no such sum.
// A row's figures rest on its first and last days, whose notes say when a
// day's value may yet change, close_provisional and unconfirmed, and the
// total's on its accounts' days.
//
// A benchmark, when the series holds one, has a price return from the
// closes that the valuation gives of it: over the period, the close of To
// over that of From, less 1, none over a period of no days (no_days); and
// beside each row's time-weighted return, over exactly the days that it
// counts, the product of that ratio over each run of them, so that a row
// is set against no day before its first deposit, after it emptied, or on
// which it held nothing, and none for the row's own reason when the
// time-weighted return has none. A figure has none for the first reason
// that the valuation gives of the closes it rests on, or too_large; its
// rate a year follows a time-weighted return's rules over the same days.
// The figures are never approximate, and their notes, close_provisional,
// are those of the closes they rest on, apart from the row's own.
//
// A rate is a percent, rounded in one place, Pct: to 6 places, written
// with no exponent, and given only when it is finite and under 1e7 as a
// fraction. PctText writes it to 2 places from the integer that Pct rounds
// to, so that a table never disagrees with the JSON beside it.
//
// The texts that perf composes, every Why's and the period's line, hold
// codes, dates, refs and percents only: no label, no dollars and nothing
// as the caller gave it. Every command they name is schwabtx values. A
// benchmark's none of a close, of a change of its closes or of a jump in
// them is the valuation's reason, passed on as it gives it.
//
// The package is pure: it reads no store, no clock and no network. Of this
// module it imports no package but internal/nytime, internal/returns and
// internal/valuation.
package perf

// Version is the version of the rules by which the returns are worked out
// from a series. It changes with any rule that changes a figure, a code or
// the days a figure is over, so that a report kept from an earlier version
// says by which rules it was made.
const Version = 1
