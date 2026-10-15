import axios from "axios";

const baseUrl = "/qdt_reports";

export async function fetchClientHealthReport(clientId, params = {}) {
  const { data } = await axios.get(`${baseUrl}/client/${clientId}/health/`, { params });
  return data;
}

// The archive component was written against these four wrappers, but they never
// existed: nothing imported the component, so the missing exports never showed.
export async function fetchReportRuns(page = 1) {
  const { data } = await axios.get(`${baseUrl}/runs/`, { params: { page } });
  return data;
}

export async function fetchReportRun(id) {
  const { data } = await axios.get(`${baseUrl}/runs/${id}/`);
  return data;
}

export async function deleteReportRun(id) {
  const { data } = await axios.delete(`${baseUrl}/runs/${id}/`);
  return data;
}

export async function compareReportRuns(id, baselineId) {
  const { data } = await axios.get(`${baseUrl}/runs/${id}/compare/`, {
    params: { baseline_id: baselineId },
  });
  return data;
}
