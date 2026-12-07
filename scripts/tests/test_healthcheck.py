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
printf '%s' "$TEST_STATUS"
exit "$TEST_CURL_EXIT"
''')
        curl.chmod(0o755)
        self.env = os.environ.copy()
        self.env.update(PATH=str(self.root) + os.pathsep + self.env["PATH"],
                        TEST_ARGUMENTS=str(self.arguments), TEST_STATUS="204",
                        TEST_CURL_EXIT="0", PORT="9098")

    def probe(self, *paths):
        return subprocess.run(["sh", str(PROJECT / "deploy/docker/healthcheck.sh"), *paths],
                              env=self.env, capture_output=True, text=True, check=False)

    def test_both_models_use_one_local_probe_without_credentials(self):
        result = self.probe("filter", "ocr")
        self.assertEqual(result.returncode, 0, result.stderr)
        arguments = self.arguments.read_text()
        self.assertEqual(arguments.count("http://"), 1)
        self.assertIn("http://127.0.0.1:9098/healthz?model=filter&model=ocr", arguments)
        self.assertIn("--noproxy\n*\n", arguments)
        self.assertNotIn("POST", arguments)
        self.assertNotIn("Authorization", arguments)
        self.assertNotIn("--user", arguments)

    def test_default_image_only_requires_filter(self):
        del self.env["PORT"]
        self.assertEqual(self.probe().returncode, 0)
        self.assertIn("http://127.0.0.1:8080/healthz?model=filter\n", self.arguments.read_text())

    def test_unsuccessful_probe_reports_http_status(self):
        for status in ("200", "401", "403", "404", "500", "503"):
            with self.subTest(status=status):
                self.env["TEST_STATUS"] = status
                result = self.probe("filter", "ocr")
                self.assertNotEqual(result.returncode, 0)
                self.assertIn("HTTP " + status, result.stderr)

    def test_connection_failure_is_unhealthy(self):
        self.env["TEST_CURL_EXIT"] = "7"
        self.assertNotEqual(self.probe().returncode, 0)

    def test_invalid_model_fails_before_connecting(self):
        self.assertNotEqual(self.probe("other").returncode, 0)
        self.assertFalse(self.arguments.exists())


if __name__ == "__main__":
    unittest.main()
