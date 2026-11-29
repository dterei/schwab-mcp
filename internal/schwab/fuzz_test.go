package schwab

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// fuzzRecord fuzzes the decoding of a record of type T from any bytes,
// starting from seeds, from the seeds that every record target has, and from
// a record of each shape of type T in the fixtures. It checks these
// properties, where a record's problems are its own and those of each record
// nested in it that decodes itself, an account's positions, at their paths
// within it:
//
//  1. Invalid JSON fails json.Unmarshal, and a direct UnmarshalJSON call
//     returns nil and gives a problem. Only this one is checked on invalid
//     JSON, where a problem can hold encoding/json's text by design.
//  2. Valid JSON never fails json.Unmarshal.
//  3. Raw is the bytes, without the white space around them, which JSON
//     allows to be only spaces, tabs and line ends, and a direct
//     UnmarshalJSON call, which gets the space too, gives the same record.
//  4. Two decodes are the same, which checks the walk's cache.
//  5. No record has a problem twice, and every problem's path is one of the
//     record's field paths, or "".
//  6. No problem holds encoding/json's own text, which reads differently on
//     each Go version.
//  7. Each record of a list of two copies is the record decoded alone.
//  8. A field that takes a number, string or boolean holds what
//     encoding/json makes of the last copy sent alone, or, where
//     encoding/json refuses it, zero with a problem at its path; sent once,
//     it has no problem, but that it is missing where it is zero. A time
//     holds what readTime reads, with its problem. An object or array sent
//     once is not missing, and is checked in the same way, at any depth.
//  9. A record without problems survives its own encoding: it decodes again
//     without problems and the same but for every Raw, and the encoding
//     holds only keys that Schwab sent. A chain's maps, which the record
//     holds in its own shape, are written back in Schwab's first.
func fuzzRecord[T any, PT interface {
	*T
	json.Unmarshaler
}](f *testing.F, seeds ...string,
) {
	for _, raw := range fixtureRecords(f)[reflect.TypeFor[T]()] {
		f.Add([]byte(raw))
	}
	for _, s := range slices.Concat(seeds, everyRecordSeeds) {
		f.Add([]byte(s))
	}
	paths := recordPaths(reflect.TypeFor[T]())
	f.Fuzz(func(t *testing.T, b []byte) {
		checkRecord[T, PT](t, b, paths)
	})
}

// jsonSpace is the white space that JSON allows around a value. Other white
// space, which bytes.TrimSpace would trim too, makes the bytes invalid JSON.
const jsonSpace = " \t\n\r"

// everyRecordSeeds are seeds of every record target: invalid JSON, for
// property 1 and for decode's fallback, "the JSON could not be read", which
// nothing else reaches; and JSON that is not an object.
var everyRecordSeeds = []string{
	`{"activityId":1,`, `{"activityId":1}}`, `{"activityId":1 "time":2}`,
	`null`, `5`, `"x"`, `[]`, `{}`,
}

// checkRecord checks the properties that fuzzRecord lists on a record of
// type T decoded from b, where isPath tells the record's field paths.
func checkRecord[T any, PT interface {
	*T
	json.Unmarshaler
}](t *testing.T, b []byte, isPath func(string) bool,
) {
	t.Helper()
	var rec T
	v := reflect.ValueOf(&rec).Elem()
	if !json.Valid(b) {
		if err := json.Unmarshal(b, PT(&rec)); err == nil {
			t.Fatalf("json.Unmarshal took invalid JSON %q", b)
		}
		if err := PT(&rec).UnmarshalJSON(b); err != nil || len(gatheredProblems(v)) == 0 {
			t.Fatalf("UnmarshalJSON(%q) = %v, with problems %q; want nil and a problem", b, err, gatheredProblems(v))
		}
		return
	}
	if err := json.Unmarshal(b, PT(&rec)); err != nil {
		t.Fatalf("json.Unmarshal(%q) failed: %v", b, err)
	}
	if raw, want := v.FieldByName("Raw").Bytes(), bytes.Trim(b, jsonSpace); !bytes.Equal(raw, want) {
		t.Fatalf("Raw is %q, want %q", raw, want)
	}
	var direct T
	if err := PT(&direct).UnmarshalJSON(b); err != nil || !reflect.DeepEqual(direct, rec) {
		t.Fatalf("UnmarshalJSON(%q) = %v, and\n got %+v\nwant %+v", b, err, direct, rec)
	}
	var again T
	if err := json.Unmarshal(b, PT(&again)); err != nil || !reflect.DeepEqual(again, rec) {
		t.Fatalf("a second decode of %q differs: %v\n got %+v\nwant %+v", b, err, again, rec)
	}

	recordsIn(v, "", func(path string, own []Problem) {
		for i, p := range own {
			if slices.Contains(own[:i], p) {
				t.Fatalf("the record at %q has the problem %q twice: %q", path, p, own)
			}
		}
	})
	ps := gatheredProblems(v)
	for _, p := range ps {
		if !isPath(p.Path) {
			t.Fatalf("%q has a problem at %q, which is no field's path: %q", b, p.Path, p)
		}
		if strings.HasPrefix(p.What, "the JSON could not be read") || strings.HasPrefix(p.What, "Schwab's value could not be read") {
			t.Fatalf("%q has a problem with encoding/json's text, which differs between Go versions: %q", b, p)
		}
	}

	list, err := decodeList[T]([]byte("[" + string(b) + " , " + string(b) + "]"))
	if err != nil || len(list) != 2 || !reflect.DeepEqual(list[0], rec) || !reflect.DeepEqual(list[1], rec) {
		t.Fatalf("in a list of two, %q decodes as %+v, %v; want %+v twice", b, list, err, rec)
	}

	if tb := bytes.TrimSpace(b); tb[0] == '{' {
		agreesWithJSON(t, tb, v, "", ps, false)
	}

	if len(ps) > 0 {
		return
	}
	enc, err := json.Marshal(PT(&rec))
	if err != nil {
		t.Fatalf("%q, without problems, does not encode: %v", b, err)
	}
	if holdsKeyed(reflect.TypeFor[T]()) {
		enc = inSchwabsShape(t, reflect.TypeFor[T](), enc)
	}
	var back T
	if err := json.Unmarshal(enc, PT(&back)); err != nil {
		t.Fatal(err)
	}
	bv := reflect.ValueOf(&back).Elem()
	if bps := gatheredProblems(bv); len(bps) > 0 {
		t.Fatalf("%q encodes as %s, which decodes with problems %q", b, enc, bps)
	}
	clearFields(v, "Raw")
	clearFields(bv, "Raw")
	if !reflect.DeepEqual(back, rec) {
		t.Fatalf("%q changed on the way through its encoding, %s:\n got %+v\nwant %+v", b, enc, back, rec)
	}
	var encoded, sent any
	if json.Unmarshal(enc, &encoded) != nil || json.Unmarshal(b, &sent) != nil {
		t.Fatalf("%q or its encoding %s does not decode as JSON", b, enc)
	}
	if key := keyNotSent(encoded, sent, ""); key != "" {
		t.Fatalf("the encoding of %q, %s, has %s, which Schwab did not send", b, enc, key)
	}
}

