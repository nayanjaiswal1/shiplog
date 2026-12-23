"use server";

import { revalidatePath } from "next/cache";
import { apiAction, type ActionResult } from "@nayanjaiswal1/kit/api/server";
import type { TaskTemplate } from "@/lib/types";
import { SLUG_PATTERN } from "@/lib/validation";
import { apiWrite } from "../coding-agents/request";
import { UUID } from "../../tasks/ids";
import { settingsInputSchema, type SettingsInput } from "../../tasks/settings-form";

type Invalid = { error: string; fieldErrors: Record<string, string>; status: 422 };
const invalid = (field: string, message: string): Invalid => ({ error: message, fieldErrors: { [field]: message }, status: 422 });
const NOT_FOUND = { error: "Template not found.", status: 404 };

function refresh() {
  revalidatePath("/settings/templates");
  revalidatePath("/tasks");
}

/** Checks name, description and settings at the boundary (contracts m4 §3.1); the API checks them again. */
function check(input: { name?: string; description?: string; settings?: SettingsInput }): Invalid | null {
  if (input.name !== undefined && (!input.name.trim() || input.name.trim().length > 100)) return invalid("name", "Name it in 1 to 100 characters.");
  if (input.description !== undefined && input.description.trim().length > 500) return invalid("description", "Keep it under 500 characters.");
  if (input.settings !== undefined && !settingsInputSchema.safeParse(input.settings).success) {
    return invalid("settings", "These settings cannot be used. Check them and try again.");
  }
  return null;
}

/** 409 template_exists goes under the name. */
function conflictOnName<T>(res: ActionResult<T>): ActionResult<T> {
  if (res.status === 409) return { ...res, fieldErrors: { ...res.fieldErrors, name: res.error ?? "A template with this name already exists here." } };
  return res;
}

export async function createTemplate(input: {
  name: string;
  description: string;
  project: string;
  settings: SettingsInput;
  is_default: boolean;
}): Promise<ActionResult<TaskTemplate>> {
  if (input.project && !SLUG_PATTERN.test(input.project)) return invalid("project", "Pick a project.");
  if (input.is_default && !input.project) return invalid("is_default", "Only a project's template can be its default.");
  const bad = check(input);
  if (bad) return bad;
  const res = await apiAction<TaskTemplate>("POST", "/api/task-templates", {
    name: input.name.trim(),
    description: input.description.trim(),
    project: input.project,
    settings: input.settings,
    is_default: input.is_default,
  });
  if (res.ok) refresh();
  return conflictOnName(res);
}

/** Any of name, description, settings (the whole layer) and is_default; the project never changes. */
export async function updateTemplate(
  id: string,
  input: { name?: string; description?: string; settings?: SettingsInput; is_default?: boolean },
): Promise<ActionResult<TaskTemplate>> {
  if (!UUID.test(id)) return NOT_FOUND;
  const bad = check(input);
  if (bad) return bad;
  const res = await apiWrite<TaskTemplate>("PATCH", `/api/task-templates/${id}`, {
    ...(input.name !== undefined ? { name: input.name.trim() } : {}),
    ...(input.description !== undefined ? { description: input.description.trim() } : {}),
    ...(input.settings !== undefined ? { settings: input.settings } : {}),
    ...(input.is_default !== undefined ? { is_default: input.is_default } : {}),
  });
  if (res.ok) refresh();
  return conflictOnName(res);
}

export async function deleteTemplate(id: string): Promise<ActionResult> {
  if (!UUID.test(id)) return NOT_FOUND;
  const res = await apiAction("DELETE", `/api/task-templates/${id}`);
  if (res.ok) refresh();
  return res;
}
