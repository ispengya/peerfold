import assert from "node:assert/strict";
import test from "node:test";
import { updaterManifest } from "./update-artifacts.mjs";

test("manifest binds version, platform and the matching signed package", () => {
  const result = updaterManifest("0.2.4", "windows-x86_64", "peerfold-desktop-0.2.4-windows-amd64-setup.exe", "signature-content", "release notes");
  assert.equal(result.version, "0.2.4");
  assert.equal(result.platforms["windows-x86_64"].signature, "signature-content");
  assert.equal(result.platforms["windows-x86_64"].url, "https://github.com/ispengya/peerfold/releases/download/v0.2.4/peerfold-desktop-0.2.4-windows-amd64-setup.exe");
  assert.throws(() => updaterManifest("0.2.4", "windows-x86_64", "setup.exe", "", ""), /signature/);
});
