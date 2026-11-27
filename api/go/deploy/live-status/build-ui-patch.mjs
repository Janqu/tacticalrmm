import { readFileSync, writeFileSync, mkdirSync } from 'node:fs';
import { createRequire } from 'node:module';
import { resolve } from 'node:path';

// Patch the active production controllers without republishing unrelated UI changes.
const [frontend, storesFile, summaryFile, output] = process.argv.slice(2);
if (!output) throw new Error('usage: node build-ui-patch.mjs frontend stores.js summary.js output-dir');
const require = createRequire(resolve(frontend, 'package.json'));
const { transformSync } = require('esbuild');
function replaceOnce(source, before, after) {
  if (source.split(before).length !== 2) throw new Error(`Expected exactly one anchor: ${before}`);
  return source.replace(before, after);
}
let helper = transformSync(readFileSync(resolve(frontend, 'src/utils/agentPresence.ts'), 'utf8'), { loader: 'ts', format: 'esm' }).code;
helper = helper.replace('export ', '').replace(/\bapplyAgentPresence\b/g, 'qdtApplyPresence');
let stores = readFileSync(storesFile, 'utf8');
stores = replaceOnce(stores, 'r.value=h.days_until_cert_expires', 'r.value=h.days_until_cert_expires,Array.isArray(h.agents)&&f().applyPresence(h.agents)');
stores = replaceOnce(stores, 'agents:[],agentTableLoading:', 'agents:[],agentStatuses:{},agentTableLoading:');
stores = replaceOnce(stores, 'this.agents=a}', 'this.agents=a;for(const row of this.agents)qdtApplyPresence(row,this.agentStatuses[row.agent_id])}');
stores = replaceOnce(stores, 'setAgentPlatform(e){', 'applyPresence(rows){this.agentStatuses=Object.fromEntries(rows.map(row=>[row.agent_id,row]));for(const row of this.agents)qdtApplyPresence(row,this.agentStatuses[row.agent_id])},setAgentPlatform(e){');
stores += `\n${helper}\nexport{qdtApplyPresence};\n`;
let summary = readFileSync(summaryFile, 'utf8');
summary = 'import{qdtApplyPresence}from"./tools1-patch17-D1zpoUh6.js";\n' + summary;
summary = replaceOnce(summary, 'be(t,I=>{I&&w()})', 'be([f,()=>mt().agentStatuses[t.value]],([row,presence])=>{row?.agent_id===t.value&&qdtApplyPresence(row,presence)}),be(t,I=>{I&&w()})');
mkdirSync(output, { recursive: true });
writeFileSync(resolve(output, 'tools1-patch17-D1zpoUh6.js'), stores);
writeFileSync(resolve(output, 'tools1-patch17-BDLBw-Xj.js'), summary);
