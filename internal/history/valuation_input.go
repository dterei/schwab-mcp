package history

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/dterei/schwab-mcp/internal/mask"
	"github.com/dterei/schwab-mcp/internal/nytime"
)

// What valuing each day of a set of accounts reads of the store is read in
// one read transaction, so that its rows, snapshots, coverage, prices and
// flows are of one commit; the valuation itself is a pure function of it,
// in internal/valuation. Every security that a row, a leg or a position
// names is named here by its instrument's id (instrumentID), so that a
// position and the rows that moved it join however each of them names it;
// and an instrument is what every row and position of the store that names
// its id says of it, so that it is the same whatever accounts are read.

// A ValuationQuery says whose valuation to read.
type ValuationQuery struct {
	// Accounts select the accounts of the set, as FlowQuery.Accounts
	// selects them; none means every account.
	Accounts []string
	// Benchmark is a symbol whose daily prices to read besides, to compare
	// the accounts with: a ticker or a $ index that IsPriceSymbol takes,
	// whatever accounts hold it; "" for none.
	Benchmark string
}

// ValuationInput is everything that valuing each day of a set of accounts
// reads of the store, read in one read transaction: the set's accounts,
// every instrument that their rows and positions name, their rows that
// count and those that do not and move cash or shares, their attributed
// snapshots, the coverage of their days, the prices of their tickers, and
// their flows; and a benchmark's prices, when the query names one. It
// holds no full account number: an account is named by its id, its masked
// number and its label, and free text is masked as the store keeps it.
type ValuationInput struct {
	// ReadAt is when it was read, by the store's clock.
	ReadAt time.Time
	// Accounts are the set's accounts, by id, from the accounts view.
	Accounts []ValAccount
	// Instruments are what the rows of Rows and Uncounted, their moves and
	// the positions of Snapshots name, by id. Each is the same whatever
	// accounts are read: what the rows, the moves and the positions of
	// every account that name its id say of it.
	Instruments map[string]ValInstrument
	// Rows are the set's counted rows, the ledger view's, of every day, in
	// the ledger's order: by day, time, account and ref.
	Rows []ValRow
	// Uncounted are the set's rows of the entries view that do not count
	// and that move cash or shares, a file transaction of 0.0000 shares
	// among them, which may be up to 50 millionths, in the same order:
	// those that a complete read left out (gone), that Schwab says are
	// INVALID (invalid), that wait for you (uncertain, held_out), that are
	// linked to an API row that does not count (linked, flagged
	// linked_api_uncounted), and those that you said do not count (user).
	// Each one's CountedWhy says which.
	Uncounted []ValRow
	// Snapshots are the set's attributed snapshots, the snapshots view's, by
	// account and then by when they were fetched.
	Snapshots []ValSnapshot
	// Coverage is what each source covers of the set's accounts, as the
	// coverages view holds it (exportCoverage), by account, source and
	// start.
	Coverage []ExportCoverage
	// Prices are what the store holds of the daily prices of every ticker
	// in Instruments, a stock's, a fund's or an ETF's that IsPriceSymbol
	// takes, by ticker; empty for a ticker that the store has read none of.
	Prices map[string]*ValPrices
	// Flows are the set's external cash flows of every day, as Store.Flows
	// gives them, of the same read (flowsOf).
	Flows *FlowReport
	// Benchmark is the benchmark that the query names, nil when it names
	// none.
	Benchmark *ValBenchmark
}

// A ValBenchmark is what the store holds of a benchmark's daily prices,
// whatever accounts are read.
type ValBenchmark struct {
	// Symbol is its symbol, as the query names it.
	Symbol string
	// Prices are what the store holds of its daily prices: those of
	// ValuationInput.Prices when an instrument is that ticker, and else
	// read as theirs are, with a zero Basis when the store has read none.
	Prices *ValPrices
	// AssetTypes are the asset types, in order, of the store's securities
	// that a symbol of it names, and of their positions, of any account.
	AssetTypes []string
}

// A ValAccount is an account of the set.
type ValAccount struct {
	ID int64
	// Masked is its number as Schwab masks it, "...135"; Label how the
	// exports and the flows name it (labelAccounts); Nickname its nickname
	// as the files show it (cleanNickname); and Type its type as its latest
	// snapshot gives it, CASH or MARGIN, "" when none does.
	Masked, Label, Nickname, Type string
	// Start is the day it started, before which it held nothing, and End
	// the day from which it held nothing, as your latest decision of each
	// says (schwabtx edit A… -start DATE, -end DATE); "" when none does, or
	// the latest is auto.
	Start, End nytime.Date
}

