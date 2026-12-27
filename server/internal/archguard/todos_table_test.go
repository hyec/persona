package archguard

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// todosTableQuery is the to-do table where SQL names one: after a keyword that takes a table, later in a FROM list, as
// a column's qualifier in an expression, or handed to a catalog function.
var todosTableQuery = regexp.MustCompile(`(?i)\b(?:from|join|into|update|table|only|using|references|truncate|lock|on)\s+(?:only\s+)?(?:public\.)?"?todos\b"?(?:[\s,;()]|$)` +
	`|\bfrom\s[^;()]*,\s*(?:public\.)?"?todos\b"?(?:[\s,;()]|$)|\b(?:to_regclass|regclass)\s*\(?\s*'(?:public\.)?todos'|'(?:public\.)?todos'::regclass`)

// todosTableSQL is what makes a string SQL rather than a sentence, a route or a message about to-dos.
var todosTableSQL = regexp.MustCompile(`\b(?:SELECT|INSERT|UPDATE|DELETE|FROM|JOIN|TABLE|TRUNCATE|MERGE|COPY|select|insert into|delete from|to_regclass)\b`)

// todosTableSeeds are the programs outside internal/db that write rows of their own throwaway database: a soak test's
// seed is a fixture, like a _test.go file's.
var todosTableSeeds = []string{"scripts/fleetsoak"}

// todosTableQueries are the lines of f where a string, joined with + or not, queries the to-do table.
func todosTableQueries(fset *token.FileSet, f *ast.File) []int {
	var lines []int
	ast.Inspect(f, func(n ast.Node) bool {
		e, ok := n.(ast.Expr)
		if !ok {
			return true
		}
		text, ok := joinedText(e)
		if !ok {
			return true
		}
		if todosTableSQL.MatchString(text) && todosTableQuery.MatchString(text) {
			lines = append(lines, fset.Position(e.Pos()).Line)
		}
		return false // its parts were read as one string
	})
	return lines
}

// joinedText is a string literal, or a + chain that holds one, with a ? for each part that is no literal: a query
// split over several literals is read whole.
func joinedText(e ast.Expr) (string, bool) {
	switch e := e.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", false
		}
		text, err := strconv.Unquote(e.Value)
		return text, err == nil
	case *ast.ParenExpr:
		return joinedText(e.X)
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return "", false
		}
		left, okLeft := joinedText(e.X)
		right, okRight := joinedText(e.Y)
		if !okLeft {
			left = "?"
		}
		if !okRight {
			right = "?"
		}
		return left + right, okLeft || okRight
	}
	return "", false
}

// scanTodosTable names each production query of the to-do table outside internal/db, as path:line under the module.
func scanTodosTable(root string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if d.Name() == "testdata" || rel == "internal/db" || slices.Contains(todosTableSeeds, rel) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		for _, line := range todosTableQueries(fset, f) {
			out = append(out, rel+":"+strconv.Itoa(line))
		}
		return nil
	})
	return out, err
}

// TestTodosTableStaysInDB keeps the SQL of the to-do table in internal/db, where one constant names the table, so the
// storage split (#34278) has one layer to change.
func TestTodosTableStaysInDB(t *testing.T) {
	found, err := scanTodosTable(serverDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range found {
		t.Error(guardDiagnostic(t.Name(), at+" queries the to-do table outside internal/db",
			"Move the query into a function of internal/db that names the table with todosTable, and call it"))
	}
}

func TestTodosTableGuardCatchesPlantedQueries(t *testing.T) {
	planted := map[string]string{
		"internal/a/plain.go":       "package a\nconst q = `SELECT id FROM todos WHERE id = $1`\n",
		"internal/a/lines.go":       "package a\nconst q = `UPDATE\n\ttodos AS t SET title = ''`\n",
		"internal/a/joined.go":      "package a\nvar cols = \"id\"\nvar q = \"SELECT \" + cols + \" FROM \" +\n\t\"todos t\"\n",
		"internal/a/nested.go":      "package a\nconst q = `SELECT EXISTS (SELECT 1 FROM todo_agents a JOIN todos t ON t.id = a.todo_id)`\n",
		"internal/a/list.go":        "package a\nconst q = `SELECT 1 FROM settings s, todos t`\n",
		"internal/a/insert.go":      "package a\nconst q = `INSERT INTO public.todos(id) VALUES ($1)`\n",
		"internal/a/catalog.go":     "package a\nconst q = `SELECT to_regclass('todos') IS NOT NULL`\n",
		"cmd/tool/main.go":          "package main\nfunc main() { run(`DELETE FROM todos`) }\n",
		"internal/db/own.go":        "package db\nconst q = `SELECT id FROM todos`\n",
		"internal/a/a_test.go":      "package a\nconst q = `SELECT id FROM todos`\n",
		"internal/a/testdata/x.go":  "package a\nconst q = `SELECT id FROM todos`\n",
		"scripts/fleetsoak/seed.go": "package main\nconst q = `INSERT INTO todos(id) VALUES ('a')`\n",
		"internal/a/fine.go": "package a\n// SELECT id FROM todos\nvar s = []string{`todos`, `/api/v1/todos`, `cannot read from todos: %v`,\n" +
			"\t`SELECT todo_id FROM todo_agents`, `SELECT 1 FROM todos_archive`, `SELECT key, 'todos' FROM settings`}\n",
	}
	root := t.TempDir()
	for name, src := range planted {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := scanTodosTable(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"cmd/tool/main.go:2", "internal/a/catalog.go:2", "internal/a/insert.go:2", "internal/a/joined.go:3",
		"internal/a/lines.go:2", "internal/a/list.go:2", "internal/a/nested.go:2", "internal/a/plain.go:2"}
	if !slices.Equal(got, want) {
		t.Errorf("planted queries\n got %v\nwant %v", got, want)
	}
}
