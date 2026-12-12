//go:build !nopg

package meta

import (
	"context"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	aclAPI "github.com/juicedata/juicefs/pkg/acl"
	"github.com/stretchr/testify/require"
)

func TestDJFSMountNodeReaderConnection(t *testing.T) {
	direct, addr := poolTestVolume(t, "1")
	m, err := openPoolTestSession(t.Context(), newMountPool(1), addr)
	require.NoError(t, err)
	defer m.Shutdown()
	defer m.CloseSession()
	db := m.db.DB().DB
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	read := m.poolLease.readNode
	var got node
	check := func() {
		t.Helper()
		ok, err := read(ctx, &got, RootInode, nil)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, RootInode, got.Inode)
		require.Equal(t, 1, db.Stats().MaxOpenConnections)
	}
	check()
	// A borrower must wait for the existing pool and honor cancellation.
	c, err := db.Conn(ctx)
	require.NoError(t, err)
	defer c.Close()
	wait, stop := context.WithTimeout(ctx, 25*time.Millisecond)
	defer stop()
	ok, err := read(wait, &got, RootInode, nil)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.False(t, ok)
	// Force the same pool to replace a closed driver connection.
	require.NoError(t, c.Raw(func(raw any) error {
		return raw.(*stdlib.Conn).Conn().Close(ctx)
	}))
	require.NoError(t, c.Close())
	check()

	metaCtx := Background()
	defer metaCtx.Cancel()
	var ino Ino
	require.Zero(t, direct.Mknod(metaCtx, RootInode, "nullable", TypeFile, 0644, 0, 0, "", &ino, &Attr{}))
	table := pgx.Identifier{m.tablePrefix + "node"}.Sanitize()
	_, err = direct.db.DB().DB.ExecContext(ctx, "UPDATE "+table+
		" SET rdev=NULL,parent=NULL,access_acl_id=NULL,default_acl_id=NULL,tier_id=NULL WHERE inode=$1", ino)
	require.NoError(t, err)
	got = node{Parent: 5, Rdev: 7, AccessACLId: 8, DefaultACLId: 9, Tier: 3}
	ok, err = read(ctx, &got, RootInode, []byte("nullable"))
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, ino, got.Inode)
	require.Zero(t, got.Rdev)
	require.Zero(t, got.Parent)
	require.Zero(t, got.AccessACLId)
	require.Zero(t, got.DefaultACLId)
	require.Zero(t, got.Tier)
	ok, err = read(ctx, &got, RootInode, []byte("missing"))
	require.NoError(t, err)
	require.False(t, ok)
	check()
}

func TestDJFSMountNodeReaderQueryModes(t *testing.T) {
	direct, _ := poolTestVolume(t, "1")
	ctx := Background()
	defer ctx.Cancel()
	var ino Ino
	require.Zero(t, direct.Mknod(ctx, RootInode, "raw-\xff", TypeFile, 0644, 0, 0, "", &ino, &Attr{}))
	// Use the same SQL and columns for all pgx execution modes.
	var expected node
	db := direct.db.DB().DB
	// initdb --no-locale can default to SQL_ASCII. pgx simple protocol
	// needs UTF8 on this test's only connection.
	_, err := db.ExecContext(ctx, "SET client_encoding TO 'UTF8'")
	require.NoError(t, err)
	query := "SELECT " + mountNodeColumns + " FROM " + pgx.Identifier{direct.tablePrefix + "node"}.Sanitize() + " n WHERE n.inode=$1"
	dest := mountNodeFields(&expected, nil)
	require.NoError(t, db.QueryRowContext(ctx, query, ino).Scan(dest[:len(dest)-1]...))
	for _, mode := range []pgx.QueryExecMode{pgx.QueryExecModeCacheStatement, pgx.QueryExecModeCacheDescribe,
		pgx.QueryExecModeDescribeExec, pgx.QueryExecModeExec, pgx.QueryExecModeSimpleProtocol} {
		t.Run(mode.String(), func(t *testing.T) {
			var got node
			require.NoError(t, scanMountNode(ctx, db, &got, query, mode, ino))
			require.Equal(t, expected, got)
			require.ErrorIs(t, scanMountNode(ctx, db, &got, query, mode, ino+1), pgx.ErrNoRows)
			bad := strings.Replace(query, "n.type", "-1::smallint AS type", 1)
			var scanErr pgx.ScanArgError
			require.ErrorAs(t, scanMountNode(ctx, db, &got, bad, mode, ino), &scanErr)
			require.Equal(t, 1, scanErr.ColumnIndex)
		})
	}
}

