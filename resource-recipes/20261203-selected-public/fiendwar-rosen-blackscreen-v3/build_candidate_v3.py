"""Pure D3D9 / Fiend War Rosen boss black-screen v3 builder (14 rendering hook sites).

Builds cumulatively on top of a D3D9 recovery baseline containing the v1/v2
`.a4rx`/`.a4rw`/`.vrreset` recovery infrastructure.

Code cave: `.vrreset` RX slack `0x06EC9100..0x06EC9FFF` (3,840 B free).
Data block: `.a4rw` RW slack `0x06EB0280..0x06EB02FF` (128 B free).

Fixes included (14 pure D3D9/rendering hook sites):
  1. `SpriteBatch::Flush` (`0x0387D180`) `m_pIB->Lock()` failure leak & permanent
     black screen + eventual `0x6590be0[8000]` overflow (`0xC0000005`): safely
     Release() queued textures, clear buckets/count, set `V1_DATA_NEED_RECOVERY`.
  2. `SpriteBatch::Draw` (`0x0387EE05`) `m_pVB->Lock()` silent failure recovery
     trigger + (`0x0387EFA8`) `[0x65d14ec] >= 0x1f40` overflow guard.
  3. `CND3D::Present` (`0x03815ADF`) non-`D3DERR_DEVICELOST` negative HRESULT
     recovery trigger (rate-limited v1 self-heal instead of dead-ending forever).
  4. `ScreenEffectShader::Render` & `UpscaleShader::Render`: NULL-check VB, IB,
     and VertexDecl; check `SetRenderTarget` & `SetTexture` HRESULTs before
     marking `DATA_*_RENDER_OK = 1`; fix `Matrix_038477b0` (`0x03847BB9`) so 1x
     `RT[1]` fallback does not shrink by `1/GetScaleFactor()`.
  5. `present_sh_v3` (`0x03815B78`): extend RT health probe to `RT[2]` (UI) and
     `RT[3]` (top layer) in addition to `RT[0]` and `RT[1]`.
"""

from pathlib import Path
import argparse
import hashlib
import json
import struct

import pefile
from capstone import Cs, CS_ARCH_X86, CS_MODE_32

IMAGE_BASE = 0x00400000

VA_ND3D_DEVICE_PTR = 0x05845FCC
VA_SB_ARRAY_BASE = 0x06590BE0
VA_SB_VB_OFFSET_CUR = 0x06590BB4
VA_SB_VB_OFFSET_LAST = 0x06590BB8
VA_SB_BUCKETS_BASE = 0x065D14B0  # 12 dwords: 0x065D14B0..0x065D14DC
VA_SB_COUNT = 0x065D14EC
SB_MAX_ENTRIES = 0x1F40  # 8000 entries (0x1f40 * 0x20 = 0x3e800, safely < 0x408d0)

FN_IS_UPSCALE_ACTIVE = 0x03814700
FN_GET_RT_SURFACE = 0x038BDF80
FN_GET_RT_TEXTURE = 0x038BDFF0

V1_PRESENT_SELFHEAL = 0x06EAFAB0
V1_PRESENT_SELFHEAL_BODY = 0x06EAFAF7
V1_DATA_NEED_RECOVERY = 0x06EB0228

V2_DATA_SE_RENDER_OK = 0x06EB0240
V2_DATA_UP_RENDER_OK = 0x06EB0244
V2_DATA_CNT_SE_RENDER_GUARD = 0x06EB0248
V2_DATA_CNT_UP_RENDER_GUARD = 0x06EB024C
V2_DATA_CNT_RT1_HEAL = 0x06EB0258

CODE_SECTION = ".vrreset"
CODE_BASE_VA = 0x06EC9100
CODE_LIMIT_VA = 0x06ECA000

DATA_SECTION = ".a4rw"
DATA_VA = 0x06EB0280
DATA_SIZE = 0x80

