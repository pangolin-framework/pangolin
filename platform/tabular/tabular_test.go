package tabular_test

import (
	"bytes"
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/platform/tabular"
)

func TestCSVCodecFormulaInjectionAndRowErrors(t *testing.T) {
	type rec struct {
		Name  string
		Count int
	}
	codec := tabular.CSVCodec[rec]{
		Columns: []tabular.Column[rec]{
			{Header: "name", Required: true, Format: func(r rec) string { return r.Name }, Parse: func(r *rec, s string) error { r.Name = s; return nil }},
			{Header: "count", Required: true, Format: func(r rec) string { return strconv.Itoa(r.Count) }, Parse: func(r *rec, s string) error {
				n, err := strconv.Atoi(s)
				if err != nil {
					return err
				}
				r.Count = n
				return nil
			}},
		},
	}
	var buf bytes.Buffer
	if err := codec.Export(context.Background(), &buf, []rec{{Name: "=CMD|' /C calc'!A0", Count: 5}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "'=CMD") {
		t.Fatalf("CSV formula injection not neutralized: %q", buf.String())
	}

	input := "name,count\nalice,10\n,20\nbob,notanint\n"
	rows, rowErrs, err := codec.Import(context.Background(), strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Name != "alice" || len(rowErrs) != 2 || rowErrs[0].Row != 3 || rowErrs[1].Row != 4 {
		t.Fatalf("Import = (rows=%+v, errs=%+v)", rows, rowErrs)
	}
}
