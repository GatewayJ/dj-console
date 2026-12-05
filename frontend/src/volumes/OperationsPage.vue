<script setup>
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
</script>
<template>
  <h1>操作记录</h1>
  <section class="panel">
    <form class="actions" @submit.prevent="search">
      <label
        >文件系统名称
        <input v-model="input" type="search" placeholder="全部文件系统"
      /></label>
      <button>查询</button>
    </form>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <p v-else-if="pending">正在读取…</p>
    <DataTable
      v-else
      :headers="['文件系统', '操作', '执行账号', '提交时间', '状态', '结果']"
      :rows="data"
      empty="暂无操作记录"
      v-slot="{ row: j }"
    >
      <td>{{ j.Volume }}</td>
      <td>
        {{ ops[j.Action] || j.Action
        }}<small v-if="j.Path"> {{ j.Path }}</small>
      </td>
      <td>{{ j.Actor }}</td>
      <td>{{ stamp(j.Created) }}</td>
      <td>
        <span class="status" :class="j.State">{{
          states[j.State] || j.State
        }}</span>
      </td>
      <td>
        <details v-if="j.Detail">
          <summary>查看</summary>
          <pre>{{ j.Detail }}</pre>
        </details>
      </td>
    </DataTable>
    <div v-if="cursors.length || data?.length === 100" class="actions">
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
