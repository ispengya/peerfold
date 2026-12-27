import { mkdirSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";

const desktop = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const root = resolve(desktop, "..");
function run(command, args, env = process.env) {
  const result = spawnSync(command, args, { cwd: root, env, stdio: "inherit" });
  if (result.error) throw result.error;
  if (result.status !== 0) throw new Error(`${command} failed (${result.status ?? result.signal})`);
}

try {
  if (process.platform === "darwin") {
    run("sh", [join(desktop, "scripts", "prepare-core.sh")]);
  } else if (process.platform === "win32") {
    const version = process.env.PEERFOLD_VERSION || "desktop-preview";
    const arch = process.env.PEERFOLD_GOARCH || (process.arch === "x64" ? "amd64" : process.arch);
    const rustTarget = process.env.TAURI_ENV_TARGET_TRIPLE;
    if (arch !== "amd64" || (rustTarget && rustTarget !== "x86_64-pc-windows-msvc")) {
      throw new Error("Windows desktop builds currently require the x64 MSVC target.");
    }
    if (!/^[a-zA-Z0-9._+-]+$/.test(version)) throw new Error("Invalid Peerfold version");
    const env = { ...process.env, GOOS: "windows", GOARCH: arch, CGO_ENABLED: "0" };
    const resources = join(desktop, "src-tauri", "resources");
    mkdirSync(resources, { recursive: true });
    run("go", ["build", "-trimpath", "-ldflags", `-s -w -H windowsgui -X main.version=${version}`,
      "-o", join(resources, "peerfold.exe"), "./cmd/peerfold"], env);
    run("go", ["build", "-trimpath", "-ldflags", "-s -w -H windowsgui",
      "-o", join(resources, "peerfold-manage.exe"), "./tools/manage"], env);
  } else {
    throw new Error("Desktop builds currently support macOS and Windows x64.");
  }
} catch (error) {
  console.error(error.message);
  process.exitCode = 1;
}
