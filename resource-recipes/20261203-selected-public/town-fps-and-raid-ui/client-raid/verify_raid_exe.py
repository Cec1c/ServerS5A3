"""Offline x86 replay for the Raid UI lag fix. All addresses below are preferred virtual addresses."""
import argparse
import ctypes as ct
from ctypes import wintypes as w
import hashlib
import json
import os
from pathlib import Path
import shutil
import struct
import subprocess
import sys
import tempfile

sys.dont_write_bytecode = True
import pefile
from unicorn import Uc, UC_ARCH_X86, UC_MODE_32, UC_HOOK_CODE
from unicorn.x86_const import (
    UC_X86_REG_EAX, UC_X86_REG_ECX, UC_X86_REG_EDX, UC_X86_REG_EBX,
    UC_X86_REG_ESP, UC_X86_REG_EBP, UC_X86_REG_ESI, UC_X86_REG_EDI, UC_X86_REG_EIP,
)

ROOT = Path(__file__).resolve().parent
IB = 0x400000
REGS = dict(
    eax=UC_X86_REG_EAX, ecx=UC_X86_REG_ECX, edx=UC_X86_REG_EDX, ebx=UC_X86_REG_EBX,
    esp=UC_X86_REG_ESP, ebp=UC_X86_REG_EBP, esi=UC_X86_REG_ESI, edi=UC_X86_REG_EDI,
)
WIN, LIST, MODEL, SLOTS, ROWS = 0x10001000, 0x10003000, 0x10004000, 0x10005000, 0x10010000
SP, BP, END = 0x10109000, 0x1010A000, 0x1000F000
BG, MANAGER, IMAGE, OWNER = 0x10006000, 0x10007000, 0x10008000, 0x10009000
FN = 0x1000D000
STABLE_HASH = "c69fe62c6a9866b38d4dcb728403a89a13dcce75a52b255a1d287522f39273b2"


def check(condition, message):
    if not condition:
        raise AssertionError(message)


class CPU:
    def __init__(self, pe):
        self.u = u = Uc(UC_ARCH_X86, UC_MODE_32)
        u.mem_map(0, 0x1000)  # fs:[0], native x86 SEH registration
        u.mem_map(0x10000000, 0x120000)
        self.pe = pe
        self.pages = set()
        self.stubs = {}
        self.visits = []
        self.region(0x1DF4000, 0x6000)
        self.region(0x35F5000, 0x4000)
        for addr in (
            0xC3B0A0, 0xF11F90, 0x55B3BDC, 0x581A3E4, 0x55ADAD4, 0x3826970,
            0x72F0000, 0x72FCFC0, 0x48E8650, 0x20D09C0, 0x1E93430, 0x4D1AEAC, 0x49EF8A4,
        ):
            self.region(addr, 0x100)
        self.reset()
        u.hook_add(UC_HOOK_CODE, self.trace)

    def region(self, addr, size):
        for page in range(addr & ~4095, (addr + size + 4095) & ~4095, 4096):
            if page in self.pages:
                continue
            self.pages.add(page)
            self.u.mem_map(page, 4096)
            self.u.mem_write(page, self.pe.get_data(page - IB, 4096))

    def reset(self):
        for reg, value in zip(REGS.values(), (0xAAA, BG, 0xDDD, 3, SP, BP, WIN, 0x777)):
            self.u.reg_write(reg, value)
        self.w(BP - 0x20, BG)
        self.w(BP - 0x10, WIN + 0x400)
        self.w(BP - 4, 3)

    def trace(self, u, addr, size, _):
        self.visits.append(addr)
        if addr in self.stubs:
            self.stubs[addr]()

    def stub(self, addr, callback):
        if addr < 0x10000000:
            self.region(addr, 1)
        self.stubs[addr] = callback

    def reg(self, name):
        return self.u.reg_read(REGS[name])

    def set(self, name, value):
        self.u.reg_write(REGS[name], value & 0xFFFFFFFF)

    def w(self, addr, value):
        self.u.mem_write(addr, struct.pack("<I", value & 0xFFFFFFFF))

    def r(self, addr):
        return int.from_bytes(self.u.mem_read(addr, 4), "little")

    def arg(self, n):
        return self.r(self.reg("esp") + 4 * n)

    def ret(self, pop=0, value=None):
        dest = self.arg(0)
        self.set("esp", self.reg("esp") + 4 + pop)
        if value is not None:
            self.set("eax", value)
        self.u.reg_write(UC_X86_REG_EIP, dest)

    def run(self, start, end):
        self.visits.clear()
        self.u.emu_start(start, end, count=300000)
        check(self.u.reg_read(UC_X86_REG_EIP) == end, f"did not reach {end:#x}")

    def call(self, addr, obj):
        self.set("ecx", obj)
        self.set("esp", SP - 4)
        self.w(SP - 4, END)
        self.run(addr, END)
        check(self.reg("esp") == SP, "unbalanced thiscall")

    def snapshot(self):
        return tuple(self.u.reg_read(r) for r in REGS.values())


