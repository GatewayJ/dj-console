package jfsclient

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path"
	"strings"
	"syscall"

	"github.com/juicedata/juicefs/pkg/meta"
	jfs "github.com/juicedata/juicefs/sdk/go"
)

// A short-lived worker contains upstream driver's process-level exits and isolates
// credentials and POSIX sessions between volumes.
type Request struct {
	CacheDir                                         string
	Options                                          FileOptions
	Operation, Name, MetaURL, Path, Kind, Rule, Mode string
	UID, GID                                         uint32
	Capacity, Inodes, SID                            uint64
	Offset                                           int
	Destination, TransferFile                        string
	Overwrite                                        bool
}

func SDKWorker() error {
	var r Request
	if err := json.NewDecoder(os.Stdin).Decode(&r); err != nil {
		return err
	}
	if r.Operation == "destroy-identity" {
		conf := meta.DefaultConf()
		conf.ReadOnly = true
		m := meta.NewClient(r.MetaURL, conf)
		defer m.Shutdown()
		f, err := m.Load(false)
		if errors.Is(err, meta.ErrNotFormatted) {
			return json.NewEncoder(os.Stdout).Encode(nil)
		}
		if err != nil {
			return err
		}
		if f.Name != r.Name || f.UUID == "" {
			return errors.New("卷身份与登记信息不符")
		}
		return json.NewEncoder(os.Stdout).Encode(f.UUID)
	}
	conf := jfs.DefaultConfig()
	if r.CacheDir != "" && (strings.HasPrefix(r.Operation, "sdk-cache-") || r.Operation == "download" || r.Operation == "range-read") {
		conf.CacheDir = r.CacheDir
	}
	conf.NoUsageReport = true
	conf.NoSession = true
	conf.ReadOnly = !sdkWrite(r.Operation)
	c, err := jfs.New(r.Name, r.MetaURL, conf)
	if err != nil {
		return fmt.Errorf("连接文件系统失败: %w", err)
	}
	result, err := sdkAction(c, r)
	closeErr := c.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return errors.New("关闭文件系统会话失败")
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}
func sdkWrite(op string) bool {
	if IsFileChange(op) {
		return true
	}
	switch op {
	case "upload", "rename", "clone", "remove", "quota-repair", "mkdir", "acl-set", "chown", "chmod", "quota-set", "quota-delete":
		return true
	}
	return false
}
func sdkAction(c *jfs.Client, r Request) (any, error) {
	s, err := c.Status(false)
	if err != nil {
		return nil, err
	}
	if s.Setting.Name != r.Name {
		return nil, errors.New("配置的卷名与元数据中的卷名不一致")
	}
	if IsFileChange(r.Operation) || IsFileQuery(r.Operation) {
		return fileOperation(c, r)
	}
	switch r.Operation {
	case "sync-directory":
		for parent := r.Path; parent != "/"; parent = path.Dir(parent) {
			info, err := c.Lstat(parent)
			if err != nil {
				return nil, err
			}
			if !info.IsDir() {
				return nil, errors.New("同步路径需要使用现有实际目录")
			}
		}
		return nil, nil
	case "acl", "acl-set":
		return aclAction(c, r, s.Setting.EnableACL)
	case "status":
		s.Setting.Bucket = "" // endpoints may contain signed query strings
		return s, nil
	case "session":
		return c.SessionInfo(r.SID)
	case "quotas":
		return c.ListQuota()
	case "quota-set":
		return nil, c.SetQuota(r.Path, jfs.QuotaOptions{Capacity: r.Capacity, Inodes: r.Inodes, Strict: r.Options.QuotaStrict == nil || *r.Options.QuotaStrict, Create: r.Options.CreateParents})
	case "quota-delete":
		return nil, c.DelQuota(r.Path)
	case "quota-check", "quota-repair":
		return c.CheckQuota(r.Path, &jfs.CheckQuotaOptions{Strict: r.Options.QuotaStrict == nil || *r.Options.QuotaStrict, Repair: r.Operation == "quota-repair"})
	case "summary":
		return c.Summary(r.Path, 1, 20)
	case "mkdir":
		return nil, c.Mkdir(r.Path, 0755)
	case "chown":
		return nil, c.Chown(r.Path, int(r.UID), int(r.GID))
	case "chmod":
		var perm uint32
		if _, err := fmt.Sscanf(r.Mode, "%o", &perm); err != nil {
			return nil, err
		}
		return nil, c.Chmod(r.Path, fs.FileMode(perm))
	case "rename":
		return nil, c.Rename(r.Path, r.Destination)
	case "clone":
		return nil, c.Clone(r.Path, r.Destination, r.Options.Preserve == nil || *r.Options.Preserve)
	case "remove":
		return nil, c.RemoveAll(r.Path)
	case "upload":
		return nil, upload(c, r)
	case "download":
		return nil, download(c, r)
	case "browse":
		return browse(c, r)
	}
	return nil, syscall.EINVAL
}

type Storage struct{ Kind, Address string }

func StorageEndpoint(kind, address string) Storage {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return Storage{Kind: kind}
	}
	u.User, u.RawQuery, u.Fragment, u.ForceQuery = nil, "", "", false
	return Storage{kind, u.String()}
}
