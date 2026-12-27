#!/usr/bin/env python3
"""把一组对齐的图层装成角色包：去底、调色、拆眼睛、分出手、算转轴和弯曲、转 WebP。
用法：build.py 角色目录 输出.json    （目录里有 spec.json、base.png、layers/*.png）"""
import json,sys,io,base64,os,colorsys,numpy as np
from PIL import Image,ImageFilter
D,OUT=sys.argv[1].rstrip('/'),sys.argv[2]; spec=json.load(open(f'{D}/spec.json')); HERE=os.path.dirname(os.path.abspath(__file__)); PX=spec.get('px',3.2); DESK=206; notes=[]
def boxb(z,r=9):                                 # 均值模糊
    for ax in(0,1):
        c=np.cumsum(np.pad(z.astype(np.float64),[(r+1,r) if i==ax else (0,0) for i in(0,1)],mode='edge'),ax); n=z.shape[ax]; z=(np.take(c,np.arange(2*r+1,2*r+1+n),ax)-np.take(c,np.arange(n),ax))/(2*r+1)
    return z.astype(np.float32)
def load(n):
    p=f'{D}/layers/{n}.png'
    if not os.path.exists(p): return None
    a=np.asarray(Image.open(p).convert('RGBA')).astype(np.float32).copy()
    if a[...,3].min()>250:                       # 绿底：按绿色超出多少算透明，再去掉边上的绿
        g=a[...,1]-np.maximum(a[...,0],a[...,2]); a[...,3]=np.clip(255-(g-16)*1.6,0,255); a[...,1]=np.minimum(a[...,1],np.maximum(a[...,0],a[...,2])*1.01+1)
    a[...,3]=np.where(a[...,3]<16,0,a[...,3])
    al=Image.fromarray((a[...,3]>60).astype('uint8')*255); keep=np.asarray(al.filter(ImageFilter.MinFilter(5)).filter(ImageFilter.MaxFilter(13)))>0   # 去掉散点
    # 边上残留的绿：里面是暖色而边缘偏绿时，按里面的颜色压回去
    A=Image.fromarray((a[...,3]>250).astype('uint8')*255).filter(ImageFilter.MinFilter(7)); I=np.asarray(A).astype(np.float32)/255; bl=boxb
    wsum=bl(I)+1e-4; dRG=bl(I*(a[...,0]-a[...,1]))/wsum; e=(a[...,3]>0)&(I<.5)&(wsum>.02); lim=a[...,0]-np.clip(dRG,0,90)*.75; a[...,1]=np.where(e&(dRG>8),np.minimum(a[...,1],lim),a[...,1])
    if n not in('expr-rest','expr-closed','expr-happy','expr-sad','iris'): a[...,3]*=keep
    return a
def bbox(a,t=40):
    m=a[...,3]>t; r=np.where(m.any(1))[0]; c=np.where(m.any(0))[0]
    return None if len(r)==0 else (c[0],r[0],c[-1]+1,r[-1]+1)
def tint(a,h):
    """只转某个色相范围里的颜色：[从,到,转多少度,饱和度倍数,明度倍数]，别的颜色不动。"""
    lo,hi,dh,ks,kv=h; r,g,b=[a[...,i]/255 for i in range(3)]; mx,mn=np.max(a[...,:3],2)/255,np.min(a[...,:3],2)/255; d=np.maximum(mx-mn,1e-6)
    H=np.where(mx==r,(g-b)/d%6,np.where(mx==g,(b-r)/d+2,(r-g)/d+4))*60; S=np.where(mx>0,(mx-mn)/np.maximum(mx,1e-6),0)
    w=np.clip((H-lo+6)/6,0,1)*np.clip((hi+6-H)/6,0,1)*np.clip((S-.16)/.16,0,1)*np.clip((mx-.5)/.2,0,1); H2,S2,V2=(H+dh*w)%360,np.clip(S*(1+(ks-1)*w),0,1),np.clip(mx*(1+(kv-1)*w),0,1)
    i=np.floor(H2/60).astype(int)%6; f=H2/60-np.floor(H2/60); p,q,t=V2*(1-S2),V2*(1-S2*f),V2*(1-S2*(1-f)); out=a.copy()
    for c,ch in enumerate(((V2,q,p,p,t,V2),(t,V2,V2,q,p,p),(p,p,t,V2,V2,q))): out[...,c]=np.choose(i,ch)*255
    return out
