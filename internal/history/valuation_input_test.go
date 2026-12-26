package history

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/mask"
	"github.com/dterei/schwab-mcp/internal/nytime"
	"github.com/dterei/schwab-mcp/internal/schwab"
)

// valuationInput returns s's input of q, failing the test if it cannot be
// read.
func valuationInput(t *testing.T, s *Store, q ValuationQuery) *ValuationInput {
	t.Helper()
	in, err := s.ValuationInput(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	return in
}

// The conditions, on the entries view as e, of the rows that a
// ValuationInput holds, as its doc says them: the counted rows; the
// uncounted rows that move cash or shares, a file row of 0.0000 shares
// among them, but for a file row linked to an API row that counts in its
// place; and the file rows whose inexact flag names their quantity.
const (
	valOffGrid = `e.source = 'file' AND e.quantity_micros IS NULL AND EXISTS (SELECT 1 FROM flags f
		WHERE f.account_id = e.account_id AND f.subject_ref = e.ref AND f.code = 'inexact' AND instr(f.detail, 'Quantity ') > 0)`
	valCounted   = `e.counted = 1`
	valUncounted = `e.counted = 0 AND (e.counted_why <> 'linked' OR instr(',' || e.flags || ',', ',linked_api_uncounted,') > 0)
		AND (e.amount_cents IS NOT 0 OR (` + valOffGrid + `) OR EXISTS (SELECT 1 FROM legs l
			WHERE l.account_id = e.account_id AND l.ref = e.ref AND l.asset_type IS NOT 'CURRENCY'
			  AND (l.quantity_micros IS NOT 0 OR l.source = 'file')))`
)

// joinedRows returns each row of query on s, its columns as storeRows
// writes them, joined by |.
func joinedRows(t *testing.T, s *Store, query string) []string {
	t.Helper()
	var out []string
	for _, row := range storeRows(t, s, query) {
		out = append(out, strings.Join(row, "|"))
	}
	return out
}

// cellsOf writes values as storeRows writes a row's columns, joined by |:
// NULL for a nil pointer, a NaN and the zero time; numbers as briefly as
// they read back; a time as the store writes an instant; a bool as 1 or 0.
func cellsOf(values ...any) string {
	parts := make([]string, len(values))
	for i, v := range values {
		switch v := v.(type) {
		case *int64:
			parts[i] = "NULL"
			if v != nil {
				parts[i] = strconv.FormatInt(*v, 10)
			}
		case *float64:
			parts[i] = "NULL"
			if v != nil {
				parts[i] = strconv.FormatFloat(*v, 'f', -1, 64)
			}
		case float64:
			parts[i] = "NULL"
			if !math.IsNaN(v) {
				parts[i] = strconv.FormatFloat(v, 'f', -1, 64)
			}
		case time.Time:
			parts[i] = "NULL"
			if !v.IsZero() {
				parts[i] = instant(v)
			}
		case bool:
			parts[i] = "0"
			if v {
				parts[i] = "1"
			}
		default:
			parts[i] = fmt.Sprint(v)
		}
	}
	return strings.Join(parts, "|")
}

// valLines returns what in holds, each part as lines that valSQL gives of
// the store's tables and views.
func valLines(in *ValuationInput) map[string][]string {
	out := map[string][]string{}
	add := func(part string, values ...any) { out[part] = append(out[part], cellsOf(values...)) }
	for part, rows := range map[string][]ValRow{"rows": in.Rows, "uncounted": in.Uncounted} {
		for _, x := range rows {
			add(part, x.AccountID, x.Ref, x.Source, x.Kind, x.Description, x.Category, x.Rule, x.Status, x.CountedWhy, x.Day,
				x.PostedDay, x.QuantityAsOf, x.Time, x.AmountCents, x.PairKind, x.PairRef, x.PairAccountID, strings.Join(x.Flags, ","))
			for _, m := range x.Moves {
				add(part+" moves", x.AccountID, x.Ref, m.Micros, m.Price, m.PositionEffect)
			}
		}
		slices.Sort(out[part+" moves"])
	}
	for _, v := range in.Snapshots {
		add("snapshots", v.Ref, v.AccountID, v.FetchedAt, v.MarketDate, v.InSessionDate, v.LiquidationCents, v.InitialCents,
			v.CashBalanceCents, strings.Join(v.Flags, ","), len(v.Positions))
		for _, p := range v.Positions {
			add("positions", v.Ref, p.AssetType, p.Symbol, p.LongMicros, p.ShortMicros, p.PrevLongMicros, p.PrevShortMicros,
				p.MarketValue, p.Problems)
		}
		for set, figures := range map[string]map[string]*int64{"current": v.Figures, "initial": v.InitialFigures} {
			for name, cents := range figures {
				add("figures", v.Ref, set, name, cents)
			}
		}
	}
	slices.Sort(out["figures"])
	for _, c := range in.Coverage {
		add("coverage", c.AccountID, c.Account, c.Source, c.From, c.To)
	}
	for _, symbol := range slices.Sorted(maps.Keys(in.Prices)) {
		v := in.Prices[symbol]
		for _, r := range v.Reads {
			add("reads", r.Ref, symbol, r.First, r.Last, r.SentAt, r.AnsweredAt, r.Outcome, r.HTTPStatus, r.AnsweredSymbol, r.Empty, r.Candles)
		}
		for _, b := range v.Bars {
			add("bars", symbol, b.Day, b.Open, b.High, b.Low, b.Close, b.Volume, b.Stamp, v.Basis.Ref)
		}
		for _, b := range v.Revisions {
			add("revisions", symbol, b.Day, b.Open, b.High, b.Low, b.Close, b.Volume, b.Stamp, b.Read, b.AnsweredAt)
		}
	}
	for _, v := range in.Instruments {
		for _, k := range v.Keys {
			add("keys", k)
		}
	}
	slices.Sort(out["keys"])
	return out
}

// valSQL returns, as valLines writes them, the parts of a ValuationInput of
// every account as the store's tables and views hold them, with the prices
// of symbols.
func valSQL(t *testing.T, s *Store, symbols []string) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for part, cond := range map[string]string{"rows": valCounted, "uncounted": valUncounted} {
		out[part] = joinedRows(t, s, `SELECT e.account_id, e.ref, e.source, coalesce(e.kind, ''), coalesce(e.description, ''),
			e.category, e.category_rule,
			coalesce((SELECT x.status FROM transactions x WHERE x.account_id = e.account_id AND x.ref = e.ref), ''), e.counted_why,
			coalesce(e.day, ''), coalesce(e.posted_date, ''), coalesce(e.quantity_as_of, ''), e.time, e.amount_cents,
			coalesce(e.pair_kind, ''), coalesce(e.pair_ref, ''), coalesce(e.pair_account_id, 0), coalesce(e.flags, '')
			FROM entries e WHERE `+cond+` ORDER BY e.day, e.time, e.account_id, e.ref`)
		out[part+" moves"] = joinedRows(t, s, `SELECT l.account_id, l.ref, l.quantity_micros, l.price, coalesce(l.position_effect, '')
			FROM legs l JOIN entries e ON e.account_id = l.account_id AND e.ref = l.ref
			WHERE `+cond+` AND l.asset_type IS NOT 'CURRENCY' AND (l.quantity_micros IS NOT 0 OR l.source = 'file')
			UNION ALL
			SELECT e.account_id, e.ref, NULL, e.price, '' FROM entries e WHERE `+cond+` AND `+valOffGrid)
		slices.Sort(out[part+" moves"])
	}
	out["snapshots"] = joinedRows(t, s, `SELECT s.ref, s.account_id, s.fetched_at, coalesce(s.market_date, ''),
		coalesce(s.in_session_date, ''), s.current_liquidation_cents, s.initial_liquidation_cents, s.cash_cents,
		coalesce(s.flags, ''), s.positions FROM snapshots s ORDER BY s.account_id, s.fetched_at, s.snapshot_id`)
	out["positions"] = joinedRows(t, s, `SELECT s.ref, coalesce(p.asset_type, ''), coalesce(p.symbol, ''), p.long_micros,
		p.short_micros, p.prev_long_micros, p.prev_short_micros, p.market_value, json_array_length(p.problems) > 0
		FROM snapshot_position p JOIN snapshots s ON s.snapshot_id = p.snapshot_id
		ORDER BY s.account_id, s.fetched_at, s.snapshot_id, p.position`)
	out["figures"] = joinedRows(t, s, `SELECT 'S' || snapshot_id, balance_set, figure, value_cents FROM balances
		WHERE balance_set IN ('current', 'initial')`)
	slices.Sort(out["figures"])
	out["coverage"] = joinedRows(t, s, `SELECT account_id, account, source, from_date, to_date FROM coverages
		ORDER BY account_id, source, from_date`)
	maps.Copy(out, valPricesSQL(t, s, symbols))
	out["keys"] = joinedRows(t, s, `SELECT l.security_key FROM legs l JOIN entries e ON e.account_id = l.account_id AND e.ref = l.ref
		WHERE (`+valCounted+` OR `+valUncounted+`) AND l.asset_type IS NOT 'CURRENCY' AND l.quantity_micros IS NOT 0
		  AND l.security_key IS NOT NULL
		UNION SELECT e.security_key FROM entries e WHERE (`+valCounted+` OR `+valUncounted+`) AND e.security_key IS NOT NULL
		UNION SELECT security_key FROM positions WHERE security_key IS NOT NULL
		ORDER BY 1`)
	return out
}

