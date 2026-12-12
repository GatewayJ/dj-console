<script setup>
import JsonEditor from "./components/JsonEditor.vue";
import { jsonProblem } from "./jsonEditor.js";
import { notify } from "./components/feedback.js";
import CopyButton from "./components/CopyButton.vue";
import Skeleton from "./components/Skeleton.vue";
import { ref, computed, onActivated } from "vue";
import { api } from "./api.js";
const environment = [
  ["DJFS_READ_LISTEN", "192.0.2.10:19121", "HTTPS 读取地址与端口"],
  ["DJFS_READ_TLS_CERT", "/etc/djfs/tls.crt", "服务端证书路径"],
  ["DJFS_READ_TLS_KEY", "/etc/djfs/tls.key", "服务端私钥路径"],
];
const draft = defineModel("draft");
const emit = defineEmits(["reauth"]);
const file = ref(null),
  message = ref(""),
  error = ref(""),
  readError = ref(""),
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
const problem = computed(() => jsonProblem(text.value));
let readGeneration = 0;
async function load() {
  const generation = ++readGeneration;
  readError.value = "";
  try {
    const current = await api.get("/api/config");
    if (generation === readGeneration) file.value = current;
  } catch (err) {
    if (generation === readGeneration) readError.value = err.message;
  }
}
onActivated(() => { if (!busy.value) load(); });
async function apply(save) {
  if (
    busy.value || (save && (readError.value || !draft.value || problem.value)) ||
    (!save &&
      draft.value &&
      !window.confirm("从磁盘重新加载并放弃此处未保存的编辑？"))
  )
    return;
  readGeneration++;
  busy.value = true;
  message.value = "正在验证配置…";
  error.value = "";
  try {
    const submitted = draft.value;
    const result = save
      ? await api.put("/api/config", { Revision: submitted.revision, Text: submitted.text })
      : await api.post("/api/config/reload", {});
    if (save) {
      file.value = { ...file.value, text: submitted.text, revision: result.revision, activeRevision: result.revision };
    } else {
      file.value = null;
    }
    if (draft.value === submitted) draft.value = null;
    message.value = save ? "配置已保存并生效。" : "已加载磁盘配置。";
    notify(save ? "配置更新成功" : "重新加载成功");
    if (result.reauth) {
      emit("reauth");
      return;
    }
    await load();
  } catch (err) {
    message.value = "";
    notify("配置更新失败，请检查页面提示。", true);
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
        <span class="config-state" :class="{ 'needs-save': draft || readError || file.activeRevision !== file.revision }" role="status">
          {{
            draft
              ? "有未保存的编辑"
              : readError ? "等待重新读取"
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
          <dd>保存卷登记和加密的连接凭证。独立账号模式下还负责为卷创建数据库账号。请妥善保存 key_file 中的签发密钥。</dd>
          <dt>postgres.metadata</dt>
          <dd>
            新建卷时，Console 在这个数据库中为每个卷创建独立的 schema。仅接入已有卷时可以省略此项。Token 挂载由 Metadata Server 访问数据库。
          </dd>
          <dt>object_storage</dt>
          <dd>
            endpoint 供 Console 访问对象存储，client_endpoint 供挂载客户端访问文件内容。
            Token 挂载时，客户端通过 Console 自动更新 S3 临时凭证。
          </dd>
          <dt>object_storage[].sts</dt>
          <dd>
            MinIO 默认使用对象存储地址。独立 STS 服务可指定 endpoint 和 region。使用 AWS AssumeRole 时需填写 role_arn。
          </dd>
          <dt>Metadata Server</dt>
          <dd>
            服务运行参数由启动命令和环境变量设置。连接池上限使用 -max-open-conns。
            独立 HTTPS 读取使用以下环境变量。请在服务启动环境中设置，并在维护时段重启对应服务。
          </dd>
        </dl>
        <div class="table-scroll">
          <table>
            <thead><tr><th>环境变量</th><th>示例值</th><th>用途</th><th>操作</th></tr></thead>
            <tbody>
              <tr v-for="[name, example, usage] in environment" :key="name">
                <td>{{ name }}</td><td>{{ example }}</td><td>{{ usage }}</td>
                <td><CopyButton :label="'复制 ' + name + ' 示例'" compact :text="name + '=' + example" /></td>
              </tr>
            </tbody>
          </table>
        </div>
      </details>
      <JsonEditor v-model="text" :busy="busy || !!readError" :problem="problem" @save="apply(true)" />
      <div class="bar">
        <div class="actions">
          <button
            id="save-config"
            class="primary"
            :disabled="busy || !!readError || !draft || !!problem"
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
    <Skeleton v-else-if="!readError" />
    <div v-if="readError" role="alert">
      <p v-if="!file && message">{{ message }}</p>
      <p class="error">读取配置失败：{{ readError }}</p>
      <button :disabled="busy" @click="load">重新读取配置</button>
    </div>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
  </div>
</template>
