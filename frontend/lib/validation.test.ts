import { describe, expect, it } from "vite-plus/test";
import { REPO_PATTERN, SLUG_PATTERN } from "@/lib/validation";

// Must accept and reject exactly what backend/internal/manifest does.
describe("validation mirrors the backend", () => {
  it.each(["octocat/hello-world", "a/b", "nayanjaiswal1/lms", "Org-1/repo.name_x"])("repo ok: %s", (r) => {
    expect(REPO_PATTERN.test(r)).toBe(true);
  });
  it.each(["octocat", "-bad/repo", "a/b/c", "owner/", "/repo", "o w/r"])("repo bad: %s", (r) => {
    expect(REPO_PATTERN.test(r)).toBe(false);
  });
  it.each(["app", "my-app", "a1"])("slug ok: %s", (s) => expect(SLUG_PATTERN.test(s)).toBe(true));
  it.each(["-app", "My", "a_b", ""])("slug bad: %s", (s) => expect(SLUG_PATTERN.test(s)).toBe(false));
});
