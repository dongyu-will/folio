package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func importAlias(f *ast.File, importPath, defaultName string) string {
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil || p != importPath {
			continue
		}
		if imp.Name != nil {
			if imp.Name.Name == "." || imp.Name.Name == "_" {
				return ""
			}
			return imp.Name.Name
		}
		return defaultName
	}
	return ""
}

func isViewFile(name string) bool {
	return strings.HasSuffix(name, "_view.go") ||
		name == "mindmap.go" ||
		name == "workspace.go" ||
		name == "main.go" ||
		name == "figma_assets.go"
}

func exprContainsSelector(expr ast.Expr, pkgAlias string, names ...string) bool {
	if pkgAlias == "" || expr == nil {
		return false
	}
	found := false
	ast.Inspect(expr, func(n ast.Node) bool {
		if found {
			return false
		}
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		id, ok := sel.X.(*ast.Ident)
		if !ok || id.Name != pkgAlias {
			return true
		}
		if slices.Contains(names, sel.Sel.Name) {
			found = true
			return false
		}
		return true
	})
	return found
}

func TestCodebaseInvariants(t *testing.T) {
	fset := token.NewFileSet()

	rootEntries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read repo root: %v", err)
	}
	for _, entry := range rootEntries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}

		if name != "theme.go" && isViewFile(name) {
			styleAlias := importAlias(f, "github.com/egoist/mygo/style", "style")
			if styleAlias != "" {
				ast.Inspect(f, func(n ast.Node) bool {
					call, ok := n.(*ast.CallExpr)
					if !ok {
						return true
					}
					sel, ok := call.Fun.(*ast.SelectorExpr)
					if !ok {
						return true
					}
					id, ok := sel.X.(*ast.Ident)
					if ok && id.Name == styleAlias && sel.Sel.Name == "Hex" {
						pos := fset.Position(call.Pos())
						t.Errorf("%s:%d: use a semantic field on palette in theme.go (light/dark) instead of %s.Hex(...)", pos.Filename, pos.Line, styleAlias)
					}
					return true
				})
			}
		}

		if name != "motion.go" && isViewFile(name) {
			timeAlias := importAlias(f, "time", "time")
			uiAlias := importAlias(f, "github.com/egoist/mygo/ui", "ui")
			if timeAlias != "" {
				ast.Inspect(f, func(n ast.Node) bool {
					switch node := n.(type) {
					case *ast.GenDecl:
						if node.Tok != token.CONST {
							return true
						}
						for _, spec := range node.Specs {
							vs, ok := spec.(*ast.ValueSpec)
							if !ok {
								continue
							}
							for _, val := range vs.Values {
								if exprContainsSelector(val, timeAlias, "Millisecond") {
									pos := fset.Position(val.Pos())
									t.Errorf("%s:%d: define animation duration constants centrally in motion.go instead of %s.Millisecond in view files", pos.Filename, pos.Line, timeAlias)
								}
							}
						}
					case *ast.CompositeLit:
						if uiAlias == "" {
							return true
						}
						if exprContainsSelector(node.Type, uiAlias, "Animation", "Transition", "SpringOptions", "Keyframe") {
							for _, elt := range node.Elts {
								if exprContainsSelector(elt, timeAlias, "Millisecond", "Second") {
									pos := fset.Position(elt.Pos())
									t.Errorf("%s:%d: define %s animation/transition timings centrally in motion.go instead of inlining durations in view files", pos.Filename, pos.Line, uiAlias)
								}
							}
						}
					}
					return true
				})
			}
		}
	}

	notebookDir := filepath.Join("internal", "notebook")
	nbEntries, err := os.ReadDir(notebookDir)
	if err != nil {
		t.Fatalf("read %s: %v", notebookDir, err)
	}
	for _, entry := range nbEntries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		path := filepath.Join(notebookDir, name)
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		jsonAlias := importAlias(f, "encoding/json", "json")
		if jsonAlias == "" {
			continue
		}
		ast.Inspect(f, func(n ast.Node) bool {
			assign, ok := n.(*ast.AssignStmt)
			if !ok || len(assign.Lhs) != 1 || len(assign.Rhs) != 1 {
				return true
			}
			lhs, ok := assign.Lhs[0].(*ast.Ident)
			if !ok || lhs.Name != "_" {
				return true
			}
			call, ok := assign.Rhs[0].(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			id, ok := sel.X.(*ast.Ident)
			if ok && id.Name == jsonAlias && sel.Sel.Name == "Unmarshal" {
				pos := fset.Position(assign.Pos())
				t.Errorf("%s:%d: handle and wrap the error from %s.Unmarshal(...) with fmt.Errorf(\"...: %%w\", err) instead of discarding it with _ =", pos.Filename, pos.Line, jsonAlias)
			}
			return true
		})
	}
}

func TestReactiveMotionInvariants(t *testing.T) {
	fset := token.NewFileSet()

	// 1. actionBarKey in mindmap_canvas_view.go must not re-add continuous camera or screen-space box fields.
	canvasFile, err := parser.ParseFile(fset, "mindmap_canvas_view.go", nil, 0)
	if err != nil {
		t.Fatalf("parse mindmap_canvas_view.go: %v", err)
	}
	forbiddenKeyFields := map[string]bool{
		"selectedX": true,
		"selectedY": true,
		"selectedW": true,
		"selectedH": true,
		"camX":      true,
		"camY":      true,
		"camScale":  true,
	}
	foundActionBarKey := false
	ast.Inspect(canvasFile, func(n ast.Node) bool {
		ts, ok := n.(*ast.TypeSpec)
		if !ok || ts.Name.Name != "actionBarKey" {
			return true
		}
		foundActionBarKey = true
		st, ok := ts.Type.(*ast.StructType)
		if !ok {
			t.Fatalf("actionBarKey is not a struct")
		}
		for _, field := range st.Fields.List {
			for _, name := range field.Names {
				if forbiddenKeyFields[name.Name] {
					pos := fset.Position(name.Pos())
					t.Errorf("%s:%d: actionBarKey must not contain continuous coordinate field %q; position overlays via reactive style closures instead", pos.Filename, pos.Line, name.Name)
				}
			}
		}
		return false
	})
	if !foundActionBarKey {
		t.Fatal("expected type actionBarKey in mindmap_canvas_view.go")
	}

	// 2. secondPane in pdf_view.go must not re-wrap showNotesPane in ui.Dynamic / ui.DynamicOn.
	pdfFile, err := parser.ParseFile(fset, "pdf_view.go", nil, 0)
	if err != nil {
		t.Fatalf("parse pdf_view.go: %v", err)
	}
	uiAlias := importAlias(pdfFile, "github.com/egoist/mygo/ui", "ui")
	foundSecondPane := false
	ast.Inspect(pdfFile, func(n ast.Node) bool {
		assign, ok := n.(*ast.AssignStmt)
		if !ok || len(assign.Lhs) != 1 || len(assign.Rhs) != 1 {
			return true
		}
		lhs, ok := assign.Lhs[0].(*ast.Ident)
		if !ok || lhs.Name != "secondPane" {
			return true
		}
		foundSecondPane = true
		if exprContainsSelector(assign.Rhs[0], uiAlias, "Dynamic", "DynamicOn") {
			pos := fset.Position(assign.Pos())
			t.Errorf("%s:%d: secondPane must not wrap showNotesPane in %s.Dynamic; pass reactive widthFn/heightFn closures instead", pos.Filename, pos.Line, uiAlias)
		}
		return false
	})
	if !foundSecondPane {
		t.Fatal("expected secondPane definition in pdf_view.go")
	}
}
