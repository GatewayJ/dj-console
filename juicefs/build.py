"""Build or test the paired CLI in a private copy of the pinned Go module."""
import argparse
import json
import os
from pathlib import Path
import shutil
import sys
import subprocess
import tempfile

from generate import generate

ROOT = Path(__file__).resolve().parent
VERSION = "v1.4.2"
CHECKSUM = "h1:3tagCluE9aQvuE9nx8MR8Yd23zLyj2WnZdPqvip58zg="


def prepare(build, go, env):
    module = json.loads(subprocess.check_output(
        [go, "mod", "download", "-json", "github.com/juicedata/juicefs@" + VERSION],
        cwd=ROOT, env=env,
    ))
    if module["Sum"] != CHECKSUM:
        raise ValueError("unexpected JuiceFS module checksum")
    shutil.copytree(module["Dir"], build, copy_function=shutil.copyfile)
    for directory, _, _ in os.walk(build):
        path = Path(directory)
        path.chmod(path.stat().st_mode | 0o700)
    subprocess.run(["patch", "-s", "-p1", "-i", ROOT / "upstream.patch"], cwd=build, check=True)
    shutil.copytree(ROOT / "_overlay", build, dirs_exist_ok=True)
    generate(build)
    subprocess.run(["gofmt", "-w", "pkg/meta/djfs_generated.go"], cwd=build, check=True)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--go", default="go")
    parser.add_argument("--tags", default="")
    action = parser.add_mutually_exclusive_group(required=True)
    action.add_argument("--output", type=Path)
    action.add_argument("--test", action="store_true")
    args = parser.parse_args()
    env = {**os.environ, "GOWORK": "off"}
    output = args.output.resolve() if args.output else None
    if output:
        output.parent.mkdir(parents=True, exist_ok=True)
    # Keeping the build and its output on the same filesystem permits atomic replacement.
    with tempfile.TemporaryDirectory(prefix="djfs-build-", dir=output.parent if output else None) as temp:
        build = Path(temp) / "src"
        prepare(build, args.go, env)
        flags = ["-trimpath", "-tags", args.tags]
        if args.test:
            packages = ["./pkg/meta"]
            if sys.platform.startswith("linux") or sys.platform == "darwin":
                packages.append("./pkg/fuse")
            subprocess.run([args.go, "test", *flags, "-run", "^TestDJFS", *packages], cwd=build, env=env, check=True)
        else:
            product = Path(temp) / "juicefs"
            subprocess.run([args.go, "build", *flags, "-o", product, "."], cwd=build, env=env, check=True)
            os.replace(product, output)


if __name__ == "__main__":
    main()
