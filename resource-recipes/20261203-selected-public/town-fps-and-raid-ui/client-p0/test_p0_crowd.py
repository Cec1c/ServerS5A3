"""Offline x86 differential tests for the town crowd decision in DNF.imefix.exe."""

from hashlib import sha256
from pathlib import Path
from struct import pack, unpack

import pefile
from unicorn import (
    UC_ARCH_X86, UC_HOOK_CODE, UC_HOOK_MEM_READ, UC_HOOK_MEM_UNMAPPED, UC_MODE_32,
    UC_PROT_EXEC, UC_PROT_READ, UC_PROT_WRITE, Uc, UcError,
)
from unicorn.x86_const import (
    UC_X86_REG_EAX, UC_X86_REG_EBP, UC_X86_REG_EBX, UC_X86_REG_ECX,
    UC_X86_REG_EDI, UC_X86_REG_EDX, UC_X86_REG_EFLAGS, UC_X86_REG_EIP,
    UC_X86_REG_ESI, UC_X86_REG_ESP,
)


ROOT = Path(__file__).resolve().parent
PAGE = 0x1000
RETURN = 0x28000000
STACK = 0x28100000
STACK_TOP = STACK + 0xF000
RW = UC_PROT_READ | UC_PROT_WRITE


def require(condition, message):
    if not condition:
        raise AssertionError(message)


class Machine:
    """Fresh guest memory for one scenario; retain game state between its calls."""

    def __init__(self, pe):
        self.pe = pe
        self.base = pe.OPTIONAL_HEADER.ImageBase
        require(self.base == 0x400000 and pe.FILE_HEADER.Machine == 0x14C,
                "Expected the fixed-base i386 client")
        self.uc = Uc(UC_ARCH_X86, UC_MODE_32)
        self.pages = set()
        self.uc.hook_add(UC_HOOK_MEM_UNMAPPED, self._fault)
        self.uc.mem_map(STACK, 0x10000, RW)
        self.uc.mem_map(RETURN, PAGE, UC_PROT_READ | UC_PROT_EXEC)

    def _load_page(self, address):
        page = address & -PAGE
        if page in self.pages:
            return True
        rva = page - self.base
        section = self.pe.get_section_by_rva(rva) if rva >= 0 else None
        if section is None:
            return False
        flags = section.Characteristics
        perm = ((UC_PROT_READ if flags & 0x40000000 else 0)
                | (UC_PROT_WRITE if flags & 0x80000000 else 0)
                | (UC_PROT_EXEC if flags & 0x20000000 else 0))
        self.uc.mem_map(page, PAGE, perm)
        offset = rva - section.VirtualAddress
        count = min(PAGE, section.SizeOfRawData - offset)
        if count > 0:
            start = section.PointerToRawData + offset
            self.uc.mem_write(page, self.pe.__data__[start:start + count])
        self.pages.add(page)
        return True

    def _fault(self, uc, access, address, size, value, data):
        return self._load_page(address)

    def global_word(self, address, value):
        require(self._load_page(address), f"Global outside image at {address:#x}")
        self.word(address, value)

    def word(self, address, value):
        self.uc.mem_write(address, pack("<I", value & 0xFFFFFFFF))

    def read_word(self, address):
        return unpack("<I", self.uc.mem_read(address, 4))[0]

    def call(self, address, this=0, args=(), callee_pop=0):
        uc = self.uc
        for reg in (UC_X86_REG_EAX, UC_X86_REG_EDX, UC_X86_REG_EBX,
                    UC_X86_REG_ESI, UC_X86_REG_EDI, UC_X86_REG_EBP):
            uc.reg_write(reg, 0)
        uc.reg_write(UC_X86_REG_EFLAGS, 2)
        uc.reg_write(UC_X86_REG_ECX, this)
        sp = STACK_TOP - 4 * (len(args) + 1)
        uc.reg_write(UC_X86_REG_ESP, sp)
        uc.mem_write(sp, pack("<" + "I" * (1 + len(args)), RETURN, *args))
        try:
            uc.emu_start(address, RETURN, count=12_000_000)
        except UcError as exc:
            pc = uc.reg_read(UC_X86_REG_EIP)
            raise AssertionError(f"Guest call {address:#x} faulted at {pc:#x}: {exc}") from exc
        require(uc.reg_read(UC_X86_REG_EIP) == RETURN,
                f"Guest call {address:#x} exhausted its instruction budget")
        require(uc.reg_read(UC_X86_REG_ESP) == sp + 4 + callee_pop,
                f"Unexpected return stack for {address:#x}")
        return uc.reg_read(UC_X86_REG_EAX)


