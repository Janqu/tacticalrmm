import axios from "axios";

const baseUrl = "/qdt_reports";

export async function fetchClientHealthReport(clientId, params = {}) {
  const { data } = await axios.get(`${baseUrl}/client/${clientId}/health/`, { params });
  return data;
}
