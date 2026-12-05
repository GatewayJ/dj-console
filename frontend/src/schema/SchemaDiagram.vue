<script setup>
import { computed } from "vue";
import { layout, shorten } from "./layout.js";
const props = defineProps({
  model: Object,
  expanded: Boolean,
  tableName: Function,
  catalogLabel: String,
  volumeLabel: String,
  selected: String,
});
const emit = defineEmits(["select"]);
const graph = computed(() => layout(props.model, props.expanded));
const related = (p) => p.a === props.selected || p.b === props.selected;
const edges = computed(() =>
  [...graph.value.paths].sort(
    (a, b) => Number(related(a)) - Number(related(b)),
  ),
);
</script>
<template>
  <div class="graph-scroll" tabindex="0" aria-label="元数据表关系图">
    <svg
      class="er-map"
      :class="{ expanded }"
      :viewBox="'0 0 ' + graph.width + ' ' + graph.height"
      aria-label="Console 管理数据库与 JuiceFS 卷元数据库关系"
    >
      <defs>
        <marker
          v-for="id in ['arrow', 'arrow-on']"
          :key="id"
          :id="id"
          viewBox="0 0 8 8"
          refX="7"
          refY="4"
          markerWidth="6"
          markerHeight="6"
          orient="auto"
        >
          <path d="M0 0 L8 4 L0 8z" />
        </marker>
      </defs>
      <rect
        class="er-database catalog"
        x="4"
        y="6"
        :width="graph.boxWidth + 4"
        :height="graph.volumeY - 20"
        rx="6"
      />
      <rect
        class="er-database"
        x="4"
        :y="graph.volumeY"
        :width="graph.width - 8"
        :height="graph.height - 2 - graph.volumeY"
        rx="6"
      />
      <path
        class="er-catalog-link"
        :d="
          'M' +
          (graph.boxWidth - 5) +
          ',57 H' +
          graph.width * 0.77 +
          ' V' +
          graph.volumeY
        "
        marker-end="url(#arrow-on)"
      >
        <title>应用按卷登记中的元数据地址访问卷 schema</title>
      </path>
      <path
        v-for="p in edges"
        :key="p.label"
        :d="p.d"
        class="er-link"
        :class="{ related: related(p) }"
        :marker-end="related(p) ? 'url(#arrow-on)' : 'url(#arrow)'"
      >
        <title>{{ p.label }}</title>
      </path>
      <text class="svg-area" x="17" y="27">
        <title>{{ catalogLabel }}</title>
        {{ shorten(catalogLabel, Math.floor((graph.boxWidth - 16) / 9)) }}
      </text>
      <text class="svg-area" x="17" :y="graph.volumeY + 23">
        {{ volumeLabel }}
      </text>
      <text class="svg-relation-label" :x="graph.boxWidth + 18" y="48">
        卷登记指向对应的 schema
      </text>
      <text
        v-for="(area, i) in graph.areas"
        :key="area"
        class="svg-area"
        :x="16 + i * graph.column"
        :y="graph.volumeY + 51"
      >
        {{ area }}
      </text>
      <g
        v-for="n in graph.nodes"
        :key="n.table.id"
        role="button"
        tabindex="0"
        :aria-pressed="selected === n.table.id"
        :aria-label="tableName(n.table)"
        :data-table="n.table.id"
        class="er-node"
        :class="{ selected: selected === n.table.id }"
        @click="emit('select', n.table.id)"
        @keydown.enter.prevent="emit('select', n.table.id)"
        @keydown.space.prevent="emit('select', n.table.id)"
      >
        <title>{{ tableName(n.table) }}</title>
        <rect :x="n.x" :y="n.y" :width="n.w" :height="n.height" rx="5" />
        <text class="svg-name" :x="n.x + 9" :y="n.y + 23">
          {{ shorten(tableName(n.table), Math.floor((n.w - 20) / 8)) }}
        </text>
        <template v-if="n.fields">
          <template
            v-for="([field, type, key], i) in n.table.fields"
            :key="field"
          >
            <text class="svg-field" :x="n.x + 9" :y="n.y + 50 + i * 19">
              {{ field }}{{ key === "PK" ? " · PK" : "" }}
            </text>
            <text
              class="svg-type"
              :x="n.x + n.w - 8"
              :y="n.y + 50 + i * 19"
              text-anchor="end"
            >
              {{ type.replace("character varying", "varchar") }}
            </text>
          </template>
        </template>
      </g>
    </svg>
  </div>
</template>
