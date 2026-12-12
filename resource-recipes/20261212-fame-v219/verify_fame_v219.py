"""Verify fixed-image patch boundaries, x86 behavior and Windows image mapping."""
import argparse
import ctypes
import hashlib
import json
import os
from pathlib import Path
import re
import struct

import pefile
from capstone import Cs, CS_ARCH_X86, CS_MODE_32, CS_GRP_JUMP, CS_GRP_CALL
from capstone.x86 import X86_OP_IMM
from unicorn import Uc, UC_ARCH_X86, UC_MODE_32, UC_HOOK_CODE
from unicorn.x86_const import *

import patch_dnf_fame as recipe

require = recipe.require
sha = recipe.sha
READABLE_POINTS = {
    0x06ef3fd1: 0x07146b3c, 0x06ef40fa: 0x07146d70,
    0x06ea8000: 0x07146bca, 0x0349efaf: 0x07146e7a,
    0x0349ca6a: 0x07146e58, 0x01edc0a0: 0x07146b1b,
    0x02523a13: 0x072f0b00,
}
NEW_BRANCHES = {
    0x07143fda: 0x071478e0, 0x07144088: 0x07147700,
    0x0714477b: 0x07147750, 0x07144b87: 0x071478f0,
    0x07144f10: 0x07147690, 0x02523c8a: 0x072f0c00,
    0x0227323a: 0x072f0d00, 0x023e1afb: 0x07147a40,
    0x023e1b5d: 0x07147a40,
}


def structural(before, after):
    expected, receipt = recipe.patch(before)
    require(expected == after, 'Output does not reproduce from the pinned input')
    image = recipe.Image(after)
    cursor = 0
    for item in sorted(receipt['patch_ranges'], key=lambda x: x['offset']):
        start, size = item['offset'], item['size']
        require(before[cursor:start] == after[cursor:start], 'Changed bytes outside authorized ranges')
        cursor = start+size
    require(before[cursor:] == after[cursor:], 'Changed trailing bytes')
    p = image.pe
    require(p.OPTIONAL_HEADER.CheckSum == p.generate_checksum(), 'PE checksum')
    for section in p.sections:
        require(section.VirtualAddress % p.OPTIONAL_HEADER.SectionAlignment == 0, 'Section VA alignment')
        require(section.PointerToRawData % p.OPTIONAL_HEADER.FileAlignment == 0, 'Section file alignment')
        require(section.PointerToRawData+section.SizeOfRawData <= len(after), 'Section exceeds file')
    for name,size in [(b'.cftext',0x26bc0),(b'.cfdata',0x3700)]:
        section = next(s for s in p.sections if s.Name.rstrip(b'\0') == name)
        require(section.Misc_VirtualSize == size, 'Section virtual size')
    require(image.read(0x71475bc,4) == 'J\0'.encode('utf-16le'), 'Badge control name overwritten')
    require(image.read(0x7147684,12) == '冒险家名望\0'.encode('utf-16le'), 'Default title')
    require(not any(image.read(0x71475b2,10)), 'Unused title slot must be zero')
    require(not any(image.read(0x7147bb1,0x8000-0x7bb1)), 'Unexpected trailing feature code')
    require(image.read(0x7147bae,3) == b'\xc2\x0c\0', 'Complete IME return instruction')
    require(not any(image.read(0x72fc8c0,0x440)), 'IPC buffer must start zero')
    return receipt