// A ValInstrument is one thing that can be held, however a position, a leg
// or a row names it: what instrumentOf gives each security key, or symbol,
// whose id is its id.
type ValInstrument struct {
	// ID is its id (instrumentID): as the exports name it, a stock's, a
	// fund's or a future's symbol, in upper case; an option's OCC symbol
	// without its padding, such as XYZ260619P00045000, read from its symbol
	// or else from the contract that its security's fields give; the CUSIP
	// of a bond, or of a security whose symbol is its CUSIP. The exports
	// name by nothing a security of the store that has no symbol and is
	// neither a bond with a CUSIP nor an option whose fields give its
	// contract; such a security is named by its CUSIP, or by its key when
	// it has no CUSIP either.
	ID string
	// Kind is stock (a stock, an ETF or a fund), option, future,
	// future_option, bond, cusip (a stock or a fund whose symbol is its
	// CUSIP, as a delisted one's) or unknown, as of a security that has no
	// symbol.
	Kind string
	// Symbol is its symbol, its security's latest or else the row's that
	// names it; AssetType its security's asset type, "" when the store has
	// none.
	Symbol, AssetType string
	// Keys are the keys of the securities whose instrument it is that a
	// row, a move or a position of any account names, in the store's order
	// of keys (i: before c: before x: before s:); none when only a symbol
	// names it. Its other fields are what instrumentOf gives the first of
	// them, or its symbol when there is none.
	Keys []string
	// CUSIPs are the CUSIPs that its securities hold, or that a symbol
	// naming it is, in order.
	CUSIPs []string
	// Multiplier is what one unit or contract of it stands for: 1 for a
	// stock, 100 for an option unless its security says otherwise, 0 when
	// it is not known, as of a future; AssumedMultiplier says that an
	// option's 100 was assumed, not read.
	Multiplier        float64
	AssumedMultiplier bool
	// Expiration, PutCall (PUT or CALL), Underlying (the root of its OCC
	// symbol) and Strike are an option's, as its symbol or its security's
	// fields give them; zero for anything else.
	Expiration          nytime.Date
	PutCall, Underlying string
	Strike              float64
	// Conflict says why its keys may be two instruments that share an id,
	// such as a ticker that two companies used, "" when nothing says so:
	// your decision that two of them differ (schwabtx edit K:… -differ
	// K:…), or two different CUSIPs.
	Conflict string
	// Worthless are your decisions that it was worth nothing from a day
	// (schwabtx edit K:… -worthless DATE), as your latest decision on each
	// key says, by day and then by key: one on any key of a security whose
	// instrument it is, a key that no row or position names among them,
	// applies to it, so that two of its keys may give two days, of which
	// the valuation takes the earliest and names both. None when no key
	// of it has one, or the latest is auto.
	Worthless []ValWorthless
}

// A ValWorthless is your decision that the security of a key was worth
// nothing from a day.
type ValWorthless struct {
	// Key is the key decided, without its K:, and Day the New York day from
	// which its security was worth nothing.
	Key string
	Day nytime.Date
}

// A ValRow is a row of the entries view, and what it moved, from the legs
// view.
type ValRow struct {
	// AccountID is its account's id, and Ref its ref.
	AccountID int64
	Ref       string
	// Instrument is the security that the row itself names, by its
	// instrument's id, a key of ValuationInput.Instruments, such as a
	// dividend's or a Cash In Lieu's, which moves none of it; "" when it
	// names none.
	Instrument string
	// Source is api for an API transaction and file for a file
	// transaction; Kind is Schwab's type or the file's action, and
	// Description its description, each masked as free text when it was
	// stored; Category and Rule are its category and the rule that booked
	// it, or user when you did.
	Source, Kind, Description, Category, Rule string
	// Status is an API transaction's status, "" for a file transaction's;
	// CountedWhy says why it counts or does not (docs/store.md "Counting
	// each transaction once").
	Status, CountedWhy string
	// Day is the day it was booked on; PostedDay a file transaction's
	// posted date, "" for an API transaction; QuantityAsOf the date of the
	// export that gives a file transaction's quantity.
	Day, PostedDay, QuantityAsOf nytime.Date
	// Time is an API transaction's time, the zero time for none.
	Time time.Time
	// AmountCents is the cash it moved, its net amount with its fees; nil
	// when the store could not read it exactly.
	AmountCents *int64
	// Moves are what it moved of each security: each of its legs that is
	// not cash, whose quantity is not 0, in order, without the legs' cash;
	// a file transaction's leg of a security whatever its quantity, since
	// History writes four places, so that its 0.0000 may be a quantity under
	// 50 millionths; and, for a file transaction whose inexact flag names
	// its quantity, which has no such leg, its security, of a quantity nil.
	Moves []ValMove
	// PairKind, PairRef and PairAccountID name the row it is paired with,
	// as a journal, a sweep or a reversal; "" and 0 for none.
	PairKind, PairRef string
	PairAccountID     int64
	// Flags are its flags' codes, in order.
	Flags []string
}

// A ValMove is what a row moved of one security.
type ValMove struct {
	// Instrument is the security's id, a key of ValuationInput.Instruments;
	// "" when nothing names it.
	Instrument string
	// Micros is the quantity in millionths of a share or a contract,
	// positive into the account; nil when the store could not read it
	// exactly.
	Micros *int64
	// Price is the price per share or contract that the row or its leg
	// gave, nil for none.
	Price *float64
	// OpensShort says that it is a sale that may open a short position: of
	// a leg whose positionEffect is OPENING, or a short sale or an option
	// written, as the row's type or action says (opensShort).
	OpensShort bool
	// PositionEffect is an API leg's positionEffect, OPENING or CLOSING; ""
	// for none.
	PositionEffect string
}

