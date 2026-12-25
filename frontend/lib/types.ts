// Shapes of the shiplog API responses (backend/internal/...).

export interface User {
  id: string;
  login: string;
  name: string;
  avatar_url: string;
}

export type WorkspaceRole = "owner" | "admin" | "member";

/** GET /api/workspaces item (backend/internal/workspaces). */
export interface WorkspaceSummary {
  id: string;
  name: string;
  role: WorkspaceRole;
  personal: boolean;
  github_account: string;
  installed: boolean;
  suspended: boolean;
  active: boolean;
}

export interface MyInvite {
  workspace_id: string;
  workspace_name: string;
  role: Exclude<WorkspaceRole, "owner">;
  invited_by: string;
  expires_at: string;
}

export interface Workspaces {
  items: WorkspaceSummary[];
  invites: MyInvite[];
  /** Installs the GitHub App on a new account; "" when the server has no App. */
  install_url: string;
}

export interface Member {
  user_id: string;
  login: string;
  name: string;
  avatar_url: string;
  role: WorkspaceRole;
  joined_at: string;
}

export interface Invite {
  github_id: number;
  login: string;
  role: Exclude<WorkspaceRole, "owner">;
  created_at: string;
  expires_at: string;
}

/** GET /api/workspace: the active workspace. */
export interface WorkspaceDetail {
  workspace: WorkspaceSummary;
  members: Member[];
  invites: Invite[];
  can_manage: boolean;
  /** Links the GitHub App to this workspace; "" when linked, not allowed or no App. */
  install_url: string;
  max_members: number;
}

export interface Page<T> {
  items: T[];
  next_cursor: string;
}

export interface ProjectSummary {
  slug: string;
  name: string;
  repos: string[];
  synced_at: string | null;
  created_at: string;
}

interface Repo {
  id: string;
  full_name: string;
  default_branch: string;
  synced_at: string | null;
  /** Webhook-driven sync: last event received, last refresh, its error ("" when it worked). */
  event_at: string | null;
  live_synced_at: string | null;
  live_error: string;
}

export interface SyncRun {
  id: number;
  status: "running" | "succeeded" | "failed";
  error: string;
  stats: Partial<Record<"prs" | "tags" | "issues" | "runs" | "linked", number>>;
  started_at: string;
  finished_at: string | null;
}

interface Project {
  id: string;
  slug: string;
  name: string;
  repos: Repo[];
  last_sync: SyncRun | null;
  /** GitHub App webhooks reach this project (its workspace is linked and not suspended). */
  live: boolean;
}

interface Version {
  name: string;
  date: string;
  prs: number;
}

export interface ProjectDetail {
  project: Project;
  /** Newest first. */
  versions: Version[];
  /** PRs merged after the latest tag. */
  unreleased: number;
}

/** GET /api/projects/{slug}/changes item (backend/internal/report/changes.go). */
export interface MergedChange {
  repo: string;
  number: number;
  title: string;
  url: string;
  author: string;
  merged_at: string;
  /** Conventional type (feat, fix, ...); "" when unknown. */
  type: string;
  breaking: boolean;
  /** Version tag that shipped it; "" when not released yet. */
  release: string;
  additions: number;
  deletions: number;
  files: number;
  /** The description's "In plain words" section; "" when it has none. */
  summary: string;
  description: string;
}

export type Category = "new" | "changed" | "fixed" | "removed" | "other" | "unclassified";

export interface ChangeRef {
  repo: string;
  number: number;
  title: string;
  url: string;
  /** GitHub login of the PR's author. */
  author: string;
  type: string;
  scope: string;
  breaking: boolean;
  category: Category;
  type_rule: string;
  feature: string;
  feature_rule: string;
  release: string;
  release_rule: string;
  issues: number[];
  tests: string[];
  test_count: number;
  docs: string[];
  doc_count: number;
}

export interface FeatureChange {
  feature: string;
  new: ChangeRef[];
  changed: ChangeRef[];
  fixed: ChangeRef[];
  removed: ChangeRef[];
  other: ChangeRef[];
  tested: boolean;
  documented: boolean;
}