def disassembly(data):
    image = recipe.Image(data)
    md = Cs(CS_ARCH_X86, CS_MODE_32); md.detail = True
    lines, transfers = [], []
    for va,target in {**READABLE_POINTS,**NEW_BRANCHES}.items():
        i = next(md.disasm(image.read(va,8),va))
        require(i.mnemonic in ('jmp','call') and i.operands[0].imm == target, f'Hook target {va:#x}')
    # These two sites begin inside instructions; disassemble from the real boundary.
    require(image.read(0x71438d4,5) == bytes.fromhex('6aef83e810'), 'Chrome displacement')
    threshold = list(md.disasm(image.read(0x71445f5,48),0x71445f5))
    require([i.operands[1].imm for i in threshold] == [2500,5000,7500,10000,12500,14500], 'Rank thresholds')
    programs = []
    for name,start,source in recipe.PROGRAMS:
        size = len(recipe.assemble(start,source))
        rows = list(md.disasm(image.read(start,size),start))
        require(sum(i.size for i in rows) == size, 'Undecodable injected instruction')
        boundaries = {i.address for i in rows}
        by_address = {i.address:i for i in rows}
        for line in source.strip().splitlines():
            offset,_,statement=line.strip().split(None,2)
            mnemonic,_,operand=statement.partition(' ')
            if (mnemonic.startswith('j') or mnemonic=='call') and operand.startswith('0x'):
                actual=by_address[start+int(offset,16)]
                require(actual.operands[0].type==X86_OP_IMM and actual.operands[0].imm==int(operand,16),
                        'Assembled relative transfer disagrees with its declared target')
        for i in rows:
            lines.append(f'{i.address:08x} {i.bytes.hex():24} {i.mnemonic} {i.op_str}')
            if (i.group(CS_GRP_JUMP) or i.group(CS_GRP_CALL)) and i.operands[0].type == X86_OP_IMM:
                target = i.operands[0].imm
                if start <= target < start+size:
                    require(target in boundaries, 'Branch into middle of an instruction')
                transfers.append({'source':hex(i.address),'instruction':i.mnemonic,'target':hex(target)})
                require(not 0x7147bc0 <= target < 0x7148000, 'Branch outside clean fame region')
        programs.append({'name':name,'va':hex(start),'bytes':size,'instructions':len(rows)})
    required = {0x72f0ce6:0x2523f50,0x72f0ced:0x72e1ca0,0x72f0d82:0x71479b0,0x72f0d8f:0x71471bb}
    for source,target in required.items():
        require(any(t['source']==hex(source) and t['target']==hex(target) for t in transfers), 'Relocated external branch')
    title = next(md.disasm(image.read(0x71479d1,5),0x71479d1))
    require(title.mnemonic=='mov' and title.operands[1].imm==0x7147684, 'Default title reference')
    return {'new_hook_groups':11,'representative_preserved_hooks':len(READABLE_POINTS),
            'programs':programs,'relative_transfers':transfers}, '\n'.join(lines)+'\n'


