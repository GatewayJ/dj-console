<script setup>
import { computed, ref, watch } from "vue";
import { api } from "../api.js";
import { useResource } from "../useResource.js";
import SecretField from "../components/SecretField.vue";
import CopyButton from "../components/CopyButton.vue";
import { cliTools, shellCommand } from "./cliTools.js";
import { tabs } from "./labels.js";
const props = defineProps({ data: Object, volume: String });
const emit = defineEmits(["action", "navigate"]);
const cmd = ref("version"),
  words = ref(""),
  platform = ref("posix");
const selected = computed(() =>
  props.data.catalog.Commands.find((c) => c.Name === cmd.value),
);
const page = computed(() => cliTools[cmd.value]);
const { data: help, error } = useResource(
  () => cmd.value,
  (name, signal) =>
    api.get("/api/cli/" + encodeURIComponent(name), signal),
);
watch(cmd, () => {
  words.value = "--help";
});
const prepared = computed(() =>
  shellCommand(
    cmd.value,
    words.value.split("\n").filter(Boolean),
    platform.value === "windows",
  ),
);
const service = (kind) => props.data.services.find((s) => s.Kind === kind);
const targetVolume = ref(props.volume);
const kind = ref("jfs");
</script>
<template>
  <section class="panel">
    <h2>djfs CLI 工具</h2>
    <p>Console 主机的 CLI 版本为 {{ data.catalog.Version }}。</p>
    <label for="cli-command">命令</label>
    <select id="cli-command" v-model="cmd">
      <option v-for="c in data.catalog.Commands" :key="c.Name" :value="c.Name">
        {{ c.Group }} · {{ c.Name }}{{ c.Included ? "" : "（当前构建未包含）" }}
      </option>
    </select>
    <p>{{ selected?.Description }}</p>
    <template v-if="selected?.Included">
      <div class="actions" v-if="page && page !== 'cli'">
        <button @click="emit('navigate', page)">前往{{ tabs[page] }}</button>
      </div>
      <template v-if="cmd === 'mount' && data.connection.localMount">
        <p>Console 服务器挂载点：{{ data.connection.localMount }}</p>
        <button @click="emit('action', 'server-mount')">挂载到服务器</button>
      </template>
      <template v-if="cmd === 'version'">
        <p>已安装版本 {{ data.catalog.Version }}</p>
      </template>
      <template v-if="cmd === 'sync'">
        <p>
          将源目录的内容复制到目标卷的现有目录。同名文件按 djfs sync
          的规则更新。
        </p>
        <label>
          目标卷
          <select v-model="targetVolume">
            <option v-for="v in data.volumes" :key="v.Name" :value="v.Name">
              {{ v.Name }}
            </option>
          </select>
        </label>
        <button @click="emit('action', 'sync', { TargetVolume: targetVolume })">
          同步目录
        </button>
      </template>
      <template v-if="cmd === 'objbench'">
        <label>
          测试对象
          <select v-model="kind">
            <option value="jfs">当前 JuiceFS 卷的对象接口</option>
            <option v-if="data.connection.canBenchBucket" value="s3">
              卷登记的 S3 桶
            </option>
          </select>
        </label>
        <button @click="emit('action', 'objbench', { Kind: kind })">
          运行对象读写压测
        </button>
      </template>
      <template v-if="['gateway', 'webdav'].includes(cmd)">
        <p>
          在 Console
          服务器的回环地址启动服务，使用本次启动生成的账号和密码。Console
          退出时服务会停止。
        </p>
        <template v-if="service(cmd)">
          <dl>
            <dt>服务器地址</dt>
            <dd>{{ service(cmd).Address }}</dd>
            <dt>账号</dt>
            <dd>{{ service(cmd).Username }}</dd>
            <dt>密码</dt>
            <dd :key="cmd">
              <SecretField name="service-password" :model-value="service(cmd).Password" aria-label="访问服务密码" initially-hidden readonly />
              <CopyButton label="复制服务密码" :text="service(cmd).Password" />
            </dd>
          </dl>
          <button @click="emit('action', 'service-stop', { Kind: cmd })">
            停止服务
          </button>
        </template>
        <button v-else @click="emit('action', 'service-start', { Kind: cmd })">
          启动服务
        </button>
      </template>
    </template>
    <p v-else>
      此 CLI 构建未编译该命令。安装包含该功能的 djfs 后可执行。
    </p>
    <details open>
      <summary>命令用法与全部选项</summary>
      <pre v-if="help">{{ help }}</pre>
      <p v-if="error" class="error">{{ error }}</p>
    </details>
    <details>
      <summary>生成终端命令</summary>
      <p>在已安装 djfs 的目标主机上执行，每行填写一个参数。</p>
      <p v-if="cmd === 'mount'">Token 挂载使用 djfs 地址和 Token 文件。<button class="link" @click="emit('navigate', 'connection')">打开本卷 Token 挂载指南</button></p>
      <p v-else-if="['format', 'destroy', 'fsck', 'gc', 'load', 'restore'].includes(cmd)">此管理命令需要原生元数据连接。请使用有权限的数据库账号，并核对目标卷。</p>
      <label>
        终端
        <select v-model="platform">
          <option value="posix">Linux / macOS</option>
          <option value="windows">PowerShell</option>
        </select>
      </label>
      <label>
        参数
        <textarea rows="4" v-model="words"></textarea>
      </label>
      <pre>{{ prepared }}</pre>
      <CopyButton label="复制命令" :text="prepared" />
    </details>
  </section>
</template>
