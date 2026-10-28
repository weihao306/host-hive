import { defineConfig } from "vite";
import { svelte } from "@sveltejs/vite-plugin-svelte";

// 构建产物输出到 dist，由构建流程复制到 internal/server/web 供 Go 嵌入。
export default defineConfig({
  plugins: [svelte()],
  base: "/",
  build: {
    outDir: "dist",
  },
});
