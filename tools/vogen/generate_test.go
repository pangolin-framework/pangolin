package vogen

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestGeneratedContracts(t *testing.T) {
	must(Generate("fixture/shipment", 2, true))
	if e := Generate("fixture", 2, true); e != nil {
		t.Fatal(e)
	}
	if e := Generate("fixture", 0, true); e == nil {
		t.Fatal("accepted version zero")
	}
	dir := t.TempDir()
	root, e := filepath.Abs("../..")
	if e != nil {
		t.Fatal(e)
	}
	mod := "module example.org/values\n\ngo 1.27.0\n\nrequire " + "github.com/pangolin-framework/pangolin" + " v0.0.0\nreplace " + "github.com/pangolin-framework/pangolin" + " => " + filepath.ToSlash(root) + "\n"
	must(os.WriteFile(filepath.Join(dir, "go.mod"), []byte(mod), 0644))
	data, e := os.ReadFile("fixture/model.go")
	must(e)
	path := filepath.Join(dir, "model.go")
	must(os.WriteFile(path, data, 0644))
	if e := Generate(dir, 2, true); e == nil {
		t.Fatal("expected missing output")
	}
	must(Generate(dir, 2, false))
	must(Generate(dir, 2, true))
	for _, n := range []string{"codec_test.go", "compat_test.go", "review_test.go"} {
		b, e := os.ReadFile(filepath.Join("fixture", n))
		must(e)
		must(os.WriteFile(filepath.Join(dir, n), b, 0644))
	}
	cmd := exec.Command("go", "test", "-count=1", ".")
	cmd.Dir = dir
	if out, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("%s: %v", out, e)
	}
	// Named results have the same method signature as unnamed results.
	manual := filepath.Join(dir, "manual.go")
	source := []byte(`package store
 import "github.com/pangolin-framework/pangolin/domain"
 type Manual struct{ domain.ValueObject; value int }
 func (Manual) Validate() error{return nil}
 func (Manual) EncodeV1() (data []byte,err error){return []byte("{}"),nil}
 func (*Manual) ReadV1(b []byte)error{return nil}
 `)
	must(os.WriteFile(manual, source, 0644))
	must(Generate(dir, 2, true))
	must(os.WriteFile(manual, bytes.Replace(source, []byte("(*Manual)"), []byte("(Manual)"), 1), 0644))
	if e := Generate(dir, 2, false); e == nil {
		t.Fatal("accepted non-mutating reader")
	}
	must(os.WriteFile(manual, source, 0644))
	for _, tag := range []string{"since:\"0\"", "since:\"4\"", "since:\"a\"", "since:\"3\" until:\"2\"", "Since:\"2\"", "since:\"2\" since:\"3\""} {
		must(os.WriteFile(path, bytes.Replace(data, []byte("since:\"2\""), []byte(tag), 1), 0644))
		if e := Generate(dir, 3, false); e == nil {
			t.Fatal("accepted invalid tag", tag)
		}
	}
}
