# 生成风衡图标：浅米底 + 橙色气流弧 + 中心温度点。
# 输出 ICON.PNG(512) ICON_256.PNG(256) app/ui/images/icon_{64,256}.png
from PIL import Image, ImageDraw
import math, os

ROOT = os.path.join(os.path.dirname(__file__), "..")

def base(size):
    img = Image.new("RGBA", (size, size), (0, 0, 0, 0))
    d = ImageDraw.Draw(img)
    # 圆角底
    r = int(size * 0.22)
    d.rounded_rectangle([0, 0, size - 1, size - 1], radius=r, fill=(250, 246, 239, 255))
    return img, d

def icon(size):
    img, d = base(size)
    cx, cy = size * 0.5, size * 0.52
    accent = (232, 89, 12, 255)
    ink = (60, 55, 48, 255)

    def arc(r, w, start, sweep, col):
        bbox = [cx - r, cy - r, cx + r, cy + r]
        d.arc(bbox, start, start + sweep, fill=col, width=w)

    # 三道风弧（右上向左下的气流）
    lw = max(3, int(size * 0.055))
    arc(size * 0.36, lw, 210, 260, accent)
    arc(size * 0.26, lw, 210, 240, (232, 89, 12, 180))
    arc(size * 0.15, lw, 210, 220, (232, 89, 12, 130))

    # 中心温度点 + 刻度感
    pr = size * 0.055
    d.ellipse([cx - pr, cy - pr, cx + pr, cy + pr], fill=ink)

    # 底部小刻度线（平衡杆意象：风衡）
    y = size * 0.87
    for i, x in enumerate([0.30, 0.5, 0.70]):
        xx = size * x
        w = size * (0.035 if i == 1 else 0.02)
        d.rounded_rectangle([xx - w / 2, y - size * 0.012, xx + w / 2, y + size * 0.012],
                            radius=int(size * 0.01), fill=ink if i == 1 else (163, 154, 139, 255))
    return img

os.makedirs(os.path.join(ROOT, "app", "ui", "images"), exist_ok=True)
icon(512).save(os.path.join(ROOT, "ICON.PNG"))
icon(256).save(os.path.join(ROOT, "ICON_256.PNG"))
icon(256).save(os.path.join(ROOT, "app", "ui", "images", "icon_256.png"))
icon(64).save(os.path.join(ROOT, "app", "ui", "images", "icon_64.png"))
print("icons generated")