// holdsKeyed reports whether a record of type t holds a field of
// keyedType, at any depth.
func holdsKeyed(t reflect.Type) bool {
	seen := map[reflect.Type]bool{}
	reachable(t, seen)
	for typ := range seen {
		for f := range typ.Fields() {
			if f.Type == keyedType {
				return true
			}
		}
	}
	return false
}

// inSchwabsShape returns enc, the encoding of a record of type t, with its
// fields of keyedType written back in Schwab's shape, numbers as written.
func inSchwabsShape(t *testing.T, typ reflect.Type, enc []byte) []byte {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(enc))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(schwabShaped(typ, v))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// recordPaths returns whether a path is one that a problem of a record of
// type t may have: "", the record's own, or the path of a field that it
// holds, at any depth, matched as a Problem spells it. problems is the
// package's field, not Schwab's. It goes by the path, so that a type that
// holds itself, as an order holds orders, has paths of any depth.
func recordPaths(t reflect.Type) func(path string) bool {
	return func(path string) bool {
		if path == "" {
			return true
		}
		_, at, ok := fieldAt(t, strings.Split(path, "."))
		return ok && at == path
	}
}

// recordsIn calls fn with the problems of v, a record, and then of each
// record nested in it that decodes itself and has problems of its own, such
// as an account's positions, with the path of each within v.
func recordsIn(v reflect.Value, path string, fn func(path string, ps []Problem)) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			recordsIn(v.Elem(), path, fn)
		}
	case reflect.Slice:
		if v.Type() != rawType {
			for i := range v.Len() {
				recordsIn(v.Index(i), path, fn)
			}
		}
	case reflect.Struct:
		if v.Type() == timeType {
			return
		}
		if ps := v.FieldByName("Problems"); ps.IsValid() && ps.Type() == reflect.TypeFor[[]Problem]() {
			fn(path, ps.Interface().([]Problem))
		}
		for f := range v.Type().Fields() {
			if name := jsonName(f); name != "" && name != "problems" {
				recordsIn(v.FieldByIndex(f.Index), joinPath(path, name), fn)
			}
		}
	}
}

// gatheredProblems returns the problems of v, a record, and of each record
// nested in it, at their paths within v, each once, as a transaction gives
// the problems of its legs' instruments.
func gatheredProblems(v reflect.Value) []Problem {
	var all []Problem
	recordsIn(v, "", func(path string, ps []Problem) { all = within(all, path, ps) })
	return all
}

// clearFields sets every field of v, a record, with one of the names given,
// such as Raw, to its zero value, at any depth.
func clearFields(v reflect.Value, names ...string) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			clearFields(v.Elem(), names...)
		}
	case reflect.Slice:
		if v.Type() != rawType {
			for i := range v.Len() {
				clearFields(v.Index(i), names...)
			}
		}
	case reflect.Struct:
		if v.Type() == timeType {
			return
		}
		for f := range v.Type().Fields() {
			switch {
			case !f.IsExported():
			case slices.Contains(names, f.Name):
				v.FieldByIndex(f.Index).SetZero()
			default:
				clearFields(v.FieldByIndex(f.Index), names...)
			}
		}
	}
}

// jsonMembers returns the keys and values of the members of raw, a JSON
// object, in order, as encoding/json reads them.
func jsonMembers(raw []byte) (keys []string, values []json.RawMessage, ok bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, nil, false
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return nil, nil, false
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, nil, false
		}
		keys, values = append(keys, key.(string)), append(values, value)
	}
	return keys, values, true
}

// agreesWithJSON checks property 8 of fuzzRecord on raw, a JSON object, and
// v, the struct decoded from it, at path: each field, and the members that
// go to it, keys matched as encoding/json matches them. ps are the record's
// problems, gathered. In a list, where another element can have a problem
// at the same path, only the problems that a member must have are looked
// for. A key missing can be a problem of a field that encoding/json reads
// as zero, such as an activityId of 0.
func agreesWithJSON(t *testing.T, raw []byte, v reflect.Value, path string, ps []Problem, inList bool) {
	t.Helper()
	keys, values, ok := jsonMembers(raw)
	if !ok {
		t.Fatalf("%s is not an object", raw)
	}
	for f := range v.Type().Fields() {
		name := jsonName(f)
		if name == "" || name == "problems" {
			continue
		}
		var sent []int
		for i, k := range keys {
			if strings.EqualFold(k, name) {
				sent = append(sent, i)
			}
		}
		if len(sent) == 0 {
			continue
		}
		// The last copy counts. Of an object or array sent twice, what the
		// field holds is uncertain, and of a number, string or boolean, an
		// earlier copy of the wrong kind is a problem too.
		value := bytes.TrimSpace(values[sent[len(sent)-1]])
		once := len(sent) == 1
		at := joinPath(path, name)
		fv := v.FieldByIndex(f.Index)
		missing := Problem{Path: at, What: "missing, though Schwab sends it on every record of its kind"}
		switch ft := derefType(f.Type); {
		case f.Type == timeType:
			var tps []Problem
			want, _ := readTime(value, at, &tps)
			got := fv.Interface().(time.Time)
			if !got.Equal(want) || len(tps) > 0 && !slices.Contains(ps, tps[0]) ||
				len(tps) == 0 && once && !inList && string(value) != "null" && hasProblemAt(ps, at) {
				t.Fatalf("%s = %v, with problems %q; readTime reads %s as %v, %q", at, got, ps, value, want, tps)
			}
		case f.Type == dateType:
			// A day read by hand, as readDay reads it; sent once, it has no
			// problem, but that it is missing where it reads as none.
			var dps []Problem
			want, _ := readDay(value, at, &dps)
			got := fv.Interface().(Date)
			if got != want || len(dps) > 0 && !slices.Contains(ps, dps[0]) ||
				len(dps) == 0 && once && !inList && string(value) != "null" &&
					slices.ContainsFunc(ps, func(p Problem) bool { return p.Path == at && (p != missing || want != "") }) {
				t.Fatalf("%s = %q, with problems %q; readDay reads %s as %q, %q", at, got, ps, value, want, dps)
			}
		case ft.Kind() == reflect.Struct:
			if !once || value[0] != '{' {
				continue
			}
			if !inList && slices.Contains(ps, missing) {
				t.Fatalf("%s is missing, with problems %q, though Schwab sent %s", at, ps, value)
			}
			if fv.Kind() == reflect.Pointer {
				if fv.IsNil() {
					t.Fatalf("%s is nil, though Schwab sent %s", at, value)
				}
				fv = fv.Elem()
			}
			agreesWithJSON(t, value, fv, at, ps, inList)
		case f.Type == keyedType:
			// The record's problem covers a map that is not an object.
			if !once || value[0] != '{' {
				continue
			}
			if !inList && slices.Contains(ps, missing) {
				t.Fatalf("%s is missing, with problems %q, though Schwab sent %s", at, ps, value)
			}
			agreesWithKeyed(t, value, fv.Interface().([]OptionExpiration), at, ps)
		case ft.Kind() == reflect.Slice:
			if !once || value[0] != '[' {
				continue
			}
			if !inList && slices.Contains(ps, missing) {
				t.Fatalf("%s is missing, with problems %q, though Schwab sent %s", at, ps, value)
			}
			var elems []json.RawMessage
			if err := json.Unmarshal(value, &elems); err != nil || fv.Len() != len(elems) {
				t.Fatalf("%s holds %d elements, where Schwab sent %s", at, fv.Len(), value)
			}
			for i, e := range elems {
				if e = bytes.TrimSpace(e); e[0] == '{' && derefType(ft.Elem()).Kind() == reflect.Struct {
					agreesWithJSON(t, e, fv.Index(i), at, ps, true)
				}
			}
		default:
			want := reflect.New(f.Type)
			err := json.Unmarshal(value, want.Interface())
			switch {
			case string(value) == "null":
				if !fv.IsZero() {
					t.Fatalf("%s = %v, though Schwab sent null", at, fv)
				}
			case err != nil:
				if !fv.IsZero() || !hasProblemAt(ps, at) {
					t.Fatalf("%s = %v, with problems %q, where encoding/json refuses %s: %v", at, fv, ps, value, err)
				}
			case !reflect.DeepEqual(fv.Interface(), want.Elem().Interface()):
				t.Fatalf("%s = %#v, where encoding/json reads %s as %#v", at, fv.Interface(), value, want.Elem().Interface())
			case once && !inList && slices.ContainsFunc(ps, func(p Problem) bool { return p.Path == at && (p != missing || !fv.IsZero()) }):
				t.Fatalf("%s = %#v, with problems %q, though encoding/json reads %s", at, fv.Interface(), ps, value)
			}
		}
	}
}

