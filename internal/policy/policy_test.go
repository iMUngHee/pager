// Package policy holds the checks that read the source tree itself. The rules
// they enforce are in CONVENTIONS.md, and ARCHITECTURE.md explains the layers.
package policy

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/iMUngHee/pager/"

// layers is the dependency policy. A package belongs to one layer and may
// import the layers and packages named in may; sideways lists the edges allowed
// inside a layer. A new package has to be placed here before the gate passes.
var layers = []struct {
	name     string
	packages []string
	may      []string
	sideways []string
}{
	{name: "base", packages: []string{"internal/clock", "internal/display", "internal/version"}},
	{name: "store", packages: []string{"internal/store"}, may: []string{"base"}},
	{name: "host", packages: []string{"internal/approval", "internal/codex", "internal/presence", "internal/sessionref", "internal/wake"},
		may: []string{"base"},
		sideways: []string{
			"internal/presence -> internal/codex", "internal/presence -> internal/sessionref",
			"internal/wake -> internal/codex",
		}},
	{name: "domain", packages: []string{"internal/registry", "internal/peers", "internal/deliver"},
		may: []string{"base", "store", "internal/approval", "internal/presence", "internal/sessionref"},
		sideways: []string{
			"internal/deliver -> internal/registry", "internal/deliver -> internal/peers",
		}},
	{name: "flow", packages: []string{"internal/dispatch", "internal/relay"},
		may: []string{"base", "store", "host", "domain"}},
	{name: "entry", packages: []string{"cmd/pager", "internal/hookio", "internal/mcpsrv"},
		may:      []string{"base", "store", "host", "domain", "flow"},
		sideways: []string{"cmd/pager -> internal/hookio", "cmd/pager -> internal/mcpsrv"}},
}

// confined names the imports that open a way out of the process or into the
// database, and the only packages that may use each.
var confined = map[string][]string{
	"database/sql":               {"internal/store", "internal/registry", "internal/peers", "internal/deliver", "internal/relay", "internal/codex"},
	"modernc.org/sqlite":         {"internal/store", "internal/codex"},
	"net":                        {"internal/wake", "internal/codex"},
	"net/http":                   {"internal/codex"},
	"os/exec":                    {"internal/codex"},
	"github.com/coder/websocket": {"internal/codex"},
}

// queries are the store's own methods. Calling one needs no import, so the
// packages that may are checked by the call.
var (
	queries    = []string{"DB", "Exec", "ExecContext", "QueryContext", "QueryRowContext", "ReadTx", "WriteTx"}
	statements = confined["database/sql"]
)

type file struct {
	path string // slash-separated, from the repository root
	dir  string
	test bool
	src  string
	ast  *ast.File // nil unless it is Go
	fset *token.FileSet
}

func (f file) line(p token.Pos) string { return fmt.Sprintf("%s:%d", f.path, f.fset.Position(p).Line) }

// production are the Go files that ship. A package named *test exists for the
// tests of others and is not one of them.
func production(files []file) []file {
	var out []file
	for _, f := range files {
		if f.ast != nil && !f.test && !strings.HasSuffix(f.dir, "test") {
			out = append(out, f)
		}
	}
	return out
}

func imports(f file) map[string]token.Pos {
	out := map[string]token.Pos{}
	for _, i := range f.ast.Imports {
		p, _ := strconv.Unquote(i.Path.Value)
		out[strings.TrimPrefix(p, module)] = i.Pos()
	}
	return out
}

func calls(f file, visit func(sel *ast.SelectorExpr)) {
	ast.Inspect(f.ast, func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok {
			if sel, ok := c.Fun.(*ast.SelectorExpr); ok {
				visit(sel)
			}
		}
		return true
	})
}

func checkLayers(files []file) []string {
	layerOf := map[string]int{}
	for i, l := range layers {
		for _, p := range l.packages {
			layerOf[p] = i
		}
	}
	var bad []string
	for _, f := range production(files) {
		from, ok := layerOf[f.dir]
		if !ok {
			bad = append(bad, f.path+": package "+f.dir+" has no layer — place it in layers (internal/policy) and in ARCHITECTURE.md")
			continue
		}
		l := layers[from]
		for to, pos := range imports(f) {
			if !strings.HasPrefix(to, "internal/") {
				continue
			}
			target, ok := layerOf[to]
			allowed := ok && (slices.Contains(l.may, layers[target].name) || slices.Contains(l.may, to) ||
				slices.Contains(l.sideways, f.dir+" -> "+to))
			if !allowed {
				bad = append(bad, f.line(pos)+": the "+l.name+" layer may not import "+to+
					" — move the code to the layer that owns it, or pass the value or function in from above")
			}
		}
	}
	return bad
}

