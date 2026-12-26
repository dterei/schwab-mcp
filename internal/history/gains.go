package history

import (
	"cmp"
	"context"
	"database/sql"
	"slices"
	"strings"

	"github.com/dterei/schwab-mcp/internal/nytime"
)

// The realized gains of accounts over a period, from the closed lots of
// their Realized Gain/Loss exports (docs/store.md "Realized gains").

// Gains are the figures of a group of lots: how many there are, how many of
// them have no known gain, and the sums of the others. Gain is Proceeds less
// Cost plus DisallowedLoss.
type Gains struct {
	Lots, NotKnown                       int
	Proceeds, Cost, DisallowedLoss, Gain Sum
}

func (g *Gains) add(o Gains) {
	g.Lots, g.NotKnown = g.Lots+o.Lots, g.NotKnown+o.NotKnown
	g.Proceeds.add(o.Proceeds)
	g.Cost.add(o.Cost)
	g.DisallowedLoss.add(o.DisallowedLoss)
	g.Gain.add(o.Gain)
}

func (g *Gains) settle(whole bool) {
	for _, s := range []*Sum{&g.Proceeds, &g.Cost, &g.DisallowedLoss, &g.Gain} {
		s.settle(whole)
	}
}

// A GainsReport is the realized gains of the lots that accounts closed over
// days: by account, by term, by symbol, the largest gain first, whatever its
// sign, and in total.
type GainsReport struct {
	From, To       nytime.Date
	Accounts       []GainsAccount
	Terms, Symbols []GainsGroup
	Total          Gains
	Warnings       []ReportWarning
}

// A GainsAccount is an account's gains.
type GainsAccount struct {
	ID            int64
	Masked, Label string
	Gains
}

// A GainsGroup is the gains of a term, short, long or not_said, or of a
// symbol: an option's is its underlying's, and "" that of the lots that name
// none.
type GainsGroup struct {
	Name string
	Gains
}

// Gains returns the realized gains of the accounts and days of q, which
// Period settles, in one read.
func (s *Store) Gains(ctx context.Context, q ReportQuery) (out *GainsReport, err error) {
	err = s.withRead(ctx, func(r *rtx) error { out, err = readGains(r, q); return err })
	return out, err
}

// Gains returns the realized gains of the accounts and days of q as
// Store.Gains does.
func (r *Reader) Gains(ctx context.Context, q ReportQuery) (out *GainsReport, err error) {
	err = r.read(ctx, func(t *rtx) error { out, err = readGains(t, q); return err })
	return out, err
}

// A gainsInput is what a report of gains reads of the store.
type gainsInput struct {
	*reportInput
	lots  []gainsLot
	files map[int64][]*gainsFile // each account's exports
	// effects are the position effects, CLOSING or OPENING, of the rows whose
	// legs say one: CLOSING when both do.
	effects map[portableKey]string
}

// A gainsLot is a closed lot, as the newest export that has it shows it.
type gainsLot struct {
	account                int64
	file                   *gainsFile // the export
	ref, symbol, key, term string
	closed                 nytime.Date
	washSale               bool
	// gain is the export's own, which none of the sums takes.
	proceeds, cost, disallowed, gain *int64
	unsure                           bool // exports disagree on what it is a lot of
}

// A gainsFile is a Realized Gain/Loss export.
type gainsFile struct {
	id       int64
	ref      string
	at       string      // when it was exported or, if it does not say, imported
	from, to nytime.Date // the days that it covers, "" for none
	undated  bool        // it has a lot without a closed date
	shares   map[symbolDay]closedShares
}

type symbolDay struct {
	symbol string
	day    nytime.Date
}

// closedShares are how many shares of a symbol an export has closed on a
// day, not known when it has a lot whose quantity could not be read.
type closedShares struct {
	micros  int64
	unknown bool
}

