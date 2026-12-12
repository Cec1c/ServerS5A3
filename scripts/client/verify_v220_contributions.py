"""Check V220 native raid notice delivery offline with Unicorn."""
import argparse
import json
from pathlib import Path
import sys

import v220_contributions as fix

sys.path.insert(0, str(Path(__file__).resolve().parent / "r195-receivers"))
from verify_receivers import native


def verify(source, candidate, notice):
    if not __debug__:
        raise RuntimeError("verification requires assertions")
    rebuilt, receipt = fix.build(source, notice=notice)
    assert candidate == rebuilt, "candidate differs from requested build"
    ops = [103, 511, 512, 515, 516, *range(518, 527), *range(576, 581), *range(588, 592),
           625, 626, 627, 855, 1278, 1367, 1496]
    before = native(source, [0, 1], ops, max_steps=8192)
    after = native(candidate, [0, 1], ops, max_steps=8192)
    assert len(before) == len(after) == 2 * len(ops)
    assert before[ops.index(626)] == 0 and after[ops.index(626)] == 1
    assert [i for i in range(len(after)) if before[i] != after[i]] == [ops.index(626)]
    assert after[ops.index(511)] == after[len(ops) + ops.index(1496)] == 1
    receipt["receiver_pairs"] = len(after)
    return receipt


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--input", type=Path, required=True)
    parser.add_argument("--candidate", type=Path, required=True)
    parser.add_argument("--notice", action="store_true")
    args = parser.parse_args()
    print(json.dumps(verify(args.input.read_bytes(), args.candidate.read_bytes(), args.notice), indent=2))
