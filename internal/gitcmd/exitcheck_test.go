// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package gitcmd

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Executor.Run returns a nil error when git fails, so `if err != nil` alone
// reads a failure as empty output. errcheck cannot see that, which is how
// sixteen callers came to report success after a failed command. This test reads
// the source and rejects a call whose Result is never examined.
func TestRunCallersExamineTheResult(t *testing.T) {
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	calls := 0

	for _, dir := range []string{"cmd", "internal", "pkg"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			found, unread := unreadRunResults(file)
			calls += found
			for _, pos := range unread {
				t.Errorf("%s: git failure is ignored; read ExitCode or Error, use RunOutput, "+
					"or discard with `_, _ =` and a reason", fset.Position(pos))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	// The repository has far more calls than this. Finding few means the matcher
	// stopped recognizing them, and the test would pass without checking.
	if calls < 50 {
		t.Errorf("recognized %d Run calls, want at least 50", calls)
	}
}

func TestUnreadRunResults(t *testing.T) {
	tests := []struct {
		name string
		body string
		want int
	}{
		{"only err checked", `r, err := e.Run(ctx, dir, "log"); if err != nil { return }; use(r.Stdout)`, 1},
		{"result blank, err kept", `if _, err := e.RunWithEnv(ctx, dir, env, "fetch"); err != nil { return }`, 1},
		{"bare statement", `e.Run(ctx, dir, "log")`, 1},
		{"read before reassignment only", `r, err := e.Run(ctx, dir, "a"); if r.ExitCode != 0 { return }; r, err = e.Run(ctx, dir, "b"); use(err)`, 1},
		{"inside a closure", `f := func() { r, _ := e.Run(ctx, dir, "a"); use(r.Stdout) }; f()`, 1},
		{"same name read in another function", `f := func() { r, _ := e.Run(ctx, dir, "a"); use(r.Stdout) }; g := func(r *R) { use(r.ExitCode) }; f(); g(nil)`, 1},
		{"exit code read", `r, err := e.Run(ctx, dir, "log"); if err != nil || r.ExitCode != 0 { return }`, 0},
		{"both branches read afterwards", `var r *R; if x { r, err = e.Run(ctx, dir, "a") } else { r, err = e.Run(ctx, dir, "b") }; use(r)`, 0},
		{"both branches unread", `var r *R; if x { r, err = e.Run(ctx, dir, "a") } else { r, err = e.Run(ctx, dir, "b") }; use(r.Stdout)`, 2},
		{"declared in separate blocks", `if x { r, _ := e.Run(ctx, dir, "a"); use(r.Stdout) }; if y { r, _ := e.Run(ctx, dir, "b"); use(r) }`, 1},
		{"error read", `r, _ := e.Run(ctx, dir, "log"); use(r.Error)`, 0},
		{"read in a closure", `r, _ := e.Run(ctx, dir, "log"); func() { use(r.ExitCode) }()`, 0},
		{"result handed on", `r, _ := e.Run(ctx, dir, "log"); use(r)`, 0},
		{"returned directly", `return e.Run(ctx, dir, "log")`, 0},
		{"explicit discard", `_, _ = e.Run(ctx, dir, "fetch")`, 0},
		{"unrelated Run", `err := cmd.Run(); use(err)`, 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src := "package p\nfunc f() {\n" + tt.body + "\n}\n"
			file, err := parser.ParseFile(token.NewFileSet(), "p.go", src, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			if _, unread := unreadRunResults(file); len(unread) != tt.want {
				t.Errorf("unread results = %d, want %d", len(unread), tt.want)
			}
		})
	}
}

// unreadRunResults returns how many executor calls file contains and the
// positions of those whose Result is neither examined nor handed on.
//
// It works on syntax alone. A call is recognized by its name and by having at
// least three arguments (context, directory, git arguments), which leaves out
// exec.Cmd.Run and testing.T.Run. A result counts as examined when, between the
// call and the next assignment to the same variable in the same function,
// ExitCode or Error is read or the variable itself is passed or returned. A plain
// assignment in a sibling block, such as the else of an if, is an alternative to
// the call and does not end its range.
func unreadRunResults(file *ast.File) (calls int, unread []token.Pos) {
	ast.Inspect(file, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok && isRunCall(call) {
			calls++
		}

		var body *ast.BlockStmt
		switch fn := n.(type) {
		case *ast.FuncDecl:
			body = fn.Body
		case *ast.FuncLit:
			body = fn.Body
		}
		if body != nil {
			unread = append(unread, unreadIn(body)...)
		}
		return true
	})

	return calls, unread
}

func unreadIn(body *ast.BlockStmt) []token.Pos {
	type assignment struct {
		name string
		stmt *ast.AssignStmt
		run  bool
	}
	var assigned []assignment
	var unread []token.Pos

	ast.Inspect(body, func(n ast.Node) bool {
		switch s := n.(type) {
		case *ast.FuncLit:
			return false // examined as a function of its own
		case *ast.ExprStmt:
			if call, ok := s.X.(*ast.CallExpr); ok && isRunCall(call) {
				unread = append(unread, s.Pos())
			}
		case *ast.AssignStmt:
			run := false
			if len(s.Rhs) == 1 {
				call, ok := s.Rhs[0].(*ast.CallExpr)
				run = ok && isRunCall(call)
			}
			for i, lhs := range s.Lhs {
				if id, ok := lhs.(*ast.Ident); ok {
					assigned = append(assigned, assignment{id.Name, s, run && i == 0})
				}
			}
			if run && isBlank(s.Lhs[0]) && !isBlank(s.Lhs[len(s.Lhs)-1]) {
				unread = append(unread, s.Pos())
			}
		}
		return true
	})

	for i, a := range assigned {
		if !a.run || a.name == "_" {
			continue
		}
		end := body.End()
		if next := slices.IndexFunc(assigned[i+1:], func(b assignment) bool {
			return b.name == a.name && (b.stmt.Tok == token.DEFINE || !siblings(body, a.stmt.Pos(), b.stmt.Pos()))
		}); next >= 0 {
			end = assigned[i+1+next].stmt.Pos()
		}
		if !examined(body, a.name, a.stmt.End(), end) {
			unread = append(unread, a.stmt.Pos())
		}
	}

	return unread
}

// siblings reports whether a and b lie in different blocks of which neither
// contains the other.
func siblings(body *ast.BlockStmt, a, b token.Pos) bool {
	blockA, blockB := innermostBlock(body, a), innermostBlock(body, b)
	contains := func(n ast.Node, pos token.Pos) bool { return n.Pos() <= pos && pos < n.End() }
	return !contains(blockA, b) && !contains(blockB, a)
}

func innermostBlock(body *ast.BlockStmt, pos token.Pos) ast.Node {
	var innermost ast.Node = body
	ast.Inspect(body, func(n ast.Node) bool {
		if n == nil || pos < n.Pos() || pos >= n.End() {
			return false
		}
		switch n.(type) {
		case *ast.BlockStmt, *ast.CaseClause, *ast.CommClause:
			innermost = n
		}
		return true
	})
	return innermost
}

func examined(body *ast.BlockStmt, name string, from, to token.Pos) bool {
	found := false
	targets := map[*ast.Ident]bool{} // being assigned to is not being read
	ast.Inspect(body, func(n ast.Node) bool {
		if assign, ok := n.(*ast.AssignStmt); ok {
			for _, lhs := range assign.Lhs {
				if id, ok := lhs.(*ast.Ident); ok {
					targets[id] = true
				}
			}
		}
		if sel, ok := n.(*ast.SelectorExpr); ok {
			id, ok := sel.X.(*ast.Ident)
			if !ok || id.Name != name {
				return true
			}
			if id.Pos() >= from && id.Pos() < to && (sel.Sel.Name == "ExitCode" || sel.Sel.Name == "Error") {
				found = true
			}
			return false // r.Stdout is not a use of r itself
		}
		if id, ok := n.(*ast.Ident); ok && !targets[id] && id.Name == name && id.Pos() >= from && id.Pos() < to {
			found = true
		}
		return !found
	})

	return found
}

func isRunCall(call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	return ok && len(call.Args) >= 3 && (sel.Sel.Name == "Run" || sel.Sel.Name == "RunWithEnv")
}

func isBlank(e ast.Expr) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == "_"
}
