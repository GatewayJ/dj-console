<script setup>
import { ref, watchEffect, onBeforeUnmount } from "vue";
import Icon from "./Icon.vue";
const names = { system: "跟随系统", light: "浅色模式", dark: "深色模式" };
const next = { system: "light", light: "dark", dark: "system" };
const mode = ref("system");
try {
  const stored = localStorage.getItem("drivejfs-theme");
  if (Object.hasOwn(names, stored)) mode.value = stored;
} catch { /* Storage may be disabled. */ }
const media = window.matchMedia("(prefers-color-scheme: dark)");
const dark = ref(media.matches);
const update = () => (dark.value = media.matches);
media.addEventListener("change", update);
onBeforeUnmount(() => media.removeEventListener("change", update));
watchEffect(() => {
  const theme = mode.value === "system" ? (dark.value ? "dark" : "light") : mode.value;
  document.documentElement.dataset.theme = theme;
  document.querySelector('meta[name="theme-color"]').content = theme === "dark" ? "#101318" : "#ffffff";
});
function cycle() {
  mode.value = next[mode.value];
  try { localStorage.setItem("drivejfs-theme", mode.value); } catch { /* Keep the current tab usable. */ }
}
</script>
<template>
  <button class="icon-button theme-switch" @click="cycle" :title="names[mode] + ' · 切换到' + names[next[mode]]"
    :aria-label="'切换到' + names[next[mode]]"><Icon :name="mode" :size="18" /></button>
</template>
