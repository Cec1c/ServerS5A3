"""Check the public patch recipe with a small synthetic PE32 image."""
import contextlib
import hashlib
import io
import json
import os
from pathlib import Path
import struct
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

from scripts.client import patch_account_rank_message_collision as recipe


ROOT = Path(__file__).resolve().parents[2]
CLIENT = ROOT / "scripts/client"
SCRIPT = "patch_account_rank_message_collision.py"


def fixture():
    # One file-backed section at VA 0x06ef5000, raw offset 0x200.
    source = bytearray(0x4200)
    source[:2] = b"MZ"
    struct.pack_into("<I", source, 0x3c, 0x80)
    source[0x80:0x84] = b"PE\0\0"
    struct.pack_into("<HH", source, 0x84, 0x14c, 1)
    struct.pack_into("<H", source, 0x94, 0xe0)
    struct.pack_into("<H", source, 0x98, 0x10b)
    struct.pack_into("<I", source, 0xb4, 0x400000)
    struct.pack_into("<IIII", source, 0x180, 0x4000, 0x06af5000, 0x4000, 0x200)
    expected = source.copy()
    for offset, opcode, old_id, new_id in (
        (0xde2, 0x3d, 201, 301), (0xe41, 0x3d, 200, 300),
        (0x1731, 0x68, 201, 301), (0x4089, 0x68, 200, 300),
    ):
        struct.pack_into("<BI", source, offset, opcode, old_id)
        struct.pack_into("<BI", expected, offset, opcode, new_id)
    return bytes(source), bytes(expected)


class AccountRankTests(unittest.TestCase):
    def setUp(self):
        self.source, self.expected = fixture()
        self.enterContext(patch.multiple(
            recipe, INPUT_SIZE=len(self.source),
            INPUT_SHA256=hashlib.sha256(self.source).hexdigest(),
            OUTPUT_SHA256=hashlib.sha256(self.expected).hexdigest(),
        ))
        folder = Path(self.enterContext(tempfile.TemporaryDirectory()))
        self.input = folder / "source.exe"
        self.output = folder / "candidate.exe"
        self.input.write_bytes(self.source)

    def cli(self, *args):
        with patch.object(sys, "argv", [SCRIPT, "--input", str(self.input), *map(str, args)]):
            with contextlib.redirect_stdout(io.StringIO()) as stdout:
                recipe.main()
        return json.loads(stdout.getvalue())

    def test_entry_points(self):
        for cwd, args in ((ROOT, ["scripts/client/" + SCRIPT]), (CLIENT, [SCRIPT]),
                          (ROOT, ["-m", "scripts.client." + Path(SCRIPT).stem])):
            with self.subTest(cwd=cwd, args=args):
                result = subprocess.run([sys.executable, *args, "--help"], cwd=cwd,
                                        capture_output=True)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertIn(b"--input", result.stdout)

    def test_dry_run_and_candidate(self):
        dry_run = self.cli()
        self.assertFalse(dry_run["wroteCandidate"])
        self.assertEqual(list(self.input.parent.iterdir()), [self.input])
        receipt = self.cli("--output", self.output)
        self.assertTrue(receipt["wroteCandidate"])
        self.assertEqual(self.output.read_bytes(), self.expected)
        self.assertEqual(self.input.read_bytes(), self.source)
        self.assertEqual([c["offset"] for c in receipt["changes"]], [0xde2, 0xe41, 0x1731, 0x4089])
        self.assertEqual(receipt["outputSha256"], hashlib.sha256(self.expected).hexdigest())

    def test_rejects_size_and_input_digest(self):
        for data in (self.source[:-1], self.source[:-1] + b"x"):
            with self.subTest(size=len(data)), self.assertRaisesRegex(ValueError, "输入"):
                recipe.build(data)

    def test_checks_each_original_instruction(self):
        for offset in (0xde2, 0xe41, 0x1731, 0x4089):
            data = bytearray(self.source)
            data[offset] ^= 1
            with self.subTest(offset=offset), patch.object(recipe, "INPUT_SHA256", hashlib.sha256(data).hexdigest()):
                with self.assertRaisesRegex(ValueError, "原指令"):
                    recipe.build(data)

    def test_rejects_unexpected_output_digest_before_writing(self):
        with patch.object(recipe, "OUTPUT_SHA256", "0" * 64):
            with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                self.cli("--output", self.output)
        self.assertFalse(self.output.exists())

    def test_preserves_existing_files(self):
        self.output.write_bytes(b"keep")
        for path in (self.input, self.output):
            with self.subTest(path=path), contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                self.cli("--output", path)
        self.assertEqual(self.input.read_bytes(), self.source)
        self.assertEqual(self.output.read_bytes(), b"keep")

    def test_dangling_output_link_is_preserved(self):
        missing = self.output.with_name("missing.exe")
        if os.name == "nt":
            # Junctions exercise dangling reparse points without a symlink privilege.
            import _winapi
            missing.mkdir()
            _winapi.CreateJunction(str(missing), str(self.output))
            missing.rmdir()
        else:
            self.output.symlink_to(missing)
        with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
            self.cli("--output", self.output)
        self.assertTrue(os.path.lexists(self.output))
        self.assertFalse(missing.exists())

    def test_failed_readback_removes_only_new_candidate(self):
        read_bytes = Path.read_bytes

        def read(path):
            return b"incomplete" if path == self.output else read_bytes(path)

        with patch.object(Path, "read_bytes", read):
            with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                self.cli("--output", self.output)
        self.assertFalse(self.output.exists())
        self.assertEqual(self.input.read_bytes(), self.source)
