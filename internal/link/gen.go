package link

import "context"

type genKey struct{}

// WithGen 让 ctx 带上连接代次：控制面每接入一条 link 递增一次，同一台 orb 上更大的更新。
func WithGen(ctx context.Context, gen uint64) context.Context {
	return context.WithValue(ctx, genKey{}, gen)
}

// Gen 返回 ctx 所属连接的代次；0 = 没有标明。
func Gen(ctx context.Context) uint64 {
	gen, _ := ctx.Value(genKey{}).(uint64)
	return gen
}
