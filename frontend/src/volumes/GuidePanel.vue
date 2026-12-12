<script setup>
import { computed, onBeforeUnmount, ref, watch } from "vue";
import { api, volumeURL } from "../api.js";
import { bytes } from "../format.js";
import CopyButton from "../components/CopyButton.vue";
import { copyText, notify } from "../components/feedback.js";
import Modal from "../components/Modal.vue";
import SecretField from "../components/SecretField.vue";

const props = defineProps({ data: Object, volume: String, direct: Boolean });
const emit = defineEmits(["edit", "toggle-mode", "refresh"]);
const index = ref(0);
const showCommands = ref(false);
watch(index, () => { showCommands.value = false; });
const selected = computed(() => props.data.Targets?.[index.value]);
const confirmation = ref("");
const operation = ref(""), busy = ref(false), error = ref("");
const binary = ref(null), checking = ref(false), binaryError = ref("");
const stsNames = { storage: "对象存储地址", custom: "指定的 STS 地址", aws: "AWS AssumeRole" };
const systems = { Linux: "linux", macOS: "darwin", Windows: "windows" };
const compatibleOS = computed(() => binary.value?.OS === systems[selected.value?.Label]);
const verification = {
  Linux: "sha256sum ./djfs",
  macOS: "shasum -a 256 ./djfs",
  Windows: "Get-FileHash .\\djfs.exe -Algorithm SHA256",
};
const controller = new AbortController();
let countRead;
const currentCount = ref(null);
onBeforeUnmount(() => {
  controller.abort();
  countRead?.abort();
});

async function checkBinary() {
  if (checking.value) return;
  checking.value = true;
  binaryError.value = "";
  try {
    binary.value = await api.get("/api/client-binary/info", controller.signal);
  } catch (err) {
    binaryError.value = err.message;
  } finally {
    checking.value = false;
  }
}

function downloadToken(token) {
  const blob = new Blob([token + "\n"], { type: "text/plain" });
  const link = document.createElement("a");
  const href = URL.createObjectURL(blob);
  link.href = href;
  link.download = props.data.TokenFile;
  link.click();
  setTimeout(() => URL.revokeObjectURL(href), 1000);
}

async function confirmChange(action) {
  if (busy.value) return;
  countRead?.abort();
  currentCount.value = null;
  error.value = "";
  confirmation.value = "";
  operation.value = action;
  if (!action) return;
  const read = new AbortController();
  countRead = read;
  try {
    const guide = await api.get(volumeURL(props.volume) + "/mount-guide?mode=token", read.signal);
    if (read.signal.aborted) return;
    if (guide.UUID !== props.data.UUID || guide.RPCUnavailable)
      throw new Error(guide.RPCUnavailable || "卷连接已变更，请刷新挂载指南。");
    currentCount.value = guide.ActiveRPC;
  } catch (err) {
    if (!read.signal.aborted) error.value = err.message;
  }
}

