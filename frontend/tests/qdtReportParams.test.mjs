import { readFileSync } from "node:fs";
import test from "node:test";
import assert from "node:assert/strict";
const source = readFileSync(new URL("../src/utils/qdtReports.js", import.meta.url), "utf8");
const { reportQueryParams, templateFilters, reportTemplates } = await import(
  "data:text/javascript;base64," + Buffer.from(source).toString("base64")
);

test("every template in the catalogue is offered with its own filters only", () => {
  for (const template of reportTemplates) {
    const params = reportQueryParams(template.value, {});
    assert.equal(params.template, template.value);
    assert.equal(params.monitoring_type, "all");
    for (const [other, filters] of Object.entries(templateFilters)) {
      if (other === template.value) continue;
      for (const name of filters) {
        if ((templateFilters[template.value] ?? []).includes(name)) continue;
        assert.equal(params[name], undefined, `${template.value} must not send ${name}`);
      }
    }
  }
});

test("the backup template carries the RPO objective and no patch window", () => {
  const params = reportQueryParams("backup", { rpo_hours: 8 });
  assert.deepEqual(params, { template: "backup", monitoring_type: "all", rpo_hours: 8 });
  assert.equal(reportQueryParams("backup", {}).rpo_hours, 24);
});

test("out of range filters are clamped instead of failing validation", () => {
  assert.equal(reportQueryParams("backup", { rpo_hours: 0 }).rpo_hours, 1);
  assert.equal(reportQueryParams("backup", { rpo_hours: 99999 }).rpo_hours, 8760);
  assert.equal(reportQueryParams("backup", { rpo_hours: "abc" }).rpo_hours, 24);
  assert.equal(reportQueryParams("backup", { rpo_hours: 12.7 }).rpo_hours, 12);
  assert.equal(reportQueryParams("low_ram", { ram_below_gb: -5 }).ram_below_gb, 1);
  assert.equal(reportQueryParams("low_disk", { disk_free_below_percent: 500 }).disk_free_below_percent, 100);
  assert.equal(reportQueryParams("health", { patch_days: 0 }).patch_days, 1);
  assert.equal(reportQueryParams("health", { patch_days: 900 }).patch_days, 365);
});

test("an empty software query means all programs and is left out", () => {
  assert.equal(reportQueryParams("software", { software_query: "   " }).software_query, undefined);
  assert.equal(reportQueryParams("software", { software_query: "  Office  " }).software_query, "Office");
  assert.equal(reportQueryParams("software", { software_query: "x".repeat(200) }).software_query.length, 120);
});

test("device type and site scope are passed through, invalid values are not", () => {
  assert.equal(reportQueryParams("health", { monitoring_type: "server" }).monitoring_type, "server");
  assert.equal(reportQueryParams("health", { monitoring_type: "nonsense" }).monitoring_type, "all");
  assert.equal(reportQueryParams("health", { site_id: 4 }).site_id, 4);
  assert.equal(reportQueryParams("health", {}).site_id, undefined);
});