// A ValSnapshot is an attributed snapshot of an account, as the snapshots
// view holds it: what it held, and its balances, at an instant.
type ValSnapshot struct {
	// Ref is its ref, S and its id, and AccountID its account's id.
	Ref       string
	AccountID int64
	// FetchedAt is when it was fetched; MarketDate the last session closed
	// at or before then, and InSessionDate the session under way then, ""
	// for none.
	FetchedAt                 time.Time
	MarketDate, InSessionDate nytime.Date
	// LiquidationCents, InitialCents and CashBalanceCents are its current
	// liquidation value, its initial one and its current cashBalance; nil
	// when Schwab sent none, or none on the cent grid.
	LiquidationCents, InitialCents, CashBalanceCents *int64
	// Figures and InitialFigures are every figure of its current and of its
	// initial balances, by name, in cents, as the balances view holds them:
	// longMarketValue, mutualFundValue, savings, marginBalance and the
	// rest; nil for a figure that Schwab sent off the cent grid, or as no
	// number.
	Figures, InitialFigures map[string]*int64
	// Positions are its positions, in the order Schwab sent them, from
	// snapshot_position.
	Positions []ValPosition
	// Flags are its flags' codes, in order.
	Flags []string
}

// A ValPosition is a position of a snapshot, as snapshot_position holds
// it.
type ValPosition struct {
	// Instrument is its security's id, a key of ValuationInput.Instruments,
	// "" when nothing names it; Symbol and AssetType are as Schwab sent
	// them.
	Instrument, Symbol, AssetType string
	// LongMicros and ShortMicros are its quantities, in millionths, and
	// PrevLongMicros and PrevShortMicros those at the end of the session
	// before (previousSessionLongQuantity and previousSessionShortQuantity);
	// each nil when Schwab sent none, or none on the grid.
	LongMicros, ShortMicros, PrevLongMicros, PrevShortMicros *int64
	// MarketValue is its market value in dollars, as Schwab sent it; nil
	// for none.
	MarketValue *float64
	// Problems says that Schwab sent something in it that the record could
	// not read, which differs from what Schwab has sent before, such as a
	// string where a number belongs: its problems in snapshot_position. A
	// quantity off the grid is not among them: it leaves that quantity nil,
	// and its snapshot's problems name it.
	Problems bool
}

// ValPrices are what the store holds of a ticker's, or a $ index's, daily
// prices.
type ValPrices struct {
	// Basis is its basis read: its latest answered read that kept candles,
	// by when Schwab answered it and then by its number; zero when it has
	// none.
	Basis ValPriceRead
	// Bars are its candles as Basis served them, by day: the prices view's
	// rows of it.
	Bars []PriceBar
	// Revisions are the sets of figures of each day that has had more than
	// one, price_bar's rows of those days, by day and then by the read that
	// first served them.
	Revisions []ValBarRevision
	// Reads are its reads, whatever came of each, from price_read, by when
	// Schwab answered them and then by number.
	Reads []ValPriceRead
	// Adjustments are how its closes changed from each of its answered
	// reads that kept candles to the next of them, in their order
	// (CompareCloses); none between two whose closes are the same on every
	// day that both served.
	Adjustments []ValPriceAdjustment
}

// A ValPriceRead is a read of a ticker's daily candles, and what came of
// it, as the price_reads view gives it.
type ValPriceRead struct {
	// Ref is its ref, P and its number.
	Ref string
	// First and Last are the days it asked for.
	First, Last nytime.Date
	// SentAt is when it was sent, and AnsweredAt when Schwab answered.
	SentAt, AnsweredAt time.Time
	// Outcome is answered, refused or failed, and HTTPStatus Schwab's
	// status, 0 for none.
	Outcome    string
	HTTPStatus int
	// AnsweredSymbol is the answer's symbol, masked, when it was not the
	// one sent.
	AnsweredSymbol string
	// Empty says that Schwab's answer called itself empty, and Candles
	// counts the candles that the store kept of it.
	Empty   bool
	Candles int
}

// A ValBarRevision is a set of figures of a day that has had more than
// one, and the read that first served it.
type ValBarRevision struct {
	PriceBar
	// Read is that read's ref, and AnsweredAt when Schwab answered it.
	Read       string
	AnsweredAt time.Time
}

// A ValPriceAdjustment is how a ticker's closes changed from one answered
// read that kept candles to the next.
type ValPriceAdjustment struct {
	// Older and Newer are the two reads' refs.
	Older, Newer string
	PriceAdjustment
}

// inexactQuantity is the condition, on an entry e, that its inexact flag
// names its quantity: a History file's Quantity off the millionths' grid,
// which leaves the entry without a quantity, and so without a leg of its
// security.
const inexactQuantity = `EXISTS (SELECT 1 FROM flag f WHERE f.entry_id = e.entry_id AND f.code = 'inexact' AND instr(f.detail, 'Quantity ') > 0)`

// ValuationInput reads, in one read transaction, everything that valuing
// each day of the accounts that q selects reads of the store. A benchmark
// that IsPriceSymbol does not take is refused before anything is read.
func (s *Store) ValuationInput(ctx context.Context, q ValuationQuery) (*ValuationInput, error) {
	if err := checkValuationQuery(q); err != nil {
		return nil, err
	}
	var in *ValuationInput
	err := s.withRead(ctx, func(r *rtx) error {
		var err error
		in, err = readValuationInput(r, q, s.o.Now())
		return err
	})
	if err != nil {
		return nil, err
	}
	return in, nil
}

// ValuationInput reads, in one read transaction, everything that valuing
// each day of the accounts that q selects reads of the store, as
// Store.ValuationInput does.
func (r *Reader) ValuationInput(ctx context.Context, q ValuationQuery) (*ValuationInput, error) {
	if err := checkValuationQuery(q); err != nil {
		return nil, err
	}
	var in *ValuationInput
	err := r.read(ctx, func(t *rtx) error {
		var err error
		in, err = readValuationInput(t, q, r.s.o.Now())
		return err
	})
	if err != nil {
		return nil, err
	}
	return in, nil
}

