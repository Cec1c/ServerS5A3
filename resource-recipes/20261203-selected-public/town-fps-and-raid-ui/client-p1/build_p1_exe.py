"""Build the offline DNF P1 image."""
import argparse
import ctypes as ct
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import struct
import subprocess
import sys
import tempfile

sys.dont_write_bytecode = True
import pefile

ROOT = Path(__file__).resolve().parent
CAVE, CAPACITY, STATE = 0x072EC000, 0x4000, 0x072FCF60
STABLE_RVA, STABLE_LEN = 0x1665320, 92
STABLE_HASH = "c69fe62c6a9866b38d4dcb728403a89a13dcce75a52b255a1d287522f39273b2"
CALL, JMP = 0xE8, 0xE9

# VA, pinned whole instructions, linked symbol, transfer, replayed prefix.
SPRITE_HOOKS = [
    (0x0387EAFD, "8b422c51ffd0", "_ShadowLock@20", CALL, "51"),
    (0x0387EB29, "8b422c890db40b5906890db80b5906ffd0", "_ShadowLock@20", CALL, "890db40b5906890db80b5906"),
    (0x0387EDE1, "8b422cffd0", "_ShadowLock@20", CALL, ""),
    (0x0387ECEF, "a1ac0b59068b10508b4230ffd0", "_EndBucket", CALL, ""),
    (0x0387EF9B, "a1ac0b59068b10508b4230ffd0", "_EndOrdinary", CALL, ""),
    (0x0387D064, "8bf885ff0f8485080000", "_FlushGate", JMP, ""),
    (0x0387D03C, "e85f8ef9ff", "_LostFlush", CALL, ""),
    (0x0387D940, "558bec83ec34", "_DiscardQueues", JMP, ""),
    (0x0387CEB0, "558bec83ec08", "_RecreateVB", JMP, ""),
    (0x0387E450, "558bec83ec08", "_CreateVB", JMP, ""),
    (0x0387E700, "5333db568bf1", "_ReleaseVB", JMP, ""),
    (0x0387DAB2, "6800100000", "_ImmediateAppend", JMP, ""),
    (0x0387DAD1, "6800200000", "_ImmediateDiscard", JMP, ""),
    (0x0387DF50, "6800200000", "_LineDiscard", JMP, ""),
    (0x0387E209, "6800200000", "_PointsDiscard", JMP, ""),
    (0x0387F280, "6800200000", "_SpecialDiscard", JMP, ""),
]

FORMAT_HOOKS = [
    (0x026B945B, "e8d05c23fe", "_FormatName", CALL, ""),
    (0x026BA1C8, "e8634f23fe", "_FormatName", CALL, ""),
]


def digest(data):
    return hashlib.sha256(data).hexdigest()


def require(condition, message):
    if not condition:
        raise ValueError(message)


def resolve_toolchain(msvc_dir=None, ucrt_inc=None):
    if msvc_dir is not None:
        vc = Path(msvc_dir).resolve(strict=True)
    elif os.environ.get("VCToolsInstallDir"):
        vc = Path(os.environ["VCToolsInstallDir"]).resolve(strict=True)
    else:
        cl_found = shutil.which("cl.exe")
        if cl_found:
            cl_p = Path(cl_found).resolve()
            incs = [p for p in os.environ.get("INCLUDE", "").split(os.pathsep) if p]
            if ucrt_inc is not None:
                incs.append(str(Path(ucrt_inc).resolve(strict=True)))
            return cl_p.parent, incs, cl_p.parent.name
        raise FileNotFoundError(
            "Cannot locate MSVC x86 toolchain. Run from an x86 MSVC Developer Command Prompt "
            "or pass --msvc-dir and --ucrt-include."
        )

    tools = vc / "bin" / "Hostx64" / "x86"
    if not (tools / "cl.exe").is_file():
        tools = vc / "bin" / "Hostx86" / "x86"
    require((tools / "cl.exe").is_file() and (tools / "link.exe").is_file(), f"x86 cl.exe/link.exe not found under {vc}")

    incs = [str(vc / "include")]
    if ucrt_inc is not None:
        incs.append(str(Path(ucrt_inc).resolve(strict=True)))
    else:
        win_sdk = os.environ.get("WindowsSdkDir")
        win_ver = os.environ.get("WindowsSDKVersion", "").strip("\\/")
        if win_sdk and win_ver:
            candidate = Path(win_sdk) / "Include" / win_ver / "ucrt"
            if candidate.is_dir():
                incs.append(str(candidate))
        elif os.environ.get("INCLUDE"):
            incs.extend(p for p in os.environ["INCLUDE"].split(os.pathsep) if p)
    return tools, incs, vc.name


