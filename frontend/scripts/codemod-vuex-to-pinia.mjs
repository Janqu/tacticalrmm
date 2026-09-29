#!/usr/bin/env node
/**
 * Vuex → Pinia codemod for the tacticalrmm-web frontend.
 *
 * Replaces mechanical Vuex accesses in `this.$store.*` calls and
 * `mapState/mapMutations/mapActions/mapGetters` blocks with direct Pinia
 * usage via the @/stores/* modules.
 *
 * Usage:
 *   node scripts/codemod-vuex-to-pinia.mjs            # dry-run, prints plans
 *   node scripts/codemod-vuex-to-pinia.mjs --apply    # write changes
 *   node scripts/codemod-vuex-to-pinia.mjs --file=path/to/file.vue  # only one file
 *
 * Skips the compat shim itself, the new Pinia stores, and any file in
 * node_modules / dist / .quasar.
 */
import { readFileSync, writeFileSync, readdirSync, statSync } from "node:fs";
import { join, relative } from "node:path";

const ROOT = process.cwd();
const APPLY = process.argv.includes("--apply");
const FILE_FLAG = process.argv.find((a) => a.startsWith("--file="));
const ONLY = FILE_FLAG ? FILE_FLAG.slice("--file=".length) : null;

// ============================================================================
// Mappings
// ============================================================================

// state.X reads → useStore().X (via storeToRefs / direct access in setup())
const STATE_READS = {
  // clients
  tree: "useClientsStore().tree",
  treeReady: "useClientsStore().treeReady",
  selectedTree: "useClientsStore().selectedTree",
  selectedRow: "useClientsStore().selectedRow",
  clientTreeSort: "useClientsStore().clientTreeSort",
  clientTreeSplitter: "useClientsStore().clientTreeSplitter",
  // agents
  agents: "useAgentsStore().agents",
  agentTableLoading: "useAgentsStore().agentTableLoading",
  agentPlatform: "useAgentsStore().agentPlatform",
  agentUrlAction: "useAgentsStore().agentUrlAction",
  agentDblClickAction: "useAgentsStore().agentDblClickAction",
  defaultAgentTblTab: "useAgentsStore().defaultAgentTblTab",
  refreshSummaryTab: "useAgentsStore().refreshSummaryTab",
  // dashboard
  tableHeight: "useDashboardStore().tableHeight",
  tabHeight: "useDashboardStore().tabHeight",
  dash_info_color: "useDashboardStore().dashInfoColor",
  dash_positive_color: "useDashboardStore().dashPositiveColor",
  dash_negative_color: "useDashboardStore().dashNegativeColor",
  dash_warning_color: "useDashboardStore().dashWarningColor",
  // config
  dateFormat: "useConfigStore().dateFormat",
  currentTRMMVersion: "useConfigStore().currentTRMMVersion",
  latestTRMMVersion: "useConfigStore().latestTRMMVersion",
  aiProvider: "useConfigStore().aiProvider",
  run_cmd_placeholder_text: "useConfigStore().runCmdPlaceholderText",
  server_scripts_enabled: "useConfigStore().serverScriptsEnabled",
  web_terminal_enabled: "useConfigStore().webTerminalEnabled",
  sso_enabled: "useConfigStore().ssoEnabled",
  block_local_user_logon: "useConfigStore().blockLocalUserLogon",
  showCommunityScripts: "useConfigStore().showCommunityScripts",
  openAIIntegrationEnabled: "useConfigStore().openAIIntegrationEnabled",
  hosted: "useConfigStore().hosted",
  noCodeSign: "useConfigStore().noCodeSign",
  clearSearchWhenSwitching: "useConfigStore().clearSearchWhenSwitching",
  needrefresh: "useConfigStore().needrefresh",
  tokenExpired: "useConfigStore().tokenExpired",
  // auth store extras (not migrated by default state mapping, but kept here
  // so individual files that touch auth state get rewritten too)
  token: "useAuthStore().token",
};

