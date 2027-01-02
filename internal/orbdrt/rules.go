package orbdrt

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/orbsock"
)

// rulesTimeout 是问控制面要规矩最多等多久：扩展在每条消息送达前问，等到这么久还没回就用上次那份，消息照常发。
const rulesTimeout = 2 * time.Second

var rulesThreadID = regexp.MustCompile(`^T-[0-9a-f-]{36}$`)

// rulesGet 实现 rules.get：向控制面取线程现在该照做的规矩，取到就记在本机；没取到时给出上次那份，从没取到过才报错
// （扩展这时什么都不带）。
func (r *Runtime) rulesGet(ctx context.Context, params json.RawMessage) (any, error) {
	var p apigen.LinkCtlRulesGetParams
	if err := decodeSock(params, &p); err != nil {
		return nil, err
	}
	if !rulesThreadID.MatchString(p.ThreadID) {
		return nil, orbsock.Errorf(link.CodeInvalidParams, "invalid threadId")
	}
	path := filepath.Join(r.home, ".oryn", "rules", p.ThreadID+".json")
	res, err := r.ctlForwardFor(ctx, apigen.MethodRulesGet, p, rulesTimeout)
	if err == nil {
		if werr := r.keepRules(path, res); werr != nil {
			r.log.Warn("rules not kept on disk", "thread", p.ThreadID, "err", werr)
		}
		return res, nil
	}
	var se *orbsock.Error
	if errors.As(err, &se) && se.Code == link.CodeMethodNotFound {
		return nil, err // 控制面没有这个功能：不能一直照着旧的那份做
	}
	b, rerr := os.ReadFile(path)
	r.log.Warn("rules unavailable from the control plane", "thread", p.ThreadID, "err", err, "usingLast", rerr == nil)
	if rerr != nil {
		return nil, err
	}
	var last apigen.LinkCtlRulesGetResult
	if json.Unmarshal(b, &last) != nil || last.Rules == nil {
		return nil, err
	}
	return last, nil
}

// keepRules 把取到的规矩记在本机；和上次一样时不写盘。
func (r *Runtime) keepRules(path string, res json.RawMessage) error {
	if old, err := os.ReadFile(path); err == nil && string(old) == string(res) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return writeFileAtomic(path, res, 0o600)
}
