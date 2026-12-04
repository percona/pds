import { fileURLToPath, URL } from "node:url";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";

export default defineConfig({
  // The prerendered footer and the hydrating client must print the same year,
  // so it is fixed when the build runs rather than read in the browser.
  define: { __BUILD_YEAR__: JSON.stringify(new Date().getFullYear()) },
  plugins: [react()],
  resolve: {
    alias: {
      "@": fileURLToPath(new URL("./src", import.meta.url)),
    },
    // `vitest run` loads this file, not vite.config.ts. The shared reader
    // lives outside this package, so a bare import is resolved from that
    // file and never walks into this package's typescript install.
    dedupe: ["typescript"],
  },
  test: {
    environment: "jsdom",
    globals: false,
    setupFiles: ["./src/test/setup.ts"],
    include: ["src/**/*.test.{ts,tsx}"],
    css: false,
  },
});
