#!/usr/bin/env python3
"""Render Windows and README icons from the same SVG used by the web UI.

Run with Python 3.10+, Pillow and resvg-py. See docs/PACKAGING.md for
the separate windres step that embeds the ICO in the Windows executable.
"""

from __future__ import annotations

import argparse
from io import BytesIO
from pathlib import Path
from xml.etree import ElementTree as ET

from PIL import Image, ImageDraw
from resvg_py import svg_to_bytes


ROOT = Path(__file__).resolve().parents[1]
SOURCE = ROOT / "web/public/starline.svg"
ASSETS = ROOT / "assets"
TRAY = ROOT / "internal/winapp/assets"
ICO_SIZES = (16, 20, 24, 32, 40, 48, 64, 128, 256)
# Top, bottom, rim, star, orbit, satellite. Keep the tray states distinct
# even when the taskbar shrinks the 32px source to 16px.
PALETTES = {
    "app": ("#22395c", "#0a1020", "#829cc5", "#eff6ff", "#92bdff", "#b3d6ff"),
    "online": ("#183449", "#0a1521", "#78b8bd", "#effaff", "#5fe0bc", "#72f6bd"),
    "offline": ("#242a35", "#11151c", "#707c92", "#a3afc2", "#7c899e", "#8896aa"),
    "warn": ("#452f1a", "#1f130c", "#d49848", "#fff0cb", "#ffbb52", "#ffcd61"),
}


def render(state: str, size: int) -> Image.Image:
    """Set native colors without duplicating the brand's path geometry."""
    top, bottom, rim, star, orbit, satellite = PALETTES[state]
    mark = ET.parse(SOURCE).getroot()
    if [child.tag.split("}")[-1] for child in mark] != ["path", "path", "circle"]:
        raise ValueError(f"Check the star, orbit and satellite layers in {SOURCE}")
    for child, color in zip(mark, (star, orbit, satellite)):
        child.set("fill", color)
    # Increase the relative area of the mark on the smallest taskbar icons.
    pad = 2.4 if size <= 40 else 3.5
    mark.attrib.update(x=str(pad), y=str(pad), width=str(32 - 2 * pad), height=str(32 - 2 * pad))
    svg = f"""<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32">
      <defs>
        <linearGradient id="plate" x1="0" y1="0" x2=".32" y2="1">
          <stop stop-color="{top}"/>
          <stop offset="1" stop-color="{bottom}"/>
        </linearGradient>
      </defs>
      <rect x="1" y="1" width="30" height="30" rx="7.4" fill="url(#plate)"
            stroke="{rim}" stroke-width="{1.2 if size <= 40 else .55}"/>
      {ET.tostring(mark, encoding="unicode")}
    </svg>"""
    pixels = max(256, size * 2)
    png = svg_to_bytes(svg_string=svg, width=pixels, height=pixels, skip_system_fonts=True)
    with Image.open(BytesIO(png)) as source:
        return source.convert("RGBA").resize((size, size), Image.Resampling.LANCZOS)


def preview(path: Path, icons: dict[int, Image.Image], tray: list[Image.Image]) -> None:
    """Compare app and taskbar sizes on dark and light backgrounds."""
    path.parent.mkdir(parents=True, exist_ok=True)
    sheet = Image.new("RGBA", (800, 390), "#10131a")
    ImageDraw.Draw(sheet).rectangle((400, 0, 799, 389), fill="#edf1f7")
    for start in (24, 424):
        sheet.alpha_composite(icons[128], (start, 24))
        for y, row in ((28, (64, 48, 40)), (112, (32, 24, 20, 16))):
            x = start + 154
            for size in row:
                sheet.alpha_composite(icons[size], (x, y))
                x += size + 20
        for i, icon in enumerate(tray):
            x = start + 120 * i
            sheet.alpha_composite(icon.resize((96, 96), Image.Resampling.NEAREST), (x, 188))
            sheet.alpha_composite(icon, (x + 12, 318))
            sheet.alpha_composite(icon.resize((16, 16), Image.Resampling.LANCZOS), (x + 64, 326))
    sheet.save(path)


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--preview", type=Path, help="Write a dark/light preview PNG")
    args = parser.parse_args()
    ASSETS.mkdir(parents=True, exist_ok=True)
    TRAY.mkdir(parents=True, exist_ok=True)
    icons = {size: render("app", size) for size in ICO_SIZES}
    render("app", 512).save(ASSETS / "starline-icon-512.png", optimize=True)
    ico = ASSETS / "starline.ico"
    sizes = [(size, size) for size in ICO_SIZES]
    icons[256].save(ico, sizes=sizes, append_images=[icons[size] for size in ICO_SIZES[:-1]])
    with Image.open(ico) as saved:
        if saved.ico.sizes() != set(sizes):
            raise ValueError(f"Incomplete icon set in {ico}")
    tray = []
    for state in ("online", "offline", "warn"):
        icon = render(state, 32)
        icon.save(TRAY / f"tray_{state}.png", optimize=True)
        tray.append(icon)
    if args.preview:
        preview(args.preview, icons, tray)


if __name__ == "__main__":
    main()
