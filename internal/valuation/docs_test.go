package valuation

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// textLabel matches what may be a label in a text: a capital and a number,
// as the open questions S7 and Q8 are, and as the parts of the design that
// the series was built from, D24 or R8, are too.
var textLabel = regexp.MustCompile(`\b[A-Z][0-9]+\b`)

// questionHead matches the head of a question of docs/ROADMAP.md's open
// questions, a bullet whose bold text starts with the question's label, and
// captures the label.
var questionHead = regexp.MustCompile(`(?m)^- \*\*([A-Z][0-9]+)\. `)

// roadmapQuestions returns docs/ROADMAP.md's section Open questions.
func roadmapQuestions(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "docs", "ROADMAP.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n## Open questions\n")
	if !ok {
		t.Fatal("docs/ROADMAP.md has no section Open questions")
	}
	section, _, _ := strings.Cut(rest, "\n## ")
	return section
}

// TestTextsNameTheRoadmapsQuestions holds that a reason or a fix that the
// series writes names an open question only as "open question" and its
// label, and only by a label that heads a question of the open questions
// of docs/ROADMAP.md, so that you can read there what it asks, what the
// series does until it is settled and what would settle it; never by a
// bare label, which reads as a snapshot's ref, as S7 does, nor by the
// label of a part of the design, which no doc of the repository holds, nor
// by one that the section names otherwise, as a probe that a question
// cites. It reads every string of the package's code, in which each text
// is written, a sum of strings as one.
func TestTextsNameTheRoadmapsQuestions(t *testing.T) {
	t.Parallel()
	var named []string
	for _, m := range questionHead.FindAllStringSubmatch(roadmapQuestions(t), -1) {
		named = append(named, m[1])
	}
	for _, x := range packageTexts(t) {
		for _, m := range textLabel.FindAllStringIndex(x.text, -1) {
			l := x.text[m[0]:m[1]]
			switch {
			case !strings.HasSuffix(x.text[:m[0]], "open question "):
				t.Errorf("%s: %q names %s, and not as an open question", x.pos, x.text, l)
			case !slices.Contains(named, l):
				t.Errorf("%s: %q names open question %s, which heads none of the roadmap's open questions", x.pos, x.text, l)
			}
		}
	}
}

// TestRoadmapsQuestionsNameTheirProbes holds that the open questions of
// docs/ROADMAP.md name their probes as the live mode labels them. Each
// question before the paragraph on the valuation series either cites a
// probe of its own label, as "Probe: Q8", and no other, or says "No
// probe:"; the questions that cite their own are exactly the probes of
// docs/live.md's table, and each names the run that the table gives its
// probe, the default run or the probe's flag. Each question that the
// valuation waits on says what would settle it, or that no probe would,
// and cites a probe above only as what would settle it, in a sentence
// that names it, as "probe Q11", before the words "would settle it", so
// that it never cites one that asks a like question of other figures;
// the paragraph before them names the questions that cite one, and the
// probes that they cite.
func TestRoadmapsQuestionsNameTheirProbes(t *testing.T) {
	t.Parallel()
	before, valuation, ok := strings.Cut(roadmapQuestions(t), "\nThe valuation series of milestone 4")
	if !ok {
		t.Fatal("docs/ROADMAP.md's open questions have no paragraph on the valuation series")
	}
	cites := regexp.MustCompile(`\b[Pp]robe:? (Q[0-9]+)\b`)
	runs := liveRuns(t)
	var probes []string
	for _, q := range questionsOf(before) {
		own := false
		for _, c := range cites.FindAllStringSubmatch(q.text, -1) {
			if c[1] != q.label {
				t.Errorf("docs/ROADMAP.md's question %s cites probe %s, of another label", q.label, c[1])
			}
			own = own || c[1] == q.label
		}
		if own == strings.Contains(q.text, "No probe:") {
			t.Errorf("docs/ROADMAP.md's question %s must cite its own probe or say \"No probe:\", and not both", q.label)
		}
		if !own {
			continue
		}
		probes = append(probes, q.label)
		switch run, ok := runs[q.label]; {
		case !ok:
			t.Errorf("docs/ROADMAP.md's question %s cites its own probe, which docs/live.md's table of the probes lacks", q.label)
		case !strings.Contains(q.text, run):
			t.Errorf("docs/ROADMAP.md's question %s does not name the run of its probe, %s, as docs/live.md's table gives it", q.label, run)
		}
	}
	for l := range runs {
		if !slices.Contains(probes, l) {
			t.Errorf("docs/live.md's table of the probes has %s, which no question of docs/ROADMAP.md cites as its own probe", l)
		}
	}

	intro, rest, _ := strings.Cut(valuation, "\n\n")
	m := regexp.MustCompile(`which for ([^.]*?) is a probe above, ([^,]*), run over`).FindStringSubmatch(strings.Join(strings.Fields(intro), " "))
	if m == nil {
		t.Fatalf("the paragraph on the valuation series does not say which of its questions a probe above would settle:\n%s", intro)
	}
	probed, named := textLabel.FindAllString(m[1], -1), textLabel.FindAllString(m[2], -1)
	settles := regexp.MustCompile(`\b[Pp]robe (Q[0-9]+)\b(?:[^.?!]|[.?!]\S)*?\bwould settle it\b`)
	var settled, settling []string
	questions := questionsOf(rest)
	if len(questions) == 0 {
		t.Fatal("docs/ROADMAP.md lists no question that the valuation waits on")
	}
	for _, q := range questions {
		if !strings.Contains(q.text, "would settle it") && !strings.Contains(q.text, "No probe:") {
			t.Errorf("docs/ROADMAP.md's question %s says neither what would settle it nor that no probe would", q.label)
		}
		settle := map[int]bool{}
		for _, c := range settles.FindAllStringSubmatchIndex(q.text, -1) {
			settle[c[0]] = true
			if l := q.text[c[2]:c[3]]; !slices.Contains(settling, l) {
				settling = append(settling, l)
			}
			if !slices.Contains(settled, q.label) {
				settled = append(settled, q.label)
			}
		}
		for _, c := range cites.FindAllStringSubmatchIndex(q.text, -1) {
			switch l := q.text[c[2]:c[3]]; {
			case !slices.Contains(probes, l):
				t.Errorf("docs/ROADMAP.md's question %s cites probe %s, which is not a probe of a question above", q.label, l)
			case !settle[c[0]]:
				t.Errorf("docs/ROADMAP.md's question %s cites probe %s other than as what would settle it", q.label, l)
			}
		}
	}
	for _, l := range [][]string{probed, named, settled, settling} {
		slices.Sort(l)
	}
	if !slices.Equal(probed, settled) || !slices.Equal(named, settling) {
		t.Errorf("the paragraph on the valuation series says that a probe above, %v, would settle %v; its questions that say a probe would are %v, by %v",
			named, probed, settled, settling)
	}
}

