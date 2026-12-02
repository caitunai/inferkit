#!/usr/bin/env bash
set -euo pipefail

# Match onnxruntime_go's C API 31. Verify Microsoft's NuGet package before extraction.
version=1.31.1
api_version=31
package=microsoft.ml.onnxruntime
digest=6871ccbc97f3d5bdb4095a1dcec33aa78d56f6ed8de5980ef5fa1d9f2e7c679a

fail() { printf '%s\n' "$*" >&2; exit 1; }
[[ $# -ge 1 && $# -le 2 ]] || fail "Usage: $0 OUTPUT_DIRECTORY [OFFLINE_ARCHIVE]"
destination=${1%/}
[[ -n "$destination" && ! -e "$destination" && ! -L "$destination" ]] || fail "Output already exists or is invalid: $1"
for executable in python3 sha256sum; do
  command -v "$executable" >/dev/null || fail "Missing command: $executable"
done
mkdir -p -- "$(dirname -- "$destination")"
destination="$(cd -- "$(dirname -- "$destination")" && pwd)/$(basename -- "$destination")"
lock="$destination.prepare-lock"
mkdir -- "$lock" || fail "Another preparation is running, or a stale lock exists: $lock"
trap 'rm -rf -- "$lock"' EXIT

archive="$lock/archive.nupkg"
if [[ $# -eq 2 ]]; then
  cp -- "$2" "$archive"
else
  command -v curl >/dev/null || fail 'Missing command: curl'
  curl --fail --location --proto '=https' --proto-redir '=https' --tlsv1.2 --connect-timeout 10 \
    --max-time 180 --retry 2 --retry-max-time 300 \
    --output "$archive" "https://api.nuget.org/v3-flatcontainer/$package/$version/$package.$version.nupkg"
fi
checksum=$(sha256sum < "$archive")
[[ "${checksum%% *}" == "$digest" ]] || fail 'ONNX Runtime archive SHA-256 mismatch'
python3 - "$archive" "$lock/runtime" "$version" "$api_version" <<'PY'
from pathlib import Path
import re
import shutil
import sys
import xml.etree.ElementTree as ET
import zipfile


def copy_member(package, member, destination, limit, elf=False):
    info = package.getinfo(member)
    if info.is_dir() or info.file_size > limit:
        raise ValueError("unexpected member size or type: " + member)
    with package.open(info) as source, destination.open("xb") as target:
        if elf:
            header = source.read(20)
            if header[:6] != b"\x7fELF\x02\x01" or header[18:20] != b"\x3e\x00":
                raise ValueError("expected Linux amd64 ELF: " + member)
            target.write(header)
        shutil.copyfileobj(source, target)
    destination.chmod(0o644)


def prepare(archive, stage, version, api_version):
    include, libraries = stage / "include", stage / "lib"
    for directory in (stage, include, libraries):
        directory.mkdir()
        directory.chmod(0o755)
    with zipfile.ZipFile(archive) as package:
        names = package.namelist()
        if len(names) != len(set(names)):
            raise ValueError("duplicate archive members")
        manifest = "Microsoft.ML.OnnxRuntime.nuspec"
        if package.getinfo(manifest).file_size > 1 << 20:
            raise ValueError("unexpected NuGet manifest size")
        metadata = ET.fromstring(package.read(manifest))
        if (metadata.findtext("{*}metadata/{*}id") != "Microsoft.ML.OnnxRuntime"
                or metadata.findtext("{*}metadata/{*}version") != version):
            raise ValueError("NuGet package ID or version mismatch")
        prefix = "build/native/include/"
        headers = [name for name in names if name.startswith(prefix) and not name.endswith("/")]
        if not headers or len(headers) > 64:
            raise ValueError("invalid native header layout")
        for member in headers:
            name = member.removeprefix(prefix)
            if Path(name).name != name or "\\" in name or not name.endswith((".h", ".inc")):
                raise ValueError("invalid header member: " + member)
            copy_member(package, member, include / name, 4 << 20)
        header = (include / "onnxruntime_c_api.h").read_text(encoding="utf-8")
        if not re.search(r"^#define\s+ORT_API_VERSION\s+" + re.escape(api_version) + r"\s*$", header, re.MULTILINE):
            raise ValueError("ONNX Runtime C API mismatch")
        native = "runtimes/linux-x64/native/"
        versioned = "libonnxruntime.so." + version
        copy_member(package, native + "libonnxruntime.so", libraries / versioned, 256 << 20, elf=True)
        copy_member(package, native + "libonnxruntime_providers_shared.so",
                    libraries / "libonnxruntime_providers_shared.so", 256 << 20, elf=True)
        for name in ("LICENSE", "ThirdPartyNotices.txt"):
            copy_member(package, name, stage / name, 4 << 20)
    for name in ("libonnxruntime.so", "libonnxruntime.so.1"):
        (libraries / name).symlink_to(versioned)
    (stage / "VERSION_NUMBER").write_text(version + "\n", encoding="utf-8")
    (stage / "VERSION_NUMBER").chmod(0o644)


try:
    prepare(Path(sys.argv[1]), Path(sys.argv[2]), sys.argv[3], sys.argv[4])
except (OSError, ValueError, KeyError, zipfile.BadZipFile, ET.ParseError) as error:
    raise SystemExit("Invalid ONNX Runtime NuGet package: " + str(error)) from error
PY
[[ ! -e "$destination" && ! -L "$destination" ]] || fail "Output appeared during preparation: $destination"
mv -- "$lock/runtime" "$destination"
printf 'ONNX Runtime CPU %s prepared: %s/lib/libonnxruntime.so.%s\n' "$version" "$destination" "$version"
