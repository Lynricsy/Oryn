"""装好的角色包：每个部件边缘比里面绿多少。旧版（绿底去底）坏例、好例和这次的透明底放一起比。"""
import sys,json,base64,io,numpy as np
from PIL import Image
try: from scipy.ndimage import gaussian_filter as G, minimum_filter as M, label
except ImportError: sys.exit('没有 scipy')
def load(p): s=open(p).read(); return json.JSONDecoder().raw_decode(s[s.index('{"v"'):])[0]
for nm,p in (('坏例 绿底自动拆层','/var/tmp/ref2/auto.js'),('好例 管理员(绿底)','/var/tmp/layers/examples/librarian-layers.json'),('这次 透明底','a.json')):
    P=load(p)['parts']; r=[]
    for k,v in P.items():
        if 'img' not in v or v['box'][2]*v['box'][3]<500: continue
        a=np.pad(np.asarray(Image.open(io.BytesIO(base64.b64decode(v['img'].split(',')[1]))).convert('RGBA')).astype(float),((6,6),(6,6),(0,0))); al=a[...,3]
        I=(M(al,9)>240).astype(float); E=(al>90)&(I==0); w=G(I,8)+1e-3; g=a[...,1]-(a[...,0]+a[...,2])/2; dg=g-G(g*I,8)/w; ok=E&(w>.05); bad=ok&(dg>16)
        lab,n=label(al>90); sz=np.bincount(lab.ravel())[1:]; r.append((bad.sum(),bad.sum()/max(1,ok.sum())*100,k,(sz<60).sum()))
    r.sort(reverse=True); print(nm,'合计偏绿',int(sum(x[0] for x in r)),'点，碎片',int(sum(x[3] for x in r)),'|',' '.join(f'{k}:{int(b)}({c:.1f}%)' for b,c,k,_ in r[:6]))
