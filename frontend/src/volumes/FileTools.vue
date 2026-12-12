<script setup>
import { computed, reactive, ref, watch } from "vue";
import { api, volumeURL } from "../api.js";
import { fileTools, fileQueries, fieldNames, fieldLimits, optionsFor } from "./fileTools.js";
const props = defineProps({ volume: String, directory: String });
const emit = defineEmits(["submitted", "close"]);
const op = ref("stat"),
  path = ref(props.directory),
  result = ref(""),
  error = ref(""),
  busy = ref(false);
const values = reactive({
  Offset: 0,
  Length: 64,
  Depth: 1,
  Entries: 20,
  Threads: 2,
  Attribute: "user.note",
  Target: "",
  UID: "",
  GID: "",
  Data: "",
  Encoding: "text",
  XattrFlag: 0,
  Strict: false,
  Recursive: false,
  AccessTime: "",
  ModifyTime: "",
});
const confirmRemoval = ref("");
const removing = computed(() => ["unlink", "rmdir"].includes(op.value));
watch([op, path], () => { confirmRemoval.value = ""; });
const fields = computed(() => fileTools[op.value].slice(1));
watch([op, path, values], () => {
  result.value = "";
  error.value = "";
});
async function submit() {
  if (busy.value || (removing.value && confirmRemoval.value !== path.value)) return;
  error.value = "";
  result.value = "";
  busy.value = true;
  try {
    const query = fileQueries.has(op.value);
    const response = await api.post(
      volumeURL(props.volume) + (query ? "/file-query" : "/jobs"),
      { Op: op.value, Path: path.value, Options: optionsFor(op.value, values) },
    );
    if (query) result.value = JSON.stringify(response, null, 2);
    else emit("submitted");
  } catch (e) {
    error.value = e.message;
  } finally {
    busy.value = false;
  }
}
</script>
<template>
  <form class="form" @submit.prevent="submit">
    <label>
      文件操作
      <select v-model="op" :disabled="busy">
        <option v-for="([label], id) in fileTools" :value="id" :key="id">
          {{ label }}
        </option>
      </select>
    </label>
    <label>
      卷内路径
      <input v-model="path" required :disabled="busy" />
    </label>
    <fieldset class="file-options" :disabled="busy" v-if="fields.length">
    <template v-for="key in fields" :key="key">
      <label v-if="key === 'Data'">
        内容格式
        <select v-model="values.Encoding">
          <option value="text">UTF-8 文本</option>
          <option value="base64">Base64 二进制</option>
        </select>
      </label>
      <label>
        {{ fieldNames[key] }}
        <input
          v-if="['Recursive', 'Strict'].includes(key)"
          type="checkbox"
          v-model="values[key]"
        />
        <select v-else-if="key === 'XattrFlag'" v-model="values[key]">
          <option :value="0">创建或替换</option>
          <option :value="1">仅创建</option>
          <option :value="2">仅替换</option>
        </select>
        <textarea
          v-else-if="key === 'Data'"
          v-model="values[key]"
          rows="3"
        ></textarea>
        <input
          v-else-if="['AccessTime', 'ModifyTime'].includes(key)"
          type="datetime-local"
          step="1"
          required
          v-model="values[key]"
        />
        <input
          v-else-if="fieldLimits(op, key)"
          type="number"
          :min="fieldLimits(op, key)[0]"
          :max="fieldLimits(op, key)[1]"
          step="1"
          required
          v-model="values[key]"
        />
        <input v-else required v-model="values[key]" />
      </label>
    </template>
    </fieldset>
    <label v-if="removing">输入完整路径确认删除
      <input v-model="confirmRemoval" :placeholder="path" required :disabled="busy" autocomplete="off" />
    </label>
    <p v-if="op === 'range-read'">每次读取 1 至 8192 字节。</p>
    <p v-if="op === 'range-read' || op === 'xattr-get'">
      二进制内容以 Base64 显示。
    </p>
    <p v-if="op === 'truncate'">缩短长度会删除超出长度的内容。</p>
    <p v-if="op.startsWith('sdk-cache')">操作当前 Console 主机的 SDK 缓存。</p>
    <p v-if="error" role="alert" class="error">{{ error }}</p>
    <button :class="removing ? 'danger' : 'primary'" :disabled="busy || (removing && confirmRemoval !== path)">
      {{ fileQueries.has(op) ? "查询" : "提交任务" }}
    </button>
    <button type="button" @click="emit('close')">关闭</button>
    <pre v-if="result" aria-live="polite">{{ result }}</pre>
  </form>
</template>

<style scoped>
.file-options { display: grid; gap: 12px; min-width: 0; margin: 0; padding: 0; border: 0; }
</style>
