"""Check container probes without starting servers or running inference."""

import os
from pathlib import Path
import subprocess
import tempfile
import unittest


PROJECT = Path(__file__).resolve().parents[2]


class APIHealthcheck(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory(prefix="inferkit-healthcheck-")
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.arguments = self.root / "arguments"
        curl = self.root / "curl"
        curl.write_text('''#!/bin/sh
printf '%s\\n' "$@" >> "$TEST_ARGUMENTS"
case "$*" in
    */api/image/ocr) printf '%s' "$TEST_OCR_STATUS" ;;
    *) printf '%s' "$TEST_FILTER_STATUS" ;;
esac
exit "$TEST_CURL_EXIT"
''')
        curl.chmod(0o755)
        self.env = os.environ.copy()
        self.env.update(PATH=str(self.root) + os.pathsep + self.env["PATH"],
                        TEST_ARGUMENTS=str(self.arguments), TEST_FILTER_STATUS="403",
                        TEST_OCR_STATUS="403", TEST_CURL_EXIT="0", PORT="8181")

    def probe(self, *paths):
        return subprocess.run(["sh", str(PROJECT / "deploy/docker/healthcheck.sh"), *paths],
                              env=self.env, capture_output=True, text=True, check=False)

    def test_both_enabled_apis_are_healthy_without_credentials(self):
        result = self.probe("/api/image/filter", "/api/image/ocr")
        self.assertEqual(result.returncode, 0, result.stderr)
        arguments = self.arguments.read_text()
        for path in ("/api/image/filter", "/api/image/ocr"):
            self.assertIn("http://127.0.0.1:8181" + path, arguments)
        self.assertEqual(arguments.count("--request\nPOST\n"), 2)
        self.assertNotIn("--fail", arguments)
        self.assertNotIn("Authorization", arguments)
        self.assertNotIn("--user", arguments)

    def test_default_image_probe_requires_the_existing_403_response(self):
        self.assertEqual(self.probe().returncode, 0)
        for status in ("200", "401", "404", "500", "503"):
            with self.subTest(status=status):
                self.env["TEST_FILTER_STATUS"] = status
                self.assertNotEqual(self.probe().returncode, 0)

    def test_disabled_ocr_route_and_network_failures_are_unhealthy(self):
        self.env["TEST_OCR_STATUS"] = "404"
        self.assertNotEqual(self.probe("/api/image/filter", "/api/image/ocr").returncode, 0)
        self.env.update(TEST_OCR_STATUS="403", TEST_CURL_EXIT="7")
        self.assertNotEqual(self.probe().returncode, 0)


if __name__ == "__main__":
    unittest.main()
