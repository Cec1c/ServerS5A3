#!/usr/bin/env python3
"""
最小静态扩展：在 DNF.exe 收包白名单位图（0x06e92300）中放行 S2C NOTI 633 (0x0279) 与 NOTI 634 (0x027a)。

根因：
- 安徒恩/卢克攻坚队状况表小队列表 UI（0x0188c8eb / 0x0188e430 / 0x0132eb11）完全依赖
  g_RaidManager->m_partyStatus（[g_RaidManager + 0x168]），由 S2C Class-0 NOTI 634 (0x027a -> 0x02001b40) 写入；
- 攻坚队技能增益/冷却表（[g_RaidManager + 0x17c]）及副本内增益挂载（0x01872ab0）完全依赖
  S2C Class-0 NOTI 633 (0x0279 -> 0x02001810 -> 0x01a636f0)；
- 0x06e83610 -> bt [0x06e92300], eax 中 bit 633 与 bit 634 原均为 0，导致客户端丢弃这两个通知。

本脚本仅翻转位图第 79 字节的 bit 1（op 633）与 bit 2（op 634），并重算 PE CheckSum，不修改任何其他代码或资源。
"""
import argparse
import ctypes
import hashlib
import json
import struct
import sys
from pathlib import Path

BITMAP_VA = 0x06E92300
TARGET_OPS = (633, 634)  # 0x0279 NOTI_RAID_BUFF_STATUS, 0x027a NOTI_RAID_PARTY_STATUS
BYTE_INDEX = 634 // 8  # 79 (0x4f): both 633 (bit 1) and 634 (bit 2) live in byte 79
BIT_MASK = (1 << (633 % 8)) | (1 << (634 % 8))  # 0x02 | 0x04 = 0x06


def sha256_bytes(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def pe_va_to_file_offset(buf: bytes, va: int) -> tuple[int, int]:
    if len(buf) < 0x100 or buf[:2] != b"MZ":
        raise ValueError("输入文件不是有效的 PE 文件")
    pe_off = struct.unpack_from("<I", buf, 0x3C)[0]
    if buf[pe_off : pe_off + 4] != b"PE\x00\x00":
        raise ValueError("未找到 PE 头签名")
    num_sections = struct.unpack_from("<H", buf, pe_off + 6)[0]
    opt_size = struct.unpack_from("<H", buf, pe_off + 20)[0]
    image_base = struct.unpack_from("<I", buf, pe_off + 24 + 28)[0]
    checksum_off = pe_off + 24 + 64
    rva = va - image_base
    sec_off = pe_off + 24 + opt_size
    for i in range(num_sections):
        off = sec_off + i * 40
        vsize, vaddr, rsize, roff = struct.unpack_from("<IIII", buf, off + 8)
        span = max(vsize, rsize)
        if vaddr <= rva < vaddr + span:
            return roff + (rva - vaddr), checksum_off
    raise ValueError(f"无法将 VA {hex(va)} 映射到文件偏移")


def compute_pe_checksum(buf: bytes, checksum_off: int) -> int:
    if sys.platform == "win32":
        imagehlp = ctypes.windll.imagehlp
        hdr = ctypes.c_ulong(0)
        chk = ctypes.c_ulong(0)
        if imagehlp.CheckSumMappedFile(buf, len(buf), ctypes.byref(hdr), ctypes.byref(chk)) != 0:
            return chk.value
    # 跨平台标准 PE CheckSum 回退计算（16-bit 进位折返 + 文件长度）
    total = 0
    limit = len(buf) - (len(buf) & 1)
    for i in range(0, limit, 2):
        if i == checksum_off or i == checksum_off + 2:
            continue
        total += buf[i] | (buf[i + 1] << 8)
        total = (total & 0xFFFF) + (total >> 16)
    if len(buf) & 1:
        total += buf[-1]
        total = (total & 0xFFFF) + (total >> 16)
    total = (total & 0xFFFF) + (total >> 16)
    return (total + len(buf)) & 0xFFFFFFFF


def patch_bytes(raw: bytes, allow_already_patched: bool = False) -> tuple[bytes, dict]:
    bitmap_off, checksum_off = pe_va_to_file_offset(raw, BITMAP_VA)
    target_off = bitmap_off + BYTE_INDEX
    if target_off >= len(raw):
        raise ValueError("位图偏移越界")

    before_byte = raw[target_off]
    if (before_byte & BIT_MASK) == BIT_MASK:
        if not allow_already_patched:
            raise ValueError(f"ops {TARGET_OPS} 位均已处于放行状态 (offset={hex(target_off)}, byte={hex(before_byte)})")
        after_byte = before_byte
    else:
        after_byte = before_byte | BIT_MASK

    out = bytearray(raw)
    out[target_off] = after_byte
    old_checksum = struct.unpack_from("<I", out, checksum_off)[0]
    new_checksum = compute_pe_checksum(bytes(out), checksum_off)
    struct.pack_into("<I", out, checksum_off, new_checksum)

    result = bytes(out)
    receipt = {
        "input_sha256": sha256_bytes(raw),
        "output_sha256": sha256_bytes(result),
        "size": len(result),
        "bitmap_va": hex(BITMAP_VA),
        "target_opcodes": list(TARGET_OPS),
        "file_offset": hex(target_off),
        "before_byte": hex(before_byte),
        "after_byte": hex(after_byte),
        "old_pe_checksum": hex(old_checksum),
        "new_pe_checksum": hex(new_checksum),
    }
    return result, receipt


def main() -> int:
    parser = argparse.ArgumentParser(description="Patch DNF.exe receiver bitmap for NOTI 634 (0x027a)")
    parser.add_argument("--input", required=True, help="输入 DNF.exe 路径")
    parser.add_argument("--output", required=True, help="输出候选 DNF.exe 路径")
    parser.add_argument("--receipt", default="", help="可选 JSON 回执输出路径")
    parser.add_argument("--allow-already-patched", action="store_true", help="若位已置 1 则幂等返回")
    args = parser.parse_args()

    in_path = Path(args.input)
    out_path = Path(args.output)
    raw = in_path.read_bytes()
    patched, receipt = patch_bytes(raw, allow_already_patched=args.allow_already_patched)
    out_path.parent.mkdir(parents=True, exist_ok=True)
    out_path.write_bytes(patched)
    if args.receipt:
        rpath = Path(args.receipt)
        rpath.parent.mkdir(parents=True, exist_ok=True)
        rpath.write_text(json.dumps(receipt, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    print(json.dumps(receipt, indent=2, ensure_ascii=False))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
