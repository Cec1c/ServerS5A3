"""Offline x86 sprite renderer comparison. Run with python -B and PYTHONDONTWRITEBYTECODE=1.

D3D9 COM, D3DX matrix helpers and the three process-heap imports are mocked. Internal calls (including
legacy guard thunks, the singleton getter and the cookie check) execute from
the supplied PE. Addresses below are preferred VAs in the specified baseline.
"""
import hashlib
import json
import math
import struct
import sys
from collections import Counter
from dataclasses import dataclass, field
from pathlib import Path

import pefile
from unicorn import Uc, UcError, UC_ARCH_X86, UC_MODE_32, UC_HOOK_CODE
from unicorn import UC_HOOK_MEM_UNMAPPED, UC_PROT_READ, UC_PROT_WRITE, UC_PROT_EXEC
from unicorn.x86_const import (
    UC_X86_REG_EAX, UC_X86_REG_ECX, UC_X86_REG_EIP, UC_X86_REG_ESP,
    UC_X86_REG_FS, UC_X86_REG_DS, UC_X86_REG_ES, UC_X86_REG_SS, UC_X86_REG_GDTR,
)

CTOR, QUEUE, FLUSH = 0x387E450, 0x387E790, 0x387D020
MODE, RELEASE, RESTORE, LINE = 0x387DDD0, 0x387E700, 0x387CEB0, 0x387DF00
IMMEDIATE, POINTS, SPECIAL, FULL_REJECT = 0x387DA80, 0x387E190, 0x387F1F0, 0x6EC91D8
SPRITES = 0x65D1518
CURSOR, FIRST, GENERAL, BUCKETS = 0x6590BB4, 0x6590BB8, 0x65D14EC, 0x65D14B0
BUFFER_GLOBALS = (0x6590BAC, 0x6590BA8, 0x6590BA4, 0x6590BA0)
STUB, RETURN, STACK = 0x18000000, 0x1800F000, 0x18110000
SCRATCH, MATRIX, CLIP = 0x18200000, 0x18200040, 0x18200090
GDT, TEB = 0x18300000, 0x18301000
DISCARD, NOOVERWRITE = 0x2000, 0x1000
PAGE = 4096


def require(ok, message):
    if not ok:
        raise ValueError(message)


def words(*values):
    return struct.pack(f"<{len(values)}I", *values)


def aligned(n):
    return (n + PAGE - 1) & -PAGE


class Image:
    def __init__(self, path):
        self.pe = pefile.PE(str(path), fast_load=True)
        self.sha = hashlib.sha256(self.pe.__data__).hexdigest()
        self.base = self.pe.OPTIONAL_HEADER.ImageBase
        require(self.base == 0x400000 and self.pe.FILE_HEADER.Machine == 0x14C,
                "Expected the 32-bit fixed-VA DNF image")
        self.pe.parse_data_directories(directories=[pefile.DIRECTORY_ENTRY["IMAGE_DIRECTORY_ENTRY_IMPORT"]])
        kernel = {imp.address: imp.name for dll in self.pe.DIRECTORY_ENTRY_IMPORT
                  if dll.dll.lower() == b"kernel32.dll" for imp in dll.imports}
        self.heap_api = {0x06e85968: (b"HeapAlloc", 3), 0x06e85b34: (b"GetProcessHeap", 0),
                         0x06e85974: (b"HeapFree", 3)}
        for slot, (name, _) in self.heap_api.items():
            require(kernel.get(slot) == name, f"IAT mismatch at {slot:#x}")
        self.pages = {}

    def page(self, address):
        if address not in self.pages:
            rva = address - self.base
            section = self.pe.get_section_by_rva(rva)
            if section is None:
                return None
            delta = rva - section.VirtualAddress
            size = min(PAGE, max(0, section.SizeOfRawData - delta))
            offset = section.PointerToRawData + delta
            flags = section.Characteristics
            perms = ((UC_PROT_READ if flags & 0x40000000 else 0)
                     | (UC_PROT_WRITE if flags & 0x80000000 else 0)
                     | (UC_PROT_EXEC if flags & 0x20000000 else 0))
            self.pages[address] = self.pe.__data__[offset:offset + size], perms
        return self.pages[address]


@dataclass
class Resource:
    kind: str
    tag: int
    refs: int = 1
    size: int = 0
    backing: int = 0
    locked: bool = False
    adds: int = 0
    releases: int = 0


@dataclass
class Trace:
    draws: list = field(default_factory=list)
    lines: list = field(default_factory=list)
    specials: list = field(default_factory=list)
    events: list = field(default_factory=list)
    locks: list = field(default_factory=list)


# Number of DWORD arguments including the COM receiver.
METHODS = {
    "device": {3: 1, 26: 7, 27: 7, 44: 3, 45: 3, 47: 2, 48: 2, 57: 3, 65: 3, 67: 4,
               68: 4, 69: 4, 81: 4, 82: 7, 89: 2, 100: 5, 101: 5, 104: 2, 105: 2},
    "texture": {1: 1, 2: 1, 17: 3},
    "vb": {1: 1, 2: 1, 11: 5, 12: 1},
    "ib": {1: 1, 2: 1, 11: 5, 12: 1},
}


