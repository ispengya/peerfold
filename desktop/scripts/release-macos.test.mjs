import assert from "node:assert/strict";
import test from "node:test";
import { previewEnvironment, previewSettings } from "./release-macos.mjs";

test("tag versions produce explicitly labeled Apple Silicon previews", () => {
  const settings = previewSettings("v0.2.0-rc.1", "darwin", "arm64");
  assert.equal(settings.version, "0.2.0-rc.1");
  assert.equal(settings.filename, "peerfold-desktop-0.2.0-rc.1-darwin-arm64-preview.dmg");
  assert.equal(settings.config.version, settings.version);
});

test("releases cannot accidentally ship Intel or non-Mac executables", () => {
  for (const [platform, arch] of [["darwin", "x64"], ["linux", "arm64"], ["win32", "arm64"]]) {
    assert.throws(() => previewSettings("0.2.0", platform, arch), /native Apple Silicon/);
  }
});

test("invalid tags fail before compilation or output creation", () => {
  for (const version of ["dev", "1.2", "01.2.3", "1.2.3-01", "1.2.3/../../other", "1.2.3\n", "1.2.3;open"]) {
    assert.throws(() => previewSettings(version, "darwin", "arm64"), /semantic version/);
  }
});

test("Go target and version match Rust even with inherited build variables", () => {
  const settings = previewSettings("v0.2.0", "darwin", "arm64");
  const original = {
    PATH: "/example/bin", PEERFOLD_GOARCH: "amd64", PEERFOLD_VERSION: "old",
    APPLE_SIGNING_IDENTITY: "Developer ID", APPLE_API_KEY: "placeholder",
    APPLE_ID: "placeholder", APPLE_PASSWORD: "placeholder", APPLE_CERTIFICATE: "placeholder",
  };
  const env = previewEnvironment(original, settings);
  assert.equal(env.PEERFOLD_GOARCH, "arm64");
  assert.equal(env.PEERFOLD_VERSION, settings.config.version);
  assert.equal(env.APPLE_SIGNING_IDENTITY, "-");
  assert.equal(env.PATH, original.PATH);
  for (const name of ["APPLE_API_KEY", "APPLE_ID", "APPLE_PASSWORD", "APPLE_CERTIFICATE"]) {
    assert.equal(env[name], undefined);
  }
  assert.equal(original.APPLE_SIGNING_IDENTITY, "Developer ID");
});