def image_checksum(data):
    if os.name == "nt":
        fn = ct.WinDLL("imagehlp").CheckSumMappedFile
        fn.argtypes = [ct.c_void_p, ct.c_uint32, ct.POINTER(ct.c_uint32), ct.POINTER(ct.c_uint32)]
        fn.restype = ct.c_void_p
        before, after = ct.c_uint32(), ct.c_uint32()
        address = ct.addressof((ct.c_char * len(data)).from_buffer(data))
        require(fn(address, len(data), ct.byref(before), ct.byref(after)), "CheckSumMappedFile failed")
        return after.value
    return pefile.PE(data=bytes(data), fast_load=True).generate_checksum()


def compile_carrier(work, symbols, tools_dir, includes):
    env = dict(os.environ, TEMP=str(work), TMP=str(work))
    if includes:
        env["INCLUDE"] = os.pathsep.join(includes)
    for key in ("CL", "_CL_", "LINK", "_LINK_"):
        env.pop(key, None)
    subprocess.run(
        [
            str(tools_dir / "cl.exe"),
            "/nologo",
            "/W4",
            "/WX",
            "/O2",
            "/Gy",
            "/Oi-",
            "/GS-",
            "/GR-",
            "/Zl",
            "/EHs-c-",
            "/utf-8",
            "/c",
            str(ROOT / "p1_carrier.cpp"),
            "/Focarrier.obj",
        ],
        cwd=work,
        env=env,
        check=True,
    )
    subprocess.run(
        [
            str(tools_dir / "link.exe"),
            "/nologo",
            "/WX",
            "/nodefaultlib",
            "/machine:x86",
            "/subsystem:windows",
            "/fixed:no",
            "/safeseh:no",
            "/incremental:no",
            "/base:0x07300000",
            "/opt:ref,noicf",
            "/merge:.rdata=.text",
            "/Brepro",
            "/out:carrier.exe",
            "/map:carrier.map",
            "/entry:FlushGate",
            *["/include:" + s for s in sorted(symbols)],
            "carrier.obj",
        ],
        cwd=work,
        env=env,
        check=True,
    )
    image = pefile.PE(data=(work / "carrier.exe").read_bytes())
    require(not getattr(image, "DIRECTORY_ENTRY_IMPORT", None), "carrier has imports")
    sections = {s.Name.rstrip(b"\0"): s for s in image.sections}
    require(set(sections) <= {b".text", b".reloc"}, "unexpected carrier sections")
    code = sections[b".text"]
    payload = bytearray(code.get_data()[: code.Misc_VirtualSize])
    require(0 < len(payload) <= CAPACITY, "carrier size exceeds code reservation")
    start = image.OPTIONAL_HEADER.ImageBase + code.VirtualAddress
    delta = CAVE - start
    for block in getattr(image, "DIRECTORY_ENTRY_BASERELOC", []):
        for reloc in block.entries:
            if reloc.type == 0:
                continue
            off = reloc.rva - code.VirtualAddress
            require(reloc.type == 3 and 0 <= off <= len(payload) - 4, "unexpected relocation")
            (value,) = struct.unpack_from("<I", payload, off)
            require(start <= value < start + len(payload), "external relocation")
            struct.pack_into("<I", payload, off, value + delta)
    table = {}
    for name, va in re.findall(
        r"^\s+0001:\w+\s+([@_A-Za-z0-9]+)\s+([\da-fA-F]{8})\s",
        (work / "carrier.map").read_text(encoding="utf-8", errors="replace"),
        re.M,
    ):
        if name in symbols:
            table[name] = int(va, 16) + delta
    require(set(table) == symbols, f"missing linked symbols {symbols - set(table)}")
    require(all(CAVE <= s < CAVE + len(payload) for s in table.values()), "symbol outside carrier")
    return payload, table


