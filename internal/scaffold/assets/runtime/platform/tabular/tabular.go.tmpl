// Package tabular provides zero-dependency generic streaming CSV import/export
// contracts with default-on CSV formula-injection neutralization and bounded
// per-row structured error reporting. Excel (.xlsx) support lives in the
// optional sub-module platform/tabular/excel.
package tabular

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strings"
)

const DefaultMaxErrors = 1000

var ErrInvalid = errors.New("TABULAR_INVALID")

// RowError reports a structured validation or parse failure at a 1-based data row.
type RowError struct {
	Row     int    `json:"row"`
	Column  string `json:"column"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Column maps a single tabular column to field formatting and parsing.
type Column[T any] struct {
	Header   string
	Required bool
	Format   func(T) string
	Parse    func(*T, string) error
}

// ExportOptions configures streaming export behavior.
type ExportOptions struct {
	// DisableFormulaGuard opts out of neutralizing leading =, +, -, @, \t, \r
	// characters. Keep false (default) to protect spreadsheet users from formula/DDE injection.
	DisableFormulaGuard bool
}

// SanitizeCSVCell prefixes leading spreadsheet formula triggers with a single quote.
func SanitizeCSVCell(s string) string {
	if s == "" {
		return s
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	default:
		return s
	}
}

// Exporter[T] streams typed rows to an io.Writer.
type Exporter[T any] interface {
	Export(ctx context.Context, w io.Writer, rows []T) error
}

// Importer[T] streams and validates typed rows from an io.Reader with bounded RowErrors.
type Importer[T any] interface {
	Import(ctx context.Context, r io.Reader) ([]T, []RowError, error)
}

// CSVCodec implements streaming Exporter[T] and Importer[T] using stdlib encoding/csv.
type CSVCodec[T any] struct {
	Columns       []Column[T]
	ExportOptions ExportOptions
	MaxErrors     int
}

func (c CSVCodec[T]) Export(ctx context.Context, w io.Writer, rows []T) error {
	if ctx == nil || w == nil || len(c.Columns) == 0 {
		return ErrInvalid
	}
	cw := csv.NewWriter(w)
	headers := make([]string, len(c.Columns))
	for i, col := range c.Columns {
		h := col.Header
		if !c.ExportOptions.DisableFormulaGuard {
			h = SanitizeCSVCell(h)
		}
		headers[i] = h
	}
	if err := cw.Write(headers); err != nil {
		return err
	}
	rec := make([]string, len(c.Columns))
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		for i, col := range c.Columns {
			v := ""
			if col.Format != nil {
				v = col.Format(row)
			}
			if !c.ExportOptions.DisableFormulaGuard {
				v = SanitizeCSVCell(v)
			}
			rec[i] = v
		}
		if err := cw.Write(rec); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func (c CSVCodec[T]) Import(ctx context.Context, r io.Reader) ([]T, []RowError, error) {
	if ctx == nil || r == nil || len(c.Columns) == 0 {
		return nil, nil, ErrInvalid
	}
	maxErrs := c.MaxErrors
	if maxErrs <= 0 {
		maxErrs = DefaultMaxErrors
	}
	cr := csv.NewReader(r)
	header, err := cr.Read()
	if err != nil {
		return nil, nil, err
	}
	idxByHeader := make(map[string]int, len(header))
	for i, h := range header {
		idxByHeader[strings.TrimSpace(h)] = i
	}
	var out []T
	var errs []RowError
	rowNum := 1
	for {
		if err := ctx.Err(); err != nil {
			return nil, errs, err
		}
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		rowNum++
		if err != nil {
			if len(errs) < maxErrs {
				errs = append(errs, RowError{Row: rowNum, Code: "CSV_PARSE_ERROR", Message: err.Error()})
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
					errs = append(errs, RowError{Row: rowNum, Column: col.Header, Code: "REQUIRED", Message: fmt.Sprintf("column %q is required", col.Header)})
				}
				continue
			}
			if col.Parse != nil && (strings.TrimSpace(val) != "" || col.Required) {
				if pErr := col.Parse(&item, val); pErr != nil {
					rowFailed = true
					if len(errs) < maxErrs {
						errs = append(errs, RowError{Row: rowNum, Column: col.Header, Code: "INVALID_VALUE", Message: pErr.Error()})
					}
				}
			}
		}
		if !rowFailed {
			out = append(out, item)
		}
	}
	return out, errs, nil
}