// agreesWithKeyed checks property 8 of fuzzRecord on raw, a chain's map of
// contracts as Schwab sent it, an object, and exps, the field read from it,
// at path: each expiration and strike key that holds an object or an
// array, in the order sent, the last copy of a key in its place; and each
// contract, an object in a strike's array, against its JSON, as an
// element of a list.
func agreesWithKeyed(t *testing.T, raw []byte, exps []OptionExpiration, path string, ps []Problem) {
	t.Helper()
	ekeys, evalues := lastMembers(t, raw, '{')
	if got := keysOf(exps, func(e OptionExpiration) string { return e.Key }); !slices.Equal(got, ekeys) {
		t.Fatalf("%s holds the expirations %q, where Schwab sent %s", path, got, raw)
	}
	for i, e := range exps {
		skeys, svalues := lastMembers(t, evalues[i], '[')
		if got := keysOf(e.Strikes, func(s OptionStrike) string { return s.Key }); !slices.Equal(got, skeys) {
			t.Fatalf("%s's expiration %q holds the strikes %q, where Schwab sent %s", path, e.Key, got, evalues[i])
		}
		for j, st := range e.Strikes {
			var elems []json.RawMessage
			if err := json.Unmarshal(svalues[j], &elems); err != nil {
				t.Fatalf("%s's strike %q of %q is not an array: %s", path, st.Key, e.Key, svalues[j])
			}
			var contracts []json.RawMessage
			for _, c := range elems {
				if c = bytes.TrimSpace(c); c[0] == '{' {
					contracts = append(contracts, c)
				}
			}
			if len(st.Contracts) != len(contracts) {
				t.Fatalf("%s's strike %q of %q holds %d contracts, where Schwab sent %s", path, st.Key, e.Key, len(st.Contracts), svalues[j])
			}
			for k, c := range contracts {
				agreesWithJSON(t, c, reflect.ValueOf(&st.Contracts[k]).Elem(), path, ps, true)
			}
		}
	}
}

// lastMembers returns the keys and values of the members of raw, a JSON
// object, whose values open with kind, in the order sent, where a key sent
// again replaces its earlier copy, at its own place, or drops it, when its
// value does not open with kind.
func lastMembers(t *testing.T, raw []byte, kind byte) (keys []string, values []json.RawMessage) {
	t.Helper()
	ks, vs, ok := jsonMembers(raw)
	if !ok {
		t.Fatalf("%s is not an object", raw)
	}
	for i, k := range ks {
		if j := slices.Index(keys, k); j >= 0 {
			keys, values = slices.Delete(keys, j, j+1), slices.Delete(values, j, j+1)
		}
		if v := bytes.TrimSpace(vs[i]); v[0] == kind {
			keys, values = append(keys, k), append(values, v)
		}
	}
	return keys, values
}

// keysOf returns key of each of list, never nil.
func keysOf[E any](list []E, key func(E) string) []string {
	out := []string{}
	for _, e := range list {
		out = append(out, key(e))
	}
	return out
}

// hasProblemAt reports whether ps holds a problem at path.
func hasProblemAt(ps []Problem, path string) bool {
	return slices.ContainsFunc(ps, func(p Problem) bool { return p.Path == path })
}

// keyNotSent returns the path of a key in enc that sent lacks, where enc and
// sent are JSON decoded as any, keys matched as encoding/json matches them
// and arrays element by element, or "" for none.
func keyNotSent(enc, sent any, path string) string {
	switch e := enc.(type) {
	case map[string]any:
		s, _ := sent.(map[string]any)
		for k, x := range e {
			var match any
			found := false
			for sk, sx := range s {
				if strings.EqualFold(sk, k) {
					match, found = sx, true
				}
			}
			if !found {
				return joinPath(path, k)
			}
			if key := keyNotSent(x, match, joinPath(path, k)); key != "" {
				return key
			}
		}
	case []any:
		s, _ := sent.([]any)
		for i, x := range e {
			if i < len(s) {
				if key := keyNotSent(x, s[i], path); key != "" {
					return key
				}
			}
		}
	}
	return ""
}

// fixtureRecords returns the records that testdataRecords gives, one of
// each shape, for the fuzz targets' seeds. So every shape of record in the
// fixtures, a recording's included, is a seed, and CI, which runs only the
// seeds, checks the fuzz properties on each.
func fixtureRecords(tb testing.TB) map[reflect.Type][]json.RawMessage {
	tb.Helper()
	records := testdataRecords(tb)
	for typ, raws := range records {
		seen := map[string]bool{}
		var kept []json.RawMessage
		for _, raw := range raws {
			if shape := recordShape(raw); !seen[shape] {
				seen[shape] = true
				kept = append(kept, raw)
			}
		}
		records[typ] = kept
	}
	return records
}

// recordShape returns the shape of raw, a record: the paths of its keys at
// every depth, in lower case, each once, and which of them an object sends
// twice, as transaction.json sends an instrument's assetType.
func recordShape(raw []byte) string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	var paths []string
	var walk func(path string) error
	walk = func(path string) error {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		switch tok {
		case json.Delim('{'):
			keys := map[string]bool{}
			for dec.More() {
				k, err := dec.Token()
				if err != nil {
					return err
				}
				key := strings.ToLower(k.(string))
				at := joinPath(path, key)
				paths = append(paths, at)
				if keys[key] {
					paths = append(paths, at+" twice")
				}
				keys[key] = true
				if err := walk(at); err != nil {
					return err
				}
			}
		case json.Delim('['):
			for dec.More() {
				if err := walk(path); err != nil {
					return err
				}
			}
		default:
			return nil
		}
		_, err = dec.Token() // the end of the object or array
		return err
	}
	if walk("") != nil {
		return "not JSON"
	}
	slices.Sort(paths)
	return strings.Join(slices.Compact(paths), " ")
}

