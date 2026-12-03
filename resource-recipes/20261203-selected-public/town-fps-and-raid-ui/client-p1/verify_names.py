"""Offline P1-B x86 differential, through the texture +D0 dispatch. No host game calls."""
import hashlib
import struct
from collections import Counter
from pathlib import Path
from contextlib import contextmanager

from p1_names_hooks import HOOKS

import pefile
from unicorn import Uc, UcError, UC_ARCH_X86, UC_MODE_32, UC_HOOK_CODE, UC_HOOK_MEM_UNMAPPED
from unicorn.x86_const import (
    UC_X86_REG_EAX, UC_X86_REG_EBP, UC_X86_REG_EBX, UC_X86_REG_ECX,
    UC_X86_REG_EDI, UC_X86_REG_EDX, UC_X86_REG_EIP, UC_X86_REG_ESI, UC_X86_REG_ESP,
)

BASE_SHA = "c8e15394b38a18319911e3da3e451b697fd35a8a71a396c2f158092ddfb32e65"
FONT, CANVAS, RECORDS, PAGES = 0x18000000, 0x18100000, 0x18110000, 0x18120000
STACK, FRAME, SP = 0x20000000, 0x2000E000, 0x2000D000
ALLOC, POOL = 0x18200000, 0x18300000
STYLE, FONT_VT, CANVAS_VT = 0x056CBFAC, 0x04D6131C, 0x04D5ABAC
MEASURE, LOOKUP, SUBMIT, FORMAT = 0x038F7980, 0x038F6600, 0x037F28C0, 0x008EF130
REGS = (UC_X86_REG_EBX, UC_X86_REG_ESI, UC_X86_REG_EDI, UC_X86_REG_EBP, UC_X86_REG_ESP)
COUNTERS = {MEASURE: "measure", LOOKUP: "glyph_lookup", SUBMIT: "submit", FORMAT: "formatter",
            0x026B945B: "role_format_call", 0x026BA1C8: "guild_format_call",
            0x038F667B: "materialize", 0x03811940: "font_dispatch", 0x038F74D0: "font_draw",
            0x038F6A7B: "atlas_pixel_write", 0x038F6B16: "atlas_4444_pass",
            0x0383D750: "draw_event", 0x038F6150: "atlas_reset",
            0x038F6C33: "outline_alpha_store", 0x038F6CD2: "outline_rgb_store", ALLOC+32: "texture_dispatch"}


