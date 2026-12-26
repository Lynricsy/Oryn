package repos

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
)

// graphMax 是一次至多读进内存的提交数，超过就不算（领先落后、版本之间的个数）。
const graphMax = 200000

// commitGraph 是读进内存的提交图。上百个分支或标签两两比较时，每对起一个 git 进程要十几秒，在这里数只要读一次；
// `%(ahead-behind)` 要 git 2.41，低于它的部署还很多。
type commitGraph struct {
	at      map[string]int
	parents [][]int
	// seen[i] 是最近一次走到 i 的那一趟的编号，免得每趟清零
	seen []int
	pass int
}

// loadGraph 读出 revs（git log 的参数）可达的提交图；读不出或历史超过 graphMax 时返回 nil。
func (s *Service) loadGraph(ctx context.Context, dir string, revs ...string) *commitGraph {
	res, err := s.gitRead(ctx, dir, scanOutMax, nil, append([]string{"log", "--format=%H %P", "--max-count=" + strconv.Itoa(graphMax+1)}, revs...)...)
	if err != nil {
		slog.Warn("读取提交图", "dir", dir, "err", err)
		return nil
	}
	g := &commitGraph{at: map[string]int{}}
	id := func(sha string) int {
		i, ok := g.at[sha]
		if !ok {
			i = len(g.at)
			g.at[sha] = i
			g.parents = append(g.parents, nil)
		}
		return i
	}
	n := 0
	for line := range strings.Lines(string(res.out)) {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		i := id(f[0])
		ps := make([]int, 0, len(f)-1)
		for _, p := range f[1:] {
			ps = append(ps, id(p))
		}
		g.parents[i] = ps
		n++
	}
	if n > graphMax || res.truncated {
		return nil
	}
	g.seen = make([]int, len(g.parents))
	return g
}

// walk 走遍 tip 可达的提交（含它自己）。
func (g *commitGraph) walk(tip string, visit func(int)) {
	i, ok := g.at[tip]
	if !ok {
		return
	}
	g.pass++
	g.seen[i] = g.pass
	stack := []int{i}
	for len(stack) > 0 {
		i = stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		visit(i)
		for _, p := range g.parents[i] {
			if g.seen[p] != g.pass {
				g.seen[p] = g.pass
				stack = append(stack, p)
			}
		}
	}
}

// reach 标出 tip 可达的提交，并数出个数。
func (g *commitGraph) reach(tip string) (in []bool, n int) {
	in = make([]bool, len(g.parents))
	g.walk(tip, func(i int) { in[i] = true; n++ })
	return in, n
}

// between 数 to 可达而 from（空 = 没有）不可达的提交：全部几个，沿第一个父提交走几个。
func (g *commitGraph) between(from, to string) (total, mainline int) {
	old, _ := g.reach(from)
	g.walk(to, func(i int) {
		if !old[i] {
			total++
		}
	})
	i, ok := g.at[to]
	for ok && !old[i] {
		mainline++
		if ok = len(g.parents[i]) > 0; ok {
			i = g.parents[i][0]
		}
	}
	return total, mainline
}
