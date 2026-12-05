package postgres

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

const PreviewPageSize = 20
const cellLimit = 512

type PreviewTable struct {
	Schema, Name string
	Fields       [][]string
}

type TablePage struct {
	Database, Schema, Table    string
	Columns, Types, PrimaryKey []string
	Rows                       [][]*string
	More                       bool
}

var ErrTableAbsent = errors.New("当前数据库未创建此表")

// VolumeTable resolves the same PostgreSQL options and naming convention as JuiceFS.
func VolumeTable(address, id string) (string, string, error) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "postgres" {
		return "", "", errors.New("仅支持 PostgreSQL 文件系统")
	}
	q := u.Query()
	prefix := "jfs_"
	if extra := q.Get("table_prefix"); extra != "" {
		prefix += extra + "_"
	}
	for _, key := range []string{"table_prefix", "max_open_conns", "max_idle_conns", "max_idle_time", "max_life_time"} {
		q.Del(key)
	}
	u.RawQuery = q.Encode()
	return u.String(), prefix + id, nil
}

// withTable resolves a configured relation inside a read-only snapshot.
func (l Login) withTable(ctx context.Context, table PreviewTable, read func(pgx.Tx, string, string) error) error {
	cfg, err := l.ConnectionConfig()
	if err != nil {
		return err
	}
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	return pgx.BeginTxFunc(ctx, conn, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		var db, schema string
		err := tx.QueryRow(ctx, "SELECT current_database(), COALESCE(NULLIF($1, ''), current_schema(), '')", table.Schema).Scan(&db, &schema)
		if err != nil {
			return err
		}
		return read(tx, db, schema)
	})
}

func projectedValue(table string, field []string) string {
	name := field[0]
	id := pgx.Identifier{name}.Sanitize()
	expr := id + "::text"
	if field[1] == "bytea" {
		expr = id
	}
	if name == "token" {
		expr = "'[凭证]'::text"
	}
	if name == "value" && strings.HasSuffix(table, "_setting") {
		// Format also contains storage credentials. Project its public properties inside PostgreSQL.
		expr = "CASE WHEN name='format' THEN (SELECT jsonb_object_agg(k,v)::text FROM jsonb_each(" + id + "::jsonb) AS e(k,v) WHERE k IN ('Name','UUID','Storage','BlockSize','Compression','Capacity','Inodes','TrashDays')) ELSE " + id + " END"
	}
	return expr
}

// Preview reads a bounded page from a server-selected table in primary-key order.
func (l Login) Preview(ctx context.Context, table PreviewTable, offset int) (TablePage, error) {
	page := TablePage{Table: table.Name, Rows: [][]*string{}}
	err := l.withTable(ctx, table, func(tx pgx.Tx, db, schema string) error {
		page.Database, page.Schema = db, schema
		cols, err := tx.Query(ctx, "SELECT a.attname FROM pg_catalog.pg_attribute a JOIN pg_catalog.pg_class c ON c.oid=a.attrelid JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=$1 AND c.relname=$2 AND c.relkind IN ('r','p') AND a.attnum>0 AND NOT a.attisdropped", page.Schema, table.Name)
		if err != nil {
			return err
		}
		actual, err := pgx.CollectRows(cols, pgx.RowTo[string])
		if err != nil {
			return err
		}
		if len(actual) == 0 {
			return ErrTableAbsent
		}
		available := make(map[string]bool, len(actual))
		for _, name := range actual {
			available[name] = true
		}
		var expressions, order []string
		for _, field := range table.Fields {
			name := field[0]
			if !available[name] {
				continue
			}
			id := pgx.Identifier{name}.Sanitize()
			expr := projectedValue(table.Name, field)
			if field[2] == "PK" {
				order = append(order, "source."+id)
				page.PrimaryKey = append(page.PrimaryKey, name)
			} else {
				expr = fmt.Sprintf("substring(%s from 1 for %d)", expr, cellLimit+1)
			}
			expressions = append(expressions, expr)
			page.Types = append(page.Types, field[1])
			page.Columns = append(page.Columns, name)
		}
		if len(order) == 0 {
			return errors.New("数据表缺少用于分页的主键")
		}
		qualified := pgx.Identifier{page.Schema, table.Name}.Sanitize()
		rows, err := tx.Query(ctx, "SELECT "+strings.Join(expressions, ",")+" FROM "+qualified+" AS source ORDER BY "+strings.Join(order, ",")+" LIMIT $1 OFFSET $2", PreviewPageSize+1, offset)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			if len(page.Rows) == PreviewPageSize {
				page.More = true
				break
			}
			values, err := rows.Values()
			if err != nil {
				return err
			}
			cells := make([]*string, len(values))
			for i, v := range values {
				switch data := v.(type) {
				case []byte:
					display := previewBytes(data)
					cells[i] = &display
				case string:
					chars := []rune(data)
					if len(chars) > cellLimit && !slices.Contains(page.PrimaryKey, page.Columns[i]) {
						data = string(chars[:cellLimit]) + "…"
					}
					cells[i] = &data
				}
			}
			page.Rows = append(page.Rows, cells)
		}
		return rows.Err()
	})
	return page, err
}

func previewBytes(b []byte) string {
	suffix := ""
	if len(b) > cellLimit {
		b = b[:cellLimit]
		suffix = "…"
	}
	text := b
	if suffix != "" {
		start := len(text) - 1
		for start > 0 && !utf8.RuneStart(text[start]) {
			start--
		}
		if !utf8.FullRune(text[start:]) {
			text = text[:start]
		}
	}
	if printableBytes(text) {
		return string(text) + suffix
	}
	return "0x" + hex.EncodeToString(b) + suffix
}

func printableBytes(b []byte) bool {
	return utf8.Valid(b) && strings.IndexFunc(string(b), func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' }) < 0
}
