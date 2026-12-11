<script setup>
import { computed, ref, watch } from "vue";
import { copyText } from "./feedback.js";
import Icon from "./Icon.vue";

const props = defineProps({
  headers: Array,
  rows: Array,
  empty: { type: String, default: "暂无记录" },
  rowKey: String,
  copyLabel: String,
  sortKeys: Array,
  order: String,
  ascending: Boolean,
});
defineEmits(["sort"]);

const selected = ref([]);
const ids = computed(() => props.copyLabel ? (props.rows ?? []).map(row => row[props.rowKey]) : []);
watch(ids, values => {
  const valid = new Set(values);
  selected.value = selected.value.filter(id => valid.has(id));
});
const all = computed(() => ids.value.length > 0 && selected.value.length === ids.value.length);
function copySelected() {
  const checked = new Set(selected.value);
  copyText(ids.value.filter(id => checked.has(id)).join("\n"), "已复制 " + selected.value.length + " 项");
}
function sortState(index) {
  const key = props.sortKeys?.[index];
  if (!key) return;
  return props.order !== key ? "none" : props.ascending ? "ascending" : "descending";
}
</script>
<template>
  <div v-if="rows?.length" class="table-scroll data-table" :class="{ 'many-columns': headers.length >= 5 }">
    <div v-if="copyLabel && selected.length" class="batch actions" role="group" aria-label="批量操作">
      <span>已选 <b class="mono">{{ selected.length }}</b> 项</span>
      <button class="with-icon" @click="copySelected"><Icon name="copy" />{{ copyLabel }}</button>
      <button @click="selected = []">取消选择</button>
    </div>
    <table>
      <thead>
        <tr>
          <th v-if="copyLabel" class="choose" scope="col">
            <label>
              <input type="checkbox" aria-label="全选本页" :checked="all" :indeterminate="!!selected.length && !all"
                @change="selected = $event.target.checked ? [...ids] : []" />
              <span class="select-caption">全选本页</span>
            </label>
          </th>
          <th v-for="(header, i) in headers" :key="header" scope="col" :aria-sort="sortState(i)">
            <button v-if="sortKeys?.[i]" class="order" @click="$emit('sort', sortKeys[i])" :aria-label="'按' + header + '排序'">
              {{ header }}
              <span aria-hidden="true">{{ order === sortKeys[i] ? (ascending ? "↑" : "↓") : "↕" }}</span>
            </button>
            <template v-else>{{ header }}</template>
          </th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="(row, index) in rows" :key="rowKey ? row[rowKey] : index">
          <td v-if="copyLabel" class="choose" data-label="选择">
            <input v-model="selected" type="checkbox" :value="row[rowKey]" :aria-label="'选择 ' + row[rowKey]" />
          </td>
          <slot :row="row" :labels="headers">
            <td v-for="(cell, i) in row" :key="i">{{ cell }}</td>
          </slot>
        </tr>
      </tbody>
    </table>
  </div>
  <div v-else class="empty"><Icon name="inbox" :size="24" /><p>{{ empty }}</p></div>
</template>
<style scoped>
.select-caption { display: none; }
.choose { width: 36px; vertical-align: middle; }
.choose input { display: block; }
.batch { background: var(--tint); padding: 8px 12px; border-radius: var(--radius); margin-bottom: 8px; }
.batch span { margin-right: auto; }
.batch button { font-size: 13px; min-height: 32px; }
.order { padding: 0; border: 0; background: none; min-height: 24px; font: inherit; color: inherit; }
[aria-sort]:not([aria-sort=none]) button { color: var(--accent); }
tr:has(> .choose input:checked) { background: var(--tint); }
@media(max-width:720px) {
  .metric-table thead:has(.choose) { display: block; }
  .metric-table thead tr { border: 0; padding: 0; }
  .metric-table th:not(.choose) { display: none; }
  .metric-table .select-caption { display: inline; }
  .metric-table th.choose { display: block; width: 100%; border: 0; }
  .metric-table td.choose { width: 100%; }
}
@media(max-width:600px) {
  .audit-panel thead:has(.choose) { display: block; }
  .audit-panel th:not(.choose) { display: none; }
  .audit-panel .select-caption { display: inline; }
  .audit-panel th.choose, .audit-panel thead tr { display: block; width: 100%; }
  .audit-panel td.choose { grid-area: choose; width: 100%; }
}
</style>
