package jfsclient

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"

	"github.com/juicedata/juicefs/pkg/meta"
)

// BinaryBackupSetting reads the indexed format segment without loading file metadata.
func BinaryBackupSetting(r io.ReadSeeker) (Setting, error) {
	var backup meta.BakFormat
	footer, err := backup.ReadFooter(r)
	if err != nil {
		return Setting{}, err
	}
	info := footer.Msg.Infos["format"]
	if info == nil || len(info.Offset) != 1 {
		return Setting{}, errors.New("备份缺少唯一的卷设置")
	}
	// Upstream allocates the length recorded in the segment. Check its type and
	// extent against the actual file before handing it to the segment reader.
	end, err := r.Seek(0, io.SeekCurrent)
	if err != nil {
		return Setting{}, err
	}
	offset := info.Offset[0]
	const headerSize = 12
	if end < 0 || uint64(end) < footer.Len+4 {
		return Setting{}, errors.New("备份索引位置无效")
	}
	segmentsEnd := uint64(end) - footer.Len - 4 // EOS precedes the footer.
	if offset > segmentsEnd || segmentsEnd-offset < headerSize {
		return Setting{}, errors.New("备份的卷设置位置无效")
	}
	if _, err := r.Seek(int64(offset), io.SeekStart); err != nil {
		return Setting{}, err
	}
	var header [headerSize]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return Setting{}, err
	}
	if meta.SegType2Name[int(binary.BigEndian.Uint32(header[:4]))] != "format" ||
		binary.BigEndian.Uint64(header[4:]) > segmentsEnd-offset-headerSize {
		return Setting{}, errors.New("备份的卷设置索引无效")
	}
	if _, err := r.Seek(int64(offset), io.SeekStart); err != nil {
		return Setting{}, err
	}
	segment, err := backup.ReadSegment(r)
	if err != nil {
		return Setting{}, err
	}
	var setting Setting
	err = json.Unmarshal([]byte(segment.String()), &setting)
	return setting, err
}
