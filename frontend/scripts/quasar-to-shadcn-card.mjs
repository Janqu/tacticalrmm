#!/usr/bin/env node
/**
 * Quasar → shadcn-vue codemod for q-card.
 *
 * Replaces the Quasar `q-card` building block with the shadcn-vue `<Card>`
 * component across every `.vue` file under `src/`. Does NOT touch
 * `src/components/ui/` (the library itself).
 *
 *   <q-card>                           →  <Card>
 *   </q-card>                          →  </Card>
 *   <q-card />                         →  <Card />
 *
 * Attribute handling:
 *   - Drop: `flat`, `bordered`, `square`, `dark`, `light` (no-ops for Card)
 *   - Preserve: `class`, `style`, `:style`, `:class`, `v-if`, `v-for`, `key`,
 *     `ref`, event handlers, etc.
 *   - Inside `class` / `:class` string-literal values, transform Quasar
 *     spacing tokens (`q-mt-md` → `mt-4`, `q-pa-sm` → `p-2`, etc.) using
 *     the same SIZE_MAP as scripts/quasar-to-tailwind-spacing.mjs.
 *
 * Imports:
 *   - For <script setup>: `import Card from "@/components/ui/Card.vue";`
 *     and `import CardContent from "@/components/ui/CardContent.vue";`
 *   - For Options API: same imports + register Card + CardContent in
 *     the `components: { ... }` block.
 *
 * Subagent J handles `<q-card-section>` and `<q-card-actions>` migration;
 * those tags are deliberately left untouched here so this codemod and
 * Subagent J's commit can land independently.
 *
 * Usage:
 *   node scripts/quasar-to-shadcn-card.mjs            # dry-run, prints plans
 *   node scripts/quasar-to-shadcn-card.mjs --apply    # write changes
 */
import { readFileSync, writeFileSync, readdirSync, statSync } from "node:fs";
import { join, relative } from "node:path";

const ROOT = process.cwd();
const APPLY = process.argv.includes("--apply");

const CARD_PATH = "@/components/ui/Card.vue";
const CARD_CONTENT_PATH = "@/components/ui/CardContent.vue";
const CARD_IMPORT = `import Card from "${CARD_PATH}";`;
const CARD_CONTENT_IMPORT = `import CardContent from "${CARD_CONTENT_PATH}";`;

// ----------------------------------------------------------------------------
// File walking
// ----------------------------------------------------------------------------

function walk(dir, files = []) {
  for (const entry of readdirSync(dir)) {
    // Only skip when the relative path matches exactly — we still want to
    // descend into `src/components/scripts/` etc. We resolve against ROOT
    // so the codemod's own `scripts/` dir is excluded (it lives at
    // <repo>/scripts/, not under src/).
    const p = join(dir, entry);
    const rel = relative(ROOT, p);
    if (
      entry === "node_modules" ||
      entry === "dist" ||
      entry === ".quasar" ||
      rel === "scripts"
    ) {
      continue;
    }
    const st = statSync(p);
    if (st.isDirectory()) {
      walk(p, files);
    } else if (/\.vue$/.test(entry)) {
      files.push(p);
    }
  }
  return files;
}

// ----------------------------------------------------------------------------
// Quasar spacing → Tailwind (same SIZE_MAP as
// scripts/quasar-to-tailwind-spacing.mjs so spacing stays consistent)
// ----------------------------------------------------------------------------

const SIZE_MAP = {
  none: "0",
  xs: "1",
  sm: "2",
  md: "4",
  lg: "6",
  xl: "12",
};
const SIZE_KEYS = Object.keys(SIZE_MAP).join("|");