// getters.X reads → useStore().X
const GETTERS = {
  formatDate: "useConfigStore().formatDate",
  clientTreeSplitterModel: "useClientsStore().clientTreeSplitterModel",
  allClientsSelected: "useClientsStore().allClientsSelected",
  selectedAgentId: "useClientsStore().selectedAgentId",
  showCommunityScripts: "useConfigStore().showCommunityScripts",
};

// commit("X", payload) → call the appropriate Pinia action
// If the Pinia store has a method with the same name, use it; otherwise fall
// back to a direct assignment of the matching state field.
const COMMIT_TO_ACTION = {
  // clients
  setActiveRow: "useClientsStore().setActiveRow",
  setSelectedTree: "useClientsStore().setSelectedTree",
  destroySubTable: "useClientsStore().destroySubTable",
  SET_CLIENT_TREE_SORT: "useClientsStore().clientTreeSort",
  SET_CLIENT_SPLITTER: "useClientsStore().clientTreeSplitter",

  // agents
  setAgentPlatform: "useAgentsStore().setAgentPlatform",
  setDefaultAgentTblTab: "useAgentsStore().setDefaultAgentTblTab",
  setRefreshSummaryTab: "useAgentsStore().refreshSummaryTab",
  setAgents: "useAgentsStore().agents",
  SET_AGENT_DBLCLICK_ACTION: "useAgentsStore().agentDblClickAction",
  SET_URL_ACTION: "useAgentsStore().agentUrlAction",

  // dashboard
  SET_SPLITTER: "useDashboardStore().setSplitter",
  setDashInfoColor: "useDashboardStore().dashInfoColor",
  setDashPositiveColor: "useDashboardStore().dashPositiveColor",
  setDashNegativeColor: "useDashboardStore().dashNegativeColor",
  setDashWarningColor: "useDashboardStore().dashWarningColor",

  // config
  setDateFormat: "useConfigStore().dateFormat",
  setCurrentTRMMVersion: "useConfigStore().currentTRMMVersion",
  setLatestTRMMVersion: "useConfigStore().latestTRMMVersion",
  setAIProvider: "useConfigStore().aiProvider",
  setRunCmdPlaceholders: "useConfigStore().runCmdPlaceholderText",
  setServerScriptsEnabled: "useConfigStore().serverScriptsEnabled",
  setWebTerminalEnabled: "useConfigStore().webTerminalEnabled",
  setSSOEnabled: "useConfigStore().ssoEnabled",
  setBlockLocalUserLogon: "useConfigStore().blockLocalUserLogon",
  setOpenAIIntegrationStatus: "useConfigStore().openAIIntegrationEnabled",
  setClearSearchWhenSwitching: "useConfigStore().clearSearchWhenSwitching",
  SET_HOSTED: "useConfigStore().hosted",
  SET_REFRESH_NEEDED: "useConfigStore().needrefresh",
  SET_TOKEN_EXPIRED: "useConfigStore().tokenExpired",

  // showCommunityScripts: prefer the action (which also persists to backend)
  // but treat as a state set if no action is desired.
  setShowCommunityScripts: "useConfigStore().showCommunityScripts",
};

// dispatch("X", payload) → call the appropriate Pinia action
const DISPATCH_TO_ACTION = {
  loadTree: "useClientsStore().loadTree",
  setClientTreeSplitter: "useClientsStore().setClientTreeSplitter",
  loadAgents: "useAgentsStore().loadAgents",
  refreshDashboard: "useConfigStore().refreshDashboard",
  getDashInfo: "useConfigStore().getDashInfo",
  setShowCommunityScripts: "useConfigStore().setShowCommunityScripts",
  checkVer: "useConfigStore().checkVer",
  reload: "useConfigStore().reload",
};

// Which stores need to be imported
const STORE_TO_IMPORT = {
  clients: "useClientsStore",
  agents: "useAgentsStore",
  dashboard: "useDashboardStore",
  config: "useConfigStore",
};

