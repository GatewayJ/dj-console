package jfsclient

import (
	"reflect"
	"strings"
	"testing"

	jfs "github.com/juicedata/juicefs/sdk/go"
)

// When upgrading the SDK, classify new public methods with the Console workflow
// that exposes their behavior. Handle and io/fs adapters share the file workflows.
func TestSDKSurface(t *testing.T) {
	surfaces := []struct {
		typeOf    reflect.Type
		workflows map[string]string
	}{
		{reflect.TypeOf((*jfs.Client)(nil)), map[string]string{
			"metadata":                 "Stat Lstat Info Summary",
			"directory and links":      "Mkdir MkdirAll Remove Rmdir RemoveAll Rename Link Symlink Readlink ReadDir Clone",
			"file transfers":           "Open Create OpenFile ReadFile WriteFile Truncate FS",
			"ownership and attributes": "Chmod Chown Lchown Chtimes Getxattr Listxattr Setxattr Removexattr",
			"quotas":                   "SetQuota GetQuota DelQuota ListQuota CheckQuota",
			"clients and cache":        "Warmup Status SessionInfo Gatherer",
			"worker lifetime":          "Name Close",
		}},
		{reflect.TypeOf((*jfs.File)(nil)), map[string]string{
			"transfers and byte ranges":       "Name Read ReadAt Write WriteAt WriteString Seek Stat Truncate Sync Close",
			"ownership and directory listing": "Chmod Chown ReadDir Readdir Readdirnames",
		}},
	}
	for _, surface := range surfaces {
		known := map[string]bool{}
		for _, methods := range surface.workflows {
			for _, name := range strings.Fields(methods) {
				known[name] = true
			}
		}
		for i := 0; i < surface.typeOf.NumMethod(); i++ {
			name := surface.typeOf.Method(i).Name
			if !known[name] {
				t.Errorf("classify new %s.%s and verify its Console workflow", surface.typeOf, name)
			}
			delete(known, name)
		}
		for name := range known {
			t.Errorf("%s.%s no longer exists", surface.typeOf, name)
		}
	}
}