class Machine:
    def __init__(self, image):
        self.image = image
        self.uc = u = Uc(UC_ARCH_X86, UC_MODE_32)
        u.mem_map(STUB, 0x10000)
        u.mem_map(STACK - 0x10000, 0x10000)
        u.mem_map(SCRATCH, 0x10000)
        u.mem_map(GDT, 2 * PAGE)
        # Real FS:[0] storage for MSVC SEH, leaving address zero unmapped.
        for index, base in ((1, 0), (2, TEB)):
            descriptor = struct.pack("<HHBBBB", 0xffff, base & 0xffff,
                                     base >> 16 & 255, 0x93, 0xcf, base >> 24)
            u.mem_write(GDT + index * 8, descriptor)
        u.reg_write(UC_X86_REG_GDTR, (0, GDT, 23, 0))
        for reg in (UC_X86_REG_DS, UC_X86_REG_ES, UC_X86_REG_SS):
            u.reg_write(reg, 8)
        u.reg_write(UC_X86_REG_FS, 16)
        u.mem_write(TEB, words(0xffffffff))
        u.hook_add(UC_HOOK_MEM_UNMAPPED, self._page_fault)
        self.callbacks = {}
        self.tables = {}
        self.objects = {}
        self.buffer_ids = []
        self.next_data = 0x20000000
        self.trace = Trace()
        self.unlocks = Counter()
        self.phase = "init"
        self.fail_batch = False
        self.failed = 0
        self.device_status = 0
        self.stream = self.indices = self.texture = self.fvf = 0
        self.stride = self.offset = 0
        self.viewport = struct.pack("<4I2f", 0, 0, 800, 600, 0, 1)
        self.state = {}
        self.identity = struct.pack("<16f", *(float(i % 5 == 0) for i in range(16)))
        self.transforms = {3: self.identity, 256: self.identity}
        self.math_calls = Counter()
        self.math_stubs = {}
        # Original import thunks reached by SPECIAL, e.g. 03ea95e6 -> [045887b8].
        for i, (slot, name, argc) in enumerate(((0x45887b8, "translation", 4),
                (0x4588798, "rotation_z", 2), (0x45887c4, "multiply", 3),
                (0x4588794, "ortho_off_center_lh", 7))):
            entry = STUB + 0x3100 + i*16
            self.math_stubs[entry] = name, argc
            u.mem_write(entry, b"\xc2" + struct.pack("<H", 4*argc))
            self.put(slot, entry)
        u.hook_add(UC_HOOK_CODE, self._matrix_api, begin=STUB+0x3100, end=STUB+0x3140)
        for table_index, (kind, slots) in enumerate(METHODS.items()):
            table = STUB + 0x4000 + table_index * 0x400
            self.tables[kind] = table
            for slot, argc in slots.items():
                entry = STUB + table_index * 0x800 + slot * 8
                self.callbacks[entry] = (kind, slot, argc)
                u.mem_write(table + slot * 4, words(entry))
                u.mem_write(entry, b"\xc2" + struct.pack("<H", 4 * argc))
        u.hook_add(UC_HOOK_CODE, self._com, begin=STUB, end=STUB + 0x1fff)
        self.allocations = {}
        self.heap_calls = Counter()
        self.recycled_buffers = []
        self.heap_stubs = {}
        for i, (slot, (name, argc)) in enumerate(image.heap_api.items()):
            entry = STUB + 0x3000 + i * 16
            self.heap_stubs[entry] = name, argc
            u.mem_write(entry, b"\xc2" + struct.pack("<H", argc * 4))
            self.put(slot, entry)
        u.hook_add(UC_HOOK_CODE, self._heap, begin=STUB+0x3000, end=STUB+0x3030)
        self.device = self._new("device", 0)
        self.textures = [self._new("texture", i + 1) for i in range(10)]
        # Preexisting engine device singleton and its initialized flag.
        self.put(0x5846610, self.device)
        self.put(0x5846768, 1)
        require(self.call(0x387E6A0, self.device, caller_pop=True) == SPRITES,
                "native sprite singleton construction failed")
        self.call(MODE, 1)
        self.phase = "queue"

    def _page_fault(self, u, access, addr, size, value, _):
        if addr < self.image.base:
            return False
        page = addr & -PAGE
        result = self.image.page(page)
        if result is None:
            return False
        buf, perms = result
        u.mem_map(page, PAGE, perms)
        if buf:
            u.mem_write(page, buf)
        return True

    def put(self, address, value):
        # Unicorn's host mem_write does not dispatch memory-fault hooks.
        if address < STUB:
            try:
                self.uc.mem_read(address, 4)
            except UcError:
                require(self._page_fault(self.uc, 0, address, 4, 0, None), "bad fixture VA")
        self.uc.mem_write(address, words(value))

    def read(self, address):
        try:
            data = self.uc.mem_read(address, 4)
        except UcError:
            require(self._page_fault(self.uc, 0, address, 4, 0, None), f"unknown image VA {address:#x}")
            data = self.uc.mem_read(address, 4)
        return int.from_bytes(data, "little")

    def _new(self, kind, tag, size=0):
        ptr = SCRATCH + 0x1000 + 16 * len(self.objects)
        if size and self.recycled_buffers:
            ptr = self.recycled_buffers.pop(0)
            require(self.objects[ptr].refs == 0, "mock reused a live COM object")
        obj = self.objects[ptr] = Resource(kind, tag, size=size)
        self.put(ptr, self.tables[kind])
        if size:
            require(0 < size <= 16 * 1024 * 1024, f"invalid {kind} size {size}")
            obj.backing = self.next_data
            self.next_data += aligned(size) + PAGE
            self.uc.mem_map(obj.backing, aligned(size))
            self.uc.mem_write(obj.backing, b"\xa5" * size)
            self.buffer_ids.append(ptr)
        return ptr

    def call(self, entry, *args, caller_pop=False):
        u = self.uc
        frame = words(RETURN, *args)
        sp = STACK - 0x100 - len(frame)
        u.mem_write(sp, frame)
        u.reg_write(UC_X86_REG_ESP, sp)
        u.reg_write(UC_X86_REG_ECX, SPRITES)
        try:
            u.emu_start(entry, RETURN, count=10_000_000)
        except Exception as error:
            raise RuntimeError(f"{self.phase} entry={entry:#x} "
                               f"eip={u.reg_read(UC_X86_REG_EIP):#x}: {error}") from error
        require(u.reg_read(UC_X86_REG_EIP) == RETURN, f"entry {entry:#x} did not return")
        require(u.reg_read(UC_X86_REG_ESP) == sp + (4 if caller_pop else len(frame)), f"stack mismatch at {entry:#x}")
        return u.reg_read(UC_X86_REG_EAX)

    def _matrix_api(self, u, pc, size, _):
        name, argc = self.math_stubs[pc]
        self.math_calls[name] += 1
        raw = u.mem_read(u.reg_read(UC_X86_REG_ESP)+4, 4*argc)
        out = struct.unpack_from("<I", raw)[0]
        mat = list(struct.unpack("<16f", self.identity))
        args = struct.unpack_from(f"<{argc-1}f", raw, 4)
        if name == "translation":
            mat[12:15] = args
        elif name == "rotation_z":
            c, s = math.cos(args[0]), math.sin(args[0])
            mat[0], mat[1], mat[4], mat[5] = c, s, -s, c
        elif name == "multiply":
            a, b = [struct.unpack("<16f", u.mem_read(addr, 64))
                    for addr in struct.unpack_from("<2I", raw, 4)]
            mat = [sum(a[4*i+k]*b[4*k+j] for k in range(4)) for i in range(4) for j in range(4)]
        else:
            l,r,b,t,n,f = args
            mat[0], mat[5], mat[10] = 2/(r-l), 2/(t-b), 1/(f-n)
            mat[12:15] = [(l+r)/(l-r), (t+b)/(b-t), n/(n-f)]
        u.mem_write(out, struct.pack("<16f", *mat))
        u.reg_write(UC_X86_REG_EAX, out)

    def _heap(self, u, pc, size, _):
        name, argc = self.heap_stubs[pc]
        self.heap_calls[name.decode()] += 1
        handle = 0xBA001000
        result = handle
        if argc:
            args = struct.unpack("<3I", u.mem_read(u.reg_read(UC_X86_REG_ESP)+4, 12))
            require(args[0] == handle and args[1] in (0, 8), "bad heap arguments")
            if name == b"HeapAlloc":
                length = args[2]
                require(0 < length <= 16*1024*1024, f"unexpected allocation size {length}")
                result = self.next_data
                self.next_data += aligned(length) + PAGE
                u.mem_map(result, aligned(length), UC_PROT_READ | UC_PROT_WRITE)
                if not args[1]:
                    u.mem_write(result, b"\xcd"*length)
                self.allocations[result] = length
            else:
                addr = args[2]
                length = self.allocations.pop(addr)
                u.mem_unmap(addr, aligned(length))
                result = 1
        u.reg_write(UC_X86_REG_EAX, result)

    def _com(self, u, pc, size, _):
        kind, slot, argc = self.callbacks[pc]
        stack = u.reg_read(UC_X86_REG_ESP)
        ptr, *args = struct.unpack(f"<{argc}I", u.mem_read(stack + 4, 4 * argc))
        obj = self.objects[ptr]
        require(obj.refs > 0 and obj.kind == kind, f"invalid {kind} receiver {ptr:#x}")
        result = 0
        if slot in (1, 2):
            if slot == 1:
                obj.adds += 1
                obj.refs += 1
            else:
                require(not obj.locked, "Release while locked")
                obj.releases += 1
                obj.refs -= 1
            result = obj.refs
        elif kind == "device":
            result = self._device(slot, args)
        elif kind == "texture":
            level, output = args
            require(level == 0, "unexpected mip level")
            u.mem_write(output, words(21, 1, 0, 1, 0, 0, 256, 128))
        elif slot == 11:
            offset, length, output, flags = args
            require(not obj.locked and offset < obj.size and offset + length <= obj.size,
                    f"bad {kind} Lock({offset}, {length}) size={obj.size}")
            bad = self.fail_batch and kind == "vb" and self.phase == "flush"
            self.trace.locks.append((self.phase, kind, offset, length, flags, bad))
            if bad:
                self.fail_batch = False
                self.failed += 1
                self.put(output, 0)
                result = 0x8876086c
            else:
                if flags & DISCARD:
                    u.mem_write(obj.backing, b"\xa5" * obj.size)
                obj.locked = True
                self.put(output, obj.backing + offset)
        elif slot == 12:
            require(obj.locked, f"{kind} Unlock without Lock")
            obj.locked = False
            self.unlocks[kind] += 1
        u.reg_write(UC_X86_REG_EAX, result)

    def _device(self, slot, a):
        if slot == 3:
            return self.device_status
        if slot in (26, 27):
            length, usage, fmt, pool, out, shared = a
            kind = "vb" if slot == 26 else "ib"
            require(pool == 0 and shared == 0 and (kind == "vb" or fmt == 101),
                    "unexpected resource geometry")
            self.put(out, self._new(kind, len(self.buffer_ids), length))
        elif slot == 44:
            self.transforms[a[0]] = bytes(self.uc.mem_read(a[1], 64))
        elif slot == 45:
            self.uc.mem_write(a[1], self.transforms[a[0]])
        elif slot == 68:
            self.put(a[2], self.state[(69, a[0], a[1])])
        elif slot in (101, 105):
            if slot == 101:
                stage, out, offset, stride = a
                require(stage == 0, "unexpected stream query")
                self.put(offset, self.offset)
                self.put(stride, self.stride)
                ptr = self.stream
            else:
                out, = a
                ptr = self.indices
            if ptr:
                self.objects[ptr].refs += 1
                self.objects[ptr].adds += 1
            self.put(out, ptr)
        elif slot == 47:
            self.viewport = bytes(self.uc.mem_read(a[0], 24))
        elif slot == 48:
            self.uc.mem_write(a[0], self.viewport)
        elif slot in (57, 67, 69):
            self.state[(slot, *a[:-1])] = a[-1]
        elif slot == 65:
            require(a[0] == 0, "unexpected texture stage")
            self.texture = a[1]
        elif slot == 89:
            self.fvf = a[0]
        elif slot == 100:
            stage, self.stream, self.offset, self.stride = a
            require(stage == 0, "unexpected VB stream")
        elif slot == 104:
            self.indices = a[0]
        elif slot == 82:
            if self.indices == self.read(BUFFER_GLOBALS[3]):
                self._special_dip(a)
            else:
                self._dip(*a)
        elif slot == 81:
            primitive, start, count = a
            require(primitive == 2 and count >= 1 and self.texture == 0, "unexpected line draw")
            payload = self._vertices(start, 2*count)
            self.trace.lines.append((tuple(a), payload, self.viewport))
            self.trace.events.append(("line", len(self.trace.lines)))
        return 0

    def _vertices(self, index, count):
        vb = self.objects[self.stream]
        start = self.offset + index * self.stride
        end = start + count * self.stride
        require(vb.kind == "vb" and vb.refs and not vb.locked and self.fvf == 0x144
                and self.stride == 28 and 0 <= start < end <= vb.size, "bad VB draw range")
        return bytes(self.uc.mem_read(vb.backing + start, end - start))

    def _special_dip(self, args):
        primitive, base, low, num, start, count = args
        indices_used = count*3 if primitive == 4 else count+2
        require(primitive in (4,5,6) and num > 0 and count > 0, "bad special geometry")
        ib = self.objects[self.indices]
        require(ib.refs and not ib.locked and 2*(start+indices_used) <= ib.size, "bad special IB")
        raw = bytes(self.uc.mem_read(ib.backing + 2*start, 2*indices_used))
        require(all(low <= i < low+num for i, in struct.iter_unpack("<H", raw)), "special index range")
        payload = self._vertices(base+low, num)
        self.trace.specials.append((tuple(args), self.objects[self.texture].tag, ib.tag,
                                    raw, payload, self.viewport, tuple(sorted(self.transforms.items())),
                                    tuple(sorted(self.state.items()))))
        self.trace.events.append(("special", len(self.trace.specials)))

    def _dip(self, primitive, base, minimum, num, start, count):
        ib = self.objects[self.indices]
        tex = self.objects[self.texture]
        require(primitive == 4 and count > 0 and count % 2 == 0, "unexpected DIP topology")
        require(ib.kind == "ib" and ib.refs and not ib.locked and 2*(start + 3*count) <= ib.size,
                "bad IB draw range")
        require(tex.kind == "texture" and tex.refs, "invalid draw texture")
        indices = bytes(self.uc.mem_read(ib.backing + 2*start, 6*count))
        payload = bytearray()
        for quad in struct.iter_unpack("<6H", indices):
            low = min(quad)
            require(set(quad) == set(range(low, low + 4)) and minimum <= low
                    and low + 4 <= minimum + num, f"invalid sprite indices {quad}")
            payload.extend(self._vertices(base + low, 4))
        draw = (tex.tag, (primitive, base, minimum, num, start, count), ib.tag,
                indices, bytes(payload), self.viewport, tuple(sorted(self.state.items())))
        self.trace.draws.append(draw)
        self.trace.events.append(("dip", len(self.trace.draws)))

    def queue(self, serial, texture=0, tail=False, clipped=False, accept=True):
        n = 16 if tail else 24 + serial % 8
        x, y = serial % 59, serial % 37
        self.uc.mem_write(SCRATCH, struct.pack("<4i", x, y, x+n, y+n))
        self.uc.mem_write(MATRIX, struct.pack("<16f", 1.25,.125,0,0, -.25,1,0,0,
                                              0,0,1,0, serial+0.25, 21.75,0,1))
        self.uc.mem_write(CLIP, struct.pack("<4h", 3, 8, 758, 529))
        color = (0xff000000 if tail else 0xa0000000) | (serial+1)
        value = self.call(QUEUE, self.textures[texture], SCRATCH, CLIP if clipped else 0,
                          MATRIX, color, serial & 1, (serial >> 1) & 1, (serial >> 2) & 1)
        require(value & 255 == int(accept), f"unexpected sprite {serial} return AL={value & 255}")
        return value & 255

    def pending(self):
        return [self.read(GENERAL), *[self.read(BUCKETS + i*8 + 4) for i in range(6)]]

    def refs(self):
        return [self.objects[t].refs - 1 for t in self.textures]

    def flush(self):
        self.phase = "flush"
        try:
            self.call(FLUSH)
        finally:
            self.phase = "queue"