function storeKeyFromReplacement(target) {
  // "useClientsStore().tree" → "clients"
  // "useDashboardStore().setSplitter" → "dashboard"
  const m = target.match(/use([A-Z][a-z]+)Store/);
  if (!m) return null;
  return m[1].toLowerCase();
}

// Tracks which stores each file actually needs
function detectStoresUsed(text) {
  const stores = new Set();
  const addFromTarget = (target) => {
    const k = storeKeyFromReplacement(target);
    if (k) stores.add(k);
  };

  for (const k of Object.keys(STATE_READS)) {
    const re = new RegExp(
      `(?:this\\.\\$store|(?<!\\w)store)\\.state\\.${k.replace(/[.*+?^${}()|[\\]\\\\]/g, "\\\\$&")}\\b`,
    );
    if (re.test(text)) addFromTarget(STATE_READS[k]);
  }
  for (const k of Object.keys(GETTERS)) {
    const re = new RegExp(
      `(?:this\\.\\$store|(?<!\\w)store)\\.getters\\.${k.replace(/[.*+?^${}()|[\\]\\\\]/g, "\\\\$&")}\\b`,
    );
    if (re.test(text)) addFromTarget(GETTERS[k]);
  }
  for (const k of Object.keys(COMMIT_TO_ACTION)) {
    const re = new RegExp(
      `(?:this\\.\\$store|(?<!\\w)store)\\.commit\\(\\s*["']${k.replace(/[.*+?^${}()|[\\]\\\\]/g, "\\\\$&")}["']`,
    );
    if (re.test(text)) addFromTarget(COMMIT_TO_ACTION[k]);
  }
  for (const k of Object.keys(DISPATCH_TO_ACTION)) {
    const re = new RegExp(
      `(?:this\\.\\$store|(?<!\\w)store)\\.dispatch\\(\\s*["']${k.replace(/[.*+?^${}()|[\\]\\\\]/g, "\\\\$&")}["']`,
    );
    if (re.test(text)) addFromTarget(DISPATCH_TO_ACTION[k]);
  }
  return stores;
}

// ============================================================================
// Transformations
// ============================================================================

/**
 * Replace `this.$store.state.X` (and inside template expressions of `<template>`,
 * which actually don't apply because template uses `state.X` not `this.$store`)
 */
function rewriteStateReads(text, prefix = "this\\.\\$store\\.state\\.") {
  let out = text;
  for (const [key, replacement] of Object.entries(STATE_READS)) {
    const pattern = new RegExp(
      `${prefix}${key.replace(/[.*+?^${}()|[\\]\\\\]/g, "\\\\$&")}\\b`,
      "g",
    );
    out = out.replace(pattern, replacement);
  }
  return out;
}

function rewriteGetters(text, prefix = "this\\.\\$store\\.getters\\.") {
  let out = text;
  for (const [key, replacement] of Object.entries(GETTERS)) {
    const pattern = new RegExp(
      `${prefix}${key.replace(/[.*+?^${}()|[\\]\\\\]/g, "\\\\$&")}\\b`,
      "g",
    );
    out = out.replace(pattern, replacement);
  }
  return out;
}

/**
 * Replace `this.$store.commit("X", payload)` with `REPLACEMENT(payload)`.
 * For commits that map to plain state assignments (e.g. `setAgents` →
 * `useAgentsStore().agents = payload`), we render `REPLACEMENT = payload`.
 */
