#!/usr/bin/env node
/**
 * Quasar → shadcn-vue codemod for layout primitives.
 *
 * Replaces the three Quasar layout helpers used as building blocks for
 * toolbars, dialog headers and dividers:
 *
 *   q-separator  →  Separator (from @/components/ui/Separator.vue)
 *   q-space      →  <div class="flex-1 min-w-0" />
 *   q-bar        →  <div class="flex items-center gap-2 px-4 py-2 min-h-10 text-sm ...">
 *
 * Only the `<template>` block is modified. References inside `<script>`
 * template literals are left alone (Quasar is still loaded for legacy
 * components, so this is safe).
 *
 * Imports:
 *   - For <script setup> files: `import Separator from "@/components/ui/Separator.vue";`
 *   - For Options API files: same import + `Separator` added to `components: { ... }`
 *
 * Usage:
 *   node scripts/quasar-to-shadcn-layout.mjs            # dry-run, prints plans
 *   node scripts/quasar-to-shadcn-layout.mjs --apply    # write changes
 */
import { readFileSync, writeFileSync, readdirSync, statSync } from "node:fs";
import { join, relative } from "node:path";

const ROOT = process.cwd();
const APPLY = process.argv.includes("--apply");

const SEPARATOR_IMPORT = `import Separator from "@/components/ui/Separator.vue";`;
const SEPARATOR_PATH = "@/components/ui/Separator.vue";

// ----------------------------------------------------------------------------
// File walking
// ----------------------------------------------------------------------------

