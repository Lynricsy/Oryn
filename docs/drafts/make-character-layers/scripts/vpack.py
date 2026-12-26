#!/usr/bin/env python3
"""矢量部件装成角色包：vpack.py parts.json 角色.json（旁边有 rig.json 时覆盖默认的转轴和顺序）"""
import json,subprocess,io,sys,re
from concurrent.futures import ThreadPoolExecutor
from PIL import Image
import os
HERE=os.path.dirname(os.path.abspath(__file__)); src,out=sys.argv[1:3]; parts=json.load(open(src)); rig=json.load(open(f'{HERE}/rig.default.json')); small=parts.pop('small',None)
o=os.path.join(os.path.dirname(os.path.abspath(src)),'rig.json')
if os.path.exists(o): u=json.load(open(o)); rig['parts'].update(u.pop('parts',{})); rig['rig'].update(u.pop('rig',{})); rig.update(u)
com=json.load(open(f'{HERE}/common.json')); parts.update({k:v['svg'] for k,v in com['parts'].items() if k not in parts and k!='glow'}); X,Y,W,H=-20,-40,380,280; S=3
def box(kv):
    k,s=kv; svg=f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="{X} {Y} {W} {H}" width="{W*S}" height="{H*S}">{s}</svg>'
    im=Image.open(io.BytesIO(subprocess.run(['rsvg-convert'],input=svg.encode(),capture_output=True,check=True).stdout)).convert('RGBA')
    b=im.getchannel('A').point(lambda v:255 if v>2 else 0).getbbox() or (60,120,63,123); m=1.2
    return k,[round(v,1) for v in (b[0]/S+X-m,b[1]/S+Y-m,(b[2]-b[0])/S+2*m,(b[3]-b[1])/S+2*m)]
with ThreadPoolExecutor(12) as ex: boxes=dict(ex.map(box,parts.items()))
num=lambda s:re.sub(r'-?\d+\.\d{2,}',lambda m:('%.1f'%float(m[0])).rstrip('0').rstrip('.') or '0',s)
pk={k:rig[k] for k in rig if k!='parts'}
if small: pk['small']={'svg':small}
pk['parts']={k:{'svg':parts[k] if '--raw' in sys.argv else parts[k],'box':boxes[k],**rig['parts'].get(k,rig['parts'].get(re.sub(r'\d','#',k),{}))} for k in parts}
for d in ('armR',):
    h=pk['parts'].get(d+':hold')
    if h and d+':think' not in pk['parts']: q=json.loads(json.dumps(h)); q['svg']='<g transform="translate(-3 -27)">'+q['svg']+'</g>'; q['box'][0]-=3; q['box'][1]-=27; q['pivot']=[q['pivot'][0]-3,q['pivot'][1]-27]; q['tip']=[q['tip'][0]-3,q['tip'][1]-27]; pk['parts'][d+':think']=q
json.dump(pk,open(out,'w'),ensure_ascii=False,separators=(',',':')); print(out,round(len(json.dumps(pk))/1024),'KB')
