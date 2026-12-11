//go:build !nopg

package meta

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	"xorm.io/xorm"
)

// Keep the projection and the destination fields identical for GetAttr,
// Lookup and directory pages. Optional fields on older nodes can be NULL.
const mountNodeColumns = `n.inode,n.type,n.flags,n.mode,n.uid,n.gid,n.atime,n.mtime,n.ctime,
	n.atimensec,n.mtimensec,n.ctimensec,n.nlink,n.length,COALESCE(n.rdev,0),
	COALESCE(n.parent,0),COALESCE(n.access_acl_id,0),COALESCE(n.default_acl_id,0),COALESCE(n.tier_id,0)`

func mountNodeFields(n *node, name *[]byte) [20]any {
	return [20]any{&n.Inode, &n.Type, &n.Flags, &n.Mode, &n.Uid, &n.Gid, &n.Atime, &n.Mtime, &n.Ctime,
		&n.Atimensec, &n.Mtimensec, &n.Ctimensec, &n.Nlink, &n.Length, &n.Rdev, &n.Parent,
		&n.AccessACLId, &n.DefaultACLId, &n.Tier, name}
}

// QueryRow scans exactly one node. Use the connection's own pgx codecs
// without allocating scan plans and destination types for subsequent rows.
type mountNodeRow node

func (n *mountNodeRow) ScanRow(rows pgx.Rows) error {
	values, columns := rows.RawValues(), rows.FieldDescriptions()
	dest := mountNodeFields((*node)(n), nil)
	fields := dest[:len(dest)-1]
	if len(values) != len(fields) || len(columns) != len(fields) {
		return errors.New("unexpected PostgreSQL node projection")
	}
	types := rows.Conn().TypeMap()
	for i, dst := range fields {
		col := columns[i]
		if err := types.Scan(col.DataTypeOID, col.Format, values[i], dst); err != nil {
			return pgx.ScanArgError{ColumnIndex: i, FieldName: col.Name, Err: err}
		}
	}
	return nil
}

// The pool is created by stdlib.OpenDB. Borrow one of its connections for
// the duration of Scan, avoiding database/sql's intermediate driver.Values and
// integer conversions. Neither the pgx connection nor the row leaves Raw.
func scanMountNode(ctx context.Context, db *sql.DB, n *node, query string, args ...any) error {
	c, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	return c.Raw(func(raw any) error {
		conn := raw.(*stdlib.Conn).Conn()
		if conn.IsClosed() {
			return driver.ErrBadConn
		}
		err := conn.QueryRow(ctx, query, args...).Scan((*mountNodeRow)(n))
		// Match pgx stdlib's handling of failures before dispatch. Raw
		// discards this connection and JuiceFS retries the read.
		if err != nil && pgconn.SafeToRetry(err) {
			return driver.ErrBadConn
		}
		return err
	})
}

// The pgx pool's search_path selects the schema. Only identifiers are
// interpolated. pgx caches query plans per connection, never the results.
func mountNodeReader(db *sql.DB, prefix string) func(context.Context, *node, Ino, []byte) (bool, error) {
	nodes := pgx.Identifier{prefix + "node"}.Sanitize()
	edges := pgx.Identifier{prefix + "edge"}.Sanitize()
	const columns = "SELECT " + mountNodeColumns + " FROM "
	get := columns + nodes + " n WHERE n.inode=$1"
	lookup := columns + edges + " e JOIN " + nodes + " n ON n.inode=e.inode WHERE e.parent=$1 AND e.name=$2"
	return func(ctx context.Context, n *node, ino Ino, name []byte) (bool, error) {
		var err error
		if name == nil {
			err = scanMountNode(ctx, db, n, get, ino)
		} else {
			err = scanMountNode(ctx, db, n, lookup, ino, name)
		}
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return err == nil, err
	}
}

func mountXattrReader(db *sql.DB, prefix string) func(context.Context, Ino, string) ([]byte, error) {
	query := "SELECT value FROM " + pgx.Identifier{prefix + "xattr"}.Sanitize() + " WHERE inode=$1 AND name=$2"
	return func(ctx context.Context, inode Ino, name string) ([]byte, error) {
		var value []byte
		err := db.QueryRowContext(ctx, query, inode, name).Scan(&value)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ENOATTR
		}
		// xorm returns nil with a successful status for an empty value.
		if len(value) == 0 {
			return nil, err
		}
		return value, err
	}
}

// Select an ordered page before joining its nodes, using one PostgreSQL
// statement snapshot. A cursor supersedes the numerical offset as in JuiceFS.
func (m *dbMeta) mountDirFetcher() dirFetcher {
	edges := pgx.Identifier{m.tablePrefix + "edge"}.Sanitize()
	nodes := pgx.Identifier{m.tablePrefix + "node"}.Sanitize()
	page := " FROM " + edges + " WHERE parent=$1"
	const byOffset = " ORDER BY name LIMIT $2 OFFSET $3"
	const byName = " AND name>$3 ORDER BY name LIMIT $2"
	return func(_ Context, inode Ino, cursor any, offset, limit int, plus bool) (any, []*Entry, error) {
		var seek any = offset
		where := page + byOffset
		if cursor != nil {
			seek = cursor.([]byte)
			where = page + byName
		}
		query := "SELECT name,type" + where
		if plus {
			query = "SELECT " + mountNodeColumns + ",e.name FROM (SELECT name,inode" + where +
				") e JOIN " + nodes + " n ON n.inode=e.inode ORDER BY e.name"
		}
		ctx := Background()
		defer ctx.Cancel()
		var entries []*Entry
		err := m.simpleTxn(ctx, func(_ *xorm.Session) error {
			rows, err := m.db.DB().DB.QueryContext(ctx, query, inode, limit, seek)
			if err != nil {
				return err
			}
			defer rows.Close()
			entries = make([]*Entry, 0, min(limit, 256))
			// The destinations are constant for the page. Scan into []byte
			// gives each name its own storage beyond the next rows.Next.
			var n node
			var name []byte
			fields := []any{&name, &n.Type}
			if plus {
				dest := mountNodeFields(&n, &name)
				fields = dest[:]
			}
			for rows.Next() {
				if err := rows.Scan(fields...); err != nil {
					return err
				}
				if len(name) == 0 {
					logger.Errorf("Corrupt entry with empty name: inode %d parent %d", n.Inode, inode)
					continue
				}
				entry := &Entry{Inode: n.Inode, Name: name, Attr: &Attr{Typ: n.Type}}
				if plus {
					m.parseAttr(&n, entry.Attr)
				}
				entries = append(entries, entry)
			}
			return rows.Err()
		})
		if err != nil || len(entries) == 0 {
			return nil, nil, err
		}
		if plus {
			for _, entry := range entries {
				m.of.Update(entry.Inode, entry.Attr)
			}
		}
		return entries[len(entries)-1].Name, entries, nil
	}
}

// The native constructor has already fetched the first batch. Preview its
// entries without calling List or updating readOff before the first read.
func (h *dbDirHandler) mountPage(initial bool) ([]*Entry, bool) {
	h.Lock()
	defer h.Unlock()
	if h.batch == nil {
		return nil, false
	}
	if !initial {
		return nil, h.batch.isEnd
	}
	entries := make([]*Entry, 0, len(h.initEntries)+len(h.batch.entries))
	entries = append(entries, h.initEntries...)
	return append(entries, h.batch.entries...), h.batch.isEnd
}
