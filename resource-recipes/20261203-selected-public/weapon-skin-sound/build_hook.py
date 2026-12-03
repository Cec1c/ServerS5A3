from __future__ import annotations

import argparse
import hashlib
import json
import os
import re
import shutil
import struct
import subprocess
import tempfile
from pathlib import Path

import pefile


ROOT = Path(__file__).resolve().parent
DEFAULT_SOURCE = ROOT / "src" / "weapon_sound.cpp"
DEFAULT_EXPECTED_BASE_SHA256 = "0f27b90d920c0a871c59fbe2956602dfa6855d2e3e57d72469cf69fd3d47fe3a"
HOOK_SITE_VA = 0x0277A57A
HOOK_SITE_BEFORE = bytes.fromhex("E8 81 40 DE FF")
SECTION_VA = 0x072E5000


def resolve_tool(explicit: Path | None, name: str) -> Path:
    if explicit is not None:
        if not explicit.is_file():
            raise FileNotFoundError(f"Tool not found: {explicit}")
        return explicit.resolve()
    vc_dir = os.environ.get("VCToolsInstallDir")
    if vc_dir:
        candidate = Path(vc_dir) / "bin" / "Hostx64" / "x86" / name
        if candidate.is_file():
            return candidate
        candidate = Path(vc_dir) / "bin" / "Hostx86" / "x86" / name
        if candidate.is_file():
            return candidate
    found = shutil.which(name)
    if found:
        return Path(found).resolve()
    raise FileNotFoundError(
        f"Cannot locate x86 {name}. Run from an x86 MSVC Developer Command Prompt "
        f"or pass --cl /path/to/x86/cl.exe."
    )


def run(command: list[str], cwd: Path, env: dict[str, str]) -> None:
    result = subprocess.run(command, cwd=cwd, env=env, capture_output=True, text=True)
    if result.returncode != 0:
        raise RuntimeError(
            f"Command failed ({result.returncode}): {' '.join(command)}\n"
            f"STDOUT:\n{result.stdout}\nSTDERR:\n{result.stderr}"
        )


def parse_map_symbol(path: Path, symbol: str) -> int:
    pattern = re.compile(
        r"^\s*0001:[0-9A-Fa-f]{8}\s+[_?]" + re.escape(symbol) + r"\s+([0-9A-Fa-f]{8})",
        re.MULTILINE,
    )
    match = pattern.search(path.read_text(encoding="utf-8", errors="replace"))
    if not match:
        raise RuntimeError(f"Symbol {symbol} not found in {path}")
    return int(match.group(1), 16)


