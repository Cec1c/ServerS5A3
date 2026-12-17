import struct
import unittest
from pathlib import Path
import sys

sys.path.insert(0, str(Path(__file__).resolve().parent))
import patch_raid_party_status_receiver as mod


def build_synthetic_pe(byte_79: int) -> bytes:
    buf = bytearray(0x400)
    buf[0:2] = b"MZ"
    pe_off = 0x80
    struct.pack_into("<I", buf, 0x3C, pe_off)
    buf[pe_off : pe_off + 4] = b"PE\x00\x00"
    struct.pack_into("<H", buf, pe_off + 6, 1)  # NumberOfSections
    struct.pack_into("<H", buf, pe_off + 20, 0xE0)  # SizeOfOptionalHeader
    struct.pack_into("<I", buf, pe_off + 24 + 28, 0x00400000)  # ImageBase
    sec_off = pe_off + 24 + 0xE0
    buf[sec_off : sec_off + 8] = b".dshcard"
    # VirtualSize, VirtualAddress, SizeOfRawData, PointerToRawData
    struct.pack_into("<IIII", buf, sec_off + 8, 0x200, 0x06A92300, 0x200, 0x200)
    buf[0x200 + mod.BYTE_INDEX] = byte_79
    return bytes(buf)


class PatchRaidPartyStatusReceiverTest(unittest.TestCase):
    def test_flips_exact_bits_633_and_634_and_updates_checksum(self):
        raw = build_synthetic_pe(0x08)
        patched, receipt = mod.patch_bytes(raw)
        self.assertEqual(patched[0x200 + 79], 0x0E)
        self.assertEqual(receipt["before_byte"], "0x8")
        self.assertEqual(receipt["after_byte"], "0xe")
        self.assertEqual(receipt["target_opcodes"], [633, 634])
        # 除目标字节与 4 字节 PE CheckSum 外，其余字节必须完全一致
        checksum_off = 0x80 + 24 + 64
        diffs = [i for i in range(len(raw)) if raw[i] != patched[i]]
        self.assertTrue(0x200 + 79 in diffs)
        for i in diffs:
            self.assertTrue(i == 0x200 + 79 or checksum_off <= i < checksum_off + 4)

    def test_upgrades_partial_634_only_patch_and_rejects_full_already_patched(self):
        partial = build_synthetic_pe(0x0C)
        upgraded, _ = mod.patch_bytes(partial)
        self.assertEqual(upgraded[0x200 + 79], 0x0E)

        full = build_synthetic_pe(0x0E)
        with self.assertRaises(ValueError):
            mod.patch_bytes(full)
        patched, _ = mod.patch_bytes(full, allow_already_patched=True)
        self.assertEqual(patched[0x200 + 79], 0x0E)


if __name__ == "__main__":
    unittest.main()
