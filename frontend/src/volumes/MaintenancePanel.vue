<script setup>
import Skeleton from "../components/Skeleton.vue";
import { ref, computed } from "vue";
import { api, volumeURL } from "../api.js";
import { bytes } from "../format.js";
import { useResource } from "../useResource.js";
import { ops } from "./labels.js";
import FeatureState from "./FeatureState.vue";
import LastRun from "./LastRun.vue";
import Modal from "../components/Modal.vue";
import Metrics from "../components/Metrics.vue";
const props = defineProps({ data: Object, volume: String });
const emit = defineEmits(["action", "directory"]);
const trash = ref(false);
const { data: stats, error, refresh } = useResource(
  () => trash.value && props.volume,
  (volume, signal) =>
    volume
      ? api.get(volumeURL(volume) + "/trash-status", signal)
      : null,
);
const items = computed(() => [
  ["fsck", "检查元数据引用的对象是否完整。"],
  ["gc", "扫描对象存储中的孤立对象。"],
  ["trash", "查看回收站统计及小时目录。"],
  ...(props.data.content.canRestore
    ? [["restore", "按小时将回收站文件放回原目录。"]]
    : []),
  ...(props.data.content.canFormat
    ? [["format", "初始化预配置存储，保留已初始化的卷。"]]
    : []),
  ["enable-acl", "永久启用此卷的 POSIX ACL 支持。"],
  ["compact", "合并分片以减少碎片。"],
  ["repair", "递归修复指定目录的元数据。"],
  ["gc-delete", "清理符合 JuiceFS 条件的孤立对象。"],
]);
const latest = (...ops) => props.data.rows.find((j) => ops.includes(j.Action));
const busy = computed(() => props.data.rows.some((j) => j.State === "running"));
const storageTasks = [
  "rotate-storage",
  "tier-list",
  "tier-config",
  "tier-set",
  "tier-restore",
];
</script>
<template>
  <section class="panel">
    <h2>维护操作</h2>
    <div class="tools">
      <section class="tool" v-for="[op, description] in items" :key="op">
        <h3>{{ op === "enable-acl" ? "POSIX ACL" : ops[op] || "回收站" }}</h3>
        <p>{{ description }}</p>
        <template v-if="op === 'trash'">
          <FeatureState
            :enabled="data.features ? data.features.TrashDays > 0 : null"
            :detail="
              data.features?.TrashDays
                ? '保留 ' + data.features.TrashDays + ' 天'
                : ''
            "
          />
          <div class="actions">
            <button @click="trash = true">查看回收站</button>
            <button
              v-if="data.features"
              :disabled="busy"
              @click="
                emit(
                  'action',
                  data.features.TrashDays ? 'disable-trash' : 'enable-trash',
                )
              "
            >
              {{ data.features.TrashDays ? "关闭回收站" : "启用回收站" }}
            </button>
          </div>
        </template>
        <template v-else-if="op === 'enable-acl'">
          <FeatureState :enabled="data.features?.EnableACL ?? null" />
          <div v-if="data.features && !data.features.EnableACL" class="actions">
            <button :disabled="busy" @click="emit('action', op)">
              启用 POSIX ACL
            </button>
          </div>
          <LastRun :job="latest(op)" />
        </template>
        <template v-else>
          <button :disabled="busy" @click="emit('action', op)">
            {{ ops[op] }}
          </button>
          <LastRun :job="latest(op)" />
        </template>
      </section>
    </div>
    <p v-if="!data.content.canRestore" class="empty">
      按小时恢复回收站文件需要服务进程具有 root 权限。
    </p>
  </section>
  <section class="panel">
    <h2>对象存储</h2>
    <div class="tools">
      <section v-for="op in storageTasks" :key="op" class="tool">
        <button :disabled="busy" @click="emit('action', op)">
          {{ ops[op] }}
        </button>
        <LastRun :job="latest(op)" />
      </section>
    </div>
  </section>
  <section class="panel">
    <h2>卷生命周期</h2>
    <p v-if="data.content.pendingDestroyUUID">待完成的销毁操作，原卷 UUID 为 <code>{{ data.content.pendingDestroyUUID }}</code>。</p>
    <button :disabled="busy" class="warn" @click="emit('action', 'destroy')">
      {{ ops.destroy }}
    </button>
    <LastRun :job="latest('destroy')" />
  </section>
  <Modal v-if="trash" title="回收站" @close="trash = false">
    <template v-if="error">
      <p class="error" role="alert">{{ error }}</p>
      <button @click="refresh">重新读取统计</button>
    </template>
    <template v-else-if="stats">
      <FeatureState :enabled="stats.TrashDays > 0" :detail="stats.TrashDays ? '保留 ' + stats.TrashDays + ' 天' : ''" />
      <Metrics
        :rows="[
          ['文件数', stats.TrashFileCount],
          ['占用空间', bytes(stats.TrashFileSize)],
        ]"
      />
    </template>
    <Skeleton v-else />
    <div class="bar">
      <button v-if="error || stats" @click="emit('directory', '/.trash')">浏览小时目录</button>
      <button @click="trash = false">关闭</button>
    </div>
  </Modal>
</template>
