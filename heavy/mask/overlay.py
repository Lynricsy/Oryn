# overlay.py <输出目录>：生成 go -overlay 清单（不改工作树）
import re,json,os,sys,glob
R=os.path.realpath('.'); O=sys.argv[1]; B=os.path.expanduser('~/orb-backup/rv-redact/')
m={}
def one(s,a,b):
    assert s.count(a)==1,(a,s.count(a)); return s.replace(a,b)
def put(f,s): 
    n=O+'/'+os.path.basename(f); open(n,'w').write(s); m[R+'/'+f]=n
F='internal/server/e2e_subagent_steer_real_test.go'; t=open(F).read()
t,n=re.subn(r'(return "解不开：" \+ err\.Error\(\)\n\t\})',r'\1\n\tif b := img.Bounds(); b.Dx()*4 >= b.Dy()*10 {\n\t\treturn rvZones(img)\n\t}',t); assert n==1
t=one(t,'\t\tr.t.Fatalf("%v 没有应答", frame["type"])\n','\t\trvStuck(r, fmt.Sprintf("%v 30 秒没有应答", frame["type"]))\n\t\tr.t.Fatalf("%v 没有应答", frame["type"])\n')
t=one(t,'\t\trequire.Eventually(t, func() bool { return r.llm.started(n) }, 90*time.Second, 10*time.Millisecond, "子 agent %s 没有开始", n)\n','\t\tif !assert.Eventually(t, func() bool { return r.llm.started(n) }, 90*time.Second, 10*time.Millisecond, "子 agent %s 没有开始", n) {\n\t\t\trvStuck(r, "首条 prompt 90 秒没有到模型："+n)\n\t\t\tt.FailNow()\n\t\t}\n')
t=one(t,'\terr := r.srv.Threads.Command(context.Background(), r.id, b, func(b json.RawMessage) { ch <- b })\n','\terr := r.srv.Threads.CommandKeyed(context.Background(), r.id, rvCmdKey(), b, func(b json.RawMessage) { ch <- b })\n')
a=t.index('func (l *steerLLM) ServeHTTP('); b=t.index('\tvar body struct {',a)
t=t[:b]+'\trvRaw, _ := io.ReadAll(r.Body)\n\trvLLMTap(rvRaw)\n\tif rvBash(w, rvRaw) {\n\t\treturn\n\t}\n\tr.Body = io.NopCloser(bytes.NewReader(rvRaw))\n'+t[b:]
put(F,t)
F='internal/server/e2e_withheld_coord_real_test.go'; t=open(F).read()
t,n=re.subn(r'\trequire\.Eventually\((t, func\(\) bool \{ return r\.llm\.started\("main"\) \}, 90\*time\.Second, 10\*time\.Millisecond, "模型没有收到第一条")\)',r'\tif !assert.Eventually(\1) {\n\t\trvStuck(r, "首条 prompt 90 秒没有到模型")\n\t\tt.FailNow()\n\t}',t); assert n==1
put(F,t)
F='internal/threads/agent.go'; t=open(F).read()
t=one(t,'\tcase a.out <- line:\n','\tcase a.out <- line:\n\t\trvTap("发", "", line)\n')
t=one(t,'func (a *agentConn) writeLoop() {\n','func (a *agentConn) writeLoop() {\n\trvTap("开流", "", a.hello)\n')
t=one(t,'line []byte) {\n\tenv, err := omprpc.ParseEnvelope(line)\n','line []byte) {\n\trvTap("收", t.id, line)\n\tenv, err := omprpc.ParseEnvelope(line)\n')
put(F,t)
n=O+'/rv_tap.go'; open(n,'w').write('''package threads

import (
	"fmt"
	"os"
	"sync"
	"time"
)

var (
	rvTapMu sync.Mutex
	rvTapF  *os.File
)

func rvTap(kind, id string, line []byte) {
	rvTapMu.Lock()
	defer rvTapMu.Unlock()
	if rvTapF == nil {
		if rvTapF, _ = os.OpenFile(os.Getenv("RV_TAP"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); rvTapF == nil {
			return
		}
	}
	if len(line) > 500 {
		line = line[:500]
	}
	fmt.Fprintf(rvTapF, "%s %s %s %s\\n", time.Now().Format("15:04:05.000"), kind, id, line)
}
'''); m[R+'/internal/threads/rv_tap.go']=n
n=O+'/rv_cut.go'; open(n,'w').write('''package orbs

// RvCut 掐断 orb 当前的链路；orbd 会自己重连。
func (s *Service) RvCut(orbID string) {
	s.mu.Lock()
	l := s.links[orbID]
	s.mu.Unlock()
	if l != nil {
		_ = l.sess.Close()
	}
}
'''); m[R+'/internal/orbs/rv_cut.go']=n
for f in glob.glob(B+'stage2*_test.go.txt'):
    n=O+'/'+os.path.basename(f)[:-4]; open(n,'w').write(open(f).read()); m[R+'/internal/server/rv_'+os.path.basename(f)[:-4]]=n
n=O+'/rv_compat_test.go'; open(n,'w').write(open(B+'compat.go.txt').read()); m[R+'/internal/server/rv_compat_test.go']=n # #417 去掉、脚本还在用的函数
n=O+'/rv_stuck_test.go'; open(n,'w').write(open(B+'stuck.go.txt').read()); m[R+'/internal/server/rv_stuck_test.go']=n
json.dump({"Replace":m},open(O+'/o.json','w'))
