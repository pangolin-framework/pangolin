package excel_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/platform/tabular"
	"github.com/pangolin-framework/pangolin/platform/tabular/excel"
	"github.com/xuri/excelize/v2"
)

type sampleRow struct {
	Name  string
	Count int
	Note  string
}

func sampleColumns() []tabular.Column[sampleRow] {
	return []tabular.Column[sampleRow]{
		{
			Header:   "name",
			Required: true,
			Format:   func(r sampleRow) string { return r.Name },
			Parse:    func(r *sampleRow, s string) error { r.Name = s; return nil },
		},
		{
			Header:   "count",
			Required: true,
			Format:   func(r sampleRow) string { return strconv.Itoa(r.Count) },
			Parse: func(r *sampleRow, s string) error {
				n, err := strconv.Atoi(s)
				if err != nil {
					return err
				}
				r.Count = n
				return nil
			},
		},
		{
			Header: "note",
			Format: func(r sampleRow) string { return r.Note },
			Parse:  func(r *sampleRow, s string) error { r.Note = s; return nil },
		},
	}
}

type failWriter struct{ err error }

func (w failWriter) Write([]byte) (int, error) { return 0, w.err }

func buildWorkbook(t *testing.T, sheet string, rows [][]any) []byte {
	t.Helper()
	f := excelize.NewFile()
	defer func() { _ = f.Close() }()
	if sheet != excel.DefaultSheetName {
		if err := f.SetSheetName(excel.DefaultSheetName, sheet); err != nil {
			t.Fatalf("SetSheetName: %v", err)
		}
	}
	for i, row := range rows {
		cell, err := excelize.CoordinatesToCellName(1, i+1)
		if err != nil {
			t.Fatalf("CoordinatesToCellName: %v", err)
		}
		if err := f.SetSheetRow(sheet, cell, &row); err != nil {
			t.Fatalf("SetSheetRow: %v", err)
		}
	}
	var buf bytes.Buffer
	if err := f.Write(&buf); err != nil {
		t.Fatalf("Write: %v", err)
	}
	return buf.Bytes()
}

func TestXLSXCodecExportImportRoundTrip(t *testing.T) {
	in := []sampleRow{
		{Name: "alice", Count: 10, Note: "ok"},
		{Name: "bob", Count: 25, Note: ""},
	}

	t.Run("default sheet round-trip", func(t *testing.T) {
		codec := excel.XLSXCodec[sampleRow]{Columns: sampleColumns()}
		var buf bytes.Buffer
		if err := codec.Export(context.Background(), &buf, in); err != nil {
			t.Fatalf("Export: %v", err)
		}
		got, rowErrs, err := codec.Import(context.Background(), bytes.NewReader(buf.Bytes()))
		if err != nil {
			t.Fatalf("Import: %v", err)
		}
		if len(rowErrs) != 0 {
			t.Fatalf("unexpected rowErrs: %+v", rowErrs)
		}
		if len(got) != len(in) || got[0] != in[0] || got[1] != in[1] {
			t.Fatalf("Import got %+v, want %+v", got, in)
		}
	})

	t.Run("custom sheet name and fallback to first sheet when blank", func(t *testing.T) {
		exportCodec := excel.XLSXCodec[sampleRow]{
			Columns:   sampleColumns(),
			SheetName: "Orders",
		}
		var buf bytes.Buffer
		if err := exportCodec.Export(context.Background(), &buf, in); err != nil {
			t.Fatalf("Export: %v", err)
		}
		// Import with matching custom sheet name.
		got, rowErrs, err := exportCodec.Import(context.Background(), bytes.NewReader(buf.Bytes()))
		if err != nil || len(rowErrs) != 0 || len(got) != 2 || got[0] != in[0] {
			t.Fatalf("explicit sheet Import = (%+v, %+v, %v)", got, rowErrs, err)
		}
		// Import with empty SheetName falls back to the first sheet ("Orders").
		fallbackCodec := excel.XLSXCodec[sampleRow]{Columns: sampleColumns()}
		got, rowErrs, err = fallbackCodec.Import(context.Background(), bytes.NewReader(buf.Bytes()))
		if err != nil || len(rowErrs) != 0 || len(got) != 2 || got[1] != in[1] {
			t.Fatalf("fallback sheet Import = (%+v, %+v, %v)", got, rowErrs, err)
		}
	})
}

