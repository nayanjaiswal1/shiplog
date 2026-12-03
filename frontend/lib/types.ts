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
