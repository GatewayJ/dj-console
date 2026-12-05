package postgres

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

type CellRequest struct {
	Column  string
	Key     map[string]string
	Offset  int
	Version string
}

type CellPage struct {
	Format, Value, Version, Unit string
	Pretty                       string `json:",omitempty"`
	Total, Next                  int
}

const cellPageSize = 64 << 10

var (
	ErrCellRequest = errors.New("字段、主键或分页位置无效")
	ErrCellChanged = errors.New("这条记录已更新，请重新打开字段详情")
	ErrCellMissing = errors.New("这条记录已移除，请刷新表格")
)

// Cell reads the projected value with the same field visibility as the grid.
// The primary key and row version keep successive reads on the same record.
func (l Login) Cell(ctx context.Context, table PreviewTable, req CellRequest) (CellPage, error) {
	var page CellPage
	if req.Offset < 0 || req.Offset > 1<<30 || (req.Offset > 0 && req.Version == "") {
		return page, ErrCellRequest
	}
	var field []string
	var where []string
	var args []any
	for _, f := range table.Fields {
		if f[0] == req.Column {
			field = f
		}
		if f[2] != "PK" {
			continue
		}
		value, ok := req.Key[f[0]]
		if !ok {
			return page, ErrCellRequest
		}
		args = append(args, value)
		// Cast the supplied text on the parameter side so PostgreSQL can use the primary key index.
		param := fmt.Sprintf("$%d::text", len(args))
		if f[1] == "integer" || f[1] == "bigint" {
			param += "::" + f[1]
		}
		where = append(where, pgx.Identifier{f[0]}.Sanitize()+" = "+param)
	}
	if field == nil || len(where) == 0 || len(where) != len(req.Key) {
		return page, ErrCellRequest
	}
	expr := projectedValue(table.Name, field)
	args = append(args, req.Offset+1, cellPageSize)
	err := l.withTable(ctx, table, func(tx pgx.Tx, _, schema string) error {
		qualified := pgx.Identifier{schema, table.Name}.Sanitize()
		query := fmt.Sprintf("SELECT rev, COALESCE(length(value),-1), substring(value from $%d::integer for $%d::integer) FROM (SELECT xmin::text AS rev, %s AS value FROM %s WHERE %s) AS cell", len(args)-1, len(args), expr, qualified, strings.Join(where, " AND "))
		var chunk []byte
		err := tx.QueryRow(ctx, query, args...).Scan(&page.Version, &page.Total, &chunk)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrCellMissing
		}
		if err != nil {
			return err
		}
		if req.Version != "" && page.Version != req.Version {
			return ErrCellChanged
		}
		if page.Total < 0 {
			page.Format = "null"
			return nil
		}
		if req.Offset > page.Total {
			return ErrCellRequest
		}
		page.Unit = "字符"
		page.Next = req.Offset + utf8.RuneCount(chunk)
		page.Format = "text"
		if field[1] == "bytea" && field[0] != "token" {
			page.Unit = "字节"
			// Defer an incomplete UTF-8 character to the next page for text stored as bytea.
			if req.Offset+len(chunk) < page.Total {
				end := len(chunk)
				for i := end - 1; i >= 0 && i >= end-utf8.UTFMax; i-- {
					if utf8.RuneStart(chunk[i]) {
						if !utf8.FullRune(chunk[i:]) && utf8.Valid(chunk[:i]) {
							chunk = chunk[:i]
						}
						break
					}
				}
			}
			page.Next = req.Offset + len(chunk)
			if !printableBytes(chunk) {
				page.Format = "hex"
				page.Value = hex.EncodeToString(chunk)
				return nil
			}
		}
		page.Value = string(chunk)
		trimmed := bytes.TrimSpace(chunk)
		if req.Offset == 0 && page.Next == page.Total && len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') {
			var pretty bytes.Buffer
			if json.Indent(&pretty, trimmed, "", "  ") == nil {
				page.Pretty = pretty.String()
			}
		}
		return nil
	})
	return page, err
}
