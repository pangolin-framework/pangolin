// Package excel provides streaming Excel (.xlsx) import/export implementing
// platform/tabular contracts via github.com/xuri/excelize/v2. It lives in an
// independent Go sub-module to keep the root panGOlin go.mod free of Excel
// dependencies.
package excel

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/pangolin-framework/pangolin/platform/tabular"
	"github.com/xuri/excelize/v2"
)

// DefaultSheetName is the default worksheet name used for export and import
// when XLSXCodec.SheetName is empty.
const DefaultSheetName = "Sheet1"

// XLSXCodec implements streaming tabular.Exporter[T] and tabular.Importer[T]
// for .xlsx workbooks using excelize StreamWriter and Rows iterators.
type XLSXCodec[T any] struct {
	Columns       []tabular.Column[T]
	SheetName     string
	ExportOptions tabular.ExportOptions
	MaxErrors     int
}

var (
	_ tabular.Exporter[struct{}] = XLSXCodec[struct{}]{}
	_ tabular.Importer[struct{}] = XLSXCodec[struct{}]{}
)

// Export streams typed rows into an .xlsx workbook written to w.
func (c XLSXCodec[T]) Export(ctx context.Context, w io.Writer, rows []T) error {
	if ctx == nil || w == nil || len(c.Columns) == 0 {
		return tabular.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	f := excelize.NewFile()
	defer func() { _ = f.Close() }()

	sheet := strings.TrimSpace(c.SheetName)
	if sheet == "" {
		sheet = DefaultSheetName
	}
	if sheet != DefaultSheetName {
		if err := f.SetSheetName(DefaultSheetName, sheet); err != nil {
			return err
		}
	}

	sw, err := f.NewStreamWriter(sheet)
	if err != nil {
		return err
	}

	headers := make([]any, len(c.Columns))
	for i, col := range c.Columns {
		h := col.Header
		if !c.ExportOptions.DisableFormulaGuard {
			h = tabular.SanitizeCSVCell(h)
		}
		headers[i] = h
	}
	if err := sw.SetRow("A1", headers); err != nil {
		return err
	}

	vals := make([]any, len(c.Columns))
	for idx, row := range rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		for i, col := range c.Columns {
			v := ""
			if col.Format != nil {
				v = col.Format(row)
			}
			if !c.ExportOptions.DisableFormulaGuard {
				v = tabular.SanitizeCSVCell(v)
			}
			vals[i] = v
		}
		cell, err := excelize.CoordinatesToCellName(1, idx+2)
		if err != nil {
			return err
		}
		if err := sw.SetRow(cell, vals); err != nil {
			return err
		}
	}

	if err := sw.Flush(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return f.Write(w)
}

// Import streams and validates typed rows from an .xlsx workbook read from r.
func (c XLSXCodec[T]) Import(ctx context.Context, r io.Reader) ([]T, []tabular.RowError, error) {
	if ctx == nil || r == nil || len(c.Columns) == 0 {
		return nil, nil, tabular.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}

	maxErrs := c.MaxErrors
	if maxErrs <= 0 {
		maxErrs = tabular.DefaultMaxErrors
	}

	f, err := excelize.OpenReader(r)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = f.Close() }()

	sheet := strings.TrimSpace(c.SheetName)
	if sheet == "" {
		sheet = DefaultSheetName
		if idx, err := f.GetSheetIndex(DefaultSheetName); err != nil || idx < 0 {
			if first := f.GetSheetName(0); first != "" {
				sheet = first
			}
		}
	}

	iter, err := f.Rows(sheet)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = iter.Close() }()

	if !iter.Next() {
		if err := iter.Error(); err != nil {
			return nil, nil, err
		}
		return nil, nil, io.EOF
	}
	header, err := iter.Columns()
	if err != nil {
		return nil, nil, err
	}
	idxByHeader := make(map[string]int, len(header))
	for i, h := range header {
		idxByHeader[strings.TrimSpace(h)] = i
	}

	var out []T
	var errs []tabular.RowError
	rowNum := 1
	for iter.Next() {
		if err := ctx.Err(); err != nil {
			return nil, errs, err
		}
		rowNum++
		rec, err := iter.Columns()
		if err != nil {
			if len(errs) < maxErrs {
				errs = append(errs, tabular.RowError{Row: rowNum, Code: "XLSX_PARSE_ERROR", Message: err.Error()})
			}
			continue
		}
		var item T
		rowFailed := false
		for _, col := range c.Columns {
			idx, ok := idxByHeader[col.Header]
			val := ""
			if ok && idx < len(rec) {
				val = rec[idx]
			}
			if col.Required && strings.TrimSpace(val) == "" {
				rowFailed = true
				if len(errs) < maxErrs {
					errs = append(errs, tabular.RowError{
						Row:     rowNum,
						Column:  col.Header,
						Code:    "REQUIRED",
						Message: fmt.Sprintf("column %q is required", col.Header),
					})
				}
				continue
			}
			if col.Parse != nil && (strings.TrimSpace(val) != "" || col.Required) {
				if pErr := col.Parse(&item, val); pErr != nil {
					rowFailed = true
					if len(errs) < maxErrs {
						errs = append(errs, tabular.RowError{
							Row:     rowNum,
							Column:  col.Header,
							Code:    "INVALID_VALUE",
							Message: pErr.Error(),
						})
					}
				}
			}
		}
		if !rowFailed {
			out = append(out, item)
		}
	}
	if err := iter.Error(); err != nil {
		return nil, errs, err
	}
	return out, errs, nil
}