face=load('face'); fb=bbox(face); base=load('base') if os.path.exists(f'{D}/layers/base.png') else np.asarray(Image.open(f'{D}/base.png').convert('RGBA')).astype(np.float32)
mask=np.abs(base[...,:3]-base[2,2,:3]).sum(2)>36; rr=np.where(mask.sum(1)>8)[0]; cc=np.where(mask.sum(0)>8)[0]; top,left,right=rr[0],cc[0],cc[-1]
body=load('body'); desk=bbox(body)[3]-1; cx=(fb[0]+fb[2])/2
K=min((DESK-3)/(desk-top),165/max(cx-left,right-cx)); U=lambda p:170+(p-cx)*K; V=lambda p:DESK+(p-desk)*K; IX=lambda u:(u-170)/K+cx; IY=lambda v:(v-DESK)/K+desk
h,w=face.shape[:2]; xx,yy=np.meshgrid(U(np.arange(w)+.5),V(np.arange(h)+.5)); parts={}; total=0
def put(id,a,sel=None,down=False,q=88,**kw):
    global total
    a=a.copy()
    if sel is not None: a[...,3]*=sel
    b=bbox(a,24)
    if b is None: notes.append(f'空部件 {id}'); return None
    x0,y0,x1,y1=max(0,b[0]-6),max(0,b[1]-6),min(w,b[2]+6),min(h,b[3]+6); crop=a[y0:y1,x0:x1]
    if down and V(b[3])>DESK-3:                   # 桌沿以下把最后一行往下拉长，跳起来时不露底
        cut=int(round(desk-1-y0)); n=int(20/K); row=crop[cut-4:cut-1].mean(0,keepdims=True); row[...,3]=np.where(crop[cut-3:cut-2,:,3]>200,255,0); crop=np.concatenate([crop[:cut-1],np.repeat(row,n,0)]); y1=y0+crop.shape[0]
    im=Image.fromarray(crop.clip(0,255).astype('uint8')).convert('RGBa'); f=PX*K; im=im.resize((max(2,round(im.width*f)),max(2,round(im.height*f))),Image.LANCZOS).convert('RGBA')
    o=io.BytesIO(); im.save(o,'WEBP',quality=q,method=6,alpha_quality=92); total+=len(o.getvalue())
    parts[id]={'img':'data:image/webp;base64,'+base64.b64encode(o.getvalue()).decode(),'box':[round(float(v),2) for v in (U(x0),V(y0),(x1-x0)*K,(y1-y0)*K)],**kw}; return (float(U(b[0])),float(V(b[1])),float(U(b[2])),float(V(b[3])))
def tipof(a,side,sel=None):                      # 最外最高的点：耳尖、尾尖、手尖
    m=a[...,3]>90
    if sel is not None: m&=sel
    r=np.where(m.sum(1)>2)[0][0]; c=np.where(m[r])[0]; return float(U(c.mean())),float(V(r))
tn=spec.get('tint',{}); T=lambda n,a:tint(a,tn[n]) if a is not None and n in tn else a
fx,fy0,fy1=170.0,float(V(fb[1])),float(V(fb[3])); L,R=xx<fx,xx>=fx; order=[]
def add(id,*a,**k):
    b=put(id,*a,**k)
    if b: order.append(id)
    return b
# 尾巴
t=T('tail',load('tail'))
if t is not None:
    b=bbox(t); tx,ty=tipof(t,0); s=1 if tx>fx else -1; rootx=(U(b[0]) if s>0 else U(b[2])); add('tail',t,down=True,on='body',mesh=[8,12],bend={'from':[round(rootx+s*14,1),DESK],'to':[round((tx+(U(b[2]) if s>0 else U(b[0])))/2,1),round(V(b[1])+14,1)],'ch':'tail','gain':.8*s,'lift':-.45*s,'k':46,'z':.36,'pow':.95,'idle':1.6})
