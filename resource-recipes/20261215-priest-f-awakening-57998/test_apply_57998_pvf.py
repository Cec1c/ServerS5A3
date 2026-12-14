"""Synthetic token exports, with no PVF or external executable required."""
import unittest
from unittest.mock import patch

import apply_57998_pvf as recipe


def fixture():
    # Distinct block bodies make any reordering observable. Trigger 1 starts at 33.
    values = []
    for i in range(16):
        values.extend(["[TRIGGER]", i, "[/TRIGGER]"])
        if i < 9:
            values.extend(["[BEHAVIOR]", i])
            if i == 0:
                values.extend([0] * 27)
            if i == 1:
                values.extend(["[TRIGGER]", 2, "[ON]"])  # A reference, not a definition.
            values.append("[/BEHAVIOR]")
    values[-1:-1] = [7] * (389 - len(values))
    return [{"type": 3, "text": v} if isinstance(v, str) else {"type": 0, "payload_u32": v}
            for v in values]


def blocks(tokens):
    result = {"TRIGGER": [], "BEHAVIOR": []}
    start = 0
    for i, token in enumerate(tokens):
        if token.get("text") in ("[/TRIGGER]", "[/BEHAVIOR]"):
            result[token["text"][2:-1]].append(tokens[start:i + 1])
            start = i + 1
    return result


class AwakeningRecipeTest(unittest.TestCase):
    def export(self, tokens):
        rows = []
        for token in tokens:
            row = token.copy()
            if row["type"] == 3:
                if "text" in row:
                    row["payload_u32"] = self.strings.setdefault(row["text"], len(self.strings) + 100)
                else:
                    row["text"] = next(k for k, v in self.strings.items() if v == row["payload_u32"])
            rows.append(row)
        return {"tokens": rows, "raw_sha256": recipe.raw_sha256(rows)}

    def setUp(self):
        self.strings = {}
        self.source = self.export(fixture())
        digest = patch.object(recipe, "BEFORE_SHA256", self.source["raw_sha256"])
        digest.start()
        self.addCleanup(digest.stop)

    def test_only_disable_and_append(self):
        before = self.source["tokens"]
        plan = recipe.corrected_tokens(self.source)
        self.assertEqual((len(before), len(plan)), (389, 403))
        self.assertEqual(plan[34:36], [{"type": 3, "text": "[ENABLE]"}, {"type": 3, "text": "[OFF]"}])
        after = self.export(plan)["tokens"]
        self.assertEqual(after[:34] + after[36:391], before)
        self.assertEqual([t.get("text", t["payload_u32"]) for t in after[391:]], [
            "[TRIGGER]", "[ON END CINEMATIC]", 6017, "[DO BEHAVIOR]", "[ME]", 9, "[/TRIGGER]",
            "[BEHAVIOR]", "[TRIGGER]", 1, "[ON]", "[/BEHAVIOR]",
        ])

    def test_original_indices(self):
        old = blocks(self.source["tokens"])
        new = blocks(self.export(recipe.corrected_tokens(self.source))["tokens"])
        self.assertEqual((len(old["TRIGGER"]), len(old["BEHAVIOR"])), (16, 9))
        self.assertEqual((len(new["TRIGGER"]), len(new["BEHAVIOR"])), (17, 10))
        del new["TRIGGER"][1][1:3]
        self.assertEqual(old["TRIGGER"], new["TRIGGER"][:16])
        self.assertEqual(old["BEHAVIOR"], new["BEHAVIOR"][:9])

    def test_reject_drift(self):
        changed = fixture()
        changed[1]["payload_u32"] = 42
        with self.assertRaisesRegex(ValueError, "before_sha256"):
            recipe.corrected_tokens(self.export(changed))

    def test_already_patched(self):
        patched = self.export(recipe.corrected_tokens(self.source))
        self.assertIsNone(recipe.corrected_tokens(patched))

    def test_reject_altered_patch_or_original(self):
        for index in (1, 393):
            with self.subTest(index=index):
                plan = recipe.corrected_tokens(self.source)
                plan[index] = {"type": 0, "payload_u32": 42}
                with self.assertRaises(ValueError):
                    recipe.corrected_tokens(self.export(plan))


if __name__ == "__main__":
    unittest.main()
