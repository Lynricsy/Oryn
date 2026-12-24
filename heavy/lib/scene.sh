# 在被测树里执行一次：用例失败时，把它的临时目录（数据库、日志、会话文件）留到 $HEAVY_ROUND_DIR/scene。只动测试代码。
f=internal/server/e2e_scene_test.go
grep -q HEAVY_ROUND_DIR $f && exit 0
python3 - "$f" <<'P'
import sys
p=sys.argv[1]; s=open(p).read()
a='''			t.Log(c.describe(s, id(), root))
'''
assert s.count(a)==1, "keepScene 变了，改 heavy/lib/scene.sh"
s=s.replace(a,a+'''			if d := os.Getenv("HEAVY_ROUND_DIR"); d != "" {
				out, _ := exec.Command("bash", "-c", `mkdir -p "$1/scene" && cd "$2" && find . -type f -size -20M ! -path "*/node_modules/*" ! -path "*/.git/*" ! -name "omp*" ! -name "*.node" -print0 | cp --parents --reflink=auto -t "$1/scene" $(true) --no-clobber -- $(find . -type f -size -20M ! -path "*/node_modules/*" ! -path "*/.git/*" ! -name "omp*" ! -name "*.node" -printf "%p ")`, "-", d, root).CombinedOutput()
				t.Logf("现场已留存：%s", out)
			}
''')
s=s.replace('''`mkdir -p "$1/scene" && cd "$2" && find . -type f -size -20M ! -path "*/node_modules/*" ! -path "*/.git/*" ! -name "omp*" ! -name "*.node" -print0 | cp --parents --reflink=auto -t "$1/scene" $(true) --no-clobber -- $(find . -type f -size -20M ! -path "*/node_modules/*" ! -path "*/.git/*" ! -name "omp*" ! -name "*.node" -printf "%p ")`''','''`mkdir -p "$1/scene" && cd "$2" && find . -type f -size -20M ! -path "*/node_modules/*" ! -path "*/.git/*" ! -name "omp*" ! -name "*.node" -print0 | tar c --null -T - | tar x -C "$1/scene"`''')
for m in ('"os"','"os/exec"'):
    if m not in s: s=s.replace('import (\n','import (\n\t'+m+'\n',1)
open(p,'w').write(s)
P
gofmt -w $f
