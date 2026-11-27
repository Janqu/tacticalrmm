import path from "node:path";
import { fileURLToPath } from "node:url";
import { createRequire } from "node:module";
import { writeFileSync } from "node:fs";

const root = path.dirname(fileURLToPath(import.meta.url));
const web = process.env.QDT_WEB_ROOT || path.resolve(root, "../../../../../tacticalrmm-web");
const requireWeb = createRequire(path.join(web, "package.json"));
const { defineConfig } = await import(requireWeb.resolve("vite"));
const { default: vue } = await import(requireWeb.resolve("@vitejs/plugin-vue"));

export default defineConfig({
  root,
  base: "/remote-background/",
  publicDir: false,
  plugins: [
    {
      name: "remote-background-dependencies",
      enforce: "pre",
      resolveId(id, importer) {
        if (importer?.startsWith(root) && id.startsWith("@fontsource-variable/")) {
          return requireWeb.resolve(id);
        }
      },
      generateBundle(_, bundle) {
        const modules = [...new Set(Object.values(bundle).filter(item => item.type === "chunk")
          .flatMap(item => Object.entries(item.modules).filter(([, info]) => info.renderedLength > 0).map(([id]) => id)))];
        const otherViews = modules.filter(id => id.includes("/src/views/") && !id.endsWith("/RemoteBackground.vue"));
        if (otherViews.length) throw new Error(`Unrelated views in release: ${otherViews.join(", ")}`);
        writeFileSync(process.env.QDT_RB_MODULES || "/private/tmp/qdt-rb-release-modules.json", JSON.stringify(modules, null, 2));
      },
    },
    vue(),
  ],
  resolve: { alias: [
    { find: "vue", replacement: path.join(web, "node_modules/vue/dist/vue.runtime.esm-bundler.js") },
    { find: "vue-router", replacement: path.join(web, "node_modules/vue-router/dist/vue-router.mjs") },
    { find: "pinia", replacement: path.join(web, "node_modules/pinia/dist/pinia.mjs") },
    { find: /^@\/router(?:\/index(?:\.js)?)?$/, replacement: path.join(root, "router.mjs") },
    { find: "@", replacement: path.join(web, "src") },
    { find: "src", replacement: path.join(web, "src") },
  ] },
  css: { postcss: web, preprocessorOptions: { sass: {
    loadPaths: [path.join(web, "src/css")], additionalData: '@use "quasar.variables.sass" as *;',
  } } },
  build: { target: "es2022", outDir: process.env.QDT_RB_DIST || "/private/tmp/qdt-rb-isolated-dist", emptyOutDir: false },
  define: { "process.env": JSON.stringify({ NODE_ENV: "production", VUE_ROUTER_MODE: "history", VUE_ROUTER_BASE: "" }) },
});
