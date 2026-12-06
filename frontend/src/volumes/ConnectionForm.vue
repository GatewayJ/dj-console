<script setup>
import { ref, watch } from "vue";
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
    if (isNew) return api("/api/create-defaults", {}, signal);
    if (edit)
      return api(
        volumeURL(props.volume.Name) + "/connection",
        undefined,
        signal,
      );
    return {};
  },
);
const writable = ref(true),
  directoryQuota = ref(false),
  name = ref(""),
  tenant = ref(""),
  meta = ref(""),
  password = ref(""),
  endpoint = ref(""),
  bucket = ref(""),
  ak = ref(""),
  sk = ref("");

const error = ref(""),
  busy = ref(false),
  previewPassword = ref(""),
  input = ref(null);
watch(defaults.data, (d) => {
  if (!d) return;
  meta.value = d.MetaURL || d.meta || "";
  password.value = d.Password || "";
  bucket.value = d.bucket || "";
  endpoint.value = d.Endpoints?.[0]?.Endpoint || "";

});
let cached;
function preview(volume) {
  if (cached?.name !== volume) {
    const request = api("/api/mount-password-preview", { Name: volume });
    cached = { name: volume, request };
    request.catch(() => {
      if (cached?.request === request) cached = null;
    });
  }
  return cached.request;
}
watch(
  name,
  (requested, _, cleanup) => {
    previewPassword.value = "";
    error.value = "";
    if (!isNew || !requested || !input.value?.validity.valid) return;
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
      form.PasswordTicket = (await preview(form.Name)).Ticket;
      form.MountAccess = writable.value ? "read-write" : "read-only";
      form.DirectoryQuota = directoryQuota.value;
    } else Object.assign(form, { MetaURL: meta.value, Password: password.value });
    if (defaults.data.value.Endpoints?.length) form.Endpoint = endpoint.value;
    else if (isNew || defaults.data.value.canFormat)
      Object.assign(form, {
        Bucket: bucket.value,
        AccessKey: ak.value,
        SecretKey: sk.value,
      });
    await api("/api/connections", form);
    emit("saved", form.Name, edit ? "connection" : isNew ? "jobs" : "status");
  } catch (err) {
    error.value = err.message;
  } finally {
    busy.value = false;
  }
}
const d = defaults.data,
  loadError = defaults.error;
</script>
<template>
  <p v-if="loadError" class="error">{{ loadError }}</p>
  <p v-else-if="!d">正在读取…</p>
  <p v-else-if="isNew && !d.CanCreate" class="error">创建带挂载权限的卷需要配置 PostgreSQL 和 RustFS 独立账号签发。</p>
  <form v-else class="form" @submit.prevent="submit">
    <p class="muted">
      {{
        isNew
          ? "Console 为本卷创建独立挂载账号和对象存储桶。"
          : edit
            ? "填写要保存的连接信息。"
            : "卷名必须与元数据中的名称一致。"
      }}
    </p>
    <template v-if="!edit">
      <label>
        JuiceFS 卷名
        <input
          name="Name"
          ref="input"
          v-model="name"
          :pattern="d.NamePattern"
          :title="d.NameRule"
          placeholder="例如 111 或 team-alpha"
          required
        />
      </label>
      <label>
        {{ isNew ? "所属租户（默认使用卷名）" : "所属租户" }}
        <input
          name="Tenant"
          v-model="tenant"
          :pattern="d.NamePattern"
          :title="d.NameRule"
          :required="!isNew"
        />
      </label>
    </template>
    <fieldset v-if="isNew" class="mount-permissions">
      <legend>挂载账号权限</legend>
      <label><input type="checkbox" name="WriteFiles" v-model="writable" /> 写入文件</label>
      <label><input type="checkbox" name="DirectoryQuota" v-model="directoryQuota" /> 管理目录配额</label>
      <p class="muted">挂载账号可以读取文件。整卷容量和 inode 上限由管理员设置。</p>
    </fieldset>
    <SecretField
      v-if="isNew"
      label="独立挂载密码（META_PASSWORD）"
      name="MountPassword"
      v-model="previewPassword"
      readonly
      placeholder="填写卷名后自动生成"
    />
    <template v-else>
      <SecretField
        label="META-URL"
        name="MetaURL"
        v-model="meta"
        required
        placeholder="postgres://user@host:5432/database?sslmode=require"
      />
      <SecretField label="数据库密码" name="Password" v-model="password" />
    </template>
    <label v-if="d.Endpoints?.length">
      对象存储
      <select name="Endpoint" v-model="endpoint">
        <option v-for="e in d.Endpoints" :key="e.Endpoint" :value="e.Endpoint">
          {{ e.Name ? e.Name + "（" + e.Endpoint + "）" : e.Endpoint }}
        </option>
      </select>
    </label>
    <template v-else-if="isNew || d.canFormat">
      <label>
        {{ edit ? "S3 桶地址" : "S3 服务地址" }}
        <input name="Bucket" v-model="bucket" required />
      </label>
      <SecretField
        name="AccessKey"
        label="S3 Access Key"
        v-model="ak"
        required
      />
      <SecretField
        name="SecretKey"
        label="S3 Secret Key"
        v-model="sk"
        required
      />
    </template>
    <div role="alert" class="error">{{ error }}</div>
    <div class="actions">
      <button type="submit" class="primary" :disabled="busy">
        {{ edit ? "保存连接" : isNew ? "提交初始化" : "验证并接入" }}
      </button>
      <button type="button" @click="emit('close')">取消</button>
    </div>
  </form>
</template>

<style scoped>
.mount-permissions { margin: 0; border: 1px solid var(--border, #cbd9d5); border-radius: 6px; padding: .75rem 1rem; }
.mount-permissions label { display: flex; align-items: center; gap: .5rem; margin: .35rem 0; }
.mount-permissions input { width: auto; min-height: 0; }
.mount-permissions p { margin: .5rem 0 0; }
</style>