def dirty_call(c):
    c.set("ecx", LIST)
    before = c.snapshot()
    c.run(0x1DF4DB8, 0x1DF4DBD)
    check(c.snapshot()[1:] == before[1:] and 0x35F5D50 in c.visits, "C1 ABI / dirty callee")
    check(0x1DF72B0 not in c.visits, "row callback in synchronous path")


def smoke(pe):
    c = CPU(pe)
    c.stub(0x35F61D0, lambda: check(False, "C1 still enters synchronous full-slot binding"))
    c.stub(0x1DF72B0, lambda: check(False, "unexpected immediate member binding"))
    c.w(LIST + 0x430, MODEL)
    dirty_call(c)
    check(c.u.mem_read(MODEL + 0x38, 1) == b"\x01", "native dirty bit")
    c.w(LIST + 0x430, 0)
    dirty_call(c)
    c.w(WIN + 0x1E4, 0)
    c.run(0x1DF4DAA, 0x1DF50CA)
    check(0x35F5D50 not in c.visits, "missing list must skip refresh")
    c.reset()
    before = c.snapshot()
    c.stub(0x37DE240, lambda: check(False, "constructor still requests MemberWindow.img"))
    c.run(0x1DF8FE6, 0x1DF9051)
    check(c.snapshot() == before and c.visits == [0x1DF8FE6], "constructor skip")
    return {"native_dirty_returns": 2, "missing_list_returns": 1, "constructor_resource_requests": 0}