// accountLives reads your decisions of when an account started and ended,
// by their subject (lifeSubject), the latest of each holding, as auto
// withdraws the ones before it.
func accountLives(w *wtx) (map[string]nytime.Date, error) {
	lives := map[string]nytime.Date{}
	err := queryEach(w, func(rows *sql.Rows) error {
		var subject, value string
		err := rows.Scan(&subject, &value)
		lives[subject] = nytime.Date(value)
		if value == "auto" {
			lives[subject] = ""
		}
		return err
	}, `SELECT subject, value FROM decision WHERE kind = 'account' AND subject LIKE 'acct:%:%' ORDER BY decision_id`)
	return lives, err
}

// checkValuationQuery refuses q when it names a benchmark that
// IsPriceSymbol does not take.
func checkValuationQuery(q ValuationQuery) error {
	if q.Benchmark != "" && !IsPriceSymbol(q.Benchmark) {
		return fmt.Errorf("reading the valuation's input: the benchmark %q is neither a ticker nor a $ index", mask.Text(q.Benchmark))
	}
	return nil
}

// readValuationInput reads the input of the accounts that q selects, in
// the read r, at now.
func readValuationInput(r *rtx, q ValuationQuery, now time.Time) (*ValuationInput, error) {
	w := reader(r)
	set, all, err := accountSet(r, q.Accounts)
	if err != nil {
		return nil, err
	}
	p, err := readPortable(r, ExportOptions{}, sql.NullInt64{}, false)
	if err != nil {
		return nil, err
	}
	coverage, err := exportCoverage(r, sql.NullInt64{})
	if err != nil {
		return nil, err
	}
	in := &ValuationInput{ReadAt: now.UTC(), Prices: map[string]*ValPrices{}}
	if in.Flows, err = flowReport(r, FlowQuery{Accounts: q.Accounts}, set, all, p, coverage); err != nil {
		return nil, err
	}
	types := map[int64]string{}
	if err := queryEach(w, func(rows *sql.Rows) error {
		var id int64
		var typ sql.NullString
		err := rows.Scan(&id, &typ)
		types[id] = typ.String
		return err
	}, `SELECT account_id, account_type FROM accounts`); err != nil {
		return nil, err
	}
	lives, err := accountLives(w)
	if err != nil {
		return nil, err
	}
	for _, a := range all {
		if set[a.id] {
			subject := fmt.Sprintf("acct:%d:", a.id)
			in.Accounts = append(in.Accounts, ValAccount{
				ID: a.id, Masked: a.masked, Label: a.label, Nickname: a.nickname, Type: types[a.id],
				Start: lives[subject+"start"], End: lives[subject+"end"],
			})
		}
	}
	accounts := make([]int64, 0, len(set))
	for id := range set {
		accounts = append(accounts, id)
	}
	listed := mustJSON(accounts)

	// Every row and position of the store that the input of every account
	// would hold names its ids, the set's or not, in one order, so that an
	// instrument is the same whatever accounts are read; the set's are
	// kept.
	ids := &valIDs{p: p, ids: map[string]*valID{}}
	offGrid := map[portableKey]bool{}
	if err := queryEach(w, func(rows *sql.Rows) error {
		var k portableKey
		err := rows.Scan(&k.account, &k.ref)
		offGrid[k] = true
		return err
	}, `SELECT e.account_id, e.ref FROM entry e WHERE e.csv_txn_id IS NOT NULL AND e.quantity_micros IS NULL AND `+inexactQuantity); err != nil {
		return nil, err
	}
	for i := range p.rows {
		x := &p.rows[i]
		k := portableKey{x.AccountID, x.Ref}
		row := valRow(x, valMoves(x, p.legs[k], offGrid[k], ids), ids)
		if set[x.AccountID] {
			in.Rows = append(in.Rows, row)
		}
	}
	uncountedLegs := map[portableKey][]LegRow{}
	if err := queryEach(w, func(rows *sql.Rows) error {
		k, l, err := scanLeg(rows)
		uncountedLegs[k] = append(uncountedLegs[k], l)
		return err
	}, legSelect+` WHERE v.counted = 0 ORDER BY v.account_id, v.ref, v.leg`); err != nil {
		return nil, err
	}
	if err := queryEach(w, func(rows *sql.Rows) error {
		x, err := scanLedgerRow(rows)
		if err != nil || x.CountedWhy == "linked" && !slices.Contains(x.Flags, "linked_api_uncounted") {
			return err // a row linked to an API row that counts in its place
		}
		k := portableKey{x.AccountID, x.Ref}
		moves := valMoves(&x, uncountedLegs[k], offGrid[k], ids)
		if x.AmountCents == nil || *x.AmountCents != 0 || len(moves) > 0 {
			row := valRow(&x, moves, ids)
			if set[x.AccountID] {
				in.Uncounted = append(in.Uncounted, row)
			}
		}
		return nil
	}, entrySelect+` WHERE e.counted = 0 ORDER BY e.day, e.time, e.account_id, e.ref`); err != nil {
		return nil, err
	}
	if in.Snapshots, err = readValSnapshots(w, listed, ids); err != nil {
		return nil, err
	}
	for _, c := range coverage {
		if set[c.AccountID] {
			in.Coverage = append(in.Coverage, c)
		}
	}
	links, err := loadKeyLinks(w)
	if err != nil {
		return nil, err
	}
	var linked []string
	for _, l := range links {
		if !l.same {
			linked = append(linked, l.a, l.b)
		}
	}
	// Your decisions that a key's security was worth nothing from a day,
	// the latest on each key holding, as auto withdraws the ones before it.
	worthless := map[string]nytime.Date{}
	if err := queryEach(w, func(rows *sql.Rows) error {
		var key, value string
		err := rows.Scan(&key, &value)
		worthless[key] = nytime.Date(value)
		if value == "auto" {
			delete(worthless, key)
		}
		return err
	}, `SELECT substr(subject, length(?1) + 1), value FROM decision WHERE kind = 'security' AND substr(subject, 1, length(?1)) = ?1
		ORDER BY decision_id`, worthlessPrefix+"k:"); err != nil {
		return nil, err
	}
	keys := map[string]string{}
	if named := slices.Concat(linked, slices.Collect(maps.Keys(worthless))); len(named) > 0 {
		if err := queryEach(w, func(rows *sql.Rows) error {
			var key, security string
			err := rows.Scan(&key, &security)
			keys[key] = security
			return err
		}, `SELECT key, security_key FROM security_keys WHERE key IN (SELECT value FROM json_each(?))`, mustJSON(named)); err != nil {
			return nil, err
		}
	}
	in.Instruments = ids.instruments(namedIDs(in), links, keys, worthless)
	var tickers []string
	for id, v := range in.Instruments {
		if v.Kind == kindStock.name() && IsPriceSymbol(id) {
			tickers = append(tickers, id)
		}
	}
	slices.Sort(tickers)
	if err := readValPrices(w, tickers, in.Prices); err != nil {
		return nil, err
	}
	if q.Benchmark != "" {
		if in.Benchmark, err = readValBenchmark(w, q.Benchmark, in.Prices); err != nil {
			return nil, err
		}
	}
	return in, nil
}

