import { ops } from "./labels.js";
export function volumeSettingsValues(setting) {
  return {
    Capacity: setting.Capacity / 2 ** 30,
    Inodes: setting.Inodes,
    TrashDays: setting.TrashDays,
    UploadLimit: setting.UploadLimit,
    DownloadLimit: setting.DownloadLimit,
    MinVersion: setting.MinClientVersion,
    MaxVersion: setting.MaxClientVersion,
  };
}

export function actionSpec(op, preset, volume, directory) {
  const fields = [];
  const dir = directory === "/" ? "" : directory;
  const num = (name, label) => ({
    name,
    label,
    type: "number",
    min: 0,
    required: false,
  });
  const pathField = (label = "卷内路径") => ({
    name: "Path",
    label,
    value: preset.Path || directory,
  });
  const secretField = (name, label) => ({ name, label, type: "password" });
  if (["rename", "clone", "sync"].includes(op))
    fields.push(pathField("源路径"), {
      name: "Destination",
      label: "目标绝对路径",
      value:
        op === "clone" ? (preset.Path || directory) + "-copy" : preset.Path,
    });
  if (op === "remove")
    fields.push({
      name: "Confirm",
      label: "输入完整路径确认删除（包含目录内容）",
      placeholder: preset.Path,
    });
  if (op === "backup") {
    const jsonFormat = values => values.BackupFormat === "json";
    fields.push(
      {
        name: "BackupFormat",
        label: "备份格式",
        options: [
          ["json", "JSON 压缩备份"],
          ["binary", "二进制全卷备份"],
        ],
      },
      { name: "Path", label: "备份范围（JSON）", value: "/", required: false, when: jsonFormat },
      {
        name: "SkipTrash",
        label: "回收站（JSON）",
        when: jsonFormat,
        options: [
          ["no", "包含"],
          ["yes", "跳过"],
        ],
      },
    );
  }
  if (op === "recover")
    fields.push(
      { name: "TargetURL", label: "新的空元数据服务 META-URL" },
      { ...secretField("TargetPassword", "目标元数据密码"), required: false },
      { name: "Bucket", label: "已复制全部对象的独立 S3 桶地址" },
    );
  if (op === "rotate-storage" || op === "recover")
    fields.push(
      secretField("AccessKey", "对象存储 Access Key"),
      secretField("SecretKey", "对象存储 Secret Key"),
    );
  if (op === "tier-config" || op === "tier-set")
    fields.push({
      name: "Tier",
      label: "存储层编号",
      type: "number",
      min: 0,
      max: 3,
    });
  if (op === "tier-config")
    fields.push({ name: "Kind", label: "对象存储支持的 storage class" });
  if (["bench", "mount-info", "path-compact"].includes(op))
    fields.push(pathField());
  if (op === "tier-set" || op === "tier-restore" || op.startsWith("cache-"))
    fields.push(pathField());
  if (op === "destroy")
    fields.push({ name: "UUID", label: "输入概况页显示的卷 UUID" });
  if (op === "changelog")
    fields.push({
      name: "From",
      label: "起始版本（0 表示从现在开始）",
      value: "0",
      pattern: "[0-9]+",
    });
  if (op === "acl-set")
    fields.push(
      { name: "Path", label: "文件或目录", value: directory },
      {
        name: "Kind",
        label: "ACL 类型",
        options: [
          ["access", "访问权限"],
          ["default", "子目录和文件的默认权限"],
        ],
      },
      {
        name: "Rule",
        label: "完整 ACL 规则",
        placeholder: "u::7,g::5,o::0,m::5,u:1001:4",
      },
    );
  if (op === "mkdir")
    fields.push({ name: "Path", label: "新目录路径", value: dir + "/" });
  if (op === "chown")
    fields.push(
      { name: "Path", label: "路径", value: preset.Path || directory },
      { name: "UID", type: "number", min: 0, label: "所有者 UID" },
      { name: "GID", type: "number", min: 0, label: "所属组 GID" },
    );
  if (op === "chmod")
    fields.push(
      { name: "Path", label: "路径", value: preset.Path || directory },
      {
        name: "Mode",
        label: "POSIX 权限",
        placeholder: "例如 750",
        pattern: "[0-7]{3}",
      },
    );
  if (op.startsWith("quota-"))
    fields.push({
      name: "Path",
      label: "目录路径",
      value: preset.Path || directory,
    });
  if (op === "quota-set")
    fields.push(
      { ...num("Capacity", "容量上限（GiB）"), max: 2 ** 32 },
      { ...num("Inodes", "inode 上限"), max: Number.MAX_SAFE_INTEGER },
    );
  if (op === "settings") {
    fields.push(
      num("Capacity", "卷容量上限（GiB）"),
      num("Inodes", "inode 上限"),
      num("TrashDays", "回收站保留天数"),
      num("UploadLimit", "上传限速（Mbps）"),
      num("DownloadLimit", "下载限速（Mbps）"),
      { name: "MinVersion", label: "最低客户端版本", required: Boolean(preset.MinVersion) },
      { name: "MaxVersion", label: "最高客户端版本", required: Boolean(preset.MaxVersion) },
    );
    for (const field of fields) field.value = preset[field.name];
  }
  if (op === "enable-trash")
    fields.push({
      name: "TrashDays",
      label: "回收站保留天数",
      type: "number",
      min: 1,
      max: 36500,
      value: 1,
    });
  if (op === "restore")
    fields.push({
      name: "Hour",
      label: "回收站小时目录",
      placeholder: "YYYY-MM-DD-HH",
    });
  if (op === "repair")
    fields.push({ name: "Path", label: "需要修复的目录", value: directory });
  if (
    [
      "gc-delete",
      "compact",
      "repair",
      "enable-acl",
      "enable-account-quota",
      "disable-account-quota",
      "disable-changelog",
      "disable-trash",
      "enable-changelog",
      "rotate-storage",
      "recover",
      "destroy",
    ].includes(op)
  )
    fields.push({
      name: "Confirm",
      label: "输入卷名确认",
      placeholder: volume,
    });
  for (const [key, label, enabled] of [
    ...(op === "clone" ? [["Preserve", "保留文件属性", true]] : []),
    ...(op === "quota-set"
      ? [["CreateParents", "自动创建缺少的目录", false]]
      : []),
    ...(["quota-set", "quota-check", "quota-repair"].includes(op)
      ? [["QuotaStrict", "精确统计用量", true]]
      : []),
  ]) {
    fields.push({
      name: key,
      label,
      value: enabled ? "yes" : "no",
      options: [
        ["yes", "是"],
        ["no", "否"],
      ],
    });
  }
  const help =
    op === "destroy"
      ? "此操作会永久删除卷的元数据和存储对象。请先卸载全部客户端。"
      : op === "recover"
        ? "请先复制完整对象数据，使用空元数据服务和独立桶。操作完成前请保持目标服务与挂载客户端隔离。"
        : op === "rename"
          ? "目标路径存在时按 POSIX 重命名规则替换目标。"
          : op === "settings"
            ? "容量、inode 上限和限速填 0 表示无限制，回收天数填 0 表示关闭。版本限制使用文件系统客户端版本，例如 1.4.0。已有版本限制不能清空，最低版本只能提高。"
            : op === "verify-backup"
              ? "在独立的临时数据库中导入这份元数据，并检查是否可读取。"
              : "目标文件系统 · " + volume;
  return {
    title: ops[op],
    fields,
    help:
      op === "quota-set"
        ? "容量和 inode 上限至少有一项大于零。"
        : op === "disable-trash"
        ? "关闭后将清空现有回收站，以后删除的文件将直接清除。"
        : help,
  };
}

