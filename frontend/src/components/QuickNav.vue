<script setup>
import { ref, computed, watch, nextTick } from "vue";
import { api } from "../api.js";
import { tabs } from "../volumes/labels.js";
import { useResource } from "../useResource.js";
import Modal from "./Modal.vue";
import Icon from "./Icon.vue";
const props = defineProps({ pages: Object, volume: String });
const emit = defineEmits(["close", "select"]);
const query = ref(""), selected = ref(0);
const { data: volumes, error } = useResource(() => "/api/volumes", (url, signal) => api.get(url, signal));
const items = computed(() => {
  const term = query.value.trim().toLowerCase();
  return [
    ...Object.entries(props.pages).map(([page, label]) => ({ page, label, group: "控制台" })),
    ...Object.entries(props.volume ? tabs : {}).map(([tab, label]) => ({
      volume: props.volume, tab, label, group: props.volume,
    })),
    ...(volumes.value ?? []).map(v => ({ volume: v.Name, label: v.Name, group: v.Tenant || "文件系统" })),
  ].filter(i => [i.group, i.label, i.page, i.tab].some(s => s?.toLowerCase().includes(term)));
});
watch(query, () => {
  selected.value = 0;
  document.getElementById("destinations").scrollTop = 0;
});
function keydown(event) {
  if (event.isComposing) return;
  if (event.key === "Enter") activate(items.value[selected.value]);
  else if (event.key === "ArrowDown") move(1);
  else if (event.key === "ArrowUp") move(-1);
  else return;
  event.preventDefault();
}
function move(delta) {
  if (!items.value.length) return;
  selected.value = (selected.value + delta + items.value.length) % items.value.length;
  nextTick(() => document.getElementById("choice-" + selected.value)?.scrollIntoView({ block: "nearest" }));
}
function activate(item) {
  if (!item) return;
  emit("close");
  if (item.page) location.hash = item.page;
  else emit("select", item.volume, item.tab || "status");
}
</script>
<template>
  <Modal title="快速导航" class="palette" @close="emit('close')">
    <div class="command-input">
      <Icon name="search" :size="20" />
      <input v-model="query" placeholder="搜索页面、卷名或租户" aria-label="快速导航" role="combobox"
        aria-expanded="true" aria-controls="destinations" autocomplete="off" autofocus
        :aria-activedescendant="items.length ? 'choice-' + selected : undefined"
        @keydown="keydown" />
      <button aria-label="关闭快速导航" class="icon-button" @click="emit('close')"><kbd>Esc</kbd></button>
    </div>
    <div role="listbox" id="destinations" aria-label="导航结果">
      <div v-for="(item, i) in items" :key="i" :id="'choice-' + i" role="option"
        :aria-selected="selected === i" @click="activate(item)" @mousemove="selected = i">
        <span>{{ item.label }}</span><small>{{ item.group }}</small>
      </div>
      <p class="empty" v-if="!items.length">没有匹配的页面或卷，请尝试其他关键词。</p>
    </div>
    <p v-if="error" class="error">卷列表加载失败，仍可切换页面。</p>
    <small>↑ ↓ 选择　Enter 打开　/ 聚焦当前页面的搜索框</small>
  </Modal>
</template>