DATA_SE_PREP_OK = DATA_VA + 0x00
DATA_UP_PREP_OK = DATA_VA + 0x04
DATA_CNT_IB_LOCK_FAIL = DATA_VA + 0x08
DATA_LAST_IB_LOCK_HR = DATA_VA + 0x0C
DATA_CNT_VB_LOCK_FAIL = DATA_VA + 0x10
DATA_LAST_VB_LOCK_HR = DATA_VA + 0x14
DATA_CNT_SB_OVERFLOW_GUARD = DATA_VA + 0x18
DATA_CNT_PRESENT_ERR = DATA_VA + 0x1C
DATA_LAST_PRESENT_HR = DATA_VA + 0x20
DATA_CNT_SE_PREP_FAIL = DATA_VA + 0x24
DATA_LAST_SE_ERR_HR = DATA_VA + 0x28
DATA_CNT_UP_PREP_FAIL = DATA_VA + 0x2C
DATA_LAST_UP_ERR_HR = DATA_VA + 0x30
DATA_CNT_RT23_HEAL = DATA_VA + 0x34
DATA_CNT_MATRIX_UP_FB = DATA_VA + 0x38

# 14 pure D3D9/rendering hook sites: name -> (va, expected_v2_bytes, opcode)
HOOK_SITES = {
    "sb_flush_ib_chk":    (0x0387D180, bytes.fromhex("85c00f856a070000"), 0xE9),
    "sb_draw_vb_chk":     (0x0387EE05, bytes.fromhex("85c00f85aef9ffff"), 0xE9),
    "sb_draw_cap_guard":  (0x0387EFA8, bytes.fromhex("a1ec145d068a4ddb"), 0xE9),
    "present_err_v3":     (0x03815ADF, bytes.fromhex("81fe680876887572"), 0xE9),
    "present_sh_v3":      (0x03815B78, bytes.fromhex("e893a36903"),       0xE8),
    "se_render_entry_v3": (0x0384A08C, bytes.fromhex("e92f5d6603909090"), 0xE9),
    "se_setrt_chk":       (0x0384A12E, bytes.fromhex("8b8194000000ffd0"), 0xE9),
    "se_settex_chk":      (0x0384A19B, bytes.fromhex("8b81d0000000ffd0"), 0xE9),
    "se_draw_ok_v3":      (0x03849049, bytes.fromhex("e8c26d6603"),       0xE8),
    "up_render_entry_v3": (0x038E7BAC, bytes.fromhex("e99f825c03909090"), 0xE9),
    "up_setrt_chk":       (0x038E7C5F, bytes.fromhex("8b8194000000ffd0"), 0xE9),
    "up_settex_chk":      (0x038E7CE2, bytes.fromhex("8b81d0000000ffd0"), 0xE9),
    "up_draw_ok_v3":      (0x038E7D74, bytes.fromhex("e827815c03"),       0xE8),
    "matrix_up_active_v3":(0x03847BB9, bytes.fromhex("e842cbfcff"),       0xE8),
}


