"""Check V220 window messages and native notice delivery offline with Unicorn."""
import argparse
import json
from pathlib import Path
import struct
import sys

from unicorn import Uc, UC_ARCH_X86, UC_MODE_32
from unicorn.x86_const import UC_X86_REG_EAX, UC_X86_REG_EFLAGS, UC_X86_REG_ESP

import v220_contributions as fix

sys.path.insert(0, str(Path(__file__).resolve().parent / "r195-receivers"))
from verify_receivers import layout, native, offset


def check_rank(data, changed):
    _, _, _, sections = layout(data)
    cpu = Uc(UC_ARCH_X86, UC_MODE_32)
    cpu.mem_map(0x10000, 0x2000)
    mapped = set()
    count = 0
    for va, op, old, new in fix.RANK_SITES:
        expected = new if changed else old
        start = offset(sections, va)
        code = data[start:start + 5]
        page = va & ~4095
        if page not in mapped:
            cpu.mem_map(page, 4096)
            mapped.add(page)
        cpu.mem_write(va, code)
        if op == 0x3D:
            for value in (200, 201, 300, 301):
                cpu.reg_write(UC_X86_REG_EAX, value)
                cpu.emu_start(va, va + 5, count=1)
                assert bool(cpu.reg_read(UC_X86_REG_EFLAGS) & 64) == (value == expected)
                count += 1
        else:
            cpu.reg_write(UC_X86_REG_ESP, 0x11000)
            cpu.emu_start(va, va + 5, count=1)
            assert cpu.reg_read(UC_X86_REG_ESP) == 0x10FFC
            assert struct.unpack("<I", cpu.mem_read(0x10FFC, 4))[0] == expected
            count += 1
    return count


def verify(source, candidate, notice, *, rank=False):
    if not __debug__:
        raise RuntimeError("verification requires assertions")
    rebuilt, receipt = fix.build(source, rank=rank, notice=notice)
    assert candidate == rebuilt, "candidate differs from requested build"
    receipt["window_checks"] = check_rank(source, False) + check_rank(candidate, rank)
    ops = [103, 511, 512, 515, 516, *range(518, 527), *range(576, 581), *range(588, 592),
           625, 626, 627, 855, 1278, 1367, 1496]
    before = native(source, [0, 1], ops, max_steps=8192)
    after = native(candidate, [0, 1], ops, max_steps=8192)
    assert len(before) == len(after) == 2 * len(ops)
    assert before[ops.index(626)] == 0 and after[ops.index(626)] == int(notice)
    assert [i for i in range(len(after)) if before[i] != after[i]] == ([ops.index(626)] if notice else [])
    assert after[ops.index(511)] == after[len(ops) + ops.index(1496)] == 1
    receipt["receiver_pairs"] = len(after)
    return receipt


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--input", type=Path, required=True)
    parser.add_argument("--candidate", type=Path, required=True)
    parser.add_argument("--rank", action="store_true")
    parser.add_argument("--notice", action="store_true")
    args = parser.parse_args()
    print(json.dumps(verify(args.input.read_bytes(), args.candidate.read_bytes(), args.notice, rank=args.rank), indent=2))
