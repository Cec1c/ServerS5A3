"""Rebuild the V219 fame UI from pinned V218 A/B inputs and readable x86 source.

No reference executable, private configuration, network access or game execution
is needed. The fixed instruction slots preserve the surrounding client ABI.
"""
import argparse
import hashlib
import json
from pathlib import Path
import struct
import xml.etree.ElementTree as ET

import pefile
from keystone import Ks, KS_ARCH_X86, KS_MODE_32

INPUTS = {
    'A': (113922048, '1b457d1e7e77a844279529adf25158eb236caaaf924a08b560e3076e48f3b400'),
    'B': (114200576, 'b04b5a4d6c0f4957787130da3eb842a24943c9f802d9e292ff57f5ed91329258'),
}
NPK_SHA256 = '61cc809ab3f2fb335f12af38e8ce1f49374471ec35b728ed249cdffc451c3f88'
ROOT = Path(__file__).resolve().parent


def sha(data):
    return hashlib.sha256(data).hexdigest()


def require(ok, message):
    if not ok:
        raise ValueError(message)


class Image:
    def __init__(self, data):
        self.data = bytearray(data)
        self.pe = pefile.PE(data=data, fast_load=True)
        self.base = self.pe.OPTIONAL_HEADER.ImageBase
        require(self.base == 0x400000 and self.pe.FILE_HEADER.Machine == 0x14c, 'Expected x86 image')
        self.changes = []

    def offset(self, va, size):
        rva = va-self.base
        section = self.pe.get_section_by_rva(rva)
        require(section is not None and rva-section.VirtualAddress+size <= section.SizeOfRawData,
                'Write/read must be backed by file bytes, not BSS')
        return section.PointerToRawData+rva-section.VirtualAddress

    def read(self, va, size):
        off = self.offset(va, size)
        return bytes(self.data[off:off+size])

    def write(self, va, expected, replacement, label):
        require(len(expected) == len(replacement), label+': size mismatch')
        off = self.offset(va, len(expected))
        require(self.data[off:off+len(expected)] == expected, label+': original bytes mismatch')
        self.write_raw(off, replacement, label, va)

    def write_raw(self, off, replacement, label, va=None):
        end = off+len(replacement)
        require(all(end <= x['offset'] or off >= x['offset']+x['size'] for x in self.changes),
                label+': overlapping patch ranges')
        self.data[off:end] = replacement
        self.changes.append({'label': label, 'offset': off, 'size': len(replacement), 'va': va})


def rel32(op, source, target):
    return bytes([op])+struct.pack('<i', target-source-5)


CONDITION = {'jo':0, 'jno':1, 'jb':2, 'jae':3, 'je':4, 'jne':5,
             'jbe':6, 'ja':7, 'js':8, 'jns':9, 'jp':10, 'jnp':11,
             'jl':12, 'jge':13, 'jle':14, 'jg':15}


def assemble(start, source):
    """Assemble documented (offset, width, instruction) slots with exact rel32s."""
    ks = Ks(KS_ARCH_X86, KS_MODE_32)
    result = bytearray()
    for row in source.strip().splitlines():
        offset, width, statement = row.strip().split(None, 2)
        offset, width = int(offset, 16), int(width)
        require(offset == len(result), 'Non-contiguous instruction source')
        mnemonic, _, operands = statement.partition(' ')
        address = start+offset
        if (mnemonic in CONDITION or mnemonic in ('jmp', 'call')) and operands.startswith('0x'):
            target = int(operands, 16)
            if mnemonic in ('jmp', 'call'):
                if width == 2:
                    require(mnemonic == 'jmp', 'Invalid short call')
                    raw = b'\xeb'+struct.pack('<b',target-address-2)
                else:
                    require(width == 5, 'Invalid near branch width')
                    raw = rel32(0xe9 if mnemonic == 'jmp' else 0xe8, address, target)
            elif width == 2:
                raw = bytes([0x70+CONDITION[mnemonic]])+struct.pack('<b',target-address-2)
            else:
                require(width == 6, 'Invalid condition width')
                raw = bytes([0x0f,0x80+CONDITION[mnemonic]])+struct.pack('<i',target-address-6)
        elif statement == 'rep movsd':
            raw = b'\xf3\xa5'
        else:
            encoded, _ = ks.asm(statement, address)
            raw = bytes(encoded)
        require(len(raw) <= width, f'Instruction exceeds slot at {address:#x}: {statement}')
        result.extend(raw+b'\x90'*(width-len(raw)))
    return bytes(result)


