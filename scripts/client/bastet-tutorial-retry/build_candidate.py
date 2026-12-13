"""Exact-input offline Bastet tutorial retry candidate; no deployment or live access."""
import argparse, json, struct, sys
from pathlib import Path
sys.dont_write_bytecode=True
sys.path.insert(0,str(Path(__file__).resolve().parent.parent/'luke-phase2-retry'))
import pe_support as pe
# V220 originals and verified outputs from v220_contributions.py.
INPUTS = {
    "26026e2baf73523c328deb65b117324892d322ee3ae0d5dd35486fe7c9fd9897": (113922048, 'V220 PackA'),
    "3636e15bd69c5c340b1379184cae5005d2ad60777586f6044c88989b5f44c80c": (113922048, 'V220 PackA + rank'),
    "e6ccfa4da7c0ddcc8fdf520ed9ae80af5324c4293ee924fa7f904cf98936e57f": (113922048, 'V220 PackA + notice'),
    "11632dadd5eed1368a5cffe54c5e55dbedc62f9cfb25fbb86b8e34fa6b824638": (113922048, 'V220 PackA + both'),
    "b8175d322d32afea8544b10e52dd2fde1a275ffea73494b4b1eaf66b1af7ad00": (114200576, 'V220 PackB'),
    "a0c5a8fe4c701dc029a7493d992efb287b0c90421e22addd86b47e6d131d21ab": (114200576, 'V220 PackB + rank'),
    "87f188ac4709210aeafafbc1f87f8888be23a46f5f757a48e14f16a3f2473a09": (114200576, 'V220 PackB + notice'),
    "9198a921e16d13c3653e7e5883b2f4c83f25f632f0aa113803f6faace386b09c": (114200576, 'V220 PackB + both'),
}
SECTION=b'.lkrtry\0'
SECTION_VA=0x6EB1000
SECTION_USED=0x203
CODE_VA=SECTION_VA+0x210
FIRST,LAST=4979,4985
LUKE_PREDICATE=0x6EB1000
LUKE_APPLY=0x6EB1128
LUKE_APPLY_HIDE=0x6EB1138
SITES={'predicate':(LUKE_PREDICATE,bytes.fromhex('5356578bf9')),
       'apply':(LUKE_APPLY,bytes.fromhex('568bf1e8d0feffff'))}
CONTEXT={LUKE_APPLY_HIDE:bytes.fromhex('8b8e0c070000'),
         0x359EE40:bytes.fromhex('e92f239103'),0x35A9170:bytes.fromhex('e8ef7f9003'),
         0x359BAA0:bytes.fromhex('e9f1569103'),0x359C042:bytes.fromhex('e97a519103'),
         0x359C1F0:bytes.fromhex('558bec8b4508898184070000'),0x32B49C0:bytes.fromhex('8b816cc30000c3')}
class Code:
    def __init__(self,va):self.va,self.b,self.labels,self.fix=va,bytearray(),{},[]
    def raw(self,s):self.b.extend(bytes.fromhex(s))
    def imm(self,op,v):self.raw(op);self.b.extend(struct.pack('<I',v))
    def label(self,n):assert n not in self.labels;self.labels[n]=len(self.b)
    def branch(self,op,d):self.raw(op);self.fix.append((len(self.b),d));self.b.extend(bytes(4))
    def call(self,d):self.branch('e8',d)
    def jump(self,d):self.branch('e9',d)
    def je(self,d):self.branch('0f84',d)
    def jne(self,d):self.branch('0f85',d)
    def done(self):
        for off,d in self.fix:
            dest=self.va+self.labels[d] if isinstance(d,str) else d
            struct.pack_into('<i',self.b,off,dest-self.va-off-4)
        return bytes(self.b)
