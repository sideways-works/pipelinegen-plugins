// Package generates finds the Go functions whose own SQL writes a table:
// the SQL is a constant (a literal, a constant of the package or of the
// function, and their +) passed to a call, and its statement inserts,
// updates, deletes, merges, copies or truncates. Each such function gets a
// link from the table's rows, pg:data:<schema>.<table>, so a test that
// read the rows binds the code that wrote them, wherever that code ran
// before the test (a batch's seed). The parse is syntax only: SQL built at
// run time names no rows; the function gets a link from Unread instead.
package generates

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/sideways-works/pipelinegen-plugins/sbom/go/decls"
	"github.com/sideways-works/pipelinegen-plugins/sbom/go/goid"
	"github.com/sideways-works/pipelinegen-plugins/sbom/pg/pgid"
	"github.com/sideways-works/pipelinegen-plugins/sbom/pg/sqlref"
	"github.com/sideways-works/pipelinegen/plugin"
	pgquery "github.com/wasilibs/go-pgquery"
)

// Narrowing is the narrowing the links exist for.
const Narrowing = "seed-writes"

// Unread is the from end of a link that says the function runs SQL this
// package can't read, so it may write rows no link names; the core reports
// such code where a setup runs it.
const Unread = "node:generates:unread"

// Candidates are the paths detect is asked about.
var Candidates = []string{"**/*.go"}

// Claims are the Go files whose functions may write: no test files, and
// none in a directory go-sbom skips.
func Claims(paths []string) []plugin.Claim {
	out := []plugin.Claim{}

	for _, p := range paths {
		if owned(p) {
			out = append(out, plugin.Claim{Path: p, Role: "source"})
		}
	}

	return out
}

func owned(p string) bool {
	p = filepath.ToSlash(p)
	if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
		return false
	}

	for part := range strings.SplitSeq(path.Dir(p), "/") {
		if part != "." && decls.Skip(part) {
			return false
		}
	}

	return !strings.HasPrefix(path.Base(p), "_") && !strings.HasPrefix(path.Base(p), ".")
}

// Sets answers one set per package directory holding one of paths, or
// every directory of the claimed files when paths is empty. A package's
// constants may sit in any of its files, so the directory is the
// smallest set an answer depends on.
func Sets(tree string, claimed []plugin.Claim, paths []string, searchPath []string) ([]plugin.Set, error) {
	if len(searchPath) == 0 {
		searchPath = []string{"public"}
	}

	byDir := map[string][]string{}

	for _, c := range claimed {
		if owned(c.Path) {
			d := path.Dir(filepath.ToSlash(c.Path))
			byDir[d] = append(byDir[d], filepath.ToSlash(c.Path))
		}
	}

	dirs := make([]string, 0, len(byDir))

	if len(paths) == 0 {
		for d := range byDir {
			dirs = append(dirs, d)
		}
	} else {
		for _, p := range paths {
			dirs = append(dirs, path.Dir(filepath.ToSlash(p)))
		}
	}

	slices.Sort(dirs)
	dirs = slices.Compact(dirs)

	out := make([]plugin.Set, 0, len(dirs))

	for _, d := range dirs {
		files, err := present(tree, byDir[d])
		if err != nil {
			return nil, err
		}

		links, err := Package(tree, d, files, searchPath)
		if err != nil {
			return nil, err
		}

		out = append(out, plugin.Set{Group: d, Inputs: nonNil(files), Links: links})
	}

	return out, nil
}

// present are the files that still exist: a deleted file's set is
// answered without it.
func present(tree string, files []string) ([]string, error) {
	var out []string

	for _, f := range files {
		_, err := os.Stat(filepath.Join(tree, filepath.FromSlash(f)))

		switch {
		case err == nil:
			out = append(out, f)
		case !errors.Is(err, fs.ErrNotExist):
			return nil, fmt.Errorf("generates: %w", err)
		}
	}

	slices.Sort(out)

	return slices.Compact(out), nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}

	return s
}

// Package links the functions of one package directory's files to the
// rows their constant SQL writes.
func Package(tree, dir string, files []string, searchPath []string) ([]plugin.Link, error) {
	parsed, err := parse(tree, files)
	if errors.Is(err, errUnparsed) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	// a directory may hold more than one package (a main and an ignored
	// tool); constants are each package's own
	consts := map[string]map[string]ast.Expr{}

	for _, af := range parsed {
		pkg := af.Name.Name
		if consts[pkg] == nil {
			consts[pkg] = map[string]ast.Expr{}
		}

		addConsts(consts[pkg], af.Decls)
	}

	seen := map[plugin.Link]bool{}

	var out []plugin.Link

	for _, f := range slices.Sorted(maps.Keys(parsed)) {
		af := parsed[f]

		for _, d := range goid.File(dir, path.Base(f), af) {
			fn, ok := d.Node.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}

			tables, unread := writes(fn, consts[af.Name.Name])

			from := rowIDsOf(tables, searchPath)
			if unread {
				from = append(from, Unread)
			}

			for _, id := range from {
				ln := plugin.Link{From: id, To: string(d.ID), Kind: plugin.LinkGenerates, Narrowing: Narrowing, While: plugin.WhileOn}
				if !seen[ln] {
					seen[ln] = true

					out = append(out, ln)
				}
			}
		}
	}

	slices.SortFunc(out, func(a, b plugin.Link) int {
		if c := strings.Compare(a.To, b.To); c != 0 {
			return c
		}

		return strings.Compare(a.From, b.From)
	})

	return out, nil
}

