import { cloudflare } from "@cloudflare/vite-plugin";
import { build, defineConfig, type Plugin } from "vite";

const ID = "virtual:client";
const TYPES = { ".js": "text/javascript; charset=utf-8", ".css": "text/css; charset=utf-8" };

function client(): Plugin {
  return {
    name: "client",
    resolveId: (id) => (id === ID ? `\0${ID}` : undefined),
    async load(id) {
      if (id !== `\0${ID}`) return;
      const result = await build({
        configFile: false,
        logLevel: "warn",
        oxc: { jsx: { runtime: "automatic", development: false } },
        define: { "process.env.NODE_ENV": '"production"' },
        build: {
          write: false,
          rolldownOptions: {
            input: "src/client.tsx",
            output: {
              entryFileNames: "client-[hash].js",
              assetFileNames: "client-[hash][extname]",
              codeSplitting: false,
            },
          },
        },
      });
      if (Array.isArray(result) || !("output" in result))
        throw new Error("unexpected build result");
      const files = result.output.map((file) => {
        const type = Object.entries(TYPES).find(([ext]) => file.fileName.endsWith(ext))?.[1];
        if (!type) throw new Error(`unexpected file: ${file.fileName}`);
        if (file.type === "chunk") {
          for (const module of file.moduleIds) {
            if (!module.includes("node_modules") && !module.startsWith("\0"))
              this.addWatchFile(module);
          }
        }
        return {
          path: `/${file.fileName}`,
          type,
          body: file.type === "chunk" ? file.code : String(file.source),
        };
      });
      return `export default ${JSON.stringify(files)}`;
    },
  };
}

export default defineConfig({ plugins: [client(), cloudflare()] });
