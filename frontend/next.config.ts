import { fileURLToPath } from "node:url";
import type { NextConfig } from "next";

const backendUrl = process.env.BACKEND_URL;

// ponytail: inline scripts are allowed because Next's hydration scripts need
// them; a per-request nonce needs kit's authProxy to forward request headers
// on its public paths too. Everything else is same-origin only.
const csp = [
  "default-src 'self'",
  "script-src 'self' 'unsafe-inline'",
  "style-src 'self' 'unsafe-inline'",
  // data: carries the agent's live view frames; avatars come from GitHub.
  "img-src 'self' data: blob: https://avatars.githubusercontent.com",
  "font-src 'self'",
  "connect-src 'self'",
  "object-src 'none'",
  "base-uri 'self'",
  "frame-ancestors 'none'",
].join("; ");

// devOrigins reads NEXT_ALLOWED_DEV_ORIGINS: comma-separated host names or
// URLs; a URL becomes its host name, since Next matches the Origin host name.
export function devOrigins(v: string | undefined): string[] | undefined {
  const out = v
    ?.split(",")
    .map((e) => e.trim())
    .filter(Boolean)
    .map((e) => (e.includes("://") ? new URL(e).hostname : e));
  return out?.length ? out : undefined;
}

const nextConfig: NextConfig = {
  turbopack: { root: fileURLToPath(new URL(".", import.meta.url)) },
  output: "standalone",
  reactStrictMode: true,
  // kit ships TypeScript source.
  transpilePackages: ["@nayanjaiswal1/kit"],
  agentRules: false,
  devIndicators: false,
  // next dev blocks its dev resources (the HMR socket) from other hosts; a
  // preview served on its own host lists it here (comma-separated). Next
  // compares host names, so a full URL (a preview's ${preview.url}) is cut to
  // its host name.
  allowedDevOrigins: devOrigins(process.env.NEXT_ALLOWED_DEV_ORIGINS),
  typescript: { ignoreBuildErrors: false },
  images: { remotePatterns: [{ protocol: "https", hostname: "avatars.githubusercontent.com" }] },
  async headers() {
    return [
      {
        source: "/(.*)",
        headers: [
          { key: "X-Frame-Options", value: "DENY" },
          { key: "X-Content-Type-Options", value: "nosniff" },
          { key: "Referrer-Policy", value: "strict-origin-when-cross-origin" },
          { key: "Permissions-Policy", value: "camera=(), microphone=(), geolocation=()" },
          // Dev needs eval and the HMR socket, so the policy is production-only.
          // Browsers ignore HSTS over plain http, so a local build is unaffected.
          ...(process.env.NODE_ENV === "production"
            ? [
                { key: "Content-Security-Policy", value: csp },
                { key: "Strict-Transport-Security", value: "max-age=63072000; includeSubDomains" },
              ]
            : []),
        ],
      },
    ];
  },
  // One origin for the browser: the API (and its cookies), MCP and its OAuth
  // server live under this app. /oauth/authorize is the consent page here.
  async rewrites() {
    if (!backendUrl) return [];
    return [
      { source: "/api/:path*", destination: `${backendUrl}/api/:path*` },
      { source: "/mcp", destination: `${backendUrl}/mcp` },
      { source: "/.well-known/:path*", destination: `${backendUrl}/.well-known/:path*` },
      { source: "/oauth/:endpoint(token|register|revoke)", destination: `${backendUrl}/oauth/:endpoint` },
    ];
  },
};

export default nextConfig;
