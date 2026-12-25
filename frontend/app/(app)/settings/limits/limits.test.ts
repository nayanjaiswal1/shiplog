import { describe, expect, it } from "vite-plus/test";
import { limitsBody, limitsSchema, limitsValues } from "./limits";

describe("task limits form", () => {
  it("round-trips null as empty, numbers as text", () => {
    const api = { max_running: 3, max_memory_mib: null, max_queued: 0 };
    const form = limitsValues(api);
    expect(form).toEqual({ max_running: "3", max_memory_mib: "", max_queued: "0" });
    expect(limitsBody(form)).toEqual(api);
  });

  it("checks the table's ranges", () => {
    expect(limitsSchema.safeParse({ max_running: "1001", max_memory_mib: "", max_queued: "" }).success).toBe(false);
    expect(limitsSchema.safeParse({ max_running: "", max_memory_mib: "-1", max_queued: "" }).success).toBe(false);
    expect(limitsSchema.safeParse({ max_running: "1000", max_memory_mib: "16777216", max_queued: " 5 " }).success).toBe(true);
  });
});