def feed(m, start, stop, texture=0, tail=False):
    for i in range(start, stop):
        m.queue(i, texture, tail)


def watch(m, pc, observe):
    def on_hit(uc, address, size, unused):
        observe()
    return m.uc.hook_add(UC_HOOK_CODE, on_hit, begin=pc, end=pc)


def vb_ranges(m, start):
    return [list(lock[2:5]) for lock in m.trace.locks[start:] if lock[1] == "vb"]


def uncommitted_full(m):
    # The two native counters normally advance together. A direct immediate
    # draw at the ring end wraps the VB cursor without draining the full queue.
    feed(m, 0, 8000)
    require(m.read(GENERAL) == m.read(CURSOR) == 8000, "queue never reached full capacity")
    uv = SCRATCH + 0x200
    m.uc.mem_write(uv, struct.pack("<4f", .125,.25,.875,.75))
    xy = struct.unpack("<8I", struct.pack("<8f", 12,24,12,8,36,24,36,8))
    m.phase = "immediate_wrap"
    lock_start = len(m.trace.locks)
    require(m.call(IMMEDIATE, m.textures[1], 0, *xy, 0xff001f41, uv) & 255, "immediate wrap failed")
    wrap = vb_ranges(m, lock_start)
    require(wrap == [[0,112,DISCARD]] and m.read(CURSOR) == 1 and m.read(GENERAL) == 8000,
            "direct native draw did not produce the full-queue guard precondition")

    def metadata():
        return hashlib.sha256(m.uc.mem_read(0x6590be0, 8000*32)).hexdigest()

    # P1-A first/end count only completed shadow writes. Observe them read-only;
    # the reject branch must not extend the range before native recovery runs.
    dirty_bounds = (0x072fcf68, 0x072fcf6c)
    dirty_before = [m.read(a) for a in dirty_bounds]
    before = metadata()
    refs_before = m.refs()
    adds_before = [m.objects[t].adds for t in m.textures]
    reject_before = m.read(0x6eb0298)
    written, hits = [], []
    def inspect_written_quad():
        destination = m.read(0x65d14e8)
        written.append(bytes(m.uc.mem_read(destination, 112)))

    hook_1 = watch(m, 0x387ef9b, inspect_written_quad)
    hook_2 = watch(m, FULL_REJECT, lambda: hits.append(m.read(GENERAL)))
    m.phase = "reject"
    al = m.queue(8001, 2, accept=False)
    m.uc.hook_del(hook_1)
    m.uc.hook_del(hook_2)
    require(len(written) == 1 and all(struct.unpack_from("<I", written[0], k+16)[0] == 0xa0001f42
            for k in range(0,112,28)), "uncommitted native vertex write missing")
    result = {
        "native_immediate_wrap": wrap, "return_al": al, "reject_pc": hex(FULL_REJECT),
        "guard_hits_with_count": hits, "native_reject_counter_delta": m.read(0x6eb0298)-reject_before,
        "recovery_flag": m.read(0x6eb0228), "cursor_after_reject": m.read(CURSOR),
        "metadata_count_after_reject": m.read(GENERAL), "metadata_unchanged": before == metadata(),
        "refs_unchanged": refs_before == m.refs(), "held_before": sum(refs_before),
        "addrefs_unchanged": adds_before == [m.objects[t].adds for t in m.textures],
        "dirty_range_before": dirty_before, "dirty_range_after": [m.read(a) for a in dirty_bounds],
        "rejected_quad_sha256": hashlib.sha256(written[0]).hexdigest(),
        "draws_at_reject": len(m.trace.draws),
    }
    # DISCARD invalidated the original GPU ring. Drop its outstanding references
    # via real teardown; the rejected sprite must never appear in the new frame.
    m.call(RELEASE)
    result["refs_after_release"] = m.refs()
    m.call(RESTORE)
    m.phase = "queue"
    m.queue(8002, 3)
    m.flush()
    return result


