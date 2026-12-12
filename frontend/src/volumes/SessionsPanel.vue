<script setup>
import { computed, ref, watch } from "vue";
import { api, volumeURL } from "../api.js";
import { useMonitoring } from "../monitor/useMonitoring.js";
import { number, lastActivity, readChannel, stsStatus } from "../monitor/metrics.js";
import { stamp } from "../format.js";
import { useResource } from "../useResource.js";
import { ops } from "./labels.js";
import DataTable from "../components/DataTable.vue";
import CopyButton from "../components/CopyButton.vue";
import TruncatedText from "../components/TruncatedText.vue";
import Skeleton from "../components/Skeleton.vue";
import Modal from "../components/Modal.vue";
const props = defineProps({ data: Object, volume: String });
const emit = defineEmits(["action", "refresh"]);
const query = ref("");
const page = ref(0), pageSize = 50;
watch(query, () => { page.value = 0; });
const clients = computed(() => (props.data.Sessions || [])
  .filter(s => [s.HostName,s.MountPoint,s.Sid].some(value => String(value).toLowerCase().includes(query.value.toLowerCase().trim()))));
watch(() => clients.value.length, count => {
  page.value = Math.min(page.value, Math.max(0, Math.ceil(count / pageSize) - 1));
});
const pageClients = computed(() => clients.value.slice(page.value * pageSize, (page.value + 1) * pageSize));
const {data: monitor, error: monitorError} = useMonitoring(() => new URLSearchParams({
  view: "sessions", volume: props.volume, sids: pageClients.value.map(s => s.Sid).join(","),
}).toString());
const byID = computed(() => new Map((monitor.value?.Sessions ?? []).map(s => [s.Metadata.SID,s])));
const visible = computed(() => pageClients.value.map(s => ({...s, rpc:byID.value.get(s.Sid)})));
const current = computed(() => byID.value.get(sid.value));
const unknown = computed(() => monitor.value?.Unlinked ?? 0);
const sessionKind = (s) => {
  if (s.rpc) return s.rpc.State === "recovering" ? "RPC · 恢复中" : "RPC · 在线";
  if (!monitor.value || unknown.value || ["offline", "unavailable"].includes(monitor.value.Status)) return "未识别";
  return "原生会话";
};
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
  'djfs info "$MOUNTPOINT"',
  'djfs bench "$MOUNTPOINT"',
  'djfs compact "$MOUNTPOINT"',
  'djfs umount --flush "$MOUNTPOINT"',
  'djfs stats --count 3 "$MOUNTPOINT"',
  'djfs profile "$MOUNTPOINT"',
  'djfs debug "$MOUNTPOINT"',
  'djfs warmup --check "$MOUNTPOINT"',
  'djfs warmup "$MOUNTPOINT"',
  'djfs warmup --evict "$MOUNTPOINT"',
];
const { data: detail, error } = useResource(
  () => sid.value,
  async (id, signal) => {
    if (id === null) return null;
    const url = volumeURL(props.volume);
    const [s, c] = await Promise.all([
      api.get(url + "/session?sid=" + encodeURIComponent(id), signal),
      api.get(url + "/connection", signal),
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
  const target = op === "server-umount" ? detail.value.s : undefined;
  sid.value = null;
  emit("action", op, { SID: Number(id) }, target);
}
</script>
<template>
  <section class="panel sessions-panel">
    <div class="bar">
      <h2>活跃挂载客户端</h2>
      <div class="actions">
        <input type="search" v-model="query" aria-label="筛选挂载客户端" placeholder="主机、路径或 SID" />
        <button @click="emit('refresh')">更新列表</button>
      </div>
    </div>
    <p class="error" v-if="monitorError" role="alert">{{ monitorError }}</p>
    <p v-if="unknown" class="note muted">有 {{unknown}} 个 RPC 会话尚未关联到 JuiceFS SID。</p>
    <DataTable class="metric-table" row-key="Sid" copy-label="批量复制 SID"
      :headers="['主机 / SID', '挂载路径 / 版本', '挂载时间', '连接状态 / 读取通道', 'STS', '会话']"
      :rows="visible"
      :empty="query ? '没有匹配的客户端' : '当前没有客户端挂载此卷'"
      v-slot="{ row: s, labels }"
    >
      <td :data-label="labels[0]"><div><TruncatedText :text="s.HostName" /><small>SID {{ s.Sid }}</small><CopyButton compact label="复制 SID" :text="String(s.Sid)" /></div></td>
      <td :data-label="labels[1]"><div><TruncatedText :text="s.MountPoint" /><small>{{ s.Version }}</small></div></td>
      <td :data-label="labels[2]">{{ stamp(s.MountTime) }}</td>
      <td :data-label="labels[3]"><div>{{ sessionKind(s) }}<br><small>{{ readChannel(s.rpc) }}</small></div></td>
      <td :data-label="labels[4]">{{ stsStatus(s.rpc?.STS, monitor?.SampledAt) }}</td>
      <td :data-label="labels[5]"><button @click="sid = s.Sid">详情与诊断</button></td>
    </DataTable>
    <div class="pagination" v-if="clients.length > pageSize">
      <span>共 {{ clients.length }} 条 · 第 {{ page + 1 }} / {{ Math.ceil(clients.length / pageSize) }} 页</span>
      <button @click="page--" :disabled="!page">上一页</button>
      <button @click="page++" :disabled="(page+1)*pageSize >= clients.length">下一页</button>
    </div>
  </section>
  <Modal drawer v-if="sid !== null" title="挂载客户端详情" @close="sid = null">
    <p v-if="error" class="error">{{ error }}</p>
    <template v-else-if="detail">
      <DataTable
        :headers="['主机', '挂载点', '进程']"
        :rows="[[detail.s.HostName, detail.s.MountPoint, detail.s.ProcessID]]"
      />
      <h3 class="session-resources">会话资源</h3>
      <dl class="facts">
        <div><dt>JuiceFS SID</dt><dd>{{ sid }} <CopyButton label="复制 SID" :text="String(sid)" /></dd></div>
        <div><dt>flock 锁</dt><dd>{{ detail.s.Flocks?.length || 0 }}</dd></div>
        <div><dt>fcntl 锁记录</dt><dd>{{ (detail.s.Plocks || []).reduce((n,lock)=>n+(lock.Records?.length || 0),0) }}</dd></div>
        <div><dt>会话到期时间</dt><dd>{{ stamp(detail.s.Expire) }}</dd></div>
        <template v-if="current">
          <div><dt>卷访问模式</dt><dd>{{ current.Access === 'read-only' ? '只读' : '读写' }}</dd></div>
          <div><dt>打开文件数</dt><dd>{{ number(current.Metadata.OpenFiles) }}</dd></div>
          <div><dt>读取通道</dt><dd>{{ readChannel(current) }}</dd></div>
          <div><dt>连接池</dt><dd>{{ current.Metadata.PoolID ? '#' + current.Metadata.PoolID : '—' }}</dd></div>
          <div><dt>最近会话轮询</dt><dd>{{ stamp(current.LastPoll) }}</dd></div>
          <div><dt>最近活动</dt><dd>{{ stamp(lastActivity(current)) }}</dd></div>
          <div><dt>最近恢复</dt><dd>{{ stamp(current.RecoveredAt) }}</dd></div>
          <div><dt>RPC 请求 / 错误</dt><dd>{{ number(current.Metadata.Calls) }} / {{ number(current.Metadata.Failures) }}</dd></div>
          <div><dt>服务端平均延迟（ms）</dt><dd>{{ current.Metadata.Calls ? number(current.Metadata.MeanMS, 3) : '—' }}</dd></div>
          <div><dt>客户端上报 RPC 重试</dt><dd>{{ number(current.RPCRetries) }}</dd></div>
          <div><dt>STS 成功 / 失败</dt><dd>{{ current.STS.Issued }} / {{ current.STS.Failed }}</dd></div>
          <div><dt>最近签发</dt><dd>{{ stamp(current.STS.LastIssued) }}</dd></div>
          <div><dt>最早到期</dt><dd>{{ stamp(current.STS.Expires) }}</dd></div>
        </template>
      </dl>
      <details v-if="current">
        <summary>挂载参数与重试</summary>
        <dl class="facts">
          <div><dt>心跳间隔（秒）</dt><dd>{{ number(current.Metadata.HeartbeatSeconds, 2) }}</dd></div>
          <div><dt>打开缓存（秒）</dt><dd>{{ number(current.Metadata.OpenCacheSeconds, 2) }}</dd></div>
          <div><dt>客户端重试设置</dt><dd>{{ number(current.Metadata.Retries) }}</dd></div>
          <div><dt>数据库事务重试</dt><dd>{{ number(current.Metadata.TxRetries) }}</dd></div>
          <div><dt>访问时间更新方式</dt><dd>{{ current.Metadata.AtimeMode || '默认' }}</dd></div>
          <div><dt>后台任务</dt><dd>{{ current.Metadata.NoBGJob ? '停用' : '启用' }}</dd></div>
        </dl>
      </details>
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
    <Skeleton v-else />
    <div class="bar"><button @click="sid = null">关闭</button></div>
  </Modal>
</template>

<style scoped>
.sessions-panel .bar h2 { margin:0; }
.sessions-panel .bar .actions { flex-wrap:nowrap; min-width:0; }
.sessions-panel .bar button { flex: none; white-space: nowrap; }
.sessions-panel input[type="search"] { width: min(232px,100%); min-width: 0; }
.sessions-panel td:nth-child(4), .sessions-panel td:nth-child(5), .sessions-panel td:nth-child(6), .sessions-panel td button, .sessions-panel small { white-space:nowrap; }
.sessions-panel td:nth-child(2), .sessions-panel td:nth-child(3) { max-width: 16rem; }
@media(max-width:720px) {
  .sessions-panel .actions {width:100%;}
  .sessions-panel input { min-width:0; flex:1; }
  .sessions-panel td:nth-child(2), .sessions-panel td:nth-child(3) { max-width:none; }
}
</style>
