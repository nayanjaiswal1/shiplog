import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vite-plus/test";

// Agent output, logs, PR titles and previews are untrusted (docs/tasks/security.md §5.2 item 13). This reads every
// file of the Tasks pages: no raw HTML, every new-tab link without an opener, every preview frame sandboxed so it
// cannot navigate the dashboard.
const root = join(process.cwd(), "app", "(app)", "tasks");
const files = (readdirSync(root, { recursive: true }) as string[])
  .filter((f) => /\.tsx?$/.test(f) && !f.endsWith(".test.ts"))
  .map((f) => ({ name: f, src: readFileSync(join(root, f), "utf8") }));

describe("tasks pages render untrusted text safely", () => {
  it("finds the pages", () => {
    expect(files.length).toBeGreaterThan(10);
  });

  it.each(files)("$name has no raw HTML", ({ src }) => {
    expect(src).not.toMatch(/dangerouslySetInnerHTML|\.innerHTML\s*=|insertAdjacentHTML/);
  });

  it.each(files)("$name opens new tabs without an opener", ({ src }) => {
    for (const tag of src.match(/<a\b[^>]*target="_blank"[^>]*>/g) ?? []) {
      expect(tag).toMatch(/rel="noopener noreferrer"/);
    }
    for (const call of src.match(/window\.open\([^)]*\);?\s*\n[^\n]*/g) ?? []) {
      expect(call).toMatch(/opener = null|noopener/);
    }
  });

  it.each(files)("$name sandboxes preview frames", ({ src }) => {
    for (const tag of src.match(/<iframe\b[^>]*>/g) ?? []) {
      expect(tag).toMatch(/sandbox=/);
    }
    for (const value of src.match(/"allow-[^"]*"/g) ?? []) {
      expect(value).not.toMatch(/allow-top-navigation/);
    }
  });
});
