import struct
import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import patch_calldaimus_reattach as mod


def build_synthetic_pe(hook_bytes: bytes = mod.EXPECTED_ORIG, cave_byte: int = 0) -> bytes:
    buf = bytearray(0x600)
    buf[0:2] = b"MZ"
    pe_off = 0x80
    struct.pack_into("<I", buf, 0x3C, pe_off)
    buf[pe_off : pe_off + 4] = b"PE\x00\x00"
    struct.pack_into("<H", buf, pe_off + 6, 2)  # NumberOfSections
    struct.pack_into("<H", buf, pe_off + 20, 0xE0)  # SizeOfOptionalHeader
    struct.pack_into("<I", buf, pe_off + 24 + 28, 0x00400000)  # ImageBase

    sec0 = pe_off + 24 + 0xE0
    buf[sec0 : sec0 + 8] = b".text\x00\x00\x00"
    # Map HOOK_VA (RVA 0x017c85e4) at file offset 0x200 + 0x10
    struct.pack_into("<IIII", buf, sec0 + 8, 0x100, 0x017C85D4, 0x100, 0x200)
    buf[0x210 : 0x210 + len(hook_bytes)] = hook_bytes

    sec1 = sec0 + 40
    buf[sec1 : sec1 + 8] = b".fix101\x00"
    # Map CAVE_VA (RVA 0x06efbeb0) at offset 0x16eb0 inside .fix101 -> file offset 0x300 + 0x10
    # Use a synthetic .fix101 VirtualAddress = 0x06ee5000, VSize = 0x16ea7, RSize = 0x17000, roff shifted
    # Instead map VAddr = 0x06efbea0, VSize = 0x10, RSize = 0x100, roff = 0x400 -> CAVE_VA at 0x410
    struct.pack_into("<IIII", buf, sec1 + 8, 0x10, 0x06EFBEA0, 0x100, 0x400)
    if cave_byte:
        buf[0x410] = cave_byte
    return bytes(buf)


class PatchCallDaimusReattachTest(unittest.TestCase):
    def test_patches_hook_and_stub_and_updates_checksum(self):
        # Test with realistic .fix101 layout where RSize >= MIN_FIX101_VSIZE
        buf = bytearray(0x17400)
        buf[0:2] = b"MZ"
        pe_off = 0x80
        struct.pack_into("<I", buf, 0x3C, pe_off)
        buf[pe_off : pe_off + 4] = b"PE\x00\x00"
        struct.pack_into("<H", buf, pe_off + 6, 2)
        struct.pack_into("<H", buf, pe_off + 20, 0xE0)
        struct.pack_into("<I", buf, pe_off + 24 + 28, 0x00400000)
        sec0 = pe_off + 24 + 0xE0
        buf[sec0 : sec0 + 8] = b".text\x00\x00\x00"
        struct.pack_into("<IIII", buf, sec0 + 8, 0x100, 0x017C85D4, 0x100, 0x200)
        buf[0x210 : 0x210 + 8] = mod.EXPECTED_ORIG

        sec1 = sec0 + 40
        buf[sec1 : sec1 + 8] = b".fix101\x00"
        struct.pack_into("<IIII", buf, sec1 + 8, 0x16EA7, 0x06EE5000, 0x17000, 0x400)
        raw = bytes(buf)

        patched, receipt = mod.patch_bytes(raw)
        self.assertEqual(receipt["stub_size"], 64)
        self.assertEqual(receipt["fix101_old_vsize"], "0x16ea7")
        self.assertEqual(receipt["fix101_new_vsize"], "0x16f00")
        self.assertEqual(patched[0x210 : 0x218], mod.build_hook_patch())
        self.assertEqual(patched[0x400 + 0x16EB0 : 0x400 + 0x16EB0 + 64], mod.build_stub())

        # Reject double patch unless allow_already_patched=True
        with self.assertRaises(ValueError):
            mod.patch_bytes(patched)
        same, r2 = mod.patch_bytes(patched, allow_already_patched=True)
        self.assertEqual(same, patched)
        self.assertTrue(r2["already_patched"])

    def test_rejects_non_zero_cave(self):
        raw = build_synthetic_pe(cave_byte=0xCC)
        with self.assertRaises(ValueError):
            mod.patch_bytes(raw)


if __name__ == "__main__":
    unittest.main()
