<script setup>
import { computed, ref, watch } from "vue";
import { api, volumeURL } from "../api.js";
import { useResource } from "../useResource.js";
import Icon from "../components/Icon.vue";
import Skeleton from "../components/Skeleton.vue";
import { notify } from "../components/feedback.js";
import Modal from "../components/Modal.vue";
import ActionForm from "../components/ActionForm.vue";
import VolumeView from "./VolumeView.vue";
import ConnectionForm from "./ConnectionForm.vue";
import { actionSpec, actionPayload, resultTab } from "./actions.js";
import { tabs } from "./labels.js";
const selection = defineModel("selection");
const emit = defineEmits(["resolve-selection"]);
const {
  data: volumes,
  error,
  refresh,
} = useResource(
  () => "/api/volumes",
  (url, signal) => api.get(url, signal),
  (rows) => rows.some((v) => v.Destroying),
  () => selection.value.tab === "sessions",
);
const volumeView = ref(null);
function refreshVolume() {
  if (selection.value.tab === "sessions") volumeView.value?.refresh();
  refresh();
}
const active = computed(() =>
  volumes.value?.find((v) => v.Name === selection.value.volume),
);
const volumeQuery = ref("");
const filteredVolumes = computed(() => {
  const term = volumeQuery.value.trim().toLowerCase();
  return (volumes.value || []).filter(v =>
    [v.Name, v.Tenant].some(value => value?.toLowerCase().includes(term)),
  );
});
function update(fields) {
  selection.value = { ...selection.value, ...fields };
}
function select(volume, tab = "status") {
  update({ volume, tab, directory: "/", offset: 0 });
}
watch(volumes, (rows) => {
  if (rows?.length && !selection.value.volume) {
    emit("resolve-selection", { volume: rows[0].Name, tab: "status", directory: "/", offset: 0 });
  }
});
const modal = ref(""),
  operation = ref(null);
const connectionForm = ref(null), actionBusy = ref(false);
function closeModal() {
  if (!connectionForm.value?.busy && !actionBusy.value) modal.value = "";
}
const titles = {
  new: "创建或接入文件系统",
  format: "初始化共享文件系统",
  attach: "接入已有文件系统",
  update: "编辑卷连接",
};
function action(op, preset = {}, mount) {
  const { volume, directory } = selection.value;
  operation.value = {
    ...actionSpec(op, preset, volume, directory),
    ...(mount && {
      help: `卷 ${volume} · 主机 ${mount.HostName} · 挂载路径 ${mount.MountPoint} · SID ${mount.Sid}`,
      submitLabel: "卸载此挂载点",
    }),
    async submit(data) {
      await api.post(
        volumeURL(volume) + "/jobs",
        actionPayload(op, preset, data),
      );
      const tab = selection.value.tab;
      update({
        tab:
          (tab === "maintenance" && op !== "destroy") ||
          (tab === "quotas" && op.endsWith("-account-quota"))
            ? tab
            : resultTab(op),
      });
      refresh();
    },
  };
  modal.value = "action";
}
function connected(name, tab) {
  volumeQuery.value = "";
  notify(modal.value === "format" ? "初始化任务已提交" : "卷连接已保存");
  modal.value = "";
  select(name, tab);
  refresh();
}
</script>
<template>
  <div class="head">
    <h1>文件系统</h1>
    <div class="actions">
      <button class="primary with-icon" @click="modal = 'new'"><Icon name="plus" />创建或接入文件系统</button>
    </div>
  </div>
  <div class="error" role="alert" id="notice">{{ error }}</div>
  <button v-if="error" @click="refresh">重新读取卷列表</button>
  <Skeleton v-if="!volumes && !error" />
  <div class="shelf" v-if="active">
    <aside>
      <h2>可访问的卷 · {{ volumes.length }}</h2>
      <input v-model="volumeQuery" type="search" aria-label="搜索卷名或租户" placeholder="搜索卷名或租户" />
      <div class="volume-list">
        <button
          v-for="v in filteredVolumes"
          :key="v.Name" :title="v.Name + ' · ' + v.Tenant"
          class="volume"
          :class="{ chosen: v.Name === active.Name }"
          :aria-current="v.Name === active.Name ? 'true' : undefined"
          @click="select(v.Name)"
        >
          <span>{{ v.Name }}</span>
          <small>{{ v.Tenant }}</small>
        </button>
        <p v-if="!filteredVolumes.length" class="empty">没有匹配的卷</p>
      </div>
    </aside>
    <section class="volume-content">
      <div class="mobile-navigation">
        <label>文件系统
          <select :value="active.Name" @change="select($event.target.value)">
            <option v-for="v in volumes" :key="v.Name" :value="v.Name">{{ v.Name }} · {{ v.Tenant }}</option>
          </select>
        </label>
        <label>卷功能
          <select :value="selection.tab" @change="update({ tab: $event.target.value })">
            <option v-for="(label, id) in tabs" :key="id" :value="id">{{ label }}</option>
          </select>
        </label>
      </div>
      <div class="bar volume-heading">
        <div>
          <h2>{{ active.Name }}</h2>
          <small>{{ active.Tenant }} · {{ active.Engine }}</small>
        </div>
        <button @click="refreshVolume">刷新</button>
      </div>
      <nav class="tabs" aria-label="卷功能">
        <button
          v-for="(label, id) in tabs"
          :key="id"
          :class="{ active: selection.tab === id }"
          :aria-current="selection.tab === id ? 'page' : undefined"
          @click="update({ tab: id })"
        >
          {{ label }}
        </button>
      </nav>
      <VolumeView ref="volumeView"
        :name="active.Name"
        :tab="selection.tab"
        :directory="selection.directory"
        :offset="selection.offset"
        @edit="modal = 'update'"
        @action="action"
        @navigate="update({ tab: $event })"
        @submitted="update({ tab: 'jobs' })"
        @directory="update({ tab: 'browse', directory: $event, offset: 0 })"
        @paginate="update({ offset: $event })"
      />
    </section>
  </div>
  <section v-else-if="volumes" class="panel">
    <h2>文件系统列表</h2>
    <div v-if="volumes.length && selection.volume">
      <p role="alert">卷 {{ selection.volume }} 不可访问。请选择其他文件系统。</p>
      <div class="actions">
        <button v-for="v in volumes" :key="v.Name" @click="select(v.Name)">{{ v.Name }} · {{ v.Tenant }}</button>
      </div>
    </div>
    <div v-else class="empty">
      <Icon name="layers" :size="28" />
      <p>当前账号尚无可访问的卷</p>
      <button class="link" @click="modal = 'new'">初始化新卷或接入已有 JuiceFS 卷</button>
    </div>
  </section>
  <Modal
    v-if="modal"
    :title="modal === 'action' ? operation.title : titles[modal]"
    @close="closeModal"
  >
    <div class="form" v-if="modal === 'new'">
      <button @click="modal = 'format'">
        初始化 PostgreSQL + S3 卷
      </button>
      <button @click="modal = 'attach'">接入已有 JuiceFS 卷</button>
      <button @click="modal = ''">关闭</button>
    </div>
    <ActionForm
      v-else-if="modal === 'action'"
      :fields="operation.fields"
      :help="operation.help"
      :submit="operation.submit"
      :submit-label="operation.submitLabel || '提交任务'"
      success-message="任务已提交"
      @close="modal = ''"
    />
    <ConnectionForm
      v-else
      ref="connectionForm"
      :key="modal"
      :mode="modal"
      :volume="active"
      @saved="connected"
      @close="modal = ''"
    />
  </Modal>
</template>
