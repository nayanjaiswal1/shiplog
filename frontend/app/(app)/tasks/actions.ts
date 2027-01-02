"use server";

import { revalidatePath } from "next/cache";
import { redirect } from "next/navigation";
import { apiAction, type ActionResult } from "@nayanjaiswal1/kit/api/server";
import type { AgentProvider, Page, ProjectDetail, PullRequestDraft, Push, ResolveResult, Runner, TaskDetail, TaskMessage, TaskTemplatePage } from "@/lib/types";
import { REPO_PATTERN, SLUG_PATTERN } from "@/lib/validation";
import { MODEL_PATTERN, promptError } from "../settings/coding-agents/rules";
import { SHA256, TEMPLATE_ID, UUID } from "./ids";
import { AGENTS, LABEL, MAX_LABELS, settingsInputSchema, type SettingsInput } from "./settings-form";
import { apiWrite, type CodedResult } from "../settings/coding-agents/request";
import { BODY_ERROR, BRANCH_ERROR, MAX_PR_BODY_BYTES, MAX_PR_TITLE, TITLE_ERROR, validBranch } from "./pull-request";

function taskPath(id: string): string {
  if (!UUID.test(id)) throw new Error("invalid task id");
  return `/api/tasks/${id}`;
}

const TASK_NOT_FOUND = { error: "Task not found.", status: 404 };

function refreshTask(id: string) {
  revalidatePath(`/tasks/${id}`);
  revalidatePath("/tasks");
}

const NO_TEMPLATE = { error: "No such template for this project.", fieldErrors: { template: "No such template for this project." }, status: 422 as const };
const templateOk = (t: string | undefined) => !t || TEMPLATE_ID.test(t);

/** Templates the Start dialog offers for a project: its own, the workspace's and the built-ins (first page). */
export async function projectTemplates(slug: string): Promise<ActionResult<TaskTemplatePage>> {
  if (!SLUG_PATTERN.test(slug)) return { error: "Project not found." };
  const res = await apiAction<TaskTemplatePage>("GET", `/api/task-templates?project=${slug}`);
  if (!res.ok || !res.data) return { error: res.error ?? "Could not load the templates.", status: res.status };
  return { ok: true, data: { items: res.data.items ?? [], next_cursor: res.data.next_cursor ?? "", builtin: res.data.builtin ?? [] } };
}

/** The repos of a project with their default branch, for the Start preview form. */
export async function projectRepos(slug: string): Promise<ActionResult<{ full_name: string; default_branch: string }[]>> {
  if (!SLUG_PATTERN.test(slug)) return { error: "Project not found." };
  const res = await apiAction<ProjectDetail>("GET", `/api/projects/${slug}`);
  if (!res.ok || !res.data) return { error: res.error ?? "Could not load the project's repos.", status: res.status };
  return { ok: true, data: res.data.project.repos.map((r) => ({ full_name: r.full_name, default_branch: r.default_branch })) };
}

// ponytail: no Idempotency-Key header; kit apiAction cannot send headers. The form blocks double submits; add the header once kit takes one.
export async function createTask(input: {
  project: string;
  repo: string;
  ref: string;
  title: string;
  prompt?: string;
  key?: string;
  template?: string;
  settings?: SettingsInput;
}): Promise<ActionResult> {
  if (!SLUG_PATTERN.test(input.project)) return { error: "Pick a project.", fieldErrors: { project: "Pick a project." } };
  if (!templateOk(input.template)) return NO_TEMPLATE;
  const { prompt, key, settings, template, ...rest } = input;
  const agent = agentFields({ body: prompt ?? "", key }, true);
  if (!("ok" in agent)) return agent;
  const parsed = parseSettings(settings);
  if (!parsed.ok) return parsed.invalid;
  const res = await apiAction<TaskDetail>("POST", "/api/tasks", {
    ...rest,
    ...(prompt?.trim() ? { prompt, key: agent.key } : {}),
    ...(template ? { template } : {}),
    ...(parsed.settings ? { settings: parsed.settings } : {}),
  });
  if (!res.ok || !res.data) return { error: res.error ?? "Could not start the preview.", fieldErrors: res.fieldErrors, status: res.status };
  revalidatePath("/tasks");
  redirect(`/tasks/${res.data.id}`);
}

function parseSettings(settings: unknown): { ok: true; settings?: SettingsInput } | { ok: false; invalid: Invalid } {
  if (settings === undefined) return { ok: true };
  const parsed = settingsInputSchema.safeParse(settings);
  if (parsed.success) return { ok: true, settings: parsed.data };
  const message = "These settings cannot be used. Check them and try again.";
  return { ok: false, invalid: { error: message, fieldErrors: { settings: message }, status: 422 } };
}

