import { describe, expect, it } from "vite-plus/test";
import type { PullRequest, Push } from "@/lib/types";
import { defaultBranch, forkWaiting, isBaseBranch, prChipLabel, prHeaderTitle, pushActive, pushStatusText, validBranch } from "./pull-request";

const push = (p: Partial<Push>): Push => ({
  id: 1,
  status: "failed",
  branch: "task/12-x",
  open_pr: true,
  reason: "",
  detail: "",
  head_sha: "",
  created_at: "2026-12-23T10:00:00Z",
  updated_at: "2026-12-23T10:00:00Z",
  ...p,
});

describe("pushStatusText", () => {
  it("says where a queued or running push goes", () => {
    expect(pushStatusText(push({ status: "queued" }))).toBe("Pushing to task/12-x…");
    expect(pushStatusText(push({ status: "running" }))).toBe("Pushing to task/12-x…");
  });

  it("has one sentence per failure reason", () => {
    expect(pushStatusText(push({ reason: "rejected", detail: "ignored" }))).toBe(
      "The branch changed on GitHub. shiplog never force-pushes; ask the agent to merge the remote changes.",
    );
    expect(pushStatusText(push({ reason: "workflow", detail: ".github/workflows/ci.yml" }))).toBe(
      "GitHub refuses changes to workflow files from apps: .github/workflows/ci.yml",
    );
    expect(pushStatusText(push({ reason: "empty", detail: "ignored" }))).toBe("Nothing to push yet.");
    for (const reason of ["permission", "error", "pr"] as const) {
      expect(pushStatusText(push({ reason, detail: `the ${reason} sentence` }))).toBe(`the ${reason} sentence`);
    }
    expect(pushStatusText(push({ reason: "error" }))).toBe("The push failed.");
  });

  it("says nothing without a push or once it is done", () => {
    expect(pushStatusText(null)).toBeNull();
    expect(pushStatusText(push({ status: "done" }))).toBeNull();
  });

  it("counts only queued and running pushes as active", () => {
    expect(pushActive(push({ status: "queued" }))).toBe(true);
    expect(pushActive(push({ status: "running" }))).toBe(true);
    expect(pushActive(push({ status: "done" }))).toBe(false);
    expect(pushActive(push({ status: "failed" }))).toBe(false);
    expect(pushActive(null)).toBe(false);
  });
});

describe("defaultBranch", () => {
  it("slugs the title", () => {
    expect(defaultBranch(12, "Fix the Login page!")).toBe("task/12-fix-the-login-page");
    expect(defaultBranch(3, "  --Ünïcode & spaces--  ")).toBe("task/3-n-code-spaces");
  });

  it("cuts the slug to 40 characters without a trailing dash", () => {
    const b = defaultBranch(7, "a".repeat(39) + " bcd");
    expect(b).toBe(`task/7-${"a".repeat(39)}`);
    expect(defaultBranch(7, "x".repeat(60))).toBe(`task/7-${"x".repeat(40)}`);
  });

  it("falls back to the number alone", () => {
    expect(defaultBranch(5, "!!!")).toBe("task/5");
    expect(defaultBranch(5, "")).toBe("task/5");
  });

  it("is always a valid branch", () => {
    for (const t of ["Fix the Login page!", "a".repeat(39) + " bcd", "", "..lock", "x.lock"]) expect(validBranch(defaultBranch(9, t))).toBe(true);
  });
});

describe("validBranch", () => {
  it("accepts ordinary names", () => {
    for (const b of ["main", "task/12-x", "feat/a.b_c", "A1"]) expect(validBranch(b)).toBe(true);
  });

  it("rejects what git or the API refuses", () => {
    for (const b of ["", "-x", "/x", "a..b", "a//b", "a/", "a.", "a/.hidden", "a/b.lock", "a b", "a@{1}", "x".repeat(201)]) {
      expect(validBranch(b)).toBe(false);
    }
  });
});

describe("PR labels", () => {
  it("labels the chip with the number and state", () => {
    expect(prChipLabel({ number: 34, state: "merged" })).toBe("PR #34 · merged");
  });

  it("drops the stored prefix from a PR preview's title", () => {
    expect(prHeaderTitle(34, "PR #34: Add search")).toBe("PR #34 · Add search");
    expect(prHeaderTitle(34, "Add search")).toBe("PR #34 · Add search");
  });
});

describe("forkWaiting", () => {
  const pr = (p: Partial<PullRequest>): PullRequest => ({ number: 1, url: "", state: "open", fork: true, head_sha: "b".repeat(40), approved_sha: "", ...p });

  it("waits while a fork's head is not the approved one", () => {
    expect(forkWaiting(pr({}))).toBe(true);
    expect(forkWaiting(pr({ approved_sha: "a".repeat(40) }))).toBe(true);
  });

  it("does not wait once approved, for a same-repo PR or without a PR", () => {
    expect(forkWaiting(pr({ approved_sha: "b".repeat(40) }))).toBe(false);
    expect(forkWaiting(pr({ fork: false }))).toBe(false);
    expect(forkWaiting(null)).toBe(false);
  });
});

describe("isBaseBranch", () => {
  it("flags the PR's base, also spelled as a ref", () => {
    expect(isBaseBranch("main", "main")).toBe(true);
    expect(isBaseBranch(" refs/heads/main ", "main")).toBe(true);
    expect(isBaseBranch("task/1-x", "main")).toBe(false);
    expect(isBaseBranch("Main", "main")).toBe(false);
  });

  it("checks nothing before the draft gives the base", () => {
    expect(isBaseBranch("main", "")).toBe(false);
  });
});
