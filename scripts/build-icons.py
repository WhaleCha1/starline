#!/usr/bin/env python3
"""Generate Starline Windows application icons (.ico, 512px PNG) and 3-state HiDPI tray icons.

Usage:
  python scripts/build-icons.py [--source <path-to-1024px-master>]

When --source is omitted, updates from assets/starline-icon-512.png (already alpha-masked).
"""

from __future__ import annotations

import argparse
import math
from pathlib import Path
from PIL import Image, ImageDraw, ImageFilter


REPO_ROOT = Path(__file__).resolve().parent.parent
ASSETS_DIR = REPO_ROOT / "assets"
TRAY_ASSETS_DIR = REPO_ROOT / "internal" / "winapp" / "assets"


def make_squircle_mask(size: int, margin: float, radius_ratio: float = 0.222, super_scale: int = 4) -> Image.Image:
    """Create a smooth supersampled rounded-rectangle alpha mask."""
    s = size * super_scale
    m = margin * super_scale
    r = (size - 2 * margin) * radius_ratio * super_scale
    mask = Image.new("L", (s, s), 0)
    draw = ImageDraw.Draw(mask)
    draw.rounded_rectangle([m, m, s - m - 1, s - m - 1], radius=r, fill=255)
    return mask.resize((size, size), Image.Resampling.LANCZOS)


def extract_master_from_source(source_path: Path, out_size: int = 512) -> Image.Image:
    """Crop the centered glass squircle from the 1024px source and apply a clean alpha mask."""
    im = Image.open(source_path).convert("RGBA")
    w, h = im.size
    px = im.load()

    def lum(rgb: tuple[int, int, int, int]) -> float:
        return 0.299 * rgb[0] + 0.587 * rgb[1] + 0.114 * rgb[2]

    bg_lum = lum(px[10, 10])
    thresh = bg_lum + 18
    mid_x, mid_y = w // 2, h // 2

    top = next(y for y in range(h) if lum(px[mid_x, y]) > thresh)
    bottom = next(y for y in range(h - 1, -1, -1) if lum(px[mid_x, y]) > thresh)
    left = next(x for x in range(w) if lum(px[x, mid_y]) > thresh)
    right = next(x for x in range(w - 1, -1, -1) if lum(px[x, mid_y]) > thresh)

    # Keep 2px inner safety trim so zero dark backdrop bleeds along the glass rim.
    inset = 2
    crop_box = (left + inset, top + inset, right - inset + 1, bottom - inset + 1)
    cropped = im.crop(crop_box)

    # Fit squircle to ~92% of out_size canvas (Windows 11 Fluent icon visual optical weight).
    pad = round(out_size * 0.04)
    inner_size = out_size - 2 * pad
    resized = cropped.resize((inner_size, inner_size), Image.Resampling.LANCZOS)

    canvas = Image.new("RGBA", (out_size, out_size), (0, 0, 0, 0))
    canvas.paste(resized, (pad, pad))

    # Smooth squircle alpha cutout right on the rim.
    mask = make_squircle_mask(out_size, margin=pad, radius_ratio=0.220, super_scale=4)
    r_ch, g_ch, b_ch, _ = canvas.split()
    return Image.merge("RGBA", (r_ch, g_ch, b_ch, mask))


