from __future__ import annotations

import argparse
from pathlib import Path

from capstone import CS_ARCH_X86, CS_MODE_32, Cs


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("file", type=Path)
    parser.add_argument("base", type=lambda value: int(value, 0))
    parser.add_argument("--length", type=lambda value: int(value, 0))
    args = parser.parse_args()
    data = args.file.read_bytes()
    if args.length is not None:
        data = data[: args.length]
    disassembler = Cs(CS_ARCH_X86, CS_MODE_32)
    disassembler.detail = True
    for insn in disassembler.disasm(data, args.base):
        suffix = ""
        if insn.mnemonic in {"call", "jmp"} and insn.operands and insn.operands[0].type == 2:
            suffix = f"  -> 0x{insn.operands[0].imm:08X}"
        print(f"0x{insn.address:08X}: {insn.bytes.hex(' '):<31} {insn.mnemonic:<8} {insn.op_str}{suffix}")


if __name__ == "__main__":
    main()
