package tests

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Volume metadata is owned by JuiceFS. Only infrastructure packages may use its
// runtime or a SQL driver directly.
func TestInfrastructureImports(t *testing.T) {
	root := filepath.Join("..", "internal")
	err := fs.WalkDir(os.DirFS(root), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(root, filepath.FromSlash(path)), nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range f.Imports {
			name, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				return err
			}
			if (name == "database/sql" || strings.HasPrefix(name, "github.com/jackc/pgx/") || name == "github.com/lib/pq") && !strings.HasPrefix(path, "postgres/") {
				t.Errorf("%s imports %s outside the PostgreSQL adapters", path, name)
			}
			if strings.HasPrefix(name, "github.com/juicedata/juicefs/") && !strings.HasPrefix(path, "jfsclient/") {
				t.Errorf("%s imports %s outside the JuiceFS adapter", path, name)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
