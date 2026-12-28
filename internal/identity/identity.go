// Package identity 校验与规范化 agent 侧身份（显示名、头衔、persona、头像）：REST 与全局助手的 update_profile 共用同一套规则。
package identity

import (
	"encoding/base64"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/glyph"
)

const (
	// MaxNameRunes 是显示名去首尾空白后的字符上限。
	MaxNameRunes = 40
	// MaxTitleRunes 是头衔的字符上限。
	MaxTitleRunes = 80
	// MaxPersonaRunes 是 persona 的字符上限。
	MaxPersonaRunes = 30000
	// MaxAvatarIconBytes / MaxAvatarImageBytes 是头像两个字段的上限（图片按整个 data URL 计）。
	MaxAvatarIconBytes  = 64
	MaxAvatarImageBytes = 128 << 10
)

// 错误码（与 REST 错误码同名）。
const (
	CodeInvalid  = "invalid_request"
	CodeTooLarge = "too_large"
	// CodeCharacterGone：选的角色不存在，或已经删掉（在别处删的，页面上还留着）。
	CodeCharacterGone = "character_gone"
)

// Error 是校验错误。
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func invalid(msg string) error { return &Error{Code: CodeInvalid, Message: msg} }

var avatarDataURL = regexp.MustCompile(`^data:image/(png|webp|jpeg);base64,`)

// Name 去首尾空白；空 → nil；含控制字符或超过 MaxNameRunes 个字符 → invalid_request。
func Name(p *string) (*string, error) {
	return line(p, MaxNameRunes, "name")
}

// Title 同 Name，上限 MaxTitleRunes。
func Title(p *string) (*string, error) {
	return line(p, MaxTitleRunes, "title")
}

func line(p *string, max int, field string) (*string, error) {
	if p == nil {
		return nil, nil
	}
	v := strings.TrimSpace(*p)
	if v == "" {
		return nil, nil
	}
	if utf8.RuneCountInString(v) > max || strings.IndexFunc(v, unicode.IsControl) >= 0 {
		return nil, invalid(field + " must be 1-" + strconv.Itoa(max) + " characters without control characters")
	}
	return &v, nil
}

// Persona 去首尾空白；超过 MaxPersonaRunes 个字符 → too_large；含换行与制表符以外的控制字符 → invalid_request。
func Persona(s string) (string, error) { return longText("persona", s) }

// Duties 是工作内容（它负责什么、怎么做），规则同 Persona。
func Duties(s string) (string, error) { return longText("duties", s) }

// longText 校验多行身份文本：去首尾空白，≤MaxPersonaRunes 个字符，只允许换行与制表符这两种控制字符。
func longText(field, s string) (string, error) {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > MaxPersonaRunes {
		return "", &Error{Code: CodeTooLarge, Message: field + " exceeds " + strconv.Itoa(MaxPersonaRunes) + " characters"}
	}
	if strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }) >= 0 {
		return "", invalid(field + " must not contain control characters")
	}
	return s, nil
}

// Avatar 校验并规范化头像两个字段：空串视为省略；两者互斥；图标须是单个字形；图片须是 png / webp / jpeg 的 base64
// data URL 且整串不超过 MaxAvatarImageBytes。
func Avatar(iconIn, imageIn *string) (icon, image *string, err error) {
	if iconIn != nil {
		if v := strings.TrimSpace(*iconIn); v != "" {
			icon = &v
		}
	}
	if imageIn != nil && *imageIn != "" {
		image = imageIn
	}
	switch {
	case icon != nil && image != nil:
		return nil, nil, invalid("avatarIcon and avatarImage are mutually exclusive")
	case icon != nil && !glyph.Single(*icon, MaxAvatarIconBytes):
		return nil, nil, invalid("avatarIcon must be a single glyph (at most 64 bytes)")
	case image != nil && len(*image) > MaxAvatarImageBytes:
		return nil, nil, &Error{Code: CodeTooLarge, Message: "avatarImage exceeds 128KiB"}
	case image != nil:
		prefix := avatarDataURL.FindString(*image)
		if prefix == "" {
			return nil, nil, invalid("avatarImage must be a data:image/(png|webp|jpeg);base64, URL")
		}
		if _, err := base64.StdEncoding.DecodeString((*image)[len(prefix):]); err != nil {
			return nil, nil, invalid("avatarImage is not valid base64")
		}
	}
	return icon, image, nil
}

// Profile 是一个 Bot 的完整身份（规范化之后：空值为 nil / 空串）。
type Profile struct {
	Name, Title             *string
	Duties, Persona         string
	AvatarIcon, AvatarImage *string
	// AvatarCharacter 是角色 id。有它时 AvatarImage 一律是这个角色的静态小头像（由 Normalize 填），给画不了角色的地方用。
	AvatarCharacter *string
}

// WithDefaultAvatar 给没设过头像的主 Bot 身份补上缺省角色；图片、字形、角色设过任一个的原样返回。
// 只用在给人看的地方（身份接口、通知），不写库；Bot 改自己的资料、导出仍看原始值。
func (p Profile) WithDefaultAvatar() Profile {
	for _, v := range []*string{p.AvatarIcon, p.AvatarImage, p.AvatarCharacter} {
		if v != nil && *v != "" {
			return p
		}
	}
	p.AvatarCharacter = new(DefaultCharacter)
	p.AvatarImage = new(characterImages()[DefaultCharacter])
	return p
}

// WithoutDefaultAvatar 去掉缺省角色，写库前用：读出时补上的值会随整体替换带回来，选缺省的那个也等于没设。
func (p Profile) WithoutDefaultAvatar() Profile {
	if p.AvatarCharacter != nil && *p.AvatarCharacter == DefaultCharacter {
		p.AvatarCharacter, p.AvatarImage = nil, nil
	}
	return p
}

// Normalize 校验并规范化全部字段。still 给出不是自带的角色（角色库里的）的静态小头像，没有这个角色时第二个返回值为假；
// nil = 只认自带的。
func (p Profile) Normalize(still func(id string) (string, bool)) (Profile, error) {
	var out Profile
	var err error
	if out.Name, err = Name(p.Name); err != nil {
		return Profile{}, err
	}
	if out.Title, err = Title(p.Title); err != nil {
		return Profile{}, err
	}
	if out.Duties, err = Duties(p.Duties); err != nil {
		return Profile{}, err
	}
	if out.Persona, err = Persona(p.Persona); err != nil {
		return Profile{}, err
	}
	if p.AvatarCharacter != nil && *p.AvatarCharacter != "" {
		if p.AvatarIcon != nil && *p.AvatarIcon != "" {
			return Profile{}, invalid("avatarIcon and avatarCharacter are mutually exclusive")
		}
		image, ok := characterImages()[*p.AvatarCharacter]
		if !ok && still != nil {
			image, ok = still(*p.AvatarCharacter)
		}
		if !ok {
			return Profile{}, &Error{Code: CodeCharacterGone, Message: "avatarCharacter does not exist or was deleted"}
		}
		out.AvatarCharacter, out.AvatarImage = p.AvatarCharacter, &image
		return out, nil
	}
	if out.AvatarIcon, out.AvatarImage, err = Avatar(p.AvatarIcon, p.AvatarImage); err != nil {
		return Profile{}, err
	}
	return out, nil
}
