#!/usr/bin/env python3
"""
Pure DNF.exe patch for DNF Xiaoyue Account Statistics UI V2 Refactor & Beautification:
  - Refactored 644x514 (630x502 inner) AccountStats.xui in-place at 0x06F21300..0x06F2B49A
    paired with 1:1 native pixel NPK ImagePacks2/sprite_interface_privateaccountstats001.NPK
  - AccountStatsBeautifySync hook in .bp0 slack (0x06F20560) called from 0x06F1E08D (SEH-guarded RefreshUI):
    highlights active Period Tab (PS_TAB_ACT_0..2), active Group Tab (PS_GRP_ACT_0..4),
    and dynamically shows exact KPI cards (PS_CARD_0..4 -> 2/3/3/4/5 per group)

Verifies:
  - XML parse + full required control ID inventory
  - Capstone disassembly of patched call site and hook cave
  - Unicorn x86-32 emulation of AccountStatsBeautifySync (all 15 tab/group states + out-of-range + null/invalid guards)
  - PE CheckSum + Windows CreateFileMappingW(SEC_IMAGE_NO_EXECUTE) (on Windows)
"""
import argparse
import ctypes
import hashlib
import json
import os
import struct
import xml.etree.ElementTree as ET
from pathlib import Path

from capstone import Cs, CS_ARCH_X86, CS_MODE_32
import pefile
import unicorn as uc
from unicorn import x86_const as x86

IMG_BASE = 0x00400000
XML_VA = 0x06F21300
XML_SLOT_LEN = 41370  # 0x06F21300..0x06F2B49A (followed by 6 NULs then L"UI/LocalPlayerStats/AccountStats.xui")

REFRESH_CALL_SITE = 0x06F1E08D
ORIG_REFRESH_VA = 0x06F19120
FIND_CONTROL_VA = 0x06F14810
IS_VALID_PTR_VA = 0x06F189D0
ACTIVE_TAB_ADDR = 0x06F64170
ACTIVE_GRP_ADDR = 0x06F64014

CAVE_VA = 0x06F20560
CAVE_LIMIT = 0x06F21000

IMG_PACK = "Interface/privateaccountstats001/accountstats.img"