PASS = 0x02885980
RENDER_LIST = 0x29000000
MANAGER = RENDER_LIST + 0x100
ALT_MANAGER = RENDER_LIST + 0x300
RENDER_SLOTS = RENDER_LIST + 0x1000
SCAN_SLOTS = RENDER_LIST + 0x2000
OPTIONS = RENDER_LIST + 0x3000
OVERRIDE = RENDER_LIST + 0x3100
STATE = RENDER_LIST + 0x3200
BUCKETS = RENDER_LIST + 0x4000
KEYS = RENDER_LIST + 0x5000
KEY_PAGE = RENDER_LIST + 0x6000
COORD_VT = RENDER_LIST + 0x9000
COORD_GET = RETURN + 0x100
ACTORS = 0x29100000
VTABLE = 0x049DB734
VIS = 0x1084
MAX_PEERS = 80


def actor(slot):
    return ACTORS + slot * 0x4000


def profile(slot):
    return actor(slot) + 0x2000


class Town(Machine):
    """Native callers, vtable, registry lookup, type mask, distance and visibility byte."""

    def __init__(self, pe):
        super().__init__(pe)
        self.uc.mem_map(0, PAGE, RW)  # FS:[0], MSVC x86 exception-chain head.
        self.word(0, 0xFFFFFFFF)
        self.uc.mem_map(RENDER_LIST, 0x10000, RW)
        self.uc.mem_map(ACTORS, (MAX_PEERS + 1) * 0x4000, RW)
        # Position provider's virtual get(axis) returns its integer field.
        # 0288FA70 selects this native provider path; 026795D0 computes distance.
        self.uc.mem_write(COORD_GET, bytes.fromhex("8b442404 8b448104 c20400"))
        self.word(COORD_VT + 0x2C, COORD_GET)
        for address, value in (
            (0x056566B0, 1), (0x05656678, BUCKETS), (0x0565667C, 257),
            (0x05656680, MAX_PEERS + 1), (0x057B6FB8, actor(0)),
            (0x056A2254, 1), (0x056A2250, STATE), (0x0565CEA8, OVERRIDE),
            (0x0568A50C, OPTIONS), (0x057B83FC, STATE),
            (0x056A3084, 0), (0x057C2918, 0x3F800000),
            (0x057F8A18, KEYS), (0x056A3758, MANAGER),
            (0x06575E74, 1), (0x056A3880, 0x3F000000),
            (0x057B7218, 0), (0x057B721C, 0),
        ):
            self.global_word(address, value)
        self._load_page(0x05593701)
        self.byte(0x05593701, 1)
        self.byte(OPTIONS + 0x0D, 1)
        self.byte(OPTIONS + 0x2D, 1)
        self.byte(OPTIONS + 0x2E, 1)
        self.word(KEYS + 0x24, KEY_PAGE)
        self.word(MANAGER + 0x70, profile(0))
        for slot in range(MAX_PEERS + 1):
            who = actor(slot)
            pos = who + 0x1800
            self.word(who, VTABLE)
            self.word(who + 0xA4, 0x12)
            self.byte(who + 0x1B4, 1)
            self.word(who + 0xB8, pos)
            self.word(who + 0xC8, MANAGER)
            self.word(who + 0x6E8, profile(slot))
            self.word(pos + 0x94, pos + 0xA0)
            self.byte(pos + 0x98, 1)
            self.word(pos + 0xA0, COORD_VT)
            self.move(slot, slot * 10, 0)
            self.register(slot, True)
            self.word(profile(slot) + 0x20, slot)
        self.scans = {}
        self.type_reads = []
        self.native_scans = 0
        self.dispatch = []
        self.before_second = None
        self.uc.hook_add(UC_HOOK_MEM_READ, self._scan, begin=SCAN_SLOTS, end=SCAN_SLOTS+PAGE-1)
        self.uc.hook_add(UC_HOOK_CODE, self._dispatch, begin=0x026A238F, end=0x026A238F)
        self.uc.hook_add(UC_HOOK_CODE, self._native_scan, begin=0x0269FF01, end=0x0269FF01)

    def byte(self, address, value):
        self.uc.mem_write(address, bytes([value]))

    def move(self, slot, x, y):
        self.word(actor(slot) + 0x18A4, x)
        self.word(actor(slot) + 0x18A8, y)

    def register(self, slot, present):
        # Native 037EA650 follows bucket -> link -> node+4; keys are unique
        # modulo 257 for the 81 actors in this fixture.
        obj = actor(slot)
        key = obj + (obj >> 3)
        node = profile(slot) + 0x600
        self.word(node, obj)
        self.word(node + 8, key)
        self.word(node + 12, node + 4)
        self.word(BUCKETS + (key % 257)*4, node + 12 if present else 0)

    def identity(self, slot, value):
        # Native profile+30h+2DCh decoder. Unique key index, zero low key,
        # and a matching high-word checksum for these small positive IDs.
        self.word(profile(slot) + 0x30C, slot + 1)
        self.word(profile(slot) + 0x310, value)
        self.word(KEY_PAGE + 0x2114 + 4*(slot + 1), value << 16)

    def _scan(self, uc, access, address, size, value, data):
        pc = uc.reg_read(UC_X86_REG_EIP)
        require(size == 4 and (address - SCAN_SLOTS) % 4 == 0, "Unaligned vector access")
        kind = {0x0287A1BF: "type_count", 0x0287A88C: "distance_scan"}.get(pc, hex(pc))
        self.scans[kind] = self.scans.get(kind, 0) + 1
        if kind == "type_count":
            self.type_reads[-1] += 1

    def _native_scan(self, uc, address, size, data):
        self.native_scans += 1

    def _dispatch(self, uc, address, size, data):
        if len(self.dispatch) == 1 and self.before_second is not None:
            self.before_second(self)
        self.dispatch.append(uc.reg_read(UC_X86_REG_ECX))
        self.type_reads.append(0)

    def frame(self, members, queries=None, before_second=None, outside=False):
        queries = list(members if queries is None else queries)
        for head, tail, address, slots in (
            (MANAGER+12, MANAGER+16, SCAN_SLOTS, members),
            (RENDER_LIST+4, RENDER_LIST+8, RENDER_SLOTS, queries),
        ):
            self.word(head, address)
            self.word(tail, address + 4 * len(slots))
            self.uc.mem_write(address, b"".join(pack("<I", actor(slot)) for slot in slots))
        for slot in queries:
            self.byte(actor(slot) + VIS, 0xA5)
        self.scans = {"type_count": 0, "distance_scan": 0}
        self.type_reads = []
        self.native_scans = 0
        self.dispatch = []
        self.before_second = before_second
        try:
            if outside:
                # Same native actor method and nested call. Only the outer
                # caller provenance is absent; there is no synthetic frame.
                for slot in queries:
                    self.call(0x026A2120, actor(slot))
            else:
                self.call(PASS, MANAGER, (RENDER_LIST, 0), callee_pop=8)
        finally:
            self.before_second = None
        require(self.dispatch == [actor(slot) for slot in queries],
                "Incomplete native +20h virtual dispatch into 026A238F")
        flags = [self.uc.mem_read(actor(slot) + VIS, 1)[0] for slot in queries]
        require(all(flag in (0, 1) for flag in flags), "Native visibility byte was not written")
        return {"decisions": flags, "scans": self.scans.copy(),
                "type_reads": self.type_reads.copy(), "native_scan_entries": self.native_scans}


