"""Package the Linux CLI for GitHub Releases; Mac and Windows ship desktop apps."""
import argparse
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile

root = Path(__file__).resolve().parents[1]
os.chdir(root)
parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("target", choices=["linux-amd64", "linux-arm64"])
parser.add_argument("--version", default="dev", type=str)
args = parser.parse_args()
if not re.fullmatch(r"[a-zA-Z0-9._+-]+", args.version):
    parser.error("invalid version")

host = subprocess.check_output(["go", "env", "GOHOSTOS"], text=True).strip()
if host != "linux" and not os.environ.get("CC"):
    parser.error("use a Linux build host or supply a cross-compiler via CC and target FUSE headers")
_, arch = args.target.split("-")
env = dict(os.environ, GOOS="linux", GOARCH=arch, CGO_ENABLED="1")
flags = ["-trimpath", "-ldflags", "-s -w -X main.version=" + args.version, "-tags=fuse3"]

name = "peerfold-" + args.target
out = root / ".artifacts" / "release"
out.mkdir(parents=True, exist_ok=True)
with tempfile.TemporaryDirectory() as tmp:
    bundle = Path(tmp) / name
    bundle.mkdir()
    subprocess.run(["go", "build", *flags, "-o", str(bundle / "peerfold"), "./cmd/peerfold"],
                   env=env, check=True)
    manager_env = dict(env, CGO_ENABLED="0")
    subprocess.run(["go", "build", "-trimpath", "-o", str(bundle / "peerfold-manage"), "./tools/manage"],
                   env=manager_env, check=True)
    shutil.copy2(root / "packaging" / "使用说明.txt", bundle)
    for script in ("install.sh", "start.sh"):
        shutil.copy2(root / "packaging" / script, bundle)
    print(shutil.make_archive(str(out / name), "gztar", tmp, name))
