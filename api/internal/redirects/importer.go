package redirects

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
)

// MaxImportRows caps one import or bulk create.
const MaxImportRows = 1000

// Row results of an import or bulk create.
const (
	RowReady   = "ready"
	RowCreated = "created"
	RowExists  = "exists"
	RowInvalid = "invalid"
)

// RowResult reports one row of an import or bulk create. Row is its 1-based
// position among the data rows.
type RowResult struct {
	Row        int        `json:"row"`
	SourcePath string     `json:"source_path"`
	Target     string     `json:"target"`
	Status     int        `json:"status"`
	Result     string     `json:"result"`
	Error      string     `json:"error,omitempty"`
	Field      string     `json:"field,omitempty"`
	ID         *uuid.UUID `json:"id,omitempty"`
}

// Import checks each row like Create and, unless dryRun, creates the rows that
// pass in one transaction. A row whose source path is already taken, by an
// existing redirect or an earlier row, is reported as RowExists and skipped.
// It returns a ValidationError when there are no rows or more than MaxImportRows.
func (s *Store) Import(ctx context.Context, rows []Input, createdBy *uuid.UUID, dryRun bool) ([]RowResult, error) {
	if len(rows) == 0 || len(rows) > MaxImportRows {
		return nil, ValidationError{Msg: fmt.Sprintf("send between 1 and %d redirects", MaxImportRows), Field: "redirects"}
	}
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) ([]RowResult, error) {
		list, err := lockedRules(ctx, tx)
		if err != nil {
			return nil, err
		}
		taken := make(map[string]bool, len(list))
		for _, r := range list {
			source, _ := encodePath(r.SourcePath)
			taken[source] = true
		}
		results := make([]RowResult, len(rows))
		created := 0
		for i, in := range rows {
			res := RowResult{Row: i + 1, SourcePath: in.SourcePath, Target: in.Target, Status: in.Status, Result: RowReady}
			source, _ := encodePath(in.SourcePath)
			err := in.validate()
			if err == nil && taken[source] {
				res.Result = RowExists
			} else if err == nil {
				err = checkLoop(list, uuid.Nil, in)
			}
			var v ValidationError
			if errors.As(err, &v) {
				res.Result, res.Error, res.Field = RowInvalid, v.Msg, v.Field
			} else if err != nil {
				return nil, err
			}
			if res.Result == RowReady {
				taken[source] = true
				list = append(list, Redirect{SourcePath: in.SourcePath, Target: in.Target, Status: in.Status})
				if !dryRun {
					id, err := db.NewID()
					if err != nil {
						return nil, err
					}
					err = tx.QueryRow(ctx, `INSERT INTO redirects (id, source_path, target, status, created_by)
						VALUES ($1, $2, $3, $4, $5) RETURNING id`, id, in.SourcePath, in.Target, in.Status, createdBy).Scan(&id)
					if err != nil {
						return nil, mapErr(err)
					}
					res.Result, res.ID = RowCreated, &id
					created++
				}
			}
			results[i] = res
		}
		if created > 0 {
			change := deploy.ChangeFor(ctx, fmt.Sprintf("Imported %d redirects", created))
			if change.ActorID == nil {
				change.ActorID = createdBy
			}
			if created == 1 {
				change.Summary = "Imported 1 redirect"
			}
			if err := s.notify.PublicContentChangedTx(ctx, tx, []string{"redirects"}, change); err != nil {
				return nil, fmt.Errorf("queue publish: %w", err)
			}
		}
		return results, nil
	})
}

var csvHeader = []string{"source_path", "target", "status"}

// ParseCSV reads source_path, target and status columns; a header row naming
// them is skipped. A missing status means 301. A status that is not a number
// is kept as 0 so Import reports the row as invalid. It returns a
// ValidationError for text that is not CSV or has more than MaxImportRows rows.
func ParseCSV(r io.Reader) ([]Input, error) {
	reader := csv.NewReader(r)
	reader.FieldsPerRecord = -1
	reader.TrimLeadingSpace = true
	rows := []Input{}
	for {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return rows, nil
		}
		if err != nil {
			return nil, ValidationError{Msg: "body must be CSV with source_path, target and status columns"}
		}
		if len(rows) == 0 && strings.EqualFold(strings.TrimSpace(record[0]), csvHeader[0]) {
			continue
		}
		if len(rows) == MaxImportRows {
			return nil, ValidationError{Msg: fmt.Sprintf("send at most %d redirects", MaxImportRows)}
		}
		in := Input{Status: 301}
		in.SourcePath = strings.TrimSpace(record[0])
		if len(record) > 1 {
			in.Target = strings.TrimSpace(record[1])
		}
		if len(record) > 2 && strings.TrimSpace(record[2]) != "" {
			in.Status, _ = strconv.Atoi(strings.TrimSpace(record[2]))
		}
		rows = append(rows, in)
	}
}

// WriteCSV writes every redirect as source_path, target and status columns
// under a header row, in the format ParseCSV reads.
func (s *Store) WriteCSV(ctx context.Context, w io.Writer) error {
	list, err := s.List(ctx)
	if err != nil {
		return err
	}
	out := csv.NewWriter(w)
	if err := out.Write(csvHeader); err != nil {
		return err
	}
	for _, r := range list {
		if err := out.Write([]string{r.SourcePath, r.Target, strconv.Itoa(r.Status)}); err != nil {
			return err
		}
	}
	out.Flush()
	return out.Error()
}
