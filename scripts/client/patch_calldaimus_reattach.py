#!/usr/bin/env python3
"""
最小静态扩展：修复 DNF.exe 契魔者（剑魔）CallDaimus::OnUpdate（0x01bc85e4）在收到
完整技能页（op 19 或组队 peer_skill_page mode1）触发 CallDaimus::OnCleanup ->
AttachWeapon(0) 后，因 [esi + 0xdc] 未置空而永久跳过重新挂载 33 号槽位
calldaimus.equ（蛇腹剑附属攻击盒），导致平A无法命中房主端 CActionObject 属性球
（如安徒恩吞噬魔属性球、超时空罗什机制属性球）的问题。

实现细节：
- Hook 点：0x01bc85e4（8 字节 `39 be dc 00 00 00 75 24`）-> `jmp 0x072fbeb0; nop; nop; nop`
- Stub：置于 `.fix101` 末尾空闲区 `0x072fbeb0`（64 字节），并把 `.fix101`
  `Misc_VirtualSize` 扩展至至少 `0x16f00`（不超 `SizeOfRawData`）。
- Stub 逻辑：当 `[esi+0xdc] == NULL` 或 `appendage->IsActive() == 0`（vtable `+0xa8`）
  或 `owner->GetEquipmentInSlot(0x21) == NULL`（vtable `+0x7c4`）时，走原 `0x01bc85ec`
  路径在副本内自动调用 `AttachWeapon(1)` 重挂；否则走原 `0x01bc8610` 跳过。
- 完成后重算标准 PE CheckSum，不修改任何其他代码或资源。
"""

import argparse
import ctypes
import hashlib
import json
import struct
import sys
from pathlib import Path

HOOK_VA = 0x01BC85E4
ATTACH_PATH_VA = 0x01BC85EC
SKIP_PATH_VA = 0x01BC8610
EXPECTED_ORIG = bytes.fromhex("39bedc0000007524")

CAVE_SECTION_NAME = b".fix101"
CAVE_VA = 0x072FBEB0
MIN_FIX101_VSIZE = 0x16F00


