import unittest
from pathlib import Path
from tempfile import TemporaryDirectory

if __package__:
    from . import v220_contributions as fix
else:
    import v220_contributions as fix


class PublicClientFixes(unittest.TestCase):
    def test_reject_unknown_baseline(self):
        with self.assertRaises(ValueError):
            fix.build(b"unknown", rank=True, notice=True)

    def test_notice_only_api_still_checks_the_source(self):
        with self.assertRaisesRegex(ValueError, "expected original V220"):
            fix.build(b"unknown", notice=True)

    def test_no_overwrite(self):
        with TemporaryDirectory() as folder:
            target = Path(folder) / "candidate"
            target.write_bytes(b"keep")
            with self.assertRaises(FileExistsError):
                fix.write_new(target, b"replacement")
            self.assertEqual(target.read_bytes(), b"keep")

    def test_rank_messages_stay_paired(self):
        rows = fix.RANK_SITES
        self.assertEqual([row[1] for row in rows], [0x3D, 0x3D, 0x68, 0x68])
        self.assertEqual([row[2] for row in rows], [201, 200, 201, 200])
        self.assertEqual([row[3] for row in rows], [301, 300, 301, 300])

    def test_unselected_changes_rejected(self):
        with self.assertRaises(ValueError):
            fix.build(b"", rank=False, notice=False)