function walk(dir, files = []) {
  for (const entry of readdirSync(dir)) {
    const p = join(dir, entry);
    if (entry === "node_modules" || entry === "dist" || entry === ".quasar") {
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
// Template block detection
// ----------------------------------------------------------------------------

function findTemplateRegion(text) {
  // Find the first top-level <template> ... </template>, accounting for
  // nested `<template v-slot:foo>` blocks. The outer block ends at the
  // `</template>` that closes the FIRST `<template>` open tag.
  //
  // Note: Vue SFC templates occasionally split tags across lines
  // (e.g. `</template\n>`). We handle both regular and split forms.

  // Find the first real `<template` open tag (not `<template-foo` or
  // `<templates>` — i.e. the next char must be `>`, whitespace, or end).
  let openStart = -1;
  for (let i = 0; i < text.length; i++) {
    if (text[i] !== "<") continue;
    if (text.substring(i, i + 9) !== "<template") continue;
    const next = text[i + 9];
    if (next !== undefined && /[a-zA-Z-]/.test(next)) continue; // not a template tag
    openStart = i;
    break;
  }
  if (openStart < 0) return null;

  // Find end of opening tag
  let openEnd = openStart + 9;
  while (openEnd < text.length && text[openEnd] !== ">") openEnd++;
  if (openEnd >= text.length) return null;
  openEnd++;

  // Walk forward, counting depth.
  let depth = 1;
  let i = openEnd;
  while (i < text.length && depth > 0) {
    // Look for next `<template` (must be tag, not part of another tag)
    const nextOpen = findNextRealTemplate(text, i);
    // Look for next `</template` (with optional whitespace before `>`)
    const nextClose = findNextTemplateClose(text, i);

    if (nextClose < 0) return null;

    if (nextOpen >= 0 && nextOpen < nextClose) {
      depth++;
      // Skip past the opening tag's `>`.
      let j = nextOpen + 9;
      while (j < text.length && text[j] !== ">") j++;
      i = j + 1;
    } else {
      depth--;
      if (depth === 0) {
        return {
          start: openStart,
          end: nextClose,
          openEnd,
          closeStart: nextClose,
          body: text.substring(openEnd, nextClose),
        };
      }
      // Skip past the closing tag's `>`.
      i = nextClose + 11; // length of "</template>"
    }
  }
  return null;
}

function findNextRealTemplate(text, from) {
  let i = from;
  while (i < text.length) {
    const idx = text.indexOf("<template", i);
    if (idx < 0) return -1;
    const next = text[idx + 9];
    if (next === undefined || !/[a-zA-Z-]/.test(next)) return idx;
    i = idx + 1;
  }
  return -1;
}

function findNextTemplateClose(text, from) {
  let i = from;
  while (i < text.length) {
    const idx = text.indexOf("</template", i);
    if (idx < 0) return -1;
    i = idx + 10;
    while (i < text.length && /\s/.test(text[i])) i++;
    if (text[i] === ">") return idx;
    // Not a valid close; keep searching
  }
  return -1;
}

// ----------------------------------------------------------------------------
// Tag attribute parsing
// ----------------------------------------------------------------------------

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
    // Skip whitespace
    while (i < n && /\s/.test(attrStr[i])) i++;
    if (i >= n) break;
    // Read name
    const nameStart = i;
    while (i < n && !/[\s=>/]/.test(attrStr[i])) i++;
    const name = attrStr.substring(nameStart, i);
    if (!name) break;
    // Skip whitespace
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
        if (i < n) i++; // closing quote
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
 * Find the matching close tag for `<tagName>` (e.g. `</q-bar>`) starting at
 * `from`. Returns the index of the `<` of the close tag, or -1 if not found.
 * Assumes the tag does not nest within itself.
 */
function findCloseTag(text, from, tagName) {
  const close = `</${tagName}>`;
  let i = from;
  while (i < text.length) {
    const idx = text.indexOf(close, i);
    if (idx < 0) return -1;
    // Make sure it's not part of a longer tag (e.g. </q-bar-extra>)
    const before = idx > 0 ? text[idx - 1] : "";
    if (/\w/.test(before)) {
      i = idx + 1;
      continue;
    }
    return idx;
  }
  return -1;
}

// ----------------------------------------------------------------------------
// q-separator → Separator
// ----------------------------------------------------------------------------

const Q_SEP_RE = /<q-separator(\s[^>]*?)?\s*\/?>/gs;
const Q_SEP_PAIR_RE = /<q-separator(\s[^>]*?)?\s*><\s*\/\s*q-separator\s*>/gs;

function rewriteSeparatorAttrs(attrs) {
  // Filter out: dark, light, horizontal, spaced; transform: vertical
  // Returns the new attribute string.
  const out = [];
  for (const a of attrs) {
    if (a.name === "dark" || a.name === "light" || a.name === "horizontal" || a.name === "spaced") {
      continue;
    }
    if (a.name === "vertical") {
      out.push(`orientation="vertical"`);
      continue;
    }
    out.push(a.raw);
  }
  return out.join(" ");
}

function transformSeparators(template) {
  let out = template;
  // Walk the template and replace q-separator tags using a stateful parser
  // that respects quoted attribute values (so `>` inside `"..."` is fine).
  let i = 0;
  while (i < out.length) {
    const idx = out.indexOf("<q-separator", i);
    if (idx < 0) break;
    // Confirm it's the start of a tag (not part of a longer name)
    const nextCh = out[idx + 12];
    if (nextCh !== undefined && /[a-zA-Z-]/.test(nextCh)) {
      i = idx + 12;
      continue;
    }
    const tagEnd = findTagEnd(out, idx);
    if (tagEnd < 0) break;
    const tagStr = out.substring(idx, tagEnd + 1);
    const isSelfClosing = tagStr.endsWith("/>");
    const innerAttrs = isSelfClosing ? tagStr.slice(12, -2) : tagStr.slice(12, -1);
    const isPair = !isSelfClosing;
    let replacement;

    if (isPair) {
      // Expect </q-separator> after tagEnd+1
      const closeTag = "</q-separator>";
      const closeStart = out.indexOf(closeTag, tagEnd + 1);
      if (closeStart < 0) {
        i = tagEnd + 1;
        continue;
      }
      const attrs = innerAttrs.trim() ? parseAttrs(innerAttrs.trim()) : [];
      const newAttrs = rewriteSeparatorAttrs(attrs);
      replacement = `<Separator${newAttrs ? " " + newAttrs : ""} />`;
      out = out.substring(0, idx) + replacement + out.substring(closeStart + closeTag.length);
      i = idx + replacement.length;
    } else {
      const attrs = innerAttrs.trim() ? parseAttrs(innerAttrs.trim()) : [];
      const newAttrs = rewriteSeparatorAttrs(attrs);
      replacement = `<Separator${newAttrs ? " " + newAttrs : ""} />`;
      out = out.substring(0, idx) + replacement + out.substring(tagEnd + 1);
      i = idx + replacement.length;
    }
  }
  return out;
}

// ----------------------------------------------------------------------------
// q-space → <div class="flex-1 min-w-0" />
// ----------------------------------------------------------------------------

const Q_SPACE_RE = /<q-space(\s[^>]*?)?\s*\/?>/gs;
const Q_SPACE_PAIR_RE = /<q-space(\s[^>]*?)?\s*><\s*\/\s*q-space\s*>/gs;

function transformSpaces(template) {
  let out = template;
  let i = 0;
  while (i < out.length) {
    const idx = out.indexOf("<q-space", i);
    if (idx < 0) break;
    const nextCh = out[idx + 8];
    if (nextCh !== undefined && /[a-zA-Z-]/.test(nextCh)) {
      i = idx + 8;
      continue;
    }
    const tagEnd = findTagEnd(out, idx);
    if (tagEnd < 0) break;
    const tagStr = out.substring(idx, tagEnd + 1);
    const isSelfClosing = tagStr.endsWith("/>");
    const innerAttrs = isSelfClosing ? tagStr.slice(9, -2) : tagStr.slice(9, -1);
    let replacement;

    if (isSelfClosing) {
      const attrs = innerAttrs.trim() ? parseAttrs(innerAttrs.trim()) : [];
      const filtered = attrs.filter((a) => a.name === "v-if" || a.name === "v-show" || a.name === ":class");
      const newAttrs = filtered.map((a) => a.raw).join(" ");
      replacement = `<div class="flex-1 min-w-0"${newAttrs ? " " + newAttrs : ""} />`;
      out = out.substring(0, idx) + replacement + out.substring(tagEnd + 1);
      i = idx + replacement.length;
    } else {
      const closeTag = "</q-space>";
      const closeStart = out.indexOf(closeTag, tagEnd + 1);
      if (closeStart < 0) {
        i = tagEnd + 1;
        continue;
      }
      const attrs = innerAttrs.trim() ? parseAttrs(innerAttrs.trim()) : [];
      const filtered = attrs.filter((a) => a.name === "v-if" || a.name === "v-show" || a.name === ":class");
      const newAttrs = filtered.map((a) => a.raw).join(" ");
      replacement = `<div class="flex-1 min-w-0"${newAttrs ? " " + newAttrs : ""} />`;
      out = out.substring(0, idx) + replacement + out.substring(closeStart + closeTag.length);
      i = idx + replacement.length;
    }
  }
  return out;
}

// ----------------------------------------------------------------------------
// q-bar → <div class="flex items-center gap-2 px-4 py-2 min-h-10 text-sm ...">
// ----------------------------------------------------------------------------

const Q_BAR_OPEN_RE = /<q-bar(\s[^>]*?)?>/gs;
const Q_BAR_CLOSE = "</q-bar>";

const BAR_BASE_CLASSES = "flex items-center gap-2 px-4 py-2 min-h-10 text-sm";

function rewriteBarClass(rawClassValue) {
  // Normalise Quasar colour classes into the modern token set.
  // bg-grey-N/text-white → bg-foreground/text-background
  // bg-transparent/text-foreground → keep
  // We append the modern base classes at the front so any Tailwind utility
  // conflicts get resolved in favour of the explicit attribute class.
  const classes = rawClassValue.trim().split(/\s+/).filter(Boolean);
  const mapped = classes.map((c) => {
    if (c === "bg-grey-9" || c === "bg-grey-10") return "bg-foreground";
    if (c === "text-white") return "text-background";
    return c;
  });
  // Always prepend the modern-bar base
  const merged = [BAR_BASE_CLASSES, ...mapped].join(" ");
  return merged;
}

function transformBars(template) {
  let out = template;
  let i = 0;
  let safety = 0;
  while (safety++ < 1000) {
    const idx = out.indexOf("<q-bar", i);
    if (idx < 0) break;
    const nextCh = out[idx + 6];
    if (nextCh !== undefined && /[a-zA-Z-]/.test(nextCh)) {
      i = idx + 6;
      continue;
    }
    const tagEnd = findTagEnd(out, idx);
    if (tagEnd < 0) break;
    const innerAttrs = out.substring(idx + 6, tagEnd);

    const closeIdx = findCloseTag(out, tagEnd + 1, "q-bar");
    if (closeIdx < 0) break;
    const inner = out.substring(tagEnd + 1, closeIdx);
    const closeEnd = closeIdx + Q_BAR_CLOSE.length;

    const attrs = innerAttrs.trim() ? parseAttrs(innerAttrs.trim()) : [];
    const rebuilt = [];
    let hadClass = false;
    for (const a of attrs) {
      if (a.name === "class") {
        hadClass = true;
        rebuilt.push(`class="${rewriteBarClass(a.value || "")}"`);
      } else {
        rebuilt.push(a.raw);
      }
    }
    if (!hadClass) {
      rebuilt.push(`class="${BAR_BASE_CLASSES}"`);
    }
    const newOpen = `<div ${rebuilt.join(" ")}>`;

    const newInner = transformTemplate(inner);

    out = out.substring(0, idx) + newOpen + newInner + "</div>" + out.substring(closeEnd);

    i = idx + newOpen.length;
  }
  return out;
}

// ----------------------------------------------------------------------------
// Combined template transform
// ----------------------------------------------------------------------------

function transformTemplate(template) {
  let out = template;
  out = transformBars(out);
  out = transformSeparators(out);
  out = transformSpaces(out);
  return out;
}

// Forward declaration so transformBars can call the full pipeline.
void transformTemplate;

// ----------------------------------------------------------------------------
// Import / registration injection
// ----------------------------------------------------------------------------

function needsSeparatorImport(template) {
  return /<Separator(\s[^>]*?)?\s*\/?>/.test(template) || /<\/Separator>/.test(template);
}

function hasSeparatorImport(scriptText) {
  if (!scriptText) return false;
  return new RegExp(
    `import\\s+Separator\\s+from\\s+["']${SEPARATOR_PATH.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}["']`,
  ).test(scriptText);
}

function findScriptRegion(text) {
  // Find first <script ...> ... </script>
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
  // Find `components: {` block in Options API
  const re = /components\s*:\s*\{/g;
  const m = re.exec(scriptBody);
  if (!m) return null;
  const openIdx = m.index + m[0].length - 1; // position of `{`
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

function hasComponentRegistered(scriptBody, name) {
  // Look for `name,` or `name:` in components block — quick heuristic by
  // searching whole script for `<name,` or `name:` after the components block.
  // Simpler: search whole script for `${name}` (word boundary) registration
  // pattern, but careful to only count the `components:` block.
  const block = findComponentsBlock(scriptBody);
  if (!block) return false;
  const inside = scriptBody.substring(block.start, block.end);
  return new RegExp(`\\b${name}\\b`).test(inside);
}

function injectImportIntoScriptSetup(scriptBody) {
  // Add the import after the last existing import statement.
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
    lines.splice(lastImportIdx + 1, 0, SEPARATOR_IMPORT);
  } else {
    lines.unshift(SEPARATOR_IMPORT);
  }
  return lines.join("\n");
}

function injectIntoOptionsComponents(scriptBody) {
  const block = findComponentsBlock(scriptBody);
  if (!block) {
    // No components block — add one INSIDE `export default { ... }`, as the
    // first property.
    const exportIdx = scriptBody.indexOf("export default {");
    if (exportIdx < 0) return scriptBody;
    // `openBrace` points at the `{` of `export default {`.
    const openBrace = exportIdx + "export default {".length - 1;
    return (
      scriptBody.substring(0, openBrace + 1) +
      "\n  components: {\n    Separator,\n  }," +
      scriptBody.substring(openBrace + 1)
    );
  }
  // Insert `    Separator,\n` right after the opening `{`.
  const inside = scriptBody.substring(block.start + 1, block.end - 1);
  const trimmed = inside.trimStart();
  const leadingWs = inside.substring(0, inside.length - trimmed.length);
  const newBody =
    scriptBody.substring(0, block.start + 1) +
    `\n${leadingWs}Separator,` +
    scriptBody.substring(block.start + 1);
  return newBody;
}

function injectSeparatorImport(text, scriptRegion, templateUsed) {
  if (!templateUsed) return text;
  const body = scriptRegion.body;
  if (hasSeparatorImport(body)) return text;

  if (isScriptSetup(scriptRegion.openTag)) {
    const newBody = injectImportIntoScriptSetup(body);
    return (
      text.substring(0, scriptRegion.openEnd) +
      newBody +
      text.substring(scriptRegion.closeStart)
    );
  } else {
    // Options API: add the import AND register in components block.
    let newBody = injectImportIntoScriptSetup(body);
    newBody = injectIntoOptionsComponents(newBody);
    return (
      text.substring(0, scriptRegion.openEnd) +
      newBody +
      text.substring(scriptRegion.closeStart)
    );
  }
}

// ----------------------------------------------------------------------------
// Per-file processing
// ----------------------------------------------------------------------------

function processFile(file) {
  const original = readFileSync(file, "utf8");

  // Quick gate
  if (
    !/<q-separator\b/.test(original) &&
    !/<q-space\b/.test(original) &&
    !/<q-bar\b/.test(original)
  ) {
    return { changed: false };
  }

  const templateRegion = findTemplateRegion(original);
  if (!templateRegion) {
    return { changed: false };
  }

  const newBody = transformTemplate(templateRegion.body);

  let text = original;
  if (newBody !== templateRegion.body) {
    text =
      text.substring(0, templateRegion.openEnd) +
      newBody +
      text.substring(templateRegion.closeStart);
  }

  // Count what we changed (use new body vs old body for separator/space/bar
  // presence checks).
  const usedSeparator = /<Separator\b/.test(newBody);

  // Inject import if needed
  const scriptRegion = findScriptRegion(text);
  if (scriptRegion && usedSeparator) {
    const beforeImport = text;
    text = injectSeparatorImport(text, scriptRegion, true);
    if (text !== beforeImport) {
      // no-op, just for clarity
    }
  }

  if (text !== original) {
    if (APPLY) writeFileSync(file, text);
    return { changed: true };
  }
  return { changed: false };
}

// ----------------------------------------------------------------------------
// Counts for the report
// ----------------------------------------------------------------------------

function countPatterns(text) {
  const counts = { separator: 0, space: 0, bar: 0 };
  counts.separator = (text.match(/<q-separator\b/g) || []).length;
  counts.space = (text.match(/<q-space\b/g) || []).length;
  counts.bar = (text.match(/<q-bar\b/g) || []).length;
  return counts;
}

/**
 * Preview what the codemod would do without writing. Returns the
 * transformed template body, plus the count of q-separator, q-space,
 * q-bar occurrences that would be replaced.
 */
function previewFile(file) {
  const original = readFileSync(file, "utf8");
  if (
    !/<q-separator\b/.test(original) &&
    !/<q-space\b/.test(original) &&
    !/<q-bar\b/.test(original)
  ) {
    return { wouldChange: false, sep: 0, space: 0, bar: 0 };
  }
  const tr = findTemplateRegion(original);
  if (!tr) return { wouldChange: false, sep: 0, space: 0, bar: 0 };
  const before = countPatterns(tr.body);
  const after = transformTemplate(tr.body);
  if (after === tr.body) return { wouldChange: false, sep: 0, space: 0, bar: 0 };
  const afterCounts = countPatterns(after);
  return {
    wouldChange: true,
    sep: before.separator - afterCounts.separator,
    space: before.space - afterCounts.space,
    bar: before.bar - afterCounts.bar,
  };
}

// ----------------------------------------------------------------------------
// Main
// ----------------------------------------------------------------------------

const files = walk(join(ROOT, "src"));
let modified = 0;
let skipped = 0;
let totalSep = 0;
let totalSpace = 0;
let totalBar = 0;
const beforeCounts = { separator: 0, space: 0, bar: 0 };
const afterCounts = { separator: 0, space: 0, bar: 0 };

for (const file of files) {
  // Skip the ui library itself (still uses Quasar primitives for the
  // DialogWrapper/ConfirmDialog internals).
  if (file.includes("/src/components/ui/")) {
    continue;
  }
  try {
    const original = readFileSync(file, "utf8");
    const before = countPatterns(original);
    beforeCounts.separator += before.separator;
    beforeCounts.space += before.space;
    beforeCounts.bar += before.bar;

    const preview = APPLY ? null : previewFile(file);
    const res = processFile(file);

    if (res.changed) {
      modified++;
      const tagCounts = APPLY
        ? `sep:${before.separator} space:${before.space} bar:${before.bar}`
        : `sep:${preview.sep} space:${preview.space} bar:${preview.bar}`;
      console.log(
        `${APPLY ? "✓" : "·"} ${relative(ROOT, file)}  (${tagCounts})`,
      );
    } else {
      skipped++;
    }

    if (APPLY) {
      // After writing, the file no longer contains the tags.
      totalSep += before.separator;
      totalSpace += before.space;
      totalBar += before.bar;
    } else {
      totalSep += preview.sep;
      totalSpace += preview.space;
      totalBar += preview.bar;
    }
  } catch (e) {
    console.error(`✗ ${relative(ROOT, file)}: ${e.message}\n${e.stack}`);
  }
}

// Count the ui/ files (which we deliberately skip) so the "remaining" total
// is accurate.
for (const file of files) {
  if (!file.includes("/src/components/ui/")) continue;
  try {
    const original = readFileSync(file, "utf8");
    const before = countPatterns(original);
    afterCounts.separator += before.separator;
    afterCounts.space += before.space;
    afterCounts.bar += before.bar;
  } catch {}
}

console.log("");
console.log(
  `${APPLY ? "Applied" : "Dry-run"} — ${modified} file(s) changed, ${skipped} skipped.`,
);
console.log("");
console.log("Replacements:");
console.log(`  q-separator → Separator:   ${totalSep}`);
console.log(`  q-space → <div>:           ${totalSpace}`);
console.log(`  q-bar → <div>:             ${totalBar}`);
console.log("");
const remainingSep = beforeCounts.separator - totalSep + afterCounts.separator;
const remainingSpace = beforeCounts.space - totalSpace + afterCounts.space;
const remainingBar = beforeCounts.bar - totalBar + afterCounts.bar;
console.log("Remaining q-* usages in src/ (should be in src/components/ui/ only):");
console.log(`  q-separator: ${remainingSep}`);
console.log(`  q-space:     ${remainingSpace}`);
console.log(`  q-bar:       ${remainingBar}`);
void afterCounts;

if (!APPLY) {
  console.log("\nRun with --apply to write changes.");
}
