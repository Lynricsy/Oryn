#!/usr/bin/env python3
"""量每一层相对定稿偏了多少像素、放大多少。只量和定稿姿势相同的层。用法：align.py 目录"""
import sys,os,json,numpy as np
from PIL import Image
D=sys.argv[1]; B=np.asarray(Image.open(f'{D}/base.png').convert('RGB')).astype(np.int16); H,W=B.shape[:2]; rng=np.random.default_rng(1)
same=['face','front','back','body','arms','eyewhite','expr-rest','iris']+[k for k in json.load(open(f'{D}/spec.json')).get('layers',{})]+(['tail','ears'] if os.path.exists(f'{D}/layers/tail.png') else [])
for n in dict.fromkeys(same):
    p=f'{D}/layers/{n}.png'
    if not os.path.exists(p): continue
    im=Image.open(p).convert('RGBA'); size=im.size; a=np.asarray(im).astype(np.int16); al=a[...,3]
    if al.min()>250: al=np.where(a[...,1]-np.maximum(a[...,0],a[...,2])>60,0,255)
    c=a[...,:3]; g=np.abs(np.diff(c,axis=1,prepend=c[:,:1])).sum(2)+np.abs(np.diff(c,axis=0,prepend=c[:1])).sum(2); er=al>250; er[1:]&=al[:-1]>250; er[:,1:]&=al[:,:-1]>250; er[:-3]&=al[3:]>250; er[:,:-3]&=al[:,3:]>250
    ys,xs=np.where(er&(g>24))
    if len(ys)<200: ys,xs=np.where(er)
    if len(ys)<50: print(n,'点太少，量不了'); continue
    k=rng.choice(len(ys),min(5000,len(ys)),False); ys,xs=ys[k],xs[k]; col=c[ys,xs]; cx,cy=xs.mean(),ys.mean()
    def score(dx,dy,s):
        x=np.round((xs-cx)*s+cx+dx).astype(int); y=np.round((ys-cy)*s+cy+dy).astype(int); ok=(x>=0)&(x<W)&(y>=0)&(y<H); d=np.abs(B[y.clip(0,H-1),x.clip(0,W-1)]-col).sum(1); return float((ok&(d<26)).mean())
    best=max((score(dx,dy,s),dx,dy,s) for s in(.94,.96,.98,1,1.02,1.04,1.06) for dx in range(-40,41,4) for dy in range(-40,41,4)); _,x0,y0,s0=best
    best=max((score(dx,dy,s),dx,dy,s) for s in np.arange(s0-.015,s0+.016,.005) for dx in range(x0-4,x0+5) for dy in range(y0-4,y0+5)); z=score(0,0,1)
    if z>=best[0]-.012: best=(z,0,0,1.0)
    print(f'{n}: 偏移 ({best[1]}, {best[2]}) 像素，缩放 {best[3]:.3f}，吻合 {best[0]:.0%}（原位 {z:.0%}），图片尺寸 {size[0]}x{size[1]}')
