import struct
import unittest
from types import SimpleNamespace

from build_imefix_exe import WNDPROC_VA, CAVE_VA, read_original_wndproc, receipt_original_wndproc


class PEFixture:
    def __init__(self, target, executable=True, backed=True):
        self.FILE_HEADER = SimpleNamespace(Machine=0x14C)
        self.OPTIONAL_HEADER = SimpleNamespace(ImageBase=0, Magic=0x10B)
        self.sections = [
            SimpleNamespace(VirtualAddress=WNDPROC_VA, SizeOfRawData=5, PointerToRawData=0, Characteristics=0x20000000),
            SimpleNamespace(VirtualAddress=target, SizeOfRawData=int(backed), PointerToRawData=5,
                            Characteristics=0x20000000 if executable else 0x40000000),
        ]

    def get_section_by_rva(self, rva):
        return next((s for s in self.sections if s.VirtualAddress <= rva < s.VirtualAddress + max(1, s.SizeOfRawData)), None)


def jump(target):
    return b'\xe9' + struct.pack('<i', target - WNDPROC_VA - 5)


class WndProcChainTests(unittest.TestCase):
    def test_public_and_existing_targets_round_trip_through_receipt(self):
        for target in [0x06E83910, 0x072E5880, WNDPROC_VA - 32]:
            with self.subTest(target=hex(target)):
                raw = jump(target) + b'\x90'
                got, before = read_original_wndproc(raw, PEFixture(target), target)
                self.assertEqual(got, target)
                receipt = {'edits': [{'name': 'WndProc_entry', 'va': hex(WNDPROC_VA), 'before': before.hex()}]}
                self.assertEqual(receipt_original_wndproc(receipt), target)
                receipt['original_wndproc'] = hex(target)
                self.assertEqual(receipt_original_wndproc(receipt), target)
                receipt['original_wndproc'] = hex(target + 1)
                with self.assertRaises(ValueError):
                    receipt_original_wndproc(receipt)

    def test_rejects_non_jump_and_explicit_target_mismatch(self):
        pe = PEFixture(0x06E83910)
        with self.assertRaises(ValueError):
            read_original_wndproc(b'\xe8' + jump(0x06E83910)[1:] + b'\x90', pe)
        with self.assertRaises(ValueError):
            read_original_wndproc(jump(0x06E83910) + b'\x90', pe, 0x072E5880)

    def test_rejects_non_executable_zero_fill_and_recursive_patch_targets(self):
        for target, executable, backed in [(0x06E83910, False, True), (0x06E83910, True, False), (CAVE_VA, True, True), (WNDPROC_VA, True, True)]:
            with self.subTest(target=target, executable=executable, backed=backed), self.assertRaises(ValueError):
                read_original_wndproc(jump(target) + b'\x90', PEFixture(target, executable, backed))
        with self.assertRaises(ValueError):
            read_original_wndproc(jump(0x06E83910), PEFixture(0x06E83910))


if __name__ == '__main__':
    unittest.main()
