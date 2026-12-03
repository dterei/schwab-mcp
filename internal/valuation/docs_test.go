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

// The open questions of docs/ROADMAP.md that the valuation waits on, which
// have no probe of their own, say what would settle each, and the
// paragraph before them names those of them that a probe above would
// settle, and those probes: a question among them cites a probe, as
// "probe Q11" or "(probe Q3)", and one that is not cites none. Every probe
// that a question cites is a question of the section, of the same label,
// as the live mode labels its probes.
func TestRoadmapsQuestionsNameTheirProbes(t *testing.T) {
	t.Parallel()
	section := roadmapQuestions(t)
	var labels []string
	for _, m := range questionHead.FindAllStringSubmatch(section, -1) {
		labels = append(labels, m[1])
	}
	cites := regexp.MustCompile(`\b[Pp]robe:?\s+(Q[0-9]+)\b`)
	for _, m := range cites.FindAllStringSubmatch(section, -1) {
		if !slices.Contains(labels, m[1]) {
			t.Errorf("docs/ROADMAP.md's open questions cite probe %s, which heads none of them", m[1])
		}
	}
	_, valuation, ok := strings.Cut(section, "\nThe valuation series of milestone 4")
	if !ok {
		t.Fatal("docs/ROADMAP.md's open questions have no paragraph on the valuation series")
	}
	intro, questions, _ := strings.Cut(valuation, "\n\n")
	m := regexp.MustCompile(`which for ([^.]*?) is a probe above, ([^,]*), run over`).FindStringSubmatch(strings.Join(strings.Fields(intro), " "))
	if m == nil {
		t.Fatalf("the paragraph on the valuation series does not say which of its questions a probe above would settle:\n%s", intro)
	}
	probed, probes := textLabel.FindAllString(m[1], -1), textLabel.FindAllString(m[2], -1)
	var cited, citing []string
	heads := questionHead.FindAllStringSubmatchIndex(questions, -1)
	if len(heads) == 0 {
		t.Fatal("docs/ROADMAP.md lists no question that the valuation waits on")
	}
	for i, h := range heads {
		end := len(questions)
		if i+1 < len(heads) {
			end = heads[i+1][0]
		}
		label := questions[h[2]:h[3]]
		for _, c := range cites.FindAllStringSubmatch(questions[h[0]:end], -1) {
			if !slices.Contains(cited, c[1]) {
				cited = append(cited, c[1])
			}
			if !slices.Contains(citing, label) {
				citing = append(citing, label)
			}
		}
	}
	for _, l := range [][]string{probed, probes, citing, cited} {
		slices.Sort(l)
	}
	if !slices.Equal(probed, citing) || !slices.Equal(probes, cited) {
		t.Errorf("the paragraph on the valuation series says that a probe above, %v, would settle %v; its questions that cite one are %v, citing %v",
			probes, probed, citing, cited)
	}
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
