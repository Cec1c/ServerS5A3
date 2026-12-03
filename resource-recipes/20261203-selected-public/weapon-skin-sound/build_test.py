from __future__ import annotations

import argparse
import ctypes
import os
import subprocess
import tempfile
from pathlib import Path


ROOT = Path(__file__).resolve().parent
DEFAULT_SOURCE = ROOT / "test" / "branch_harness.cpp"


def short_path(path: Path) -> str:
    buffer = ctypes.create_unicode_buffer(32768)
    if not ctypes.windll.kernel32.GetShortPathNameW(str(path), buffer, len(buffer)):
        raise RuntimeError(f"Cannot shorten {path}")
    return buffer.value


def main() -> None:
    parser = argparse.ArgumentParser(description="Compile the x86 branch test harness for .wasnd.")
    parser.add_argument(
        "--vcvars",
        required=True,
        type=Path,
        help="Path to MSVC vcvarsall.bat (e.g. .../VC/Auxiliary/Build/vcvarsall.bat)",
    )
    parser.add_argument(
        "--output",
        required=True,
        type=Path,
        help="Output path for compiled branch_harness.exe",
    )
    parser.add_argument(
        "--source",
        type=Path,
        default=DEFAULT_SOURCE,
        help="Path to branch_harness.cpp",
    )
    parser.add_argument(
        "--vcvars-ver",
        default="",
        help="Optional MSVC toolset version passed to -vcvars_ver (e.g. 14.44)",
    )
    args = parser.parse_args()

    vcvars_path = args.vcvars.resolve(strict=True)
    source_path = args.source.resolve(strict=True)
    out_exe = args.output.resolve()
    out_exe.parent.mkdir(parents=True, exist_ok=True)

    with tempfile.TemporaryDirectory(prefix="wasnd-test-") as tmp_name:
        tmp_dir = Path(tmp_name)
        environment = dict(os.environ)
        environment["TEMP"] = str(tmp_dir)
        environment["TMP"] = str(tmp_dir)
        environment["PYTHONDONTWRITEBYTECODE"] = "1"

        vcvars = short_path(vcvars_path)
        ver_arg = f" -vcvars_ver={args.vcvars_ver}" if args.vcvars_ver else ""
        dump = subprocess.check_output(
            ["cmd.exe", "/d", "/u", "/c", f"call {vcvars} x86{ver_arg} >nul && set"],
            cwd=tmp_dir,
            env=environment,
        )
        vc_environment = dict(
            line.split("=", 1)
            for line in dump.decode("utf-16le").splitlines()
            if "=" in line and not line.startswith("=")
        )
        vc_environment["TEMP"] = str(tmp_dir)
        vc_environment["TMP"] = str(tmp_dir)

        cl = Path(vc_environment["VCToolsInstallDir"]) / "bin" / "Hostx64" / "x86" / "cl.exe"
        if not cl.is_file():
            cl = Path(vc_environment["VCToolsInstallDir"]) / "bin" / "Hostx86" / "x86" / "cl.exe"

        obj_path = tmp_dir / "branch_harness.obj"
        result = subprocess.run(
            [
                str(cl),
                "/nologo",
                "/O2",
                "/EHsc",
                "/MT",
                "/std:c++17",
                "/GS-",
                f"/Fe:{out_exe}",
                f"/Fo:{obj_path}",
                str(source_path),
                "/link",
                "/MACHINE:X86",
                "/SUBSYSTEM:CONSOLE",
                "/DYNAMICBASE:NO",
                "/NXCOMPAT:NO",
                "kernel32.lib",
            ],
            cwd=tmp_dir,
            env=vc_environment,
            capture_output=True,
            text=True,
        )
        if result.stdout:
            print(result.stdout, end="")
        if result.stderr:
            print(result.stderr, end="")
        result.check_returncode()


if __name__ == "__main__":
    main()
