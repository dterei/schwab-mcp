package history

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dterei/schwab-mcp/internal/mask"
)

// A Decision is one of yours, which the store adds to its log of them and
// never changes: the latest of a kind on a subject holds, and the value
// auto withdraws the ones before it. The derivation applies them after its
// rules (16 of the design).
type Decision struct {
	// Kind is what it decides:
	//
	//	category        an entry's category: one of the categories, or auto
	//	count           whether an entry counts: yes, no or auto; refused on a
	//	                file transaction linked to an API transaction
	//	pair            the entry an entry is paired with (its subject), none or auto
	//	match           the API transactions that a file transaction is, by
	//	                their subjects separated by commas; none, for none of
	//	                them, so that it counts from the file; or auto
	//	reject          an API transaction (its subject) that a file
	//	                transaction is not; auto withdraws every one before
	//	action          whether file transactions of an action that the API's
	//	                coverage holds out count: count, hold or auto
	//	entry_security  an entry's security: k:<key>, or auto
	//	security        that two keys name one security or two: same k:<key>,
	//	                differ k:<key>, or auto. On worthless:k:<key>, the
	//	                day from which the key's security was worth nothing,
	//	                as a delisted one that Schwab values at 0 may be, a
	//	                New York date (YYYY-MM-DD), or auto; the derivation
	//	                does not read it, and the valuation does
	//	account         an account's kind: kind=<text>, the text kept masked
	//	                (mask.Text); or auto. On acct:<account>:start, the
	//	                day it started, before which it held nothing, and on
	//	                acct:<account>:end, the day from which it held
	//	                nothing, each a New York date (YYYY-MM-DD), or auto;
	//	                the derivation reads neither, and the valuation both
	//	completeness    whether a file holds every type and symbol: complete,
	//	                filtered or auto; on `-json` output, filtered withdraws
	//	                the coverage its rows give
	//	file_account    the account a file is for: acct:<account>, or auto
	//	file_range      the days a file that states none covers:
	//	                <from>..<to> (YYYY-MM-DD), or auto
	//	forget          whether a file is set aside: yes or no
	Kind string
	// Subject is what it is about: an entry's subject (a:<account>:<activity
	// ID>, or a:<account>:~<time>.<digest> for one without an activity ID),
	// a row of a History file (c:<sha256 hex>:<ordinal>), which stands for
	// the file transaction that holds it, a file's (f:<sha256 hex>), a key's
	// (k:<key>, or worthless:k:<key> for the day from which its security
	// was worth nothing), an account's (acct:<account>, or
	// acct:<account>:start and acct:<account>:end for its start and end)
	// or an action's (action:<the action as a file writes it>, kept as its
	// letters and digits in lower case).
	Subject string
	Value   string
	// Note is yours to say why. It is kept masked (mask.Text), as all free
	// text is.
	Note string
}

// Decided says what a decision changed.
type Decided struct {
	// DecisionID is the decision's id in the log.
	DecisionID int64
	// Changes are the entries whose booking the decision changed, by
	// account and ref.
	Changes []EntryChange
}

// An EntryChange is an entry that a decision booked otherwise.
type EntryChange struct {
	AccountID     int64
	Ref           string
	Before, After EntryState
}

// An EntryState is how an entry is booked: its category and the rule that
// gave it (user for your decision), whether it counts and why, its pair,
// and its security by its key.
type EntryState struct {
	Category, CategoryRule string
	Counted                bool
	CountedWhy             string
	PairKind, PairRef      string
	SecurityKey            string
}

// decisionKinds are the kinds that Decide takes.
var decisionKinds = []string{
	"category", "count", "pair", "entry_security", "match", "reject", "action", "security", "account",
	"completeness", "file_account", "file_range", "forget",
}

// Decide records your decision d, once it has checked that its subject is
// in the store now and that its value is one its kind takes, and derives
// again what it bears on. A decision on an entry records the revision of
// the transaction it was made against, so that the entry is flagged
// stale_decision when what the rules read of the transaction changes.
func (s *Store) Decide(ctx context.Context, d Decision) (Decided, error) {
	out, err := s.DecideAll(ctx, []Decision{d})
	if err != nil {
		return Decided{}, err
	}
	return out[0], nil
}