func readGains(r *rtx, q ReportQuery) (*GainsReport, error) {
	report, err := readReport(r, q)
	if err != nil {
		return nil, err
	}
	in := &gainsInput{reportInput: report, files: map[int64][]*gainsFile{}, effects: map[portableKey]string{}}
	w, files := reader(r), map[int64]*gainsFile{}
	if err := queryEach(w, func(rows *sql.Rows) error {
		f, account := &gainsFile{shares: map[symbolDay]closedShares{}}, int64(0)
		err := rows.Scan(&account, &f.id, &f.ref, &f.at, &f.from, &f.to, &f.undated)
		files[f.id], in.files[account] = f, append(in.files[account], f)
		return err
	}, `SELECT d.account_id, d.file_id, d.ref, coalesce(d.exported_at, f.imported_at), coalesce(d.covers_from, ''), coalesce(d.covers_to, ''),
			EXISTS (SELECT 1 FROM flag x WHERE x.file_id = d.file_id AND x.code = 'undated_rows')
		FROM file_fields d JOIN import_file f ON f.file_id = d.file_id
		WHERE f.kind = 'realized_csv' AND d.forgotten = 0 AND d.account_id IS NOT NULL ORDER BY d.ref`); err != nil {
		return nil, err
	}
	if err := queryEach(w, func(rows *sql.Rows) error {
		var l gainsLot
		var file int64
		var quantity *int64
		var shown bool
		if err := rows.Scan(&l.account, &file, &l.ref, &shown, &l.symbol, &l.key, &l.term, &l.closed, &quantity, &l.washSale,
			&l.proceeds, &l.cost, &l.disallowed, &l.gain, &l.unsure); err != nil {
			return err
		}
		l.file = files[file]
		l.file.addLot(l.symbol, l.closed, quantity)
		if shown {
			in.lots = append(in.lots, l)
		}
		return nil
	}, `SELECT l.account_id, r.file_id, l.ref, r.row_id = l.shown_row_id, r.symbol, coalesce(s.canonical_key, ''), coalesce(r.term, ''),
			r.closed_date, r.quantity_micros, coalesce(r.wash_sale, 0), r.proceeds_cents, r.cost_basis_cents, r.disallowed_loss_cents,
			r.gain_cents, EXISTS (SELECT 1 FROM flag x WHERE x.lot_id = l.lot_id AND x.code IN ('split_by_security', 'symbol_unsure'))
		FROM realized_row r JOIN lot_member m ON m.row_id = r.row_id JOIN realized_lot l ON l.lot_id = m.lot_id
		LEFT JOIN security s ON s.security_id = l.security_id
		WHERE r.closed_date BETWEEN ? AND ? AND l.account_id IN (SELECT value FROM json_each(?)) ORDER BY r.closed_date, l.ref`,
		string(q.From), string(q.To), in.ids()); err != nil {
		return nil, err
	}
	if err := queryEach(w, func(rows *sql.Rows) error {
		var k portableKey
		var effect string
		err := rows.Scan(&k.account, &k.ref, &effect)
		in.effects[k] = effect
		return err
	}, `SELECT account_id, ref, min(position_effect) FROM legs WHERE position_effect IN ('CLOSING', 'OPENING')
		AND day BETWEEN ? AND ? GROUP BY account_id, ref`, string(q.From), string(q.To)); err != nil {
		return nil, err
	}
	return gainsOf(in), nil
}

// addLot adds the shares of a lot to those that f has closed, nil when they
// could not be read.
func (f *gainsFile) addLot(symbol string, day nytime.Date, quantity *int64) {
	k := symbolDay{fineSymbol(symbol), day}
	s := f.shares[k]
	if quantity == nil {
		s.unknown = true
	} else {
		s.micros += *quantity
	}
	f.shares[k] = s
}

