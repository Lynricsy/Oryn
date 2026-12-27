"""小黑点：装好的包里，脸层不该有五官；把脸层、嘴叠好后，嘴和鼻子的位置各只该有一处。"""
import sys,json,base64,io,numpy as np
from PIL import Image
from scipy.ndimage import label, median_filter
def load(p): s=open(p).read(); return json.JSONDecoder().raw_decode(s[s.index('{"v"'):])[0]
for nm,p in (('坏例 绿底自动拆层','/var/tmp/ref2/auto.js'),('好例 管理员(绿底)','/var/tmp/layers/examples/librarian-layers.json'),('这次 透明底','a.json')):
    d=load(p); f=d['parts']['face']; m=d['parts']['mouth:rest']['box']; b=f['box']; a=np.asarray(Image.open(io.BytesIO(base64.b64decode(f['img'].split(',')[1]))).convert('RGBA')).astype(float); H,W=a.shape[:2]
    l=a[...,:3].mean(2); l=np.where(a[...,3]>240,l,np.nan); bgm=np.nanmedian(l); l2=np.nan_to_num(l,nan=bgm); dd=median_filter(l2,25)-l2; lab,n=label(dd>18); out=[]
    ey=d['rig']['eyes']; e=[(q[0],q[1]) if isinstance(q,list) else (q.get('x',0),q.get('y',0)) for q in ey] if isinstance(ey,list) else ey
    for i in range(1,n+1):
        y,x=np.where(lab==i)
        if len(y)<4: continue
        cx,cy=b[0]+x.mean()/W*b[2],b[1]+y.mean()/H*b[3]
        if b[0]+b[2]*.25<cx<b[0]+b[2]*.75 and b[1]+b[3]*.3<cy<b[1]+b[3]*.95: out.append((round(float(cx),1),round(float(cy),1),len(y)))
    print(nm,'嘴',m,'眼',str(e)[:120],'脸上暗点',out)