function rewriteCommits(text, prefix = "this\\.\\$store\\.commit") {
  let out = text;
  for (const [name, target] of Object.entries(COMMIT_TO_ACTION)) {
    const escaped = name.replace(/[.*+?^${}()|[\\]\\\\]/g, "\\\\$&");
    // Match: this.$store.commit("X", <payload>) or ("X")
    const reFull = new RegExp(
      `${prefix}\\(\\s*["']${escaped}["']\\s*,\\s*([\\s\\S]+?)\\s*,?\\s*\\)`,
      "g",
    );
    const reNoArg = new RegExp(
      `${prefix}\\(\\s*["']${escaped}["']\\s*\\)`,
      "g",
    );

    // Decide: function call vs assignment
    // Heuristic: if the target store has a method named after the commit's
    // camelCase variant, treat as method; else assignment.
    const tail = target.split(".").pop();
    const looksLikeAssignment =
      // explicit signal: state keys that are direct assignments
      tail &&
      [
        "tree",
        "agents",
        "selectedTree",
        "selectedRow",
        "clientTreeSort",
        "clientTreeSplitter",
        "agentTableLoading",
        "agentPlatform",
        "agentUrlAction",
        "agentDblClickAction",
        "defaultAgentTblTab",
        "refreshSummaryTab",
        "tableHeight",
        "tabHeight",
        "dashInfoColor",
        "dashPositiveColor",
        "dashNegativeColor",
        "dashWarningColor",
        "dateFormat",
        "currentTRMMVersion",
        "latestTRMMVersion",
        "aiProvider",
        "runCmdPlaceholderText",
        "serverScriptsEnabled",
        "webTerminalEnabled",
        "ssoEnabled",
        "blockLocalUserLogon",
        "showCommunityScripts",
        "openAIIntegrationEnabled",
        "hosted",
        "clearSearchWhenSwitching",
        "needrefresh",
        "tokenExpired",
      ].includes(tail);

    out = out.replace(reFull, (_match, payload) => {
      return looksLikeAssignment
        ? `${target} = ${payload}`
        : `${target}(${payload})`;
    });
    out = out.replace(reNoArg, (_match) => {
      return looksLikeAssignment ? `${target} = undefined` : `${target}()`;
    });
  }
  return out;
}

function rewriteDispatches(text, prefix = "this\\.\\$store\\.dispatch") {
  let out = text;
  for (const [name, target] of Object.entries(DISPATCH_TO_ACTION)) {
    const escaped = name.replace(/[.*+?^${}()|[\\]\\\\]/g, "\\\\$&");
    const reFull = new RegExp(
      `${prefix}\\(\\s*["']${escaped}["']\\s*,\\s*([\\s\\S]+?)\\s*,?\\s*\\)`,
      "g",
    );
    const reNoArg = new RegExp(
      `${prefix}\\(\\s*["']${escaped}["']\\s*\\)`,
      "g",
    );
    out = out.replace(reFull, (_m, payload) => `${target}(${payload})`);
    out = out.replace(reNoArg, () => `${target}()`);
  }
  return out;
}

