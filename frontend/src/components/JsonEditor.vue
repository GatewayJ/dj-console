<script setup>
import { computed, nextTick, ref } from "vue";
import { formatJSON } from "../jsonEditor.js";
import { notify } from "./feedback.js";

const props = defineProps({ busy: Boolean, problem: String });
const text = defineModel({ type: String, required: true });
const emit = defineEmits(["save"]);
const editor = ref(null), gutter = ref(null);
const lineCount = computed(() => text.value.split("\n").length);
const numbers = computed(() => Array.from({ length: lineCount.value }, (_, i) => i + 1).join("\n"));
function format() {
  if (props.busy || props.problem) return;
  try {
    text.value = formatJSON(text.value);
    nextTick(() => editor.value.focus());
    notify("已整理 JSON 缩进");
  } catch {
    notify("无法格式化，请检查 JSON 内容。", true);
  }
}
function keydown(event) {
  if (event.isComposing || !(event.ctrlKey || event.metaKey)) return;
  if (event.key.toLowerCase() === "s") {
    event.preventDefault();
    emit("save");
  }
}
</script>
<template>
  <div class="editor-bar">
    <label for="config-json">JSON 内容</label>
    <span class="mono muted">{{ lineCount }} 行</span>
    <button type="button" :disabled="busy || !!problem" @click="format">格式化 JSON</button>
  </div>
  <div class="editor" :class="{ invalid: problem }">
    <div class="gutter" aria-hidden="true" ref="gutter">{{ numbers }}</div>
    <textarea
      id="config-json"
      ref="editor"
      v-model="text"
      :readonly="busy"
      :aria-invalid="!!problem"
      aria-describedby="json-feedback"
      wrap="off"
      spellcheck="false"
      autocapitalize="off"
      autocomplete="off"
      @scroll="gutter.scrollTop = $event.target.scrollTop"
      @keydown="keydown"
    />
  </div>
  <div class="editor-foot">
    <span role="status" id="json-feedback" :class="problem ? 'warn' : 'valid'">{{ problem || "JSON 语法正确" }}</span>
    <span class="muted"><kbd>Ctrl / ⌘ S</kbd> 保存并重新加载</span>
  </div>
</template>
<style scoped>
.editor-bar, .editor-foot { display: flex; align-items: center; gap: 12px; flex-wrap: wrap; font-size: 13px; }
.editor-bar { margin-bottom: 8px; }
.editor-bar label { margin: 0; }
.editor-bar button { margin-left: auto; min-height: 32px; font-size: 13px; }
.editor-foot { justify-content: space-between; margin-top: 8px; }
.valid { color: var(--good); }
.editor {
  display: grid;
  grid-template-columns: max-content minmax(0,1fr);
  border: 1px solid var(--stroke);
  border-radius: var(--radius);
  overflow: hidden;
}
.editor:focus-within { border-color: var(--focus); }
.editor.invalid { border-color: var(--danger); }
.editor textarea, .gutter {
  font: 14px/22px var(--mono);
  white-space: pre;
  padding: 12px;
}
.gutter {
  background: var(--surface-muted);
  color: var(--muted);
  border-right: 1px solid var(--line);
  height: 0;
  min-height: 100%;
  text-align: right;
  user-select: none;
  overflow: hidden;
}
.editor textarea { min-height: 240px; height: 47vh; resize: vertical; border: 0; outline: 0; tab-size: 2; border-radius: 0; }
</style>
