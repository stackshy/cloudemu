#!/usr/bin/env python3
"""Builds the PyPI wheels from the archives of a cloudemu release.

    python3 build_wheels.py 2.16.0 dist

Each wheel holds the binary for one platform, taken from the GitHub release and
checked against its checksums.txt. Nothing is compiled.
"""

import base64
import hashlib
import io
import pathlib
import re
import sys
import tarfile
import urllib.request
import zipfile

RELEASES = "https://github.com/stackshy/cloudemu/releases/download"
HERE = pathlib.Path(__file__).resolve().parent

# Release archive -> wheel platform tag. The Linux binaries are static, so the
# same one is right for glibc and musl.
PLATFORMS = {
    "linux_amd64.tar.gz": "manylinux_2_17_x86_64.manylinux2014_x86_64.musllinux_1_1_x86_64",
    "linux_arm64.tar.gz": "manylinux_2_17_aarch64.manylinux2014_aarch64.musllinux_1_1_aarch64",
    "darwin_amd64.tar.gz": "macosx_12_0_x86_64",
    "darwin_arm64.tar.gz": "macosx_12_0_arm64",
    "windows_amd64.zip": "win_amd64",
    "windows_arm64.zip": "win_arm64",
}

METADATA = """\
Metadata-Version: 2.1
Name: cloudemu
Version: {version}
Summary: Local emulator for AWS, Azure, GCP and Kubernetes
License: MIT
Keywords: aws,azure,gcp,kubernetes,emulator,testing,localstack,moto
Classifier: Development Status :: 5 - Production/Stable
Classifier: Intended Audience :: Developers
Classifier: License :: OSI Approved :: MIT License
Classifier: Programming Language :: Python :: 3
Classifier: Topic :: Software Development :: Testing
Requires-Python: >=3.8
Project-URL: Homepage, https://cloudemu.info
Project-URL: Source, https://github.com/stackshy/cloudemu
Project-URL: Issues, https://github.com/stackshy/cloudemu/issues
Project-URL: Changelog, https://github.com/stackshy/cloudemu/releases
Description-Content-Type: text/markdown

"""


def fetch(url):
    with urllib.request.urlopen(url, timeout=120) as response:
        return response.read()


def unpack(name, data):
    """Return the binary and the license from a release archive."""
    if name.endswith(".zip"):
        with zipfile.ZipFile(io.BytesIO(data)) as archive:
            return archive.read("cloudemu.exe"), archive.read("LICENSE")
    with tarfile.open(fileobj=io.BytesIO(data)) as archive:
        return archive.extractfile("cloudemu").read(), archive.extractfile("LICENSE").read()


def wheel_version(version):
    """v2.17.0-rc1 is 2.17.0rc1 on PyPI."""
    match = re.fullmatch(r"(\d+\.\d+\.\d+)(?:-(a|b|rc|alpha|beta)\.?(\d+))?", version)
    if not match:
        sys.exit(f'"{version}" is not a release version such as 2.16.0')
    base, kind, number = match.groups()
    return base + ({"alpha": "a", "beta": "b"}.get(kind, kind) + number if kind else "")


def write_wheel(out, version, platform, binary, license_text, windows):
    info = f"cloudemu-{version}.dist-info"
    tags = "".join(f"Tag: py3-none-{tag}\n" for tag in platform.split("."))
    files = [
        ("cloudemu/__init__.py", (HERE / "cloudemu/__init__.py").read_bytes(), 0o644),
        ("cloudemu/__main__.py", (HERE / "cloudemu/__main__.py").read_bytes(), 0o644),
        ("cloudemu/bin/cloudemu" + (".exe" if windows else ""), binary, 0o755),
        (f"{info}/METADATA", (METADATA.format(version=version) + (HERE / "README.md").read_text("utf-8")).encode(), 0o644),
        (f"{info}/WHEEL", f"Wheel-Version: 1.0\nGenerator: build_wheels.py\nRoot-Is-Purelib: false\n{tags}".encode(), 0o644),
        (f"{info}/entry_points.txt", b"[console_scripts]\ncloudemu = cloudemu.__main__:main\n", 0o644),
        (f"{info}/licenses/LICENSE", license_text, 0o644),
    ]

    record = ""
    for name, data, _ in files:
        digest = base64.urlsafe_b64encode(hashlib.sha256(data).digest()).rstrip(b"=").decode()
        record += f"{name},sha256={digest},{len(data)}\n"
    record += f"{info}/RECORD,,\n"
    files.append((f"{info}/RECORD", record.encode(), 0o644))

    path = out / f"cloudemu-{version}-py3-none-{platform}.whl"
    with zipfile.ZipFile(path, "w", zipfile.ZIP_DEFLATED) as wheel:
        for name, data, mode in files:
            # A fixed date, so that the same release always gives the same wheel.
            entry = zipfile.ZipInfo(name, (1980, 1, 1, 0, 0, 0))
            entry.external_attr = (0o100000 | mode) << 16
            entry.compress_type = zipfile.ZIP_DEFLATED
            wheel.writestr(entry, data)
    return path


def main():
    if len(sys.argv) != 3:
        sys.exit("usage: build_wheels.py <version> <output directory>")
    release, out = sys.argv[1].removeprefix("v"), pathlib.Path(sys.argv[2])
    version = wheel_version(release)
    out.mkdir(parents=True, exist_ok=True)

    url = f"{RELEASES}/v{release}"
    sums = dict(reversed(line.split()) for line in fetch(f"{url}/checksums.txt").decode().splitlines())
    for suffix, platform in PLATFORMS.items():
        name = f"cloudemu_{release}_{suffix}"
        data = fetch(f"{url}/{name}")
        if hashlib.sha256(data).hexdigest() != sums.get(name):
            sys.exit(f"checksum of {name} does not match the release")
        binary, license_text = unpack(name, data)
        path = write_wheel(out, version, platform, binary, license_text, suffix.startswith("windows"))
        print(f"{path.name} {path.stat().st_size / 1e6:.1f} MB")


if __name__ == "__main__":
    main()
