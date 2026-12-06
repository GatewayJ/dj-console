<script setup>
import ReportButton from "./ReportButton.vue";
import { ref } from "vue";
import { api } from "../api.js";
import { useResource } from "../useResource.js";
import { stamp } from "../format.js";
import DataTable from "../components/DataTable.vue";
import { ops, states } from "./labels.js";
const input = ref(""),
  volume = ref(""),
  cursors = ref([]);
const { data, error, pending, refresh } = useResource(
  () => [volume.value, cursors.value.at(-1) || ""],
  ([volume, before], signal) =>
    api(
      "/api/jobs?" + new URLSearchParams({ volume, before }),
      undefined,
      signal,
    ),
  (rows) => rows.some((j) => j.State === "running"),
);
function search() {
  volume.value = input.value.trim();
  cursors.value = [];
  refresh();
}
function reset() {
  input.value = "";
  search();
}
</script>
<template>
  <h1>操作记录</h1>
  <p class="muted">显示本次服务启动后的操作。</p>
  <section class="panel audit-panel">
    <form class="filter-bar" role="search" aria-label="筛选操作记录" @submit.prevent="search">
      <label
        >文件系统名称
        <input v-model="input" type="search" placeholder="全部文件系统"
      /></label>
      <button class="primary" type="submit">查询</button>
      <button v-if="volume" type="button" @click="reset">重置</button>
    </form>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <p v-else-if="pending">正在读取…</p>
    <DataTable
      v-else
      :headers="['文件系统', '操作', '执行账号', '提交时间', '状态', '结果']"
      :rows="data"
      :empty="volume ? '该文件系统暂无操作记录' : '暂无操作记录'"
      v-slot="{ row: j }"
    >
      <td class="audit-volume"><span class="mobile-label">文件系统 · </span>{{ j.Volume }}</td>
      <td class="audit-action">
        {{ ops[j.Action] || j.Action }}
        <small v-if="j.Path" class="record-path">{{ j.Path }}</small>
      </td>
      <td class="audit-actor"><span class="mobile-label">执行账号 · </span>{{ j.Actor }}</td>
      <td class="timestamp">{{ stamp(j.Created) }}</td>
      <td class="audit-state">
        <span class="status" :class="j.State">{{
          states[j.State] || j.State
        }}</span>
      </td>
      <td class="audit-result">
        <ReportButton :job="j" />
      </td>
    </DataTable>
    <div v-if="cursors.length || data?.length === 100" class="pagination">
      <span>第 {{ cursors.length + 1 }} 页</span>
      <button :disabled="!cursors.length || pending" @click="cursors.pop()">
        上一页
      </button>
      <button
        :disabled="data?.length !== 100 || pending"
        @click="cursors.push(data.at(-1).ID)"
      >
        下一页
      </button>
    </div>
  </section>
</template>
