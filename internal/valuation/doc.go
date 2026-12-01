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
// command that settles it; it can be crossed when every day of it is
// covered and no row of unknown amount or quantity was posted inside it.
//
// So far the engine admits anchors, places and sums the rows, and checks
// the stretches; the paths, the prices and the marks of each day, and
// Compute, which gives the series, are still to come.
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
