"use server";

import { revalidatePath } from "next/cache";
import { redirect } from "next/navigation";
import { apiAction, authPost, type ActionResult } from "@nayanjaiswal1/kit/api/server";
import type { AnthropicKeyStatus, ReleaseNote, ReleaseNoteSettings } from "@/lib/types";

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

export async function revokeOAuthGrant(id: string): Promise<ActionResult> {
  if (!UUID.test(id)) return { error: "Connected app not found." };
  const res = await apiAction("DELETE", `/api/oauth/grants/${id}`);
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

// Release notes. Each action returns the notes version to show next.
const notesPage = (slug: string) => `/projects/${slug}/notes`;

function notePath(slug: string, id: number): string {
  if (!Number.isSafeInteger(id) || id <= 0) throw new Error("invalid notes id");
  return `${projectPath(slug)}/release-notes/${id}`;
}

export async function generateReleaseNotes(slug: string, input: { repo_id: string; tag: string }): Promise<ActionResult<ReleaseNote>> {
  const res = await apiAction<ReleaseNote>("POST", `${projectPath(slug)}/release-notes`, input);
  if (res.ok) revalidatePath(notesPage(slug));
  return res;
}

export async function polishReleaseNotes(slug: string, id: number): Promise<ActionResult<ReleaseNote>> {
  const res = await apiAction<ReleaseNote>("POST", `${notePath(slug, id)}/polish`);
  if (res.ok) revalidatePath(notesPage(slug));
  return res;
}

export async function publishReleaseNotes(slug: string, id: number): Promise<ActionResult<ReleaseNote>> {
  const res = await apiAction<ReleaseNote>("POST", `${notePath(slug, id)}/publish`);
  // A refused publish records its reason on the notes: show it either way.
  revalidatePath(notesPage(slug));
  return res;
}

export async function saveReleaseNoteSettings(slug: string, input: ReleaseNoteSettings): Promise<ActionResult<ReleaseNoteSettings>> {
  const res = await apiAction<ReleaseNoteSettings>("POST", `${projectPath(slug)}/release-notes/settings`, input);
  if (res.ok) revalidatePath(notesPage(slug));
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

// Workspaces. A switch changes what every page shows, so revalidate the layout.
function workspacePath(id: string): string {
  if (!UUID.test(id)) throw new Error("invalid workspace id");
  return `/api/workspaces/${id}`;
}

export async function switchWorkspace(id: string): Promise<ActionResult> {
  const res = await apiAction("POST", `${workspacePath(id)}/switch`);
  if (res.ok) revalidatePath("/", "layout");
  return res;
}

export async function createWorkspace(name: string): Promise<ActionResult> {
  const res = await apiAction("POST", "/api/workspaces", { name });
  if (!res.ok) return res;
  revalidatePath("/", "layout");
  redirect("/workspace");
}

export async function acceptInvite(id: string): Promise<ActionResult> {
  const res = await apiAction("POST", `${workspacePath(id)}/accept`);
  if (res.ok) revalidatePath("/", "layout");
  return res;
}

export async function declineInvite(id: string): Promise<ActionResult> {
  const res = await apiAction("DELETE", `${workspacePath(id)}/invite`);
  if (res.ok) revalidatePath("/", "layout");
  return res;
}

export async function inviteMember(input: { login: string; role: "member" | "admin" }): Promise<ActionResult> {
  const res = await apiAction("POST", "/api/workspace/invites", input);
  if (res.ok) revalidatePath("/workspace");
  return res;
}

export async function revokeInvite(githubId: number): Promise<ActionResult> {
  if (!Number.isSafeInteger(githubId) || githubId <= 0) throw new Error("invalid github id");
  const res = await apiAction("DELETE", `/api/workspace/invites/${githubId}`);
  if (res.ok) revalidatePath("/workspace");
  return res;
}

function memberPath(userId: string): string {
  if (!UUID.test(userId)) throw new Error("invalid user id");
  return `/api/workspace/members/${userId}`;
}

export async function setMemberRole(userId: string, role: "owner" | "admin" | "member"): Promise<ActionResult> {
  const res = await apiAction("POST", memberPath(userId), { role });
  if (res.ok) revalidatePath("/", "layout");
  return res;
}

export async function removeMember(userId: string, leaving: boolean): Promise<ActionResult> {
  const res = await apiAction("DELETE", memberPath(userId));
  if (!res.ok) return res;
  revalidatePath("/", "layout");
  if (leaving) redirect("/projects");
  return res;
}

export async function signOut(): Promise<void> {
  await authPost("/api/auth/logout");
  redirect("/login");
}

// Browser agent. Ids are checked here so a crafted id can't change the API path.
const SESSION_ID = /^[0-9a-f]{32}$/;
const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;

function sessionPath(id: string): string {
  if (!SESSION_ID.test(id)) throw new Error("invalid session id");
  return `/api/agent/sessions/${id}`;
}

function testPath(id: string): string {
  if (!UUID.test(id)) throw new Error("invalid test id");
  return `/api/agent/tests/${id}`;
}

export async function startAgentSession(): Promise<ActionResult<{ id: string }>> {
  return apiAction<{ id: string }>("POST", "/api/agent/sessions");
}

export async function endAgentSession(id: string): Promise<ActionResult> {
  return apiAction("DELETE", sessionPath(id));
}

export async function sendAgentMessage(id: string, text: string): Promise<ActionResult> {
  return apiAction("POST", `${sessionPath(id)}/messages`, { text });
}

export async function controlAgent(id: string, op: "stop" | "takeover" | "resume"): Promise<ActionResult> {
  return apiAction("POST", `${sessionPath(id)}/${op}`);
}

export type AgentInput =
  | { type: "click" | "move"; x: number; y: number }
  | { type: "wheel"; x: number; y: number; dx: number; dy: number }
  | { type: "key"; key: string }
  | { type: "text"; text: string }
  | { type: "navigate"; url: string };

export async function sendAgentInput(id: string, input: AgentInput): Promise<ActionResult> {
  return apiAction("POST", `${sessionPath(id)}/input`, input);
}

export async function saveAgentTest(id: string, name: string): Promise<ActionResult<{ id: string; steps: number }>> {
  const res = await apiAction<{ id: string; steps: number }>("POST", `${sessionPath(id)}/save`, { name });
  if (res.ok) revalidatePath("/agent");
  return res;
}

export async function runUiTest(id: string): Promise<ActionResult<{ id: number }>> {
  const res = await apiAction<{ id: number }>("POST", `${testPath(id)}/runs`);
  if (res.ok) {
    revalidatePath(`/agent/tests/${id}`);
    revalidatePath("/agent");
  }
  return res;
}

export async function exportUiTest(id: string): Promise<ActionResult<{ filename: string; content: string }>> {
  return apiAction<{ filename: string; content: string }>("GET", `${testPath(id)}/playwright`);
}

export async function deleteUiTest(id: string): Promise<ActionResult> {
  const res = await apiAction("DELETE", testPath(id));
  if (!res.ok) return res;
  revalidatePath("/agent");
  redirect("/agent");
}
