<script setup>
import { ref } from "vue";
import CopyButton from "../components/CopyButton.vue";
import SecretField from "../components/SecretField.vue";
const props = defineProps({ data: Object, direct: Boolean });
function downloadToken() {
  const blob = new Blob([props.data.Token + "\n"], { type: "text/plain" });
  const link = document.createElement("a");
  const href = URL.createObjectURL(blob);
  link.href = href;
  link.download = props.data.TokenFile;
  link.click();
  setTimeout(() => URL.revokeObjectURL(href), 1000);
}
defineEmits(["edit", "toggle-mode"]);
const index = ref(0);
</script>
<template>
  <section class="panel">
    <div class="bar">
      <h2>挂载连接</h2>
      <button v-if="data.CanEdit" @click="$emit('edit')">编辑连接</button>
    </div>
    <button v-if="data.CanSelectDirect" @click="$emit('toggle-mode')">
      {{ direct ? "查看 Token 挂载指南" : "查看数据库直连指南（含数据库凭证）" }}
    </button>
    <p v-if="data.RPCUnavailable" class="error">{{ data.RPCUnavailable }}</p>
    <table v-else class="connection-details">
      <thead>
        <tr>
          <th>项目</th>
          <th>当前卷配置</th>
        </tr>
      </thead>
      <tbody v-if="data.Token">
        <tr><td>挂载地址</td><td>{{ data.ClientMetaURL }}</td></tr>
        <tr><td>对象存储</td><td>{{ data.ClientStorage }}</td></tr>
        <tr><td>卷 Token</td><td><button @click="downloadToken">下载 Token 文件</button></td></tr>
      </tbody>
      <tbody v-else>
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
  <section v-if="data.Targets?.length" class="panel">
    <h2>挂载命令</h2>
    <label class="guide-select">
      执行位置
      <select id="guide-target" v-model="index">
        <option v-for="(t, i) in data.Targets" :key="t.Label" :value="i">
          {{ t.Label }}
        </option>
      </select>
    </label>
    <section v-if="data.Targets[index]">
      <p>{{ data.Targets[index].Help }}</p>
      <section
        class="guide-command"
        v-for="c in data.Targets[index].Commands"
        :key="c.Title"
      >
        <div class="bar">
          <h3>{{ c.Title }}</h3>
          <CopyButton label="复制命令" :text="c.Text" />
        </div>
        <pre>{{ c.Text }}</pre>
      </section>
    </section>
  </section>
</template>
