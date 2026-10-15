import { readFileSync } from "node:fs";
import vm from "node:vm";
import test from "node:test";
import assert from "node:assert/strict";

function mount(api = {}) {
  const source = readFileSync(
    new URL("../src/components/qdt/MobileDevices.vue", import.meta.url),
    "utf8",
  )
    .split("<script setup>")[1]
    .split("</script>")[0]
    .replace(/^import .*?;\n/gms, "");
  const context = {
    setTimeout: () => 1,
    clearTimeout() {},
    QRCode: { toDataURL: async (code) => "data:image/png;base64," + code },
    ref: (value) => ({ value }),
    computed: (fn) => ({
      get value() {
        return fn();
      },
    }),
    defineEmits() {},
    onMounted() {},
    onBeforeUnmount() {},
    // The dialog shell moved from Quasar's plugin to the own host, which hands
    // back the same four names.
    useDialogComponent: () => ({
      dialogRef: { value: null },
      onDialogHide() {},
      onDialogOK() {},
      onDialogCancel() {},
    }),
    openDialog: () => ({ onOk() { return this; }, onDismiss() { return this; }, hide() {} }),
    useQuasar: () => ({}),
    notifySuccess() {},
    fetchMDMOptions: async () => ({ sites: [], can_manage: false }),
    fetchMDMDevices: async () => ({ results: [], count: 0 }),
    fetchMDMEvents: async () => ({ results: [], count: 0 }),
    ...api,
  };
  vm.createContext(context);
  vm.runInContext(
    source +
      "\nthis.state = {openConnection, closeSetup, setupStatus, setupStep, setupLoading, credentialFile, uploadGoogleAccess, loadAndroidEnterprises, loadAndroidPolicies, resetSetupCustomer, connectionForm, connectionError, enterpriseChoices, policyChoices, setupConnection, connectAndroid, setupFirstDevice, openDetails, closeDetails, loadDetails, detail, detailEvents, detailPage, detailCount, detailOpen, detailError, detailLoading, changes, detailHint, revoke, enroll, closeQR, qrOpen, qrImage, qrError, busy, load, changeClient, edit, save, options, loading, error, client, site, devicePage, deviceCount, devices, events, form, formOpen, formError, saving};",
    context,
  );
  return context.state;
}

test("MDM pagination retains its count during loading and sends both scope filters", async () => {
  const calls = [];
  const state = mount({
    fetchMDMDevices: async (params) => {
      calls.push(params);
      return { results: [{ id: 51 }], count: 80 };
    },
  });
  state.client.value = 7;
  state.site.value = 9;
  state.devicePage.value = 2;
  state.deviceCount.value = 80;
  const loading = state.load();
  assert.equal(
    state.deviceCount.value,
    80,
    "resetting the total would force the paginator back to page 1",
  );
  await loading;
  assert.equal(calls[0].client, 7);
  assert.equal(calls[0].site, 9);
  assert.equal(calls[0].page, 2);
  assert.equal(state.devices.value[0].id, 51);
});

test("a slow response from the previous customer cannot replace the current customer", async () => {
  const pending = [];
  const state = mount({
    fetchMDMDevices: () => new Promise((resolve) => pending.push(resolve)),
  });
  state.client.value = 1;
  const first = state.load();
  state.client.value = 2;
  const second = state.load();
  pending[1]({ results: [{ name: "Customer B" }], count: 1 });
  await second;
  pending[0]({ results: [{ name: "Customer A" }], count: 1 });
  await first;
  assert.equal(state.devices.value[0].name, "Customer B");
  assert.equal(state.loading.value, false);
});

test("a rejected edit keeps the form open with its version and the conflict message", async () => {
  const state = mount({
    saveMDMDevice: async (id, data) => {
      assert.equal(id, 12);
      assert.equal(data.version, 3);
      assert.equal(data.state, undefined, "a form cannot claim managed state");
      throw { response: { status: 409, data: { detail: "Bitte neu laden." } } };
    },
  });
  state.edit({
    id: 12,
    site_id: 9,
    name: "Phone",
    platform: "ios",
    version: 3,
    state: "planned",
  });
  await state.save();
  assert.equal(state.formOpen.value, true);
  assert.equal(state.formError.value, "Bitte neu laden.");
  assert.equal(state.saving.value, false);
});

