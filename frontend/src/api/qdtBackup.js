import axios from "axios";

const baseUrl = "/qdt_backup";

export async function fetchBackupS3Settings() {
  const { data } = await axios.get(`${baseUrl}/s3/`);
  return data;
}

export async function saveBackupS3Settings(payload) {
  const { data } = await axios.put(`${baseUrl}/s3/`, payload);
  return data;
}

export async function testBackupS3Settings(payload) {
  const { data } = await axios.post(`${baseUrl}/s3/test/`, payload);
  return data;
}

export async function fetchBackupStorageStats() {
  const { data } = await axios.get(`${baseUrl}/storage/`);
  return data;
}

export async function pruneBackupRetention(payload = {}) {
  const { data } = await axios.post(`${baseUrl}/retention/prune/`, payload);
  return data;
}

export async function fetchBackupProfiles(params = {}) {
  const { data } = await axios.get(`${baseUrl}/profiles/`, { params });
  return data;
}

export async function fetchBackupSources(agentId) {
  const { data } = await axios.post(`${baseUrl}/agents/${agentId}/sources/`);
  return data;
}

export async function browseBackupSource(agentId, path) {
  const { data } = await axios.post(`${baseUrl}/agents/${agentId}/browse/`, { path });
  return data;
}

export async function saveBackupProfile(payload) {
  const { data } = await axios.post(`${baseUrl}/profiles/`, payload);
  return data;
}

export async function editBackupProfile(id, payload) {
  const { data } = await axios.put(`${baseUrl}/profiles/${id}/`, payload);
  return data;
}

export async function removeBackupProfile(id) {
  const { data } = await axios.delete(`${baseUrl}/profiles/${id}/`);
  return data;
}

export async function fetchBackupStorages() {
  const { data } = await axios.get(`${baseUrl}/storages/`);
  return data;
}

export async function fetchBackupReplicaAgents() {
  const { data } = await axios.get(`${baseUrl}/replica-agents/`);
  return data;
}

export async function cancelBackupRun(id) {
  const { data } = await axios.post(`${baseUrl}/runs/${id}/cancel/`);
  return data;
}

export async function fetchBackupRuns(params = {}) {
  const { data } = await axios.get(`${baseUrl}/runs/`, { params });
  return data;
}

export async function startBackupProfile(id) {
  const { data } = await axios.post(`${baseUrl}/profiles/${id}/start/`);
  return data;
}

export async function inspectBackupRun(id, payload, signal) {
  const { data } = await axios.post(`${baseUrl}/runs/${id}/inspect/`, payload, { timeout: 75000, signal });
  return data;
}

export async function restoreBackupRun(id, payload = {}) {
  const { data } = await axios.post(`${baseUrl}/runs/${id}/restore/`, payload);
  return data;
}

export async function fetchBackupOverview() {
  const { data } = await axios.get(`${baseUrl}/overview/`);
  return data;
}

export async function verifyBackupRun(id, source) {
  const { data } = await axios.post(`${baseUrl}/runs/${id}/verify/`, { source });
  return data;
}

export async function fetchBackupVerifications(id, source) {
  const { data } = await axios.get(`${baseUrl}/runs/${id}/restores/`, { params: { operation: "verify", source } });
  return data;
}

// One endpoint cancels both operations on qdt_backup_restore: verification and
// restore jobs.
export async function cancelBackupRestoreJob(id) {
  const { data } = await axios.post(`${baseUrl}/restores/${id}/cancel/`);
  return data;
}

export async function fetchBackupRestoreJobs(id, source) {
  const { data } = await axios.get(`${baseUrl}/runs/${id}/restores/`, { params: { operation: "restore", source } });
  return data;
}

export async function fetchBackupRecoveryAgents(profileId) {
  const { data } = await axios.get(`${baseUrl}/recovery-agents/`, { params: profileId ? { profile: profileId } : {} });
  return data;
}

export async function backupProfileKey(profileId, payload) {
  const { data } = await axios.post(`${baseUrl}/profiles/${profileId}/key/`, payload);
  return data;
}

export async function fetchBackupProtection() {
  const { data } = await axios.get(`${baseUrl}/s3/protection/`);
  return data;
}