# 后发（或披风后片）：整片垫底，左右两半各自摆
bk=load('back'); bk=T('back',bk) if bk is not None else None
if bk is not None:
    if bk is not None:
        bb=bbox(bk); y0=round((fy0+fy1)/2+10,1); y1=round(min(DESK,float(V(bb[3]))),1); long=y1>fy1+30; so=.9 if long else .8
        add('backC',bk,down=True,on='head',depth=-.7,sheet={'y':[y0,y1+4],'soft':.45*so,'k':60,'wave':.3})
        for S,sel,k in(('L',xx<fx-16,42),('R',xx>=fx+16,38)): add('back'+S,bk,sel,down=True,on='head',depth=-.7,mesh=[6,10],sheet={'y':[y0,y1],'soft':so,'k':k,'wave':1.1 if long else .6,'idle':1.3})
# 脖子：图层里常常漏画，照下巴的肤色垫一块
chin=face[int(fb[3]-(fb[3]-fb[1])*.16),int(cx)-6:int(cx)+6,:3].mean(0); col=lambda k:'#%02x%02x%02x'%tuple(int(min(255,v*k[i])) for i,v in enumerate(chin))
parts['neck']={'svg':f'<defs><linearGradient id="n" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="{col((.9,.72,.66))}"/><stop offset=".6" stop-color="{col((.99,.9,.86))}"/></linearGradient></defs><rect x="{fx-11}" y="{fy1-9:.1f}" width="22" height="32" rx="4" fill="url(#n)"/>','box':[fx-12,round(fy1-10,1),24,34],'on':'body'}; order.append('neck')
body=T('body',body); add('body',body,down=True,on='body',mesh=[4,6]); order.append('@armsBack')
# 肩上的荷叶边、斗篷盖住手臂
ov=spec.get('over')
cape=T('cape',load('cape'))
if cape is not None:
    cb=bbox(cape); add('cape',cape,down=True,on='body',mesh=[8,10],sheet={'y':[round(float(V(cb[1]))+8,1),round(float(V(cb[3])),1)],'soft':.9,'k':52,'wave':.9,'idle':1.1})
elif ov: add('bodyTop',body,np.clip((ov-yy)/3,0,1),on='body',mesh=[6,6],sheet={'y':[round(float(V(bbox(body)[1]))+4,1),ov+4],'soft':.35,'k':110,'wave':.25})
rib=T('ribbon',load('ribbon'))
if rib is not None: rb=bbox(rib); add('ribbon',rib,on='body',mesh=[4,8],sheet={'y':[round(float(V(rb[1]))+3,1),round(float(V(rb[3])),1)],'soft':1.5,'k':46,'z':.2,'wave':.6,'idle':1.8})
# 耳朵
er=T('ears',load('ears'))
if er is not None:
    for S,sel,s in(('L',L,-1),('R',R,1)):
        a=er.copy(); a[...,3]*=sel; b=bbox(a); tx,ty=tipof(a,s); add('ear'+S,er,sel,on='head',depth=-.25,mesh=[5,8],bend={'from':[round(float(U(b[2]) if s<0 else U(b[0]))+s*10,1),round(float(V(b[3]))-10,1)],'to':[round(tx,1),round(ty,1)],'ch':'ear'+S,'gain':.8*s,'soft':1.1,'k':190,'z':.26,'idle':.35})
