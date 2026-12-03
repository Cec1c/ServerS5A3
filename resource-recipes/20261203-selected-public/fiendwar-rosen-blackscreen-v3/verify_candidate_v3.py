"""Exhaustive offline verifier for pure D3D9 Fiend War Rosen black-screen candidate v3."""

from pathlib import Path
import argparse
import hashlib
import json
import struct

import pefile
from capstone import Cs, CS_ARCH_X86, CS_MODE_32
from unicorn import Uc, UC_ARCH_X86, UC_MODE_32, UC_HOOK_CODE
from unicorn.x86_const import (
    UC_X86_REG_EAX, UC_X86_REG_EBX, UC_X86_REG_ECX, UC_X86_REG_EDX,
    UC_X86_REG_ESI, UC_X86_REG_EDI, UC_X86_REG_EBP, UC_X86_REG_ESP,
    UC_X86_REG_EIP,
)

import build_candidate_v3 as bc

VA_D3D_DEVICE_PTR = 0x05846610
VA_PP_WIDTH = 0x058465D8
VA_PP_HEIGHT = 0x058465DC
VA_SB_VB = 0x06590BAC
VA_SB_IB0 = 0x06590BA8
VA_SB_IB1 = 0x06590BA4
VA_SB_IB2 = 0x06590BA0
IAT_GETTICKCOUNT = 0x06E85A24
FN_CND3D_RESET_DEVICES = 0x03814390
FN_CNIMGMGR_PERIODIC_GC = 0x03823BE0
FN_SB_UPDATE_DEVICE_LOST = 0x0387C7D0
FN_SE_GET_TEXTURE = 0x038490A0
FN_UPSCALE_GET_TEXTURE = 0x038E7E80


def va_to_off(pe: pefile.PE, va: int) -> int:
    rva = va - bc.IMAGE_BASE
    for s in pe.sections:
        if s.VirtualAddress <= rva < s.VirtualAddress + max(s.Misc_VirtualSize, s.SizeOfRawData):
            return s.PointerToRawData + (rva - s.VirtualAddress)
    raise ValueError(f"VA 0x{va:08x} unmapped")


def verify_diff_and_pe(orig: bytes, cand: bytes, receipt: dict) -> dict:
    assert len(orig) == len(cand) == receipt["size_bytes"], "file size changed"
    assert hashlib.sha256(orig).hexdigest().upper() == receipt["input_sha256"]
    assert hashlib.sha256(cand).hexdigest().upper() == receipt["output_sha256"]
    assert len(receipt["hook_sites"]) == len(bc.HOOK_SITES) == 14, (
        f"expected 14 pure D3D9 hook sites, got {len(receipt['hook_sites'])}"
    )

    pe_orig = pefile.PE(data=orig, fast_load=True)
    pe_cand = pefile.PE(data=cand, fast_load=True)
    assert len(pe_orig.sections) == len(pe_cand.sections)

    gen_csum = pe_cand.generate_checksum()
    hdr_csum = pe_cand.OPTIONAL_HEADER.CheckSum
    assert gen_csum == hdr_csum, f"checksum mismatch: hdr=0x{hdr_csum:08x} gen=0x{gen_csum:08x}"

    # Verify prior v1/v2 D3D9 recovery helpers remain byte-for-byte intact
    for va, sz in [
        (0x06EAF980, 0x433),
        (0x06EAFDC0, 0x1C0),
        (0x06EC9000, 0x36),
    ]:
        off = va_to_off(pe_orig, va)
        assert orig[off : off + sz] == cand[off : off + sz], f"prior recovery block at 0x{va:08x} modified!"

    allowed = []
    csum_off = int(receipt["checksum_file_offset"], 16)
    allowed.append((csum_off, csum_off + 4))
    for su in receipt["section_header_updates"]:
        off = int(su["vsize_file_offset"], 16)
        allowed.append((off, off + 4))
    cc_off = int(receipt["code_cave"]["file_offset"], 16)
    allowed.append((cc_off, cc_off + receipt["code_cave"]["size"]))
    for hs in receipt["hook_sites"]:
        off = int(hs["file_offset"], 16)
        allowed.append((off, off + hs["size"]))

    def is_allowed(idx: int) -> bool:
        return any(lo <= idx < hi for lo, hi in allowed)

    changed = 0
    block = 65536
    for start in range(0, len(orig), block):
        end = min(start + block, len(orig))
        if orig[start:end] != cand[start:end]:
            for i in range(start, end):
                if orig[i] != cand[i]:
                    assert is_allowed(i), f"UNALLOWED byte diff at file offset 0x{i:08x}"
                    changed += 1

    return {
        "status": "PASSED",
        "size_bytes": len(cand),
        "sections": len(pe_cand.sections),
        "checksum": f"0x{hdr_csum:08x}",
        "changed_byte_count": changed,
        "hook_site_count": len(receipt["hook_sites"]),
        "prior_recovery_intact": True,
    }


