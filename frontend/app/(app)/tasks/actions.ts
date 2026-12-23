"use server";

import { revalidatePath } from "next/cache";
import { redirect } from "next/navigation";
import { apiAction, type ActionResult } from "@nayanjaiswal1/kit/api/server";
import type { Page, ProjectDetail, ResolveResult, Runner, TaskDetail, TaskMessage } from "@/lib/types";
import { REPO_PATTERN, SLUG_PATTERN } from "@/lib/validation";
import { MODEL_PATTERN, promptError } from "../settings/coding-agents/rules";
import { SHA256, UUID } from "./ids";
import { settingsInputSchema, type SettingsInput } from "./settings-form";

function taskPath(id: string): string {
  if (!UUID.test(id)) throw new Error("invalid task id");
  return `/api/tasks/${id}`;
}

const TASK_NOT_FOUND = { error: "Task not found.", status: 404 };

function refreshTask(id: string) {
  revalidatePath(`/tasks/${id}`);
  revalidatePath("/tasks");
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
  settings?: SettingsInput;
}): Promise<ActionResult> {
  if (!SLUG_PATTERN.test(input.project)) return { error: "Pick a project.", fieldErrors: { project: "Pick a project." } };
  const { prompt, key, settings, ...rest } = input;
  const agent = agentFields({ body: prompt ?? "", key }, true);
  if (!("ok" in agent)) return agent;
  const parsed = parseSettings(settings);
  if (!parsed.ok) return parsed.invalid;
  const res = await apiAction<TaskDetail>("POST", "/api/tasks", {
    ...rest,
    ...(prompt?.trim() ? { prompt, key: agent.key } : {}),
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
export async function resolveTask(input: { project: string; repo: string; ref: string; settings?: SettingsInput }): Promise<ActionResult<ResolveResult>> {
  if (!SLUG_PATTERN.test(input.project) || !REPO_PATTERN.test(input.repo) || !input.ref.trim() || input.ref.length > 255) {
    return { error: "Pick a project, a repo and a branch first." };
  }
  const parsed = parseSettings(input.settings);
  if (!parsed.ok) return parsed.invalid;
  const res = await apiAction<ResolveResult>("POST", "/api/tasks/resolve", {
    project: input.project,
    repo: input.repo,
    ref: input.ref.trim(),
    ...(parsed.settings ? { settings: parsed.settings } : {}),
  });
  if (!res.ok || !res.data) return res;
  // The API returns [] for lists; guard anyway so the panel never maps null.
  return { ok: true, data: { ...res.data, choices: res.data.choices ?? [], problems: res.data.problems ?? [] } };
}

/** Checks a prompt, model and key at the boundary; optional allows an empty prompt (Start preview without Claude). */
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

/** Sends Claude a message on the task; model and key are optional (the task's are kept). */
export async function sendMessage(id: string, input: { body: string; model?: string; key?: string }): Promise<ActionResult<TaskMessage>> {
  if (!UUID.test(id)) return TASK_NOT_FOUND;
  const agent = agentFields(input, false);
  if (!("ok" in agent)) return agent;
  const res = await apiAction<TaskMessage>("POST", `${taskPath(id)}/messages`, {
    body: agent.body,
    ...(agent.model ? { model: agent.model } : {}),
    ...(agent.key ? { key: agent.key } : {}),
  });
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

export async function deleteTask(id: string): Promise<ActionResult> {
  const res = await apiAction("DELETE", taskPath(id));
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

export async function createRunner(name: string): Promise<ActionResult<{ runner: Runner; token: string }>> {
  const res = await apiAction<{ runner: Runner; token: string }>("POST", "/api/runners", { name });
  if (res.ok) revalidatePath("/settings/runners");
  return res;
}

export async function deleteRunner(id: string): Promise<ActionResult> {
  if (!UUID.test(id)) return { error: "Runner not found." };
  const res = await apiAction("DELETE", `/api/runners/${id}`);
  if (res.ok) revalidatePath("/settings/runners");
  return res;
}