// readValBenchmark reads what the store holds of the daily prices of
// symbol, a benchmark: held's of it, the prices of the input's tickers,
// when they hold it, and else its own; and its asset types.
func readValBenchmark(w *wtx, symbol string, held map[string]*ValPrices) (*ValBenchmark, error) {
	b := &ValBenchmark{Symbol: symbol, Prices: held[symbol]}
	if b.Prices == nil {
		own := map[string]*ValPrices{}
		if err := readValPrices(w, []string{symbol}, own); err != nil {
			return nil, err
		}
		b.Prices = own[symbol]
	}
	err := queryEach(w, func(rows *sql.Rows) error {
		var t string
		err := rows.Scan(&t)
		b.AssetTypes = append(b.AssetTypes, t)
		return err
	}, `SELECT s.asset_type FROM key_name n JOIN instrument_key k ON k.key = n.key JOIN security s ON s.security_id = k.security_id
		WHERE n.kind = 'symbol' AND n.value = ?1 AND s.asset_type IS NOT NULL
		UNION
		SELECT p.asset_type FROM key_name n JOIN instrument_key k ON k.key = n.key JOIN snapshot_position p ON p.security_id = k.security_id
		WHERE n.kind = 'symbol' AND n.value = ?1 AND p.asset_type IS NOT NULL
		ORDER BY 1`, symbol)
	return b, err
}

// valRow returns x, a row of the ledger, with moves, what it moved; ids
// names the security that x itself names.
func valRow(x *LedgerRow, moves []ValMove, ids *valIDs) ValRow {
	return ValRow{
		AccountID: x.AccountID, Ref: x.Ref, Instrument: ids.of(x.SecurityKey, x.Symbol), Source: x.Source, Kind: x.Kind,
		Description: x.Description, Category: x.Category, Rule: x.Rule, Status: x.Status, CountedWhy: x.CountedWhy,
		Day: x.Day, PostedDay: x.PostedDate, QuantityAsOf: x.QuantityAsOf, Time: x.Time, AmountCents: x.AmountCents,
		Moves: moves, PairKind: x.PairKind, PairRef: x.PairRef, PairAccountID: x.PairAccountID, Flags: x.Flags,
	}
}

// valMoves returns what x moved of each security: each of legs, x's, that
// is not cash and whose quantity is not 0, or, of a file transaction, of
// any quantity, never their cash; and, when offGrid says that x is a file
// transaction whose quantity is off the grid, which has no such leg, x's
// security, of a quantity nil. A History file writes four places, so its
// 0.0000 may be a quantity under 50 millionths, which the valuation allows
// for. ids names each security.
func valMoves(x *LedgerRow, legs []LegRow, offGrid bool, ids *valIDs) []ValMove {
	var moves []ValMove
	for _, l := range legs {
		if l.AssetType == "CURRENCY" || l.QuantityMicros != nil && *l.QuantityMicros == 0 && x.Source != "file" {
			continue
		}
		moves = append(moves, ValMove{
			Instrument: ids.of(l.SecurityKey, l.Symbol), Micros: l.QuantityMicros, Price: l.Price,
			OpensShort:     (l.QuantityMicros == nil || *l.QuantityMicros < 0) && opensShort(x, []LegRow{l}),
			PositionEffect: l.PositionEffect,
		})
	}
	if offGrid {
		moves = append(moves, ValMove{Instrument: ids.of(x.SecurityKey, x.Symbol), Price: x.Price, OpensShort: opensShort(x, nil)})
	}
	return moves
}

