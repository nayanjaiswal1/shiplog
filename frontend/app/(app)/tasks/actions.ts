"use server";

import { revalidatePath } from "next/cache";
import { redirect } from "next/navigation";
import { apiAction, type ActionResult } from "@nayanjaiswal1/kit/api/server";
import type { ProjectDetail, Runner, TaskDetail } from "@/lib/types";
import { SLUG_PATTERN } from "@/lib/validation";
import { SHA256, UUID } from "./ids";

function taskPath(id: string): string {
  if (!UUID.test(id)) throw new Error("invalid task id");
  return `/api/tasks/${id}`;
}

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
export async function createTask(input: { project: string; repo: string; ref: string; title: string }): Promise<ActionResult> {
  if (!SLUG_PATTERN.test(input.project)) return { error: "Pick a project.", fieldErrors: { project: "Pick a project." } };
  const res = await apiAction<TaskDetail>("POST", "/api/tasks", input);
  if (!res.ok || !res.data) return { error: res.error ?? "Could not start the preview.", fieldErrors: res.fieldErrors, status: res.status };
  revalidatePath("/tasks");
  redirect(`/tasks/${res.data.id}`);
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