function transformSpacingToken(token) {
  if (!token || !token.startsWith("q-")) return token;

  const pmMatch = token.match(
    new RegExp(`^q-([pm])([a-z])-(${SIZE_KEYS})$`),
  );
  if (pmMatch) {
    const [, pm, side, size] = pmMatch;
    const num = SIZE_MAP[size];
    const sideSuffix = side === "a" ? "" : side;
    return `${pm}${sideSuffix}-${num}`;
  }

  const pmNumMatch = token.match(/^q-([pm])([a-z])-(\d+)$/);
  if (pmNumMatch) {
    const [, pm, side, num] = pmNumMatch;
    const sideSuffix = side === "a" ? "" : side;
    return `${pm}${sideSuffix}-${num}`;
  }

  const gutterMatch = token.match(
    new RegExp(`^q-(?:(col|row)-)?gutter(-([xy]))?-(${SIZE_KEYS})$`),
  );
  if (gutterMatch) {
    const [, , , axis, size] = gutterMatch;
    const num = SIZE_MAP[size];
    return axis ? `gap-${axis}-${num}` : `gap-${num}`;
  }

  return token;
}

function transformClassString(value) {
  const tokens = value.split(/\s+/);
  const out = new Array(tokens.length);
  for (let i = 0; i < tokens.length; i++) {
    out[i] = transformSpacingToken(tokens[i]);
  }
  return out.filter(Boolean).join(" ");
}

// ----------------------------------------------------------------------------
// HTML comment blanking (preserve byte offsets; defensive — q-card rarely
// shows up in comments, but no reason to crash if it does)
// ----------------------------------------------------------------------------

function blankOutComments(text) {
  return text.replace(/<!--[\s\S]*?-->/g, (m) => " ".repeat(m.length));
}

// ----------------------------------------------------------------------------
// Tag attribute parsing
// ----------------------------------------------------------------------------

/**
 * Find the closing `>` of a tag that starts at `start` (where `start` points
 * at `<`). Handles attribute values with quoted strings.
 */
function findTagEnd(text, start) {
  let i = start + 1;
  while (i < text.length && /[a-zA-Z0-9-]/.test(text[i])) i++;
  let inSingle = false;
  let inDouble = false;
  while (i < text.length) {
    const c = text[i];
    if (c === "'" && !inDouble) inSingle = !inSingle;
    else if (c === '"' && !inSingle) inDouble = !inDouble;
    else if (c === ">" && !inSingle && !inDouble) return i;
    i++;
  }
  return -1;
}

/**
 * Parse attributes from a string like ` v-if="x" class="foo bar" vertical`.
 * Returns an array of `{ name, value, raw }` objects. `value` is undefined
 * for boolean attributes, otherwise a string (with quotes stripped).
 */
function parseAttrs(attrStr) {
  const attrs = [];
  let i = 0;
  const n = attrStr.length;
  while (i < n) {
    while (i < n && /\s/.test(attrStr[i])) i++;
    if (i >= n) break;
    const nameStart = i;
    while (i < n && !/[\s=>/]/.test(attrStr[i])) i++;
    const name = attrStr.substring(nameStart, i);
    if (!name) break;
    while (i < n && /\s/.test(attrStr[i])) i++;
    let value;
    if (i < n && attrStr[i] === "=") {
      i++;
      while (i < n && /\s/.test(attrStr[i])) i++;
      if (i < n && (attrStr[i] === '"' || attrStr[i] === "'")) {
        const quote = attrStr[i];
        i++;
        const valStart = i;
        while (i < n && attrStr[i] !== quote) i++;
        value = attrStr.substring(valStart, i);
        if (i < n) i++;
      } else {
        const valStart = i;
        while (i < n && !/[\s>]/.test(attrStr[i])) i++;
        value = attrStr.substring(valStart, i);
      }
    }
    attrs.push({ name, value, raw: attrStr.substring(nameStart, i) });
  }
  return attrs;
}

// Attributes that are no-ops for shadcn-vue's `<Card>` and must be removed.
const DROP_ATTRS = new Set(["flat", "bordered", "square", "dark", "light"]);

function rewriteCardAttrs(attrs) {
  const out = [];
  for (const a of attrs) {
    if (DROP_ATTRS.has(a.name)) continue;
    if (a.name === "class") {
      const newValue = transformClassString(a.value || "");
      out.push(`class="${newValue}"`);
      continue;
    }
    if (a.name === ":class") {
      // String literal value → transform spacing tokens.
      // Array / object value → leave untouched.
      const raw = a.value || "";
      const trimmed = raw.trim();
      if (
        (trimmed.startsWith('"') && trimmed.endsWith('"')) ||
        (trimmed.startsWith("'") && trimmed.endsWith("'"))
      ) {
        const inner = trimmed.slice(1, -1);
        const newInner = transformClassString(inner);
        out.push(`:class="${newInner}"`);
      } else {
        out.push(a.raw);
      }
      continue;
    }
    out.push(a.raw);
  }
  return out.join(" ");
}

