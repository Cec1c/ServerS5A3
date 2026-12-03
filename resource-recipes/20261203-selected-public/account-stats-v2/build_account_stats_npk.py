#!/usr/bin/env python3
"""
Build crisp 1:1 native-pixel NPK for DNF Xiaoyue Account Statistics UI (V2 — A4R4G4B4-exact):
  ImagePacks2/sprite_interface_privateaccountstats001.NPK
  -> sprite/interface/privateaccountstats001/accountstats.img (48 frames)

V2 Fix:
  DNF's D3D9 2D UI sprite uploader quantizes IMG v2 textures to D3DFMT_A4R4G4B4
  (channel >> 4, i.e. exact multiples of 17). V2 uses an exact A4R4G4B4-aligned
  (n*17) Arad obsidian & antique-gold palette with zero dark-channel underflow,
  zero banding, and verified A4R4G4B4 simulation.
"""
import argparse
import hashlib
import json
import struct
import zlib
from pathlib import Path

import numpy as np
from PIL import Image, ImageDraw, ImageFont

ENTRY_NAME = "sprite/interface/privateaccountstats001/accountstats.img"

XOR_KEY = bytearray(b"puchikon@neople dungeon and fighter " + b"DNF" * 74)[:256]
XOR_KEY[255] = 0

W, H = 630, 502

# Exact A4R4G4B4-lossless palette (every channel is a multiple of 17: 0,17,34,51,68,85,102,119,136,153,170,187,204,221,238,255)
C_BG_DEEP    = (17, 17, 34, 255)    # #111122 clean midnight obsidian
C_PANEL      = (34, 34, 51, 255)    # #222233 elevated royal slate
C_PANEL_HI   = (34, 51, 68, 255)    # #223344 steel-navy header band
C_WELL       = (17, 17, 34, 255)    # #111122 crisp recessed well inside #222233 panels
C_ROW_EVEN   = (17, 17, 34, 255)    # #111122 even table row
C_ROW_ODD    = (34, 34, 51, 255)    # #222233 odd table row
C_LINE_DARK  = (17, 17, 17, 255)    # #111111 crisp inner bevel
C_LINE_SLATE = (51, 51, 68, 255)    # #333344 subtle divider
C_LINE_STEEL = (68, 85, 102, 255)   # #445566 cool frame border
C_GOLD_DIM   = (136, 102, 51, 255)  # #886633 muted bronze-gold
C_GOLD_MID   = (170, 136, 85, 255)  # #AA8855 antique gold border
C_GOLD_HI    = (221, 187, 119, 255) # #DDBB77 luminous antique gold
C_GOLD_PURE  = (238, 204, 119, 255) # #EECC77 highlight filigree
C_GOLD_SPEC  = (255, 238, 170, 255) # #FFEEAA top specular spark


def q4(img: Image.Image) -> Image.Image:
    """Simulate exact DNF D3DFMT_A4R4G4B4 quantization ((v >> 4) * 17) for visual verification."""
    arr = np.array(img.convert("RGBA"), dtype=np.uint8)
    q = ((arr >> 4) * 17).astype(np.uint8)
    return Image.fromarray(q, "RGBA")


