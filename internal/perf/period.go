package perf

import (
	"github.com/dterei/schwab-mcp/internal/nytime"
	"github.com/dterei/schwab-mcp/internal/returns"
	"github.com/dterei/schwab-mcp/internal/valuation"
)

// An Ask is the period and the set as the caller gave them: each end ""
// when it is left to its default, and Narrowed when the caller chose the
// set's accounts, as -account does in schwabtx and accounts in the MCP
// server.
type Ask struct {
	From, To nytime.Date
	Narrowed bool
}

// The rules that choose an end of a period, as Period.FromIs and ToIs
// give them.
const (
	// Asked is an end as the caller gave it.
	Asked = "asked"
	// FirstValued is the first day of the series on which the total has a
	// value, and LastValued the last; of a period with one end asked, the
	// first such day before it, or the last such day after it.
	FirstValued = "first_valued"
	LastValued  = "last_valued"
	// FirstReached is the series' first day: the first day that a
	// snapshot's holdings reach, or its last day when no snapshot's
	// holdings reach a day before it.
	FirstReached = "first_reached"
	// LastEnded is the series' last day: the last day that has ended.
	LastEnded = "last_ended"
)

// A Period is (From, To]: its return runs from the value at the end of
// From, which holds that day's flows, to the value at the end of To.
type Period struct {
	From, To nytime.Date
	// Days are the days of (From, To], returns.Days(From, To): 0 when From
	// is To.
	Days int
	// FromIs and ToIs say which rule chose each end: Asked, FirstValued or
	// FirstReached of From, and Asked, LastValued or LastEnded of To.
	FromIs, ToIs string
	// FirstValued and LastValued are the first and the last day of the
	// series on which the total has a value, "" when it has none, as the
	// period's line names them.
	FirstValued, LastValued nytime.Date
	// Narrowed is the Ask's: a command that perf composes for the total,
	// or for the period, names -account with the refs of the set's
	// accounts only when it is set.
	Narrowed bool
}

// PeriodOf returns the period of s that ask asks for, s being the series
// that valuation.ComputeContext gives for Options{From: ask.From, To:
// ask.To}, so that s.From is ask.From when it is given and s.To is ask.To
// when it is given. An end that ask gives is never moved. Of an end that
// it leaves to its default:
//
//   - with neither end given, From is the first day of s on which the
//     total has a value and To the last, or, when the total has a value on
//     fewer than two days of s, From is s.From, the first day that a
//     snapshot's holdings reach, and To is s.To, the last day that has
//     ended;
//   - with From given, To is the last day of s after From on which the
//     total has a value, else s.To;
//   - with To given, From is the first day of s before To on which the
//     total has a value, else s.From.
//
// The total has a value on a day only when every account of the set has
// one, so that a period whose ends the total has a value on gives each
// account's row a value at both ends. An end left to its default never
// falls on the other end: a period has no days only when ask gives one
// day for both ends, or when s itself is one day.
func PeriodOf(s *valuation.Series, ask Ask) Period {
	p := Period{Narrowed: ask.Narrowed}
	valued := 0
	for _, d := range s.Total {
		if d.Cents == nil {
			continue
		}
		if valued == 0 {
			p.FirstValued = d.Day
		}
		p.LastValued = d.Day
		valued++
	}
	switch {
	case ask.From != "" && ask.To != "":
		p.From, p.FromIs, p.To, p.ToIs = ask.From, Asked, ask.To, Asked
	case ask.From != "":
		p.From, p.FromIs, p.To, p.ToIs = ask.From, Asked, s.To, LastEnded
		if p.LastValued > ask.From {
			p.To, p.ToIs = p.LastValued, LastValued
		}
	case ask.To != "":
		p.From, p.FromIs, p.To, p.ToIs = s.From, FirstReached, ask.To, Asked
		if p.FirstValued != "" && p.FirstValued < ask.To {
			p.From, p.FromIs = p.FirstValued, FirstValued
		}
	case valued >= 2:
		p.From, p.FromIs, p.To, p.ToIs = p.FirstValued, FirstValued, p.LastValued, LastValued
	default:
		p.From, p.FromIs, p.To, p.ToIs = s.From, FirstReached, s.To, LastEnded
	}
	// An end that is no day leaves Days 0, and Of refuses the period.
	p.Days, _ = returns.Days(p.From, p.To)
	return p
}
