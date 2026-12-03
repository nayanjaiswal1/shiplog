"use server";

import { revalidatePath } from "next/cache";
import { redirect } from "next/navigation";
import { apiAction, authPost, type ActionResult } from "@nayanjaiswal1/kit/api/server";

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

export async function signOut(): Promise<void> {
  await authPost("/api/auth/logout");
  redirect("/login");
}