def special_draw(m):
    a = SCRATCH + 0x200
    for offset, fmt, values in ((0, "2f", (20,30)), (16, "2f", (2,3)),
            (32, "4i", (0,0,128,128)), (48, "4i", (0,0,800,600)),
            (64, "2f", (1,1)), (80, "2f", (17,25))):
        m.uc.mem_write(a+offset, struct.pack("<"+fmt, *values))
    angle = struct.unpack("<I", struct.pack("<f", 0.375))[0]
    return m.call(SPECIAL, a, a+16, a+32, a+48, m.textures[2], 0, a+64, a+80,
                  angle, 0xff000099, 0, 3) & 255


def direct_boundary(m, name):
    """Draw around the direct writer and capture the first subsequent VB upload."""
    feed(m, 0, 3)
    if name == "immediate_sprite":
        m.call(MODE, 0)  # native flush then enter immediate mode
        hits = []
        hook = watch(m, IMMEDIATE, lambda: hits.append(m.read(CURSOR)))
        lock_start = len(m.trace.locks)
        m.phase = "direct"
        m.queue(3, 2)  # normal submitter calls DA80 with all twelve arguments
        m.uc.hook_del(hook)
        m.call(MODE, 1)
        first = 4
    elif name == "point_list":
        hits = []
        hook = watch(m, POINTS, lambda: hits.append(m.read(CURSOR)))
        a = SCRATCH+0x200
        coords = (2,3, 17,31, 19,23, 44,57)
        m.uc.mem_write(a, words(0,a+32,a+64,a+64))
        m.uc.mem_write(a+32, struct.pack("<8i", *coords))
        lock_start = len(m.trace.locks)
        m.phase = "direct"
        m.call(POINTS, a, 0xfe865723, CLIP)  # native point list flushes queued sprites
        m.uc.hook_del(hook)
        first = 3
    else:
        m.flush()
        hits = []
        hook = watch(m, SPECIAL, lambda: hits.append(m.read(CURSOR)))
        lock_start = len(m.trace.locks)
        m.phase = "direct"
        require(special_draw(m) == 1, "special renderer returned false")
        m.uc.hook_del(hook)
        first = 3
    locks = vb_ranges(m, lock_start)
    after = len(m.trace.locks)
    m.phase = "after_direct"
    feed(m, first, first+3)
    m.flush()
    return {"entry_hits_at_cursor": hits, "direct_vb_ranges": locks,
            "next_vb_ranges": vb_ranges(m, after), "draw_order": [e[0] for e in m.trace.events],
            "d3dx_calls": dict(m.math_calls),
            "special_args": [list(d[0]) for d in m.trace.specials],
            "special_vb_bytes": sum(len(d[4]) for d in m.trace.specials),
            "special_ib_bytes": sum(len(d[3]) for d in m.trace.specials),
            "line_vb_bytes": sum(len(line[1]) for line in m.trace.lines)}


