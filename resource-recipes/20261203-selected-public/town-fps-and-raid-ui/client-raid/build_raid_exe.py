"""Build the static Raid overlay for the fixed-base imefix client or its P0/P1 layers."""
import argparse
import ctypes as ct
import hashlib
import json
import os
from pathlib import Path
import shutil
import struct
import subprocess
import tempfile

import pefile
from capstone import Cs, CS_ARCH_X86, CS_MODE_32

ROOT = Path(__file__).resolve().parent
IB, RX, RW = 0x400000, 0x072F0000, 0x072FCFC0
TABLES = (0x49EF8A4, 0x4D1AEAC, 0x4D1B03C)
TABLE_BYTES = 0xE4
DEC = Cs(CS_ARCH_X86, CS_MODE_32)


def require(value, why):
    if not value:
        raise ValueError(why)


def sha(data):
    return hashlib.sha256(data).hexdigest()


def branch(opcode, origin, target):
    return bytes([opcode]) + struct.pack("<i", target - origin - 5)


def resolve_ml(explicit=None):
    if explicit is not None:
        p = Path(explicit).resolve(strict=True)
        return str(p)
    found = shutil.which("ml.exe")
    if found:
        return found
    vc_dir = os.environ.get("VCToolsInstallDir")
    if vc_dir:
        for sub in ("bin/Hostx64/x86/ml.exe", "bin/Hostx86/x86/ml.exe"):
            cand = Path(vc_dir) / sub
            if cand.is_file():
                return str(cand)
    raise FileNotFoundError(
        "Cannot locate x86 MASM ml.exe. Run from an x86 MSVC Developer Command Prompt or pass --ml."
    )


# ORGs are offsets within the 4 KiB reservation. Direct external transfers use
# fixed-image rel32; internal branches and calls are assembled normally.
ASM = """
.686
.model flat
.code
start LABEL BYTE
native_call MACRO address
 db 0e8h
 dd address - (072f0000h + ($ - start) + 4)
ENDM
native_jump MACRO address
 db 0e9h
 dd address - (072f0000h + ($ - start) + 4)
ENDM
; Route 2. The external pointer stays null on failure. The second word owns
; one strong reference to a permanently rooted empty control block. Install
; it before calling out so a reentrant refresh also sees 'already attempted'.
 cmp dword ptr [esi+240h],0
 jne replay
 cmp dword ptr [esi+244h],0
 jne fallback
 pushad
 lock inc dword ptr ds:[072fcfc4h]
 mov dword ptr [esi+244h],072fcfc0h
 push 0
 push 0
 mov edi,esp
 cmp dword ptr ds:[0581a3e4h],0
 je cleanup
 push 048e8928h
 native_call 037de240h
 add esp,4
 test eax,eax
 jz cleanup
 mov ecx,dword ptr ds:[0581a3e4h]
 test ecx,ecx
 jz cleanup
 mov edx,[ecx]
 test edx,edx
 jz cleanup
 mov edx,[edx+8]
 test edx,edx
 jz cleanup
 push eax
 push edi
 call edx
 test eax,eax
 jz cleanup
 cmp dword ptr [eax],0
 je cleanup
 push eax
 lea ecx,[esi+240h]
 native_call 00c3b0a0h
cleanup:
 mov ecx,edi
 native_call 00f11f90h
 add esp,8
 popad
 cmp dword ptr [esi+240h],0
 je fallback
replay:
 sub esp,8
 mov eax,esp
 native_jump 01df4f65h
fallback:
 mov ecx,[ebp-20h]
 native_jump 01df4f9bh

; Bind the original observer with the original argument. Specialize only this
; window's own MemberList instance. All other objects keep their source vptr.
org 200h
register_list:
 mov eax,[ecx]
TABLE_SELECT
register_original:
 native_jump 035f5d30h

; The native frame does not visit retained tail controls after a shrink.
; Preserve the old synchronization exactly once at a shrinking layout change.
org 280h
 mov edx,[esp+4]
 mov eax,[edx+30h]
 cmp eax,[ecx+420h]
 jge layout_original
 mov edx,[ecx+430h]
 test edx,edx
 jz layout_original
 push ecx
 mov ecx,[edx+8]
 sub ecx,[edx+4]
 sar ecx,3
 cmp ecx,eax
 pop ecx
 jle layout_original
 push ecx
 native_call 035f61d0h
 pop ecx
layout_original:
 native_jump 035f7580h

; Dispatch the original frame for ordinary updates. A dirty frame coincident
; with mouse-release needs HasData before the native selection reads it.
org 300h
 cmp byte ptr [ecx+44ch],0
 jne ordinary
 cmp byte ptr [ecx+61h],0
 je ordinary
 mov edx,[ecx+430h]
 test edx,edx
 jz ordinary
 cmp byte ptr [edx+38h],0
 je ordinary
 mov eax,dword ptr ds:[055adad4h]
 cmp eax,[ecx+10ch]
 jne ordinary
 call skip_early_input
after_special_frame:
 ret
ordinary:
 native_jump 035f8100h

org 400h
skip_early_input:
NATIVE_PROLOGUE
 native_jump 035f8186h

; Each thunk calls this gate, then tail-jumps to the original +24 method.
; Only the special frame's final draw call has both native return addresses.
org 500h
draw_gate:
 cmp dword ptr [esp+4],035f8683h
 jne draw_original
 cmp dword ptr [ebp+4],072f0000h + (after_special_frame-start)
 jne draw_original
 push ecx
 native_call 038269d0h
 test al,al
 jz released
 push 0
 mov ecx,[esp+4]
 native_call 035f5e50h
 mov ecx,[esp]
 mov [ecx+448h],eax
released:
 mov ecx,[esp]
 native_call 03826970h
 test al,al
 jz done_hit
 mov edx,[esp]
 mov eax,[edx+448h]
 cmp eax,[edx+420h]
 jae done_hit
 mov ecx,[edx+430h]
 test ecx,ecx
 jz done_hit
 mov edx,[ecx+8]
 sub edx,[ecx+4]
 sar edx,3
 cmp eax,edx
 jae done_hit
 mov edx,[esp]
 mov ecx,[edx+3e0h]
 test ecx,ecx
 jz select_row
 native_call 03826ca0h
 test al,al
 jnz done_hit
select_row:
 mov ecx,[esp]
 mov eax,[ecx+448h]
 mov [ecx+3c0h],eax
 push 0
 push eax
 native_call 035f6fe0h
done_hit:
 pop ecx
draw_original:
 ret

THUNKS
END
"""