// A transaction decoded from any bytes has the properties fuzzRecord lists.
// The seeds hold an option's leg with a deliverable, the bodies of the
// lenient-decoding tests, and fixtures' records such as transaction.json,
// which sends an instrument's assetType twice.
func FuzzTransaction(f *testing.F) {
	option := `{"assetType":"OPTION","symbol":"X","expirationDate":"2025-03-21T04:00:00+0000",` +
		`"optionDeliverables":[{"deliverableUnits":100,"deliverable":{"assetType":"EQUITY","symbol":"A"}}]}`
	fuzzRecord[Transaction](f,
		baseTransaction,
		withKeys(baseTransaction, "transferItems", "["+baseLeg+","+withKeys(baseLeg, "instrument", option)+"]"),
		withKeys(baseTransaction, "transferItems", "["+withKeys(baseLeg, "instrument", `{"assetType":"OPTION","symbol":"X","optionDeliverables":[]}`)+"]"),
		withKeys(baseTransaction, "qualifiedDividend", "false", "orderId", "12345678901234", "settlementDate", `"2024-04-05"`),
		withKeys(baseTransaction, "time", `"0001-01-01T00:00:00Z"`, "settlementDate", `"0001-01-01T00:00:00Z"`),
		// TestDecodeLeniently's.
		withKeys(baseTransaction, "netAmount", `"12.5"`, "description", `"kept"`),
		withKeys(baseTransaction, "activityId", "1.0"),
		`{"description":"all there is"}`,
		withKeys(baseTransaction, "activityId", "null", "time", "null", "type", "null", "netAmount", "null", "transferItems", "null", "settlementDate", "null"),
		withKeys(baseTransaction, "activityId", "0", "type", `""`, "status", `""`),
		withKeys(baseTransaction, "time", `"2024-13-45"`),
		withKeys(baseTransaction, "time", "1712246167"),
		withKeys(baseTransaction, "transferItems", "["+
			withKeys(baseLeg, "instrument", `{"assetType":"OPTION","symbol":"X","expirationDate":"soon"}`, "amount", "2")+","+
			withKeys(baseLeg, "instrument", `{"assetType":"CURRENCY","symbol":"CURRENCY_USD","closingPrice":"x"}`, "amount", "3")+","+
			withKeys(baseLeg, "instrument", `{"assetType":"CURRENCY","symbol":"CURRENCY_USD","closingPrice":"y"}`, "cost", "")+"]"),
		withKeys(baseTransaction, "transferItems", "{}"),
		withKeys(baseTransaction, "netAmount", "1e400"),
		withKeys(baseTransaction, "activityId", "", "time", "", "ActivityId", "7", "Time", `"2024-04-04T15:56:07Z"`, "futureField", `{"a":[1]}`),
		// TestEveryMismatchIsNamed's.
		`{"TYPE":5,`+withKeys(baseTransaction, "subAccount", "", "SUBACCOUNT", "7", "qualifiedDividend", `"true"`,
			"transferItems", `[{"amount":"1","cost":true,"Price":{},"instrument":{"assetType":"EQUITY","symbol":"X","strikePrice":"9"}}]`)[1:],
		withKeys(baseTransaction, "transferItems", "["+baseLeg+",5]"),
		// TestDuplicateKeys's.
		`{"transferItems":[`+baseLeg+","+baseLeg+"],"+
			withKeys(baseTransaction, "transferItems", `[{"instrument":{"assetType":"EQUITY","symbol":"Y"},`+baseLeg[1:]+"]")[1:],
		`{"subAccount":5,"subAccount":true,`+baseTransaction[1:],
		`{"subAccount":null,`+baseTransaction[1:],
		`{"transferItems":5,`+withKeys(baseTransaction, "transferItems", "null", "type", `""`)[1:],
		withKeys(baseTransaction, "transferItems", "["+withKeys(baseLeg, "instrument", `{"assetType":"OPTION","symbol":"X",`+
			`"optionDeliverables":[{"deliverableUnits":100,"deliverable":{"assetType":"EQUITY","symbol":"A"},"deliverable":{"assetType":"EQUITY","symbol":"B"}}]}`)+"]"),
		// TestNullElements's.
		withKeys(baseTransaction, "transferItems", "["+baseLeg+",null,"+
			withKeys(baseLeg, "instrument", `{"assetType":"OPTION","symbol":"X","optionDeliverables":[null]}`, "cost", `"x"`)+"]"),
		// Keys escaped, which the walk unescapes to match them.
		strings.Replace(baseTransaction, `"activityId"`, `"\u0061ctivityId"`, 1),
		strings.Replace(baseTransaction, `"type"`, `"\u0074ype"`, 1),
		// A time that its offset takes past the year 9999, which no record
		// could encode.
		withKeys(baseTransaction, "time", `"9999-12-31T23:59:59-2359"`),
		// White space around, which Raw leaves out.
		" \t"+baseTransaction+"\r\n",
		// Schwab's own problems key, which no field takes.
		withKeys(baseTransaction, "problems", "5"),
		withKeys(baseTransaction, "problems", "[{}]"),
	)
}

// An account decoded from any bytes, with its positions, has the properties
// fuzzRecord lists.
func FuzzAccount(f *testing.F) {
	account := func(securities string) string { return `{"securitiesAccount":` + securities + "}" }
	badPrice := withKeys(basePosition, "averagePrice", `"x"`)
	fuzzRecord[Account](f,
		account(baseSecuritiesAccount),
		account(withKeys(baseSecuritiesAccount, "positions", "[]")),
		account(withKeys(baseSecuritiesAccount, "positions", "["+basePosition+"]")),
		// Two positions with the same problem, which the account's problems
		// hold once.
		account(withKeys(baseSecuritiesAccount, "positions", "["+badPrice+","+badPrice+"]")),
		// TestDecodeAccountLeniently's and TestDecodeOtherRecordsLeniently's.
		account(withKeys(baseSecuritiesAccount, "currentBalances", `{"isInCall":0,"cashBalance":12.5}`,
			"positions", "["+withKeys(basePosition, "marketValue", "")+","+withKeys(basePosition, "instrument", "null")+"]")),
		account(withKeys(baseSecuritiesAccount, "accountNumber", `""`)),
		// TestEveryMismatchIsNamed's.
		`{"securitiesAccount":`+withKeys(baseSecuritiesAccount, "isPortfolioMargin", "1", "currentBalances", "",
			"CurrentBalances", `{"IsInCall":0,"cashBalance":"x","liquidationValue":9}`)+`,"aggregatedBalance":{"liquidationValue":[1]}}`,
		`{"securitiesAccount":`+withKeys(baseSecuritiesAccount, "currentBalances", `"x"`)+`,"aggregatedBalance":5}`,
		// TestDuplicateKeys's.
		account(`{"type":"CASH","currentBalances":{"cashBalance":100,"liquidationValue":500},`+baseSecuritiesAccount[1:]),
		account(withKeys(baseSecuritiesAccount, "currentBalances", `{"cashBalance":1,"liquidationValue":"x","liquidationValue":5}`)),
		`{"securitiesAccount":`+baseSecuritiesAccount+`,"aggregatedBalance":5,"aggregatedBalance":null}`,
		account(`{"currentBalances":{"liquidationValue":7},"currentBalances":{"cashBalance":1},`+
			withKeys(baseSecuritiesAccount, "currentBalances", "null")[1:]),
		// TestNullElements's.
		account(withKeys(baseSecuritiesAccount, "positions", "["+basePosition+",null]")),
		strings.Replace(account(baseSecuritiesAccount), `"type"`, `"\u0074ype"`, 1),
		" "+account(baseSecuritiesAccount)+"\n",
		withKeys(account(baseSecuritiesAccount), "problems", "5"),
		withKeys(account(baseSecuritiesAccount), "problems", "[{}]"),
	)
}

