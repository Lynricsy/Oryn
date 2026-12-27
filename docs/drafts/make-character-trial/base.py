from run import *
print('账本已花 $%.2f'%ledger())
s=json.load(open('a/spec.json')); src=open('/var/tmp/layers/scripts/layers.sh').read()
m=re.search(r'"base\$i" "(.*?)" "\$MC/assets/style.png"',src,re.S); p=m.group(1).replace('$look',s['look'])
p=re.sub(r'(Flat|flat|Solid|solid|On a|on a)[^.]*#00FF00[^.]*\.','',p)+' Fully transparent background with clean alpha edges.'
print(p[-700:])
many([(f'base{i}',p,['/var/tmp/layers/assets/style.png'],f'a/base{i}.png',dict(model='sunburst',size='1536x1024',quality='medium',background='transparent',output_format='png')) for i in(1,2,3)])
