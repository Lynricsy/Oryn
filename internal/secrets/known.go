package secrets

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/redact"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// Known 给公开分享提供「已知密钥集合」：现有的保密条目、对话密钥与 SSH 密码，加上换掉或删除了的旧值。
//
// 旧值不保留明文，也不长期保留密文：触发器（迁移 0178）在同一事务里把旧密文放进 retired_secret_values，Drain 随即把它
// 换成带服务器密钥的指纹并删掉那一行。没处理完就重启的，启动后接着处理；密文解不开的直接删掉，记为没有指纹的旧值。
type Known struct {
	st  *store.Store
	box *Box
	key []byte
	// drain 让转换不并发：两次转换同时读到同一行没有坏处，只是白做。
	drain sync.Mutex
}

const (
	// knownTimeout 是读一次密钥集合的上限：公开读取会等它。
	knownTimeout = 5 * time.Second
	// ShortSecret 是参与公开遮挡的最短字符数：更短的值（`true`、`8080`）会遮掉大量正常内容，也没法安全地留指纹。
	ShortSecret = 8
)

// NewKnown 建服务；master 是控制面的持久密钥，指纹的密钥由它派生（加用途标签做域分离）。
func NewKnown(st *store.Store, box *Box, master []byte) *Known {
	m := hmac.New(sha256.New, master)
	m.Write([]byte("oryn-secret-fingerprint-v1"))
	return &Known{st: st, box: box, key: m.Sum(nil)}
}

// KnownValue 是集合里的一个值；同一明文只有一项。Name 为空表示旧值。
type KnownValue struct {
	Name string
	// Since 是控制面从什么时候起知道这个值（毫秒）：更早公开的内容里它没有被遮过。
	Since int64
}

// KnownSet 是某一时刻的已知密钥集合。Redactor 里的 ID 是值的摘要（十六进制），即 Values 的键。
type KnownSet struct {
	Rev      int64
	Redactor *redact.Redactor
	Values   map[string]KnownValue
	// Lost 是没有可用指纹的旧值个数：密文解不开，或服务器密钥已更换。
	Lost int
}

// Digest 返回一段文本带服务器密钥的摘要。
func (k *Known) Digest(text string) []byte {
	m := hmac.New(sha256.New, k.key)
	m.Write([]byte("value\x00"))
	m.Write([]byte(text))
	return m.Sum(nil)
}

func (k *Known) keyID() []byte { return k.Digest("key-id")[:8] }

// Rev 是密钥表的改动计数（进程内）：每次写入成功后加一，与 KnownSet.Rev 不同即需要重读。
func (k *Known) Rev() int64 { return k.st.SecretsRev.Load() }