// A position decoded from any bytes has the properties fuzzRecord lists.
func FuzzPosition(f *testing.F) {
	fuzzRecord[Position](f,
		basePosition,
		withKeys(basePosition, "instrument", `{"assetType":"OPTION","symbol":"XYZ   260320P00050000","putCall":"PUT","underlyingSymbol":"XYZ"}`),
		withKeys(basePosition, "marketValue", ""),
		withKeys(basePosition, "instrument", "null"),
		// TestDecodeOtherRecordsLeniently's and TestProblemsNamedOnce's.
		withKeys(basePosition, "instrument", `{"assetType":"","symbol":"X"}`, "longQuantity", `"1"`, "marketValue", `"x"`),
		withKeys(basePosition, "instrument", `"X"`),
		// TestDuplicateKeys's.
		basePosition[:len(basePosition)-1]+`,"averagePrice":"x"}`,
		basePosition[:len(basePosition)-1]+`,"averagePrice":null}`,
		`{"instrument":{"assetType":"OPTION","symbol":"Y","cusip":"1"},`+basePosition[1:],
		`{"instrument":5,"instrument":null,`+withKeys(basePosition, "instrument", "")[1:],
		`{"instrument":5,`+basePosition[1:],
		strings.Replace(basePosition, `"longQuantity"`, `"\u006congQuantity"`, 1),
		strings.Replace(basePosition, `"averagePrice"`, `"\u0061veragePrice"`, 1),
		" "+basePosition+"\n",
		withKeys(basePosition, "problems", "5"),
		withKeys(basePosition, "problems", "[{}]"),
	)
}

// FuzzOrder checks the properties above on an order. The seeds hold a
// leg with an option, an execution with its legs and a cancel, a bracket
// whose orders hold orders, nulls among them, and the fixtures' orders.
func FuzzOrder(f *testing.F) {
	leg := `{"orderLegType":"OPTION","legId":1,"instrument":{"assetType":"OPTION","symbol":"XYZ   260918C00050000",` +
		`"putCall":"CALL","optionDeliverables":[{"symbol":"XYZ","deliverableUnits":100.0}]},"instruction":"SELL_TO_CLOSE",` +
		`"positionEffect":"CLOSING","quantity":1.0}`
	fill := `{"activityType":"EXECUTION","activityId":91437825012,"executionType":"FILL","quantity":1.0,` +
		`"orderRemainingQuantity":0.0,"executionLegs":[{"legId":1,"price":3.12,"quantity":1.0,"mismarkedQuantity":0.0,` +
		`"instrumentId":219834765,"time":"2026-08-04T15:22:41+0000"}]}`
	fuzzRecord[Order](f,
		baseOrder,
		withKeys(baseOrder, "orderLegCollection", "["+leg+"]", "orderActivityCollection", "["+fill+"]",
			"price", "3.1", "quantity", "1.0", "cancelable", "false", "closeTime", `"2026-08-04T15:22:41+0000"`),
		withKeys(baseOrder, "orderActivityCollection", `[{"activityType":"EXECUTION","executionType":"CANCELED",`+
			`"executionLegs":[null,{"legId":1,"price":0.0,"quantity":1.0,"mismarkedQuantity":0.0,"instrumentId":1,"time":"soon"}]}]`),
		withKeys(baseOrder, "orderStrategyType", `"TRIGGER"`, "childOrderStrategies",
			"["+withKeys(baseOrder, "orderStrategyType", `"OCO"`, "childOrderStrategies", "["+baseOrder+","+withKeys(baseOrder, "status", "null")+"]")+"]"),
		withKeys(baseOrder, "childOrderStrategies", "[null,5]", "replacingOrderCollection", `"x"`),
		withKeys(baseOrder, "accountNumber", `"61803398"`, "orderId", "1.5", "enteredTime", "1712246167"),
		withKeys(baseOrder, "stopPrice", `"45"`, "cancelTime", `"2024-13-45"`, "tag", "7"),
	)
}

// An account number decoded from any bytes has the properties fuzzRecord
// lists.
func FuzzAccountNumber(f *testing.F) {
	fuzzRecord[AccountNumber](f,
		`{"accountNumber":"29470135","hashValue":"H"}`,
		`{"accountNumber":"","hashValue":""}`,
		`{"accountNumber":29470135,"hashValue":"H"}`,
		`{"AccountNumber":"1","accountNumber":"2","hashValue":"H"}`,
		`{"\u0061ccountNumber":"29470135","hashValue":"H"}`,
		" {\"accountNumber\":\"29470135\",\"hashValue\":\"H\"}\n",
		`{"accountNumber":"29470135","hashValue":"H","problems":5}`,
		`{"accountNumber":"29470135","hashValue":"H","problems":[{}]}`,
	)
}

// The user's preferences decoded from any bytes have the properties
// fuzzRecord lists.
func FuzzUserPreference(f *testing.F) {
	fuzzRecord[UserPreference](f,
		`{"accounts":[],"streamerInfo":[],"offers":[]}`,
		`{"accounts":[{"accountNumber":"1","primaryAccount":true,"type":"BROKERAGE","nickName":"A","displayAcctId":"...1",`+
			`"autoPositionEffect":false,"accountColor":"Green"}],"streamerInfo":[],"offers":[{"level2Permissions":false,"mktDataPermission":"NP"}]}`,
		// TestDecodeOtherRecordsLeniently's and TestNullElements's.
		`{"accounts":{},"offers":[{"level2Permissions":"yes"}]}`,
		`{"accounts":[null],"streamerInfo":[null],"offers":[null]}`,
		`{"\u0061ccounts":[],"streamerInfo":[],"offers":[]}`,
		"\t{\"accounts\":[],\"streamerInfo\":[],\"offers\":[]}\r\n",
		`{"accounts":[],"streamerInfo":[],"offers":[],"problems":5}`,
		`{"accounts":[],"streamerInfo":[],"offers":[],"problems":[{}]}`,
	)
}

