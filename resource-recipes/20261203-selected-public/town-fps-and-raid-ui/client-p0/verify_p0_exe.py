"""Verify the actual P0 image with Windows image mapping and x86 machine-code replay."""
import argparse
import contextlib
import ctypes
from ctypes import wintypes as w
import hashlib
import importlib.util
import io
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
from capstone import Cs, CS_ARCH_X86, CS_MODE_32
import build_p0_exe as builder

ROOT = builder.ROOT
require = builder.require


def load(path):
    spec = importlib.util.spec_from_file_location(path.stem, path)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def file_sha(path):
    h = hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def reproducible(base, candidate, receipt, reference=None, msvc_dir=None, ucrt_inc=None):
    hashes = []
    with tempfile.TemporaryDirectory(prefix=".p0-verify-") as name:
        for i in range(2):
            folder = Path(name) / str(i)
            folder.mkdir()
            out = folder / "candidate.exe"
            rebuilt = builder.build(
                base,
                out,
                folder / "receipt.json",
                reference_path=reference,
                msvc_dir=msvc_dir,
                ucrt_inc=ucrt_inc,
            )
            hashes.append(file_sha(out))
            for field in ("base_sha256", "edits", "symbols", "carrier_size", "source_sha256"):
                require(rebuilt[field] == receipt[field], f"Build {i+1} differs in {field}")
    require(hashes[0] == hashes[1] == file_sha(candidate), "Independent builds differ from supplied file")
    return {"rebuild_sha256": hashes, "candidate_sha256": hashes[0]}


def layered_input(base, reference=None, msvc_dir=None, ucrt_inc=None):
    markers = {builder.CAVE_END: b"P1-RX-probe", builder.STATE_END: b"P1-RW-probe"}
    with tempfile.TemporaryDirectory(prefix=".p0-layer-") as name:
        src, dst, rcpt = (Path(name) / n for n in ("layer.exe", "combined.exe", "build_receipt.json"))
        raw = bytearray(base.read_bytes())
        with pefile.PE(data=bytes(raw), fast_load=True) as pe:
            offsets = {pe.get_offset_from_rva(va - 0x400000): data for va, data in markers.items()}
            for off, data in offsets.items():
                raw[off : off + len(data)] = data
            fx = pe.get_section_by_rva(builder.STATE - 0x400000)
            struct.pack_into("<I", raw, fx.get_file_offset() + 8, 0x1000)
            struct.pack_into("<I", raw, pe.OPTIONAL_HEADER.get_field_absolute_offset("CheckSum"), builder.checksum(raw))
        src.write_bytes(raw)
        del raw
        cmd = [
            sys.executable,
            "-B",
            str(ROOT / "build_p0_exe.py"),
            "--input",
            str(src),
            "--output",
            str(dst),
            "--receipt",
            str(rcpt),
            "--reference",
            str(reference or base),
        ]
        if msvc_dir:
            cmd.extend(["--msvc-dir", str(msvc_dir)])
        if ucrt_inc:
            cmd.extend(["--ucrt-include", str(ucrt_inc)])
        subprocess.run(cmd, cwd=ROOT, check=True)
        receipt = json.loads(rcpt.read_bytes())
        pe_contract(src, dst, receipt)
        with dst.open("rb") as f:
            for off, data in offsets.items():
                f.seek(off)
                require(f.read(len(data)) == data, "P1 boundary marker lost")
        return {
            "probe": "synthetic neighboring RX and RW changes",
            "preserved_vas": list(map(hex, markers)),
            "input_sha256": file_sha(src),
            "output_sha256": file_sha(dst),
        }