def constants():
    data = bytearray(0x140)
    occupied = []
    def put(va, raw):
        start, end = va-0x7147550, va-0x7147550+len(raw)
        require(0 <= start < end <= len(data), 'Constant outside assigned range')
        require(all(end <= a or start >= b for a,b in occupied), 'Constant interval overlap')
        occupied.append((start,end)); data[start:end] = raw
    def wide(va, text): put(va, (text+'\0').encode('utf-16le'))
    for va,text in [(0x7147550,'%s %u'),(0x714755c,'%s --'),(0x7147568,'当前名望：%u（%s）'),
                    (0x7147580,'CP_TOP'),(0x714758e,'/fame-rank'),(0x71475a4,'全服名望排行'),
                    (0x71475bc,'J'),(0x7147684,'冒险家名望')]: wide(va,text)
    put(0x71475c0,b'FMRK')
    for n,text in enumerate(['装备','打造','附魔','徽章','装扮','宠物','勋章','收集']): wide(0x71475c4+n*6,text)
    for n,text in enumerate(['探索','开拓','无畏','征服','战绝','英杰','武炼']): wide(0x71475f4+n*6,text)
    put(0x7147620,struct.pack('<8I',*[0x71475c4+n*6 for n in range(8)]))
    put(0x7147640,struct.pack('<7I',*[0x71475f4+n*6 for n in range(7)]))
    put(0x714765c,struct.pack('<6I',2500,5000,7500,10000,12500,14500))
    put(0x7147674,bytes.fromhex('00 01 02 03 04 02 05 01 03 00 03 00 06 07 04'))
    return bytes(data)