class Asm:
    def __init__(self, base_va: int):
        self.base_va = base_va
        self.buf = bytearray()
        self.labels: dict[str, int] = {}
        self.fixups: list[tuple[int, str, int, bool]] = []

    @property
    def cur_va(self) -> int:
        return self.base_va + len(self.buf)

    def label(self, name: str):
        assert name not in self.labels, f"duplicate label {name}"
        self.labels[name] = self.cur_va

    def align(self, n: int = 16, pad: int = 0xCC):
        rem = len(self.buf) % n
        if rem:
            self.buf.extend(bytes([pad]) * (n - rem))

    def emit(self, raw: bytes | str):
        if isinstance(raw, str):
            raw = bytes.fromhex(raw)
        self.buf.extend(raw)

    def _emit_rel32(self, op: bytes, target: int | str):
        self.buf.extend(op)
        pos = len(self.buf)
        self.buf.extend(b"\x00\x00\x00\x00")
        if isinstance(target, str):
            self.fixups.append((pos, target, 4, True))
        else:
            rel = target - (self.base_va + pos + 4)
            struct.pack_into("<i", self.buf, pos, rel)

    def jmp(self, target: int | str):
        self._emit_rel32(b"\xe9", target)

    def call(self, target: int | str):
        self._emit_rel32(b"\xe8", target)

    def jcc(self, cc: str, target: int | str):
        ops = {
            "je": b"\x0f\x84", "jz": b"\x0f\x84",
            "jne": b"\x0f\x85", "jnz": b"\x0f\x85",
            "jb": b"\x0f\x82", "jae": b"\x0f\x83",
            "jbe": b"\x0f\x86", "ja": b"\x0f\x87",
            "js": b"\x0f\x88", "jns": b"\x0f\x89",
            "jl": b"\x0f\x8c", "jge": b"\x0f\x8d",
            "jle": b"\x0f\x8e", "jg": b"\x0f\x8f",
        }
        self._emit_rel32(ops[cc], target)

    def inc_mem32(self, va: int):
        self.emit(b"\xff\x05" + struct.pack("<I", va))

    def cmp_mem32_imm8(self, va: int, imm8: int):
        self.emit(b"\x83\x3d" + struct.pack("<I", va) + struct.pack("<b", imm8))

    def mov_mem32_imm32(self, va: int, imm32: int):
        self.emit(b"\xc7\x05" + struct.pack("<I", va) + struct.pack("<I", imm32))

    def mov_mem32_eax(self, va: int):
        self.emit(b"\xa3" + struct.pack("<I", va))

    def mov_mem32_esi(self, va: int):
        self.emit(b"\x89\x35" + struct.pack("<I", va))

    def mov_eax_mem32(self, va: int):
        self.emit(b"\xa1" + struct.pack("<I", va))

    def mov_ecx_mem32(self, va: int):
        self.emit(b"\x8b\x0d" + struct.pack("<I", va))

    def mov_mem32_ecx(self, va: int):
        self.emit(b"\x89\x0d" + struct.pack("<I", va))

    def finalize(self) -> bytes:
        for pos, lbl, size, is_rel in self.fixups:
            assert lbl in self.labels, f"unresolved label {lbl}"
            target_va = self.labels[lbl]
            if is_rel and size == 4:
                rel = target_va - (self.base_va + pos + 4)
                struct.pack_into("<i", self.buf, pos, rel)
            else:
                raise ValueError("unsupported fixup")
        return bytes(self.buf)


