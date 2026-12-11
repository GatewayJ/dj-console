package meta

import (
	"bytes"
	"errors"
	"io"
	"syscall"
	"testing"
)

type streamNative struct {
	Meta
	payload []byte
	failure error
}

func (n *streamNative) DumpMetaV2(ctx Context, w io.Writer, opt *DumpOption) error {
	if opt.KeepSecret || opt.Threads != 3 {
		return syscall.EINVAL
	}
	if _, err := w.Write(n.payload); err != nil {
		return err
	}
	opt.Progress("node", 42)
	return n.failure
}

func TestDJFSBinaryBackupStream(t *testing.T) {
	native := &streamNative{payload: bytes.Repeat([]byte{0xff, 0x00, 0x21}, 180000)}
	remote := parityClient(t, native, false)
	for _, success := range []bool{true, false} {
		if !success {
			native.failure = errors.New("snapshot failed after writing segments")
		}
		var output bytes.Buffer
		var count int
		err := remote.DumpMetaV2(Background(), &output, &DumpOption{Threads: 3, Progress: func(segment string, n int) {
			if segment == "node" {
				count += n
			}
		}})
		if !bytes.Equal(output.Bytes(), native.payload) || count != 42 || (err == nil) != success {
			t.Fatalf("received %d bytes, progress %d, result %v", output.Len(), count, err)
		}
	}
	if err := remote.DumpMetaV2(Background(), io.Discard, &DumpOption{KeepSecret: true}); !errors.Is(err, syscall.EACCES) {
		t.Fatalf("keep secret: %v", err)
	}
}

func TestDJFSBackupFormat(t *testing.T) {
	f := Format{Bucket: "internal", AccessKey: "id", SecretKey: "secret", EncryptKey: "key", SessionToken: "token"}
	direct := f
	(&Config{}).redactMountBackup(&direct)
	if direct.Bucket != "internal" || direct.EncryptKey != "key" {
		t.Fatal("native backup format changed")
	}
	(&Config{mountBackupBucket: "external"}).redactMountBackup(&f)
	if f.Bucket != "external" || f.AccessKey != "" || f.SecretKey != "removed" || f.SessionToken != "removed" || f.EncryptKey != "removed" {
		t.Fatal("mount backup format contains private fields")
	}
}

func TestDJFSChangelogCredentials(t *testing.T) {
	for _, op := range []string{"STORETOKEN", "UPDATETOKEN"} {
		entry := "123.45|" + op + "(7,private-credential)|(3,1)"
		if publicChange(entry) != "123.45|"+op+"(removed)|(3,1)" {
			t.Fatal("credential operation was not redacted")
		}
	}
	const regular = "123.45|CREATE(1,STORETOKEN,0,0,1,0,0,path,linux,true):4|(3,2)"
	if publicChange(regular) != regular {
		t.Fatal("file operation changed")
	}
}
