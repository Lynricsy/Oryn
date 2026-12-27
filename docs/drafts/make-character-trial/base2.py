from run import *
src=open('/var/tmp/layers/scripts/layers.sh').read(); t=re.search(r'"base\$i" "(.*?)" "\$MC/assets/style.png"',src,re.S).group(1).replace('Plain flat pure white background, no shadow','Fully transparent background with clean alpha edges, no shadow')
js=[]
for d in('otter','pot'):
    p=t.replace('$look',json.load(open(d+'/spec.json'))['look'])
    if d=='pot': p=p.replace('head and upper body behind a desk edge','the whole small body behind a desk edge')
    p=p.replace('clear strand groups in the hair','clear fur groups' if d=='otter' else 'glossy glaze highlights').replace(', bangs do not cover the eyes','')
    js.append((d,p,['/var/tmp/layers/assets/style.png'],d+'/base.png',dict(model='sunburst',size='1536x1024',quality='medium',background='transparent',output_format='png')))
many(js)
