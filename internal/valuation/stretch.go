package valuation

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/dterei/schwab-mcp/internal/nytime"
)

// historyTolerance is how far, in millionths, a History row's quantity may
// be from the quantity it moved: History writes four places, so half the
// last of them.
const historyTolerance = 50

// covered is the days of an account that a carrier covers (D15): those a
// rebuild may cross, whose rows the store holds whole. It is runs of days,
// in order, apart and not adjacent. The carriers that make it from the
// input's coverage come with the paths; until then whoever asks for the
// stretches gives it.
type covered struct {
	runs []dayRun
}

// A dayRun is the days from From to To, both included.
type dayRun struct {
	From, To nytime.Date
}

// coveredBy returns the days that runs cover.
func coveredBy(runs ...dayRun) covered {
	sorted := slices.SortedFunc(slices.Values(runs), func(a, b dayRun) int { return cmp.Compare(a.From, b.From) })
	var c covered
	for _, r := range sorted {
		if r.To < r.From {
			continue
		}
		if n := len(c.runs); n > 0 {
			last := &c.runs[n-1]
			if after, ok := addDays(last.To, 1); r.From <= last.To || ok && r.From == after {
				last.To = max(last.To, r.To)
				continue
			}
		}
		c.runs = append(c.runs, r)
	}
	return c
}

// every reports whether c covers every day from from to to.
func (c covered) every(from, to nytime.Date) bool {
	i, found := slices.BinarySearchFunc(c.runs, from, func(r dayRun, d nytime.Date) int { return cmp.Compare(r.From, d) })
	if !found {
		i--
	}
	return i >= 0 && c.runs[i].To >= to
}

// addDays returns n days after d, and whether d is a date.
func addDays(d nytime.Date, n int) (nytime.Date, bool) {
	day, err := time.Parse(time.DateOnly, string(d))
	if err != nil {
		return "", false
	}
	return nytime.Date(day.AddDate(0, 0, n).Format(time.DateOnly)), true
}

// A tolerance is how far what the rows do not explain of a stretch may be
// from 0 for it to agree (D17): cents of cash, and millionths of each
// instrument by id, none for one not listed.
type tolerance struct {
	cash   int64
	micros map[string]int64
}

// within reports whether h is within t of 0.
func (t tolerance) within(h holdings) bool {
	if abs(h.cash) > t.cash {
		return false
	}
	for id, m := range h.micros {
		if abs(m) > t.micros[id] {
			return false
		}
	}
	return true
}

// widen adds to t 50 millionths of each instrument that r moves, when r is
// a History row.
func (t *tolerance) widen(r *row) {
	if r.Source != "file" {
		return
	}
	if t.micros == nil {
		t.micros = map[string]int64{}
	}
	for id := range r.moved.micros {
		t.micros[id] += historyTolerance
	}
}

// toleranceOf returns the tolerance of the stretch from x to y, whose
// counted rows posted between the anchors' fetches are posted (D17): a
// cent a position of each anchor whose cash is its liquidation value less
// its positions' market values, and 50 millionths of an instrument for
// each History row of it among posted.
func toleranceOf(x, y *anchor, posted []*row) tolerance {
	tol := tolerance{micros: map[string]int64{}}
	for _, z := range []*anchor{x, y} {
		if z.CashFrom == cashFromLiquidation {
			tol.cash += int64(z.positions)
		}
	}
	for _, r := range posted {
		tol.widen(r)
	}
	return tol
}

// stretches returns the stretches between a's consecutive admitted
// anchors, in order (D17), the days that cov covers being those a rebuild
// may cross. Two anchors of one instant hold the same (A5), so no stretch
// lies between them.
func (a *account) stretches(cov covered) []Stretch {
	var out []Stretch
	var prev *anchor
	for _, b := range a.anchors {
		if !b.Admitted || prev != nil && !b.FetchedAt.After(prev.FetchedAt) {
			continue
		}
		if prev != nil {
			out = append(out, a.stretch(prev, b, cov))
		}
		prev = b
	}
	return out
}