add('face',face,on='head',depth=.35); order+=['blush','@mouth','@eyes']; parts['blush']={'svg':f'<defs><radialGradient id="a"><stop offset="0" stop-color="#ff7560" stop-opacity=".55"/><stop offset="1" stop-color="#ff7560" stop-opacity="0"/></radialGradient></defs><ellipse cx="145" cy="{fy1-14:.1f}" rx="11" ry="6.5" fill="url(#a)"/><ellipse cx="195" cy="{fy1-14:.1f}" rx="11" ry="6.5" fill="url(#a)"/>','box':[130,round(fy1-24,1),80,20],'on':'head','depth':.7,'show':'blush'}
# 五官：平常 / 闭眼 / 笑 / 难过，各自切成眼、眉、嘴
ew=load('eyewhite'); eb=[]
def rows(a,sel):                                 # 眉、眼、嘴之间的空行
    m=((a[...,3]>70)&sel).sum(1)>0; ys=np.where(m)[0]; seg=[]; s=p=ys[0]
    for y in ys[1:]:
        if y-p>3: seg.append((s,p)); s=y
        p=y
    seg.append((s,p)); return seg
if ew is not None:
    for i,sel in((0,L),(1,R)): a=ew.copy(); a[...,3]*=sel; eb.append(bbox(a))
else: raise SystemExit('缺 eyewhite 图层')
eyT,eyB=min(b[1] for b in eb),max(b[3] for b in eb); H=eyB-eyT; mid=(eyT+eyB)/2
lum=ew[...,:3]@np.array([.3,.59,.11],np.float32); sat=ew[...,:3].max(2)-ew[...,:3].min(2); lash=np.clip((178-lum)/50,0,1); lash=np.maximum(lash,np.clip((sat-70)/40,0,1)); wm=((1-lash)*ew[...,3]>120).astype('uint8')*255
# 眼白：睫毛以内最大的一块，再向睫毛底下多铺一点
def blob(m):
    from collections import deque
    m=m.copy(); lab=np.zeros(m.shape,np.uint8); best=None
    ys,xs=np.where(m)
    if len(ys)==0: return m
    seen=np.zeros(m.shape,bool)
    for y,x in zip(ys[::37],xs[::37]):
        if seen[y,x]: continue
        q=deque([(y,x)]); seen[y,x]=True; pts=[]
        while q:
            a,b=q.popleft(); pts.append((a,b))
            for c,d in((a+1,b),(a-1,b),(a,b+1),(a,b-1)):
                if 0<=c<m.shape[0] and 0<=d<m.shape[1] and m[c,d] and not seen[c,d]: seen[c,d]=True; q.append((c,d))
        if best is None or len(pts)>len(best): best=pts
    o=np.zeros(m.shape,bool); p=np.array(best); o[p[:,0],p[:,1]]=True; return o
iris=T('iris',load('iris')); eyes=[]
for i,sel in((0,L),(1,R)):
    x0,y0,x1,y1=eb[i]; sub=np.zeros(wm.shape,bool); sub[y0:y1,x0:x1]=True; core=blob((wm>0)&sub&sel); big=np.asarray(Image.fromarray(core.astype('uint8')*255).filter(ImageFilter.MaxFilter(9)).filter(ImageFilter.GaussianBlur(1.2))).astype(np.float32)/255
    wh=ew.copy(); wh[...,:3]=np.where((lash>.12)[...,None],np.array([246,232,228],np.float32),wh[...,:3]); wh[...,3]=big*np.minimum(255,ew[...,3]*1.0)
    ls=ew.copy(); ls[...,3]*=np.clip(lash*1.25,0,1)*sel; b=put(f'eye{i}:white',wh); put(f'eye{i}:lash',ls); put(f'eye{i}:iris',iris,sel); eyes.append({'base':round(b[3]-.6,2),'x':round((b[0]+b[2])/2,2)})
def expr(n,eye,mouth):
    a=load('expr-'+n)
    if a is None: return
    a=T('brow',a) if False else a; lo=eyT-H*.12; m0=eyB+H*.06; mouthsel=(np.abs(xx-fx)<20)&(np.arange(h)[:,None]>m0)
    for i,sel in((0,L),(1,R)):
        s=sel&~mouthsel; seg=rows(a,s); cut=None
        for (p0,p1),(q0,q1) in zip(seg,seg[1:]):                      # 眉在最上面一段，离眼睛最近的空行就是分界
            if p1<mid and p1-p0<H*.75: cut=(p1+q0)/2
            break
        yp=np.arange(h)[:,None]
        if cut is None: cut=eyT-H*.1
        b=a.copy(); b[...,3]*=s&(yp<cut)
        if bbox(b): c=T('brow',b); put(f'brow{i}'+('' if n=='rest' else ':'+eye),c)
        if eye!='open': put(f'eye{i}:{eye}',a,s&(yp>=cut))
    put('mouth:'+mouth,a,mouthsel)
