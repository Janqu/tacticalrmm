#!/usr/bin/env node
/**
 * q-tooltip → shadcn-vue Tooltip codemod
 *
 * Replaces Quasar's <q-tooltip> with our @/components/ui/Tooltip.vue,
 * lifting the parent element into the #trigger slot.
 *
 * Handles the common case where the q-tooltip is the ONLY direct child
 * of its parent (which is true for ~95% of usages — tooltips on q-btn,
 * q-icon, q-checkbox, q-td etc.).
 *
 * Usage:
 *   node scripts/codemod-q-tooltip.mjs           # dry-run
 *   node scripts/codemod-q-tooltip.mjs --apply   # write changes
 */
import { readFileSync, writeFileSync, readdirSync, statSync } from "node:fs";
import { join, relative } from "node:path";

const ROOT = process.cwd();
const APPLY = process.argv.includes("--apply");

const stats = { files: 0, replaced: 0, skipped: [] };

// ----------------------------------------------------------------------------
// File discovery
// ----------------------------------------------------------------------------

function walk(dir, out = []) {
  for (const entry of readdirSync(dir)) {
    const p = join(dir, entry);
    if (statSync(p).isDirectory()) {
      if (entry === "node_modules" || entry === "dist" || entry === ".quasar" || entry === "ui") continue;
      walk(p, out);
    } else if (p.endsWith(".vue")) {
      out.push(p);
    }
  }
  return out;
}

// ----------------------------------------------------------------------------
// Helpers
// ----------------------------------------------------------------------------

// Compute a mask of which lines are inside HTML comments <!-- ... -->.
// Also accounts for a `<!--` opener that appears mid-line.
function computeCommentMask(lines) {
  const mask = new Array(lines.length).fill(false);
  let inComment = false;
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    if (inComment) {
      mask[i] = true;
      const closeIdx = line.indexOf("-->");
      if (closeIdx !== -1) {
        inComment = false;
        // After the close, anything on this line is OUTSIDE the comment.
        // We still mark it as in-comment above to be safe for our purposes.
      }
      continue;
    }
    // Look for `<!--` opener in this line
    const openIdx = line.indexOf("<!--");
    if (openIdx !== -1) {
      const closeIdx = line.indexOf("-->", openIdx + 4);
      if (closeIdx === -1) {
        // Opener without close on this line — entire line + following until close
        mask[i] = true;
        inComment = true;
      } else {
        // Single-line comment <!-- ... -->
        // Mark the line as in-comment (we treat the entire line as skipped)
        mask[i] = true;
      }
    }
  }
  return mask;
}

// Find the top-level <template> ... </template> block by tracking depth of
// <template> tags. SFCs always start with the top-level template.
function findTopTemplate(content) {
  const openRe = /<template(\s[^>]*)?>/g;
  const closeRe = /<\/template>/g;
  const openMatch = openRe.exec(content);
  if (!openMatch) return null;
  let depth = 1;
  const startOff = openMatch.index + openMatch[0].length;
  // Find next opening or closing
  let cursor = startOff;
  openRe.lastIndex = cursor;
  closeRe.lastIndex = cursor;
  while (depth > 0) {
    openRe.lastIndex = cursor;
    closeRe.lastIndex = cursor;
    const nextOpen = openRe.exec(content);
    const nextClose = closeRe.exec(content);
    if (!nextClose) return null;
    if (nextOpen && nextOpen.index < nextClose.index) {
      depth++;
      cursor = nextOpen.index + nextOpen[0].length;
    } else {
      depth--;
      cursor = nextClose.index + nextClose[0].length;
      if (depth === 0) {
        const inner = content.slice(startOff, nextClose.index);
        return {
          start: openMatch.index,
          end: cursor,
          openTag: openMatch[0],
          inner,
        };
      }
    }
  }
  return null;
}

function getIndent(line) {
  return (line.match(/^(\s*)/) || ["", ""])[1].length;
}