// TestPrevSessionDocsNameCrossableStretches holds that each doc that says
// when a snapshot's quantities of the session before are not compared, the
// package doc, the comment of Anchor.PrevSessionAgrees, prev_session_agrees
// of docs/store.md and open question S13 of docs/ROADMAP.md, says that
// something that breaks the path back keeps a snapshot from the
// comparison, as a day that no carrier covers or a row of unknown amount,
// quantity or day does, as TestPrevSession's S0, S27 and S28 hold, and
// that a stretch that does not agree keeps one from it only when it is
// crossable, as prevSessions does: one that is not crossable, which such a
// day or row may explain, keeps none from it but by breaking its path
// back, as TestPrevSession's S25 and S27 hold. Each names what breaks the
// path and a crossable stretch that does not agree, and no other stretch
// that does not. And each doc that says what a crossable stretch is, S13,
// the package doc, the comments of Stretch.Crossable, of stretch and of
// TestStretch, and docs/store.md, names all that keeps one from being
// crossable, as stretch does and testStretchCrossable holds: a day of it
// that no carrier covers, a counted row of unknown amount or quantity
// posted between its anchors, and a counted row of unknown day of its
// account; and the comment of candidates, wherever it names the rows of
// unknown amount or quantity that keep the stretch from being crossed,
// names its account's rows of unknown day too, which stretch passes it as
// well.
func TestPrevSessionDocsNameCrossableStretches(t *testing.T) {
	t.Parallel()
	read := func(path ...string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(path...))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	passages := map[string]string{}

	// The package doc's sentence that notes a difference, within the
	// paragraph that holds it.
	doc := read("doc.go")
	if i := strings.Index(doc, "(prev_session_differs)"); i >= 0 {
		start, end := strings.LastIndex(doc[:i], "\n//\n")+1, strings.Index(doc[i:], "\n//\n")
		if end < 0 {
			end = len(doc) - i
		}
		paragraph := strings.Join(strings.Fields(strings.ReplaceAll(doc[start:i+end], "//", " ")), " ")
		i = strings.Index(paragraph, "(prev_session_differs)")
		end = strings.Index(paragraph[i:], ". ")
		if end < 0 {
			end = len(paragraph) - i
		}
		passages["the package doc"] = paragraph[strings.LastIndex(paragraph[:i], ". ")+2 : i+end]
	}

	f, err := parser.ParseFile(token.NewFileSet(), "types.go", nil, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	// fieldDoc returns the comment of the field name of the struct type typ
	// of types.go, "" when it has none.
	fieldDoc := func(typ, name string) string {
		var doc string
		ast.Inspect(f, func(n ast.Node) bool {
			x, ok := n.(*ast.TypeSpec)
			if !ok || x.Name.Name != typ {
				return true
			}
			for _, field := range x.Type.(*ast.StructType).Fields.List {
				if len(field.Names) == 1 && field.Names[0].Name == name && field.Doc != nil {
					doc = field.Doc.Text()
				}
			}
			return false
		})
		return doc
	}
	if p := fieldDoc("Anchor", "PrevSessionAgrees"); p != "" {
		passages["Anchor.PrevSessionAgrees"] = p
	}

	// docs/store.md's prev_session_agrees of values -json, to the
	// parenthesis that closes what it says of the field, which says when
	// it is null.
	store := read("..", "..", "docs", "store.md")
	const field = "`prev_session_agrees`"
	for i, at := 0, strings.Index(store, field); at >= 0; at = strings.Index(store[i:], field) {
		i += at
		j := i + len(field)
		for j < len(store) && strings.ContainsRune(" \r\n", rune(store[j])) {
			j++
		}
		for depth := 0; j < len(store) && (store[j] == '(' || depth > 0); j++ {
			switch store[j] {
			case '(':
				depth++
			case ')':
				depth--
			}
			if depth == 0 {
				if p := store[i : j+1]; strings.Contains(p, "null") {
					passages["docs/store.md's prev_session_agrees"] = p
				}
				break
			}
		}
		i += len(field)
	}

	for _, q := range questionsOf(roadmapQuestions(t)) {
		if q.label == "S13" {
			passages["docs/ROADMAP.md's S13"] = q.text
		}
	}

	// breaks matches the words that name what breaks the path back.
	breaks := regexp.MustCompile(`\bsomething breaks (?:the|that) path\b[^,;]*, as a day that no carrier covers or a row of unknown amount, quantity or day does\b`)
	for _, name := range []string{"the package doc", "Anchor.PrevSessionAgrees", "docs/store.md's prev_session_agrees", "docs/ROADMAP.md's S13"} {
		p, ok := passages[name]
		if !ok {
			t.Errorf("%s: the test finds no passage that says when a snapshot is compared", name)
			continue
		}
		p = strings.Join(strings.Fields(p), " ")
		if !breaks.MatchString(p) {
			t.Errorf("%s does not say that something that breaks the path back, as a day that no carrier covers or a row of unknown amount, "+
				"quantity or day does, keeps a snapshot from the comparison:\n%s", name, p)
		}
		if !strings.Contains(p, "crossable stretch that does not agree") {
			t.Errorf("%s does not say that a crossable stretch that does not agree keeps a snapshot from the comparison:\n%s", name, p)
		}
		for i, j := 0, strings.Index(p, "stretch that does not agree"); j >= 0; j = strings.Index(p[i:], "stretch that does not agree") {
			if i += j; !strings.HasSuffix(p[:i], "crossable ") {
				t.Errorf("%s names a stretch that does not agree that it does not call crossable:\n%s", name, p)
			}
			i++
		}
	}

	// definitions returns the sentences of text, a doc or a file's
	// comments, that say when a stretch is crossable, their words joined by
	// single spaces.
	definitions := func(text string) []string {
		var out []string
		for s := range strings.SplitSeq(strings.Join(strings.Fields(strings.ReplaceAll(text, "//", " ")), " "), ". ") {
			if strings.Contains(s, "is crossable") {
				out = append(out, s)
			}
		}
		return out
	}
	// funcDoc returns the comment of the function or method name of the
	// package's file path, "" when it has none.
	funcDoc := func(path, name string) string {
		t.Helper()
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Name.Name == name && fn.Doc != nil {
				return fn.Doc.Text()
			}
		}
		return ""
	}
	defined := map[string][]string{
		"docs/ROADMAP.md's S13":  definitions(passages["docs/ROADMAP.md's S13"]),
		"the package doc":        definitions(doc),
		"the comment of stretch": definitions(read("stretch.go")),
		"TestStretch's comment":  definitions(funcDoc("stretch_test.go", "TestStretch")),
		"docs/store.md":          definitions(store),
	}
	if p := fieldDoc("Stretch", "Crossable"); p != "" {
		defined["Stretch.Crossable"] = []string{strings.Join(strings.Fields(p), " ")}
	}
	// keeps are the words that say what keeps a stretch from being
	// crossable, each with what it says.
	keeps := []struct {
		what  string
		words *regexp.Regexp
	}{
		{"a day of it that no carrier covers", regexp.MustCompile(`\bevery day\b[^,;]* (?:is|are) covered\b|\bcovers every day\b`)},
		{"a row of unknown amount or quantity posted between its anchors", regexp.MustCompile(`\brow of unknown amount or quantity was posted between\b`)},
		{"a row of unknown day of its account", regexp.MustCompile(`\brow of unknown day\b`)},
	}
	for _, name := range []string{"docs/ROADMAP.md's S13", "the package doc", "Stretch.Crossable", "the comment of stretch", "TestStretch's comment", "docs/store.md"} {
		if len(defined[name]) == 0 {
			t.Errorf("%s: the test finds no passage that says what a crossable stretch is", name)
		}
		for _, p := range defined[name] {
			for _, k := range keeps {
				if !k.words.MatchString(p) {
					t.Errorf("%s does not say that %s keeps a stretch from being crossable:\n%s", name, k.what, p)
				}
			}
		}
	}

	// The comment of candidates says what its unknown holds, the rows that
	// keep the stretch from being crossed, all of which stretch passes it.
	candidates := strings.Join(strings.Fields(funcDoc("stretch.go", "candidates")), " ")
	if !strings.Contains(candidates, "unknown amount or quantity") {
		t.Errorf("the test finds no sentence of the comment of candidates that says what unknown holds:\n%s", candidates)
	}
	for s := range strings.SplitSeq(candidates, ". ") {
		if strings.Contains(s, "unknown amount or quantity") && !strings.Contains(s, "unknown day") {
			t.Errorf("the comment of candidates names the rows of unknown amount or quantity and not those of unknown day, "+
				"which stretch passes it as well:\n%s", s)
		}
	}
}