def verify_disassembly(cand: bytes, pe_cand: pefile.PE, receipt: dict) -> dict:
    md = Cs(CS_ARCH_X86, CS_MODE_32)
    sites = {}
    for hs in receipt["hook_sites"]:
        va = int(hs["va"], 16)
        sz = hs["size"]
        off = va_to_off(pe_cand, va)
        insns = list(md.disasm(cand[off : off + sz + 8], va))
        covered = 0
        lines = []
        for ins in insns:
            if covered < sz:
                lines.append(f"{ins.address:08x}: {ins.mnemonic} {ins.op_str}".strip())
                covered += ins.size
            else:
                lines.append(f"[next] {ins.address:08x}: {ins.mnemonic} {ins.op_str}".strip())
                break
        assert covered == sz, f"instruction boundary broken at {hs['name']} 0x{va:08x}: {covered} != {sz}"
        sites[hs["name"]] = lines

    cc_va = int(receipt["code_cave"]["start_va"], 16)
    cc_off = int(receipt["code_cave"]["file_offset"], 16)
    cc_sz = receipt["code_cave"]["size"]
    cc_bytes = cand[cc_off : cc_off + cc_sz]
    ordered = sorted(
        [(hs["name"], int(hs["helper_va"], 16)) for hs in receipt["hook_sites"] if hs["helper_va"]],
        key=lambda x: x[1],
    )
    helper_counts = {}
    for idx, (nm, hva) in enumerate(ordered):
        end_va = ordered[idx + 1][1] if idx + 1 < len(ordered) else cc_va + cc_sz
        raw = cc_bytes[hva - cc_va : end_va - cc_va].rstrip(b"\xcc")
        insns = list(md.disasm(raw, hva))
        assert sum(i.size for i in insns) == len(raw), f"helper {nm} bad decode"
        helper_counts[nm] = len(insns)
    return {"status": "PASSED", "sites": sites, "helper_insn_counts": helper_counts}


