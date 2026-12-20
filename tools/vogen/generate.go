// Package vogen emits versioned codecs beside immutable domain values.
package vogen

import (
	"bytes"
	_ "embed"
	"fmt"
	"go/ast"
	"go/build"
	"go/format"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

func must(e error) {
	if e != nil {
		panic(e)
	}
}

var spec = regexp.MustCompile(`^wire:"[a-z][a-z0-9_]*"( since:"[1-9][0-9]*")?( until:"[1-9][0-9]*")?$`)

func included(raw string, tag reflect.StructTag, v, max int, name string) bool {
	if raw == "" {
		return false
	}
	if !spec.MatchString(raw) {
		panic(name + ": unsupported wire tag " + raw)
	}
	lo, hi := 1, max
	for name2, a := range map[string]*int{"since": &lo, "until": &hi} {
		if s, ok := tag.Lookup(name2); ok {
			n, e := strconv.Atoi(s)
			if e != nil || n < 1 || n > max {
				panic(name + ": invalid " + name2)
			}
			*a = n
		}
	}
	if lo > hi {
		panic(name + ": invalid range")
	}
	return v >= lo && v <= hi
}

//go:embed helpers.gotxt
var helpers string

const domainPath = "github.com/pangolin-framework/pangolin/domain"
const output = "zz_pangolin_vo.gen.go"

// Generate reads the buildable package in dir. Check mode never writes files.
func Generate(dir string, max int, check bool) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("vogen: %v", v)
		}
	}()
	if max < 1 || max > 128 {
		return fmt.Errorf("invalid highest wire version %d", max)
	}
	pk, e := build.Default.ImportDir(dir, 0)
	must(e)
	fs := token.NewFileSet()
	var files []*ast.File
	for _, n := range pk.GoFiles {
		if n == output {
			continue
		}
		f, e := parser.ParseFile(fs, filepath.Join(dir, n), nil, 0)
		must(e)
		files = append(files, f)
	}
	cmd := exec.Command("go", "list", "-e", "-deps", "-export", "-f", "{{.ImportPath}} {{.Export}}", ".", domainPath, "encoding/json", "bytes", "sort", "strconv", "unicode/utf8")
	cmd.Dir = dir
	b, e := cmd.Output()
	must(e)
	m := map[string]string{}
	for _, line := range strings.Split(string(b), "\n") {
		k, v, _ := strings.Cut(strings.TrimSpace(line), " ")
		m[k] = v
	}
	imp := importer.ForCompiler(fs, "gc", func(path string) (io.ReadCloser, error) { return os.Open(m[path]) })
	cfg := types.Config{Importer: imp, IgnoreFuncBodies: true, DisableUnusedImportCheck: true}
	p, e := cfg.Check(pk.Name, fs, files, nil)
	must(e)
	dom, e := imp.Import(domainPath)
	must(e)
	base := dom.Scope().Lookup("ValueObject").Type()
	var body bytes.Buffer
	emit := func(pattern string, args ...any) { fmt.Fprintf(&body, pattern, args...) }
	imports := map[string]string{}
	qualify := func(q *types.Package) string {
		if q == p {
			return ""
		}
		if q.Path() == domainPath {
			return "vo"
		}
		if _, ok := imports[q.Path()]; !ok {
			imports[q.Path()] = fmt.Sprintf("pkg%d", len(imports))
		}
		return imports[q.Path()]
	}
	codecs := false
	for _, name := range p.Scope().Names() {
		obj, ok := p.Scope().Lookup(name).(*types.TypeName)
		if !ok || obj.IsAlias() {
			continue
		}
		st, ok := obj.Type().Underlying().(*types.Struct)
		if !ok || st.NumFields() < 1 || !st.Field(0).Embedded() || !types.Identical(st.Field(0).Type(), base) {
			continue
		}
		has := func(method string) bool {
			m, _, _ := types.LookupFieldOrMethod(obj.Type(), true, p, method)
			return m != nil
		}
		var kids []string
		for i := 1; i < st.NumFields(); i++ {
			f := st.Field(i)
			if f.Exported() || f.Embedded() {
				return fmt.Errorf("%s: %s.%s must be private", fs.Position(f.Pos()), name, f.Name())
			}
			switch x := f.Type().Underlying().(type) {
			case *types.Struct:
				kids = append(kids, "x."+f.Name())
			case *types.Basic:
				if x.Info()&(types.IsInteger|types.IsBoolean|types.IsString) == 0 || x.Kind() == types.Uintptr {
					return fmt.Errorf("invalid %s.%s", name, f.Name())
				}
			default:
				return fmt.Errorf("%s: unsupported %s.%s", fs.Position(f.Pos()), name, f.Name())
			}
		}
		if len(kids) > 0 && !has("NestedValues") {
			emit("func(x %s)NestedValues()[]vo.Value{return []vo.Value{%s}}\n", name, strings.Join(kids, ","))
		}
		for v := 1; v <= max; v++ {
			suf := fmt.Sprintf("V%d", v)
			if has("Encode"+suf) || has("Read"+suf) {
				if !has("Encode"+suf) || !has("Read"+suf) {
					return fmt.Errorf("%s needs matching Encode%s and Read%s", name, suf, suf)
				}
				continue
			}
			w := "wire" + name + suf
			var fields, enc, dec, keys []string
			used := map[string]bool{}
			for i := 1; i < st.NumFields(); i++ {
				f := st.Field(i)
				tag := reflect.StructTag(st.Tag(i))
				k := tag.Get("wire")
				if !included(st.Tag(i), tag, v, max, fs.Position(f.Pos()).String()+" "+name+"."+f.Name()) {
					continue
				}
				if used[k] {
					return fmt.Errorf("%s: duplicate wire name %q in %s.%s for %s", fs.Position(f.Pos()), k, name, f.Name(), suf)
				}
				used[k] = true
				keys = append(keys, strconv.Quote(k))
				n := f.Name()
				pub := "F" + n

				typ := types.TypeString(f.Type(), qualify)
				wt, to, from := typ, "x."+n, "w."+pub
				if _, ok := f.Type().Underlying().(*types.Struct); ok {
					named, ok := types.Unalias(f.Type()).(*types.Named)
					if !ok {
						panic("anonymous struct in " + name + "." + n)
					}
					kind := named.Obj().Name()
					if named.Obj().Pkg() == dom && (kind == "List" || kind == "Set" || kind == "Dict") {
						var args, es, ds []string
						for j := 0; j < named.TypeArgs().Len(); j++ {
							arg := types.TypeString(named.TypeArgs().At(j), qualify)
							wrap := "pg" + suf + "[" + arg + "]"
							args = append(args, wrap)
							es = append(es, "wrap"+suf+"["+arg+"]")
							ds = append(ds, wrap+".value")
						}
						wt = "[]" + args[0]
						if kind == "Dict" {
							wt = "[]wirePair[" + strings.Join(args, ",") + "]"
						}
						to = "encode" + kind + "(" + to + "," + strings.Join(es, ",") + ")"
						from = "decode" + kind + "(" + from + "," + strings.Join(ds, ",") + ")"
					} else {
						wt = "pg" + suf + "[" + typ + "]"
						to = "wrap" + suf + "(" + to + ")"
						from += ".value()"
					}
					dec = append(dec, "x."+n+",err="+from+";if err!=nil{return "+name+"{},err}")
				} else {
					if f.Type().Underlying().(*types.Basic).Kind() == types.String {
						dec = append(dec, "if !safeString(string("+from+")){return "+name+"{},vo.Invalid}")
					}
					dec = append(dec, "x."+n+"="+from)
				}
				fields = append(fields, pub+" "+wt+" "+strconv.Quote("json:"+strconv.Quote(k)))
				enc = append(enc, pub+":"+to)
			}
			if len(fields) == 0 {
				continue
			}
			codecs = true
			emit("type %s struct{%s}\n", w, strings.Join(fields, ";"))
			emit("func(x %s)to%s()%s{return %s{%s}}\n", name, suf, w, w, strings.Join(enc, ","))
			emit("func(w %s)value()(x %s,err error){%s;if err=vo.Check(x);err!=nil{return %s{},err};return x,nil}\n", w, name, strings.Join(dec, ";"), name)
			emit("func(w *%s)UnmarshalJSON(b []byte)error{type plain %s;var z plain;if e:=strict(b,&z,%s);e!=nil{return e};*w=%s(z);return nil}\n", w, w, strings.Join(keys, ","), w)
			emit("func(x %s)Encode%s()([]byte,error){if e:=vo.Check(x);e!=nil{return nil,e};w:=x.to%s();if _,e:=w.value();e!=nil{return nil,e};raw,e:=json.Marshal(w);if e!=nil{return nil,e};var restored %s;if e=restored.Read%s(raw);e!=nil{return nil,e};return raw,nil}\n", name, suf, suf, name, suf)
			emit("func(x *%s)Read%s(b []byte)error{var w %s;if e:=json.Unmarshal(b,&w);e!=nil{return e};z,e:=w.value();if e==nil{*x=z};return e}\n", name, suf, w)
		}
	}

	var out bytes.Buffer
	fmt.Fprintf(&out, "// Code generated by pangolin vo. DO NOT EDIT.\npackage %s\n", pk.Name)
	if body.Len() > 0 {
		fmt.Fprintf(&out, "import vo %q\n", domainPath)
		var paths []string
		for path := range imports {
			paths = append(paths, path)
		}
		sort.Strings(paths)
		for _, path := range paths {
			alias := imports[path]
			fmt.Fprintf(&out, "import %s %q\n", alias, path)
		}
	}
	if codecs {
		out.WriteString("import (\"encoding/json\";\"bytes\";\"sort\";\"strconv\";\"unicode/utf8\")\n")
		out.WriteString(helpers)
		for v := 1; v <= max; v++ {
			fmt.Fprintf(&out, versionTemplate, v)
		}
	}
	out.Write(body.Bytes())
	data, e := format.Source(out.Bytes())
	must(e)
	path := filepath.Join(dir, output)
	// Validate generated references, including all instantiated collection codecs,
	// before replacing the last known good file.
	generated, err := parser.ParseFile(fs, path, data, 0)
	must(err)
	cfg.IgnoreFuncBodies = false
	checked, err := cfg.Check(pk.Name, fs, append(files, generated), nil)
	must(err)
	for _, name := range checked.Scope().Names() {
		obj, ok := checked.Scope().Lookup(name).(*types.TypeName)
		if !ok || obj.IsAlias() {
			continue
		}
		st, ok := obj.Type().Underlying().(*types.Struct)
		if !ok || st.NumFields() == 0 || !st.Field(0).Embedded() || !types.Identical(st.Field(0).Type(), base) {
			continue
		}
		for i := 1; i <= max; i++ {
			suffix := fmt.Sprintf("V%d", i)
			enc, _, _ := types.LookupFieldOrMethod(obj.Type(), false, checked, "Encode"+suffix)
			dec, _, _ := types.LookupFieldOrMethod(types.NewPointer(obj.Type()), false, checked, "Read"+suffix)
			if enc == nil && dec == nil {
				continue
			}
			if enc == nil || dec == nil || !validEncoder(enc) || !validReader(dec) {
				return fmt.Errorf("%s: invalid codec for %s %s", fs.Position(obj.Pos()), name, suffix)
			}
		}
	}
	old, e := os.ReadFile(path)
	if e == nil && bytes.Equal(old, data) {
		return nil
	}
	if check {
		return fmt.Errorf("%s is stale", path)
	}
	if e == nil && !bytes.HasPrefix(old, []byte("// Code generated by pangolin vo.")) {
		return fmt.Errorf("refusing to replace %s", path)
	}
	return os.WriteFile(path, data, 0644)
}