expr('rest','open','rest'); expr('closed','closed','closed'); expr('happy','happy','open'); expr('sad','sad','sad'); parts.pop('mouth:closed',None)
# 前发
fr=load('front')
if fr is not None: fr=T('front',fr); b=bbox(fr); y0,y1=float(V(b[1])),float(V(b[3])); add('front',fr,on='head',depth=.9,mesh=[10,14],sheet={'y':[round(y0+(y1-y0)*.2,1),round(y1,1)],'soft':.9 if y1>fy1+20 else .6,'k':52,'wave':.6 if y1>fy1+20 else .4})
order+=['@brows']
gl=T('glasses',load('glasses'))
if gl is not None: add('glasses',gl,on='head',depth=1.25)
for n in spec.get('acc',[]):
    a=T(n,load(n))
    if a is not None: b=bbox(a); add(n,a,on='head',depth=.85,mesh=[6,10],bend={'from':[round(float(U((b[0]+b[2])/2)),1),round(float(V(b[1])),1)],'to':[round(float(U((b[0]+b[2])/2)),1),round(float(V(b[3])),1)],'soft':.6,'k':90,'z':.24,'idle':.5})
# 桌上的东西：挂着的会晃
for n in spec.get('desk',[]):
    a=T(n,load(n))
    if a is not None: b=bbox(a); add(n,a,on='world',mesh=[4,8],free=True,bend={'from':[round(float(U((b[0]+b[2])/2)),1),DESK],'to':[round(float(U((b[0]+b[2])/2)),1),round(float(V(b[1])),1)],'soft':.5,'k':80,'z':.14,'idle':.5}); parts[n]['glow']=spec.get('glow')==n
order+=['prop:lap','@armsFront','@steam']
# 手臂
def skin(a): r,g,bb=a[...,0],a[...,1],a[...,2]; return (r>215)&(g>150)&(bb>120)&(r-bb>14)&(r-bb<120)&(g-bb>-6)&(bb<240)
ar=T('arms',load('arms')); fc=face[int(fb[1]+(fb[3]-fb[1])*.35),int(cx),:3]
for S,sel,s in(('L',L,-1),('R',R,1)):
    b=put(f'arm{S}:rest',ar,sel,down=True); P=[round((b[2]-9) if s<0 else (b[0]+9),1),round(b[1]+6,1)]; hs=skin(ar)&sel&(yy>DESK-17); hm=np.asarray(Image.fromarray(hs.astype('uint8')*255).filter(ImageFilter.MinFilter(3)).filter(ImageFilter.MaxFilter(9)).filter(ImageFilter.GaussianBlur(1))).astype(np.float32)/255
    hb=put(f'hand{S}:rest',ar,hm*(yy>DESK-17)); tip=[round((hb[0]+hb[2])/2,1),DESK-5] if hb else [P[0],DESK]
    parts[f'arm{S}:rest'].update(pivot=P,tip=tip,angle=90-s*5,mesh=[5,8])
def match(a):                                     # 新姿势的衣料颜色对齐到原来的手臂
    def dom(z):
        c=z[(z[...,3]>200)][:,:3]; m=c.max(1)-c.min(1); c=c[m>70]; return np.median(c,0) if len(c)>400 else None
    p,q=dom(ar),dom(a)
    if p is None or q is None: return a
    a=a.copy(); m=np.clip(1-np.abs(a[...,:3]-q).sum(2)/190,0,1)[...,None]**.5; g=np.clip(p/np.maximum(q,1),.75,1.3); a[...,:3]=np.clip(a[...,:3]*(1+(g-1)*m),0,255); return a
