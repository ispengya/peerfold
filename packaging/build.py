"""Package a native Unix build or a pure-Go Windows build for GitHub Releases."""
import argparse
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile

root = Path(__file__).resolve().parents[1]
os.chdir(root)
host = subprocess.check_output(["go", "env", "GOHOSTOS"], text=True).strip()
parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("target", choices=["darwin-arm64", "darwin-amd64", "linux-amd64",
                                      "linux-arm64", "windows-amd64", "windows-arm64"])
parser.add_argument("--version", default="dev", type=str)
args = parser.parse_args()
if not re.fullmatch(r"[a-zA-Z0-9._+-]+", args.version):
    parser.error("invalid version")

system, arch = args.target.split("-")
env = dict(os.environ, GOOS=system, GOARCH=arch)
flags = ["-trimpath", "-ldflags", "-s -w -X main.version=" + args.version]
if system == "windows":
    env["CGO_ENABLED"] = "0"
    binary, installer, fmt = "peerfold.exe", "install.bat", "zip"
else:
    if host != system and not os.environ.get("CC"):
        parser.error("use a native build or supply a cross-compiler via CC and target FUSE headers")
    env["CGO_ENABLED"] = "1"
    binary, installer, fmt = "peerfold", "install.sh", "gztar"
    if system == "linux":
        flags.append("-tags=fuse3")

name = "peerfold-" + args.target
out = root / ".artifacts" / "release"
out.mkdir(parents=True, exist_ok=True)
with tempfile.TemporaryDirectory() as tmp:
    bundle = Path(tmp) / name
    bundle.mkdir()
    subprocess.run(["go", "build", *flags, "-o", str(bundle / binary), "./cmd/peerfold"],
                   env=env, check=True)
    manager = "peerfold-manage" + (".exe" if system == "windows" else "")
    manager_env = dict(env, CGO_ENABLED="0")
    subprocess.run(["go", "build", "-trimpath", "-o", str(bundle / manager), "./tools/manage"],
                   env=manager_env, check=True)
    shutil.copy2(root / "packaging" / installer, bundle)
    shutil.copy2(root / "packaging" / "使用说明.txt", bundle)
    if system == "windows":
        shutil.copy2(root / "packaging" / "start.bat", bundle / "启动 Peerfold.bat")
    else:
        launch = "启动 Peerfold.command" if system == "darwin" else "start.sh"
        shutil.copy2(root / "packaging" / "start.sh", bundle / launch)
        if system == "darwin":
            shutil.copy2(root / "packaging" / "install.command", bundle / "安装 Peerfold.command")
    print(shutil.make_archive(str(out / name), fmt, tmp, name))