// A roadmapQuestion is a question of docs/ROADMAP.md's open questions: its
// label, and its text from its head to the next question or the end of
// its part, its words joined by single spaces.
type roadmapQuestion struct {
	label, text string
}

// questionsOf returns the questions of part, a part of docs/ROADMAP.md's
// open questions, in order.
func questionsOf(part string) []roadmapQuestion {
	heads := questionHead.FindAllStringSubmatchIndex(part, -1)
	out := make([]roadmapQuestion, len(heads))
	for i, h := range heads {
		end := len(part)
		if i+1 < len(heads) {
			end = heads[i+1][0]
		}
		out[i] = roadmapQuestion{part[h[2]:h[3]], strings.Join(strings.Fields(part[h[0]:end]), " ")}
	}
	return out
}

// liveRuns returns the probes of docs/live.md's table of the probes, by
// label, each with the words that name the run it takes: "default run",
// or its flag, as "`-live.watch=balances`".
func liveRuns(t *testing.T) map[string]string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "docs", "live.md"))
	if err != nil {
		t.Fatal(err)
	}
	runs := map[string]string{}
	for _, r := range regexp.MustCompile(`(?m)^\| (Q[0-9]+) \| ([^|]*?) \|`).FindAllStringSubmatch(strings.ReplaceAll(string(b), "\r\n", "\n"), -1) {
		run := "default run"
		if r[2] != "default" {
			run = "`-live." + strings.TrimPrefix(strings.Trim(r[2], "`"), "-live.") + "`"
		}
		runs[r[1]] = run
	}
	if len(runs) == 0 {
		t.Fatal("docs/live.md has no table of the probes")
	}
	return runs
}