def resource_cases(pe):
    cases = {}
    for mode in (
        "success", "missing_manager", "lost_manager", "null_vtable", "null_method",
        "null_name", "null_return", "empty_pair", "owner_only", "null_owned_temp",
    ):
        c = CPU(pe)
        counts = dict(decode=0, request=0, move=0, frame=0, apply=0, dispose=0, destroy=0)
        legacy = []
        c.w(0x581A3E4, 0 if mode == "missing_manager" else MANAGER)
        c.w(MANAGER, 0 if mode == "null_vtable" else MANAGER + 0x100)
        c.w(MANAGER + 0x108, 0 if mode == "null_method" else FN)
        c.w(OWNER, OWNER + 0x100)
        c.w(OWNER + 0x100, FN + 0x30)
        c.w(OWNER + 0x104, FN + 0x40)
        c.w(BG, BG + 0x100)
        c.w(BG + 0x1DC, FN + 0x50)

        def decode():
            check(c.arg(1) == 0x48E8928, "wrong IMG descriptor")
            counts["decode"] += 1
            if mode == "lost_manager":
                c.w(0x581A3E4, 0)
            c.ret(value=0 if mode == "null_name" else IMAGE + 0x100)

        def request():
            check(c.reg("ecx") == MANAGER and c.arg(2) == IMAGE + 0x100, "manager ABI/path")
            counts["request"] += 1
            out = c.arg(1)
            check(c.r(out) == c.r(out + 4) == 0, "temporary handle must start empty")
            if mode in ("success", "owner_only", "null_owned_temp"):
                c.w(out, IMAGE if mode == "success" else 0)
                c.w(out + 4, OWNER)
                c.w(OWNER + 4, 1)
                c.w(OWNER + 8, 1)
            c.set("ecx", 0xDEC0)
            c.set("edx", 0xDADA)
            c.ret(8, 0 if mode in ("null_return", "null_owned_temp") else out)

        def release(which):
            check(c.reg("ecx") == OWNER, "incorrect last owner")
            counts[which] += 1
            c.ret()

        def frame():
            check(c.reg("ecx") == IMAGE and c.arg(2) == 1 and c.arg(1) == SP - 8, "native frame-1 ABI")
            counts["frame"] += 1
            c.w(c.arg(1), IMAGE + 0x200)
            c.w(c.arg(1) + 4, 0)
            c.ret(8)

        def apply():
            check(c.reg("ecx") == BG and c.arg(1) == IMAGE + 0x200 and c.arg(2) == 0, "background frame handoff")
            counts["apply"] += 1
            c.ret(8)

        def legacy_frame():
            check(c.reg("ecx") == BG, "legacy frame receiver")
            legacy.append(c.arg(1))
            c.ret(4)

        c.stub(0x37DE240, decode)
        c.stub(FN, request)
        c.stub(FN + 0x30, lambda: release("dispose"))
        c.stub(FN + 0x40, lambda: release("destroy"))
        c.stub(0x38080C0, frame)
        c.stub(FN + 0x50, apply)
        c.stub(0x37ED900, legacy_frame)

        def route(n):
            c.reset()
            c.w(WIN + 0x424, n)
            c.run(0x1DF4F48, 0x1DF4F9B)
            counts["move"] += c.visits.count(0xC3B0A0)
            check(
                c.reg("esp") == SP
                and c.reg("ebp") == BP
                and c.reg("esi") == WIN
                and c.reg("ebx") == 3
                and c.reg("ecx") == BG
                and c.r(BP - 4) == 3
                and c.r(0) == 0,
                "route ABI/SEH",
            )
            if n == 2 and mode != "success":
                check(
                    c.reg("edi") == 0x777
                    and c.reg("eax") == 0
                    and c.reg("edx") == WIN + 0x400
                    and 0x1DF4F65 not in c.visits,
                    "failed branch clobbered entry state",
                )
            if n == 2 and mode == "success":
                check(0x1DF4F65 in c.visits and c.r(BP - 0x14) == SP - 8, "native stack replay")
            if n != 2:
                check(0x72F0000 not in c.visits, "other route took lazy loader")

        route(0)
        route(1)
        check(legacy == [43, 93] and counts["decode"] == counts["request"] == 0, "Anton/Luke frames")
        route(2)
        first = counts.copy()
        if mode == "success":
            check(
                first["request"] == first["move"] == first["frame"] == first["apply"] == 1
                and (c.r(WIN + 0x240), c.r(WIN + 0x244), c.r(OWNER + 4)) == (IMAGE, OWNER, 1),
                "first successful load",
            )
        else:
            check(
                c.r(WIN + 0x240) == 0
                and c.r(WIN + 0x244) == 0x72FCFC0
                and first["move"] == first["frame"] == first["apply"] == 0,
                "negative cache / default background",
            )
            expected_requests = int(mode in ("null_return", "empty_pair", "owner_only", "null_owned_temp"))
            check(first["request"] == expected_requests, "failure request count")
        route(0)
        route(2)
        check(
            counts["decode"] == first["decode"]
            and counts["request"] == first["request"]
            and counts["move"] == first["move"]
            and counts["frame"] == 2 * first["frame"]
            and counts["apply"] == 2 * first["apply"],
            "second entry did not use per-object cache",
        )
        c.run(0x1DF70DD, 0x1DF7110)
        check(c.r(0x72FCFC4) == 1 and c.r(0x72FCFC8) == 1, "permanent owner leaked/underflowed")
        expected_disposals = int(mode in ("success", "owner_only", "null_owned_temp"))
        check(counts["dispose"] == counts["destroy"] == expected_disposals, "two-stage final release")
        c.set("eax", 0)
        c.run(0x1DF8D01, 0x1DF8D0D)
        check(c.r(WIN + 0x240) == c.r(WIN + 0x244) == 0, "reconstructed window remained latched")
        c.w(0x581A3E4, 0 if mode == "missing_manager" else MANAGER)
        route(2)
        check(
            counts["request"] == 2 * first["request"] and counts["decode"] == 2 * first["decode"],
            "fresh object did not get its own attempt",
        )
        cases[mode] = dict(first=first, second_requests=0, legacy_frames=legacy[:2], reconstruction=True)
    return cases


