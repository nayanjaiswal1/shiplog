"use server";

import { revalidatePath } from "next/cache";
import { apiAction, type ActionResult } from "@nayanjaiswal1/kit/api/server";
import { SLUG_PATTERN } from "@/lib/validation";
import { SECRET_NAME, secretValueError } from "./names";
import { apiWrite } from "../../../settings/coding-agents/request";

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
