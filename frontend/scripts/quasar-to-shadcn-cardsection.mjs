#!/usr/bin/env node
/**
 * Quasar → shadcn-vue codemod for card children.
 *
 * Replaces:
 *
 *   q-card-section  →  CardHeader / CardContent / CardFooter  (position-based)
 *   q-card-actions  →  CardFooter
 *
 * Position detection (per <q-card> / <Card> container):
 *   1. First  <q-card-section>   →  CardHeader
 *   2. Last   <q-card-section>   →  CardFooter
 *   3. Middle / sole section     →  CardContent
 *
 * If a <q-card-section> carries `align` or `vertical`, it's treated as
 * CardContent (safer fallback — the user can hand-tune later).
 *
 * For <q-card-actions>:
 *   - Always CardFooter.
 *   - `align="right"`   →  add `class="justify-end"` (preserve existing class)
 *   - `align="between"` →  add `class="justify-between"`
 *   - `align="center"`  →  add `class="justify-center"`
 *   - `align="left"`    →  add `class="justify-start"`
 *
 * Imports:
 *   - For <script setup>: append `import {Foo,Bar} from "@/components/ui/Foo.vue";`
 *     merged into one line per used component.
 *   - For Options API: same import + names added to `components: { ... }`.
 *
 * Only the top-level <template> body is rewritten. Quasar references
 * inside <script> template literals are left alone.
 *
 * Usage:
 *   node scripts/quasar-to-shadcn-cardsection.mjs            # dry-run
 *   node scripts/quasar-to-shadcn-cardsection.mjs --apply    # write changes
 */
import { readFileSync, writeFileSync, readdirSync, statSync } from "node:fs";
import { join, relative } from "node:path";

const ROOT = process.cwd();
const APPLY = process.argv.includes("--apply");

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
// Template region detection
// ----------------------------------------------------------------------------