interface Evidence {
  kind: "pr" | "run" | "issue";
  ref: string;
  url: string;
}

export interface Gap {
  kind: string;
  message: string;
  feature: string;
  repo: string;
  evidence: Evidence[];
}

export interface CompareResult {
  project: string;
  from: string;
  to: string;
  repos: { repo: string; from_tag: string; to_tag: string; prs: number; skipped?: string }[];
  summary: Record<"total" | "new" | "changed" | "fixed" | "removed" | "other" | "unclassified", number>;
  features: FeatureChange[];
  unclassified: ChangeRef[];
  gaps: Gap[];
  rules: Record<string, string>;
}

export interface McpToken {
  id: string;
  name: string;
  created_at: string;
  last_used_at: string | null;
}

/** A remote MCP client the user approved for one workspace (backend/internal/mcpauth). */
export interface OAuthGrant {
  id: string;
  client_name: string;
  redirect_host: string;
  workspace_id: string;
  workspace_name: string;
  created_at: string;
  last_used_at: string | null;
}

/** The OAuth authorization request the consent screen approves (RFC 6749 §4.1.1). */
export interface OAuthRequest {
  client_id: string;
  redirect_uri: string;
  response_type: string;
  code_challenge: string;
  code_challenge_method: string;
  state: string;
  resource: string;
}

// Browser agent (backend/internal/agent).

export type AgentState = "idle" | "working" | "takeover" | "stopped" | "error";

export interface AgentEvent {
  kind: "pointer" | "click" | "typing" | "url" | "status" | "message" | "step" | "frame" | "error";
  x?: number;
  y?: number;
  text?: string;
  role?: "user" | "assistant" | "system";
  data?: string;
  state?: AgentState | "ok" | "failed";
}

export interface AgentStatus {
  enabled: boolean;
  sessions: string[] | null;
}

export interface TestStep {
  action: string;
  role?: string;
  name?: string;
  x?: number;
  y?: number;
  text?: string;
  value?: string | number | boolean;
  url?: string;
  method?: string;
  path?: string;
  status?: number;
}

export interface UiTestSummary {
  id: string;
  name: string;
  start_url: string;
  steps: number;
  created_at: string;
  last_status?: UiTestRunStatus;
  last_run_at?: string;
}

export interface UiTest {
  id: string;
  created_at: string;
  spec: { name: string; task: string; start_url: string; steps: TestStep[] };
}

export type UiTestRunStatus = "queued" | "running" | "passed" | "failed" | "error";

export interface UiTestRun {
  id: number;
  test_id: string;
  status: UiTestRunStatus;
  result: { passed: boolean; ms: number; steps: { index: number; ok: boolean; error?: string; ms: number }[] | null };
  error?: string;
  created_at: string;
  finished_at?: string;
}

export type QaStatus = "passed" | "failed" | "blocked" | "error";

export interface QaSettings {
  target_url: string;
  notes: string;
  login_username: string;
  has_password: boolean;
  updated_at: string;
}

export interface QaCase {
  id: string;
  code: string;
  feature: string;
  title: string;
  priority: "high" | "medium" | "low";
  steps: string[];
  expected: string;
  needs_login: boolean;
  status: QaStatus | "";
  summary: string;
  last_run_at: string | null;
}

export interface QaRun {
  id: number;
  kind: "generate" | "run";
  status: "running" | "succeeded" | "failed" | "canceled";
  error: string;
  total: number;
  done: number;
  passed: number;
  failed: number;
  blocked: number;
  input_tokens: number;
  output_tokens: number;
  started_at: string;
  finished_at: string | null;
}

export interface QaStep {
  action: string;
  detail: string;
  error?: string;
}

export interface QaResult {
  id: number;
  run_id: number;
  case_id: string;
  case_code: string;
  case_title: string;
  status: QaStatus;
  summary: string;
  steps: QaStep[];
  has_screenshot: boolean;
  duration_ms: number;
  created_at: string;
}

