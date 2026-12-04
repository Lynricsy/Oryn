package orbs

import (
	"context"
	"fmt"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// ComputerOf 返回未删除的助手电脑（M44）：botID 为空取共享的那台，否则取该 Bot 的独立电脑。删除中的旧电脑也可能
// 返回，调用方按 State 判断；不存在时返回包装了 sql.ErrNoRows 的错误。
func (s *Service) ComputerOf(ctx context.Context, botID string) (db.Orb, error) {
	if botID == "" {
		o, err := s.st.Q.GetComputerOrb(ctx)
		if err != nil {
			return db.Orb{}, fmt.Errorf("读取共享的助手电脑: %w", err)
		}
		return o, nil
	}
	o, err := s.st.Q.GetComputerOrbForBot(ctx, botID)
	if err != nil {
		return db.Orb{}, fmt.Errorf("读取 Bot %s 的电脑: %w", botID, err)
	}
	return o, nil
}
