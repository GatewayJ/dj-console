import { defineConfig } from "vite";
import vue from "@vitejs/plugin-vue";

export default defineConfig({
  plugins: [vue()],
  build: {
    rollupOptions: { input: ["index.html", "swagger/index.html"] },
    outDir: "../web/dist",
    emptyOutDir: true,
    license: { fileName: "licenses.md" },
  },
});
