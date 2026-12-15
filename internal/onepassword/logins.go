package onepassword

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// opURL 是登录项保存的一个网址。
type opURL struct {
	Href string `json:"href"`
}

// opItem 是 `op item list --categories Login` 的一项。
type opItem struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Vault struct {
		ID string `json:"id"`
	} `json:"vault"`
	// AdditionalInformation 对登录项通常是用户名。
	AdditionalInformation string  `json:"additional_information"`
	URLs                  []opURL `json:"urls"`
}

// opDetail 是 `op item get --reveal` 的结果（只取用到的字段）。
type opDetail struct {
	ID       string  `json:"id"`
	Category string  `json:"category"`
	URLs     []opURL `json:"urls"`
	Fields   []struct {
		Type    string `json:"type"`
		Purpose string `json:"purpose"`
		Value   string `json:"value"`
		TOTP    string `json:"totp"`
	} `json:"fields"`
}

// listItems 以当前会话列出全部登录项（不重新登录）。调用方持有 s.mu。
func (s *Service) listItems(ctx context.Context, bin string) ([]opItem, error) {
	out, err := s.runSession(ctx, bin, "item", "list", "--categories=Login", "--format=json")
	if err != nil {
		return nil, err
	}
	return decodeItems(out)
}

func decodeItems(out []byte) ([]opItem, error) {
	items := []opItem{}
	if err := json.Unmarshal(out, &items); err != nil {
		return nil, errors.New("cannot read the login list printed by op")
	}
	return items, nil
}

// logins 返回登录项列表，listTTL 内用缓存。
func (s *Service) logins(ctx context.Context) ([]opItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.items != nil && s.now().Sub(s.itemsAt) < listTTL {
		return s.items, nil
	}
	out, err := s.call(ctx, "item", "list", "--categories=Login", "--format=json")
	if err != nil {
		return nil, s.opFailure(err)
	}
	items, err := decodeItems(out)
	if err != nil {
		s.setFailed(err.Error())
		return nil, newErr(0, CodeUnavailable, err.Error())
	}
	s.items, s.itemsAt = items, s.now()
	s.setOK(len(items))
	return items, nil
}

// opFailure 把 call 的错误转成 ctl 错误码：op 本身失败记进状态并回 unavailable，其余（未连接、库错误）原样返回。
func (s *Service) opFailure(err error) error {
	var oe *opError
	if errors.As(err, &oe) {
		s.setFailed(oe.msg)
		return newErr(0, CodeUnavailable, oe.msg)
	}
	return err
}

func invalidURL() error {
	return newErr(0, CodeInvalidParams, "url must be an http(s) address with a host name")
}

// List 列出与页面 rawURL 的站点匹配的登录项（只有元数据），按标题排序。
func (s *Service) List(ctx context.Context, rawURL string) (apigen.LinkCtlLoginListResult, error) {
	t, ok := parseTarget(rawURL)
	if !ok {
		return apigen.LinkCtlLoginListResult{}, invalidURL()
	}
	items, err := s.logins(ctx)
	if err != nil {
		return apigen.LinkCtlLoginListResult{}, err
	}
	res := apigen.LinkCtlLoginListResult{Origin: t.origin(), Logins: []apigen.LinkCtlLoginItem{}}
	for _, it := range items {
		if it.ID == "" || it.Vault.ID == "" || !matchAny(it.URLs, t) {
			continue
		}
		li := apigen.LinkCtlLoginItem{ID: it.Vault.ID + ":" + it.ID, Title: it.Title}
		if u := strings.TrimSpace(it.AdditionalInformation); u != "" {
			li.Username = &u
		}
		res.Logins = append(res.Logins, li)
	}
	slices.SortFunc(res.Logins, func(a, b apigen.LinkCtlLoginItem) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)), strings.Compare(a.ID, b.ID))
	})
	return res, nil
}

// opID 是 1Password 的保险库与登录项 id 的字符集（实际是 26 位小写 base32）；也保证它们进 argv 时不会被当成选项。
var opID = regexp.MustCompile(`^[A-Za-z0-9]{1,64}$`)