async function submitToken(action) {
  if (busy.value) return;
  if (["rotate", "revoke"].includes(action) && (currentCount.value == null || confirmation.value !== props.volume)) return;
  busy.value = true;
  error.value = "";
  try {
    const url = volumeURL(props.volume) + "/mount-token";
    if (action === "download" || action === "copy") {
      const result = await api.post(url, {});
      if (controller.signal.aborted) return;
      if (!result.Token || result.URL !== props.data.ClientMetaURL)
        throw new Error("卷连接已变更，请刷新挂载指南。");
      if (action === "copy") {
        await copyText(result.Token, "Token 已复制，请妥善保管");
      } else {
        downloadToken(result.Token);
        notify("已开始下载 Token 文件");
      }
    } else {
      await api.post(url + "/" + action, { UUID: props.data.UUID });
      if (controller.signal.aborted) return;
      notify(action === "rotate" ? "已重新签发 Token" : "已撤销卷 Token");
      operation.value = "";
      emit("refresh");
    }
  } catch (err) {
    notify("Token 操作失败，请检查挂载指南。", true);
    error.value = err.message;
  } finally {
    busy.value = false;
  }
}
</script>
<template>
  <section class="panel guide">
    <div class="bar">
      <h2>挂载连接</h2>
      <div class="actions">
        <button v-if="data.CanSelectDirect" :disabled="busy" @click="emit('toggle-mode')">
          {{ direct ? "查看 Token 挂载指南" : "查看数据库直连指南（含数据库凭证）" }}
        </button>
        <button v-if="data.CanEdit" :disabled="busy" @click="emit('edit')">编辑连接</button>
      </div>
    </div>
    <div v-if="data.GuideError">
      <p class="error" role="alert">{{ data.GuideError }}</p>
      <button @click="emit('refresh')">重新读取指南</button>
    </div>
    <template v-else-if="!direct">
      <p v-if="data.RPCUnavailable" class="error" role="alert">{{ data.RPCUnavailable }}</p>
      <template v-else>
        <dl class="mount-info">
          <dt>挂载地址</dt>
          <dd><code>{{ data.ClientMetaURL }}</code><CopyButton label="复制地址" :text="data.ClientMetaURL" /></dd>
          <dt>对象存储</dt>
          <dd>{{ data.ClientStorage }}</dd>
          <dt>Token 权限</dt>
          <dd>{{ data.MountAccess === "read-only" ? "只读文件" : "读写文件" }} · 目录配额仅可查询</dd>
          <dt>活跃 RPC 挂载</dt>
          <dd>{{ data.ActiveRPC }} 个</dd>
          <dt>STS 配置</dt>
          <dd>{{ stsNames[data.STSMode] }}<span v-if="data.STSWarning" class="error">{{ data.STSWarning }}</span></dd>
          <dt>卷 Token</dt>
          <dd>
            <strong v-if="data.TokenRevoked" class="warn">已撤销</strong>
            <button v-else class="primary" :disabled="busy" @click="submitToken('download')">
              {{ busy && !operation ? "正在获取…" : "下载 Token 文件" }}
            </button>
            <button v-if="!data.TokenRevoked" :disabled="busy" @click="submitToken('copy')">复制 Token</button>
            <button :disabled="busy" @click="confirmChange('rotate')">重新签发 Token</button>
            <button v-if="!data.TokenRevoked" class="warn" :disabled="busy" @click="confirmChange('revoke')">撤销 Token</button>
          </dd>
        </dl>
        <p v-if="error && !operation" class="error" role="alert">{{ error }}</p>
        <p v-if="data.TokenRevoked" class="muted">重新签发后，请下载新的 Token 文件并重新挂载。</p>
        <p v-else class="muted">同卷共用一个 Token，请妥善保管。客户端通过 RPC 访问元数据，并在访问对象存储时自动更新 STS 临时凭证。可在<a href="#storage">对象存储</a>查看签发记录。</p>
        <p v-if="!data.TLS" class="warn">当前请求通过 HTTP 到达 Console。Token 挂载要求 Console 使用 HTTPS，请核对访问地址和端口。</p>
      </template>
    </template>
    <table v-else class="connection-details">
      <thead>
        <tr>
          <th>项目</th>
          <th>当前卷配置</th>
        </tr>
      </thead>
      <tbody>
        <tr
          v-for="[label, value] in [
            ['元数据地址（服务器）', data.MetaURL],
            ['元数据地址（客户端）', data.ClientMetaURL],
            ['挂载账号', data.Account || '默认账号'],
          ]"
          :key="label"
        >
          <td>{{ label }}</td>
          <td>{{ value }}</td>
        </tr>
        <tr v-if="data.MountAccess">
          <td>挂载账号权限</td>
          <td>{{ data.MountAccess === "read-only" ? "只读文件" : "读写文件" }}{{ data.DirectoryQuota ? "，可管理目录配额" : "" }}。整卷配额由管理员管理。</td>
        </tr>
        <tr>
          <td>挂载密码</td>
          <td>
            <div class="guide-password" v-if="data.Password">
              <SecretField
                name="guide-password"
                aria-label="挂载密码"
                :model-value="data.Password"
                initially-hidden
                readonly
              />
              <CopyButton label="复制密码" :text="data.Password" />
            </div>
            <template v-else>此连接未配置密码</template>
          </td>
        </tr>
        <tr>
          <td>对象存储（服务器）</td>
          <td>{{ data.Storage }}</td>
        </tr>
        <tr>
          <td>对象存储（客户端）</td>
          <td>{{ data.ClientStorage }}</td>
        </tr>
      </tbody>
    </table>
  </section>
  <section v-if="data.Targets?.length && !data.TokenRevoked" class="panel guide">
    <div class="bar">
      <h2>挂载命令</h2>
      <label class="guide-select">
        执行位置
        <select id="guide-target" v-model="index">
          <option v-for="(t, i) in data.Targets" :key="t.Label" :value="i">
            {{ t.Label }}
          </option>
        </select>
      </label>
    </div>
    <section v-if="selected">
      <p>{{ selected.Help }}</p>
      <template v-if="!direct">
        <p class="muted">挂载主机须信任 Console 的 HTTPS 证书，并能访问上方的对象存储地址。</p>
        <div class="cli">
          <div class="actions">
            <button v-if="!binary" :disabled="checking" @click="checkBinary">
              {{ checking ? "正在读取客户端信息…" : "查看 djfs 客户端" }}
            </button>
            <template v-else>
              <strong>{{ binary.OS }} / {{ binary.Arch }}</strong>
              <span>{{ binary.Version || "版本未知" }} · {{ bytes(binary.Size) }}</span>
              <a v-if="compatibleOS" class="button" href="/api/client-binary" :download="binary.Filename">下载 djfs 客户端</a>
            </template>
          </div>
          <p v-if="binaryError" class="error" role="alert">{{ binaryError }}</p>
          <template v-if="binary && compatibleOS">
            <p>请核对挂载主机的处理器架构。下载后执行 <code>{{ verification[selected.Label] }}</code>，确认 SHA-256 与下方一致。</p>
            <div class="actions"><code>{{ binary.SHA256 }}</code><CopyButton label="复制校验值" :text="binary.SHA256" /></div>
          </template>
          <p v-if="binary && !compatibleOS" class="warn">服务器提供的 djfs 适用于 {{ binary.OS }}。当前选择的是 {{ selected.Label }}。</p>
          <p class="muted">其他系统或架构可从<a href="https://github.com/GatewayJ/dj-console/releases">版本发布页</a>下载与当前 Console 版本匹配的 djfs。该版本尚未提供所需文件时，可在目标平台使用同版本源码执行 <code>make -j8 cli</code>。请将客户端安装到 PATH 中。</p>
        </div>
      </template>
      <template v-if="direct && selected.Commands?.length">
        <p>直连命令可能包含数据库、对象存储凭证。请在可信终端执行。</p>
        <button :aria-pressed="showCommands" @click="showCommands = !showCommands">{{ showCommands ? "隐藏直连命令" : "显示直连命令" }}</button>
      </template>
      <section class="guide-command" v-for="c in selected.Commands" :key="c.Title">
        <div class="bar">
          <h3>{{ c.Title }}</h3>
          <CopyButton :label="direct ? '复制直连命令（可能含凭证）' : '复制命令'" :text="c.Text" />
        </div>
        <pre v-if="!direct || showCommands">{{ c.Text }}</pre>
      </section>
    </section>
  </section>
  <Modal
    v-if="operation"
    :title="operation === 'revoke' ? '撤销 Token' : '重新签发 Token'"
    @close="confirmChange('')"
  >
    <p>卷 <strong>{{ volume }}</strong> 的旧 Token 将立即失效，正在使用它的 RPC 挂载会中断。已签发的 STS 临时凭证在到期前仍然有效。</p>
    <p v-if="operation === 'rotate'">请下载新 Token 文件，并在各客户端重新挂载。</p>
    <p v-else>重新签发 Token 后才能再次使用 Token 挂载。</p>
    <p v-if="currentCount != null">刚读取到 {{ currentCount }} 个活跃 RPC 挂载。确认前新接入的挂载也会中断。</p>
    <p v-else-if="!error">正在读取活跃挂载数量…</p>
    <button v-else @click="confirmChange(operation)">重新读取挂载数量</button>
    <label class="confirm-volume">
      请输入卷名 {{ volume }} 确认中断连接
      <input v-model="confirmation" :disabled="busy" autocomplete="off" spellcheck="false" />
    </label>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <div class="actions confirm">
      <button :disabled="busy" @click="confirmChange('')">取消</button>
      <button class="danger" :disabled="busy || currentCount == null || confirmation !== volume" @click="submitToken(operation)">
        {{ busy ? "正在处理…" : operation === "revoke" ? "确认撤销" : "确认重新签发" }}
      </button>
    </div>
  </Modal>
