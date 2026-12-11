<script setup>
import { computed, onBeforeUnmount, ref } from "vue";
import { api, volumeURL } from "../api.js";
import { volumeSettingsValues } from "./actions.js";
import { bytes } from "../format.js";
import CopyButton from "../components/CopyButton.vue";
import Metrics from "../components/Metrics.vue";
import DataTable from "../components/DataTable.vue";
const props = defineProps({ data: Object });
const emit = defineEmits(["action"]);
const loadingSettings = ref(false);
const settingsError = ref("");
const controller = new AbortController();
onBeforeUnmount(() => controller.abort());
async function editSettings() {
  if (loadingSettings.value) return;
  const name = props.data.Setting.Name;
  settingsError.value = "";
  loadingSettings.value = true;
  try {
    const settings = await api.get(volumeURL(name) + "/features", controller.signal);
    if (!controller.signal.aborted && props.data.Setting.Name === name)
      emit("action", "settings", volumeSettingsValues(settings));
  } catch (err) {
    if (!controller.signal.aborted) settingsError.value = err.message;
  } finally {
    loadingSettings.value = false;
  }
}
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
      ['已用容量', bytes(data.Stat.UsedSpace), 'database'],
      ['已用 inode', data.Stat.UsedInodes, 'layers'],
      ['挂载客户端', data.Sessions?.length || 0, 'network'],
    ]"
  />
  <section class="panel">
    <h2>卷配置</h2>
    <DataTable :headers="['配置项', '当前值']" :rows="rows" v-slot="{ row }">
      <td>{{ row[0] }}</td>
      <td>{{ row[1] }}<CopyButton v-if="row[0] === '文件系统 UUID'" compact label="复制 UUID" :text="row[1]" /></td>
    </DataTable>
    <button :disabled="loadingSettings" @click="editSettings">
      {{ loadingSettings ? "正在读取卷设置…" : "修改卷设置" }}
    </button>
    <p v-if="settingsError" class="error" role="alert">{{ settingsError }}</p>
  </section>
</template>