rp={S:parts[f'arm{S}:rest']['pivot'] for S in 'LR'}
wv=load('wave')
if wv is not None:
    wv=match(wv); tx,ty=tipof(wv,1); side='R' if tx>fx else 'L'; o='L' if side=='R' else 'R'; fl=wv[:,::-1].copy(); sh=int(round(2*cx-w)); fl=np.roll(fl,sh,1)
    for S,a,s in((side,wv,1),(o,fl,-1)):
        s=1 if S=='R' else -1; x=tx if S==side else 2*fx-tx; b=put(f'arm{S}:wave',a); parts[f'arm{S}:wave'].update(front=True,pivot=[round(b[0]+8 if s>0 else b[2]-8,1),round(b[3]-(b[3]-b[1])*.42,1)],tip=[round(x,1),round(ty,1)],angle=-45 if s>0 else 225,mesh=[7,10],bend={'from':[round(x,1),round(ty+(b[3]-ty)*.45,1)],'to':[round(x,1),round(b[3],1)],'soft':0,'idle':.8,'ch':S+'R','gain':-.5,'k':68,'z':.25})
for p in('hold','cover'):
    a=load(p)
    if a is not None: a=match(a); b=put('arms:'+p,a,down=False); parts['arms:'+p].update(front=True,rise=round(max(.6,(b[1]-(float(V(eyB))+3))/22),2) if p=='hold' else 1,pivot=[fx,round(b[3]-6,1)],tip=[fx,round(b[1]+4,1)],mesh=[8,10],sheet={'y':[round(b[1]+12,1),round(b[3],1)],'soft':.4,'k':70,'wave':.4,'idle':.6})
th=load('think')
if th is not None: th=match(th); b=put('armR:think',th); parts['armR:think'].update(front=True,pivot=rp['R'],tip=[round(b[0]+4,1),round(b[1]+4,1)],angle=30,mesh=[6,8])
com=json.load(open(f'{HERE}/common.json')); parts.update({k:v for k,v in com['parts'].items() if k not in parts and k not in spec.get('skip',[])})
bk0=[parts.get(f'brow{i}',{}).get('box') for i in(0,1)]; m=parts['mouth:rest']['box']
if 'mouth:o' in parts: q=parts['mouth:o']; q['at']=[round(m[0]+m[2]/2,2),round(m[1]+m[3]/2,2)]
sm=load('small'); small=None
if sm is not None:
    q=bbox(sm); sz=max(q[2]-q[0],q[3]-q[1])*1.03; mx,my=(q[0]+q[2])/2,(q[1]+q[3])/2; im=Image.fromarray(sm.clip(0,255).astype('uint8')).convert('RGBa').crop([int(mx-sz/2),int(my-sz/2),int(mx+sz/2),int(my+sz/2)]).resize((256,256),Image.LANCZOS).convert('RGBA'); o=io.BytesIO(); im.save(o,'WEBP',quality=88); small={'img':'data:image/webp;base64,'+base64.b64encode(o.getvalue()).decode()}; total+=len(o.getvalue())
pack={'v':2,**({'small':small} if small else {}),'name':spec['name'],'rig':{'neck':[fx,round(fy1+4,1)],'face':[fx,round((fy0+fy1)/2+8,1)],'eyes':eyes,'brows':[[round(b[0]+b[2]/2,1),round(b[1]+b[3]/2,1)] if b else [0,0] for b in bk0],'mouth':[round(m[0]+m[2]/2,2),round(m[1]+m[3]/2,2)],'zc':[231,89],'z':[236,84],'dots':[232,34],'look':[1.9,1.2]},'order':order,'petals':com['petals'],'parts':parts}
json.dump(pack,open(OUT,'w'),ensure_ascii=False,separators=(',',':'))
print(f"{OUT} 共 {len(parts)} 个部件，图片 {total//1024} KB，文件 {os.path.getsize(OUT)//1024} KB；比例 {K:.4f}");
for n in notes: print('注意：',n)