def map_readback(path, expected):
    if os.name != "nt":
        return 0
    import msvcrt

    k = ctypes.WinDLL("kernel32", use_last_error=True)
    k.CreateFileMappingW.argtypes = (w.HANDLE, ctypes.c_void_p, w.DWORD, w.DWORD, w.DWORD, w.LPCWSTR)
    k.CreateFileMappingW.restype = w.HANDLE
    k.MapViewOfFile.argtypes = (w.HANDLE, w.DWORD, w.DWORD, w.DWORD, ctypes.c_size_t)
    k.MapViewOfFile.restype = ctypes.c_void_p
    k.CloseHandle.argtypes = (w.HANDLE,)
    k.UnmapViewOfFile.argtypes = (ctypes.c_void_p,)
    with path.open("rb") as f:
        h = k.CreateFileMappingW(msvcrt.get_osfhandle(f.fileno()), None, 0x11000002, 0, 0, None)
        if not h:
            raise ctypes.WinError(ctypes.get_last_error())
        try:
            view = k.MapViewOfFile(h, 4, 0, 0, 0)
            if not view:
                raise ctypes.WinError(ctypes.get_last_error())
            try:
                for rva, data in expected.items():
                    require(ctypes.string_at(view + rva, len(data)) == data, f"Image mapping mismatch at RVA {rva:#x}")
            finally:
                k.UnmapViewOfFile(view)
        finally:
            k.CloseHandle(h)
    return len(expected)


def pe_contract(base, path, receipt):
    from crowd_hooks import HOOKS as crowd

    old, new = base.read_bytes(), path.read_bytes()
    require(len(old) == len(new) == receipt["output_size"], "File size changed")
    with pefile.PE(data=old, fast_load=True) as orig, pefile.PE(data=new, fast_load=True) as pe:
        require(builder.layout(orig) == builder.layout(pe), "PE sections changed")
        ib = pe.OPTIONAL_HEADER.ImageBase
        allowed = {}
        expected_view = {}

        def region(va, n):
            off = pe.get_offset_from_rva(va - ib)
            return new[off : off + n]

        def allow(va, n):
            allowed[pe.get_offset_from_rva(va - ib)] = n
            expected_view[va - ib] = region(va, n)

        csize = receipt["carrier_size"]
        require(0 < csize <= builder.CAVE_END - builder.CAVE, "RX bound")
        allow(builder.CAVE, csize)
        require(not any(region(builder.STATE, builder.STATE_END - builder.STATE)), "RW root not zero-initialized")
        expected_view[builder.STATE - ib] = bytes(builder.STATE_END - builder.STATE)
        decoder = Cs(CS_ARCH_X86, CS_MODE_32)
        for label, va, preimage, kind, symbol in crowd:
            pre = bytes.fromhex(preimage)
            allow(va, len(pre))
            data = region(va, len(pre))
            target = int(receipt["symbols"][symbol], 16)
            require(builder.CAVE <= target < builder.CAVE + csize, f"{label}: hook target outside carrier")
            if kind == "ptr":
                require(data == struct.pack("<I", target), f"{label}: vtable target")
            else:
                instructions = list(decoder.disasm(pre, va))
                require(
                    sum(ins.size for ins in instructions) == len(pre),
                    f"{label}: original instruction split by hook",
                )
                require(
                    data[0] == {"jmp": 0xE9, "call": 0xE8}[kind]
                    and va + 5 + struct.unpack_from("<i", data, 1)[0] == target
                    and data[5:] == b"\x90" * (len(data) - 5),
                    f"{label}: control flow",
                )
        state_sec = pe.get_section_by_rva(builder.STATE - ib)
        require(state_sec.Misc_VirtualSize == 0x1000, "RW page not covered")
        allowed[state_sec.get_file_offset() + 8] = 4
        allowed[pe.OPTIONAL_HEADER.get_field_absolute_offset("CheckSum")] = 4
        before, after = memoryview(old), memoryview(new)
        pos = 0
        for off, n in sorted(allowed.items()):
            require(pos <= off and before[pos:off] == after[pos:off], f"Unlisted change before {off:#x}")
            pos = off + n
        require(before[pos:] == after[pos:], "Unlisted change after final edit")
        stable = region(builder.STABLE, builder.STABLE_SIZE)
        require(
            builder.digest(stable) == "c69fe62c6a9866b38d4dcb728403a89a13dcce75a52b255a1d287522f39273b2"
            and stable == orig.get_data(builder.STABLE - ib, len(stable)),
            "StableMemoryRegions[0] changed",
        )
        expected_view[builder.STABLE - ib] = stable
        if os.name == "nt":
            fn = ctypes.WinDLL("imagehlp").MapFileAndCheckSumW
            fn.argtypes = (w.LPCWSTR, ctypes.POINTER(w.DWORD), ctypes.POINTER(w.DWORD))
            fn.restype = w.DWORD
            hdr, chk = w.DWORD(), w.DWORD()
            require(fn(str(path), ctypes.byref(hdr), ctypes.byref(chk)) == 0, "MapFileAndCheckSumW failed")
            require(hdr.value == chk.value == pe.OPTIONAL_HEADER.CheckSum, "PE checksum disagreement")
            chk_val = chk.value
            chk_api = "ImageHlp!MapFileAndCheckSumW"
        else:
            chk_val = pe.generate_checksum()
            require(chk_val == pe.OPTIONAL_HEADER.CheckSum, "PE checksum disagreement")
            chk_api = "pefile.generate_checksum"
        return dict(
            file_size=len(new),
            sections=len(pe.sections),
            checksum=hex(chk_val),
            checksum_api=chk_api,
            stable_sha256=builder.digest(stable),
            mapping="SEC_IMAGE_NO_EXECUTE" if os.name == "nt" else "SKIPPED",
            mapped_ranges=map_readback(path, expected_view),
            rx_used=csize,
            rx_capacity=builder.CAVE_END - builder.CAVE,
            root_bytes=96,
            hook_sites=len(crowd),
            unlisted_differences=0,
        )


