<script setup>
import { ref, computed, onMounted } from "vue";
import { api } from "./api.js";
const draft = defineModel("draft");
const emit = defineEmits(["reauth"]);
const file = ref(null),
  message = ref(""),
  error = ref(""),
  busy = ref(false);
const text = computed({
  get: () => draft.value?.text ?? file.value?.text ?? "",
  set: (value) => {
    message.value = "";
    error.value = "";
    draft.value =
      value === file.value.text
        ? null
        : {
            text: value,
            revision: draft.value?.revision ?? file.value.revision,
          };
  },
});
async function load() {
  file.value = await api.get("/api/config");
}
onMounted(() => load().catch((e) => (error.value = e.message)));
async function apply(save) {
  if (
    busy.value ||
    (!save &&
      draft.value &&
      !window.confirm("从磁盘重新加载并放弃此处未保存的编辑？"))
  )
    return;
  busy.value = true;
  message.value = "正在验证配置…";
  error.value = "";
  try {
    if (save) JSON.parse(text.value);
    const result = save
      ? await api.put("/api/config", { Revision: draft.value.revision, Text: text.value })
      : await api.post("/api/config/reload", {});
    draft.value = null;
    if (result.reauth) {
      emit("reauth");
      return;
    }
    await load();
    message.value = save ? "配置已保存并生效。" : "已加载磁盘配置。";
  } catch (err) {
    message.value = "";
    error.value = err.message;
  } finally {
    busy.value = false;
  }
}
</script>
<template>
  <div class="head"><h1>配置文件</h1></div>
  <div id="global-view">
    <section v-if="file" class="panel config-panel">
      <div class="bar">
        <div>
          <h2>部署配置</h2>
          <code>{{ file.path }}</code>
        </div>
        <span class="config-state" :class="{ 'needs-save': draft || file.activeRevision !== file.revision }" role="status">
          {{
            draft
              ? "有未保存的编辑"
              : file.activeRevision === file.revision
                ? "配置已生效"
                : "磁盘配置待加载"
          }}
        </span>
      </div>
      <details class="config-reference">
        <summary>配置字段说明</summary>
        <dl class="config-sections">
          <dt>admin</dt>
          <dd>网页登录账号和密码。</dd>
          <dt>postgres.console</dt>
          <dd>保存卷登记和加密的连接凭证。独立账号模式也用这个账号签发卷账号。</dd>
          <dt>postgres.metadata</dt>
          <dd>
            每个文件系统在这个数据库中使用独立的 schema
            保存文件名、目录和权限。新建文件系统时使用这个数据库。
          </dd>
          <dt>object_storage</dt>
          <dd>
            保存文件内容的 S3 服务列表，每个新卷使用自己的桶。endpoint
            供服务器使用，client_endpoint 可填写个人电脑和 CSI
            可访问的公网或内网地址。
          </dd>
        </dl>
      </details>
      <label for="config-json">JSON 内容</label>
      <textarea
        id="config-json"
        v-model="text"
        :readonly="busy"
        spellcheck="false"
        autocapitalize="off"
        autocomplete="off"
      />
      <div class="bar">
        <div class="actions">
          <button
            id="save-config"
            class="primary"
            :disabled="busy || !draft"
            @click="apply(true)"
          >
            保存并重新加载
          </button>
          <button id="reload-config" :disabled="busy" @click="apply(false)">
            从磁盘重新加载
          </button>
        </div>
        <output>{{ message }}</output>
      </div>
      <p class="muted">
        此页面显示部署文件中的密码。修改网页登录账号或密码并保存后，需要重新登录。
      </p>
    </section>
    <p v-else-if="!error">正在读取…</p>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
  </div>
</template>