func TestDJFSMountGetFaclFreshness(t *testing.T) {
	direct, addr := poolTestVolume(t, "1")
	format, err := direct.Load(false)
	require.NoError(t, err)
	format.EnableACL = true
	require.NoError(t, direct.Init(format, false))
	m, err := openPoolTestSession(t.Context(), newMountPool(1), addr)
	require.NoError(t, err)
	defer m.Shutdown()
	defer m.CloseSession()
	require.Zero(t, m.conf.OpenCache)

	ctx := WrapWithTimeout(Background(), 10*time.Second)
	defer ctx.Cancel()
	var ino Ino
	require.Zero(t, direct.Mkdir(ctx, RootInode, "dir", 0755, 0, 0, &ino, &Attr{}))
	var got aclAPI.Rule
	require.Equal(t, ENOATTR, m.GetFacl(ctx, ino, aclAPI.TypeAccess, &got))
	require.Equal(t, syscall.ENOENT, m.GetFacl(ctx, ino+1, aclAPI.TypeAccess, &got))

	access := &aclAPI.Rule{Owner: 7, Group: 5, Mask: 7, Other: 0, NamedUsers: aclAPI.Entries{{Id: 12345, Perm: 4}}}
	require.Zero(t, direct.SetFacl(ctx, ino, aclAPI.TypeAccess, access))
	for range 2 {
		require.Zero(t, m.GetFacl(ctx, ino, aclAPI.TypeAccess, &got))
		require.True(t, access.IsEqual(&got))
	}
	require.Equal(t, ENOATTR, m.GetFacl(ctx, ino, aclAPI.TypeDefault, &got))
	def := access.Dup()
	def.NamedUsers[0].Perm = 6
	require.Zero(t, direct.SetFacl(ctx, ino, aclAPI.TypeDefault, def))
	require.Zero(t, m.GetFacl(ctx, ino, aclAPI.TypeDefault, &got))
	require.True(t, def.IsEqual(&got))
	require.Zero(t, direct.SetFacl(ctx, ino, aclAPI.TypeAccess, def))
	require.Zero(t, m.GetFacl(ctx, ino, aclAPI.TypeAccess, &got))
	require.True(t, def.IsEqual(&got))

	// Read an uncommitted ACL change through the caller's only connection.
	s := m.db.NewSession()
	defer s.Close()
	require.NoError(t, s.Begin())
	table := pgx.Identifier{m.tablePrefix + "node"}.Sanitize()
	_, err = s.Exec("UPDATE "+table+" SET access_acl_id=NULL WHERE inode=?", ino)
	require.NoError(t, err)
	require.Equal(t, ENOATTR, m.GetFacl(m.withMountTxn(ctx, s), ino, aclAPI.TypeAccess, &got))
	require.NoError(t, s.Rollback())
	require.Zero(t, m.GetFacl(ctx, ino, aclAPI.TypeAccess, &got))
	require.True(t, def.IsEqual(&got))

	// An inode referencing a missing rule is distinct from an absent ACL.
	_, err = direct.db.DB().DB.ExecContext(ctx, "UPDATE "+table+" SET access_acl_id=999999 WHERE inode=$1", ino)
	require.NoError(t, err)
	require.Equal(t, syscall.EIO, m.GetFacl(ctx, ino, aclAPI.TypeAccess, &got))
}