func TestXLSXCodecFormulaInjectionDefense(t *testing.T) {
	triggers := []string{"=CMD|' /C calc'!A0", "+1+1", "-2+3", "@SUM(A1:A2)", "\tcmd", "\rcmd"}
	cols := []tabular.Column[string]{
		{
			Header: "=header",
			Format: func(s string) string { return s },
		},
	}

	t.Run("default neutralizes headers and cells", func(t *testing.T) {
		codec := excel.XLSXCodec[string]{Columns: cols}
		var buf bytes.Buffer
		if err := codec.Export(context.Background(), &buf, triggers); err != nil {
			t.Fatalf("Export: %v", err)
		}
		f, err := excelize.OpenReader(bytes.NewReader(buf.Bytes()))
		if err != nil {
			t.Fatalf("OpenReader: %v", err)
		}
		defer func() { _ = f.Close() }()
		rows, err := f.GetRows(excel.DefaultSheetName)
		if err != nil {
			t.Fatalf("GetRows: %v", err)
		}
		if len(rows) != len(triggers)+1 {
			t.Fatalf("row count = %d, want %d", len(rows), len(triggers)+1)
		}
		if rows[0][0] != "'=header" {
			t.Fatalf("header = %q, want %q", rows[0][0], "'=header")
		}
		for i, trig := range triggers {
			want := "'" + trig
			if rows[i+1][0] != want {
				t.Fatalf("row %d = %q, want %q", i+2, rows[i+1][0], want)
			}
		}
	})

	t.Run("DisableFormulaGuard preserves raw values", func(t *testing.T) {
		codec := excel.XLSXCodec[string]{
			Columns:       cols,
			ExportOptions: tabular.ExportOptions{DisableFormulaGuard: true},
		}
		var buf bytes.Buffer
		if err := codec.Export(context.Background(), &buf, []string{"=SUM(1,2)"}); err != nil {
			t.Fatalf("Export: %v", err)
		}
		f, err := excelize.OpenReader(bytes.NewReader(buf.Bytes()))
		if err != nil {
			t.Fatalf("OpenReader: %v", err)
		}
		defer func() { _ = f.Close() }()
		rows, err := f.GetRows(excel.DefaultSheetName)
		if err != nil {
			t.Fatalf("GetRows: %v", err)
		}
		if rows[0][0] != "=header" || rows[1][0] != "=SUM(1,2)" {
			t.Fatalf("raw values altered: %+v", rows)
		}
	})
}

func TestXLSXCodecImportRowErrorsAndMaxErrorsCap(t *testing.T) {
	data := buildWorkbook(t, excel.DefaultSheetName, [][]any{
		{"name", "count", "note"},
		{"alice", "10", "good"},
		{"", "20", "missing-name"},
		{"bob", "badint", "invalid-count"},
		{"carol"}, // short row missing required count
		{"dave", "42"},
	})

	codec := excel.XLSXCodec[sampleRow]{Columns: sampleColumns()}
	rows, rowErrs, err := codec.Import(context.Background(), bytes.NewReader(data))
	if err != nil {
		t.Fatalf("Import: %v", err)
	}
	if len(rows) != 2 || rows[0].Name != "alice" || rows[1].Name != "dave" || rows[1].Count != 42 {
		t.Fatalf("unexpected valid rows: %+v", rows)
	}
	if len(rowErrs) != 3 {
		t.Fatalf("rowErrs len = %d, want 3: %+v", len(rowErrs), rowErrs)
	}
	if rowErrs[0].Row != 3 || rowErrs[0].Column != "name" || rowErrs[0].Code != "REQUIRED" {
		t.Fatalf("rowErrs[0] = %+v", rowErrs[0])
	}
	if rowErrs[1].Row != 4 || rowErrs[1].Column != "count" || rowErrs[1].Code != "INVALID_VALUE" {
		t.Fatalf("rowErrs[1] = %+v", rowErrs[1])
	}
	if rowErrs[2].Row != 5 || rowErrs[2].Column != "count" || rowErrs[2].Code != "REQUIRED" {
		t.Fatalf("rowErrs[2] = %+v", rowErrs[2])
	}

	capped := excel.XLSXCodec[sampleRow]{Columns: sampleColumns(), MaxErrors: 2}
	_, cappedErrs, err := capped.Import(context.Background(), bytes.NewReader(data))
	if err != nil {
		t.Fatalf("Import capped: %v", err)
	}
	if len(cappedErrs) != 2 {
		t.Fatalf("cappedErrs len = %d, want 2: %+v", len(cappedErrs), cappedErrs)
	}
}