// stretch returns the stretch from x to y, consecutive admitted anchors of
// a.
//
// What the rows do not explain, Δ, is y's opening holdings less x's: what
// y held, less what x held, less what the counted rows posted between
// their fetches moved. On every day between them a rebuild back from y and
// one forward from x differ by Δ, so one comparison settles the stretch. It
// is crossable when every day from x's market date to y's is covered and
// no counted row of unknown amount or quantity was posted between their
// fetches; it agrees when Δ is known and within the tolerance. When it
// does not agree, the rows that may explain Δ are its candidates.
func (a *account) stretch(x, y *anchor, cov covered) Stretch {
	delta := y.open.clone()
	delta.add(x.open, -1)
	s := Stretch{AccountID: a.ID, From: x.Snapshot, To: y.Snapshot, CashCents: delta.cash}
	if len(delta.micros) > 0 {
		s.Micros = maps.Clone(delta.micros)
	}
	var unknown []*row
	for _, r := range a.unknown {
		if r.undated || r.at.After(x.FetchedAt) && !r.at.After(y.FetchedAt) {
			unknown = append(unknown, r)
		}
	}
	posted := a.postedIn(x.FetchedAt, y.FetchedAt)
	tol := toleranceOf(x, y, posted)
	s.Crossable = len(unknown) == 0 && cov.every(x.MarketDate, y.MarketDate)
	s.Agrees = len(unknown) == 0 && tol.within(delta)
	if !s.Agrees {
		s.Candidates = a.candidates(x, y, posted, unknown, delta, tol)
	}
	return s
}

// doubts are the flags that question whether a counted row counts as it
// should (D27's doubtful_row), and the sweep without its opposite.
var doubts = []string{
	"late_api_row", "near_duplicate", "counts_differ", "missing_from_later", "absent_earlier", "not_in_files",
	"reversal_signs", "unpaired_reversal", "unpaired_sweep",
}

// settles are what settles a candidate of each Why, its ref in place of
// the %s.
var settles = map[string]string{
	"held_out":           "schwabtx edit %s -link none, if no API row is it",
	"uncertain":          "schwabtx edit %s -link T… with the API row it is, or -link none",
	"linked":             "schwabtx edit %s -link none",
	"gone":               "schwabtx edit %s -count yes, if it stands",
	"invalid":            "schwabtx edit %s -count yes, if it stands",
	"user":               "schwabtx edit %s -count yes",
	"late_api_row":       "schwabtx edit %s -link T… with the API row that is it, else -reject T…",
	"near_duplicate":     "schwabtx edit %s -count no, if Schwab corrected it",
	"counts_differ":      "schwabtx edit %s -count no, if the later export is right",
	"missing_from_later": "schwabtx edit %s -count no, if the later export is right",
	"absent_earlier":     "schwabtx edit %s -count no, if it was cancelled",
	"not_in_files":       "schwabtx edit %s -count no, if the History export is right",
	"reversal_signs":     "schwabtx status -review, then schwabtx edit %s",
	"unpaired_reversal":  "schwabtx status -review, then schwabtx edit %s",
	"unpaired_sweep":     "schwabtx edit %s -pair REF2, REF2 its opposite",
	"pending":            "schwabtx edit %s -count no, if Schwab did not book it",
	"posting_assumed":    "none: the store does not know when %s was posted",
	"unknown_row":        "schwabtx edit %s -count no, if it moved nothing; else none yet: open question U10",
}