test("permission failure removes stale device rows and management controls", async () => {
  const state = mount({
    fetchMDMOptions: async () => {
      throw { response: { status: 403 } };
    },
  });
  state.options.value = { can_manage: true };
  state.devices.value = [{ name: "Old row" }];
  await state.load();
  assert.equal(state.devices.value.length, 0);
  assert.equal(state.options.value, null);
  assert.match(state.error.value, /Keine Berechtigung/);
});

test("closing enrollment while Google responds cannot reveal a stale QR code", async () => {
  let finish;
  const state = mount({
    enrollMDMAndroid: () =>
      new Promise((resolve) => {
        finish = resolve;
      }),
  });
  const pending = state.enroll({ id: 1, version: 1, name: "Phone" });
  assert.equal(state.qrOpen.value, true);
  state.closeQR();
  finish({
    qr_code: "sensitive",
    expires_at: new Date(Date.now() + 60000).toISOString(),
  });
  await pending;
  assert.equal(state.qrOpen.value, false);
  assert.equal(state.qrImage.value, "");
  assert.equal(state.busy.value, false);
});

test("enrollment clears expired QR credentials and blocks duplicate requests", async () => {
  let expire;
  let calls = 0;
  const state = mount({
    setTimeout: (callback) => {
      expire = callback;
      return 1;
    },
    enrollMDMAndroid: async () => {
      calls++;
      return {
        qr_code: "sensitive",
        expires_at: new Date(Date.now() + 60000).toISOString(),
      };
    },
  });
  const row = { id: 1, version: 1, name: "Phone" };
  const first = state.enroll(row);
  await state.enroll(row);
  await first;
  assert.equal(calls, 1);
  assert.match(state.qrImage.value, /^data:image/);
  expire();
  assert.equal(state.qrImage.value, "");
  assert.match(state.qrError.value, /abgelaufen/);
});

test("revocation requires confirmation, clears QR and refreshes after an uncertain response", async () => {
  let confirm;
  let calls = 0;
  const state = mount({
    useQuasar: () => ({
      dialog: () => ({
        onOk: (callback) => {
          confirm = callback;
        },
      }),
    }),
    revokeMDMAndroid: async (row) => {
      calls++;
      assert.equal(row.id, 7);
      assert.equal(row.version, 2);
      throw {
        response: { status: 502, data: { detail: "Widerruf noch ungeklärt" } },
      };
    },
    fetchMDMDevices: async () => ({
      results: [
        { id: 7, enrollment_revoke_requested_at: "2026-10-01T10:00:00Z" },
      ],
      count: 1,
    }),
  });
  state.qrImage.value = "secret";
  state.qrOpen.value = true;
  state.revoke({ id: 7, version: 2, name: "Phone" });
  assert.equal(calls, 0);
  const first = confirm();
  await confirm();
  await first;
  assert.equal(calls, 1);
  assert.equal(state.qrImage.value, "");
  assert.equal(state.qrOpen.value, false);
  assert.equal(state.busy.value, false);
  assert.equal(state.error.value, "Widerruf noch ungeklärt");
  assert.ok(state.devices.value[0].enrollment_revoke_requested_at);
});

test("device detail sends the same device scope for inventory and paginated history", async () => {
  const calls = [];
  const state = mount({
    fetchMDMDevices: async (params) => {
      calls.push(params);
      return { results: [{ id: 7, name: "Phone" }], count: 1 };
    },
    fetchMDMEvents: async (params) => {
      calls.push(params);
      return { results: [{ id: params.page }], count: 80 };
    },
  });
  state.client.value = 3;
  state.site.value = 4;
  await state.openDetails({ id: 7 });
  assert.equal(calls[0].device, 7);
  assert.equal(calls[1].device, 7);
  assert.equal(calls[1].client, 3);
  assert.equal(calls[1].site, 4);
  state.detailPage.value = 2;
  const pending = state.loadDetails();
  assert.equal(state.detailCount.value, 80, "retain pagination while loading");
  await pending;
  assert.equal(calls[3].page, 2);
  assert.equal(state.detailEvents.value[0].id, 2);
});

test("late detail responses cannot replace another device or reopen closed details", async () => {
  const pending = [];
  const state = mount({
    fetchMDMDevices: (params) =>
      new Promise((resolve) =>
        pending.push(() =>
          resolve({ results: [{ id: params.device }], count: 1 }),
        ),
      ),
  });
  const first = state.openDetails({ id: 1 });
  const second = state.openDetails({ id: 2 });
  pending[1]();
  await second;
  pending[0]();
  await first;
  assert.equal(state.detail.value.id, 2);
  const third = state.openDetails({ id: 3 });
  state.closeDetails();
  pending[2]();
  await third;
  assert.equal(state.detail.value, null);
  assert.equal(state.detailOpen.value, false);
});

