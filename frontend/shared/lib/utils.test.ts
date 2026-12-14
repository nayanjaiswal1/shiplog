import { describe, expect, it } from "vite-plus/test";
import { safeNextPath } from "@/shared/lib/utils";

describe("safeNextPath", () => {
  it("keeps internal paths", () => {
    expect(safeNextPath("/projects/app?x=1#y")).toBe("/projects/app?x=1#y");
  });
  it.each(["https://evil.com", "//evil.com", "/\\evil.com", "projects", "", null, undefined])("rejects %s", (v) => {
    expect(safeNextPath(v)).toBeNull();
  });
});
