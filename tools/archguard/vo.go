package archguard

import (
	"fmt"
	"go/ast"
	"go/importer"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"reflect"
	"strings"
)

func checkVO(fs *token.FileSet, files []parsedFile, path, dir, exports string, vs *[]Violation) error {
	var b []byte
	var e error
	if exports == "" {
		cmd := exec.Command("go", "list", "-e", "-deps", "-export", "-f", "{{.ImportPath}} {{.Export}}", ".")
		cmd.Dir = dir
		b, e = cmd.Output()
	} else {
		b, e = os.ReadFile(exports)
	}
	if e != nil {
		return e
	}
	deps := map[string]string{}
	for _, s := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(s, " ")
		if ok {
			deps[k] = strings.TrimSpace(v)
		}
	}
	imp := importer.ForCompiler(fs, "gc", func(path string) (io.ReadCloser, error) { return os.Open(deps[path]) })
	cfg := types.Config{Importer: imp}
	info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Instances: map[*ast.Ident]types.Instance{}}
	var src []*ast.File
	for _, pf := range files {
		src = append(src, pf.file)
	}
	pkg, e := cfg.Check(path, fs, src, info)
	if e != nil {
		return e
	}
	dom, e := imp.Import("github.com/pangolin-framework/pangolin/domain")
	if e != nil {
		return e
	}
	get := func(n string) *types.Interface { return dom.Scope().Lookup(n).Type().Underlying().(*types.Interface) }
	custom, nested, value := get("Custom"), get("Nested"), get("Value")
	var special func(types.Type) bool
	special = func(t types.Type) bool {
		if t == nil {
			return false
		}
		if types.Implements(t, custom) {
			return true
		}
		switch s := t.Underlying().(type) {
		case *types.Struct:
			for i := 0; i < s.NumFields(); i++ {
				if special(s.Field(i).Type()) {
					return true
				}
			}
		case *types.Array:
			return special(s.Elem())
		}
		return false
	}
	for _, pf := range files {
		warn := func(n ast.Node, code string) {
			*vs = append(*vs, Violation{code, pf.relSlash, fs.Position(n.Pos()).Line, fmt.Sprint(code), "use VO accessors and domain.Equal"})
		}
		ast.Inspect(pf.file, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.MapType:
				if special(info.TypeOf(x.Key)) {
					warn(x, "VO_MAP")
				}
			case *ast.BinaryExpr:
				if (x.Op == token.EQL || x.Op == token.NEQ) && (special(info.TypeOf(x.X)) || special(info.TypeOf(x.Y))) {
					warn(x, "VO_EQUAL")
				}
			case *ast.TypeSpec:
				if x.Assign.IsValid() {
					break
				}
				t := pkg.Scope().Lookup(x.Name.Name)
				if t == nil {
					break
				}
				typ := t.Type()
				st, ok := typ.Underlying().(*types.Struct)
				if !ok || st.NumFields() < 1 || !st.Field(0).Embedded() || !types.Identical(st.Field(0).Type(), dom.Scope().Lookup("ValueObject").Type()) {
					break
				}
				if !types.Implements(typ, value) {
					warn(x, "VO_VALIDATE")
				}
				if types.Implements(types.NewPointer(typ), custom) && !types.Implements(typ, custom) {
					warn(x, "VO_OVERRIDE")
				}
				need := false
				names := map[string]bool{}
				for i := 1; i < st.NumFields(); i++ {
					f := st.Field(i)
					if types.Implements(f.Type(), value) {
						need = true
					} else if _, ok := f.Type().Underlying().(*types.Basic); !ok {
						warn(x, "VO_MUTABLE")
					}
					if f.Exported() {
						warn(x, "VO_PUBLIC")
					}
					k := reflect.StructTag(st.Tag(i)).Get("wire")
					if k != "" && names[k] {
						warn(x, "VO_DUPLICATE")
					}
					names[k] = true
				}
				if need && !types.Implements(typ, nested) {
					warn(x, "VO_CHILD")
				}
			}
			return true
		})
	}
	return nil
}

func declaresValueObject(files []parsedFile) bool {
	for _, pf := range files {
		for _, d := range pf.file.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok || g.Tok != token.TYPE {
				continue
			}
			for _, spec := range g.Specs {
				st, ok := spec.(*ast.TypeSpec).Type.(*ast.StructType)
				if !ok {
					continue
				}
				for _, field := range st.Fields.List {
					if len(field.Names) != 0 {
						continue
					}
					if ref, ok := field.Type.(*ast.SelectorExpr); ok && ref.Sel.Name == "ValueObject" {
						if id, ok := ref.X.(*ast.Ident); ok && pf.imports[id.Name] == "github.com/pangolin-framework/pangolin/domain" {
							return true
						}
					}
				}
			}
		}
	}
	return false
}
