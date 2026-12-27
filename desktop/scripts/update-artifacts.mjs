import { copyFileSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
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

// Report known error categories only: CLI diagnostics may contain secret input.
export function signingFailure(result) {
  const diagnostic = `${result.stderr ?? ""} ${result.stdout ?? ""}`;
  if (result.error) return `Could not start updater signer (${result.error.code ?? "unknown OS error"}).`;
  if (/unexpected argument.*--app-version/s.test(diagnostic)) return "Updater signer does not support --app-version; check the locked Tauri CLI version.";
  if (/decode base64|Invalid (?:symbol|padding|byte)|Encoded text cannot/i.test(diagnostic)) return "Updater private key is not valid Tauri base64 key content.";
  if (/incorrect.*password|Wrong password|decrypt/i.test(diagnostic)) return "Updater private key password could not be used to unlock the key.";
  if (/private.key.*required|Unable to find the private key/i.test(diagnostic)) return "Updater private key is missing from the signer environment.";
  if (/failed to load.*key|secret key/i.test(diagnostic)) return "Updater private key has an invalid key format.";
  if (/Access is denied|Permission denied/i.test(diagnostic)) return "Updater signer could not access the package or signature file.";
  return `Updater signing failed (exit ${result.status ?? result.signal ?? "unknown"}).`;
}

export function signArtifact(desktop, artifact, version) {
  const result = spawnSync(process.execPath, [
    join(desktop, "node_modules", "@tauri-apps", "cli", "tauri.js"),
    "signer", "sign", "--app-version", version, artifact,
  ], { env: process.env, encoding: "utf8", stdio: ["ignore", "pipe", "pipe"], windowsHide: true });
  if (result.error || result.status !== 0) throw new Error(signingFailure(result));
}

export function checkSigning(desktop, version) {
  if (!signingEnabled()) return;
  const directory = mkdtempSync(join(tmpdir(), "peerfold-signing-"));
  try {
    const probe = join(directory, "probe.txt");
    writeFileSync(probe, "Peerfold updater signing check");
    signArtifact(desktop, probe, version);
    console.log("Updater signing check passed.");
  } finally {
    rmSync(directory, { recursive: true, force: true });
  }
}

export function emitUpdaterArtifact(desktop, output, source, filename, version, platform) {
  const artifact = join(output, filename);
  if (source !== artifact) copyFileSync(source, artifact);
  signArtifact(desktop, artifact, version);
  const signature = readFileSync(artifact + ".sig", "utf8");
  const notes = readFileSync(join(desktop, "..", "packaging", "release-notes.md"), "utf8");
  writeFileSync(join(output, `update-${platform}.json`), JSON.stringify(updaterManifest(version, platform, basename(artifact), signature, notes), null, 2) + "\n");
}