class Machine:
    STACK = 0x10010000
    HEAP = 0x20000000
    STOP = 0x30000ff0
    ACQUIRE = 0x30000100
    RELEASE = 0x30000200
    CONVERT = 0x30000300
    FORMAT = 0x30000400

    def __init__(self,data):
        self.uc = Uc(UC_ARCH_X86,UC_MODE_32)
        p = pefile.PE(data=data,fast_load=True)
        self.uc.mem_map(p.OPTIONAL_HEADER.ImageBase,(p.OPTIONAL_HEADER.SizeOfImage+4095)&~4095)
        for section in p.sections:
            if section.SizeOfRawData:
                self.uc.mem_write(p.OPTIONAL_HEADER.ImageBase+section.VirtualAddress,section.get_data())
        self.uc.mem_map(0x10000000,0x20000)
        self.uc.mem_map(self.HEAP,0x20000)
        self.uc.mem_map(0x30000000,0x1000)
        self.uc.mem_write(0x30000000,b'\xc3'*0x1000)
        for va,target in [(0x6f2101c,self.ACQUIRE),(0x6f21018,self.RELEASE),(0x6f21004,self.CONVERT)]:self.w32(va,target)
        self.uc.hook_add(UC_HOOK_CODE,self.hook)
        self.reset()

    def r32(self,addr):return struct.unpack('<I',self.uc.mem_read(addr,4))[0]
    def w32(self,addr,value):self.uc.mem_write(addr,struct.pack('<I',value))
    def reg(self,r):return self.uc.reg_read(r)
    def wide(self,addr):
        raw=bytearray()
        for i in range(512):
            pair=bytes(self.uc.mem_read(addr+i*2,2))
            if pair==b'\0\0':return raw.decode('utf-16le')
            raw.extend(pair)
        raise AssertionError('Unterminated wide string')

    def reset(self):
        self.uc.mem_write(0x10000000,bytes(0x20000))
        self.uc.mem_write(self.HEAP,bytes(0x20000))
        self.uc.mem_write(0x72fc8c0,bytes(0x440))
        for reg in (UC_X86_REG_EAX,UC_X86_REG_EBX,UC_X86_REG_ECX,UC_X86_REG_EDX,UC_X86_REG_ESI,UC_X86_REG_EDI,UC_X86_REG_EBP):self.uc.reg_write(reg,0)
        self.uc.reg_write(UC_X86_REG_ESP,self.STACK)
        self.uc.reg_write(UC_X86_REG_EFLAGS,2)
        self.w32(self.STACK,self.STOP)
        self.locks=0;self.events=[];self.stop_at={self.STOP};self.seen=None;self.race=False;self.convert_fail=False
        self.labels=[];self.frames=[];self.controls=[]

    def return_api(self,pop=0,value=None):
        sp=self.reg(UC_X86_REG_ESP); target=self.r32(sp)
        self.uc.reg_write(UC_X86_REG_ESP,sp+4+pop)
        if value is not None:self.uc.reg_write(UC_X86_REG_EAX,value)
        self.uc.reg_write(UC_X86_REG_EIP,target)

    def hook(self,uc,address,size,_):
        if address in self.stop_at:
            self.seen=address;uc.emu_stop();return
        sp=self.reg(UC_X86_REG_ESP)
        if address==0x71471ca: # cdecl memcpy used by the unchanged old-slot reader
            dest,source,n=[self.r32(sp+i) for i in (4,8,12)]
            uc.mem_write(dest,bytes(uc.mem_read(source,n)));self.return_api(value=dest)
        elif address==self.ACQUIRE:
            require(self.r32(sp+4)==0x72fc8c0 and self.locks==0,'Acquire lock contract')
            self.locks=1;self.events.append('acquire')
            if self.race:self.w32(0x72fc8c4,0)
            self.return_api(4)
        elif address==self.RELEASE:
            require(self.r32(sp+4)==0x72fc8c0 and self.locks==1,'Release lock contract')
            self.locks=0;self.events.append('release');self.return_api(4)
        elif address==self.CONVERT:
            cp,flags,source,n,dest,capacity=[self.r32(sp+i) for i in (4,8,12,16,20,24)]
            require(self.locks==1 and cp==65001 and flags==0 and capacity==511,'UTF-8 conversion ABI')
            raw=bytes(uc.mem_read(source,n)).decode('utf-8',errors='replace').encode('utf-16le')
            count=len(raw)//2
            if self.convert_fail or count>capacity:count=0
            else:uc.mem_write(dest,raw)
            self.events.append('convert');self.return_api(24,count)
        elif address==0x71479b0:
            require(self.locks==0 and self.r32(0x72fc8c4)==0,'Window must open after consume/unlock')
            args=[self.r32(sp+i) for i in (4,8,12)]
            require(args[0]==0x38f and args[2]==0x25,'WebView argument ABI')
            require(self.reg(UC_X86_REG_ECX)==self.HEAP+0x18000,'WebView manager')
            self.events.append({'open':self.wide(args[1])});self.return_api(12,1)
        elif address==self.FORMAT:
            dest,fmt=self.r32(sp+4),self.r32(sp+8)
            if fmt==0x7142cbc: text='CP_AFFIX_'+str(self.r32(sp+12))
            elif fmt==0x714755c:text=self.wide(self.r32(sp+12))+' --'
            elif fmt==0x7147550:text=self.wide(self.r32(sp+12))+' '+str(self.r32(sp+16))
            else:raise AssertionError('Unexpected UI format')
            uc.mem_write(dest,(text+'\0').encode('utf-16le'));self.return_api(value=len(text))
        elif address==0x7143640:
            self.controls.append(self.wide(self.r32(sp+8)));self.return_api(value=self.HEAP+0x16000)
        elif address==0x71463e9:
            self.labels.append(self.wide(self.r32(sp+8)));self.return_api()
        elif address in (0x71455b2,0x71464aa):
            self.return_api(value=1)
        elif address==0x3855fc0:
            self.frames.append(self.r32(sp+4));self.return_api(20)

    def run(self,start,stops=()):
        self.stop_at={self.STOP,*stops};self.seen=None
        self.uc.emu_start(start,0,count=100000)
        require(self.seen in self.stop_at,'Emulation did not reach an expected exit')
        return self.seen


