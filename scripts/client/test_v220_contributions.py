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
            fix.build(b"unknown", notice=True)

    def test_no_overwrite(self):
        with TemporaryDirectory() as folder:
            target = Path(folder) / "candidate"
            target.write_bytes(b"keep")
            with self.assertRaises(FileExistsError):
                fix.write_new(target, b"replacement")
            self.assertEqual(target.read_bytes(), b"keep")

    def test_unselected_changes_rejected(self):
        with self.assertRaises(ValueError):
            fix.build(b"", notice=False)