// readValSnapshots returns the attributed snapshots of the accounts
// listed, a JSON list of ids, by account and then by when they were
// fetched, each with its positions and the figures of its current and
// initial balances. ids names each position's security, of every
// attributed snapshot of the store, whatever account, in order.
func readValSnapshots(w *wtx, listed string, ids *valIDs) ([]ValSnapshot, error) {
	var out []ValSnapshot
	at := map[int64]int{}
	if err := queryEach(w, func(rows *sql.Rows) error {
		var v ValSnapshot
		var id int64
		var fetched, balances string
		var market, session, flags sql.NullString
		var liquidation, initial, cash sql.NullInt64
		if err := rows.Scan(&id, &v.Ref, &v.AccountID, &fetched, &market, &session, &liquidation, &initial, &cash, &flags,
			&balances); err != nil {
			return err
		}
		var err error
		if v.FetchedAt, err = parseInstant(fetched); err != nil {
			return err
		}
		v.MarketDate, v.InSessionDate = nytime.Date(market.String), nytime.Date(session.String)
		v.LiquidationCents, v.InitialCents, v.CashBalanceCents = nullInt(liquidation), nullInt(initial), nullInt(cash)
		v.Flags = splitList(flags)
		// The figures that the balances view gives of the two sets, read
		// from the JSON that it expands: its json_each over every set of
		// every snapshot took three times as long on TestVolume's store.
		var sets struct {
			Current, Initial map[string]struct {
				Cents *int64 `json:"c"`
			}
		}
		if err := json.Unmarshal([]byte(balances), &sets); err != nil {
			return fmt.Errorf("reading the balances of %s: %w", v.Ref, err)
		}
		v.Figures, v.InitialFigures = make(map[string]*int64, len(sets.Current)), make(map[string]*int64, len(sets.Initial))
		for name, f := range sets.Current {
			v.Figures[name] = f.Cents
		}
		for name, f := range sets.Initial {
			v.InitialFigures[name] = f.Cents
		}
		at[id] = len(out)
		out = append(out, v)
		return nil
	}, `SELECT s.snapshot_id, s.ref, s.account_id, s.fetched_at, s.market_date, s.in_session_date, s.current_liquidation_cents,
		s.initial_liquidation_cents, s.cash_cents, s.flags, f.balances
		FROM snapshots s JOIN snapshot_fields f ON f.snapshot_id = s.snapshot_id
		WHERE s.account_id IN (SELECT value FROM json_each(?))
		ORDER BY s.account_id, s.fetched_at, s.snapshot_id`, listed); err != nil {
		return nil, err
	}
	err := queryEach(w, func(rows *sql.Rows) error {
		var id int64
		var v ValPosition
		var key, asset, symbol sql.NullString
		var long, short, prevLong, prevShort sql.NullInt64
		var value sql.NullFloat64
		if err := rows.Scan(&id, &key, &asset, &symbol, &long, &short, &prevLong, &prevShort, &value, &v.Problems); err != nil {
			return err
		}
		v.Instrument, v.Symbol, v.AssetType = ids.of(key.String, symbol.String), symbol.String, asset.String
		v.LongMicros, v.ShortMicros, v.PrevLongMicros, v.PrevShortMicros = nullInt(long), nullInt(short), nullInt(prevLong), nullInt(prevShort)
		v.MarketValue = nullFloat(value)
		if i, ok := at[id]; ok {
			out[i].Positions = append(out[i].Positions, v)
		}
		return nil
	}, `SELECT p.snapshot_id, k.canonical_key, p.asset_type, p.symbol, p.long_micros, p.short_micros, p.prev_long_micros,
		p.prev_short_micros, p.market_value, json_array_length(p.problems) > 0
		FROM snapshot_fields f JOIN snapshot_position p ON p.snapshot_id = f.snapshot_id
		LEFT JOIN security k ON k.security_id = p.security_id
		WHERE f.account_id IS NOT NULL ORDER BY p.snapshot_id, p.position`)
	return out, err
}

// namedIDs returns the ids that in's rows, their moves and the positions
// of its snapshots name.
func namedIDs(in *ValuationInput) map[string]bool {
	named := map[string]bool{}
	for _, rows := range [][]ValRow{in.Rows, in.Uncounted} {
		for _, x := range rows {
			named[x.Instrument] = true
			for _, m := range x.Moves {
				named[m.Instrument] = true
			}
		}
	}
	for _, v := range in.Snapshots {
		for _, p := range v.Positions {
			named[p.Instrument] = true
		}
	}
	delete(named, "")
	return named
}

// valIDs names the securities that the store's rows and positions name by
// their instruments' ids (instrumentID), and keeps what named each id, so
// that an instrument is what every row and position that names its id
// says of it.
type valIDs struct {
	p   *portable
	ids map[string]*valID
}

// A valID is what named an id: the instrument of each security key whose
// id it is, and that of the first symbol that named it without a key the
// store knows.
type valID struct {
	keys     map[string]instrument
	bySymbol *instrument
}