function rewriteMapHelpers(text) {
  // Translate `import { mapState } from "vuex"` to pinia
  let out = text.replace(
    /^import\s*\{\s*mapState\s*\}\s*from\s*["']vuex["'];?/m,
    'import { mapState as piniaMapState } from "pinia";',
  );
  out = out.replace(
    /^import\s*\{\s*(useStore\s*,\s*)?mapState\s*\}\s*from\s*["']vuex["'];?/m,
    (_m, useStorePart) => {
      const storeImport = useStorePart
        ? 'import { mapState as piniaMapState } from "pinia";\nimport { useStore as _unusedUseStore } from "vuex";'
        : 'import { mapState as piniaMapState } from "pinia";';
      return storeImport;
    },
  );

  // mapState([...]) → piniaMapState(useStore, [...])
  // We only handle the array form here; object form is rare and better done by hand.
  out = out.replace(
    /\.\.\.mapState\(\[([\s\S]+?)\]\)/g,
    (_m, list) => {
      // list is the raw content between brackets
      const parsed = [];
      for (const m of list.matchAll(/"([^"]+)"/g)) {
        parsed.push(m[1]);
      }
      // Group parsed keys by which store they belong to.
      const groups = new Map();
      for (const k of parsed) {
        const target = STATE_READS[k];
        if (!target) continue;
        const storeName = storeKeyFromReplacement(target);
        if (!storeName) continue;
        const camel = k.replace(/_([a-z])/g, (_, c) => c.toUpperCase());
        const arr = groups.get(storeName) ?? [];
        arr.push(`"${camel}"`);
        groups.set(storeName, arr);
      }
      if (groups.size === 0) return _m;
      return [...groups.entries()]
        .map(([name, keys]) => {
          const storeIdent = STORE_TO_IMPORT[name];
          return `...piniaMapState(${storeIdent}, [${keys.join(", ")}])`;
        })
        .join(", ");
    },
  );

  // mapState({ key: "name" })  → piniaMapState(useStore, { key: "name" })
  out = out.replace(
    /\.\.\.mapState\(\{\s*([\s\S]+?)\s*\}\)/g,
    (_m, body) => {
      // Try to extract simple key: "name" entries
      const lines = body.split(",").map((s) => s.trim()).filter(Boolean);
      const groups = new Map();
      for (const line of lines) {
        const m = line.match(/^(\w+)\s*:\s*"([^"]+)"\s*$/);
        if (!m) continue;
        const [, localKey, stateKey] = m;
        const target = STATE_READS[stateKey];
        if (!target) continue;
        const storeName = storeKeyFromReplacement(target);
        if (!storeName) continue;
        const arr = groups.get(storeName) ?? [];
        arr.push(`"${stateKey}": "${localKey}"`);
        groups.set(storeName, arr);
      }
      if (groups.size === 0) return _m;
      return [...groups.entries()]
        .map(([n, entries]) => {
          const storeIdent = STORE_TO_IMPORT[n];
          return `...piniaMapState(${storeIdent}, { ${entries.join(", ")} })`;
        })
        .join(", ");
    },
  );

  return out;
}

/**
 * Detect files that do `const store = useStore()` and rewrite all `store.state.X`,
 * `store.getters.X`, `store.commit(...)`, `store.dispatch(...)` calls in them.
 */
