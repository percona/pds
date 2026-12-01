import { fileURLToPath, URL } from "node:url";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";
import { osanoEssential } from "./src/lib/osano-essential";

export default defineConfig({
  // The prerendered footer and the hydrating client must print the same year,
  // so it is fixed when the build runs rather than read in the browser.
  define: { __BUILD_YEAR__: JSON.stringify(new Date().getFullYear()) },
  plugins: [react(), tailwindcss(), osanoEssential()],
  resolve: {
    alias: {
      "@": fileURLToPath(new URL("./src", import.meta.url)),
      // The shared reader lives outside this package. Node would walk up from
      // that file and miss this package's typescript install.
      typescript: fileURLToPath(
        new URL("./node_modules/typescript/lib/typescript.js", import.meta.url),
      ),
    },
  },
});