// Load 读出当前集合。任一条现有密钥解不开、或读库失败都返回错误：漏掉一个值就可能公开它的明文。错误里只有名称。
func (k *Known) Load(ctx context.Context) (*KnownSet, error) {
	ctx, cancel := context.WithTimeout(ctx, knownTimeout)
	defer cancel()
	out := &KnownSet{Rev: k.Rev(), Values: map[string]KnownValue{}}
	var vals []redact.Value
	add := func(name, value string, since int64) {
		id := hex.EncodeToString(k.Digest(value))
		if v, ok := out.Values[id]; ok {
			if v.Name == "" {
				v.Name = name
			}
			v.Since = min(v.Since, since)
			out.Values[id] = v
			return
		}
		out.Values[id] = KnownValue{Name: name, Since: since}
		if len([]rune(value)) >= ShortSecret {
			vals = append(vals, redact.Value{ID: id, Secret: value})
		}
	}
	q := k.st.Reader()
	// 先读旧值再读现有的：两次读之间换掉的值至少在其中一份里
	retired, err := q.ListRetiredSecretValues(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取旧密钥: %w", err)
	}
	prints, err := q.ListSecretFingerprints(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取旧密钥指纹: %w", err)
	}
	sealed, err := q.ListSealedSecrets(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取密钥: %w", err)
	}
	for _, r := range sealed {
		aad, name := r.Name, r.Name
		if r.ProjectID != nil {
			aad = ProjectAAD(*r.ProjectID, r.Name, true)
			if r.ProjectName != nil {
				name = *r.ProjectName + ":" + r.Name
			}
		}
		b, err := k.box.Open(aad, r.ValueEnc)
		if err != nil {
			return nil, fmt.Errorf("解密密钥 %s: %w", name, err)
		}
		add(name, string(b), r.UpdatedAt)
	}
	chat, err := q.ListAllChatSecretValues(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取对话密钥: %w", err)
	}
	for _, r := range chat {
		b, err := k.box.Open(chatAAD(r.Scope, strOf(r.ProjectID), r.ID), r.ValueEnc)
		if err != nil {
			return nil, fmt.Errorf("解密对话密钥 %s: %w", r.ID, err)
		}
		add("@s:"+r.ID, string(b), r.UpdatedAt)
	}
	hosts, err := q.ListSshHosts(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取 SSH 主机: %w", err)
	}
	for _, h := range hosts {
		if len(h.PasswordEnc) == 0 {
			continue
		}
		b, err := k.box.Open(sshPasswordAAD(h.ID), h.PasswordEnc)
		if err != nil {
			return nil, fmt.Errorf("解密 SSH 主机 %s 的密码: %w", h.Name, err)
		}
		add("ssh/host/"+h.Name+"/password", string(b), h.UpdatedAt)
	}
	// 还没换成指纹的旧值直接用明文（只在内存里）；解不开的由 Drain 删掉并计入 Lost
	for _, r := range retired {
		if b, err := k.box.Open(r.Aad, r.ValueEnc); err == nil {
			if plain, err := k.nowPlain(ctx, q, r.SourceID, b); err != nil {
				return nil, err
			} else if !plain {
				add("", string(b), r.KnownFrom)
			}
		}
	}
	var old []redact.Retired
	id := k.keyID()
	for _, r := range prints {
		var fps []redact.Fingerprint
		if r.ValueMac == nil || !hmac.Equal(r.KeyID, id) || json.Unmarshal([]byte(r.Prints), &fps) != nil {
			out.Lost++
			continue
		}
		vid := hex.EncodeToString(r.ValueMac)
		if v, ok := out.Values[vid]; ok {
			v.Since = min(v.Since, r.KnownFrom)
			out.Values[vid] = v
			continue // 值还在用（或又用回来了），已按明文匹配
		}
		out.Values[vid] = KnownValue{Since: r.KnownFrom}
		old = append(old, redact.Retired{ID: vid, Prints: fps})
	}
	out.Redactor = redact.New(vals).WithRetired(k.key, old)
	return out, nil
}

// sshPasswordAAD 同 sshgw.passwordAAD（那个包依赖本包，不能反过来引用）。
func sshPasswordAAD(hostID string) string { return "ssh/host/" + hostID + "/password" }

// nowPlain 报告条目 id 是否已被主人改成不保密而值没变：这个值不再是密钥。
func (k *Known) nowPlain(ctx context.Context, q *db.Queries, id string, value []byte) (bool, error) {
	row, err := q.GetSecretByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("读取密钥: %w", err)
	}
	if row.Secret {
		return false, nil
	}
	b, err := k.box.Open(aadOf(row), row.ValueEnc)
	return err == nil && string(b) == string(value), nil
}

// Drain 把暂存的旧密文换成指纹。每行一个事务：写入指纹与删掉密文同时成立。返回错误时剩下的行留着，下次接着处理。
func (k *Known) Drain(ctx context.Context) error {
	k.drain.Lock()
	defer k.drain.Unlock()
	rows, err := k.st.Reader().ListRetiredSecretValues(ctx)
	if err != nil || len(rows) == 0 {
		return err
	}
	for _, r := range rows {
		p := db.UpsertSecretFingerprintParams{KeyID: k.keyID(), Prints: "[]", KnownFrom: r.KnownFrom, RetiredAt: r.RetiredAt}
		b, err := k.box.Open(r.Aad, r.ValueEnc)
		drop := false
		if err != nil {
			// 重试也解不开：密文留着没有用，删掉并记下「有一个旧值认不出」
			slog.Warn("旧密钥解不开，不再保留密文", "source", r.SourceID)
		} else if drop, err = k.nowPlain(ctx, k.st.Reader(), r.SourceID, b); err != nil {
			return err
		} else {
			fps := redact.Fingerprints(k.key, string(b))
			drop = drop || len(fps) == 0 // 太短的值在用时也不参与遮挡
			j, err := json.Marshal(fps)
			if err != nil {
				return err
			}
			p.ValueMac, p.Prints = k.Digest(string(b)), string(j)
		}
		clear(b)
		if err := k.st.Tx(ctx, func(q *db.Queries) error {
			if !drop {
				if err := q.UpsertSecretFingerprint(ctx, p); err != nil {
					return err
				}
			}
			return q.DeleteRetiredSecretValue(ctx, r.ID)
		}); err != nil {
			return err
		}
	}
	// 集合的内容没变，但旧值从此按指纹匹配：让持有明文的缓存重读
	k.st.SecretsRev.Add(1)
	return nil
}
