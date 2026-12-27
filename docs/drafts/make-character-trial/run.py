import sys,json,time,subprocess,os,re
from concurrent.futures import ThreadPoolExecutor as T
sys.path.insert(0,'/var/tmp/char'); import gen
def cost(rs):
    c=0
    for r in rs:
        u=r.get('usage') or {}; d=u.get('input_tokens_details') or {}
        c+=(d.get('text_tokens',0)*5+d.get('image_tokens',0)*8+u.get('output_tokens',0)*30)/1e6
    return c
def ledger(): return cost([json.loads(l) for l in open('/var/tmp/char/cost.jsonl')])
def sh(f,n=''): return subprocess.run(['bash','-c',f'source /var/tmp/layers/scripts/layers.sh; {f}'],capture_output=True,text=True).stdout.strip()
def one(j):
    n,p,ims,out,kw=j; t=time.time()
    for k in range(3):
        try: r=gen.edit(p,ims,out,**kw); return n,r,k,time.time()-t
        except Exception as e: err=str(e)[:200]; print('失败',n,k,err,flush=True)
    return n,None,3,time.time()-t
def many(js,w=20):
    t=time.time()
    with T(w) as ex: rs=list(ex.map(one,js))
    ok=[r for _,r,_,_ in rs if r]; print(f'{len(ok)}/{len(js)} 张，墙钟 {time.time()-t:.0f}s，单张 {min(x[3] for x in rs):.0f}–{max(x[3] for x in rs):.0f}s，重试 {sum(x[2] for x in rs)}，${cost(ok):.3f}',flush=True); return rs
