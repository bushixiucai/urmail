import { execFileSync } from "node:child_process";
import path from "node:path";

const webRoot = path.resolve(import.meta.dirname, "..");
const viteBin = path.resolve(webRoot, "node_modules/.bin/vite");

console.log("\n[build-apps] Building unified SPA -> dist ...");
execFileSync(viteBin, ["build"], {
  cwd: webRoot,
  stdio: "inherit",
});
