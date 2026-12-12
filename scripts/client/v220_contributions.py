"""Offline V220 candidates from duduqingrangyirang's #109 and #108."""
import argparse
import json
from pathlib import Path
import struct

if __package__:
    from . import patch_receivers_v128 as pe
else:
    import patch_receivers_v128 as pe


INPUTS = {
    "26026e2baf73523c328deb65b117324892d322ee3ae0d5dd35486fe7c9fd9897": ("PackA", 113922048),
    "b8175d322d32afea8544b10e52dd2fde1a275ffea73494b4b1eaf66b1af7ad00": ("PackB", 114200576),
}

# Battle pass compare/send pairs in .bp0. Keep the rank window on 200/201.
RANK_SITES = (
    (0x06F15BE2, 0x3D, 201, 301),
    (0x06F15C41, 0x3D, 200, 300),
    (0x06F16531, 0x68, 201, 301),
    (0x06F18E89, 0x68, 200, 300),
)

NOTICE = 626
CALL_VA = 0x02523A13
PREVIOUS_GATE = 0x07112840  # V220 upgrade room, then V219 fame
HELPER_VA = 0x07112900
REGISTRATION_VA = 0x0203261D
REGISTRATION = bytes.fromhex('6a0068d0e9000268720200008bcee8701c4f00')


def relative_call(target):
    return b'\xe8' + struct.pack('<i', target - (CALL_VA + 5))


def helper():
    # 仅通知类的 626 直接放行。其余输入尾调用原接收链，保持现有分类、位图及栈约定。
    code = bytearray()
    for check in (bytes.fromhex('803f00'), bytes.fromhex('0fb74424043d') + struct.pack('<I', NOTICE)):
        code.extend(check)
        code.extend(b'\x0f\x85')
        code.extend(struct.pack('<i', PREVIOUS_GATE - (HELPER_VA + len(code) + 4)))
    code.extend(bytes.fromhex('b801000000c20400'))
    return bytes(code)


def build(data, *, rank=False, notice=False):
    if not (rank or notice):
        raise ValueError("select --rank and/or --notice")
    sha = pe.sha(data)
    if sha not in INPUTS or len(data) != INPUTS[sha][1]:
        raise ValueError("expected original V220 Pack A or Pack B")
    opt, sections = pe.headers(data)
    if any(struct.unpack_from("<II", data, opt + 128)):
        raise ValueError("unexpected certificate table")
    table = opt + struct.unpack_from("<H", data, opt - 4)[0]
    out = bytearray(data)
    ranges = []

    def edit(va, before, after, section=None):
        size = len(before)
        off = pe.offset(sections, va, size)
        if section:
            headers = [table + i * 40 for i, (addr, length, _) in enumerate(sections)
                       if addr <= va and va + size <= addr + length]
            if len(headers) != 1:
                raise ValueError("missing or ambiguous section")
            hdr = headers[0]
            vsize, rva = struct.unpack_from("<II", data, hdr + 8)
            if (data[hdr:hdr+8].rstrip(bytes(1)) != section or
                    va + size > pe.IMAGE_BASE + rva + vsize or
                    not struct.unpack_from("<I", data, hdr + 36)[0] & 0x20000000):
                raise ValueError(f"unexpected executable section at {va:#x}")
        if len(after) != size or data[off:off+size] != before:
            raise ValueError(f"unexpected input at {va:#x}")
        out[off:off+size] = after
        ranges.append((off, off + size))

    if rank:
        for va, op, old, new in RANK_SITES:
            edit(va, struct.pack("<BI", op, old), struct.pack("<BI", op, new), b".bp0")
    if notice:
        start = pe.offset(sections, REGISTRATION_VA, len(REGISTRATION))
        if data[start:start+len(REGISTRATION)] != REGISTRATION:
            raise ValueError("missing original 626 handler")
        code = helper()
        edit(HELPER_VA, bytes(len(code)), code, b".rack")
        edit(CALL_VA, relative_call(PREVIOUS_GATE), relative_call(HELPER_VA))

    struct.pack_into("<I", out, opt + 64, pe.checksum(out, opt + 64))
    ranges.append((opt + 64, opt + 68))
    cursor = 0
    for lo, hi in sorted(ranges):
        if cursor > lo or data[cursor:lo] != out[cursor:lo]:
            raise ValueError("unexpected or overlapping edit")
        cursor = hi
    if data[cursor:] != out[cursor:] or len(data) != len(out):
        raise ValueError("unexpected file tail or size")
    return bytes(out), dict(pack=INPUTS[sha][0], input_sha256=sha, output_sha256=pe.sha(out),
                            rank=rank, notice=notice, allowed_ranges=sorted(ranges), size=len(out))


def write_new(target, data):
    with target.open("xb") as stream:
        stream.write(data)
    if pe.sha(target.read_bytes()) != pe.sha(data):
        raise ValueError("candidate readback failed")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--input", required=True, type=Path)
    parser.add_argument("--output", type=Path, help="new file only, omit for in-memory verification")
    parser.add_argument("--rank", action="store_true", help="separate battle pass window notifications")
    parser.add_argument("--notice", action="store_true", help="support native raid clear notice 626")
    args = parser.parse_args()
    try:
        candidate, receipt = build(args.input.read_bytes(), rank=args.rank, notice=args.notice)
        if args.output is not None:
            write_new(args.output, candidate)
        print(json.dumps(receipt, indent=2))
    except (ValueError, OSError) as err:
        parser.exit(1, f"{err}\n")
