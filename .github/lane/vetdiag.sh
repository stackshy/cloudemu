cat > /tmp/sum.py <<'PY'
import json,collections,datetime,sys
g=json.load(open('/tmp/g.json')); p=lambda s: datetime.datetime.fromisoformat(s[:26].rstrip('Z')+'+00:00' if '+' not in s[:26] else s).timestamp()
c=collections.defaultdict(lambda:[0,0.0]); t=[]
for a in g:
    s,e=a.get('TimeStart',''),a.get('TimeDone','')
    if s[:4]=='0001' or e[:4]=='0001' or not s: continue
    d=p(e)-p(s); q=a.get('Package','') or ''
    own='own' if 'stackshy' in q else 'dep'; k=(a['Mode'],own,'test variant' if '[' in q or q.endswith('.test') or '_test' in q else '','ran' if a.get('Cmd') else 'cached')
    c[k][0]+=1; c[k][1]+=d; t.append((d,a['Mode'],q))
for k,v in sorted(c.items(),key=lambda x:-x[1][1])[:14]: print(k,v[0],round(v[1]),'s')
for x in sorted(t,reverse=True)[:8]: print(round(x[0]),x[1],x[2])
PY
S=$SECONDS; go build ./...; echo "TIMING build $((SECONDS-S))"
S=$SECONDS; go vet -debug-actiongraph=/tmp/g.json ./... || true; echo "TIMING vet1 $((SECONDS-S))"; python3 /tmp/sum.py
S=$SECONDS; go vet -debug-actiongraph=/tmp/g.json ./... || true; echo "TIMING vet2 same cache $((SECONDS-S))"; python3 /tmp/sum.py
nproc; free -g | head -2