def sha256_bytes(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def rel32(src_next_va: int, dst_va: int) -> bytes:
    return struct.pack("<i", dst_va - src_next_va)


def build_stub(cave_va: int = CAVE_VA) -> bytes:
    buf = bytearray()

    def emit(b: bytes) -> None:
        buf.extend(b)

    def cur_va() -> int:
        return cave_va + len(buf)

    # mov ecx, dword ptr [esi + 0xdc]
    emit(bytes.fromhex("8b8edc000000"))
    # test ecx, ecx ; je ATTACH_PATH_VA
    emit(bytes.fromhex("85c9"))
    emit(b"\x0f\x84" + rel32(cur_va() + 6, ATTACH_PATH_VA))

    # mov eax, dword ptr [ecx] ; call dword ptr [eax + 0xa8] (appendage->IsActive)
    emit(bytes.fromhex("8b01ff90a8000000"))
    # test al, al ; je ATTACH_PATH_VA
    emit(bytes.fromhex("84c0"))
    emit(b"\x0f\x84" + rel32(cur_va() + 6, ATTACH_PATH_VA))

    # mov ecx, dword ptr [esi + 0x24] (owner CCharacter*) ; test ecx, ecx ; je SKIP_PATH_VA
    emit(bytes.fromhex("8b4e2485c9"))
    emit(b"\x0f\x84" + rel32(cur_va() + 6, SKIP_PATH_VA))

    # mov eax, dword ptr [ecx] ; push 0x21 ; call dword ptr [eax + 0x7c4] (GetEquipmentInSlot(33))
    emit(bytes.fromhex("8b016a21ff90c4070000"))
    # test eax, eax ; je ATTACH_PATH_VA
    emit(bytes.fromhex("85c0"))
    emit(b"\x0f\x84" + rel32(cur_va() + 6, ATTACH_PATH_VA))

    # jmp SKIP_PATH_VA
    emit(b"\xe9" + rel32(cur_va() + 5, SKIP_PATH_VA))
    return bytes(buf)


def build_hook_patch(cave_va: int = CAVE_VA) -> bytes:
    return b"\xe9" + rel32(HOOK_VA + 5, cave_va) + b"\x90\x90\x90"


def parse_pe_sections(buf: bytes) -> tuple[int, int, list[dict]]:
    if len(buf) < 0x100 or buf[:2] != b"MZ":
        raise ValueError("输入文件不是有效的 PE 文件")
    pe_off = struct.unpack_from("<I", buf, 0x3C)[0]
    if buf[pe_off : pe_off + 4] != b"PE\x00\x00":
        raise ValueError("未找到 PE 头签名")
    num_sections = struct.unpack_from("<H", buf, pe_off + 6)[0]
    opt_size = struct.unpack_from("<H", buf, pe_off + 20)[0]
    image_base = struct.unpack_from("<I", buf, pe_off + 24 + 28)[0]
    checksum_off = pe_off + 24 + 64
    sec_off = pe_off + 24 + opt_size
    sections = []
    for i in range(num_sections):
        off = sec_off + i * 40
        name = buf[off : off + 8].rstrip(b"\x00")
        vsize, vaddr, rsize, roff = struct.unpack_from("<IIII", buf, off + 8)
        sections.append(
            {
                "name": name,
                "header_off": off,
                "vsize": vsize,
                "vaddr": vaddr,
                "rsize": rsize,
                "roff": roff,
            }
        )
    return image_base, checksum_off, sections


def va_to_file_offset(image_base: int, sections: list[dict], va: int) -> tuple[int, dict]:
    rva = va - image_base
    for sec in sections:
        span = max(sec["vsize"], sec["rsize"])
        if sec["vaddr"] <= rva < sec["vaddr"] + span:
            return sec["roff"] + (rva - sec["vaddr"]), sec
    raise ValueError(f"无法将 VA {hex(va)} 映射到文件偏移")


def compute_pe_checksum(buf: bytes, checksum_off: int) -> int:
    if sys.platform == "win32":
        imagehlp = ctypes.windll.imagehlp
        hdr = ctypes.c_ulong(0)
        chk = ctypes.c_ulong(0)
        if imagehlp.CheckSumMappedFile(buf, len(buf), ctypes.byref(hdr), ctypes.byref(chk)) != 0:
            return chk.value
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
    image_base, checksum_off, sections = parse_pe_sections(raw)
    hook_off, _ = va_to_file_offset(image_base, sections, HOOK_VA)
    cave_off, cave_sec = va_to_file_offset(image_base, sections, CAVE_VA)
    if cave_sec["name"] != CAVE_SECTION_NAME:
        raise ValueError(f"期望空闲区位于 {CAVE_SECTION_NAME!r}，实际为 {cave_sec['name']!r}")

    hook_patch = build_hook_patch(CAVE_VA)
    stub = build_stub(CAVE_VA)

    actual_hook = raw[hook_off : hook_off + len(EXPECTED_ORIG)]
    actual_cave = raw[cave_off : cave_off + len(stub)]

    already_patched = actual_hook == hook_patch and actual_cave == stub
    if already_patched:
        if not allow_already_patched:
            raise ValueError("CallDaimus::OnUpdate 重挂补丁已存在")
        old_cs = struct.unpack_from("<I", raw, checksum_off)[0]
        return raw, {
            "input_sha256": sha256_bytes(raw),
            "output_sha256": sha256_bytes(raw),
            "size": len(raw),
            "already_patched": True,
            "hook_va": hex(HOOK_VA),
            "cave_va": hex(CAVE_VA),
            "stub_size": len(stub),
            "old_pe_checksum": hex(old_cs),
            "new_pe_checksum": hex(old_cs),
        }

    if actual_hook != EXPECTED_ORIG:
        raise ValueError(f"Hook 点 {hex(HOOK_VA)} 原始字节不匹配: {actual_hook.hex()}")
    if actual_cave != b"\x00" * len(stub):
        raise ValueError(f"空闲区 {hex(CAVE_VA)} 非全零，拒绝覆盖")

    need_vsize = max(cave_sec["vsize"], MIN_FIX101_VSIZE, (CAVE_VA - image_base - cave_sec["vaddr"]) + len(stub))
    if need_vsize > cave_sec["rsize"]:
        raise ValueError(f"{CAVE_SECTION_NAME!r} 原始节大小不足: need={hex(need_vsize)} rsize={hex(cave_sec['rsize'])}")

    out = bytearray(raw)
    out[hook_off : hook_off + len(hook_patch)] = hook_patch
    out[cave_off : cave_off + len(stub)] = stub
    struct.pack_into("<I", out, cave_sec["header_off"] + 8, need_vsize)

    old_checksum = struct.unpack_from("<I", out, checksum_off)[0]
    new_checksum = compute_pe_checksum(bytes(out), checksum_off)
    struct.pack_into("<I", out, checksum_off, new_checksum)

    result = bytes(out)
    receipt = {
        "input_sha256": sha256_bytes(raw),
        "output_sha256": sha256_bytes(result),
        "size": len(result),
        "already_patched": False,
        "hook_va": hex(HOOK_VA),
        "hook_file_offset": hex(hook_off),
        "cave_va": hex(CAVE_VA),
        "cave_file_offset": hex(cave_off),
        "stub_size": len(stub),
        "fix101_old_vsize": hex(cave_sec["vsize"]),
        "fix101_new_vsize": hex(need_vsize),
        "old_pe_checksum": hex(old_checksum),
        "new_pe_checksum": hex(new_checksum),
    }
    return result, receipt


def main() -> int:
    parser = argparse.ArgumentParser(description="Patch DNF.exe CallDaimus::OnUpdate to re-attach slot 0x21")
    parser.add_argument("--input", required=True, help="输入 DNF.exe 路径")
    parser.add_argument("--output", required=True, help="输出候选 DNF.exe 路径")
    parser.add_argument("--receipt", default="", help="可选 JSON 回执输出路径")
    parser.add_argument("--allow-already-patched", action="store_true", help="若补丁已存在则幂等返回")
    args = parser.parse_args()

    raw = Path(args.input).read_bytes()
    patched, receipt = patch_bytes(raw, allow_already_patched=args.allow_already_patched)
    out_path = Path(args.output)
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
