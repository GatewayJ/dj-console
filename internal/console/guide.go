package console

import (
	"encoding/base64"
	"fmt"
	"net"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"

	"juicefs-console/internal/deployment"
	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/jfsclient"
)

type guideCommand struct{ Title, Text string }
type guideTarget struct {
	Label, Help string
	Commands    []guideCommand
}
type connectionGuide struct {
	Account, Password, MetaURL, Storage, ClientMetaURL, ClientStorage string
	CanEdit                                                           bool
	Targets                                                           []guideTarget
}

func shellValue(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}
func powershellValue(value string) string {
	// PowerShell also treats typographic quotation marks as delimiters.
	if strings.ContainsAny(value, "‘’‚‛") {
		return "([Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('" + base64.StdEncoding.EncodeToString([]byte(value)) + "')))"
	}
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

func workspaceMountOptions(platform string) []string {
	var bufferMiB string
	switch platform {
	case "darwin":
		bufferMiB = "300"
	case "linux":
		bufferMiB = "64"
	default:
		return nil
	}
	return []string{
		"attr-cache=1s", "entry-cache=1s", "dir-entry-cache=1s",
		"negative-entry-cache=0s", "open-cache=2s", "atime-mode=noatime", "max-uploads=20",
		"max-downloads=200", "prefetch=1", "buffer-size=" + bufferMiB, "writeback=false",
	}
}

func posixMount(platform, cli, name, meta, password, bucket string) string {
	dir := `"$HOME/mnt/` + name + `"`
	lines := []string{"mkdir -p " + dir + " &&\nMETA_PASSWORD=" + shellValue(password) + " " + shellValue(cli) + " mount"}
	if platform == "darwin" {
		lines = append(lines, "-o auto_cache")
	}
	for _, option := range workspaceMountOptions(platform) {
		lines = append(lines, "--"+option)
	}
	if bucket != "" {
		lines = append(lines, "--bucket "+shellValue(bucket))
	}
	return strings.Join(append(lines, shellValue(meta)+" "+dir), " \\\n  ")
}

func loopback(u *url.URL) bool {
	return u != nil && (strings.EqualFold(strings.TrimSuffix(u.Hostname(), "."), "localhost") || net.ParseIP(u.Hostname()).IsLoopback())
}

func makeGuide(p filesystem.Profile, storage jfsclient.Storage, cli string, defaults deployment.Defaults) connectionGuide {
	meta, _ := url.Parse(p.MetaURL) // validated when the profile is registered
	object, _ := url.Parse(storage.Address)
	password := p.Auth.Password
	if password == "" {
		password = os.Getenv(p.MetaPasswordEnv)
	}
	g := connectionGuide{Account: meta.User.Username(), Password: password, MetaURL: p.MetaURL, Storage: storage.Address}
	if g.Storage == "" {
		g.Storage = storage.Kind
	}
	linux := guideTarget{Label: "Linux", Help: "安装 JuiceFS 和 FUSE 后执行。保持挂载终端打开。"}
	mac := guideTarget{Label: "macOS", Help: "安装 JuiceFS 和 macFUSE 后执行。auto_cache 让 Mac 在对端修改文件后重新读取内容。保持挂载终端打开。"}
	win := guideTarget{Label: "Windows", Help: "在已安装 JuiceFS 和 WinFsp 的 PowerShell 中执行。使用空闲盘符 J:，保持挂载终端打开。"}
	host := guideTarget{Label: "服务器本机", Help: "在运行 Console 的服务器终端执行。", Commands: []guideCommand{{"挂载到 ~/mnt/" + p.Name, posixMount(runtime.GOOS, cli, p.Name, p.MetaURL, password, "")}}}
	kube := guideTarget{Label: "Kubernetes CSI"}
	remoteMeta, bucket := defaults.ClientURLs(*meta, object, storage.Kind)
	g.ClientMetaURL = remoteMeta.String()
	g.ClientStorage = g.Storage
	if bucket != "" {
		object, _ = url.Parse(bucket)
		g.ClientStorage = bucket
	}
	localOnly := loopback(&remoteMeta) || loopback(object)
	switch {
	case storage.Kind == "file" || storage.Kind == "mem":
		linux.Help = "当前卷使用服务器本地存储，仅提供服务器本机命令。"
		mac.Help, win.Help, kube.Help = linux.Help, linux.Help, linux.Help
	case localOnly:
		linux.Help = "当前卷使用回环地址。请将对应服务的 client_endpoint 配置为客户端可达的公网或内网地址。"
		mac.Help, win.Help = linux.Help, linux.Help
	default:
		linux.Commands = []guideCommand{{"执行挂载", posixMount("linux", "juicefs", p.Name, remoteMeta.String(), password, bucket)}}
		mac.Commands = []guideCommand{{"执行挂载", posixMount("darwin", "juicefs", p.Name, remoteMeta.String(), password, bucket)}}
		args := ""
		if bucket != "" {
			args = "--bucket " + powershellValue(bucket) + " "
		}
		win.Commands = []guideCommand{{"执行挂载", "$env:META_PASSWORD = " + powershellValue(password) + "\ntry { juicefs.exe mount " + args + powershellValue(remoteMeta.String()) + " 'J:' } finally { Remove-Item Env:META_PASSWORD -ErrorAction SilentlyContinue }"}}
	}
	if kube.Help == "" {
		authURL := remoteMeta
		if password != "" {
			authURL.User = url.UserPassword(meta.User.Username(), password)
		}
		if localOnly {
			kube.Help = "当前卷使用服务器回环地址。可以预览含本卷 schema 的清单。应用前，挂载 Pod 需要能访问元数据和对象存储。"
			kube.Commands = []guideCommand{{"检查集群驱动", "kubectl get csidriver csi.juicefs.com"}, {"预览本卷清单（不创建资源）", csiMount(p.Name, authURL.String(), bucket, true)}}
		} else {
			kube.Help = "在能够访问卷服务且已安装 JuiceFS CSI 的集群执行。命令在 default 命名空间创建 Secret 和 PVC，并创建对应的静态 PV。Pod 可以引用同名 PVC。"
			kube.Commands = []guideCommand{{"在配置了 kubectl 的终端执行", csiMount(p.Name, authURL.String(), bucket, false)}}
		}
	}
	g.Targets = []guideTarget{linux, mac, win, host, kube}
	return g
}

func csiMount(name, meta, bucket string, preview bool) string {
	action := "apply --server-side"
	if preview {
		action = "create --dry-run=client -o name"
	}
	mountOptions := workspaceMountOptions("linux")
	if bucket != "" {
		mountOptions = append(mountOptions, "bucket="+bucket)
	}
	var options strings.Builder
	for _, option := range mountOptions {
		options.WriteString("\n    - " + strconv.Quote(option))
	}
	return fmt.Sprintf(`kubectl %[3]s -f - <<'JUICEFS_VOLUME'
apiVersion: v1
kind: Secret
metadata:
  name: juicefs-%[1]s
  namespace: default
type: Opaque
stringData:
  name: "%[1]s"
  metaurl: %[2]s
---
apiVersion: v1
kind: PersistentVolume
metadata:
  name: juicefs-%[1]s
spec:
  capacity: {storage: 1Gi}
  mountOptions:%[4]s
  accessModes: [ReadWriteMany]
  persistentVolumeReclaimPolicy: Retain
  storageClassName: ""
  claimRef: {namespace: default, name: juicefs-%[1]s}
  csi:
    driver: csi.juicefs.com
    fsType: juicefs
    volumeHandle: juicefs-%[1]s
    nodePublishSecretRef: {name: juicefs-%[1]s, namespace: default}
---
apiVersion: v1
kind: PersistentVolumeClaim
metadata:
  name: juicefs-%[1]s
  namespace: default
spec:
  storageClassName: ""
  volumeName: juicefs-%[1]s
  accessModes: [ReadWriteMany]
  resources: {requests: {storage: 1Gi}}
JUICEFS_VOLUME`, name, strconv.Quote(meta), action, options.String())
}