def build_refactored_xui() -> str:
    """Build clean, well-formed, 1:1 native-pixel AccountStats.xui."""
    lines = [
        "<?xml version='1.0' encoding='utf-8'?>",
        '<ROOT ScriptVer="1.0">',
        '  <TOOL ToolVer="1.0.0.1" />',
        (
            '  <POPUPWINDOW HAlign="STR:CENTER" VAlign="STR:MIDDLE" AlignOffset="VECTOR:0, 0" '
            'Size="VECTOR:644, 514" IsShowTitleBar="BOOL:true" IsShowCloseButton="BOOL:false" '
            'TitleString="STR:DNF小悦 · 账号统计" TitleAccessoryType="NUM:-1" TileType="NUM:0" '
            'TileStartingFrame="NUM:97" TileSize="VECTOR:12, 13" TileOffset_="VECTOR:11, 11" '
            'GrayLine="NUM:0" GuideLinkIndex="NUM:0" TailPos="NUM:0" TitleStrStartPos="NUM:0" '
            'UserImagePackName="STR:Interface/WindowCommon.img" />'
        ),
        '  <CONTROL>',
        (
            f'    <CNUIControlImage ID="STR:PS_BG" Pos="VECTOR:-1, -1" Size="VECTOR:630, 502" '
            f'ImagePack="STR:{IMG_PACK}" imageIndex="NUM:0" imageAutoResize="BOOL:false" IsEnable="BOOL:false" />'
        ),
        (
            '    <CNUIControlText ID="STR:PS_ACCOUNT" Pos="VECTOR:44, 18" Size="VECTOR:564, 15" '
            'IsEnable="BOOL:false" font="STR:system font" string="STR:正在识别冒险团……" '
            'stringLenth="NUM:564" lineNum="NUM:1" lineGap="NUM:0" sortType="NUM:0" '
            'TextColor="COLOR:246, 224, 168" isBold="BOOL:true" isOutLine="BOOL:true" isSortToEachLine="BOOL:false" />'
        ),
    ]

    def add_btn(cid, x, y, w, h, label, up_idx, visible=True):
        vis = "" if visible else ' IsVisible="BOOL:false"'
        lines.append(
            f'    <CNButton ID="STR:{cid}" Pos="VECTOR:{x}, {y}" Size="VECTOR:{w}, {h}" '
            f'ButtonDrawType="STR:NORMALIMAGE" ButtonName="STR:{label}" FontTypeStr="STR:system font" '
            f'IsFontShadow="BOOL:true" ImagePack="STR:{IMG_PACK}" '
            f'UpImg="NUM:{up_idx}" OverImg="NUM:{up_idx+1}" DownImg="NUM:{up_idx+2}" DisableImg="NUM:{up_idx+3}"{vis} />'
        )

    def add_img(cid, x, y, w, h, idx, visible=True):
        vis = "" if visible else ' IsVisible="BOOL:false"'
        lines.append(
            f'    <CNUIControlImage ID="STR:{cid}" Pos="VECTOR:{x}, {y}" Size="VECTOR:{w}, {h}" '
            f'ImagePack="STR:{IMG_PACK}" imageIndex="NUM:{idx}" imageAutoResize="BOOL:false" '
            f'IsEnable="BOOL:false"{vis} />'
        )

    def add_txt(cid, x, y, w, h, text, color, align=0, bold=False, outline=False, visible=True):
        b = "true" if bold else "false"
        o = "true" if outline else "false"
        vis = "" if visible else ' IsVisible="BOOL:false"'
        lines.append(
            f'    <CNUIControlText ID="STR:{cid}" Pos="VECTOR:{x}, {y}" Size="VECTOR:{w}, {h}" '
            f'IsEnable="BOOL:false" font="STR:system font" string="STR:{text}" '
            f'stringLenth="NUM:{w}" lineNum="NUM:1" lineGap="NUM:0" sortType="NUM:{align}" '
            f'TextColor="COLOR:{color}" isBold="BOOL:{b}" isOutLine="BOOL:{o}" '
            f'isSortToEachLine="BOOL:false"{vis} />'
        )

    # Period tabs (今日 / 本周 / 累计) + active golden overlays
    for i, lbl in enumerate(("今日", "本周", "累计")):
        tx = 22 + i * 74
        add_btn(f"PS_TAB_{i}", tx, 44, 68, 24, lbl, 1)
        add_img(f"PS_TAB_ACT_{i}", tx, 44, 68, 24, 5, visible=(i == 0))

    add_txt("PS_RANGE", 304, 50, 298, 14, "", "162, 198, 232", align=1)

    # Category Group tabs (通关 / 装备 / 消耗 / 史诗来源 / 金币明细) + active golden overlays
    for j, lbl in enumerate(("通关", "装备", "消耗", "史诗来源", "金币明细")):
        gx = 14 + j * 122
        add_btn(f"PS_GROUP_{j}", gx, 84, 114, 26, lbl, 6)
        add_img(f"PS_GRP_ACT_{j}", gx, 84, 114, 26, 10, visible=(j == 0))

    # Account Summary KPI Section
    add_txt("PS_SUMMARY_TITLE", 34, 124, 570, 15, "账号汇总", "242, 206, 132", align=0, bold=True, outline=True)

    # 5 Dynamic KPI cards (frames 11..15) + centered labels & bold ivory-gold values
    for k in range(5):
        kx = 22 + k * 119
        add_img(f"PS_CARD_{k}", kx, 146, 110, 60, 11 + k, visible=(k < 2))
        add_txt(f"PS_LABEL_{k}", kx + 6, 154, 98, 14, "", "176, 196, 224", align=1)
        add_txt(f"PS_VALUE_{k}", kx + 6, 181, 98, 16, "", "255, 242, 198", align=1, bold=True, outline=True)

    # Character Contribution Toolbar
    add_txt("PS_ROLE_TITLE", 34, 229, 316, 15, "角色贡献", "242, 206, 132", align=0, bold=True, outline=True)
    add_btn("PS_SORT_MENU", 360, 224, 108, 24, "排序", 16)
    add_btn("PS_ROLE_MODE", 476, 224, 132, 24, "全部／有记录", 20)

    # Table Column Headers (6 cols: Role + up to 5 metrics)
    col_xs = (24, 186, 272, 358, 444, 530)
    col_ws = (156, 80, 80, 80, 80, 80)
    for c in range(6):
        add_txt(
            f"PS_COL_{c}",
            col_xs[c],
            260,
            col_ws[c],
            14,
            "角色" if c == 0 else "",
            "228, 202, 142",
            align=0 if c == 0 else 1,
            bold=True,
        )

    # 7 Character Contribution Rows (20px row pitch, aligned with zebra bands in PS_BG)
    for r in range(7):
        ry = 283 + r * 20
        for c in range(6):
            add_txt(
                f"PS_CELL_{r}_{c}",
                col_xs[c],
                ry,
                col_ws[c],
                14,
                "",
                "242, 244, 250" if c == 0 else "222, 232, 245",
                align=0 if c == 0 else 1,
            )

    # Bottom Action Bar
    add_btn("PS_PREV", 14, 436, 64, 26, "上一页", 24)
    add_btn("PS_NEXT", 84, 436, 64, 26, "下一页", 24)
    add_txt("PS_PAGE", 156, 442, 146, 14, "", "192, 204, 222", align=1)
    add_btn("PS_RANK", 310, 436, 74, 26, "排行榜", 28)
    add_btn("PS_BATTLEPASS", 390, 436, 74, 26, "战令", 32)
    add_btn("PS_REFRESH", 470, 436, 68, 26, "刷新", 36)
    add_btn("PS_CLOSE", 544, 436, 72, 26, "关闭", 40)

    # Status Bar Footer
    add_txt("PS_STATUS", 22, 474, 586, 14, "", "152, 174, 202", align=0)

    # Sort Dropdown Overlay (rendered last -> always above table)
    for i in range(5):
        sy = 250 + i * 24
        add_btn(f"PS_SORT_{i}", 354, sy, 120, 24, "", 44, visible=False)
        add_txt(f"PS_SORT_TEXT_{i}", 362, sy + 5, 104, 14, "", "238, 234, 218", align=0, visible=False)

    lines.append("  </CONTROL>")
    lines.append("</ROOT>")
    return "\r\n".join(lines)


