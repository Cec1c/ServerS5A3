#!/usr/bin/env python3
"""Reproducible V220 client binary patcher for ServerS5A3 (V219 Pack A / Pack B -> V220).

Applies two self-contained x86 patches into the existing zero-filled executable code cave
in `.rack` (`0x07112840..0x07112900`), preserving PE section count, VirtualSize, and exact
file size:
1. Kiri Upgrade Room (E06) 74-byte RX gate adapter at 0x07112840, hooked from 0x02523A13,
   allowing C0 {511, 512, 515, 516, 518..526} and C1 {576..580, 588..591} while chaining
   all other opcodes to the existing V219 fame RX adapter at 0x072F0B00.
2. FiendWar UDP stability guards (G01) at 0x071128A0 / 0x071128C0 / 0x071128E0:
   - NULL-actor guards at 0x0329F4E1 and 0x0329F5BA (jump to 0x0329F603 if FindActor returns 0)
   - SetPeerMTU floor clamp >= 1472 (0x5C0) at 0x038FAD69
"""
import argparse
import hashlib
import struct
import sys
from pathlib import Path

import pefile

V219_KNOWN_INPUTS = {
    "packA": "1cfb21eb2e26f5ef2d4b684113580b4de05ac7299aba2b4c5e320ef9e7909493",
    "packB": "ae61fffd92fae795f29f28c2869c66b293592fe9f59eb7698321737dbda7f304",
}

# Upgrade Room RX gate constants
RX_CALL_SITE_VA = 0x02523A13
RX_PREV_TARGET_VA = 0x072F0B00
RX_ADAPTER_VA = 0x07112840
C0_BASE = 511
C0_MASK = 0xFFB3  # 511, 512, 515, 516, 518..526
C1_BASE = 576
C1_MASK = 0xF01F  # 576..580, 588..591

# FiendWar UDP NULL-actor & SetPeerMTU>=1472 constants
SITE1_VA = 0x0329F4E1
SITE1_ORIG = bytes.fromhex("8bc8e8b8c99700")  # mov ecx, eax; call 0x03C1BEA0
SITE1_RESUME_VA = 0x0329F4E8

SITE2_VA = 0x0329F5BA
SITE2_ORIG = bytes.fromhex("8bc8e8dfc89700")  # mov ecx, eax; call 0x03C1BEA0
SITE2_RESUME_VA = 0x0329F5C1

ACTOR_NULL_EXIT_VA = 0x0329F603
ACTOR_OFFSET_HELPER_VA = 0x03C1BEA0

SITE3_VA = 0x038FAD69
SITE3_ORIG = bytes.fromhex("69c010080000")    # imul eax, eax, 0x810
SITE3_RESUME_VA = 0x038FAD6F

STUB1_VA = 0x071128A0
STUB2_VA = 0x071128C0
STUB3_VA = 0x071128E0


