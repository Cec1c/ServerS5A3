from __future__ import annotations

import argparse
from pathlib import Path

import pefile


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("exe", type=Path)
    args = parser.parse_args()
    pe = pefile.PE(str(args.exe), fast_load=True)
    image_base = pe.OPTIONAL_HEADER.ImageBase
    print(
        f"ImageBase=0x{image_base:08X} SectionAlignment=0x{pe.OPTIONAL_HEADER.SectionAlignment:X} "
        f"FileAlignment=0x{pe.OPTIONAL_HEADER.FileAlignment:X} SizeOfImage=0x{pe.OPTIONAL_HEADER.SizeOfImage:X}"
    )
    for section in pe.sections:
        name = section.Name.rstrip(b"\0").decode("ascii", "replace")
        print(
            f"{name:10} VA=0x{image_base + section.VirtualAddress:08X} "
            f"VSize=0x{section.Misc_VirtualSize:08X} RawOffset=0x{section.PointerToRawData:08X} "
            f"RawSize=0x{section.SizeOfRawData:08X} Characteristics=0x{section.Characteristics:08X}"
        )


if __name__ == "__main__":
    main()
