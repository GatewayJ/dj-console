<script setup>
import Skeleton from "../components/Skeleton.vue";
import { ref, computed } from "vue";
import { api, volumeURL, filesURL, upload } from "../api.js";
import { bytes, stamp } from "../format.js";
import { useResource } from "../useResource.js";
import { activeUploads } from "../components/feedback.js";
import CopyButton from "../components/CopyButton.vue";
import TruncatedText from "../components/TruncatedText.vue";
import DataTable from "../components/DataTable.vue";
import FileTools from "./FileTools.vue";
import Modal from "../components/Modal.vue";
import ActionForm from "../components/ActionForm.vue";
const props = defineProps({
  data: Object,
  volume: String,
  directory: String,
  offset: Number,
});
const emit = defineEmits([
  "action",
  "directory",
  "paginate",
  "refresh",
  "submitted",
]);
const query = ref("");
const files = computed(() => {
  const term = query.value.trim().toLowerCase();
  return (props.data.entries ?? []).filter(entry => entry.Name.toLowerCase().includes(term));
});
const uploading = ref(false);
const modal = ref(""),
  entry = ref(null);
const fullPath = (name) =>
  (props.directory === "/" ? "" : props.directory) + "/" + name;
const breadcrumbs = computed(() => {
  const parts = props.directory.split("/").filter(Boolean);
  return [{ name: "根目录", path: "/" }, ...parts.map((name, index) => ({
    name, path: "/" + parts.slice(0, index + 1).join("/"),
  }))];
});
function openEntry(row) {
  entry.value = row;
  modal.value = "entry";
}
function edit(op) {
  modal.value = "";
  emit("action", op, { Path: fullPath(entry.value.Name) });
}
const fields = [
  { name: "file", label: "选择文件", type: "file" },
  {
    name: "replace",
    label: "同名文件",
    options: [
      ["no", "保留已有文件"],
      ["yes", "替换已有文件"],
    ],
  },
];
async function saveFile(values) {
  activeUploads.value++;
  try {
    await upload(props.volume, props.directory, values.file, values.replace === "yes");
    emit("refresh");
    return "已上传文件 " + values.file.name;
  } catch (err) {
    throw new Error("上传 " + values.file.name + " 失败：" + err.message);
  } finally {
    activeUploads.value--;
  }
}
const { data: detail, error } = useResource(
  () => modal.value,
  async (kind, signal) => {
    const read = (path) =>
      api.get(
        volumeURL(props.volume) + path + encodeURIComponent(props.directory),
        signal,
      );
    if (kind === "summary") {
      const s = await read("/summary?path=");
      return [s, ...(s.Children || [])].map((x) => [
        x.Path,
        bytes(x.Size),
        x.Files,
        x.Dirs,
      ]);
    }
    if (kind === "acl") {
      const [a, d] = await Promise.all(
        ["access", "default"].map((k) => read("/acl?kind=" + k + "&path=")),
      );
      return [
        ["访问权限", a.rule || "使用 POSIX 权限"],
        ["默认权限", d.rule || "未设置"],
      ];
    }
    return null;
  },
);
</script>
<template>
  <section class="panel">
    <div class="bar"><h2>目录浏览</h2>
      <input type="search" class="file-filter" aria-label="筛选本页文件" placeholder="筛选本页文件或目录" v-model="query" />
    </div>
    <nav aria-label="目录路径" class="breadcrumbs">
      <template v-for="part in breadcrumbs" :key="part.path">
        <span v-if="part.path !== '/'" aria-hidden="true">/</span>
        <span v-if="part.path === directory" aria-current="page">{{ part.name }}</span>
        <button v-else class="link" @click="emit('directory', part.path)">{{ part.name }}</button>
      </template>
    </nav>
    <div class="bar">
      <div class="actions">
        <button class="primary" @click="modal = 'upload'">上传文件</button>
        <button @click="emit('action', 'mkdir')">新建目录</button>
        <button
          @click="
            entry = null;
            modal = 'tools';
          "
        >
          文件工具
        </button>
        <button @click="modal = 'summary'">目录统计</button>
        <button @click="modal = 'acl'">查看目录 ACL</button>
        <button @click="emit('action', 'acl-set')">设置 ACL</button>
      </div>
    </div>
    <DataTable
      :headers="['名称', '权限', 'UID / GID', '大小', '修改时间', '操作']"
      class="metric-table" row-key="Name"
      :rows="files"
      :empty="query ? '本页没有匹配的文件或目录' : '此目录为空，可以上传文件或新建目录。'"
      v-slot="{ row: x, labels }"
    >
      <td :data-label="labels[0]">
        <button
          v-if="x.Directory"
          class="link folder-name" :title="x.Name + '/'"
          @click="emit('directory', fullPath(x.Name))"
        >
          {{ x.Name }}/
        </button>
        <TruncatedText v-else :text="x.Name" />
      </td>
      <td :data-label="labels[1]">{{ x.Mode }}</td>
      <td :data-label="labels[2]">{{ x.UID }} / {{ x.GID }}</td>
      <td :data-label="labels[3]">{{ bytes(x.Size) }}</td>
      <td :data-label="labels[4]">{{ stamp(x.Modified) }}</td>
      <td :data-label="labels[5]"><div class="actions">
        <button @click="openEntry(x)">操作</button>
        <CopyButton compact label="复制完整路径" :text="fullPath(x.Name)" />
      </div></td>
    </DataTable>
    <div class="bar">
      <button
        v-if="offset"
        @click="emit('paginate', Math.max(0, offset - 100))"
      >
        上一页
      </button>
      <button v-if="data.more" @click="emit('paginate', offset + 100)">
        下一页
      </button>
    </div>
  </section>
  <Modal
    v-if="modal"
    :title="
      modal === 'tools'
        ? '文件工具'
        : modal === 'entry'
          ? fullPath(entry.Name)
          : modal === 'summary'
            ? '目录统计'
            : modal === 'acl'
              ? 'POSIX ACL'
              : '上传到 ' + directory
    "
    @close="!uploading && (modal = '')"
  >
    <FileTools
      @close="modal = ''"
      v-if="modal === 'tools'"
      :volume="volume"
      :directory="entry ? fullPath(entry.Name) : directory"
      @submitted="
        modal = '';
        emit('submitted');
      "
    />
    <ActionForm
      v-else-if="modal === 'upload'"
      :fields="fields"
      :submit="saveFile"
      submit-label="上传"
      busy-label="正在上传…"
      @busy="uploading = $event"
      @close="modal = ''"
    />
    <template v-else>
      <div class="actions" v-if="modal === 'entry'">
        <button @click="modal = 'tools'">文件工具</button>
        <a
          v-if="!entry.Directory"
          class="button"
          download
          :href="filesURL(volume, fullPath(entry.Name))"
        >
          下载文件
        </a>
        <button
          v-for="[op, label] in [
            ['rename', '移动或重命名'],
            ['clone', '克隆'],
            ['chmod', '权限'],
            ['chown', '所有者'],
            ['remove', '删除'],
          ]"
          :key="op"
          :class="{ warn: op === 'remove' }"
          @click="edit(op)"
        >
          {{ label }}
        </button>
      </div>
      <p v-else-if="error" class="error">{{ error }}</p>
      <DataTable
        v-else-if="detail"
        :headers="
          modal === 'acl' ? ['类型', '规则'] : ['路径', '大小', '文件', '目录']
        "
        :rows="detail"
      />
      <Skeleton v-else />
      <div class="bar"><button @click="modal = ''">关闭</button></div>
    </template>
  </Modal>
</template>

<style scoped>
.file-filter { width: min(100%, 232px); }
.folder-name { overflow: hidden; max-width: min(26ch, 100%); text-overflow: ellipsis; white-space: nowrap; }
.folder-name:focus-visible { white-space: normal; }
</style>