def build(source, output, work, reference=None, msvc_dir=None, ucrt_inc=None, expected_base_sha=""):
    if str(ROOT) not in sys.path:
        sys.path.insert(0, str(ROOT))
    from p1_names_hooks import HOOKS

    hooks = SPRITE_HOOKS + FORMAT_HOOKS + [(*h, "") for h in HOOKS]
    require(HOOKS, "missing nameplate hooks")
    source = Path(source).resolve(strict=True)
    output = Path(output).resolve()
    ref_path = Path(reference).resolve(strict=True) if reference is not None else None
    require(
        output.suffix.lower() == ".exe" and source != output and (ref_path is None or output != ref_path),
        "output must be a separate EXE",
    )
    output.parent.mkdir(parents=True, exist_ok=True)

    data = bytearray(source.read_bytes())
    source_hash = digest(data)
    if expected_base_sha:
        require(source_hash.lower() == expected_base_sha.lower(), "baseline SHA-256 mismatch")

    pe = pefile.PE(data=bytes(data), fast_load=True)
    require(
        pe.OPTIONAL_HEADER.ImageBase == 0x400000
        and pe.FILE_HEADER.Machine == 0x14C
        and pe.FILE_HEADER.Characteristics & 1,
        "expected fixed-base x86 client",
    )
    pe.parse_data_directories(directories=[pefile.DIRECTORY_ENTRY["IMAGE_DIRECTORY_ENTRY_IMPORT"]])
    imports = {
        item.address: item.name
        for dll in pe.DIRECTORY_ENTRY_IMPORT
        if dll.dll.lower() == b"kernel32.dll"
        for item in dll.imports
    }
    for slot, name in [
        (0x06E85968, b"HeapAlloc"),
        (0x06E85974, b"HeapFree"),
        (0x06E85B34, b"GetProcessHeap"),
    ]:
        require(imports.get(slot) == name, f"unexpected kernel32 IAT at {slot:#x}")

    def offset(va):
        return pe.get_offset_from_rva(va - 0x400000)

    sections = {s.Name.rstrip(b"\0"): s for s in pe.sections}
    code, state = sections[b".fix101"], sections[b".fxstate"]
    for s, lo, hi, bits in [(code, CAVE, CAVE + CAPACITY, 0x60000000), (state, STATE, STATE + 96, 0xC0000000)]:
        relative = lo - 0x400000 - s.VirtualAddress
        require(
            s.Characteristics & 0xE0000000 == bits and relative >= 0 and relative + hi - lo <= s.SizeOfRawData,
            "unexpected section layout",
        )
    require(CAVE + CAPACITY <= 0x400000 + code.VirtualAddress + code.Misc_VirtualSize, "RX outside VirtualSize")
    require(
        state.SizeOfRawData == 0x1000 and 0xF00 <= state.Misc_VirtualSize <= 0x1000,
        "unexpected RW section header",
    )
    require(
        not any(pe.get_data(CAVE - 0x400000, CAPACITY)) and not any(pe.get_data(STATE - 0x400000, 96)),
        "P1 reservation is occupied",
    )
    require(digest(pe.get_data(STABLE_RVA, STABLE_LEN)) == STABLE_HASH, "stable region mismatch")

    if ref_path is not None and ref_path != source:
        original = pefile.PE(data=ref_path.read_bytes(), fast_load=True)
        for a, b in [
            (0x387CB80, 0x3880000),
            (0x26B9430, 0x26BA320),
            (0x38F6600, 0x38F7900),
            (0x38F7900, 0x38F7B00),
            (0x38BE550, 0x38BE750),
            (0x3811940, 0x3811AD0),
            (0x8EF130, 0x8EF196),
            (0x6EAFBE0, 0x6EAFD04),
            (0x6EC9100, 0x6EC91ED),
        ]:
            require(
                pe.get_data(a - 0x400000, b - a) == original.get_data(a - 0x400000, b - a),
                f"rendering dependency changed at {a:#x}",
            )

    tools_dir, includes, toolchain_label = resolve_toolchain(msvc_dir, ucrt_inc)
    payload, table = compile_carrier(work, {h[2] for h in hooks}, tools_dir, includes)
    edits = []

    def edit(name, pos, before, after):
        require(
            len(before) == len(after) and data[pos : pos + len(before)] == before,
            f"{name}: input bytes differ at {pos:#x}",
        )
        require(
            all(pos + len(before) <= e["offset"] or pos >= e["offset"] + e["size"] for e in edits),
            f"{name}: overlapping edits",
        )
        data[pos : pos + len(before)] = after
        edits.append(dict(name=name, offset=pos, size=len(after), sha256=digest(after)))

    edit("carrier", offset(CAVE), bytes(len(payload)), payload)
    for va, expected, sym, op, prefix in hooks:
        expect = bytes.fromhex(expected)
        pre = bytes.fromhex(prefix)
        replacement = pre + struct.pack("<Bi", op, table[sym] - (va + len(pre) + 5))
        require(len(replacement) <= len(expect), f"short hook at {va:#x}")
        edit(sym, offset(va), expect, replacement.ljust(len(expect), b"\x90"))
    edit(
        "fxstate.VirtualSize",
        state.get_file_offset() + 8,
        struct.pack("<I", state.Misc_VirtualSize),
        struct.pack("<I", 0x1000),
    )
    chk = pe.OPTIONAL_HEADER.get_field_absolute_offset("CheckSum")
    checksum = image_checksum(data)
    edit("CheckSum", chk, data[chk : chk + 4], struct.pack("<I", checksum))

    tmp = work / "result.tmp"
    tmp.write_bytes(data)
    shutil.move(str(tmp), str(output))
    return dict(
        input=source.name,
        input_sha256=source_hash,
        output=output.name,
        output_sha256=digest(data),
        size=len(data),
        checksum=hex(checksum),
        sections=pe.FILE_HEADER.NumberOfSections,
        carrier_size=len(payload),
        carrier_sha256=digest(payload),
        symbols=table,
        edits=edits,
        toolchain=toolchain_label,
        rx_reserved=[hex(CAVE), hex(CAVE + CAPACITY)],
        rw_reserved=[hex(STATE), hex(STATE + 96)],
        inputs={
            f: digest((ROOT / f).read_bytes())
            for f in ("build_p1_exe.py", "p1_carrier.cpp", "p1_names.inc", "p1_format.inc", "p1_names_hooks.py")
        },
        compiler_sha256=digest((tools_dir / "cl.exe").read_bytes()),
        linker_sha256=digest((tools_dir / "link.exe").read_bytes()),
    )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--input", required=True, type=Path, help="Input baseline (e.g. DNF.p0.exe or DNF.imefix.exe)")
    parser.add_argument("--output", required=True, type=Path, help="Output P1 candidate EXE")
    parser.add_argument("--receipt", required=True, type=Path, help="Output build receipt JSON")
    parser.add_argument("--reference", type=Path, default=None, help="Optional reference imefix EXE for dependency check")
    parser.add_argument("--msvc-dir", type=Path, default=None, help="Optional MSVC toolset directory")
    parser.add_argument("--ucrt-include", type=Path, default=None, help="Optional Windows SDK ucrt include directory")
    parser.add_argument("--expected-base-sha256", default="", help="Optional strict SHA-256 check on --input")
    args = parser.parse_args()

    rcpt_path = args.receipt.resolve()
    if rcpt_path in (args.input.resolve(strict=True), args.output.resolve()):
        raise ValueError("--receipt must not overwrite --input or --output")

    with tempfile.TemporaryDirectory(prefix="p1-build-") as tmp:
        receipt = build(
            args.input,
            args.output,
            Path(tmp),
            reference=args.reference,
            msvc_dir=args.msvc_dir,
            ucrt_inc=args.ucrt_include,
            expected_base_sha=args.expected_base_sha256,
        )
        rcpt_path.parent.mkdir(parents=True, exist_ok=True)
        staged = Path(tmp) / "receipt.json"
        staged.write_text(json.dumps(receipt, indent=2) + "\n", encoding="utf-8")
        shutil.move(str(staged), str(rcpt_path))
    print(receipt["output"], receipt["output_sha256"])


if __name__ == "__main__":
    main()