// A quote decoded from any bytes, with its blocks, has the properties
// fuzzRecord lists. The seeds hold each block, the fundamental block's dates
// in both of Schwab's forms and of the wrong kinds, and the fixtures' quotes.
func FuzzQuote(f *testing.F) {
	fundamental := `{"avg10DaysVolume":3.01570298E8,"avg1YearVolume":0.0,"divAmount":1.0,"divFreq":4,"divPayAmount":0.25,` +
		`"divYield":0.5,"eps":6.13,"fundLeverageFactor":0.0,"peRatio":29.5,"divExDate":"2024-05-10T04:00:00Z",` +
		`"nextDivExDate":"2026-11-10T00:00:00Z"}`
	fuzzRecord[Quote](f,
		baseQuote,
		withKeys(baseQuote, "quote", `{"closePrice":1.5,"netChange":0.0,"securityStatus":"Normal","tradeTime":0,"lastPrice":1.5,"52WeekHigh":2}`,
			"reference", `{"description":"Apple Inc","exchange":"Q","exchangeName":"NASDAQ","cusip":"037833100"}`,
			"fundamental", fundamental,
			"regular", `{"regularMarketLastPrice":1,"regularMarketLastSize":2,"regularMarketNetChange":0,"regularMarketPercentChange":0,"regularMarketTradeTime":1}`,
			"extended", `{"quoteTime":1795654798123,"mark":1.5}`),
		withKeys(baseQuote, "fundamental", withKeys(fundamental, "divExDate", "5", "divPayDate", `"soon"`, "eps", `"x"`)),
		withKeys(baseQuote, "fundamental", `"x"`, "quote", "5", "reference", "[]"),
		withKeys(baseQuote, "fundamental", "null", "quote", "null"),
		`{"fundamental":{"eps":1},"fundamental":`+fundamental+","+baseQuote[1:],
		withKeys(baseQuote, "reference", `{"description":"AAPL 12/18/2026 200.00 C","exchange":"O","exchangeName":"OPR",`+
			`"expirationYear":2026,"expirationMonth":12,"expirationDay":18,"daysToExpiration":"23","lastTradingDay":1797642000000}`),
		withKeys(baseQuote, "ssid", "1.5", "realtime", `"true"`, "symbol", ""),
		strings.Replace(baseQuote, `"symbol"`, `"\u0073ymbol"`, 1),
		" "+baseQuote+"\n",
		withKeys(baseQuote, "problems", "5"),
		withKeys(baseQuote, "problems", "[{}]"),
	)
}

// A price history decoded from any bytes has the properties fuzzRecord
// lists.
func FuzzPriceHistory(f *testing.F) {
	candle := `{"open":1.5,"high":2,"low":1,"close":1.75,"volume":100,"datetime":1795154400000}`
	fuzzRecord[PriceHistory](f,
		basePriceHistory,
		withKeys(basePriceHistory, "candles", "["+candle+","+candle+"]", "empty", "false",
			"previousClose", "1.25", "previousCloseDate", "1794895200000.0"),
		withKeys(basePriceHistory, "candles", "["+withKeys(candle, "volume", "1.5e9", "datetime", `"x"`)+",null,5]"),
		withKeys(basePriceHistory, "previousCloseDate", `"2026-11-17"`, "symbol", `""`),
		withKeys(basePriceHistory, "candles", "{}"),
		" "+basePriceHistory+"\n",
		withKeys(basePriceHistory, "problems", "[{}]"),
	)
}

// An option chain decoded from any bytes, with its maps of contracts, has
// the properties fuzzRecord lists. The seeds hold maps in order and out of
// it, keys of every wrong form and sent twice, values and contracts of the
// wrong kinds, contracts that disagree with their keys, and the
// underlying's quote.
func FuzzOptionChain(f *testing.F) {
	put := withKeys(baseContract, "putCall", `"PUT"`, "symbol", `"AAPL  261218P00200000"`, "inTheMoney", "false")
	underlying := `{"symbol":"AAPL","description":"Apple Inc","change":1.89,"percentChange":0.81,"close":232.81,` +
		`"quoteTime":1794604799917,"tradeTime":1794604794834,"bid":234.6,"ask":234.75,"last":234.7,"mark":234.7,` +
		`"markChange":1.89,"markPercentChange":0.81,"bidSize":120,"askSize":200,"highPrice":235.42,"lowPrice":231.9,` +
		`"openPrice":232.95,"totalVolume":41876226,"exchangeName":"NASDAQ","fiftyTwoWeekHigh":260.1,"fiftyTwoWeekLow":169.21,` +
		`"delayed":false}`
	fuzzRecord[OptionChain](f,
		baseChain,
		withKeys(chainWith(`{"2026-12-18:35":{"200.0":[`+baseContract+`]}}`, `{"2026-12-18:35":{"200.0":[`+put+`]}}`), "underlying", underlying),
		chainWith(`{"2026-12-18:35":{"200.0":[`+baseContract+`,`+baseContract+`],"95.0":[]},"2026-11-20:7":{}}`, ""),
		chainWith(`{"x":5,"2026-12-18:35":{"y":[null,1,{}],"200.0":{}},"2026-12-18:35":{}}`, `[]`),
		chainWith(`{"2026-12-19:3":{"1e2":[`+withKeys(baseContract, "expirationDate", "5", "strikePrice", `"x"`, "breakEven", "null")+`]}}`, ""),
		withKeys(baseChain, "callExpDateMap", "", "putExpDateMap", "null", "underlying", `{"symbol":"AAPL","bid":"x"}`),
		`{"callExpDateMap":{},"CallExpDateMap":{"2026-12-18:35":{}},`+baseChain[1:],
		withKeys(baseChain, "dividendYield", "-1", "ethOptionEligible", "true", "hasBinaryOptions", `"no"`, "underlying", "null"),
		" "+baseChain+"\n",
		withKeys(baseChain, "problems", "[{}]"),
		chainWith(`[{}]`, `[5]`),
		chainWith(`{"2026-12-18:35":{"NaN":[],"200.0":[`+baseContract+`]}}`, ""),
		chainWith(`{"2026-12-18:35":{"6000.0":[`+withKeys(baseContract, "symbol", `"SPX   261218C06000000"`, "mark", "101.5",
			"delta", "0.52", "openInterest", "8817")+`,`+withKeys(baseContract, "symbol", `"SPXW  261218C06000000"`, "mark", "99.25",
			"delta", "0.5", "openInterest", "120")+`]}}`, ""),
	)
}

// dateType is the type of a day that a record reads by hand, as an
// instrument's fundamentals read their dates (readDay).
var dateType = reflect.TypeFor[Date]()