# The following tables contain decoded instructions and public input assertions.
# BEGIN TABLES
PROGRAMS = [
    ('FAM1 parser', 0x7147690, """
000 2 test al, al
002 6 je 0x7144fc3
008 10 cmp dword ptr [edi + 0x1e0], 0x314d4146
012 6 jne 0x7144fc3
018 7 test byte ptr [edi + 0x1ea], 1
01f 6 je 0x7144fc3
025 6 mov eax, dword ptr [edi + 0x1e4]
02b 7 mov dword ptr [esp + 0x90], eax
032 6 mov eax, dword ptr [edi + 0x1fc]
038 7 mov dword ptr [esp + 0x88], eax
03f 7 movzx eax, word ptr [edi + 0x1e8]
046 7 mov dword ptr [esp + 0x8c], eax
04d 2 xor ecx, ecx
04f 8 movzx eax, word ptr [edi + ecx*2 + 0x1ec]
057 4 mov dword ptr [esp + ecx*4 + 0x4c], eax
05b 1 inc ecx
05c 3 cmp ecx, 8
05f 6 jb 0x71476df
065 5 mov byte ptr [esp + 0x2e], 1
06a 5 jmp 0x7144fde
06f 1 nop
"""),
    ('rank names', 0x7147700, """
000 1 push esi
001 1 push edi
002 5 mov eax, dword ptr [0x7148dd0]
007 3 cmp eax, 6
00a 6 jbe 0x714772f
010 6 mov edx, dword ptr [0x7148dd4]
016 2 xor eax, eax
018 7 cmp edx, dword ptr [eax*4 + 0x714765c]
01f 6 jb 0x714772f
025 1 inc eax
026 3 cmp eax, 6
029 6 jb 0x7147718
02f 7 mov esi, dword ptr [eax*4 + 0x7147640]
036 4 mov edi, dword ptr [esp + 0x18]
03a 2 lodsw
03c 2 stosw
03e 3 test ax, ax
041 6 jne 0x714773a
047 1 pop edi
048 1 pop esi
049 1 ret
04a 1 nop
04b 1 nop
04c 1 nop
04d 1 nop
04e 1 nop
04f 1 nop
"""),
    ('badge and detail drawing', 0x7147750, """
000 3 add esp, 0x10
003 5 push 0x71475bc
008 6 push dword ptr [0x71486d8]
00e 5 call 0x7143640
013 3 add esp, 8
016 2 test eax, eax
018 6 je 0x71477ed
01e 2 mov esi, eax
020 7 cmp byte ptr [0x7148d72], 0
027 6 jne 0x714778d
02d 2 push 0
02f 1 push esi
030 5 call 0x71464aa
035 3 add esp, 8
038 5 jmp 0x71477ed
03d 5 push 0x504
042 1 push esi
043 5 call 0x71455b2
048 3 add esp, 8
04b 2 test al, al
04d 6 je 0x71477ed
053 6 mov edx, dword ptr [0x7148dd0]
059 3 cmp edx, 6
05c 6 jbe 0x71477b7
062 5 mov edx, 6
067 5 mov eax, dword ptr [0x7148d78]
06c 3 cmp eax, 0xf
06f 6 jb 0x71477c7
075 2 xor eax, eax
077 7 movzx eax, byte ptr [eax + 0x7147674]
07e 3 imul eax, eax, 7
081 4 lea eax, [eax + edx + 0x20]
085 2 push -1
087 1 push eax
088 1 push eax
089 1 push eax
08a 1 push eax
08b 2 mov ecx, esi
08d 5 call 0x3855fc0
092 2 push 1
094 1 push esi
095 5 call 0x71464aa
09a 3 add esp, 8
09d 2 xor esi, esi
09f 1 push esi
0a0 7 lea eax, [esp + 0x154]
0a7 5 push 0x7142cbc
0ac 1 push eax
0ad 3 call dword ptr [ebp]
0b0 3 add esp, 0xc
0b3 5 mov eax, dword ptr [0x714b68c]
0b8 3 and eax, 1
0bb 3 lea ecx, [esi + eax*4]
0be 7 cmp byte ptr [0x7148d72], 0
0c5 6 je 0x714783e
0cb 7 push dword ptr [ecx*4 + 0x7148d90]
0d2 7 push dword ptr [ecx*4 + 0x7147620]
0d9 4 lea eax, [esp + 0x58]
0dd 5 push 0x7147550
0e2 1 push eax
0e3 3 call dword ptr [ebp]
0e6 3 add esp, 0x10
0e9 5 jmp 0x7147855
0ee 7 push dword ptr [ecx*4 + 0x7147620]
0f5 4 lea eax, [esp + 0x54]
0f9 5 push 0x714755c
0fe 1 push eax
0ff 3 call dword ptr [ebp]
102 3 add esp, 0xc
105 7 lea eax, [esp + 0x150]
10c 1 push eax
10d 6 push dword ptr [0x71486d8]
113 5 call 0x7143640
118 4 lea ecx, [esp + 0x58]
11c 1 push ecx
11d 1 push eax
11e 5 call 0x71463e9
123 3 add esp, 0x10
126 1 inc esi
127 3 cmp esi, 4
12a 6 jb 0x71477ef
130 7 cmp byte ptr [0x7148918], 0
137 6 je 0x71448d9
13d 2 push 1
13f 5 push 0x71488f0
144 5 call 0x7144525
149 3 add esp, 8
14c 2 test al, al
14e 6 je 0x71448d9
154 1 push edi
155 6 push dword ptr [0x7148dd4]
15b 4 lea eax, [esp + 0x58]
15f 5 push 0x7147568
164 1 push eax
165 3 call dword ptr [ebp]
168 3 add esp, 0x10
16b 5 push 0x7142d04
170 6 push dword ptr [0x7148914]
176 5 call 0x7143640
17b 4 lea ecx, [esp + 0x58]
17f 1 push ecx
180 1 push eax
181 5 call 0x71463e9
186 3 add esp, 0x10
189 5 jmp 0x71448d9
18e 1 nop
18f 1 nop
"""),
    ('sidebar offset', 0x71478e0, """
000 3 mov eax, dword ptr [ebx + 0x14]
003 3 add eax, dword ptr [ebx + 0xc]
006 3 add eax, 8
009 2 add eax, ecx
00b 5 jmp 0x7143fe2
"""),
    ('ranking button', 0x71478f0, """
000 1 inc edi
001 3 cmp edi, 6
004 6 jb 0x7144b41
00a 5 push 0x7147580
00f 3 push dword ptr [esi + 0x24]
012 5 call 0x7143640
017 3 add esp, 8
01a 2 test eax, eax
01c 6 je 0x71479a9
022 2 cmp ebx, eax
024 6 jne 0x71479a9
02a 6 call dword ptr [0x6f21030]
030 6 mov edx, dword ptr [0x714b6e8]
036 2 test edx, edx
038 6 je 0x714793e
03e 2 mov ecx, eax
040 2 sub ecx, edx
042 6 cmp ecx, 0x1f4
048 6 jb 0x71479a9
04e 5 mov dword ptr [0x714b6e8], eax
053 6 mov edi, dword ptr [0x57ed8d4]
059 2 test edi, edi
05b 6 je 0x71479a9
061 4 cmp byte ptr [edi + 8], 0
065 6 je 0x71479a9
06b 7 cmp byte ptr [edi + 0x2bd068], 0
072 6 jne 0x71479a9
078 7 cmp dword ptr [edi + 0x2bcc34], 0
07f 6 jne 0x71479a9
085 7 cmp dword ptr [edi + 0x2bcc2c], 0
08c 6 jne 0x71479a9
092 5 push 0x7f05
097 2 mov ecx, edi
099 5 call 0x374f280
09e 2 test eax, eax
0a0 6 js 0x71479a9
0a6 2 push 4
0a8 5 push 0x71475c0
0ad 2 mov ecx, edi
0af 5 call 0x374eeb0
0b4 5 call 0x3750ac0
0b9 5 jmp 0x7144b8d
0be 1 nop
0bf 1 nop
"""),
    ('fame webview title', 0x71479b0, """
000 1 push ebp
001 2 mov ebp, esp
003 1 push ebx
004 1 push esi
005 1 push edi
006 3 push dword ptr [ebp + 0x10]
009 3 push dword ptr [ebp + 0xc]
00c 3 push dword ptr [ebp + 8]
00f 5 call 0x32bea50
014 2 test eax, eax
016 6 je 0x7147a34
01c 2 mov esi, eax
01e 3 mov ebx, dword ptr [ebp + 0xc]
021 5 mov edx, 0x7147684
026 2 test ebx, ebx
028 6 je 0x7147a1e
02e 3 movzx eax, word ptr [ebx]
031 3 test ax, ax
034 6 je 0x7147a1e
03a 5 mov edi, 0x714758e
03f 2 mov ecx, ebx
041 3 movzx eax, word ptr [edi]
044 3 test ax, ax
047 6 je 0x7147a19
04d 3 cmp ax, word ptr [ecx]
050 6 jne 0x7147a11
056 3 add edi, 2
059 3 add ecx, 2
05c 5 jmp 0x71479f1
061 3 add ebx, 2
064 5 jmp 0x71479de
069 5 mov edx, 0x71475a4
06e 2 push -1
070 3 sub esp, 0x20
073 2 mov ecx, esp
075 1 push edx
076 5 call 0x45fea0
07b 2 mov ecx, esi
07d 5 call 0x33617e0
082 2 mov eax, esi
084 1 pop edi
085 1 pop esi
086 1 pop ebx
087 1 pop ebp
088 3 ret 0xc
08b 1 nop
08c 1 nop
08d 1 nop
08e 1 nop
08f 1 nop
"""),
    ('webview IME', 0x7147a40, """
000 7 cmp byte ptr [0x659063e], 0
007 6 jne 0x3860ee0
00d 5 mov eax, dword ptr [0x56711e8]
012 2 test eax, eax
014 6 je 0x3860ee0
01a 4 cmp dword ptr [eax + 4], 0
01e 6 je 0x3860ee0
024 7 cmp dword ptr [0x6590658], 0
02b 6 je 0x3860ee0
031 1 push ebp
032 2 mov ebp, esp
034 1 push ebx
035 1 push esi
036 1 push edi
037 3 mov eax, dword ptr [ebp + 8]
03a 6 lea edx, [eax - 0x100]
040 3 cmp edx, 5
043 6 ja 0x7147aa3
049 6 mov ecx, dword ptr [0x6590658]
04f 2 mov edx, dword ptr [ecx]
051 2 mov edx, dword ptr [edx]
053 3 push dword ptr [ebp + 0x10]
056 3 push dword ptr [ebp + 0xc]
059 1 push eax
05a 2 call edx
05c 2 xor eax, eax
05e 5 jmp 0x7147baa
063 5 cmp eax, 0x10d
068 6 jne 0x7147ae5
06e 6 mov esi, dword ptr [0x6590640]
074 2 test esi, esi
076 6 je 0x7147ba5
07c 5 push 0xc000000f
081 2 push 1
083 5 push 0x281
088 1 push esi
089 6 call dword ptr [0x458857c]
08f 2 push 0x78
091 5 push 0x17c
096 5 mov ecx, 0x568dcb0
09b 5 call 0x385f970
0a0 5 jmp 0x7147ba5
0a5 5 cmp eax, 0x10f
0aa 6 jne 0x7147ba5
0b0 7 test dword ptr [ebp + 0x10], 0x800
0b7 6 je 0x7147ba5
0bd 6 mov esi, dword ptr [0x6590640]
0c3 2 test esi, esi
0c5 6 je 0x7147ba5
0cb 1 push esi
0cc 5 call 0x3ea9556
0d1 2 test eax, eax
0d3 6 je 0x7147ba5
0d9 2 mov ebx, eax
0db 6 sub esp, 0x400
0e1 2 mov edi, esp
0e3 5 push 0x3fc
0e8 1 push edi
0e9 5 push 0x800
0ee 1 push ebx
0ef 5 call 0x3ea9598
0f4 1 push eax
0f5 1 push ebx
0f6 1 push esi
0f7 5 call 0x3ea9550
0fc 1 pop eax
0fd 2 test eax, eax
0ff 6 jle 0x7147b9f
105 5 cmp eax, 0x3fc
10a 6 jbe 0x7147b55
110 5 mov eax, 0x3fc
115 2 shr eax, 1
117 2 test eax, eax
119 6 je 0x7147b9f
11f 2 mov ebx, eax
121 3 movzx eax, word ptr [edi]
124 3 add edi, 2
127 2 test eax, eax
129 6 je 0x7147b8b
12f 6 mov ecx, dword ptr [0x6590658]
135 2 test ecx, ecx
137 6 je 0x7147b92
13d 2 mov edx, dword ptr [ecx]
13f 2 mov edx, dword ptr [edx]
141 2 push 1
143 1 push eax
144 5 push 0x102
149 2 call edx
14b 1 dec ebx
14c 6 jne 0x7147b61
152 6 add esp, 0x400
158 2 xor eax, eax
15a 5 jmp 0x7147baa
15f 6 add esp, 0x400
165 5 mov eax, 1
16a 1 pop edi
16b 1 pop esi
16c 1 pop ebx
16d 1 pop ebp
16e 3 ret 0xc
"""),
    ('INVR receive', 0x72f0c00, """
000 1 pushfd
001 1 pushal
002 2 test edi, edi
004 6 je 0x72f0ceb
00a 3 cmp byte ptr [edi], 1
00d 6 jne 0x72f0ceb
013 4 cmp byte ptr [edi + 1], 5
017 6 jne 0x72f0ceb
01d 4 cmp byte ptr [edi + 2], 0x7f
021 6 jne 0x72f0ceb
027 4 cmp byte ptr [edi + 0xf], 0
02b 6 jne 0x72f0ceb
031 6 mov ebx, dword ptr [0x57f9ad4]
037 3 lea ecx, [ebx + 0x10]
03a 3 cmp dword ptr [edi + 3], ecx
03d 6 jne 0x72f0ceb
043 3 cmp ebx, 7
046 6 jb 0x72f0ceb
04c 6 cmp ebx, 0x1e6
052 6 ja 0x72f0ceb
058 6 mov esi, dword ptr [0x57f9ad0]
05e 2 test esi, esi
060 6 je 0x72f0ceb
066 6 cmp dword ptr [esi], 0x52564e49
06c 6 jne 0x72f0ceb
072 4 movzx edx, word ptr [esi + 4]
076 2 test edx, edx
078 6 je 0x72f0ceb
07e 3 lea eax, [edx + 6]
081 2 cmp eax, ebx
083 6 jne 0x72f0ceb
089 2 mov ebx, edx
08b 5 push 0x72fc8c0
090 6 call dword ptr [0x6f2101c]
096 3 lea eax, [esi + 6]
099 5 push 0x1ff
09e 5 push 0x72fc8d0
0a3 1 push ebx
0a4 1 push eax
0a5 2 push 0
0a7 5 push 0xfde9
0ac 6 call dword ptr [0x6f21004]
0b2 2 test eax, eax
0b4 6 jle 0x72f0cd9
0ba 5 cmp eax, 0x200
0bf 6 jae 0x72f0cd9
0c5 10 mov word ptr [eax*2 + 0x72fc8d0], 0
0cf 10 mov dword ptr [0x72fc8c4], 1
0d9 5 push 0x72fc8c0
0de 6 call dword ptr [0x6f21018]
0e4 1 popal
0e5 1 popfd
0e6 5 jmp 0x2523f50
0eb 1 popal
0ec 1 popfd
0ed 5 jmp 0x72e1ca0
"""),
    ('UI thread tick', 0x72f0d00, """
000 7 cmp dword ptr [0x72fc8c4], 0
007 6 je 0x72f0d8f
00d 1 pushfd
00e 1 pushal
00f 6 sub esp, 0x400
015 2 xor ebx, ebx
017 5 push 0x72fc8c0
01c 6 call dword ptr [0x6f2101c]
022 7 cmp dword ptr [0x72fc8c4], 0
029 6 je 0x72f0d57
02f 10 mov dword ptr [0x72fc8c4], 0
039 5 mov esi, 0x72fc8d0
03e 2 mov edi, esp
040 5 mov ecx, 0x100
045 1 cld
046 2 rep movsd
048 10 mov word ptr [esp + 0x3fe], 0
052 5 mov ebx, 1
057 5 push 0x72fc8c0
05c 6 call dword ptr [0x6f21018]
062 2 test ebx, ebx
064 6 je 0x72f0d87
06a 6 mov ecx, dword ptr [0x56a3798]
070 2 test ecx, ecx
072 6 je 0x72f0d87
078 2 mov eax, esp
07a 2 push 0x25
07c 1 push eax
07d 5 push 0x38f
082 5 call 0x71479b0
087 6 add esp, 0x400
08d 1 popal
08e 1 popfd
08f 5 jmp 0x71471bb
"""),
]

