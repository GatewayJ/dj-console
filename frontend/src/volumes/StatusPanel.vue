<script setup>
import { computed } from "vue";
import { bytes } from "../format.js";
import Metrics from "../components/Metrics.vue";
import DataTable from "../components/DataTable.vue";
const props = defineProps({ data: Object });
defineEmits(["action"]);
const rows = computed(() => {
  const c = props.data.Setting;
  return [
    ["文件系统 UUID", c.UUID],
    ["对象存储类型", c.Storage],
    ["数据块大小", bytes(c.BlockSize)],
    ["压缩算法", c.Compression || "无"],
    ["容量上限", c.Capacity ? bytes(c.Capacity) : "无限制"],
    ["inode 上限", c.Inodes || "无限制"],
    ["回收站保留", c.TrashDays + " 天"],
    [
      "上传 / 下载限速",
      (c.UploadLimit || "无限制") +
        " / " +
        (c.DownloadLimit || "无限制") +
        " Mbps",
    ],
    ["POSIX ACL", c.EnableACL ? "启用" : "关闭"],
  ];
});
</script>
<template>
  <Metrics
    :rows="[
      ['已用容量', bytes(data.Stat.UsedSpace)],
      ['已用 inode', data.Stat.UsedInodes],
      ['挂载客户端', data.Sessions?.length || 0],
    ]"
  />
  <section class="panel">
    <h2>卷配置</h2>
    <DataTable :headers="['配置项', '当前值']" :rows="rows" />
    <button @click="$emit('action', 'settings')">修改卷设置</button>
  </section>
</template>
