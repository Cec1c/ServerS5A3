from __future__ import annotations

import argparse
from pathlib import Path

import pefile


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("exe", type=Path)
    args = parser.parse_args()
    pe = pefile.PE(str(args.exe))
    for entry in pe.DIRECTORY_ENTRY_IMPORT:
        print(entry.dll.decode("ascii", "replace"))
        for symbol in entry.imports:
            name = symbol.name.decode("ascii", "replace") if symbol.name else f"ordinal {symbol.ordinal}"
            print(f"  0x{symbol.address:08X} {name}")


if __name__ == "__main__":
    main()