// gainsOf makes the report of what was read: it sums the lots, and says of
// each group whether its sums are 0 or not known when it has no lot of a
// known gain.
func gainsOf(in *gainsInput) *GainsReport {
	out := &GainsReport{From: in.From, To: in.To}
	if len(in.accounts) == 0 {
		out.Total.settle(false)
		out.Warnings = []ReportWarning{noAccount}
		return out
	}
	sums := sumGains(in)
	whole := true // no account may lack a lot
	for _, a := range in.accounts {
		warnings := in.missingLots(a)
		held := warnings == nil
		for _, f := range in.files[a.id] {
			if f.undated && (f.from == "" || f.from <= in.To && in.From <= f.to) {
				held = false
				sums.doubts.add(a.id, "undated_rows", f.ref)
			}
		}
		gains := sums.accounts[a.id]
		gains.settle(held)
		out.Accounts = append(out.Accounts, GainsAccount{ID: a.id, Masked: a.masked, Label: a.label, Gains: gains})
		out.Warnings = slices.Concat(out.Warnings, warnings, sums.doubts.warnings(a, gainsDoubts))
		whole = whole && held
	}
	for _, term := range []string{"short", "long", "not_said"} {
		if gains, ok := sums.terms[term]; ok {
			gains.settle(whole)
			out.Terms = append(out.Terms, GainsGroup{term, gains})
		}
	}
	for symbol, gains := range sums.symbols {
		gains.settle(whole)
		out.Symbols = append(out.Symbols, GainsGroup{symbol, gains})
	}
	slices.SortFunc(out.Symbols, func(a, b GainsGroup) int {
		return cmp.Or(cmp.Compare(abs(b.Gain.cents), abs(a.Gain.cents)), cmp.Compare(a.Name, b.Name))
	})
	out.Total = sums.total
	out.Total.settle(whole)
	return out
}

// gainsSums are the lots of a report, summed by group, and those in doubt.
type gainsSums struct {
	accounts       map[int64]Gains
	terms, symbols map[string]Gains
	total          Gains
	doubts         doubts
}

// sumGains sums the lots of in, and finds those in doubt.
func sumGains(in *gainsInput) *gainsSums {
	out := &gainsSums{accounts: map[int64]Gains{}, terms: map[string]Gains{}, symbols: map[string]Gains{}, doubts: doubts{}}
	for _, l := range in.lots {
		lacked, restated := l.inNewer(in.files[l.account])
		if restated {
			continue
		}
		row := gainsOfLot(&l)
		known := row.NotKnown == 0
		var money []namedCents
		if l.proceeds != nil {
			money = append(money, namedCents{"proceeds", *l.proceeds})
		}
		if known {
			money = append(money, namedCents{"gain", row.Gain.cents})
		}
		doubt := func(code string, is bool) {
			if is {
				out.doubts.add(l.account, code, l.ref, money...)
			}
		}
		doubt("no_gain", !known)
		doubt("not_in_newer", lacked)
		doubt("sources_differ", l.unsure)
		// An export writes the gain of a wash sale with the disallowed loss or without it.
		doubt("gain_differs", known && l.gain != nil && *l.gain != row.Gain.cents && *l.gain != row.Gain.cents-row.DisallowedLoss.cents)
		out.total.add(row)
		addGains(out.accounts, l.account, row)
		addGains(out.terms, termOf(l.term), row)
		addGains(out.symbols, in.underlying(l.key, l.symbol), row)
	}
	return out
}

func addGains[K comparable](groups map[K]Gains, k K, row Gains) {
	g := groups[k]
	g.add(row)
	groups[k] = g
}

// termOf returns the term that an export says, such as Short Term.
func termOf(text string) string {
	for _, term := range []string{"short", "long"} {
		if strings.HasPrefix(strings.ToLower(text), term) {
			return term
		}
	}
	return "not_said"
}

// inNewer compares the lot with the exports among files, its account's, that
// are newer (shown) than the one that shows it, and so lack it: lacked says
// that one of them covers its day, or has a lot of its symbol closed on it, as
// one made or cut on that day may, and restated that one has as many shares of
// its symbol closed on that day as the lot's own, as when a wash sale splits a
// lot, so that the lots of that one stand for it.
func (l *gainsLot) inNewer(files []*gainsFile) (lacked, restated bool) {
	k := symbolDay{fineSymbol(l.symbol), l.closed}
	its := l.file.shares[k]
	for _, f := range files {
		if cmp.Or(cmp.Compare(f.at, l.file.at), cmp.Compare(f.id, l.file.id)) <= 0 {
			continue
		}
		s, ok := f.shares[k]
		lacked = lacked || ok || f.from <= l.closed && l.closed <= f.to
		restated = restated || ok && s == its && !s.unknown
	}
	return lacked, restated
}

