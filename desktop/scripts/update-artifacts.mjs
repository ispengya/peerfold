import { copyFileSync, readFileSync, writeFileSync } from "node:fs";
import { basename, join } from "node:path";
import { spawnSync } from "node:child_process";

export function updaterManifest(version, platform, filename, signature, notes) {
  if (!signature.trim()) throw new Error("Missing updater signature");
  return {
    version, notes,
    platforms: { [platform]: {
      url: `https://github.com/ispengya/peerfold/releases/download/v${version}/${filename}`,
      signature: signature.trim(),
    } },
  };
}

export function signingEnabled() {
  if (process.env.PEERFOLD_REQUIRE_UPDATE_SIGNING === "true" && !process.env.TAURI_SIGNING_PRIVATE_KEY) {
    throw new Error("Set the repository secret TAURI_SIGNING_PRIVATE_KEY before publishing in-app updates.");
  }
  return Boolean(process.env.TAURI_SIGNING_PRIVATE_KEY);
}

export function emitUpdaterArtifact(desktop, output, source, filename, version, platform) {
  const artifact = join(output, filename);
  if (source !== artifact) copyFileSync(source, artifact);
  const result = spawnSync(process.execPath, [
    join(desktop, "node_modules", "@tauri-apps", "cli", "tauri.js"),
    "signer", "sign", "--app-version", version, artifact,
  ], { env: process.env, stdio: "ignore", windowsHide: true });
  if (result.error || result.status !== 0) throw new Error("Updater signing failed. Check the private key and password.");
  const signature = readFileSync(artifact + ".sig", "utf8");
  const notes = readFileSync(join(desktop, "..", "packaging", "release-notes.md"), "utf8");
  writeFileSync(join(output, `update-${platform}.json`), JSON.stringify(updaterManifest(version, platform, basename(artifact), signature, notes), null, 2) + "\n");
}