def emulate(data):
    m=Machine(data);results=[]
    def passed(name):results.append(name)
    # Run the original reader from its category loads through the injected parser.
    for case,magic,flags,valid in [('distinct old and FAM1',b'FAM1',1,True),('missing FAM1',b'NONE',1,False),('flags clear',b'FAM1',0,False)]:
        m.reset(); packet=m.HEAP; m.uc.mem_write(packet,bytes(0x200))
        m.uc.mem_write(packet+0x50,struct.pack('<6I',91001,92002,93003,94004,95005,96006))
        m.uc.mem_write(packet+0x1e0,magic+struct.pack('<IHB',15200,6,flags)+b'\0'+struct.pack('<8H',101,202,303,404,505,606,707,808)+struct.pack('<I',14100))
        m.uc.reg_write(UC_X86_REG_EDI,packet);m.uc.mem_write(m.STACK+0xf,b'\1')
        m.run(0x7144de5,[0x7144fde])
        fields=[m.r32(m.STACK+x) for x in (0x90,0x88,0x8c)]
        require(fields==([15200,14100,6] if valid else [0,0,0]),'Final displayed score/core/rank')
        require(bytes(m.uc.mem_read(m.STACK+0x2e,1))==(b'\1' if valid else b'\0'),'Display validity')
        if valid:require([m.r32(m.STACK+0x4c+n*4) for n in range(8)]==[101,202,303,404,505,606,707,808],'Eight categories')
        passed(case)
    for rank,name in enumerate(['探索','开拓','无畏','征服','战绝','英杰','武炼']):
        m.reset();m.w32(0x7148dd0,rank);m.w32(m.STACK+0x10,m.HEAP);m.run(0x7147700)
        require(m.wide(m.HEAP)==name,'Tier label');passed('tier '+str(rank))
    for score,rank in [(0,0),(2499,0),(2500,1),(4999,1),(5000,2),(7500,3),(10000,4),(12500,5),(14500,6),(99999,6)]:
        m.reset();m.w32(0x7148dd0,0xffffffff);m.w32(0x7148dd4,score);m.w32(m.STACK+0x10,m.HEAP);m.run(0x7147700)
        require(m.wide(m.HEAP)==['探索','开拓','无畏','征服','战绝','英杰','武炼'][rank],'Tier fallback threshold')
        passed('threshold '+str(score))
    for valid,page,job,rank in [(False,0,0,0),(False,1,0,0),(True,0,0,0),(True,1,14,6),(True,0,99,99)]:
        m.reset();m.w32(m.HEAP+0x17000,m.FORMAT);m.uc.reg_write(UC_X86_REG_EBP,m.HEAP+0x17000)
        m.uc.reg_write(UC_X86_REG_ESP,m.STACK-16)
        m.uc.mem_write(0x7148d72,bytes([valid]));m.uc.mem_write(0x7148918,b'\0')
        m.w32(0x714b68c,page);m.w32(0x7148d78,job);m.w32(0x7148dd0,rank)
        for n in range(8):m.w32(0x7148d90+n*4,(n+1)*101)
        m.run(0x7147750,[0x71448d9])
        names=['装备','打造','附魔','徽章','装扮','宠物','勋章','收集']
        expected=[names[n]+(' '+str((n+1)*101) if valid else ' --') for n in range(page*4,page*4+4)]
        require(m.labels==expected and m.controls[0]=='J','Actual drawing path / missing score rendering')
        group=[0,1,2,3,4,2,5,1,3,0,3,0,6,7,4][job if job<15 else 0]
        require(m.frames==([32+group*7+min(rank,6)] if valid else []),'Profession badge frame')
        passed(f'draw valid={valid} page={page} job={job} rank={rank}')

    def receive(body,*,declared=None,protocol=1,message=0x7f05,packet_size=None,ready=0,fail=False):
        m.reset();header=m.HEAP;payload=header+0x1000;n=len(body) if declared is None else declared
        m.uc.mem_write(header,bytes([protocol])+struct.pack('<HI',message,n+16 if packet_size is None else packet_size)+bytes(9))
        m.uc.mem_write(payload,body);m.w32(0x57f9ad0,payload);m.w32(0x57f9ad4,n);m.w32(0x72fc8c4,ready)
        m.uc.reg_write(UC_X86_REG_EDI,header);m.convert_fail=fail
        saved={r:m.reg(r) for r in (UC_X86_REG_EBX,UC_X86_REG_ESI,UC_X86_REG_EDI,UC_X86_REG_ESP)}
        dest=m.run(0x72f0c00,[0x2523f50,0x72e1ca0])
        require(saved=={r:m.reg(r) for r in saved},'Receive register/stack preservation')
        require(m.locks==0,'Leaked receive lock')
        return dest
    for name,url in [('normal','/fame-rank?t=fixture'),('UTF-8','/fame-rank?q=测试角色'),('maximum','x'*480)]:
        encoded=url.encode('utf-8');body=b'INVR'+struct.pack('<H',len(encoded))+encoded
        require(receive(body)==0x2523f50,'Valid URL not consumed')
        require(m.r32(0x72fc8c4)==1 and m.wide(0x72fc8d0)==url,'Ready UTF-16 buffer')
        require(m.events==['acquire','convert','release'],'Receive lock order');passed('INVR '+name)
    for name,body,kwargs in [
        ('short',b'INVR\0\0',{}),('too long',b'INVR'+struct.pack('<H',481)+b'x'*481,{}),
        ('length mismatch',b'INVR'+struct.pack('<H',2)+b'x',{}),('zero length',b'INVR\0\0x',{}),
        ('other magic',b'ABCD\1\0x',{}),('other protocol',b'INVR\1\0x',{'protocol':0}),
        ('other message',b'INVR\1\0x',{'message':0x7f06}),('packet mismatch',b'INVR\1\0x',{'packet_size':99})]:
        require(receive(body,**kwargs)==0x72e1ca0 and m.r32(0x72fc8c4)==0 and not m.events,'Invalid packet must transparently fall through')
        passed('INVR '+name)
    require(receive(b'INVR\1\0x',fail=True)==0x2523f50 and m.r32(0x72fc8c4)==0,'Conversion failure')
    passed('INVR conversion failure unlock')
    sequence='/fame-rank?t=receive-then-tick';encoded=sequence.encode()
    require(receive(b'INVR'+struct.pack('<H',len(encoded))+encoded)==0x2523f50,'Receive/Tick setup')
    m.w32(0x56a3798,m.HEAP+0x18000);m.run(0x72f0d00,[0x71471bb])
    require(m.events==['acquire','convert','release','acquire','release',{'open':sequence}], 'End-to-end lock/buffer handoff')
    passed('INVR to Tick continuous handoff')
    for name,ready,manager,race in [('empty',0,True,False),('ready',1,True,False),('missing manager',1,False,False),('ready cleared under lock',1,True,True)]:
        m.reset();m.w32(0x72fc8c4,ready);url='/fame-rank?t=tick'
        m.uc.mem_write(0x72fc8d0,(url+'\0').encode('utf-16le'));m.w32(0x56a3798,m.HEAP+0x18000 if manager else 0);m.race=race
        m.run(0x72f0d00,[0x71471bb]);require(m.reg(UC_X86_REG_ESP)==m.STACK and m.locks==0,'Tick state preservation')
        opens=[e['open'] for e in m.events if isinstance(e,dict)]
        require(opens==([url] if ready and manager and not race else []),'Tick open behavior')
        require(m.r32(0x72fc8c4)==0,'Tick ready consumed');passed('Tick '+name)
    # Real call-site and all inherited chained gates execute inside Unicorn.
    for protocol,message,expected in [(0,0x7f30,1),(1,0x05d8,1),(1,0x7f05,0)]:
        m.reset();m.uc.mem_write(m.HEAP,bytes([protocol]));m.uc.reg_write(UC_X86_REG_EDI,m.HEAP)
        m.w32(m.STACK,message);m.run(0x2523a13,[0x2523a18])
        require(m.reg(UC_X86_REG_EAX)==expected and m.reg(UC_X86_REG_ESP)==m.STACK+4,'Inherited gate return / ret 4 ABI')
        passed(f'gate C{protocol}/{message:#x}')
    return {'passed':len(results),'cases':results}


