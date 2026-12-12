<script setup>
import Skeleton from "../components/Skeleton.vue";
import { computed, ref, watch } from "vue";
import { notify } from "../components/feedback.js";
import { api, volumeURL } from "../api.js";
import { useResource } from "../useResource.js";
import SecretField from "../components/SecretField.vue";
const props = defineProps({ mode: String, volume: Object });
const emit = defineEmits(["saved", "close"]);
const isNew = props.mode === "format",
  edit = props.mode === "update";
const defaults = useResource(
  () => props.mode,
  async (mode, signal) => {
    if (mode !== "update") return api.get("/api/volume-defaults", signal);
    return api.get(volumeURL(props.volume.Name) + "/connection", signal);
  },
);
const formatOptions = ref({});
const blockSizesKiB = [64, 128, 256, 512, 1024, 2048, 4096, 8192, 16384];
const accountMode = ref("independent");
const independent = computed(() => isNew && accountMode.value === "independent");
const writable = ref(true),
  directoryQuota = ref(false),
  name = ref(""),
  tenant = ref(""),
  meta = ref(""),
  password = ref(""),
  clearPassword = ref(false),
  endpoint = ref(""),
  bucket = ref(""),
  ak = ref(""),
  sk = ref("");

const error = ref(""),
  busy = ref(false),
  advanced = ref(false),
  previewPassword = ref(""),
  input = ref(null);
watch(defaults.data, (d) => {
  if (!d) return;
  meta.value = d.MetaURL || d.meta || "";
  password.value = d.Password || "";
  bucket.value = d.bucket || "";
  endpoint.value = d.Endpoints?.[0]?.Endpoint || "";
  if (isNew && d.AccountModes?.length) accountMode.value = d.AccountModes[0];
});
let cached;
function preview(volume) {
  if (cached?.name !== volume) {
    const request = api.post("/api/mount-password-preview", { Name: volume });
    cached = { name: volume, request };
    request.catch(() => {
      if (cached?.request === request) cached = null;
    });
  }
  return cached.request;
}
watch(
  [name, independent, advanced],
  ([requested, previewEnabled, expanded], _, cleanup) => {
    previewPassword.value = "";
    error.value = "";
    if (!expanded || !previewEnabled || !requested || !input.value?.validity.valid) return;
    let active = true;
    const timer = setTimeout(async () => {
      try {
        const result = await preview(requested);
        if (active) previewPassword.value = result.Password;
      } catch (err) {
        if (active) error.value = err.message;
      }
    }, 180);
    cleanup(() => {
      active = false;
      clearTimeout(timer);
    });
  },
  { flush: "post" },
);
async function submit() {
  if (busy.value) return;
  busy.value = true;
  error.value = "";
  try {
    const form = {
      Mode: props.mode,
      Name: edit ? props.volume.Name : name.value,
      Tenant: edit ? props.volume.Tenant : tenant.value,
    };
    if (isNew) {
      form.AccountMode = accountMode.value;
      form.FormatOptions = Object.fromEntries(
        Object.entries(formatOptions.value).filter(([, value]) => value !== ""),
      );
    }
    if (independent.value) {
      // Only a previewed password needs a ticket. Otherwise the server
      // generates the password as part of volume creation.
      if (advanced.value || cached?.name === form.Name)
        form.PasswordTicket = (await preview(form.Name)).Ticket;
      form.MountAccess = writable.value ? "read-write" : "read-only";
      form.DirectoryQuota = directoryQuota.value;
    } else if (!isNew) Object.assign(form, { MetaURL: meta.value, Password: password.value });
    if (edit && clearPassword.value) Object.assign(form, { Password: "", ClearPassword: true });
    if (isNew && defaults.data.value.Endpoints?.length) form.Endpoint = endpoint.value;
    else if (edit && defaults.data.value.canFormat)
      Object.assign(form, {
        Bucket: bucket.value,
        AccessKey: ak.value,
        SecretKey: sk.value,
      });
    if (edit) {
      const { Name, Mode, ...connection } = form;
      await api.put(volumeURL(Name) + "/connection", connection);
    } else {
      await api.post("/api/volumes", form);
    }
    emit("saved", form.Name, edit ? "connection" : isNew ? "jobs" : "status");
  } catch (err) {
    notify("连接操作失败，请检查表单提示。", true);
    error.value = err.message;
  } finally {
    busy.value = false;
  }
}
defineExpose({ busy });
const d = defaults.data,
  loadError = defaults.error;