export function actionPayload(op, preset, data) {
  for (const k of [
    "Capacity",
    "Inodes",
    "TrashDays",
    "UploadLimit",
    "DownloadLimit",
  ]) {
    if (data[k] === "") delete data[k];
    else if (k in data) data[k] = Number(data[k]);
  }
  if (op === "quota-set" && !(data.Capacity > 0 || data.Inodes > 0))
    throw new Error("容量和 inode 上限至少有一项大于零。");
  if (op === "settings") {
    if (["MinVersion", "MaxVersion"].some(key => preset[key] && data[key] === ""))
      throw new Error("已有的客户端版本限制不能清空。");
    const changes = Object.entries(data).filter(
      ([name, value]) => value !== "" && value !== preset[name],
    );
    if (!changes.length) throw new Error("请修改至少一项卷设置");
    return { Op: op, ...Object.fromEntries(changes) };
  }
  for (const key of ["Preserve", "CreateParents", "QuotaStrict"]) {
    if (key in data) {
      (data.Options ??= {})[key] = data[key] === "yes";
      delete data[key];
    }
  }
  if ("SkipTrash" in data) data.SkipTrash = data.SkipTrash === "yes";
  if ("Tier" in data) data.Tier = Number(data.Tier);

  if (op === "chown") {
    data.UID = Number(data.UID);
    data.GID = Number(data.GID);
  }
  return { Op: op, ...preset, ...data };
}

export function resultTab(op) {
  return ["backup", "recover", "verify-backup"].includes(op)
    ? "backups"
    : ["changelog", "enable-changelog", "disable-changelog"].includes(op)
      ? "changes"
      : "jobs";
}
