// Words for milestone 3 values, shared by the task list, Start preview, the task page and Settings.
import type { AgentProvider, DataChoice, ResourceKind, SettingSource, TaskChoice, TaskKind, TaskType, TemplateRef } from "@/lib/types";

export const TYPE_LABEL: Record<TaskType, string> = { full: "Full stack", ui: "UI only" };

/** The list's type label: a backend is its own kind. */
export function taskTypeLabel(t: { kind: TaskKind; type: TaskType }): string {
  return t.kind === "backend" ? "Shared backend" : TYPE_LABEL[t.type];
}

export const DATA_LABEL: Record<DataChoice, string> = { auto: "Automatic", shared: "Shared server", container: "New container" };

const SOURCE_LABEL: Record<SettingSource, string> = {
  built_in: "Default",
  project: "Project",
  template: "Template",
  task: "This task",
  ceiling: "Instance ceiling",
  agent: "Agent",
};

/** "Template UI change" when the name is known; unknown sources show as they are. */
export function sourceLabel(source: string | undefined, names?: { template?: TemplateRef | null; project?: TemplateRef | null }): string {
  const s = (source ?? "built_in") as SettingSource;
  if (s === "template" && names?.template?.name) return `Template ${names.template.name}`;
  if (s === "project" && names?.project?.name) return `Project default ${names.project.name}`;
  return SOURCE_LABEL[s] ?? s;
}

/** The agent's product name, where an agent is chosen. */
export const AGENT_LABEL: Record<AgentProvider, string> = { claude: "Claude Code", codex: "Codex" };
/** The short name in running text: "Message Codex", "Switched to Claude". */
export const AGENT_NAME: Record<AgentProvider, string> = { claude: "Claude", codex: "Codex" };
/** Whose API key an agent uses (Settings → Coding agents). */
export const PROVIDER_LABEL: Record<AgentProvider, string> = { claude: "Anthropic", codex: "OpenAI" };

export const SERVICE_LABEL: Record<TaskChoice["service"], string> = { postgres: "Postgres", redis: "Redis", minio: "MinIO", backend: "Backend" };

export function modeLabel(c: Pick<TaskChoice, "service" | "mode">): string {
  switch (c.mode) {
    case "shared":
      return c.service === "backend" ? "Shared backend" : "Shared server";
    case "container":
      return "New container";
    case "own":
      return "Its own";
    case "backend":
      return "The shared backend's";
  }
}

export const RESOURCE_LABEL: Record<ResourceKind, string> = { namespace: "Namespace", database: "Database", bucket: "Bucket", login: "MinIO login" };

const gib = new Intl.NumberFormat("en", { maximumFractionDigits: 1 });

/** 4096 → "4 GiB", 512 → "512 MiB". */
export function formatMiB(mib: number): string {
  return mib >= 1024 ? `${gib.format(mib / 1024)} GiB` : `${mib} MiB`;
}

/** 30 → "30 min", 120 → "2 h", 90 → "1 h 30 min". */
export function formatMinutes(min: number): string {
  const h = Math.floor(min / 60);
  const m = min % 60;
  if (!h) return `${m} min`;
  return m ? `${h} h ${m} min` : `${h} h`;
}
