// Notes web: serves index.html and forwards /api/* to the API.
// Env: API_URL (such as http://api:8080), PORT (default 3000).
const apiUrl = process.env.API_URL?.replace(/\/+$/, "");
if (!apiUrl) {
  console.error("API_URL is required");
  process.exit(1);
}

const page = Bun.file(new URL("./index.html", import.meta.url));

async function forward(req: Request, url: URL): Promise<Response> {
  const headers = new Headers(req.headers);
  headers.delete("host");
  try {
    const res = await fetch(apiUrl + url.pathname + url.search, {
      method: req.method,
      headers,
      body: req.method === "GET" || req.method === "HEAD" ? undefined : await req.arrayBuffer(),
      redirect: "manual",
    });
    // fetch already decoded the body, so its encoding and length no longer apply.
    const out = new Headers(res.headers);
    out.delete("content-encoding");
    out.delete("content-length");
    return new Response(res.body, { status: res.status, headers: out });
  } catch (err) {
    console.error(`forward ${req.method} ${url.pathname}:`, err);
    return Response.json({ error: "api unreachable" }, { status: 502 });
  }
}

const server = Bun.serve({
  port: Number(process.env.PORT ?? 3000),
  hostname: "0.0.0.0",
  fetch(req) {
    const url = new URL(req.url);
    if (url.pathname === "/api" || url.pathname.startsWith("/api/")) return forward(req, url);
    if (url.pathname === "/" && (req.method === "GET" || req.method === "HEAD")) {
      return new Response(page, { headers: { "content-type": "text/html; charset=utf-8" } });
    }
    return new Response("Not found", { status: 404 });
  },
});

console.log(`web listening on :${server.port}, API at ${apiUrl}`);
