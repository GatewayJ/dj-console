<script setup>
import { computed, ref } from "vue";
import TablePreview from "./TablePreview.vue";
import SchemaDiagram from "./SchemaDiagram.vue";
import DataTable from "../components/DataTable.vue";
import { api } from "../api.js";
import { useResource } from "../useResource.js";
const props = defineProps({ selectedVolume: String });
const preview = ref(null), volume = ref("");
const detailHeading = ref(null);
function selectFromGraph(tableId) {
  id.value = tableId;
  if (window.matchMedia("(max-width: 960px)").matches) detailHeading.value?.focus();
}
const { data: volumes, error: volumeError } = useResource(() => "/api/volumes", (url, signal) => api(url, undefined, signal));
const pgVolumes = computed(() => (volumes.value || []).filter(v => v.Engine === "postgres"));
const chosen = computed(() => [volume.value, props.selectedVolume].find(name => pgVolumes.value.some(v => v.Name === name)) || pgVolumes.value[0]?.Name || "");
const { data, error } = useResource(
  () => "/api/schema",
  (url, signal) => api(url, undefined, signal),
);
const query = ref(""),
  id = ref(""),
  expanded = ref(false);
const catalog = computed(() => data.value?.model.console);
const tables = computed(() =>
  data.value ? [catalog.value, ...data.value.model.tables] : [],
);
const current = computed(
  () => tables.value.find((t) => t.id === id.value) || catalog.value,
);
const tableName = (t) =>
  t.id === catalog.value.id ? data.value.catalog : "jfs_" + t.id;
const dbLabel = (t) =>
  t.id === catalog.value.id
    ? [catalog.value.area, data.value.consoleDatabase]
        .filter(Boolean)
        .join(" · ")
    : ["JuiceFS 卷元数据库", data.value.volumeDatabase]
        .filter(Boolean)
        .join(" · ");
const matches = computed(() =>
  tables.value.filter((t) =>
    [
      tableName(t),
      dbLabel(t),
      t.area,
      t.about,
      ...(t.records || []).flat(),
      ...t.fields.flat(),
    ]
      .join(" ")
      .toLowerCase()
      .includes(query.value.trim().toLowerCase()),
  ),
);
const relations = computed(() =>
  data.value.model.links.filter(
    ([a, , b]) => a === current.value.id || b === current.value.id,
  ),
);
</script>
<template>
  <div class="head"><h1>元数据 ER 图</h1></div>
  <p v-if="error" class="error">{{ error }}</p>
  <p v-else-if="!data">正在读取…</p>
  <div v-else id="global-view">
    <p class="schema-intro">
      PostgreSQL · 1 张 Console 管理表 · {{ data.model.tables.length }} 张
      JuiceFS 卷元数据表
    </p>
    <div class="schema-layout">
      <section class="panel schema-canvas">
        <div class="bar">
          <h2>表关系</h2>
          <button
            id="expand-fields"
            :aria-pressed="expanded"
            @click="expanded = !expanded"
          >
            {{ expanded ? "收起" : "展开" }}全部字段
          </button>
        </div>
        <p class="muted">
          选择表名可查看字段和表内数据。虚线表示 Console 根据卷登记访问对应的
          schema，实线表示卷内字段之间的逻辑关联。
        </p>
        <SchemaDiagram
          :model="data.model"
          :expanded="expanded"
          :table-name="tableName"
          :catalog-label="dbLabel(catalog)"
          :volume-label="dbLabel(data.model.tables[0])"
          :selected="current.id"
          @select="selectFromGraph"
        />
      </section>
      <section class="panel schema-inspect">
        <label for="schema-search">查找表或字段</label>
        <input
          id="schema-search"
          type="search"
          v-model="query"
          placeholder="如 entries、备份、inode"
        />
        <div class="matches" v-if="query.trim()">
          <button v-for="t in matches" :key="t.id" @click="id = t.id">
            {{ tableName(t) }}
          </button>
          <p v-if="!matches.length">没有匹配的表或字段</p>
        </div>
        <div class="table-detail" aria-live="polite">
          <p class="schema-area">
            {{ dbLabel(current)
            }}{{ current === catalog ? "" : " · " + current.area }}
          </p>
          <h2 ref="detailHeading" tabindex="-1">{{ tableName(current) }}</h2>
          <p>{{ current.about }}</p>
          <button @click="preview = { table: current.id, label: tableName(current) }">预览表数据</button>
          <DataTable
            :headers="['字段', '类型', '说明']"
            :rows="current.fields"
            v-slot="{ row }"
          >
            <td>
              <code>{{ row[0] }}</code>
              <b class="pk" v-if="row[2] === 'PK'">PK</b>
            </td>
            <td>
              {{ row[1] }}
              <small v-if="row[2] === 'NULL'">可空</small>
            </td>
            <td>{{ row[3] }}</td>
          </DataTable>
          <template v-if="current === catalog">
            <h3>记录内容</h3>
            <DataTable :headers="['key', '用途']" :rows="catalog.records" />
            <p>
              Console 从卷登记中读取元数据连接，按数据库和 schema
              访问对应卷。这条跨库关联由应用维护。
            </p>
          </template>
          <template v-else>
            <h3>字段关联</h3>
            <ul class="rel-list" v-if="relations.length">
              <li v-for="[a, f, b, g, why] in relations" :key="why + f">
                <button @click="id = a === current.id ? b : a">
                  {{ a }}.{{ f }} → {{ b }}.{{ g }}
                </button>
                <small>{{ why }}</small>
              </li>
            </ul>
            <p v-else class="muted">独立记录表。</p>
          </template>
        </div>
      </section>
    </div>
    <details class="panel">
      <summary>旧版会话表</summary>
      <h3>jfs_session</h3>
      <button @click="preview = { table: 'session', label: 'jfs_session' }">预览旧版会话数据</button>
      <p>旧版会话表。当前版本创建 jfs_session2，读取已有数据库时也支持旧表。</p>
      <DataTable
        :headers="['字段', 'PostgreSQL 类型', '用途']"
        :rows="[
          ['sid', 'bigint · PK', '会话编号'],
          ['heartbeat', 'bigint', '最近心跳时间'],
          ['info', 'bytea', '客户端信息'],
        ]"
      />
    </details>
    <p class="muted">
      卷元数据字段按 JuiceFS CLI 1.4.2 创建的 PostgreSQL
      表结构整理，默认表前缀为 jfs_。文件内容保存在对象存储。
    </p>
    <p v-if="volumeError" class="error">{{ volumeError }}</p>
    <TablePreview v-if="preview" v-bind="preview" :volumes="pgVolumes" :volume="chosen" @close="preview = null" @volume="volume = $event" />
  </div>
</template>
