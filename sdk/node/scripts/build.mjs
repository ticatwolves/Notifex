// Builds ESM (dist/esm) and CommonJS (dist/cjs) from the same sources with
// tsc alone; no bundler. Each half gets a package.json naming its module type.
import { execFileSync } from "node:child_process";
import { copyFileSync, mkdirSync, rmSync, writeFileSync } from "node:fs";

rmSync("dist", { recursive: true, force: true });
const tsc = (args) => execFileSync("npx", ["tsc", ...args], { stdio: "inherit" });
tsc(["-p", "tsconfig.json"]);
tsc(["-p", "tsconfig.json", "--module", "CommonJS", "--moduleResolution", "Node10", "--verbatimModuleSyntax", "false", "--outDir", "dist/cjs"]);
for (const [dir, type] of [["dist/esm", "module"], ["dist/cjs", "commonjs"]]) {
  mkdirSync(dir, { recursive: true });
  writeFileSync(`${dir}/package.json`, JSON.stringify({ type }) + "\n");
  // Emitted declarations import the generated wire types.
  mkdirSync(`${dir}/generated`, { recursive: true });
  copyFileSync("src/generated/schema.d.ts", `${dir}/generated/schema.d.ts`);
}
