import axios from "axios";

const baseUrl = "/qdt_snmp";

export async function fetchSnmpDevices(params = {}) {
  const { data } = await axios.get(`${baseUrl}/devices/`, { params });
  return data;
}

export async function addSnmpDevice(payload) {
  const { data } = await axios.post(`${baseUrl}/devices/`, payload);
  return data;
}

export async function editSnmpDevice(id, payload) {
  const { data } = await axios.put(`${baseUrl}/devices/${id}/`, payload);
  return data;
}

export async function removeSnmpDevice(id) {
  const { data } = await axios.delete(`${baseUrl}/devices/${id}/`);
  return data;
}

export async function fetchSnmpReadings(id, params = {}) {
  const { data } = await axios.get(`${baseUrl}/devices/${id}/readings/`, {
    params,
  });
  return data;
}

// can take up to two minutes: the server walks the device from a probe agent
export async function discoverSnmpDevice(payload) {
  const { data } = await axios.post(`${baseUrl}/discover/`, payload);
  return data;
}

// probes a whole subnet from the site's probe agent, returns the responders
export async function scanSnmpSubnet(payload) {
  const { data } = await axios.post(`${baseUrl}/scan/`, payload);
  return data;
}

// printed pages per calendar month, for the billing view
export async function fetchSnmpCounters(id, params = {}) {
  const { data } = await axios.get(`${baseUrl}/devices/${id}/counters/`, {
    params,
  });
  return data;
}

// newest sample per device and metric, keyed by device id, for the fleet overview
export async function fetchSnmpLatest(params = {}) {
  const { data } = await axios.get(`${baseUrl}/latest/`, { params });
  return data;
}

export async function fetchSnmpAlerts() {
  const { data } = await axios.get(`${baseUrl}/alerts/`);
  return data;
}

export async function fetchProbeStatus(siteId) {
  const { data } = await axios.get(`${baseUrl}/sites/${siteId}/probe/`);
  return data;
}

export async function provisionProbe(siteId) {
  const { data } = await axios.post(`${baseUrl}/sites/${siteId}/probe/`);
  return data;
}
