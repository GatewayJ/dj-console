<script setup>
import FeatureState from "./FeatureState.vue";
import { ops } from "./labels.js";
import { computed, ref, watch } from "vue";
import { api, volumeURL } from "../api.js";
const props = defineProps({
  volume: String,
  features: Object,
  changing: Boolean,
});
const emit = defineEmits(["submitted", "action"]);
const op = ref("list"),
  scope = ref("UID"),
  id = ref(1000),
  capacity = ref(""),
  inodes = ref(""),
  busy = ref(false),
  error = ref("");
const confirmation = ref("");
const needsConfirmation = computed(() => op.value === "set" && props.features?.UserGroupQuota !== true);
watch([op, () => props.volume], () => { confirmation.value = ""; error.value = ""; });
async function submit() {
  if (busy.value || (needsConfirmation.value && confirmation.value !== props.volume)) return;
  busy.value = true;
  error.value = "";
  try {
    const args = { Op: "account-quota", Kind: op.value };
    if (!["list", "repair"].includes(op.value))
      args[scope.value] = Number(id.value);
    if (op.value === "set") {
      if (!(Number(capacity.value) > 0 || Number(inodes.value) > 0))
        throw new Error("容量和 inode 上限至少有一项大于零。");
      if (capacity.value !== "") args.Capacity = Number(capacity.value);
      if (inodes.value !== "") args.Inodes = Number(inodes.value);
    }
    await api.post(volumeURL(props.volume) + "/jobs", args);
    emit("submitted");
  } catch (e) {
    error.value = e.message;
  } finally {
    busy.value = false;
  }
}
</script>
<template>
  <section class="panel">
    <h2>用户与用户组配额</h2>
    <div class="actions">
      <FeatureState :enabled="features?.UserGroupQuota ?? null" />
      <button
        v-if="features"
        :disabled="changing"
        @click="
          emit(
            'action',
            features.UserGroupQuota
              ? 'disable-account-quota'
              : 'enable-account-quota',
          )
        "
      >
        {{
          ops[
            features.UserGroupQuota
              ? "disable-account-quota"
              : "enable-account-quota"
          ]
        }}
      </button>
    </div>
    <form class="form" @submit.prevent="submit">
      <label>
        配额操作
        <select v-model="op">
          <option
            v-for="[key, label] in [
              ['list', '列出全部配额'],
              ['get', '查询'],
              ['set', '设置'],
              ['check', '核查'],
              ['repair', '修复全卷配额统计'],
              ['delete', '移除'],
            ]"
            :key="key"
            :value="key"
          >
            {{ label }}
          </option>
        </select>
      </label>
      <template v-if="!['list', 'repair'].includes(op)">
        <label>
          对象
          <select v-model="scope">
            <option>UID</option>
            <option>GID</option>
          </select>
        </label>
        <label>
          编号
          <input
            type="number"
            :min="scope === 'UID' ? 1 : 0"
            max="4294967295"
            required
            v-model="id"
          />
        </label>
      </template>
      <template v-if="op === 'set'">
        <p>容量和 inode 上限至少有一项大于零。</p>
        <label>
          容量上限（GiB）
          <input type="number" min="0" :max="2 ** 32" v-model="capacity" />
        </label>
        <label>
          inode 上限
          <input type="number" min="0" :max="Number.MAX_SAFE_INTEGER" v-model="inodes" />
        </label>
        <label v-if="needsConfirmation">
          设置此配额会启用全卷的用户与用户组配额统计。请输入卷名 {{ volume }} 确认
          <input v-model="confirmation" :placeholder="volume" required autocomplete="off" spellcheck="false" />
        </label>
      </template>
      <p v-if="error" role="alert" class="error">{{ error }}</p>
      <button :disabled="busy || changing || (needsConfirmation && confirmation !== volume)">提交配额任务</button>
    </form>
  </section>
</template>