// valPricesSQL returns, as valLines writes them, the reads, candles and
// revisions of symbols as the store's views hold them.
func valPricesSQL(t *testing.T, s *Store, symbols []string) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	listed := "'" + strings.Join(symbols, "', '") + "'"
	out["reads"] = joinedRows(t, s, `SELECT ref, symbol, first_day, last_day, sent_at, answered_at, outcome, coalesce(http_status, 0),
		coalesce(answered_symbol, ''), coalesce(empty, 0), candles FROM price_reads WHERE symbol IN (`+listed+`)
		ORDER BY symbol, answered_at, CAST(substr(ref, 2) AS INTEGER)`)
	out["bars"] = joinedRows(t, s, `SELECT symbol, day, open, high, low, close, volume, stamp_ms, basis_read FROM prices
		WHERE symbol IN (`+listed+`) ORDER BY symbol, day`)
	out["revisions"] = joinedRows(t, s, `SELECT v.symbol, v.day, v.open, v.high, v.low, v.close, v.volume, v.stamp_ms,
		'P' || v.read_id, r.answered_at FROM price_bar v JOIN price_read r ON r.price_read_id = v.read_id
		WHERE v.symbol IN (`+listed+`) AND (SELECT count(*) FROM price_bar o WHERE o.symbol = v.symbol AND o.day = v.day) > 1
		ORDER BY v.symbol, v.day, v.read_id`)
	return out
}