/** Final settings, their sources and what will be created, before a task starts (contracts m3 §5.6). */
export async function resolveTask(input: {
  project: string;
  repo: string;
  ref: string;
  template?: string;
  settings?: SettingsInput;
}): Promise<ActionResult<ResolveResult>> {
  if (!SLUG_PATTERN.test(input.project) || !REPO_PATTERN.test(input.repo) || !input.ref.trim() || input.ref.length > 255) {
    return { error: "Pick a project, a repo and a branch first." };
  }
  if (!templateOk(input.template)) return NO_TEMPLATE;
  const parsed = parseSettings(input.settings);
  if (!parsed.ok) return parsed.invalid;
  const res = await apiAction<ResolveResult>("POST", "/api/tasks/resolve", {
    project: input.project,
    repo: input.repo,
    ref: input.ref.trim(),
    ...(input.template ? { template: input.template } : {}),
    ...(parsed.settings ? { settings: parsed.settings } : {}),
  });
  if (!res.ok || !res.data) return res;
  // The API returns [] for lists; guard anyway so the panel never maps null.
  return { ok: true, data: { ...res.data, choices: res.data.choices ?? [], problems: res.data.problems ?? [] } };
}

/** Checks a prompt, model and key at the boundary; optional allows an empty prompt (Start preview without an agent). */
type Invalid = { error: string; fieldErrors: Record<string, string>; status: 422 };

function agentFields(input: { body: string; model?: string; key?: string }, optional: boolean): { ok: true; body: string; model: string; key: string } | Invalid {
  const fieldErrors: Record<string, string> = {};
  const bad = input.body.trim() || !optional ? promptError(input.body) : "";
  if (bad) fieldErrors.prompt = bad;
  const model = (input.model ?? "").trim();
  if (model && !MODEL_PATTERN.test(model)) fieldErrors.model = "A model name has letters, digits and . _ - [ ] only.";
  const key = input.key ?? "";
  if (key && !UUID.test(key)) fieldErrors.key = "Pick a key from the list.";
  const first = Object.values(fieldErrors)[0];
  if (first) return { error: first, fieldErrors, status: 422 };
  return { ok: true, body: input.body, model, key };
}

/** The API's 409 agent_busy sentence (contracts m6 §3.3), for when its answer carries none. */
const AGENT_BUSY = "Wait for the agent to finish, or stop it, before switching agent.";

/**
 * Sends the agent a message on the task; model and key are optional (the task's are kept). agent: another
 * agent than the task's switches it (contracts m6 §3.3); "" or absent keeps the current one.
 */
export async function sendMessage(id: string, input: { body: string; model?: string; key?: string; agent?: "" | AgentProvider }): Promise<ActionResult<TaskMessage>> {
  if (!UUID.test(id)) return TASK_NOT_FOUND;
  const fields = agentFields(input, false);
  if (!("ok" in fields)) return fields;
  const agent = input.agent ?? "";
  if (agent && !(AGENTS as readonly string[]).includes(agent)) return { error: "Choose claude or codex.", fieldErrors: { agent: "Choose claude or codex." }, status: 422 };
  const res = await apiAction<TaskMessage>("POST", `${taskPath(id)}/messages`, {
    body: fields.body,
    ...(fields.model ? { model: fields.model } : {}),
    ...(fields.key ? { key: fields.key } : {}),
    ...(agent ? { agent } : {}),
  });
  if (res.ok) refreshTask(id);
  else if (agent && res.status === 409 && !res.error) return { ...res, error: AGENT_BUSY };
  return res;
}

/** Keeps an asleep task for another 14 days (contracts m6 §7); 409 not_asleep once it woke. */
export async function keepTask(id: string): Promise<ActionResult> {
  if (!UUID.test(id)) return TASK_NOT_FOUND;
  const res = await apiAction("POST", `${taskPath(id)}/keep`, {});
  if (res.ok) refreshTask(id);
  return res;
}

/** Stops the running turn and drops queued messages; files and the session stay. */
export async function stopAgent(id: string): Promise<ActionResult> {
  if (!UUID.test(id)) return TASK_NOT_FOUND;
  const res = await apiAction("POST", `${taskPath(id)}/stop`);
  if (res.ok) refreshTask(id);
  return res;
}

/** A page of the task's messages, newest first, for messages older than the live stream sends. */
export async function taskMessages(id: string, cursor: string): Promise<ActionResult<Page<TaskMessage>>> {
  if (!UUID.test(id)) return TASK_NOT_FOUND;
  const res = await apiAction<Page<TaskMessage>>("GET", `${taskPath(id)}/messages${cursor ? `?cursor=${encodeURIComponent(cursor)}` : ""}`);
  if (res.ok && res.data) return { ok: true, data: { items: res.data.items ?? [], next_cursor: res.data.next_cursor ?? "" } };
  return res;
}

/** discard: delete even with work never pushed; without it such a task answers 409 code "unpushed" (contract m5 §6). */
export async function deleteTask(id: string, discard: boolean): Promise<CodedResult> {
  if (!UUID.test(id)) return TASK_NOT_FOUND;
  const res = await apiWrite<undefined>("DELETE", `${taskPath(id)}${discard ? "?discard=true" : ""}`);
  if (res.ok) refreshTask(id);
  return res;
}