def render_crisp_starline_badge(
    size: int,
    *,
    bg_top: tuple[int, int, int, int],
    bg_bottom: tuple[int, int, int, int],
    rim_color: tuple[int, int, int, int],
    star_color: tuple[int, int, int, int],
    orbit_color: tuple[int, int, int, int],
    dot_color: tuple[int, int, int, int],
    pad_ratio: float = 0.04,
) -> Image.Image:
    """Render a supersampled pixel-crisp Starline glass-squircle badge for small ICO / HiDPI tray sizes."""
    ss = 8
    S = size * ss
    img = Image.new("RGBA", (S, S), (0, 0, 0, 0))
    draw = ImageDraw.Draw(img, "RGBA")

    pad = S * pad_ratio
    box = [pad, pad, S - pad - 1, S - pad - 1]
    radius = (S - 2 * pad) * 0.23

    # Vertical obsidian gradient fill inside squircle.
    grad = Image.new("RGBA", (S, S), (0, 0, 0, 0))
    gpx = grad.load()
    for y in range(S):
        t = y / max(1, S - 1)
        c = tuple(int(bg_top[i] + (bg_bottom[i] - bg_top[i]) * t) for i in range(4))
        for x in range(S):
            gpx[x, y] = c
    sq_mask = Image.new("L", (S, S), 0)
    ImageDraw.Draw(sq_mask).rounded_rectangle(box, radius=radius, fill=255)
    img.paste(grad, (0, 0), sq_mask)

    # Crisp glass rim highlight.
    rim_w = max(ss, int(round(S * 0.032)))
    draw.rounded_rectangle(box, radius=radius, outline=rim_color, width=rim_w)

    # Diagonal elliptical orbital arc (-40 deg, matching V1 master icon geometry).
    cx, cy = S * 0.50, S * 0.50
    rx, ry = S * 0.365, S * 0.138
    theta = math.radians(-40.0)
    cos_t, sin_t = math.cos(theta), math.sin(theta)
    stroke_w = max(ss, int(round(S * 0.044)))

    pts = []
    steps = 120
    for i in range(steps + 1):
        a = 2.0 * math.pi * i / steps
        lx = rx * math.cos(a)
        ly = ry * math.sin(a)
        x = cx + lx * cos_t - ly * sin_t
        y = cy + lx * sin_t + ly * cos_t
        pts.append((x, y))
    draw.line(pts, fill=orbit_color, width=stroke_w, joint="curve")

    # Crisp slender 4-point Polaris star matching V1 silhouette.
    outer = S * 0.355
    inner = S * 0.048
    star_pts = []
    tips = [
        (cx, cy - outer),
        (cx + outer, cy),
        (cx, cy + outer),
        (cx - outer, cy),
    ]
    ctrl = [
        (cx + inner, cy - inner),
        (cx + inner, cy + inner),
        (cx - inner, cy + inner),
        (cx - inner, cy - inner),
    ]
    for i in range(4):
        p0 = tips[i]
        p1 = ctrl[i]
        p2 = tips[(i + 1) % 4]
        for k in range(16):
            t = k / 16.0
            u = 1.0 - t
            x = u * u * p0[0] + 2 * u * t * p1[0] + t * t * p2[0]
            y = u * u * p0[1] + 2 * u * t * p1[1] + t * t * p2[1]
            star_pts.append((x, y))
    draw.polygon(star_pts, fill=star_color)

    # Upper-right satellite pearl dot on the orbital ring.
    dot_a = math.radians(-22.0)
    dlx, dly = rx * math.cos(dot_a), ry * math.sin(dot_a)
    dx = cx + dlx * cos_t - dly * sin_t
    dy = cy + dlx * sin_t + dly * cos_t
    dr = S * 0.064
    draw.ellipse([dx - dr, dy - dr, dx + dr, dy + dr], fill=dot_color)

    return img.resize((size, size), Image.Resampling.LANCZOS)


def build_ico(master_512: Image.Image, out_ico: Path) -> None:
    """Build multi-size ICO: photorealistic glass layers for >=48px, crisp vector-rendered layers for <=32px."""
    sizes = [256, 128, 64, 48, 32, 24, 16]
    frames: list[Image.Image] = []
    for s in sizes:
        if s >= 48:
            im = master_512.resize((s, s), Image.Resampling.LANCZOS)
            if s <= 64:
                im = im.filter(ImageFilter.UnsharpMask(radius=0.8, percent=90, threshold=2))
            frames.append(im)
        else:
            # Pixel-crisp high-contrast version so 32/24/16px stay razor sharp on Windows taskbars & lists.
            frames.append(
                render_crisp_starline_badge(
                    s,
                    bg_top=(20, 28, 46, 255),
                    bg_bottom=(10, 14, 24, 255),
                    rim_color=(168, 198, 240, 210),
                    star_color=(232, 242, 255, 255),
                    orbit_color=(158, 197, 255, 235),
                    dot_color=(255, 255, 255, 255),
                    pad_ratio=0.03,
                )
            )

    # Pillow saves all provided append_images into a single multi-resolution ICO.
    frames[0].save(
        out_ico,
        format="ICO",
        append_images=frames[1:],
    )


