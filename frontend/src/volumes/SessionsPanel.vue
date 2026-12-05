<script setup>
import { ref } from "vue";
import { api, volumeURL } from "../api.js";
import { stamp } from "../format.js";
import { useResource } from "../useResource.js";
import { ops } from "./labels.js";
import DataTable from "../components/DataTable.vue";
import Modal from "../components/Modal.vue";
const props = defineProps({ data: Object, volume: String });
const emit = defineEmits(["action"]);
const sid = ref(null);
const tools = [
  "mount-info",
  "bench",
  "path-compact",
  "server-umount",
  "stats",
  "profile",
  "debug",
  "cache-check",
  "cache-warm",
  "cache-evict",
];
const commands = [
  'juicefs info "$MOUNTPOINT"',
  'juicefs bench "$MOUNTPOINT"',
  'juicefs compact "$MOUNTPOINT"',
  'juicefs umount --flush "$MOUNTPOINT"',
  'juicefs stats --count 3 "$MOUNTPOINT"',
  'juicefs profile "$MOUNTPOINT"',
  'juicefs debug "$MOUNTPOINT"',
  'juicefs warmup --check "$MOUNTPOINT"',
  'juicefs warmup "$MOUNTPOINT"',
  'juicefs warmup --evict "$MOUNTPOINT"',
];
const { data: detail, error } = useResource(
  () => sid.value,
  async (id, signal) => {
    if (id === null) return null;
    const url = volumeURL(props.volume);
    const [s, c] = await Promise.all([
      api(url + "/session?sid=" + encodeURIComponent(id), undefined, signal),
      api(url + "/connection", undefined, signal),
    ]);
    return {
      s,
      local: c.host === s.HostName && c.localMount === s.MountPoint,
      native: /^(\/|[a-zA-Z]:[\\/]|\\\\)/.test(s.MountPoint),
    };
  },
);
function open(op) {
  const id = sid.value;
  sid.value = null;
  emit("action", op, { SID: Number(id) });
}
</script>
<template>
  <section class="panel">
    <h2>活跃挂载客户端</h2>
    <DataTable
      :headers="['主机', '挂载路径', '版本', '挂载时间', '会话']"
      :rows="data.Sessions || []"
      empty="当前没有客户端挂载此卷"
      v-slot="{ row: s }"
    >
      <td>{{ s.HostName }}</td>
      <td>{{ s.MountPoint }}</td>
      <td>{{ s.Version }}</td>
      <td>{{ stamp(s.MountTime) }}</td>
      <td><button @click="sid = s.Sid">详情与诊断</button></td>
    </DataTable>
  </section>
  <Modal v-if="sid !== null" title="挂载客户端详情" @close="sid = null">
    <p v-if="error" class="error">{{ error }}</p>
    <template v-else-if="detail">
      <DataTable
        :headers="['主机', '挂载点', '进程']"
        :rows="[[detail.s.HostName, detail.s.MountPoint, detail.s.ProcessID]]"
      />
      <p v-if="!detail.native">
        这是服务会话。挂载诊断适用于原生文件系统挂载点。
      </p>
      <div v-else-if="detail.local" class="actions">
        <button v-for="op in tools" :key="op" @click="open(op)">
          {{ ops[op] }}
        </button>
      </div>
      <template v-else>
        <p>
          在此客户端的终端将 MOUNTPOINT 设置为上方挂载路径，再执行所需命令。
        </p>
        <pre>{{ commands.join("\n") }}</pre>
      </template>
      <details>
        <summary>会话与文件锁</summary>
        <pre>{{ JSON.stringify(detail.s, null, 2) }}</pre>
      </details>
    </template>
    <p v-else>正在读取…</p>
    <div class="bar"><button @click="sid = null">关闭</button></div>
  </Modal>
</template>
