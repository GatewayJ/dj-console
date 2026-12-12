package console

import (
	"errors"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"
	"time"

	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/jfsclient"
)

type action struct {
	cleanupOnly                                                                                                      bool
	TargetVolume                                                                                                     string
	Options                                                                                                          jfsclient.FileOptions
	Destination, UUID, MinVersion, MaxVersion, BackupFormat, TargetURL, TargetPassword, Bucket, AccessKey, SecretKey string
	SkipTrash                                                                                                        bool
	Tier                                                                                                             *uint64
	From                                                                                                             uint64 `json:"From,string"`
	SID                                                                                                              uint64

	UID, GID                                                *uint32
	Op, Path, Mode, Hour, BackupID, Confirm, Kind, Rule     string
	Capacity, Inodes, TrashDays, UploadLimit, DownloadLimit *uint64
}

func validPath(p string) bool {
	return len(p) > 0 && len(p) <= 4096 && p[0] == '/' && path.Clean(p) == p && !strings.ContainsAny(p, "\x00\r\n")
}

var backupID = regexp.MustCompile(`^[A-Z2-7]{26}$`)
var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)
var permission = regexp.MustCompile(`^[0-7]{3}$`)

func checkAction(a action, p filesystem.Profile) error {
	if p.ScopedS3 && a.Op == "rotate-storage" {
		return errors.New("独立卷的对象存储凭证由 Console 签发")
	}
	if jfsclient.IsFileChange(a.Op) {
		return jfsclient.ValidateFileOptions(a.Op, a.Path, a.Options)
	}
	switch a.Op {
	case "format":
		if p.Storage == "" {
			return errors.New("需要管理员权限和预配置的存储")
		}
	case "settings":
		if a.MinVersion == "" && a.MaxVersion == "" && a.Capacity == nil && a.Inodes == nil && a.TrashDays == nil && a.UploadLimit == nil && a.DownloadLimit == nil {
			return errors.New("请填写需要修改的设置")
		}
		if a.TrashDays != nil && *a.TrashDays > 36500 {
			return errors.New("回收站保留时间超出范围")
		}
	case "quota-set", "quota-delete", "quota-check", "mkdir", "chmod", "chown", "acl-set":
		if a.Op == "chown" && (a.UID == nil || a.GID == nil || *a.UID == 0xffffffff || *a.GID == 0xffffffff) {
			return errors.New("请提供有效的 UID 与 GID")
		}
		if a.Op == "acl-set" {
			if a.Kind != "access" && a.Kind != "default" {
				return errors.New("ACL 类型无效")
			}
			if _, e := jfsclient.ParseACL(a.Rule); e != nil {
				return e
			}
		}
		if !validPath(a.Path) {
			return errors.New("请输入卷内绝对路径")
		}
		if a.Op == "quota-set" && (value(a.Capacity) == 0 && value(a.Inodes) == 0) {
			return errors.New("请至少设置一项大于零的配额")
		}
		if a.Op == "chmod" && !permission.MatchString(a.Mode) {
			return errors.New("请输入三位八进制权限")
		}
	case "restore":
		if _, e := time.Parse("2006-01-02-15", a.Hour); e != nil {
			return errors.New("请选择有效的回收站小时目录")
		}
		if os.Geteuid() != 0 {
			return errors.New("JuiceFS CLI 的回收站恢复需要服务进程具有 root 权限")
		}
	case "verify-backup":
		if !backupID.MatchString(a.BackupID) {
			return errors.New("备份编号无效")
		}
	case "enable-trash":
		if value(a.TrashDays) < 1 || value(a.TrashDays) > 36500 {
			return errors.New("回收站保留时间须为 1 至 36500 天")
		}
	case "disable-trash", "disable-account-quota", "disable-changelog", "enable-account-quota", "gc-delete", "compact", "repair", "enable-acl":
		if a.Confirm != p.Name {
			return errors.New("需要管理员输入完整卷名确认")
		}
		if a.Op == "repair" && !validPath(a.Path) {
			return errors.New("请输入需要修复的卷内路径")
		}
	case "rename", "clone":
		if !validPath(a.Path) || a.Path == "/" || !validPath(a.Destination) || a.Destination == "/" || a.Destination == a.Path {
			return errors.New("请填写不同的源路径和目标路径")
		}
	case "remove":
		if !validPath(a.Path) || a.Path == "/" || a.Confirm != a.Path {
			return errors.New("请输入要删除的完整路径")
		}
	case "quota-repair", "tier-set", "tier-restore":
		if !validPath(a.Path) {
			return errors.New("卷内路径无效")
		}
		if a.Op == "tier-set" && (a.Tier == nil || *a.Tier > 3) {
			return errors.New("存储层编号范围为 0 至 3")
		}
	case "tier-config":
		if a.Tier == nil || *a.Tier > 3 || strings.TrimSpace(a.Kind) == "" {
			return errors.New("请填写存储层编号和存储类型")
		}
	case "enable-changelog", "rotate-storage", "destroy", "recover":
		if a.Confirm != p.Name {
			return errors.New("请输入卷名确认")
		}
		if a.Op == "destroy" && !uuidPattern.MatchString(a.UUID) {
			return errors.New("请输入卷 UUID")
		}
		if a.Op == "rotate-storage" || a.Op == "recover" {
			if a.AccessKey == "" || a.SecretKey == "" {
				return errors.New("请提供对象存储凭证")
			}
		}
		if a.Op == "recover" {
			if !backupID.MatchString(a.BackupID) {
				return errors.New("备份编号无效")
			}
			target := filesystem.Profile{Name: p.Name, Tenant: p.Tenant, MetaURL: a.TargetURL, Storage: "s3", Bucket: a.Bucket}
			dest, err := filesystem.Validate(target)
			if err != nil {
				return err
			}
			src, _ := url.Parse(p.MetaURL)
			if filesystem.EndpointID(src) == filesystem.EndpointID(dest) {
				return errors.New("请选择独立的空元数据服务")
			}
		}
	case "backup":
		if a.BackupFormat != "" && a.BackupFormat != "json" && a.BackupFormat != "binary" {
			return errors.New("备份格式无效")
		}
		if a.Path != "" && !validPath(a.Path) {
			return errors.New("备份路径无效")
		}
		if a.BackupFormat == "binary" && (a.SkipTrash || a.Path != "" && a.Path != "/") {
			return errors.New("二进制备份需要完整卷")
		}
	case "account-quota":
		if a.Kind != "list" && a.Kind != "get" && a.Kind != "set" && a.Kind != "delete" && a.Kind != "check" && a.Kind != "repair" {
			return errors.New("请选择配额操作")
		}
		if a.Kind != "list" && a.Kind != "repair" && (a.UID == nil) == (a.GID == nil) {
			return errors.New("请选择一个 UID 或 GID")
		}
		if a.UID != nil && *a.UID == 0 {
			return errors.New("用户配额需要非零 UID")
		}
		if a.Kind == "set" && value(a.Capacity) == 0 && value(a.Inodes) == 0 {
			return errors.New("请设置配额上限")
		}
	case "sync":
		sameVolume := a.TargetVolume == "" || a.TargetVolume == p.Name
		if !validPath(a.Path) || !validPath(a.Destination) || (sameVolume && (a.Path == "/" || a.Destination == "/" || a.Path == a.Destination || strings.HasPrefix(a.Destination+"/", a.Path+"/") || strings.HasPrefix(a.Path+"/", a.Destination+"/"))) {
			return errors.New("请选择两个互不包含的卷内目录")
		}
	case "server-mount":
		if p.LocalMount == "" {
			return errors.New("请在卷配置中登记 local_mount")
		}
	case "service-start", "service-stop":
		if a.Kind != "webdav" && a.Kind != "gateway" {
			return errors.New("请选择服务类型")
		}
	case "objbench":
		if a.Kind != "" && a.Kind != "jfs" && (a.Kind != "s3" || p.Storage != "s3" || p.Bucket == "" || p.ScopedS3) {
			return errors.New("此卷没有登记 S3 桶连接")
		}
	case "mount-info", "bench", "path-compact", "server-umount", "stats", "profile", "debug", "cache-check", "cache-warm", "cache-evict":
		if p.LocalMount == "" || a.SID == 0 {
			return errors.New("请选择控制台主机上已登记的挂载客户端")
		}
		if (strings.HasPrefix(a.Op, "cache-") || a.Op == "mount-info" || a.Op == "path-compact" || a.Op == "bench") && !validPath(a.Path) {
			return errors.New("卷内路径无效")
		}
	case "changelog", "tier-list", "fsck", "gc":
	default:
		return errors.New("未知的管理操作")
	}
	if value(a.Capacity) > 1<<32 || value(a.Inodes) > 1<<60 || value(a.UploadLimit) > 1<<30 || value(a.DownloadLimit) > 1<<30 {
		return errors.New("数值超出支持范围")
	}
	return nil
}
func value(p *uint64) uint64 {
	if p == nil {
		return 0
	}
	return *p
}
