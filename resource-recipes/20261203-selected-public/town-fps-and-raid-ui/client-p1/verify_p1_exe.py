"""Offline P1 acceptance. Runs against actual mapped x86 instructions, without launching DNF."""
import argparse
import ctypes as ct
from ctypes import wintypes as wt
import json
import os
from pathlib import Path
import struct
import subprocess
import sys
import tempfile
import traceback

sys.dont_write_bytecode = True
import pefile
import build_p1_exe as builder

ROOT = builder.ROOT
require = builder.require


def windows_image_probe(path, pe):
    if os.name != "nt":
        return {
            "checksum": hex(pe.OPTIONAL_HEADER.CheckSum),
            "SEC_IMAGE_NO_EXECUTE": "SKIPPED (non-Windows)",
            "stable_rva": hex(builder.STABLE_RVA),
            "stable_length": builder.STABLE_LEN,
            "stable_sha256": builder.digest(pe.get_data(builder.STABLE_RVA, builder.STABLE_LEN)),
        }
    kernel = ct.WinDLL("kernel32", use_last_error=True)
    imagehlp = ct.WinDLL("imagehlp")

    def bind(lib, name, result, *params):
        fn = getattr(lib, name)
        fn.restype, fn.argtypes = result, list(params)
        return fn

    checksum = bind(
        imagehlp, "MapFileAndCheckSumW", wt.DWORD, wt.LPCWSTR, ct.POINTER(wt.DWORD), ct.POINTER(wt.DWORD)
    )
    header, computed = wt.DWORD(), wt.DWORD()
    require(
        checksum(str(path), ct.byref(header), ct.byref(computed)) == 0
        and header.value == computed.value == pe.OPTIONAL_HEADER.CheckSum,
        "ImageHlp checksum mismatch",
    )
    create = bind(
        kernel, "CreateFileW", wt.HANDLE, wt.LPCWSTR, wt.DWORD, wt.DWORD, ct.c_void_p, wt.DWORD, wt.DWORD, wt.HANDLE
    )
    mapping = bind(
        kernel, "CreateFileMappingW", wt.HANDLE, wt.HANDLE, ct.c_void_p, wt.DWORD, wt.DWORD, wt.DWORD, wt.LPCWSTR
    )
    view = bind(kernel, "MapViewOfFile", ct.c_void_p, wt.HANDLE, wt.DWORD, wt.DWORD, wt.DWORD, ct.c_size_t)
    unmap = bind(kernel, "UnmapViewOfFile", wt.BOOL, ct.c_void_p)
    close = bind(kernel, "CloseHandle", wt.BOOL, wt.HANDLE)
    handle = create(str(path), 0x80000000, 7, None, 3, 0x80, None)
    require(handle != ct.c_void_p(-1).value, f"CreateFileW failed: {ct.get_last_error()}")
    try:
        section = mapping(handle, None, 0x11000002, 0, 0, None)
        require(section, f"SEC_IMAGE_NO_EXECUTE failed: {ct.get_last_error()}")
        try:
            address = view(section, 4, 0, 0, 0)
            require(address, f"MapViewOfFile failed: {ct.get_last_error()}")
            try:
                mapped = ct.string_at(address + builder.STABLE_RVA, builder.STABLE_LEN)
                require(
                    mapped == pe.get_data(builder.STABLE_RVA, builder.STABLE_LEN),
                    "stable bytes differ in SEC_IMAGE_NO_EXECUTE view",
                )
            finally:
                unmap(address)
        finally:
            close(section)
    finally:
        close(handle)
    return {
        "checksum": hex(computed.value),
        "SEC_IMAGE_NO_EXECUTE": "mapped and read",
        "stable_rva": hex(builder.STABLE_RVA),
        "stable_length": len(mapped),
        "stable_sha256": builder.digest(mapped),
    }


