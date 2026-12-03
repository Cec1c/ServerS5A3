"""Offline differential for the two native x86 name-format calls. Run with python -B."""
import hashlib
import json
import struct
import sys
from collections import Counter
from dataclasses import dataclass
from pathlib import Path

import pefile
from unicorn import Uc, UcError, UC_ARCH_X86, UC_MODE_32, UC_HOOK_CODE, UC_HOOK_MEM_UNMAPPED
from unicorn.x86_const import (
    UC_X86_REG_EAX, UC_X86_REG_EBP, UC_X86_REG_EBX, UC_X86_REG_ECX,
    UC_X86_REG_EDI, UC_X86_REG_EDX, UC_X86_REG_EIP, UC_X86_REG_ESI, UC_X86_REG_ESP,
)

FORMAT, CRT, DECODE, XOR = 0x008EF130, 0x03E741B5, 0x037DE240, 0x037DD990
LITERAL = 0x045D4854
# Start at the real source selection, stop after the actual caller's add esp,10h.
SITES = ((0x026B943E, 0x026B945B, 0x026B946E, 0x90),
         (0x026BA198, 0x026BA1C8, 0x026BA1DB, 0x110))
FRAME, SP = 0x1800C000, 0x18008000
API, PTD, CACHE = 0x19000000, 0x19001000, 0x19002000
DECODED, FMT, OBJECT, EXTRA = 0x19002400, 0x19002500, 0x19003000, 0x19003500
SRC_PAGE = 0x19100000  # Unmapped pages on both sides for exact-end string tests.
NONVOL = (UC_X86_REG_EBX, UC_X86_REG_ESI, UC_X86_REG_EDI, UC_X86_REG_EBP)
OK, TRUNCATED, INVALID = 0, 0x8007007A, 0x80070057
NUL = b"\0\0"


def require(ok, reason):
    if not ok:
        raise ValueError(reason)


def words(*args):
    return struct.pack(f"<{len(args)}I", *args)


def wide(text):
    return text.encode("utf-16-le", errors="surrogatepass")


@dataclass(frozen=True)
class Case:
    name: str
    text: str = "Name"
    fmt: str | None = "%s"
    capacity: int = 128
    layout: str = "external"
    fast: bool = True
    hr: int | None = OK
    # None uses the baseline as the sole output oracle (e.g. overlapping inputs).
    expected: str | None = None


def cases():
    rows = [Case(f"length_{n}", "N"*n, fast=n < 63, hr=OK if n <= 63 else TRUNCATED,
                 expected="N"*min(n,63)) for n in range(65)]
    rows.extend([
        Case("CJK_and_surrogate_pair", "A\u540d\U0001f600Z", expected="A\u540d\U0001f600Z"),
        Case("paired_at_62", "x"*60+"\U0001f642", expected="x"*60+"\U0001f642"),
        Case("pair_split_at_63", "x"*62+"\U0001f642", fast=False, hr=TRUNCATED,
             expected="x"*62+"\ud83d"),
        Case("unpaired_units", "\ud800x\udfff", expected="\ud800x\udfff"),
        Case("embedded_nul", "A\0B", expected="A"),
        Case("short_inline_storage", "Inline", layout="sso", expected="Inline"),
        Case("empty_at_page_end", "", layout="page_end", expected=""),
        Case("format_ends_at_guard", layout="fmt_page_end", expected="Name"),
        Case("unaligned_source", layout="unaligned", expected="Name"),
        Case("short_at_page_end", "G"*62, layout="page_end", expected="G"*62),
        Case("exact_at_page_end", "G"*63, layout="page_end", fast=False, expected="G"*63),
        Case("long_160", "L"*160, fast=False, hr=TRUNCATED, expected="L"*63),
        Case("null_source", layout="null_source", fast=False, expected="(null)"),
        Case("null_format", fmt=None, fast=False, hr=TRUNCATED),
        Case("null_destination", layout="null_dest", fast=False, hr=None),
        Case("zero_capacity", capacity=0, fast=False, hr=INVALID),
        Case("one_byte", capacity=1, fast=False, hr=INVALID),
        Case("one_unit", capacity=2, fast=False, hr=TRUNCATED, expected=""),
        Case("odd_capacity", capacity=9, fast=False, hr=TRUNCATED, expected="Nam"),
        Case("other_capacity", capacity=126, fast=False, expected="Name"),
        Case("same_pointer", layout="identical", fast=False),
        Case("source_inside_destination", layout="src_after", fast=False),
        Case("destination_inside_source", layout="src_before", fast=False),
        Case("source_terminator_overlaps", layout="term_overlap", fast=False),
        Case("adjacent_source_before", layout="adjacent_before", expected="Name"),
        Case("adjacent_source_after", layout="adjacent_after", expected="Name"),
        Case("format_inside_destination", layout="fmt_overlap", fast=False),
        Case("format_terminator_overlaps", layout="fmt_term_overlap", fast=False, hr=TRUNCATED),
        Case("empty_format_page_end", fmt="", layout="fmt_page_end", fast=False, expected=""),
        Case("literal_format_page_end", fmt="X", layout="fmt_page_end", fast=False, expected="X"),
        Case("percent_s_prefix", fmt="%s!", fast=False, expected="Name!"),
        Case("multiple_varargs", fmt="%s:%04X:%d:%s", fast=False, expected="Name:002A:-7:tail"),
        Case("precision_star", fmt="%.*s", layout="precision", fast=False, expected="Nam"),
        Case("integer_first", fmt="%08X", layout="integer", fast=False, expected="DEADBEEF"),
        Case("percent_literal", fmt="100%%", fast=False, expected="100%"),
    ])
    return rows


