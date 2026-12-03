from __future__ import annotations

import argparse
from pathlib import Path

import pefile
from capstone import CS_ARCH_X86, CS_MODE_32, Cs


IMAGE_BASE = 0x00400000


def va_to_offset(pe: pefile.PE, va: int) -> int:
    rva = va - pe.OPTIONAL_HEADER.ImageBase
    return pe.get_offset_from_rva(rva)


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("exe", type=Path)
    parser.add_argument("start", type=lambda value: int(value, 0))
    parser.add_argument("--length", type=lambda value: int(value, 0), default=0x100)
    parser.add_argument("--count", type=int, default=200)
    args = parser.parse_args()

    data = args.exe.read_bytes()
    pe = pefile.PE(data=data, fast_load=True)
    offset = va_to_offset(pe, args.start)
    disassembler = Cs(CS_ARCH_X86, CS_MODE_32)
    disassembler.detail = True

    for insn in disassembler.disasm(data[offset : offset + args.length], args.start):
        args.count -= 1
        detail = ""
        if insn.mnemonic in {"call", "jmp"} and insn.operands and insn.operands[0].type == 2:
            detail = f"  -> 0x{insn.operands[0].imm:08X}"
        print(f"0x{insn.address:08X}: {insn.bytes.hex(' '):<32} {insn.mnemonic:<8} {insn.op_str}{detail}")
        if args.count <= 0:
            break


if __name__ == "__main__":
    main()