def compare_frame(label, baseline, candidate):
    original, patched = baseline["decisions"], candidate["decisions"]
    require(len(original) > 0 and len(original) == len(patched),
            f"{label}: incomplete decisions ({len(original)}, {len(patched)})")
    for slot, (left, right) in enumerate(zip(original, patched)):
        require(left == right, f"{label}: query {slot}: base={left}, candidate={right}")
    return {
        "decisions": original,
        "queries": len(original),
        "baseline_scans": baseline["scans"],
        "candidate_scans": candidate["scans"],
        "native_scan_entries": [baseline["native_scan_entries"], candidate["native_scan_entries"]],
    }


def compare(base, candidate):
    worlds = Town(base), Town(candidate)
    results = {}

    def frame(label, members, expected, queries=None, stable=False, before_second=None, outside=False):
        require(label not in results, f"Duplicate case {label}")
        left, right = (world.frame(members, queries, before_second, outside) for world in worlds)
        result = compare_frame(label, left, right)
        require(left["decisions"] == expected,
                f"{label}: unexpected native result {left['decisions']}, expected {expected}")
        if stable:
            n = len(members)
            require(left["scans"]["type_count"] == n * len(expected),
                    f"{label}: original count loop did not visit the full fixture")
            require(right["scans"]["type_count"] == n and
                    sum(right["scans"].values()) <= 2*n, f"{label}: excess candidate scans {right}")
            if len(expected) > 1:
                require(sum(right["scans"].values()) < sum(left["scans"].values()),
                        f"{label}: observed no scan reduction")
        results[label] = result
        return result

    def mode(bits):
        for world in worlds:
            world.global_word(0x056A3880, bits)

    for n in (1, 5, 10, 11, 20, 50, 80):
        group = list(range(1, n+1))
        frame(f"population_{n}", group, [int(i <= 11) for i in group], stable=True)

    # A target with exactly L closer objects stays visible. Only L+1 hides.
    # Test both the independent count gate and the strict rank comparison.
    for name, bits, limit in (
        ("positive_zero", 0, 5), ("negative_zero", 0x80000000, 5),
        ("half", 0x3F000000, 10), ("one", 0x3F800000, 20),
        ("below_one", 0x3F7FFFFF, 10), ("unordered", 0x7FC00000, 10),
    ):
        mode(bits)
        for n in (limit, limit+1, limit+2):
            members = list(range(1, n+1))
            result = frame(f"{name}_{n}", members, [int(i <= limit+1) for i in members], stable=True)
            for which in ("baseline_scans", "candidate_scans"):
                require((result[which]["distance_scan"] == 0) == (n <= limit),
                        f"{name}_{n}: unexpected distance-scan gate in {which}")

    mode(0)
    group = list(range(1, 9))
    # Five strictly closer, two tied at the cutoff, one strictly farther.
    for world in worlds:
        world.move(7, -60, 1)  # sqrt(3601) quantizes to 60 just like (60,0).
    frame("quantized_ties", group, [1]*7+[0], stable=True)
    frame("ties_reverse_order", group[::-1], [0]+[1]*7, stable=True)
    for world in worlds:
        world.move(7, 70, 0)

    # Each fixture change below happens between actual outer calls on the
    # same machine, using the same stack, manager, actor and vector addresses.
    frame("before_motion", group, [1]*6+[0, 0])
    for world in worlds:
        world.move(8, 0, 1)
    frame("peer_moves_inside", group, [1]*5+[0, 0, 1])
    for world in worlds:
        world.move(0, 90, 0)
    frame("self_moves", group, [0]+[1]*6+[0])
    for world in worlds:
        world.move(0, 0, 0)
        world.move(8, 80, 0)
    frame("population_shrinks", group[:5], [1]*5)
    frame("population_grows", group, [1]*6+[0, 0])
    # Fixed query and vector length, different member at the same address.
    frame("replace_nearer", [8, 2, 3, 4, 5, 6, 7], [1], [7])
    frame("restore_nearer", group[:7], [0], [7])
    frame("duplicate_entry", [1, 1, 2, 3, 4, 5, 7], [0], [7])

    def rebuild(label, members, size_after, mutate, expected):
        # All four queries run under one outer EBP. Checking each interval
        # distinguishes one rebuild on query two from fallback on every query.
        r = frame(label, members, expected, [1, 7, 2, 8], before_second=mutate)
        original, patched = (w.type_reads.copy() for w in worlds)
        require(original == [len(members)] + [size_after]*3, f"{label}: native type reads {original}")
        require(patched == [len(members), size_after, 0, 0], f"{label}: cache type reads {patched}")
        require(r["native_scan_entries"] == [4, 0], f"{label}: unexpected native fallback")
        r.update(baseline_type_reads_by_query=original, candidate_type_reads_by_query=patched)

    def switch_manager(world):
        # Same begin/end, self, coordinates and mode. Only the manager pointer
        # distinguishes the new vector contents from the previous snapshot.
        world.word(ALT_MANAGER+12, SCAN_SLOTS)
        world.word(ALT_MANAGER+16, SCAN_SLOTS+len(group)*4)
        world.word(SCAN_SLOTS, actor(8))
        for slot in group:
            world.word(actor(slot)+0xC8, ALT_MANAGER)

    rebuild("manager_changes_during_pass", group, 8, switch_manager, [1, 1, 1, 0])
    for world in worlds:
        for slot in group:
            world.word(actor(slot)+0xC8, MANAGER)

    def switch_self(world):
        # Make both self pointers dispatch the same metric and share the
        # exact same coordinate provider. This isolates identity in the key.
        world.word(actor(80)+0xB8, actor(0)+0x1800)
        world.global_word(0x057B6FB8, actor(80))

    rebuild("self_pointer_changes_during_pass", group, 8, switch_self, [1, 0, 1, 0])
    for world in worlds:
        world.word(actor(80)+0xB8, actor(80)+0x1800)
        world.global_word(0x057B6FB8, actor(0))

    rebuild("self_x_moves_during_pass", group, 8, lambda w: w.move(0, 80, 0), [1, 1, 0, 1])
    for world in worlds:
        world.move(0, 0, 0)
        world.move(7, 0, 70)
    rebuild("self_y_moves_during_pass", group, 8, lambda w: w.move(0, 0, 80), [1, 1, 1, 0])
    for world in worlds:
        world.move(0, 0, 0)
        world.move(7, 70, 0)
    rebuild("vector_shrinks_during_pass", group, 5,
            lambda w: w.word(MANAGER+16, SCAN_SLOTS+5*4), [1, 1, 1, 1])

    def append_nearer(world):
        world.word(SCAN_SLOTS+6*4, actor(6))
        world.word(MANAGER+16, SCAN_SLOTS+7*4)

    rebuild("vector_grows_during_pass", [1, 2, 3, 4, 5, 7], 7, append_nearer, [1, 0, 1, 0])
    rebuild("limit_changes_during_pass", group, 8,
            lambda w: w.global_word(0x056A3880, 0x3F800000), [1, 1, 1, 1])
    mode(0)

    r = frame("outside_verified_pass", group, [1, 0, 1, 0], [1, 7, 2, 8], outside=True)
    require(r["native_scan_entries"] == [4, 4], "Independent actor calls missed the native scan tail")
    require(r["baseline_scans"] == r["candidate_scans"], "Independent actor scan counts differ")
    for world in worlds:
        require(world.type_reads == [len(group)]*4, "Unexpected reuse outside the verified pass")

    def check_null_read(uc, access, address, size, value, data):
        pc = uc.reg_read(UC_X86_REG_EIP)
        require(address == 0 and size == 4 and uc.mem_read(pc, 1) == b"\x64",
                f"Missing self: guest dereferenced {address:#x} at {pc:#x}")

    guards = []
    for world in worlds:
        world.global_word(0x057B6FB8, 0)
        guards.append(world.uc.hook_add(UC_HOOK_MEM_READ, check_null_read, begin=0, end=PAGE-1))
    r = frame("missing_self_low_count", group[:5], [1, 1], [1, 2])
    for key in ("baseline_scans", "candidate_scans"):
        require(r[key]["distance_scan"] == 0, "Missing-self low-count pass entered distance scan")
    for world, guard in zip(worlds, guards):
        world.uc.hook_del(guard)
        world.global_word(0x057B6FB8, actor(0))

    # The manager's type count and checked-cast/registry membership are
    # separate native predicates. The far target changes at the sixth peer.
    seven = group[:7]
    for world in worlds:
        world.register(1, False)
    r = frame("registry_miss", seven, [1], [7])
    require(r["baseline_scans"]["distance_scan"] == 7, "Registry miss skipped the rank scan")
    for world in worlds:
        world.register(1, True)
        world.word(actor(1)+0xA4, 2)
    frame("wrong_type", seven, [1], [7])
    for world in worlds:
        world.word(actor(2)+0xA4, 0x10)
    r = frame("only_five_typed", seven, [1], [7])
    require(r["baseline_scans"]["distance_scan"] == 0, "Native type count gate missed")
    for world in worlds:
        world.word(actor(1)+0xA4, 0x12)
        world.word(actor(2)+0xA4, 0x12)
    frame("typed_registered", seven, [0], [7])
    frame("self_in_scan", [0, 1, 2, 3, 4, 5, 7], [1, 0], [0, 7])

    def gated(label, expected, target=7):
        result = frame(label, seven, [expected], [target])
        for field in ("baseline_scans", "candidate_scans"):
            require(sum(result[field].values()) == 0, f"{label}: scanned after early gate")

    gated("self_query", 1, 0)
    for offset in (0x4CC, 0x4CD):
        for world in worlds:
            world.byte(profile(7)+offset, 1)
        gated(f"exempt_byte_{offset:x}", 1)
        for world in worlds:
            world.byte(profile(7)+offset, 2)
        frame(f"nonexempt_byte_{offset:x}", seven, [0], [7])
        for world in worlds:
            world.byte(profile(7)+offset, 0)
    for world in worlds:
        world.identity(0, 37)
        world.identity(7, 37)
    gated("same_nonzero_identity", 1)
    for world in worlds:
        world.identity(7, 38)
    frame("different_nonzero_identity", seven, [0], [7])
    for world in worlds:
        world.identity(7, 0)
        world.global_word(0x056A2250, 0)
    gated("no_context", 1)
    for world in worlds:
        world.global_word(0x056A2250, STATE)
        world.byte(OPTIONS+0xD, 0)
    gated("option_13_off", 1)
    for world in worlds:
        world.byte(OPTIONS+0xD, 1)
        world.word(actor(7)+0xC8, 0)
    gated("no_manager", 1)
    for world in worlds:
        world.word(actor(7)+0xC8, MANAGER)
        world.byte(STATE+4, 1)
        world.byte(OPTIONS+0xE, 1)
    gated("state_and_option_14", 0, 1)
    for world in worlds:
        world.byte(OPTIONS+0xE, 0)
    frame("state_without_option_14", seven, [1, 0], [1, 7])
    for world in worlds:
        world.byte(STATE+4, 0)
        world.byte(OPTIONS+0xE, 1)
    frame("option_14_without_state", seven, [1, 0], [1, 7])
    for world in worlds:
        world.byte(OVERRIDE+9, 1)
        world.word(OVERRIDE+0x5C, 1)
    r = frame("keep_initial_hide", seven, [0], [1])
    require(r["baseline_scans"]["distance_scan"] == 7, "Initial hide missed the late keep path")
    return {
        "pass_entry": hex(PASS), "vslot_offset": "0x20", "decision_call": "0x026A238F",
        "scan_unit": "One 4-byte read from a crowd manager vector slot",
        "case_count": len(results), "cases": results,
    }


