"""Defer the female priest awakening check until cinematic 6017 ends (PVF-CLI schema 2)."""
import argparse
import hashlib
import json
import os
import struct
import subprocess
import tempfile
from pathlib import Path

ENTRY = "map/cataclysm/firstawakening/priest_f/action/57998.act"
BEFORE_SHA256 = "b365f6c17410f2545524925bf1a8aa15ce56b139927d1a199f78e1c083388e4f"
INSERT_AT = 34  # Immediately after the opening tag of Trigger 1.


def tag(text):
    return {"type": 3, "text": text}


DISABLE = [tag("[ENABLE]"), tag("[OFF]")]
TAIL = [
    tag("[TRIGGER]"), tag("[ON END CINEMATIC]"), {"type": 0, "payload_u32": 6017},
    tag("[DO BEHAVIOR]"), tag("[ME]"), {"type": 0, "payload_u32": 9}, tag("[/TRIGGER]"),
    tag("[BEHAVIOR]"), tag("[TRIGGER]"), {"type": 0, "payload_u32": 1},
    tag("[ON]"), tag("[/BEHAVIOR]"),
]


def raw_sha256(tokens):
    raw = b"".join(struct.pack("<BI", t["type"], t["payload_u32"]) for t in tokens)
    return hashlib.sha256(raw).hexdigest()


def check_tokens(expected, actual):
    if len(actual) != 403:
        raise ValueError(f"{ENTRY}: expected 403 tokens, got {len(actual)}")
    for index, (want, got) in enumerate(zip(expected, actual, strict=True)):
        # Original payloads are exact. New tags resolve by text in this PVF.
        if any(got.get(key) != value for key, value in want.items()):
            raise ValueError(f"{ENTRY}: unexpected token {index}: {got}, expected {want}")


def corrected_tokens(data):
    tokens = data["tokens"]
    if data["raw_sha256"] != raw_sha256(tokens):
        raise ValueError(f"{ENTRY}: token export does not match raw_sha256")

    # For idempotence, undo exactly our insertions and authenticate the original.
    patched = len(tokens) == 403
    base = tokens
    if patched:
        base = tokens[:INSERT_AT] + tokens[INSERT_AT + len(DISABLE):-len(TAIL)]
    if len(base) != 389 or raw_sha256(base) != BEFORE_SHA256:
        raise ValueError(f"{ENTRY}: before_sha256 mismatch, unknown script revision")
    if base[INSERT_AT - 1].get("text") != "[TRIGGER]":
        raise ValueError(f"{ENTRY}: missing Trigger 1")

    original = [{"type": t["type"], "payload_u32": t["payload_u32"]} for t in base]
    expected = original[:INSERT_AT] + DISABLE + original[INSERT_AT:] + TAIL
    if patched:
        check_tokens(expected, tokens)
        return None
    return expected


def read_entry(cli, pvf, out):
    subprocess.run([cli, "read", "--pvf", pvf, "--path", ENTRY, "--format", "tokens",
                    "--out", out], check=True)
    return json.loads(out.read_bytes())


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--input", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--cli", default=os.getenv("PVF_CLI", "pvf.exe"))
    args = parser.parse_args()
    src, dst = args.input.resolve(strict=True), args.output.absolute()
    if os.path.lexists(dst):
        parser.error("output must be a new file")
    dst.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=dst.parent, prefix="pvf-57998-") as temp:
        root = Path(temp)
        tokens = corrected_tokens(read_entry(args.cli, src, root / "before.json"))
        if tokens is None:
            print(f"{ENTRY}: already patched (403 tokens), no output created")
            return

        digest = hashlib.sha256()
        with src.open("rb") as stream:
            for chunk in iter(lambda: stream.read(1 << 20), b""):
                digest.update(chunk)
        edit = {"path": ENTRY, "before_sha256": BEFORE_SHA256, "data_type": 1, "tokens": tokens}
        plan = root / "plan.json"
        plan.write_text(json.dumps({"schema": 2, "input_sha256": digest.hexdigest(),
                                    "edits": [edit]}), encoding="utf8")
        candidate = root / "Script.pvf"
        for command in ("patch", "verify"):
            receipt = subprocess.check_output([args.cli, command, "--pvf", src, "--out", candidate,
                                               "--plan", plan])
            print(receipt.decode("utf8").strip())
        after = read_entry(args.cli, candidate, root / "after.json")
        verified = json.loads(receipt)
        if verified["changed_entries"] != 1 or verified["entry_sha256"] != {ENTRY: after["raw_sha256"]}:
            raise ValueError(f"Expected exactly one verified edit to {ENTRY}")
        check_tokens(tokens, after["tokens"])
        os.link(candidate, dst)  # Publish only verified data, never replace an existing path.
        print(f"{ENTRY}: 389 -> 403 tokens verified, raw_sha256={after['raw_sha256']}, output={dst}")


if __name__ == "__main__":
    main()