def windows_image_mapping(path):
    require(os.name=='nt','Windows SEC_IMAGE_NO_EXECUTE verification is required')
    kernel=ctypes.WinDLL('kernel32',use_last_error=True)
    kernel.CreateFileW.argtypes=[ctypes.c_wchar_p,ctypes.c_uint32,ctypes.c_uint32,ctypes.c_void_p,ctypes.c_uint32,ctypes.c_uint32,ctypes.c_void_p]
    kernel.CreateFileW.restype=ctypes.c_void_p
    kernel.CreateFileMappingW.argtypes=[ctypes.c_void_p,ctypes.c_void_p,ctypes.c_uint32,ctypes.c_uint32,ctypes.c_uint32,ctypes.c_wchar_p]
    kernel.CreateFileMappingW.restype=ctypes.c_void_p
    kernel.CloseHandle.argtypes=[ctypes.c_void_p]
    file=kernel.CreateFileW(str(path.resolve()),0x80000000,1,None,3,0x80,None)
    require(file not in (None,ctypes.c_void_p(-1).value),'CreateFileW failed')
    section=None
    try:
        section=kernel.CreateFileMappingW(file,None,0x11000002,0,0,None)
        require(section is not None,f'SEC_IMAGE_NO_EXECUTE error {ctypes.get_last_error()}')
    finally:
        if section:kernel.CloseHandle(section)
        kernel.CloseHandle(file)
    return {'passed':True,'method':'CreateFileMappingW','flags':'SEC_IMAGE_NO_EXECUTE | PAGE_READONLY','executable_started':False}