export interface QaOverview {
  enabled: boolean;
  has_key: boolean;
  settings: QaSettings;
  cases: QaCase[];
  active_run: QaRun | null;
  max_cases: number;
}

export interface AnthropicKeyStatus {
  configured: boolean;
  hint: string;
}

/** One version of the release notes of a tag: generated by shiplog or polished by an AI. */
export interface ReleaseNote {
  id: number;
  repo_id: string;
  tag: string;
  prev_tag: string;
  source: "generated" | "ai";
  /** Provider and model of an AI version, e.g. "anthropic:claude-opus-5-5". */
  model: string;
  /** GitHub Markdown, as published. */
  body: string;
  /** GitHub login; "" when written by the on-tag job. */
  created_by: string;
  created_at: string;
  /** Last time this version became the GitHub Release body. */
  published_at: string | null;
  release_url: string;
  /** Why the last publish failed; "" when it worked or never ran. */
  publish_error: string;
}

export interface ReleaseNoteSettings {
  publish_on_tag: boolean;
  overwrite: boolean;
}

export interface ReleaseNotesPage {
  repo_id: string;
  tag: string;
  /** Newest first. */
  items: ReleaseNote[];
  next_cursor: string;
  settings: ReleaseNoteSettings;
  /** The caller has an AI model for "Polish with AI". */
  ai_ready: boolean;
}

// Tasks: live previews run by a workspace's runner (backend/internal/tasks, contracts.md "User API").

/** Milestone 6: "asleep" = services scaled to zero after the idle time; a visit wakes it (detail "Waking up" meanwhile). */
export type TaskState = "queued" | "preparing" | "needs_approval" | "starting" | "ready" | "asleep" | "failed" | "deleting" | "closed";

/** GET /api/tasks item. */
export interface TaskSummary {
  id: string;
  /** Per workspace, from 1. */
  number: number;
  title: string;
  /** null once the project was deleted. */
  project: { slug: string; name: string } | null;
  repo: string;
  ref: string;
  /** Full 40-character SHA the ref resolved to. */
  commit: string;
  desired: "running" | "deleted";
  state: TaskState;
  detail: string;
  created_by: { login: string } | null;
  created_at: string;
  updated_at: string;
  /** Milestone 3: "backend" is a project's shared backend for UI-only tasks. */
  kind: TaskKind;
  type: TaskType;
  /** The coding agent's provider; "" without one. */
  agent: "" | AgentProvider;
  memory_mib: number;
  /** Milestone 5: the task's GitHub PR; null without one. */
  pr_number: number | null;
  pr_url: string;
  pr_state: PrState;
  /** Milestone 6: set exactly while state is "asleep" (reset by Keep). */
  asleep_since: string | null;
}

export interface TaskEvent {
  id: number;
  at: string;
  level: "info" | "warn" | "error";
  message: string;
}

/** GET /api/tasks/{id}. Its `agent` is the agent object, not the Summary's provider string (Go embedding: the outer field wins). */
export interface TaskDetail extends Omit<TaskSummary, "agent"> {
  /** online: seen within the last 60 s. */
  runner: { id: string; name: string; online: boolean } | null;
  /** "" until ready. */
  preview_url: string;
  /** The .shiplog/preview.yml the runner found at the commit. */
  config: { sha256: string; body: string; approved: boolean } | null;
  /** Last 200, oldest first. */
  events: TaskEvent[];
  can_delete: boolean;
  can_approve: boolean;
  /** Milestone 2: the coding agent; null for a preview without one. */
  agent: TaskAgent | null;
  /** May send messages and stop the agent: the creator, owners and admins. */
  can_message: boolean;
  /** Milestone 3 (openspec/changes/m3/contracts.md §5.6). */
  settings: TaskSettings;
  sources: TaskSources;
  /** [] until the runner planned. */
  choices: TaskChoice[];
  /** The cleanup ledger, kind then name. */
  resources: TaskResource[];
  /** The shared backend of a UI-only task; null otherwise. */
  backend: { id: string; number: number; state: TaskState } | null;
  /** For a shared backend: how many UI-only tasks use it; 0 otherwise. */
  ui_tasks: number;
  disk_used_mib: number;
  /** Milestone 4: the template the task was made from; id "builtin:<slug>" for a built-in, "" for a deleted template. */
  template: TemplateRef | null;
  /** Milestone 5 (openspec/changes/m5/contracts.md §6): the branch pushes go to; "" until the first push request. */
  branch: string;
  pull_request: PullRequest | null;
  /** The latest push request. */
  push: Push | null;
  /** The agent's work has changes never pushed. */
  unpushed: boolean;
  /** May push, open a PR and delete: the creator, owners and admins. */
  can_push: boolean;
  /** May approve a fork PR's new commit: owners and admins. */
  can_approve_commit: boolean;
  /** Milestone 6: asleep for at least 14 days and can_delete: ask whether to delete or keep it. */
  ask_delete: boolean;
}