def build_tray_icons(out_dir: Path) -> None:
    """Build 32x32 HiDPI 3-state tray icons (online / offline / warn) with dark obsidian backing for both light & dark taskbars."""
    out_dir.mkdir(parents=True, exist_ok=True)
    specs = {
        "tray_online.png": dict(
            bg_top=(22, 34, 58, 255),
            bg_bottom=(11, 16, 28, 255),
            rim_color=(158, 197, 255, 235),
            star_color=(238, 246, 255, 255),
            orbit_color=(125, 211, 252, 240),
            dot_color=(110, 231, 183, 255),  # crisp green-mint live satellite dot
        ),
        "tray_offline.png": dict(
            bg_top=(26, 30, 40, 255),
            bg_bottom=(14, 17, 24, 255),
            rim_color=(122, 134, 156, 195),
            star_color=(172, 184, 204, 235),
            orbit_color=(118, 132, 154, 185),
            dot_color=(148, 160, 182, 220),
        ),
        "tray_warn.png": dict(
            bg_top=(46, 32, 16, 255),
            bg_bottom=(22, 15, 10, 255),
            rim_color=(244, 190, 94, 235),
            star_color=(255, 238, 200, 255),
            orbit_color=(244, 190, 94, 235),
            dot_color=(255, 210, 120, 255),
        ),
    }
    for name, kwargs in specs.items():
        icon = render_crisp_starline_badge(32, pad_ratio=0.03, **kwargs)
        icon.save(out_dir / name, format="PNG", optimize=True)


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--source", type=Path, default=None, help="Optional 1024px source image")
    parser.add_argument("--preview", type=Path, default=None, help="Optional preview contact sheet PNG")
    args = parser.parse_args()

    ASSETS_DIR.mkdir(parents=True, exist_ok=True)
    master_path = ASSETS_DIR / "starline-icon-512.png"

    if args.source is not None:
        master = extract_master_from_source(args.source, out_size=512)
        master.save(master_path, format="PNG", optimize=True)
    else:
        master = Image.open(master_path).convert("RGBA")

    ico_path = ASSETS_DIR / "starline.ico"
    build_ico(master, ico_path)
    build_tray_icons(TRAY_ASSETS_DIR)

    if args.preview is not None:
        args.preview.parent.mkdir(parents=True, exist_ok=True)
        sheet = Image.new("RGBA", (640, 320), (14, 18, 28, 255))
        draw = ImageDraw.Draw(sheet)
        # Right half light background to verify dark & light desktop legibility.
        draw.rectangle([320, 0, 640, 320], fill=(238, 242, 248, 255))
        for offset_x in (24, 344):
            sheet.alpha_composite(master.resize((128, 128), Image.Resampling.LANCZOS), (offset_x, 24))
            sheet.alpha_composite(master.resize((48, 48), Image.Resampling.LANCZOS), (offset_x + 148, 24))
            for i, name in enumerate(["tray_online.png", "tray_offline.png", "tray_warn.png"]):
                t_im = Image.open(TRAY_ASSETS_DIR / name).convert("RGBA")
                sheet.alpha_composite(t_im, (offset_x + i * 44, 180))
                sheet.alpha_composite(t_im.resize((16, 16), Image.Resampling.LANCZOS), (offset_x + i * 28, 232))
        sheet.save(args.preview, format="PNG")

    print(f"OK: {master_path} ({master_path.stat().st_size} B)")
    print(f"OK: {ico_path} ({ico_path.stat().st_size} B)")
    for p in sorted(TRAY_ASSETS_DIR.glob("tray_*.png")):
        print(f"OK: {p} ({p.stat().st_size} B)")


if __name__ == "__main__":
    main()