class Scene:
    """Page in file-backed x86 code on demand. No host DLL calls or game execution."""

    def __init__(self, path):
        self.pe = pefile.PE(str(path), fast_load=True)
        self.base = self.pe.OPTIONAL_HEADER.ImageBase
        self.u = Uc(UC_ARCH_X86, UC_MODE_32)
        self.hooks = [self.u.hook_add(UC_HOOK_MEM_UNMAPPED, self.page_fault)]
        for address, size in [(0, 0x1000), (FONT, 0x31000), (CANVAS, 0x1000),
                              (RECORDS, 0x1000), (PAGES, 0x1000), (STACK, 0x10000),
                              (ALLOC, 0x1000), (0x181A0000, 0x3000), (0x181B0000, 0x1000)]:
            self.u.mem_map(address, size)
        self.pages = set()
        self.count = Counter()
        self.draws = []
        self.mutate = None
        self.alloc_fail = False
        self.device_ok = False
        self.sites = []
        self.font = FONT
        self.records = RECORDS
        self.next_slot = 0
        for address in {*COUNTERS, 0x038BE550, 0x037E80A0, 0x037E7FE0, ALLOC, ALLOC+16, ALLOC+48, 0x037DE240, 0x03E8805B, 0x03E87FE2, 0x0383F9A0, 0x037F2280}:
            self.hooks.append(self.u.hook_add(UC_HOOK_CODE, self.observe, begin=address, end=address))
        for va in [STYLE, FONT_VT, CANVAS_VT, 0x0581A298, 0x06E85968]:
            self.map_pe(va)
        self.put(0x06E85968, ALLOC)
        self.put(0x06E85B34, ALLOC+48)
        self.map_pe(0x055B4828)
        self.put(CANVAS+0x86C, self.word(0x055B4828))
        self.put(CANVAS+0x868, self.word(0x055B44E8))
        self.put(0x0581A478, FONT)
        self.map_pe(0x065D14F4)
        self.put(0x065D14F4, 1)
        self.put(0x065D151C, 1)
        for tex in (0x181A0000, 0x181B0000, 0x181A1000):
            self.put(tex, CANVAS+0xA00)
        self.put(CANVAS+0xAD0, ALLOC+32)
        # Decode this actual %s resource with its native leaf decoder (the
        # process-global resource dictionary is represented by one ready value).
        raw = self.pe.get_data(0x045D4854-self.base, 4)
        tag = raw[1] & 0xFE
        size = 2*((tag << 7 | tag) ^ struct.unpack_from("<H", raw, 2)[0])
        self.u.mem_write(SP, struct.pack("<5I", ALLOC+64, 0x045D4858, size,
                                         CANVAS+0x400, tag | 0x9A714CA0))
        self.u.reg_write(UC_X86_REG_ESP, SP)
        self.segment(0x037DD990, ALLOC+64)
        assert bytes(self.u.mem_read(CANVAS+0x400, size)) == "%s\0".encode("utf-16-le")
        self.put(0x0581A298, CANVAS)
        self.put(CANVAS, CANVAS_VT)
        self.put(CANVAS+0x58, STYLE)
        self.u.mem_write(CANVAS+0xD5, b"\1")
        self.clip(0, 0, 1200, 800)
        self.u.mem_write(STYLE, struct.pack("<II", 0xFFFF0100, 1))
        self.put(STYLE+8, FONT)
        self.put(FONT, FONT_VT)
        self.u.mem_write(FONT+0x30, b"\x10\x10")
        self.u.mem_write(FONT+0x34, struct.pack("<ff", 1., 1.))
        self.u.mem_write(FONT+0x94, b"\xff"*0x20000)
        self.put(FONT+0x84, RECORDS)
        self.put(FONT+0x88, RECORDS)
        self.put(FONT+0x300A0, PAGES)
        self.put(FONT+0x300A4, PAGES+8)
        self.put(PAGES, 0x181A0000)
        self.put(PAGES+4, 0x181B0000)
        # A real unmapped-glyph path can ask the device to create a page.
        # This fixture device returns failure and leaves the native sentinel intact.
        self.put(FONT+0xC, CANVAS+0x200)
        self.put(CANVAS+0x20C, CANVAS+0x240)
        self.put(CANVAS+0x240, CANVAS+0x280)
        self.put(CANVAS+0x290, ALLOC+16)
        # Native checked-vector iterators point through an owner proxy.
        for vec, proxy, limit in [(FONT+0x80, CANVAS+0xB00, RECORDS+4096),
                                   (FONT+0x3009C, CANVAS+0xB10, PAGES+64)]:
            self.put(vec, proxy)
            self.put(proxy, vec)
            self.put(vec+12, limit)
        self.put(FONT+0x1C, CANVAS+0xB40)
        self.put(FONT+0x20, CANVAS+0xB44)
        self.put(FONT+0x2C, 0x18500000)
        self.u.mem_map(0x18500000, 0xA000)
        self.u.mem_write(FONT+0x30098, struct.pack("<f", 1.))
        self.map_pe(0x045880A8)
        # GDI and texture backend boundaries. All masks and atlas texels
        # below are fixture data; the record builder and paired-cell pass
        # at 038F6600..038F6E60 execute unmodified PE instructions.
        self.backends = {}
        for i, (slot, kind, argc) in enumerate([
            (0x045880A8,"select",2), (0x045880B0,"mode",2),
            (0x0458808C,"color",2), (0x04588094,"abc_width",4),
            (0x0458809C,"text_out",5), (CANVAS+0xA00,"release",1),
            (CANVAS+0xAF0,"ready",0), (CANVAS+0xA30,"texel",3),
            (CANVAS+0xABC,"dirty_rect",1), (CANVAS+0xA0C,"create",2),
        ]):
            stub = ALLOC+0x100+16*i
            self.put(slot, stub)
            self.backends[stub] = kind, argc
            self.hooks.append(self.u.hook_add(UC_HOOK_CODE, self.observe, begin=stub, end=stub))
        for tex in [0x181A0000,0x181B0000,0x181A1000]:
            self.put(tex+0x18, 0x15)
            self.put(tex+0x20, 256)
            self.put(tex+0x24, 0x18502000)

    def map_pe(self, address):
        page = address & ~4095
        if page in self.pages:
            return True
        rva = page-self.base
        sec = self.pe.get_section_by_rva(rva) if rva >= 0 else None
        if sec is None:
            return False
        self.u.mem_map(page, 4096)
        self.pages.add(page)
        self.u.mem_write(page, self.pe.get_data(rva, 4096))
        return True

    def page_fault(self, uc, access, address, size, value, _):
        return self.map_pe(address)

    def put(self, address, value):
        self.u.mem_write(address, struct.pack("<I", value & 0xffffffff))

    def word(self, address):
        return struct.unpack("<I", self.u.mem_read(address, 4))[0]

    def clip(self, *rect):
        self.u.mem_write(CANVAS+0x38, struct.pack("<4h", *rect))

    def prime(self, text):
        for char in dict.fromkeys(text):
            code = ord(char)
            idx = self.font+0x94+2*code
            if self.u.mem_read(idx, 2) != b"\xff\xff":
                continue
            slot = self.next_slot
            self.next_slot += 1
            self.u.mem_write(idx, struct.pack("<H", slot))
            self.u.mem_write(self.font+0x20094+code, bytes([5 + code % 7]))
            self.u.mem_write(self.records+4*slot, struct.pack("<BBH", slot % 2, 0, 2*(slot % 32)))
            self.put(self.font+0x88, self.records + 4*self.next_slot)

    def ret(self, pop, eax=0):
        sp = self.u.reg_read(UC_X86_REG_ESP)
        self.u.reg_write(UC_X86_REG_EIP, self.word(sp))
        self.u.reg_write(UC_X86_REG_ESP, sp+4+pop)
        self.u.reg_write(UC_X86_REG_EAX, eax)

    def observe(self, uc, address, size, _):
        if address == MEASURE:
            caller = self.word(uc.reg_read(UC_X86_REG_ESP))
            if caller in (0x026B955E, 0x026B9D9E):
                stage = "layout_measure"
            elif caller == 0x038BE5F4 or self.word(uc.reg_read(UC_X86_REG_EBP)+4)-2 in self.sites:
                stage = "outer_measure"
            else:
                stage = "inner_measure"
            self.count[stage] += 1
        if address in COUNTERS:
            self.count[COUNTERS[address]] += 1
        if address == ALLOC:
            self.count["alloc"] += 1
            sp = uc.reg_read(UC_X86_REG_ESP)
            heap, flags, size = struct.unpack("<3I", uc.mem_read(sp+4, 12))
            assert heap == 0x12340000 and flags == 8 and 0 < size < 0x40000
            if not self.alloc_fail:
                self.u.mem_map(POOL, (size+4095) & ~4095)
            self.ret(12, 0 if self.alloc_fail else POOL)
        elif address == ALLOC+48:
            self.ret(0, 0x12340000)
        elif address == ALLOC+16:
            sp = uc.reg_read(UC_X86_REG_ESP)
            assert self.word(sp+4) == 0x15
            if self.device_ok:
                self.put(self.word(sp+8), 0x181A1000)
            self.ret(12, int(self.device_ok))
        elif address == 0x038BE550:
            self.sites.append(self.word(uc.reg_read(UC_X86_REG_ESP))-2)
        elif address in (0x037E80A0, 0x037E7FE0):
            self.ret(0)
        elif address in self.backends:
            kind, argc = self.backends[address]
            sp = uc.reg_read(UC_X86_REG_ESP)
            args = struct.unpack(f"<{argc}I", uc.mem_read(sp+4, argc*4)) if argc else ()
            if kind == "abc_width":
                self.u.mem_write(args[3], struct.pack("<iii", 0, 6, 0))
            elif kind == "text_out":
                for y in range(2, 8):
                    self.u.mem_write(0x18500000+y*128+2, b"\x22\0"*3)
            elif kind == "texel":
                x, y, tint = args
                assert x < 128 and y < 128
                packed = sum(((tint >> (8*i+4)) & 15) << (4*i) for i in range(4))
                self.u.mem_write(0x18502000+2*(128*y+x), struct.pack("<H", packed))
            elif kind == "create":
                assert args == (128,128)
            self.ret(4*argc,1)
        elif address == 0x037DE240:
            assert self.word(uc.reg_read(UC_X86_REG_ESP)+4) == 0x045D4854
            self.ret(0, CANVAS+0x400)
        elif address in (0x03E8805B, 0x03E87FE2):
            self.ret(0, CANVAS+0x800)
        elif address in (0x0383F9A0, 0x0383D750):
            self.ret(0)
        elif address == SUBMIT:
            sp = uc.reg_read(UC_X86_REG_ESP)
            x, y, tex, sx, sy, rect, tint = struct.unpack("<7I", uc.mem_read(sp+4, 28))
            self.draws.append((uc.reg_read(UC_X86_REG_ECX), x, y, tex, sx, sy,
                               struct.unpack("<4i", uc.mem_read(rect, 16)), tint))
        elif address == ALLOC+32:
            sp = uc.reg_read(UC_X86_REG_ESP)
            args = list(struct.unpack("<15I", uc.mem_read(sp+4, 60)))
            args[10] = struct.unpack("<4i", uc.mem_read(args[10], 16))
            self.draws.append(("texture", uc.reg_read(UC_X86_REG_ECX), *args))
            if self.mutate:
                callback, self.mutate = self.mutate, None
                callback(self)
            self.ret(60)
        elif address == 0x037F2280:
            sp = uc.reg_read(UC_X86_REG_ESP)
            self.draws.append(("line", *struct.unpack("<5I", uc.mem_read(sp+4, 20))))
            self.ret(20)

    def segment(self, start, end):
        try:
            self.u.emu_start(start, end, count=2000000)
        except UcError as error:
            pc = self.u.reg_read(UC_X86_REG_EIP)
            raise AssertionError(f"{start:08X}..{end:08X} failed at {pc:08X}: {error}") from error
        assert self.u.reg_read(UC_X86_REG_EIP) == end, f"incomplete native segment at {start:08x}"

    def render(self, text, five=False, tint=0xFFFFFFFF, x=100, y=120,
               route="role_a", formatted=False):
        # The actor decisions between these ranges are supplied as fixture
        # inputs. Each selected block executes its original call instructions.
        groups = {
            "role_a": (0x026B980F, 0x026B9895, 0x026B98BA),
            "role_b": (0x026B98D5, 0x026B995B, 0x026B9980),
            "role_c": (0x026B9F85, 0x026BA00F, 0x026BA03A),
            "role_d": (0x026BA055, 0x026BA0DF, 0x026BA10A),
            "guild": (0x026BA219, 0x026BA2A2, 0x026BA2C2),
        }
        full, single, end = groups[route]
        guild = route == "guild"
        dst = FRAME - (0x110 if guild else 0x90)
        self.put(FRAME-0x140, tint)
        for off, value in ((0x168, 12), (0x160, 24), (0x150, 18), (0x164, y)):
            self.put(FRAME-off, value)
        self.count.clear()
        self.draws.clear()
        self.sites.clear()
        self.u.reg_write(UC_X86_REG_EBP, FRAME)
        self.u.reg_write(UC_X86_REG_ESP, SP)
        source = text.encode("utf-16-le", errors="surrogatepass") + b"\0\0"
        if formatted:
            self.u.mem_write(CANVAS+0x500, source)
            self.u.mem_write(dst, b"\xCD"*128)
            if guild:
                self.put(FRAME-0x118, 8)
                self.put(FRAME-0x12C, CANVAS+0x500)
                self.segment(0x026B9D79, 0x026B9D9E)  # width for centering guild name
                self.segment(0x026BA198, 0x026BA1E2)
            else:
                self.put(CANVAS+0x490, CANVAS+0x500)
                self.u.reg_write(UC_X86_REG_ESI, CANVAS+0x490)
                self.segment(0x026B943E, 0x026B9460)
                self.u.reg_write(UC_X86_REG_ESP, SP)
                self.segment(0x026B953B, 0x026B955E)  # width for name positioning
            expected = source[:126] + b"\0\0" if len(source)>128 else source
            assert bytes(self.u.mem_read(dst, len(expected))) == expected
        else:
            assert len(source) <= (0x90 if not guild else 0x80)
            self.u.mem_write(dst, source)
        for reg, val in zip(REGS, (y if guild else 17, x, x if guild else y, FRAME, SP)):
            self.u.reg_write(reg, val)
        self.segment(full if five else single, end)
        result = (self.draws[:], tuple(self.u.reg_read(r) for r in REGS), tuple(self.sites))
        assert result[1][-2:] == (FRAME, SP), "unbalanced frame"
        return result, {key: self.count[key] for key in (*COUNTERS.values(), "alloc", "outer_measure", "inner_measure", "layout_measure")}