def validate_xui(xml_text: str):
    root = ET.fromstring(xml_text)
    ids = set()
    for elem in root.iter():
        cid = elem.attrib.get("ID", "")
        if cid.startswith("STR:"):
            ids.add(cid[4:])
    required = {
        "PS_BG",
        "PS_ACCOUNT",
        "PS_RANGE",
        "PS_SUMMARY_TITLE",
        "PS_ROLE_TITLE",
        "PS_ROLE_MODE",
        "PS_SORT_MENU",
        "PS_PREV",
        "PS_NEXT",
        "PS_RANK",
        "PS_BATTLEPASS",
        "PS_REFRESH",
        "PS_CLOSE",
        "PS_PAGE",
        "PS_STATUS",
    }
    for i in range(3):
        required.add(f"PS_TAB_{i}")
        required.add(f"PS_TAB_ACT_{i}")
    for j in range(5):
        required.add(f"PS_GROUP_{j}")
        required.add(f"PS_GRP_ACT_{j}")
        required.add(f"PS_CARD_{j}")
        required.add(f"PS_LABEL_{j}")
        required.add(f"PS_VALUE_{j}")
        required.add(f"PS_SORT_{j}")
        required.add(f"PS_SORT_TEXT_{j}")
    for c in range(6):
        required.add(f"PS_COL_{c}")
    for r in range(7):
        for c in range(6):
            required.add(f"PS_CELL_{r}_{c}")
    missing = sorted(required - ids)
    assert not missing, f"Missing required XUI control IDs: {missing}"
    raw = xml_text.encode("utf-8")
    assert len(raw) + 1 <= XML_SLOT_LEN, f"XUI too big: {len(raw)+1} > {XML_SLOT_LEN}"
    return raw, len(ids)