// An answer of instruments decoded from any bytes, with its instruments
// and their fundamental blocks, has the properties fuzzRecord lists. The
// seeds hold an empty answer and a bare instrument, elements and blocks of
// the wrong kinds, a block of another symbol, and dates in every form.
func FuzzInstrumentAnswer(f *testing.F) {
	fuzzRecord[InstrumentAnswer](f,
		baseInstrumentAnswer,
		instrumentAnswerOf(baseMarketInstrument, instrumentWith(baseInstrumentFundamental)),
		instrumentAnswerOf("null", "5", `"x"`, `[]`, `{}`),
		instrumentAnswerOf(instrumentWith(`[]`), instrumentWith("null"), instrumentWith(withKeys(baseInstrumentFundamental, "symbol", `"MSFT"`))),
		instrumentAnswerOf(instrumentWith(withKeys(baseInstrumentFundamental, "dividendDate", `"2024-08-12"`, "dividendPayDate",
			`"2024-08-15T04:00:00Z"`, "declarationDate", `""`, "nextDividendDate", `"soon"`, "nextDividendPayDate", "5",
			"corpactionDate", `"2024-08-12 24:00:00.0"`, "fundStrategy", `"A"`))),
		instrumentAnswerOf(withKeys(baseMarketInstrument, "exchange", "", "cusip", "5", "assetType", "null")),
		`{"instruments":{}}`, `{"instruments":null}`, `{"Instruments":[],"instruments":[`+baseMarketInstrument+`]}`,
		instrumentWith(baseInstrumentFundamental), `{"instruments":[],"symbol":"AAPL"}`,
		instrumentAnswerOf(instrumentWith(withKeys(baseInstrumentFundamental, "dividendDate", `"2024-08-12 00:00:00.0"`,
			"DividendDate", `"2024-08-13 00:00:00.0"`, "beta", `"x"`, "BETA", "1.5"))),
		" "+baseInstrumentAnswer+"\n",
		withKeys(baseInstrumentAnswer, "problems", "[{}]"),
	)
}

// A record of hours decoded from any bytes, with its sessions and their
// intervals, has the properties fuzzRecord lists. The seeds hold a date
// without a session, sessions and intervals of the wrong kinds, ends in
// every form and in the wrong order, and sessions it does not know.
func FuzzMarketHours(f *testing.F) {
	fuzzRecord[MarketHours](f,
		baseMarketHours, baseClosedHours,
		withKeys(baseMarketHours, "date", `""`, "isOpen", `"true"`, "productName", "5"),
		withKeys(baseMarketHours, "date", `"2026-11-13 00:00:00.0"`, "sessionHours", "null"),
		withKeys(baseMarketHours, "date", `"soon"`, "sessionHours", "[]"),
		hoursWith(`{"preMarket":null,"regularMarket":[null,5,"x",[],{}],"postMarket":{}}`),
		hoursWith(`{"regularMarket":[{"start":"2026-11-13T16:00:00-05:00","end":"2026-11-13T09:30:00-05:00"},`+
			`{"start":"2026-11-13T09:30:00Z","end":"2026-11-13T09:30:00+0000"},{"start":5,"end":null,"zz":1}]}`),
		hoursWith(`{"overnight":[`+baseInterval+`],"Overnight":{},"PREMARKET":[],"regularMarket":[`+baseInterval+`]}`),
		`{"sessionHours":{"overnight":[]},`+baseMarketHours[1:],
		`{"sessionHours":{"regularMarket":[]},"SessionHours":null,`+baseClosedHours[1:],
		withKeys(baseClosedHours, "exchange", `"NULL"`, "category", "5"),
		hoursWith(`{"regularMarket":[{"start":"2026-11-13T09:30:00-05:00","start":"x","end":"2026-11-13T16:00:00-05:00"}]}`),
		" "+baseMarketHours+"\n",
		withKeys(baseMarketHours, "problems", "[{}]"),
	)
}

// An answer of movers decoded from any bytes, with its movers, has the
// properties fuzzRecord lists. The seeds hold none, the spec's keys, whole
// numbers written both ways, and lists and elements of the wrong kinds.
func FuzzMovers(f *testing.F) {
	fuzzRecord[Movers](f,
		baseMoversAnswer, moversOf(baseMover),
		moversOf(withKeys(baseMover, "netPercentChange", "1", "netChange", "234.7"), withKeys(baseMover, "netPercentChange", "1.0")),
		moversOf("null", "5", `"x"`, `[]`, `{}`),
		moversOf(withKeys(baseMover, "direction", `"up"`, "last", "100", "change", "10")),
		moversOf(withKeys(baseMover, "symbol", `""`, "volume", `"1"`, "trades", "1e999", "direction", "5")),
		`{"screeners":{}}`, `{"screeners":null}`, `{"Screeners":[],"screeners":[`+baseMover+`]}`,
		" "+baseMoversAnswer+"\n",
		moversOf(withKeys(baseMover, "lastPrice", `"x"`, "zz", "1"), `{"symbol":"A","symbol":5}`),
		withKeys(baseMoversAnswer, "problems", "[{}]"),
	)
}

// decodeMarketHours reads any object of objects of hours: each record
// under its market and product, the last copy of each key in its place,
// as it decodes alone; and refuses anything that is not a JSON object.
func FuzzDecodeMarketHours(f *testing.F) {
	bs := "\x5c" // a backslash, spelled so that no editor unescapes the keys below
	for _, s := range []string{
		string(readTestdata(f, "markets.json")), string(readTestdata(f, "markets_closed.json")), `{}`, " { } ",
		`{"equity":{"EQ":` + baseMarketHours + `,"EQ":5,"X":null},"equity":{"equity":` + baseClosedHours + `},"option":[]}`,
		`{"equity":{"EQ":` + baseClosedHours + `,"X":` + baseClosedHours + `,"EQ":` + baseMarketHours + `}}`,
		`{"option":{"EQ":` + baseMarketHours + `},"forex":null,"bond":5}`,
		`{"` + bs + `u0065quity":{"E` + bs + `u0051":` + baseMarketHours + `},"equity":{}}`,
		"{\"A\xff\":{\"B\xff\":{}}}", `{"A":{"B":{}}} {}`,
		`[]`, `null`, ``, `{"A":`, `{"A":{"B":`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		a, err := decodeMarketHours(body)
		trimmed := bytes.Trim(body, jsonSpace)
		switch {
		case len(trimmed) == 0 || trimmed[0] != '{' || !json.Valid(trimmed):
			if err == nil {
				t.Fatalf("decodeMarketHours(%q) = %+v, want an error", body, a)
			}
			return
		case err != nil:
			t.Fatalf("decodeMarketHours(%q): %v", body, err)
		}
		type at struct{ market, key string }
		var want []at
		values := map[at]json.RawMessage{}
		keys, mvalues, ok := jsonMembers(trimmed)
		if !ok {
			t.Fatal("jsonMembers refused what decodeMarketHours took")
		}
		for i, m := range keys {
			if slices.Contains(keys[i+1:], m) {
				continue
			}
			v := bytes.Trim(mvalues[i], jsonSpace)
			if v[0] != '{' {
				continue
			}
			pkeys, pvalues, ok := jsonMembers(v)
			if !ok {
				t.Fatal("jsonMembers refused a market's value")
			}
			for j, k := range pkeys {
				if pv := bytes.Trim(pvalues[j], jsonSpace); !slices.Contains(pkeys[j+1:], k) && pv[0] == '{' {
					want = append(want, at{m, k})
					values[at{m, k}] = pv
				}
			}
		}
		var got []at
		for _, h := range a.Hours {
			got = append(got, at{string(h.Market), h.Key})
			var alone MarketHours
			if err := json.Unmarshal(values[at{string(h.Market), h.Key}], &alone); err != nil {
				t.Fatal(err)
			}
			alone.Market, alone.Key = h.Market, h.Key
			if !reflect.DeepEqual(alone, h) {
				t.Fatalf("the record under %q and %q of %q decodes differently alone", h.Market, h.Key, body)
			}
		}
		if !slices.Equal(got, want) {
			t.Fatalf("decodeMarketHours(%q) gave the records %q, want %q", body, got, want)
		}
		for _, p := range a.Problems {
			if strings.HasPrefix(p.What, "the JSON could not be read") || p.What == "" {
				t.Fatalf("decodeMarketHours(%q) has the problem %q", body, p)
			}
		}
	})
}

