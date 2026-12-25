package store

import "context"

// OwnerEnglish 报告主人的界面语言是不是英文（读不到时按中文）。
func (s *Store) OwnerEnglish(ctx context.Context) bool {
	v, err := s.Q.GetOwnerLanguage(ctx)
	return err == nil && v == "en"
}

// OwnerText 按主人的界面语言取一份：服务端写给主人看的通知、系统推送与确认卡文字据此选语言。
func (s *Store) OwnerText(ctx context.Context, zh, en string) string {
	if s.OwnerEnglish(ctx) {
		return en
	}
	return zh
}
