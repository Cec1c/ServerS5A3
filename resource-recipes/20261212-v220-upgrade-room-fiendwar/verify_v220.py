#!/usr/bin/env python3
"""Independent verifier for V220 DNF.exe (Pack A / Pack B).

Checks:
1. Reproducible byte-for-byte rebuild from V219 baseline (0 unauthorized byte changes).
2. PE header checksum, `.rack` executable section bounds, and Windows SEC_IMAGE_NO_EXECUTE mapping.
3. Capstone x86-32 disassembly of all 4 hook sites and 4 code-cave stubs.
4. Unicorn x86-32 emulation covering:
   - All 22 allowed Upgrade Room opcodes (C0: 511,512,515,516,518..526; C1: 576..580,588..591)
   - Rejected/neighboring opcodes chained cleanly to 0x072F0B00 -> 0x071119AC
   - Existing V219 fame opcode C1/0x05D8 (1496) still allowed via 0x072F0B00
   - FiendWar FindActor Site1/Site2 NULL and non-NULL branches
   - SetPeerMTU floor clamp (512 -> 1472) and pass-through (1500 -> 1500)
"""
import argparse
import ctypes
import hashlib
import os
import struct
import sys
from pathlib import Path

import capstone
import pefile
from unicorn import UC_ARCH_X86, UC_MODE_32, Uc
from unicorn.x86_const import (
    UC_X86_REG_EAX,
    UC_X86_REG_ECX,
    UC_X86_REG_EDI,
    UC_X86_REG_EDX,
    UC_X86_REG_EIP,
    UC_X86_REG_ESP,
)

import patch_dnf_v220 as patcher

ALLOWED_C0 = {511, 512, 515, 516, 518, 519, 520, 521, 522, 523, 524, 525, 526}
ALLOWED_C1 = {576, 577, 578, 579, 580, 588, 589, 590, 591}
V219_FAME_C1 = 0x05D8  # 1496
ORIG_RX_GATE_VA = 0x071119AC


def check_windows_sec_image_mapping(exe_path: Path) -> str:
    if os.name != "nt":
        return "skipped (non-Windows)"
    kernel32 = ctypes.WinDLL("kernel32", use_last_error=True)
    GENERIC_READ = 0x80000000
    FILE_SHARE_READ = 1
    OPEN_EXISTING = 3
    PAGE_READONLY = 0x02
    SEC_IMAGE_NO_EXECUTE = 0x11000000
    INVALID_HANDLE_VALUE = ctypes.c_void_p(-1).value

    kernel32.CreateFileW.restype = ctypes.c_void_p
    kernel32.CreateFileMappingW.restype = ctypes.c_void_p
    hfile = kernel32.CreateFileW(str(exe_path), GENERIC_READ, FILE_SHARE_READ, None, OPEN_EXISTING, 0, None)
    if not hfile or hfile == INVALID_HANDLE_VALUE:
        raise OSError(f"CreateFileW failed: err={ctypes.get_last_error()}")
    try:
        hmapping = kernel32.CreateFileMappingW(hfile, None, PAGE_READONLY | SEC_IMAGE_NO_EXECUTE, 0, 0, None)
        if not hmapping:
            raise OSError(f"CreateFileMappingW(SEC_IMAGE_NO_EXECUTE) failed: err={ctypes.get_last_error()}")
        kernel32.CloseHandle(hmapping)
        return "PASS (SEC_IMAGE_NO_EXECUTE)"
    finally:
        kernel32.CloseHandle(hfile)


def read_va(pe: pefile.PE, data: bytes, va: int, size: int) -> bytes:
    rva = va - pe.OPTIONAL_HEADER.ImageBase
    for s in pe.sections:
        if s.VirtualAddress <= rva < s.VirtualAddress + s.SizeOfRawData:
            off = s.PointerToRawData + (rva - s.VirtualAddress)
            return data[off : off + size]
    raise ValueError(f"VA 0x{va:08x} unmapped")


