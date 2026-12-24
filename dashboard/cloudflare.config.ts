import { defineConfig, exports } from "cf/config";
import * as entrypoint from "./src/worker.ts" with { type: "cf-worker" };

export default defineConfig(({ mode }) => ({
  worker: {
    name: "assie-dashboard",
    entrypoint,
    compatibilityDate: "2026-12-17",
    workersDev: true,
    previewUrls: false,
    ...(mode === "development" && { access: { dev: { aud: "dev" } } }),
    exports: {
      Latest: exports.durableObject({ storage: "sqlite" }),
    },
  },
}));
