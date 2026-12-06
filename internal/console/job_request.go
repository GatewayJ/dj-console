package console

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"juicefs-console/internal/jfsclient"
)

// The job queue stores a common action, while the HTTP request accepts the
// arguments of the selected operation only.
type jobSubmission action

func jobFields(op string) string {
	if jfsclient.IsFileChange(op) {
		return "Path Options"
	}
	switch op {
	case "backup":
		return "Path BackupFormat SkipTrash"
	case "verify-backup":
		return "BackupID"
	case "recover":
		return "BackupID TargetURL TargetPassword Bucket AccessKey SecretKey Confirm"
	case "rotate-storage":
		return "AccessKey SecretKey Confirm"
	case "destroy":
		return "UUID Confirm"
	case "settings":
		return "MinVersion MaxVersion Capacity Inodes TrashDays UploadLimit DownloadLimit"
	case "quota-set":
		return "Path Capacity Inodes Options"
	case "quota-check", "quota-repair":
		return "Path Options"
	case "mkdir", "quota-delete", "tier-restore":
		return "Path"
	case "chown":
		return "Path UID GID"
	case "chmod":
		return "Path Mode"
	case "acl-set":
		return "Path Kind Rule"
	case "rename":
		return "Path Destination"
	case "clone":
		return "Path Destination Options"
	case "sync":
		return "Path Destination TargetVolume"
	case "remove", "repair":
		return "Path Confirm"
	case "restore":
		return "Hour"
	case "enable-trash":
		return "TrashDays"
	case "tier-set":
		return "Path Tier"
	case "tier-config":
		return "Kind Tier"
	case "account-quota":
		return "Kind UID GID Capacity Inodes"
	case "service-start", "service-stop", "objbench":
		return "Kind"
	case "mount-info", "bench", "path-compact", "cache-check", "cache-warm", "cache-evict":
		return "SID Path"
	case "server-umount", "stats", "profile", "debug":
		return "SID"
	case "changelog":
		return "From"
	case "disable-trash", "disable-account-quota", "disable-changelog", "enable-account-quota", "gc-delete", "compact", "enable-acl", "enable-changelog":
		return "Confirm"
	default:
		return ""
	}
}

func (j *jobSubmission) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	// Decode Options with the same unknown-field checks used for other JSON bodies.
	var a action
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&a); err != nil {
		return err
	}
	allowed := strings.Fields(jobFields(a.Op))
	for field := range fields {
		if field != "Op" && !slices.Contains(allowed, field) {
			return errors.New("任务参数无效")
		}
	}
	*j = jobSubmission(a)
	return nil
}