def actual_layer(layer, reference, msvc_dir=None, ucrt_inc=None):
    layer_sha = file_sha(layer)
    with tempfile.TemporaryDirectory(prefix=".p0-stack-") as name:
        combined = Path(name) / "combined.exe"
        receipt = builder.build(
            layer,
            combined,
            combined.with_suffix(".json"),
            reference_path=reference,
            msvc_dir=msvc_dir,
            ucrt_inc=ucrt_inc,
        )
        contract = pe_contract(layer, combined, receipt)
        crowd = load(ROOT / "test_p0_crowd.py").run(combined, receipt, base_path=reference)
        out = dict(
            layer_exe=layer.name,
            layer_sha256=layer_sha,
            combined_sha256=file_sha(combined),
            pe_contract=contract,
            crowd_differential_cases=crowd["case_count"],
        )
        require(file_sha(layer) == receipt["base_sha256"] == layer_sha, "Layer changed during replay")
        return out


def ime_regression(verifier_path, candidate_path, imefix_receipt_path):
    mod = load(verifier_path)
    rcpt = json.loads(imefix_receipt_path.read_text(encoding="utf-8"))
    with contextlib.redirect_stdout(io.StringIO()) as stream:
        mod.verify_static(candidate_path, rcpt)
        mod.run_unicorn_tests(candidate_path, rcpt)
    lines = stream.getvalue().splitlines()
    require(
        sum(x.startswith("[STATIC OK]") for x in lines) == 4
        and sum(x.startswith("[UNICORN OK]") for x in lines) == 5,
        "IME tests missing",
    )
    return lines


