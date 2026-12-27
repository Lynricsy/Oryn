"""叠回去和定稿比；再查每层边缘颜色与里面的差、散点。"""
import sys,numpy as np
from PIL import Image,ImageFilter
D=sys.argv[1]
def L(n): return np.asarray(Image.open(f'{D}/layers/{n}.png').convert('RGBA')).astype(float)
base=np.asarray(Image.open(f'{D}/base.png').convert('RGBA')).astype(float)
bg=np.full(base.shape[:2]+(3,),90.)
def over(c,a): k=a[...,3:]/255; return c*(1-k)+a[...,:3]*k
c=bg
for n in('back','body','arms','cape','ribbon','face','expr-rest','front','glasses','lamp'): c=over(c,L(n))
t=over(bg,base); d=np.abs(c-t).sum(2); sm=np.asarray(Image.fromarray(np.clip(d/3,0,255).astype('uint8')).filter(ImageFilter.BoxBlur(6))).astype(float)
print('叠回去：平均差 %.1f，明显不同的面积 %.2f%%'%(d.mean()/3,(sm>28).mean()*100))
Image.fromarray(np.concatenate([t,c,np.repeat(np.clip(d,0,255)[...,None],3,2)],1).astype('uint8')).resize((1920,427)).save(f'{D}/re.png')
from collections import deque
for n in('face','front','back','body','arms','cape','ribbon','glasses','lamp','expr-rest','wave','hold','cover'):
    a=L(n); al=a[...,3]; E=(al>60)&(np.asarray(Image.fromarray((al>200).astype('uint8')*255).filter(ImageFilter.MinFilter(9)))==0); I=np.asarray(Image.fromarray((al>250).astype('uint8')*255).filter(ImageFilter.MinFilter(9)))>0
    w=np.asarray(Image.fromarray((I*255).astype('uint8')).filter(ImageFilter.GaussianBlur(10))).astype(float)/255+1e-3
    f=lambda z:np.asarray(Image.fromarray((z*I).astype('float32')).filter(ImageFilter.GaussianBlur(10)))/w
    green=(a[...,1]-(a[...,0]+a[...,2])/2); dg=green-f(green); ok=E&(w>.03)
    print(f'{n:10} 边缘比里面绿 >14 的占 {(ok&(dg>14)).sum()/max(1,ok.sum())*100:.2f}%  半透明像素占 {((al>16)&(al<240)).sum()/max(1,(al>16).sum())*100:.1f}%')