// of returns the id of the instrument that key, or failing that symbol,
// names (instrumentID), and keeps what named it; "" when neither names one.
func (v *valIDs) of(key, symbol string) string {
	id := v.p.instrumentID(key, symbol)
	if id == "" {
		return ""
	}
	in, _ := v.p.instrumentOf(key, symbol)
	x := v.ids[id]
	if x == nil {
		x = &valID{keys: map[string]instrument{}}
		v.ids[id] = x
	}
	if _, known := v.p.securities[key]; known {
		if _, seen := x.keys[key]; !seen {
			x.keys[key] = in
		}
	} else if x.bySymbol == nil {
		x.bySymbol = &in
	}
	return id
}

// instruments returns the instruments of the ids that named holds, each of
// what every row and position that names it said of it, by id, each with
// the conflict that D12 of the valuation's design guards against: links,
// your decisions about keys, say that two of its securities differ, keys
// giving the security of each key that the decisions name; or its
// securities hold different CUSIPs. Each holds too the days of worthless,
// your decisions that a key's security was worth nothing from a day, by
// key, of each key whose security is one of its own.
func (v *valIDs) instruments(named map[string]bool, links []keyLink, keys map[string]string, worthless map[string]nytime.Date) map[string]ValInstrument {
	out := make(map[string]ValInstrument, len(named))
	for id := range named {
		x := v.ids[id]
		held := slices.SortedFunc(maps.Keys(x.keys), keyRank)
		var in instrument
		if len(held) > 0 {
			in = x.keys[held[0]]
		} else {
			in = *x.bySymbol
		}
		vi := ValInstrument{
			ID: id, Kind: in.kind.name(), Symbol: in.symbol, Keys: held,
			Multiplier: in.multiplier, AssumedMultiplier: in.assumedMultiplier,
		}
		if len(held) > 0 {
			vi.AssetType = v.p.securities[held[0]].assetType
		}
		if in.kind == kindOption {
			c := in.contract
			vi.Expiration, vi.PutCall, vi.Underlying, vi.Strike = c.Expiration, c.PutCall, c.Root, float64(c.StrikeThousandths)/1000
		}
		// Each CUSIP, with the first key whose security holds it, "" for a
		// symbol.
		cusips := map[string]string{}
		for _, k := range held {
			if c := x.keys[k].cusip; c != "" {
				if _, ok := cusips[c]; !ok {
					cusips[c] = k
				}
			}
		}
		if x.bySymbol != nil && x.bySymbol.cusip != "" {
			if _, ok := cusips[x.bySymbol.cusip]; !ok {
				cusips[x.bySymbol.cusip] = ""
			}
		}
		vi.CUSIPs = slices.Sorted(maps.Keys(cusips))
		var why []string
		if len(vi.CUSIPs) > 1 {
			named := make([]string, len(vi.CUSIPs))
			for i, c := range vi.CUSIPs {
				named[i] = c
				if k := cusips[c]; k != "" {
					named[i] += " (K:" + k + ")"
				}
			}
			why = append(why, "its securities hold different CUSIPs: "+strings.Join(named, ", "))
		}
		for _, l := range links {
			a, b := keys[l.a], keys[l.b]
			_, holdsA := x.keys[a]
			_, holdsB := x.keys[b]
			if !l.same && a != b && holdsA && holdsB {
				why = append(why, fmt.Sprintf("your decision says that K:%s and K:%s are two securities", l.a, l.b))
			}
		}
		vi.Conflict = strings.Join(why, "; ")
		for key, day := range worthless {
			if _, ok := x.keys[keys[key]]; ok {
				vi.Worthless = append(vi.Worthless, ValWorthless{Key: key, Day: day})
			}
		}
		slices.SortFunc(vi.Worthless, func(a, b ValWorthless) int { return cmp.Or(cmp.Compare(a.Day, b.Day), cmp.Compare(a.Key, b.Key)) })
		out[id] = vi
	}
	return out
}

// A valPriceRead is a read of a ticker's price history, with its number.
type valPriceRead struct {
	ValPriceRead
	id int64
}

// A barVersion is a set of figures of a day, by the read that first
// served it.
type barVersion struct {
	read  int64
	close float64
}

// A readDay is a day that a read of price history left out.
type readDay struct {
	day  nytime.Date
	read int64
}

