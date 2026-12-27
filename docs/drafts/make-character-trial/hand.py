import numpy as np
from PIL import Image
def P(d,n):
    a=np.asarray(Image.open(f'{d}/layers/{n}.png').convert('RGBA').resize((384,256))).astype(float); return a[a[...,3]>240][:,:3]
def chroma(c): s=c.sum(1,keepdims=True)+1; return c/s
def hist(c):
    q=np.floor(chroma(c)[:,:2]*60).astype(int); h={}
    for k in map(tuple,q): h[k]=h.get(k,0)+1
    return h
for d,ns in(('a',('wave','think','cover','hold')),('otter',('wave','think','cover','hold')),('otter2',('wave','think','cover','hold')),('pot',('wave','think','cover','hold'))):
    ref=hist(P(d,'arms')); T=sum(ref.values()); keep={(x+i,y+j) for (x,y),v in ref.items() if v>T*.004 for i in(-1,0,1) for j in(-1,0,1)}
    print(d,{n:'%.0f%%'%(sum(v for k,v in hist(P(d,n)).items() if k not in keep)/len(P(d,n))*100) for n in ns})
for d in('a','otter','pot'):
    out=[]
    for n in('face','expr-closed','front','body','arms'):
        try: a=np.asarray(Image.open(f'{d}/layers/{n}.png').convert('RGBA'))[...,3]
        except FileNotFoundError: continue
        out.append(f'{n}:{((a>2)&(a<40)).mean()*100:.1f}%')
    print(d,'淡雾',out)