def run_unicorn_tests(cand: bytes, pe_cand: pefile.PE) -> list[str]:
    # Note: 0x00000000 is intentionally UNMAPPED so any NULL deref crashes immediately.
    mu = Uc(UC_ARCH_X86, UC_MODE_32)
    for base, sz in [
        (0x03814000, 0x3000),
        (0x03823000, 0x1000),
        (0x03847000, 0x4000),
        (0x0387C000, 0x4000),
        (0x038BD000, 0x2000),
        (0x038E7000, 0x2000),
        (0x05845000, 0x2000),
        (0x06590000, 0x42000),  # Covers 0x06590ba0..0x065d1fff (SpriteBatch array + buckets + count)
        (0x06E85000, 0x1000),
        (0x06EAF000, 0x2000),   # .a4rx + .a4rw
        (0x06EC9000, 0x1000),   # .vrreset v3 code cave
        (0x00100000, 0x10000),  # Stack
        (0x00200000, 0x8000),   # Mock objects & vtables
        (0x00300000, 0x1000),   # Stubs
    ]:
        mu.mem_map(base, sz)

    for va, sz in [
        (0x03815AD8, 0x18),
        (0x03815B70, 0x15),
        (0x03815628, 0x30),
        (0x03847BB8, 0x10),
        (0x03849045, 0x15),
        (0x0384A088, 0x18),
        (0x0384A128, 0x18),
        (0x0384A198, 0x18),
        (0x0387D17E, 0x14),
        (0x0387EE03, 0x14),
        (0x0387EFA6, 0x14),
        (0x038E7BA8, 0x18),
        (0x038E7C5C, 0x18),
        (0x038E7CDF, 0x18),
        (0x038E7D70, 0x15),
        (0x06EAF980, 0x680),
        (0x06EC9100, 0xF00),
    ]:
        off = va_to_off(pe_cand, va)
        mu.mem_write(va, cand[off : off + sz])

    STUB_GETTICK = 0x00300100
    STUB_RELEASE = 0x00300120
    STUB_SETRT = 0x00300140
    STUB_SETTEX = 0x00300160
    mu.mem_write(STUB_GETTICK, b"\xc3")
    mu.mem_write(STUB_RELEASE, b"\xc2\x04\x00")    # stdcall(this)
    mu.mem_write(STUB_SETRT, b"\xc2\x0c\x00")      # stdcall(this, idx, surf)
    mu.mem_write(STUB_SETTEX, b"\xc2\x0c\x00")     # stdcall(this, handle, tex)
    mu.mem_write(IAT_GETTICKCOUNT, struct.pack("<I", STUB_GETTICK))
    mu.mem_write(FN_CND3D_RESET_DEVICES, b"\xc2\x0c\x00")
    mu.mem_write(FN_CNIMGMGR_PERIODIC_GC, b"\xc3")
    mu.mem_write(FN_SB_UPDATE_DEVICE_LOST, b"\xc3")
    mu.mem_write(FN_SE_GET_TEXTURE, b"\xc3")
    mu.mem_write(FN_UPSCALE_GET_TEXTURE, b"\xc3")
    mu.mem_write(bc.FN_IS_UPSCALE_ACTIVE, b"\xc3")
    mu.mem_write(bc.FN_GET_RT_TEXTURE, b"\xc2\x04\x00")
    mu.mem_write(bc.FN_GET_RT_SURFACE, b"\xc2\x04\x00")

    def wr32(va, val):
        mu.mem_write(va, struct.pack("<I", val & 0xFFFFFFFF))

    def rd32(va):
        return struct.unpack("<I", mu.mem_read(va, 4))[0]

    state = {
        "tick": 20000,
        "released": [],
        "setrt_hr": 0,
        "settex_hr": 0,
        "is_up_active": 1,
        "rt_tex": {1: 0xBEEF0001, 2: 0xBEEF0002, 3: 0xBEEF0003},
        "rt_surf": {0: 0xBEEF0010, 1: 0xBEEF0011, 2: 0xBEEF0012, 3: 0xBEEF0013},
        "reset_calls": 0,
        "gc_calls": 0,
        "sb_lost_calls": 0,
        "stop_addrs": set(),
    }

    def hook_code(uc, addr, size, ud):
        if addr in state["stop_addrs"]:
            uc.emu_stop()
            return
        if addr == STUB_GETTICK:
            uc.reg_write(UC_X86_REG_EAX, state["tick"])
        elif addr == STUB_RELEASE:
            esp = uc.reg_read(UC_X86_REG_ESP)
            obj = struct.unpack("<I", uc.mem_read(esp + 4, 4))[0]
            state["released"].append(obj)
            uc.reg_write(UC_X86_REG_EAX, 0)
        elif addr == STUB_SETRT:
            uc.reg_write(UC_X86_REG_EAX, state["setrt_hr"] & 0xFFFFFFFF)
        elif addr == STUB_SETTEX:
            uc.reg_write(UC_X86_REG_EAX, state["settex_hr"] & 0xFFFFFFFF)
        elif addr == bc.FN_IS_UPSCALE_ACTIVE:
            uc.reg_write(UC_X86_REG_EAX, state["is_up_active"])
        elif addr == FN_CND3D_RESET_DEVICES:
            state["reset_calls"] += 1
            uc.reg_write(UC_X86_REG_EAX, 0)
        elif addr == FN_CNIMGMGR_PERIODIC_GC:
            state["gc_calls"] += 1
        elif addr == FN_SB_UPDATE_DEVICE_LOST:
            state["sb_lost_calls"] += 1
        elif addr == bc.FN_GET_RT_TEXTURE:
            esp = uc.reg_read(UC_X86_REG_ESP)
            idx = struct.unpack("<I", uc.mem_read(esp + 4, 4))[0]
            uc.reg_write(UC_X86_REG_EAX, state["rt_tex"].get(idx, 0))
        elif addr == bc.FN_GET_RT_SURFACE:
            esp = uc.reg_read(UC_X86_REG_ESP)
            idx = struct.unpack("<I", uc.mem_read(esp + 4, 4))[0]
            uc.reg_write(UC_X86_REG_EAX, state["rt_surf"].get(idx, 0))

    mu.hook_add(UC_HOOK_CODE, hook_code)

    def reset_data():
        mu.mem_write(0x06EB0200, b"\x00" * 0x100)
        wr32(bc.VA_ND3D_DEVICE_PTR, 0x00201000)
        wr32(VA_D3D_DEVICE_PTR, 0x00201100)
        wr32(VA_PP_WIDTH, 1280)
        wr32(VA_PP_HEIGHT, 720)
        for p in (VA_SB_VB, VA_SB_IB0, VA_SB_IB1, VA_SB_IB2):
            wr32(p, 0x00201200)
        state["released"].clear()
        state["reset_calls"] = 0
        state["gc_calls"] = 0
        state["sb_lost_calls"] = 0

    def run_to(start, stops, regs=None, stack_vals=None):
        state["stop_addrs"] = set(stops)
        esp = 0x00108000
        if stack_vals:
            for v in reversed(stack_vals):
                esp -= 4
                wr32(esp, v)
        mu.reg_write(UC_X86_REG_ESP, esp)
        mu.reg_write(UC_X86_REG_EBP, 0x00108800)
        for r, v in (regs or {}).items():
            mu.reg_write(r, v & 0xFFFFFFFF)
        mu.emu_start(start, 0, count=200000)
        return mu.reg_read(UC_X86_REG_EIP)

    passed = []

    # T1 & T2 & T3: sb_flush_ib_chk
    reset_data()
    eip = run_to(0x0387D180, {0x0387D188, 0x0387D8F2}, {UC_X86_REG_EAX: 0})
    assert eip == 0x0387D188 and rd32(bc.DATA_CNT_IB_LOCK_FAIL) == 0
    passed.append("T1_sb_flush_ib_ok_fastpath")

    reset_data()
    wr32(0x00202008, STUB_RELEASE)
    wr32(0x00202100, 0x00202000)
    wr32(0x00202200, 0x00202000)
    wr32(bc.VA_SB_ARRAY_BASE + 0x00, 0x00202100)
    wr32(bc.VA_SB_ARRAY_BASE + 0x20, 0)
    wr32(bc.VA_SB_ARRAY_BASE + 0x40, 0x00202200)
    wr32(bc.VA_SB_COUNT, 3)
    wr32(bc.VA_SB_VB_OFFSET_CUR, 0x1234)
    wr32(bc.VA_SB_VB_OFFSET_LAST, 0x0000)
    for i in range(12):
        wr32(bc.VA_SB_BUCKETS_BASE + i * 4, 0xAAAA0000 + i)
    eip = run_to(0x0387D180, {0x0387D188, 0x0387D8F2}, {UC_X86_REG_EAX: 0x8007000E})
    assert eip == 0x0387D8F2
    assert state["released"] == [0x00202100, 0x00202200]
    assert rd32(bc.VA_SB_ARRAY_BASE + 0x00) == 0 and rd32(bc.VA_SB_ARRAY_BASE + 0x40) == 0
    assert all(rd32(bc.VA_SB_BUCKETS_BASE + i * 4) == 0 for i in range(12))
    assert rd32(bc.VA_SB_COUNT) == 0 and rd32(bc.VA_SB_VB_OFFSET_LAST) == 0x1234
    assert rd32(bc.V1_DATA_NEED_RECOVERY) == 1
    assert rd32(bc.DATA_CNT_IB_LOCK_FAIL) == 1 and rd32(bc.DATA_LAST_IB_LOCK_HR) == 0x8007000E
    passed.append("T2_sb_flush_ib_fail_release_and_clear")

    reset_data()
    mu.mem_write(bc.VA_SB_ARRAY_BASE, b"\x00" * (0x1F40 * 0x20))
    wr32(bc.VA_SB_COUNT, 0x2500)
    eip = run_to(0x0387D180, {0x0387D8F2}, {UC_X86_REG_EAX: 0x8876017C})
    assert eip == 0x0387D8F2 and rd32(bc.VA_SB_COUNT) == 0 and rd32(bc.DATA_CNT_IB_LOCK_FAIL) == 1
    passed.append("T3_sb_flush_ib_fail_count_clamped")

    # T4: sb_draw_vb_chk
    reset_data()
    eip = run_to(0x0387EE05, {0x0387EE0D, 0x0387E7BB}, {UC_X86_REG_EAX: 0})
    assert eip == 0x0387EE0D and rd32(bc.DATA_CNT_VB_LOCK_FAIL) == 0
    eip = run_to(0x0387EE05, {0x0387EE0D, 0x0387E7BB}, {UC_X86_REG_EAX: 0x8876017C})
    assert eip == 0x0387E7BB and rd32(bc.DATA_CNT_VB_LOCK_FAIL) == 1
    assert rd32(bc.DATA_LAST_VB_LOCK_HR) == 0x8876017C and rd32(bc.V1_DATA_NEED_RECOVERY) == 1
    passed.append("T4_sb_draw_vb_lock_ok_and_fail")

    # T5: sb_draw_cap_guard
    reset_data()
    wr32(bc.VA_SB_COUNT, 0x1F3F)
    mu.mem_write(0x00108800 - 0x25, b"\x5A")
    eip = run_to(0x0387EFA8, {0x0387EFB0, 0x0387E7BB}, {})
    assert eip == 0x0387EFB0 and mu.reg_read(UC_X86_REG_EAX) == 0x1F3F and (mu.reg_read(UC_X86_REG_ECX) & 0xFF) == 0x5A
    for bad_cnt in (0x1F40, 0xFFFFFFFF):
        wr32(bc.VA_SB_COUNT, bad_cnt)
        eip = run_to(0x0387EFA8, {0x0387EFB0, 0x0387E7BB}, {})
        assert eip == 0x0387E7BB
    assert rd32(bc.DATA_CNT_SB_OVERFLOW_GUARD) == 2 and rd32(bc.V1_DATA_NEED_RECOVERY) == 1
    passed.append("T5_sb_draw_cap_guard_ok_and_overflow")

    # T6: present_err_v3
    reset_data()
    eip = run_to(0x03815ADF, {0x03815AE7, 0x03815B59}, {UC_X86_REG_ESI: 0x88760868, UC_X86_REG_EBX: 0x00203000})
    assert eip == 0x03815AE7 and rd32(bc.DATA_CNT_PRESENT_ERR) == 0 and state["reset_calls"] == 0
    eip = run_to(0x03815ADF, {0x03815AE7, 0x03815B59}, {UC_X86_REG_ESI: 0x88760827, UC_X86_REG_EDI: 0x1234, UC_X86_REG_EBX: 0x00203000})
    assert eip == 0x03815B59
    assert mu.reg_read(UC_X86_REG_ESI) == 0x88760827 and mu.reg_read(UC_X86_REG_EDI) == 0x1234
    assert rd32(bc.DATA_CNT_PRESENT_ERR) == 1 and rd32(bc.DATA_LAST_PRESENT_HR) == 0x88760827
    assert state["reset_calls"] == 1 and state["sb_lost_calls"] == 1
    passed.append("T6_present_err_devicelost_and_non_devicelost_recovery")

    # T7: present_sh_v3 (RT[0..3] health probe)
    reset_data()
    state["rt_tex"] = {1: 1, 2: 2, 3: 3}
    state["rt_surf"] = {0: 10, 1: 11, 2: 12, 3: 13}
    eip = run_to(0x03815B78, {0x03815B7D}, {UC_X86_REG_ECX: 0x00204000, UC_X86_REG_EBX: 0x00203000})
    assert eip == 0x03815B7D and state["gc_calls"] == 1 and state["reset_calls"] == 0

    reset_data()
    state["tick"] += 1000
    state["rt_tex"][2] = 0
    eip = run_to(0x03815B78, {0x03815B7D}, {UC_X86_REG_ECX: 0x00204000, UC_X86_REG_EBX: 0x00203000})
    assert eip == 0x03815B7D and rd32(bc.DATA_CNT_RT23_HEAL) == 1 and state["reset_calls"] == 1

    reset_data()
    state["tick"] += 1000
    state["rt_tex"][2] = 2
    state["rt_surf"][3] = 0
    eip = run_to(0x03815B78, {0x03815B7D}, {UC_X86_REG_ECX: 0x00204000, UC_X86_REG_EBX: 0x00203000})
    assert eip == 0x03815B7D and rd32(bc.DATA_CNT_RT23_HEAL) == 1 and state["reset_calls"] == 1

    reset_data()
    state["tick"] += 1000
    state["rt_surf"][3] = 13
    state["rt_tex"][1] = 0
    eip = run_to(0x03815B78, {0x03815B7D}, {UC_X86_REG_ECX: 0x00204000, UC_X86_REG_EBX: 0x00203000})
    assert eip == 0x03815B7D and rd32(bc.V2_DATA_CNT_RT1_HEAL) == 1 and state["reset_calls"] == 1
    passed.append("T7_present_sh_v3_rt0123_probe")

    # T8: ScreenEffectShader v3 (NULL VB/IB/VDecl, SetRT/SetTex HR checks, draw_ok)
    se_obj = 0x00205000
    mock_vtbl = 0x00205400
    wr32(mock_vtbl + 0x94, STUB_SETRT)
    wr32(mock_vtbl + 0xD0, STUB_SETTEX)
    mock_eff = 0x00205200
    wr32(mock_eff, mock_vtbl)

    def init_se(null_disp=None):
        mu.mem_write(se_obj, b"\x00" * 0x80)
        mu.mem_write(se_obj, b"\x01")
        for d in (0x54, 0x58, 0x5C, 0x60, 0x68, 0x6C, 0x70):
            wr32(se_obj + d, 0 if d == null_disp else mock_eff)

    for disp in (0x54, 0x58, 0x5C, 0x60, 0x68, 0x6C, 0x70):
        reset_data()
        init_se(null_disp=disp)
        wr32(bc.V2_DATA_UP_RENDER_OK, 1)
        eip = run_to(0x0384A08C, {0x0384A094, 0x0384A2F9}, {UC_X86_REG_ESI: se_obj, UC_X86_REG_EBX: 0})
        assert eip == 0x0384A2F9 and rd32(bc.V2_DATA_CNT_SE_RENDER_GUARD) == 1
        assert rd32(bc.V2_DATA_UP_RENDER_OK) == 0

    reset_data()
    init_se()
    eip = run_to(0x0384A08C, {0x0384A094}, {UC_X86_REG_ESI: se_obj, UC_X86_REG_EBX: 0})
    assert eip == 0x0384A094 and rd32(bc.DATA_SE_PREP_OK) == 1
    state["setrt_hr"] = 0x8876086C
    eip = run_to(0x0384A12E, {0x0384A136}, {UC_X86_REG_ECX: mock_vtbl}, stack_vals=[mock_eff, 0, 0x2000])
    assert eip == 0x0384A136 and mu.reg_read(UC_X86_REG_ESP) == 0x00108000
    assert rd32(bc.DATA_SE_PREP_OK) == 0 and rd32(bc.DATA_CNT_SE_PREP_FAIL) == 1 and rd32(bc.DATA_LAST_SE_ERR_HR) == 0x8876086C
    eip = run_to(0x03849049, {0x0384904E}, {UC_X86_REG_EAX: 0, UC_X86_REG_ESI: se_obj})
    assert eip == 0x0384904E and rd32(bc.V2_DATA_SE_RENDER_OK) == 0

    reset_data()
    init_se()
    run_to(0x0384A08C, {0x0384A094}, {UC_X86_REG_ESI: se_obj, UC_X86_REG_EBX: 0})
    state["setrt_hr"] = 0
    state["settex_hr"] = 0
    run_to(0x0384A12E, {0x0384A136}, {UC_X86_REG_ECX: mock_vtbl}, stack_vals=[mock_eff, 0, 0x2000])
    run_to(0x0384A19B, {0x0384A1A3}, {UC_X86_REG_ECX: mock_vtbl}, stack_vals=[mock_eff, 0x4D511D8, 0x3000])
    assert rd32(bc.DATA_SE_PREP_OK) == 1
    run_to(0x03849049, {0x0384904E}, {UC_X86_REG_EAX: 0, UC_X86_REG_ESI: se_obj})
    assert rd32(bc.V2_DATA_SE_RENDER_OK) == 1
    passed.append("T8_se_null_vdecl_vb_ib_and_setrt_settex_guard")

    # T9: UpscaleShader v3 + matrix_up_active_v3
    up_obj = 0x00206000

    def init_up(null_disp=None):
        mu.mem_write(up_obj, b"\x00" * 0x60)
        mu.mem_write(up_obj, b"\x01")
        for d in (0x30, 0x34, 0x38, 0x3C, 0x44, 0x48, 0x4C):
            wr32(up_obj + d, 0 if d == null_disp else mock_eff)

    for disp in (0x30, 0x34, 0x38, 0x3C, 0x44, 0x48, 0x4C):
        reset_data()
        init_up(null_disp=disp)
        eip = run_to(0x038E7BAC, {0x038E7BB4, 0x038E7E72}, {UC_X86_REG_ESI: up_obj, UC_X86_REG_EBX: 0})
        assert eip == 0x038E7E72 and rd32(bc.V2_DATA_CNT_UP_RENDER_GUARD) == 1

    reset_data()
    init_up()
    run_to(0x038E7BAC, {0x038E7BB4}, {UC_X86_REG_ESI: up_obj, UC_X86_REG_EBX: 0})
    state["setrt_hr"] = 0
    state["settex_hr"] = 0x80070057
    run_to(0x038E7C5F, {0x038E7C67}, {UC_X86_REG_ECX: mock_vtbl}, stack_vals=[mock_eff, 0, 0x2000])
    run_to(0x038E7CE2, {0x038E7CEA}, {UC_X86_REG_ECX: mock_vtbl}, stack_vals=[mock_eff, 0x4D511D8, 0x3000])
    assert rd32(bc.DATA_UP_PREP_OK) == 0 and rd32(bc.DATA_CNT_UP_PREP_FAIL) == 1 and rd32(bc.DATA_LAST_UP_ERR_HR) == 0x80070057
    run_to(0x038E7D74, {0x038E7D79}, {UC_X86_REG_EAX: 0, UC_X86_REG_ESI: up_obj})
    assert rd32(bc.V2_DATA_UP_RENDER_OK) == 0

    state["is_up_active"] = 0
    run_to(0x03847BB9, {0x03847BBE}, {UC_X86_REG_ECX: 0x00203000})
    assert (mu.reg_read(UC_X86_REG_EAX) & 0xFF) == 0 and rd32(bc.DATA_CNT_MATRIX_UP_FB) == 0

    state["is_up_active"] = 1
    run_to(0x03847BB9, {0x03847BBE}, {UC_X86_REG_ECX: 0x00203000})
    assert (mu.reg_read(UC_X86_REG_EAX) & 0xFF) == 0 and rd32(bc.DATA_CNT_MATRIX_UP_FB) == 1

    state["settex_hr"] = 0
    run_to(0x038E7BAC, {0x038E7BB4}, {UC_X86_REG_ESI: up_obj, UC_X86_REG_EBX: 0})
    run_to(0x038E7C5F, {0x038E7C67}, {UC_X86_REG_ECX: mock_vtbl}, stack_vals=[mock_eff, 0, 0x2000])
    run_to(0x038E7CE2, {0x038E7CEA}, {UC_X86_REG_ECX: mock_vtbl}, stack_vals=[mock_eff, 0x4D511D8, 0x3000])
    run_to(0x038E7D74, {0x038E7D79}, {UC_X86_REG_EAX: 0, UC_X86_REG_ESI: up_obj})
    assert rd32(bc.V2_DATA_UP_RENDER_OK) == 1
    run_to(0x03847BB9, {0x03847BBE}, {UC_X86_REG_ECX: 0x00203000})
    assert (mu.reg_read(UC_X86_REG_EAX) & 0xFF) == 1 and rd32(bc.DATA_CNT_MATRIX_UP_FB) == 1
    passed.append("T9_up_null_setrt_settex_and_matrix_scale_fix")

    return passed


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--baseline", required=True, type=Path, help="Input v2 baseline EXE")
    ap.add_argument("--candidate", required=True, type=Path, help="Output v3 candidate EXE")
    ap.add_argument("--build-receipt", required=True, type=Path, help="build_candidate_v3.py receipt JSON")
    ap.add_argument("--report", required=True, type=Path, help="Output verification report JSON")
    args = ap.parse_args()

    base_path = args.baseline.resolve(strict=True)
    cand_path = args.candidate.resolve(strict=True)
    receipt_path = args.build_receipt.resolve(strict=True)
    report_path = args.report.resolve()
    if report_path in (base_path, cand_path, receipt_path):
        raise ValueError("--report must not overwrite inputs")

    orig = base_path.read_bytes()
    cand = cand_path.read_bytes()
    receipt = json.loads(receipt_path.read_text(encoding="utf-8"))
    pe_cand = pefile.PE(data=cand, fast_load=True)

    diff_res = verify_diff_and_pe(orig, cand, receipt)
    dis_res = verify_disassembly(cand, pe_cand, receipt)
    emu_res = run_unicorn_tests(cand, pe_cand)

    out = {
        "candidate_name": cand_path.name,
        "candidate_sha256": receipt["output_sha256"],
        "diff_and_pe": diff_res,
        "disassembly": dis_res,
        "unicorn_tests": {"status": "PASSED", "count": len(emu_res), "cases": emu_res},
    }
    report_path.parent.mkdir(parents=True, exist_ok=True)
    report_path.write_text(json.dumps(out, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    print(f"ALL VERIFICATIONS PASSED ({len(emu_res)} Unicorn test groups, {diff_res['changed_byte_count']} changed bytes, csum={diff_res['checksum']})")


if __name__ == "__main__":
    main()