def atlas_pixel_probe(path):
    """Run the actual 16-bit outline cell's foreground-copy loop over two padded rows."""
    from unicorn import Uc, UC_ARCH_X86, UC_MODE_32
    from unicorn.x86_const import (
        UC_X86_REG_EBP,
        UC_X86_REG_EDI,
        UC_X86_REG_ECX,
        UC_X86_REG_EDX,
        UC_X86_REG_EIP,
    )

    machine = Uc(UC_ARCH_X86, UC_MODE_32)
    with pefile.PE(str(path), fast_load=True) as image:
        machine.mem_map(0x038F6000, 4096)
        machine.mem_write(0x038F6000, image.get_data(0x034F6000, 4096))
    frame, texels = 0x10000800, 0x10001000
    machine.mem_map(0x10000000, 8192)
    pitch = 19
    rows = [(0x0ABC, 0x1000, 0x7123, 0xFFFF), (0xA001, 0x3123, 0x0999, 0xE000)]
    initial = bytearray(b"\x5a" * 256)
    for y, row in enumerate(rows):
        struct.pack_into("<4H", initial, 2 * (pitch * y + 1), *row)
    expected = initial.copy()
    destination = []
    for y, row in enumerate(rows):
        outrow = []
        for x, word in enumerate(row):
            a = word >> 12
            value = 0xF000 | a * 0x111 if a else 0x5A5A
            struct.pack_into("<H", expected, 2 * ((y + 2) * pitch + 8 + x), value)
            outrow.append(hex(value))
        destination.append(outrow)
    machine.mem_write(texels, bytes(initial))
    for off, value in {
        0x18: 0,
        0x1C: 1,
        0x34: 2,
        0x38: 8,
        0x40: 4,
        0x50: 2,
        0x6C: texels,
        0x3C: pitch,
    }.items():
        machine.mem_write(frame - off, struct.pack("<I", value))
    for reg, value in [
        (UC_X86_REG_EBP, frame),
        (UC_X86_REG_EDI, 0),
        (UC_X86_REG_ECX, 2),
        (UC_X86_REG_EDX, pitch),
    ]:
        machine.reg_write(reg, value)
    machine.emu_start(0x038F6C76, 0x038F6CF5, count=3000)
    require(
        machine.reg_read(UC_X86_REG_EIP) == 0x038F6CF5 and machine.mem_read(texels, len(expected)) == expected,
        "native atlas texel conversion mismatch",
    )
    return dict(
        native_loop="038F6C76..038F6CF5",
        cpu_texels="A4R4G4B4 little-endian",
        pitch_bytes=2 * pitch,
        source_rows=[[hex(v) for v in row] for row in rows],
        expected_and_observed=destination,
        transparent_and_padding_preserved=True,
    )


