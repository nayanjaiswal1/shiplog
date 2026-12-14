import { describe, expect, it } from "vite-plus/test";
import { jwtExpired } from "@/shared/auth/refresh";

function jwt(payload: object): string {
  const b64 = (o: object) => Buffer.from(JSON.stringify(o)).toString("base64url");
  return `${b64({ alg: "HS256" })}.${b64(payload)}.sig`;
}

describe("jwtExpired", () => {
  it("accepts a token with time left", () => {
    expect(jwtExpired(jwt({ exp: Date.now() / 1000 + 600 }))).toBe(false);
  });
  it("treats tokens within 15s of expiry as expired", () => {
    expect(jwtExpired(jwt({ exp: Date.now() / 1000 + 10 }))).toBe(true);
  });
  it.each([undefined, "", "a.b", "a.!!!.c", jwt({})])("rejects %s", (t) => {
    expect(jwtExpired(t)).toBe(true);
  });
});
