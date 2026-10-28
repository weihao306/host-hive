import { defineConfig } from "vite";
import { svelte } from "@sveltejs/vite-plugin-svelte";

// 构建产物输出到 dist，由构建流程复制到 internal/server/web 供 Go 嵌入。
// dev 代理仅用于本地开发预览，生产环境由 Go 直接提供页面与 API。
export default defineConfig({
  plugins: [svelte()],
  base: "/",
  build: {
    outDir: "dist",
  },
  server: {
    proxy: {
      // changeOrigin 并覆盖 Origin，使代理请求通过 Go 的同源写请求校验；仅影响本地开发。
      "/api": {
        target: "http://127.0.0.1:8080",
        changeOrigin: true,
        headers: { Origin: "http://127.0.0.1:8080" },
      },
      "/healthz": "http://127.0.0.1:8080",
      "/favicon.ico": "http://127.0.0.1:8080",
    },
  },
});
