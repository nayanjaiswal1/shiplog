// Notes API: Bun's built-in server and Bun.SQL, no packages to install.
// Env: DATABASE_URL (Postgres), PORT (default 8080).
import { SQL } from "bun";

const databaseUrl = process.env.DATABASE_URL;
if (!databaseUrl) {
  console.error("DATABASE_URL is required");
  process.exit(1);
}
const sql = new SQL(databaseUrl);

const MAX_TEXT = 500;
const LIST_LIMIT = 100;
const MAX_BODY = 16 * 1024;

const json = (body: unknown, status = 200) => Response.json(body, { status });

async function ready(): Promise<Response> {
  try {
    await sql`SELECT 1`;
    return json({ ok: true });
  } catch (err) {
    console.error("ready: database not reachable:", err);
    return json({ error: "database" }, 503);
  }
}

async function listNotes(): Promise<Response> {
  // Bun.SQL returns an array, empty when there are no rows.
  const rows = await sql`
    SELECT id::text AS id, text, created_at
    FROM notes
    ORDER BY created_at DESC, id DESC
    LIMIT ${LIST_LIMIT}`;
  return json([...rows]);
}

async function addNote(req: Request): Promise<Response> {
  if (Number(req.headers.get("content-length") ?? 0) > MAX_BODY) {
    return json({ error: "body" }, 413);
  }
  let body: unknown;
  try {
    body = await req.json();
  } catch {
    return json({ error: "text" }, 422);
  }
  const raw = (body as { text?: unknown } | null)?.text;
  const text = typeof raw === "string" ? raw.trim() : "";
  if (text.length < 1 || text.length > MAX_TEXT) {
    return json({ error: "text" }, 422);
  }
  const [note] = await sql`
    INSERT INTO notes (text) VALUES (${text})
    RETURNING id::text AS id, text, created_at`;
  return json(note, 201);
}

const server = Bun.serve({
  port: Number(process.env.PORT ?? 8080),
  hostname: "0.0.0.0",
  async fetch(req) {
    const { pathname } = new URL(req.url);
    try {
      if (pathname === "/ready" && req.method === "GET") return await ready();
      if (pathname === "/api/notes") {
        if (req.method === "GET") return await listNotes();
        if (req.method === "POST") return await addNote(req);
        return json({ error: "method" }, 405);
      }
      return json({ error: "not found" }, 404);
    } catch (err) {
      console.error(`${req.method} ${pathname}:`, err);
      return json({ error: "server" }, 500);
    }
  },
});

console.log(`api listening on :${server.port}`);