def neutral_urls(before,after,receipt):
    marker=b'http'+b'://www.winimage.com/zLibDll'
    image=recipe.Image(after)
    allowed={image.offset(va,len(marker)) for va in (0x4998311,0x499836f)}
    for off in allowed:require(before[off:off+len(marker)]==after[off:off+len(marker)]==marker,'Library attribution altered')
    official = [(0x490ce38,102,'c56ef6c53e64f20031588e7c523939c8ede638cbb2debaa4989647b9536f287a'),
                (0x6b4e148,120,'53011358977dcb765c5da837b829ac9d890f30c437e60d54685b6a1870e95077'),
                (0x6b4e1c0,64,'323522d884795c2ceea2432962332abe498bd4f50d0fa6118645d398c816ebab'),
                (0x6b4e200,66,'4ee91c68b7a1476554293ba1a482d475659d6fa3453a3a0ab02d402d5b1c4291')]
    for off,size,digest in official:
        require(before[off:off+size]==after[off:off+size] and sha(after[off:off+size])==digest,'Original official URL altered')
    for pattern in [b'http://',b'https://','http://'.encode('utf-16le'),'https://'.encode('utf-16le')]:
        found={m.start() for m in re.finditer(re.escape(pattern),after)}
        expected = allowed if pattern==b'http://' else ({x[0] for x in official} if b'\0' in pattern else set())
        require(found <= expected,'Unexpected hardcoded URL')
        for item in receipt['patch_ranges']:
            require(pattern not in after[item['offset']:item['offset']+item['size']],'URL in modified region')
    for path in (recipe.ROOT/'xui').glob('*.xui'):
        require(not re.search(rb'https?://',path.read_bytes(),re.I),'URL in XUI')
    return {'passed':True,'retained_library_url_offsets':sorted(allowed),
            'retained_official_utf16_url_offsets':[x[0] for x in official],'introduced_business_urls':0}


def verify(input_path,output_path,npk_path,evidence):
    before,after=input_path.read_bytes(),output_path.read_bytes()
    receipt=structural(before,after)
    static,text=disassembly(after)
    evidence.parent.mkdir(parents=True,exist_ok=True)
    evidence.with_suffix('.disasm.txt').write_text(text,encoding='utf-8')
    tests=emulate(after)
    native=windows_image_mapping(output_path)
    urls=neutral_urls(before,after,receipt)
    npk=npk_path.read_bytes()
    require(len(npk)==209370 and sha(npk)==recipe.NPK_SHA256,'Fame artwork identity')
    result={'passed':True,'variant':receipt['variant'],'bytes':len(after),'sha256':sha(after),
            'unauthorized_changed_bytes':0,'static':static,'unicorn':tests,'windows_image_mapping':native,'urls':urls,
            'npk':{'bytes':len(npk),'sha256':sha(npk)},'live_game_acceptance':False}
    evidence.write_text(json.dumps(result,ensure_ascii=False,indent=2),encoding='utf-8')
    return result


if __name__=='__main__':
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument('input',type=Path);parser.add_argument('output',type=Path)
    parser.add_argument('--npk',required=True,type=Path);parser.add_argument('--evidence',required=True,type=Path)
    args=parser.parse_args()
    result=verify(args.input,args.output,args.npk,args.evidence)
    print(json.dumps({'passed':True,'variant':result['variant'],'sha256':result['sha256'],'unicorn_cases':result['unicorn']['passed']},indent=2))
