package valuation

import (
	"fmt"
	"maps"
	"slices"
)

// historyTolerance is how far, in millionths, a History row's quantity may
// be from the quantity it moved: History writes four places, so half the
// last of them.
const historyTolerance = 50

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

// widen adds to t 50 millionths of each instrument that r moves by a known
// quantity, 0.0000 among them, when r is a History row.
func (t *tolerance) widen(r *row) {
	if r.Source != "file" {
		return
	}
	if t.micros == nil {
		t.micros = map[string]int64{}
	}
	for _, id := range r.exact {
		t.micros[id] += historyTolerance
	}
}

// widened returns t widened by r, as widen widens it, and leaves t as it
// is.
func (t tolerance) widened(r *row) tolerance {
	out := tolerance{cash: t.cash, micros: maps.Clone(t.micros)}
	out.widen(r)
	return out
}

// toleranceOf returns the tolerance of the stretch from x to y, whose
// counted rows posted between the anchors are posted (postedIn, D17): a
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

// stretchesOf returns the stretches between a's consecutive admitted
// anchors, those of its chain, in order (D17). Two anchors of one instant
// hold the same (A5), so no stretch lies between them.
func (a *account) stretchesOf() []Stretch {
	var out []Stretch
	for k := 1; k < len(a.chain); k++ {
		out = append(out, a.stretch(a.chain[k-1], a.chain[k]))
	}
	return out
}

// stretch returns the stretch from x to y, consecutive admitted anchors of
// a.
//
// What the rows do not explain, Δ, is y's opening holdings less x's: what
// y held, less what x held, less what the counted rows posted between
// them moved (postedIn): those posted after x's fetch and at or before
// y's, or, from a zero anchor, those booked from the start that y holds,
// whenever they were posted (row.postedBefore). On every day between them
// a rebuild back from y and one forward from x differ by Δ, so one
// comparison settles the stretch. It is crossable when a carrier covers
// every day from x's market date to the last day whose rows y may hold,
// the day of a fetch from 04:00 before a session opened among them, no
// counted row of unknown amount or quantity was posted between them, and
// a has no counted row of unknown day, which may have been posted between
// any two of its anchors; it agrees when Δ is known and within the
// tolerance. When it does not agree, the rows that may explain Δ are its
// candidates.
func (a *account) stretch(x, y *anchor) Stretch {
	delta := y.open.clone()
	delta.add(x.open, -1)
	s := Stretch{AccountID: a.ID, From: x.Snapshot, To: y.Snapshot, CashCents: delta.cash}
	if len(delta.micros) > 0 {
		s.Micros = maps.Clone(delta.micros)
	}
	var unknown []*row
	for _, r := range a.unknown {
		if r.undated || r.between(x, y) != 0 {
			unknown = append(unknown, r)
		}
	}
	posted := a.postedIn(x, y)
	tol := toleranceOf(x, y, posted)
	s.Crossable = len(unknown) == 0 && a.carriers.covered.every(x.MarketDate, y.through)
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
	"unknown_row":        "schwabtx edit %s -count no, if it moved nothing; else none yet: open question U10, whether the series rounds an amount or a quantity that the store could not read",
}

// candidates returns the rows that may explain Δ, delta, of the stretch
// from x to y, whose counted rows posted between the anchors are posted
// (postedIn), whose counted rows that keep it from being crossed, those of
// unknown amount or quantity posted between the anchors and those of
// unknown day of its account, are unknown, and whose tolerance is tol; each
// with Explains when Δ, with what it moved taken out or put back as below,
// alone or with another candidate's, is within the tolerance and 50
// millionths for each History row among them.
//
// They are the rows of unknown amount or quantity posted between the
// anchors, and the account's rows of unknown day, which keep the stretch
// from being crossed; the uncounted rows posted between the anchors, or
// whose posting window holds either fetch, which may count; the counted
// rows posted between them that a flag, or PENDING, questions, which may
// not; and the rows that either anchor places by assumption, which may be
// posted on its other side. A row is listed once, by the first of these
// that it is.
//
// Each is taken otherwise than the stretch takes it, one way only. An
// uncounted row is taken as counted and posted between the anchors, which
// takes what it moved out of Δ, as does posting between them a row that an
// anchor places outside them by assumption; a doubtful row is taken as not
// counted, which puts it back into Δ, as does posting outside them a row
// placed between them. A row that x holds and y does not, as a snapshot
// fetched before a zero anchor holds a row booked from the start, moves Δ
// the other way when taken otherwise. Its Settle need not make it so.
// Counted, an uncounted row that the rule places outside the fetches is
// placed outside them still, which leaves Δ as it is, so its Settle says
// where the rule places it; and a row flagged reversal_signs,
// unpaired_reversal or unpaired_sweep is reviewed or paired, which may
// leave it counted.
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
	for _, r := range unknown {
		add(r, "unknown_row", 1, "")
	}
	for _, r := range a.uncounted {
		byX, atX := r.postedBefore(x)
		_, atY := r.postedBefore(y)
		switch side := r.between(x, y); {
		case side != 0:
			add(r, r.CountedWhy, side, "")
		case byX && atX:
			add(r, r.CountedWhy, 1, fmt.Sprintf("; counted, the posting rule places it before %s, outside this stretch, "+
				"but the store does not know when it was posted", x.Snapshot))
		case atY:
			add(r, r.CountedWhy, 1, fmt.Sprintf("; counted, the posting rule places it after %s, outside this stretch, "+
				"but the store does not know when it was posted", y.Snapshot))
		}
	}
	for _, r := range posted {
		side := r.between(x, y)
		for _, f := range doubts {
			if slices.Contains(r.Flags, f) {
				add(r, f, -side, "")
			}
		}
		if r.Status == "PENDING" {
			add(r, "pending", -side, "")
		}
	}
	for _, r := range slices.Concat(x.assumed, y.assumed) {
		if r.between(x, y) > 0 {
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
		// known reports whether c moved what the store read exactly, and
		// something: cash, shares, or, as a History row, 0.0000 shares,
		// which may be up to 50 millionths.
		known := func(c candidate) bool {
			return !c.r.unknown() && (c.r.moved.cash != 0 || len(c.r.moved.micros) > 0 || c.r.Source == "file" && len(c.r.exact) > 0)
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
