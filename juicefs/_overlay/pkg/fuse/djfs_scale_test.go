//go:build linux

package fuse

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	gofuse "github.com/hanwen/go-fuse/v2/fuse"
	"github.com/juicedata/juicefs/pkg/chunk"
	"github.com/juicedata/juicefs/pkg/meta"
	"github.com/juicedata/juicefs/pkg/object"
	"github.com/juicedata/juicefs/pkg/vfs"
)

type scaleMount struct {
	path   string
	sid    uint64
	client meta.Meta
	server *gofuse.Server
}

// Each mount uses a distinct RPC client, native SID, VFS and kernel FUSE
// connection. Running them in one address space avoids 1000 CLI supervisors.
func (m *scaleMount) start(uri string, initVFS *sync.Mutex) error {
	if err := os.Mkdir(m.path, 0700); err != nil {
		return err
	}
	conf := meta.DefaultConf()
	conf.MaxDeletes = 10 // same default as juicefs mount
	conf.MountPoint = m.path
	m.client = meta.NewClient(uri, conf)
	format, err := m.client.Load(true)
	if err != nil {
		return err
	}
	credentials := m.client.(interface {
		S3CredentialsForShard(int) aws.CredentialsProvider
	})
	blob, err := object.NewS3WithProvider(format.Storage, format.Bucket, credentials.S3CredentialsForShard(0))
	if err != nil {
		return err
	}
	cfg := &chunk.Config{BlockSize: format.BlockSize * 1024, Compress: format.Compression,
		BufferSize: 16 << 20, MaxUpload: 2, MaxDownload: 2, CacheDir: "memory"}
	store := chunk.NewCachedStore(object.WithPrefix(blob, format.Name+"/"), *cfg, nil)
	if err := m.client.NewSession(true); err != nil {
		return err
	}
	m.sid = conf.Sid
	vc := &vfs.Config{Meta: conf, Format: *format, Chunk: cfg, FuseOpts: &vfs.FuseOptions{}, HideInternal: true}
	// JuiceFS updates the process-wide internal configuration inode on startup.
	initVFS.Lock()
	v := vfs.NewVFS(vc, m.client, store, nil, nil)
	initVFS.Unlock()
	opt := GenFuseOpt(vc, "", 1, false, !format.EnableACL, 128<<10)
	server, err := gofuse.NewServer(newFileSystem(vc, v), m.path, &opt)
	if err != nil {
		return err
	}
	m.server = server
	go server.Serve()
	return server.WaitMount()
}

func (m *scaleMount) close() error {
	var err error
	if m.server != nil {
		err = syscall.Unmount(m.path, 0)
		if err == nil {
			m.server.Wait()
		}
	}
	if m.client != nil {
		if e := m.client.CloseSession(); err == nil {
			err = e
		}
	}
	return err
}

func TestDJFSScale(t *testing.T) {
	uri := os.Getenv("DJFS_SCALE_URI")
	if uri == "" {
		t.Skip("run through make smoke-scale")
	}
	n, err := strconv.Atoi(os.Getenv("DJFS_SCALE_COUNT"))
	if err != nil || n < 2 {
		t.Fatal("invalid mount count")
	}
	dir := t.TempDir()
	mounts := make([]scaleMount, n)
	run := func(label string, parallel int, fn func(int, *scaleMount) error) {
		start := time.Now()
		var wg sync.WaitGroup
		slots := make(chan struct{}, parallel)
		for i := range mounts {
			slots <- struct{}{}
			wg.Go(func() {
				defer func() { <-slots }()
				if err := fn(i, &mounts[i]); err != nil {
					t.Errorf("%s mount %d: %v", label, i, err)
				}
			})
		}
		wg.Wait()
		t.Logf("%s %d mounts in %v", label, n, time.Since(start))
		if t.Failed() && label != "unmount" {
			t.FailNow()
		}
	}
	defer run("unmount", 32, func(_ int, m *scaleMount) error { return m.close() })
	var initVFS sync.Mutex
	run("mount", 24, func(i int, m *scaleMount) error {
		m.path = filepath.Join(dir, strconv.Itoa(i))
		return m.start(uri, &initVFS)
	})
	mountIDs := func() map[string]string {
		data, err := os.ReadFile("/proc/self/mountinfo")
		if err != nil {
			t.Fatal(err)
		}
		ids := make(map[string]string)
		for _, line := range strings.Split(string(data), "\n") {
			fields := strings.Fields(line)
			if len(fields) > 5 && filepath.Dir(fields[4]) == dir && strings.Contains(line, " - fuse") {
				ids[fields[4]] = fields[0]
			}
		}
		return ids
	}
	before := mountIDs()
	sids := make([]uint64, n)
	for i, m := range mounts {
		if before[m.path] == "" || m.sid == 0 {
			t.Fatalf("missing FUSE mount or SID for %s", m.path)
		}
		sids[i] = m.sid
	}
	t.Logf("verified %d kernel FUSE mounts", len(before))
	run("mkdir", n, func(i int, m *scaleMount) error {
		return os.Mkdir(filepath.Join(m.path, "item-"+strconv.Itoa(i)), 0700)
	})
	signals := os.Getenv("DJFS_SCALE_SIGNALS")
	raw, err := json.Marshal(sids)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(signals, "sids.tmp"), raw, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(signals, "sids.tmp"), filepath.Join(signals, "sids")); err != nil {
		t.Fatal(err)
	}
	waitHost := func(marker string) {
		t.Helper()
		deadline := time.Now().Add(90 * time.Second)
		for {
			if _, err := os.Stat(filepath.Join(signals, marker)); err == nil {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("host did not create %s", marker)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	waitHost("continue")
	run("cross-mount stat and rename", n, func(i int, m *scaleMount) error {
		old := filepath.Join(m.path, "item-"+strconv.Itoa((i+1)%n))
		info, err := os.Stat(old)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("missing directory %s", old)
		}
		return os.Rename(old, old+"-done")
	})
	run("rmdir", n, func(i int, m *scaleMount) error {
		return os.Remove(filepath.Join(m.path, "item-"+strconv.Itoa(i)+"-done"))
	})
	after := mountIDs()
	for path, id := range before {
		if after[path] != id {
			t.Fatalf("mount ID changed for %s", path)
		}
	}
	if err := os.WriteFile(filepath.Join(signals, "checked"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	waitHost("unmount")
}