// errUnparsed is a package with a file that doesn't parse: go-sbom lists
// such a package by file, so no declaration of it is a link's target.
var errUnparsed = errors.New("a file doesn't parse")

// parse parses the files whose declarations go-sbom lists: none in a file
// its default build constraints leave out.
func parse(tree string, files []string) (map[string]*ast.File, error) {
	fset := token.NewFileSet()
	parsed := map[string]*ast.File{}
	bctx := decls.Build{}.Context()

	for _, f := range files {
		name := filepath.Join(tree, filepath.FromSlash(f))

		src, err := os.ReadFile(name) //nolint:gosec // a claimed file of the tree
		if err != nil {
			return nil, fmt.Errorf("generates: %w", err)
		}

		af, err := parser.ParseFile(fset, f, src, parser.SkipObjectResolution)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", errUnparsed, err)
		}

		if ok, err := bctx.MatchFile(filepath.Dir(name), filepath.Base(name)); err != nil || !ok {
			continue
		}

		parsed[f] = af
	}

	return parsed, nil
}

func rowIDsOf(tables []table, searchPath []string) []string {
	out := make([]string, 0, len(tables)*len(searchPath))
	for _, t := range tables {
		out = append(out, rowIDs(t, searchPath)...)
	}

	return out
}

// addConsts adds every named constant of decls with its value's
// expression; a constant without one (iota's repeats) is left out.
func addConsts(into map[string]ast.Expr, decls []ast.Decl) {
	for _, decl := range decls {
		g, ok := decl.(*ast.GenDecl)
		if !ok || g.Tok != token.CONST {
			continue
		}

		for _, spec := range g.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok || len(vs.Values) != len(vs.Names) {
				continue
			}

			for i, n := range vs.Names {
				into[n.Name] = vs.Values[i]
			}
		}
	}
}

// table is a written table as SQL names it: no schema when unqualified.
type table struct{ schema, name string }

// writes are the tables the constant SQL a function passes to its calls
// writes, function literals inside it included.
func writes(fn *ast.FuncDecl, pkgConsts map[string]ast.Expr) (tables []table, unread bool) { //nolint:nonamedreturns // what it read, and whether something wasn't
	sc := scope{pkg: pkgConsts, local: map[string]ast.Expr{}, shadowed: map[string]bool{}}
	sc.collect(fn)

	ast.Inspect(fn.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}

		constant := false
		db := databaseCall(call)

		for _, arg := range call.Args {
			if s, ok := sc.str(arg, 0); ok {
				tables = append(tables, sqlWrites(s)...)
				// a constant that is no SQL (a language, a name) leaves the call's SQL unread
				constant = constant || (db && isSQL(s))
			}

			if t, ok := sc.copyTarget(call, arg); ok {
				tables = append(tables, t)
				constant = true
			}
		}

		if db && !constant {
			unread = true
		}

		return true
	})

	return tables, unread
}

// dbCalls are the methods that run SQL in the common Go drivers (database/sql, pgx, sqlx): one
// called with no constant SQL may write rows this package can't name.
var dbCalls = []string{
	"Exec", "ExecContext", "Query", "QueryContext", "QueryRow", "QueryRowContext",
	"CopyFrom", "Queue", "MustExec", "MustExecContext", "NamedExec", "NamedExecContext",
}

func databaseCall(call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)

	// a call without arguments is no SQL call (url.Values' Query)
	return ok && len(call.Args) > 0 && slices.Contains(dbCalls, sel.Sel.Name)
}

// scope resolves names to constant strings inside one function: its own
// constants, then the package's, unless the function declares the name
// otherwise (a variable, a parameter), which makes it unknown.
type scope struct {
	pkg, local map[string]ast.Expr
	shadowed   map[string]bool
}

func (sc *scope) collect(fn *ast.FuncDecl) {
	for _, fl := range []*ast.FieldList{fn.Recv, fn.Type.Params, fn.Type.Results} {
		sc.fields(fl)
	}

	ast.Inspect(fn.Body, func(n ast.Node) bool {
		sc.declares(n)

		return true
	})
}

// declares notes what one node of a function's body declares.
func (sc *scope) declares(n ast.Node) {
	switch n := n.(type) {
	case *ast.DeclStmt:
		if g, ok := n.Decl.(*ast.GenDecl); ok {
			sc.genDecl(g)
		}
	case *ast.AssignStmt:
		if n.Tok == token.DEFINE {
			sc.idents(n.Lhs...)
		}
	case *ast.RangeStmt:
		if n.Tok == token.DEFINE {
			sc.idents(n.Key, n.Value)
		}
	case *ast.FuncLit:
		sc.fields(n.Type.Params)
		sc.fields(n.Type.Results)
	}
}