PATCHES = [
    (0x71438d5, 'f183e80c', 'ef83e810', 'chrome size'),
    (0x7143fda, '8b431403430c03c1', 'e901390000909090', 'sidebar position hook'),
    (0x7144088, 'ff15c88f1407', 'e87336000090', 'rank name hook'),
    (0x71445f9, '1c0c0000c7442414a41f0000c7442418d8590000c744241c20cb0000c7442420e8fd0000c7442424d0fb01', 'c4090000c744241488130000c74424184c1d0000c744241c10270000c7442420d4300000c7442424a43800', 'rank thresholds'),
    (0x714477b, '8b35c08d1407', 'e9d02f000090', 'badge drawing hook'),
    (0x7144b87, '4783ff0672b45f5b5ec381ec54010000833dc88f1407000f844a040000', 'e9642d0000905f5b5ec381ec5401000090909090909090909090909090', 'ranking event and sidebar entry'),
    (0x7144f10, '85f6742984c0', 'e97b27000090', 'FAM1 hook'),
    (0x71486b8, '78', '86', 'sidebar width'),
    (0x71486bc, '52', '85', 'sidebar height'),
    (0x2523c8a, 'e911e0db04', 'e971cfdc04', 'INVR hook'),
    (0x227323a, 'e87c3fed04', 'e8c1da0705', 'tick hook'),
    (0x23e1afb, 'e8e0f34701', 'e8405fd604', 'IME hook 1'),
    (0x23e1b5d, 'e87ef34701', 'e8de5ed604', 'IME hook 2'),
]