function extractTagName(line) {
  const m = line.match(/<\s*([A-Za-z][\w-]*)/);
  return m ? m[1] : null;
}

function extractInlineContent(text) {
  // For single-line q-tooltip, extract the inner text (between > and </q-tooltip>).
  // It may contain mustache interpolations like {{ var }}.
  // We return it as a single-element contentLines array.
  return [text];
}

// ----------------------------------------------------------------------------
// Find q-tooltip blocks (open line + close line + content text)
// ----------------------------------------------------------------------------

function findTooltipBlocks(lines) {
  const blocks = [];

  // Identify which lines are inside HTML comments so we skip them.
  const inComment = computeCommentMask(lines);

  for (let i = 0; i < lines.length; i++) {
    if (inComment[i]) continue;
    const line = lines[i];

    // self-closing <q-tooltip .../>
    const sc = line.match(/^(\s*)<q-tooltip\b([^>]*)\/>\s*$/);
    if (sc) {
      blocks.push({
        openLineIdx: i,
        closeLineIdx: i,
        indent: sc[1].length,
        attrs: sc[2].trim(),
        contentLines: [],
      });
      continue;
    }

    // Detect any line that contains an opening <q-tooltip ... — but NOT
    // closing </q-tooltip>. The opening tag may end on this line OR on a
    // subsequent line (in which case it looks like `>content` on the next line).
    const op = line.match(/^(\s*)<q-tooltip\b/);
    if (!op) continue;
    const indent = op[1].length;

    // Walk forward to find where the opening tag's `>` is (or where </q-tooltip>
    // appears on the same logical line).
    let scanIdx = i;
    let scanLine = line;
    while (
      !hasClosingBracket(scanLine) &&
      scanIdx + 1 < lines.length &&
      !inComment[scanIdx + 1]
    ) {
      scanIdx++;
      scanLine += "\n" + lines[scanIdx];
    }
    if (!hasClosingBracket(scanLine)) continue;

    // Extract attributes from scanLine (between <q-tooltip and the first `>`).
    // We search from the position right after `<q-tooltip`, accounting for any
    // leading whitespace in scanLine.
    const qTooltipPos = scanLine.indexOf("<q-tooltip");
    if (qTooltipPos === -1) continue;
    const openTagEnd = scanLine.indexOf(">", qTooltipPos + "<q-tooltip".length);
    if (openTagEnd === -1) continue;
    const openTagRaw = scanLine.slice(qTooltipPos + "<q-tooltip".length, openTagEnd);
    const attrs = openTagRaw.trim();
    const isOpeningSelfClosing = /\/\s*$/.test(openTagRaw);

    // If the opening tag is self-closing, no content/close to find.
    if (isOpeningSelfClosing) {
      blocks.push({
        openLineIdx: i,
        closeLineIdx: scanIdx,
        indent,
        attrs,
        contentLines: [],
      });
      continue;
    }

    // Check whether the rest of scanLine (after `>`) contains </q-tooltip>.
    // The closing `>` of the q-tooltip tag itself may be on a later line; we
    // need to extend scanLine to find it. The closing tag may be either
    // `</q-tooltip>` or `</q-tooltip` (with the `>` on a later line).
    let scanLineEx = scanLine;
    let scanIdxEx = scanIdx;
    const closeTooltipReInline = /<\/q-tooltip/;
    while (
      !closeTooltipReInline.test(scanLineEx) &&
      scanIdxEx + 1 < lines.length &&
      !inComment[scanIdxEx + 1]
    ) {
      scanIdxEx++;
      scanLineEx += "\n" + lines[scanIdxEx];
    }
    if (!closeTooltipReInline.test(scanLineEx)) continue;

    const afterOpenTag = scanLineEx.slice(openTagEnd + 1);
    // The closing `</q-tooltip` is somewhere in afterOpenTag; everything before
    // it (plus possibly across lines) is the content.
    const closeTooltipIdx = afterOpenTag.indexOf("</q-tooltip");
    if (closeTooltipIdx !== -1) {
      const inlineContent = afterOpenTag.slice(0, closeTooltipIdx);

      // Determine closeLineIdx: if the q-tooltip's `>` is on a line AFTER
      // </q-tooltip>, we need to include that line. Walk forward looking
      // for a `>` that's not part of the closing tag.
      const closeTooltipEndIdx = (scanLineEx.length - afterOpenTag.length) + closeTooltipIdx + "</q-tooltip".length;
      let blockCloseIdx = scanIdxEx;
      const afterClose = scanLineEx.slice(closeTooltipEndIdx);
      if (!afterClose.match(/^\s*>/)) {
        // The `>` is on a later line. Extend scanIdxEx to include it.
        while (
          blockCloseIdx + 1 < lines.length &&
          !lines[blockCloseIdx + 1].match(/^\s*>/) &&
          !inComment[blockCloseIdx + 1]
        ) {
          blockCloseIdx++;
        }
        if (blockCloseIdx + 1 < lines.length && lines[blockCloseIdx + 1].match(/^\s*>/)) {
          blockCloseIdx++;
        }
      }

      blocks.push({
        openLineIdx: i,
        closeLineIdx: blockCloseIdx,
        indent,
        attrs,
        contentLines: [inlineContent],
      });
      continue;
    }

    // Multi-line: search for matching </q-tooltip>. The closing tag can be
    // at the end of a line that also has content, or on its own line.
    const closeRe = /<\/q-tooltip>\s*$/;
    let closeIdx = -1;
    for (let j = scanIdx + 1; j < lines.length; j++) {
      if (inComment[j]) continue;
      if (closeRe.test(lines[j])) {
        closeIdx = j;
        break;
      }
    }
    if (closeIdx === -1) continue;

    const contentLines = lines.slice(scanIdx + 1, closeIdx);

    blocks.push({
      openLineIdx: i,
      closeLineIdx: closeIdx,
      indent,
      attrs,
      contentLines,
    });
  }
  return blocks;
}

