from __future__ import annotations

import argparse
import hashlib
import json
import struct
from pathlib import Path

import pefile
from capstone import CS_ARCH_X86, CS_MODE_32, Cs


DEFAULT_EXPECTED_BASE_SHA256 = "0f27b90d920c0a871c59fbe2956602dfa6855d2e3e57d72469cf69fd3d47fe3a"
DEFAULT_SECTION_VA = 0x072E5000
DEFAULT_SECTION_VSIZE = 0x38E
DEFAULT_SECTION_FLAGS = 0x60000020
DEFAULT_PATCH_VA = 0x0277A57A
DEFAULT_PATCH_BEFORE = bytes.fromhex("E88140DEFF")
DEFAULT_HOOK_VA = 0x072E5370


def align(value: int, alignment: int) -> int:
    return (value + alignment - 1) & -alignment


def main() -> None:
    parser = argparse.ArgumentParser(
        description="Append .wasnd section to baseline DNF.exe, patch call site, and verify PE layout & disassembly."
    )
    parser.add_argument("--input", required=True, type=Path, help="Baseline DNF.exe path")
    parser.add_argument("--wasnd-bin", required=True, type=Path, help="Compiled .wasnd raw payload path")
    parser.add_argument("--output", required=True, type=Path, help="Output patched candidate EXE path")
    parser.add_argument("--receipt", required=True, type=Path, help="Output layout verification receipt JSON path")
    parser.add_argument("--build-receipt", type=Path, default=None, help="Optional build_hook.py receipt JSON")
    parser.add_argument(
        "--expected-base-sha256",
        default=DEFAULT_EXPECTED_BASE_SHA256,
        help="Expected baseline SHA-256 (pass empty string to skip strict hash pin)",
    )
    args = parser.parse_args()

    base_path = args.input.resolve(strict=True)
    wasnd_path = args.wasnd_bin.resolve(strict=True)
    output_path = args.output.resolve()
    receipt_path = args.receipt.resolve()

    if output_path == base_path or receipt_path == base_path or output_path == receipt_path:
        raise ValueError("Output and receipt paths must be distinct from each other and from --input")

    section_va = DEFAULT_SECTION_VA
    section_vsize = DEFAULT_SECTION_VSIZE
    section_flags = DEFAULT_SECTION_FLAGS
    patch_va = DEFAULT_PATCH_VA
    patch_before = DEFAULT_PATCH_BEFORE
    hook_va = DEFAULT_HOOK_VA

    if args.build_receipt is not None:
        br = json.loads(args.build_receipt.resolve(strict=True).read_text(encoding="utf-8"))
        section_va = int(br["section_va"])
        section_vsize = int(br["section_vsize"])
        section_flags = int(br["section_flags"])
        patch_va = int(br["patch_va"])
        patch_before = bytes.fromhex(br["before"])
        hook_va = int(br["hook_va"])

    original = base_path.read_bytes()
    base_sha = hashlib.sha256(original).hexdigest()
    if args.expected_base_sha256 and base_sha.lower() != args.expected_base_sha256.lower():
        raise RuntimeError(f"Base hash mismatch: {base_sha} != {args.expected_base_sha256}")

    source_pe = pefile.PE(data=original, fast_load=True)
    file_alignment = source_pe.OPTIONAL_HEADER.FileAlignment
    section_alignment = source_pe.OPTIONAL_HEADER.SectionAlignment
    old_headers = source_pe.OPTIONAL_HEADER.SizeOfHeaders
    orig_section_count = len(source_pe.sections)

    data = bytearray(original[:old_headers] + bytes(old_headers) + original[old_headers:])
    section_table = source_pe.sections[0].get_file_offset()
    new_header_offset = section_table + orig_section_count * 40
    if new_header_offset + 40 > old_headers * 2:
        raise RuntimeError("Expanded header page has insufficient space")

    for section in source_pe.sections:
        raw_field = section.get_file_offset() + 20
        raw_offset = struct.unpack_from("<I", data, raw_field)[0]
        if raw_offset:
            struct.pack_into("<I", data, raw_field, raw_offset + old_headers)

    new_raw_offset = align(len(data), file_alignment)
    data.extend(bytes(new_raw_offset - len(data)))
    wasnd = wasnd_path.read_bytes()
    data.extend(wasnd)

    new_header = struct.pack(
        "<8sIIIIIIHHI",
        b".wasnd",
        section_vsize,
        section_va - source_pe.OPTIONAL_HEADER.ImageBase,
        len(wasnd),
        new_raw_offset,
        0,
        0,
        0,
        0,
        section_flags,
    )
    data[new_header_offset : new_header_offset + 40] = new_header

    pe_offset = source_pe.DOS_HEADER.e_lfanew
    file_header_offset = pe_offset + 4
    new_section_count = orig_section_count + 1
    struct.pack_into("<H", data, file_header_offset + 2, new_section_count)
    optional = file_header_offset + 20
    struct.pack_into("<I", data, optional + 4, source_pe.OPTIONAL_HEADER.SizeOfCode + len(wasnd))
    struct.pack_into(
        "<I",
        data,
        optional + 56,
        align((section_va - source_pe.OPTIONAL_HEADER.ImageBase) + section_vsize, section_alignment),
    )
    struct.pack_into("<I", data, optional + 60, old_headers * 2)

    provisional = pefile.PE(data=bytes(data), fast_load=True)
    patch_offset = provisional.get_offset_from_rva(patch_va - provisional.OPTIONAL_HEADER.ImageBase)
    if bytes(data[patch_offset : patch_offset + 5]) != patch_before:
        raise RuntimeError("Patched-site source bytes mismatch")
    displacement = hook_va - (patch_va + 5)
    patch_after = b"\xE8" + struct.pack("<i", displacement)
    data[patch_offset : patch_offset + 5] = patch_after

    pe = pefile.PE(data=bytes(data))
    checksum = pe.generate_checksum()
    struct.pack_into("<I", data, optional + 64, checksum)
    pe = pefile.PE(data=bytes(data))
    if not pe.verify_checksum():
        raise RuntimeError("Checksum verification failed")
    if len(pe.sections) != new_section_count or pe.sections[-1].Name.rstrip(b"\0") != b".wasnd":
        raise RuntimeError("New section header malformed")
    new_section = pe.sections[-1]
    if new_section.VirtualAddress + new_section.Misc_VirtualSize > pe.OPTIONAL_HEADER.SizeOfImage:
        raise RuntimeError("SizeOfImage excludes .wasnd")
    if pe.OPTIONAL_HEADER.SizeOfHeaders != old_headers * 2:
        raise RuntimeError("SizeOfHeaders was not expanded")
    if pe.sections[0].get_file_offset() + new_section_count * 40 > pe.OPTIONAL_HEADER.SizeOfHeaders:
        raise RuntimeError("Section table exceeds headers")

    ranges = []
    for section in pe.sections:
        ranges.append(
            (section.VirtualAddress, section.VirtualAddress + max(section.Misc_VirtualSize, section.SizeOfRawData))
        )
    ranges.sort()
    if any(left[1] > right[0] for left, right in zip(ranges, ranges[1:])):
        raise RuntimeError("Virtual sections overlap")

    raw_ranges = []
    for section in pe.sections:
        if not section.SizeOfRawData:
            continue
        raw_ranges.append((section.PointerToRawData, section.PointerToRawData + section.SizeOfRawData))
    raw_ranges.sort()
    if any(left[1] > right[0] for left, right in zip(raw_ranges, raw_ranges[1:])):
        raise RuntimeError("Raw sections overlap")

    new_bytes = pe.get_data(new_section.VirtualAddress, len(wasnd))
    if new_bytes != wasnd:
        raise RuntimeError(".wasnd payload was not preserved")

    md = Cs(CS_ARCH_X86, CS_MODE_32)
    md.detail = True
    call = next(md.disasm(pe.get_data(patch_va - pe.OPTIONAL_HEADER.ImageBase, 5), patch_va))
    if call.mnemonic != "call" or call.operands[0].imm != hook_va:
        raise RuntimeError("Patched call does not target the hook")
    hook_text = " ; ".join(
        f"{insn.mnemonic} {insn.op_str}"
        for insn in list(md.disasm(pe.get_data(hook_va - pe.OPTIONAL_HEADER.ImageBase, 32), hook_va))[:4]
    )

    output_path.parent.mkdir(parents=True, exist_ok=True)
    output_path.write_bytes(bytes(data))
    receipt = {
        "input_sha256": base_sha,
        "layoutcheck_sha256": hashlib.sha256(data).hexdigest(),
        "layoutcheck_size": len(data),
        "sections": len(pe.sections),
        "new_section_va": hex(section_va),
        "new_section_vsize": hex(section_vsize),
        "new_section_raw_offset": hex(new_raw_offset),
        "size_of_headers": hex(pe.OPTIONAL_HEADER.SizeOfHeaders),
        "size_of_image": hex(pe.OPTIONAL_HEADER.SizeOfImage),
        "patch": f"{patch_before.hex()} -> {patch_after.hex()}",
        "patched_disassembly": f"{call.mnemonic} {call.op_str}",
        "hook_disassembly": hook_text,
        "virtual_overlap": False,
        "raw_overlap": False,
        "checksum_verified": True,
    }
    receipt_path.parent.mkdir(parents=True, exist_ok=True)
    receipt_path.write_text(json.dumps(receipt, indent=2) + "\n", encoding="utf-8")
    print(json.dumps(receipt, indent=2))


if __name__ == "__main__":
    main()