def code(pe, tmp, ml_path=None):
    def at(va, n):
        return pe.get_data(va - IB, n)

    tables, selects, thunks = [], [], []
    for i, va in enumerate(TABLES):
        table = bytearray(at(va - 4, TABLE_BYTES + 4))
        orig_frame, draw = struct.unpack_from("<II", table, 4 + 0x20)
        require(orig_frame == 0x35F8100, "unexpected list frame override")
        for j in range(4, len(table), 4):
            (target,) = struct.unpack_from("<I", table, j)
            sec = pe.get_section_by_rva(target - IB)
            require(sec and sec.Characteristics & 0x20000000, "unexpected vtable boundary")
        (limit,) = struct.unpack("<I", at(va + TABLE_BYTES, 4))
        sec = pe.get_section_by_rva(limit - IB) if limit >= IB else None
        require(not sec or not sec.Characteristics & 0x20000000, "truncated virtual table")
        copy = RX + 0x800 + i * 0x100
        thunk = 0x600 + i * 0x20
        struct.pack_into("<II", table, 4 + 0x20, RX + 0x300, RX + thunk)
        tables.append((copy, table))
        selects.append(
            f"cmp eax,0{va:x}h\n jne next{i}\n mov dword ptr [ecx],0{copy+4:x}h\n jmp register_original\nnext{i}:"
        )
        thunks.append(f"org 0{thunk:x}h\n call draw_gate\n native_jump 0{draw:x}h")
    prologue = at(0x35F8100, 0x2A)
    ins = list(DEC.disasm(prologue, 0x35F8100))
    require(
        ins[-1].address == 0x35F8128
        and ins[-1].op_str == "edi, ecx"
        and all(i.mnemonic not in ("call", "jmp") for i in ins),
        "native frame prologue",
    )
    assembly = ASM.replace("TABLE_SELECT", "\n".join(selects)).replace("THUNKS", "\n".join(thunks))
    assembly = assembly.replace("NATIVE_PROLOGUE", "db " + ",".join(f"0{x:02x}h" for x in prologue))
    (tmp / "raid.asm").write_text(assembly, encoding="ascii")
    ml = resolve_ml(ml_path)
    env = dict(os.environ, TMP=str(tmp), TEMP=str(tmp))
    env.pop("ML", None)
    subprocess.run([ml, "/nologo", "/c", "/coff", "/Foraid.obj", "raid.asm"], cwd=tmp, env=env, check=True, stdout=subprocess.PIPE)
    obj = (tmp / "raid.obj").read_bytes()
    machine, count = struct.unpack_from("<HH", obj)
    require(machine == 0x14C, "assembler machine type")
    for i in range(count):
        h = 20 + i * 40
        if obj[h : h + 8].rstrip(b"\0") in (b".text", b".text$mn"):
            size, off = struct.unpack_from("<II", obj, h + 16)
            require(struct.unpack_from("<H", obj, h + 32)[0] == 0 and 0 < size < 0x800, "unexpected COFF relocations/size")
            result = bytearray(obj[off : off + size])
            break
    else:
        raise ValueError("assembler did not emit code")
    for addr, table in tables:
        result.extend(bytes(addr - RX - len(result)))
        result.extend(table)
    return bytes(result)