// ----------------------------------------------------------------------------
// Skip reasons
// ----------------------------------------------------------------------------

function skipReason(attrs) {
  if (/\bv-if\b/.test(attrs)) return "v-if on q-tooltip (cannot lift into Tooltip wrapper)";
  if (/\bv-else\b/.test(attrs)) return "v-else on q-tooltip (sibling tooltip)";
  if (/\bmax-width\s*=/.test(attrs)) return "max-width attribute";
  if (/\banchor\s*=/.test(attrs) || /\bself\s*=/.test(attrs)) return "anchor/self positioning";
  if (/\bcontent-class\s*=/.test(attrs)) return "content-class attribute";
  if (/\bstyle\s*=/.test(attrs)) return "inline style";
  if (/\btransition-show\s*=/.test(attrs) || /\btransition-hide\s*=/.test(attrs)) return "transition-show/hide";
  return null;
}

// Detect if the parent element's opening tag (combined) has v-if/v-else/v-else-if
// — wrapping such an element in a Tooltip can break Vue's v-if/v-else sibling chain.
function parentHasVIfOrVElse(combined) {
  return /\bv-(if|else(-if)?)\b/.test(combined);
}

// ----------------------------------------------------------------------------
// Walk backward to find the parent opening tag at strictly less indent.
// The opening tag may span multiple lines: <Tag ...\n  ...\n  > or <Tag .../>
//
// Strategy:
//   - Walk backward from fromLineIdx - 1.
//   - Skip blank lines and comments.
//   - Skip lines whose indent is < blockIndent but don't start a tag (these
//     are continuations of the parent's multi-line opening tag, like
//     `            >`).
//   - When we find a line with indent < blockIndent that STARTS a tag
//     (`<TagName ...`), that's the start of the parent open tag.
// ----------------------------------------------------------------------------