// ----------------------------------------------------------------------------
// q-card → Card tag rewrites
// ----------------------------------------------------------------------------

function transformCards(text) {
  let out = text;
  let i = 0;
  let opens = 0;
  let closes = 0;
  let selfCloses = 0;

  while (i < out.length) {
    // Find the next `</q-card` or `<q-card` occurrence.
    const closeIdx = out.indexOf("</q-card", i);
    const openIdx = out.indexOf("<q-card", i);

    // Decide which to handle first based on whichever is earlier.
    let idx;
    let kind;
    if (closeIdx >= 0 && (openIdx < 0 || closeIdx < openIdx)) {
      idx = closeIdx;
      kind = "close";
    } else if (openIdx >= 0) {
      idx = openIdx;
      kind = "open";
    } else {
      break;
    }

    if (kind === "close") {
      // Verify it's actually `</q-card>` (not e.g. `</q-card-section>`).
      let j = idx + 8;
      while (j < out.length && /\s/.test(out[j])) j++;
      if (out[j] === ">") {
        const replacement = "</Card>";
        out = out.substring(0, idx) + replacement + out.substring(j + 1);
        closes++;
        i = idx + replacement.length;
        continue;
      }
      // Malformed or longer tag; advance past the `</q-card` prefix and
      // keep searching.
      i = idx + 8;
      continue;
    }

    // Opening tag path — skip `<q-card-something>` (e.g. `<q-card-section>`,
    // `<q-card-actions>`).
    const nextCh = out[idx + 7];
    if (nextCh !== undefined && /[a-zA-Z-]/.test(nextCh)) {
      i = idx + 7;
      continue;
    }

    const tagEnd = findTagEnd(out, idx);
    if (tagEnd < 0) break;
    const tagStr = out.substring(idx, tagEnd + 1);
    const isSelfClosing = tagStr.endsWith("/>");

    // Slice out the attribute portion. The opening `<q-card` is 7 chars;
    // strip the trailing `>` (or `/>`) when computing the attribute string.
    const attrEnd = isSelfClosing ? tagEnd - 1 : tagEnd;
    const attrSlice = tagStr.slice(7, attrEnd - idx);

    let replacement;
    if (isSelfClosing) {
      // `<q-card />` or `<q-card attrs />`
      const attrs = attrSlice.trim() ? parseAttrs(attrSlice.trim()) : [];
      const newAttrs = rewriteCardAttrs(attrs);
      replacement =
        "<Card" + (newAttrs ? " " + newAttrs : "") + " />";
      out = out.substring(0, idx) + replacement + out.substring(tagEnd + 1);
      selfCloses++;
      i = idx + replacement.length;
      continue;
    }

    // Opening tag (paired). Parse attrs, rewrite, emit `<Card ...>`.
    if (attrSlice.trim()) {
      const attrs = parseAttrs(attrSlice.trim());
      const newAttrs = rewriteCardAttrs(attrs);
      replacement = "<Card" + (newAttrs ? " " + newAttrs : "") + ">";
    } else {
      replacement = "<Card>";
    }
    out = out.substring(0, idx) + replacement + out.substring(tagEnd + 1);
    opens++;
    i = idx + replacement.length;
  }

  return { text: out, opens, closes, selfCloses };
}

// ----------------------------------------------------------------------------
// Script region detection + import injection
// ----------------------------------------------------------------------------

function findScriptRegion(text) {
  const openMatch = text.match(/<script(\s[^>]*)?>/);
  if (!openMatch) return null;
  const openStart = openMatch.index;
  const openEnd = openStart + openMatch[0].length;
  const closeIdx = text.indexOf("</script>", openEnd);
  if (closeIdx < 0) return null;
  return {
    start: openStart,
    end: closeIdx,
    openEnd,
    closeStart: closeIdx,
    openTag: openMatch[0],
    body: text.substring(openEnd, closeIdx),
  };
}

