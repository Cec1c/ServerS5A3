#!/usr/bin/env python3
"""Build candidate DNF.exe integrating the static TSF/IMM32 ImeFix bridge on the 90 client."""

import argparse
import hashlib
import json
import os
import pathlib
import re
import shutil
import struct
import subprocess
import tempfile

import pefile

ROOT = pathlib.Path(__file__).resolve().parent
DEFAULT_SOURCE = ROOT / "imefix_carrier.cpp"

CAVE_VA = 0x072E8000
CAVE_MAX = 0x8000
STATE_VA = 0x072FCE00
STATE_SIZE = 0x100
WNDPROC_VA = 0x023E1850


def executable_offset(raw: bytes, pe: pefile.PE, va: int, size: int = 1) -> int:
    """Require file-backed executable bytes, rather than PE zero-fill or headers."""
    rva = va - pe.OPTIONAL_HEADER.ImageBase
    section = pe.get_section_by_rva(rva)
    if section is None or not section.Characteristics & 0x20000000:
        raise ValueError(f"Address 0x{va:08X} is not in an executable section")
    delta = rva - section.VirtualAddress
    if delta < 0 or delta + size > section.SizeOfRawData:
        raise ValueError(f"Address 0x{va:08X} is not backed by executable file bytes")
    offset = section.PointerToRawData + delta
    if offset < 0 or offset + size > len(raw):
        raise ValueError(f"Truncated executable bytes at 0x{va:08X}")
    return offset


def decode_wndproc_jump(preimage: bytes) -> int:
    if len(preimage) != 5 or preimage[0] != 0xE9:
        raise ValueError("WndProc entry must contain an existing E9 rel32 jump")
    target = WNDPROC_VA + 5 + struct.unpack_from("<i", preimage, 1)[0]
    if not 0 < target <= 0xFFFFFFFF:
        raise ValueError("WndProc jump target is outside the 32-bit address space")
    overwritten = [(WNDPROC_VA, 5), (CAVE_VA, CAVE_MAX), (STATE_VA, STATE_SIZE),
                   (0x0385B7E0, 5), (0x0385E8B0, 5), (0x038285A0, 5)]
    if any(start <= target < start + size for start, size in overwritten):
        raise ValueError("WndProc target overlaps an ImeFix patch or state region")
    return target


def read_original_wndproc(raw: bytes, pe: pefile.PE, expected: int | None = None) -> tuple[int, bytes]:
    if pe.FILE_HEADER.Machine != 0x14C or pe.OPTIONAL_HEADER.Magic != 0x10B:
        raise ValueError("ImeFix requires an x86 PE32 input")
    offset = executable_offset(raw, pe, WNDPROC_VA, 5)
    preimage = raw[offset:offset + 5]
    target = decode_wndproc_jump(preimage)
    executable_offset(raw, pe, target)
    if expected is not None and target != expected:
        raise ValueError(f"WndProc target 0x{target:08X} differs from --orig-wndproc 0x{expected:08X}")
    return target, preimage


def receipt_original_wndproc(receipt: dict) -> int:
    """Read new receipts and older receipts that recorded the original E9 bytes."""
    edits = [edit for edit in receipt["edits"] if edit["name"] == "WndProc_entry"]
    if len(edits) != 1 or int(edits[0]["va"], 16) != WNDPROC_VA:
        raise ValueError("Receipt must contain one WndProc entry preimage")
    target = decode_wndproc_jump(bytes.fromhex(edits[0]["before"]))
    if "original_wndproc" in receipt and int(receipt["original_wndproc"], 16) != target:
        raise ValueError("Receipt original WndProc differs from its entry preimage")
    return target


def sha256_bytes(b: bytes) -> str:
    return hashlib.sha256(b).hexdigest()