func (sc *scope) genDecl(g *ast.GenDecl) {
	if g.Tok == token.CONST {
		addConsts(sc.local, []ast.Decl{g})

		return
	}

	for _, spec := range g.Specs {
		if vs, ok := spec.(*ast.ValueSpec); ok {
			for _, name := range vs.Names {
				sc.shadowed[name.Name] = true
			}
		}
	}
}

func (sc *scope) idents(es ...ast.Expr) {
	for _, e := range es {
		if id, ok := e.(*ast.Ident); ok {
			sc.shadowed[id.Name] = true
		}
	}
}

func (sc *scope) fields(fl *ast.FieldList) {
	if fl == nil {
		return
	}

	for _, f := range fl.List {
		for _, n := range f.Names {
			sc.shadowed[n.Name] = true
		}
	}
}

// maxDepth bounds a chain of constants naming constants.
const maxDepth = 32

// str is the constant string an expression stands for.
func (sc *scope) str(e ast.Expr, depth int) (string, bool) {
	if depth > maxDepth {
		return "", false
	}

	switch e := e.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", false
		}

		s, err := strconv.Unquote(e.Value)

		return s, err == nil
	case *ast.ParenExpr:
		return sc.str(e.X, depth+1)
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return "", false
		}

		a, ok := sc.str(e.X, depth+1)
		if !ok {
			return "", false
		}

		b, ok := sc.str(e.Y, depth+1)

		return a + b, ok
	case *ast.Ident:
		if v, ok := sc.local[e.Name]; ok {
			return sc.str(v, depth+1)
		}

		if sc.shadowed[e.Name] {
			return "", false
		}

		if v, ok := sc.pkg[e.Name]; ok {
			return sc.str(v, depth+1)
		}
	}

	return "", false
}

// copyTarget is the table of a CopyFrom call's identifier argument, as
// pgx names a table to copy into: Identifier{"table"} or
// Identifier{"schema", "table"}.
func (sc *scope) copyTarget(call *ast.CallExpr, arg ast.Expr) (table, bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "CopyFrom" {
		return table{}, false
	}

	lit, ok := arg.(*ast.CompositeLit)
	if !ok || !identifierType(lit.Type) {
		return table{}, false
	}

	parts := make([]string, 0, len(lit.Elts))

	for _, el := range lit.Elts {
		s, ok := sc.str(el, 0)
		if !ok {
			return table{}, false
		}

		parts = append(parts, s)
	}

	switch len(parts) {
	case 1:
		return table{name: parts[0]}, true
	case 2:
		return table{schema: parts[0], name: parts[1]}, true
	}

	return table{}, false
}

func identifierType(e ast.Expr) bool {
	switch t := e.(type) {
	case *ast.Ident:
		return t.Name == "Identifier"
	case *ast.SelectorExpr:
		return t.Sel.Name == "Identifier"
	}

	return false
}

// writeWords are the first words of a statement that may write.
var writeWords = []string{"INSERT", "UPDATE", "DELETE", "MERGE", "WITH", "COPY", "TRUNCATE"}

// sqlWrites are the tables a string writes, if it is SQL that writes. Most
// constants passed to calls are no SQL at all, so only a string whose
// first word may start a write goes to the parser.
func sqlWrites(s string) []table {
	if !slices.Contains(writeWords, strings.ToUpper(firstWord(s))) {
		return nil
	}

	refs, err := sqlref.Refs(s)
	if err != nil {
		return nil
	}

	var out []table

	for _, r := range refs {
		if r.Write && !r.Function {
			out = append(out, table{schema: r.Schema, name: r.Name})
		}
	}

	return out
}

// isSQL tells whether a string parses as SQL statements as written; sqlref's
// parse would also take a lone word as an expression.
func isSQL(s string) bool {
	tree, err := pgquery.Parse(s)

	return err == nil && len(tree.GetStmts()) > 0
}

// firstWord skips white space, comments and opening parentheses.
func firstWord(s string) string {
	for {
		s = strings.TrimLeftFunc(s, func(r rune) bool { return unicode.IsSpace(r) || r == '(' })

		switch {
		case strings.HasPrefix(s, "--"):
			_, rest, ok := strings.Cut(s, "\n")
			if !ok {
				return ""
			}

			s = rest
		case strings.HasPrefix(s, "/*"):
			_, rest, ok := strings.Cut(s, "*/")
			if !ok {
				return ""
			}

			s = rest
		default:
			end := strings.IndexFunc(s, func(r rune) bool { return !unicode.IsLetter(r) })
			if end < 0 {
				return s
			}

			return s[:end]
		}
	}
}

// rowIDs name a table's rows in every schema an unqualified name may
// resolve to, as observe names what a test read.
func rowIDs(t table, searchPath []string) []string {
	if t.schema != "" {
		return []string{pgid.Of(pgid.Data, t.schema, t.name)}
	}

	out := make([]string, 0, len(searchPath))
	for _, s := range searchPath {
		out = append(out, pgid.Of(pgid.Data, s, t.name))
	}

	return out
}