function findParentOpen(lines, fromLineIdx, blockIndent) {
  for (let i = fromLineIdx - 1; i >= 0; i--) {
    const line = lines[i];
    const trimmed = line.trim();
    if (trimmed === "" || trimmed.startsWith("<!--")) continue;
    const indent = getIndent(line);
    if (indent >= blockIndent) continue;

    // Must start with <TagName
    const tagStart = line.match(/^(\s*)<([A-Za-z][\w-]*)\b/);
    if (!tagStart) {
      // This line has less indent but doesn't start a tag — likely a
      // continuation of a multi-line parent open tag's `>` line, e.g.
      // `            >` on its own line. Keep walking back.
      continue;
    }

    // Find the end of this opening tag (it may span multiple lines)
    let endIdx = i;
    let combined = line;
    while (!hasClosingBracket(combined) && endIdx + 1 < fromLineIdx) {
      endIdx++;
      combined += "\n" + lines[endIdx];
    }
    if (!hasClosingBracket(combined)) return null;

    const tagName = tagStart[2];
    const isSelfClosing = /\/>\s*(<!--[\s\S]*?-->)?\s*$/.test(combined);
    return {
      idx: i,
      endIdx,
      indent,
      tagName,
      isSelfClosing,
      line,
      combined,
    };
  }
  return null;
}

function hasClosingBracket(s) {
  // Look for `>` or `/>` that's not inside an attribute string.
  // Simple heuristic: count `<` and `>` outside of quotes — but for our purposes,
  // we can scan and look for `>` followed by end-of-string or whitespace/comment.
  let inQuote = null;
  for (let i = 0; i < s.length; i++) {
    const c = s[i];
    if (inQuote) {
      if (c === inQuote && s[i - 1] !== "\\") inQuote = null;
      continue;
    }
    if (c === '"' || c === "'") {
      inQuote = c;
      continue;
    }
    if (c === ">") return true;
  }
  return false;
}

// ----------------------------------------------------------------------------
// Walk forward from a line to find the parent's matching </tag>
// at the parent's indent. Search starts AFTER the (possibly multi-line)
// opening tag.
// ----------------------------------------------------------------------------

function findParentClose(lines, searchStartIdx, parentIndent, tagName) {
  const closeRe = new RegExp(`^(\\s*)</${tagName}>\\s*$`);
  for (let i = searchStartIdx; i < lines.length; i++) {
    const line = lines[i];
    const trimmed = line.trim();
    if (trimmed === "" || trimmed.startsWith("<!--")) continue;
    const m = line.match(closeRe);
    if (m && m[1].length === parentIndent) {
      return { idx: i, line };
    }
  }
  return null;
}

// ----------------------------------------------------------------------------
// Check whether the parent contains ONLY the q-tooltip block between its
// (multi-line) opening tag and closing tag (ignoring blank lines).
// ----------------------------------------------------------------------------

function onlyContainsTooltipBlock(parentOpenEndIdx, parentCloseIdx, block) {
  for (let i = parentOpenEndIdx + 1; i < parentCloseIdx; i++) {
    if (i >= block.openLineIdx && i <= block.closeLineIdx) continue;
    if (lines[i].trim() === "") continue;
    return false;
  }
  return true;
}

// Top-level helper shared by renderSpec and the transform
let lines;

// ----------------------------------------------------------------------------
// Extract tooltip text content. Returns a "render spec".
// ----------------------------------------------------------------------------

