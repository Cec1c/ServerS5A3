"""P0-B hooks for the pinned offline i386 client.

The carrier builder encodes each rel32 displacement and NOP-pads the remaining
preimage bytes. Both spans end on native instruction boundaries.
"""

HOOKS = [
    ("Crowd pass stack", 0x02885983, "83 ec 08 56 57", "jmp", "_crowdPassEnter"),
    ("Crowd after native gates", 0x0269FEF9, "8b 8e c8 00 00 00", "jmp", "_crowdAfterGates"),
]