@contextmanager
def scene_pair(paths):
    scenes = []
    try:
        for path in paths:
            scenes.append(Scene(path))
        yield scenes
    finally:
        for scene in scenes:
            scene.pe.close()
            # Uc owns Python callbacks that in turn retain the scene.
            for hook in scene.hooks:
                scene.u.hook_del(hook)


def compare(scenes, text, **kw):
    (native, before), (candidate, after) = [s.render(text, **kw) for s in scenes]
    assert native == candidate, ("submission, caller or register mismatch", text, kw, native, candidate)
    for metric in ("font_dispatch", "font_draw", "draw_event", "submit", "texture_dispatch",
                   "atlas_pixel_write", "atlas_4444_pass", "outline_alpha_store",
                   "outline_rgb_store", "materialize", "role_format_call", "guild_format_call"):
        assert before[metric] == after[metric], (text, kw, metric, before, after)
    return {"baseline": before, "patched": after}


def prime(scenes, text):
    for s in scenes:
        s.prime(text)


def frame_cases(paths):
    metrics = {}
    all_sites = set()
    with scene_pair(paths) as scenes:
        for route in ("role_a", "role_b", "role_c", "role_d", "guild"):
            text = "Ab\u540d\u724c42" if route != "guild" else "\u516c\u4f1aGuild"
            prime(scenes, text)
            options = dict(five=True, route=route, formatted=True)
            warmup = compare(scenes, text, **options)
            warm = compare(scenes, text, **options)
            n = len(text)
            before, after = warm["baseline"], warm["patched"]
            assert before["glyph_lookup"] == 16*n and after["glyph_lookup"] == n, warm
            assert (before["outer_measure"], after["outer_measure"]) == (5, 0)
            assert (before["inner_measure"], after["inner_measure"]) == (5, 0)
            assert (before["layout_measure"], after["layout_measure"]) == (1, 1)
            assert before["formatter"] == 1 and before["submit"] == before["texture_dispatch"] == 5*n
            assert len(set(scenes[0].sites)) == 5
            all_sites.update(scenes[0].sites)
            metrics[route] = {"warmup": warmup, "measured": warm,
                              "callsites": [f"{a:08X}" for a in scenes[0].sites]}
    assert len(all_sites) == 25
    return metrics


