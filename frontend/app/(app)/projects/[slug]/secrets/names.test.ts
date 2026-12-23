import { describe, expect, it } from "vite-plus/test";
import { MAX_SECRET_VALUE, SECRET_NAME, missingSecretNames, secretValueError } from "./names";

describe("secret names mirror the backend", () => {
  it.each(["A", "KIT_READ_TOKEN", "DB2", `A${"B".repeat(99)}`])("ok: %s", (n) => expect(SECRET_NAME.test(n)).toBe(true));
  it.each(["", "a", "_A", "1A", "A-B", "A B", `A${"B".repeat(100)}`])("bad: %s", (n) => expect(SECRET_NAME.test(n)).toBe(false));
});

describe("secretValueError", () => {
  it("takes a value up to the byte limit", () => expect(secretValueError("x".repeat(MAX_SECRET_VALUE))).toBe(""));
  it("counts bytes, not characters", () => expect(secretValueError("é".repeat(MAX_SECRET_VALUE / 2 + 1))).not.toBe(""));
  it("refuses empty and NUL", () => {
    expect(secretValueError("")).not.toBe("");
    expect(secretValueError("a\0b")).not.toBe("");
  });
});

describe("missingSecretNames", () => {
  it("reads the runner's detail", () => {
    expect(missingSecretNames("missing project secrets: KIT_READ_TOKEN, STRIPE_KEY. Add them on the project's Secrets page.")).toEqual([
      "KIT_READ_TOKEN",
      "STRIPE_KEY",
    ]);
  });
  it("ignores other details", () => {
    expect(missingSecretNames("prepare failed: exit 1")).toEqual([]);
    expect(missingSecretNames("")).toEqual([]);
  });
});
