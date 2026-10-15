import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

const view = readFileSync(
  new URL("../src/views/TakeControl.vue", import.meta.url),
  "utf8",
);
const agents = readFileSync(
  new URL("../src/api/agents.js", import.meta.url),
  "utf8",
);
const routes = readFileSync(
  new URL("../src/router/routes.js", import.meta.url),
  "utf8",
);
const nginx = readFileSync(new URL("../nginx.conf", import.meta.url), "utf8");
const websocket = readFileSync(
  new URL("../src/websocket/websocket.ts", import.meta.url),
  "utf8",
);

test("take control uses only the native Go remote-control contract", () => {
  assert.match(agents, /remote-control\/session\//);
  assert.match(
    agents,
    /agent\/\$\{encodeURIComponent\(agent_id\)\}\/remote-control\/\$\{encodeURIComponent\(session_id\)\}/,
  );
  assert.match(
    view,
    /createAgentRemoteControlSession\([\s\n]*params\.agent_id/,
  );
  assert.match(view, /action: "start", \.\.\.viewport\(\)/);
  assert.match(view, /action: "input",[\s\n]*event:/);
  assert.match(view, /action: "resize", \.\.\.viewport\(\)/);
  assert.match(view, /action: "display", monitor_id: monitorID/);
  assert.match(view, /message\.monitors, message\.selected_monitor/);
  assert.match(view, /JSON\.stringify\(\{ action: "stop" \}\)/);
  assert.doesNotMatch(view, /iframe|meshcentral|Mesh-Agent|recover/i);
  assert.doesNotMatch(view, /useAuthStore|auth\.token/);
  assert.match(agents, /getWSUrl\([\s\S]*?,[\s\n]*null,[\s\n]*\)/);
  assert.match(websocket, /if \(token != null\)[\s\n]*url\.searchParams\.set/);
});

test("take control limits frames and sends input only from its focused canvas", () => {
  assert.match(view, /image\\\/\(jpeg\|png\)/);
  assert.match(view, /data\.length > 480 \* 1024/);
  assert.match(view, /image\.naturalWidth > 16384/);
  assert.match(view, /image\.naturalHeight > 16384/);
  assert.match(
    view,
    /image\.naturalWidth \* image\.naturalHeight > 7680 \* 4320/,
  );
  assert.match(view, /frameNumber = -1/);
  assert.match(view, /if \(document\.activeElement !== canvas\.value\) return/);
  assert.match(view, /setPointerCapture\(event\.pointerId\)/);
  assert.match(view, /deltaMode: event\.deltaMode/);
  assert.match(
    view,
    /if \(focused\.value\)[\s\n]*send\(\{[\s\n]*action: "input"/,
  );
  assert.match(view, /onBeforeUnmount[\s\S]*closeSocket\(true\)/);
  assert.match(view, /const attempt = \+\+connectionAttempt/);
  assert.match(view, /stopped \|\| attempt !== connectionAttempt/);
  assert.match(view, /typeof session_id !== "string"/);
  assert.match(view, /if \(attempt === connectionAttempt\)/);
  assert.match(view, /attempt !== connectionAttempt \|\|/);
  assert.match(view, /generation !== frameGeneration \|\|/);
  assert.doesNotMatch(view, /autoReconnect/);
});

test("take control clipboard is bounded, permission-aware, and streaming-only", () => {
  assert.match(view, /v-if="connectionState === 'streaming'"[\s\S]*?pullClipboard[\s\S]*?pushClipboard/);
  assert.match(view, /aria-label="Remote-Zwischenablage lokal kopieren"/);
  assert.match(view, /aria-label="Lokale Zwischenablage zum Remote-Gerät senden"/);
  assert.match(view, /clipboardPullPending\.value\) return/);
  assert.match(view, /send\(\{ action: "clipboard", operation: "pull" \}\)/);
  assert.match(view, /navigator\.clipboard\.readText\(\)/);
  assert.match(view, /send\(\{ action: "clipboard", operation: "push", text \}\)/);
  assert.match(view, /navigator\.clipboard\.writeText\(text\)/);
  assert.match(view, /new TextEncoder\(\)\.encode\(text\)\.length <= 64 \* 1024/);
  assert.match(view, /\\u0000-\\u0008\\u000b\\u000c\\u000e-\\u001f\\u007f-\\u009f/);
  assert.match(view, /message\.action === "clipboard"[\s\S]*?receiveClipboard\(message\.text\)/);
  assert.match(view, /function clearClipboardPending\(\)[\s\S]*?clipboardPullPending\.value = false/);
  assert.match(view, /function closeSocket\(notifyAgent\) \{[\s\n]*clearClipboardPending\(\)/);
  assert.match(view, /Browserzugriff auf die Zwischenablage wurde verweigert/);
  assert.match(view, /if \(!send\(\{ action: "clipboard", operation: "pull" \}\)\)[\s\n]*clipboardPullPending\.value = false/);
  assert.match(view, /if \(!send\(\{ action: "clipboard", operation: "push", text \}\)\)[\s\n]*clipboardPushPending\.value = false/);
  assert.match(view, /if \(socket\?\.readyState !== WebSocket\.OPEN\) return false/);
  assert.doesNotMatch(view, /console\.(?:log|debug|info|warn|error)\([^\n]*clipboard/i);
});

test("clipboard validation mirrors the backend text boundary", () => {
  const declaration = view.match(/function validClipboardText\(text\) \{[\s\S]*?\n\}/)[0];
  const validClipboardText = new Function(`${declaration}; return validClipboardText;`)();
  assert.equal(validClipboardText("hello\tworld\nnext\rline"), true);
  assert.equal(validClipboardText("x".repeat(64 * 1024)), true);
  assert.equal(validClipboardText("€".repeat(21846)), false);
  assert.equal(validClipboardText("bad\u0000text"), false);
  assert.equal(validClipboardText("bad\u0085text"), false);
  assert.equal(validClipboardText(null), false);
});

test("take control exposes only curated native shortcuts while streaming", () => {
  for (const [name, label] of [
    ["ctrl_shift_escape", "Ctrl+Shift+Esc"],
    ["alt_tab", "Alt+Tab"],
    ["alt_f4", "Alt+F4"],
    ["win_d", "Win+D"],
    ["win_r", "Win+R"],
    ["win_l", "Win+L"],
    ["ctrl_alt_end", "Ctrl+Alt+End"],
  ]) {
    assert.match(view, new RegExp(`name: "${name}", label: "${label.replaceAll("+", "\\+")}"`));
  }
  assert.doesNotMatch(view, /ctrl_alt_delete/);
  assert.match(view, /aria-label="Remote-Tastenkombination senden"/);
  assert.match(view, /connectionState\.value === "streaming"[\s\S]*?shortcutOptions\.some/);
  assert.match(view, /send\(\{ action: "shortcut", name \}\)/);
  assert.match(view, /message\.code === "unsupported_shortcut"/);
  assert.match(view, /message\.code === "unsupported_secure_attention"/);
  assert.match(view, /unsupported_secure_attention"[\s\S]*?\$q\.notify/);
});

test("take control coalesces pointer moves and resize work per animation frame", () => {
  assert.match(view, /if \(event\.type !== "pointermove"\) cancelPointerMove\(\)/);
  assert.match(view, /const message = \{[\s\S]*?x: Math\.min[\s\S]*?buttons: event\.buttons/);
  assert.match(view, /if \(event\.type === "pointermove"\) \{[\s\S]*?queuedPointerMove = message/);
  assert.match(view, /if \(!pointerMoveFrame\)[\s\n]*pointerMoveFrame = requestAnimationFrame/);
  assert.match(view, /const queued = queuedPointerMove;[\s\S]*?queuedPointerMove = undefined;[\s\S]*?if \(queued\) send\(queued\)/);
  assert.match(view, /function cancelPointerMove\(\)[\s\S]*?cancelAnimationFrame\(pointerMoveFrame\)/);
  assert.match(view, /function sendResize\(\) \{[\s\S]*?if \(resizeFrame\) return;[\s\S]*?requestAnimationFrame/);
  assert.match(view, /function closeSocket\(notifyAgent\) \{[\s\S]*?cancelAnimationWork\(\)/);
  assert.match(view, /if \(resizeFrame\) cancelAnimationFrame\(resizeFrame\)/);
});

test("take control fullscreen follows the native Fullscreen API", () => {
  assert.match(view, /aria-label="fullscreen \? 'Vollbild beenden' : 'Vollbild öffnen'"/);
  assert.match(view, /document\.fullscreenElement === stage\.value/);
  assert.match(view, /await document\.exitFullscreen\(\)/);
  assert.match(view, /await stage\.value\?\.requestFullscreen\(\)/);
  assert.match(view, /document\.addEventListener\("fullscreenchange", syncFullscreen\)/);
  assert.match(view, /document\.removeEventListener\("fullscreenchange", syncFullscreen\)/);
  assert.match(view, /Vollbildmodus konnte nicht geändert werden/);
  assert.match(view, /\.remote-stage:fullscreen/);
});

test("take control route requires login and frontend entrypoints are not stale-cached", () => {
  assert.match(
    routes,
    /path: "\/takecontrol\/:agent_id"[\s\S]*?requireAuth: true/,
  );
  assert.match(nginx, /location = \/index\.html[\s\S]*?no-cache/);
  assert.match(nginx, /location = \/env-config\.js[\s\S]*?no-store/);
});
