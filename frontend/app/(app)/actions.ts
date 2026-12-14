"use server";

import { revalidatePath } from "next/cache";
import { redirect } from "next/navigation";
import { apiAction, authPost, type ActionResult } from "@/shared/api/server";
import type { AnthropicKeyStatus, ChatState } from "@/lib/types";

const SLUG = /^[a-z0-9][a-z0-9-]{0,62}$/;

function projectPath(slug: string): string {
  if (!SLUG.test(slug)) throw new Error("invalid project slug");
  return `/api/projects/${slug}`;
}

export async function createProject(input: { slug: string; name: string; repos: string[] }): Promise<ActionResult> {
  const res = await apiAction("POST", "/api/projects", input);
  if (!res.ok) return res;
  redirect(`/projects/${input.slug}`);
}

export async function importProjects(yaml: string): Promise<ActionResult<{ slugs: string[] }>> {
  const res = await apiAction<{ slugs: string[] }>("POST", "/api/projects/import", { yaml });
  if (res.ok) revalidatePath("/projects");
  return res;
}

export async function addRepo(slug: string, repo: string): Promise<ActionResult> {
  const res = await apiAction("POST", `${projectPath(slug)}/repos`, { repo });
  if (res.ok) revalidatePath(`/projects/${slug}`);
  return res;
}

export async function removeRepo(slug: string, repoId: string): Promise<ActionResult> {
  const res = await apiAction("DELETE", `${projectPath(slug)}/repos/${encodeURIComponent(repoId)}`);
  if (res.ok) revalidatePath(`/projects/${slug}`);
  return res;
}

export async function startSync(slug: string): Promise<ActionResult> {
  const res = await apiAction("POST", `${projectPath(slug)}/sync`);
  if (res.ok) revalidatePath(`/projects/${slug}`);
  return res;
}

export async function createMcpToken(name: string): Promise<ActionResult<{ token: string }>> {
  const res = await apiAction<{ token: string }>("POST", "/api/mcp-tokens", { name });
  if (res.ok) revalidatePath("/settings/mcp");
  return res;
}

export async function revokeMcpToken(id: string): Promise<ActionResult> {
  const res = await apiAction("DELETE", `/api/mcp-tokens/${encodeURIComponent(id)}`);
  if (res.ok) revalidatePath("/settings/mcp");
  return res;
}

export async function saveAnthropicKey(apiKey: string): Promise<ActionResult<AnthropicKeyStatus>> {
  const res = await apiAction<AnthropicKeyStatus>("POST", "/api/settings/anthropic-key", { api_key: apiKey });
  if (res.ok) revalidatePath("/settings/ai");
  return res;
}

export async function deleteAnthropicKey(): Promise<ActionResult<AnthropicKeyStatus>> {
  const res = await apiAction<AnthropicKeyStatus>("DELETE", "/api/settings/anthropic-key");
  if (res.ok) revalidatePath("/settings/ai");
  return res;
}

const testsPath = (slug: string) => `/projects/${slug}/tests`;

export async function saveQaSettings(
  slug: string,
  input: { target_url: string; notes: string; login_username: string; login_password: string | null },
): Promise<ActionResult> {
  const res = await apiAction("POST", `${projectPath(slug)}/qa/settings`, input);
  if (res.ok) revalidatePath(testsPath(slug));
  return res;
}

export async function generateTests(slug: string): Promise<ActionResult> {
  const res = await apiAction("POST", `${projectPath(slug)}/qa/generate`);
  if (res.ok) revalidatePath(testsPath(slug));
  return res;
}

export async function runTests(slug: string, input: { case_ids?: string[]; only_failed?: boolean }): Promise<ActionResult<{ run_id: number }>> {
  const res = await apiAction<{ run_id: number }>("POST", `${projectPath(slug)}/qa/runs`, input);
  if (res.ok) revalidatePath(testsPath(slug), "layout");
  return res;
}

export async function cancelTestRun(slug: string, runId: number): Promise<ActionResult> {
  const res = await apiAction("POST", `${projectPath(slug)}/qa/runs/${runId}/cancel`);
  if (res.ok) revalidatePath(testsPath(slug), "layout");
  return res;
}

export async function deleteTestCase(slug: string, caseId: string): Promise<ActionResult> {
  const res = await apiAction("DELETE", `${projectPath(slug)}/qa/cases/${encodeURIComponent(caseId)}`);
  if (res.ok) revalidatePath(testsPath(slug));
  return res;
}

/** Browser agent: polled by the panel, so reads go through actions too (they keep the session fresh). */
export async function agentState(slug: string): Promise<ActionResult<ChatState>> {
  return apiAction<ChatState>("GET", `${projectPath(slug)}/qa/agent`);
}

export async function agentSend(slug: string, message: string): Promise<ActionResult<ChatState>> {
  return apiAction<ChatState>("POST", `${projectPath(slug)}/qa/agent`, { message });
}

export async function agentSave(slug: string, input: { title: string; feature: string }): Promise<ActionResult> {
  const res = await apiAction("POST", `${projectPath(slug)}/qa/agent/save`, input);
  if (res.ok) revalidatePath(testsPath(slug));
  return res;
}

export async function agentClose(slug: string): Promise<ActionResult<ChatState>> {
  return apiAction<ChatState>("DELETE", `${projectPath(slug)}/qa/agent`);
}

export async function signOut(): Promise<void> {
  await authPost("/api/auth/logout");
  redirect("/login");
}
