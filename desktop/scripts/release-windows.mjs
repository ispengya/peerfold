import { copyFileSync, mkdirSync, readFileSync, readdirSync, statSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { spawnSync } from "node:child_process";
import { fileURLToPath, pathToFileURL } from "node:url";
import { parseArgs } from "node:util";
import { releaseVersion } from "./release-version.mjs";
import { signingEnabled, checkSigning, emitUpdaterArtifact } from "./update-artifacts.mjs";

const desktop = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const root = resolve(desktop, "..");
const target = "x86_64-pc-windows-msvc";

export function releaseSettings(rawVersion, platform = process.platform, arch = process.arch) {
  if (platform !== "win32" || arch !== "x64") {
    throw new Error("Windows desktop releases require native Windows x64.");
  }
  const version = releaseVersion(rawVersion);
  // NSIS uses four 16-bit numbers for its executable's version metadata.
  if (version.split(/[.+-]/).slice(0, 3).some(part => Number(part) > 65535)) {
    throw new Error("Windows version components must be at most 65535.");
  }
  return {
    version, target,
    filename: `peerfold-desktop-${version}-windows-amd64-setup.exe`,
    config: { version },
  };
}

export function releaseEnvironment(environment, settings) {
  return {
    ...environment,
    PEERFOLD_VERSION: settings.version, PEERFOLD_GOARCH: "amd64",
    CARGO_TARGET_DIR: join(desktop, "src-tauri", "target"), CI: "true",
  };
}

export function verifyX64PE(bytes, label) {
  if (bytes.length < 64 || bytes.toString("ascii", 0, 2) !== "MZ") {
    throw new Error(`Invalid Windows executable: ${label}`);
  }
  const offset = bytes.readUInt32LE(0x3c);
  if (offset > bytes.length - 6 || bytes.toString("ascii", offset, offset + 4) !== "PE\0\0" ||
      bytes.readUInt16LE(offset + 4) !== 0x8664) {
    throw new Error(`Expected x64 Windows executable: ${label}`);
  }
}

function run(command, args, env, capture = false) {
  const result = spawnSync(command, args, {
    cwd: desktop, env, encoding: "utf8", windowsHide: true,
    stdio: capture ? ["ignore", "pipe", "pipe"] : "inherit",
  });
  if (result.error) throw result.error;
  if (result.status !== 0) throw new Error(`${command} failed (${result.status ?? result.signal})${capture ? `: ${result.stderr}` : ""}`);
  return result.stdout?.trim();
}

export function main() {
  const { values } = parseArgs({ options: { version: { type: "string" } }, allowPositionals: false });
  const base = JSON.parse(readFileSync(join(desktop, "src-tauri", "tauri.conf.json"), "utf8"));
  const settings = releaseSettings(values.version ?? process.env.PEERFOLD_VERSION ?? base.version);
  const env = releaseEnvironment(process.env, settings);
  const signed = signingEnabled();
  checkSigning(desktop, settings.version);
  run(process.execPath, [
    join(desktop, "node_modules", "@tauri-apps", "cli", "tauri.js"),
    "build", "--ci", "--target", settings.target, "--bundles", "nsis",
    "--config", JSON.stringify(settings.config), "--", "--locked",
  ], env);
  const release = join(env.CARGO_TARGET_DIR, settings.target, "release");
  const resources = join(desktop, "src-tauri", "resources");
  const core = join(resources, "peerfold.exe");
  const manager = join(resources, "peerfold-manage.exe");
  for (const binary of [join(release, "peerfold-desktop.exe"), core, manager]) {
    verifyX64PE(readFileSync(binary), binary);
  }
  if (run(core, ["--version"], env, true) !== `peerfold ${settings.version}`) {
    throw new Error("Go core version does not match the desktop release.");
  }
  run(manager, ["--help"], env, true);
  const nsis = join(release, "bundle", "nsis");
  const name = `Peerfold_${settings.version}_x64-setup.exe`;
  if (!readdirSync(nsis).includes(name) || statSync(join(nsis, name)).size === 0) {
    throw new Error(`Missing Windows installer: ${name}`);
  }
  const output = join(root, ".artifacts", "release");
  mkdirSync(output, { recursive: true });
  const artifact = join(output, settings.filename);
  copyFileSync(join(nsis, name), artifact);
  if (signed) emitUpdaterArtifact(desktop, output, artifact, settings.filename, settings.version, "windows-x86_64");
  console.log(`\nInstaller: ${artifact}\nWindows x64; unsigned.`);
}

if (process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href) {
  try { main(); } catch (error) { console.error(error.message); process.exitCode = 1; }
}
