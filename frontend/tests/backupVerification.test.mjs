import { readFileSync } from "node:fs";
import vm from "node:vm";
import test from "node:test";
import assert from "node:assert/strict";
const code = readFileSync(new URL("../src/components/agents/BackupVerification.vue", import.meta.url), "utf8")
 .split("<script setup>")[1].split("</script>")[0].replace(/^import .*?;\n/gm, "");
function setup(fetch, verify = async () => ({id: 9,status:"queued"})) {
 let cleanup;
 const calls=[];
 const ctx={ref:v=>({value:v}),computed:fn=>({get value(){return fn()}}),defineProps:()=>({runId:3,source:"replica"}),onMounted(){},onBeforeUnmount:fn=>{cleanup=fn},window:{clearInterval(){}},fetchBackupVerifications:fetch,verifyBackupRun:async(...args)=>{calls.push(args);return verify()},cancelBackupVerification:async()=>{}};
 vm.createContext(ctx);vm.runInContext(code+";this.state={load,start,latest,busy,error};",ctx);
 return {...ctx.state,calls,cleanup:()=>cleanup()};
}
test("verification remains separate per copy, blocks duplicate starts and preserves errors",async()=>{
 const s=setup(async()=>[]);
 await s.load();await s.start();await s.start();
 assert.deepEqual(s.calls,[[3,"replica"]]);assert.equal(s.latest.value.status,"queued");
 const failed=setup(async()=>{throw new Error("offline")});
 await failed.load();await failed.start();
 assert.equal(failed.calls.length,0);assert.equal(failed.error.value,"offline");
});
test("late verification status cannot update a closed dialog",async()=>{
 let resolve;const s=setup(()=>new Promise(done=>{resolve=done}));
 const pending=s.load();s.cleanup();resolve([{status:"success"}]);await pending;
 assert.equal(s.latest.value,null);
});