// splitID 解析 `<vaultId>:<itemId>`。
func splitID(id string) (vault, item string, ok bool) {
	vault, item, ok = strings.Cut(id, ":")
	return vault, item, ok && opID.MatchString(vault) && opID.MatchString(item)
}

// Get 取一条登录项的明文：先核对页面 rawURL 与登录项保存的网址匹配；field = login 取用户名与密码，otp 取当前一次性密码。
func (s *Service) Get(ctx context.Context, id, rawURL string, field apigen.LinkCtlLoginGetParamsField) (apigen.LinkCtlLoginGetResult, error) {
	t, ok := parseTarget(rawURL)
	if !ok {
		return apigen.LinkCtlLoginGetResult{}, invalidURL()
	}
	vault, item, ok := splitID(id)
	if !ok {
		return apigen.LinkCtlLoginGetResult{}, newErr(0, CodeInvalidParams, "id must be <vaultId>:<itemId>")
	}
	if !field.Valid() {
		return apigen.LinkCtlLoginGetResult{}, newErr(0, CodeInvalidParams, "field must be login or otp")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.detail(ctx, vault, item)
	if err != nil {
		return apigen.LinkCtlLoginGetResult{}, err
	}
	if !matchAny(d.URLs, t) {
		return apigen.LinkCtlLoginGetResult{}, newErr(0, CodeOriginMismatch, "this login is not saved for "+t.origin())
	}
	res := apigen.LinkCtlLoginGetResult{Origin: t.origin()}
	if field == apigen.LoginFieldLogin {
		for _, f := range d.Fields {
			switch {
			case f.Purpose == "USERNAME" && res.Username == nil && f.Value != "":
				res.Username = new(f.Value)
			case f.Purpose == "PASSWORD" && res.Password == nil && f.Value != "":
				res.Password = new(f.Value)
			}
		}
		return res, nil
	}
	otp, err := s.otp(ctx, d, vault, item)
	if err != nil {
		return apigen.LinkCtlLoginGetResult{}, err
	}
	res.Otp = &otp
	return res, nil
}

// detail 取登录项的全部字段。调用方持有 s.mu。
func (s *Service) detail(ctx context.Context, vault, item string) (opDetail, error) {
	out, err := s.call(ctx, "item", "get", item, "--vault="+vault, "--format=json", "--reveal")
	if err != nil {
		if isNotFound(err) {
			// 登录项可能刚被删掉：下次列表重新取
			s.items = nil
			return opDetail{}, newErr(0, CodeNotFound, "this login does not exist")
		}
		return opDetail{}, s.opFailure(err)
	}
	var d opDetail
	if err := json.Unmarshal(out, &d); err != nil {
		return opDetail{}, newErr(0, CodeUnavailable, "cannot read the login printed by op")
	}
	if !strings.EqualFold(d.Category, "LOGIN") {
		return opDetail{}, newErr(0, CodeNotFound, "this login does not exist")
	}
	s.markSignedIn()
	return d, nil
}

// otp 取当前一次性密码：OTP 字段带 totp 时直接用，否则 `op item get --otp`；没有 OTP 字段 → no_otp。调用方持有 s.mu。
func (s *Service) otp(ctx context.Context, d opDetail, vault, item string) (string, error) {
	has := false
	for _, f := range d.Fields {
		if f.Type != "OTP" {
			continue
		}
		has = true
		if code := strings.TrimSpace(f.TOTP); code != "" {
			return code, nil
		}
	}
	if !has {
		return "", newErr(0, CodeNoOTP, "this login has no one-time password")
	}
	out, err := s.call(ctx, "item", "get", item, "--vault="+vault, "--otp")
	if err != nil {
		return "", s.opFailure(err)
	}
	code := strings.Trim(strings.TrimSpace(string(out)), `"`)
	if code == "" {
		return "", newErr(0, CodeNoOTP, "this login has no one-time password")
	}
	return code, nil
}
