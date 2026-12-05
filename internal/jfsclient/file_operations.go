package jfsclient

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"time"

	jfs "github.com/juicedata/juicefs/sdk/go"
)

// FileOptions contains only volume-local arguments available to the web client.
type FileOptions struct {
	Depth, Entries         uint8
	Threads                uint8
	Preserve, QuotaStrict  *bool
	CreateParents          bool
	Target                 string
	Attribute              string
	Data                   []byte
	Offset                 *int64
	Length                 *int64
	AccessTime, ModifyTime *time.Time
	UID, GID               *uint32
	Recursive, Strict      bool
	XattrFlag              int
}

var fileQueries = map[string]bool{
	"tree-summary": true, "sdk-cache-check": true, "stat": true, "lstat": true, "info": true, "readlink": true, "range-read": true,
	"xattr-list": true, "xattr-get": true, "quota-get": true, "sdk-metrics": true,
}
var fileChanges = map[string]bool{
	"sdk-cache-warm": true, "sdk-cache-evict": true, "mkdir-all": true, "create-file": true, "unlink": true, "rmdir": true,
	"link": true, "symlink": true, "lchown": true, "chtimes": true, "truncate": true,
	"range-write": true, "append": true, "xattr-set": true, "xattr-remove": true,
}

func IsFileQuery(op string) bool  { return fileQueries[op] }
func IsFileChange(op string) bool { return fileChanges[op] }

func ValidateFileOptions(op, name string, o FileOptions) error {
	if !IsFileQuery(op) && !IsFileChange(op) {
		return errors.New("未知的文件操作")
	}
	valid := func(s string) bool {
		return s != "" && len(s) <= 4096 && s[0] == '/' && path.Clean(s) == s && !strings.ContainsAny(s, "\x00\r\n")
	}
	if !valid(name) || (name == "/" && IsFileChange(op) && op != "xattr-set" && op != "xattr-remove" && op != "chtimes" && !strings.HasPrefix(op, "sdk-cache-")) {
		return errors.New("请输入有效的卷内路径")
	}
	switch op {
	case "link", "symlink":
		if !valid(o.Target) || o.Target == "/" || o.Target == name {
			return errors.New("请输入不同的卷内目标路径")
		}
	case "lchown":
		if o.UID == nil || o.GID == nil || *o.UID == ^uint32(0) || *o.GID == ^uint32(0) {
			return errors.New("请输入有效的 UID 和 GID")
		}
	case "chtimes":
		if o.AccessTime == nil || o.ModifyTime == nil {
			return errors.New("请填写访问时间和修改时间")
		}
	case "range-write", "range-read":
		if o.Offset == nil || *o.Offset < 0 || *o.Offset > (1<<53)-1 {
			return errors.New("文件位置超出范围")
		}
	case "xattr-get", "xattr-set", "xattr-remove":
		if o.Attribute == "" || len(o.Attribute) > 255 || strings.ContainsRune(o.Attribute, 0) || o.XattrFlag < 0 || o.XattrFlag > 2 {
			return errors.New("请输入有效的扩展属性名称和写入模式")
		}
	}
	if op == "range-read" && (o.Length == nil || *o.Length < 1 || *o.Length > 8192) {
		return errors.New("每次读取 1 至 8192 字节")
	}
	if op == "truncate" && (o.Length == nil || *o.Length < 0 || *o.Length >= 1<<53) {
		return errors.New("请填写有效的文件长度")
	}
	if len(o.Data) > 8192 {
		return errors.New("单次写入上限为 8192 字节，完整文件请使用上传")
	}
	return nil
}

func fileOperation(c *jfs.Client, r Request) (any, error) {
	o := r.Options
	if err := ValidateFileOptions(r.Operation, r.Path, o); err != nil {
		return nil, err
	}
	switch r.Operation {
	case "stat", "lstat":
		stat := c.Stat
		if r.Operation == "lstat" {
			stat = c.Lstat
		}
		i, err := stat(r.Path)
		if err != nil {
			return nil, err
		}
		return i.Sys(), nil
	case "info":
		return c.Info(r.Path, &jfs.InfoOptions{Recursive: o.Recursive, Strict: o.Strict})
	case "tree-summary":
		return c.Summary(r.Path, int(o.Depth), int(o.Entries))
	case "quota-get":
		return c.GetQuota(r.Path)
	case "mkdir-all":
		return nil, c.MkdirAll(r.Path, 0755)
	case "create-file":
		f, err := c.OpenFile(r.Path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if err != nil {
			return nil, err
		}
		return nil, f.Close()
	case "unlink":
		i, err := c.Lstat(r.Path)
		if err != nil {
			return nil, err
		}
		if i.IsDir() {
			return nil, errors.New("请选择文件或链接")
		}
		return nil, c.Remove(r.Path)
	case "rmdir":
		return nil, c.Rmdir(r.Path)
	case "link":
		return nil, c.Link(r.Path, o.Target)
	case "symlink":
		return nil, c.Symlink(r.Path, o.Target)
	case "readlink":
		return c.Readlink(r.Path)
	case "lchown":
		return nil, c.Lchown(r.Path, int(*o.UID), int(*o.GID))
	case "chtimes":
		return nil, c.Chtimes(r.Path, *o.AccessTime, *o.ModifyTime)
	case "truncate":
		return nil, c.Truncate(r.Path, *o.Length)
	case "xattr-list":
		return c.Listxattr(r.Path)
	case "xattr-get":
		data, err := c.Getxattr(r.Path, o.Attribute)
		return base64.StdEncoding.EncodeToString(data), err
	case "xattr-set":
		return nil, c.Setxattr(r.Path, o.Attribute, o.Data, jfs.XattrFlag(o.XattrFlag))
	case "xattr-remove":
		return nil, c.Removexattr(r.Path, o.Attribute)
	case "range-read":
		f, err := c.Open(r.Path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		b := make([]byte, *o.Length)
		n, err := f.ReadAt(b, *o.Offset)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		return map[string]any{"bytes": n, "base64": base64.StdEncoding.EncodeToString(b[:n])}, nil
	case "range-write", "append":
		flags := os.O_WRONLY
		if r.Operation == "append" {
			flags |= os.O_APPEND
		}
		f, err := c.OpenFile(r.Path, flags, 0)
		if err != nil {
			return nil, err
		}
		var n int
		if r.Operation == "append" {
			n, err = f.Write(o.Data)
		} else {
			n, err = f.WriteAt(o.Data, *o.Offset)
		}
		if err == nil && n != len(o.Data) {
			err = io.ErrShortWrite
		}
		if err == nil {
			err = f.Sync()
		}
		return n, errors.Join(err, f.Close())
	case "sdk-cache-warm", "sdk-cache-evict", "sdk-cache-check":
		if _, err := c.Stat(r.Path); err != nil {
			return nil, err
		}
		return c.Warmup([]string{r.Path}, &jfs.WarmupOptions{Threads: int(o.Threads), Evict: r.Operation == "sdk-cache-evict", Check: r.Operation == "sdk-cache-check"})
	case "sdk-metrics":
		return c.Gatherer().Gather()
	}
	return nil, fmt.Errorf("未知操作 %q", r.Operation)
}
