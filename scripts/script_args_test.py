"""The test helper scripts refuse arguments outside what they expect."""

import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

SCRIPTS = Path(__file__).resolve().parent
ROOT = SCRIPTS.parent


def run(script, *args):
    return subprocess.run(
        [sys.executable, "-B", str(SCRIPTS / script), *args],
        cwd=ROOT, text=True, capture_output=True, timeout=60, check=False,
    )


class TestKind(unittest.TestCase):
    def test_refuses_an_unknown_kind(self):
        for kind in ("bogus", "unit' ; touch /tmp/x ; '", ""):
            with self.subTest(kind=kind):
                result = run("test-kind.py", kind)
                self.assertNotEqual(result.returncode, 0)
                self.assertIn("unknown test kind", result.stderr)

    def test_refuses_no_arguments(self):
        result = run("test-kind.py")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("unknown test kind", result.stderr)


class TestQuarantine(unittest.TestCase):
    def test_refuses_an_inventory_outside_the_checkout(self):
        with tempfile.NamedTemporaryFile(suffix=".tsv") as outside:
            for path in (outside.name, "tests/../../" + Path(outside.name).name):
                with self.subTest(path=path):
                    result = run("test-quarantine.py", "list", path)
                    self.assertEqual(result.returncode, 1)
                    self.assertIn("outside the checkout", result.stderr)


class BenchmarkHandoffBrew(unittest.TestCase):
    def test_refuses_a_value_that_is_not_a_git_ref(self):
        for ref in ("--upload-pack=x", "-n", "a b", "a;b", "$(id)", ""):
            with self.subTest(ref=ref):
                result = run("benchmark-handoff-brew.py", "--", ref, "HEAD", ".")
                self.assertEqual(result.returncode, 2)
                self.assertIn("not a Git ref", result.stderr)

    def test_refuses_a_tap_ref_that_is_not_a_git_ref(self):
        result = run("benchmark-handoff-brew.py", "--tap-ref=--all", "HEAD", "HEAD", ".")
        self.assertEqual(result.returncode, 2)
        self.assertIn("not a Git ref", result.stderr)


if __name__ == "__main__":
    unittest.main()