class Scene:
    def __init__(self, path):
        self.pe = pefile.PE(str(path), fast_load=True)
        require(self.pe.FILE_HEADER.Machine == 0x14c and self.pe.OPTIONAL_HEADER.ImageBase == 0x400000,
                "expected the 32-bit DNF image")
        self.sha = hashlib.sha256(self.pe.__data__).hexdigest()
        self.uc = u = Uc(UC_ARCH_X86, UC_MODE_32)
        self.pages = set()
        self.fault = None
        u.hook_add(UC_HOOK_MEM_UNMAPPED, self._fault)
        for addr,size in ((0x18000000,0x10000), (API,0x4000), (SRC_PAGE,4096)):
            u.mem_map(addr,size)

        # Simulated Win32 imports only. CRT formatting, varargs parsing, TLS access
        # through the CRT, and the caller's string-cache lookup execute PE instructions.
        stubs = {
            0x45881ec: (0x00, b"\x31\xc0\xc3"),                    # GetLastError
            0x45881cc: (0x10, b"\xc2\x04\x00"),                    # SetLastError
            0x45881b8: (0x20, b"\xb8"+words(API+0x30)+b"\xc2\x04\x00"), # TlsGetValue
            0x4588128: (0x40, b"\x8b\x44\x24\x04\xc2\x04\x00"),   # DecodePointer (fixture identity)
            0x4588378: (0x60, bytes.fromhex("8b4c2404 8b542408 8b44240c f00fb111 c20c00")),
        }
        for slot,(offset,code) in stubs.items():
            self.put(slot, API+offset)
            u.mem_write(API+offset,code)
        u.mem_write(API+0x30,b"\xb8"+words(PTD)+b"\xc2\x04\0")  # FlsGetValue
        u.mem_write(API+0x50,b"\xc3")  # Returning CRT invalid-parameter handler.
        self.put(0x67501f8,API+0x50)
        self.put(PTD+0x6c,self.read32(0x55b4828))
        self.put(PTD+0x68,self.read32(0x55b44e8))
        # Single-bucket warmed string table, populated by the actual XOR routine.
        self.put(0x57f8a00,CACHE)
        self.put(0x57f89f8,0)
        self.put(CACHE+8,1)
        self.put(CACHE,CACHE+0x100)
        self.put(CACHE+4,1)
        self.put(CACHE+0x100,CACHE+0x150)
        self.put(CACHE+0x150,CACHE+0x208)
        self.put(CACHE+0x200,LITERAL)
        self.put(CACHE+0x204,DECODED)
        self.put(CACHE+0x20c,LITERAL)
        header = self.read32(LITERAL)
        mask = (header >> 8) & 0xfe
        length = ((header >> 16) ^ (mask | mask << 7)) * 2
        key = 0x9a714ca0 | mask
        require((length,key) == (6,0x9a714cf4), "encoded format header mismatch")
        u.mem_write(DECODED,b"\xa5"*8)
        u.mem_write(SP,words(API+0x100,LITERAL+4,length,DECODED,key))
        u.reg_write(UC_X86_REG_ESP,SP)
        u.emu_start(XOR,API+0x100,count=500)
        require(u.reg_read(UC_X86_REG_EIP) == API+0x100 and
                bytes(u.mem_read(DECODED,6)) == wide("%s")+NUL, "native decode mismatch")

        # The second caller loads a canvas vtable before releasing its four arguments.
        self.put(0x581a298,OBJECT+0x100)
        self.put(OBJECT+0x100,OBJECT+0x200)
        self.count = Counter()
        call_boundaries = [pc for _, call, _, _ in SITES for pc in (call, call+5)]
        for pc in (FORMAT, CRT, DECODE, API+0x50, *call_boundaries):
            u.hook_add(UC_HOOK_CODE,self.observe,begin=pc,end=pc)

    def map_pe(self, addr):
        page = addr & ~4095
        if page in self.pages:
            return True
        rva = page - 0x400000
        section = self.pe.get_section_by_rva(rva) if rva >= 0 else None
        if section is None:
            return False
        self.uc.mem_map(page,4096)
        self.pages.add(page)
        self.uc.mem_write(page,self.pe.get_data(rva,4096))
        return True

    def _fault(self, uc, access, addr, size, value, _):
        if self.map_pe(addr):
            return True
        self.fault = (uc.reg_read(UC_X86_REG_EIP),access,addr,size,value)
        return False

    def put(self, addr, value):
        if addr < 0x10000000:
            require(self.map_pe(addr),f"bad image VA {addr:#x}")
        self.uc.mem_write(addr,words(value))

    def read32(self, addr):
        if addr < 0x10000000:
            require(self.map_pe(addr),f"bad image VA {addr:#x}")
        return int.from_bytes(self.uc.mem_read(addr,4),"little")

    def observe(self,u,pc,size,_):
        self.count[pc] += 1
        sp = u.reg_read(UC_X86_REG_ESP)
        if pc == self.site[1]:
            require(sp == SP-16 and self.read32(sp) == self.real_dest
                    and self.read32(sp+4) == 128 and self.read32(sp+8) == DECODED
                    and self.read32(sp+12) == self.native_source, "incorrect native caller ABI")
            # Alternate argument cases substitute only the values at the real CALL.
            # Additional varargs have distinct nonzero values and are compared at
            # original formatter entry, including the return address and original ESP.
            if self.alias_fixture:
                u.mem_write(*self.alias_fixture)
            if bytes(u.mem_read(sp,len(self.arguments))) != self.arguments:
                u.mem_write(sp,self.arguments)
            self.before = bytes(u.mem_read(self.real_dest-16,160))
        elif pc == FORMAT:
            self.forwarded = (sp,bytes(u.mem_read(sp,4+len(self.arguments))))
        elif pc == self.site[1]+5:
            self.hr = u.reg_read(UC_X86_REG_EAX)
            require(sp == SP-16 and tuple(u.reg_read(r) for r in NONVOL) == self.registers,
                    "formatter changed the cdecl frame or callee-saved registers")

    def execute(self, site, case):
        self.site = site
        start,call,stop,offset = site
        u = self.uc
        u.mem_write(FRAME-0x300,b"\xa7"*0x600)
        u.mem_write(SP-0x1000,b"\xa9"*0x1100)
        self.fault = self.hr = self.forwarded = None
        self.count.clear()
        self.real_dest = dst = FRAME-offset
        src = SRC_PAGE+0x800
        raw = wide(case.text)+NUL
        fmt = DECODED
        layout = case.layout
        if layout == "unaligned":
            src += 1
        elif layout == "page_end":
            src = SRC_PAGE+4096-len(raw)
        elif layout == "identical":
            src = dst
        elif layout == "src_after":
            src = dst+2
        elif layout == "src_before":
            src = dst-2
        elif layout == "term_overlap":
            src = dst-len(raw)+2
        elif layout == "adjacent_before":
            src = dst-len(raw)
        elif layout == "adjacent_after":
            src = dst+128
        elif layout == "null_dest":
            dst = 0
        if layout == "sso" and site == SITES[1]:
            src = FRAME-0x12c
        if layout == "null_source":
            src = 0
        if src:
            u.mem_write(src,raw)
        if case.fmt is None:
            fmt = 0
        elif case.fmt != "%s" or layout.startswith("fmt_"):
            content = wide(case.fmt)+NUL
            fmt = {"fmt_page_end":SRC_PAGE+4096-len(content), "fmt_overlap":dst+64,
                   "fmt_term_overlap":dst-4}.get(layout,FMT)
            u.mem_write(fmt,content)
        u.mem_write(EXTRA,wide("tail")+NUL)
        self.put(OBJECT,src)
        if site == SITES[1]:
            is_inline = layout == "sso"
            if not is_inline:
                self.put(FRAME-0x12c,src)
            self.put(FRAME-0x118,7 if is_inline else 32)
        self.native_source = src
        # When the artificial adjacency case aliases the caller's small-string
        # capacity member, stage the source after the native caller has read it.
        capacity_member = FRAME-0x118
        aliases_capacity = src < capacity_member+4 and capacity_member < src+len(raw)
        self.alias_fixture = (src, raw) if site == SITES[1] and aliases_capacity else None
        varargs = (src,42,0xfffffff9,EXTRA,0xbec0ffee)
        if layout == "precision":
            varargs = (3,src,0x2a,EXTRA,0xaa401234)
        elif layout == "integer":
            varargs = (0xdeadbeef,42,0xfffffff9,EXTRA,0xbec0ffee)
        self.arguments = words(dst,case.capacity,fmt,*varargs)
        self.registers = (0x3bc18912,OBJECT,0x73ac41e6,FRAME)
        for r,v in zip(NONVOL,self.registers):
            u.reg_write(r,v)
        u.reg_write(UC_X86_REG_ESP,SP)
        self.put(PTD+8,71)
        try:
            u.emu_start(start,stop,count=1_000_000)
        except UcError:
            if self.fault is None or case.hr is not None:
                raise
        if self.fault is None:
            require(u.reg_read(UC_X86_REG_EIP) == stop and u.reg_read(UC_X86_REG_ESP) == SP,
                    f"caller did not finish cleanup at {stop:#x}")
        require(self.count[call] == self.count[DECODE] == 1,"caller or decoder was skipped")
        if self.count[FORMAT]:
            require(self.forwarded == (SP-20,words(call+5)+self.arguments),
                    "fallback changed return address, stack pointer, or variadic arguments")
        after = bytes(u.mem_read(self.real_dest-16,160))
        require(after[:16] == self.before[:16] and after[-16:] == self.before[-16:],
                "formatter overwrote the destination guards")
        return (self.hr,after,self.fault,self.read32(PTD+8),self.count[API+0x50]), (
            self.count[FORMAT],self.count[CRT])