function rewriteAliasedStore(text) {
  // Only proceed if the file uses the alias
  if (!/\bstore\s*=\s*useStore\s*\(/.test(text)) return text;

  // Use a regex that matches `store.X` only when not preceded by a word char.
  let out = rewriteStateReads(text, "(?<!\\w)store\\.state\\.");
  out = rewriteGetters(out, "(?<!\\w)store\\.getters\\.");
  out = rewriteCommits(out, "(?<!\\w)store\\.commit");
  out = rewriteDispatches(out, "(?<!\\w)store\\.dispatch");

  // Strip the now-unused useStore import + the local binding.
  out = out.replace(
    /^import\s*\{\s*useStore\s*\}\s*from\s*["']vuex["'];?\s*\n/m,
    "",
  );
  // Replace `const store = useStore();` with empty line (remove binding entirely).
  out = out.replace(/^\s*const\s+store\s*=\s*useStore\s*\(\s*\)\s*;?\s*\n/m, "");
  out = out.replace(
    /^\s*const\s+store\s*=\s*useStore\s*\(\s*\)\s*;?\s*\n/m,
    "",
  );

  return out;
}

/**
 * Insert Pinia imports after the last existing complete `import ... from "...";`
 * statement in the file. If the file has no script setup, find the `<script>`
 * block and add the imports after its imports.
 */
function injectPiniaImports(text, storesUsed) {
  if (storesUsed.size === 0) return text;

  // Skip if imports are already present
  const importLine = `import { ${[...storesUsed].map((s) => STORE_TO_IMPORT[s]).join(", ")} } from "@/stores";`;
  if (text.includes(importLine)) return text;

  // Find the last *complete* import statement (ends with `;` or closing `}`).
  const lines = text.split("\n");
  let lastImportIdx = -1;
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i].trimEnd();
    if (!/^import\s/.test(line)) continue;
    // Walk forward to find the closing `;` (accounting for multi-line)
    let end = i;
    let depth = 0;
    for (let j = i; j < lines.length; j++) {
      const l = lines[j];
      for (const ch of l) {
        if (ch === "{") depth++;
        else if (ch === "}") depth--;
      }
      if (l.includes(";") && depth === 0) {
        end = j;
        break;
      }
    }
    lastImportIdx = end;
    i = end;
  }

  // Skip if the file already imports from '@/stores' individually — we'll just
  // add the missing stores.
  const existingStores = new Set();
  for (const line of lines) {
    const m = line.match(/import\s*\{([^}]+)\}\s*from\s*["']@\/stores["']/);
    if (m) {
      for (const ident of m[1].split(",")) {
        const trimmed = ident.trim();
        if (trimmed) existingStores.add(trimmed);
      }
    }
  }
  const needed = [...storesUsed]
    .map((s) => STORE_TO_IMPORT[s])
    .filter((imp) => !existingStores.has(imp));
  if (needed.length === 0) return text;

  const addition = `import { ${needed.join(", ")} } from "@/stores";`;
  void importLine; // silence unused

  if (lastImportIdx >= 0) {
    lines.splice(lastImportIdx + 1, 0, addition);
  } else {
    // No imports at all — insert at top (after <script> opening if present)
    const scriptIdx = lines.findIndex((l) => /<script[\s>]/.test(l));
    if (scriptIdx >= 0) {
      lines.splice(scriptIdx + 1, 0, addition);
    } else {
      lines.unshift(addition);
    }
  }
  return lines.join("\n");
}

// ============================================================================
// File walking
// ============================================================================

function walk(dir, files = []) {
  for (const entry of readdirSync(dir)) {
    const p = join(dir, entry);
    const st = statSync(p);
    if (st.isDirectory()) {
      if (
        entry === "node_modules" ||
        entry === "dist" ||
        entry === ".quasar" ||
        entry === "scripts"
      ) {
        continue;
      }
      walk(p, files);
    } else if (/\.(vue|ts|js)$/.test(entry)) {
      // Skip the codemod itself and Pinia stores
      if (p.includes("/store/index.") || p.includes("/stores/")) continue;
      files.push(p);
    }
  }
  return files;
}

function processFile(file) {
  const original = readFileSync(file, "utf8");

  // Only touch files that actually use the Vuex instance
  if (
    !/this\.\$store\.|useStore\(\)/.test(original) &&
    !/mapState|mapMutations|mapActions|mapGetters/.test(original)
  ) {
    return { changed: false };
  }

  let text = original;
  const storesUsed = detectStoresUsed(text);

  text = rewriteStateReads(text);
  text = rewriteGetters(text);
  text = rewriteCommits(text);
  text = rewriteDispatches(text);
  text = rewriteMapHelpers(text);
  text = rewriteAliasedStore(text);
  text = injectPiniaImports(text, storesUsed);

  // Final pass: remove leftover `useStore()` / `useStore` from Vuex that was
  // imported but no longer needed.
  text = text.replace(
    /^import\s*\{\s*useStore\s*\}\s*from\s*["']vuex["'];?\s*\n/m,
    "",
  );

  if (text !== original) {
    if (APPLY) writeFileSync(file, text);
    return {
      changed: true,
      storesUsed: [...storesUsed],
    };
  }
  return { changed: false };
}

// ============================================================================
// Main
// ============================================================================

const files = ONLY ? [ONLY] : walk(join(ROOT, "src"));
let modified = 0;
let skipped = 0;

for (const file of files) {
  try {
    const res = processFile(file);
    if (res.changed) {
      modified++;
      console.log(`${APPLY ? "✓" : "·"} ${relative(ROOT, file)}  → ${res.storesUsed?.join(", ") || ""}`);
    } else {
      skipped++;
    }
  } catch (e) {
    console.error(`✗ ${relative(ROOT, file)}: ${e.message}`);
  }
}

console.log(
  `\n${APPLY ? "Applied" : "Dry-run"} — ${modified} file(s) would change, ${skipped} skipped.`,
);
console.log(`Run with --apply to write them.`);