</script>
<template>
  <template v-if="loadError || (d && isNew && !d.CanCreate)">
    <p class="error" role="alert">{{ loadError || "创建文件系统需要配置 PostgreSQL 和对象存储。" }}</p>
    <div class="actions">
      <button type="button" @click="defaults.refresh">重新读取配置</button>
      <button type="button" @click="emit('close')">关闭</button>
    </div>
  </template>
  <div v-else-if="!d">
    <Skeleton />
    <button type="button" @click="emit('close')">取消</button>
  </div>
  <form v-else class="form" @submit.prevent="submit">
    <p class="muted">
      {{
        isNew
          ? "Console 创建独立的 PostgreSQL schema 和存储桶。创建完成后，可在「连接指南」下载卷 Token。"
          : edit
            ? "填写要保存的连接信息。"
            : "卷名须与 JuiceFS 中的名称一致。Console 从卷配置读取存储桶地址，并在「连接指南」显示 Token 挂载条件。"
      }}
    </p>
    <template v-if="!edit">
      <label>
        JuiceFS 卷名
        <input :disabled="busy"
          name="Name"
          ref="input"
          v-model="name"
          :pattern="isNew ? d.NamePattern : d.ExistingNamePattern"
          :title="isNew ? d.NameRule : d.ExistingNameRule"
          placeholder="例如 111 或 team-alpha"
          required
        />
      </label>
      <label>
        {{ isNew ? "所属租户（默认使用卷名）" : "所属租户" }}
        <input :disabled="busy"
          name="Tenant"
          v-model="tenant"
          :pattern="d.NamePattern"
          :title="d.NameRule"
          :required="!isNew"
        />
      </label>
    </template>
    <div v-if="isNew" class="format-fields">
      <label>卷容量上限（GiB）
        <input :disabled="busy" name="Capacity" type="number" min="0" max="4294967296" step="1" v-model.number="formatOptions.Capacity" placeholder="0 表示无限制" />
      </label>
      <label>inode 数量上限
        <input :disabled="busy" name="Inodes" type="number" min="0" :max="Number.MAX_SAFE_INTEGER" step="1" v-model.number="formatOptions.Inodes" placeholder="0 表示无限制" />
      </label>
      <label>回收站保留天数
        <input :disabled="busy" name="TrashDays" type="number" min="0" max="36500" step="1" v-model.number="formatOptions.TrashDays" placeholder="默认 1 天，0 表示关闭" />
      </label>
      <label>数据压缩算法
        <select :disabled="busy" name="Compression" v-model="formatOptions.Compression">
          <option :value="undefined">默认（不压缩）</option>
          <option value="lz4">lz4</option>
          <option value="zstd">zstd</option>
        </select>
      </label>
      <label>数据块大小
        <select :disabled="busy" name="BlockSizeKiB" v-model="formatOptions.BlockSizeKiB">
          <option :value="undefined">默认（4 MiB）</option>
          <option v-for="size in blockSizesKiB" :key="size" :value="size">
            {{ size < 1024 ? size + " KiB" : size / 1024 + " MiB" }}
          </option>
        </select>
      </label>
      <label><input :disabled="busy" type="checkbox" name="EnableACL" v-model="formatOptions.EnableACL" /> 启用 POSIX ACL（启用后无法关闭）</label>
    </div>
    <fieldset v-if="isNew" class="mount-permissions">
      <legend>卷 Token 访问权限</legend>
      <template v-if="independent">
        <label><input :disabled="busy" type="checkbox" name="WriteFiles" v-model="writable" /> 写入文件</label>
        <p class="muted">{{ writable ? "允许读写文件" : "仅允许读取文件" }}，同样适用于本卷的独立数据库账号。</p>
      </template>
      <p v-else>卷 Token 允许读写文件。数据库主账号的权限由 PostgreSQL 管理。</p>
      <p class="muted">客户端通过 RPC 访问元数据，使用 Token 自动更新 S3 临时凭证。</p>
    </fieldset>
    <details v-if="isNew" class="db-options" @toggle="advanced = $event.target.open">
      <summary>高级设置 · 数据库账号和直连权限</summary>
      <div class="form">
        <label>
          元数据库账号模式
          <select name="AccountMode" v-model="accountMode" :disabled="busy">
            <option v-for="mode in d.AccountModes" :key="mode" :value="mode">
              {{ mode === "shared" ? "主账号" : "独立账号" }}
            </option>
          </select>
        </label>
        <template v-if="independent">
          <label><input :disabled="busy" type="checkbox" name="DirectoryQuota" v-model="directoryQuota" /> 管理目录配额（仅限数据库直连）</label>
          <SecretField
            label="独立数据库账号密码（META_PASSWORD）"
            name="MountPassword"
            v-model="previewPassword"
            initially-hidden
            readonly
            placeholder="填写卷名后自动生成"
          />
        </template>
        <p v-else class="muted">服务端和数据库直连客户端使用部署配置中的 PostgreSQL 主账号。</p>
        <p class="muted">Token 挂载无需提供数据库密码。整卷容量和 inode 上限由管理员设置。</p>
      </div>
    </details>
    <template v-else>
      <SecretField :disabled="busy"
        label="META-URL"
        name="MetaURL"
        v-model="meta"
        required
        placeholder="postgres://user@host:5432/database?sslmode=require"
      />
      <SecretField label="数据库密码" name="Password" v-model="password" :disabled="busy || (edit && clearPassword)" :placeholder="edit ? '留空保留当前密码' : ''" initially-hidden />
      <label v-if="edit"><input :disabled="busy" type="checkbox" v-model="clearPassword" /> 清除当前数据库密码</label>
    </template>
    <label v-if="isNew && d.Endpoints?.length">
      对象存储
      <select :disabled="busy" name="Endpoint" v-model="endpoint">
        <option v-for="e in d.Endpoints" :key="e.Endpoint" :value="e.Endpoint">
          {{ e.Name ? e.Name + "（" + e.Endpoint + "）" : e.Endpoint }}
        </option>
      </select>
    </label>
    <template v-else-if="edit && d.canFormat">
      <label>
        {{ edit ? "S3 桶地址" : "S3 服务地址" }}
        <input :disabled="busy" name="Bucket" v-model="bucket" required />
      </label>
      <SecretField :disabled="busy"
        name="AccessKey"
        label="S3 Access Key"
        v-model="ak"
        required
      />
      <SecretField :disabled="busy"
        name="SecretKey"
        label="S3 Secret Key"
        initially-hidden
        v-model="sk"
        required
      />
    </template>
    <div role="alert" class="error">{{ error }}</div>
    <div class="actions">
      <button type="submit" class="primary" :disabled="busy">
        {{ busy ? "正在提交…" : edit ? "保存连接" : isNew ? "提交初始化" : "验证并接入" }}
      </button>
      <button type="button" :disabled="busy" @click="emit('close')">取消</button>
    </div>
  </form>
</template>

<style scoped>
.mount-permissions { margin: 0; border: 1px solid var(--line); border-radius: 6px; padding: .75rem 1rem; }
.mount-permissions label { display: flex; align-items: center; gap: .5rem; margin: .35rem 0; }
.mount-permissions input { width: auto; min-height: 0; }
.mount-permissions p { margin: .5rem 0 0; }
.db-options { min-width: 0; }
.db-options summary { color: var(--accent); font-weight: 600; }
.db-options .form { padding: 12px 0 0; }
.db-options p, .mount-permissions p { font-size: 14px; }
</style>
