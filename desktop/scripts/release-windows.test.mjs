import assert from "node:assert/strict";
import test from "node:test";
import { previewEnvironment, previewSettings, verifyX64PE } from "./release-windows.mjs";

test("Windows tag builds align core and installer versions", () => {
  const settings = previewSettings("v0.2.0-rc.1", "win32", "x64");
  assert.equal(settings.version, "0.2.0-rc.1");
  assert.equal(settings.filename, "peerfold-desktop-0.2.0-rc.1-windows-amd64-preview-setup.exe");
  const env = previewEnvironment({ PATH: "example", PEERFOLD_GOARCH: "arm64", PEERFOLD_VERSION: "old" }, settings);
  assert.equal(env.PEERFOLD_VERSION, settings.config.version);
  assert.equal(env.PEERFOLD_GOARCH, "amd64");
  assert.equal(env.PATH, "example");
});

test("unsupported hosts and malformed installer versions fail before building", () => {
  for (const [platform, arch] of [["darwin", "arm64"], ["linux", "x64"], ["win32", "arm64"]]) {
    assert.throws(() => previewSettings("1.2.3", platform, arch), /native Windows x64/);
  }
  for (const version of ["dev", "01.2.3", "1.2.3-01", "1x2x3", "1.2.3/../../path", "1.2.3\n", "65536.0.0"]) {
    assert.throws(() => previewSettings(version, "win32", "x64"));
  }
});

test("architecture verification rejects ARM64, x86 and truncated PE files", () => {
  const pe = Buffer.alloc(128);
  pe.write("MZ");
  pe.writeUInt32LE(64, 0x3c);
  pe.write("PE\0\0", 64);
  pe.writeUInt16LE(0x8664, 68);
  assert.doesNotThrow(() => verifyX64PE(pe, "test"));
  for (const machine of [0xaa64, 0x14c]) {
    pe.writeUInt16LE(machine, 68);
    assert.throws(() => verifyX64PE(pe, "test"), /x64/);
  }
  assert.throws(() => verifyX64PE(Buffer.alloc(3), "test"), /Invalid/);
  pe.writeUInt32LE(0xffffffff, 0x3c);
  assert.throws(() => verifyX64PE(pe, "test"), /x64/);
});