func TestXLSXCodecInvalidInputsAndErrors(t *testing.T) {
	codec := excel.XLSXCodec[sampleRow]{Columns: sampleColumns()}
	emptyCols := excel.XLSXCodec[sampleRow]{}
	var buf bytes.Buffer

	// nil ctx, nil writer/reader, empty columns
	var nilCtx context.Context
	if err := codec.Export(nilCtx, &buf, nil); !errors.Is(err, tabular.ErrInvalid) {
		t.Fatalf("Export(nil ctx) = %v", err)
	}
	if err := codec.Export(context.Background(), nil, nil); !errors.Is(err, tabular.ErrInvalid) {
		t.Fatalf("Export(nil writer) = %v", err)
	}
	if err := emptyCols.Export(context.Background(), &buf, nil); !errors.Is(err, tabular.ErrInvalid) {
		t.Fatalf("Export(empty cols) = %v", err)
	}
	if _, _, err := codec.Import(nilCtx, strings.NewReader("")); !errors.Is(err, tabular.ErrInvalid) {
		t.Fatalf("Import(nil ctx) = %v", err)
	}
	if _, _, err := codec.Import(context.Background(), nil); !errors.Is(err, tabular.ErrInvalid) {
		t.Fatalf("Import(nil reader) = %v", err)
	}
	if _, _, err := emptyCols.Import(context.Background(), strings.NewReader("")); !errors.Is(err, tabular.ErrInvalid) {
		t.Fatalf("Import(empty cols) = %v", err)
	}

	// Pre-cancelled context on Export & Import
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := codec.Export(cancelled, &buf, []sampleRow{{Name: "a", Count: 1}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Export(cancelled) = %v", err)
	}
	if _, _, err := codec.Import(cancelled, strings.NewReader("x")); !errors.Is(err, context.Canceled) {
		t.Fatalf("Import(cancelled) = %v", err)
	}

	// Context cancelled during Export row loop
	ctxLoop, cancelLoop := context.WithCancel(context.Background())
	loopCodec := excel.XLSXCodec[sampleRow]{
		Columns: []tabular.Column[sampleRow]{
			{Header: "name", Format: func(r sampleRow) string {
				cancelLoop()
				return r.Name
			}},
		},
	}
	if err := loopCodec.Export(ctxLoop, &buf, []sampleRow{{Name: "first"}, {Name: "second"}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Export(cancelled in loop) = %v", err)
	}

	// Context cancelled after formatting the last row (before f.Write)
	ctxPreWrite, cancelPreWrite := context.WithCancel(context.Background())
	preWriteCodec := excel.XLSXCodec[sampleRow]{
		Columns: []tabular.Column[sampleRow]{
			{Header: "name", Format: func(r sampleRow) string {
				cancelPreWrite()
				return r.Name
			}},
		},
	}
	if err := preWriteCodec.Export(ctxPreWrite, &buf, []sampleRow{{Name: "only"}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Export(cancelled before write) = %v", err)
	}

	// Context cancelled during Import row loop
	validXLSX := buildWorkbook(t, excel.DefaultSheetName, [][]any{
		{"name"},
		{"first"},
		{"second"},
	})
	ctxImp, cancelImp := context.WithCancel(context.Background())
	impLoopCodec := excel.XLSXCodec[sampleRow]{
		Columns: []tabular.Column[sampleRow]{
			{Header: "name", Parse: func(r *sampleRow, s string) error {
				cancelImp()
				r.Name = s
				return nil
			}},
		},
	}
	if _, _, err := impLoopCodec.Import(ctxImp, bytes.NewReader(validXLSX)); !errors.Is(err, context.Canceled) {
		t.Fatalf("Import(cancelled in loop) = %v", err)
	}

	// Invalid sheet name on Export
	badSheet := excel.XLSXCodec[sampleRow]{Columns: sampleColumns(), SheetName: "bad/sheet"}
	if err := badSheet.Export(context.Background(), &buf, nil); err == nil {
		t.Fatal("expected Export with invalid sheet name to fail")
	}

	// Failing writer on Export
	writeBoom := errors.New("disk full")
	if err := codec.Export(context.Background(), failWriter{err: writeBoom}, []sampleRow{{Name: "a", Count: 1}}); !errors.Is(err, writeBoom) {
		t.Fatalf("Export(failWriter) = %v, want %v", err, writeBoom)
	}

	// Corrupt non-zip input on Import
	if _, _, err := codec.Import(context.Background(), strings.NewReader("not-a-zip")); err == nil {
		t.Fatal("expected Import on corrupt input to fail")
	}

	// Missing explicit sheet on Import
	missingSheet := excel.XLSXCodec[sampleRow]{Columns: sampleColumns(), SheetName: "DoesNotExist"}
	if _, _, err := missingSheet.Import(context.Background(), bytes.NewReader(validXLSX)); err == nil {
		t.Fatal("expected Import on missing sheet to fail")
	}

	// Empty sheet returns io.EOF
	emptySheet := buildWorkbook(t, excel.DefaultSheetName, nil)
	if _, _, err := codec.Import(context.Background(), bytes.NewReader(emptySheet)); !errors.Is(err, io.EOF) {
		t.Fatalf("Import(empty sheet) = %v, want io.EOF", err)
	}
}
