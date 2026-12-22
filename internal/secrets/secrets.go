// Package secrets 负责密钥值的加密存储：主密钥文件 + AES-256-GCM。
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const keyFile = "master.key"

// Box 用主密钥加解密密钥值；大文件用 SealStream / OpenStream 分块流式加密。
type Box struct {
	aead cipher.AEAD
	// key 是主密钥的副本，供流式加密经 HKDF 派生每个文件的子密钥。
	key [32]byte
}

// LoadOrCreate 读取 <dataDir>/master.key；不存在时生成 32 字节随机密钥（0600）。
func LoadOrCreate(dataDir string) (*Box, error) {
	p := filepath.Join(dataDir, keyFile)
	key, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return nil, fmt.Errorf("创建主密钥: %w", err)
		}
		if _, err := f.Write(key); err != nil {
			_ = f.Close()
			return nil, err
		}
		if err := f.Close(); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, fmt.Errorf("读取主密钥: %w", err)
	}
	return New(key)
}

// New 用给定 32 字节密钥构造 Box。
func New(key []byte) (*Box, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("主密钥长度应为 32 字节，实际 %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	box := &Box{aead: aead}
	copy(box.key[:], key)
	return box, nil
}

// Seal 加密明文；输出 = nonce || 密文。name 作为附加数据绑定，防止密文在记录间挪用。
func (b *Box) Seal(name string, plain []byte) ([]byte, error) {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return b.aead.Seal(nonce, nonce, plain, []byte(name)), nil
}

// ErrUnreadable 表示密文解不开（损坏、主密钥换过或附加数据不符）：重试没有用，要主人重填或删除这个密钥。
var ErrUnreadable = errors.New("密文解不开")

// Readable 报告 Seal 的输出能不能解开；明文用完即清。
func (b *Box) Readable(name string, sealed []byte) bool {
	plain, err := b.Open(name, sealed)
	clear(plain)
	return err == nil
}

// Open 解密 Seal 的输出；解不开时返回 ErrUnreadable。
func (b *Box) Open(name string, sealed []byte) ([]byte, error) {
	n := b.aead.NonceSize()
	if len(sealed) < n {
		return nil, fmt.Errorf("%w: 密文过短", ErrUnreadable)
	}
	plain, err := b.aead.Open(nil, sealed[:n], sealed[n:], []byte(name))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnreadable, err)
	}
	return plain, nil
}

// 密钥模式。
const (
	ModeProxy = "proxy"
	ModeEnv   = "env"
)

var (
	envNameRe      = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)
	secretNameRe   = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_./-]{0,199}$`)
	gitTokenNameRe = regexp.MustCompile(`^git/[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?/token$`)
)

// ErrNoProject 表示项目不存在（含写入期间被删除）。
var ErrNoProject = errors.New("项目不存在")

// ProjectAAD 是项目级条目的附加数据：project:<projectID>:<name>，不保密的再加 ":plain"。
// 全局名的字符集不含 ':'，与全局行的附加数据（名称本身）不会相撞；密文挪到别的项目、别的名字或翻转保密位都解不开。
func ProjectAAD(projectID, name string, secret bool) string {
	aad := "project:" + projectID + ":" + name
	if !secret {
		aad += ":plain"
	}
	return aad
}

// ValidProjectEntry 校验项目级条目的名称、模式与保密位（阶段 ④）：env 条目是环境变量，
// proxy 条目只能是保密的 git/<主机>/token；模型供应商密钥只能在全局设置。
func ValidProjectEntry(name, mode string, secret bool) error {
	switch mode {
	case ModeEnv:
		if !envNameRe.MatchString(name) {
			return fmt.Errorf("env 模式的密钥名必须匹配 [A-Z_][A-Z0-9_]*：%q", name)
		}
	case ModeProxy:
		if strings.HasPrefix(name, "omp/models/") {
			return fmt.Errorf("模型供应商密钥只能在全局密钥里设置：%q", name)
		}
		if !gitTokenNameRe.MatchString(name) {
			return fmt.Errorf("项目级 proxy 条目只能是 git/<主机>/token（主机名小写）：%q", name)
		}
		if !secret {
			return errors.New("Git 令牌只能保密保存")
		}
	default:
		return fmt.Errorf("未知模式 %q", mode)
	}
	return nil
}

// ValidName 校验密钥名；env 模式下名称必须是合法环境变量名。
func ValidName(name, mode string) error {
	switch mode {
	case ModeProxy:
		if !secretNameRe.MatchString(name) {
			return fmt.Errorf("密钥名 %q 无效", name)
		}
	case ModeEnv:
		if !envNameRe.MatchString(name) {
			return fmt.Errorf("env 模式的密钥名必须匹配 [A-Z_][A-Z0-9_]*：%q", name)
		}
	default:
		return fmt.Errorf("未知模式 %q", mode)
	}
	return nil
}

// IsEnvName 判断字符串是否是环境变量名形态。
func IsEnvName(s string) bool { return envNameRe.MatchString(s) }
