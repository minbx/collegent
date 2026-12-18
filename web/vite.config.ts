import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

// In dev, Vite proxies the API (including the WebSocket) to the Go server.
const target = process.env.API_TARGET ?? "http://localhost:8080";

export default defineConfig({
  plugins: [react()],
  server: {
    port: 5173,
    proxy: { "/api": { target, ws: true, changeOrigin: false } },
  },
});