def resolve_toolchain(msvc_dir: pathlib.Path | None, ucrt_inc: pathlib.Path | None) -> tuple[pathlib.Path, pathlib.Path, list[str]]:
    if msvc_dir is not None:
        vc = msvc_dir.resolve(strict=True)
    elif os.environ.get("VCToolsInstallDir"):
        vc = pathlib.Path(os.environ["VCToolsInstallDir"]).resolve(strict=True)
    else:
        cl_found = shutil.which("cl.exe")
        if cl_found:
            cl_p = pathlib.Path(cl_found).resolve()
            link_p = cl_p.with_name("link.exe")
            incs = [p for p in os.environ.get("INCLUDE", "").split(os.pathsep) if p]
            if ucrt_inc is not None:
                incs.append(str(ucrt_inc.resolve(strict=True)))
            return cl_p, link_p, incs
        raise FileNotFoundError(
            "Cannot locate MSVC x86 toolchain. Run from an x86 MSVC Developer Command Prompt "
            "or pass --msvc-dir and --ucrt-include."
        )

    tools = vc / "bin" / "Hostx64" / "x86"
    if not (tools / "cl.exe").is_file():
        tools = vc / "bin" / "Hostx86" / "x86"
    cl_path = tools / "cl.exe"
    link_path = tools / "link.exe"
    if not cl_path.is_file() or not link_path.is_file():
        raise FileNotFoundError(f"x86 cl.exe/link.exe not found under {vc}")

    incs = [str(vc / "include")]
    if ucrt_inc is not None:
        incs.append(str(ucrt_inc.resolve(strict=True)))
    else:
        win_sdk = os.environ.get("WindowsSdkDir")
        win_ver = os.environ.get("WindowsSDKVersion", "").strip("\\/")
        if win_sdk and win_ver:
            candidate = pathlib.Path(win_sdk) / "Include" / win_ver / "ucrt"
            if candidate.is_dir():
                incs.append(str(candidate))
        elif os.environ.get("INCLUDE"):
            incs.extend(p for p in os.environ["INCLUDE"].split(os.pathsep) if p)
    return cl_path, link_path, incs


