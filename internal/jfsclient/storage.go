package jfsclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"

	jfscli "github.com/juicedata/juicefs/cmd"

	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/jsonutil"
)

type StorageUpdate struct{ MetaURL, Bucket, AccessKey, SecretKey string }

// Pass credentials to the official config command in memory, outside OS argument lists.
func StorageWorker() error {
	var u StorageUpdate
	if err := jsonutil.Decode(os.Stdin, &u); err != nil {
		return err
	}
	args := []string{"juicefs", "config", "--yes", "--access-key", u.AccessKey, "--secret-key", u.SecretKey}
	if u.Bucket != "" {
		args = append(args, "--bucket", u.Bucket, "--storage", "s3")
	}
	return jfscli.Main(append(args, u.MetaURL))
}
func (s *Runner) ConfigureStorage(ctx context.Context, p filesystem.Profile, u StorageUpdate) error {
	cmd := exec.CommandContext(ctx, s.self, "storage-worker")
	b, err := json.Marshal(u)
	if err != nil {
		return err
	}
	cmd.Stdin = bytes.NewReader(b)
	cmd.Env = childEnv(p)
	if cmd.Run() != nil {
		return errors.New("JuiceFS 更新对象存储失败，请核对凭证、对象副本和访问权限")
	}
	return nil
}
