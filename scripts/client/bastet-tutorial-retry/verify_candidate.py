"""Rebuild and emulate the Bastet tutorial retry candidate; requires Unicorn."""
import argparse, json, struct, sys
from pathlib import Path
sys.dont_write_bytecode=True
sys.path.insert(0,str(Path(__file__).resolve().parent))
import build_candidate as b
from unicorn import Uc, UC_ARCH_X86, UC_MODE_32, UC_HOOK_CODE
from unicorn.x86_const import *
PAGE=0x1000
PANEL,MGR,RAID,RAIDINFO,DUNGEON,BUTTON,VTABLE=0x10000000,0x10010000,0x10020000,0x10030000,0x10040000,0x10050000,0x10060000
STACK,SENTINEL=0x20000000,0x30000000
INPUT_HOOK=0x6EB1196
STUBS={0x1FA2790:'b800000011c3',0x2525F90:'a1f0ff0010c3',0x1A55570:'a0f4ff0010c3',
       VTABLE+0x100:'c20400',VTABLE+0x200:'c20400'}
class Emu:
    def __init__(self,image,secs):
        self.u=Uc(UC_ARCH_X86,UC_MODE_32);self.calls=[]
        for base in {b.SECTION_VA,0x32B4000,0x1FA2000,0x2525000,0x1A55000,0x56A3000,PANEL,MGR,RAID,RAIDINFO,DUNGEON,BUTTON,VTABLE,0x11000000,0x1000F000,STACK-0x10000,SENTINEL}:
            self.u.mem_map(base,0x10000 if base in (STACK-0x10000,MGR) else PAGE)
        off=b.pe.offset(secs,b.SECTION_VA,PAGE);self.u.mem_write(b.SECTION_VA,bytes(image[off:off+PAGE]))
        off=b.pe.offset(secs,0x32B49C0,7);self.u.mem_write(0x32B49C0,bytes(image[off:off+7]))
        for va,code in STUBS.items():self.u.mem_write(va,bytes.fromhex(code))
        self.u.mem_write(SENTINEL,b'\xf4')
        self.u.hook_add(UC_HOOK_CODE,self.record,begin=VTABLE+0x100,end=VTABLE+0x200)
    def w(self,a,v):self.u.mem_write(a,struct.pack('<I',v))
    def r(self,a):return struct.unpack('<I',self.u.mem_read(a,4))[0]
    def record(self,u,addr,size,_):
        if addr in (VTABLE+0x100,VTABLE+0x200):
            esp=u.reg_read(UC_X86_REG_ESP)
            self.calls.append(('visible' if addr==VTABLE+0x100 else 'enable',self.r(esp+4),u.reg_read(UC_X86_REG_ECX)))
    def setup(self,state=10,owner=True,dungeon=4979,has_dungeon=True,raid=False):
        self.calls=[]
        self.w(PANEL+8,state);self.w(PANEL+0x70C,BUTTON);self.w(BUTTON,VTABLE)
        self.w(VTABLE+8,VTABLE+0x100);self.w(VTABLE+0xC,VTABLE+0x200)
        self.w(0x56A3798,MGR);self.w(MGR+0xC36C,PANEL if owner else PANEL+0x100)
        self.w(0x1000FFF0,DUNGEON if has_dungeon else 0);self.w(DUNGEON+0x19C,dungeon)
        self.w(0x56A3778,RAID if raid else 0);self.w(RAID+4,1);self.w(RAID+8,RAIDINFO);self.w(RAIDINFO+0x24,1)
        self.u.mem_write(0x1000FFF4,b'\x01' if raid else b'\x00')
    def run(self,entry,ecx,args=()):
        regs={UC_X86_REG_EBX:0x1111,UC_X86_REG_ESI:0x2222,UC_X86_REG_EDI:0x3333,UC_X86_REG_EBP:0x4444}
        for k,v in regs.items():self.u.reg_write(k,v)
        esp=STACK-0x100;self.w(esp,SENTINEL)
        for i,v in enumerate(args):self.w(esp+4+4*i,v)
        self.u.reg_write(UC_X86_REG_ESP,esp);self.u.reg_write(UC_X86_REG_ECX,ecx)
        self.u.emu_start(entry,SENTINEL,count=10000)
        assert self.u.reg_read(UC_X86_REG_EIP)==SENTINEL
        assert self.u.reg_read(UC_X86_REG_ESP)==esp+4+4*len(args),'stack'
        assert all(self.u.reg_read(k)==v for k,v in regs.items()),'callee-saved registers'
        return self.u.reg_read(UC_X86_REG_EAX)
def verify(src,candidate):
    rebuilt,receipt=b.build(src);assert bytes(rebuilt)==candidate,'candidate differs from rebuild'
    _,secs=b.pe.headers(candidate);e=Emu(candidate,secs);checks=[]
    def check(name,ok):assert ok,name;checks.append(name)
    for d in range(b.FIRST,b.LAST+1):
        e.setup(dungeon=d);check(f'predicate {d}',e.run(b.LUKE_PREDICATE,PANEL)==2)
        e.setup(dungeon=d);e.run(b.LUKE_APPLY,PANEL);check(f'apply {d} grey only',e.calls==[('enable',0,BUTTON)])
    for d in (b.FIRST,b.LAST):
        e.setup(dungeon=d);e.run(INPUT_HOOK,PANEL,(0,0));check(f'input index0 {d} swallowed',e.calls==[])
    for d in (b.FIRST-1,b.LAST+1,4987,0):
        e.setup(dungeon=d);check(f'other dungeon {d}',e.run(b.LUKE_PREDICATE,PANEL)==0)
        e.setup(dungeon=d);e.run(b.LUKE_APPLY,PANEL);check(f'apply {d} untouched',e.calls==[])
    e.setup(state=9);check('bastet any panel state',e.run(b.LUKE_PREDICATE,PANEL)==2)
    e.setup(state=9,dungeon=0x13C1,raid=True);check('luke still requires state10',e.run(b.LUKE_PREDICATE,PANEL)==0)
    for name,kw in (('foreign panel',{'owner':False}),('no dungeon',{'has_dungeon':False})):
        e.setup(**kw);check(name,e.run(b.LUKE_PREDICATE,PANEL)==0)
    e.setup();check('null panel',e.run(b.LUKE_PREDICATE,0)==0)
    e.setup(dungeon=0x13C1,raid=True);check('luke phase map',e.run(b.LUKE_PREDICATE,PANEL)==1)
    e.setup(dungeon=0x13C1,raid=True);e.run(b.LUKE_APPLY,PANEL)
    check('luke apply hide and disable',e.calls==[('visible',0,BUTTON),('enable',0,BUTTON)])
    e.setup(dungeon=5054,raid=True);check('luke phase0 map',e.run(b.LUKE_PREDICATE,PANEL)==0)
    return {**receipt,'checks':len(checks),'names':checks}
if __name__=='__main__':
    ap=argparse.ArgumentParser();ap.add_argument('--input',type=Path,required=True);ap.add_argument('--candidate-dir',type=Path,required=True);a=ap.parse_args()
    print(json.dumps(verify(a.input.read_bytes(),(a.candidate_dir/'candidate.exe').read_bytes()),indent=2))