class Emitter:
    def __init__(self, base_va: int):
        self.base_va = base_va
        self.data = bytearray()
        self.labels = {}
        self.fixups = []

    @property
    def va(self) -> int:
        return self.base_va + len(self.data)

    def align(self, n: int, pad_byte: int = 0x00):
        rem = (-self.va) % n
        if rem:
            self.data.extend(bytes([pad_byte]) * rem)

    def label(self, name: str):
        assert name not in self.labels
        self.labels[name] = self.va

    def emit(self, hx: str):
        self.data.extend(bytes.fromhex(hx))

    def imm32(self, val: int):
        self.data.extend(struct.pack("<I", val))

    def rel32_call(self, target):
        self.emit("e8")
        self.fixups.append((len(self.data), target))
        self.imm32(0)

    def branch(self, opcode_hex: str, target):
        self.emit(opcode_hex)
        self.fixups.append((len(self.data), target))
        self.imm32(0)

    def resolve(self):
        for off, target in self.fixups:
            dest = self.labels[target] if isinstance(target, str) else target
            struct.pack_into("<i", self.data, off, dest - (self.base_va + off + 4))
        assert self.va <= CAVE_LIMIT, f"cave overflow: {self.va:#x} > {CAVE_LIMIT:#x}"


def build_sync_cave():
    """
    Emit AccountStatsBeautifySync at CAVE_VA (0x06F20560):
      1. call ORIG_REFRESH_VA (0x06F19120)
      2. Sync PS_TAB_ACT_0..2 visibility to [0x06F64170]
      3. Sync PS_GRP_ACT_0..4 visibility to [0x06F64014]
      4. Sync PS_CARD_0..4 visibility to kCardCounts[[0x06F64014]] = {2,3,3,4,5}
    """
    e = Emitter(CAVE_VA)

    tab_names = [f"PS_TAB_ACT_{i}" for i in range(3)]
    grp_names = [f"PS_GRP_ACT_{j}" for j in range(5)]
    card_names = [f"PS_CARD_{k}" for k in range(5)]

    for nm in tab_names + grp_names + card_names:
        e.align(2, 0x00)
        e.label("s_" + nm)
        e.data.extend((nm + "\0").encode("utf-16le"))

    e.align(4, 0x00)
    e.label("tbl_tab")
    for nm in tab_names:
        e.imm32(e.labels["s_" + nm])

    e.label("tbl_grp")
    for nm in grp_names:
        e.imm32(e.labels["s_" + nm])

    e.label("tbl_card")
    for nm in card_names:
        e.imm32(e.labels["s_" + nm])

    e.label("card_counts")
    e.data.extend(bytes([2, 3, 3, 4, 5]))

    # Helper: void __cdecl set_vis(const wchar_t* id, uint32_t vis)
    e.align(16, 0x90)
    e.label("set_vis")
    e.emit("56")                    # push esi
    e.emit("8b 44 24 08")           # mov eax, [esp+8] (id)
    e.emit("50")                    # push eax
    e.rel32_call(FIND_CONTROL_VA)   # call FindControl
    e.emit("83 c4 04")              # add esp, 4
    e.emit("8b f0")                 # mov esi, eax (ctrl)
    e.emit("6a 14")                 # push 0x14
    e.emit("56")                    # push esi
    e.rel32_call(IS_VALID_PTR_VA)   # call IsValidPtr(ctrl, 0x14)
    e.emit("83 c4 08")              # add esp, 8
    e.emit("84 c0")                 # test al, al
    e.branch("0f 84", "sv_done")    # jz sv_done
    e.emit("6a 10")                 # push 0x10
    e.emit("ff 36")                 # push dword ptr [esi] (vtable)
    e.rel32_call(IS_VALID_PTR_VA)   # call IsValidPtr(vtable, 0x10)
    e.emit("83 c4 08")              # add esp, 8
    e.emit("84 c0")                 # test al, al
    e.branch("0f 84", "sv_done")    # jz sv_done
    e.emit("8b 06")                 # mov eax, [esi] (vtable)
    e.emit("ff 74 24 0c")           # push dword ptr [esp+0xc] (vis)
    e.emit("8b ce")                 # mov ecx, esi (this)
    e.emit("ff 50 08")              # call dword ptr [eax+8] (SetVisible __thiscall)
    e.label("sv_done")
    e.emit("5e")                    # pop esi
    e.emit("c3")                    # ret

    # Entry: void __cdecl AccountStatsBeautifySync()
    e.align(16, 0x90)
    e.label("entry")
    e.rel32_call(ORIG_REFRESH_VA)   # call original RefreshUI (0x06F19120)
    e.emit("53 56 57")              # push ebx; push esi; push edi

    # Loop 1: Period Tab Active Overlays (i = 0..2, vis = (i == [ACTIVE_TAB_ADDR]))
    e.emit("8b 1d")                 # mov ebx, dword ptr [ACTIVE_TAB_ADDR]
    e.imm32(ACTIVE_TAB_ADDR)
    e.emit("31 f6")                 # xor esi, esi
    e.label("loop_tab")
    e.emit("31 c0")                 # xor eax, eax
    e.emit("39 de")                 # cmp esi, ebx
    e.emit("0f 94 c0")              # sete al
    e.emit("50")                    # push eax (vis)
    e.emit("ff 34 b5")              # push dword ptr [esi*4 + tbl_tab]
    e.imm32(e.labels["tbl_tab"])
    e.rel32_call("set_vis")
    e.emit("83 c4 08")              # add esp, 8
    e.emit("46")                    # inc esi
    e.emit("83 fe 03")              # cmp esi, 3
    e.branch("0f 82", "loop_tab")   # jb loop_tab

    # Loop 2: Group Tab Active Overlays (j = 0..4, vis = (j == [ACTIVE_GRP_ADDR]))
    e.emit("8b 1d")                 # mov ebx, dword ptr [ACTIVE_GRP_ADDR]
    e.imm32(ACTIVE_GRP_ADDR)
    e.emit("31 f6")                 # xor esi, esi
    e.label("loop_grp")
    e.emit("31 c0")                 # xor eax, eax
    e.emit("39 de")                 # cmp esi, ebx
    e.emit("0f 94 c0")              # sete al
    e.emit("50")                    # push eax (vis)
    e.emit("ff 34 b5")              # push dword ptr [esi*4 + tbl_grp]
    e.imm32(e.labels["tbl_grp"])
    e.rel32_call("set_vis")
    e.emit("83 c4 08")              # add esp, 8
    e.emit("46")                    # inc esi
    e.emit("83 fe 05")              # cmp esi, 5
    e.branch("0f 82", "loop_grp")   # jb loop_grp

    # Loop 3: Dynamic KPI Cards (k = 0..4, vis = (k < ncards))
    e.emit("31 ff")                 # xor edi, edi
    e.emit("83 fb 05")              # cmp ebx, 5
    e.branch("0f 83", "cards_go")   # jae cards_go
    e.emit("0f b6 bb")              # movzx edi, byte ptr [ebx + card_counts]
    e.imm32(e.labels["card_counts"])
    e.label("cards_go")
    e.emit("31 f6")                 # xor esi, esi
    e.label("loop_card")
    e.emit("31 c0")                 # xor eax, eax
    e.emit("39 fe")                 # cmp esi, edi
    e.emit("0f 92 c0")              # setb al
    e.emit("50")                    # push eax (vis)
    e.emit("ff 34 b5")              # push dword ptr [esi*4 + tbl_card]
    e.imm32(e.labels["tbl_card"])
    e.rel32_call("set_vis")
    e.emit("83 c4 08")              # add esp, 8
    e.emit("46")                    # inc esi
    e.emit("83 fe 05")              # cmp esi, 5
    e.branch("0f 82", "loop_card")  # jb loop_card

    e.emit("5f 5e 5b c3")           # pop edi; pop esi; pop ebx; ret
    e.resolve()
    return e


