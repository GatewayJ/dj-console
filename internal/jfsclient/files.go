package jfsclient

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"time"

	jfs "github.com/juicedata/juicefs/sdk/go"
)

type entry struct {
	Name, Mode string
	UID, GID   uint32
	Directory  bool
	Size       int64
	Modified   time.Time
}

func upload(c *jfs.Client, r Request) error {
	input, err := os.Open(r.TransferFile)
	if err != nil {
		return err
	}
	defer input.Close()
	tmp := path.Join(path.Dir(r.Path), ".upload-"+rand.Text())
	f, err := c.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	defer c.Remove(tmp)
	_, err = io.Copy(f, input)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if r.Overwrite {
		return c.Rename(tmp, r.Path)
	}
	return c.Link(tmp, r.Path)
}
func download(c *jfs.Client, r Request) error {
	f, err := c.Open(r.Path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("请选择普通文件")
	}
	out, err := os.OpenFile(r.TransferFile, os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, f)
	closeErr := out.Close()
	if err != nil {
		return err
	}
	return closeErr
}
func browse(c *jfs.Client, r Request) (any, error) {
	f, err := c.Open(r.Path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	for n := r.Offset; n > 0; {
		batch, err := f.Readdir(min(n, 200))
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		if len(batch) == 0 {
			break
		}
		n -= len(batch)
	}
	infos, err := f.Readdir(101)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	rows := make([]entry, 0, min(len(infos), 100))
	for _, i := range infos[:min(len(infos), 100)] {
		st := i.Sys().(*jfs.Stat)
		rows = append(rows, entry{Name: i.Name(), Mode: i.Mode().String(), UID: st.Uid, GID: st.Gid, Directory: i.IsDir(), Size: i.Size(), Modified: i.ModTime()})
	}
	return map[string]any{"entries": rows, "more": len(infos) > 100}, nil
}
