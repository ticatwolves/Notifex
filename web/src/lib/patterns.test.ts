import { readFileSync, readdirSync, statSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";

// Browsers compile an input's pattern="…" in Unicode-sets (v) mode; an
// invalid pattern is silently ignored, so nothing gets validated. Compile
// every pattern in the source the way the browser does.
function files(dir: string): string[] {
  return readdirSync(dir).flatMap((f) => {
    const p = join(dir, f);
    return statSync(p).isDirectory() ? files(p) : p.endsWith(".tsx") ? [p] : [];
  });
}

describe("form patterns", () => {
  const found = files(join(__dirname, "..")).flatMap((f) =>
    [...readFileSync(f, "utf8").matchAll(/pattern="([^"]+)"/g)].map((m) => ({ file: f, pattern: m[1]! })));
  it("finds the patterns", () => expect(found.length).toBeGreaterThan(5));
  it.each(found.map((f) => [f.pattern, f.file]))("%s compiles in v-mode", (pattern) => {
    expect(() => new RegExp(`^(?:${pattern})$`, "v")).not.toThrow();
  });
});