def run(exe_path, receipt, base_path=None):
    """Replay the baseline reference and the exact image identified by the build receipt."""
    if base_path is None:
        raise ValueError("base_path (baseline EXE) must be provided explicitly")
    base_file = Path(base_path).resolve(strict=True)
    path = Path(exe_path).resolve(strict=True)
    with pefile.PE(str(base_file), fast_load=True) as base, pefile.PE(str(path), fast_load=True) as candidate:
        original_hash = sha256(base.__data__).hexdigest()
        candidate_hash = sha256(candidate.__data__).hexdigest()
        if receipt.get("reference_sha256"):
            require(original_hash == receipt["reference_sha256"], "Incorrect reference image")
        if receipt.get("output_sha256"):
            require(candidate_hash == receipt["output_sha256"], "Candidate and build receipt disagree")
        require(candidate_hash != original_hash, "Candidate is the original image")
        results = compare(base, candidate)
    return dict(reference_sha256=original_hash, candidate_sha256=candidate_hash, **results)


if __name__ == "__main__":
    import argparse
    import json

    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--baseline", required=True, type=Path, help="Baseline imefix EXE")
    parser.add_argument("--candidate", required=True, type=Path, help="Patched P0 candidate EXE")
    parser.add_argument("--receipt", type=Path, default=None, help="Optional build_p0_exe.py receipt JSON")
    args = parser.parse_args()
    rcpt = json.loads(args.receipt.read_text(encoding="utf-8")) if args.receipt else {}
    print(json.dumps(run(args.candidate, rcpt, base_path=args.baseline), indent=2, ensure_ascii=True))
