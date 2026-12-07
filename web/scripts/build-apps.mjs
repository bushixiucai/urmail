import { execFileSync } from "node:child_process";
import path from "node:path";

const webRoot = path.resolve(import.meta.dirname, "..");
const viteBin = path.resolve(webRoot, "node_modules/.bin/vite");
const apps = ["console", "webmail", "workspace"];

for (const app of apps) {
  console.log(`\n[build-apps] Building ${app} -> dist/${app} ...`);
  execFileSync(viteBin, ["build"], {
    cwd: webRoot,
    stdio: "inherit",
    env: {
      ...process.env,
      URMAIL_APP: app,
    },
  });
}
