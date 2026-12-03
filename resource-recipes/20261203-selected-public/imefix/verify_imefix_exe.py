#!/usr/bin/env python3
"""Static + Unicorn x86 emulation verification for the ImeFix candidate EXE."""

import argparse
import json
import pathlib
import struct

from build_imefix_exe import executable_offset, receipt_original_wndproc

import pefile
from capstone import Cs, CS_ARCH_X86, CS_MODE_32
from unicorn import Uc, UC_ARCH_X86, UC_MODE_32, UC_HOOK_CODE
from unicorn.x86_const import (
    UC_X86_REG_EAX,
    UC_X86_REG_EBX,
    UC_X86_REG_ECX,
    UC_X86_REG_EDX,
    UC_X86_REG_EBP,
    UC_X86_REG_ESP,
    UC_X86_REG_ESI,
    UC_X86_REG_EDI,
    UC_X86_REG_EIP,
)


def verify_static(exe_path: pathlib.Path, receipt: dict) -> None:
    raw = exe_path.read_bytes()
    pe = pefile.PE(data=raw, fast_load=True)
    assert pe.verify_checksum(), "PE CheckSum mismatch!"
    ib = pe.OPTIONAL_HEADER.ImageBase
    executable_offset(raw, pe, receipt_original_wndproc(receipt))

    md = Cs(CS_ARCH_X86, CS_MODE_32)
    checks = [
        ("WndProc", 0x023E1850, int(receipt["symbols"]["_ImeFixWndProc@16"], 16)),
        ("CEdit::Process", 0x0385B7E0, int(receipt["symbols"]["_HookSingleEditProcess"], 16)),
        ("CMultiLineEdit::Process", 0x0385E8B0, int(receipt["symbols"]["_HookMultiEditProcess"], 16)),
        ("CControl::~CControl", 0x038285A0, int(receipt["symbols"]["_HookControlDestroy"], 16)),
    ]
    for label, va, expected_tgt in checks:
        off = pe.get_offset_from_rva(va - ib)
        ins = next(md.disasm(raw[off : off + 16], va))
        assert ins.mnemonic == "jmp" and int(ins.op_str, 16) == expected_tgt, (
            f"{label} @ 0x{va:08X}: got {ins.mnemonic} {ins.op_str}, expected jmp 0x{expected_tgt:08X}"
        )
        print(f"[STATIC OK] {label:24s} 0x{va:08X}: {ins.mnemonic} {ins.op_str}")


