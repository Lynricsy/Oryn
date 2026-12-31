package charmaker

import (
	"context"
	"encoding/json"

	"github.com/Lynricsy/Oryn/internal/characters"
)

// maxImportSide 是补头部特写时一个部件最大多少（画布单位）：正常的部件不会比画布大多少，再大叠图太占内存。
const maxImportSide = 700

// Import 把一个现成的角色包（zip，见 docs/design/character.md「导入」）存成新角色。检查没过就什么都不留。
func (m *Maker) Import(ctx context.Context, data []byte) (characters.Character, error) {
	m.heavy.Lock()
	defer m.heavy.Unlock()
	var none characters.Character
	p, files, err := characters.Unzip(data)
	if err != nil {
		return none, err
	}
	if err := fillAvatar(p, files); err != nil {
		return none, err
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return none, err
	}
	c, err := m.cfg.Characters.Create(ctx, raw, files, nil)
	if err != nil {
		return none, err
	}
	if m.cfg.Changed != nil {
		m.cfg.Changed(Job{}) // 没有任务 id：角色库变了
	}
	return c, nil
}

// fillAvatar 补上包里没做好的小头像：没有头部特写就从图层里取，小图标出了圆就缩进去。
// 补的图用 `//` 开头的名字，包里的路径不会是这样。
func fillAvatar(p *characters.Pack, files map[string][]byte) error {
	if name := p.Avatar.Small; name != "" {
		im, err := decode(files[name])
		if err != nil {
			return err
		}
		if characters.CheckPortrait(name, im) != nil {
			fit, err := lossy(icon(im))
			if err != nil {
				return err
			}
			p.Avatar.Small, files["//small"] = "//small", fit
		}
	}
	if p.Avatar.Head != "" {
		return nil
	}
	if p.Parts["face"].Img == "" {
		return &characters.Error{Message: "avatar.head is missing, and without a face image it cannot be made from the parts"}
	}
	b := &built{files: files, parts: map[string]obj{}, order: p.Order}
	for id, q := range p.Parts {
		if q.Img == "" {
			continue // 叠图只认图片，矢量的脖子、道具不影响头像
		}
		if max(q.Box[2], q.Box[3]) > maxImportSide {
			return &characters.Error{Message: "avatar.head is missing, and part \"" + id + "\" is too large to make it from the parts"}
		}
		b.parts[id] = obj{"img": q.Img, "box": q.Box[:], "on": q.On}
	}
	im, err := b.portrait()
	if err != nil {
		return err
	}
	head, err := lossy(im)
	if err != nil {
		return err
	}
	p.Avatar.Head, files["//head"] = "//head", head
	return nil
}