def update_pe_checksum(path: Path) -> int:
    raw = bytearray(path.read_bytes())
    pe_off = struct.unpack_from("<I", raw, 0x3C)[0]
    if os.name == "nt":
        imagehlp = ctypes.WinDLL("imagehlp.dll")
        header_sum = ctypes.c_ulong(0)
        check_sum = ctypes.c_ulong(0)
        buf = (ctypes.c_char * len(raw)).from_buffer(raw)
        res = imagehlp.CheckSumMappedFile(buf, len(raw), ctypes.byref(header_sum), ctypes.byref(check_sum))
        assert res != 0, "CheckSumMappedFile failed"
        csum_val = check_sum.value
    else:
        csum_val = pefile.PE(data=bytes(raw), fast_load=True).generate_checksum()
    struct.pack_into("<I", raw, pe_off + 24 + 64, csum_val)
    path.write_bytes(raw)
    return csum_val


def verify_windows_sec_image(path: Path) -> str:
    if os.name != "nt":
        return "SKIPPED (non-Windows)"
    import msvcrt

    kernel32 = ctypes.WinDLL("kernel32.dll", use_last_error=True)
    SEC_IMAGE_NO_EXECUTE = 0x11000000
    PAGE_READONLY = 0x02
    with path.open("rb") as f:
        hfile = msvcrt.get_osfhandle(f.fileno())
        hmap = kernel32.CreateFileMappingW(
            ctypes.c_void_p(hfile), None, PAGE_READONLY | SEC_IMAGE_NO_EXECUTE, 0, 0, None
        )
        assert hmap, f"CreateFileMappingW(SEC_IMAGE_NO_EXECUTE) failed: err={ctypes.get_last_error()}"
        kernel32.CloseHandle(ctypes.c_void_p(hmap))
    return "PASS"


