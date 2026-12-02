"""Exercise shared ONNX packaging and C API guards without changing system libraries."""

import os
from pathlib import Path
import re
import subprocess
import tempfile
import unittest
import zipfile


PROJECT = Path(__file__).resolve().parents[2]
NUGET_URL = ("https://api.nuget.org/v3-flatcontainer/microsoft.ml.onnxruntime/1.31.1/"
             "microsoft.ml.onnxruntime.1.31.1.nupkg")
ELF_X64 = b"\x7fELF\x02\x01" + bytes(12) + b"\x3e\x00" + b"test native library"


class RuntimePackaging(unittest.TestCase):
    def setUp(self):
        self.directory = tempfile.TemporaryDirectory(prefix="inferkit-runtime-test-")
        self.addCleanup(self.directory.cleanup)
        self.root = Path(self.directory.name)
        self.bin = self.root / "bin"
        self.bin.mkdir()
        self.environment = os.environ.copy()
        self.environment["PATH"] = str(self.bin) + os.pathsep + os.environ["PATH"]

    def command(self, name, body):
        path = self.bin / name
        path.write_text("#!/bin/sh\nset -eu\n" + body + "\n")
        path.chmod(0o755)

    def run_script(self, name, *arguments, umask=-1):
        return subprocess.run(["bash", str(PROJECT / "scripts" / name), *map(str, arguments)],
                              env=self.environment, capture_output=True, text=True, check=False, umask=umask)

    def nuget_fixture(self, version="1.31.1", api_version=31, library=ELF_X64, missing=None, extra=None):
        archive = self.root / "runtime.nupkg"
        members = {
            "Microsoft.ML.OnnxRuntime.nuspec": (
                '<package xmlns="http://schemas.microsoft.com/packaging/2013/05/nuspec.xsd">'
                '<metadata><id>Microsoft.ML.OnnxRuntime</id>'
                f'<version>{version}</version></metadata></package>'),
            "build/native/include/onnxruntime_c_api.h": f"#define ORT_API_VERSION {api_version}\n",
            "build/native/include/onnxruntime_experimental_c_api.inc": "// include fixture\n",
            "runtimes/linux-x64/native/libonnxruntime.so": library,
            "runtimes/linux-x64/native/libonnxruntime_providers_shared.so": ELF_X64,
            "LICENSE": "MIT license fixture",
            "ThirdPartyNotices.txt": "Third-party notices fixture",
        }
        members.pop(missing, None)
        members.update(extra or {})
        with zipfile.ZipFile(archive, "w") as package:
            for name, data in members.items():
                package.writestr(name, data)
        # Synthetic fixtures exercise extraction and cleanup. Production checksum
        # enforcement is covered separately by the corrupt and official-package tests.
        script = (PROJECT / "scripts/prepare-onnxruntime-linux.sh").read_text()
        digest = re.search(r"^digest=([a-f0-9]{64})$", script, re.MULTILINE).group(1)
        self.command("sha256sum", f"printf '%s  -\\n' '{digest}'")
        return archive

    def assert_clean_failure(self, archive, expected):
        output = self.root / "onnxruntime"
        result = self.run_script("prepare-onnxruntime-linux.sh", output, archive)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(expected, result.stderr)
        self.assertFalse(output.exists())
        self.assertFalse(Path(str(output) + ".prepare-lock").exists())

    def test_corrupt_archive_never_creates_output_and_cleans_its_lock(self):
        output = self.root / "onnxruntime"
        archive = self.root / "corrupt.nupkg"
        archive.write_bytes(b"not the official release")
        result = self.run_script("prepare-onnxruntime-linux.sh", output, archive)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("SHA-256 mismatch", result.stderr)
        self.assertFalse(output.exists())
        self.assertFalse(Path(str(output) + ".prepare-lock").exists())

    def test_existing_output_is_preserved(self):
        output = self.root / "onnxruntime"
        output.mkdir()
        marker = output / "existing"
        marker.write_text("preserve me")
        result = self.run_script("prepare-onnxruntime-linux.sh", output)
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(marker.read_text(), "preserve me")

    def test_existing_lock_is_preserved(self):
        output = self.root / "onnxruntime"
        lock = Path(str(output) + ".prepare-lock")
        lock.mkdir()
        result = self.run_script("prepare-onnxruntime-linux.sh", output)
        self.assertNotEqual(result.returncode, 0)
        self.assertTrue(lock.is_dir())

    def test_nuget_layout_matches_container_contract_and_nonroot_permissions(self):
        archive = self.nuget_fixture(extra={
            "runtimes/win-x64/native/onnxruntime.dll": "excluded",
            "runtimes/linux-arm64/native/libonnxruntime.so": "excluded",
            "../../escape": "excluded",
        })
        output = self.root / "onnxruntime"
        result = self.run_script("prepare-onnxruntime-linux.sh", output, archive, umask=0o077)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual((output / "VERSION_NUMBER").read_text(), "1.31.1\n")
        self.assertEqual({p.name for p in output.iterdir()}, {"include", "lib", "LICENSE", "ThirdPartyNotices.txt", "VERSION_NUMBER"})
        library = output / "lib/libonnxruntime.so.1.31.1"
        self.assertEqual(library.read_bytes(), ELF_X64)
        for name in ("libonnxruntime.so", "libonnxruntime.so.1"):
            self.assertTrue((output / "lib" / name).is_symlink())
            self.assertEqual((output / "lib" / name).resolve(), library.resolve())
        self.assertTrue((output / "include/onnxruntime_experimental_c_api.inc").is_file())
        for directory in (output, output / "include", output / "lib"):
            self.assertEqual(directory.stat().st_mode & 0o777, 0o755)
        self.assertEqual(library.stat().st_mode & 0o777, 0o644)
        self.assertFalse(Path(str(output) + ".prepare-lock").exists())

    def test_download_uses_only_microsoft_nuget(self):
        archive = self.nuget_fixture()
        arguments = self.root / "curl-arguments"
        self.environment.update(TEST_NUGET_ARCHIVE=str(archive), TEST_ARGUMENTS=str(arguments))
        self.command("curl", '''printf '%s\\n' "$@" > "$TEST_ARGUMENTS"
previous=""
for argument do
  if [ "$previous" = "--output" ]; then cp "$TEST_NUGET_ARCHIVE" "$argument"; fi
  previous="$argument"
done''')
        result = self.run_script("prepare-onnxruntime-linux.sh", self.root / "onnxruntime")
        self.assertEqual(result.returncode, 0, result.stderr)
        options = arguments.read_text().splitlines()
        self.assertEqual(options[-1], NUGET_URL)
        self.assertIn("--proto-redir", options)
        self.assertIn("--fail", options)
        self.assertNotIn("github.com", arguments.read_text())

    def test_failed_download_cleans_staging(self):
        self.command("curl", "exit 22")
        output = self.root / "onnxruntime"
        result = self.run_script("prepare-onnxruntime-linux.sh", output)
        self.assertNotEqual(result.returncode, 0)
        self.assertFalse(output.exists())
        self.assertFalse(Path(str(output) + ".prepare-lock").exists())

    def test_nuget_version_mismatch_is_rejected(self):
        self.assert_clean_failure(self.nuget_fixture(version="1.32.0"), "version mismatch")

    def test_wrong_elf_architecture_is_rejected(self):
        arm64 = ELF_X64[:18] + b"\xb7\x00" + ELF_X64[20:]
        self.assert_clean_failure(self.nuget_fixture(library=arm64), "Linux amd64 ELF")

    def test_duplicate_archive_members_are_rejected(self):
        archive = self.nuget_fixture()
        with self.assertWarns(UserWarning):
            with zipfile.ZipFile(archive, "a") as package:
                package.writestr("LICENSE", "duplicate")
        self.assert_clean_failure(archive, "duplicate archive members")

    def test_missing_provider_library_is_rejected(self):
        archive = self.nuget_fixture(missing="runtimes/linux-x64/native/libonnxruntime_providers_shared.so")
        self.assert_clean_failure(archive, "libonnxruntime_providers_shared.so")

    def test_nuget_c_api_mismatch_is_rejected(self):
        self.assert_clean_failure(self.nuget_fixture(api_version=32), "C API mismatch")

    def test_header_path_traversal_is_rejected(self):
        archive = self.nuget_fixture(extra={"build/native/include/../../escape.h": "rejected"})
        self.assert_clean_failure(archive, "invalid header member")
        self.assertFalse((self.root / "escape.h").exists())

    def api_headers(self, requested, provided):
        binding = self.root / "binding"
        binding.mkdir()
        (binding / "onnxruntime_c_api.h").write_text(f"#define ORT_API_VERSION {requested}\n")
        runtime = self.root / "onnxruntime"
        (runtime / "include").mkdir(parents=True)
        (runtime / "include/onnxruntime_c_api.h").write_text(f"#define ORT_API_VERSION {provided}\n")
        self.command("go", 'printf "%s\\n" "$TEST_BINDING"')
        self.environment["TEST_BINDING"] = str(binding)
        return runtime

    def test_matching_runtime_api_is_accepted(self):
        runtime = self.api_headers(31, 31)
        result = self.run_script("check-onnxruntime-api.sh", runtime)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("C API 31 matches", result.stdout)

    def test_c_api_guard_accepts_nuget_crlf_headers(self):
        runtime = self.api_headers(31, 31)
        for header in (self.root / "binding/onnxruntime_c_api.h", runtime / "include/onnxruntime_c_api.h"):
            header.write_bytes(b"#define ORT_API_VERSION 31\r\n")
            result = self.run_script("check-onnxruntime-api.sh", runtime)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertIn("C API 31 matches", result.stdout)

    def test_newer_binding_cannot_silently_use_an_older_runtime(self):
        runtime = self.api_headers(32, 31)
        result = self.run_script("check-onnxruntime-api.sh", runtime)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("requests 32", result.stderr)
        self.assertIn("provides 31", result.stderr)

    def test_invalid_api_headers_do_not_compare_as_empty_versions(self):
        runtime = self.api_headers("", "")
        result = self.run_script("check-onnxruntime-api.sh", runtime)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("invalid", result.stderr)

    @unittest.skipUnless(os.environ.get("ONNXRUNTIME_TEST_ARCHIVE"), "set ONNXRUNTIME_TEST_ARCHIVE to Microsoft's official .nupkg for offline integration")
    def test_verified_offline_package_preserves_versioned_library_and_symlinks(self):
        output = self.root / "onnxruntime"
        result = self.run_script("prepare-onnxruntime-linux.sh", output, os.environ["ONNXRUNTIME_TEST_ARCHIVE"])
        self.assertEqual(result.returncode, 0, result.stderr)
        library = output / "lib/libonnxruntime.so.1.31.1"
        self.assertTrue(library.is_file())
        self.assertTrue((output / "lib/libonnxruntime.so").is_symlink())
        self.assertEqual((output / "lib/libonnxruntime.so").resolve(), library.resolve())
        self.assertEqual((output / "lib/libonnxruntime.so.1").resolve(), library.resolve())
        self.assertTrue((output / "lib/libonnxruntime_providers_shared.so").is_file())
        self.assertTrue((output / "include/onnxruntime_c_api.h").is_file())
        self.assertTrue((output / "LICENSE").is_file())
        self.assertTrue((output / "ThirdPartyNotices.txt").is_file())


if __name__ == "__main__":
    unittest.main()