def helpers(va):
    c=Code(va)
    # Same callee-saved prologue as the Luke predicate; non-matches continue there.
    c.label('predicate');c.raw(SITES['predicate'][1].hex())
    c.raw('85ff');c.je('luke')
    c.raw('8b0d98376a05 85c9');c.je('luke')
    c.call(0x32B49C0);c.raw('3bc7');c.jne('luke')
    c.call(0x1FA2790);c.raw('8bc8');c.call(0x2525F90) # native refresh current-dungeon lookup
    c.raw('85c0');c.je('luke')
    c.raw('8b809c010000') # dungeon record ID
    c.imm('3d',FIRST);c.branch('0f82','luke')
    c.imm('3d',LAST);c.branch('0f87','luke')
    # 2 = grey only; Luke keeps 1 = hide and disable. Input hooks block any nonzero.
    c.raw('b802000000 5f5e5b c3')
    c.label('luke');c.jump(LUKE_PREDICATE+5)
    c.label('apply');c.raw('56 8bf1');c.call(LUKE_PREDICATE);c.raw('85c0');c.je('apply_done')
    c.raw('83f802');c.jne(LUKE_APPLY_HIDE)
    c.raw('8b8e0c070000 85c9');c.je('apply_done')
    c.raw('8b01 6a00 ff500c') # native retry enable(0), as refresh does when retry is unavailable
    c.label('apply_done');c.raw('5e c3')
    code=c.done();return code,{k:va+v for k,v in c.labels.items()}
def section(src):
    p=struct.unpack_from('<I',src,0x3c)[0];opt=p+24
    table=opt+struct.unpack_from('<H',src,p+20)[0]
    for i in range(struct.unpack_from('<H',src,p+6)[0]):
        h=table+40*i
        if src[h:h+8]==SECTION:return h,opt
    raise AssertionError('missing .lkrtry')
def build(src):
    if not __debug__:
        raise RuntimeError("candidate checks require assertions")
    sha = pe.sha(src)
    if sha not in INPUTS or len(src) != INPUTS[sha][0]:
        raise ValueError("unsupported V220 input EXE")
    opt,secs=pe.headers(src);hdr,_=section(src)
    vsize,rva,rawsize,raw=struct.unpack_from('<IIII',src,hdr+8)
    assert (pe.IMAGE_BASE+rva,vsize,rawsize,struct.unpack_from('<I',src,hdr+36)[0])==(SECTION_VA,SECTION_USED,0x1000,0x60000020)
    for va,original in CONTEXT.items():
        off=pe.offset(secs,va,len(original));assert src[off:off+len(original)]==original,hex(va)
    code,entries=helpers(CODE_VA)
    start=raw+CODE_VA-SECTION_VA;end=start+len(code)
    assert end<=raw+rawsize and not any(src[raw+SECTION_USED:raw+rawsize])
    out=bytearray(src);out[start:end]=code
    ranges=[(hdr+8,hdr+12),(opt+64,opt+68),(start,end)]
    for k,(va,original) in SITES.items():
        off=pe.offset(secs,va,len(original));assert src[off:off+len(original)]==original
        out[off:off+len(original)]=b'\xe9'+struct.pack('<i',entries[k]-va-5)+b'\x90'*(len(original)-5)
        ranges.append((off,off+len(original)))
    struct.pack_into('<I',out,hdr+8,CODE_VA-SECTION_VA+len(code))
    struct.pack_into('<I',out,opt+64,pe.checksum(out,opt+64))
    last=0
    for lo,hi in sorted(ranges):assert src[last:lo]==out[last:lo];last=hi
    assert src[last:]==out[last:]
    return out,{'input_sha256':sha,'input':INPUTS[sha][1],'output_sha256':pe.sha(out),'size':len(out),'code_va':hex(CODE_VA),'code_size':len(code),
                'entries':{k:hex(v) for k,v in entries.items()},'sites':{k:hex(v[0]) for k,v in SITES.items()},
                'allowed_ranges':sorted(ranges),'dungeons':[FIRST,LAST],'status':'offline_candidate_not_deployed',
                'scope':'Shared result panel (any state) and current dungeon 4979..4985: retry button disabled (grey) and index0 submission blocked by the existing Luke input hooks. Luke behavior and other dungeons unchanged.'}
if __name__=='__main__':
    ap=argparse.ArgumentParser();ap.add_argument('--input',type=Path,required=True);ap.add_argument('--output',type=Path,required=True);a=ap.parse_args()
    assert not a.output.exists(),'new output directory required'
    data,r=build(a.input.read_bytes());a.output.mkdir(parents=True)
    with (a.output / "candidate.exe").open("xb") as stream:
        stream.write(data)
    if pe.sha((a.output / "candidate.exe").read_bytes()) != r["output_sha256"]:
        raise ValueError("candidate readback failed")
    (a.output/'build.json').write_text(json.dumps(r,indent=2)+'\n',encoding='utf-8')
    print(json.dumps(r))
