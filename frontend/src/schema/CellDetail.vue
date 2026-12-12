<script setup>
import Skeleton from "../components/Skeleton.vue";
import { computed, ref } from "vue";
import { api } from "../api.js";
import { useResource } from "../useResource.js";

const props = defineProps({ endpoint: String, field: String, record: Object });
const emit = defineEmits(["back"]);
const positions = ref([0]);
const start = computed(() => positions.value.at(-1));
let revision = "";
const raw = ref(false);
const { data, error, errorStatus, pending, refresh } = useResource(
  () => start.value,
  async (offset, signal) => {
    const page = await api.post(props.endpoint, {
      Column: props.field, Key: props.record, Offset: offset, Version: revision,
    }, signal);
    if (!signal.aborted) revision = page.Version;
    return page;
  },
);
function readNewVersion() {
  revision = "";
  raw.value = false;
  positions.value = [0];
  refresh();
}
const display = computed(() => {
  const p = data.value;
  if (!p) return "";
  if (p.Format === "null") return "NULL";
  if (p.Format !== "hex") return (!raw.value && p.Pretty) || p.Value || "（空字符串）";
  return (p.Value.match(/.{1,32}/g) || []).map((line, i) =>
    (start.value + 16 * i).toString(16).padStart(8, "0") + "  " + line.match(/../g).join(" "),
  ).join("\n");
});
</script>
<template>
  <div class="cell-toolbar">
    <button type="button" @click="emit('back')">返回表格</button>
    <button v-if="data?.Pretty" type="button" @click="raw = !raw">{{ raw ? '格式化 JSON' : '查看原文' }}</button>
  </div>
  <p class="cell-identity"><span v-for="(v,k) in record" :key="k"><strong>{{ k }}</strong> = {{ v }}</span></p>
  <p v-if="error" class="error" role="alert">
    {{ error }}
    <button v-if="errorStatus === 409" @click="readNewVersion">从头读取新版</button>
    <button v-else-if="errorStatus === 404" @click="emit('back', true)">返回并刷新表格</button>
    <button v-else @click="refresh">重新读取</button>
  </p>
  <Skeleton v-else-if="pending" />
  <template v-else-if="data">
    <p class="muted">{{ field }} · {{ data.Format === "hex" ? "十六进制" : data.Pretty && !raw ? "JSON" : "原文" }}<template v-if="data.Total >= 0"> · {{ data.Total.toLocaleString() }} {{ data.Unit }}</template></p>
    <pre tabindex="0" aria-label="字段内容" class="cell-content">{{ display }}</pre>
    <div v-if="start || data.Next < data.Total" class="actions">
      <button :disabled="!start" @click="positions.pop()">上一段</button>
      <span>第 {{ start + 1 }}–{{ data.Next }} {{ data.Unit }}</span>
      <button :disabled="data.Next >= data.Total" @click="positions.push(data.Next)">下一段</button>
    </div>
  </template>
</template>