def list_cases(pe):
    results = {}
    for table in (0x49EF8A4, 0x4D1AEAC, 0x4D1B03C):
        c = CPU(pe)
        c.region(table - 4, 0xE8)
        events = []
        members = set()
        created = 0
        scroll = 0

        def leaf(addr, pop=0, value=0):
            c.stub(addr, lambda: c.ret(pop, value))

        def create_row():
            nonlocal created
            row = ROWS + 0x100 * created
            owner = row + 0x80
            c.w(row, ROWS + 0x8000)
            c.w(row + 8, ROWS + 0x8100)
            c.w(owner + 4, 2)
            c.w(owner + 8, 1)
            c.w(c.arg(1), row)
            c.w(c.arg(1) + 4, owner)
            created += 1
            c.ret()

        def consume_pair():
            owner = c.arg(2)
            check(c.r(owner + 4) >= 2, "owned row argument expected")
            c.w(owner + 4, c.r(owner + 4) - 1)

        def attach():
            consume_pair()
            c.ret(8)

        def append_weak():
            tail = c.r(MODEL + 8)
            c.w(tail, c.r(c.arg(1)))
            c.w(tail + 4, c.r(c.arg(1) + 4))
            c.w(MODEL + 8, tail + 8)
            c.ret(4)

        def bind():
            idx = c.arg(3)
            row = c.arg(1)
            check(
                row == ROWS + 0x100 * (idx - c.r(LIST + 0x434)) and c.reg("ecx") == WIN + 0x1DC,
                "member virtual callback receiver/index",
            )
            consume_pair()
            events.append(("bind", idx))
            c.ret(12, int(idx in members))

        def property_name():
            check(c.arg(1) == 0x4D1AFB0, "HasData descriptor")
            c.ret(value=0x1234)

        def property_write():
            check(c.arg(1) == 0x1234, "property setter")
            row = c.reg("ecx") - 8
            value = c.arg(2) & 255
            c.w(row + 0x34, value)
            events.append(("HasData", (row - ROWS) // 256, value))
            c.ret(8)

        def property_read():
            check(c.arg(1) == 0x1234, "property getter")
            row = c.reg("ecx") - 8
            value = c.r(row + 0x34)
            events.append(("hit", (row - ROWS) // 256, value))
            c.ret(8, value)

        def visible():
            events.append(("visible", (c.reg("ecx") - ROWS) // 256, c.arg(1) & 255))
            c.ret(4)

        c.w(WIN + 0x1E4, LIST)
        c.w(WIN + 0x1DC, 0x48E8650)
        c.w(LIST, table)
        c.w(LIST + 0x430, MODEL)
        c.w(LIST + 0x42C, 1)
        c.w(LIST + 0x420, 20)
        c.w(MODEL + 4, SLOTS)
        c.w(MODEL + 8, SLOTS)
        c.w(ROWS + 0x8008, FN + 0x10)
        c.w(ROWS + 0x8148, FN + 0x20)
        c.w(ROWS + 0x811C, FN + 0x30)
        c.set("ecx", LIST)
        c.set("ebx", WIN + 0x1DC)
        c.set("esp", SP - 4)
        c.w(SP - 4, WIN + 0x1DC)
        c.run(0x1DF8FE1, 0x1DF8FE6)
        vptr = c.r(LIST)
        check(c.r(MODEL + 0x34) == WIN + 0x1DC and c.reg("esp") == SP and 0x35F5D30 in c.visits, "native observer registration")
        check(0x72F0000 <= vptr < 0x72F1000 and c.r(vptr - 4) == c.r(table - 4), "private RTTI")
        for off in range(0, 0xE4, 4):
            if off not in (0x20, 0x24):
                check(c.r(vptr + off) == c.r(table + off), "unrelated virtual method changed")
        c.stub(0x38284E0, create_row)
        leaf(0x8A9480, value=ROWS + 0x9000)
        leaf(0x88B760, 4)
        leaf(0x29B9890)
        c.stub(c.r(table + 0x3C), attach)
        c.stub(0x9254F0, append_weak)
        leaf(0x3E70882)
        leaf(0x37E9F40)
        leaf(0x209BBE0)
        leaf(0x37EA170, 8)
        c.stub(0x1DF72B0, bind)
        c.stub(0x37DE240, property_name)
        c.stub(FN + 0x10, visible)
        c.stub(FN + 0x20, property_write)
        c.stub(FN + 0x30, property_read)
        leaf(0x3826F50)
        leaf(0x35F6D80, 4)
        c.stub(c.r(table + 0x24), lambda: (events.append(("draw",)), c.ret()))
        c.stub(0x380F640, lambda: c.ret(value=scroll))
        c.region(0x3828F50, 0x500)
        c.region(0x8CFE80, 4)
        leaf(0x1331A90)
        leaf(c.r(table + 0x2C))
        leaf(c.r(table + 0x28))
        leaf(0x37EA920)
        draw_entry = c.r(vptr + 0x1C)
        check(draw_entry == 0x3829190, "native visible-frame dispatcher")
        dirty_call(c)
        c.call(draw_entry, LIST)
        check(
            not events and 0x3829221 not in c.visits and c.u.mem_read(MODEL + 0x38, 1) == b"\x01",
            "hidden list must retain pending refresh",
        )
        c.u.mem_write(LIST + 0x60, b"\x01")

        def frame(pending=0):
            for _ in range(pending):
                dirty_call(c)
            events.clear()
            c.call(draw_entry, LIST)
            check(0x3829221 in c.visits, "visible native dispatcher did not schedule list frame")
            check(c.u.mem_read(MODEL + 0x38, 1) == b"\0" and c.r(0) == 0, "frame dirty/SEH cleanup")
            check(events[-1] == ("draw",), "native final draw")
            for i in range(created):
                check(c.r(ROWS + i * 256 + 0x84) == 1, "row owner reference leak")

        def expect_rows(n):
            check([v[1] for v in events if v[0] == "bind"] == list(range(scroll, scroll + n)), "row binding count/order")
            check(
                [v[1:] for v in events if v[0] == "HasData"] == [(i, int(i + scroll in members)) for i in range(n)],
                "HasData was stale",
            )
            check(
                [v[1:] for v in events if v[0] == "visible"] == [(i, int(i + scroll in members)) for i in range(n)],
                "empty-slot visibility",
            )

        members.update(range(20))
        frame(3)
        expect_rows(20)
        check(created == 20 and 0x35F8100 in c.visits, "cold native frame and row materialization")
        frame()
        check(not any(e[0] == "bind" for e in events), "clean frame rebound")

        members.clear()
        c.u.mem_write(LIST + 0x61, b"\x01")
        c.w(LIST + 0x10C, 17)
        c.w(0x55ADAD4, 17)
        c.w(LIST + 0x448, 8)
        frame(3)
        expect_rows(20)
        check(events[-2:] == [("hit", 8, 0), ("draw",)], "old HasData read before bind")
        members.add(8)
        frame(1)
        check(events[-2:] == [("hit", 8, 1), ("draw",)] and c.r(LIST + 0x444) == 8, "valid member hit")

        c.w(0x55ADAE0, 17)
        leaf(0x35F5E50, 4, 5)
        frame(1)
        check(events[-2:] == [("hit", 5, 0), ("draw",)], "same-frame down/up selection")
        c.w(0x55ADAE0, 0)
        c.w(0x55ADAD4, 0)
        members.clear()
        members.update(range(20))
        frame(1)

        cfg = ROWS + 0xA000
        c.w(cfg + 0x2C, 8)
        c.w(cfg + 0x30, 8)
        c.w(cfg + 0x3C, 1)
        leaf(0x230D520, 4)
        leaf(0x37EA560, 8)
        leaf(c.r(table + 0x5C), 8)
        leaf(0x8FC830, 8)
        members.intersection_update(range(8))
        events.clear()
        dirty_call(c)
        c.set("ecx", LIST)
        c.set("esp", SP - 4)
        c.w(SP - 4, cfg)
        c.run(0x1DF4E3F, 0x1DF4E44)
        check(c.reg("esp") == SP and c.r(LIST + 0x420) == 8 and 0x35F61D0 in c.visits, "shrink exception did not synchronize retained controls")
        check(
            [e[1] for e in events if e[0] == "bind"] == list(range(20))
            and all(c.r(ROWS + i * 256 + 0x34) == 0 for i in range(8, 20)),
            "stale 20-to-8 tail",
        )
        frame(2)
        expect_rows(8)
        members.clear()
        members.add(0)
        frame(1)
        expect_rows(8)
        members.clear()
        frame(1)
        expect_rows(8)
        scroll = 3
        c.w(LIST + 0x3E8, LIST + 0x800)
        members.add(4)
        frame()
        expect_rows(8)
        results[hex(table)] = {
            "cold_created": created,
            "same_frame_notifications": 3,
            "same_frame_bind_passes": 1,
            "clean_frame_bindings": 0,
            "pre_draw_hit_values": [0, 1],
            "shrink_tail_cleared": 12,
            "hidden_dirty_survives_to_first_visible_draw": True,
            "single_member": True,
            "empty_roster": True,
            "scroll_offset": scroll,
        }
    return results


def native_empty_row(pe):
    """Replay the actual row binder from its raid lookup result through empty-control cleanup."""
    cases = {}
    text_slots = [0xD8, 0x98, 0xB0]
    hidden_slots = [0xB8, 0xA0, 0xE8, 0x5C, 0x80, 0xA8, 0xC8, 0x50, 0x70, 0x78, 0xE0, 0xC0]
    for name, raid, count, index in (("missing_raid", 0, 0, 0), ("empty_raid", MODEL, 0, 0), ("first_oob_slot", MODEL, 8, 8)):
        c = CPU(pe)
        widgets = {}
        for n, slot in enumerate(text_slots + hidden_slots):
            widget = ROWS + 0x100 * n
            widgets[slot] = widget
            c.w(BP - slot, widget)
            c.w(widget, ROWS + 0x4000)
        c.w(ROWS + 0x4000 + 0xE4, FN)
        c.w(ROWS + 0x4000 + 8, FN + 0x10)
        c.w(ROWS + 0x4000 + 0xC, FN + 0x20)
        c.w(BP - 0x44, WIN + 0x1DC)
        c.w(MODEL + 0xA4, SLOTS)
        c.w(MODEL + 0xA8, SLOTS + count * 0x64)
        c.set("eax", raid)
        c.set("edi", index)
        cleared, hidden, disabled = [], [], []

        def setter(log, expected):
            check(c.arg(1) == expected, "wrong empty widget value")
            log.append(c.reg("ecx"))
            c.ret(4)

        c.stub(0x37DE240, lambda: c.ret(value=c.arg(1)))
        c.stub(FN, lambda: setter(cleared, 0x5015C98))
        c.stub(FN + 0x10, lambda: setter(hidden, 0))
        c.stub(FN + 0x20, lambda: setter(disabled, 0))
        c.stub(0x382C870, lambda: c.ret(4))
        c.stub(0x29B78C0, lambda: c.ret(8))
        c.run(0x1DF7910, 0x1DF8744)
        check(
            cleared == [widgets[k] for k in text_slots]
            and hidden == [widgets[k] for k in hidden_slots]
            and disabled == [widgets[0x50]]
            and c.u.mem_read(BP - 0x45, 1) == b"\x00"
            and 0x1DF85DB in c.visits
            and c.reg("esp") == SP,
            "native empty-row cleanup",
        )
        cases[name] = {"cleared_text": len(cleared), "hidden": len(hidden), "disabled": len(disabled)}
    return cases


def digest(data):
    return hashlib.sha256(data).hexdigest()


def file_hash(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def map_image(path, ranges):
    if os.name != "nt":
        return {"skipped": "non-Windows"}
    import msvcrt

    k = ct.WinDLL("kernel32", use_last_error=True)
    k.CreateFileMappingW.argtypes = (w.HANDLE, ct.c_void_p, w.DWORD, w.DWORD, w.DWORD, w.LPCWSTR)
    k.CreateFileMappingW.restype = w.HANDLE
    k.MapViewOfFile.argtypes = (w.HANDLE, w.DWORD, w.DWORD, w.DWORD, ct.c_size_t)
    k.MapViewOfFile.restype = ct.c_void_p
    k.UnmapViewOfFile.argtypes = (ct.c_void_p,)
    k.CloseHandle.argtypes = (w.HANDLE,)
    with path.open("rb") as f:
        handle = k.CreateFileMappingW(msvcrt.get_osfhandle(f.fileno()), None, 0x11000002, 0, 0, None)
        if not handle:
            raise ct.WinError(ct.get_last_error())
        try:
            view = k.MapViewOfFile(handle, 4, 0, 0, 0)
            if not view:
                raise ct.WinError(ct.get_last_error())
            try:
                for va, blob in ranges.items():
                    check(ct.string_at(view + va - IB, len(blob)) == blob, f"SEC_IMAGE_NO_EXECUTE readback {va:#x}")
            finally:
                k.UnmapViewOfFile(view)
        finally:
            k.CloseHandle(handle)
    return {hex(addr): len(blob) for addr, blob in ranges.items()}


def inspect_pair(source, candidate):
    from capstone import Cs, CS_ARCH_X86, CS_MODE_32

    old, new = source.read_bytes(), candidate.read_bytes()
    check(len(old) == len(new), "file length")
    decoder = Cs(CS_ARCH_X86, CS_MODE_32)
    with pefile.PE(data=old, fast_load=True) as base, pefile.PE(data=new, fast_load=True) as pe:
        check(len(pe.sections) == len(base.sections), "section count")
        fx = pe.get_section_by_rva(0x72FCFC0 - IB)
        rx = pe.get_section_by_rva(0x72F0000 - IB)
        check(
            fx.Misc_VirtualSize == 4096
            and fx.Characteristics == 0xC0000040
            and rx.Characteristics == 0x60000020
            and rx.VirtualAddress + IB + rx.Misc_VirtualSize >= 0x72F1000,
            "mapped RX/RW bounds",
        )
        allowed = {fx.get_file_offset() + 8: 4, pe.OPTIONAL_HEADER.get_field_absolute_offset("CheckSum"): 4}
        mapped = {}

        def region(addr, n):
            return pe.get_data(addr - IB, n)

        def allow(addr, n):
            allowed[pe.get_offset_from_rva(addr - IB)] = n
            mapped[addr] = region(addr, n)

        for addr, n in (
            (0x1DF4DB8, 5), (0x1DF4E3F, 5), (0x1DF4F60, 5), (0x1DF8FE1, 5),
            (0x1DF8FE6, 6), (0x72F0000, 4096), (0x72FCFC4, 8),
        ):
            allow(addr, n)
        cursor = 0
        a, b = memoryview(old), memoryview(new)
        for pos, n in sorted(allowed.items()):
            check(cursor <= pos and a[cursor:pos] == b[cursor:pos], f"unexpected change before offset {pos:#x}")
            cursor = pos + n
        check(a[cursor:] == b[cursor:], "unexpected change after last edit")
        stable = region(0x1A65320, 92)
        check(digest(stable) == STABLE_HASH and base.get_data(0x1A65320 - IB, 92) == stable, "StableMemoryRegions[0]")
        mapped[0x1A65320] = stable
        mapped[0x72FCFC0] = region(0x72FCFC0, 64)
        mapped[0x72E9000] = region(0x72E9000, 0x7000)
        mapped[0x72FCF00] = region(0x72FCF00, 0xC0)
        for addr, target in (
            (0x1DF512E, 0x1DF4D80), (0x1FB625B, 0x1DF4D80),
            (0x6F88D3A, 0x1DF4D80), (0x1DF4DB8, 0x35F5D50),
        ):
            ins = next(decoder.disasm(region(addr, 5), addr))
            check(ins.mnemonic == "call" and int(ins.op_str, 16) == target, f"caller {addr:#x}")
        listings = {}
        for start, end in ((0x35F8100, 0x35F8695), (0x35F5D50, 0x35F5D5F)):
            blob = region(start, end - start)
            listing = list(decoder.disasm(blob, start))
            check(
                sum(i.size for i in listing) == len(blob)
                and listing[-1].mnemonic == "ret"
                and base.get_data(start - IB, len(blob)) == blob,
                "complete unchanged native function",
            )
            listings[hex(start)] = {
                "last_instruction": hex(listing[-1].address),
                "instructions": len(listing),
                "sha256": digest(blob),
            }
        if os.name == "nt":
            fn = ct.WinDLL("imagehlp").MapFileAndCheckSumW
            fn.argtypes = (w.LPCWSTR, ct.POINTER(w.DWORD), ct.POINTER(w.DWORD))
            fn.restype = w.DWORD
            header, computed = w.DWORD(), w.DWORD()
            check(
                fn(str(candidate), ct.byref(header), ct.byref(computed)) == 0
                and header.value == computed.value == pe.OPTIONAL_HEADER.CheckSum,
                "ImageHlp MapFileAndCheckSumW",
            )
            csum_val = computed.value
        else:
            csum_val = pe.generate_checksum()
            check(csum_val == pe.OPTIONAL_HEADER.CheckSum, "PE checksum")
        return {
            "sections": len(pe.sections),
            "size": len(new),
            "ImageHlp_CheckSum": hex(csum_val),
            "StableMemoryRegions[0]": {"va": "0x01a65320", "bytes": 92, "sha256": digest(stable)},
            "complete_native_disassembly": listings,
            "outside_allowed_ranges_changed_bytes": 0,
            "fxstate_virtual_size": fx.Misc_VirtualSize,
            "SEC_IMAGE_NO_EXECUTE": map_image(candidate, mapped),
        }


def run_builder(script, source, path, receipt, reference=None, extra_args=None):
    cmd = [sys.executable, "-B", str(script), "--input", str(source), "--output", str(path), "--receipt", str(receipt)]
    if reference is not None:
        cmd.extend(["--reference", str(reference)])
    if extra_args:
        cmd.extend(extra_args)
    subprocess.run(cmd, cwd=script.parent, check=True)


def run_verify(source, candidate, build_receipt_path, reference=None, p0_exe=None, p1_dir=None, ml_path=None):
    report = {
        "input": source.name,
        "input_sha256": file_hash(source),
        "candidate": candidate.name,
        "sha256": file_hash(candidate),
        "verifier_sha256": file_hash(Path(__file__)),
    }
    build_receipt = json.loads(build_receipt_path.read_bytes())
    script = ROOT / "build_raid_exe.py"
    check(
        build_receipt["output_sha256"] == report["sha256"]
        and build_receipt["input_sha256"] == report["input_sha256"]
        and build_receipt["builder_sha256"] == file_hash(script),
        "build receipt",
    )
    report["pe"] = inspect_pair(source, candidate)

    def replay(path):
        with pefile.PE(str(path), fast_load=True) as pe:
            return {
                "entry_points": smoke(pe),
                "list_frames": list_cases(pe),
                "native_empty_row": native_empty_row(pe),
                "background": resource_cases(pe),
            }

    report["unicorn"] = replay(candidate)
    extra_ml = ["--ml", str(ml_path)] if ml_path else []
    with tempfile.TemporaryDirectory(prefix=".raid-verify-") as folder:
        tmp = Path(folder)
        builds = []
        for n in range(2):
            path = tmp / f"repeat{n}.exe"
            rcpt = tmp / f"repeat{n}.json"
            run_builder(script, source, path, rcpt, reference=reference, extra_args=extra_ml)
            builds.append(file_hash(path))
            path.unlink()
        check(builds == [report["sha256"]] * 2, "independent CLI builds differ")
        report["independent_builds"] = builds

        if p0_exe is not None:
            p1 = (p1_dir or (ROOT.parent / "client-p1")).resolve(strict=True)
            stacked = tmp / "p0-p1.exe"
            stacked_rcpt = tmp / "p0-p1.json"
            run_builder(p1 / "build_p1_exe.py", p0_exe, stacked, stacked_rcpt, reference=reference or source)
            layered_receipt = json.loads(stacked_rcpt.read_bytes())
            check(layered_receipt["input_sha256"] == file_hash(p0_exe), "P1 input provenance")
            combined = tmp / "p0-p1-raid.exe"
            combined_rcpt = tmp / "p0-p1-raid.json"
            run_builder(script, stacked, combined, combined_rcpt, reference=reference or source, extra_args=extra_ml)
            contract = inspect_pair(stacked, combined)
            check(replay(combined) == report["unicorn"], "layered machine-code replay differs")
            report["layering"] = {
                "order": ["imefix", "P0", "P1", "Raid"],
                "p0_sha256": file_hash(p0_exe),
                "p0_p1_sha256": file_hash(stacked),
                "p1_carrier_sha256": layered_receipt["carrier_sha256"],
                "combined_sha256": file_hash(combined),
                "pe": contract,
                "unicorn_matches_standalone": True,
            }
    check(
        file_hash(source) == report["input_sha256"] and file_hash(candidate) == report["sha256"],
        "inputs changed during verification",
    )
    report["scope"] = (
        "Offline native control flow, object ownership, layout, selection ordering and PE mapping. "
        "XUI row factory, member callback result, UI property interfaces, resource manager and "
        "frame backend are fixtures. No live UI, client frame-time or physical NPK I/O measurement."
    )
    report["status"] = "PASS"
    return report


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--input", required=True, type=Path, help="Input baseline EXE")
    parser.add_argument("--candidate", required=True, type=Path, help="Candidate Raid EXE")
    parser.add_argument("--build-receipt", required=True, type=Path, help="build_raid_exe.py receipt JSON")
    parser.add_argument("--report", required=True, type=Path, help="Output verification report JSON")
    parser.add_argument("--reference", type=Path, default=None, help="Optional reference imefix EXE")
    parser.add_argument("--p0-exe", type=Path, default=None, help="Optional P0 EXE to verify full P0->P1->Raid stacking")
    parser.add_argument("--p1-dir", type=Path, default=None, help="Optional client-p1 directory for stacking test")
    parser.add_argument("--ml", type=Path, default=None, help="Optional explicit path to x86 ml.exe")
    args = parser.parse_args()

    report_path = args.report.resolve()
    report = run_verify(
        args.input.resolve(strict=True),
        args.candidate.resolve(strict=True),
        args.build_receipt.resolve(strict=True),
        reference=args.reference.resolve(strict=True) if args.reference else None,
        p0_exe=args.p0_exe.resolve(strict=True) if args.p0_exe else None,
        p1_dir=args.p1_dir.resolve(strict=True) if args.p1_dir else None,
        ml_path=args.ml,
    )
    report_path.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix=".raid-receipt-") as folder:
        staged = Path(folder) / "verify.json"
        staged.write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")
        shutil.move(str(staged), str(report_path))
    print("PASS", report["sha256"])
