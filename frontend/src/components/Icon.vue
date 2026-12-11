<script setup>
defineProps({ name: String, size: { type: Number, default: 16 } });
const paths = {
  search: "M17 17l4 4 M18 10.5a7.5 7.5 0 1 1-15 0 7.5 7.5 0 0 1 15 0Z",
  system: "M3 4h18v13H3z M9 21h6 M12 17v4",
  light: "M16 12a4 4 0 1 1-8 0 4 4 0 1 1 8 0 M12 2v2m0 16v2M2 12h2m16 0h2M5 5l1.5 1.5m11 11L19 19M5 19l1.5-1.5m11-11L19 5",
  dark: "M21 13a9 9 0 1 1-10-10 7.5 7.5 0 0 0 10 10Z",
  close: "M5 5l14 14M19 5 5 19",
  next: "m9 6 6 6-6 6",
  copy: "M8 8h12v13H8z M15 5V3H3v13h2",
  layers: "m12 2 10 5-10 5L2 7z M2 12l10 5 10-5M2 17l10 5 10-5",
  network: "M8 3h8v6H8z M12 9v4M5.5 16v-3h13v3 M2 16h7v5H2z M15 16h7v5h-7z",
  pulse: "M2 12h5l3-9 4 18 3-9h5",
  database: "M3 6c0-5 18-5 18 0s-18 5-18 0Z M3 6v12c0 5 18 5 18 0V6 M3 12c0 5 18 5 18 0",
  key: "M14 14a6 6 0 1 0-4-4L2 18v4h4v-3h3v-2z M16 8h.01",
  clock: "M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0 M12 7v5l3 2",
  refresh: "M20 10a8 8 0 0 0-14-4L3 9m0-5v5h5 M4 14a8 8 0 0 0 14 4l3-3m0 5v-5h-5",
  plus: "M12 5v14M5 12h14",
  check: "m4 12 5 5L20 6",
  alert: "M12 7v6m0 4h.01 M21.5 12a9.5 9.5 0 1 1-19 0 9.5 9.5 0 0 1 19 0",
  inbox: "M3 13l4-9h10l4 9v7H3z M3 13h5l2 3h4l2-3h5",
  user: "M16 7a4 4 0 1 1-8 0 4 4 0 1 1 8 0 M4 21v-2a6 6 0 0 1 6-6h4a6 6 0 0 1 6 6v2",
};
</script>
<template>
  <svg :width="size" :height="size" viewBox="0 0 24 24" fill="none" stroke="currentColor"
    stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
    <path :d="paths[name]" />
  </svg>
</template>