// A codeText is a string of the package's code, at pos.
type codeText struct {
	pos  token.Position
	text string
}

// packageTexts returns every string of the package's code but its tests':
// each string constant, and each sum of string constants as one, as a text
// that is written in parts is.
func packageTexts(t *testing.T) []codeText {
	t.Helper()
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var out []codeText
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			e, ok := n.(ast.Expr)
			if !ok {
				return true
			}
			s, ok := constantString(t, e)
			if !ok {
				return true
			}
			out = append(out, codeText{fset.Position(e.Pos()), s})
			return false
		})
	}
	if len(out) == 0 {
		t.Fatal("the package's code holds no string")
	}
	return out
}

// constantString returns e when it is a string constant or a sum of them,
// and whether it is.
func constantString(t *testing.T, e ast.Expr) (string, bool) {
	t.Helper()
	switch e := e.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(e.Value)
		if err != nil {
			t.Fatal(err)
		}
		return s, true
	case *ast.ParenExpr:
		return constantString(t, e.X)
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return "", false
		}
		x, ok := constantString(t, e.X)
		if !ok {
			return "", false
		}
		y, ok := constantString(t, e.Y)
		return x + y, ok
	}
	return "", false
}

// switchCodes returns the string constants of the cases of the switch
// statements of the method or function fn of the package's file name, in
// order: the codes that it tells apart.
func switchCodes(t *testing.T, name, fn string) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var codes []string
	for _, d := range f.Decls {
		if d, ok := d.(*ast.FuncDecl); ok && d.Name.Name == fn {
			ast.Inspect(d, func(n ast.Node) bool {
				if c, ok := n.(*ast.CaseClause); ok {
					for _, e := range c.List {
						if s, ok := constantString(t, e); ok {
							codes = append(codes, s)
						}
					}
				}
				return true
			})
		}
	}
	if len(codes) == 0 {
		t.Fatalf("%s of %s tells no code apart", fn, name)
	}
	return codes
}