def lru_case(paths):
    with scene_pair(paths) as scenes:
        names = [f"N{i:03d}" for i in range(257)]
        prime(scenes, "N0123456789")
        for name in names[:256]:
            cold = compare(scenes, name)
            assert cold["patched"]["glyph_lookup"] == 3*len(name), (name, cold)
        # Promote the oldest; insert #257; second oldest is now the victim.
        promote = compare(scenes, names[0])
        insert = compare(scenes, names[256])
        retained = compare(scenes, names[0])
        victim = compare(scenes, names[1])
        counts = [m["patched"]["glyph_lookup"] for m in (promote, insert, retained, victim)]
        assert counts == [0, 12, 0, 12], counts
        return {"capacity": 256, "unique_keys": 257, "promoted": counts[0], "inserted": counts[1],
                "retained": counts[2], "evicted_then_requested": counts[3]}


def fallback_cases(paths):
    results = {}
    with scene_pair(paths) as scenes:
        text = "Cache"
        prime(scenes, text)
        compare(scenes, text)
        def fallback(label, value=text, **kw):
            row = compare(scenes, value, **kw)
            assert row["baseline"]["glyph_lookup"] == row["patched"]["glyph_lookup"], (label, row)
            results[label] = row["patched"]["glyph_lookup"]

        fallback("dynamic_alpha", tint=0x8064DCFA)
        fallback("unknown_rgb", tint=0xFF927851)
        for offset, value, label in [(0, 1, "second_stroke"), (0x1C, 1, "decoration")]:
            for s in scenes:
                s.u.mem_write(STYLE+offset, bytes([value]))
            fallback(label)
            for s in scenes:
                s.u.mem_write(STYLE+offset, b"\0")
        for s in scenes:
            s.u.mem_write(FONT+0x34, struct.pack("<f", 1.5))
        fallback("scaled")
        for s in scenes:
            s.u.mem_write(FONT+0x34, struct.pack("<f", 1.))
        for long_or_special in ("", "A"*64, "A\r\nB", "\ud800"):
            prime(scenes, long_or_special)
            fallback("units_"+str(len(long_or_special)), long_or_special)
        for w in (0, 255):
            for s in scenes:
                s.u.mem_write(FONT+0x20094+ord("C"), bytes([w]))
            fallback(f"special_advance_{w}")
        for s in scenes:
            s.u.mem_write(FONT+0x20094+ord("C"), b"\x0b")
            s.clip(200, 80, 220, 120)
        assert compare(scenes, text)["baseline"]["submit"] == 0
        for s in scenes:
            s.clip(105, 80, 118, 125)
        clipped = compare(scenes, text)
        assert 0 < clipped["baseline"]["submit"] < len(text)
        results["partially_visible_submits"] = clipped["baseline"]["submit"]
        for s in scenes:
            s.clip(0, 0, 1200, 800)
            s.map_pe(0x072FCF98)
            s.put(0x072FCF98, 1)
        fallback("contended_lock")
        for s in scenes:
            s.put(0x072FCF98, 0)
        assert compare(scenes, text)["patched"]["glyph_lookup"] == 0
    with scene_pair(paths) as scenes:
        prime(scenes, text)
        scenes[1].alloc_fail = True
        fallback("heap_failure")
        scenes[1].alloc_fail = False
        retry = compare(scenes, text)
        assert retry["patched"]["alloc"] == 1 and compare(scenes,text)["patched"]["glyph_lookup"] == 0
        results["successful_retry_allocations"] = retry["patched"]["alloc"]
    return results


