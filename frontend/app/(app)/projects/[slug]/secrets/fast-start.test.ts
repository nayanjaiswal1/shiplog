import { describe, expect, it } from "vite-plus/test";
import { poolLines } from "./fast-start";

const a = { id: "r1", name: "home" };
const b = { id: "r2", name: "office" };
const c1 = "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678";
const c2 = "ffffffffffffffffffffffffffffffffffffffff";

describe("poolLines", () => {
  it("counts ready and starting workspaces per runner and commit", () => {
    expect(
      poolLines([
        { runner: a, commit: c1, ready: true },
        { runner: b, commit: c2, ready: false },
        { runner: a, commit: c1, ready: false },
        { runner: a, commit: c1, ready: true },
      ]),
    ).toEqual([
      { runner: a, lines: ["2 ready at a1b2c3d", "1 starting at a1b2c3d"] },
      { runner: b, lines: ["1 starting at fffffff"] },
    ]);
  });

  it("is empty without workspaces", () => {
    expect(poolLines([])).toEqual([]);
  });
});
