import axios from "axios";

export async function fetchMDMOptions() {
  return (await axios.get("/mdm/options/")).data;
}

export async function fetchMDMDevices(params) {
  return (await axios.get("/mdm/devices/", { params })).data;
}

export async function fetchMDMEvents(params) {
  return (await axios.get("/mdm/events/", { params })).data;
}

export async function saveMDMDevice(id, data) {
  return id
    ? (await axios.put(`/mdm/devices/${id}/`, data)).data
    : (await axios.post("/mdm/devices/", data)).data;
}

export async function deleteMDMDevice(id, version) {
  await axios.delete(`/mdm/devices/${id}/`, { params: { version } });
}

export async function connectMDMAndroid(data) {
  return (await axios.post("/mdm/android/connections/", data)).data;
}

export async function enrollMDMAndroid(row) {
  return (
    await axios.post(`/mdm/devices/${row.id}/enroll/`, { version: row.version })
  ).data;
}

export async function syncMDMAndroid(id) {
  return (await axios.post(`/mdm/devices/${id}/sync/`)).data;
}

export async function revokeMDMAndroid(row) {
  return (
    await axios.post(`/mdm/devices/${row.id}/revoke-enrollment/`, {
      version: row.version,
    })
  ).data;
}

export async function fetchMDMAndroidSetup() {
  return (await axios.get("/mdm/android/setup/")).data;
}
export async function saveMDMAndroidSetup(credentials) {
  return (await axios.post("/mdm/android/setup/", credentials)).data;
}
export async function fetchMDMAndroidEnterprises() {
  return (await axios.get("/mdm/android/enterprises/")).data;
}
export async function fetchMDMAndroidPolicies(enterprise) {
  return (await axios.get("/mdm/android/policies/", { params: { enterprise } })).data;
}
