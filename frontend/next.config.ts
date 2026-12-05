import { fileURLToPath } from "node:url";
import type { NextConfig } from "next";

const backendUrl = process.env.BACKEND_URL;

const nextConfig: NextConfig = {
  turbopack: { root: fileURLToPath(new URL(".", import.meta.url)) },
  output: "standalone",
  reactStrictMode: true,
  // kit ships TypeScript source.
  transpilePackages: ["@nayanjaiswal1/kit"],
  agentRules: false,
  devIndicators: false,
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
