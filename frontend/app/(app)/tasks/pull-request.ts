import type { PrState, PullRequest, Push } from "@/lib/types";

/** runnerapi.MaxBranch. */
const MAX_BRANCH = 200;
/** Contract m5 §6: the title part of the default branch. */
const MAX_SLUG = 40;
const BRANCH = /^[A-Za-z0-9][A-Za-z0-9._/-]*$/;
/** Contract m5 §6: the PR title is 1..256 characters, the body at most 65536 bytes. */
export const MAX_PR_TITLE = 256;
export const MAX_PR_BODY_BYTES = 65536;
export const BRANCH_ERROR = "Use letters, digits and . _ / -, starting with a letter or digit, with no \"..\" (200 at most).";
export const TITLE_ERROR = `Give the PR a title of 1 to ${MAX_PR_TITLE} characters.`;
export const BODY_ERROR = "The description is too long for GitHub (64 KiB at most).";

/** The API's default branch (contract m5 §6): task/<number>-<slug>, task/<number> when the title has no letters or digits. */
export function defaultBranch(number: number, title: string): string {
  const slug = title
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, MAX_SLUG)
    .replace(/-+$/, "");
  return slug ? `task/${number}-${slug}` : `task/${number}`;
}

/** Mirrors runnerapi.ValidBranch, so the dialog flags a bad name before the API's 422. */
export function validBranch(b: string): boolean {
  if (b.length > MAX_BRANCH || !BRANCH.test(b) || b.includes("..") || b.includes("//") || b.endsWith("/") || b.endsWith(".")) return false;
  return b.split("/").every((part) => !part.startsWith(".") && !part.endsWith(".lock"));
}

/** The API refuses the PR's base as the push target (security §4): the work goes to a branch of its own. */
export function isBaseBranch(branch: string, base: string): boolean {
  const name = (b: string) => b.trim().replace(/^refs\/heads\//, "");
  return base !== "" && name(branch) === name(base);
}

export const baseBranchError = (base: string): string => `Push to a new branch, not the base branch ${base}.`;

export const pushActive = (p: Push | null): boolean => p?.status === "queued" || p?.status === "running";

/** The push status line (contract m5 §8); null when there is nothing to say. */
export function pushStatusText(p: Push | null): string | null {
  if (!p) return null;
  if (p.status === "queued" || p.status === "running") return `Pushing to ${p.branch}…`;
  if (p.status !== "failed") return null;
  switch (p.reason) {
    case "rejected":
      return "The branch changed on GitHub. shiplog never force-pushes; ask the agent to merge the remote changes.";
    case "workflow":
      return `GitHub refuses changes to workflow files from apps: ${p.detail}`;
    case "empty":
      return "Nothing to push yet.";
    default:
      // permission, error and pr carry the API's own sentence.
      return p.detail || "The push failed.";
  }
}

const PR_STATE: Record<Exclude<PrState, "">, string> = { open: "open", merged: "merged", closed: "closed" };

export const prChipLabel = (pr: Pick<PullRequest, "number" | "state">): string => `PR #${pr.number} · ${PR_STATE[pr.state]}`;

/** A kind pr task's header: "PR #34 · <title>"; the stored title already starts with "PR #34: ". */
export function prHeaderTitle(number: number, title: string): string {
  const prefix = `PR #${number}: `;
  return `PR #${number} · ${title.startsWith(prefix) ? title.slice(prefix.length) : title}`;
}

/** A fork PR whose current head was not approved yet: it runs nothing until an owner or admin approves it. */
export const forkWaiting = (pr: PullRequest | null): pr is PullRequest => Boolean(pr?.fork && pr.head_sha && pr.head_sha !== pr.approved_sha);