function isScriptSetup(scriptOpenTag) {
  return /\bsetup\b/.test(scriptOpenTag);
}

function findComponentsBlock(scriptBody) {
  const re = /components\s*:\s*\{/g;
  const m = re.exec(scriptBody);
  if (!m) return null;
  const openIdx = m.index + m[0].length - 1;
  let depth = 1;
  let i = openIdx + 1;
  while (i < scriptBody.length && depth > 0) {
    const c = scriptBody[i];
    if (c === "{") depth++;
    else if (c === "}") depth--;
    else if (c === '"' || c === "'" || c === "`") {
      const quote = c;
      i++;
      while (i < scriptBody.length && scriptBody[i] !== quote) {
        if (scriptBody[i] === "\\") i++;
        i++;
      }
    }
    i++;
  }
  if (depth !== 0) return null;
  return { start: openIdx, end: i };
}

function hasImport(scriptBody, symbol) {
  // Match `import Card from "..."` or `import { Card } from "..."`. Be
  // liberal: any of those forms counts as already-imported.
  const re = new RegExp(
    `import\\s+(?:\\{[^}]*\\b${symbol}\\b[^}]*\\}|${symbol})\\s+from\\s+["'][^"']+["']`,
  );
  return re.test(scriptBody);
}

function injectImportIntoScriptSetup(scriptBody, importLine) {
  const lines = scriptBody.split("\n");
  let lastImportIdx = -1;
  for (let i = 0; i < lines.length; i++) {
    const trimmed = lines[i].trim();
    if (!trimmed.startsWith("import ")) continue;
    let end = i;
    let depth = 0;
    for (let j = i; j < lines.length; j++) {
      for (const ch of lines[j]) {
        if (ch === "{") depth++;
        else if (ch === "}") depth--;
      }
      if (lines[j].includes(";") && depth === 0) {
        end = j;
        break;
      }
    }
    lastImportIdx = end;
    i = end;
  }
  if (lastImportIdx >= 0) {
    lines.splice(lastImportIdx + 1, 0, importLine);
  } else {
    lines.unshift(importLine);
  }
  return lines.join("\n");
}

function injectIntoOptionsComponents(scriptBody, symbol) {
  const block = findComponentsBlock(scriptBody);
  if (!block) {
    const exportIdx = scriptBody.indexOf("export default {");
    if (exportIdx < 0) return scriptBody;
    const openBrace = exportIdx + "export default {".length - 1;
    return (
      scriptBody.substring(0, openBrace + 1) +
      `\n  components: {\n    ${symbol},\n  },` +
      scriptBody.substring(openBrace + 1)
    );
  }
  const inside = scriptBody.substring(block.start + 1, block.end - 1);
  // If symbol already registered, skip.
  if (new RegExp(`\\b${symbol}\\b`).test(inside)) return scriptBody;
  const trimmed = inside.trimStart();
  const leadingWs = inside.substring(0, inside.length - trimmed.length);
  const newBody =
    scriptBody.substring(0, block.start + 1) +
    `\n${leadingWs}${symbol},` +
    scriptBody.substring(block.start + 1);
  return newBody;
}

function injectImports(text, scriptRegion, opts) {
  let body = scriptRegion.body;
  const setup = isScriptSetup(scriptRegion.openTag);
  const syms = [];
  if (opts.card) syms.push({ symbol: "Card", importLine: CARD_IMPORT });
  if (opts.cardContent) syms.push({ symbol: "CardContent", importLine: CARD_CONTENT_IMPORT });

  for (const { symbol, importLine } of syms) {
    if (hasImport(body, symbol)) continue;
    body = injectImportIntoScriptSetup(body, importLine);
    if (!setup) {
      body = injectIntoOptionsComponents(body, symbol);
    }
  }

  return (
    text.substring(0, scriptRegion.openEnd) +
    body +
    text.substring(scriptRegion.closeStart)
  );
}

// ----------------------------------------------------------------------------
// Per-file processing
// ----------------------------------------------------------------------------

function processFile(file) {
  const original = readFileSync(file, "utf8");

  if (!/<q-card\b/.test(original)) {
    return { changed: false, opens: 0, closes: 0, selfCloses: 0 };
  }

  // Only run inside template + comments-blanked source. The rewrite is a
  // string-level pass that handles `<q-card>` regardless of where in the
  // file it appears (templates, scripts, style — anywhere), but Quasar
  // cards only appear in templates in practice.
  const blanked = blankOutComments(original);
  const { text: rewrote, opens, closes, selfCloses } = transformCards(blanked);
  if (rewrote === blanked) {
    return { changed: false, opens: 0, closes: 0, selfCloses: 0 };
  }

  // Restore comment bytes that we blanked out (we didn't touch them, but
  // verify by re-injecting original comments at their positions).
  const restored = restoreComments(rewrote, original);

  let text = restored;
  const scriptRegion = findScriptRegion(text);
  if (scriptRegion) {
    const opts = {
      card: /<Card\b/.test(text) || /<\/Card>/.test(text),
      cardContent: /<CardContent\b/.test(text) || /<\/CardContent>/.test(text),
    };
    if (opts.card || opts.cardContent) {
      text = injectImports(text, scriptRegion, opts);
    }
  }

  if (text !== original && APPLY) {
    writeFileSync(file, text);
  }
  return { changed: text !== original, opens, closes, selfCloses };
}

/**
 * Restore HTML comments from `blanked` into `rewrote`. We only blanked
 * comments with spaces, so we can copy them back from the original.
 */
function restoreComments(rewrote, original) {
  // Find positions of comment spans in original (non-overlapping).
  const spans = [];
  const re = /<!--[\s\S]*?-->/g;
  let m;
  while ((m = re.exec(original)) !== null) {
    spans.push({ start: m.index, end: m.index + m[0].length, text: m[0] });
  }
  if (spans.length === 0) return rewrote;

  // Walk rewrote and replace each space-blanked span with the original
  // comment text. Since blanking preserved length, positions line up.
  let out = rewrote;
  // We have to splice in reverse order so earlier offsets stay valid.
  for (let i = spans.length - 1; i >= 0; i--) {
    const { start, end, text: comment } = spans[i];
    const slice = out.substring(start, end);
    // The blanked slice must be all whitespace of identical length.
    if (slice.length === end - start && /^[\s]*$/.test(slice)) {
      out = out.substring(0, start) + comment + out.substring(end);
    } else {
      // Comment region was modified by the rewrite; leave rewrote as is
      // (this shouldn't happen because we don't transform inside comments).
    }
  }
  return out;
}

// ----------------------------------------------------------------------------
// Main
// ----------------------------------------------------------------------------

const files = walk(join(ROOT, "src"));
let modified = 0;
let skipped = 0;
let totalOpens = 0;
let totalCloses = 0;
let totalSelfCloses = 0;
const failures = [];

for (const file of files) {
  if (file.includes("/src/components/ui/")) continue;
  try {
    const res = processFile(file);
    if (res.changed) {
      modified++;
      totalOpens += res.opens;
      totalCloses += res.closes;
      totalSelfCloses += res.selfCloses;
      const tagCounts =
        `open:${res.opens} close:${res.closes} self:${res.selfCloses}`;
      console.log(
        `${APPLY ? "✓" : "·"} ${relative(ROOT, file)}  (${tagCounts})`,
      );
    } else {
      skipped++;
    }
  } catch (e) {
    failures.push({ file, error: e });
    console.error(`✗ ${relative(ROOT, file)}: ${e.message}`);
  }
}

console.log("");
console.log(
  `${APPLY ? "Applied" : "Dry-run"} — ${modified} file(s) changed, ${skipped} skipped.`,
);
console.log("");
console.log("Replacements:");
console.log(`  <q-card>     → <Card>:     ${totalOpens}`);
console.log(`  </q-card>    → </Card>:    ${totalCloses}`);
console.log(`  <q-card />   → <Card />:   ${totalSelfCloses}`);
console.log(`  total tag swaps:           ${totalOpens + totalCloses + totalSelfCloses}`);

if (failures.length) {
  console.log("");
  console.log("Failures:");
  for (const f of failures) {
    console.log(`  ${relative(ROOT, f.file)}: ${f.error.message}`);
  }
}

if (!APPLY) {
  console.log("\nRun with --apply to write changes.");
}