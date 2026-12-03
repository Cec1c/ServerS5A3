"""Build the P0 static client patch on a compatible x86 PE image."""
import argparse
import ctypes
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
CAVE, CAVE_END = 0x072E9000, 0x072EC000
STATE, STATE_END = 0x072FCF00, 0x072FCF60
STABLE, STABLE_SIZE = 0x01A65320, 92


def digest(data):
    return hashlib.sha256(data).hexdigest()


def source_digests():
    names = ("build_p0_exe.py", "p0_carrier.cpp", "crowd.inc", "crowd_hooks.py")
    return {name: digest((ROOT / name).read_bytes()) for name in names}


def require(ok, message):
    if not ok:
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


def checksum(data):
    if os.name == "nt":
        fn = ctypes.WinDLL("imagehlp").CheckSumMappedFile
        uint = ctypes.c_uint32
        fn.argtypes = [ctypes.c_void_p, uint, ctypes.POINTER(uint), ctypes.POINTER(uint)]
        fn.restype = ctypes.c_void_p
        header, calculated = uint(), uint()
        buf = (ctypes.c_ubyte * len(data)).from_buffer(data)
        require(fn(buf, len(data), ctypes.byref(header), ctypes.byref(calculated)), "CheckSumMappedFile failed")
        return calculated.value
    return pefile.PE(data=bytes(data), fast_load=True).generate_checksum()


def compile_carrier(tmp, hooks, tools_dir, includes):
    env = dict(os.environ, TMP=str(tmp), TEMP=str(tmp))
    if includes:
        env["INCLUDE"] = os.pathsep.join(includes)
    for key in ("CL", "_CL_", "LINK", "_LINK_"):
        env.pop(key, None)

    def run(tool, *args):
        result = subprocess.run(
            [str(tools_dir / tool), *args],
            cwd=tmp,
            env=env,
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
        )
        if result.returncode:
            raise RuntimeError(f"{tool} ({result.returncode}): " + result.stdout.decode("mbcs", "replace"))

    run(
        "cl.exe",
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
        "/Brepro",
        "/c",
        str(ROOT / "p0_carrier.cpp"),
        "/Fop0.obj",
    )
    symbols = sorted({hook[4] for hook in hooks})
    run(
        "link.exe",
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
        "/dll",
        "/noentry",
        *("/include:" + s for s in symbols),
        "p0.obj",
    )
    with pefile.PE(str(tmp / "carrier.exe")) as pe:
        require(not getattr(pe, "DIRECTORY_ENTRY_IMPORT", None), "Unexpected carrier imports")
        sections = {s.Name.rstrip(b"\0"): s for s in pe.sections}
        require(sections.keys() <= {b".text", b".reloc"}, "Unexpected carrier section")
        code = sections[b".text"]
        start = pe.OPTIONAL_HEADER.ImageBase + code.VirtualAddress
        payload = bytearray(code.get_data()[: code.Misc_VirtualSize])
        require(0 < len(payload) <= CAVE_END - CAVE, f"Carrier overflow: {len(payload)} bytes")
        delta = CAVE - start
        for block in getattr(pe, "DIRECTORY_ENTRY_BASERELOC", ()):
            for reloc in block.entries:
                if reloc.type == 0:
                    continue
                off = reloc.rva - code.VirtualAddress
                require(reloc.type == 3 and 0 <= off <= len(payload) - 4, "Unsupported carrier relocation")
                (target,) = struct.unpack_from("<I", payload, off)
                require(start <= target < start + len(payload), f"External relocation {target:#x}")
                struct.pack_into("<I", payload, off, target + delta)
    pattern = r"^\s+0001:\w+\s+(\S+)\s+([0-9a-fA-F]{8})\s"
    sym = {
        name: int(value, 16) + delta
        for name, value in re.findall(pattern, (tmp / "carrier.map").read_text(encoding="utf-8", errors="replace"), re.M)
    }
    require(set(symbols) <= sym.keys(), "Missing carrier symbols")
    return bytes(payload), sym


def layout(pe):
    header = pe.OPTIONAL_HEADER
    require(
        pe.FILE_HEADER.Machine == 0x14C and header.Magic == 0x10B and header.ImageBase == 0x400000,
        "Expected the fixed-base x86 client",
    )
    return [
        (s.Name, s.VirtualAddress, s.PointerToRawData, s.SizeOfRawData, s.Characteristics)
        for s in pe.sections
    ]