function renderSpec(block, innerIndent) {
  const content = block.contentLines.join("\n").trim();
  if (content === "") {
    return { kind: "empty", body: "" };
  }

  // Determine the indent of the content (relative to its containing block)
  // We dedent so it sits at innerIndent.
  const blockInnerLines = block.contentLines.filter((l) => l.trim() !== "");
  const blockInnerIndents = blockInnerLines.map((l) => getIndent(l));
  const minInner = Math.min(...blockInnerIndents);

  const dedented = block.contentLines
    .map((l) => (l.trim() === "" ? "" : l.slice(minInner)))
    .join("\n")
    .replace(/^\s*\n/, "")
    .replace(/\n\s*$/, "");

  // Detect {{ ... }} interpolation-only content (one or more expressions).
  // Examples: "{{ var }}", "{{ a }} and {{ b }}"
  const interpolationOnly =
    !dedented.includes("\n") &&
    dedented.replace(/\{\{[\s\S]*?\}\}/g, "").trim() === "";

  if (interpolationOnly) {
    // Extract the inner expressions, wrap in parens, produce a JS expression.
    const parts = [];
    const re = /\{\{([\s\S]*?)\}\}/g;
    let m;
    while ((m = re.exec(dedented)) !== null) {
      parts.push(`(${m[1].trim()})`);
    }
    const expr = parts.join(" + ");
    return { kind: "expr", body: expr };
  }

  // Single-line plain text (no {{ }}, no HTML) → wrap as quoted string for :content
  if (!dedented.includes("\n") && !/<[A-Za-z]/.test(dedentWithoutComments(dedented))) {
    return { kind: "string", body: dedented };
  }

  // Multi-line / HTML — emit as default slot body, indented
  const body = dedented
    .split("\n")
    .map((l) => `${innerIndent}${l}`)
    .join("\n");
  return { kind: "slot", body };
}

function dedentWithoutComments(s) {
  return s.replace(/<!--[\s\S]*?-->/g, "");
}

// ----------------------------------------------------------------------------
// Add Tooltip import to the script block (if not already present).
// ----------------------------------------------------------------------------

