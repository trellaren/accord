import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

const server = "http://localhost:8080";

export default defineConfig({
  plugins: [react()],
  // The Go server embeds this directory.
  build: { outDir: "../server/internal/webui/dist", emptyOutDir: true },
  server: {
    proxy: {
      "/api": server,
      "/files": server,
      "/gateway": { target: server, ws: true },
    },
  },
});
