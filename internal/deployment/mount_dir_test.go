package deployment

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrivateMountDirectory(t *testing.T) {
	root, err := os.MkdirTemp("", "djfs-dir-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	dir := filepath.Join(root, "mounts")
	got, err := MountStateDir(dir, "")
	if err != nil || got != dir {
		t.Fatal(got, err)
	}
	link := filepath.Join(root, "link")
	if err = os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if _, err = MountStateDir(link, ""); err == nil {
		t.Fatal("accepted symlink mount state directory")
	}
	if err = os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err = MountStateDir(dir, ""); err == nil {
		t.Fatal("accepted world-accessible mount state directory")
	}
	if _, err = MountStateDir(filepath.Join(root, strings.Repeat("a", 100)), ""); err == nil {
		t.Fatal("accepted directory too long for worker sockets")
	}
}
