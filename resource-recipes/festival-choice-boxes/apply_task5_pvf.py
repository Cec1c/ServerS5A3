"""Repair the audited gift box scripts in a new PVF using PVF-CLI schema 2."""
import argparse
import hashlib
import json
import os
import subprocess
import tempfile
from pathlib import Path

# Per-entry hashes also permit applying this recipe after unrelated PVF edits.
INPUTS = {
    "stackable/10088001/10088316.stk": "b42a8d3f4e5f671880227ef521cc8c42ac98541b85982db3c2414c5d84f9084d",
    "stackable/10092001/10092467.stk": "f00412f69335f3653c32ec97f7bd7f7baaf9da676b9a496f658c5488aa2a1895",
    "stackable/10092001/10092954.stk": "9333661eabe380999d9fc9264f16a64a8422c58cc27d7a6508cd4b9981849317",
    "stackable/10097001/10098000.stk": "c21ee41c93b3f94ee17a7934b2b905928aac382f9b90bd212171afcba203cf2c",
    "stackable/10098001/10098443.stk": "552982beb8c42a7b6aacd680fbf825c52d4a7c9240c9377395b5428fb9b789ed",
    "stackable/10101001/10101818.stk": "08fd45f9ca367fa63f2388863c00c1e8a423d8aab73f31f1350fba96207a5569",
    "stackable/10147001/10147905.stk": "80c3bd3a2e75cec5cf4eecf6a63bd2b8d4d0dfd8743aafeff97717a0ca79de9c",
    "stackable/10150001/10150677.stk": "804a532fcc2d7cfc6832595c935ae30d4795a28aded7a50210f5f6721298c5c0",
    "stackable/10150001/10150807.stk": "e51e252c729976dda4ed023944962a5002670d5ec6f2dad97412af788161cbca",
    "stackable/10154001/10154614.stk": "0940d0ca3689e3624c2e9dcc0b0c9b10997015444103614ca94eaa7951e9959a",
    "stackable/10158001/10158713.stk": "433ab9c9d23b079365d3de6c377c4bd3ed3364d5545b7b6e3ee1829fbe31049e",
    "stackable/10160001/10160273.stk": "96c8b2967bc388489175f95ca96eaecc4dc90f6872768f79780b03c0c809db29",
    "stackable/10160001/10160405.stk": "30b792475d6e15caa7772b30bc34133eb281803822395b7287af7141b43d2627",
    "stackable/10303001/10303020.stk": "29e5aa48a25f2a4cc0b0ab7f30f6c1b835ca9385d563f24a6bff070b80d4c3f2",
    "stackable/10303001/10303924.stk": "3a2831bc4b2660481122e10a31807494a6994e07b3b7072b391269d057c227cd",
    "stackable/10305001/10305148.stk": "eb99388b183ce61d67516fbdd341c6d6c45bedf6946037c888790d2b6bc67a01",
    "stackable/10305001/10305591.stk": "c5b9b7d7617ab46a8a7cbde598bd86acc170be914d172f8232f8133ff4c9e069",
    "stackable/490001001/chn_490001919.stk": "4e24c91a9cff700aa4cc2cba1209299ec83df73d5a2665700300aa5a9fd4c763",
    "stackable/490004001/chn_490004382.stk": "4f0f229bd5247671c7aed9bb397820170e6e82213e8526113d0c20eddd310faf",
    "stackable/10154001/10154407.stk": "fbeeaec0b66f666503d945676bc0cbb89b304ca7abd7a9a53216010b4c008075",
    "stackable/10158001/10158480.stk": "01f837de1e34f4e4bd24ae069cd33967fda7d07548b54ced43698102bd3ebfb0"
}

def entry_tag(token):
    return token.get("text") if token["type"] == 3 else None