/** The Create PR dialog's defaults: branch, base, title and the agent's last reply as the body. */
export async function pullRequestDraft(id: string): Promise<ActionResult<PullRequestDraft>> {
  if (!UUID.test(id)) return TASK_NOT_FOUND;
  return apiAction<PullRequestDraft>("GET", `${taskPath(id)}/pull-request/draft`);
}

/** Pushes the agent's work to branch, then opens a PR (202: the push is queued). */
export async function createPullRequest(id: string, input: { branch: string; title: string; body: string; draft: boolean }): Promise<ActionResult<Push>> {
  if (!UUID.test(id)) return TASK_NOT_FOUND;
  const fieldErrors: Record<string, string> = {};
  const branch = input.branch.trim();
  const title = input.title.trim();
  if (!validBranch(branch)) fieldErrors.branch = BRANCH_ERROR;
  if (!title || title.length > MAX_PR_TITLE) fieldErrors.title = TITLE_ERROR;
  if (new TextEncoder().encode(input.body).length > MAX_PR_BODY_BYTES) fieldErrors.body = BODY_ERROR;
  const first = Object.values(fieldErrors)[0];
  if (first) return { error: first, fieldErrors, status: 422 };
  const res = await apiAction<Push>("POST", `${taskPath(id)}/pull-request`, { branch, title, body: input.body, draft: input.draft === true });
  if (res.ok) refreshTask(id);
  return res;
}

/** Pushes new work to the task's branch (its PR updates by itself). */
export async function pushTask(id: string): Promise<ActionResult<Push>> {
  if (!UUID.test(id)) return TASK_NOT_FOUND;
  const res = await apiAction<Push>("POST", `${taskPath(id)}/push`, {});
  if (res.ok) refreshTask(id);
  return res;
}

const COMMIT = /^[0-9a-f]{40}$/;

/** Lets a fork PR preview run its current head (owners and admins). */
export async function approveCommit(id: string, sha: string): Promise<ActionResult> {
  if (!UUID.test(id) || !COMMIT.test(sha)) return { error: "This commit cannot be approved." };
  const res = await apiAction("POST", `${taskPath(id)}/approve-commit`, { sha });
  if (res.ok) refreshTask(id);
  return res;
}

/** A one-time link that signs the viewer in to the preview. */
export async function openTask(id: string): Promise<ActionResult<{ url: string }>> {
  return apiAction<{ url: string }>("POST", `${taskPath(id)}/open`);
}

export async function approveConfig(taskId: string, slug: string, sha256: string): Promise<ActionResult> {
  if (!UUID.test(taskId) || !SLUG_PATTERN.test(slug) || !SHA256.test(sha256)) return { error: "This preview config cannot be approved." };
  const res = await apiAction("POST", `/api/projects/${slug}/preview-config/${sha256}/approve`);
  if (res.ok) refreshTask(taskId);
  return res;
}

function labelsError(labels: string[]): Invalid | null {
  if (labels.length <= MAX_LABELS && labels.every((l) => LABEL.test(l))) return null;
  const message = `Use at most ${MAX_LABELS} labels of lower-case letters, digits and -.`;
  return { error: message, fieldErrors: { labels: message }, status: 422 };
}

function refreshRunners() {
  revalidatePath("/settings/runners");
  revalidatePath("/tasks");
}

/** shared: an install runner (install admins only; the API answers 403 otherwise). */
export async function createRunner(input: { name: string; shared: boolean; labels: string[] }): Promise<ActionResult<{ runner: Runner; token: string }>> {
  const bad = labelsError(input.labels);
  if (bad) return bad;
  const res = await apiAction<{ runner: Runner; token: string }>("POST", "/api/runners", { name: input.name, shared: input.shared, labels: input.labels });
  if (res.ok) refreshRunners();
  return res;
}

/** Renames a runner, replaces its labels, or stops and resumes its new claims. */
export async function updateRunner(id: string, input: { name?: string; labels?: string[]; accepting?: boolean }): Promise<ActionResult<Runner>> {
  if (!UUID.test(id)) return { error: "Runner not found." };
  if (input.labels) {
    const bad = labelsError(input.labels);
    if (bad) return bad;
  }
  if (input.name !== undefined && (!input.name.trim() || input.name.trim().length > 100)) {
    return { error: "Name it in 1 to 100 characters.", fieldErrors: { name: "Name it in 1 to 100 characters." }, status: 422 };
  }
  const body = {
    ...(input.name !== undefined ? { name: input.name.trim() } : {}),
    ...(input.labels ? { labels: input.labels } : {}),
    ...(input.accepting !== undefined ? { accepting: input.accepting } : {}),
  };
  const res = await apiWrite<Runner>("PATCH", `/api/runners/${id}`, body);
  if (res.ok) refreshRunners();
  return res;
}

export async function deleteRunner(id: string): Promise<ActionResult> {
  if (!UUID.test(id)) return { error: "Runner not found." };
  const res = await apiAction("DELETE", `/api/runners/${id}`);
  if (res.ok) refreshRunners();
  return res;
}