def run_unicorn_tests(candidate_bytes: bytes, pe: pefile.PE, cave_emitter: Emitter) -> int:
    """Emulate AccountStatsBeautifySync in Unicorn x86-32 across all (tab, grp) states + guards."""
    bp0_off = pe.get_offset_from_rva(0x06F06000 - IMG_BASE)
    bp0_bytes = candidate_bytes[bp0_off : bp0_off + 0x1B000]

    card_expected = {0: 2, 1: 3, 2: 3, 3: 4, 4: 5, 9: 0}
    test_cases = [(t, g, False) for t in range(3) for g in range(5)]
    test_cases.append((9, 9, False))  # out-of-range tab/grp
    test_cases.append((1, 2, True))   # null/invalid controls guard

    for tab_val, grp_val, null_mode in test_cases:
        mu = uc.Uc(uc.UC_ARCH_X86, uc.UC_MODE_32)
        mu.mem_map(0x06F06000, 0x1B000)
        mu.mem_write(0x06F06000, bp0_bytes)
        mu.mem_map(0x06F64000, 0x2000)
        mu.mem_write(ACTIVE_TAB_ADDR, struct.pack("<I", tab_val))
        mu.mem_write(ACTIVE_GRP_ADDR, struct.pack("<I", grp_val))

        STACK_BASE = 0x00100000
        mu.mem_map(STACK_BASE, 0x10000)
        HEAP_BASE = 0x00200000
        mu.mem_map(HEAP_BASE, 0x10000)

        VTBL_ADDR = HEAP_BASE + 0x100
        SETVIS_STUB = HEAP_BASE + 0x200
        RET_SENTINEL = HEAP_BASE + 0x300
        mu.mem_write(VTBL_ADDR + 8, struct.pack("<I", SETVIS_STUB))
        mu.mem_write(SETVIS_STUB, b"\xc2\x04\x00")
        mu.mem_write(RET_SENTINEL, b"\x90")

        ctrl_by_name = {}
        name_by_ctrl = {}
        all_names = (
            [f"PS_TAB_ACT_{i}" for i in range(3)]
            + [f"PS_GRP_ACT_{j}" for j in range(5)]
            + [f"PS_CARD_{k}" for k in range(5)]
        )
        for idx, nm in enumerate(all_names):
            caddr = HEAP_BASE + 0x1000 + idx * 0x40
            mu.mem_write(caddr, struct.pack("<I", VTBL_ADDR))
            ctrl_by_name[nm] = caddr
            name_by_ctrl[caddr] = nm

        state = {"orig_called": 0, "vis": {}}

        def read_wstr(addr):
            out = []
            for k in range(64):
                ch = struct.unpack_from("<H", mu.mem_read(addr + k * 2, 2))[0]
                if ch == 0:
                    break
                out.append(chr(ch))
            return "".join(out)

        mu.mem_write(ORIG_REFRESH_VA, b"\xc3")
        mu.mem_write(FIND_CONTROL_VA, b"\xc3")
        mu.mem_write(IS_VALID_PTR_VA, b"\xc3")

        def code_hook(u, address, size, user_data):
            if address == ORIG_REFRESH_VA:
                state["orig_called"] += 1
            elif address == FIND_CONTROL_VA:
                esp = u.reg_read(x86.UC_X86_REG_ESP)
                id_ptr = struct.unpack("<I", u.mem_read(esp + 4, 4))[0]
                nm = read_wstr(id_ptr)
                if null_mode and nm in ("PS_TAB_ACT_1", "PS_CARD_0"):
                    u.reg_write(x86.UC_X86_REG_EAX, 0)
                else:
                    u.reg_write(x86.UC_X86_REG_EAX, ctrl_by_name.get(nm, 0))
            elif address == IS_VALID_PTR_VA:
                esp = u.reg_read(x86.UC_X86_REG_ESP)
                ptr = struct.unpack("<I", u.mem_read(esp + 4, 4))[0]
                ok = 1 if (HEAP_BASE <= ptr < HEAP_BASE + 0x10000) else 0
                u.reg_write(x86.UC_X86_REG_EAX, ok)
            elif address == SETVIS_STUB:
                ecx = u.reg_read(x86.UC_X86_REG_ECX)
                esp = u.reg_read(x86.UC_X86_REG_ESP)
                vis = struct.unpack("<I", u.mem_read(esp + 4, 4))[0]
                state["vis"][name_by_ctrl[ecx]] = vis

        mu.hook_add(uc.UC_HOOK_CODE, code_hook)

        esp0 = STACK_BASE + 0x8000
        mu.mem_write(esp0, struct.pack("<I", RET_SENTINEL))
        mu.reg_write(x86.UC_X86_REG_ESP, esp0)
        mu.reg_write(x86.UC_X86_REG_EBX, 0x11112222)
        mu.reg_write(x86.UC_X86_REG_ESI, 0x33334444)
        mu.reg_write(x86.UC_X86_REG_EDI, 0x55556666)

        mu.emu_start(cave_emitter.labels["entry"], RET_SENTINEL, timeout=2_000_000)

        assert state["orig_called"] == 1
        assert mu.reg_read(x86.UC_X86_REG_ESP) == esp0 + 4
        assert mu.reg_read(x86.UC_X86_REG_EBX) == 0x11112222
        assert mu.reg_read(x86.UC_X86_REG_ESI) == 0x33334444
        assert mu.reg_read(x86.UC_X86_REG_EDI) == 0x55556666

        for i in range(3):
            nm = f"PS_TAB_ACT_{i}"
            if null_mode and nm == "PS_TAB_ACT_1":
                assert nm not in state["vis"]
            else:
                assert state["vis"][nm] == (1 if i == tab_val else 0), (tab_val, grp_val, nm, state["vis"])
        for j in range(5):
            nm = f"PS_GRP_ACT_{j}"
            assert state["vis"][nm] == (1 if j == grp_val else 0), (tab_val, grp_val, nm, state["vis"])
        ncards = card_expected[grp_val]
        for k in range(5):
            nm = f"PS_CARD_{k}"
            if null_mode and nm == "PS_CARD_0":
                assert nm not in state["vis"]
            else:
                assert state["vis"][nm] == (1 if k < ncards else 0), (tab_val, grp_val, nm, state["vis"])

    return len(test_cases)


