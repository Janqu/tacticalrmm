import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import vm from "node:vm";
import test from "node:test";

const source = readFileSync(new URL("./router.mjs", import.meta.url), "utf8");
const fn = source.slice(source.indexOf("export function"), source.indexOf("export const router")).replace("export ", "");
const guard = vm.runInNewContext(`${fn}; guardRemoteRoute`);

test("isolated remote page keeps authenticated users and redirects unauthenticated users to existing login", () => {
  const moves = [];
  const location = { replace: path => moves.push(path), assign: () => assert.fail("unexpected navigation") };
  const route = { name: "RemoteBackground", fullPath: "/remotebackground/demo?agentPlatform=windows" };
  assert.equal(guard(route, {}, { loggedIn: true }, location), true);
  assert.equal(moves.length, 0);
  const auth = { loggedIn: false };
  assert.equal(guard(route, {}, auth, location), false);
  assert.equal(auth.next, route.fullPath);
  assert.deepEqual(moves, ["/login"]);
});

test("dashboard and expired session navigation leave the isolated page", () => {
  const moves = [], auth = { loggedIn: true };
  const location = { assign: path => moves.push(path), replace: () => assert.fail("unexpected login") };
  assert.equal(guard({ name: "Dashboard", path: "/", fullPath: "/" }, {}, auth, location), false);
  assert.equal(guard({ path: "/expired", fullPath: "/expired" }, { fullPath: "/remotebackground/demo" }, auth, location), false);
  assert.equal(auth.next, "/remotebackground/demo");
  assert.deepEqual(moves, ["/", "/expired"]);
});