def draw_sharp_box(
    canvas: Image.Image,
    box,
    fill_rgba,
    border_rgba,
    hi_rgba=None,
    inner_rgba=None,
    top_band_rgba=None,
    radius: int = 2,
):
    """Draw a 100% A4R4G4B4-clean rectangular panel with optional top sheen band and inner bevel."""
    x0, y0, x1, y1 = box
    w, h = x1 - x0, y1 - y0
    patch = Image.new("RGBA", (w, h), (0, 0, 0, 0))
    d = ImageDraw.Draw(patch)
    if radius > 0:
        d.rounded_rectangle([0, 0, w - 1, h - 1], radius=radius, fill=fill_rgba)
    else:
        d.rectangle([0, 0, w - 1, h - 1], fill=fill_rgba)
    if top_band_rgba and h >= 6:
        band_h = max(2, h // 2)
        d.rectangle([1, 1, w - 2, band_h], fill=top_band_rgba)
    if inner_rgba and w > 4 and h > 4:
        d.rectangle([1, 1, w - 2, h - 2], outline=inner_rgba, width=1)
    if border_rgba:
        if radius > 0:
            d.rounded_rectangle([0, 0, w - 1, h - 1], radius=radius, outline=border_rgba, width=1)
        else:
            d.rectangle([0, 0, w - 1, h - 1], outline=border_rgba, width=1)
    if hi_rgba and w > 6 and h > 4:
        d.line([(2, 1), (w - 3, 1)], fill=hi_rgba, width=1)
    canvas.alpha_composite(patch, (x0, y0))


def draw_gold_diamond(draw: ImageDraw.ImageDraw, cx: int, cy: int):
    draw.polygon([(cx, cy - 3), (cx + 3, cy), (cx, cy + 3), (cx - 3, cy)], fill=C_GOLD_MID)
    draw.polygon([(cx, cy - 2), (cx + 2, cy), (cx, cy + 2), (cx - 2, cy)], fill=C_GOLD_PURE)
    draw.point((cx, cy - 1), fill=C_GOLD_SPEC)


def draw_arad_crest(canvas: Image.Image, ox: int, oy: int):
    im = Image.new("RGBA", (16, 16), (0, 0, 0, 0))
    d = ImageDraw.Draw(im)
    shield = [(8, 1), (14, 3), (13, 10), (8, 15), (3, 10), (2, 3)]
    d.polygon(shield, fill=(34, 34, 17, 255), outline=(17, 17, 17, 255))
    inner = [(8, 2), (13, 4), (12, 10), (8, 14), (4, 10), (3, 4)]
    d.polygon(inner, fill=(51, 68, 102, 255), outline=C_GOLD_HI)
    d.line([(8, 4), (8, 12)], fill=C_GOLD_PURE, width=1)
    d.line([(5, 7), (11, 7)], fill=C_GOLD_PURE, width=1)
    d.rectangle([7, 6, 9, 8], fill=C_GOLD_SPEC)
    canvas.alpha_composite(im, (ox, oy))


def draw_corner_accents(canvas: Image.Image, box, color=C_GOLD_PURE, length=6):
    x0, y0, x1, y1 = box
    d = ImageDraw.Draw(canvas)
    d.line([(x0, y0 + length), (x0, y0), (x0 + length, y0)], fill=color, width=1)
    d.line([(x1 - 1 - length, y0), (x1 - 1, y0), (x1 - 1, y0 + length)], fill=color, width=1)
    d.line([(x0, y1 - 1 - length), (x0, y1 - 1), (x0 + length, y1 - 1)], fill=color, width=1)
    d.line([(x1 - 1 - length, y1 - 1), (x1 - 1, y1 - 1), (x1 - 1, y1 - 1 - length)], fill=color, width=1)


def build_background() -> Image.Image:
    """Frame 0: 630x502 100% A4R4G4B4-clean Arad obsidian + antique-gold main backdrop."""
    bg = Image.new("RGBA", (W, H), C_BG_DEEP)
    d = ImageDraw.Draw(bg)

    # Crisp subtle double hairline inner edge nesting inside native POPUPWINDOW chrome
    d.rectangle([0, 0, W - 1, H - 1], outline=C_LINE_DARK, width=1)
    d.rectangle([1, 1, W - 2, H - 2], outline=C_LINE_SLATE, width=1)

    # 1. Header identity + period ribbon (12, 10, 618, 76)
    draw_sharp_box(
        bg,
        (12, 10, 618, 76),
        fill_rgba=C_PANEL,
        border_rgba=C_GOLD_MID,
        hi_rgba=C_GOLD_DIM,
        inner_rgba=C_LINE_DARK,
        radius=2,
    )
    draw_corner_accents(bg, (12, 10, 618, 76), color=C_GOLD_PURE, length=6)
    draw_arad_crest(bg, 22, 17)

    # Crisp antique-gold horizontal divider inside header ribbon (y=38)
    d.line([(22, 38), (608, 38)], fill=C_GOLD_DIM, width=1)
    d.line([(120, 38), (510, 38)], fill=C_GOLD_MID, width=1)

    # Recessed date-range pill on right of period tabs (298, 45, 608, 68)
    draw_sharp_box(
        bg,
        (298, 45, 608, 68),
        fill_rgba=C_WELL,
        border_rgba=C_LINE_STEEL,
        hi_rgba=C_LINE_SLATE,
        radius=2,
    )

    # 2. Category navigation subtle underline rail (y=112)
    d.line([(14, 112), (616, 112)], fill=C_GOLD_DIM, width=1)

    # 3. Account Summary KPI panel (12, 118, 618, 216)
    draw_sharp_box(
        bg,
        (12, 118, 618, 216),
        fill_rgba=C_PANEL,
        border_rgba=C_GOLD_MID,
        hi_rgba=C_GOLD_DIM,
        inner_rgba=C_LINE_DARK,
        radius=2,
    )
    draw_corner_accents(bg, (12, 118, 618, 216), color=C_GOLD_HI, length=5)
    draw_gold_diamond(d, 25, 131)
    d.line([(20, 141), (610, 141)], fill=C_LINE_SLATE, width=1)

    # 4. Character Contribution section title diamond (y=236)
    draw_gold_diamond(d, 25, 236)

    # 5. Character Contribution table frame (12, 254, 618, 426)
    draw_sharp_box(
        bg,
        (12, 254, 618, 426),
        fill_rgba=C_ROW_EVEN,
        border_rgba=C_GOLD_MID,
        inner_rgba=C_LINE_DARK,
        radius=2,
    )
    # Table header strip (14, 256, 616, 280)
    d.rectangle([14, 256, 615, 278], fill=C_PANEL_HI)
    d.line([(14, 256), (615, 256)], fill=(68, 85, 119, 255), width=1)
    d.line([(14, 279), (615, 279)], fill=C_GOLD_MID, width=1)

    # 7 alternating clean zebra rows (20px each: y=280..420)
    for r in range(7):
        ry0 = 280 + r * 20
        ry1 = ry0 + 20
        row_fill = C_ROW_EVEN if r % 2 == 0 else C_ROW_ODD
        d.rectangle([14, ry0, 615, ry1 - 1], fill=row_fill)
        if r < 6:
            d.line([(15, ry1 - 1), (614, ry1 - 1)], fill=C_LINE_SLATE, width=1)

    # Crisp subtle vertical column dividers
    d.line([(182, 257), (182, 420)], fill=C_LINE_STEEL, width=1)
    for cx in (268, 354, 440, 526):
        d.line([(cx, 259), (cx, 419)], fill=C_LINE_SLATE, width=1)

    # 6. Action bar gold hairline separator (y=431)
    d.line([(20, 431), (610, 431)], fill=C_LINE_SLATE, width=1)
    d.line([(120, 431), (510, 431)], fill=C_GOLD_DIM, width=1)

    # 7. Bottom Status Bar Pill (12, 470, 618, 492)
    draw_sharp_box(
        bg,
        (12, 470, 618, 492),
        fill_rgba=C_PANEL,
        border_rgba=C_LINE_STEEL,
        hi_rgba=C_LINE_SLATE,
        radius=2,
    )

    return bg


def build_button_states(w: int, h: int, palette: str, chevron: bool = False):
    """Build 4 crisp 100% A4R4G4B4-clean 1:1 button states (Up, Over, Down, Disable)."""
    palettes = {
        "slate": {
            "up":   ((51, 51, 85, 255),   (34, 34, 68, 255),  (102, 119, 153, 255), (119, 136, 170, 255)),
            "over": ((68, 68, 102, 255),  (51, 51, 85, 255),  (221, 187, 119, 255), (238, 204, 136, 255)),
            "down": ((34, 34, 51, 255),   (51, 51, 68, 255),  (187, 153, 85, 255),  (85, 102, 136, 255)),
            "dis":  ((34, 34, 51, 255),   (17, 17, 34, 255),  (68, 68, 85, 255),    None),
        },
        "gold_cta": {
            "up":   ((153, 102, 34, 255), (102, 68, 17, 255), (238, 204, 119, 255), (255, 238, 170, 255)),
            "over": ((187, 136, 51, 255), (136, 85, 34, 255), (255, 221, 136, 255), (255, 255, 204, 255)),
            "down": ((102, 68, 17, 255),  (136, 85, 34, 255), (221, 187, 102, 255), (187, 153, 85, 255)),
            "dis":  ((85, 68, 34, 255),   (51, 51, 34, 255),  (119, 102, 68, 255),  None),
        },
        "crimson_cta": {
            "up":   ((136, 51, 51, 255),  (85, 34, 34, 255),  (221, 170, 102, 255), (238, 170, 136, 255)),
            "over": ((170, 68, 68, 255),  (119, 34, 51, 255), (255, 204, 136, 255), (255, 204, 170, 255)),
            "down": ((85, 34, 34, 255),   (119, 51, 51, 255), (204, 153, 85, 255),  (170, 102, 102, 255)),
            "dis":  ((68, 34, 34, 255),   (51, 34, 34, 255),  (119, 85, 68, 255),   None),
        },
        "sapphire": {
            "up":   ((34, 68, 119, 255),  (17, 51, 85, 255),  (119, 170, 221, 255), (153, 204, 255, 255)),
            "over": ((51, 85, 136, 255),  (34, 68, 119, 255), (153, 204, 255, 255), (204, 238, 255, 255)),
            "down": ((17, 51, 85, 255),   (34, 68, 102, 255), (119, 170, 238, 255), (102, 153, 204, 255)),
            "dis":  ((34, 34, 51, 255),   (17, 34, 51, 255),  (68, 85, 102, 255),   None),
        },
        "charcoal": {
            "up":   ((51, 51, 68, 255),   (34, 34, 51, 255),  (102, 102, 119, 255), (136, 136, 153, 255)),
            "over": ((68, 68, 85, 255),   (51, 51, 68, 255),  (170, 153, 136, 255), (187, 187, 170, 255)),
            "down": ((34, 34, 51, 255),   (51, 51, 68, 255),  (136, 119, 102, 255), (85, 85, 102, 255)),
            "dis":  ((34, 34, 34, 255),   (17, 17, 34, 255),  (68, 68, 68, 255),    None),
        },
        "dropdown": {
            "up":   ((34, 34, 51, 255),   (17, 17, 34, 255),  (170, 136, 85, 255),  (68, 85, 102, 255)),
            "over": ((51, 68, 102, 255),  (34, 51, 85, 255),  (238, 204, 119, 255), (255, 221, 153, 255)),
            "down": ((34, 51, 68, 255),   (51, 68, 85, 255),  (221, 187, 102, 255), (187, 153, 85, 255)),
            "dis":  ((17, 17, 34, 255),   (17, 17, 34, 255),  (85, 85, 68, 255),    None),
        },
    }
    cfg = palettes[palette]
    out = []
    for state in ("up", "over", "down", "dis"):
        top_c, bot_c, brd_c, hi_c = cfg[state]
        im = Image.new("RGBA", (w, h), (0, 0, 0, 0))
        draw_sharp_box(
            im,
            (0, 0, w, h),
            fill_rgba=bot_c,
            top_band_rgba=top_c,
            border_rgba=brd_c,
            hi_rgba=hi_c,
            inner_rgba=C_LINE_DARK,
            radius=2,
        )
        if chevron:
            d = ImageDraw.Draw(im)
            cx = w - 12
            cy = h // 2
            ccol = C_GOLD_HI if state != "dis" else (119, 119, 136, 255)
            d.polygon([(cx - 3, cy - 1), (cx + 3, cy - 1), (cx, cy + 2)], fill=ccol)
        out.append(im)
    return out


def build_active_overlay(w: int, h: int, is_group: bool = False) -> Image.Image:
    """Crisp A4R4G4B4-exact glowing antique-gold active frame with completely transparent text band."""
    im = Image.new("RGBA", (w, h), (0, 0, 0, 0))
    d = ImageDraw.Draw(im)
    d.rounded_rectangle([0, 0, w - 1, h - 1], radius=2, outline=C_GOLD_PURE, width=1)
    d.line([(2, 1), (w - 3, 1)], fill=(255, 238, 170, 204), width=1)
    d.line([(2, 2), (w - 3, 2)], fill=(238, 204, 119, 68), width=1)
    d.line([(2, h - 3), (w - 3, h - 3)], fill=(238, 204, 119, 136), width=1)
    d.line([(2, h - 2), (w - 3, h - 2)], fill=(255, 221, 119, 255), width=1)
    if is_group:
        cx = w // 2
        d.line([(cx - 10, 0), (cx + 10, 0)], fill=C_GOLD_SPEC, width=1)
        d.line([(cx - 6, 1), (cx + 6, 1)], fill=C_GOLD_SPEC, width=1)
    return im


def build_kpi_card(accent_rgb) -> Image.Image:
    """110x60 crisp A4R4G4B4-clean recessed obsidian KPI card with 2px gemstone accent bar."""
    cw, ch = 110, 60
    ar, ag, ab = accent_rgb
    im = Image.new("RGBA", (cw, ch), (0, 0, 0, 0))
    draw_sharp_box(
        im,
        (0, 0, cw, ch),
        fill_rgba=C_WELL,
        border_rgba=(85, 102, 136, 255),
        inner_rgba=C_LINE_DARK,
        radius=2,
    )
    d = ImageDraw.Draw(im)
    d.line([(2, 1), (cw - 3, 1)], fill=(ar, ag, ab, 255), width=1)
    d.line([(4, 2), (cw - 5, 2)], fill=(ar, ag, ab, 153), width=1)
    d.line([(12, 30), (cw - 13, 30)], fill=C_LINE_SLATE, width=1)
    d.line([(12, ch - 1), (cw - 13, ch - 1)], fill=(ar, ag, ab, 187), width=1)
    return im


def write_npk_single_img(out_path: Path, entry_name: str, images: list[Image.Image]):
    idx_parts = []
    data_parts = []
    for im in images:
        im = im.convert("RGBA")
        w, h = im.size
        raw_bgra = im.tobytes("raw", "BGRA")
        payload = zlib.compress(raw_bgra, level=6)
        idx_parts.append(struct.pack("<IIIIIIIII", 0x10, 6, w, h, len(payload), 0, 0, w, h))
        data_parts.append(payload)
    idx_blob = b"".join(idx_parts)
    data_blob = b"".join(data_parts)
    img_blob = b"Neople Img File\x00" + struct.pack("<IIII", len(idx_blob), 0, 2, len(images)) + idx_blob + data_blob

    name_raw = entry_name.encode("latin1") + b"\x00"
    name_padded = name_raw.ljust(256, b"\x00")
    enc_name = bytes(name_padded[i] ^ XOR_KEY[i] for i in range(256))

    header_len = 16 + 4 + 264 + 32
    prefix = b"NeoplePack_Bill\x00" + struct.pack("<I", 1) + struct.pack("<II", header_len, len(img_blob)) + enc_name
    hash_len = (len(prefix) // 17) * 17
    digest = hashlib.sha256(prefix[:hash_len]).digest()
    out_bytes = prefix + digest + img_blob
    out_path.parent.mkdir(parents=True, exist_ok=True)
    out_path.write_bytes(out_bytes)
    return len(out_bytes), hashlib.sha256(out_bytes).hexdigest()


def verify_npk_roundtrip(npk_path: Path, expected_count: int):
    data = npk_path.read_bytes()
    assert data[:16] == b"NeoplePack_Bill\x00"
    count = struct.unpack_from("<I", data, 16)[0]
    assert count == 1
    e_off, e_size = struct.unpack_from("<II", data, 20)
    enc_name = data[28:284]
    name = bytes(b ^ XOR_KEY[j] for j, b in enumerate(enc_name)).split(b"\x00", 1)[0].decode("latin1")
    assert name == ENTRY_NAME
    prefix = data[:284]
    digest = data[284:316]
    hash_len = (len(prefix) // 17) * 17
    assert hashlib.sha256(prefix[:hash_len]).digest() == digest
    img = data[e_off : e_off + e_size]
    assert img[:16] == b"Neople Img File\x00"
    idx_size, unk, ver, fcount = struct.unpack_from("<IIII", img, 16)
    assert ver == 2 and fcount == expected_count
    pos = 32
    cur = 32 + idx_size
    dims = []
    for _ in range(fcount):
        fmt, comp, w, h, dsize, kx, ky, fw, fh = struct.unpack_from("<IIIIIIIII", img, pos)
        assert fmt == 0x10 and comp == 6 and w == fw and h == fh
        raw = zlib.decompress(img[cur : cur + dsize])
        assert len(raw) == w * h * 4
        dims.append((w, h))
        cur += dsize
        pos += 36
    assert pos == 32 + idx_size and cur == len(img)
    return dims


def load_font(size: int, bold: bool = False):
    candidates = [
        r"C:\Windows\Fonts\msyhbd.ttc" if bold else r"C:\Windows\Fonts\msyh.ttc",
        r"C:\Windows\Fonts\simsun.ttc",
        r"C:\Windows\Fonts\arial.ttf",
    ]
    for path in candidates:
        if Path(path).exists():
            try:
                return ImageFont.truetype(path, size)
            except OSError:
                continue
    return ImageFont.load_default()


def draw_text_box(draw, text, pos, size, font, color, align="left", outline=False):
    x, y = pos
    w, h = size
    bbox = draw.textbbox((0, 0), text, font=font)
    tw = bbox[2] - bbox[0]
    th = bbox[3] - bbox[1]
    tx = x if align == "left" else (x + (w - tw) // 2 if align == "center" else x + w - tw)
    ty = y + max(0, (h - th) // 2) - bbox[1]
    if outline:
        for ox, oy in ((-1, 0), (1, 0), (0, -1), (0, 1), (1, 1)):
            draw.text((tx + ox, ty + oy), text, font=font, fill=(6, 9, 16, 235))
    else:
        draw.text((tx + 1, ty + 1), text, font=font, fill=(6, 9, 16, 200))
    draw.text((tx, ty), text, font=font, fill=color)


def render_preview(frames, preview_dir: Path, active_tab, active_group, summary_title, kpis, cols, rows, out_name):
    qframes = [q4(f) for f in frames]
    canvas = qframes[0].copy()
    f_reg = load_font(12, bold=False)
    f_bold = load_font(12, bold=True)
    f_val = load_font(13, bold=True)
    d = ImageDraw.Draw(canvas)

    draw_text_box(d, "冒险团：示例冒险团    当前角色：示例角色", (44, 18), (564, 15), f_bold, (246, 224, 168, 255), "left", outline=True)

    for i, name in enumerate(("今日", "本周", "累计")):
        tx = 22 + i * 74
        canvas.alpha_composite(qframes[1], (tx, 44))
        if i == active_tab:
            canvas.alpha_composite(qframes[5], (tx, 44))
        draw_text_box(d, name, (tx, 44), (68, 24), f_bold if i == active_tab else f_reg,
                      (255, 240, 192, 255) if i == active_tab else (216, 224, 238, 255), "center", outline=True)

    draw_text_box(d, "今日  2026-12-02 至 2026-12-02", (304, 50), (298, 14), f_reg, (162, 198, 232, 255), "center")

    for j, name in enumerate(("通关", "装备", "消耗", "史诗来源", "金币明细")):
        gx = 14 + j * 122
        canvas.alpha_composite(qframes[6], (gx, 84))
        if j == active_group:
            canvas.alpha_composite(qframes[10], (gx, 84))
        draw_text_box(d, name, (gx, 84), (114, 26), f_bold if j == active_group else f_reg,
                      (255, 242, 198, 255) if j == active_group else (212, 220, 234, 255), "center", outline=True)

    draw_text_box(d, summary_title, (34, 124), (570, 15), f_bold, (242, 206, 132, 255), "left", outline=True)

    for k, (lbl, val) in enumerate(kpis):
        kx = 22 + k * 119
        canvas.alpha_composite(qframes[11 + k], (kx, 146))
        draw_text_box(d, lbl, (kx + 6, 154), (98, 15), f_reg, (176, 196, 224, 255), "center")
        draw_text_box(d, val, (kx + 6, 181), (98, 16), f_val, (255, 242, 198, 255), "center", outline=True)

    draw_text_box(d, f"角色贡献 · 有记录 {len(rows)} 个角色 · 疲劳消耗↓", (34, 229), (316, 15), f_bold, (242, 206, 132, 255), "left", outline=True)
    canvas.alpha_composite(qframes[16], (360, 224))
    draw_text_box(d, "排序", (360, 224), (96, 24), f_reg, (226, 232, 242, 255), "center")
    canvas.alpha_composite(qframes[20], (476, 224))
    draw_text_box(d, "全部／有记录", (476, 224), (132, 24), f_reg, (226, 232, 242, 255), "center")

    col_xs = [24, 186, 272, 358, 444, 530]
    col_ws = [156, 80, 80, 80, 80, 80]
    for c, cname in enumerate(cols):
        draw_text_box(d, cname, (col_xs[c], 260), (col_ws[c], 15), f_bold, (228, 202, 142, 255), "left" if c == 0 else "center")

    for r, row in enumerate(rows[:7]):
        ry = 283 + r * 20
        for c, cell in enumerate(row):
            col = (242, 244, 250, 255) if c == 0 else (222, 232, 245, 255)
            draw_text_box(d, cell, (col_xs[c], ry), (col_ws[c], 15), f_reg, col, "left" if c == 0 else "center")

    btns = [
        (qframes[24], 14, 436, 64, 26, "上一页", (222, 230, 242, 255)),
        (qframes[24], 84, 436, 64, 26, "下一页", (222, 230, 242, 255)),
        (qframes[28], 310, 436, 74, 26, "排行榜", (255, 244, 206, 255)),
        (qframes[32], 390, 436, 74, 26, "战令", (255, 236, 212, 255)),
        (qframes[36], 470, 436, 68, 26, "刷新", (228, 242, 255, 255)),
        (qframes[40], 544, 436, 72, 26, "关闭", (214, 220, 230, 255)),
    ]
    for img, bx, by, bw, bh, lbl, col in btns:
        canvas.alpha_composite(img, (bx, by))
        draw_text_box(d, lbl, (bx, by), (bw, bh), f_bold if lbl in ("排行榜", "战令") else f_reg, col, "center", outline=True)

    draw_text_box(d, "1 / 1 页", (156, 442), (146, 14), f_reg, (192, 204, 222, 255), "center")
    draw_text_box(d, "金币仅养成费用；零表示无实际扣款", (22, 474), (586, 14), f_reg, (152, 174, 202, 255), "left")

    preview_dir.mkdir(parents=True, exist_ok=True)
    p1 = preview_dir / f"{out_name}_1x.png"
    p2 = preview_dir / f"{out_name}_2x.png"
    canvas.save(p1)
    canvas.resize((W * 2, H * 2), Image.Resampling.NEAREST).save(p2)
    return p1, p2


def main():
    parser = argparse.ArgumentParser(
        description="Procedurally build sprite_interface_privateaccountstats001.NPK (48 A4R4G4B4-exact frames)."
    )
    parser.add_argument(
        "--output",
        required=True,
        type=Path,
        help="Output NPK file path (e.g. out/sprite_interface_privateaccountstats001.NPK)",
    )
    parser.add_argument(
        "--receipt",
        type=Path,
        default=None,
        help="Optional build receipt JSON path",
    )
    parser.add_argument(
        "--preview-dir",
        type=Path,
        default=None,
        help="Optional directory to render A4R4G4B4-simulated 1x/2x PNG previews",
    )
    args = parser.parse_args()

    out_npk = args.output.resolve()

    frames = []
    frames.append(build_background())
    frames.extend(build_button_states(68, 24, "slate"))
    frames.append(build_active_overlay(68, 24, is_group=False))
    frames.extend(build_button_states(114, 26, "slate"))
    frames.append(build_active_overlay(114, 26, is_group=True))
    kpi_accents = [
        (238, 187, 102),  # Antique Gold
        (85, 170, 238),   # Arcane Sapphire
        (187, 119, 238),  # Royal Amethyst
        (85, 204, 153),   # Jade Emerald
        (238, 153, 85),   # Radiant Amber
    ]
    for acc in kpi_accents:
        frames.append(build_kpi_card(acc))
    frames.extend(build_button_states(108, 24, "slate", chevron=True))
    frames.extend(build_button_states(132, 24, "slate"))
    frames.extend(build_button_states(64, 26, "slate"))
    frames.extend(build_button_states(74, 26, "gold_cta"))
    frames.extend(build_button_states(74, 26, "crimson_cta"))
    frames.extend(build_button_states(68, 26, "sapphire"))
    frames.extend(build_button_states(72, 26, "charcoal"))
    frames.extend(build_button_states(120, 24, "dropdown"))

    assert len(frames) == 48
    f0_q = np.array(q4(frames[0]))[:, :, :3]
    bad_green = int(np.sum((f0_q[:, :, 0] == 0) & (f0_q[:, :, 1] == 17)))
    bad_black = int(np.sum((f0_q[:, :, 0] == 0) & (f0_q[:, :, 1] == 0) & (f0_q[:, :, 2] == 17)))
    assert bad_green == 0 and bad_black == 0, f"A4R4G4B4 underflow detected: green={bad_green} black={bad_black}"

    size, sha = write_npk_single_img(out_npk, ENTRY_NAME, frames)
    dims = verify_npk_roundtrip(out_npk, 48)
    print(f"V2 NPK written: {out_npk}")
    print(f"  size={size} bytes, sha256={sha}, frames={len(dims)}, A4R4G4B4_underflow=0")

    if args.receipt is not None:
        receipt_path = args.receipt.resolve()
        if receipt_path == out_npk:
            raise ValueError("--receipt must not overwrite --output")
        receipt = {
            "output_name": out_npk.name,
            "entry_name": ENTRY_NAME,
            "size_bytes": size,
            "sha256": sha,
            "frame_count": len(dims),
            "frame_dims": dims,
            "a4r4g4b4_underflow": 0,
        }
        receipt_path.parent.mkdir(parents=True, exist_ok=True)
        receipt_path.write_text(json.dumps(receipt, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")

    if args.preview_dir is not None:
        p1, p2 = render_preview(
            frames,
            args.preview_dir.resolve(),
            active_tab=0,
            active_group=2,
            summary_title="账号汇总 · 消耗",
            kpis=[("疲劳消耗", "1"), ("无色消耗", "0"), ("金币养成", "0")],
            cols=["角色", "疲劳 ↓", "无色", "金币", "", ""],
            rows=[["角色A", "1", "0", "0", "", ""]],
            out_name="v2_a4r4g4b4_consume",
        )
        print(f"V2 A4R4G4B4-simulated previews: {p1}, {p2}")


if __name__ == "__main__":
    main()
