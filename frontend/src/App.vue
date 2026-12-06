<script setup>
import { ref, onMounted, onBeforeUnmount } from "vue";
import { api } from "./api.js";
import OperationsPage from "./volumes/OperationsPage.vue";
import FilesPage from "./volumes/FilesPage.vue";
import ConfigPage from "./ConfigPage.vue";
import SchemaPage from "./schema/SchemaPage.vue";
import SecretField from "./components/SecretField.vue";

const pages = {
  files: "文件系统",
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
function expire() {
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
  page.value = currentPage();
};
onMounted(async () => {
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
  window.removeEventListener("hashchange", updatePage);
  window.removeEventListener("session-expired", expire);
});
</script>
<template>
  <header>
    <div class="brand">
      <span class="mark" aria-hidden="true">J</span>
      DriveJFS
      <span class="brand-sub">管理控制台</span>
    </div>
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
    <div id="identity" v-if="me">
      <span :title="me.Name + ' · 超级管理员'">{{ me.Name }}<span class="account-role"> · 超级管理员</span></span>
      <a href="/swagger/">API 文档</a>
      <button @click="logout">退出</button>
    </div>
  </header>
  <main aria-live="polite">
    <p v-if="loading">正在读取…</p>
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
      <FilesPage v-if="page === 'files'" v-model:selection="selection" />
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