// Milestone 5: GitHub PRs with preview links (openspec/changes/m5/contracts.md §6).

/** "" without a PR. */
export type PrState = "" | "open" | "closed" | "merged";

export interface PullRequest {
  number: number;
  url: string;
  state: Exclude<PrState, "">;
  /** Opened from a fork: every new head waits for an owner or admin. */
  fork: boolean;
  head_sha: string;
  /** The fork head last approved; "" before any. */
  approved_sha: string;
}

type PushStatus = "queued" | "running" | "done" | "failed";
/** Set when failed; "" otherwise. */
type PushReason = "" | "rejected" | "permission" | "workflow" | "empty" | "error" | "pr";

export interface Push {
  id: number;
  status: PushStatus;
  branch: string;
  /** The push also opens a PR. */
  open_pr: boolean;
  reason: PushReason;
  detail: string;
  head_sha: string;
  created_at: string;
  updated_at: string;
}

/** A file changed since the task's base commit (runnerapi.FileChange). */
interface FileChange {
  path: string;
  added: number;
  removed: number;
  /** added and removed are 0. */
  binary: boolean;
}

/** GET /api/tasks/{id}/changes. */
export interface TaskChanges {
  head: string;
  pushed_head: string;
  pushed_sha: string;
  changes: FileChange[];
  truncated: boolean;
  unpushed: boolean;
}

/** GET /api/tasks/{id}/pull-request/draft. */
export interface PullRequestDraft {
  branch: string;
  base: string;
  title: string;
  body: string;
}

/** GET /api/projects/{slug}/pr-previews. */
export interface PrPreviews {
  enabled: boolean;
  can_edit: boolean;
}

// Milestone 3: settings, data choices, ledger and limits (openspec/changes/m3/contracts.md §5).

/** "pr": the preview of a PR opened elsewhere (milestone 5). */
export type TaskKind = "task" | "backend" | "pr";
export type TaskType = "full" | "ui";
export type DataChoice = "auto" | "shared" | "container";

/** A task's final settings (runnerapi.Settings): always complete. */
export interface TaskSettings {
  type: TaskType;
  data: { postgres: DataChoice; redis: Exclude<DataChoice, "shared">; minio: DataChoice };
  env: Record<string, string>;
  memory_mib: number;
  disk_mib: number;
  /** Milestone 4 (openspec/changes/m4/contracts.md §1). */
  agent: AgentProvider;
  /** "" = the CLI's default. */
  model: string;
  /** Project's, then the template's, then the task's; sources "rules.<i>". */
  rules: string[];
  prompt_before: string;
  prompt_after: string;
  /** Sorted; a runner must have all of them. */
  labels: string[];
  /** Milestone 6: minutes without a visit before the preview sleeps, 5..1440; 0 on tasks from before (= 30). */
  idle_minutes: number;
}

/** One settings layer (plan.Partial): only the fields it sets. Rules are appended; labels replace ([] clears). */
export interface TaskSettingsLayer {
  type?: TaskType;
  data?: { postgres?: DataChoice; redis?: Exclude<DataChoice, "shared">; minio?: DataChoice };
  env?: Record<string, string>;
  memory_mib?: number;
  disk_mib?: number;
  agent?: AgentProvider;
  model?: string;
  rules?: string[];
  prompt_before?: string;
  prompt_after?: string;
  labels?: string[];
  idle_minutes?: number;
}