def main():
    parser = argparse.ArgumentParser(
        description="Apply AccountStats V2 XUI refactor & AccountStatsBeautifySync hook to DNF.exe."
    )
    parser.add_argument("--input", required=True, type=Path, help="Input baseline DNF.exe")
    parser.add_argument("--output", required=True, type=Path, help="Output patched DNF.exe")
    parser.add_argument("--receipt", required=True, type=Path, help="Output verification & build report JSON")
    parser.add_argument("--xui-output", type=Path, default=None, help="Optional path to dump generated AccountStats.xui")
    parser.add_argument("--expected-base-sha256", default="", help="Optional strict SHA-256 check on --input")
    args = parser.parse_args()

    in_exe = args.input.resolve(strict=True)
    out_exe = args.output.resolve()
    receipt_path = args.receipt.resolve()
    xui_out = args.xui_output.resolve() if args.xui_output is not None else None

    if out_exe == in_exe or receipt_path == in_exe or out_exe == receipt_path:
        raise ValueError("Output and receipt paths must not overwrite --input or each other")
    if xui_out is not None and xui_out in (in_exe, out_exe, receipt_path):
        raise ValueError("--xui-output must not collide with --input, --output, or --receipt")

    src = in_exe.read_bytes()
    base_sha = hashlib.sha256(src).hexdigest()
    if args.expected_base_sha256 and base_sha.lower() != args.expected_base_sha256.lower():
        raise RuntimeError(f"Base EXE SHA-256 mismatch: {base_sha} != {args.expected_base_sha256}")

    pe = pefile.PE(data=src, fast_load=True)
    out = bytearray(src)

    # 1. Build & validate refactored AccountStats.xui and write in-place at 0x06F21300
    xui_text = build_refactored_xui()
    xui_bytes, xui_control_count = validate_xui(xui_text)
    if xui_out is not None:
        xui_out.parent.mkdir(parents=True, exist_ok=True)
        xui_out.write_bytes(xui_bytes)

    xml_off = pe.get_offset_from_rva(XML_VA - IMG_BASE)
    orig_xml = bytes(out[xml_off : xml_off + XML_SLOT_LEN])
    assert orig_xml.startswith(b"<?xml version='1.0' encoding='utf-8'?>\r\n<ROOT"), "Original XML prefix mismatch"
    assert orig_xml.endswith(b"</ROOT>"), "Original XML suffix mismatch"
    padded_xml = xui_bytes + b"\x00" * (XML_SLOT_LEN - len(xui_bytes))
    assert len(padded_xml) == XML_SLOT_LEN
    out[xml_off : xml_off + XML_SLOT_LEN] = padded_xml

    # 2. Emit AccountStatsBeautifySync cave in .bp0 slack and hook 0x06F1E08D
    cave = build_sync_cave()
    cave_off = pe.get_offset_from_rva(CAVE_VA - IMG_BASE)
    assert all(b == 0 for b in out[cave_off : cave_off + len(cave.data)]), ".bp0 slack is not zero-filled"
    out[cave_off : cave_off + len(cave.data)] = cave.data

    call_off = pe.get_offset_from_rva(REFRESH_CALL_SITE - IMG_BASE)
    expected_call = b"\xe8" + struct.pack("<i", ORIG_REFRESH_VA - REFRESH_CALL_SITE - 5)
    assert bytes(out[call_off : call_off + 5]) == expected_call, "Unexpected RefreshUI call bytes"
    new_call = b"\xe8" + struct.pack("<i", cave.labels["entry"] - REFRESH_CALL_SITE - 5)
    out[call_off : call_off + 5] = new_call

    out_exe.parent.mkdir(parents=True, exist_ok=True)
    out_exe.write_bytes(out)
    pe_checksum = update_pe_checksum(out_exe)
    final_bytes = out_exe.read_bytes()
    final_sha = hashlib.sha256(final_bytes).hexdigest()

    # 3. Capstone disassembly sanity check
    md = Cs(CS_ARCH_X86, CS_MODE_32)
    entry_off = pe.get_offset_from_rva(cave.labels["entry"] - IMG_BASE)
    entry_ins = list(md.disasm(final_bytes[entry_off : entry_off + 24], cave.labels["entry"]))
    assert entry_ins[0].mnemonic == "call" and f"{ORIG_REFRESH_VA:#x}" in entry_ins[0].op_str

    # 4. Windows SEC_IMAGE_NO_EXECUTE loader check
    sec_image_status = verify_windows_sec_image(out_exe)

    # 5. Unicorn x86-32 emulation tests
    sync_cases = run_unicorn_tests(final_bytes, pe, cave)

    report = {
        "base_name": in_exe.name,
        "base_sha256": base_sha,
        "output_name": out_exe.name,
        "output_size": len(final_bytes),
        "output_sha256": final_sha,
        "pe_checksum": f"{pe_checksum:#010x}",
        "sec_image_no_execute": sec_image_status,
        "xui": {
            "va": f"{XML_VA:#010x}",
            "slot_bytes": XML_SLOT_LEN,
            "used_bytes": len(xui_bytes),
            "remaining_zero_bytes": XML_SLOT_LEN - len(xui_bytes),
            "control_count": xui_control_count,
            "image_pack": IMG_PACK,
            "window_size": "644x514 (630x502 inner)",
        },
        "sync_hook": {
            "call_site": f"{REFRESH_CALL_SITE:#010x}",
            "cave_va": f"{CAVE_VA:#010x}",
            "entry_va": f"{cave.labels['entry']:#010x}",
            "set_vis_va": f"{cave.labels['set_vis']:#010x}",
            "cave_bytes": len(cave.data),
            "unicorn_cases_passed": sync_cases,
        },
    }
    receipt_path.parent.mkdir(parents=True, exist_ok=True)
    receipt_path.write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print(json.dumps(report, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()
