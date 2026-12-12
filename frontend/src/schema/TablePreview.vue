<script setup>
import Skeleton from "../components/Skeleton.vue";
import { computed, ref, nextTick } from "vue";
import Modal from "../components/Modal.vue";
import { api } from "../api.js";
import { useResource } from "../useResource.js";
import CellDetail from "./CellDetail.vue";

const props = defineProps({ table: String, volumes: Array, volume: String });
const emit = defineEmits(["close", "volume"]);
const catalog = computed(() => props.table === "console-catalog");
const offset = ref(0);
const selected = ref(null);
let opener;
const path = computed(() => "/api/schema/" + encodeURIComponent(props.table));
const volumeParam = computed(() => catalog.value ? "" : props.volume);
const detailURL = computed(() => path.value + "/cell?" + new URLSearchParams({ volume: volumeParam.value }));
const { data, error, pending, refresh } = useResource(
  () => [path.value, volumeParam.value, offset.value],
  ([table, volume, offset], signal) => catalog.value || volume
    ? api.get(table + "/rows?" + new URLSearchParams({ volume, offset }), signal)
    : null,
);
const title = computed(() => {
  if (!data.value) return "数据预览";
  const { Database, Schema, Table } = data.value;
  const name = [Database, Schema, Table, selected.value?.field].filter(Boolean).join(".");
  return name + (selected.value ? " · 字段详情" : " · 数据预览");
});
const closeButton = ref(null);
const columns = computed(() => (data.value?.Columns || []).map((name, i) => {
  const numeric = ["integer", "bigint", "smallint"].includes(data.value.Types[i]);
  const width = numeric
    ? Math.max(6, name.length + 3, ...data.value.Rows.map(row => (row[i]?.length || 0) + 3))
    : name === "key" ? 25 : 32;
  return { name, numeric, width };
}));
function choose(event) {
  offset.value = 0;
  emit("volume", event.target.value);
}
async function openCell(row, field, event) {
  opener = event.currentTarget;
  selected.value = {
    field,
    record: Object.fromEntries(data.value.PrimaryKey.map(key => [key, row[data.value.Columns.indexOf(key)]])),
  };
  await nextTick();
  opener?.closest("dialog")?.querySelector(".cell-toolbar button")?.focus();
}
async function returnToGrid(reload = false) {
  selected.value = null;
  if (reload) refresh();
  await nextTick();
  if (reload) closeButton.value?.focus();
  else opener?.focus();
}
async function close() {
  if (!selected.value) return emit("close");
  await returnToGrid();
}
</script>
<template>
  <Modal class="report-dialog table-preview" :title="title" @close="close">
    <CellDetail v-if="selected" :endpoint="detailURL" v-bind="selected" @back="returnToGrid" />
    <div v-show="!selected">
      <div class="preview-toolbar">
        <label v-if="!catalog">文件系统
          <select :value="volume" @change="choose"><option v-for="v in volumes" :key="v.Name" :value="v.Name">{{ v.Name }}</option></select>
        </label>
        <button @click="refresh" :disabled="pending">刷新数据</button>
        <button ref="closeButton" autofocus @click="emit('close')">关闭</button>
      </div>
      <p v-if="!catalog && !volume">当前没有可预览的 PostgreSQL 文件系统。</p>
      <p v-else-if="error" class="error" role="alert">{{ error }}</p>
      <Skeleton v-else-if="pending" />
      <template v-else-if="data">
        <p class="muted">数据库 {{ data.Database }} · 表 <code>{{ data.Schema }}.{{ data.Table }}</code></p>
        <div v-if="data.Rows.length" class="table-scroll preview-grid" tabindex="0" aria-label="表格数据">
          <table :style="{ minWidth: columns.reduce((sum,c) => sum + c.width, 0) + 'ch' }">
            <colgroup><col v-for="c in columns" :key="c.name" :style="{ width: c.width + 'ch' }"></colgroup>
            <thead><tr><th v-for="c in columns" :key="c.name" :class="{numeric:c.numeric}" scope="col">{{ c.name }}</th></tr></thead>
            <tbody><tr v-for="(row, idx) in data.Rows" :key="idx">
              <td v-for="(c, i) in columns" :key="c.name" :class="{numeric:c.numeric}">
                <span v-if="row[i] === null" class="muted">NULL</span>
                <button v-else class="cell-value" :aria-label="'查看 ' + c.name + ' 字段详情'" @click="openCell(row, c.name, $event)">{{ row[i] === '' ? '（空字符串）' : row[i] }}</button>
              </td>
            </tr></tbody>
          </table>
        </div>
        <p v-else>{{ offset ? '本页暂无记录。' : '该表暂无记录。' }}</p>
        <p class="muted">按主键排序，每页最多 20 行。点击单元格可查看字段详情。</p>
      </template>
      <div class="actions">
        <button :disabled="!offset || pending" @click="offset -= 20">上一页</button>
        <span v-if="data?.Rows.length">第 {{ offset + 1 }}–{{ offset + data.Rows.length }} 行</span>
        <button :disabled="!data?.More || pending" @click="offset += 20">下一页</button>
      </div>
    </div>
  </Modal>
</template>
