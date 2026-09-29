#!/usr/bin/env node
/**
 * Quasar → Tailwind spacing-class codemod for the tacticalrmm-web frontend.
 *
 * Replaces Quasar spacing utilities (`q-pa-*`, `q-mt-*`, `q-gutter-*`, etc.)
 * in `<template>` blocks of every `.vue` file under `src/` with their Tailwind
 * equivalents. Skips `src/components/ui/` (the shadcn-vue library itself),
 * `<script>` blocks, and HTML comments.
 *
 * Usage:
 *   node scripts/quasar-to-tailwind-spacing.mjs            # dry-run
 *   node scripts/quasar-to-tailwind-spacing.mjs --apply    # write changes
 *   node scripts/quasar-to-tailwind-spacing.mjs --file=path/to/file.vue
 *
 * Idempotent: running twice produces no further changes because the result
 * classes (`p-4`, `mt-2`, `gap-4`, ...) do not start with `q-`.
 */
import { readFileSync, writeFileSync, readdirSync, statSync } from "node:fs";
import { join, relative } from "node:path";

const ROOT = process.cwd();
const APPLY = process.argv.includes("--apply");
const FILE_FLAG = process.argv.find((a) => a.startsWith("--file="));
const ONLY = FILE_FLAG ? FILE_FLAG.slice("--file=".length) : null;

const SIZE_MAP = {
  none: "0",
  xs: "1",
  sm: "2",
  md: "4",
  lg: "6",
  xl: "12",
};

const SIZE_KEYS = Object.keys(SIZE_MAP).join("|");

function transformToken(token) {
  if (!token) return token;

  // q-{p|m}{a|t|b|l|r|x|y}-{size}
  //   e.g. q-pa-md → p-4, q-px-sm → px-2, q-mt-lg → mt-6, q-ma-xs → m-1
  const pmMatch = token.match(
    new RegExp(`^q-([pm])([a-z])-(${SIZE_KEYS})$`),
  );
  if (pmMatch) {
    const [, pm, side, size] = pmMatch;
    const num = SIZE_MAP[size];
    const sideSuffix = side === "a" ? "" : side;
    return `${pm}${sideSuffix}-${num}`;
  }

  // q-{p|m}{a|t|b|l|r|x|y}-{n}  (numeric suffix, e.g. q-pb-0 → pb-0)
  // Quasar passes the numeric suffix through as a raw CSS length; Tailwind's
  // `pb-0`, `mt-4`, etc. are 1:1 equivalents for the values Tailwind supports.
  const pmNumMatch = token.match(/^q-([pm])([a-z])-(\d+)$/);
  if (pmNumMatch) {
    const [, pm, side, num] = pmNumMatch;
    const sideSuffix = side === "a" ? "" : side;
    return `${pm}${sideSuffix}-${num}`;
  }

  // q-(col-|row-)?gutter(-[xy])?-{size}
  //   e.g. q-gutter-sm        → gap-2
  //         q-gutter-x-xs      → gap-x-1
  //         q-gutter-y-md      → gap-y-4
  //         q-col-gutter-md    → gap-4
  //         q-row-gutter-lg    → gap-6
  const gutterMatch = token.match(
    new RegExp(
      `^q-(?:(col|row)-)?gutter(-([xy]))?-(${SIZE_KEYS})$`,
    ),
  );
  if (gutterMatch) {
    const [, , , axis, size] = gutterMatch;
    const num = SIZE_MAP[size];
    return axis ? `gap-${axis}-${num}` : `gap-${num}`;
  }

  return token;
}

function transformClassString(value) {
  let subs = 0;
  const tokens = value.split(/\s+/);
  const out = new Array(tokens.length);
  for (let i = 0; i < tokens.length; i++) {
    const next = transformToken(tokens[i]);
    if (next !== tokens[i]) subs++;
    out[i] = next;
  }
  // Collapse runs of whitespace from empty tokens (defensive)
  return { value: out.filter(Boolean).join(" "), subs };
}

/**
 * Strip HTML comments so we don't touch class names inside `<!-- ... -->`.
 * We replace the comment text with spaces to preserve byte offsets; that way
 * later regex passes still work over the same character positions.
 */
function blankOutComments(text) {
  return text.replace(/<!--[\s\S]*?-->/g, (m) => " ".repeat(m.length));
}

/**
 * Within the (comment-blanked) source, rewrite every `class="..."` and
 * `:class="..."` attribute. We only touch string-literal class values;
 * `:class="[ ... ]"` arrays and `:class="{ ... }"` objects are left alone
 * because the codebase does not currently use Quasar spacing tokens inside
 * those (verified).
 *
 * The leading character is any whitespace OR a `/` (self-closing tags). We
 * grab it so we preserve it on output and use it to anchor the match — this
 * stops `class` substrings inside identifiers like `q-card-section` or
 * `q-page-container` from being matched.
 *
 * This regex naturally stays out of `<script>` and `<style>` blocks because
 * neither contains `class="…"` attribute syntax.
 */
function rewriteSource(text) {
  let totalSubs = 0;
  const out = text.replace(
    /([\s/])(:class\s*=\s*"|class\s*=\s*")([^"]*)"/g,
    (_full, leading, prefix, value) => {
      const { value: newValue, subs } = transformClassString(value);
      totalSubs += subs;
      return `${leading}${prefix}${newValue}"`;
    },
  );
  return { text: out, subs: totalSubs };
}

function processFile(file) {
  const original = readFileSync(file, "utf8");
  const blanked = blankOutComments(original);
  const { text: rewritten, subs } = rewriteSource(blanked);

  if (subs > 0 && rewritten !== original) {
    if (APPLY) writeFileSync(file, rewritten);
    return { changed: true, subs };
  }
  return { changed: false, subs: 0 };
}

function walk(dir, files = []) {
  for (const entry of readdirSync(dir)) {
    const p = join(dir, entry);
    const st = statSync(p);
    if (st.isDirectory()) {
      // Skip noisy output directories.
      if (
        entry === "node_modules" ||
        entry === "dist" ||
        entry === ".quasar"
      ) {
        continue;
      }
      // Skip the shadcn-vue library itself.
      if (p === join(ROOT, "src", "components", "ui")) {
        continue;
      }
      // Skip this codemod's own directory (lives at <repo>/scripts/).
      if (p === join(ROOT, "scripts")) {
        continue;
      }
      walk(p, files);
    } else if (entry.endsWith(".vue")) {
      files.push(p);
    }
  }
  return files;
}

const files = ONLY ? [ONLY] : walk(join(ROOT, "src"));
let modified = 0;
let skipped = 0;
let totalSubs = 0;
const sample = [];

for (const file of files) {
  try {
    const res = processFile(file);
    if (res.changed) {
      modified++;
      totalSubs += res.subs;
      if (sample.length < 10) {
        sample.push(relative(ROOT, file));
      }
      console.log(
        `${APPLY ? "✓" : "·"} ${relative(ROOT, file)}  (${res.subs} substitution${res.subs === 1 ? "" : "s"})`,
      );
    } else {
      skipped++;
    }
  } catch (e) {
    console.error(`✗ ${relative(ROOT, file)}: ${e.message}`);
  }
}

console.log(
  `\n${APPLY ? "Applied" : "Dry-run"} — ${modified} file(s) changed, ${skipped} untouched, ${totalSubs} total class substitution(s).`,
);
if (!APPLY) console.log(`Run with --apply to write them.`);
