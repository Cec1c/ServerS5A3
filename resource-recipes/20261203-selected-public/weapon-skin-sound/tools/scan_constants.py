from __future__ import annotations

import struct
import sys
from pathlib import Path

import pefile


def main() -> None:
    pe = pefile.PE(str(Path(sys.argv[1])), fast_load=True)
    data = Path(sys.argv[1]).read_bytes()
    base = pe.OPTIONAL_HEADER.ImageBase
    values = [int(value, 0) for value in sys.argv[2:]]
    for value in values:
        needle = struct.pack("<I", value)
        offsets = []
        cursor = 0
        while True:
            cursor = data.find(needle, cursor)
            if cursor < 0:
                break
            rva = pe.get_rva_from_offset(cursor)
            if rva is not None:
                offsets.append(base + rva)
            cursor += 1
        print(f"0x{value:08X}: " + ", ".join(f"0x{item:08X}" for item in offsets))


if __name__ == "__main__":
    main()