func checkConfinedImports(files []file) []string {
	var bad []string
	for _, f := range production(files) {
		for name, pos := range imports(f) {
			if owners, ok := confined[name]; ok && !slices.Contains(owners, f.dir) {
				bad = append(bad, f.line(pos)+": "+name+" belongs to "+strings.Join(owners, ", ")+" — call a function there instead")
			}
		}
	}
	return bad
}

func checkStoreAccess(files []file) []string {
	var bad []string
	for _, f := range production(files) {
		calls(f, func(sel *ast.SelectorExpr) {
			switch {
			case sel.Sel.Name == "DB":
				bad = append(bad, f.line(sel.Pos())+": Store.DB is for tests — use the store as a Querier, Exec or WriteTx")
			case slices.Contains(queries, sel.Sel.Name) && !slices.Contains(statements, f.dir):
				bad = append(bad, f.line(sel.Pos())+": "+f.dir+" runs no statements — add a function to the package that owns the rows")
			}
		})
	}
	return bad
}

var insertsMessage = regexp.MustCompile(`(?i)INSERT\s+(OR\s+\w+\s+)?INTO\s+messages\b`)

func checkOneMessageInsert(files []file) []string {
	var bad []string
	for _, f := range production(files) {
		allowed := 0
		if f.path == "internal/deliver/message.go" {
			allowed = 1
		}
		if len(insertsMessage.FindAllString(f.src, -1)) > allowed {
			bad = append(bad, f.path+": a new message is written by deliver.insert alone — go through deliver.Send, Import or Bounce")
		}
	}
	return bad
}

func checkWallClock(files []file) []string {
	var bad []string
	for _, f := range production(files) {
		if f.dir == "internal/clock" || f.dir == "cmd/pager" {
			continue
		}
		// The package may be imported under another name, and Now may be passed
		// along instead of called.
		name := ""
		for _, i := range f.ast.Imports {
			if i.Path.Value == `"time"` {
				if name = "time"; i.Name != nil {
					name = i.Name.Name
				}
			}
		}
		ast.Inspect(f.ast, func(n ast.Node) bool {
			var pos token.Pos
			switch n := n.(type) {
			case *ast.SelectorExpr:
				if x, ok := n.X.(*ast.Ident); ok && x.Name == name && n.Sel.Name == "Now" {
					pos = n.Pos()
				}
			case *ast.ImportSpec:
				if name == "." && n.Path.Value == `"time"` {
					pos = n.Pos()
				}
			}
			if pos.IsValid() {
				bad = append(bad, f.line(pos)+": read the time from Store.Now, which a test can move")
			}
			return true
		})
	}
	return bad
}

// checkHostsPinned looks at the packages whose code can reach a live agent
// session: whatever imports wake, or dispatch, which calls it. The tests of
// wake itself need it on and stand in for the hosts instead.
func checkHostsPinned(files []file) []string {
	reaches, pinned := map[string]bool{}, map[string]bool{}
	for _, f := range files {
		if f.ast == nil {
			continue
		}
		if f.test {
			for _, d := range f.ast.Decls {
				if fn, ok := d.(*ast.FuncDecl); ok && fn.Name.Name == "TestMain" {
					pinned[f.dir] = turnsWakeOff(fn)
				}
			}
			continue
		}
		found := imports(f)
		_, wakes := found["internal/wake"]
		_, sends := found["internal/dispatch"]
		reaches[f.dir] = reaches[f.dir] || wakes || sends
	}
	var bad []string
	for dir, yes := range reaches {
		if yes && !pinned[dir] {
			bad = append(bad, dir+": its tests could write into a live session — add a TestMain that sets PAGER_WAKE=off (see internal/dispatch/hostpin_test.go)")
		}
	}
	return bad
}

func turnsWakeOff(fn *ast.FuncDecl) bool {
	off := false
	ast.Inspect(fn, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok || len(c.Args) != 2 {
			return true
		}
		sel, isSel := c.Fun.(*ast.SelectorExpr)
		key, isKey := c.Args[0].(*ast.BasicLit)
		value, isValue := c.Args[1].(*ast.BasicLit)
		off = off || isSel && isKey && isValue && sel.Sel.Name == "Setenv" &&
			key.Value == `"PAGER_WAKE"` && value.Value == `"off"`
		return true
	})
	return off
}

var workArtifact = regexp.MustCompile(`\.agents/(plans|tasks|worktrees|current)`)

func checkNoWorkArtifacts(files []file) []string {
	return matchLines(files, workArtifact, func(f file) bool { return f.dir != "internal/policy" },
		"planning files are local and not in the repository — state the reason itself, or link an issue")
}

func matchLines(files []file, re *regexp.Regexp, in func(file) bool, hint string) []string {
	var bad []string
	for _, f := range files {
		if !in(f) {
			continue
		}
		for i, line := range strings.Split(f.src, "\n") {
			if re.MatchString(strings.TrimRight(line, "\r")) {
				bad = append(bad, fmt.Sprintf("%s:%d: %s", f.path, i+1, hint))
			}
		}
	}
	return bad
}

