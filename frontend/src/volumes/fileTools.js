// Each field describes the argument of a volume-local Go SDK operation.
export const fileTools = {
  "tree-summary": ["目录树统计", "Depth", "Entries"],
  stat: ["文件属性（跟随链接）"],
  lstat: ["文件属性（链接本身）"],
  info: ["文件与目录用量", "Recursive", "Strict"],
  readlink: ["读取符号链接目标"],
  "range-read": ["按位置读取文件", "Offset", "Length"],
  "xattr-list": ["列出扩展属性"],
  "xattr-get": ["读取扩展属性", "Attribute"],
  "quota-get": ["查询目录配额"],
  "sdk-metrics": ["读取 SDK 会话指标"],
  "sdk-cache-check": ["检查 Console SDK 缓存", "Threads"],
  "sdk-cache-warm": ["预热 Console SDK 缓存", "Threads"],
  "sdk-cache-evict": ["清除 Console SDK 缓存", "Threads"],
  "create-file": ["创建空文件"],
  "mkdir-all": ["创建多级目录"],
  link: ["创建文件硬链接", "Target"],
  symlink: ["创建符号链接", "Target"],
  lchown: ["修改链接所有者", "UID", "GID"],
  chtimes: ["修改访问及修改时间", "AccessTime", "ModifyTime"],
  truncate: ["调整文件长度", "Length"],
  "range-write": ["按位置写入文件", "Offset", "Data"],
  append: ["追加文件内容", "Data"],
  "xattr-set": ["写入扩展属性", "Attribute", "XattrFlag", "Data"],
  "xattr-remove": ["删除扩展属性", "Attribute"],
  unlink: ["删除文件或链接"],
  rmdir: ["删除空目录"],
};
export const fileQueries = new Set([
  "tree-summary",
  "stat",
  "lstat",
  "info",
  "readlink",
  "range-read",
  "xattr-list",
  "xattr-get",
  "quota-get",
  "sdk-metrics",
  "sdk-cache-check",
]);
export const fieldNames = {
  Depth: "目录深度（0 至 255）",
  Entries: "每层条目数（0 至 255）",
  Threads: "并发数量（0 使用 SDK 默认值）",
  Recursive: "递归统计",
  Strict: "精确统计",
  Offset: "文件位置（字节）",
  Length: "长度（字节）",
  Attribute: "扩展属性名称",
  Target: "新链接的卷内路径",
  UID: "用户 UID",
  GID: "用户组 GID",
  AccessTime: "访问时间",
  ModifyTime: "修改时间",
  XattrFlag: "写入模式",
  Data: "内容",
};
export function optionsFor(op, values) {
  const options = {};
  for (const key of fileTools[op].slice(1)) {
    const value = values[key];
    if (key === "Data") {
      if (values.Encoding === "base64") {
        atob(value);
        options.Data = value;
      } else {
        const bytes = new TextEncoder().encode(value);
        if (bytes.length > 8192) throw new Error("单次写入上限为 8192 字节");
        options.Data = btoa(String.fromCharCode(...bytes));
      }
    } else if (
      [
        "Depth",
        "Entries",
        "Threads",
        "Length",
        "Offset",
        "UID",
        "GID",
        "XattrFlag",
      ].includes(key)
    ) {
      const number = Number(value);
      if (value === "" || !Number.isSafeInteger(number) || number < 0)
        throw new Error("请输入有效的非负整数");
      options[key] = number;
    } else if (["AccessTime", "ModifyTime"].includes(key))
      options[key] = new Date(value).toISOString();
    else options[key] = value;
  }
  return options;
}