def build(input_path, output_path, receipt_path, reference_path=None, msvc_dir=None, ucrt_inc=None, expected_ref_sha=""):
    sources = source_digests()
    if str(ROOT) not in sys.path:
        sys.path.insert(0, str(ROOT))
    from crowd_hooks import HOOKS as crowd

    hooks = list(crowd)
    input_path = Path(input_path).resolve(strict=True)
    ref_path = Path(reference_path).resolve(strict=True) if reference_path is not None else input_path
    output_path = Path(output_path).resolve()
    receipt_path = Path(receipt_path).resolve()

    require(output_path.suffix.lower() == ".exe", "Candidate output must be an EXE")
    require(
        output_path not in (input_path, ref_path, receipt_path) and receipt_path not in (input_path, ref_path),
        "Output or receipt would overwrite build inputs",
    )
    output_path.parent.mkdir(parents=True, exist_ok=True)
    receipt_path.parent.mkdir(parents=True, exist_ok=True)

    pristine = ref_path.read_bytes()
    ref_sha = digest(pristine)
    if expected_ref_sha:
        require(ref_sha.lower() == expected_ref_sha.lower(), "Pinned reference SHA-256 mismatch")

    original = pristine if input_path == ref_path else input_path.read_bytes()
    require(len(original) == len(pristine), "Incompatible file size")
    out = bytearray(original)
    edits = []

    tools_dir, includes, toolchain_label = resolve_toolchain(msvc_dir, ucrt_inc)

    with pefile.PE(data=pristine, fast_load=True) as reference, pefile.PE(data=original, fast_load=True) as pe:
        require(layout(pe) == layout(reference), "Incompatible section layout")

        def offset(va):
            return pe.get_offset_from_rva(va - pe.OPTIONAL_HEADER.ImageBase)

        def bytes_at(va, size):
            return original[offset(va) : offset(va) + size]

        def change(name, off, expected, replacement, va=None):
            require(
                len(expected) == len(replacement) and original[off : off + len(expected)] == expected,
                f"{name} preimage mismatch at file offset {off:#x}",
            )
            require(
                all(off + len(replacement) <= e["offset"] or off >= e["offset"] + e["size"] for e in edits),
                f"Overlapping edit at {off:#x}",
            )
            out[off : off + len(replacement)] = replacement
            edits.append(
                dict(
                    name=name,
                    offset=off,
                    size=len(replacement),
                    va=hex(va) if va else None,
                    before_sha256=digest(expected),
                    after_sha256=digest(replacement),
                )
            )

        fx = pe.get_section_by_rva(STATE - 0x400000)
        rx = pe.get_section_by_rva(CAVE - 0x400000)
        require(
            rx.Name.rstrip(b"\0") == b".fix101"
            and rx.Characteristics == 0x60000020
            and CAVE_END <= 0x400000 + rx.VirtualAddress + rx.Misc_VirtualSize,
            "Invalid RX cave",
        )
        require(
            fx.Name == b".fxstate"
            and fx.Characteristics == 0xC0000040
            and fx.SizeOfRawData == 0x1000
            and fx.Misc_VirtualSize in (0xF00, 0x1000),
            "Invalid RW state section",
        )
        require(
            not any(bytes_at(CAVE, CAVE_END - CAVE)) and not any(bytes_at(STATE, STATE_END - STATE)),
            "P0 reservation already occupied",
        )
        require(
            bytes_at(STABLE, STABLE_SIZE) == pristine[offset(STABLE) : offset(STABLE) + STABLE_SIZE],
            "StableMemoryRegions[0] mismatch",
        )
        with tempfile.TemporaryDirectory(prefix=".p0-build-") as name:
            tmp = Path(name)
            payload, symbols = compile_carrier(tmp, hooks, tools_dir, includes)
            change("P0 carrier", offset(CAVE), bytes(len(payload)), payload, CAVE)
            if fx.Misc_VirtualSize != 0x1000:
                change(
                    "RW VirtualSize",
                    fx.get_file_offset() + 8,
                    struct.pack("<I", fx.Misc_VirtualSize),
                    struct.pack("<I", 0x1000),
                )
            for label, va, preimage, kind, symbol in hooks:
                expected = bytes.fromhex(preimage)
                dest = symbols[symbol]
                require(CAVE <= dest < CAVE + len(payload), f"{label}: bad destination")
                if kind == "ptr":
                    replacement = struct.pack("<I", dest)
                else:
                    opcode = {"jmp": 0xE9, "call": 0xE8}[kind]
                    replacement = struct.pack("<Bi", opcode, dest - va - 5).ljust(len(expected), b"\x90")
                require(pristine[offset(va) : offset(va) + len(expected)] == expected, f"{label}: wrong baseline")
                change(label, offset(va), expected, replacement, va)
            check_off = pe.OPTIONAL_HEADER.get_field_absolute_offset("CheckSum")
            value = checksum(out)
            change("PE CheckSum", check_off, original[check_off : check_off + 4], struct.pack("<I", value))
            receipt = dict(
                base_exe=input_path.name,
                base_sha256=digest(original),
                reference_sha256=ref_sha,
                output_exe=output_path.name,
                output_sha256=digest(out),
                output_size=len(out),
                pe_checksum=hex(value),
                compiler=toolchain_label,
                cave_va=hex(CAVE),
                carrier_size=len(payload),
                state_range=[hex(STATE), hex(STATE_END)],
                symbols={s: hex(v) for s, v in symbols.items()},
                source_sha256=sources,
                edits=edits,
            )
            require(source_digests() == sources, "Build inputs changed during compilation")
            (tmp / "output.exe").write_bytes(out)
            (tmp / "receipt.json").write_text(json.dumps(receipt, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
            shutil.move(str(tmp / "output.exe"), str(output_path))
            shutil.move(str(tmp / "receipt.json"), str(receipt_path))
    return receipt


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--input", required=True, type=Path, help="Input baseline (or layered) DNF.exe")
    parser.add_argument("--output", required=True, type=Path, help="Output P0 candidate DNF.exe")
    parser.add_argument("--receipt", required=True, type=Path, help="Output build receipt JSON")
    parser.add_argument("--reference", type=Path, default=None, help="Optional reference imefix baseline EXE when layering")
    parser.add_argument("--msvc-dir", type=Path, default=None, help="Optional MSVC toolset directory")
    parser.add_argument("--ucrt-include", type=Path, default=None, help="Optional Windows SDK ucrt include directory")
    parser.add_argument("--expected-reference-sha256", default="", help="Optional strict SHA-256 check on reference EXE")
    args = parser.parse_args()
    r = build(
        args.input,
        args.output,
        args.receipt,
        reference_path=args.reference,
        msvc_dir=args.msvc_dir,
        ucrt_inc=args.ucrt_include,
        expected_ref_sha=args.expected_reference_sha256,
    )
    print(f"{r['output_exe']}  {r['output_sha256']}  carrier={r['carrier_size']} bytes")