def build_helpers() -> tuple[bytes, dict[str, int]]:
    a = Asm(CODE_BASE_VA)
    entries: dict[str, int] = {}

    # 1. sb_flush_ib_chk (from 0x0387D180; eax=Lock HR; on fail clean queue & jmp 0x0387D8F2)
    entries["sb_flush_ib_chk"] = a.cur_va
    a.emit("85 c0")  # test eax, eax
    a.jcc("je", 0x0387D188)
    a.mov_mem32_eax(DATA_LAST_IB_LOCK_HR)
    a.inc_mem32(DATA_CNT_IB_LOCK_FAIL)
    a.mov_mem32_imm32(V1_DATA_NEED_RECOVERY, 1)
    # Safely Release() all queued textures in 0x6590be0[0..min(cnt, 0x1f40)-1]
    a.mov_eax_mem32(VA_SB_COUNT)
    a.emit("85 c0")  # test eax, eax
    a.jcc("jle", "sb_fl_clear")
    a.emit(b"\x3d" + struct.pack("<I", SB_MAX_ENTRIES))  # cmp eax, 0x1f40
    a.jcc("jbe", "sb_fl_cnt_ok")
    a.emit(b"\xb8" + struct.pack("<I", SB_MAX_ENTRIES))  # mov eax, 0x1f40
    a.label("sb_fl_cnt_ok")
    a.emit("8b d8")  # mov ebx, eax (remaining count)
    a.emit(b"\xbe" + struct.pack("<I", VA_SB_ARRAY_BASE))  # mov esi, 0x06590be0
    a.label("sb_fl_loop")
    a.emit("8b 06")        # mov eax, dword ptr [esi]
    a.emit("85 c0")        # test eax, eax
    a.jcc("je", "sb_fl_next")
    a.emit("c7 06 00 00 00 00")  # mov dword ptr [esi], 0 (prevent double release)
    a.emit("8b 10")        # mov edx, dword ptr [eax]
    a.emit("50")           # push eax
    a.emit("8b 42 08")     # mov eax, dword ptr [edx + 8] (IUnknown::Release)
    a.emit("ff d0")        # call eax
    a.label("sb_fl_next")
    a.emit("83 c6 20")     # add esi, 0x20
    a.emit("4b")           # dec ebx
    a.jcc("jne", "sb_fl_loop")
    a.label("sb_fl_clear")
    # Zero 12 bucket dwords 0x65d14b0..0x65d14dc (rep stosd)
    a.emit("33 c0")        # xor eax, eax
    a.emit(b"\xbf" + struct.pack("<I", VA_SB_BUCKETS_BASE))  # mov edi, 0x65d14b0
    a.emit("b9 0c 00 00 00")  # mov ecx, 12
    a.emit("fc")           # cld
    a.emit("f3 ab")        # rep stosd
    a.mov_mem32_eax(VA_SB_COUNT)
    a.mov_ecx_mem32(VA_SB_VB_OFFSET_CUR)
    a.mov_mem32_ecx(VA_SB_VB_OFFSET_LAST)
    a.jmp(0x0387D8F2)

    # 2. sb_draw_vb_chk (from 0x0387EE05; eax=Lock HR)
    a.align(16)
    entries["sb_draw_vb_chk"] = a.cur_va
    a.emit("85 c0")  # test eax, eax
    a.jcc("je", 0x0387EE0D)
    a.mov_mem32_eax(DATA_LAST_VB_LOCK_HR)
    a.inc_mem32(DATA_CNT_VB_LOCK_FAIL)
    a.mov_mem32_imm32(V1_DATA_NEED_RECOVERY, 1)
    a.jmp(0x0387E7BB)

    # 3. sb_draw_cap_guard (from 0x0387EFA8; post m_pVB->Unlock(), guard [0x65d14ec] < 0x1f40)
    a.align(16)
    entries["sb_draw_cap_guard"] = a.cur_va
    a.mov_eax_mem32(VA_SB_COUNT)
    a.emit(b"\x3d" + struct.pack("<I", SB_MAX_ENTRIES))  # cmp eax, 0x1f40
    a.jcc("jae", "sb_cap_ovf")
    a.emit("8a 4d db")  # mov cl, byte ptr [ebp - 0x25]
    a.jmp(0x0387EFB0)
    a.label("sb_cap_ovf")
    a.inc_mem32(DATA_CNT_SB_OVERFLOW_GUARD)
    a.mov_mem32_imm32(V1_DATA_NEED_RECOVERY, 1)
    a.jmp(0x0387E7BB)

    # 4. present_err_v3 (from 0x03815ADF; esi=negative Present HR, ebx=CND3D*)
    a.align(16)
    entries["present_err_v3"] = a.cur_va
    a.emit("81 fe 68 08 76 88")  # cmp esi, 0x88760868 (D3DERR_DEVICELOST)
    a.jcc("je", 0x03815AE7)
    a.mov_mem32_esi(DATA_LAST_PRESENT_HR)
    a.inc_mem32(DATA_CNT_PRESENT_ERR)
    a.mov_mem32_imm32(V1_DATA_NEED_RECOVERY, 1)
    a.emit("56")  # push esi
    a.emit("57")  # push edi
    a.call(V1_PRESENT_SELFHEAL_BODY)
    a.emit("5f")  # pop edi
    a.emit("5e")  # pop esi
    a.jmp(0x03815B59)

    # 5. present_sh_v3 (called from 0x03815B78; ecx=CNImgMgr*, ebx=CND3D*)
    a.align(16)
    entries["present_sh_v3"] = a.cur_va
    a.cmp_mem32_imm8(V1_DATA_NEED_RECOVERY, 0)
    a.jcc("jne", V1_PRESENT_SELFHEAL)
    a.cmp_mem32_imm8(VA_ND3D_DEVICE_PTR, 0)
    a.jcc("je", V1_PRESENT_SELFHEAL)
    a.emit("51")  # push ecx (preserve CNImgMgr* for PeriodicGC)
    # Check RT[1] tex, RT[1] surf, RT[0] surf
    for fn, idx in ((FN_GET_RT_TEXTURE, 1), (FN_GET_RT_SURFACE, 1), (FN_GET_RT_SURFACE, 0)):
        a.mov_ecx_mem32(VA_ND3D_DEVICE_PTR)
        a.emit(bytes([0x6A, idx]))  # push idx
        a.call(fn)
        a.emit("85 c0")
        a.jcc("je", "rt01_missing")
    # Check RT[2] tex, RT[2] surf, RT[3] tex, RT[3] surf
    for fn, idx in (
        (FN_GET_RT_TEXTURE, 2), (FN_GET_RT_SURFACE, 2),
        (FN_GET_RT_TEXTURE, 3), (FN_GET_RT_SURFACE, 3),
    ):
        a.mov_ecx_mem32(VA_ND3D_DEVICE_PTR)
        a.emit(bytes([0x6A, idx]))  # push idx
        a.call(fn)
        a.emit("85 c0")
        a.jcc("je", "rt23_missing")
    a.jmp("rt_all_ok")
    a.label("rt01_missing")
    a.inc_mem32(V2_DATA_CNT_RT1_HEAL)
    a.mov_mem32_imm32(V1_DATA_NEED_RECOVERY, 1)
    a.jmp("rt_all_ok")
    a.label("rt23_missing")
    a.inc_mem32(DATA_CNT_RT23_HEAL)
    a.mov_mem32_imm32(V1_DATA_NEED_RECOVERY, 1)
    a.label("rt_all_ok")
    a.emit("59")  # pop ecx
    a.jmp(V1_PRESENT_SELFHEAL)

    # 6. se_render_entry_v3 (from 0x0384A08C; esi=ScreenEffectShader*, ebx=0)
    a.align(16)
    entries["se_render_entry_v3"] = a.cur_va
    a.mov_mem32_imm32(V2_DATA_SE_RENDER_OK, 0)
    a.mov_mem32_imm32(DATA_SE_PREP_OK, 1)
    a.emit("38 1e")  # cmp byte ptr [esi], bl
    a.jcc("je", 0x0384A2F9)
    a.mov_mem32_imm32(V2_DATA_UP_RENDER_OK, 0)  # ScreenEffect runs instead of Upscale
    for disp in (0x70, 0x60, 0x68, 0x6C, 0x54, 0x58, 0x5C):
        a.emit(bytes([0x39, 0x5E, disp]))  # cmp dword ptr [esi + disp], ebx
        a.jcc("je", "se_null_v3")
    a.jmp(0x0384A094)
    a.label("se_null_v3")
    a.inc_mem32(V2_DATA_CNT_SE_RENDER_GUARD)
    a.jmp(0x0384A2F9)

    # 7. se_setrt_chk (from 0x0384A12E; stack already has stdcall args for SetRenderTarget)
    a.align(16)
    entries["se_setrt_chk"] = a.cur_va
    a.emit("8b 81 94 00 00 00")  # mov eax, dword ptr [ecx + 0x94]
    a.emit("ff d0")              # call eax
    a.emit("85 c0")              # test eax, eax
    a.jcc("jns", 0x0384A136)
    a.mov_mem32_imm32(DATA_SE_PREP_OK, 0)
    a.mov_mem32_eax(DATA_LAST_SE_ERR_HR)
    a.inc_mem32(DATA_CNT_SE_PREP_FAIL)
    a.jmp(0x0384A136)

    # 8. se_settex_chk (from 0x0384A19B; stack already has stdcall args for SetTexture)
    a.align(16)
    entries["se_settex_chk"] = a.cur_va
    a.emit("8b 81 d0 00 00 00")  # mov eax, dword ptr [ecx + 0xd0]
    a.emit("ff d0")              # call eax
    a.emit("85 c0")              # test eax, eax
    a.jcc("jns", 0x0384A1A3)
    a.mov_mem32_imm32(DATA_SE_PREP_OK, 0)
    a.mov_mem32_eax(DATA_LAST_SE_ERR_HR)
    a.inc_mem32(DATA_CNT_SE_PREP_FAIL)
    a.jmp(0x0384A1A3)

    # 9. se_draw_ok_v3 (called from 0x03849049 right after DrawIndexedPrimitive; eax=HR, esi=this)
    a.align(16)
    entries["se_draw_ok_v3"] = a.cur_va
    a.emit("85 c0")  # test eax, eax
    a.jcc("js", "se_draw_v3_fail")
    a.cmp_mem32_imm8(DATA_SE_PREP_OK, 0)
    a.jcc("je", "se_draw_v3_fail")
    a.mov_mem32_imm32(V2_DATA_SE_RENDER_OK, 1)
    a.label("se_draw_v3_fail")
    a.emit("8b 46 6c")  # mov eax, dword ptr [esi + 0x6c]
    a.emit("8b 08")     # mov ecx, dword ptr [eax]
    a.emit("c3")        # ret

    # 10. up_render_entry_v3 (from 0x038E7BAC; esi=UpscaleShader*, ebx=0)
    a.align(16)
    entries["up_render_entry_v3"] = a.cur_va
    a.mov_mem32_imm32(V2_DATA_UP_RENDER_OK, 0)
    a.mov_mem32_imm32(DATA_UP_PREP_OK, 1)
    a.emit("38 1e")  # cmp byte ptr [esi], bl
    a.jcc("je", 0x038E7E72)
    for disp in (0x4C, 0x3C, 0x44, 0x48, 0x30, 0x34, 0x38):
        a.emit(bytes([0x39, 0x5E, disp]))  # cmp dword ptr [esi + disp], ebx
        a.jcc("je", "up_null_v3")
    a.jmp(0x038E7BB4)
    a.label("up_null_v3")
    a.inc_mem32(V2_DATA_CNT_UP_RENDER_GUARD)
    a.jmp(0x038E7E72)

    # 11. up_setrt_chk (from 0x038E7C5F; stack already has stdcall args for SetRenderTarget)
    a.align(16)
    entries["up_setrt_chk"] = a.cur_va
    a.emit("8b 81 94 00 00 00")  # mov eax, dword ptr [ecx + 0x94]
    a.emit("ff d0")              # call eax
    a.emit("85 c0")              # test eax, eax
    a.jcc("jns", 0x038E7C67)
    a.mov_mem32_imm32(DATA_UP_PREP_OK, 0)
    a.mov_mem32_eax(DATA_LAST_UP_ERR_HR)
    a.inc_mem32(DATA_CNT_UP_PREP_FAIL)
    a.jmp(0x038E7C67)

    # 12. up_settex_chk (from 0x038E7CE2; stack already has stdcall args for SetTexture)
    a.align(16)
    entries["up_settex_chk"] = a.cur_va
    a.emit("8b 81 d0 00 00 00")  # mov eax, dword ptr [ecx + 0xd0]
    a.emit("ff d0")              # call eax
    a.emit("85 c0")              # test eax, eax
    a.jcc("jns", 0x038E7CEA)
    a.mov_mem32_imm32(DATA_UP_PREP_OK, 0)
    a.mov_mem32_eax(DATA_LAST_UP_ERR_HR)
    a.inc_mem32(DATA_CNT_UP_PREP_FAIL)
    a.jmp(0x038E7CEA)

    # 13. up_draw_ok_v3 (called from 0x038E7D74 right after DrawIndexedPrimitive; eax=HR, esi=this)
    a.align(16)
    entries["up_draw_ok_v3"] = a.cur_va
    a.emit("85 c0")  # test eax, eax
    a.jcc("js", "up_draw_v3_fail")
    a.cmp_mem32_imm8(DATA_UP_PREP_OK, 0)
    a.jcc("je", "up_draw_v3_fail")
    a.mov_mem32_imm32(V2_DATA_UP_RENDER_OK, 1)
    a.label("up_draw_v3_fail")
    a.emit("8b 46 48")  # mov eax, dword ptr [esi + 0x48]
    a.emit("8b 08")     # mov ecx, dword ptr [eax]
    a.emit("c3")        # ret

    # 14. matrix_up_active_v3 (called from 0x03847BB9 replacing call 0x03814700; ecx=CND3D*)
    a.align(16)
    entries["matrix_up_active_v3"] = a.cur_va
    a.call(FN_IS_UPSCALE_ACTIVE)
    a.emit("84 c0")  # test al, al
    a.jcc("je", "mat_ret")
    a.cmp_mem32_imm8(V2_DATA_UP_RENDER_OK, 0)
    a.jcc("jne", "mat_ret")
    a.inc_mem32(DATA_CNT_MATRIX_UP_FB)
    a.emit("33 c0")  # xor eax, eax (keep 1x scale for 1x RT[1] fallback)
    a.label("mat_ret")
    a.emit("c3")

    code = a.finalize()
    assert CODE_BASE_VA + len(code) <= CODE_LIMIT_VA, f"code overflow: {len(code):#x}"
    return code, entries


