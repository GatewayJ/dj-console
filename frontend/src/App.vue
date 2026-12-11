<script setup>
import { ref, onMounted, onBeforeUnmount } from "vue";
import { api } from "./api.js";
import OperationsPage from "./volumes/OperationsPage.vue";
import FilesPage from "./volumes/FilesPage.vue";
import MonitorPage from "./monitor/MonitorPage.vue";
import ConfigPage from "./ConfigPage.vue";
import SchemaPage from "./schema/SchemaPage.vue";
import SecretField from "./components/SecretField.vue";

import QuickNav from "./components/QuickNav.vue";
import ThemeSwitch from "./components/ThemeSwitch.vue";
import ToastHost from "./components/ToastHost.vue";
import Icon from "./components/Icon.vue";
import Skeleton from "./components/Skeleton.vue";
import { tabs } from "./volumes/labels.js";
import { notice } from "./components/feedback.js";

const modifier = /Mac|iPhone|iPad/.test(navigator.platform) ? "⌘" : "Ctrl";
const quick = ref(false);
function shortcut(event) {
  if (!me.value || event.isComposing || event.altKey || event.defaultPrevented || document.querySelector("dialog[open]")) return;
  if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "k") {
    event.preventDefault();
    quick.value = true;
  } else if (event.key === "/" && !event.ctrlKey && !event.metaKey &&
    !event.target.closest("input, textarea, select, [contenteditable]")) {
    event.preventDefault();
    const search = Array.from(document.querySelectorAll('main input[type="search"]'))
      .filter(input => input.getClientRects().length && !input.disabled).at(-1);
    if (search) search.select();
    else quick.value = true;
  }
}

const pages = {
  overview: "系统概览",
  files: "文件系统",
  metadata: "元数据服务",
  storage: "对象存储",
  config: "配置文件",
  schema: "元数据 ER 图",
  operations: "操作记录",
};
const currentPage = () =>
  Object.hasOwn(pages, location.hash.slice(1))
    ? location.hash.slice(1)
    : "files";
const page = ref(currentPage()),
  me = ref(null),
  loading = ref(true),
  loginError = ref("");
const draft = ref(null);
const newSelection = () => ({
  volume: "",
  tab: "status",
  directory: "/",
  offset: 0,
});
const selection = ref(newSelection());
function openVolume(volume, tab) {
  selection.value = { ...newSelection(), volume, tab };
  location.hash = "files";
}
function expire() {
  quick.value = false;
  notice.value = null;
  me.value = null;
  selection.value = newSelection();
  draft.value = null;
}
async function login(event) {
  loginError.value = "";
  const form = new FormData(event.currentTarget);
  try {
    me.value = await api.post("/api/session", {
      Name: form.get("Name"),
      Password: form.get("Password"),
    });
  } catch (err) {
    loginError.value = err.message;
  }
}
async function logout() {
  try {
    await api.delete("/api/session");
    expire();
  } catch (err) {
    loginError.value = err.message;
  }
}
const updatePage = () => {
  notice.value = null;
  quick.value = false;
  page.value = currentPage();
  window.scrollTo(0, 0);
};
onMounted(async () => {
  window.addEventListener("keydown", shortcut);
  window.addEventListener("hashchange", updatePage);
  window.addEventListener("session-expired", expire);
  try {
    me.value = await api.get("/api/session");
  } catch {
    expire();
  } finally {
    loading.value = false;
  }
});
onBeforeUnmount(() => {
  window.removeEventListener("keydown", shortcut);
  window.removeEventListener("hashchange", updatePage);
  window.removeEventListener("session-expired", expire);
});
</script>
<template>
  <header>
    <a class="brand" href="#overview" aria-label="DriveJFS 首页">
      <svg width="30" height="30" viewBox="0 0 32 32" aria-hidden="true">
        <rect width="32" height="32" rx="8" fill="currentColor" />
        <path d="m6 11 10-5 10 5-10 5z" fill="white" />
        <path d="m6 16 10 5 10-5M6 21l10 5 10-5" stroke="white" stroke-width="2.1" fill="none" stroke-linejoin="round" />
      </svg>DriveJFS
    </a>
    <nav id="global-nav" aria-label="控制台导航">
      <template v-if="me">
        <a
          v-for="(label, id) in pages"
          :key="id"
          :href="'#' + id"
          :aria-current="page === id ? 'page' : undefined"
        >
          {{ label }}
        </a>
      </template>
    </nav>
    <div id="identity">
      <button v-if="me" class="quick-trigger with-icon" @click="quick = true" aria-label="快速导航"
        aria-keyshortcuts="Control+k Meta+k" title="快速导航 (Ctrl / ⌘ K)">
        <Icon name="search" /><kbd>{{ modifier }} K</kbd>
      </button>
      <ThemeSwitch />
      <template v-if="me">
        <a href="/swagger/">API 文档</a>
        <span class="account" :title="me.Name + ' · 超级管理员'"><Icon name="user" />{{ me.Name }}</span>
        <button class="logout" @click="logout">退出</button>
      </template>
    </div>
  </header>
  <ToastHost />
  <QuickNav v-if="quick && me" :pages="pages" :volume="selection.volume" @close="quick = false" @select="openVolume" />
  <main>
    <Skeleton v-if="loading" />
    <section class="login" v-else-if="!me">
      <h1>登录控制台</h1>
      <form id="login" class="form" @submit.prevent="login">
        <label>
          账号
          <input name="Name" autocomplete="username" required />
        </label>
        <SecretField
          label="密码"
          name="Password"
          autocomplete="current-password"
          initially-hidden
          required
        />
        <div class="error" role="alert">{{ loginError }}</div>
        <button class="primary">登录</button>
      </form>
    </section>
    <template v-else>
      <div class="error" role="alert" v-if="loginError">{{ loginError }}</div>
      <nav class="trail" aria-label="当前位置">
        <a href="#overview">控制台</a><Icon name="next" :size="13" />
        <span>{{ pages[page] }}</span>
        <template v-if="page === 'files' && selection.volume">
          <Icon name="next" :size="13" />
          <button class="link" :title="selection.volume" @click="openVolume(selection.volume, 'status')">{{ selection.volume }}</button>
          <Icon name="next" :size="13" /><span>{{ tabs[selection.tab] }}</span>
        </template>
      </nav>
      <FilesPage v-if="page === 'files'" v-model:selection="selection" />
      <MonitorPage v-else-if="['overview','metadata','storage'].includes(page)" :page="page" @select="openVolume" />
      <OperationsPage v-else-if="page === 'operations'" />
      <ConfigPage
        v-else-if="page === 'config'"
        v-model:draft="draft"
        @reauth="expire"
      />
      <SchemaPage v-else :selected-volume="selection.volume" />
    </template>
  </main>
</template>