function findTemplateRegion(text) {
  let openStart = -1;
  for (let i = 0; i < text.length; i++) {
    if (text[i] !== "<") continue;
    if (text.substring(i, i + 9) !== "<template") continue;
    const next = text[i + 9];
    if (next !== undefined && /[a-zA-Z-]/.test(next)) continue;
    openStart = i;
    break;
  }
  if (openStart < 0) return null;

  let openEnd = openStart + 9;
  while (openEnd < text.length && text[openEnd] !== ">") openEnd++;
  if (openEnd >= text.length) return null;
  openEnd++;

  let depth = 1;
  let i = openEnd;
  while (i < text.length && depth > 0) {
    const nextOpen = findNextRealTemplate(text, i);
    const nextClose = findNextTemplateClose(text, i);

    if (nextClose < 0) return null;

    if (nextOpen >= 0 && nextOpen < nextClose) {
      depth++;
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
      i = nextClose + 11;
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
  }
  return -1;
}

// ----------------------------------------------------------------------------
// Attribute parsing
// ----------------------------------------------------------------------------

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

// ----------------------------------------------------------------------------
// Card body parsing — find <q-card-section> and <q-card-actions> within cards
// ----------------------------------------------------------------------------

/**
 * Find every <q-card-section> or <q-card-actions> tag inside the template body.
 * Returns array of:
 *   {
 *     kind: 'q-section' | 'q-actions',
 *     openStart, openEnd (index of '>'),   // opening tag bounds
 *     closeStart, closeEnd,                // closing tag bounds (for paired)
 *     isSelfClosing,
 *     attrs,                               // array of attribute objects
 *     innerAttrsStr,                       // raw attribute string (between tag name and '>')
 *     cardOpenStart, cardOpenEnd,          // enclosing <q-card>/<Card> opening tag bounds
 *     cardCloseStart, cardCloseEnd,        // enclosing card closing tag bounds
 *     cardTagName,                         // 'q-card' or 'Card'
 *   }
 *
 * We also compute the position of each q-card-section within its enclosing
 * card by ordering the matched tags inside each card by openStart.
 */
function findCardChildren(template) {
  const results = [];

  // Walk linearly, tracking card depth and collecting children.
  let i = 0;
  let cardDepth = 0;
  const cardStack = []; // each entry: { openStart, closeStart, tagName, children: [...] }

  function pushChild(child) {
    if (cardStack.length === 0) return;
    cardStack[cardStack.length - 1].children.push(child);
  }

  while (i < template.length) {
    const c = template[i];

    // Skip comments
    if (c === "<" && template.substring(i, i + 4) === "<!--") {
      const end = template.indexOf("-->", i + 4);
      if (end < 0) break;
      i = end + 3;
      continue;
    }

    if (c !== "<") {
      i++;
      continue;
    }

    // Detect a tag start. Find the tag name.
    let j = i + 1;
    while (j < template.length && /[a-zA-Z0-9-]/.test(template[j])) j++;
    const tagName = template.substring(i + 1, j);

    if (!tagName) {
      i++;
      continue;
    }

    const tagEnd = findTagEnd(template, i);
    if (tagEnd < 0) break;

    const innerAttrs = template.substring(j, tagEnd);
    const tagStr = template.substring(i, tagEnd + 1);
    const isSelfClosing = tagStr.endsWith("/>");
    const isClosing = template[i + 1] === "/";

    // Card opening tags: <q-card ...> or <Card ...> (but not CardHeader etc.)
    const isCardOpen =
      !isClosing &&
      (tagName === "q-card" ||
        (tagName === "Card" && !/^Card[A-Z]/.test(template.substring(i + 1, i + 1 + tagName.length + 1))));

    // Card closing tags: </q-card> or </Card>
    const isCardClose =
      isClosing && (tagName === "q-card" || tagName === "Card");

    // q-card-section / q-card-actions opening tags
    const isSection =
      !isClosing && tagName === "q-card-section";
    const isActions =
      !isClosing && tagName === "q-card-actions";

    if (isCardOpen) {
      cardStack.push({
        openStart: i,
        closeStart: -1,
        tagName,
        children: [],
      });
      cardDepth++;
    } else if (isCardClose) {
      // Pop matching card
      for (let k = cardStack.length - 1; k >= 0; k--) {
        if (cardStack[k].tagName === tagName && cardStack[k].closeStart < 0) {
          cardStack[k].closeStart = i;
          cardStack[k].closeEnd = tagEnd + 1;
          break;
        }
      }
      cardDepth = Math.max(0, cardDepth - 1);
    } else if (isSection || isActions) {
      const attrs = innerAttrs.trim() ? parseAttrs(innerAttrs.trim()) : [];
      const child = {
        kind: isSection ? "q-section" : "q-actions",
        openStart: i,
        openEnd: tagEnd + 1,
        isSelfClosing,
        attrs,
        innerAttrsStr: innerAttrs,
        tagStr,
        parentCard: cardStack.length > 0 ? cardStack[cardStack.length - 1] : null,
      };
      if (isSelfClosing) {
        child.closeStart = -1;
        child.closeEnd = -1;
        pushChild(child);
        results.push(child);
      } else {
        // Find matching closing tag. Walk forward counting opens/closes at
        // the same tag depth (nested sections of the same name).
        const closeName = isSection ? "q-card-section" : "q-card-actions";
        const openTag = `<${closeName}`;
        const closeTag = `</${closeName}>`;
        let depth = 1;
        let cursor = tagEnd + 1;
        let foundClose = -1;
        while (cursor < template.length && depth > 0) {
          const nextOpen = template.indexOf(openTag, cursor);
          const nextClose = template.indexOf(closeTag, cursor);
          if (nextClose < 0) break;
          if (nextOpen >= 0 && nextOpen < nextClose) {
            const nextCh = template[nextOpen + openTag.length];
            if (nextCh !== undefined && /[a-zA-Z0-9-]/.test(nextCh)) {
              cursor = nextOpen + 1;
              continue;
            }
            const oEnd = findTagEnd(template, nextOpen);
            if (oEnd < 0) break;
            const oStr = template.substring(nextOpen, oEnd + 1);
            if (!oStr.endsWith("/>")) {
              depth++;
            }
            cursor = oEnd + 1;
          } else {
            depth--;
            if (depth === 0) {
              foundClose = nextClose;
              break;
            }
            cursor = nextClose + closeTag.length;
          }
        }
        if (foundClose >= 0) {
          child.closeStart = foundClose;
          child.closeEnd = foundClose + closeTag.length;
          pushChild(child);
          results.push(child);
        }
      }
    }

    i = tagEnd + 1;
  }

  // Compute position within each card
  for (const card of cardStack) {
    const sections = card.children.filter((c) => c.kind === "q-section");
    sections.forEach((s, idx) => {
      s.position =
        idx === 0 && sections.length > 1
          ? "header"
          : idx === sections.length - 1 && sections.length > 1
            ? "footer"
            : "content";
    });
  }

  return results;
}

// ----------------------------------------------------------------------------
// Target component decision
// ----------------------------------------------------------------------------

function decideSectionTarget(child) {
  // If has align or vertical props → CardContent (safer fallback)
  const hasAlign = child.attrs.some((a) => a.name === "align");
  const hasVertical = child.attrs.some((a) => a.name === "vertical");
  if (hasAlign || hasVertical) {
    return "CardContent";
  }
  // Position-based
  return child.position === "header"
    ? "CardHeader"
    : child.position === "footer"
      ? "CardFooter"
      : "CardContent";
}

const ALIGN_TO_CLASS = {
  right: "justify-end",
  between: "justify-between",
  center: "justify-center",
  left: "justify-start",
  around: "justify-around",
  evenly: "justify-evenly",
};

function rewriteAttrsForFooter(attrs) {
  // Convert align="X" into a Tailwind justify-* class.
  const out = [];
  let alignValue;
  for (const a of attrs) {
    if (a.name === "align") {
      alignValue = a.value;
      continue;
    }
    if (a.name === "vertical") {
      // Footer is always horizontal; drop vertical
      continue;
    }
    out.push(a);
  }
  if (alignValue) {
    const justify = ALIGN_TO_CLASS[alignValue];
    if (justify) {
      const classIdx = out.findIndex((a) => a.name === "class");
      if (classIdx >= 0) {
        const existing = (out[classIdx].value || "").trim();
        const merged = existing ? `${existing} ${justify}` : justify;
        out[classIdx] = { ...out[classIdx], value: merged, raw: `class="${merged}"` };
      } else {
        out.push({ name: "class", value: justify, raw: `class="${justify}"` });
      }
    }
  }
  return out;
}

function buildOpenTag(componentName, attrs) {
  if (attrs.length === 0) return `<${componentName}>`;
  const attrStr = attrs.map((a) => a.raw).join(" ");
  return `<${componentName} ${attrStr}>`;
}

function buildSelfClosingTag(componentName, attrs) {
  if (attrs.length === 0) return `<${componentName} />`;
  const attrStr = attrs.map((a) => a.raw).join(" ");
  return `<${componentName} ${attrStr} />`;
}

// ----------------------------------------------------------------------------
// Apply substitutions to template
// ----------------------------------------------------------------------------

function transformTemplate(template) {
  const children = findCardChildren(template);

  if (children.length === 0) return { out: template, counts: emptyCounts() };

  const counts = emptyCounts();

  // Build a flat list of replacements: { start, end, replacement }.
  // We then sort by start descending and splice them into the template.
  const replacements = [];

  for (const child of children) {
    let target;
    let newAttrs = child.attrs;

    if (child.kind === "q-section") {
      target = decideSectionTarget(child);
      if (target === "CardFooter") {
        newAttrs = rewriteAttrsForFooter(child.attrs);
      }
      if (target === "CardHeader") {
        newAttrs = child.attrs.filter((a) => a.name !== "align" && a.name !== "vertical");
      }
      counts.sections[target]++;
    } else if (child.kind === "q-actions") {
      target = "CardFooter";
      newAttrs = rewriteAttrsForFooter(child.attrs);
      counts.actions++;
    }

    const newOpen = child.isSelfClosing
      ? buildSelfClosingTag(target, newAttrs)
      : buildOpenTag(target, newAttrs);

    replacements.push({
      start: child.openStart,
      end: child.openEnd,
      replacement: newOpen,
    });

    if (!child.isSelfClosing) {
      replacements.push({
        start: child.closeStart,
        end: child.closeEnd,
        replacement: `</${target}>`,
      });
    }
  }

  // Sort by start descending; for ties, longer range first (close before open
  // doesn't happen here, but be defensive). Apply all replacements.
  replacements.sort((a, b) => {
    if (b.start !== a.start) return b.start - a.start;
    return b.end - a.end;
  });

  let out = template;
  for (const r of replacements) {
    out = out.substring(0, r.start) + r.replacement + out.substring(r.end);
  }

  return { out, counts };
}

function emptyCounts() {
  return {
    sections: { CardHeader: 0, CardContent: 0, CardFooter: 0 },
    actions: 0,
  };
}

// ----------------------------------------------------------------------------
// Imports / component registration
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

const COMPONENT_IMPORT_PATH = {
  CardHeader: "@/components/ui/CardHeader.vue",
  CardContent: "@/components/ui/CardContent.vue",
  CardFooter: "@/components/ui/CardFooter.vue",
};

/**
 * Returns the import statement(s) covering the requested components. If
 * an existing import for any of these components already exists, we
 * extend it instead of adding a duplicate.
 */
function buildImportLine(needed) {
  if (needed.size === 0) return null;
  // Sort to keep output deterministic.
  const names = Array.from(needed).sort();
  const paths = names.map((n) => COMPONENT_IMPORT_PATH[n]);
  // If all from same path: single default import each on separate lines.
  if (new Set(paths).size === paths.length) {
    // Different paths — one line per import.
    return names.map((n, idx) => `import ${n} from "${paths[idx]}";`).join("\n");
  }
  // Group by path (shouldn't happen here since each is distinct).
  const lines = [];
  return lines.join("\n");
}

/**
 * Determine which components are needed by the (rewritten) template body
 * and which ones are already imported / registered in the script.
 */
function diffImports(scriptBody, newTemplateBody) {
  const needed = new Set();
  for (const name of ["CardHeader", "CardContent", "CardFooter"]) {
    const re = new RegExp(`<${name}(\\s|/|>)`);
    if (re.test(newTemplateBody)) needed.add(name);
  }

  const alreadyImported = new Set();
  for (const name of needed) {
    const path = COMPONENT_IMPORT_PATH[name];
    const escaped = path.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
    const re = new RegExp(
      `import\\s+${name}\\s+from\\s+["']${escaped}["']`,
    );
    if (re.test(scriptBody)) alreadyImported.add(name);
  }

  const toAdd = new Set([...needed].filter((n) => !alreadyImported.has(n)));
  return { needed, toAdd };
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

function injectImportIntoScriptSetup(scriptBody, linesToAdd) {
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
    lines.splice(lastImportIdx + 1, 0, ...linesToAdd);
  } else {
    lines.unshift(...linesToAdd);
  }
  return lines.join("\n");
}

function injectIntoOptionsComponents(scriptBody, names) {
  const block = findComponentsBlock(scriptBody);
  if (!block) {
    const exportIdx = scriptBody.indexOf("export default {");
    if (exportIdx < 0) return scriptBody;
    const openBrace = exportIdx + "export default {".length - 1;
    const inner = names.map((n) => `    ${n},`).join("\n");
    return (
      scriptBody.substring(0, openBrace + 1) +
      `\n  components: {\n${inner}\n  },` +
      scriptBody.substring(openBrace + 1)
    );
  }
  const inside = scriptBody.substring(block.start + 1, block.end - 1);
  // Check which names are NOT already registered
  const already = new Set();
  for (const n of names) {
    if (new RegExp(`\\b${n}\\b`).test(inside)) already.add(n);
  }
  const toInsert = names.filter((n) => !already.has(n));
  if (toInsert.length === 0) return scriptBody;
  const trimmed = inside.trimStart();
  const leadingWs = inside.substring(0, inside.length - trimmed.length);
  const newBody =
    scriptBody.substring(0, block.start + 1) +
    `\n${leadingWs}${toInsert.join(", ")},` +
    scriptBody.substring(block.start + 1);
  return newBody;
}

function injectImports(text, scriptRegion, newTemplateBody) {
  const body = scriptRegion.body;
  const { toAdd } = diffImports(body, newTemplateBody);
  if (toAdd.size === 0) return text;

  const newImports = Array.from(toAdd)
    .sort()
    .map((n) => `import ${n} from "${COMPONENT_IMPORT_PATH[n]}";`);

  if (isScriptSetup(scriptRegion.openTag)) {
    const newBody = injectImportIntoScriptSetup(body, newImports);
    return (
      text.substring(0, scriptRegion.openEnd) +
      newBody +
      text.substring(scriptRegion.closeStart)
    );
  } else {
    let newBody = injectImportIntoScriptSetup(body, newImports);
    newBody = injectIntoOptionsComponents(newBody, Array.from(toAdd));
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
  if (!/<q-card-section\b/.test(original) && !/<q-card-actions\b/.test(original)) {
    return { changed: false, counts: emptyCounts() };
  }

  const templateRegion = findTemplateRegion(original);
  if (!templateRegion) return { changed: false, counts: emptyCounts() };

  const { out: newBody, counts } = transformTemplate(templateRegion.body);
  if (newBody === templateRegion.body) {
    return { changed: false, counts };
  }

  let text = original;
  text =
    text.substring(0, templateRegion.openEnd) +
    newBody +
    text.substring(templateRegion.closeStart);

  // Inject imports
  const scriptRegion = findScriptRegion(text);
  if (scriptRegion) {
    text = injectImports(text, scriptRegion, newBody);
  }

  if (text !== original) {
    if (APPLY) writeFileSync(file, text);
    return { changed: true, counts };
  }
  return { changed: false, counts };
}

// ----------------------------------------------------------------------------
// Main
// ----------------------------------------------------------------------------

const files = walk(join(ROOT, "src"));
let modified = 0;
let skipped = 0;
const totals = emptyCounts();

for (const file of files) {
  if (file.includes("/src/components/ui/")) continue;
  try {
    const res = processFile(file);
    if (res.changed) {
      modified++;
      const c = res.counts;
      console.log(
        `${APPLY ? "✓" : "·"} ${relative(ROOT, file)}  ` +
          `(sections→H:${c.sections.CardHeader} C:${c.sections.CardContent} F:${c.sections.CardFooter} actions→F:${c.actions})`,
      );
    } else {
      skipped++;
    }
    totals.sections.CardHeader += res.counts.sections.CardHeader;
    totals.sections.CardContent += res.counts.sections.CardContent;
    totals.sections.CardFooter += res.counts.sections.CardFooter;
    totals.actions += res.counts.actions;
  } catch (e) {
    console.error(`✗ ${relative(ROOT, file)}: ${e.message}\n${e.stack}`);
  }
}

console.log("");
console.log(
  `${APPLY ? "Applied" : "Dry-run"} — ${modified} file(s) changed, ${skipped} skipped.`,
);
console.log("");
console.log("Replacements:");
console.log(`  q-card-section → CardHeader:  ${totals.sections.CardHeader}`);
console.log(`  q-card-section → CardContent: ${totals.sections.CardContent}`);
console.log(`  q-card-section → CardFooter:  ${totals.sections.CardFooter}`);
console.log(`  q-card-actions → CardFooter:  ${totals.actions}`);
console.log(
  `  TOTAL sections+actions:        ${totals.sections.CardHeader + totals.sections.CardContent + totals.sections.CardFooter + totals.actions}`,
);

if (!APPLY) {
  console.log("\nRun with --apply to write changes.");
}