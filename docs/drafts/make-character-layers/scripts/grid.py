#!/usr/bin/env python3
"""定稿图叠画布坐标格。用法：grid.py base.png 输出目录"""
import sys,numpy as np
from PIL import Image,ImageDraw,ImageFont
im=Image.open(sys.argv[1]).convert('RGB'); O=sys.argv[2]; a=np.asarray(im).astype(int); m=np.abs(a-a[2,2]).sum(2)>36; r=np.where(m.sum(1)>8)[0]; c=np.where(m.sum(0)>8)[0]
desk=r[-1]; top=r[0]; up=m[top:top+int((desk-top)*.45)]; cc=np.where(up.sum(0)>6)[0]; cx=(cc[0]+cc[-1])/2; s=min(203/(desk-top),165/max(cx-c[0],c[-1]-cx)); X=lambda u:(u-171)/s+cx; Y=lambda v:(v-206)/s+desk; f=ImageFont.load_default(22)
def crop(n,x0,y0,x1,y1,W,st):
    b=[int(round(q)) for q in(X(x0),Y(y0),X(x1),Y(y1))]; z=W/(b[2]-b[0]); k=im.crop(b).resize((W,int((b[3]-b[1])*z)),Image.LANCZOS); d=ImageDraw.Draw(k,'RGBA')
    for ax,(p0,p1) in enumerate(((x0,x1),(y0,y1))):
        for i in range(int((p1-p0)/st)+1):
            v=p0+i*st; big=i%2==0; q=((X(v) if ax==0 else Y(v))-b[ax])*z; d.line((q,0,q,k.height) if ax==0 else (0,q,W,q),fill=(0,60,255,120 if big else 60))
            if big: d.text((q+2,1) if ax==0 else (2,q+1),str(v),fill=(0,40,200),font=f)
    k.save(f'{O}/g-{n}.jpg',quality=88)
crop('all',10,0,330,210,1200,10); crop('head',80,0,262,120,1200,5); crop('face',122,76,220,134,1150,2); crop('body',70,118,272,208,1200,5); print('一张图片像素 = %.3f 单位'%s)