</template>

<style scoped>
.guide > .bar { margin-top: 0; }
.guide .guide-select { display: flex; align-items: center; gap: .75rem; margin: 0; }
.guide-select select { width: auto; }
.mount-info { display: grid; grid-template-columns: max-content minmax(0, 1fr); margin: 0; }
.mount-info > * { margin: 0; padding: .65rem .8rem; border-top: 1px solid var(--line); }
.mount-info dt { display: flex; align-items: center; color: var(--muted); font-size: 14px; }
.mount-info dd { display: flex; flex-wrap: wrap; gap: .5rem; align-items: center; overflow-wrap: anywhere; }
.guide p { margin-top: .6rem; }
.guide .muted, .cli { font-size: 14px; }
.guide .muted a { color: var(--accent); }
.guide-command pre { max-height: none; }
.cli .actions { min-width: 0; }
.cli { margin-top: .85rem; padding: 1rem; border-radius: 8px; background: var(--surface-muted); overflow-wrap: anywhere; }
.confirm-volume { margin-top: 16px; }
.confirm { margin-top: 1rem; justify-content: flex-end; }
@media (max-width: 560px) {
  .mount-info { display: block; }
  .mount-info dt { padding: .7rem 0 .25rem; }
  .mount-info dd { border-top: 0; padding: 0 0 .6rem; }
}
</style>
