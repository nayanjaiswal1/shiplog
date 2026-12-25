"use server";

import { revalidatePath } from "next/cache";
import { apiAction, apiTry, type ActionResult } from "@nayanjaiswal1/kit/api/server";
import type { Draft } from "@/lib/types";
import { REPO_PATTERN, SLUG_PATTERN } from "@/lib/validation";
import { SECRET_NAME, secretValueError } from "./names";
import { apiWrite, type CodedResult } from "../../../settings/coding-agents/request";
import { MODEL_PATTERN } from "../../../settings/coding-agents/rules";
import { UUID } from "../../../tasks/ids";

function secretPath(slug: string, name: string): string | null {
  if (!SLUG_PATTERN.test(slug) || !SECRET_NAME.test(name)) return null;
  return `/api/projects/${slug}/secrets/${name}`;
}

/** Adds or replaces a secret's value. */
export async function saveSecret(slug: string, name: string, value: string): Promise<ActionResult> {
  const path = secretPath(slug, name);
  if (!path) return { error: "Use capital letters, digits and _, starting with a letter.", fieldErrors: { name: "Use capital letters, digits and _, starting with a letter." } };
  const bad = secretValueError(value);
  if (bad) return { error: bad, fieldErrors: { value: bad } };
  const res = await apiWrite<undefined>("PUT", path, { value });
  if (res.ok) revalidatePath(`/projects/${slug}/secrets`);
  return res;
}

export async function deleteSecret(slug: string, name: string): Promise<ActionResult> {
  const path = secretPath(slug, name);
  if (!path) return { error: "Secret not found." };
  const res = await apiAction("DELETE", path);
  if (res.ok) revalidatePath(`/projects/${slug}/secrets`);
  return res;
}

/** Turns PR previews on or off for the project (owners and admins; the API answers 403 otherwise). */
export async function setPrPreviews(slug: string, enabled: boolean): Promise<ActionResult> {
  if (!SLUG_PATTERN.test(slug)) return { error: "Project not found." };
  const res = await apiWrite<undefined>("PUT", `/api/projects/${slug}/pr-previews`, { enabled });
  if (res.ok) {
    revalidatePath(`/projects/${slug}/secrets`);
    revalidatePath("/tasks");
  }
  return res;
}

/** The stored draft of one repo; data null when there is none (404). */
export async function loadDraft(slug: string, repo: string): Promise<ActionResult<Draft | null>> {
  if (!SLUG_PATTERN.test(slug) || !REPO_PATTERN.test(repo)) return { error: "Project not found." };
  const res = await apiTry<Draft>(`/api/projects/${slug}/preview-config/draft?repo=${encodeURIComponent(repo)}`);
  if (res.status === 404) return { ok: true, data: null };
  return res;
}

/** Asks the model for a .shiplog/preview.yml (up to 100 s); the error's code and detail go back for draftError. */
export async function draftConfig(slug: string, input: { repo: string; key_id: string; model: string }): Promise<CodedResult<Draft>> {
  if (!SLUG_PATTERN.test(slug)) return { error: "Project not found.", status: 404 };
  const model = input.model.trim();
  const fields: Record<string, string> = {};
  if (!REPO_PATTERN.test(input.repo)) fields.repo = "Pick a repo.";
  if (!UUID.test(input.key_id)) fields.key_id = "Pick a key.";
  if (model && !MODEL_PATTERN.test(model)) fields.model = "A model name has letters, digits and . _ - [ ] only.";
  if (Object.keys(fields).length) return { error: Object.values(fields)[0], fieldErrors: fields, status: 422 };
  return apiWrite<Draft>("POST", `/api/projects/${slug}/preview-config/draft`, { repo: input.repo, ref: "", key_id: input.key_id, model });
}
