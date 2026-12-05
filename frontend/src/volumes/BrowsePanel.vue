<script setup>
import { ref, computed } from "vue";
import { api, volumeURL, filesURL, upload } from "../api.js";
import { bytes, stamp } from "../format.js";
import { useResource } from "../useResource.js";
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
const modal = ref(""),
  entry = ref(null);
const fullPath = (name) =>
  (props.directory === "/" ? "" : props.directory) + "/" + name;
const parent = computed(
  () => props.directory.slice(0, props.directory.lastIndexOf("/")) || "/",
);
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
  await upload(
    props.volume,
    props.directory,
    values.file,
    values.replace === "yes",
  );
  emit("refresh");
}
const { data: detail, error } = useResource(
  () => modal.value,
  async (kind, signal) => {
    const read = (path) =>
      api(
        volumeURL(props.volume) + path + encodeURIComponent(props.directory),
        undefined,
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
    <h2>目录浏览</h2>
    <div class="bar">
      <span class="path">{{ directory }}</span>
      <div class="actions">
        <button v-if="directory !== '/'" @click="emit('directory', parent)">
          上级目录
        </button>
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
        <button @click="emit('action', 'mkdir')">新建目录</button>
        <button class="primary" @click="modal = 'upload'">上传文件</button>
      </div>
    </div>
    <DataTable
      :headers="['名称', '权限', 'UID / GID', '大小', '修改时间', '操作']"
      :rows="data.entries"
      empty="此目录为空"
      v-slot="{ row: x }"
    >
      <td>
        <button
          v-if="x.Directory"
          class="link"
          @click="emit('directory', fullPath(x.Name))"
        >
          {{ x.Name }}/
        </button>
        <template v-else>{{ x.Name }}</template>
      </td>
      <td>{{ x.Mode }}</td>
      <td>{{ x.UID }} / {{ x.GID }}</td>
      <td>{{ bytes(x.Size) }}</td>
      <td>{{ stamp(x.Modified) }}</td>
      <td><button @click="openEntry(x)">操作</button></td>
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
    @close="modal = ''"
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
      <p v-else>正在读取…</p>
      <div class="bar"><button @click="modal = ''">关闭</button></div>
    </template>
  </Modal>
</template>
