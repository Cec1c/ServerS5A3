"""Five-byte, instruction-aligned hooks for the imefix 2026-12-01 baseline."""
HOOKS = [
    (0x038BE5EF, "508bcfffd2", "_p1_names_outer", 0xE9),
    (0x038F74D6, "a1dc3b5b05", "_p1_names_frame", 0xE9),
    (0x038F7567, "538bceffd2", "_p1_names_measure", 0xE9),
    (0x038F7601, "e8faefffff", "_p1_names_glyph", 0xE8),
]
