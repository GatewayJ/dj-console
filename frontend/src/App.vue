<script setup>
import { ref, onMounted, onBeforeUnmount } from "vue";
import { api } from "./api.js";
import FilesPage from "./volumes/FilesPage.vue";
import ConfigPage from "./ConfigPage.vue";
import SchemaPage from "./schema/SchemaPage.vue";
import SecretField from "./components/SecretField.vue";

const pages = { files: "文件系统", config: "配置文件", schema: "元数据 ER 图" };
const currentPage = () =>
  Object.hasOwn(pages, location.hash.slice(1))
    ? location.hash.slice(1)
    : "files";
const page = ref(currentPage()),
  me = ref(null),
  loading = ref(true),
  loginError = ref("");
const username = ref(""),
  password = ref(""),
  draft = ref(null);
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
  password.value = "";
}
async function login() {
  loginError.value = "";
  try {
    await api("/api/login", { Name: username.value, Password: password.value });
    me.value = await api("/api/me");
    password.value = "";
  } catch (err) {
    loginError.value = err.message;
  }
}
async function logout() {
  try {
    await api("/api/logout", {});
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
    me.value = await api("/api/me");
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
      JuiceFS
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
      <span>{{ me.Name }} · 超级管理员</span>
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
          <input
            name="Name"
            autocomplete="username"
            v-model="username"
            required
          />
        </label>
        <SecretField
          label="密码"
          name="Password"
          autocomplete="current-password"
          v-model="password"
          required
        />
        <div class="error" role="alert">{{ loginError }}</div>
        <button class="primary">登录</button>
      </form>
    </section>
    <template v-else>
      <div class="error" role="alert" v-if="loginError">{{ loginError }}</div>
      <FilesPage v-if="page === 'files'" v-model:selection="selection" />
      <ConfigPage
        v-else-if="page === 'config'"
        v-model:draft="draft"
        @reauth="expire"
      />
      <SchemaPage v-else />
    </template>
  </main>
</template>