def identity_cases(paths):
    with scene_pair(paths) as scenes:
        text = "Key"
        prime(scenes, text)
        cold_queries = 3*len(text)
        def expect(queries, **options):
            row = compare(scenes, text, **options)
            assert row["patched"]["glyph_lookup"] == queries, row

        expect(cold_queries)
        expect(0)
        expect(cold_queries, tint=0xFF64DCFA)
        expect(0, tint=0xFF64DCFA)
        for s in scenes:
            s.u.mem_write(STYLE+1, b"\0")
        expect(cold_queries)
        expect(0)
        for s in scenes:
            s.u.mem_write(STYLE+1, b"\1")
            s.font = 0x18700000
            s.u.mem_map(s.font, 0x31000)
            s.u.mem_write(s.font, bytes(s.u.mem_read(FONT, 0x31000)))
            s.put(STYLE+8, s.font)
            s.put(0x0581A478, s.font)
        expect(cold_queries)
        expect(0)
        for s in scenes:
            s.font = FONT
            s.put(STYLE+8, FONT)
            s.put(0x0581A478, FONT)
        expect(0)
        return {"distinct_keys": 4, "first_lookup_each": cold_queries, "repeat_lookup_each": 0}


def lifetime_cases(paths):
    results = {}
    with scene_pair(paths) as scenes:
        text = "XYZ"
        prime(scenes, text)
        compare(scenes, text)
        assert compare(scenes, text)["patched"]["glyph_lookup"] == 0

        def relocate_during_submit(s):
            new = 0x18400000
            s.u.mem_map(new, 0x1000)
            s.u.mem_write(new, bytes(s.u.mem_read(s.records, 0x1000)))
            s.put(s.font+0x84, new)
            s.put(s.font+0x88, new+4*s.next_slot)
            s.put(s.font+0x8C, new+4096)
            s.u.mem_unmap(s.records, 4096)
            s.records = new
            # The next two chars keep their numeric slots, but the records,
            # source cell, current page handle and advance all change.
            s.u.mem_write(new+4, struct.pack("<BBH", 1, 0, 22))
            s.put(PAGES+4, 0x181A1000)
            s.u.mem_write(FONT+0x20094+ord("Y"), b"\x0f")

        for s in scenes:
            s.mutate = relocate_during_submit
        relocated = compare(scenes, text)
        assert relocated["patched"]["glyph_lookup"] == 0
        assert scenes[1].draws[2][3] == 0x181A1000
        assert scenes[1].draws[2][6] == (112,32,128,48)
        assert scenes[1].draws[4][1] - scenes[1].draws[2][1] == 15
        results["relocated_mid_draw"] = relocated

        def remap(s):
            s.u.mem_write(FONT+0x94+2*ord("Y"), b"\2\0")
        for s in scenes:
            s.mutate = remap
        remapped = compare(scenes, text)
        assert remapped["patched"]["glyph_lookup"] == 1
        results["remapped_mid_draw"] = remapped
        for s in scenes:
            s.put(FONT+0x88, s.records+4)
        short = compare(scenes, text)
        assert short["patched"]["glyph_lookup"] == 9 and short["patched"]["submit"] == 1
        results["short_vector"] = short
    with scene_pair(paths) as scenes:
        prime(scenes, "Z")
        compare(scenes, "Z")
        assert compare(scenes, "Z")["patched"]["glyph_lookup"] == 0
        for s in scenes:
            s.put(SP, ALLOC+64)
            s.u.reg_write(UC_X86_REG_ESP, SP)
            s.u.reg_write(UC_X86_REG_ECX, s.font)
            s.segment(0x038F6150, ALLOC+64)
            assert s.count["atlas_reset"] == 1 and s.word(FONT+0x88) == s.records
            assert s.word(FONT+0x300A4) == PAGES
            assert bytes(s.u.mem_read(FONT+0x94, 131072)) == b"\xff"*131072
        failure = compare(scenes, "Z")
        assert failure["patched"]["materialize"] == 3 and failure["patched"]["submit"] == 0
        results["after_native_reset_device_failure"] = failure
        for s in scenes:
            s.device_ok = True
        regen = compare(scenes, "Z")
        assert regen["patched"]["materialize"] == regen["patched"]["atlas_4444_pass"] == 1
        atlas = [bytes(s.u.mem_read(0x18502000, 32768)) for s in scenes]
        assert atlas[0] == atlas[1] and any(atlas[0])
        assert regen["patched"]["atlas_pixel_write"] > 0 and regen["patched"]["outline_rgb_store"] > 0
        results["rebuilt_native_atlas"] = regen
        results["rebuilt_128x128x16_sha256"] = hashlib.sha256(atlas[0]).hexdigest()
        results["rewarmed"] = compare(scenes, "Z")
        assert results["rewarmed"]["patched"]["glyph_lookup"] == 0
    return results


