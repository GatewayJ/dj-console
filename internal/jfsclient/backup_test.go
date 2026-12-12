package jfsclient

import (
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/juicedata/juicefs/pkg/meta"
	"github.com/juicedata/juicefs/pkg/meta/pb"
	"google.golang.org/protobuf/proto"
)

type measuredBackup struct {
	*os.File
	read int
}

func (f *measuredBackup) Read(b []byte) (int, error) {
	n, err := f.File.Read(b)
	f.read += n
	return n, err
}

func TestBinaryBackupSettingReadsIndexAndFormat(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "volume.bin"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	const offset = 1 << 30
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	payload, err := proto.Marshal(&pb.Format{Data: []byte(`{"Name":"volume","UUID":"uuid","Storage":"s3"}`)})
	if err != nil {
		t.Fatal(err)
	}
	var formatID uint32
	for id, name := range meta.SegType2Name {
		if name == "format" {
			formatID = uint32(id)
		}
	}
	for _, v := range []any{formatID, uint64(len(payload)), payload, uint32(meta.BakEOS)} {
		if err := binary.Write(f, binary.BigEndian, v); err != nil {
			t.Fatal(err)
		}
	}
	footer := meta.BakFooter{Msg: &pb.Footer{Magic: meta.BakMagic, Version: meta.BakVersion,
		Infos: map[string]*pb.Footer_SegInfo{"format": {Offset: []uint64{offset}, Num: 1}},
	}}
	if err := footer.Marshal(f); err != nil {
		t.Fatal(err)
	}
	reader := &measuredBackup{File: f}
	setting, err := BinaryBackupSetting(reader)
	if err != nil || setting.Name != "volume" || setting.Storage != "s3" || reader.read > 4096 {
		t.Fatalf("read %d bytes, storage %q: %v", reader.read, setting.Storage, err)
	}
	if _, err := f.WriteAt(binary.BigEndian.AppendUint64(nil, ^uint64(0)), offset+4); err != nil {
		t.Fatal(err)
	}
	if _, err := BinaryBackupSetting(f); err == nil {
		t.Fatal("invalid format size accepted")
	}
	if err := f.Truncate(0); err != nil {
		t.Fatal(err)
	}
	if _, err := BinaryBackupSetting(f); err == nil {
		t.Fatal("missing footer accepted")
	}
}