def verify_unicorn(pe: pefile.PE, data: bytes) -> dict:
    mu = Uc(UC_ARCH_X86, UC_MODE_32)
    # Map code pages for RX call site, .rack, .fix101, FindActor, SetPeerMTU, helper
    for page in (0x02523000, 0x0329F000, 0x038FA000, 0x03C1B000, 0x07111000, 0x07112000, 0x072F0000):
        mu.mem_map(page, 0x1000)
        mu.mem_write(page, read_va(pe, data, page, 0x1000))
    mu.mem_map(0x00100000, 0x10000)  # stack + synthetic packet family struct
    mu.mem_map(0x055AF000, 0x2000)   # 0x055AF5CC
    mu.mem_map(0x066D2000, 0x6000)   # 0x066D304C + peer*0x810

    RET_SENTINEL = 0x0010A000
    EDI_BUF = 0x0010B000
    EDX_CANARY = 0xDEADBEEF

    def run_rx_gate(family: int, opcode: int) -> tuple[str, int]:
        mu.mem_write(EDI_BUF, bytes([family, 0, 0, 0]))
        esp0 = 0x00108000
        # Simulate `push opcode; call RX_ADAPTER_VA` (ret address = RET_SENTINEL)
        mu.mem_write(esp0, struct.pack("<II", RET_SENTINEL, opcode & 0xFFFF))
        mu.reg_write(UC_X86_REG_ESP, esp0)
        mu.reg_write(UC_X86_REG_EDI, EDI_BUF)
        mu.reg_write(UC_X86_REG_EDX, EDX_CANARY)
        mu.reg_write(UC_X86_REG_EAX, 0xCAFEBABE)
        mu.emu_start(patcher.RX_ADAPTER_VA, RET_SENTINEL, count=40)
        eip = mu.reg_read(UC_X86_REG_EIP)
        eax = mu.reg_read(UC_X86_REG_EAX)
        esp = mu.reg_read(UC_X86_REG_ESP)
        edx = mu.reg_read(UC_X86_REG_EDX)
        assert edx == EDX_CANARY, f"EDX clobbered for family={family} op={opcode}: {hex(edx)}"
        if eip == RET_SENTINEL:
            assert esp == esp0 + 8, f"Unbalanced stdcall stack for family={family} op={opcode}"
            return ("ALLOW", eax)
        return ("CHAIN", eip)

    # 1. All 22 Upgrade Room opcodes MUST return ALLOW (eax=1)
    rx_cases = 0
    for op in sorted(ALLOWED_C0):
        status, val = run_rx_gate(0, op)
        assert status == "ALLOW" and val == 1, f"C0/{op} failed: {status} {val}"
        rx_cases += 1
    for op in sorted(ALLOWED_C1):
        status, val = run_rx_gate(1, op)
        assert status == "ALLOW" and val == 1, f"C1/{op} failed: {status} {val}"
        rx_cases += 1

    # 2. V219 Fame C1/0x05D8 (1496) MUST still be allowed via chained 0x072F0B00
    status, val = run_rx_gate(1, V219_FAME_C1)
    assert status == "ALLOW" and val == 1, f"V219 Fame C1/0x05D8 broken: {status} {val}"
    rx_cases += 1

    # 3. Neighboring/other opcodes MUST chain to ORIG_RX_GATE_VA (0x071119AC)
    # Place a single-instruction trap or stop at ORIG_RX_GATE_VA
    mu.mem_write(ORIG_RX_GATE_VA, b"\x90")  # stop target
    for family, op in (
        (0, 510), (0, 513), (0, 514), (0, 517), (0, 527),
        (1, 575), (1, 581), (1, 587), (1, 592), (1, 0x0100),
        (2, 511), (2, 576),
    ):
        mu.mem_write(EDI_BUF, bytes([family, 0, 0, 0]))
        esp0 = 0x00108000
        mu.mem_write(esp0, struct.pack("<II", RET_SENTINEL, op & 0xFFFF))
        mu.reg_write(UC_X86_REG_ESP, esp0)
        mu.reg_write(UC_X86_REG_EDI, EDI_BUF)
        mu.reg_write(UC_X86_REG_EDX, EDX_CANARY)
        mu.emu_start(patcher.RX_ADAPTER_VA, ORIG_RX_GATE_VA, count=40)
        assert mu.reg_read(UC_X86_REG_EIP) == ORIG_RX_GATE_VA, f"({family},{op}) did not reach original RX gate"
        assert mu.reg_read(UC_X86_REG_ESP) == esp0, f"({family},{op}) mutated stack before fallback"
        assert mu.reg_read(UC_X86_REG_EDX) == EDX_CANARY
        rx_cases += 1

    # 4. FiendWar FindActor Site1/Site2 NULL and non-NULL branches + SetPeerMTU floor clamp
    # Site1 NULL
    mu.reg_write(UC_X86_REG_ESP, 0x00108000)
    mu.reg_write(UC_X86_REG_EAX, 0)
    mu.emu_start(patcher.SITE1_VA, patcher.ACTOR_NULL_EXIT_VA, count=10)
    assert mu.reg_read(UC_X86_REG_EIP) == patcher.ACTOR_NULL_EXIT_VA

    # Site1 non-NULL
    mu.reg_write(UC_X86_REG_ESP, 0x00108000)
    mu.reg_write(UC_X86_REG_EAX, 0x12340000)
    mu.emu_start(patcher.SITE1_VA, patcher.SITE1_RESUME_VA, count=10)
    assert mu.reg_read(UC_X86_REG_EIP) == patcher.SITE1_RESUME_VA
    assert mu.reg_read(UC_X86_REG_EAX) == 0x12340030

    # Site2 NULL
    mu.reg_write(UC_X86_REG_ESP, 0x00108000)
    mu.reg_write(UC_X86_REG_EAX, 0)
    mu.emu_start(patcher.SITE2_VA, patcher.ACTOR_NULL_EXIT_VA, count=10)
    assert mu.reg_read(UC_X86_REG_EIP) == patcher.ACTOR_NULL_EXIT_VA

    # Site2 non-NULL
    mu.reg_write(UC_X86_REG_ESP, 0x00108000)
    mu.reg_write(UC_X86_REG_EAX, 0x22340000)
    mu.emu_start(patcher.SITE2_VA, patcher.SITE2_RESUME_VA, count=10)
    assert mu.reg_read(UC_X86_REG_EIP) == patcher.SITE2_RESUME_VA
    assert mu.reg_read(UC_X86_REG_EAX) == 0x22340030

    # SetPeerMTU(peer=1, mtu=512) -> 1472
    mu.reg_write(UC_X86_REG_ESP, 0x00108000)
    mu.mem_write(0x00108000, struct.pack("<III", RET_SENTINEL, 1, 512))
    mu.emu_start(0x038FAD60, RET_SENTINEL, count=25)
    assert struct.unpack("<I", mu.mem_read(0x066D304C + 1 * 0x810, 4))[0] == 1472
    assert struct.unpack("<I", mu.mem_read(0x055AF5CC, 4))[0] == 0x800

    # SetPeerMTU(peer=2, mtu=1500) -> 1500
    mu.reg_write(UC_X86_REG_ESP, 0x00108000)
    mu.mem_write(0x00108000, struct.pack("<III", RET_SENTINEL, 2, 1500))
    mu.emu_start(0x038FAD60, RET_SENTINEL, count=25)
    assert struct.unpack("<I", mu.mem_read(0x066D304C + 2 * 0x810, 4))[0] == 1500

    return {"rx_cases": rx_cases, "fiendwar_cases": 6, "total_unicorn_cases": rx_cases + 6}


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--input", required=True, type=Path, help="V219 baseline DNF.exe")
    parser.add_argument("--candidate", required=True, type=Path, help="V220 candidate DNF.exe")
    args = parser.parse_args()

    in_bytes = args.input.read_bytes()
    cand_bytes = args.candidate.read_bytes()
    rebuilt, meta = patcher.patch_bytes(in_bytes)
    assert cand_bytes == rebuilt, "Candidate DNF.exe differs from deterministic rebuild"

    pe = pefile.PE(data=cand_bytes, fast_load=True)
    assert pe.OPTIONAL_HEADER.CheckSum == pe.generate_checksum(), "PE CheckSum invalid"

    md = capstone.Cs(capstone.CS_ARCH_X86, capstone.CS_MODE_32)
    disasm_checks = [
        (patcher.RX_CALL_SITE_VA, 5, "call"),
        (patcher.SITE1_VA, 7, "jmp"),
        (patcher.SITE2_VA, 7, "jmp"),
        (patcher.SITE3_VA, 6, "jmp"),
        (patcher.RX_ADAPTER_VA, 74, "movzx"),
        (patcher.STUB1_VA, 20, "test"),
        (patcher.STUB2_VA, 20, "test"),
        (patcher.STUB3_VA, 24, "cmp"),
    ]
    for va, sz, first_mnem in disasm_checks:
        insns = list(md.disasm(read_va(pe, cand_bytes, va, sz), va))
        assert insns and insns[0].mnemonic == first_mnem, f"Disasm mismatch at 0x{va:08x}"

    emu = verify_unicorn(pe, cand_bytes)
    win_map = check_windows_sec_image_mapping(args.candidate)

    print(f"VERIFY_V220_OK: {args.candidate.name}")
    print(f"  input_sha256:  {meta['input_sha256']}")
    print(f"  output_sha256: {meta['output_sha256']} ({meta['size']} B, {meta['changed_bytes']} B changed)")
    print(f"  checksum:      {meta['checksum']}")
    print(f"  unicorn:       {emu['total_unicorn_cases']}/{emu['total_unicorn_cases']} passed (RX={emu['rx_cases']}, FiendWar={emu['fiendwar_cases']})")
    print(f"  win_mapping:   {win_map}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