def checksum(data):
    if os.name == "nt":
        u = ct.c_uint32
        fn = ct.WinDLL("imagehlp").CheckSumMappedFile
        fn.argtypes = [ct.c_void_p, u, ct.POINTER(u), ct.POINTER(u)]
        fn.restype = ct.c_void_p
        previous, calculated = u(), u()
        require(
            fn((ct.c_char * len(data)).from_buffer(data), len(data), ct.byref(previous), ct.byref(calculated)),
            "ImageHlp checksum failed",
        )
        return calculated.value
    return pefile.PE(data=bytes(data), fast_load=True).generate_checksum()


def build(source, output, receipt, reference=None, ml_path=None, expected_ref_sha=""):
    source = Path(source).resolve(strict=True)
    output = Path(output).resolve()
    receipt = Path(receipt).resolve()
    ref_path = Path(reference).resolve(strict=True) if reference is not None else source

    require(
        output.suffix.lower() == ".exe"
        and output not in (source, ref_path, receipt)
        and receipt not in (source, ref_path),
        "output and receipt must be distinct from each other and from inputs",
    )
    output.parent.mkdir(parents=True, exist_ok=True)
    receipt.parent.mkdir(parents=True, exist_ok=True)

    ref_bytes = ref_path.read_bytes()
    ref_sha = sha(ref_bytes)
    if expected_ref_sha:
        require(ref_sha.lower() == expected_ref_sha.lower(), "baseline SHA-256 mismatch")

    original = ref_bytes if source == ref_path else source.read_bytes()
    require(len(original) == len(ref_bytes), "unexpected file length")
    data = bytearray(original)
    edits = []
    with (
        pefile.PE(data=original, fast_load=True) as pe,
        pefile.PE(data=ref_bytes, fast_load=True) as base,
        tempfile.TemporaryDirectory(prefix=".raid-build-") as folder,
    ):
        tmp = Path(folder)
        require(
            pe.OPTIONAL_HEADER.ImageBase == IB
            and pe.FILE_HEADER.Machine == 0x14C
            and pe.FILE_HEADER.Characteristics & 1
            and pe.OPTIONAL_HEADER.Magic == 0x10B,
            "fixed x86 PE expected",
        )

        def layout(p):
            return [
                (s.Name, s.VirtualAddress, s.PointerToRawData, s.SizeOfRawData, s.Characteristics)
                for s in p.sections
            ]

        require(layout(pe) == layout(base), "section layout differs")

        def off(va):
            return pe.get_offset_from_rva(va - IB)

        def pinned(va, n):
            require(pe.get_data(va - IB, n) == base.get_data(va - IB, n), f"input preimage at {va:#x}")

        for va, n in [
            (0x1DF4D80, 0x380),
            (0x1DF8BC0, 0x5A0),
            (0x1DF7040, 0x110),
            (0x35F5D30, 0x30),
            (0x35F61D0, 0x190),
            (0x35F8100, 0x595),
            (0x35F6FE0, 0x1B0),
            (0x35F7580, 0x1B3),
            (0xC3B0A0, 0xB1),
            (0xF11F90, 0x34),
            (0x3826970, 0x20),
            (0x38269D0, 0x20),
            (0x48E8928, 124),
            (0x48E8650, 8),
            (0x1A65320, 92),
        ]:
            pinned(va, n)

        def edit(label, pos, blob, va=None):
            require(
                all(pos + len(blob) <= e["offset"] or e["offset"] + e["size"] <= pos for e in edits),
                "overlapping edits",
            )
            edits.append(
                dict(
                    name=label,
                    offset=pos,
                    va=hex(va) if va else None,
                    size=len(blob),
                    before=sha(original[pos : pos + len(blob)]),
                    after=sha(blob),
                )
            )
            data[pos : pos + len(blob)] = blob

        fx = pe.get_section_by_rva(RW - IB)
        rx = pe.get_section_by_rva(RX - IB)
        require(
            rx.Name.rstrip(b"\0") == b".fix101"
            and rx.Characteristics == 0x60000020
            and RX + 4096 <= IB + rx.VirtualAddress + min(rx.Misc_VirtualSize, rx.SizeOfRawData),
            "RX contract",
        )
        require(
            fx.Name == b".fxstate"
            and fx.VirtualAddress + IB == 0x72FC000
            and fx.Characteristics == 0xC0000040
            and fx.SizeOfRawData == 4096
            and fx.Misc_VirtualSize in (0xF00, 4096),
            "RW contract",
        )
        require(
            not any(original[off(RX) : off(RX) + 4096]) and not any(original[off(RW) : off(RW) + 64]),
            "Raid reservation is occupied",
        )
        sites = [
            (0x1DF4DB8, "e813148001", 0xE8, 0x35F5D50, "C1 dirty"),
            (0x1DF8FE6, "8b0de4a38105", 0xE9, 0x1DF9051, "C2 constructor"),
            (0x1DF4F60, "83ec088bc4", 0xE9, RX, "C2 route 2"),
            (0x1DF8FE1, "e84acd7f01", 0xE8, RX + 0x200, "C1 instance frame guard"),
            (0x1DF4E3F, "e83c278001", 0xE8, RX + 0x280, "C1 shrinking layout guard"),
        ]
        for va, pre, op, target, label in sites:
            old = bytes.fromhex(pre)
            require(
                pe.get_data(va - IB, len(old)) == old and sum(i.size for i in DEC.disasm(old, va)) == len(old),
                f"bad instructions at {va:#x}",
            )
            edit(label, off(va), branch(op, va, target).ljust(len(old), b"\x90"), va)
        payload = code(pe, tmp, ml_path=ml_path)
        require(len(payload) <= 4096, "RX overflow")
        edit("private code and RTTI-preserving vtables", off(RX), payload, RX)
        edit("permanent strong and weak base references", off(RW + 4), struct.pack("<II", 1, 1), RW + 4)
        if fx.Misc_VirtualSize < 4096:
            edit("RW VirtualSize", fx.get_file_offset() + 8, struct.pack("<I", 4096))
        value = checksum(data)
        edit("PE checksum", pe.OPTIONAL_HEADER.get_field_absolute_offset("CheckSum"), struct.pack("<I", value))
        result = dict(
            input=source.name,
            input_sha256=sha(original),
            reference_sha256=ref_sha,
            output=output.name,
            output_sha256=sha(data),
            size=len(data),
            sections=len(pe.sections),
            checksum=hex(value),
            rx_used=len(payload),
            rw_control_block=[hex(RW), hex(RW + 12)],
            stable_sha256=sha(pe.get_data(0x1A65320 - IB, 92)),
            edits=edits,
            builder_sha256=sha(Path(__file__).read_bytes()),
        )
        (tmp / "out.exe").write_bytes(data)
        (tmp / "out.json").write_text(json.dumps(result, indent=2) + "\n", encoding="utf-8")
        shutil.move(str(tmp / "out.exe"), str(output))
        shutil.move(str(tmp / "out.json"), str(receipt))
    return result


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--input", required=True, type=Path, help="Input EXE (imefix, P0, or P0+P1 layered)")
    parser.add_argument("--output", required=True, type=Path, help="Output Raid-patched EXE")
    parser.add_argument("--receipt", required=True, type=Path, help="Output build receipt JSON")
    parser.add_argument("--reference", type=Path, default=None, help="Optional reference baseline EXE")
    parser.add_argument("--ml", type=Path, default=None, help="Optional explicit path to x86 ml.exe")
    parser.add_argument("--expected-reference-sha256", default="", help="Optional strict SHA-256 check on reference EXE")
    args = parser.parse_args()
    print(
        build(
            args.input,
            args.output,
            args.receipt,
            reference=args.reference,
            ml_path=args.ml,
            expected_ref_sha=args.expected_reference_sha256,
        )["output_sha256"]
    )