def run(base_path, patched_path):
    """Return JSON-compatible measurements. A failed invariant raises AssertionError."""
    base_sha = hashlib.sha256(Path(base_path).read_bytes()).hexdigest()
    paths = (base_path, patched_path)
    for path, original in zip(paths, (True, False)):
        pe = pefile.PE(str(path), fast_load=True)
        try:
            for va, preimage, symbol, opcode in HOOKS:
                data = pe.get_data(va-pe.OPTIONAL_HEADER.ImageBase, 5)
                if original:
                    assert data.hex() == preimage, symbol
                else:
                    assert data[0] == opcode and data.hex() != preimage, symbol
                    target = va+5+struct.unpack("<i",data[1:])[0]
                    sec = pe.get_section_by_rva(target-pe.OPTIONAL_HEADER.ImageBase)
                    assert sec and sec.Characteristics & 0x20000000, symbol
        finally:
            pe.close()
    metrics = {"frames": frame_cases(paths), "lru": lru_case(paths), "key": identity_cases(paths),
               "fallback": fallback_cases(paths), "lifetime": lifetime_cases(paths)}
    return {"ok": True, "baseline_sha256": base_sha,
            "patched_sha256": hashlib.sha256(Path(patched_path).read_bytes()).hexdigest(),
            "scope": "Native formatting/position-width and five real draw sites per route. "
                     "Fixture actor decisions, GDI mask and texture backend. "
                     "CPU atlas words and source rectangles compared, GPU output unmeasured.",
            **metrics}


if __name__ == "__main__":
    import argparse
    import json

    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("baseline")
    parser.add_argument("patched")
    args = parser.parse_args()
    print(json.dumps(run(args.baseline, args.patched), ensure_ascii=True, indent=2))
