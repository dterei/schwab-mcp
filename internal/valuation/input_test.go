package valuation

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/nyse"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// The engine's tests build their inputs as the store would read them, with
// these.

// nyAt returns the instant of the clock time hour:minute in New York on
// the date d.
func nyAt(t *testing.T, d nytime.Date, hour, minute int) time.Time {
	day, err := time.Parse(time.DateOnly, string(d))
	if err != nil {
		t.Helper()
		t.Fatal(err)
	}
	return time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, nytime.NewYork())
}

// A held is a position of a test's snapshot: an instrument, its quantity
// in millionths, short when negative, and its price.
type held struct {
	id     string
	micros int64
	price  float64
}

// snapshotOf returns a snapshot of account fetched at, as the store reads
// one: its market date and the session under way from the NYSE's
// calendar; its positions at their prices, each market value to the cent,
// as Schwab sends them; its cashBalance cash and its liquidation value
// cash and their market values; and Schwab's holding figures of them.
func snapshotOf(t *testing.T, ref string, account int64, at time.Time, cash int64, positions ...held) history.ValSnapshot {
	t.Helper()
	v := history.ValSnapshot{Ref: ref, AccountID: account, FetchedAt: at.UTC(), CashBalanceCents: new(cash)}
	if s, ok := nyse.During(at); ok {
		v.InSessionDate = s.Date
	}
	s, err := nyse.LastClosed(at)
	if err != nil {
		t.Fatal(err)
	}
	v.MarketDate = s.Date
	var long, short int64
	for _, p := range positions {
		mv := math.Round(float64(p.micros)/1e6*p.price*100) / 100
		cents := int64(math.Round(mv * 100))
		pos := history.ValPosition{Instrument: p.id, Symbol: p.id, AssetType: "EQUITY", MarketValue: new(mv)}
		if p.micros >= 0 {
			pos.LongMicros, pos.ShortMicros = new(p.micros), new(int64(0))
			long += cents
		} else {
			pos.LongMicros, pos.ShortMicros = new(int64(0)), new(-p.micros)
			short += cents
		}
		pos.PrevLongMicros, pos.PrevShortMicros = pos.LongMicros, pos.ShortMicros
		v.Positions = append(v.Positions, pos)
	}
	v.LiquidationCents = new(cash + long + short)
	v.Figures = map[string]*int64{
		"liquidationValue": v.LiquidationCents, "cashBalance": v.CashBalanceCents,
		"longMarketValue": new(long), "shortMarketValue": new(short), "mutualFundValue": new(int64(0)),
		"longOptionMarketValue": new(int64(0)), "shortOptionMarketValue": new(int64(0)), "bondValue": new(int64(0)),
		"moneyMarketFund": new(int64(0)), "savings": new(int64(0)),
	}
	return v
}

// vtiMove returns a move of micros of VTI.
func vtiMove(micros int64) history.ValMove {
	return history.ValMove{Instrument: "VTI", Micros: new(micros)}
}

// apiRow returns a counted API row of account 1, booked on day and posted
// at the instant at, of cents and moves; a zero at for a row without a
// time.
func apiRow(ref string, day nytime.Date, at time.Time, cents int64, moves ...history.ValMove) history.ValRow {
	return history.ValRow{
		AccountID: 1, Ref: ref, Source: "api", Kind: "TRADE", CountedWhy: "api", Status: "VALID", Day: day, Time: at,
		AmountCents: new(cents), Moves: moves,
	}
}

// fileRow returns a counted History row of account 1, booked on day, "as
// of" it when posted is later, of cents and moves.
func fileRow(ref string, day, posted nytime.Date, cents int64, moves ...history.ValMove) history.ValRow {
	return history.ValRow{
		AccountID: 1, Ref: ref, Source: "file", Kind: "Buy", CountedWhy: "file", Day: day, PostedDay: posted,
		AmountCents: new(cents), Moves: moves,
	}
}