def va_to_off(pe: pefile.PE, va: int) -> int:
    rva = va - IMAGE_BASE
    for s in pe.sections:
        if s.VirtualAddress <= rva < s.VirtualAddress + max(s.Misc_VirtualSize, s.SizeOfRawData):
            return s.PointerToRawData + (rva - s.VirtualAddress)
    raise ValueError(f"VA 0x{va:08x} not mapped")


def make_hook_bytes(site_va: int, orig_len: int, opcode: int, target_va: int) -> bytes:
    assert orig_len >= 5
    rel = target_va - (site_va + 5)
    return bytes([opcode]) + struct.pack("<i", rel) + b"\x90" * (orig_len - 5)


def main():
    ap = argparse.ArgumentParser(description="Build pure D3D9 Fiend War Rosen black-screen v3 candidate EXE.")
    ap.add_argument("--input", required=True, type=Path, help="Input v2 baseline DNF.exe")
    ap.add_argument("--output", required=True, type=Path, help="Output v3 candidate DNF.exe")
    ap.add_argument("--receipt", required=True, type=Path, help="Output build receipt JSON")
    ap.add_argument("--expected-input-sha256", default="", help="Optional strict SHA-256 check on --input")
    args = ap.parse_args()

    src = args.input.resolve(strict=True)
    dst = args.output.resolve()
    rcpt = args.receipt.resolve()
    if dst == src or rcpt == src or dst == rcpt:
        raise ValueError("Output and receipt paths must not overwrite --input or each other")

    raw = bytearray(src.read_bytes())
    in_sha = hashlib.sha256(raw).hexdigest().upper()
    if args.expected_input_sha256 and in_sha != args.expected_input_sha256.upper():
        raise RuntimeError(f"input SHA256 mismatch: {in_sha} != {args.expected_input_sha256.upper()}")

    pe = pefile.PE(data=bytes(raw), fast_load=True)
    code, entries = build_helpers()

    cc_off = va_to_off(pe, CODE_BASE_VA)
    assert all(b == 0 for b in raw[cc_off : cc_off + len(code)]), "non-zero bytes in .vrreset v3 cave"
    data_off = va_to_off(pe, DATA_VA)
    assert all(b == 0 for b in raw[data_off : data_off + DATA_SIZE]), "non-zero bytes in .a4rw v3 block"

    raw[cc_off : cc_off + len(code)] = code

    sec_updates = []
    for s in pe.sections:
        nm = s.Name.rstrip(b"\x00").decode("latin1")
        if nm == CODE_SECTION:
            needed = (CODE_BASE_VA - IMAGE_BASE - s.VirtualAddress) + len(code)
            if s.Misc_VirtualSize < needed:
                vsize_off = s.get_file_offset() + 8
                struct.pack_into("<I", raw, vsize_off, needed)
                sec_updates.append({
                    "section": nm,
                    "old_vsize": f"0x{s.Misc_VirtualSize:x}",
                    "new_vsize": f"0x{needed:x}",
                    "vsize_file_offset": f"0x{vsize_off:08x}",
                })
        elif nm == DATA_SECTION:
            needed = (DATA_VA - IMAGE_BASE - s.VirtualAddress) + DATA_SIZE
            if s.Misc_VirtualSize < needed:
                vsize_off = s.get_file_offset() + 8
                struct.pack_into("<I", raw, vsize_off, needed)
                sec_updates.append({
                    "section": nm,
                    "old_vsize": f"0x{s.Misc_VirtualSize:x}",
                    "new_vsize": f"0x{needed:x}",
                    "vsize_file_offset": f"0x{vsize_off:08x}",
                })

    hook_records = []
    for name, (va, expected, opcode) in HOOK_SITES.items():
        off = va_to_off(pe, va)
        actual = bytes(raw[off : off + len(expected)])
        assert actual == expected, f"site {name} @ 0x{va:08x} mismatch: got {actual.hex()} want {expected.hex()}"
        patched = make_hook_bytes(va, len(expected), opcode, entries[name])
        raw[off : off + len(expected)] = patched
        hook_records.append({
            "name": name,
            "va": f"0x{va:08x}",
            "file_offset": f"0x{off:08x}",
            "size": len(expected),
            "orig_hex": expected.hex(),
            "patched_hex": patched.hex(),
            "helper_va": f"0x{entries[name]:08x}",
        })

    pe_out = pefile.PE(data=bytes(raw), fast_load=True)
    csum = pe_out.generate_checksum()
    csum_off = pe_out.OPTIONAL_HEADER.get_file_offset() + 64
    struct.pack_into("<I", raw, csum_off, csum)

    dst.parent.mkdir(parents=True, exist_ok=True)
    dst.write_bytes(raw)
    out_sha = hashlib.sha256(raw).hexdigest().upper()

    md = Cs(CS_ARCH_X86, CS_MODE_32)
    decoded_bytes = sum(ins.size for ins in md.disasm(code, CODE_BASE_VA))
    assert decoded_bytes == len(code), f"capstone decode mismatch {decoded_bytes} != {len(code)}"

    receipt = {
        "input_name": src.name,
        "input_sha256": in_sha,
        "output_name": dst.name,
        "output_sha256": out_sha,
        "size_bytes": len(raw),
        "pe_checksum": f"0x{csum:08x}",
        "checksum_file_offset": f"0x{csum_off:08x}",
        "code_cave": {
            "section": CODE_SECTION,
            "start_va": f"0x{CODE_BASE_VA:08x}",
            "end_va": f"0x{CODE_BASE_VA + len(code):08x}",
            "file_offset": f"0x{cc_off:08x}",
            "size": len(code),
            "remaining_slack": CODE_LIMIT_VA - (CODE_BASE_VA + len(code)),
        },
        "data_block": {
            "section": DATA_SECTION,
            "start_va": f"0x{DATA_VA:08x}",
            "size": DATA_SIZE,
            "slots": {
                "DATA_SE_PREP_OK": f"0x{DATA_SE_PREP_OK:08x}",
                "DATA_UP_PREP_OK": f"0x{DATA_UP_PREP_OK:08x}",
                "DATA_CNT_IB_LOCK_FAIL": f"0x{DATA_CNT_IB_LOCK_FAIL:08x}",
                "DATA_LAST_IB_LOCK_HR": f"0x{DATA_LAST_IB_LOCK_HR:08x}",
                "DATA_CNT_VB_LOCK_FAIL": f"0x{DATA_CNT_VB_LOCK_FAIL:08x}",
                "DATA_LAST_VB_LOCK_HR": f"0x{DATA_LAST_VB_LOCK_HR:08x}",
                "DATA_CNT_SB_OVERFLOW_GUARD": f"0x{DATA_CNT_SB_OVERFLOW_GUARD:08x}",
                "DATA_CNT_PRESENT_ERR": f"0x{DATA_CNT_PRESENT_ERR:08x}",
                "DATA_LAST_PRESENT_HR": f"0x{DATA_LAST_PRESENT_HR:08x}",
                "DATA_CNT_SE_PREP_FAIL": f"0x{DATA_CNT_SE_PREP_FAIL:08x}",
                "DATA_LAST_SE_ERR_HR": f"0x{DATA_LAST_SE_ERR_HR:08x}",
                "DATA_CNT_UP_PREP_FAIL": f"0x{DATA_CNT_UP_PREP_FAIL:08x}",
                "DATA_LAST_UP_ERR_HR": f"0x{DATA_LAST_UP_ERR_HR:08x}",
                "DATA_CNT_RT23_HEAL": f"0x{DATA_CNT_RT23_HEAL:08x}",
                "DATA_CNT_MATRIX_UP_FB": f"0x{DATA_CNT_MATRIX_UP_FB:08x}",
            },
        },
        "section_header_updates": sec_updates,
        "hook_sites": hook_records,
    }
    rcpt.parent.mkdir(parents=True, exist_ok=True)
    rcpt.write_text(json.dumps(receipt, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    print(f"Built {dst} (SHA256={out_sha}, hooks={len(hook_records)}, cave={len(code)}B, remaining={CODE_LIMIT_VA - (CODE_BASE_VA + len(code))}B, csum=0x{csum:08x})")


if __name__ == "__main__":
    main()