// candidates returns the rows that may explain Δ, delta, of the stretch
// from x to y, whose counted rows posted between the anchors' fetches are
// posted, of which unknown are those of unknown amount or quantity, and
// whose tolerance is tol; each with Explains when Δ, with what it moved
// taken out or put back as below, alone or with another candidate's, is
// within the tolerance and 50 millionths for each History row among them.
//
// They are the rows of unknown amount or quantity, which keep the stretch
// from being crossed; the uncounted rows posted between the fetches, or
// whose posting window holds either fetch, which may count; the counted
// rows posted between them that a flag, or PENDING, questions, which may
// not; and the rows that either anchor places by assumption, which may be
// posted on its other side. A row is listed once, by the first of these
// that it is.
//
// Each is taken otherwise than the stretch takes it, one way only. An
// uncounted row is taken as counted and posted between the fetches, which
// takes what it moved out of Δ, as does posting between them a row that an
// anchor places outside them by assumption; a doubtful row is taken as not
// counted, which puts it back into Δ, as does posting outside them a row
// placed between them. Its Settle need not make it so. Counted, an
// uncounted row that the rule places outside the fetches is placed
// outside them still, which leaves Δ as it is, so its Settle says where
// the rule places it; and a row flagged reversal_signs, unpaired_reversal
// or unpaired_sweep is reviewed or paired, which may leave it counted.
func (a *account) candidates(x, y *anchor, posted, unknown []*row, delta holdings, tol tolerance) []Candidate {
	type candidate struct {
		Candidate
		r *row
		// sign is 1 when the row is taken as one of the counted rows posted
		// between the fetches, which the stretch does not take it to be,
		// so that what it moved comes out of Δ, and -1 when it is taken as
		// not one of them, so that it goes back into Δ.
		sign int64
	}
	var cs []candidate
	listed := map[string]bool{}
	// add lists r, why it may explain Δ, its sign, and what its Settle
	// adds to the command that settles a row of that why.
	add := func(r *row, why string, sign int64, more string) {
		if listed[r.Ref] {
			return
		}
		listed[r.Ref] = true
		settle, ok := settles[why]
		if !ok {
			settle = "schwabtx status -review, then schwabtx edit %s"
		}
		cs = append(cs, candidate{Candidate{Ref: r.Ref, Why: why, Settle: fmt.Sprintf(settle, r.Ref) + more}, r, sign})
	}
	// between reports whether the rule places r between the fetches.
	between := func(r *row) bool { return r.at.After(x.FetchedAt) && !r.at.After(y.FetchedAt) }
	for _, r := range unknown {
		add(r, "unknown_row", 1, "")
	}
	for _, r := range a.uncounted {
		_, atX := r.postedBy(x.FetchedAt)
		_, atY := r.postedBy(y.FetchedAt)
		switch {
		case !r.undated && between(r):
			add(r, r.CountedWhy, 1, "")
		case !r.at.After(x.FetchedAt) && atX:
			add(r, r.CountedWhy, 1, fmt.Sprintf("; counted, the posting rule places it before %s, outside this stretch, "+
				"but the store does not know when it was posted", x.Snapshot))
		case atY:
			add(r, r.CountedWhy, 1, fmt.Sprintf("; counted, the posting rule places it after %s, outside this stretch, "+
				"but the store does not know when it was posted", y.Snapshot))
		}
	}
	for _, r := range posted {
		for _, f := range doubts {
			if slices.Contains(r.Flags, f) {
				add(r, f, -1, "")
			}
		}
		if r.Status == "PENDING" {
			add(r, "pending", -1, "")
		}
	}
	for _, r := range slices.Concat(x.assumed, y.assumed) {
		if between(r) {
			add(r, "posting_assumed", -1, "")
		} else {
			add(r, "posting_assumed", 1, "")
		}
	}
	if len(unknown) == 0 {
		// explains reports whether rest, what is left of Δ, is within the
		// tolerance, given the History rows among rs.
		explains := func(rest holdings, rs ...*row) bool {
			t := tolerance{cash: tol.cash, micros: maps.Clone(tol.micros)}
			for _, r := range rs {
				t.widen(r)
			}
			return t.within(rest)
		}
		known := func(c candidate) bool {
			return !c.r.unknown() && (c.r.moved.cash != 0 || len(c.r.moved.micros) > 0)
		}
		for i := range cs {
			if !known(cs[i]) {
				continue
			}
			rest := delta.clone()
			rest.add(cs[i].r.moved, -cs[i].sign)
			if explains(rest, cs[i].r) {
				cs[i].Explains = true
			}
			for j := i + 1; j < len(cs); j++ {
				if !known(cs[j]) {
					continue
				}
				// The cash first, which rules out most pairs.
				if abs(rest.cash-cs[j].sign*cs[j].r.moved.cash) > tol.cash {
					continue
				}
				both := rest.clone()
				both.add(cs[j].r.moved, -cs[j].sign)
				if explains(both, cs[i].r, cs[j].r) {
					cs[i].Explains, cs[j].Explains = true, true
				}
			}
		}
	}
	out := make([]Candidate, len(cs))
	for i, c := range cs {
		out[i] = c.Candidate
	}
	return out
}