function addTooltipImport(content) {
  const m = content.match(/<script([^>]*)>([\s\S]*?)<\/script>/);
  if (!m) return content;
  const scriptOpen = m[0].slice(0, m[0].indexOf(">") + 1);
  const scriptBody = m[2];
  const scriptClose = "</script>";
  const absStart = m.index;
  const absEnd = m.index + m[0].length;

  if (/from\s+["']@\/components\/ui\/Tooltip\.vue["']/.test(scriptBody)) return content;

  const importLine = `import Tooltip from "@/components/ui/Tooltip.vue";\n`;

  // Try to find an existing import from @/components/ui
  const uiImportRe = /(import\s+[\s\S]*?\s+from\s+["']@\/components\/ui\/[^"']+["'];?\n)/;
  const uiMatch = scriptBody.match(uiImportRe);
  if (uiMatch) {
    const newBody =
      scriptBody.slice(0, uiMatch.index + uiMatch[0].length) +
      importLine +
      scriptBody.slice(uiMatch.index + uiMatch[0].length);
    return content.slice(0, absStart) + scriptOpen + newBody + scriptClose + content.slice(absEnd);
  }

  // Otherwise insert after the first import
  const firstImport = scriptBody.match(/^(import\s+[^;]+;\s*\n)/m);
  if (firstImport) {
    const newBody =
      scriptBody.slice(0, firstImport.index + firstImport[0].length) +
      importLine +
      scriptBody.slice(firstImport.index + firstImport[0].length);
    return content.slice(0, absStart) + scriptOpen + newBody + scriptClose + content.slice(absEnd);
  }

  return content;
}

// ----------------------------------------------------------------------------
// Main per-file transform
// ----------------------------------------------------------------------------

function transformFile(content) {
  const tmplMatch = findTopTemplate(content);
  if (!tmplMatch) return { content, replaced: 0, skipped: [] };
  const tmplInner = tmplMatch.inner;
  const tmplStartOff = tmplMatch.start + tmplMatch.openTag.length;
  const tmplEndOff = tmplMatch.end - "</template>".length;

  lines = tmplInner.split("\n");
  const blocks = findTooltipBlocks(lines);

  // Build edit operations
  const edits = []; // { startIdx, endIdx (inclusive), replacement }
  const fileSkips = [];

  for (const blk of blocks) {
    const reason = skipReason(blk.attrs);
    if (reason) {
      fileSkips.push({ line: blk.openLineIdx + 1, reason });
      continue;
    }

    const parentOpen = findParentOpen(lines, blk.openLineIdx, blk.indent);
    if (!parentOpen) {
      fileSkips.push({ line: blk.openLineIdx + 1, reason: "no parent opening tag found" });
      continue;
    }
    if (parentOpen.tagName === "template" || parentOpen.tagName === "q-tooltip") {
      fileSkips.push({ line: blk.openLineIdx + 1, reason: `parent is <${parentOpen.tagName}>` });
      continue;
    }
    if (parentHasVIfOrVElse(parentOpen.combined)) {
      fileSkips.push({ line: blk.openLineIdx + 1, reason: "parent has v-if/v-else/v-else-if (wrapping would break v-if chain)" });
      continue;
    }
    if (parentOpen.isSelfClosing) {
      fileSkips.push({ line: blk.openLineIdx + 1, reason: "parent is self-closing" });
      continue;
    }

    const parentClose = findParentClose(lines, parentOpen.endIdx + 1, parentOpen.indent, parentOpen.tagName);
    if (!parentClose) {
      fileSkips.push({ line: blk.openLineIdx + 1, reason: `no </${parentOpen.tagName}> found` });
      continue;
    }

    // Check if parent has ONLY the q-tooltip as content
    const onlyTooltip = onlyContainsTooltipBlock(parentOpen.endIdx, parentClose.idx, blk);

    // Skip the "convert parent to self-closing" case when the parent's open tag
    // has `>` followed by text content (because the text would be lost).
    // We can still wrap via the "parent has other content" branch.
    let parentOpenEndsWithContent = false;
    if (onlyTooltip) {
      const combined = parentOpen.combined;
      // Look for `>` that's NOT at the very end of the combined string.
      const gtIdx = combined.lastIndexOf(">");
      if (gtIdx !== -1 && gtIdx < combined.length - 1) {
        const trailing = combined.slice(gtIdx + 1);
        if (trailing.trim() !== "") {
          parentOpenEndsWithContent = true;
        }
      }
    }

    const parentIndent = parentOpen.indent;
    const parentIndentStr = " ".repeat(parentIndent);
    const triggerIndent = " ".repeat(parentIndent + 2);
    const innerIndent = " ".repeat(parentIndent + 4);

    const spec = renderSpec(blk, innerIndent);

    let tooltipOpenLine, tooltipCloseLine;
    if (spec.kind === "empty") {
      tooltipOpenLine = `${parentIndentStr}<Tooltip>`;
      tooltipCloseLine = `${parentIndentStr}</Tooltip>`;
    } else if (spec.kind === "expr") {
      tooltipOpenLine = `${parentIndentStr}<Tooltip :content="${escapeAttr(spec.body)}">`;
      tooltipCloseLine = `${parentIndentStr}</Tooltip>`;
    } else if (spec.kind === "string") {
      // Plain string → quote it for the :content prop
      tooltipOpenLine = `${parentIndentStr}<Tooltip :content="${escapeAttr(JSON.stringify(spec.body))}">`;
      tooltipCloseLine = `${parentIndentStr}</Tooltip>`;
    } else {
      tooltipOpenLine = `${parentIndentStr}<Tooltip>`;
      tooltipCloseLine = `${parentIndentStr}</Tooltip>`;
    }

    const triggerOpenLine = `${triggerIndent}<template #trigger>`;
    const triggerCloseLine = `${triggerIndent}</template>`;

    // The lines from parentOpen.idx to parentClose.idx (inclusive) form the
    // original parent element. We'll splice them out and replace with our wrapper.
    //
    // Two cases:
    //  A) Parent has ONLY the q-tooltip → convert parent to self-closing inside trigger.
    //  B) Parent has other content → keep all those lines (minus q-tooltip), re-indented.

    const origLines = lines.slice(parentOpen.idx, parentClose.idx + 1);

    let replacement;
    if (onlyTooltip && !parentOpenEndsWithContent) {
      // Convert parent open to self-closing.
      // The opening tag may span multiple lines; we collapse it into one.
      const combined = parentOpen.combined;
      // Strip the trailing `>` (which may be followed by whitespace). The `>`
      // ends the opening tag; if there's text content after it on the same line,
      // that's text content of the parent element (not part of the opening tag).
      // We strip just the `>` plus any whitespace, leaving the trailing content.
      const withoutClose = combined.replace(/\s*(\/?)>(\s*)(?=[\s\S]*?$)/m, "");
      const linesWO = withoutClose.split("\n");
      // Re-indent: each non-empty line's leading whitespace gets replaced
      // by `triggerIndent` (preserving any relative alignment within attributes).
      const reindented = linesWO
        .map((l) => {
          if (l.trim() === "") return l;
          // Strip leading whitespace, then re-add triggerIndent.
          return triggerIndent + l.trimStart();
        })
        .join("\n");

      const newParentLine = `${reindented} />`;
      const replacementLines = newParentLine.split("\n");

      replacement = [
        tooltipOpenLine,
        triggerOpenLine,
        ...replacementLines,
        triggerCloseLine,
        tooltipCloseLine,
      ];
    } else {
      // Keep all original parent lines, but:
      //   - re-indent each by +2 spaces
      //   - skip the q-tooltip block lines
      //   - the opening tag's first line keeps its content; subsequent lines of a
      //     multi-line opening tag also get re-indented
      const indentStr = " ".repeat(2);
      const keptLines = [];
      for (let i = 0; i < origLines.length; i++) {
        if (i >= blk.openLineIdx - parentOpen.idx && i <= blk.closeLineIdx - parentOpen.idx) {
          continue;
        }
        const ln = origLines[i];
        // Don't indent blank lines
        if (ln.trim() === "") {
          keptLines.push(ln);
        } else {
          keptLines.push(indentStr + ln);
        }
      }

      // If the spec has a slot body, append it as default-slot content of Tooltip
      const slotLines = spec.kind === "slot"
        ? spec.body.split("\n")
        : [];

      replacement = [
        tooltipOpenLine,
        triggerOpenLine,
        ...keptLines,
        triggerCloseLine,
        ...slotLines,
        tooltipCloseLine,
      ];
    }

    edits.push({
      startIdx: parentOpen.idx,
      endIdx: parentClose.idx,
      replacement,
      line: parentOpen.idx + 1,
    });
  }

  if (edits.length === 0) {
    return { content, replaced: 0, skipped: fileSkips };
  }

  // Apply edits in REVERSE order so earlier indices remain valid.
  edits.sort((a, b) => b.startIdx - a.startIdx);
  for (const e of edits) {
    lines.splice(e.startIdx, e.endIdx - e.startIdx + 1, ...e.replacement);
  }

  const newInner = lines.join("\n");
  let newContent =
    content.slice(0, tmplStartOff) +
    newInner +
    content.slice(tmplEndOff);

  if (edits.length > 0) {
    // Only add Tooltip import if we'll actually use Tooltip in the template.
    if (newInner.includes("<Tooltip")) {
      newContent = addTooltipImport(newContent);
      newContent = registerTooltipComponent(newContent);
    }
  }

  return { content: newContent, replaced: edits.length, skipped: fileSkips };
}

// Register Tooltip in Options API components so it's not flagged as unused.
function registerTooltipComponent(content) {
  // Only relevant for <script> (Options API), not <script setup>.
  const m = content.match(/<script([^>]*)>([\s\S]*?)<\/script>/);
  if (!m) return content;
  const scriptOpen = m[0].slice(0, m[0].indexOf(">") + 1);
  const scriptBody = m[2];
  const scriptClose = "</script>";
  const absStart = m.index;
  const absEnd = m.index + m[0].length;

  // Skip <script setup> files — they auto-import components.
  if (/setup\b/.test(scriptOpen)) return content;

  // If Tooltip is already in components, skip.
  if (/components\s*:\s*\{[\s\S]*?\bTooltip\b[\s\S]*?\}/.test(scriptBody)) {
    return content;
  }

  // Find the components: { ... } block.
  const compRe = /(components\s*:\s*\{)([\s\S]*?)(\})/m;
  const compMatch = scriptBody.match(compRe);
  if (compMatch) {
    // Insert "Tooltip," before the closing brace.
    const needsComma = !compMatch[2].trim().endsWith(",");
    const newCompBody =
      compMatch[1] +
      compMatch[2] +
      (needsComma ? ",\n    " : "\n    ") +
      "Tooltip," +
      compMatch[3];
    const newBody =
      scriptBody.slice(0, compMatch.index) +
      newCompBody +
      scriptBody.slice(compMatch.index + compMatch[0].length);
    return (
      content.slice(0, absStart) +
      scriptOpen +
      newBody +
      scriptClose +
      content.slice(absEnd)
    );
  }

  // No components block — add one inside `export default { ... }`.
  // Find the `export default {` line and insert components: { Tooltip } as the first property.
  const exportRe = /(export\s+default\s*\{)/;
  const exportMatch = scriptBody.match(exportRe);
  if (!exportMatch) return content;

  const insertIdx = exportMatch.index + exportMatch[0].length;
  const newBody =
    scriptBody.slice(0, insertIdx) +
    "\n  components: { Tooltip }," +
    scriptBody.slice(insertIdx);
  return (
    content.slice(0, absStart) +
    scriptOpen +
    newBody +
    scriptClose +
    content.slice(absEnd)
  );
}

export { transformFile, findTopTemplate };

function escapeAttr(s) {
  return s.replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
}

// ----------------------------------------------------------------------------
// Drive
// ----------------------------------------------------------------------------

function run() {
  const files = walk(join(ROOT, "src"));
  for (const file of files) {
    stats.files++;
    const original = readFileSync(file, "utf8");
    const result = transformFile(original);
    if (result.replaced > 0) {
      stats.replaced += result.replaced;
      if (APPLY) writeFileSync(file, result.content, "utf8");
      console.log(
        `${APPLY ? "✓" : "•"} ${relative(ROOT, file)}: ${result.replaced} replaced${result.skipped.length ? `, ${result.skipped.length} skipped` : ""}`,
      );
      for (const sk of result.skipped) {
        console.log(`    skip line ${sk.line}: ${sk.reason}`);
        stats.skipped.push({ file: relative(ROOT, file), ...sk });
      }
    } else if (result.skipped.length > 0) {
      console.log(`⊘ ${relative(ROOT, file)}: 0 replaced, ${result.skipped.length} skipped`);
      for (const sk of result.skipped) {
        console.log(`    skip line ${sk.line}: ${sk.reason}`);
        stats.skipped.push({ file: relative(ROOT, file), ...sk });
      }
    }
  }

  console.log("\n=== Summary ===");
  console.log(`Files scanned: ${stats.files}`);
  console.log(`Tooltips replaced: ${stats.replaced}`);
  console.log(`Tooltips skipped: ${stats.skipped.length}`);
  console.log(APPLY ? "Changes WRITTEN to disk." : "Dry-run only. Use --apply to write.");
}

// Auto-run when invoked as the main module
import { fileURLToPath } from "node:url";
if (process.argv[1] && fileURLToPath(import.meta.url) === process.argv[1]) {
  run();
}
