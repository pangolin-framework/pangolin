package archguard_test

import (
	"github.com/pangolin-framework/pangolin/tools/archguard"
	"os"
	"path/filepath"
	"testing"
)

func TestValueObjectGuards(t *testing.T) {
	dir := t.TempDir()
	root, e := filepath.Abs("../..")
	if e != nil {
		t.Fatal(e)
	}
	write := func(name, data string) {
		if e := os.WriteFile(filepath.Join(dir, name), []byte(data), 0644); e != nil {
			t.Fatal(e)
		}
	}
	write("go.mod", "module example.org/consumer\n\ngo 1.27.0\n\nrequire github.com/pangolin-framework/pangolin v0.0.0\nreplace github.com/pangolin-framework/pangolin => "+filepath.ToSlash(root)+"\n")
	write("model.go", `package consumer
import vo "github.com/pangolin-framework/pangolin/domain"
type Code struct{vo.ValueObject; x string}
func(c Code)Validate()error{return nil}
func(c Code)EqualityComponents()[]string{return []string{c.x}}
type Alias=Code
type Pair struct{a,b Alias}
func wrong(a,b Pair)bool{return a==b}
var native map[Alias]string
type Unsafe struct{vo.ValueObject; Shared []string; code Code}
func(c *Unsafe)EqualityComponents()[]string{return nil}
`)
	issues, e := archguard.Check(archguard.Config{RootDir: dir})
	if e != nil {
		t.Fatal(e)
	}
	rules := map[string]bool{}
	for _, v := range issues {
		rules[v.Rule] = true
	}
	for _, rule := range []string{"VO_MAP", "VO_EQUAL", "VO_VALIDATE", "VO_OVERRIDE", "VO_MUTABLE", "VO_PUBLIC", "VO_CHILD"} {
		if !rules[rule] {
			t.Errorf("missing %s in %v", rule, issues)
		}
	}
}