// gainsOfLot returns what a lot adds to each figure. Its gain is what Form
// 8949 gives, proceeds less cost plus the loss that a wash sale disallows,
// however the export writes its own. It is not known without proceeds or a
// cost, or when a wash sale at a loss does not say how much is disallowed,
// or says more than the loss.
func gainsOfLot(l *gainsLot) Gains {
	waits := Sum{waits: true}
	unknown := Gains{Lots: 1, NotKnown: 1, Proceeds: waits, Cost: waits, DisallowedLoss: waits, Gain: waits}
	if l.proceeds == nil || l.cost == nil {
		return unknown
	}
	loss, disallowed := max(*l.cost-*l.proceeds, 0), l.disallowed
	if disallowed == nil {
		if l.washSale && loss > 0 {
			return unknown
		}
		disallowed = new(int64)
	}
	if *disallowed < 0 || *disallowed > loss {
		return unknown
	}
	of := func(cents int64) Sum { return Sum{cents: cents, added: true} }
	return Gains{
		Lots: 1, Proceeds: of(*l.proceeds), Cost: of(*l.cost), DisallowedLoss: of(*disallowed), Gain: of(*l.proceeds - *l.cost + *disallowed),
	}
}

// missingLots returns the warnings of a's days that may lack lots: those
// that no Realized Gain/Loss export covers, but for a run of them that the
// ledger holds whole and on which no holding closed: an export of just such a
// run has no lot, so covers none of it and could not settle the warning.
func (in *gainsInput) missingLots(a reportAccount) (warnings []ReportWarning) {
	for _, gap := range coverageGaps(in.coverage, a.id, a.from, min(a.to, in.To), "realized") {
		whole := coverageGaps(in.coverage, a.id, gap[0], min(shiftDay(gap[1], lateDays), a.to), "api", "file") == nil &&
			!slices.ContainsFunc(in.undated[a.id], func(f undatedFile) bool { return f.days[0] <= gap[1] && gap[0] <= f.days[1] })
		if whole && !slices.ContainsFunc(in.rows, func(x LedgerRow) bool {
			return x.AccountID == a.id && gap[0] <= x.Day && x.Day <= gap[1] && closes(&x, in.action(&x), in.effects[portableKey{a.id, x.Ref}])
		}) {
			continue
		}
		warnings = append(warnings, notWhole(a, gap, "no Realized Gain/Loss export covers %s to %s, when holdings may have closed, so "+
			"lots may be missing: export the Lot Details of those days, or of a longer period if they have none, then schwabtx import FILE"))
	}
	return warnings
}

// closes reports whether a row closes a holding, given the position effect
// that its legs say and the Action of its History row (reportInput.action),
// "" for none: a sale may open one, and a purchase, an expiration or cash in
// lieu of shares close one. So may a row booked other that moves cash for a
// security, as a tender or an index option's assignment does, but not one of
// the family other, such as income on lent shares.
func closes(x *LedgerRow, action, effect string) bool {
	family := fileActions[action].family
	switch {
	case x.PairKind == "reversal" || family == "reversal":
		return false // a trade that was cancelled, or its cancel
	case effect != "":
		return effect == "CLOSING"
	case action == "sellshort" || action == "selltoopen":
		return false
	case action == "buytocover" || action == "buytoclose" || action == "selltoclose" || action == "expired" || family == "proceeds":
		return true
	}
	return x.Category == "sell" || x.Source == "api" && strings.HasPrefix(x.Description, "Removed due to Expiration") ||
		x.Category == "other" && family != "other" && x.SecurityKey != "" && x.AmountCents != nil && *x.AmountCents != 0
}

// gainsDoubts are what the warnings of lots say, in their order.
var gainsDoubts = []doubtText{
	{"undated_rows", "lots without a date, which may be of these days, so in no figure: export the file's days again, import that, " +
		"then schwabtx import -forget REF"},
	{"no_gain", "gain not known, so in no sum: the export lacks the proceeds, the cost or a wash sale's disallowed loss, or that loss " +
		"does not fit them"},
	{"not_in_newer", "counted, though a newer export of its day lacks it: export the days of each file that has it (schwabtx status REF " +
		"names them) again, import that, and if it lacks the lot too, schwabtx import -forget each of those files"},
	{"sources_differ", "counted, though your exports disagree about what it is a lot of (schwabtx status REF shows how)"},
	{"gain_differs", "counted at proceeds less cost plus the disallowed loss, though the export gives another gain (schwabtx status REF " +
		"shows it)"},
}
