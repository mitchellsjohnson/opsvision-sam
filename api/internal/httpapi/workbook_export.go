package httpapi

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"strings"

	"opsvision/internal/xlsx"
)

const (
	maxExportSheets = 20
	maxExportRows   = 5000
	maxExportCols   = 100
	maxExportCell   = 4000
)

// CreateWorkbookExport writes the sheets in the request as an .xlsx file.
// The web app sends the rows the Table or Report already shows, so nothing is
// read from or written to the store; text is written as text, never as a
// formula.
func (s *Server) CreateWorkbookExport(ctx context.Context, req CreateWorkbookExportRequestObject) (CreateWorkbookExportResponseObject, error) {
	if _, err := member(ctx); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, badRequest("request validation failed", detail{Path: "body", Message: "required"})
	}
	buf, err := writeWorkbook(*req.Body)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(strings.TrimSuffix(req.Body.FileName, ".xlsx")) + ".xlsx"
	disposition := fmt.Sprintf("attachment; filename=%q", name)
	noStore := "private, no-store"
	return CreateWorkbookExport200ApplicationvndOpenxmlformatsOfficedocumentSpreadsheetmlSheetResponse{
		Body:          buf,
		ContentLength: int64(buf.Len()),
		Headers:       CreateWorkbookExport200ResponseHeaders{CacheControl: &noStore, ContentDisposition: &disposition},
	}, nil
}

func workbookSheets(in WorkbookExport) ([]xlsx.OutSheet, error) {
	var pr problems
	name := strings.TrimSpace(strings.TrimSuffix(in.FileName, ".xlsx"))
	if name == "" || strings.ContainsAny(name, "\\/:*?\"<>|\r\n") {
		pr.add("fileName", "must be a file name without \\ / : * ? \" < > |")
	}
	if len(in.Sheets) == 0 || len(in.Sheets) > maxExportSheets {
		pr.add("sheets", "must hold 1 to %d sheets", maxExportSheets)
	}
	var out []xlsx.OutSheet
	for i, sh := range in.Sheets {
		path := fmt.Sprintf("sheets[%d]", i)
		if len(sh.Rows) > maxExportRows {
			pr.add(path+".rows", "at most %d rows", maxExportRows)
			continue
		}
		rows := make([][]any, len(sh.Rows))
		for r, cells := range sh.Rows {
			if len(cells) > maxExportCols {
				pr.add(fmt.Sprintf("%s.rows[%d]", path, r), "at most %d columns", maxExportCols)
				continue
			}
			row := make([]any, len(cells))
			for c, cell := range cells {
				switch {
				case cell.Number != nil:
					if math.IsNaN(*cell.Number) || math.IsInf(*cell.Number, 0) {
						pr.add(fmt.Sprintf("%s.rows[%d][%d].number", path, r, c), "must be a finite number")
						continue
					}
					row[c] = *cell.Number
				case cell.Text != nil:
					if len([]rune(*cell.Text)) > maxExportCell {
						pr.add(fmt.Sprintf("%s.rows[%d][%d].text", path, r, c), "at most %d characters", maxExportCell)
						continue
					}
					row[c] = *cell.Text
				}
			}
			rows[r] = row
		}
		out = append(out, xlsx.OutSheet{Name: sh.Name, Rows: rows})
	}
	if err := pr.err(); err != nil {
		return nil, err
	}
	return out, nil
}

func writeWorkbook(in WorkbookExport) (*bytes.Buffer, error) {
	sheets, err := workbookSheets(in)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := xlsx.Write(&buf, sheets); err != nil {
		return nil, badRequest("request validation failed", detail{Path: "sheets", Message: err.Error()})
	}
	return &buf, nil
}