XUI_SLOTS = [
    ('Power.xui', 0x71393be, 6814, '03cc9fa0c127b8940d54163fa8a444338c119a9a9f5f36e619799b827ecefc92'),
    ('PowerGuide.xui', 0x713f867, 3194, 'efc7c47d1f1bbe172e4c0765f459a8d279f85009617cb9b47ef8ecdf1619798a'),
    ('PowerHelp.xui', 0x714050f, 3386, '7723fd00bd74d92167a344af66167613e89823586727b766357c0904fb437f61'),
]
# END TABLES


def patch(data):
    identity = next((k for k,(n,h) in INPUTS.items() if len(data)==n and sha(data)==h),None)
    require(identity is not None, 'Input is not a pinned V218 Pack A/B executable')
    image = Image(data)
    for va,expected,replacement,label in PATCHES:
        image.write(va,bytes.fromhex(expected),bytes.fromhex(replacement),label)
    for name,va,size,digest in XUI_SLOTS:
        old = image.read(va,size)
        require(sha(old)==digest,name+': original XUI mismatch')
        new = (ROOT/'xui'/name).read_bytes()
        require(b'\0' not in new and len(new)+1<=size,name+': invalid XUI size')
        ET.fromstring(new.decode('utf-8'))
        image.write(va,old,new+b'\0'*(size-len(new)),name)
    image.write(0x7147550,bytes(0x140),constants(),'fame constants')
    for name,start,source in PROGRAMS:
        code = assemble(start,source)
        image.write(start,bytes(len(code)),code,name)
    for name,old_size,new_size in [(b'.cftext',0x26547,0x26bc0),(b'.cfdata',0x36e4,0x3700)]:
        section = next(s for s in image.pe.sections if s.Name.rstrip(b'\0')==name)
        require(section.Misc_VirtualSize==old_size,'Unexpected section virtual size')
        image.write_raw(section.get_field_absolute_offset('Misc_VirtualSize'),struct.pack('<I',new_size),name.decode()+' VirtualSize')
    checkoff = image.pe.OPTIONAL_HEADER.get_field_absolute_offset('CheckSum')
    checksum = pefile.PE(data=bytes(image.data),fast_load=True).generate_checksum()
    image.write_raw(checkoff,struct.pack('<I',checksum),'PE CheckSum')
    require(len(image.data)==len(data),'Image size changed')
    return bytes(image.data),{'variant':identity,'input_sha256':sha(data),'output_sha256':sha(image.data),
                              'bytes':len(data),'patch_ranges':image.changes}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('input',type=Path)
    parser.add_argument('output',type=Path)
    parser.add_argument('--receipt',type=Path)
    args = parser.parse_args()
    require(args.input.resolve()!=args.output.resolve(),'Input must remain read-only')
    output, receipt = patch(args.input.read_bytes())
    args.output.parent.mkdir(parents=True,exist_ok=True)
    with args.output.open('xb') as handle: handle.write(output)
    if args.receipt:
        with args.receipt.open('x',encoding='utf-8') as handle: json.dump(receipt,handle,indent=2)
    print(json.dumps({k:v for k,v in receipt.items() if k!='patch_ranges'},indent=2))


if __name__=='__main__':
    main()