test("detail reload removes old data and history when permission or device disappears", async () => {
  for (const forbidden of [true, false]) {
    let deny = false;
    const state = mount({
      fetchMDMDevices: async () => {
        if (deny && forbidden) throw { response: { status: 403 } };
        return { results: deny ? [] : [{ id: 1 }], count: deny ? 0 : 1 };
      },
      fetchMDMEvents: async () => ({ results: [{ id: 99 }], count: 1 }),
    });
    await state.openDetails({ id: 1 });
    deny = true;
    await state.loadDetails();
    assert.equal(state.detail.value, null);
    assert.equal(state.detailEvents.value.length, 0);
    assert.equal(state.detailCount.value, 0);
    assert.ok(state.detailError.value);
  }
});

test("compliance history distinguishes unknown, false and true", () => {
  const state = mount();
  const diff = state.changes({
    before_value: { policy_compliant: null },
    after_value: { policy_compliant: false },
  });
  assert.equal(diff[0], "Richtlinie erfüllt: Unbekannt → Nein");
  assert.equal(
    state.changes({
      before_value: { policy_compliant: false },
      after_value: { policy_compliant: true },
    })[0],
    "Richtlinie erfüllt: Nein → Ja",
  );
  assert.match(
    state.detailHint({
      platform: "android",
      state: "managed",
      policy_compliant: false,
    }),
    /nicht erfüllt/,
  );
  assert.match(
    state.detailHint({
      platform: "android",
      state: "enrolling",
      enrollment_revoked_at: "2026-10-01",
    }),
    /nachlaufen/,
  );
  assert.match(
    state.detailHint({ platform: "ios", state: "planned" }),
    /noch nicht verfügbar/,
  );
});


test("setup discards a late response after the wizard closes", async () => {
  let finish;
  const state = mount({ fetchMDMAndroidSetup: () => new Promise(resolve => { finish = resolve; }) });
  const pending = state.openConnection();
  state.credentialFile.value = { name: "secret.json" };
  state.closeSetup();
  finish({ configured: true });
  await pending;
  assert.equal(state.setupStatus.value, null);
  assert.equal(state.credentialFile.value, null);
});

test("setup clears the uploaded key and discovers success after a lost save response", async () => {
  let saves = 0;
  const state = mount({
    saveMDMAndroidSetup: async () => { saves++; throw { response: { status: 502, data: { detail: "Response lost" } } }; },
    fetchMDMAndroidSetup: async () => ({ configured: true, can_upload: false }),
  });
  state.setupStatus.value = { configured: false, can_upload: true };
  state.credentialFile.value = { size: 20, text: async () => '{"type":"service_account"}' };
  const first = state.uploadGoogleAccess();
  await state.uploadGoogleAccess();
  await first;
  assert.equal(saves, 1);
  assert.equal(state.credentialFile.value, null);
  assert.equal(state.setupStatus.value.configured, true);
  assert.equal(state.busy.value, false);
});

test("changing customer clears the selected policy and ignores old Google responses", async () => {
  let finish;
  const state = mount({ fetchMDMAndroidPolicies: () => new Promise(resolve => { finish = resolve; }) });
  state.connectionForm.value = { client_id: 1, enterprise_name: "enterprises/a", policy_name: "old" };
  const pending = state.loadAndroidPolicies();
  assert.equal(state.connectionForm.value.policy_name, "");
  state.connectionForm.value.client_id = 2;
  state.resetSetupCustomer();
  finish({ results: [{ name: "enterprises/a/policies/default" }] });
  await pending;
  assert.equal(state.policyChoices.value.length, 0);
  assert.equal(state.connectionForm.value.enterprise_name, "");
});

test("connected customer is retained when the wizard opens the first device form", () => {
  const state = mount();
  state.options.value = { sites: [{ id: 9, client_id: 2 }], android_connections: [{ client_id: 2 }] };
  state.connectionForm.value = { client_id: 2 };
  state.setupFirstDevice();
  assert.equal(state.client.value, 2);
  assert.equal(state.form.value.site_id, 9);
  assert.equal(state.form.value.platform, "android");
  assert.equal(state.formOpen.value, true);
});