func checkDocsHaveKorean(files []file) []string {
	have := map[string]bool{}
	for _, f := range files {
		have[f.path] = true
	}
	var bad []string
	for p := range have {
		base, md := strings.CutSuffix(p, ".md")
		if !md || strings.HasSuffix(base, ".ko") || (p != "README.md" && path.Dir(p) != "docs") {
			continue
		}
		if !have[base+".ko.md"] {
			bad = append(bad, p+": user documents have a Korean version beside them — add "+base+".ko.md")
		}
	}
	return bad
}

var (
	ruleTag    = regexp.MustCompile(`\[(check|unchecked): ([^\]]+)\]$`)
	makeTarget = regexp.MustCompile(`(?m)^([a-z][a-z-]*):`)
)

// checkRuleTags reads CONVENTIONS.md: every top-level list item is a rule, and
// says at its end which test or make target enforces it, or why none does.
func checkRuleTags(files []file) []string {
	known := map[string]bool{}
	var rules string
	for _, f := range files {
		switch {
		case f.path == "CONVENTIONS.md":
			rules = strings.ReplaceAll(f.src, "\r\n", "\n")
		case f.path == "Makefile":
			for _, m := range makeTarget.FindAllStringSubmatch(f.src, -1) {
				known["make "+m[1]] = true
			}
		case f.ast != nil && f.test:
			for _, d := range f.ast.Decls {
				if fn, ok := d.(*ast.FuncDecl); ok && strings.HasPrefix(fn.Name.Name, "Test") {
					known[fn.Name.Name] = true
				}
			}
		}
	}
	var bad []string
	count := 0
	for _, block := range strings.Split(rules, "\n- ")[1:] {
		count++
		rule, _, _ := strings.Cut(block, "\n\n")
		title, _, _ := strings.Cut(rule, "\n")
		m := ruleTag.FindStringSubmatch(strings.TrimSpace(rule))
		switch {
		case m == nil:
			bad = append(bad, "CONVENTIONS.md: rule \""+title+"\" does not end with [check: <test or make target>] or [unchecked: <reason>]")
		case m[1] == "unchecked":
			if len(strings.Fields(m[2])) < 3 {
				bad = append(bad, "CONVENTIONS.md: rule \""+title+"\" needs a reason for having no check")
			}
		default:
			for _, name := range strings.Split(strings.Join(strings.Fields(m[2]), " "), ", ") {
				if !known[name] {
					bad = append(bad, "CONVENTIONS.md: rule \""+title+"\" names "+name+", which is neither a test nor a make target")
				}
			}
		}
	}
	if count == 0 {
		bad = append(bad, "CONVENTIONS.md: no rules found")
	}
	return bad
}

// load reads every file a check looks at.
func load(t *testing.T, tree fs.FS) []file {
	t.Helper()
	fset := token.NewFileSet()
	var files []file
	err := fs.WalkDir(tree, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != "." && strings.HasPrefix(d.Name(), ".") {
				return fs.SkipDir
			}
			return nil
		}
		ext := path.Ext(p)
		if p != "Makefile" && ext != ".go" && ext != ".md" && ext != ".py" && !strings.HasPrefix(p, "scripts/") {
			return nil
		}
		src, err := fs.ReadFile(tree, p)
		if err != nil {
			return err
		}
		f := file{path: p, dir: path.Dir(p), test: strings.HasSuffix(p, "_test.go"), src: string(src), fset: fset}
		if ext == ".go" {
			// Every file is read, whatever system it builds on.
			if f.ast, err = parser.ParseFile(fset, p, src, parser.ParseComments); err != nil {
				return err
			}
		}
		files = append(files, f)
		return nil
	})
	if err != nil {
		t.Fatalf("read the tree: %v", err)
	}
	return files
}

func enforce(t *testing.T, check func([]file) []string) {
	t.Helper()
	bad := check(load(t, os.DirFS("../..")))
	slices.Sort(bad)
	for _, b := range bad {
		t.Error(b)
	}
}

func TestLayers(t *testing.T)           { enforce(t, checkLayers) }
func TestConfinedImports(t *testing.T)  { enforce(t, checkConfinedImports) }
func TestStoreAccess(t *testing.T)      { enforce(t, checkStoreAccess) }
func TestOneMessageInsert(t *testing.T) { enforce(t, checkOneMessageInsert) }
func TestWallClock(t *testing.T)        { enforce(t, checkWallClock) }
func TestHostsPinned(t *testing.T)      { enforce(t, checkHostsPinned) }
func TestNoWorkArtifacts(t *testing.T)  { enforce(t, checkNoWorkArtifacts) }
func TestDocsHaveKorean(t *testing.T)   { enforce(t, checkDocsHaveKorean) }
func TestRuleTags(t *testing.T)         { enforce(t, checkRuleTags) }
