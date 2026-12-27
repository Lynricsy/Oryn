#!/usr/bin/env python3
"""查每一层：在不在、位置对不对得上定稿、有没有画多或画少。每行：通过|重出 层名 原因"""
import sys,json,os,numpy as np
from PIL import Image
D=sys.argv[1]; spec=json.load(open(f'{D}/spec.json')); W=None
base=np.asarray(Image.open(f'{D}/base.png').convert('RGB')).astype(int); H,WW=base.shape[:2]; bm=np.abs(base-base[2,2]).sum(2)>36
def load(n):
    p=f'{D}/layers/{n}.png'
    if not os.path.exists(p): return None
    im=Image.open(p).convert('RGBA')
    if n!='small' and im.size!=(WW,H): im=im.resize((WW,H))
    a=np.asarray(im).astype(int); al=a[...,3].copy()
    if al.min()>250: al=np.where(a[...,1]-np.maximum(a[...,0],a[...,2])>60,0,255)
    return a,al>128
def bb(m): r=np.where(m.sum(1)>2)[0]; c=np.where(m.sum(0)>2)[0]; return None if len(r)<3 or len(c)<3 else (c[0],r[0],c[-1],r[-1])
fixed=[n for n in ["face","front","back","body","arms","expr-rest","expr-closed","expr-happy","expr-sad","eyewhite","iris","wave","hold","cover","think","small"] if n not in spec.get('skip',[])]; names=fixed+[k for k in spec.get('layers',{}) if k not in fixed]
F=load('face'); fb=bb(F[1]) if F else None; A=load('arms'); aa=A[1].sum() if A else 1; E=load('eyewhite'); eb=bb(E[1]) if E else None
for n in names:
    q=load(n)
    if q is None: print('重出',n,'没有出图'); continue
    a,m=q; b=bb(m); cov=m.mean(); why=[]
    if b is None or cov<.0006: print('重出',n,'几乎是空的'); continue
    if cov>.75: why.append('没有去掉背景')
    if n in('body','arms','tail','face','front') or n in spec.get('layers',{}) :
        d=np.abs(a[...,:3]-base).sum(2)[m]; k=np.percentile(d,25 if n not in('face','body') else 35)
        if k>70: why.append(f'和定稿对不上（差 {k:.0f}）')
    if n=='face' and fb and not .55<(fb[2]-fb[0])/max(1,fb[3]-fb[1])<1.7: why.append('脸的比例不对')
    if n.startswith('expr') or n in('eyewhite','iris'):
        if fb:
            cx=(fb[0]+fb[2])/2; l,r=m[:,:int(cx)].sum(),m[:,int(cx):].sum()
            if min(l,r)<.35*max(l,r): why.append('左右眼不一样大')
            if b[0]<fb[0]-60 or b[2]>fb[2]+60: why.append('画出脸外')
            if m.sum()>.45*F[1].sum(): why.append('把皮肤也画进来了')
        if eb and n!='iris':
            t=(m[eb[1]:eb[3]+1].sum()); 
            if t<.1*E[1].sum(): why.append('眼睛位置对不上')
    if n in('wave','think') and not .25<m.sum()/aa<1.6: why.append('手臂太大或太小')
    if n in('hold','cover') and not .5<m.sum()/aa<2.6: why.append('手臂太大或太小')
    if n=='arms':
        cx=WW/2 if not fb else (fb[0]+fb[2])/2; l,r=m[:,:int(cx)].sum(),m[:,int(cx):].sum()
        if min(l,r)<.45*max(l,r): why.append('少了一只手臂')
    print('重出' if why else '通过',n,'；'.join(why))
