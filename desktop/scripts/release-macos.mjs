import { copyFileSync, mkdirSync, readFileSync, statSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { spawnSync } from "node:child_process";
import { fileURLToPath, pathToFileURL } from "node:url";
import { parseArgs } from "node:util";

const desktop = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const root = resolve(desktop, "..");
const target = "aarch64-apple-darwin";
const numeric = "(?:0|[1-9][0-9]*)";
const identifier = "(?:0|[1-9][0-9]*|[0-9]*[a-zA-Z-][0-9a-zA-Z-]*)";
const semver = new RegExp(`^${numeric}\\.${numeric}\\.${numeric}(?:-${identifier}(?:\\.${identifier})*)?(?:\\+[0-9a-zA-Z-]+(?:\\.[0-9a-zA-Z-]+)*)?$`);

export function previewSettings(rawVersion, platform = process.platform, arch = process.arch) {
  if (platform !== "darwin" || arch !== "arm64") {
    throw new Error("Mac desktop releases require a native Apple Silicon (ARM64) Mac.");
  }
  const version = rawVersion.replace(/^v/, "");
  if (!semver.test(version)) {
    throw new Error("Use a semantic version such as v0.2.0 or v0.2.0-rc.1.");
  }
  return {
    version,
    target,
    filename: `peerfold-desktop-${version}-darwin-arm64-preview.dmg`,
    config: { version, bundle: { macOS: { signingIdentity: "-", hardenedRuntime: true } } },
  };
}

export function previewEnvironment(environment, settings) {
  // Preview builds always use an ad-hoc identity and never submit to Apple.
  const env = Object.fromEntries(Object.entries(environment).filter(([key]) => !key.startsWith("APPLE_")));
  return {
    ...env,
    APPLE_SIGNING_IDENTITY: "-",
    PEERFOLD_VERSION: settings.version,
    PEERFOLD_GOARCH: "arm64",
    MACOSX_DEPLOYMENT_TARGET: "13.0",
    CARGO_TARGET_DIR: join(desktop, "src-tauri", "target"),
    CI: "true",
  };
}

function run(command, args, env, capture = false) {
  const result = spawnSync(command, args, {
    cwd: desktop,
    env,
    encoding: "utf8",
    stdio: capture ? ["ignore", "pipe", "pipe"] : "inherit",
  });
  if (result.error) throw result.error;
  if (result.status !== 0) {
    throw new Error(`${command} failed (${result.status ?? result.signal})${capture ? `: ${result.stderr}` : ""}`);
  }
  return result.stdout?.trim();
}

function main() {
  const { values } = parseArgs({ options: { version: { type: "string" } }, allowPositionals: false });
  const base = JSON.parse(readFileSync(join(desktop, "src-tauri", "tauri.conf.json"), "utf8"));
  const settings = previewSettings(values.version ?? process.env.PEERFOLD_VERSION ?? base.version);
  const env = previewEnvironment(process.env, settings);
  run(process.execPath, [
    join(desktop, "node_modules", "@tauri-apps", "cli", "tauri.js"),
    "build", "--ci", "--target", settings.target, "--bundles", "app,dmg",
    "--config", JSON.stringify(settings.config), "--", "--locked",
  ], env);

  const bundle = join(env.CARGO_TARGET_DIR, settings.target, "release", "bundle");
  const app = join(bundle, "macos", "Peerfold.app");
  const contents = join(app, "Contents");
  const core = join(contents, "Resources", "resources", "peerfold");
  const manager = join(contents, "Resources", "resources", "peerfold-manage");
  for (const binary of [join(contents, "MacOS", "peerfold-desktop"), core, manager]) {
    if (run("/usr/bin/lipo", ["-archs", binary], env, true) !== "arm64") {
      throw new Error(`Unexpected executable architecture: ${binary}`);
    }
    run("/usr/bin/codesign", ["--verify", "--strict", binary], env);
  }
  run("/usr/bin/codesign", ["--verify", "--deep", "--strict", app], env);
  const appVersion = run("/usr/libexec/PlistBuddy", ["-c", "Print CFBundleShortVersionString", join(contents, "Info.plist")], env, true);
  if (appVersion !== settings.version || run(core, ["--version"], env, true) !== `peerfold ${settings.version}`) {
    throw new Error("The app and Go core versions do not match the release version.");
  }
  run(manager, ["--help"], env, true);
  const dmg = join(bundle, "dmg", `Peerfold_${settings.version}_aarch64.dmg`);
  if (statSync(dmg).size === 0) throw new Error("The DMG is empty.");
  run("/usr/bin/hdiutil", ["verify", dmg], env);
  const output = join(root, ".artifacts", "release");
  mkdirSync(output, { recursive: true });
  const artifact = join(output, settings.filename);
  copyFileSync(dmg, artifact);
  console.log(`\nPreview DMG: ${artifact}\nApple Silicon only; ad-hoc signed, not notarized.`);
}

if (process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href) {
  try {
    main();
  } catch (error) {
    console.error(error.message);
    process.exitCode = 1;
  }
}