// sameInstruments checks that part, the input of some of whole's accounts,
// holds the instruments that its rows and positions name, each as whole
// holds it, and the prices of its tickers as whole holds them.
func sameInstruments(t *testing.T, what string, part, whole *ValuationInput) {
	t.Helper()
	if got, want := slices.Sorted(maps.Keys(part.Instruments)), slices.Sorted(maps.Keys(namedIDs(part))); !slices.Equal(got, want) {
		t.Errorf("%s holds the instruments %q, want those that its rows and positions name, %q", what, got, want)
	}
	for id, v := range part.Instruments {
		if !reflect.DeepEqual(v, whole.Instruments[id]) {
			t.Errorf("%s holds %s as\n%+v\nnot as the whole input holds it\n%+v", what, id, v, whole.Instruments[id])
		}
	}
	for symbol, v := range part.Prices {
		if !reflect.DeepEqual(v, whole.Prices[symbol]) {
			t.Errorf("%s holds the prices of %s as\n%+v\nnot as the whole input holds them\n%+v", what, symbol, v, whole.Prices[symbol])
		}
	}
}

// A ValuationInput holds what the store's tables and views hold, of one
// read. On a copy of readerStore with ...398's History of July 2026, whose
// buy no API row is and waits for you, and of September, whose buy's
// quantity is off the grid, whose Cash In Lieu of NEWCO moves no shares,
// and whose reinvestment of VTI is written 0.0000, and with reads of XYZ's
// and AAPL's prices (XYZ's twice alike, then split 2-for-1 before its
// fourth day with its fifth left out, then refused, then one answered
// between the first two with two closes revised): its counted rows, and
// its uncounted rows that move cash or shares, are the entries view's,
// with their legs of a security, never cash, the buy off the grid moving
// VTI of a quantity nil (R9) and the reinvestment VTI of a quantity 0,
// which History's four places may have written for less than 50
// millionths; the Cash In Lieu names NEWCO, its own security, which no
// move names; its snapshots, their positions with the previous session's
// quantities and their current and initial balances, and its coverage are
// the views' and tables'; each ticker's reads, candles and revisions are
// the price_reads view's, the prices view's and price_bar's, and its
// adjustments are what CompareCloses gives of what each answered read
// served and the next by when Schwab answered, the split that
// RecordPriceHistory found among them; a ticker read of none is empty;
// and every key that a row, a leg or a position names is that of one
// instrument, as AAPL's trades' i:1973757747 and its position's
// c:037833100, two securities here, are AAPL's. The input of ...135 and ...398 is the whole input's rows,
// snapshots and coverage of those two accounts, and holds the instruments
// that they name, and their prices, as the whole input holds them, and
// each account's start and end as your latest decisions of them say, none
// when withdrawn (auto). A benchmark is read whatever accounts hold it:
// SPY, which no row or position names, with the reads, candles and
// revisions that the store holds of it and no asset type, while the
// input's prices still hold its tickers' alone; XYZ, which the input of
// ...135 and ...398 names, with that input's prices of it and the asset
// types of its securities; and VTI, which the input of ...783 does not
// name, with the asset types of its securities and of their positions in
// any account, a position's that its security lacks among them. A Reader
// reads what the Store reads, and the input's flows are what Store.Flows
// gives of the same accounts. A benchmark that is no ticker is refused
// before the read begins, its symbol masked.
func TestValuationInput(t *testing.T) {
	t.Parallel()
	s := openStoreAt(t, readerCopy(t))
	importFiles(t, s, ImportOptions{Account: options, Completeness: "complete"},
		exportName("20260801-090000", "json"), historyJSON("07/01/2026", "07/31/2026", nil,
			csvRow{"07/20/2026", "Buy", "SPYG", "SPDR PORTFOLIO S&P 500 GROWTH ETF", "2", "$80.00", "", "-$160.00"}),
		exportName("20261001-090000", "json"), historyJSON("09/01/2026", "09/30/2026", nil,
			csvRow{"09/15/2026", "Buy", "VTI", "VANGUARD TOTAL STOCK MARKET ETF", "1.2345678", "$300.00", "", "-$370.37"},
			csvRow{"09/16/2026", "Cash In Lieu", "NEWCO", "NEWCO INC", "", "", "", "$3.12"},
			csvRow{"09/17/2026", "Reinvest Shares", "VTI", "VANGUARD TOTAL STOCK MARKET ETF", "0.0000", "$300.00", "", "-$0.01"}))
	ny := nytime.NewYork()
	at := func(day, hour int) time.Time { return time.Date(2026, time.November, day, hour, 0, 0, 0, ny) }
	days := []nytime.Date{"2026-11-02", "2026-11-03", "2026-11-04", "2026-11-05", "2026-11-06"}
	week := func(closes ...float64) []candle {
		cs := make([]candle, len(closes))
		for i, c := range closes {
			cs[i] = candle{day: days[i], close: c, volume: int64(100 + i)}
		}
		return cs
	}
	read := func(symbol string, answered time.Time, cs []candle) PricesRecorded {
		return recordPrices(t, s, priceRead(t, symbol, days[0], days[4], answered, candlesJSON(symbol, cs...)))
	}
	read("XYZ", at(9, 12), week(10, 11, 12, 13, 14))
	before := read("XYZ", at(10, 12), week(10, 11, 12, 13, 14))
	split := read("XYZ", at(11, 12), week(5, 5.5, 6, 13))
	refused := priceRead(t, "XYZ", days[0], days[4], at(12, 12), candlesJSON("XYZ"))
	refused.Answer, refused.Err = nil, &schwab.Error{Status: 400}
	recordPrices(t, s, refused)
	late := read("XYZ", at(9, 18), week(10.5, 11.5, 12, 13, 14))
	read("AAPL", at(9, 13), week(230, 231, 232, 233, 234))
	spy := read("SPY", at(9, 14), week(600, 601, 602, 603, 604))
	if len(split.Adjustments) != 1 || split.Adjustments[0].Kind != "split" || split.Absent != 1 {
		t.Fatalf("the split read of XYZ: %+v", split)
	}

	subject := func(masked string) string {
		return fmt.Sprintf("acct:%d:", storeInt(t, s, "SELECT account_id FROM account WHERE masked = ?", masked))
	}
	a135, a398 := subject("...135"), subject("...398")
	if _, err := s.DecideAll(t.Context(), []Decision{
		{Kind: "account", Subject: a135 + "start", Value: "2026-10-01"},
		{Kind: "account", Subject: a135 + "end", Value: "2026-11-30"},
		{Kind: "account", Subject: a135 + "end", Value: "auto"},
		{Kind: "account", Subject: a398 + "end", Value: "2026-11-30"},
	}); err != nil {
		t.Fatal(err)
	}

	// A report asks for no day before an account's start or after its end.
	income, err := s.Income(t.Context(), ReportQuery{From: "2026-09-01", To: "2026-12-31"})
	if err != nil {
		t.Fatal(err)
	}
	var missing []string
	for _, w := range income.Warnings {
		missing = append(missing, fmt.Sprintf("%d %s %s", w.AccountID, w.From, w.To))
	}
	if want := []string{
		"1 2026-10-01 2026-12-31", "2 2026-09-01 2026-09-15", "2 2026-10-01 2026-11-30", "3 2026-09-01 2026-12-31",
	}; !slices.Equal(missing, want) {
		t.Errorf("days missing: %q, want %q", missing, want)
	}

	whole := ValuationQuery{Benchmark: "SPY"}
	in := valuationInput(t, s, whole)
	got, want := valLines(in), valSQL(t, s, slices.Sorted(maps.Keys(in.Prices)))
	for _, part := range slices.Sorted(maps.Keys(want)) {
		if len(want[part]) == 0 && part != "uncounted moves" {
			t.Errorf("the store holds no %s: the test checks nothing of them", part)
		}
		inOrder(t, part, got[part], want[part])
	}
	for _, v := range in.Instruments {
		if v.Conflict != "" {
			t.Errorf("%s: %s", v.ID, v.Conflict)
		}
	}
	var tickers []string
	for id, v := range in.Instruments {
		if v.Kind == "stock" {
			tickers = append(tickers, id)
		}
	}
	if slices.Sort(tickers); !slices.Equal(tickers, slices.Sorted(maps.Keys(in.Prices))) {
		t.Errorf("the input holds the prices of %q, want those of its stocks %q", slices.Sorted(maps.Keys(in.Prices)), tickers)
	}
	xyz := in.Prices["XYZ"]
	var answered []string
	var adjustments []ValPriceAdjustment
	if err := s.withRead(t.Context(), func(r *rtx) error {
		answered, adjustments = nil, nil
		var older []PriceBar
		for _, x := range xyz.Reads {
			if x.Outcome != "answered" || x.Candles == 0 {
				continue
			}
			id, err := strconv.ParseInt(x.Ref[1:], 10, 64)
			if err != nil {
				return err
			}
			newer, err := servedBars(reader(r), "XYZ", x.First, x.Last, id)
			if err != nil {
				return err
			}
			if len(answered) > 0 {
				for _, a := range CompareCloses(older, newer) {
					adjustments = append(adjustments, ValPriceAdjustment{Older: answered[len(answered)-1], Newer: x.Ref, PriceAdjustment: a})
				}
			}
			answered, older = append(answered, x.Ref), newer
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"P1", late.Ref, before.Ref, split.Ref}; !slices.Equal(answered, want) {
		t.Errorf("XYZ's answered reads are %q, want %q", answered, want)
	}
	if xyz.Basis.Ref != split.Ref || !reflect.DeepEqual(xyz.Adjustments, adjustments) || len(adjustments) != 3 ||
		adjustments[2] != (ValPriceAdjustment{Older: before.Ref, Newer: split.Ref, PriceAdjustment: split.Adjustments[0]}) {
		t.Errorf("XYZ's basis is %s, want %s; its adjustments\n%+v\nwant\n%+v", xyz.Basis.Ref, split.Ref, xyz.Adjustments, adjustments)
	}
	if v := in.Prices["VTI"]; v == nil || v.Basis.Ref != "" || len(v.Reads)+len(v.Bars)+len(v.Revisions)+len(v.Adjustments) > 0 {
		t.Errorf("VTI, which the store has read none of: %+v", v)
	}
	if b := in.Benchmark; b == nil || b.Symbol != "SPY" || b.Prices == nil || b.Prices.Basis.Ref != spy.Ref || b.AssetTypes != nil {
		t.Errorf("the benchmark SPY, which no row or position names: %+v", b)
	} else {
		got, want := valLines(&ValuationInput{Prices: map[string]*ValPrices{"SPY": b.Prices}}), valPricesSQL(t, s, []string{"SPY"})
		for _, part := range []string{"reads", "bars", "revisions"} {
			inOrder(t, "the benchmark SPY's "+part, got[part], want[part])
		}
		if len(want["bars"]) != 5 {
			t.Errorf("the store holds %d candles of SPY, want its week's 5", len(want["bars"]))
		}
	}
	var offGrid []ValMove
	for _, x := range in.Rows {
		if x.Kind == "Buy" && x.Day == "2026-09-15" {
			offGrid = x.Moves
		}
	}
	if len(offGrid) != 1 || offGrid[0].Instrument != "VTI" || offGrid[0].Micros != nil {
		t.Errorf("the buy of VTI off the grid moves %+v, want VTI of a quantity nil", offGrid)
	}
	var written0 []ValMove
	for _, x := range in.Rows {
		if x.Kind == "Reinvest Shares" && x.Day == "2026-09-17" {
			written0 = x.Moves
		}
	}
	if len(written0) != 1 || written0[0].Instrument != "VTI" || written0[0].Micros == nil || *written0[0].Micros != 0 {
		t.Errorf("the reinvestment of VTI written 0.0000 moves %+v, want VTI of a quantity 0", written0)
	}
	var inLieu []ValRow
	for _, x := range in.Rows {
		if x.Kind == "Cash In Lieu" {
			inLieu = append(inLieu, x)
		}
	}
	if len(inLieu) != 1 || inLieu[0].Instrument != "NEWCO" || len(inLieu[0].Moves) != 0 {
		t.Errorf("the Cash In Lieu rows are %+v, want one of NEWCO that moves no shares", inLieu)
	}
	if v, ok := in.Instruments["NEWCO"]; !ok || !slices.Equal(v.Keys, []string{"s:FILE:NEWCO@2026-10-01"}) || in.Prices["NEWCO"] == nil {
		t.Errorf("NEWCO, which only the Cash In Lieu names: %+v, its prices %v", v, in.Prices["NEWCO"])
	}
	if v := in.Instruments["AAPL"]; !slices.Equal(v.Keys, []string{"i:1973757747", "c:037833100"}) {
		t.Errorf("AAPL's keys are %q, want its trades' and its position's", v.Keys)
	}
	sameInstruments(t, "the whole input", in, in)

	two := ValuationQuery{Accounts: []string{"...135", "...398"}, Benchmark: "XYZ"}
	part := valuationInput(t, s, two)
	set := map[int64]bool{}
	for _, a := range part.Accounts {
		set[a.ID] = true
	}
	if len(set) != 2 || part.Accounts[0].Masked != "...135" || part.Accounts[1].Masked != "...398" {
		t.Fatalf("the input of ...135 and ...398 holds the accounts %+v", part.Accounts)
	}
	if a, b := part.Accounts[0], part.Accounts[1]; a.Start != "2026-10-01" || a.End != "" || b.Start != "" || b.End != "2026-11-30" {
		t.Errorf("the accounts start and end on %q %q and %q %q, want 2026-10-01, none, the end withdrawn, and none, 2026-11-30",
			a.Start, a.End, b.Start, b.End)
	}
	for what, eq := range map[string][2]any{
		"rows":      {part.Rows, slices.DeleteFunc(slices.Clone(in.Rows), func(x ValRow) bool { return !set[x.AccountID] })},
		"uncounted": {part.Uncounted, slices.DeleteFunc(slices.Clone(in.Uncounted), func(x ValRow) bool { return !set[x.AccountID] })},
		"snapshots": {part.Snapshots, slices.DeleteFunc(slices.Clone(in.Snapshots), func(v ValSnapshot) bool { return !set[v.AccountID] })},
		"coverage":  {part.Coverage, slices.DeleteFunc(slices.Clone(in.Coverage), func(c ExportCoverage) bool { return !set[c.AccountID] })},
	} {
		if n := reflect.ValueOf(eq[0]).Len(); n == 0 || !reflect.DeepEqual(eq[0], eq[1]) {
			t.Errorf("the input of ...135 and ...398 holds %d %s, not the whole input's of those accounts", n, what)
		}
	}
	if len(part.Rows) == len(in.Rows) || len(part.Coverage) == len(in.Coverage) {
		t.Errorf("the input of ...135 and ...398 holds every one of the store's %d rows or %d runs of coverage, ...783's too",
			len(in.Rows), len(in.Coverage))
	}
	sameInstruments(t, "the input of ...135 and ...398", part, in)
	types := storeStrings(t, s, `SELECT DISTINCT asset_type FROM securities WHERE asset_type IS NOT NULL
		AND security_key IN (SELECT security_key FROM security_names WHERE kind = 'symbol' AND value = 'XYZ') ORDER BY 1`)
	if b := part.Benchmark; b == nil || b.Symbol != "XYZ" || b.Prices == nil || b.Prices != part.Prices["XYZ"] || len(types) == 0 ||
		!slices.Equal(b.AssetTypes, types) {
		t.Errorf("the benchmark XYZ, which ...135 and ...398 name: %+v, want the input's prices of it and the asset types %q", b, types)
	}

	// The store has not changed since the Store read in and part.
	r := openReader(t, s.Path())
	for _, c := range []struct {
		q    ValuationQuery
		want *ValuationInput
	}{{whole, in}, {two, part}} {
		q, want := c.q, c.want
		got, err := r.ValuationInput(t.Context(), q)
		if err != nil {
			t.Fatal(err)
		}
		if got.ReadAt.IsZero() || !want.ReadAt.Equal(testNow) {
			t.Errorf("%v: read at %v by the Reader and %v by the Store", q.Accounts, got.ReadAt, want.ReadAt)
		}
		got.ReadAt = want.ReadAt
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%v: the Reader's input differs from the Store's", q.Accounts)
		}
		if flows := flowsOfStore(t, s, FlowQuery{Accounts: q.Accounts}); !reflect.DeepEqual(want.Flows, flows) {
			t.Errorf("%v: the input's flows are\n%+v\nnot Store.Flows'\n%+v", q.Accounts, want.Flows, flows)
		}
	}

	// VTI's asset types are its security's and its positions', of any
	// account, though ...783 names none of it: a position of ...135 made a
	// MUTUAL_FUND, which its security is not.
	if err := s.withWrite(t.Context(), "typing a position of VTI", func(w *wtx) error {
		_, err := w.exec("UPDATE snapshot_position SET asset_type = 'MUTUAL_FUND' WHERE symbol = 'VTI'")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	other := valuationInput(t, s, ValuationQuery{Accounts: []string{"...783"}, Benchmark: "VTI"})
	if b := other.Benchmark; b == nil || b.Prices == nil || b.Prices.Basis.Ref != "" || len(b.Prices.Reads) > 0 ||
		!slices.Equal(b.AssetTypes, []string{"COLLECTIVE_INVESTMENT", "MUTUAL_FUND"}) || other.Prices["VTI"] != nil {
		t.Errorf("the benchmark VTI, which ...783 does not name: %+v, want no read and the asset types COLLECTIVE_INVESTMENT and MUTUAL_FUND", b)
	}
	if _, ok := other.Instruments["VTI"]; ok || len(other.Accounts) != 1 {
		t.Errorf("the input of ...783 holds %d accounts and VTI %v, want 1 and not", len(other.Accounts), ok)
	}

	// A context that has ended would end a read that began.
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	for what, read := range map[string]func(context.Context, ValuationQuery) (*ValuationInput, error){
		"the Store": s.ValuationInput, "the Reader": r.ValuationInput,
	} {
		got, err := read(ended, ValuationQuery{Benchmark: "29470135"})
		if got != nil || err == nil || errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "29470135") ||
			!strings.Contains(err.Error(), "is neither a ticker nor a $ index") {
			t.Errorf("%s reads the input of the benchmark ...135 as %v, %s; want it refused, masked, before the read begins", what, got != nil, mask.Text(fmt.Sprint(err)))
		}
	}
}

// The input names each security by its instrument's id, however a row or
// a position names it. In the demo store, AAPL's position, keyed by its
// CUSIP c:037833100, and its API trade, by its instrumentId i:1973757747,
// which the store holds as one security, and its History transfer, a
// security of its own, are AAPL, an instrument of both securities' keys;
// the put held is XYZ260619P00045000, with its contract and a multiplier
// of 100 assumed; 00507V109, known only by its CUSIP, is of kind cusip; a
// short sale opens a short and its cover does not. The journal of META
// shares between ...135 and ...398 is a flow of META at each end, of no
// cash besides, and the rows that move the shares and ...398's position of
// META join it by that id (F6). Two keys of one id that your decision says
// differ, or whose securities hold two CUSIPs, are a conflict that the
// instrument says. Your decision that a key's security was worth nothing
// from a day is the instrument's, on any key of any of its securities,
// such as c:037833100, AAPL's CUSIP, which is not among its keys: AAPL is
// worthless from the days of both its securities, the earlier first, and
// 00507V109, whose decision is withdrawn, from none. A later decision on a
// key replaces an earlier one, whichever day is the earlier, as the fix of
// worthless_contradicted needs: c:037833100's 2026-11-09 replaces its
// 2026-11-05, and s:FILE:AAPL@2022-11-01's 2026-11-06 its 2026-11-08. The
// input of ...135 alone, and that of ...783 alone, holds each instrument as
// the whole input does, AAPL with its conflict and its days, though each
// account holds one of AAPL's two securities. A fund that a snapshot holds
// with a CUSIP and no symbol, and that a History row buys by that CUSIP, is
// one instrument of that id. A position whose quantity is off the grid has
// none, and no problems; one sent a string for its quantity has none, and
// problems.
func TestValuationInputJoinsByID(t *testing.T) {
	t.Parallel()
	s := portableDemo(t)
	in := valuationInput(t, s, ValuationQuery{})
	if in.Benchmark != nil {
		t.Errorf("the input of no benchmark holds one: %+v", in.Benchmark)
	}
	aapl := in.Instruments["AAPL"]
	for _, key := range []string{"c:037833100", "i:1973757747", "s:FILE:AAPL@2022-11-01"} {
		if security := storeStrings(t, s, "SELECT security_key FROM security_keys WHERE key = '"+key+"'"); len(security) != 1 ||
			!slices.Contains(aapl.Keys, security[0]) {
			t.Errorf("%s is of the security %q, not one of AAPL's, %q", key, security, aapl.Keys)
		}
	}
	if aapl.Kind != "stock" || len(aapl.Keys) != 2 || aapl.Conflict != "" || !slices.Equal(aapl.CUSIPs, []string{"037833100"}) {
		t.Errorf("AAPL: %+v", aapl)
	}
	positions := map[string]ValPosition{}
	for _, v := range in.Snapshots {
		if v.Ref == "S1" || v.Ref == "S2" {
			for _, p := range v.Positions {
				positions[strings.Join(strings.Fields(p.Symbol), " ")] = p
			}
		}
	}
	for symbol, id := range map[string]string{"AAPL": "AAPL", "XYZ 260619P00045000": "XYZ260619P00045000", "00507V109": "00507V109", "META": "META"} {
		if p, ok := positions[symbol]; !ok || p.Instrument != id {
			t.Errorf("the position of %s is %+v, want %s", symbol, p, id)
		}
	}
	put := in.Instruments["XYZ260619P00045000"]
	if put.Kind != "option" || put.Underlying != "XYZ" || put.PutCall != "PUT" || put.Strike != 45 || put.Expiration != "2026-06-19" ||
		put.Multiplier != 100 || !put.AssumedMultiplier {
		t.Errorf("the put: %+v", put)
	}
	if v := in.Instruments["00507V109"]; v.Kind != "cusip" || !slices.Equal(v.CUSIPs, []string{"00507V109"}) {
		t.Errorf("00507V109: %+v", v)
	}
	rows := map[string]ValRow{}
	for _, x := range in.Rows {
		rows[x.Ref] = x
	}
	moves := func(ref string) string {
		var out []string
		for _, m := range rows[ref].Moves {
			out = append(out, fmt.Sprintf("%s %s %v", m.Instrument, cellsOf(m.Micros), m.OpensShort))
		}
		return strings.Join(out, ", ")
	}
	for ref, want := range map[string]string{
		"T73508261943": "AAPL 3000000 false", "T9000009": "XYZ -10000000 true", "T9000018": "XYZ 10000000 false",
		"T9000003": "META -5000000 false", "T9000004": "META 5000000 false",
	} {
		if got := moves(ref); got != want {
			t.Errorf("%s moves %s, want %s", ref, got, want)
		}
	}
	journal := 0
	for _, f := range in.Flows.Flows {
		if f.Ref == "T9000003" || f.Ref == "T9000004" {
			journal++
			if len(f.Shares) != 1 || f.Shares[0].Instrument != "META" || f.CashCents == nil || *f.CashCents != 0 ||
				f.AccountID != rows[f.Ref].AccountID {
				t.Errorf("the journal of META's flow %s: %+v", f.Ref, f)
			}
		}
	}
	if _, ok := in.Instruments["META"]; journal != 2 || !ok {
		t.Errorf("%d flows of the journal of META, instrument %v", journal, ok)
	}

	decide(t, s, Decision{Kind: "security", Subject: "k:i:1973757747", Value: "differ k:s:FILE:AAPL@2022-11-01"})
	for _, d := range []struct{ key, day string }{
		{"c:037833100", "2026-11-05"},
		{"c:037833100", "2026-11-09"},
		{"s:FILE:AAPL@2022-11-01", "2026-11-08"},
		{"s:FILE:AAPL@2022-11-01", "2026-11-06"},
		{"c:00507V109", "2026-11-06"},
		{"c:00507V109", "auto"},
	} {
		decide(t, s, Decision{Kind: "security", Subject: "worthless:k:" + d.key, Value: d.day})
	}
	at := time.Date(2026, time.November, 11, 21, 5, 0, 0, time.UTC)
	importFile(t, s, "snapshots.jsonl", snapshotLine(t, at,
		fixtureAccount(t, individual, `"cusip": "922908769"`, `"cusip": "921937835"`,
			`"longQuantity": 2.1788`, `"longQuantity": 2.17880001`, `"longQuantity": 10.0`, `"longQuantity": "10"`,
			`"cusip": "808515779"`, `"cusip": "922908710"`, `"symbol": "SWVXX"`, `"symbol": ""`)))
	importFiles(t, s, ImportOptions{Account: individual}, "Individual_XXX135_Transactions_20261112-090000.json",
		historyJSON("11/09/2026", "11/09/2026", nil,
			csvRow{"11/09/2026", "Buy", "922908710", "VANGUARD 500 INDEX ADMIRAL", "2", "$60.00", "", "-$120.00"}))
	in = valuationInput(t, s, ValuationQuery{})
	for id, want := range map[string]string{
		"AAPL": "your decision says that K:i:1973757747 and K:s:FILE:AAPL@2022-11-01 are two securities",
		"VTI":  "its securities hold different CUSIPs: 921937835 (K:c:921937835), 922908769 (K:c:922908769)",
	} {
		if got := in.Instruments[id].Conflict; got != want {
			t.Errorf("%s's conflict is %q, want %q", id, got, want)
		}
	}
	if got, want := in.Instruments["AAPL"].Worthless, []ValWorthless{{"s:FILE:AAPL@2022-11-01", "2026-11-06"}, {"c:037833100", "2026-11-09"}}; !reflect.DeepEqual(got, want) ||
		in.Instruments["00507V109"].Worthless != nil {
		t.Errorf("AAPL is worthless from %+v, want %+v, and 00507V109 from %+v, want none", got, want, in.Instruments["00507V109"].Worthless)
	}

	positions = map[string]ValPosition{}
	for _, v := range in.Snapshots {
		if v.FetchedAt.Equal(at) {
			for _, p := range v.Positions {
				positions[p.Symbol] = p
			}
		}
	}
	if p := positions["AAPL"]; p.Instrument != "AAPL" || p.LongMicros != nil || p.Problems {
		t.Errorf("the position of AAPL off the grid is %+v, want a quantity nil and no problems", p)
	}
	if p := positions["00507V109"]; p.LongMicros != nil || !p.Problems {
		t.Errorf("the position of 00507V109 of a string for a quantity is %+v, want a quantity nil and problems", p)
	}
	var bought []ValMove
	for _, x := range slices.Concat(in.Rows, in.Uncounted) {
		if x.Kind == "Buy" && x.Day == "2026-11-09" {
			bought = append(bought, x.Moves...)
		}
	}
	fund := in.Instruments["922908710"]
	if p := positions[""]; p.Instrument != "922908710" || len(bought) != 1 || bought[0].Instrument != "922908710" ||
		!slices.Equal(fund.Keys, []string{"c:922908710", "s:FILE:922908710@2026-11-12"}) {
		t.Errorf("the fund of no symbol is held as %+v and bought as %+v, and is %+v", p, bought, fund)
	}

	for _, masked := range []string{"...135", "...783"} {
		part := valuationInput(t, s, ValuationQuery{Accounts: []string{masked}})
		sameInstruments(t, "the input of "+masked, part, in)
		if v := part.Instruments["AAPL"]; v.Conflict != in.Instruments["AAPL"].Conflict {
			t.Errorf("the input of %s alone holds AAPL as %+v, not with its conflict", masked, v)
		}
	}
}

// An instrument's id is the same however a row or a position names it: a
// ticker, an option's OCC symbol without its padding, or a CUSIP, as the
// exports name them, which they give even a security of the store that has
// no symbol when it is a bond with a CUSIP or an option whose fields give
// its contract. A security of the store that has no symbol and that the
// exports name by nothing, an option whose fields do not give its contract
// among them, is named by its CUSIP, whatever its asset type, or keeps its
// key when it has no CUSIP either; a flow's shares name the same id; and
// nothing names no id.
func TestInstrumentIDs(t *testing.T) {
	t.Parallel()
	strike := 45.0
	p := &portable{securities: map[string]portableSecurity{
		"i:1973757747": {key: "i:1973757747", assetType: "EQUITY", symbol: "AAPL", cusip: "037833100"},
		"c:037833100":  {key: "c:037833100", assetType: "EQUITY", cusip: "037833100"},
		"c:808515779":  {key: "c:808515779", assetType: "MUTUAL_FUND", cusip: "808515779"},
		"c:912828ZT0":  {key: "c:912828ZT0", assetType: "FIXED_INCOME", cusip: "912828ZT0"},
		"c:0XYZ..RI60045000": {
			key: "c:0XYZ..RI60045000", assetType: "OPTION", cusip: "0XYZ..RI60045000",
			putCall: "PUT", strike: &strike, expiration: "2026-06-19", underlying: "XYZ",
		},
		"c:0XYZ..RI60050000": {key: "c:0XYZ..RI60050000", assetType: "OPTION", cusip: "0XYZ..RI60050000", putCall: "PUT"},
		"i:42":               {key: "i:42", assetType: "EQUITY"},
	}}
	for _, c := range []struct{ key, symbol, exports, want string }{
		{"i:1973757747", "", "AAPL", "AAPL"},
		{"", "aapl", "AAPL", "AAPL"},
		{"", "XYZ   260619P00045000", "XYZ260619P00045000", "XYZ260619P00045000"},
		{"", "037833100", "037833100", "037833100"},
		{"c:037833100", "", "", "037833100"},
		{"c:808515779", "", "", "808515779"},
		{"c:912828ZT0", "", "912828ZT0", "912828ZT0"},
		{"c:0XYZ..RI60045000", "", "XYZ260619P00045000", "XYZ260619P00045000"},
		{"c:0XYZ..RI60050000", "", "", "0XYZ..RI60050000"},
		{"i:42", "", "", "i:42"},
		{"", "", "", ""},
	} {
		if in, _ := p.instrumentOf(c.key, c.symbol); in.id() != c.exports {
			t.Errorf("the exports name key %q and symbol %q by %q, want %q", c.key, c.symbol, in.id(), c.exports)
		}
		if got := p.instrumentID(c.key, c.symbol); got != c.want {
			t.Errorf("the id of key %q and symbol %q is %q, want %q", c.key, c.symbol, got, c.want)
		}
	}
	five := int64(5_000_000)
	for key, want := range map[string]string{"i:42": "i:42", "c:0XYZ..RI60045000": "XYZ260619P00045000"} {
		if shares := sharesOf(p, &LedgerRow{SecurityKey: key, QuantityMicros: &five}); len(shares) != 1 || shares[0].Instrument != want {
			t.Errorf("the shares of %s are %+v, want those of the instrument %s", key, shares, want)
		}
	}
}