/** A template's id and name; id "builtin:<slug>" for a built-in, "" for a deleted template. */
export interface TemplateRef {
  id: string;
  name: string;
}

/** GET /api/task-templates item (contracts m4 §3.1). Built-ins have id "builtin:<slug>". */
export interface TaskTemplate {
  id: string;
  name: string;
  description: string;
  /** null = a workspace template. */
  project: { slug: string; name: string } | null;
  settings: TaskSettingsLayer;
  is_default: boolean;
  builtin: boolean;
  created_by: { login: string } | null;
  created_at: string;
  updated_at: string;
  can_edit: boolean;
}

/** GET /api/task-templates: built-ins come on every page. */
export interface TaskTemplatePage extends Page<TaskTemplate> {
  builtin: TaskTemplate[];
}

/** One side of GET /api/tasks/compare (contracts m4 §4). */
export interface CompareSide {
  task: TaskDetail;
  /** From the agent's file_changed events, by path, at most 500. */
  files: { path: string; changes: number }[];
  files_more: boolean;
  agent_seconds: number;
  turns: number;
}

/** GET /api/tasks/compare (contracts m4 §4). */
export interface TaskCompareResult {
  a: CompareSide;
  b: CompareSide;
}

export type SettingSource = "built_in" | "project" | "template" | "task" | "ceiling" | "agent";

/**
 * Source of each final field: "type", "data.postgres", "data.redis", "data.minio", "memory_mib", "disk_mib", "env.<NAME>",
 * "agent", "model", "prompt_before", "prompt_after", "labels", "rules.<i>".
 */
export type TaskSources = Record<string, SettingSource>;

/** One decision of plan.Data, with its reason. */
export interface TaskChoice {
  service: "postgres" | "redis" | "minio" | "backend";
  mode: "shared" | "container" | "own" | "backend";
  reason: string;
}

export type ResourceKind = "namespace" | "database" | "bucket" | "login";

/** One cleanup ledger row of a task. */
export interface TaskResource {
  kind: ResourceKind;
  /** Exact name, so a person can remove it by hand. */
  name: string;
  state: "creating" | "created" | "deleting" | "deleted";
  /** On a shared server; false inside the task's namespace. */
  shared: boolean;
  attempts: number;
  error: string;
  updated_at: string;
  /** attempts >= 5. */
  stuck: boolean;
}

/** A limit row; null = no limit at that level. */
export interface TaskLimits {
  max_running: number | null;
  max_memory_mib: number | null;
  max_queued: number | null;
}

export interface TaskUsage {
  running: number;
  memory_mib: number;
  queued: number;
}

/** GET /api/task-limits. */
export interface TaskLimitsView {
  workspace: TaskLimits;
  instance: { default_memory_mib: number; max_memory_mib: number; default_disk_mib: number; max_disk_mib: number; max_queued: number };
  usage: TaskUsage;
  /** The caller's effective limits and usage. */
  mine: { limits: TaskLimits; usage: TaskUsage };
  can_edit: boolean;
  /** Install runners may take this workspace's tasks. */
  install_runners: boolean;
}

/** GET /api/task-limits/people item. */
export interface PersonLimits {
  user: { id: string; login: string };
  limits: TaskLimits;
  usage: TaskUsage;
  updated_at: string;
}

/** The shared data servers a runner has. */
export interface RunnerServers {
  /** 0: no shared Postgres. */
  postgres_major: number;
  postgres_extensions: string[];
  minio: boolean;
}

/** Something with the runner's mark that no task explains; never deleted by shiplog. */
export interface RunnerLeftover {
  kind: ResourceKind;
  name: string;
  /** "" when the mark holds only part of it. */
  task_id: string;
}