def main() -> None:
    parser = argparse.ArgumentParser(
        description="Compile weapon_sound.cpp into .wasnd payload, manifest, and build receipt."
    )
    parser.add_argument("--input", required=True, type=Path, help="Baseline DNF.exe path")
    parser.add_argument("--output-bin", required=True, type=Path, help="Output .wasnd raw section payload path")
    parser.add_argument("--manifest", required=True, type=Path, help="Output patch manifest JSON path")
    parser.add_argument("--receipt", required=True, type=Path, help="Output build receipt JSON path")
    parser.add_argument("--source", type=Path, default=DEFAULT_SOURCE, help="Path to weapon_sound.cpp")
    parser.add_argument("--work", type=Path, default=None, help="Optional build working directory")
    parser.add_argument("--cl", type=Path, default=None, help="Explicit path to MSVC x86 cl.exe")
    parser.add_argument("--link", type=Path, default=None, help="Explicit path to MSVC x86 link.exe")
    parser.add_argument(
        "--expected-base-sha256",
        default=DEFAULT_EXPECTED_BASE_SHA256,
        help="Expected SHA-256 of baseline EXE (pass empty string to skip strict hash pin)",
    )
    args = parser.parse_args()

    base_path = args.input.resolve(strict=True)
    source_path = args.source.resolve(strict=True)
    out_bin = args.output_bin.resolve()
    out_manifest = args.manifest.resolve()
    out_receipt = args.receipt.resolve()

    for dst in (out_bin, out_manifest, out_receipt):
        if dst == base_path or dst == source_path:
            raise ValueError(f"Output path would overwrite input: {dst}")

    base_data = base_path.read_bytes()
    base_sha = hashlib.sha256(base_data).hexdigest()
    if args.expected_base_sha256 and base_sha.lower() != args.expected_base_sha256.lower():
        raise RuntimeError(
            f"Baseline EXE SHA-256 mismatch: {base_sha} != {args.expected_base_sha256}"
        )

    cl_path = resolve_tool(args.cl, "cl.exe")
    link_path = args.link.resolve() if args.link else cl_path.with_name("link.exe")
    if not link_path.is_file():
        link_path = resolve_tool(None, "link.exe")

    tmp_ctx = None
    if args.work is not None:
        build_dir = args.work.resolve()
        build_dir.mkdir(parents=True, exist_ok=True)
    else:
        tmp_ctx = tempfile.TemporaryDirectory(prefix="wasnd-build-")
        build_dir = Path(tmp_ctx.name)

    try:
        temp_dir = build_dir / "tmp"
        temp_dir.mkdir(parents=True, exist_ok=True)
        env = dict(os.environ)
        env["TEMP"] = str(temp_dir)
        env["TMP"] = str(temp_dir)
        env["PYTHONDONTWRITEBYTECODE"] = "1"

        object_path = build_dir / "weapon_sound.obj"
        dll_path = build_dir / "weapon_sound.dll"
        map_path = build_dir / "weapon_sound.map"

        run(
            [
                str(cl_path),
                "/nologo",
                "/c",
                "/O2",
                "/Oi",
                "/GS-",
                "/GR-",
                "/EHs-c-",
                "/Gy-",
                "/guard:cf-",
                "/std:c++17",
                "/D_CRT_SECURE_NO_WARNINGS",
                f"/Fo{object_path}",
                str(source_path),
            ],
            cwd=build_dir,
            env=env,
        )
        run(
            [
                str(link_path),
                "/nologo",
                "/DLL",
                "/NOENTRY",
                "/NOIMPLIB",
                "/NODEFAULTLIB",
                "/MACHINE:X86",
                "/FIXED",
                "/OPT:NOREF",
                "/OPT:NOICF",
                "/DYNAMICBASE:NO",
                "/NXCOMPAT:NO",
                "/SAFESEH:NO",
                "/BASE:0x07800000",
                "/ALIGN:0x1000",
                "/FILEALIGN:0x1000",
                f"/MAP:{map_path}",
                f"/OUT:{dll_path}",
                str(object_path),
            ],
            cwd=build_dir,
            env=env,
        )

        pe = pefile.PE(str(dll_path))
        text = next(section for section in pe.sections if section.Name.rstrip(b"\0") == b".text")
        linked_hook_va = parse_map_symbol(map_path, "WeaponSoundHook")
        linked_text_va = pe.OPTIONAL_HEADER.ImageBase + text.VirtualAddress
        hook_offset = linked_hook_va - linked_text_va
        hook_va = SECTION_VA + hook_offset
        wasnd = text.get_data()

        base_pe = pefile.PE(data=base_data, fast_load=True)
        site_offset = base_pe.get_offset_from_rva(HOOK_SITE_VA - base_pe.OPTIONAL_HEADER.ImageBase)
        actual_before = base_data[site_offset : site_offset + 5]
        if actual_before != HOOK_SITE_BEFORE:
            raise RuntimeError(f"Unexpected call-site bytes: {actual_before.hex(' ')}")

        displacement = hook_va - (HOOK_SITE_VA + len(HOOK_SITE_BEFORE))
        after = b"\xE8" + struct.pack("<i", displacement)

        out_bin.parent.mkdir(parents=True, exist_ok=True)
        out_bin.write_bytes(wasnd)

        manifest = {
            "sections": [
                {
                    "name": ".wasnd",
                    "va": SECTION_VA,
                    "file": out_bin.name,
                    "vsize": text.Misc_VirtualSize,
                    "flags": text.Characteristics,
                }
            ],
            "patches": [
                {
                    "va": HOOK_SITE_VA,
                    "before": HOOK_SITE_BEFORE.hex(),
                    "after": after.hex(),
                    "purpose": "Redirect the native weapon sound flag read to the .wasnd native-first weapon-skin compatibility hook",
                }
            ],
        }
        out_manifest.parent.mkdir(parents=True, exist_ok=True)
        out_manifest.write_text(json.dumps(manifest, indent=2) + "\n", encoding="utf-8")

        receipt = {
            "base_sha256": base_sha,
            "section_va": SECTION_VA,
            "section_vsize": text.Misc_VirtualSize,
            "section_raw": len(wasnd),
            "section_flags": text.Characteristics,
            "hook_va": hook_va,
            "hook_rva_in_section": hook_va - SECTION_VA,
            "patch_va": HOOK_SITE_VA,
            "before": HOOK_SITE_BEFORE.hex(),
            "after": after.hex(),
            "wasnd_sha256": hashlib.sha256(wasnd).hexdigest(),
        }
        out_receipt.parent.mkdir(parents=True, exist_ok=True)
        out_receipt.write_text(json.dumps(receipt, indent=2) + "\n", encoding="utf-8")
        print(json.dumps(receipt, indent=2))
    finally:
        if tmp_ctx is not None:
            tmp_ctx.cleanup()


if __name__ == "__main__":
    main()
