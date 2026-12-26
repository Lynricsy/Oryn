"""把几张草稿拼成一张给主人选的图：去边、同样大小、底边对齐、标上序号，底是透明的，由页面垫主题色。
用法：python3 drafts.py 输出.webp 草稿1.png 草稿2.png 草稿3.png"""
import sys
import numpy as np
from PIL import Image, ImageDraw, ImageFont
out, src = sys.argv[1], sys.argv[2:]
W, H, Z = 400, 420, 4
sheet = Image.new('RGBA', (W * len(src), H))
for i, f in enumerate(src):
    im = Image.open(f).convert('RGBA'); a = np.array(im)[..., 3]
    # 四角不透明，说明底没去干净：拼进去会是一块死板的底色
    if min(a[4, 4], a[4, -5]) > 8: sys.exit(f'{f} 的底不是透明的，重新出这一张')
    ys, xs = np.where(a > 40); im = im.crop((xs.min(), ys.min(), xs.max() + 1, ys.max() + 1))
    k = min(356 / im.width, 366 / im.height); im = im.resize((round(im.width * k), round(im.height * k)), Image.LANCZOS)
    sheet.alpha_composite(im, (W * i + (W - im.width) // 2, H - 14 - im.height))
    b = Image.new('RGBA', (52 * Z, 52 * Z)); d = ImageDraw.Draw(b); d.ellipse((2 * Z, 2 * Z, 50 * Z, 50 * Z), fill=(0, 124, 137, 255))
    d.text((26 * Z, 26 * Z), str(i + 1), font=ImageFont.load_default(30 * Z), anchor='mm', fill='white')
    sheet.alpha_composite(b.resize((52, 52), Image.LANCZOS), (W * i + 14, 12))
sheet.save(out, quality=88, method=6)
