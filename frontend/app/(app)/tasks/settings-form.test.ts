import { describe, expect, it } from "vite-plus/test";
import { EMPTY_SETTINGS, mapFieldErrors, settingsBody, settingsInputSchema, settingsSchema, type SettingsValues } from "./settings-form";

const form = (v: Partial<SettingsValues>): SettingsValues => ({ ...EMPTY_SETTINGS, ...v });
const instance = { default_memory_mib: 4096, max_memory_mib: 8192, default_disk_mib: 10240, max_disk_mib: 20480, max_queued: 20 };

describe("settingsBody", () => {
  it("sends nothing for the defaults", () => {
    expect(settingsBody(EMPTY_SETTINGS)).toBeUndefined();
  });

  it("sends only what changed, with numbers and env as an object", () => {
    const body = settingsBody(
      form({
        data: { postgres: "container", redis: "auto", minio: "shared" },
        memory_mib: " 2048 ",
        disk_mib: "",
        env: [
          { name: " FLAG ", value: "on" },
          { name: "", value: "" },
          { name: "EMPTY", value: "" },
        ],
      }),
    );
    expect(body).toEqual({ data: { postgres: "container", minio: "shared" }, memory_mib: 2048, env: { FLAG: "on", EMPTY: "" } });
    expect(settingsInputSchema.safeParse(body).success).toBe(true);
  });

  it("drops data choices for a UI-only task", () => {
    expect(settingsBody(form({ type: "ui", data: { postgres: "container", redis: "container", minio: "shared" } }))).toEqual({ type: "ui" });
  });
});

describe("settingsSchema", () => {
  const check = settingsSchema(instance);
  const issues = (v: SettingsValues) => {
    const r = check.safeParse(v);
    return r.success ? [] : r.error.issues.map((i) => `${i.path.join(".")}: ${i.message}`);
  };

  it("accepts the defaults and blank env rows", () => {
    expect(issues(form({ env: [{ name: "", value: "" }] }))).toEqual([]);
  });

  it("checks memory and disk against the minimum and the instance ceiling", () => {
    expect(issues(form({ memory_mib: "100" }))).toEqual(["memory_mib: Use at least 256 MiB."]);
    expect(issues(form({ memory_mib: "9000" }))).toEqual(["memory_mib: This instance allows at most 8192 MiB."]);
    expect(issues(form({ disk_mib: "1.5" }))[0]).toMatch(/^disk_mib: Use a whole number/);
    // Without an instance only the minimum applies; the API cuts to its ceiling.
    expect(settingsSchema().safeParse(form({ memory_mib: "999999" })).success).toBe(true);
  });

  it("puts env errors on the row and field", () => {
    expect(
      issues(
        form({
          env: [
            { name: "1BAD", value: "" },
            { name: "SHIPLOG_TOKEN", value: "" },
            { name: "A", value: "x" },
            { name: "A", value: "y" },
            { name: "B", value: "a\0b" },
            { name: "C", value: "é".repeat(2049) },
          ],
        }),
      ).map((i) => i.split(":")[0]),
    ).toEqual(["env.0.name", "env.1.name", "env.3.name", "env.4.value", "env.5.value"]);
  });

  it("refuses more than 50 env rows", () => {
    const env = Array.from({ length: 51 }, (_, i) => ({ name: `V${i}`, value: "" }));
    expect(issues(form({ env }))).toEqual(["env: Use at most 50 values."]);
  });

  it("refuses env values that fit alone but not together", () => {
    const env = Array.from({ length: 20 }, (_, i) => ({ name: `V${i}`, value: "a".repeat(4000) }));
    expect(issues(form({ env }))).toEqual(["env: Keep all values together under 32 KiB."]);
    expect(settingsInputSchema.safeParse(settingsBody(form({ env }))).success).toBe(false);
    expect(issues(form({ env: env.slice(0, 7) }))).toEqual([]);
  });
});

describe("mapFieldErrors", () => {
  it("maps API paths to inputs in form order and keeps unknown ones", () => {
    expect(
      mapFieldErrors({
        "settings.memory_mib": "must be at least 256",
        ref: "Branch not found.",
        "settings.data.postgres": "cannot use the shared server: this runner has no shared Postgres",
        something: "is wrong",
      }),
    ).toEqual({
      inputs: [
        ["ref", "Branch not found."],
        ["settings.data.postgres", "Cannot use the shared server: this runner has no shared Postgres."],
        ["settings.memory_mib", "Must be at least 256."],
      ],
      other: ["Is wrong."],
    });
  });

  it("handles no fields", () => {
    expect(mapFieldErrors(undefined)).toEqual({ inputs: [], other: [] });
  });
});