def verify(
    base,
    path,
    build_path,
    verify_path,
    reference=None,
    layer=None,
    imefix_verifier=None,
    imefix_receipt=None,
    msvc_dir=None,
    ucrt_inc=None,
):
    require(__debug__, "Run Python without -O; tests use assert")
    ref_base = reference or base
    receipt = json.loads(build_path.read_text(encoding="utf-8"))
    source_hash, candidate_hash = file_sha(base), file_sha(path)
    require(
        receipt["output_sha256"] == candidate_hash and receipt["base_sha256"] == source_hash,
        "Build receipt does not describe current files",
    )
    scripts = [ROOT / name for name in ("verify_p0_exe.py", "test_p0_crowd.py")]
    if imefix_verifier is not None:
        scripts.append(imefix_verifier)

    def verifier_hashes():
        return {script.name: file_sha(script) for script in scripts}

    results = dict(
        status="RUNNING",
        base=base.name,
        base_sha256=source_hash,
        candidate=path.name,
        candidate_sha256=candidate_hash,
        verifier_sha256=verifier_hashes(),
        checks={},
    )

    def save():
        verify_path.parent.mkdir(parents=True, exist_ok=True)
        with tempfile.NamedTemporaryFile("w", dir=verify_path.parent, delete=False, encoding="utf-8") as f:
            json.dump(results, f, indent=2, ensure_ascii=False)
            f.write("\n")
        os.replace(f.name, verify_path)

    save()
    stages = [
        ("reproducible", lambda: reproducible(base, path, receipt, ref_base, msvc_dir, ucrt_inc)),
        ("pe_contract", lambda: pe_contract(base, path, receipt)),
        ("layered_input", lambda: layered_input(base, ref_base, msvc_dir, ucrt_inc)),
        ("p0_b", lambda: load(ROOT / "test_p0_crowd.py").run(path, receipt, base_path=ref_base)),
    ]
    if imefix_verifier is not None and imefix_receipt is not None:
        stages.append(("imefix", lambda: ime_regression(imefix_verifier, path, imefix_receipt)))
    if layer is not None:
        stages.append(("actual_layer", lambda: actual_layer(layer, ref_base, msvc_dir, ucrt_inc)))

    failures = []
    for name, fn in stages:
        try:
            evidence = fn()
            require(bool(evidence), f"{name}: empty evidence")
            results["checks"][name] = {"status": "PASS", "evidence": evidence}
            print(f"PASS {name}", flush=True)
        except Exception:
            failures.append(name)
            results["checks"][name] = {"status": "FAIL", "error": traceback.format_exc()}
            print(f"FAIL {name}\n{traceback.format_exc()}", flush=True)
        save()
    require(source_hash == file_sha(base) and candidate_hash == file_sha(path), "Concurrent modification")
    require(
        builder.source_digests() == receipt["source_sha256"]
        and verifier_hashes() == results["verifier_sha256"],
        "Source changed while verifying",
    )
    results["status"] = "FAIL" if failures else "PASS"
    save()
    if failures:
        raise SystemExit("Failed: " + ", ".join(failures))
    return results


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--input", required=True, type=Path, help="Input baseline EXE")
    p.add_argument("--candidate", required=True, type=Path, help="Candidate P0 EXE to verify")
    p.add_argument("--build-receipt", required=True, type=Path, help="build_p0_exe.py receipt JSON")
    p.add_argument("--report", required=True, type=Path, help="Output verification report JSON")
    p.add_argument("--reference", type=Path, default=None, help="Optional reference imefix EXE")
    p.add_argument("--check-layer", type=Path, default=None, help="Optional sibling candidate EXE for layering replay")
    p.add_argument("--imefix-verifier", type=Path, default=None, help="Optional imefix/verify_imefix_exe.py path")
    p.add_argument("--imefix-receipt", type=Path, default=None, help="Optional imefix build_receipt.json path")
    p.add_argument("--msvc-dir", type=Path, default=None, help="Optional MSVC toolset directory")
    p.add_argument("--ucrt-include", type=Path, default=None, help="Optional Windows SDK ucrt include directory")
    args = p.parse_args()
    verify(
        args.input.resolve(strict=True),
        args.candidate.resolve(strict=True),
        args.build_receipt.resolve(strict=True),
        args.report.resolve(),
        reference=args.reference.resolve(strict=True) if args.reference else None,
        layer=args.check_layer.resolve(strict=True) if args.check_layer else None,
        imefix_verifier=args.imefix_verifier.resolve(strict=True) if args.imefix_verifier else None,
        imefix_receipt=args.imefix_receipt.resolve(strict=True) if args.imefix_receipt else None,
        msvc_dir=args.msvc_dir,
        ucrt_inc=args.ucrt_include,
    )
