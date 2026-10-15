import { readFile } from 'node:fs/promises';
import test from 'node:test';
import assert from 'node:assert/strict';
const source = await readFile(new URL('../src/utils/hardwareChecks.js', import.meta.url), 'utf8');
const { hardwareCheckStatus, hardwareDefaults, hardwareKinds } = await import(`data:text/javascript;base64,${Buffer.from(source).toString('base64')}`);
test('missing and stale hardware evidence cannot be healthy', () => {
  const now = Date.parse('2026-10-03T10:00:00Z');
  assert.equal(hardwareCheckStatus({}, now).label, 'Noch nicht geprüft');
  const row = { run_interval: 300, check_result: { last_run: '2026-10-03T09:00:00Z', status: 'passing', extra_details: { hardware: { state: 'ok' } } } };
  assert.equal(hardwareCheckStatus(row, now).label, 'Messung überfällig');
  row.check_result.last_run = '2026-10-03T09:59:00Z';
  assert.equal(hardwareCheckStatus(row, now).tone, 'positive');
  row.check_result.extra_details.hardware.state = 'unknown';
  assert.equal(hardwareCheckStatus(row, now).label, 'Nicht prüfbar');
});
test('all eight check presets have explicit recovery and consistent thresholds', () => {
  assert.equal(hardwareKinds.length, 8);
  for (const kind of hardwareKinds) {
    const config = hardwareDefaults(kind.value);
    assert.equal(config.recovery_samples, 2);
    if (kind.unit) assert.ok(config.warning < config.critical && config.hysteresis < config.warning);
  }
});
