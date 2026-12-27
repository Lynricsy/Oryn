"""检查这组样片的结构和可重放性，不判断画质，也不是生产 SVG 清洗器。"""

import json
import re
import xml.etree.ElementTree as ET
from pathlib import Path

from PIL import Image, ImageChops

ROOT = Path(__file__).resolve().parents[1]
FAILURES = ROOT / "failures"
SVG = "{http://www.w3.org/2000/svg}"


def require(ok, message):
    if not ok:
        raise ValueError(message)


def check_vector():
    root = ET.parse(ROOT / "vector/librarian.svg").getroot()
    require(root.get("viewBox") == "0 0 1024 1024", "转轴按 1024 方画布设置")
    elements = {
        SVG + name
        for name in (
            "svg defs linearGradient radialGradient stop g path rect circle ellipse line polygon polyline"
        ).split()
    }
    ids = {}
    gradients = set()
    for node in root.iter():
        require(node.tag in elements, f"不支持的元素：{node.tag}")
        if "id" in node.attrib:
            key = node.attrib["id"]
            require(key not in ids, f"重复 ID：{key}")
            ids[key] = node
        for key, value in node.items():
            require(
                not key.lower().startswith("on")
                and key not in ("style", "href")
                and "}" not in key,
                f"不支持的属性：{key}",
            )
            if "url(" in value:
                ref = re.fullmatch(r"url\(#([^()]+)\)", value)
                require(ref, f"不是本图渐变引用：{value}")
                gradients.add(ref[1])
    for key in gradients:
        require(
            key in ids
            and ids[key].tag in (SVG + "linearGradient", SVG + "radialGradient"),
            f"找不到渐变：{key}",
        )
    for parent, children in {
        None: "body head left right book lamp",
        "body": "cape ribbon",
        "head": "back eyes shut mouth bangs lockL lockR",
        "lamp": "glow",
    }.items():
        group = root if parent is None else ids[parent]
        for key in children.split():
            require(
                key in ids and ids[key] in group and ids[key].tag == SVG + "g",
                f"缺少 {parent or '根节点'} 下的组：{key}",
            )
            require(
                "transform" not in ids[key].attrib, f"{key} 的初始变换会被播放器覆盖"
            )
    require(ids["shut"].get("opacity") == "0", "静止稿不应同时显示睁眼和闭眼")
    with Image.open(ROOT / "vector/avatar.webp") as avatar:
        require(
            avatar.size == (176, 176) and "A" in avatar.getbands(),
            "预期 176 方形透明小头像",
        )
        avatar.load()


def layers(case):
    layout = json.loads((case / "layout.json").read_text())
    size = tuple(layout["size"])
    require(size == (1024, 1024), f"{case} 的画布与原图不符")
    for name, (x, y, w, h) in layout["layers"].items():
        require(
            0 <= x < x + w <= size[0] and 0 <= y < y + h <= size[1], f"{name} 裁框越界"
        )
        with Image.open(case / "layers" / f"{name}.webp") as tile:
            require(tile.size == (w, h), f"{name} 裁框与像素不符")
            full = Image.new("RGBA", size)
            full.paste(tile, (x, y))
            yield name, full


def check_cut():
    case = FAILURES / "cut"
    with Image.open(FAILURES / "original.png") as original:
        require(
            original.size == (1024, 1024) and "A" in original.getbands(),
            "不要丢失底稿透明度",
        )
    idle = Image.new("RGBA", (1024, 1024), "#1d2733")
    shut = idle.copy()
    joints = {
        "right": (2, (697, 796)),
        "ribbon": (-0.5, (474, 610)),
        "cape": (-0.22, (474, 610)),
    }
    for name in ("back", "face", "eyes", "shut", "bangs", "lockL", "lockR"):
        joints[name] = (1, (472, 534))
    for name, layer in layers(case):
        for canvas, angle, hidden in [(idle, 0, "shut"), (shut, 6, "eyes")]:
            if name == hidden:
                continue
            tile = layer
            if name in joints:
                # 原样片在零度时也经过预乘透明度的重采样，不能直接贴图。
                factor, pivot = joints[name]
                tile = layer.rotate(angle * factor, Image.Resampling.BICUBIC, center=pivot)
            canvas.alpha_composite(tile)
    for pose, rendered in [("idle", idle), ("shut", shut)]:
        with Image.open(case / f"{pose}.png") as expected:
            diff = ImageChops.difference(rendered.convert("RGB"), expected)
            require(
                diff.getbbox() is None, f"{pose} 不能复现，差异框：{diff.getbbox()}"
            )
    require(
        {key for key, _ in layers(FAILURES / "aligned")}
        == set("face eyes shut bangs back body raised sad".split()),
        "自动对位八层不齐",
    )


if __name__ == "__main__":
    check_vector()
    check_cut()
    print("矢量、头像与两组裁框通过；空闲和闭眼失败样片逐像素复现。")