// DecideAll records your decisions ds in one write, in their order, each
// as Decide records it: checked against the store as the ones before it
// left it, and derived before the next is checked; but an account's start
// and its end are each checked against the other as ds leave it, so that a
// pair of them holds in either order, as both moved past the end before,
// or both before the start before. When one is refused, none is recorded.
// Each Decided says what its decision changed after the ones before it.
func (s *Store) DecideAll(ctx context.Context, ds []Decision) ([]Decided, error) {
	ds = slices.Clone(ds)
	for i, d := range ds {
		if !slices.Contains(decisionKinds, d.Kind) {
			return nil, fmt.Errorf("schwabtx takes no decision of kind %q; it takes %s", mask.Text(d.Kind), strings.Join(decisionKinds, ", "))
		}
		if label, ok := strings.CutPrefix(d.Subject, "action:"); ok && d.Kind == "action" {
			ds[i].Subject = "action:" + normalAction(label)
		}
		// An account's kind is text of yours, kept masked, as a note is.
		if kind, ok := strings.CutPrefix(d.Value, "kind="); ok && d.Kind == "account" {
			ds[i].Value = "kind=" + mask.Text(kind)
		}
		if d.Kind == "match" {
			subjects := strings.Split(d.Value, ",")
			for j, s := range subjects {
				subjects[j] = strings.TrimSpace(s)
			}
			ds[i].Value = strings.Join(subjects, ",")
		}
	}
	op := "recording your decision"
	if len(ds) > 1 {
		op += "s"
	}
	var out []Decided
	err := s.withWrite(ctx, op, func(w *wtx) error {
		out = make([]Decided, len(ds))
		// A start or an end that is no day, or on a subject that is not
		// the store's (acct:01:start), is refused at its own check, and
		// leaves the other as the log does.
		w.lives = map[string]string{}
		for _, d := range ds {
			acct, side, life := strings.Cut(strings.TrimPrefix(d.Subject, "acct:"), ":")
			id, err := strconv.ParseInt(acct, 10, 64)
			if err == nil && life && d.Kind == "account" && d.Subject == lifeSubject(id, side) && (d.Value == "auto" || isDay(d.Value)) {
				w.lives[d.Subject] = d.Value
			}
		}
		before, err := entryStates(w)
		if err != nil {
			return err
		}
		for i, d := range ds {
			if before, err = decideOne(w, d, before, &out[i]); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// decideOne checks and records d, derives again what it bears on, and
// says in out what it changed of before, how every entry was booked;
// it returns how they are booked after.
func decideOne(w *wtx, d Decision, before map[entryKey]EntryState, out *Decided) (map[entryKey]EntryState, error) {
	basis, err := checkDecision(w, d)
	if err != nil {
		return nil, err
	}
	if err := w.tx.QueryRowContext(w.ctx, `INSERT INTO decision (made_at, kind, subject, value, basis, note)
		VALUES (?, ?, ?, ?, ?, ?) RETURNING decision_id`,
		instant(w.now), d.Kind, d.Subject, d.Value, basis, free(d.Note)).Scan(&out.DecisionID); err != nil {
		return nil, err
	}
	if err := w.derive(); err != nil {
		return nil, err
	}
	after, err := entryStates(w)
	if err != nil {
		return nil, err
	}
	for _, k := range slices.SortedFunc(maps.Keys(after), func(a, b entryKey) int {
		return cmp.Or(cmp.Compare(a.account, b.account), cmp.Compare(a.ref, b.ref))
	}) {
		if b, ok := before[k]; ok && b != after[k] {
			out.Changes = append(out.Changes, EntryChange{AccountID: k.account, Ref: k.ref, Before: b, After: after[k]})
		}
	}
	return after, nil
}

// entryStates reads how every entry is booked.
func entryStates(w *wtx) (map[entryKey]EntryState, error) {
	states := map[entryKey]EntryState{}
	err := queryEach(w, func(rows *sql.Rows) error {
		var k entryKey
		var st EntryState
		var pairKind, pairRef, key sql.NullString
		if err := rows.Scan(&k.account, &k.ref, &st.Category, &st.CategoryRule, &st.Counted, &st.CountedWhy,
			&pairKind, &pairRef, &key); err != nil {
			return err
		}
		st.PairKind, st.PairRef, st.SecurityKey = pairKind.String, pairRef.String, key.String
		states[k] = st
		return nil
	}, `SELECT e.account_id, e.ref, e.category, e.category_rule, e.counted, e.counted_why, e.pair_kind, p.ref,
		s.canonical_key FROM entry e LEFT JOIN entry p ON p.entry_id = e.pair_entry_id
		LEFT JOIN security s ON s.security_id = e.security_id`)
	return states, err
}

// checkDecision checks d against the store, touches what it bears on, and
// returns its basis: for a decision on an API entry, the revision of the
// transaction it is made against; for one on a file transaction, the rows
// it holds and the one it shows.
func checkDecision(w *wtx, d Decision) (sql.NullString, error) {
	var basis sql.NullString
	refuse := func(format string, args ...any) (sql.NullString, error) {
		return basis, fmt.Errorf(format, args...)
	}
	// refuseOr refuses, or returns err when the store could not say.
	refuseOr := func(err error, format string, args ...any) (sql.NullString, error) {
		if err != nil {
			return basis, err
		}
		return refuse(format, args...)
	}
	switch d.Kind {
	case "security":
		if subject, ok := strings.CutPrefix(d.Subject, worthlessPrefix); ok {
			// The derivation does not read the day from which a key's
			// security was worth nothing, so the decision groups no keys
			// and derives nothing again.
			return basis, checkWorthless(w, subject, d.Value)
		}
		key, _ := strings.CutPrefix(d.Subject, "k:")
		if ok, err := keyExists(w, key); err != nil || !ok || !strings.HasPrefix(d.Subject, "k:") {
			return refuseOr(err, "no instrument key %s in the store", keyRef(d.Subject))
		}
		if d.Value != "auto" {
			how, other, _ := strings.Cut(d.Value, " ")
			okey, isKey := strings.CutPrefix(other, "k:")
			if how != "same" && how != "differ" {
				return refuse("a security decision is same K…, differ K… or auto, not %q", mask.Text(d.Value))
			}
			if ok, err := keyExists(w, okey); err != nil || !ok || !isKey {
				return refuseOr(err, "no instrument key %s in the store", keyRef(other))
			}
			if okey == key {
				return refuse("%s cannot be decided %s itself", keyRef(d.Subject), how)
			}
		}
		w.regroup = true
		return basis, nil
	case "account":
		acct, side, life := strings.Cut(strings.TrimPrefix(d.Subject, "acct:"), ":")
		id, err := strconv.ParseInt(acct, 10, 64)
		if err != nil || !strings.HasPrefix(d.Subject, "acct:") {
			return refuse("no account %s in the store", mask.Text(d.Subject))
		}
		if life && side != "start" && side != "end" {
			return refuse("an account decision is on acct:<account>, or its start or end (acct:<account>:start, acct:<account>:end), not %q",
				mask.Text(d.Subject))
		}
		// Every reader matches the subject as the store writes it, so an
		// account written otherwise (acct:01, acct:+1) is none of its own.
		if ok, err := rowExists(w, "SELECT 1 FROM account WHERE account_id = ?", id); err != nil || !ok || acct != strconv.FormatInt(id, 10) {
			return refuseOr(err, "no account %s in the store", mask.Text("acct:"+acct))
		}
		if life {
			// The derivation does not read an account's start or end, so
			// it derives nothing again.
			return basis, checkAccountLife(w, id, side, d.Value)
		}
		if kind, ok := strings.CutPrefix(d.Value, "kind="); d.Value != "auto" && (!ok || strings.TrimSpace(kind) == "") {
			return refuse("an account decision is kind=TEXT or auto, not %q", mask.Text(d.Value))
		}
		w.touch(id)
		return basis, nil
	case "completeness", "file_account", "file_range", "forget":
		return basis, checkFileDecision(w, d)
	case "action":
		return basis, checkActionDecision(w, d)
	}
	if strings.HasPrefix(d.Subject, "c:") {
		return checkRowDecision(w, d)
	}
	if d.Kind == "match" || d.Kind == "reject" {
		return refuse("a %s decision is on a file transaction (C…), not %s", d.Kind, mask.Text(d.Subject))
	}
	// The rest are about an entry.
	var acct int64
	var txn sql.NullInt64
	var ref string
	err := w.tx.QueryRowContext(w.ctx, "SELECT account_id, txn_id, ref FROM entry WHERE subject = ?", d.Subject).Scan(&acct, &txn, &ref)
	if errors.Is(err, sql.ErrNoRows) {
		return refuse("no transaction %s in the store", d.Subject)
	}
	if err != nil {
		return basis, err
	}
	// An entry paired with this one, in another account, is derived again
	// when its pair changes (derive).
	w.touch(acct)
	switch d.Kind {
	case "category":
		if d.Value != "auto" && !slices.Contains(categories, d.Value) {
			return refuse("unknown category %q; one of %s, or auto", mask.Text(d.Value), strings.Join(categories, ", "))
		}
	case "count":
		if !slices.Contains([]string{"yes", "no", "auto"}, d.Value) {
			return refuse("a count decision is yes, no or auto, not %q", mask.Text(d.Value))
		}
	case "pair":
		if d.Value == "none" || d.Value == "auto" {
			break
		}
		other, err := partnerAccount(w, d.Value)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return refuse("no transaction %s in the store to pair %s with", d.Value, ref)
		case err != nil:
			return basis, err
		case d.Value == d.Subject:
			return refuse("%s cannot be paired with itself", ref)
		}
		w.touch(other)
	case "entry_security":
		if d.Value == "auto" {
			break
		}
		key, isKey := strings.CutPrefix(d.Value, "k:")
		if ok, err := keyExists(w, key); err != nil || !ok || !isKey {
			return refuseOr(err, "no instrument key %s in the store", keyRef(d.Value))
		}
	}
	if txn.Valid {
		var seq int
		if err := w.tx.QueryRowContext(w.ctx, "SELECT max(seq) FROM api_revision WHERE txn_id = ?", txn.Int64).Scan(&seq); err != nil {
			return basis, err
		}
		basis = sql.NullString{String: `{"seq":` + strconv.Itoa(seq) + `}`, Valid: true}
	}
	return basis, nil
}

// checkAccountLife checks your decision that the account of the id started
// or ended, as side says, on the day value, or that withdraws it (auto): a
// New York date, YYYY-MM-DD, which leaves the account's end after its
// start, as the decisions of the write leave the other (wtx.lives), or,
// when none of them is of it, as your latest decision of it says.
func checkAccountLife(w *wtx, id int64, side, value string) error {
	if value == "auto" {
		return nil
	}
	if !isDay(value) {
		return fmt.Errorf("an account's %s is a day, YYYY-MM-DD, or auto, not %q", side, mask.Text(value))
	}
	other := lifeSubject(id, map[string]string{"start": "end", "end": "start"}[side])
	then, ok := w.lives[other]
	var err error
	if !ok {
		err = w.tx.QueryRowContext(w.ctx, `SELECT value FROM decision WHERE kind = 'account' AND subject = ?
			ORDER BY decision_id DESC LIMIT 1`, other).Scan(&then)
	}
	switch {
	case errors.Is(err, sql.ErrNoRows) || err == nil && then == "auto":
		return nil
	case err != nil:
		return err
	}
	if side == "start" && value < then || side == "end" && value > then {
		return nil
	}
	label, err := accountLabel(w, id)
	if err != nil {
		return err
	}
	if side == "start" {
		return fmt.Errorf("%s ended on %s, by your decision, so it started before that day, not on %s", label, then, value)
	}
	return fmt.Errorf("%s started on %s, by your decision, so it ended after that day, not on %s", label, then, value)
}

// worthlessPrefix starts the subject of your decision that a key's
// security was worth nothing from a day: worthless:k:<key>. It comes
// before the key's own subject, k:<key>, not after it: a key may hold
// colons, as s:EQUITY:XYZ does, after a symbol that is Schwab's, so that
// k:<key>:worthless could be the subject of another key, <key>:worthless,
// on which a same or differ decision may be. Every same or differ decision
// is on a subject that starts k:, as checkDecision requires and
// loadKeyLinks reads, and none of these does.
const worthlessPrefix = "worthless:"

// checkWorthless checks your decision on subject, a key's, k:<key>, that
// the key's security was worth nothing from the day value, or that
// withdraws it (auto): the store holds the key, and value is a New York
// date, YYYY-MM-DD.
func checkWorthless(w *wtx, subject, value string) error {
	key, isKey := strings.CutPrefix(subject, "k:")
	if ok, err := keyExists(w, key); err != nil || !ok || !isKey {
		return cmp.Or(err, fmt.Errorf("no instrument key %s in the store", keyRef(subject)))
	}
	if value != "auto" && !isDay(value) {
		return fmt.Errorf("the day from which %s was worth nothing is a day, YYYY-MM-DD, or auto, not %q", keyRef(subject), mask.Text(value))
	}
	return nil
}

// lifeSubject returns the subject of your decision of the start or the end,
// as side says, of the account of the id: acct:<account>:start or
// acct:<account>:end.
func lifeSubject(id int64, side string) string {
	return "acct:" + strconv.FormatInt(id, 10) + ":" + side
}

// isDay reports whether value is a date, YYYY-MM-DD.
func isDay(value string) bool {
	d, err := time.Parse(time.DateOnly, value)
	return err == nil && d.Format(time.DateOnly) == value
}

// partnerAccount returns the account of the transaction that a pair
// decision's value names: an entry's subject, or a row of a History file,
// c:<sha256 hex>:<ordinal>, whose transaction the decision follows (13.7
// of the design); sql.ErrNoRows when the store holds neither.
func partnerAccount(w *wtx, value string) (int64, error) {
	var acct sql.NullInt64
	err := w.tx.QueryRowContext(w.ctx, `SELECT account_id FROM entry WHERE subject = ?1
		UNION ALL SELECT d.account_id FROM import_file f JOIN file_fields d ON d.file_id = f.file_id
		JOIN history_row r ON r.file_id = f.file_id
		WHERE substr(?1, 1, 2) = 'c:' AND substr(?1, 3, 64) = lower(hex(f.sha256)) AND ?1 = 'c:' || lower(hex(f.sha256)) || ':' || r.ordinal
		LIMIT 1`, value).Scan(&acct)
	if err == nil && !acct.Valid {
		err = sql.ErrNoRows
	}
	return acct.Int64, err
}

// keyExists reports whether the store holds key.
func keyExists(w *wtx, key string) (bool, error) {
	return rowExists(w, "SELECT 1 FROM instrument_key WHERE key = ?", key)
}

// rowExists reports whether query returns a row.
func rowExists(w *wtx, query string, args ...any) (bool, error) {
	var one int
	err := w.tx.QueryRowContext(w.ctx, query, args...).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// keyRef returns a key's subject, k:<key>, as its ref, K:<key>.
func keyRef(subject string) string {
	if key, ok := strings.CutPrefix(subject, "k:"); ok {
		return "K:" + key
	}
	return subject
}

// checkFileDecision checks a decision on a file, d, whose subject is
// f:<sha256 hex>, and marks the write to derive the files again: their
// accounts, and the account each is for.
func checkFileDecision(w *wtx, d Decision) error {
	var kind, ref string
	var acct sql.NullInt64
	var statedFrom, statedTo sql.NullString
	err := w.tx.QueryRowContext(w.ctx, `SELECT f.kind, d.ref, d.account_id, d.stated_from, d.stated_to
		FROM import_file f JOIN file_fields d ON d.file_id = f.file_id
		WHERE ? = 'f:' || lower(hex(f.sha256))`, d.Subject).Scan(&kind, &ref, &acct, &statedFrom, &statedTo)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("no file %s in the store", mask.Text(d.Subject))
	}
	if err != nil {
		return err
	}
	if kind == "api_json" && d.Kind != "completeness" {
		return fmt.Errorf("%s brought transactions from Schwab's API, which the store keeps; it is for no one account and cannot be set aside", ref)
	}
	switch d.Kind {
	case "completeness":
		if kind == "realized_csv" && d.Value != "auto" {
			return fmt.Errorf("%s is a Realized Gain/Loss export, which holds closed lots, not transactions of every type: "+
				"completeness is not said of it", ref)
		}
		allowed := []string{"complete", "filtered", "auto"}
		if kind == "api_json" {
			allowed = []string{"filtered", "auto"}
		}
		if !slices.Contains(allowed, d.Value) {
			return fmt.Errorf("a completeness decision on %s is %s, not %q", ref, strings.Join(allowed, ", "), mask.Text(d.Value))
		}
	case "file_account":
		if d.Value != "auto" {
			id, err := strconv.ParseInt(strings.TrimPrefix(d.Value, "acct:"), 10, 64)
			if !strings.HasPrefix(d.Value, "acct:") || err != nil {
				return fmt.Errorf("a file_account decision is acct:<account> or auto, not %q", mask.Text(d.Value))
			}
			if ok, err := rowExists(w, "SELECT 1 FROM account WHERE account_id = ?", id); err != nil || !ok {
				return cmp.Or(err, fmt.Errorf("no account A%d in the store", id))
			}
		}
	case "file_range":
		from, to, ok := strings.Cut(d.Value, "..")
		_, errFrom := time.Parse(time.DateOnly, from)
		_, errTo := time.Parse(time.DateOnly, to)
		if d.Value != "auto" && (!ok || errFrom != nil || errTo != nil || to < from) {
			return fmt.Errorf("a file_range decision is FROM..TO (YYYY-MM-DD, FROM not after TO) or auto, not %q", mask.Text(d.Value))
		}
		if d.Value != "auto" && statedFrom.Valid {
			return fmt.Errorf("%s states the dates it covers, %s to %s, which it keeps: -from and -to are for a file that states none",
				ref, statedFrom.String, statedTo.String)
		}
	case "forget":
		if d.Value != "yes" && d.Value != "no" {
			return fmt.Errorf("a forget decision is yes or no, not %q", mask.Text(d.Value))
		}
	}
	if acct.Valid {
		w.touch(acct.Int64)
	}
	if kind == "api_json" {
		return queryEach(w, func(rows *sql.Rows) error {
			var id int64
			err := rows.Scan(&id)
			w.touch(id)
			return err
		}, `SELECT DISTINCT r.account_id FROM api_read r JOIN import_file f ON f.file_id = r.file_id
			WHERE ? = 'f:' || lower(hex(f.sha256))`, d.Subject)
	}
	w.files = true
	return nil
}

// checkRowDecision checks a decision on a file transaction, d, whose
// subject is a row of a History file, c:<sha256 hex>:<ordinal>, and
// returns its basis: the rows of the transaction that holds the row now
// and the one it shows, each <sha256 hex>:<ordinal>, against which it goes
// stale. A row of a file set aside holds no transaction; a decision on it
// waits for one (13.7 of the design).
func checkRowDecision(w *wtx, d Decision) (sql.NullString, error) {
	var basis sql.NullString
	if !slices.Contains(decidedKinds, d.Kind) {
		return basis, fmt.Errorf("schwabtx takes no decision of kind %s on a file transaction", d.Kind)
	}
	var row int64
	var acct sql.NullInt64
	err := w.tx.QueryRowContext(w.ctx, `SELECT r.row_id, d.account_id FROM history_row r JOIN import_file f ON f.file_id = r.file_id
		JOIN file_fields d ON d.file_id = f.file_id WHERE ? = 'c:' || lower(hex(f.sha256)) || ':' || r.ordinal`, d.Subject).Scan(&row, &acct)
	if errors.Is(err, sql.ErrNoRows) {
		return basis, fmt.Errorf("no transaction %s in the store", mask.Text(d.Subject))
	}
	if err != nil {
		return basis, err
	}
	// The file transaction that holds the row now; a row of a file set
	// aside is in none.
	ref, txn := mask.Text(d.Subject), sql.NullInt64{}
	switch err := w.tx.QueryRowContext(w.ctx, `SELECT e.ref, e.csv_txn_id FROM csv_member m JOIN entry e ON e.csv_txn_id = m.csv_txn_id
		WHERE m.row_id = ?`, row).Scan(&ref, &txn); {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return basis, err
	}
	switch d.Kind {
	case "category":
		if d.Value != "auto" && !slices.Contains(categories, d.Value) {
			return basis, fmt.Errorf("unknown category %q; one of %s, or auto", mask.Text(d.Value), strings.Join(categories, ", "))
		}
	case "count":
		if !slices.Contains([]string{"yes", "no", "auto"}, d.Value) {
			return basis, fmt.Errorf("a count decision is yes, no or auto, not %q", mask.Text(d.Value))
		}
		var api string
		switch err := w.tx.QueryRowContext(w.ctx, `SELECT e.ref FROM match_member f JOIN match_member a ON a.match_id = f.match_id
			JOIN entry e ON e.txn_id = a.txn_id WHERE f.csv_txn_id = ? ORDER BY e.ref LIMIT 1`, txn).Scan(&api); {
		case err == nil && d.Value != "auto":
			return basis, fmt.Errorf("%s is linked to %s, whose record counts in its place; unlink it first: schwabtx edit %s -link none", ref, api, ref)
		case err != nil && !errors.Is(err, sql.ErrNoRows):
			return basis, err
		}
	case "match":
		if d.Value == "none" || d.Value == "auto" {
			break
		}
		var counted string
		switch err := w.tx.QueryRowContext(w.ctx, `SELECT value FROM decision WHERE kind = 'count' AND subject IN (
			SELECT 'c:' || lower(hex(f.sha256)) || ':' || r.ordinal FROM csv_member m JOIN history_row r ON r.row_id = m.row_id
			JOIN import_file f ON f.file_id = r.file_id WHERE m.csv_txn_id = ?) ORDER BY decision_id DESC LIMIT 1`, txn).Scan(&counted); {
		case err == nil && counted != "auto":
			return basis, fmt.Errorf("you decided whether %s counts, which keeps it out of matching; withdraw that first: schwabtx edit %s -count auto", ref, ref)
		case err != nil && !errors.Is(err, sql.ErrNoRows):
			return basis, err
		}
		for s := range strings.SplitSeq(d.Value, ",") {
			if err := checkLink(w, s, acct, ref, txn, true); err != nil {
				return basis, err
			}
		}
	case "reject":
		if d.Value != "auto" {
			if err := checkLink(w, d.Value, acct, ref, txn, false); err != nil {
				return basis, err
			}
		}
	case "pair":
		if d.Value != "none" && d.Value != "auto" {
			other, err := partnerAccount(w, d.Value)
			if err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return basis, fmt.Errorf("no transaction %s in the store to pair it with", mask.Text(d.Value))
				}
				return basis, err
			}
			w.touch(other)
		}
	case "entry_security":
		if d.Value != "auto" {
			key, isKey := strings.CutPrefix(d.Value, "k:")
			if ok, err := keyExists(w, key); err != nil || !ok || !isKey {
				if err != nil {
					return basis, err
				}
				return basis, fmt.Errorf("no instrument key %s in the store", keyRef(d.Value))
			}
		}
	}
	if acct.Valid {
		w.touch(acct.Int64)
	}
	var b struct {
		Shown string   `json:"shown"`
		Rows  []string `json:"rows"`
	}
	err = queryEach(w, func(rows *sql.Rows) error {
		var id string
		var shown bool
		err := rows.Scan(&id, &shown)
		b.Rows = append(b.Rows, id)
		if shown {
			b.Shown = id
		}
		return err
	}, `SELECT lower(hex(f.sha256)) || ':' || r.ordinal, r.row_id = c.shown_row_id FROM csv_member m
		JOIN csv_txn c ON c.csv_txn_id = m.csv_txn_id JOIN csv_member o ON o.csv_txn_id = c.csv_txn_id
		JOIN history_row r ON r.row_id = o.row_id JOIN import_file f ON f.file_id = r.file_id
		WHERE m.row_id = ? ORDER BY f.file_id, r.ordinal`, row)
	if err != nil || b.Shown == "" {
		return basis, err
	}
	j, err := json.Marshal(b)
	return sql.NullString{String: string(j), Valid: true}, err
}

// checkActionDecision checks a decision on an action, d, whose subject is
// action:<the action, normalized>, and marks every account with files for
// derivation.
func checkActionDecision(w *wtx, d Decision) error {
	action := strings.TrimPrefix(d.Subject, "action:")
	if !strings.HasPrefix(d.Subject, "action:") || action == "" {
		return fmt.Errorf("an action decision is on action:<the action, as a file writes it>, not %q", mask.Text(d.Subject))
	}
	if !slices.Contains([]string{"count", "hold", "auto"}, d.Value) {
		return fmt.Errorf("an action decision is count, hold or auto, not %q", mask.Text(d.Value))
	}
	if _, ok := fileActions[action]; !ok {
		seen := false
		if err := queryEach(w, func(rows *sql.Rows) error {
			var a string
			err := rows.Scan(&a)
			seen = seen || normalAction(a) == action
			return err
		}, "SELECT DISTINCT action FROM history_row"); err != nil {
			return err
		}
		if !seen {
			return fmt.Errorf("no file holds the action %q", mask.Text(action))
		}
	}
	ids, err := fileAccounts(w)
	for _, id := range ids {
		w.touch(id)
	}
	return err
}

// checkLink checks that subject names an API transaction of account acct,
// to which your decision links (link) or does not link the file
// transaction ref, whose row id in csv_txn is txn. A link to an API
// transaction that the store's own match gives another file transaction
// is refused, so that the other is not left out unawares.
func checkLink(w *wtx, subject string, acct sql.NullInt64, ref string, txn sql.NullInt64, link bool) error {
	var other int64
	var api string
	err := w.tx.QueryRowContext(w.ctx, "SELECT account_id, ref FROM entry WHERE subject = ? AND txn_id IS NOT NULL", subject).Scan(&other, &api)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("no API transaction %s in the store", mask.Text(subject))
	case err != nil:
		return err
	case !acct.Valid || other != acct.Int64:
		label, err := accountLabel(w, other)
		return cmp.Or(err, fmt.Errorf("%s is in another account (%s) than %s", api, label, ref))
	case !link:
		return nil
	}
	var method, by string
	err = w.tx.QueryRowContext(w.ctx, `SELECT m.method, e.ref FROM entry a JOIN match_member am ON am.txn_id = a.txn_id
		JOIN match m ON m.match_id = am.match_id JOIN match_member fm ON fm.match_id = m.match_id
		JOIN entry e ON e.csv_txn_id = fm.csv_txn_id
		WHERE a.subject = ? AND m.method <> 'user' AND fm.csv_txn_id IS NOT ? ORDER BY e.ref LIMIT 1`, subject, txn).Scan(&method, &by)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return err
	}
	return fmt.Errorf("%s is linked to %s by the store's own match (%s); link %s to it too (schwabtx edit %s -link %s), or keep them apart first (schwabtx edit %s -reject %s)",
		api, by, method, by, by, api, by, api)
}
