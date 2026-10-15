import axios from "axios";

export async function getAgentUSBDevices(agent_id) {
  const { data } = await axios.get(`/agents/${agent_id}/usb/`);
  return data;
}

export async function sendAgentUSBAction(agent_id, payload) {
  const { data } = await axios.post(`/agents/${agent_id}/usb/`, payload);
  return data;
}

export async function getAgentUSBEvents(agent_id) {
  const { data } = await axios.get(`/agents/${agent_id}/usb/events/`);
  return data;
}