def compile_carrier(
    source_path: pathlib.Path,
    work_dir: pathlib.Path,
    cl_path: pathlib.Path,
    link_path: pathlib.Path,
    includes: list[str],
    original_wndproc: int,
) -> tuple[bytes, dict[str, int]]:
    env = dict(os.environ, TEMP=str(work_dir), TMP=str(work_dir))
    if includes:
        env["INCLUDE"] = os.pathsep.join(includes)
    for key in ("CL", "_CL_", "LINK", "_LINK_"):
        env.pop(key, None)

    obj_path = work_dir / "imefix_carrier.obj"
    carrier_exe = work_dir / "carrier.exe"
    carrier_map = work_dir / "carrier.map"

    subprocess.run(
        [
            str(cl_path),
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
            f"/DIMEFIX_ORIG_WNDPROC=0x{original_wndproc:08X}",
            "/c",
            str(source_path),
            f"/Fo{obj_path}",
        ],
        cwd=str(work_dir),
        env=env,
        check=True,
    )
    subprocess.run(
        [
            str(link_path),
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
            f"/out:{carrier_exe}",
            f"/map:{carrier_map}",
            "/entry:ImeFixWndProc@16",
            "/include:_HookSingleEditProcess",
            "/include:_HookMultiEditProcess",
            "/include:_HookControlDestroy",
            str(obj_path),
        ],
        cwd=str(work_dir),
        env=env,
        check=True,
    )

    cpe = pefile.PE(str(carrier_exe))
    if getattr(cpe, "DIRECTORY_ENTRY_IMPORT", None):
        raise RuntimeError("carrier.exe unexpectedly has imports")
    text_sec = None
    for s in cpe.sections:
        name = s.Name.rstrip(b"\x00")
        if name == b".text":
            text_sec = s
        elif name not in (b".reloc",):
            raise RuntimeError(f"unexpected section in carrier.exe: {name!r}")
    if text_sec is None:
        raise RuntimeError("carrier.exe missing .text")

    start = cpe.OPTIONAL_HEADER.ImageBase + text_sec.VirtualAddress
    payload = bytearray(text_sec.get_data()[: text_sec.Misc_VirtualSize])
    delta = CAVE_VA - start
    if hasattr(cpe, "DIRECTORY_ENTRY_BASERELOC"):
        for block in cpe.DIRECTORY_ENTRY_BASERELOC:
            for rec in block.entries:
                if rec.type == 0:
                    continue
                off = rec.rva - text_sec.VirtualAddress
                if rec.type != 3 or not (0 <= off <= len(payload) - 4):
                    raise RuntimeError(f"unexpected reloc type={rec.type} off={off}")
                ptr = struct.unpack_from("<I", payload, off)[0]
                if not (start <= ptr < start + len(payload)):
                    raise RuntimeError(f"external reloc target {hex(ptr)}")
                struct.pack_into("<I", payload, off, ptr + delta)

    map_txt = carrier_map.read_text(encoding="utf-8", errors="replace")
    syms: dict[str, int] = {}
    for name, va_hex in re.findall(r"^\s+0001:\w+\s+([@_A-Za-z0-9]+)\s+([0-9a-fA-F]{8})\s", map_txt, re.M):
        syms[name] = int(va_hex, 16) + delta
    if len(payload) > CAVE_MAX:
        raise RuntimeError(f"carrier too large: {len(payload)} > {CAVE_MAX}")
    return bytes(payload), syms


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--input", required=True, type=pathlib.Path, help="Input baseline DNF.exe")
    parser.add_argument("--output", required=True, type=pathlib.Path, help="Output patched DNF.exe")
    parser.add_argument("--receipt", required=True, type=pathlib.Path, help="Output build receipt JSON")
    parser.add_argument("--source", type=pathlib.Path, default=DEFAULT_SOURCE, help="Path to imefix_carrier.cpp")
    parser.add_argument("--msvc-dir", type=pathlib.Path, default=None, help="MSVC toolset directory (e.g. .../MSVC/14.44.35207)")
    parser.add_argument("--ucrt-include", type=pathlib.Path, default=None, help="Windows Kits ucrt include directory")
    parser.add_argument("--expected-base-sha256", default="", help="Optional strict SHA-256 check on --input")
    parser.add_argument("--orig-wndproc", type=lambda value: int(value, 0), default=None,
                        help="Assert the original WndProc target (default: decode the input E9 jump)")
    args = parser.parse_args()

    base_exe = args.input.resolve(strict=True)
    out_exe = args.output.resolve()
    receipt_path = args.receipt.resolve()
    source_path = args.source.resolve(strict=True)

    if out_exe == base_exe or receipt_path == base_exe or out_exe == receipt_path:
        raise ValueError("Output and receipt paths must not overwrite --input or each other")

    raw = base_exe.read_bytes()
    base_sha = sha256_bytes(raw)
    if args.expected_base_sha256 and base_sha.lower() != args.expected_base_sha256.lower():
        raise RuntimeError(f"Unexpected base EXE SHA-256: {base_sha} != {args.expected_base_sha256}")

    pe = pefile.PE(data=raw, fast_load=True)
    original_wndproc, wndproc_preimage = read_original_wndproc(raw, pe, args.orig_wndproc)
    cl_path, link_path, includes = resolve_toolchain(args.msvc_dir, args.ucrt_include)
    with tempfile.TemporaryDirectory(prefix="imefix-build-") as tmp_name:
        payload, syms = compile_carrier(source_path, pathlib.Path(tmp_name), cl_path, link_path, includes, original_wndproc)

    wndproc_va = syms["_ImeFixWndProc@16"]
    hook_single_va = syms["_HookSingleEditProcess"]
    hook_multi_va = syms["_HookMultiEditProcess"]
    hook_dtor_va = syms["_HookControlDestroy"]

    print(f"Compiled carrier: size={len(payload)} bytes @ 0x{CAVE_VA:08X}")
    print(f"  ImeFixWndProc         = 0x{wndproc_va:08X}")
    print(f"  HookSingleEditProcess = 0x{hook_single_va:08X}")
    print(f"  HookMultiEditProcess  = 0x{hook_multi_va:08X}")
    print(f"  HookControlDestroy    = 0x{hook_dtor_va:08X}")

    ib = pe.OPTIONAL_HEADER.ImageBase
    out = bytearray(raw)
    edits = []

    def patch_va(name: str, va: int, expected: bytes, replacement: bytes) -> None:
        if len(expected) != len(replacement):
            raise RuntimeError(f"{name}: size mismatch")
        foff = pe.get_offset_from_rva(va - ib)
        actual = bytes(out[foff : foff + len(expected)])
        if actual != expected:
            raise RuntimeError(f"{name} @ 0x{va:08X} preimage mismatch: got {actual.hex()} expected {expected.hex()}")
        out[foff : foff + len(replacement)] = replacement
        edits.append(
            {
                "name": name,
                "va": hex(va),
                "file_offset": hex(foff),
                "size": len(replacement),
                "before": expected.hex() if len(expected) <= 32 else f"zeros({len(expected)})",
                "after": replacement.hex() if len(replacement) <= 32 else f"sha256:{sha256_bytes(replacement)[:16]}",
            }
        )

    # 0. Verify .fxstate zero region at 0x072FCE00..0x072FCF00 and bump .fxstate VirtualSize to >= 0xF00
    state_foff = pe.get_offset_from_rva(STATE_VA - ib)
    if bytes(out[state_foff : state_foff + STATE_SIZE]) != bytes(STATE_SIZE):
        raise RuntimeError(f"State block @ 0x{STATE_VA:08X} is not zero!")
    fxstate_sec = None
    for s in pe.sections:
        if s.Name.rstrip(b"\x00") == b".fxstate":
            fxstate_sec = s
            break
    if fxstate_sec is None or fxstate_sec.SizeOfRawData != 0x1000 or fxstate_sec.Misc_VirtualSize > 0x1000:
        raise RuntimeError("Unexpected .fxstate section header")
    if fxstate_sec.Misc_VirtualSize < 0xF00:
        vs_off = fxstate_sec.get_file_offset() + 8
        old_vs = fxstate_sec.Misc_VirtualSize
        struct.pack_into("<I", out, vs_off, 0xF00)
        edits.append(
            {
                "name": "fxstate_virtual_size",
                "va": "header",
                "file_offset": hex(vs_off),
                "size": 4,
                "before": struct.pack("<I", old_vs).hex(),
                "after": struct.pack("<I", 0xF00).hex(),
            }
        )

    # 1. Write carrier into .fix101 zero RX cave @ 0x072E8000
    patch_va("imefix_carrier_payload", CAVE_VA, bytes(len(payload)), payload)

    # 2. Preserve the input's existing WndProc chain as the carrier's tail target.
    rel_wnd = wndproc_va - (WNDPROC_VA + 5)
    patch_va("WndProc_entry", WNDPROC_VA, wndproc_preimage, struct.pack("<Bi", 0xE9, rel_wnd))

    # 3. Hook CEdit::Process 0x0385B7E0 -> jmp HookSingleEditProcess
    rel_s = hook_single_va - (0x0385B7E0 + 5)
    patch_va("CEdit_Process", 0x0385B7E0, bytes.fromhex("558bec6aff"), struct.pack("<Bi", 0xE9, rel_s))

    # 4. Hook CMultiLineEdit::Process 0x0385E8B0 -> jmp HookMultiEditProcess
    rel_m = hook_multi_va - (0x0385E8B0 + 5)
    patch_va("CMultiLineEdit_Process", 0x0385E8B0, bytes.fromhex("558bec6aff"), struct.pack("<Bi", 0xE9, rel_m))

    # 5. Hook CControl::~CControl 0x038285A0 -> jmp HookControlDestroy
    rel_d = hook_dtor_va - (0x038285A0 + 5)
    patch_va("CControl_dtor", 0x038285A0, bytes.fromhex("558bec6aff"), struct.pack("<Bi", 0xE9, rel_d))

    # 6. Recompute PE CheckSum
    chk_off = pe.OPTIONAL_HEADER.get_field_absolute_offset("CheckSum")
    new_chk = pefile.PE(data=bytes(out), fast_load=True).generate_checksum()
    struct.pack_into("<I", out, chk_off, new_chk)

    out_exe.parent.mkdir(parents=True, exist_ok=True)
    out_exe.write_bytes(bytes(out))
    out_sha = sha256_bytes(bytes(out))
    receipt = {
        "base_exe": base_exe.name,
        "base_sha256": base_sha,
        "output_exe": out_exe.name,
        "output_sha256": out_sha,
        "output_size": len(out),
        "pe_checksum": hex(new_chk),
        "cave_va": hex(CAVE_VA),
        "state_va": hex(STATE_VA),
        "carrier_size": len(payload),
        "original_wndproc": hex(original_wndproc),
        "symbols": {k: hex(v) for k, v in syms.items()},
        "edits": edits,
    }
    receipt_path.parent.mkdir(parents=True, exist_ok=True)
    receipt_path.write_text(json.dumps(receipt, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print(f"BUILT OK: {out_exe}")
    print(f"  SHA-256  = {out_sha}")
    print(f"  CheckSum = 0x{new_chk:08X}")


if __name__ == "__main__":
    main()
