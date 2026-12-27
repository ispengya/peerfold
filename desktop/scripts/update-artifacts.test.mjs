import assert from "node:assert/strict";
import test from "node:test";
import { signingFailure, updaterManifest } from "./update-artifacts.mjs";

test("signing diagnostics classify errors without exposing CLI secrets", () => {
  for (const [stderr, expected] of [
    ["failed to decode base64 secret key: sensitive-key-value", /base64 key content/],
    ["incorrect updater private key password: sensitive-key-value", /unlock the key/],
    ["unexpected argument '--app-version' found", /locked Tauri CLI/],
    ["sensitive-key-value", /exit 1/],
  ]) {
    const message = signingFailure({ status: 1, stderr });
    assert.match(message, expected);
    assert.ok(!message.includes("sensitive-key-value"));
  }
});

test("manifest binds version, platform and the matching signed package", () => {
  const result = updaterManifest("0.2.4", "windows-x86_64", "peerfold-desktop-0.2.4-windows-amd64-setup.exe", "signature-content", "release notes");
  assert.equal(result.version, "0.2.4");
  assert.equal(result.platforms["windows-x86_64"].signature, "signature-content");
  assert.equal(result.platforms["windows-x86_64"].url, "https://github.com/ispengya/peerfold/releases/download/v0.2.4/peerfold-desktop-0.2.4-windows-amd64-setup.exe");
  assert.throws(() => updaterManifest("0.2.4", "windows-x86_64", "setup.exe", "", ""), /signature/);
});