def run_unicorn_tests(exe_path: pathlib.Path, receipt: dict) -> None:
    raw = exe_path.read_bytes()
    pe = pefile.PE(data=raw, fast_load=True)
    ib = pe.OPTIONAL_HEADER.ImageBase
    cave_va = int(receipt["cave_va"], 16)
    carrier_size = int(receipt["carrier_size"])
    carrier_off = pe.get_offset_from_rva(cave_va - ib)
    carrier_bytes = raw[carrier_off : carrier_off + carrier_size]
    original_wndproc = receipt_original_wndproc(receipt)

    syms = {k: int(v, 16) for k, v in receipt["symbols"].items()}
    wndproc_va = syms["_ImeFixWndProc@16"]
    hook_single_va = syms["_HookSingleEditProcess"]
    hook_dtor_va = syms["_HookControlDestroy"]

    mu = Uc(UC_ARCH_X86, UC_MODE_32)
    regions = [
        (0x03828000, 0x2000),  # CControl::~CControl stub target
        (0x0385B000, 0x7000),  # CEdit::Process / CMultiLineEdit / Ime helpers + ImeMessageDispatch
        (0x055AD000, 0x2000),  # FocusedControlId
        (0x05671000, 0x2000),  # CustomUiFlagPtr
        (0x0568D000, 0x2000),  # ImeStateObject
        (0x0657E000, 0x2000),  # ImeCompositionBuffer / ImeResultBuffer
        (0x06590000, 0x2000),  # Ime flags / cursor / candidate count
        (0x06E84000, 0x4000),  # IAT slots
        (0x072E5000, 0x10000), # .fix101 carrier and compatible original chain
        (0x072FC000, 0x2000),  # .fxstate
        (0x08000000, 0x4000),  # Fake API stubs + return sentinel
        (0x09000000, 0x4000),  # Fake heap objects (editor, custom ui)
        (0x0A000000, 0x10000), # Stack
    ]
    if not any(base <= original_wndproc < base + size for base, size in regions):
        regions.append((original_wndproc & ~0xFFF, 0x1000))
    for base, sz in regions:
        mu.mem_map(base, sz)

    mu.mem_write(cave_va, carrier_bytes)

    SENTINEL_RET = 0x08000F00
    STUBS = {
        "OrigWndProc":       original_wndproc,
        "ImeDispatch":       0x03860EE0,
        "ImeHideCandidate":  0x0385F970,
        "SetImeCapture":     0x0385FB10,
        "SingleEditCont":    0x0385B7E5,
        "ControlDtorCont":   0x038285A5,
        "ImmGetContext":     0x08000100,
        "ImmReleaseContext": 0x08000110,
        "ImmGetCompStrW":    0x08000120,
        "ImmNotifyIME":      0x08000130,
        "ImmGetDefaultWnd":  0x08000140,
        "SendMessageW":      0x08000150,
        "IsWindow":          0x08000160,
        "InvalidateRect":    0x08000170,
    }
    iat_map = {
        0x06E84758: STUBS["ImmReleaseContext"],
        0x06E8475C: STUBS["ImmGetContext"],
        0x06E84760: STUBS["ImmGetCompStrW"],
        0x06E84778: STUBS["ImmNotifyIME"],
        0x06E84788: STUBS["ImmGetDefaultWnd"],
        0x06E8669C: STUBS["SendMessageW"],
        0x06E86720: STUBS["IsWindow"],
        0x06E8674C: STUBS["InvalidateRect"],
    }
    for iat_va, fn_va in iat_map.items():
        mu.mem_write(iat_va, struct.pack("<I", fn_va))

    for va in STUBS.values():
        mu.mem_write(va, b"\x90")
    mu.mem_write(SENTINEL_RET, b"\x90")

    sim = {
        "events": [],
        "imm_result_bytes": 0,
        "imm_comp_bytes": 0,
        "compat_emit_char_on_result": False,
        "orig_sets_enter_flag": False,
    }

    def pop_stdcall(uc, n_args, ret_val=0):
        esp = uc.reg_read(UC_X86_REG_ESP)
        ret_addr = struct.unpack("<I", uc.mem_read(esp, 4))[0]
        args = [struct.unpack("<I", uc.mem_read(esp + 4 + 4 * i, 4))[0] for i in range(n_args)]
        uc.reg_write(UC_X86_REG_ESP, esp + 4 + 4 * n_args)
        uc.reg_write(UC_X86_REG_EAX, ret_val & 0xFFFFFFFF)
        uc.reg_write(UC_X86_REG_EIP, ret_addr)
        return args

    def pop_cdecl(uc, n_args, ret_val=0):
        esp = uc.reg_read(UC_X86_REG_ESP)
        ret_addr = struct.unpack("<I", uc.mem_read(esp, 4))[0]
        args = [struct.unpack("<I", uc.mem_read(esp + 4 + 4 * i, 4))[0] for i in range(n_args)]
        uc.reg_write(UC_X86_REG_ESP, esp + 4)
        uc.reg_write(UC_X86_REG_EAX, ret_val & 0xFFFFFFFF)
        uc.reg_write(UC_X86_REG_EIP, ret_addr)
        return args

    def hook_code(uc, addr, size, user_data):
        if addr == SENTINEL_RET:
            uc.emu_stop()
            return
        if addr == STUBS["OrigWndProc"]:
            hwnd, msg, wp, lp = pop_stdcall(uc, 4, 0)
            sim["events"].append(("OrigWndProc", msg, wp, lp))
            if msg == 0x010F and (lp & 0x0800):
                if sim["imm_result_bytes"] > 0:
                    uc.mem_write(0x0657EC30, "测".encode("utf-16le") + b"\x00\x00")
                    uc.mem_write(0x0659063D, b"\x01")
            elif msg == 0x010E:
                uc.mem_write(0x0657EC30, b"\x00\x00\x00\x00")
                uc.mem_write(0x0659063B, b"\x00")
                uc.mem_write(0x0659063D, b"\x00")
            elif msg == 0x0102 and wp == 0x0D and sim["orig_sets_enter_flag"]:
                uc.mem_write(0x06590638, b"\x01")
            return
        if addr == STUBS["ImeDispatch"]:
            msg, wp, lp = pop_stdcall(uc, 3, 0)
            sim["events"].append(("ImeDispatch", msg, wp, lp))
            if msg == 0x0102 and wp == 0x0D:
                cs = struct.unpack("<I", uc.mem_read(0x0659069C, 4))[0]
                ce = struct.unpack("<I", uc.mem_read(0x065906A0, 4))[0]
                if cs == ce:
                    uc.mem_write(0x06590638, b"\x01")
            elif msg == 0x010E:
                uc.mem_write(0x0657EC30, b"\x00\x00\x00\x00")
                uc.mem_write(0x0659063B, b"\x00")
            elif msg == 0x0282 and wp == 0x0004:
                uc.mem_write(0x0659064C, struct.pack("<I", 0))
            return
        if addr == STUBS["ImeHideCandidate"]:
            x, y = pop_stdcall(uc, 2, 1)
            sim["events"].append(("ImeHideCandidate", struct.unpack("<i", struct.pack("<I", x))[0], struct.unpack("<i", struct.pack("<I", y))[0]))
            return
        if addr == STUBS["SetImeCapture"]:
            (val,) = pop_cdecl(uc, 1, 0)
            uc.mem_write(0x0659063E, bytes([val & 0xFF]))
            sim["events"].append(("SetImeCapture", val & 0xFF))
            return
        if addr == STUBS["SingleEditCont"]:
            ecx = uc.reg_read(UC_X86_REG_ECX)
            ebp = uc.reg_read(UC_X86_REG_EBP)
            saved_ebp, ret_addr = struct.unpack("<II", uc.mem_read(ebp, 8))
            uc.reg_write(UC_X86_REG_EBP, saved_ebp)
            uc.reg_write(UC_X86_REG_ESP, ebp + 8)
            uc.reg_write(UC_X86_REG_EIP, ret_addr)
            has_txt = struct.unpack("<H", uc.mem_read(0x0657EC30, 2))[0] != 0
            enter = uc.mem_read(0x06590638, 1)[0]
            if has_txt:
                uc.mem_write(0x0657EC30, b"\x00\x00\x00\x00")
            if enter:
                uc.mem_write(0x06590638, b"\x00")
            sim["events"].append(("SingleEditProcess", ecx, has_txt, enter))
            return
        if addr == STUBS["ControlDtorCont"]:
            ecx = uc.reg_read(UC_X86_REG_ECX)
            ebp = uc.reg_read(UC_X86_REG_EBP)
            saved_ebp, ret_addr = struct.unpack("<II", uc.mem_read(ebp, 8))
            uc.reg_write(UC_X86_REG_EBP, saved_ebp)
            uc.reg_write(UC_X86_REG_ESP, ebp + 8)
            uc.reg_write(UC_X86_REG_EIP, ret_addr)
            sim["events"].append(("ControlDtor", ecx))
            return
        if addr == STUBS["ImmGetContext"]:
            pop_stdcall(uc, 1, 0x1111)
            return
        if addr == STUBS["ImmReleaseContext"]:
            pop_stdcall(uc, 2, 1)
            return
        if addr == STUBS["ImmGetCompStrW"]:
            himc, idx, buf, blen = pop_stdcall(uc, 4, 0)
            rv = sim["imm_result_bytes"] if idx == 0x0800 else sim["imm_comp_bytes"]
            uc.reg_write(UC_X86_REG_EAX, rv)
            return
        if addr == STUBS["ImmNotifyIME"]:
            himc, act, idx, val = pop_stdcall(uc, 4, 1)
            sim["events"].append(("ImmNotifyIME", act, idx))
            return
        if addr == STUBS["ImmGetDefaultWnd"]:
            pop_stdcall(uc, 1, 0x2222)
            return
        if addr == STUBS["SendMessageW"]:
            hwnd, msg, wp, lp = pop_stdcall(uc, 4, 0)
            sim["events"].append(("SendMessageW", hwnd, msg, wp, lp))
            return
        if addr == STUBS["IsWindow"]:
            pop_stdcall(uc, 1, 1)
            return
        if addr == STUBS["InvalidateRect"]:
            pop_stdcall(uc, 3, 1)
            return

    mu.hook_add(UC_HOOK_CODE, hook_code)

    def call_wndproc(hwnd, msg, wp, lp):
        esp = 0x0A008000
        mu.mem_write(esp, struct.pack("<IIIII", SENTINEL_RET, hwnd, msg, wp, lp & 0xFFFFFFFF))
        mu.reg_write(UC_X86_REG_ESP, esp)
        mu.reg_write(UC_X86_REG_EBP, 0x0A009000)
        mu.emu_start(wndproc_va, SENTINEL_RET)
        assert mu.reg_read(UC_X86_REG_ESP) == esp + 20, "WndProc stack imbalance!"
        return mu.reg_read(UC_X86_REG_EAX)

    def call_thiscall0(fn_va, this_ptr):
        esp = 0x0A008000
        mu.mem_write(esp, struct.pack("<I", SENTINEL_RET))
        mu.reg_write(UC_X86_REG_ESP, esp)
        mu.reg_write(UC_X86_REG_EBP, 0x0A009000)
        mu.reg_write(UC_X86_REG_ECX, this_ptr)
        mu.reg_write(UC_X86_REG_EBX, 0x12345678)
        mu.reg_write(UC_X86_REG_ESI, 0x23456789)
        mu.reg_write(UC_X86_REG_EDI, 0x3456789A)
        mu.emu_start(fn_va, SENTINEL_RET)
        assert mu.reg_read(UC_X86_REG_ESP) == esp + 4, "thiscall stack imbalance!"
        assert mu.reg_read(UC_X86_REG_EBX) == 0x12345678
        assert mu.reg_read(UC_X86_REG_ESI) == 0x23456789
        assert mu.reg_read(UC_X86_REG_EDI) == 0x3456789A

    # === TEST 1: Editor tracking & destructor clearing ===
    EDITOR = 0x09000100
    mu.mem_write(0x055ADB00, struct.pack("<I", 77))
    mu.mem_write(EDITOR + 0x10C, struct.pack("<I", 77))
    mu.mem_write(EDITOR + 0x60, b"\x01\x01")
    call_thiscall0(hook_single_va, EDITOR)
    tracked_ptr, tracked_id, tracked_kind = struct.unpack("<III", mu.mem_read(0x072FCE00, 12))
    assert (tracked_ptr, tracked_id, tracked_kind) == (EDITOR, 77, 1), f"Bad track: {(tracked_ptr, tracked_id, tracked_kind)}"
    call_thiscall0(hook_dtor_va, EDITOR)
    tracked_ptr, tracked_id, tracked_kind = struct.unpack("<III", mu.mem_read(0x072FCE00, 12))
    assert (tracked_ptr, tracked_id, tracked_kind) == (0, 0, 0), "Destructor did not clear activeEditor!"
    print("[UNICORN OK] Test 1: CEdit focus tracking & CControl::~CControl safe clear")

    call_thiscall0(hook_single_va, EDITOR)
    sim["events"].clear()

    # === TEST 2: TSF result-only commit + deferred END + Enter repair ===
    mu.mem_write(0x0659063E, b"\x01")
    mu.mem_write(0x0659063B, b"\x01")
    mu.mem_write(0x0659064C, struct.pack("<I", 5))
    mu.mem_write(0x0659069C, struct.pack("<II", 0, 4))
    sim["imm_result_bytes"] = 2
    sim["imm_comp_bytes"] = 0
    sim["orig_sets_enter_flag"] = False

    call_wndproc(0x1001, 0x010D, 0, 0)
    call_wndproc(0x1001, 0x010F, 0, 0x0800)
    assert any(e[0] == "SingleEditProcess" and e[2] is True for e in sim["events"]), f"Result not flushed: {sim['events']}"

    sim["events"].clear()
    call_wndproc(0x1001, 0x010E, 0, 0)
    assert not any(e[0] == "OrigWndProc" and e[1] == 0x010E for e in sim["events"]), "END not deferred!"
    assert any(e[0] == "ImeDispatch" and e[1] == 0x010E for e in sim["events"]), "Native END not dispatched!"
    assert any(e[0] == "ImeHideCandidate" and e[1] == -1000 for e in sim["events"]), "Candidate not hidden!"
    assert struct.unpack("<I", mu.mem_read(0x0659064C, 4))[0] == 0, "CandidateCount not cleared!"

    sim["events"].clear()
    call_wndproc(0x1001, 0x0100, 0x0D, 0)
    cs, ce = struct.unpack("<II", mu.mem_read(0x0659069C, 8))
    assert cs == 4 and ce == 4, f"Cursor not aligned for Return: {cs}/{ce}"
    assert any(e[0] == "ImeDispatch" and e[1] == 0x0102 and e[2] == 0x0D for e in sim["events"]), f"Native Enter fallback missed: {sim['events']}"
    assert any(e[0] == "SingleEditProcess" and e[3] == 1 for e in sim["events"]), f"Editor did not see EnterFlag=1: {sim['events']}"
    assert any(e[0] == "SetImeCapture" and e[1] == 0 for e in sim["events"]), f"Capture not reset: {sim['events']}"

    sim["events"].clear()
    call_wndproc(0x1001, 0x0102, 0x0D, 0)
    assert len(sim["events"]) == 0, f"Duplicate WM_CHAR(13) was not suppressed: {sim['events']}"
    print("[UNICORN OK] Test 2: TSF result-only commit -> candidate retire -> synchronous Enter repair")

    # === TEST 3: .cftext custom UI path coexistence (passthrough) ===
    sim["events"].clear()
    mu.mem_write(0x0659063E, b"\x00")
    mu.mem_write(0x09000500 + 4, struct.pack("<I", 1))
    mu.mem_write(0x056711E8, struct.pack("<I", 0x09000500))
    mu.mem_write(0x06590658, struct.pack("<I", 0x09000600))
    call_wndproc(0x1001, 0x010F, 0, 0x0800)
    assert sim["events"] == [("OrigWndProc", 0x010F, 0, 0x0800)], f".cftext passthrough broken: {sim['events']}"
    print("[UNICORN OK] Test 3: .cftext (0x07147A40) custom UI path passes through untouched")

    # === TEST 4: Enter NOT hijacked when focus left edit box ===
    mu.mem_write(0x056711E8, struct.pack("<I", 0))
    mu.mem_write(0x0659063E, b"\x01")
    call_wndproc(0x1001, 0x010D, 0, 0)
    call_wndproc(0x1001, 0x010F, 0, 0x0800)
    call_wndproc(0x1001, 0x010E, 0, 0)
    mu.mem_write(0x055ADB00, struct.pack("<I", 999))
    sim["events"].clear()
    call_wndproc(0x1001, 0x0100, 0x0D, 0)
    assert sim["events"] == [("OrigWndProc", 0x0100, 0x0D, 0)], f"Unfocused Enter hijacked: {sim['events']}"
    print("[UNICORN OK] Test 4: Unfocused Enter passes through normally without hijacking")

    # === TEST 5: Holding skill key in combat AFTER sending a chat message ===
    mu.mem_write(0x055ADB00, struct.pack("<I", 77))
    mu.mem_write(0x0659063E, b"\x00")
    sim["imm_result_bytes"] = 0
    sim["imm_comp_bytes"] = 0
    st_before = struct.unpack_from("<8I", mu.mem_read(0x072FCE00, 0x38), 24)
    sim["events"].clear()
    for _ in range(20):
        mu.mem_write(0x0659063B, b"\x01")
        call_wndproc(0x1001, 0x010D, 0, 0)
        call_wndproc(0x1001, 0x010F, 0, 0x0008)
        call_wndproc(0x1001, 0x010E, 0, 0)
    st_after = struct.unpack_from("<8I", mu.mem_read(0x072FCE00, 0x38), 24)
    assert st_after[0] == st_before[0], f"cntStartComp incremented in combat: {st_before[0]} -> {st_after[0]}"
    assert st_after[4] == st_before[4], f"cntCandidateClosed incremented in combat: {st_before[4]} -> {st_after[4]}"
    assert not any(e[0] in ("SendMessageW", "ImmNotifyIME", "ImeHideCandidate") for e in sim["events"]), (
        f"Heavy IME UI calls ran in combat: {sim['events']}"
    )
    print("[UNICORN OK] Test 5: Post-chat combat skill-key hold (id=77 still set, capture=0) has zero IME UI overhead")


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--candidate", required=True, type=pathlib.Path, help="Patched candidate DNF.exe")
    parser.add_argument("--receipt", required=True, type=pathlib.Path, help="build_imefix_exe.py receipt JSON")
    args = parser.parse_args()

    exe_path = args.candidate.resolve(strict=True)
    receipt = json.loads(args.receipt.resolve(strict=True).read_text(encoding="utf-8"))
    verify_static(exe_path, receipt)
    run_unicorn_tests(exe_path, receipt)
    print("ALL VERIFICATION CHECKS PASSED!")


if __name__ == "__main__":
    main()