// An expiration chain decoded from any bytes, with its expirations, has
// the properties fuzzRecord lists.
func FuzzExpirationChain(f *testing.F) {
	fuzzRecord[ExpirationChain](f,
		baseExpirationChain,
		`{"expirationList":[`+baseExpiration+`,`+withKeys(baseExpiration, "expirationDate", `"2027-06-17"`)+`],"status":null}`,
		`{"expirationList":[null,5,{"expiration":"2026-12-18"},`+withKeys(baseExpiration, "daysToExpiration", "1.0")+`],"status":"SUCCESS"}`,
		`{"expirationList":{}}`,
		`{"expirationList":[`+withKeys(baseExpiration, "expirationDate", `"2026-12-18T21:00:00.000+00:00"`, "standard", `"true"`)+`]}`,
		" "+baseExpirationChain+"\n",
		withKeys(baseExpirationChain, "problems", "[{}]"),
	)
}

// decodeQuotes reads any object of quotes: each member but the errors
// entry a quote, as it decodes alone, under its key, in the order sent and
// each key once, the last copy's; or a problem of the answer, for a member
// that is not an object; and it refuses anything that is not an object.
func FuzzDecodeQuotes(f *testing.F) {
	bs := "\x5c" // a backslash, spelled so that no editor unescapes the keys below
	for _, s := range []string{
		string(readTestdata(f, "quotes.json")), `{}`, " { } ", `{"errors":{"invalidSymbols":["X"],"invalidSSIDs":[1,"2"]}}`,
		`{"A":` + baseQuote + `,"A":5,"B":null,"errors":[]}`, `{"A":{},"errors":{"invalidSymbols":[1,null,{}]},"errors":{}}`,
		`{"` + bs + `u0041":` + baseQuote + `,"B` + bs + `u0026C":{},"A":5}`, `{"A":{},"` + bs + `u0041":` + baseQuote + `}`,
		`{"` + bs + `u0065rrors":{"invalidSymbols":["X"]},"errors":[]}`,
		"{\"A\xff\":{}}", "{\"A\xff\":{},\"A" + bs + "ufffd\":{}}",
		`[]`, `null`, ``, `{"A":`, `{"A":{}} {}`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		a, err := decodeQuotes(body)
		trimmed := bytes.Trim(body, jsonSpace)
		switch {
		case len(trimmed) == 0 || trimmed[0] != '{' || !json.Valid(trimmed):
			if err == nil {
				t.Fatalf("decodeQuotes(%q) = %+v, want an error", body, a)
			}
			return
		case err != nil:
			t.Fatalf("decodeQuotes(%q): %v", body, err)
		}
		keys, values, ok := jsonMembers(trimmed)
		if !ok {
			t.Fatal("jsonMembers refused what decodeQuotes took")
		}
		last := map[string]int{}
		for i, k := range keys {
			last[k] = i
		}
		var want []string
		for i, k := range keys {
			if k != "errors" && last[k] == i && bytes.HasPrefix(bytes.TrimLeft(values[i], jsonSpace), []byte("{")) {
				want = append(want, k)
			}
		}
		var got []string
		for _, q := range a.Quotes {
			got = append(got, q.Key)
			var alone Quote
			if err := json.Unmarshal(values[last[q.Key]], &alone); err != nil {
				t.Fatal(err)
			}
			alone.Key = q.Key
			if !reflect.DeepEqual(alone, q) {
				t.Fatalf("the quote under %q of %q decodes differently alone", q.Key, body)
			}
		}
		if !slices.Equal(got, want) {
			t.Fatalf("decodeQuotes(%q) gave the keys %q, want %q", body, got, want)
		}
		for _, p := range a.Problems {
			if strings.HasPrefix(p.What, "the JSON could not be read") || p.What == "" {
				t.Fatalf("decodeQuotes(%q) has the problem %q", body, p)
			}
		}
	})
}

// decodeList gives the records of any list, each with its own bytes and as
// it decodes alone, and refuses anything else.
func FuzzDecodeList(f *testing.F) {
	for _, s := range []string{
		string(readTestdata(f, "transactions.json")), `[]`, " [ ] ", "[]\n", "[" + baseTransaction + "]",
		"[null,7,\"x\",[],{}]", "\t[\r\n" + baseTransaction + "\r\n]\t",
		"[" + withKeys(baseTransaction, "netAmount", `"x"`) + ",null,7," + withKeys(baseTransaction, "activityId", "2") + "]",
		`{"activityId":1}`, `null`, ``, `[{"a":1}`, `[] []`, `[1,]`, `[`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		list, err := decodeList[Transaction](body)
		trimmed := bytes.Trim(body, jsonSpace)
		switch {
		case len(trimmed) == 0 || trimmed[0] != '[':
			if err == nil || list != nil || !strings.HasSuffix(err.Error(), ", not a list") {
				t.Fatalf("decodeList(%q) = %v, %v; want no list and an error", body, list, err)
			}
			return
		case !json.Valid(trimmed):
			if err == nil {
				t.Fatalf("decodeList(%q) took invalid JSON", body)
			}
			return
		case err != nil || list == nil:
			t.Fatalf("decodeList(%q) = %v, %v", body, list, err)
		}
		var elems []json.RawMessage
		if err := json.Unmarshal(trimmed, &elems); err != nil {
			t.Fatal(err)
		}
		if len(list) != len(elems) {
			t.Fatalf("decodeList(%q) gave %d records for %d elements", body, len(list), len(elems))
		}
		for i, e := range elems {
			if !bytes.Equal(list[i].Raw, bytes.Trim(e, jsonSpace)) {
				t.Fatalf("record %d of %q: Raw %q, want %q", i, body, list[i].Raw, e)
			}
			var alone Transaction
			if err := json.Unmarshal(e, &alone); err != nil || !reflect.DeepEqual(alone, list[i]) {
				t.Fatalf("record %d of %q decodes differently alone: %v", i, body, err)
			}
		}
	})
}