func validEncoder(m types.Object) bool {
	sig, ok := m.Type().(*types.Signature)
	return ok && sig.Recv() != nil && sig.Params().Len() == 0 && sig.Results().Len() == 2 &&
		types.Identical(sig.Results().At(0).Type(), types.NewSlice(types.Typ[types.Byte])) &&
		types.Identical(sig.Results().At(1).Type(), types.Universe.Lookup("error").Type())
}
func validReader(m types.Object) bool {
	sig, ok := m.Type().(*types.Signature)
	if !ok || sig.Recv() == nil || sig.Variadic() || sig.Params().Len() != 1 || sig.Results().Len() != 1 {
		return false
	}
	_, ptr := sig.Recv().Type().(*types.Pointer)
	return ptr && types.Identical(sig.Params().At(0).Type(), types.NewSlice(types.Typ[types.Byte])) && types.Identical(sig.Results().At(0).Type(), types.Universe.Lookup("error").Type())
}

const versionTemplate = `
type pgV%[1]d[T interface{ vo.Value;EncodeV%[1]d()([]byte,error) }] struct{x T}
func wrapV%[1]d[T interface{vo.Value;EncodeV%[1]d()([]byte,error)}](x T)pgV%[1]d[T]{return pgV%[1]d[T]{x}}
func(n pgV%[1]d[T])value()(T,error){return n.x,vo.Check(n.x)}
func(n pgV%[1]d[T])MarshalJSON()([]byte,error){return n.x.EncodeV%[1]d()}
func(n *pgV%[1]d[T])UnmarshalJSON(b []byte)error{
 var x T
 reader,ok:=any(&x).(interface{ReadV%[1]d([]byte)error})
 if !ok{return vo.Invalid}
 if e:=reader.ReadV%[1]d(b);e!=nil{return e}
 n.x=x;return nil
}
`
