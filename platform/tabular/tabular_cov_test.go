package tabular_test

import (
	"bytes"
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/platform/tabular"
)

func TestCSVCodecEdgeCasesAndFormulaGuard(t *testing.T) {
	ctx := context.Background()
	type item struct {
		Name string
		Qty  int
	}
	codec := tabular.CSVCodec[item]{
		Columns: []tabular.Column[item]{
			{Header: "name", Required: true, Format: func(i item) string { return i.Name }, Parse: func(i *item, s string) error { i.Name = s; return nil }},
			{Header: "qty", Format: func(i item) string { return strconv.Itoa(i.Qty) }, Parse: func(i *item, s string) error {
				n, err := strconv.Atoi(s)
				if err != nil {
					return err
				}
				i.Qty = n
				return nil
			}},
		},
		MaxErrors: 2,
	}

	// Nil / empty guardrails.
	var buf bytes.Buffer
	if err := (tabular.CSVCodec[item]{}).Export(ctx, &buf, nil); !errors.Is(err, tabular.ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, err := (tabular.CSVCodec[item]{}).Import(ctx, strings.NewReader("a\n")); !errors.Is(err, tabular.ErrInvalid) {
		t.Fatal(err)
	}
	// Formula guard sanitizes =, +, -, @, \t, \r by default.
	for _, s := range []string{"=SUM(1)", "+cmd", "-1", "@foo", "\tx", "\rx"} {
		if got := tabular.SanitizeCSVCell(s); !strings.HasPrefix(got, "'") {
			t.Fatalf("SanitizeCSVCell(%q) = %q, want quote prefix", s, got)
		}
	}
	if tabular.SanitizeCSVCell("") != "" || tabular.SanitizeCSVCell("safe") != "safe" {
		t.Fatal("unexpected sanitize result for safe input")
	}

	// Cancelled context stops Export & Import.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := codec.Export(cctx, &buf, []item{{Name: "a", Qty: 1}}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, _, err := codec.Import(cctx, strings.NewReader("name,qty\na,1\n")); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}

	// Import reports bounded RowErrors (required missing, invalid int, CSV parse error capped at MaxErrors=2).
	badCSV := "name,qty\n,1\nok,notanint\n\"unterminated\n"
	items, rowErrs, err := codec.Import(ctx, strings.NewReader(badCSV))
	if err != nil || len(items) != 0 || len(rowErrs) != 2 {
		t.Fatalf("Import badCSV = (%+v, %+v, %v)", items, rowErrs, err)
	}
	// Empty reader returns EOF error.
	if _, _, err := codec.Import(ctx, strings.NewReader("")); err == nil {
		t.Fatal("expected EOF error on empty reader")
	}
}
