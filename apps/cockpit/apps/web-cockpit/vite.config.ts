import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwind from "@tailwindcss/vite";

export default defineConfig({
  base: "./",
  plugins: [react(), tailwind()],
  build: {
    outDir: "../../../../packages/web/webdist",
    sourcemap: false,
    emptyOutDir: true,
  },
});