def corrected_tokens(path, tokens):
    if path.endswith("chn_490004382.stk"):
        for token in tokens:
            tag = entry_tag(token)
            if tag in {"[stackble]", "[/stackble]"}:
                token["text"] = tag.replace("stackble", "stackable")
                del token["payload_u32"]
    elif path.endswith("chn_490001919.stk"):
        # Remove the incomplete first header through the first category header.
        # Preserve the original location restriction and the five populated groups.
        start = next(i for i,t in enumerate(tokens) if entry_tag(t) == "[booster category num]")
        stop = next(i for i,t in enumerate(tokens) if entry_tag(t) == "[action usable place]")
        del tokens[start:stop]
    elif path.endswith(("/10154407.stk", "/10158480.stk")):
        # Preserve +12 on the weapons. Companions in these rows are indexed
        # stackables, which cannot carry an equipment instance attribute.
        tickets = {10154426, 10154427, 10158496, 10158509}
        i = 0
        while i < len(tokens):
            if entry_tag(tokens[i]) != "[equipment]":
                i += 1
                continue
            end = next(j for j in range(i+1,len(tokens)) if entry_tag(tokens[j]) == "[/equipment]")
            pairs = tokens[i+1:end]
            rewritten = []
            previous = None
            for a,b in zip(pairs[::2], pairs[1::2], strict=True):
                kind = "stackable" if a["payload_u32"] in tickets else "equipment"
                if kind != previous:
                    if previous:
                        rewritten.append({"type":3,"text":f"[/{previous}]"})
                    rewritten.append({"type":3,"text":f"[{kind}]"})
                    previous = kind
                rewritten.extend((a,b))
            rewritten.append({"type":3,"text":f"[/{previous}]"})
            tokens[i:end+1] = rewritten
            i += len(rewritten)
    else:
        # selection_num=0 grants every row. Repeated stackable IDs represent
        # multiple units. Express the same multiset as unique ID/quantity pairs.
        i=0
        while i < len(tokens):
            if entry_tag(tokens[i]) != "[stackable]":
                i+=1
                continue
            end=next(j for j in range(i+1,len(tokens)) if entry_tag(tokens[j]) == "[/stackable]")
            values=tokens[i+1:end]
            if len(values)%2 or any(t["type"]!=0 for t in values):
                raise ValueError(f"Unexpected reward pairs in {path}")
            totals={}
            for a,b in zip(values[::2],values[1::2]):
                item,count=a["payload_u32"],b["payload_u32"]
                totals[item]=totals.get(item,0)+count
            pairs=[{"type":0,"payload_u32":v} for pair in totals.items() for v in pair]
            tokens[i+1:end]=pairs
            i+=len(pairs)+2
    return [{k:t[k] for k in ("type","payload_u32")} if "payload_u32" in t else {"type":t["type"],"text":t["text"]} for t in tokens]

def main():
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--input", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--cli", default=os.getenv("PVF_CLI", "pvf.exe"))
    args=parser.parse_args()
    src,dst=args.input.resolve(strict=True),args.output.resolve()
    if dst.exists() or src==dst:
        parser.error("output must be a new file")
    with tempfile.TemporaryDirectory(dir=dst.parent,prefix="task5-pvf-") as temp:
        root=Path(temp)
        exported=root/"export"
        subprocess.run([args.cli,"export","--pvf",src,"--format","tokens","--out",exported,
                        *[v for path in INPUTS for v in ("--path",path)]],check=True,stdout=subprocess.DEVNULL)
        edits=[]
        for path,expected in INPUTS.items():
            data=json.loads((exported/(path+".tokens.json")).read_bytes())
            if data["raw_sha256"]!=expected:
                raise ValueError(f"Source script changed: {path}")
            edits.append({"path":path,"before_sha256":expected,"data_type":1,
                          "tokens":corrected_tokens(path,data["tokens"])})
        plan=root/"plan.json"
        h=hashlib.sha256()
        with src.open("rb") as stream:
            for chunk in iter(lambda: stream.read(1<<20), b""):
                h.update(chunk)
        digest=h.hexdigest()
        plan.write_text(json.dumps({"schema":2,"input_sha256":digest,"edits":edits},ensure_ascii=False),encoding="utf8")
        for command in ("patch","verify"):
            receipt = subprocess.check_output([args.cli,command,"--pvf",src,"--out",dst,"--plan",plan])
            print(receipt.decode("utf8").strip())

if __name__=="__main__":
    main()
