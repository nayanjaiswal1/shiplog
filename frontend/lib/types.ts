// Shapes of the shiplog API responses (backend/internal/...).

export interface User {
  id: string;
  login: string;
  name: string;
  avatar_url: string;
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

export type Category = "new" | "changed" | "fixed" | "removed" | "other" | "unclassified";

export interface ChangeRef {
  repo: string;
  number: number;
  title: string;
  url: string;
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

export interface ChatState {
  open: boolean;
  working: boolean;
  url: string;
  log: { role: "user" | "agent" | "reply" | "check" | "error"; text: string }[];
  steps: number;
  shot: number;
}

export interface AnthropicKeyStatus {
  configured: boolean;
  hint: string;
}
