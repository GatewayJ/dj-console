<script setup>
import { ref, computed } from "vue";
import { api, volumeURL } from "../api.js";
import { bytes } from "../format.js";
import { useResource } from "../useResource.js";
import { ops } from "./labels.js";
import Modal from "../components/Modal.vue";
import Metrics from "../components/Metrics.vue";
const props = defineProps({ data: Object, volume: String });
const emit = defineEmits(["action", "directory"]);
const trash = ref(false);
const { data: stats, error } = useResource(
  () => trash.value,
  (open, signal) =>
    open
      ? api(volumeURL(props.volume) + "/trash-status", undefined, signal)
      : null,
);
const items = computed(() => [
  ["fsck", "检查元数据引用的对象是否完整。"],
  ["gc", "扫描对象存储中的孤立对象。"],
  ["trash", "查看回收站统计及小时目录。"],
  ...(props.data.canRestore
    ? [["restore", "按小时将回收站文件放回原目录。"]]
    : []),
  ...(props.data.canFormat
    ? [["format", "初始化预配置存储，保留已初始化的卷。"]]
    : []),
  ["enable-acl", "永久启用此卷的 POSIX ACL 支持。"],
  ["compact", "合并分片以减少碎片。"],
  ["repair", "递归修复指定目录的元数据。"],
  ["gc-delete", "清理符合 JuiceFS 条件的孤立对象。"],
]);
</script>
<template>
  <section class="panel">
    <h2>维护操作</h2>
    <div class="tools">
      <section class="tool" v-for="[op, description] in items" :key="op">
        <h3>{{ ops[op] || "回收站" }}</h3>
        <p>{{ description }}</p>
        <button @click="op === 'trash' ? (trash = true) : emit('action', op)">
          {{ op === "trash" ? "查看" : "打开" }}
        </button>
      </section>
    </div>
    <p v-if="!data.canRestore" class="empty">
      按小时恢复回收站文件需要服务进程具有 root 权限。
    </p>
  </section>
  <section class="panel">
    <h2>对象存储</h2>
    <div class="actions">
      <button
        v-for="op in [
          'rotate-storage',
          'tier-list',
          'tier-config',
          'tier-set',
          'tier-restore',
        ]"
        :key="op"
        @click="emit('action', op)"
      >
        {{ ops[op] }}
      </button>
    </div>
  </section>
  <section class="panel">
    <h2>卷生命周期</h2>
    <button class="warn" @click="emit('action', 'destroy')">
      {{ ops.destroy }}
    </button>
  </section>
  <Modal v-if="trash" title="回收站" @close="trash = false">
    <p v-if="error" class="error">{{ error }}</p>
    <template v-else-if="stats">
      <Metrics
        :rows="[
          ['文件数', stats.TrashFileCount],
          ['占用空间', bytes(stats.TrashFileSize)],
        ]"
      />
      <button @click="emit('directory', '/.trash')">浏览小时目录</button>
    </template>
    <p v-else>正在读取…</p>
    <div class="bar"><button @click="trash = false">关闭</button></div>
  </Modal>
</template>
