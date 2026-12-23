// The Preview page's "Fast start" (openspec/changes/m6/contracts.md §9): waiting workspaces per runner and commit.
import type { PreviewCache } from "@/lib/types";

type Pool = PreviewCache["pool"];

/** "1 ready at a1b2c3d", "2 starting at a1b2c3d" lines, grouped per runner in the order the API lists them. */
export function poolLines(pool: Pool): { runner: Pool[number]["runner"]; lines: string[] }[] {
  const runners = new Map<string, { runner: Pool[number]["runner"]; counts: Map<string, { ready: number; starting: number }> }>();
  for (const w of pool) {
    const r = runners.get(w.runner.id) ?? { runner: w.runner, counts: new Map() };
    runners.set(w.runner.id, r);
    const c = r.counts.get(w.commit) ?? { ready: 0, starting: 0 };
    r.counts.set(w.commit, c);
    if (w.ready) c.ready++;
    else c.starting++;
  }
  return [...runners.values()].map(({ runner, counts }) => ({
    runner,
    lines: [...counts].flatMap(([commit, c]) => {
      const at = commit.slice(0, 7);
      return [...(c.ready ? [`${c.ready} ready at ${at}`] : []), ...(c.starting ? [`${c.starting} starting at ${at}`] : [])];
    }),
  }));
}