// inputOf returns an input of the accounts that its rows, uncounted rows
// and snapshots name, in order of id, each a MARGIN account masked as
// ...001 for the id 1 and labelled as the store labels it, with its rows in
// the ledger's order and its snapshots by account and fetch, as the store
// reads them.
func inputOf(rows, uncounted []history.ValRow, snapshots ...history.ValSnapshot) *history.ValuationInput {
	in := &history.ValuationInput{Rows: slices.Clone(rows), Uncounted: slices.Clone(uncounted), Snapshots: slices.Clone(snapshots)}
	var ids []int64
	for _, x := range slices.Concat(rows, uncounted) {
		ids = append(ids, x.AccountID)
	}
	for _, v := range snapshots {
		ids = append(ids, v.AccountID)
	}
	slices.Sort(ids)
	for _, id := range slices.Compact(ids) {
		masked := fmt.Sprintf("...%03d", id)
		in.Accounts = append(in.Accounts, history.ValAccount{ID: id, Masked: masked, Label: "Schwab " + masked, Type: "MARGIN"})
	}
	ledger := func(a, b history.ValRow) int {
		if c := strings.Compare(string(a.Day), string(b.Day)); c != 0 {
			return c
		}
		if c := a.Time.Compare(b.Time); c != 0 {
			return c
		}
		return cmp.Or(cmp.Compare(a.AccountID, b.AccountID), strings.Compare(a.Ref, b.Ref))
	}
	slices.SortStableFunc(in.Rows, ledger)
	slices.SortStableFunc(in.Uncounted, ledger)
	slices.SortStableFunc(in.Snapshots, func(a, b history.ValSnapshot) int {
		return cmp.Or(cmp.Compare(a.AccountID, b.AccountID), a.FetchedAt.Compare(b.FetchedAt))
	})
	return in
}

// covering adds to in's coverage runs of account 1, of the source, as the
// coverages view gives them, and returns in.
func covering(in *history.ValuationInput, source string, runs ...dayRun) *history.ValuationInput {
	return coveringOf(in, 1, source, runs...)
}

// coveringOf adds to in's coverage runs of the account of the id, of the
// source, as the coverages view gives them, and returns in.
func coveringOf(in *history.ValuationInput, account int64, source string, runs ...dayRun) *history.ValuationInput {
	for _, r := range runs {
		in.Coverage = append(in.Coverage, history.ExportCoverage{
			AccountID: account, Account: fmt.Sprintf("...%03d", account), Source: source, From: r.From, To: r.To,
		})
	}
	return in
}

// ofAccount2 returns x, a row, as a row of account 2, the second account
// of a set of two.
func ofAccount2(x history.ValRow) history.ValRow {
	x.AccountID = 2
	return x
}

// accounts returns the engine's accounts of in, by id, failing the test if
// it cannot read them.
func accounts(t *testing.T, in *history.ValuationInput) map[int64]*account {
	t.Helper()
	list, err := accountsOf(in)
	if err != nil {
		t.Fatal(err)
	}
	out := map[int64]*account{}
	for _, a := range list {
		out[a.ID] = a
	}
	return out
}

// anchorOf returns a's anchor of the snapshot ref.
func anchorOf(t *testing.T, a *account, ref string) *anchor {
	for _, x := range a.anchors {
		if x.Snapshot == ref {
			return x
		}
	}
	if a.start != nil && a.start.Snapshot == ref {
		return a.start
	}
	t.Helper()
	t.Fatalf("account %d has no anchor %s", a.ID, ref)
	return nil
}

// codes returns the codes of reasons.
func codes(reasons []Reason) []string {
	out := make([]string, len(reasons))
	for i, r := range reasons {
		out[i] = r.Code
	}
	return out
}

// holdingsOf returns cash cents and the instruments and quantities of
// pairs, id then micros, as holdings.
func holdingsOf(cash int64, pairs ...any) holdings {
	h := holdings{cash: cash}
	for i := 0; i < len(pairs); i += 2 {
		h.addMicros(pairs[i].(string), pairs[i+1].(int64))
	}
	return h
}
