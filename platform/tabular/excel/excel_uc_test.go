package excel_test

import (
	"bytes"
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/platform/tabular"
	"github.com/pangolin-framework/pangolin/platform/tabular/excel"
	"github.com/xuri/excelize/v2"
)

func TestUC_TAB_01_ExcelStreamingAndFormulaDefense(t *testing.T) {
	type item struct {
		Name string
		Qty  int
	}
	cols := []tabular.Column[item]{
		{
			Header:   "name",
			Required: true,
			Format:   func(v item) string { return v.Name },
			Parse:    func(v *item, s string) error { v.Name = s; return nil },
		},
		{
			Header:   "qty",
			Required: true,
			Format:   func(v item) string { return strconv.Itoa(v.Qty) },
			Parse: func(v *item, s string) error {
				n, err := strconv.Atoi(s)
				if err != nil {
					return err
				}
				v.Qty = n
				return nil
			},
		},
	}

	t.Run("happy-streaming-export-and-import-roundtrip", func(t *testing.T) {
		codec := excel.XLSXCodec[item]{Columns: cols, SheetName: "Inventory"}
		in := []item{{Name: "widget", Qty: 3}, {Name: "gadget", Qty: 7}}
		var buf bytes.Buffer
		if err := codec.Export(context.Background(), &buf, in); err != nil {
			t.Fatalf("Export: %v", err)
		}
		got, rowErrs, err := codec.Import(context.Background(), bytes.NewReader(buf.Bytes()))
		if err != nil {
			t.Fatalf("Import: %v", err)
		}
		if len(rowErrs) != 0 || len(got) != 2 || got[0] != in[0] || got[1] != in[1] {
			t.Fatalf("Import = (%+v, %+v)", got, rowErrs)
		}
	})

	t.Run("negative-formula-injection-neutralized-and-corrupt-input-rejected", func(t *testing.T) {
		codec := excel.XLSXCodec[item]{Columns: cols}
		var buf bytes.Buffer
		if err := codec.Export(context.Background(), &buf, []item{{Name: "=CMD|' /C calc'!A0", Qty: 1}}); err != nil {
			t.Fatalf("Export: %v", err)
		}
		f, err := excelize.OpenReader(bytes.NewReader(buf.Bytes()))
		if err != nil {
			t.Fatalf("OpenReader: %v", err)
		}
		defer func() { _ = f.Close() }()
		val, err := f.GetCellValue(excel.DefaultSheetName, "A2")
		if err != nil {
			t.Fatalf("GetCellValue: %v", err)
		}
		if val != "'=CMD|' /C calc'!A0" {
			t.Fatalf("formula cell = %q, want neutralized value", val)
		}
		if _, _, err := codec.Import(context.Background(), strings.NewReader("corrupt-xlsx")); err == nil {
			t.Fatal("expected corrupt xlsx input to fail")
		}
	})

	t.Run("boundary-row-errors-bounded-by-max-errors-and-invalid-sheet-rejected", func(t *testing.T) {
		data := buildWorkbook(t, excel.DefaultSheetName, [][]any{
			{"name", "qty"},
			{"", "1"},
			{"ok", "NaN"},
			{"", "NaN"},
		})
		codec := excel.XLSXCodec[item]{Columns: cols, MaxErrors: 2}
		rows, rowErrs, err := codec.Import(context.Background(), bytes.NewReader(data))
		if err != nil {
			t.Fatalf("Import: %v", err)
		}
		if len(rows) != 0 || len(rowErrs) != 2 {
			t.Fatalf("bounded Import = (rows=%+v, errs=%+v), want 0 rows and 2 errs", rows, rowErrs)
		}
		bad := excel.XLSXCodec[item]{Columns: cols, SheetName: "bad/sheet"}
		var buf bytes.Buffer
		if err := bad.Export(context.Background(), &buf, nil); err == nil {
			t.Fatal("expected invalid sheet name to fail")
		}
	})
}