// readValPrices reads into out what the store holds of the daily prices of
// each of tickers, in order: each one's reads, its candles as its basis
// read served them, the sets of figures of each day that has had more
// than one, and how its closes changed from each answered read that kept
// candles to the next.
func readValPrices(w *wtx, tickers []string, out map[string]*ValPrices) error {
	if len(tickers) == 0 {
		return nil
	}
	listed := mustJSON(tickers)
	for _, t := range tickers {
		out[t] = &ValPrices{}
	}
	answered := map[string][]valPriceRead{}
	if err := queryEach(w, func(rows *sql.Rows) error {
		var x valPriceRead
		var symbol, sent, at string
		var status sql.NullInt64
		var answeredSymbol sql.NullString
		var empty sql.NullBool
		if err := rows.Scan(&x.id, &symbol, &x.First, &x.Last, &sent, &at, &x.Outcome, &status, &answeredSymbol, &empty, &x.Candles); err != nil {
			return err
		}
		var err error
		if x.SentAt, err = parseInstant(sent); err != nil {
			return err
		}
		if x.AnsweredAt, err = parseInstant(at); err != nil {
			return err
		}
		x.Ref, x.HTTPStatus, x.AnsweredSymbol, x.Empty = fmt.Sprintf("P%d", x.id), int(status.Int64), answeredSymbol.String, empty.Bool
		v := out[symbol]
		v.Reads = append(v.Reads, x.ValPriceRead)
		if x.Outcome == "answered" && x.Candles > 0 {
			v.Basis = x.ValPriceRead
			answered[symbol] = append(answered[symbol], x)
		}
		return nil
	}, `SELECT price_read_id, symbol, first_day, last_day, sent_at, answered_at, outcome, http_status, answered_symbol, empty, candles
		FROM price_read WHERE symbol IN (SELECT value FROM json_each(?)) ORDER BY symbol, answered_at, price_read_id`, listed); err != nil {
		return err
	}
	if err := queryEach(w, func(rows *sql.Rows) error {
		var symbol string
		b, err := scanPriceBar(rows, &symbol)
		out[symbol].Bars = append(out[symbol].Bars, b)
		return err
	}, `SELECT symbol, day, open, high, low, close, volume, stamp_ms FROM prices
		WHERE symbol IN (SELECT value FROM json_each(?)) ORDER BY symbol, day`, listed); err != nil {
		return err
	}
	versions := map[string]map[nytime.Date][]barVersion{}
	if err := queryEach(w, func(rows *sql.Rows) error {
		var symbol, at string
		var read int64
		b, err := scanPriceBar(rows, &symbol, &read, &at)
		if err != nil {
			return err
		}
		r := ValBarRevision{PriceBar: b, Read: fmt.Sprintf("P%d", read)}
		if r.AnsweredAt, err = parseInstant(at); err != nil {
			return err
		}
		out[symbol].Revisions = append(out[symbol].Revisions, r)
		if versions[symbol] == nil {
			versions[symbol] = map[nytime.Date][]barVersion{}
		}
		versions[symbol][b.Day] = append(versions[symbol][b.Day], barVersion{read: read, close: b.Close})
		return nil
	}, `SELECT v.symbol, v.read_id, r.answered_at, v.day, v.open, v.high, v.low, v.close, v.volume, v.stamp_ms
		FROM price_bar v JOIN price_read r ON r.price_read_id = v.read_id
		WHERE v.symbol IN (SELECT value FROM json_each(?))
		  AND EXISTS (SELECT 1 FROM price_bar o WHERE o.symbol = v.symbol AND o.day = v.day AND o.read_id <> v.read_id)
		ORDER BY v.symbol, v.day, v.read_id`, listed); err != nil {
		return err
	}
	absent := map[string]map[readDay]bool{}
	if err := queryEach(w, func(rows *sql.Rows) error {
		var symbol string
		var d readDay
		err := rows.Scan(&symbol, &d.day, &d.read)
		if absent[symbol] == nil {
			absent[symbol] = map[readDay]bool{}
		}
		absent[symbol][d] = true
		return err
	}, `SELECT symbol, day, read_id FROM price_absent WHERE symbol IN (SELECT value FROM json_each(?))`, listed); err != nil {
		return err
	}
	for _, t := range tickers {
		var err error
		if out[t].Adjustments, err = priceAdjustments(w, t, answered[t], versions[t], absent[t]); err != nil {
			return err
		}
	}
	return nil
}

// priceAdjustments returns how symbol's closes changed from each of reads,
// its answered reads that kept candles in order, to the next: what
// CompareCloses gives of the candles that each served. A close changes
// between two reads only on a day that has had more than one set of
// figures, one of them first served by a read numbered between the two,
// so the candles of both are read only when such a day's close differs:
// versions are each such day's sets of figures, in order of read, and
// absent the days that each read left out.
func priceAdjustments(w *wtx, symbol string, reads []valPriceRead, versions map[nytime.Date][]barVersion, absent map[readDay]bool) ([]ValPriceAdjustment, error) {
	firsts := map[int64][]nytime.Date{}
	for day, vs := range versions {
		for _, v := range vs {
			firsts[v.read] = append(firsts[v.read], day)
		}
	}
	numbers := slices.Sorted(maps.Keys(firsts))
	// served returns the close that read x served of day, and whether it
	// served one.
	served := func(x valPriceRead, day nytime.Date) (float64, bool) {
		if day < x.First || day > x.Last || absent[readDay{day, x.id}] {
			return 0, false
		}
		vs := versions[day]
		i, _ := slices.BinarySearchFunc(vs, x.id+1, func(v barVersion, n int64) int { return cmp.Compare(v.read, n) })
		if i == 0 || math.IsNaN(vs[i-1].close) {
			return 0, false
		}
		return vs[i-1].close, true
	}
	var out []ValPriceAdjustment
	for i := 1; i < len(reads); i++ {
		older, newer := reads[i-1], reads[i]
		lo, hi := min(older.id, newer.id), max(older.id, newer.id)
		from, _ := slices.BinarySearch(numbers, lo+1)
		changed := false
		for _, n := range numbers[from:] {
			if n > hi || changed {
				break
			}
			for _, day := range firsts[n] {
				a, okA := served(older, day)
				b, okB := served(newer, day)
				if okA && okB && a != b {
					changed = true
					break
				}
			}
		}
		if !changed {
			continue
		}
		before, err := servedBars(w, symbol, older.First, older.Last, older.id)
		if err != nil {
			return nil, err
		}
		after, err := servedBars(w, symbol, newer.First, newer.Last, newer.id)
		if err != nil {
			return nil, err
		}
		for _, a := range CompareCloses(before, after) {
			out = append(out, ValPriceAdjustment{Older: older.Ref, Newer: newer.Ref, PriceAdjustment: a})
		}
	}
	return out, nil
}