/** POST /api/tasks/resolve. */
export interface ResolveResult {
  settings: TaskSettings;
  sources: TaskSources;
  choices: TaskChoice[];
  config: { found: boolean; sha256: string; approved: boolean };
  /** Sentences: missing or invalid config, no runner, a data choice that cannot work, labels no runner has. */
  problems: string[];
  /** The chosen template; null for none. */
  template: TemplateRef | null;
  /** The project's default template when it applies (not the chosen one). */
  project_default: TemplateRef | null;
}

// Coding agents (milestone 2, openspec/changes/m2/contracts.md).

/** Milestone 6 adds Codex (openspec/changes/m6/contracts.md §3.1). */
export type AgentProvider = "claude" | "codex";

export interface TaskAgent {
  provider: AgentProvider;
  /** Task default; "" = the CLI's. */
  model: string;
  key: { id: string; name: string; last4: string; scope: "workspace" | "personal" } | null;
  status: "idle" | "working" | "needs_you";
  /** Why it needs you; "" unless status is needs_you. */
  needs_you: string;
  /** A session exists, so the next message continues it. */
  has_session: boolean;
}

export type TaskMessageStatus = "queued" | "running" | "done" | "failed" | "stopped";

/** GET /api/tasks/{id}/messages item, and the SSE "message" event. */
export interface TaskMessage {
  id: number;
  body: string;
  model: string;
  /** Milestone 6: the agent that ran or will run it; "" only on rows the API could not backfill. */
  agent: "" | AgentProvider;
  status: TaskMessageStatus;
  /** With failed: "limit" or "key" when the user must act, "" otherwise. */
  reason: "" | "limit" | "key";
  detail: string;
  user: { login: string } | null;
  created_at: string;
  started_at: string | null;
  finished_at: string | null;
  updated_at: string;
}

export type TaskAgentEventKind = "started" | "message" | "thinking" | "tool_started" | "tool_finished" | "file_changed" | "turn_finished" | "error" | "raw";

/** The SSE "agent" event of GET /api/tasks/{id}/events: backend coding.Event plus ids. */
export interface TaskAgentEvent {
  id: number;
  message_id: number;
  at: string;
  kind: TaskAgentEventKind;
  text?: string;
  tool?: string;
  tool_id?: string;
  input?: string;
  output?: string;
  failed?: boolean;
  path?: string;
  session?: string;
  model?: string;
  usage?: { input_tokens: number; output_tokens: number; cache_read_tokens: number; cache_write_tokens: number; cost_usd: number };
}

/** Limits of a key; 0 or [] means none. */
export interface AgentKeyLimits {
  task_tokens: number;
  day_tokens: number;
  requests_per_minute: number;
  models: string[];
}

/** GET /api/agent-keys item. The value is never returned. */
export interface AgentKey {
  id: string;
  name: string;
  provider: AgentProvider;
  scope: "workspace" | "personal";
  /** The person for a personal key; null for a workspace key. */
  owner: { login: string } | null;
  last4: string;
  paused: boolean;
  limits: AgentKeyLimits;
  /** null = every project. */
  projects: { slug: string; name: string }[] | null;
  /** Tokens (input plus output) today, UTC. */
  used_today: number;
  can_manage: boolean;
  created_at: string;
  updated_at: string;
}

/** GET /api/agent-keys/{id}/usage item. */
export interface AgentKeyUsage {
  day: string;
  task: { id: string; number: number; title: string } | null;
  user: { login: string } | null;
  model: string;
  requests: number;
  input_tokens: number;
  output_tokens: number;
  /** Milestone 7: "draft" is a config draft (task is null then). */
  kind: "task" | "draft";
}

/** GET /api/runners item. */
export interface Runner {
  id: string;
  name: string;
  /** Prefix of its namespaces: sl-<instance>-. */
  instance: string;
  online: boolean;
  version: string;
  last_seen_at: string | null;
  max_tasks: number;
  open_tasks: number;
  created_at: string;
  /** 0 = no memory limit. */
  max_memory_mib: number;
  /** Per-task limit; 0 = none. */
  task_memory_mib: number;
  memory_in_use_mib: number;
  servers: RunnerServers;
  /** [] for an install runner seen by someone who is not an install admin. */
  leftovers: RunnerLeftover[];
  /** An install runner, shared by every workspace that allows them. */
  shared: boolean;
  labels: string[];
  /** false: claims no new tasks (draining). */
  accepting: boolean;
  can_edit: boolean;
  /** Milestone 7: what the runner last reported about itself. */
  checks: RunnerChecks;
}