def sha256_bytes(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def rel32(from_va: int, to_va: int, insn_len: int) -> bytes:
    return struct.pack("<i", to_va - (from_va + insn_len))


def va_to_raw(pe: pefile.PE, va: int) -> int:
    image_base = pe.OPTIONAL_HEADER.ImageBase
    rva = va - image_base
    for section in pe.sections:
        if section.VirtualAddress <= rva < section.VirtualAddress + section.SizeOfRawData:
            return section.PointerToRawData + (rva - section.VirtualAddress)
    raise ValueError(f"VA {hex(va)} is not mapped in any raw PE section")


def build_rx_adapter(adapter_va: int, fallback_va: int) -> bytes:
    """Assemble the 74-byte x86 Upgrade Room RX gate adapter."""
    code = bytearray()
    code += b"\x0f\xb7\x44\x24\x04"  # movzx eax, word ptr [esp + 4]
    code += b"\x80\x3f\x01"          # cmp byte ptr [edi], 1
    je_c1_pos = len(code)
    code += b"\x74\x00"              # je check_c1
    code += b"\x80\x3f\x00"          # cmp byte ptr [edi], 0
    jne_fb_pos = len(code)
    code += b"\x75\x00"              # jne fallback

    # C0 check: opcode in 511..526 and bit set in C0_MASK (0xFFB3)
    code += b"\x2d" + struct.pack("<I", C0_BASE)
    code += b"\x83\xf8\x0f"
    ja_fb1_pos = len(code)
    code += b"\x77\x00"
    code += b"\x52"
    code += b"\xba" + struct.pack("<I", C0_MASK)
    code += b"\x0f\xa3\xc2"
    code += b"\x5a"
    jc_allow1_pos = len(code)
    code += b"\x72\x00"
    jmp_fb1_pos = len(code)
    code += b"\xeb\x00"

    # C1 check: opcode in 576..591 and bit set in C1_MASK (0xF01F)
    check_c1_off = len(code)
    code += b"\x2d" + struct.pack("<I", C1_BASE)
    code += b"\x83\xf8\x0f"
    ja_fb2_pos = len(code)
    code += b"\x77\x00"
    code += b"\x52"
    code += b"\xba" + struct.pack("<I", C1_MASK)
    code += b"\x0f\xa3\xc2"
    code += b"\x5a"
    jc_allow2_pos = len(code)
    code += b"\x72\x00"

    # fallback: jmp fallback_va
    fallback_off = len(code)
    code += b"\xe9" + rel32(adapter_va + fallback_off, fallback_va, 5)

    # allow: mov eax, 1; ret 4
    allow_off = len(code)
    code += b"\xb8\x01\x00\x00\x00\xc2\x04\x00"

    def patch_rel8(pos: int, target_off: int) -> None:
        rel = target_off - (pos + 2)
        if not -128 <= rel <= 127:
            raise ValueError(f"rel8 out of range: {rel}")
        code[pos + 1] = rel & 0xFF

    patch_rel8(je_c1_pos, check_c1_off)
    patch_rel8(jne_fb_pos, fallback_off)
    patch_rel8(ja_fb1_pos, fallback_off)
    patch_rel8(jc_allow1_pos, allow_off)
    patch_rel8(jmp_fb1_pos, fallback_off)
    patch_rel8(ja_fb2_pos, fallback_off)
    patch_rel8(jc_allow2_pos, allow_off)
    assert len(code) == 74
    return bytes(code)


def build_find_actor_stub(stub_va: int, resume_va: int) -> bytes:
    """Assemble the 20-byte FindActor NULL-actor guard stub."""
    code = bytearray()
    code += b"\x85\xc0"                                            # test eax, eax
    code += b"\x0f\x84" + rel32(stub_va + len(code), ACTOR_NULL_EXIT_VA, 6)  # je 0x0329F603
    code += b"\x8b\xc8"                                            # mov ecx, eax
    code += b"\xe8" + rel32(stub_va + len(code), ACTOR_OFFSET_HELPER_VA, 5)  # call 0x03C1BEA0
    code += b"\xe9" + rel32(stub_va + len(code), resume_va, 5)     # jmp resume_va
    assert len(code) == 20
    return bytes(code)


def build_set_peer_mtu_stub(stub_va: int) -> bytes:
    """Assemble the 24-byte SetPeerMTU >= 1472 floor clamp stub."""
    code = bytearray()
    code += b"\x81\xf9\xc0\x05\x00\x00"                            # cmp ecx, 0x5C0 (1472)
    code += b"\x73\x05"                                            # jae +5
    code += b"\xb9\xc0\x05\x00\x00"                                # mov ecx, 0x5C0
    code += b"\x69\xc0\x10\x08\x00\x00"                            # imul eax, eax, 0x810
    code += b"\xe9" + rel32(stub_va + len(code), SITE3_RESUME_VA, 5)  # jmp 0x038FAD6F
    assert len(code) == 24
    return bytes(code)


def patch_bytes(raw_in: bytes, allow_custom: bool = False) -> tuple[bytes, dict]:
    in_sha = sha256_bytes(raw_in)
    if not allow_custom and in_sha not in V219_KNOWN_INPUTS.values():
        raise ValueError(
            f"Input DNF.exe SHA-256 {in_sha} is not a known V219 Pack A/B baseline "
            f"(pass --allow-custom only after verifying PE layout)"
        )

    pe_in = pefile.PE(data=raw_in, fast_load=True)
    imgbase = pe_in.OPTIONAL_HEADER.ImageBase

    # Verify `.rack` executable cave bounds (must lie inside both VirtualSize and SizeOfRawData)
    rack = [s for s in pe_in.sections if s.Name.rstrip(b"\x00") == b".rack"]
    if not rack:
        raise ValueError("Missing .rack executable section")
    rack_sec = rack[0]
    if not (rack_sec.Characteristics & 0x20000000):
        raise ValueError(".rack section is not executable")
    rack_start = imgbase + rack_sec.VirtualAddress
    rack_end_v = rack_start + rack_sec.Misc_VirtualSize
    rack_end_r = rack_start + rack_sec.SizeOfRawData
    if not (rack_start <= RX_ADAPTER_VA and STUB3_VA + 24 <= min(rack_end_v, rack_end_r)):
        raise ValueError(".rack cave range 0x07112840..0x071128F8 exceeds section bounds")

    # Verify original bytes at all 4 hook sites
    rx_call_raw = va_to_raw(pe_in, RX_CALL_SITE_VA)
    expected_rx_call = b"\xe8" + rel32(RX_CALL_SITE_VA, RX_PREV_TARGET_VA, 5)
    if raw_in[rx_call_raw : rx_call_raw + 5] != expected_rx_call:
        raise ValueError(
            f"Unexpected RX call bytes at 0x{RX_CALL_SITE_VA:08x}: "
            f"got {raw_in[rx_call_raw:rx_call_raw+5].hex()}, want {expected_rx_call.hex()}"
        )

    site1_raw = va_to_raw(pe_in, SITE1_VA)
    if raw_in[site1_raw : site1_raw + len(SITE1_ORIG)] != SITE1_ORIG:
        raise ValueError(f"Unexpected bytes at Site1 0x{SITE1_VA:08x}")

    site2_raw = va_to_raw(pe_in, SITE2_VA)
    if raw_in[site2_raw : site2_raw + len(SITE2_ORIG)] != SITE2_ORIG:
        raise ValueError(f"Unexpected bytes at Site2 0x{SITE2_VA:08x}")

    site3_raw = va_to_raw(pe_in, SITE3_VA)
    if raw_in[site3_raw : site3_raw + len(SITE3_ORIG)] != SITE3_ORIG:
        raise ValueError(f"Unexpected bytes at Site3 0x{SITE3_VA:08x}")

    # Verify cave regions are strictly zero-filled
    rx_adapter_raw = va_to_raw(pe_in, RX_ADAPTER_VA)
    stub1_raw = va_to_raw(pe_in, STUB1_VA)
    stub2_raw = va_to_raw(pe_in, STUB2_VA)
    stub3_raw = va_to_raw(pe_in, STUB3_VA)
    for label, off, length in (
        ("RX_ADAPTER", rx_adapter_raw, 74),
        ("STUB1", stub1_raw, 20),
        ("STUB2", stub2_raw, 20),
        ("STUB3", stub3_raw, 24),
    ):
        if any(b != 0 for b in raw_in[off : off + length]):
            raise ValueError(f"Code cave {label} at raw 0x{off:x} is not zero-filled")

    # Assemble all patches
    rx_adapter = build_rx_adapter(RX_ADAPTER_VA, RX_PREV_TARGET_VA)
    stub1 = build_find_actor_stub(STUB1_VA, SITE1_RESUME_VA)
    stub2 = build_find_actor_stub(STUB2_VA, SITE2_RESUME_VA)
    stub3 = build_set_peer_mtu_stub(STUB3_VA)

    patch_rx_call = b"\xe8" + rel32(RX_CALL_SITE_VA, RX_ADAPTER_VA, 5)
    patch_site1 = b"\xe9" + rel32(SITE1_VA, STUB1_VA, 5) + b"\x90\x90"
    patch_site2 = b"\xe9" + rel32(SITE2_VA, STUB2_VA, 5) + b"\x90\x90"
    patch_site3 = b"\xe9" + rel32(SITE3_VA, STUB3_VA, 5) + b"\x90"

    raw_out = bytearray(raw_in)
    edits = [
        (rx_call_raw, patch_rx_call),
        (site1_raw, patch_site1),
        (site2_raw, patch_site2),
        (site3_raw, patch_site3),
        (rx_adapter_raw, rx_adapter),
        (stub1_raw, stub1),
        (stub2_raw, stub2),
        (stub3_raw, stub3),
    ]
    allowed = set()
    for off, payload in edits:
        raw_out[off : off + len(payload)] = payload
        allowed.update(range(off, off + len(payload)))

    pe_out = pefile.PE(data=bytes(raw_out), fast_load=True)
    new_checksum = pe_out.generate_checksum()
    csum_off = pe_out.OPTIONAL_HEADER.get_field_absolute_offset("CheckSum")
    raw_out[csum_off : csum_off + 4] = struct.pack("<I", new_checksum)
    allowed.update(range(csum_off, csum_off + 4))

    out_bytes = bytes(raw_out)
    changed = [i for i in range(len(raw_in)) if raw_in[i] != out_bytes[i]]
    unauthorized = set(changed) - allowed
    if unauthorized:
        raise ValueError(f"Unauthorized byte edits outside declared ranges: {len(unauthorized)}")

    meta = {
        "input_sha256": in_sha,
        "output_sha256": sha256_bytes(out_bytes),
        "size": len(out_bytes),
        "changed_bytes": len(changed),
        "checksum": f"0x{new_checksum:08x}",
        "allowed_ranges": [
            (off, len(payload)) for off, payload in edits
        ] + [(csum_off, 4)],
    }
    return out_bytes, meta


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--input", required=True, type=Path, help="Path to V219 DNF.exe")
    parser.add_argument("--output", type=Path, help="Path to write V220 DNF.exe")
    parser.add_argument("--allow-custom", action="store_true", help="Allow non-V219 input SHA-256")
    parser.add_argument("--dry-run", action="store_true", help="Verify without writing output")
    args = parser.parse_args()

    out_bytes, meta = patch_bytes(args.input.read_bytes(), allow_custom=args.allow_custom)
    print(f"Input   SHA-256: {meta['input_sha256']} ({meta['size']} bytes)")
    print(f"Patched SHA-256: {meta['output_sha256']} ({meta['size']} bytes)")
    print(f"Changed bytes:   {meta['changed_bytes']} (0 unauthorized), PE CheckSum={meta['checksum']}")

    if args.dry_run:
        print("DRY_RUN_OK")
        return 0
    if not args.output:
        raise SystemExit("--output is required unless --dry-run is set")
    if args.input.resolve() == args.output.resolve():
        raise SystemExit("Refusing to overwrite --input in place")
    args.output.parent.mkdir(parents=True, exist_ok=True)
    args.output.write_bytes(out_bytes)
    print(f"WROTE: {args.output}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
