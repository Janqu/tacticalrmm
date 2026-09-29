import axios from "axios";
import { openURL } from "quasar";
import { router } from "@/router";

import type {
  URLAction,
  TestRunURLActionRequest,
  TestRunURLActionResponse,
} from "@/types/core/urlactions";

import { getCenteredWindowOptions } from "@/utils/helpers";

import type { CoreSetting } from "@/types/core/settings";

const baseUrl = "/core";

export async function fetchCoreSettings(params = {}): Promise<CoreSetting> {
  const { data } = await axios.get("/core/settings/", { params: params });
  return data;
}

export async function fetchDashboardInfo(params = {}) {
  const { data } = await axios.get(`${baseUrl}/dashinfo/`, { params: params });
  return data;
}

export async function fetchCustomFields(params = {}) {
  try {
    const { data } = await axios.get(`${baseUrl}/customfields/`, {
      params: params,
    });
    return data;
  } catch (e) {
    console.error(e);
  }
}

export async function fetchURLActions(params = {}): Promise<URLAction[]> {
  const { data } = await axios.get(`${baseUrl}/urlaction/`, {
    params: params,
  });
  return data;
}

export async function saveURLAction(action: URLAction) {
  const { data } = await axios.post(`${baseUrl}/urlaction/`, action);
  return data;
}

export async function editURLAction(id: number, action: URLAction) {
  const { data } = await axios.put(`${baseUrl}/urlaction/${id}/`, action);
  return data;
}

export async function removeURLAction(id: number) {
  const { data } = await axios.delete(`${baseUrl}/urlaction/${id}/`);
  return data;
}

interface RunURLActionRequest {
  agent_id?: string;
  client?: number;
  site?: number;
  action: number;
}

export async function runURLAction(payload: RunURLActionRequest) {
  const { data } = await axios.patch(`${baseUrl}/urlaction/run/`, payload);
  openURL(data);
}

export async function runTestURLAction(
  payload: TestRunURLActionRequest,
): Promise<TestRunURLActionResponse> {
  const { data } = await axios.post(`${baseUrl}/urlaction/run/test/`, payload);
  return data;
}

export async function checkWebTermPerms(): Promise<{
  message: string;
  status: number;
}> {
  const ret = await axios.post(`${baseUrl}/webtermperms/`);
  return { message: ret.data, status: ret.status };
}

export function openWebTerminal(): void {
  const url: string = router.resolve("/webterm").href;
  openURL(url, undefined, {
    ...getCenteredWindowOptions(1280, 720),
  });
}

// TODO: Build out type for openai payload
// eslint-disable-next-line @typescript-eslint/no-explicit-any
export async function generateScript(payload: any) {
  const { data } = await axios.post(`${baseUrl}/openai/generate/`, payload);
  return data;
}

export interface ChatMessage {
  role: "system" | "user" | "assistant";
  content: string;
}

export interface ChatCompletionRequest {
  messages: ChatMessage[];
  session_id: string;
  stream?: boolean;
}

export interface PendingToolCall {
  name: string;
  arguments: Record<string, unknown>;
  requires_confirmation: boolean;
  description: string;
}

export interface ChatResponse {
  message: string;
  executed_tools: ExecutedTool[];
  pending_tool_calls: PendingToolCall[];
  session_id?: string;
}

export interface ExecutedTool {
  name: string;
  arguments: Record<string, unknown>;
  outcome: {
    ok: boolean;
    result?: unknown;
    error?: string;
  };
}

export interface AIChatSession {
  id: string;
  title: string;
  created_at: string;
  updated_at: string;
  messages: ChatMessage[];
}

export async function chatCompletion(
  payload: ChatCompletionRequest,
): Promise<string> {
  const { data } = await axios.post(`${baseUrl}/openai/generate/`, payload);
  return data;
}

export async function sendChatMessage(
  payload: ChatCompletionRequest & { confirmed_tool?: PendingToolCall },
): Promise<ChatResponse> {
  const { data } = await axios.post(`${baseUrl}/ai-chat/`, payload);
  return data;
}

export async function fetchChatSessions(): Promise<AIChatSession[]> {
  const { data } = await axios.get(`${baseUrl}/ai-chat/sessions/`);
  return data.sessions || [];
}

export async function fetchChatSession(
  sessionId: string,
): Promise<AIChatSession> {
  const { data } = await axios.get(`${baseUrl}/ai-chat/sessions/${sessionId}/`);
  return data;
}

export async function createChatSession(
  title?: string,
): Promise<AIChatSession> {
  const { data } = await axios.post(`${baseUrl}/ai-chat/sessions/`, { title });
  return data;
}

export async function deleteChatSession(sessionId: string): Promise<void> {
  await axios.delete(`${baseUrl}/ai-chat/sessions/${sessionId}/`);
}
