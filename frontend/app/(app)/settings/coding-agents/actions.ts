"use server";

import { revalidatePath } from "next/cache";
import { apiAction, type ActionResult } from "@nayanjaiswal1/kit/api/server";
import type { AgentKey, AgentKeyUsage, AgentProvider, Page } from "@/lib/types";
import { UUID } from "../../tasks/ids";
import { apiWrite } from "./request";
import { fieldErrors, keySettingsSchema, keyValueSchema, newKeySchema, type KeySettings, type NewKey } from "./rules";

const NOT_FOUND = { error: "Key not found.", status: 404 };

function refresh(id?: string) {
  revalidatePath("/settings/coding-agents");
  if (id) revalidatePath(`/settings/coding-agents/${id}`);
  // Task pages show the key's name and whether it needs replacing.
  revalidatePath("/tasks", "layout");
}

export async function addKey(input: NewKey): Promise<ActionResult<AgentKey>> {
  const parsed = newKeySchema.safeParse(input);
  if (!parsed.success) return { error: "Check the highlighted fields.", fieldErrors: fieldErrors(parsed.error), status: 422 };
  const res = await apiAction<AgentKey>("POST", "/api/agent-keys", parsed.data);
  if (res.ok) refresh();
  return res;
}

export async function editKey(id: string, input: KeySettings): Promise<ActionResult<AgentKey>> {
  if (!UUID.test(id)) return NOT_FOUND;
  const parsed = keySettingsSchema.safeParse(input);
  if (!parsed.success) return { error: "Check the highlighted fields.", fieldErrors: fieldErrors(parsed.error), status: 422 };
  const res = await apiWrite<AgentKey>("PATCH", `/api/agent-keys/${id}`, parsed.data);
  if (res.ok) refresh(id);
  return res;
}

export async function setKeyPaused(id: string, paused: boolean): Promise<ActionResult<AgentKey>> {
  if (!UUID.test(id)) return NOT_FOUND;
  const res = await apiWrite<AgentKey>("PATCH", `/api/agent-keys/${id}`, { paused: paused === true });
  if (res.ok) refresh(id);
  return res;
}

/** provider: the key's, so the value's prefix is checked before the round trip (the API checks it again). */
export async function replaceKeyValue(id: string, provider: AgentProvider, value: string): Promise<ActionResult<AgentKey>> {
  if (!UUID.test(id) || (provider !== "claude" && provider !== "codex")) return NOT_FOUND;
  const parsed = keyValueSchema(provider).safeParse(value);
  if (!parsed.success) return { error: parsed.error.issues[0]?.message, fieldErrors: { value: parsed.error.issues[0]?.message ?? "" }, status: 422 };
  const res = await apiWrite<AgentKey>("PUT", `/api/agent-keys/${id}/value`, { value: parsed.data });
  if (res.ok) refresh(id);
  return res;
}

export async function deleteKey(id: string): Promise<ActionResult> {
  if (!UUID.test(id)) return NOT_FOUND;
  const res = await apiAction("DELETE", `/api/agent-keys/${id}`);
  if (res.ok) refresh(id);
  return res;
}

/** The next page of a key's usage, for Load more. */
export async function keyUsage(id: string, cursor: string): Promise<ActionResult<Page<AgentKeyUsage>>> {
  if (!UUID.test(id)) return NOT_FOUND;
  const res = await apiAction<Page<AgentKeyUsage>>("GET", `/api/agent-keys/${id}/usage?cursor=${encodeURIComponent(cursor)}`);
  if (res.ok && res.data) return { ok: true, data: { items: res.data.items ?? [], next_cursor: res.data.next_cursor ?? "" } };
  return res;
}
