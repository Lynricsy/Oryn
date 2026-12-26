"""把草稿摆到台面坐标里：去边、底边贴桌面、居中，另出一张叠了坐标格的给模型看。"""
import sys,subprocess as sp
from PIL import Image,ImageDraw,ImageFont
import numpy as np
src,out=sys.argv[1:3]; H=float(sys.argv[3]) if len(sys.argv)>3 else 200
im=Image.open(src).convert('RGBA'); a=np.array(im)[...,3]
ys,xs=np.where(a>40); im=im.crop((xs.min(),ys.min(),xs.max()+1,ys.max()+1))
k=min(2*H/im.height, 2*312/im.width); im=im.resize((round(im.width*k),round(im.height*k)),Image.LANCZOS)
# 以身体底边的中心为中轴，而不是整张图的中心：耳朵、把手不对称时脸才居中
b=np.array(im)[-24:,:,3]>40; c=np.where(b.any(0))[0]; cx=(c.min()+c.max())/2
S=Image.new('RGBA',(680,492)); S.alpha_composite(im,(max(0,round(340-cx)),max(0,60+412-im.height)))
S.save(out)
G=Image.new('RGBA',(1360,984),(234,245,248,255)); G.alpha_composite(S.resize((1360,984),Image.LANCZOS)); d=ImageDraw.Draw(G)
f=ImageFont.truetype('/usr/share/fonts/TTF/DejaVuSans.ttf',15) if __import__('os').path.exists('/usr/share/fonts/TTF/DejaVuSans.ttf') else ImageFont.load_default(15)
for x in range(0,341,10): d.line([(x*4,0),(x*4,984)],fill=(0,60,80,110 if x%50==0 else 42))
for y in range(-30,217,10): d.line([(0,(y+30)*4),(1360,(y+30)*4)],fill=(0,60,80,110 if y%50==0 else 42))
for x in range(20,341,20): d.text((x*4+2,2),str(x),font=f,fill=(0,40,60,255))
for y in range(-20,217,20): d.text((2,(y+30)*4+1),str(y),font=f,fill=(0,40,60,255))
G.convert('RGB').save(out.replace('.png','-grid.png'))