/** runnerapi.CheckResult; status "" is a runner older than milestone 7 (not reported). */
export interface RunnerCheck {
  status: "" | "pending" | "ok" | "failed" | "skipped";
  detail: string;
}

/** runnerapi.Checks. */
interface RunnerChecks {
  /** Network blocking works: task pods cannot reach private addresses. */
  isolation: RunnerCheck;
  /** The shared Postgres and MinIO; skipped when the runner has neither. */
  data: RunnerCheck;
}

/** GET /api/runners. */
export interface RunnerPage extends Page<Runner> {
  /** The caller may create, edit and delete install runners. */
  install_admin: boolean;
  /** The workspace's setting: install runners may take its tasks. */
  install_runners: boolean;
}

/** GET /api/projects/{slug}/secrets item. Values are never sent back. */
export type ProjectSecret = { name: string; updated_at: string; updated_by: { login: string } | null };

// Milestone 6: fast start (openspec/changes/m6/contracts.md §7).

type CacheRunner = { id: string; name: string };

/** GET /api/projects/{slug}/preview-cache: what the workspace's runners keep to start this project's tasks fast. */
export interface PreviewCache {
  /** A kept result of prepare, shared by tasks of the base branch. */
  images: { runner: CacheRunner; key: string; built_at: string; size_mib: number; rebuilding: boolean }[];
  /** Waiting workspaces: code filled at commit, agent pod started. */
  pool: { runner: CacheRunner; commit: string; ready: boolean }[];
}

// Milestone 7: one-command install (openspec/changes/m7/contracts.md).

/** setup.AppInfo: the public part of the GitHub App made by the setup page. */
export interface SetupApp {
  slug: string;
  html_url: string;
  owner_login: string;
  owner_type: "User" | "Organization";
  created_at: string;
}

/** GET /api/setup (public, no secret). */
export interface SetupStatus {
  /** "setup" while GitHub is missing: nobody can sign in yet. */
  mode: "setup" | "ready";
  github: "env" | "stored" | "missing";
  /** The setup page can create the App (SHIPLOG_SETUP_TOKEN is set). */
  setup_open: boolean;
  /** Set when github is "stored". */
  app: SetupApp | null;
  public_url: string;
  /** false: no webhook, PRs are found by the one-minute check. */
  webhooks: boolean;
}

/** POST /api/setup/github/manifest: POST the manifest's JSON as the form field "manifest" to post_url. */
export interface ManifestResponse {
  post_url: string;
  manifest: Record<string, unknown>;
}

/** setup.CheckItem: one row of Getting started. */
export interface SetupCheck {
  id: "github_app" | "app_installed" | "runner" | "isolation" | "memory" | "agent_key";
  status: "ok" | "failed" | "pending";
  title: string;
  detail: string;
  /** A dashboard path or an https URL on GitHub; "" when none. */
  action: string;
}

/** GET /api/setup/checks. */
export interface SetupChecks {
  items: SetupCheck[];
  /** Every item ok. */
  ready: boolean;
}

/** tasks.DraftSummary: the draft in plain words; lists are never null. */
interface DraftSummary {
  services: { name: string; run: string; port: number; public: boolean }[];
  prepare: string[];
  data: string[];
  secrets: string[];
  checks: string[];
}

/** tasks.Draft: POST and GET /api/projects/{slug}/preview-config/draft. */
export interface Draft {
  repo: string;
  ref: string;
  commit: string;
  /** The .shiplog/preview.yml text. */
  body: string;
  agent: AgentProvider;
  model: string;
  summary: DraftSummary;
  created_by: { login: string } | null;
  created_at: string;
  /** GitHub's new-file page with the file filled in; "" when too long for a link. */
  new_file_url: string;
}
