package filesystem

import (
	"errors"
	"strconv"
)

// FormatOptions records the options requested at creation for format retries.
type FormatOptions struct {
	Capacity     uint64  `json:",omitempty"` // GiB
	Inodes       uint64  `json:",omitempty"`
	TrashDays    *uint64 `json:",omitempty"`
	EnableACL    bool    `json:",omitempty"`
	Compression  string  `json:",omitempty"`
	BlockSizeKiB uint64  `json:",omitempty"`
}

func (o FormatOptions) Validate() error {
	if o.Capacity > 1<<32 || o.Inodes > 1<<60 {
		return errors.New("卷容量或 inode 上限超出范围")
	}
	if o.TrashDays != nil && *o.TrashDays > 36500 {
		return errors.New("回收站保留时间超出范围")
	}
	switch o.Compression {
	case "", "none", "lz4", "zstd":
	default:
		return errors.New("压缩算法仅支持 none、lz4 和 zstd")
	}
	if n := o.BlockSizeKiB; n != 0 && (n < 64 || n > 16384 || n&(n-1) != 0) {
		return errors.New("数据块大小必须是 64 至 16384 KiB 之间的 2 的整数次幂")
	}
	return nil
}

func (o FormatOptions) Args() []string {
	var args []string
	if o.Capacity != 0 {
		args = append(args, "--capacity", strconv.FormatUint(o.Capacity, 10))
	}
	if o.Inodes != 0 {
		args = append(args, "--inodes", strconv.FormatUint(o.Inodes, 10))
	}
	if o.TrashDays != nil {
		args = append(args, "--trash-days", strconv.FormatUint(*o.TrashDays, 10))
	}
	if o.EnableACL {
		args = append(args, "--enable-acl")
	}
	if o.Compression != "" {
		args = append(args, "--compress", o.Compression)
	}
	if o.BlockSizeKiB != 0 {
		args = append(args, "--block-size", strconv.FormatUint(o.BlockSizeKiB, 10))
	}
	return args
}