def case(m, name, candidate):
    observed = {}
    if name == "full_uncommitted_reject":
        return uncommitted_full(m)
    if name in ("immediate_sprite", "point_list", "special_sprite"):
        return direct_boundary(m, name)
    if name == "three_same_texture":
        feed(m, 0, 3)
        observed["before_flush"] = m.pending()
        m.flush()
    elif name == "mixed_100":
        for i in range(100):
            m.queue(i, (i//3) % 5, tail=i % 20 == 19, clipped=i % 7 == 2)
        observed["before_flush"] = m.pending()
        m.flush()
    elif name == "tail_6_to_7":
        for i in range(6):
            m.queue(i, i, tail=True)
        observed["after_6"] = m.pending()
        m.queue(6, 6, tail=True)
        observed["after_7"] = m.pending()
        observed["draws_before_explicit_flush"] = len(m.trace.draws)
        m.flush()
    elif name == "bucket_700_to_701":
        feed(m, 0, 700, tail=True)
        observed["after_700"] = m.pending()
        m.queue(700, tail=True)
        observed["after_701"] = m.pending()
        m.flush()
    elif name == "queue_8000_to_8001":
        feed(m, 0, 8000)
        observed["full"] = m.pending()
        observed["cursor_full"] = m.read(CURSOR)
        m.queue(8000, 1)
        observed["after_wrap"] = m.pending()
        observed["cursor_after_wrap"] = m.read(CURSOR)
        observed["draws_before_explicit_flush"] = len(m.trace.draws)
        m.flush()
    elif name == "batch_lock_failure":
        for i, (tex, tail) in enumerate(((0, False), (1, True), (1, True), (2, True),
                                         (3, False), (0, True), (3, False))):
            m.queue(i, tex, tail)
        observed["refs_before_fault"] = m.refs()
        observed["counts_before_fault"] = m.pending()
        m.fail_batch = True
        m.flush()
        observed["fault_injections"] = m.failed
        observed["after_fault"] = m.pending()
        observed["refs_after_fault"] = m.refs()
        observed["draws_in_fault_window"] = len(m.trace.draws)
        observed["fault_window_quads"] = sum(d[1][-1]//2 for d in m.trace.draws)
        m.fail_batch = False
        m.queue(7, 4)
        m.flush()
    elif name.startswith("recreate"):
        m.queue(0, 0)
        m.flush()
        m.queue(1, 1)
        m.queue(2, 2, tail=True)
        m.queue(3, 2, tail=True)
        m.queue(4, 3, tail=True)
        observed["refs_before_release"] = m.refs()
        old = [m.read(g) for g in BUFFER_GLOBALS]
        old_objs = [m.objects[p] for p in old]
        m.phase = "device_release"
        m.device_status = 0x88760868 if name.endswith("lost") else 0
        m.call(RELEASE)
        observed["native_buffers_released"] = all(o.refs == 0 and o.releases == 1 for o in old_objs)
        observed["buffer_globals_cleared"] = all(m.read(g) == 0 for g in BUFFER_GLOBALS)
        observed["queues_at_release"] = m.pending()
        observed["refs_at_release"] = m.refs()
        observed["live_heap_at_release"] = len(m.allocations)
        observed["draws_at_release"] = len(m.trace.draws)
        # Same COM addresses on a new device-resource generation, new storage.
        m.recycled_buffers = old.copy()
        m.device_status = 0
        m.phase = "device_restore"
        m.call(RESTORE)
        observed["same_buffer_addresses"] = [m.read(g) for g in BUFFER_GLOBALS] == old
        observed["queues_at_restore"] = m.pending()
        m.phase = "queue"
        m.queue(5, 4)
        m.flush()
        observed["post_restore_colors"] = colors(m.trace.draws[observed["draws_at_release"]:])
        m.phase = "device_release"
        m.call(RELEASE)
        observed["live_heap_final"] = len(m.allocations)
    elif name == "immediate_pending":
        # Direct caller with live queue entries on both sides of an immediate vertex.
        m.queue(0)
        m.queue(1, 1, tail=True)
        uv = SCRATCH+0x200
        m.uc.mem_write(uv, struct.pack("<4f", .125,.25,.875,.75))
        xy = struct.unpack("<8I", struct.pack("<8f", 6,19,6,7,22,19,22,7))
        m.phase = "direct"
        before = len(m.trace.locks)
        require(m.call(IMMEDIATE, m.textures[2], 0, *xy, 0xff000003, uv) & 255,
                "pending-queue immediate draw failed")
        observed["direct_vb_ranges"] = vb_ranges(m,before)
        observed["pending_after_immediate"] = m.pending()
        before = len(m.trace.locks)
        m.phase = "queue"
        m.queue(3)
        m.flush()
        observed["upload"] = vb_ranges(m,before)
        observed["drawn_colors"] = colors(m.trace.draws)
    elif name == "immediate_line_discard":
        feed(m, 0, 3)
        m.phase = "line"
        m.call(LINE, 11, 27, 103, 51, 0xff3195a7, 0)
        observed["line_lock_count"] = len(m.trace.locks)
        observed["queue_after_line"] = m.pending()
        m.phase = "after_line"
        feed(m, 3, 6)
        m.flush()
        observed["first_upload_after_line"] = [list(v[2:5]) for v in
            m.trace.locks[observed["line_lock_count"]:] if v[1] == "vb"]
        observed["next_lock_start"] = len(m.trace.locks)
        feed(m, 6, 8)
        m.flush()
        observed["next_upload"] = [list(v[2:5]) for v in
            m.trace.locks[observed["next_lock_start"]:] if v[1] == "vb"]
    else:
        raise ValueError(f"unknown case {name}")
    return observed


def colors(draws):
    # Each fixture gives its sprite a unique low 24-bit diffuse color.
    result = []
    for draw in draws:
        for i in range(0, len(draw[4]), 112):
            values = [struct.unpack_from("<I", draw[4], i + j + 16)[0] for j in (0,28,56,84)]
            require(len(set(values)) == 1, "inconsistent diffuse colors in a quad")
            result.append(values[0] & 0xffffff)
    return result


CASES = {
    "three_same_texture": 3, "mixed_100": 100, "tail_6_to_7": 7,
    "bucket_700_to_701": 701, "queue_8000_to_8001": 8001,
    "batch_lock_failure": 8, "recreate_ready": 6, "recreate_lost": 6,
    "immediate_line_discard": 8, "immediate_sprite": 7, "point_list": 6,
    "special_sprite": 6, "full_uncommitted_reject": 8003, "immediate_pending": 4,
}


def measure(m, name, obs):
    trace = m.trace
    vb = [v for v in trace.locks if v[1] == "vb"]
    ids = colors(trace.draws)
    stats = {
        "observations": obs, "draw_indexed_calls": len(trace.draws) + len(trace.specials), "quads": len(ids),
        "vb_locks": len(vb), "vb_unlocks": m.unlocks["vb"],
        "queue_vb_locks": sum(v[0] == "queue" for v in vb),
        "ib_locks": sum(v[1] == "ib" for v in trace.locks), "ib_unlocks": m.unlocks["ib"],
        "lock_histogram": dict(Counter(f"{phase}/{kind}/{flags:#x}/{length}/"
                                      f"{'fail' if fail else 'ok'}"
                                      for phase,kind,offset,length,flags,fail in trace.locks)),
        "draw_primitive_calls": len(trace.lines), "refs_final": m.refs(),
        "addrefs": [m.objects[t].adds for t in m.textures],
        "releases": [m.objects[t].releases for t in m.textures],
        "queue_final": m.pending(), "heap_calls": dict(m.heap_calls),
        "vertex_bytes": 112*len(ids), "index_bytes": 12*len(ids),
        "vertex_sha256": hashlib.sha256(b"".join(d[4] for d in trace.draws)).hexdigest(),
        "ib_sha256": hashlib.sha256(b"".join(d[3] for d in trace.draws)).hexdigest(),
        "texture_order_sha256": hashlib.sha256(b"".join(words(d[0])* (d[1][-1]//2)
                                                        for d in trace.draws)).hexdigest(),
        "quad_order_sha256": hashlib.sha256(words(*ids)).hexdigest(),
    }
    return stats


def checks(m, name, obs, candidate):
    """Validate fixture coverage as well as correctness; missing draws cannot pass."""
    issues = []

    def check(ok, reason):
        if not ok:
            issues.append(reason)

    draws = m.trace.draws
    ids = colors(draws)
    expected = list(range(1, CASES[name]+1))
    if name == "full_uncommitted_reject":
        expected = [8001,8003]
        check(obs["guard_hits_with_count"] == [8000] and obs["native_reject_counter_delta"] == 1
              and obs["return_al"] == 0 and obs["recovery_flag"] == 1, "full reject path not executed")
        check(obs["cursor_after_reject"] == 1 and obs["metadata_count_after_reject"] == 8000
              and obs["metadata_unchanged"] and obs["refs_unchanged"] and obs["addrefs_unchanged"]
              and obs["held_before"] == 8000 and obs["draws_at_reject"] == 1
              and not any(obs["refs_after_release"]), "rejected write committed or leaked")
        if candidate:
            check(obs["dirty_range_before"] == obs["dirty_range_after"] == [0,0],
                  "rejected shadow write was marked dirty")
    elif name in ("immediate_sprite", "point_list", "special_sprite"):
        check(obs["entry_hits_at_cursor"] == [3], "native direct writer not reached")
        if name == "immediate_sprite":
            check(obs["direct_vb_ranges"] == [[336,112,NOOVERWRITE]]
                  and obs["draw_order"] == ["dip","dip","dip"], "direct NOOVERWRITE missing")
            first = 4
        elif name == "point_list":
            check(obs["direct_vb_ranges"][-1:] == [[0,112,DISCARD]] and obs["line_vb_bytes"] == 112
                  and obs["draw_order"] == ["dip","line","dip"], "point list or DISCARD missing")
            first = 3
        else:
            check(obs["direct_vb_ranges"] == [[0,896,DISCARD]]
                  and obs["special_args"] == [[4,0,0,16,0,8]] and obs["special_ib_bytes"] == 48
                  and obs["special_vb_bytes"] == 448 and obs["draw_order"] == ["dip","special","dip"],
                  "special draw or DISCARD missing")
            first = 3
        if candidate:
            allowed = (DISCARD, NOOVERWRITE) if name == "immediate_sprite" else (DISCARD,)
            check(obs["next_vb_ranges"] in ([[112*first,336,flag]] for flag in allowed),
                  "batch reused invalid VB state")
    elif name.startswith("recreate"):
        # The old lost-device path may retain stale queued entries on the reference.
        if candidate or name == "recreate_ready":
            expected = [1, 6]
        else:
            expected = [1, 6] + [0xa5a5a5]*4
        check(obs["native_buffers_released"] and obs["buffer_globals_cleared"]
              and obs["same_buffer_addresses"], "release/restore did not recreate four buffers")
        check(obs["draws_at_release"] == 1, "release drew the pending batch")
        if candidate:
            check(not any(obs["queues_at_release"] + obs["refs_at_release"]
                          + obs["queues_at_restore"]), "pending metadata or references survived reset")
            check(obs["post_restore_colors"] == [6], "stale or missing draw on reused buffers")
            check(obs["live_heap_at_release"] == obs["live_heap_final"] == 0,
                  "unreleased allocation at teardown")
    elif name == "batch_lock_failure":
        check(obs["refs_before_fault"] == [2, 2, 1, 2, 0, 0, 0, 0, 0, 0]
              and obs["counts_before_fault"] == [3, 2, 1, 1, 0, 0, 0],
              "mixed repeated ownership did not reach the failure point")
        check(not any(obs["after_fault"] + obs["refs_after_fault"]), "failed batch retained ownership")
        if candidate:
            expected = [8]
            check(obs["fault_injections"] == 1, "no batch VB Lock to fail")
            check(obs["draws_in_fault_window"] == 0, "failed upload reached DrawIndexedPrimitive")
        else:
            check(obs["fault_injections"] == 0 and obs["fault_window_quads"] == 7,
                  "baseline flush did not exercise original immediate uploads")
    elif name == "three_same_texture":
        check(obs["before_flush"] == [3,0,0,0,0,0,0] and len(draws) == 1,
              "three ordinary sprites must reach one DIP")
    elif name == "mixed_100":
        check(obs["before_flush"][0] == 95 and sum(obs["before_flush"][1:]) == 5,
              "mixed case did not queue 95 ordinary and five bucket sprites")
    elif name == "tail_6_to_7":
        check(obs["after_6"] == [0,1,1,1,1,1,1] and obs["after_7"] == [0,1,0,0,0,0,0]
              and obs["draws_before_explicit_flush"] == 6, "seventh tail did not flush six buckets")
    elif name == "bucket_700_to_701":
        check(obs["after_700"] == [0,700,0,0,0,0,0] and obs["after_701"] == [0,700,1,0,0,0,0],
              "701st entry did not spill to the next native bucket")
    elif name == "queue_8000_to_8001":
        check(obs["full"] == [8000,0,0,0,0,0,0] and obs["cursor_full"] == 8000
              and obs["after_wrap"] == [1,0,0,0,0,0,0] and obs["cursor_after_wrap"] == 1
              and obs["draws_before_explicit_flush"] == 1, "8000-slot wrap not observed")
    elif name == "immediate_pending":
        check(obs["direct_vb_ranges"] == [[224,112,NOOVERWRITE]]
              and obs["pending_after_immediate"] == [1,1,0,0,0,0,0]
              and obs["drawn_colors"] == [3,2,1,4], "pending queue crossed direct draw incorrectly")
        if candidate:
            check(obs["upload"] == [[0,448,DISCARD]], "overlapping rescan did not rename the buffer")
    elif name == "immediate_line_discard":
        check([e[0] for e in m.trace.events] == ["dip","line","dip","dip"],
              "line crossed a sprite draw")
        line_locks = [v for v in m.trace.locks if v[0] == "line" and v[1] == "vb"]
        check(any(v[2:5] == (0,56,DISCARD) for v in line_locks), "missing native line DISCARD")
        if candidate:
            check(obs["first_upload_after_line"] == [[3*112,3*112,DISCARD]]
                  and obs["next_upload"] == [[6*112,2*112,NOOVERWRITE]],
                  "incorrect VB generation across line DISCARD/append")
    check(sorted(ids) == expected, "drawn sprite IDs differ from the submitted fixture")
    if candidate or not name.startswith("recreate"):
        check(not any(m.refs()) and not any(m.pending()), "outstanding queue entries or texture refs")
    check(not any(o.locked for o in m.objects.values()), "buffer remained locked")
    if not candidate:
        expected_locks = {"three_same_texture":3, "mixed_100":100,
                          "bucket_700_to_701":701, "queue_8000_to_8001":8001}
        if name in expected_locks:
            check(sum(v[1] == "vb" for v in m.trace.locks) == expected_locks[name],
                  "baseline VB Lock count differs from submitted workload")
    return issues


def compare(name, reference, current):
    # Equality is checked on complete bytes; the JSON digests summarize the comparison.
    errors = []
    if name == "batch_lock_failure":
        old, new = reference.draws[-1:], current.draws[-1:]
    elif name.startswith("recreate"):
        # Reference lost-device path can render stale queues. Compare each new
        # generation's one valid quad; checks() independently rejects stale P1 draws.
        old = [d for d in reference.draws if colors([d]) in ([1], [6])]
        new = current.draws
    else:
        old, new = reference.draws, current.draws
    if len(old) != len(new):
        errors.append(f"DIP count {len(new)} vs reference {len(old)}")
    labels = ("texture", "DIP arguments", "bound IB", "index bytes", "112-byte vertices",
              "viewport", "render state")
    for index, (a,b) in enumerate(zip(old,new)):
        for label, x, y in zip(labels,a,b):
            if x != y:
                detail = ""
                if isinstance(x,bytes) and isinstance(y,bytes):
                    offset = next((j for j,(v,w) in enumerate(zip(x,y)) if v != w), min(len(x),len(y)))
                    detail = f" at byte {offset}"
                errors.append(f"DIP {index}: {label}{detail}")
        if errors:
            break
    if reference.specials != current.specials or (reference.events != current.events and
            name in ("point_list","immediate_sprite","special_sprite")):
        errors.append("special geometry/state or direct draw order differs")
    if reference.lines != current.lines:
        errors.append("DrawPrimitive arguments or 56-byte line vertices differ")
    if name == "immediate_line_discard" and reference.events != current.events:
        errors.append("draw order around immediate line differs")
    return errors


def _suite(image, baseline_traces=None, baseline_stats=None):
    candidate = baseline_traces is not None
    results, traces = {}, {}
    for name in CASES:
        try:
            m = Machine(image)
            obs = case(m, name, candidate)
            stats = measure(m, name, obs)
            issues = checks(m, name, obs, candidate)
            if candidate:
                if name not in baseline_traces:
                    issues.append("no completed reference trace")
                else:
                    issues.extend(compare(name, baseline_traces[name], m.trace))
                    if name == "full_uncommitted_reject":
                        old_obs = baseline_stats[name]["observations"]
                        if old_obs["rejected_quad_sha256"] != obs["rejected_quad_sha256"]:
                            issues.append("rejected native vertices differ")
                    old_count = baseline_stats[name]["vb_locks"]
                    reduction = 1 - stats["vb_locks"]/old_count
                    stats["vb_lock_reduction_pct"] = round(100*reduction, 3)
                    if name == "mixed_100" and reduction < 0.95:
                        issues.append("fewer than 95 percent of VB locks eliminated")
                    if name == "three_same_texture" and (stats["vb_locks"] != 1 or
                                                         stats["queue_vb_locks"] != 0):
                        issues.append("three writes did not coalesce into a single flush lock")
            stats["ok"] = not issues
            stats["errors"] = issues
            results[name] = stats
            traces[name] = m.trace
        except Exception as exc:
            results[name] = {"ok": False, "errors": [f"{type(exc).__name__}: {exc}"]}
    return results, traces


def run(base_path, patched_path):
    """Return JSON-serializable results. Always run the pinned original first."""
    result = {"ok": False, "baseline": {}, "patched": {}, "errors": []}
    try:
        base_file = Path(base_path).resolve(strict=True)
        with base_file.open("rb") as source:
            result["input_sha256"] = hashlib.file_digest(source, "sha256").hexdigest()
        result["drawing_reference"] = base_file.name
        base = Image(base_file)
        result["baseline_sha256"] = base.sha
        ref, traces = _suite(base)
        result["baseline"] = ref
        base.pe.close()
        patched = Image(patched_path)
        result["patched_sha256"] = patched.sha
        result["patched"], _ = _suite(patched, traces, ref)
        patched.pe.close()
        result["ok"] = all(s["ok"] for group in ("baseline","patched") for s in result[group].values())
    except Exception as exc:
        result["errors"].append(f"{type(exc).__name__}: {exc}")
    return result


if __name__ == "__main__":
    if len(sys.argv) != 3:
        sys.exit("usage: python -B verify_sprites.py BASELINE.exe CANDIDATE.exe")
    metrics = run(*sys.argv[1:])
    print(json.dumps(metrics, indent=2))
    sys.exit(0 if metrics["ok"] else 1)