def verify_images(source, output, receipt):
    base, result = source.read_bytes(), output.read_bytes()
    require(
        builder.digest(base) == receipt["input_sha256"] and builder.digest(result) == receipt["output_sha256"],
        "receipt does not match artifacts",
    )
    require(len(base) == len(result) == receipt["size"], "file size changed")
    a, b = [pefile.PE(data=x, fast_load=True) for x in (base, result)]
    require(
        a.FILE_HEADER.NumberOfSections == b.FILE_HEADER.NumberOfSections
        and b.FILE_HEADER.NumberOfSections == len(b.sections),
        "section count changed",
    )
    ds = [s for s in b.sections if s.Name.rstrip(b"\0") == b".fxstate"]
    require(len(ds) == 1 and ds[0].Misc_VirtualSize == ds[0].SizeOfRawData == 4096, "unexpected .fxstate extent")

    from p1_names_hooks import HOOKS

    spans = []

    def offset(va):
        return a.get_offset_from_rva(va - 0x400000)

    for va, expected, symbol, opcode, prefix in builder.SPRITE_HOOKS + builder.FORMAT_HOOKS + [(*h, "") for h in HOOKS]:
        pos = offset(va)
        n = len(bytes.fromhex(expected))
        pre = bytes.fromhex(prefix)
        branch = pos + len(pre)
        target = va + len(pre) + 5 + struct.unpack_from("<i", result, branch + 1)[0]
        require(
            base[pos : pos + n] == bytes.fromhex(expected)
            and result[pos:branch] == pre
            and result[branch] == opcode
            and builder.CAVE <= target < builder.CAVE + receipt["carrier_size"]
            and target == receipt["symbols"][symbol],
            "hook verification failed at " + hex(va),
        )
        spans.append((pos, pos + n))
    start = offset(builder.CAVE)
    size = receipt["carrier_size"]
    require(
        0 < size <= builder.CAPACITY and builder.digest(result[start : start + size]) == receipt["carrier_sha256"],
        "carrier digest",
    )
    chk = b.OPTIONAL_HEADER.get_field_absolute_offset("CheckSum")
    vs = ds[0].get_file_offset() + 8
    spans.extend([(start, start + size), (chk, chk + 4), (vs, vs + 4)])
    end = 0
    for lo, hi in sorted(spans):
        require(
            end <= lo and memoryview(base)[end:lo] == memoryview(result)[end:lo],
            f"unexpected modification outside authorized edits before {lo:#x}",
        )
        end = hi
    require(memoryview(base)[end:] == memoryview(result)[end:], "unexpected trailing modification")
    for lo, n in [(0x072E9000, 0x3000), (0x072FCF00, 96), (0x072FCF60, 96)]:
        require(a.get_data(lo - 0x400000, n) == b.get_data(lo - 0x400000, n), "reserved region changed")
    for va, target in [(0x387EE05, 0x6EC9190), (0x387EFA8, 0x6EC91C0), (0x387D180, 0x6EC9100)]:
        op, rel = struct.unpack("<Bi", b.get_data(va - 0x400000, 5))
        require(op == 0xE9 and va + 5 + rel == target, "native reset detour changed")
    source_probe = windows_image_probe(source, a)
    result_probe = windows_image_probe(output, b)
    require(
        source_probe["stable_sha256"] == result_probe["stable_sha256"] == builder.STABLE_HASH,
        "StableMemoryRegions[0] bytes differ",
    )
    return dict(
        input=source_probe,
        output=result_probe,
        all_other_bytes_equal=True,
        hook_count=len(spans) - 3,
        sections=len(b.sections),
        file_length=len(result),
    )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--input", required=True, type=Path, help="Input baseline EXE")
    parser.add_argument("--candidate", required=True, type=Path, help="Candidate P1 EXE to verify")
    parser.add_argument("--build-receipt", required=True, type=Path, help="build_p1_exe.py receipt JSON")
    parser.add_argument("--report", required=True, type=Path, help="Output verification report JSON")
    parser.add_argument("--reference", type=Path, default=None, help="Optional reference imefix EXE for differential suites")
    parser.add_argument("--stack-on", type=Path, default=None, help="Optional independent P0 image to test P0->P1 stacking")
    parser.add_argument("--msvc-dir", type=Path, default=None, help="Optional MSVC toolset directory")
    parser.add_argument("--ucrt-include", type=Path, default=None, help="Optional Windows SDK ucrt include directory")
    args = parser.parse_args()

    source = args.input.resolve(strict=True)
    output = args.candidate.resolve(strict=True)
    build_rcpt_path = args.build_receipt.resolve(strict=True)
    report_path = args.report.resolve()
    ref_exe = args.reference.resolve(strict=True) if args.reference else source

    report = dict(passed=False, input=source.name, output=output.name, checks={})
    checks = report["checks"]
    try:
        require(sys.flags.optimize == 0, "run without -O to keep all test assertions")
        receipt = json.loads(build_rcpt_path.read_text(encoding="utf-8-sig"))
        checks["image"] = verify_images(source, output, receipt)
        checks["native_atlas"] = atlas_pixel_probe(output)
        require(checks["native_atlas"] == atlas_pixel_probe(source), "native atlas loop differs")
        with tempfile.TemporaryDirectory(prefix="p1-verify-") as tmp:
            scratch = Path(tmp)
            runs = []
            for i in range(2):
                work = scratch / str(i)
                work.mkdir()
                rebuilt = builder.build(
                    source,
                    work / "rebuilt.exe",
                    work,
                    reference=args.reference,
                    msvc_dir=args.msvc_dir,
                    ucrt_inc=args.ucrt_include,
                )
                runs.append(rebuilt["output_sha256"])
                require(runs[-1] == receipt["output_sha256"], "independent rebuild differs")
            checks["independent_rebuild_sha256"] = runs

        import verify_sprites
        checks["sprites"] = verify_sprites.run(ref_exe, output)
        import verify_format
        checks["format"] = verify_format.run(ref_exe, output)
        import verify_names
        checks["nameplates"] = verify_names.run(ref_exe, output)
        require(
            all(checks[k].get("ok") is True for k in ("sprites", "nameplates", "format")),
            "Unicorn regression failed; see report",
        )
        if args.stack_on:
            p0 = args.stack_on.resolve(strict=True)
            with tempfile.TemporaryDirectory(prefix="p1-stack-") as tmp:
                combined = Path(tmp) / "DNF.combined.exe"
                combined_rcpt = Path(tmp) / "DNF.combined.json"
                cmd = [
                    sys.executable,
                    "-B",
                    str(ROOT / "build_p1_exe.py"),
                    "--input",
                    str(p0),
                    "--output",
                    str(combined),
                    "--receipt",
                    str(combined_rcpt),
                    "--reference",
                    str(ref_exe),
                ]
                if args.msvc_dir:
                    cmd.extend(["--msvc-dir", str(args.msvc_dir)])
                if args.ucrt_include:
                    cmd.extend(["--ucrt-include", str(args.ucrt_include)])
                subprocess.run(cmd, check=True, cwd=ROOT)
                overlay = json.loads(combined_rcpt.read_text(encoding="utf-8"))
                checks["stack"] = dict(
                    input_sha256=overlay["input_sha256"],
                    combined_sha256=overlay["output_sha256"],
                    image=verify_images(p0, combined, overlay),
                )
                require(overlay["carrier_sha256"] == receipt["carrier_sha256"], "overlay carrier differs")
                checks["stack"]["sprites"] = verify_sprites.run(ref_exe, combined)
                checks["stack"]["format"] = verify_format.run(ref_exe, combined)
                checks["stack"]["nameplates"] = verify_names.run(ref_exe, combined)
                require(
                    all(checks["stack"][k].get("ok") is True for k in ("sprites", "nameplates", "format")),
                    "combined-image Unicorn regression failed",
                )
        report["passed"] = True
    except Exception:
        report["error"] = traceback.format_exc()
        raise
    finally:
        report_path.parent.mkdir(parents=True, exist_ok=True)
        with tempfile.NamedTemporaryFile(mode="w", encoding="utf-8", dir=report_path.parent, delete=False) as out:
            json.dump(report, out, ensure_ascii=False, indent=2)
            out.write("\n")
        os.replace(out.name, report_path)
    print("PASS", receipt["output_sha256"])


if __name__ == "__main__":
    main()
