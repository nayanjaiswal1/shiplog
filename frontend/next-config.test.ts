import { describe, expect, it } from "vite-plus/test";
import { devOrigins } from "./next.config";

describe("devOrigins", () => {
  it("cuts a preview URL to its full host name", () => {
    expect(devOrigins("https://1-sl-x.p.example.com")).toEqual(["1-sl-x.p.example.com"]);
    expect(devOrigins("http://1-sl-x.preview.localhost:8080")).toEqual(["1-sl-x.preview.localhost"]);
  });
  it("keeps bare host names and drops empty entries", () => {
    expect(devOrigins("a.example.com, ,http://b.test:3000")).toEqual(["a.example.com", "b.test"]);
    expect(devOrigins("")).toBeUndefined();
    expect(devOrigins(undefined)).toBeUndefined();
  });
});