def call_target(scene, pc):
    instruction = scene.pe.get_data(pc - 0x400000, 5)
    require(len(instruction) == 5 and instruction[0] == 0xe8, f"expected rel32 call at {pc:#x}")
    return pc + 5 + struct.unpack_from("<i", instruction, 1)[0]


def validate(case, record, counts, fast):
    hr, snapshot, fault, errno, handler_calls = record
    require(hr == case.hr, f"HRESULT {hr!r}, expected {case.hr!r}")
    if case.hr is None:
        # With a returning invalid-parameter handler, the native wrapper stores
        # its final WCHAR at dest+126 even when dest was null. This is an observed
        # native fault, not a successful return.
        require(fault is not None and (fault[0], fault[2], fault[3], fault[4]) ==
                (0x8ef186, 126, 2, 0) and handler_calls == 1,
                f"unexpected null-destination behavior {fault!r}")
    else:
        require(fault is None, f"unexpected guest fault {fault!r}")
    if case.expected is not None:
        require(snapshot[16:144].startswith(wide(case.expected)+NUL), "incorrect text or truncation")
    expected_counts = (0, 0) if fast else (1, int(case.capacity >= 2))
    require(counts == expected_counts,
            f"formatter/CRT calls {counts}, expected {expected_counts}")


def run(base_path, patched_path):
    """Run original first, then the two patched call sites. All fixtures stay in RAM."""
    result = {"ok": False, "sites": {}, "errors": []}
    scenes = []
    try:
        with Path(base_path).open("rb") as source:
            result["input_sha256"] = hashlib.file_digest(source, "sha256").hexdigest()
        base = Scene(base_path)
        scenes.append(base)
        result["baseline_sha256"] = base.sha
        rows = cases()
        require(len(set(c.name for c in rows)) == len(rows), "duplicate fixture name")
        golden = {}
        for site in SITES:
            key = f"0x{site[1]:08X}"
            require(call_target(base, site[1]) == FORMAT, f"{key}: wrong original target")
            stats = result["sites"][key] = {
                "tested": 0, "matched": 0, "fast_calls": 0, "fallback_calls": 0,
                "baseline_formatter_calls": 0, "patched_formatter_calls": 0,
                "baseline_crt_calls": 0, "patched_crt_calls": 0, "native_faults_matched": 0,
            }
            for c in rows:
                try:
                    record, counts = base.execute(site, c)
                    validate(c, record, counts, fast=False)
                    stats["baseline_formatter_calls"] += counts[0]
                    stats["baseline_crt_calls"] += counts[1]
                    golden[site[1], c.name] = record
                except Exception as exc:
                    result["errors"].append(f"{key} baseline {c.name}: {exc}")
        require(len(golden) == len(SITES)*len(rows), "incomplete baseline")

        patched = Scene(patched_path)
        scenes.append(patched)
        result["patched_sha256"] = patched.sha
        targets = [call_target(patched, site[1]) for site in SITES]
        require(targets[0] == targets[1] and targets[0] != FORMAT,
                "both calls must target the same installed FormatName")
        result["format_name_va"] = f"0x{targets[0]:08X}"
        for site in SITES:
            key = f"0x{site[1]:08X}"
            stats = result["sites"][key]
            for c in rows:
                stats["tested"] += 1
                try:
                    record, counts = patched.execute(site, c)
                    stats["patched_formatter_calls"] += counts[0]
                    stats["patched_crt_calls"] += counts[1]
                    validate(c, record, counts, fast=c.fast)
                    old = golden[site[1], c.name]
                    if record[1] != old[1]:
                        offset = next(i for i,(a,b) in enumerate(zip(record[1],old[1])) if a != b)
                        raise ValueError(f"destination or guard difference at byte {offset-16}")
                    require(record == old, "HRESULT, fault, errno or invalid-parameter behavior differed")
                    stats["matched"] += 1
                    stats["fast_calls" if c.fast else "fallback_calls"] += 1
                    stats["native_faults_matched"] += int(record[2] is not None)
                except Exception as exc:
                    result["errors"].append(f"{key} candidate {c.name}: {exc}")
        result["matched"] = sum(v["matched"] for v in result["sites"].values())
        result["total"] = len(rows)*len(SITES)
        result["ok"] = result["matched"] == result["total"] and not result["errors"]
    except Exception as exc:
        result["errors"].append(str(exc))
    finally:
        for scene in scenes:
            scene.pe.close()
    return result


if __name__ == "__main__":
    if len(sys.argv) != 3:
        sys.exit("usage: python -B verify_format.py INPUT.exe CANDIDATE.exe")
    report = run(*sys.argv[1:])
    print(json.dumps(report, indent=2))
    sys.exit(0 if report["ok"] else 1)

