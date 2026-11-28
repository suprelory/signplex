package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

type Vault struct {
	aead   cipher.AEAD
	macKey []byte
}

func ID() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func mac(key []byte, data []byte) []byte {
	h := hmac.New(sha256.New, key)
	h.Write(data)
	return h.Sum(nil)
}

func Open(path string, create bool) (*Vault, error) {
	key, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) && create {
		if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return nil, err
		}
		key = make([]byte, 32)
		rand.Read(key)
		// Publish only a fully written key. Two initializers must never replace
		// an existing key, even when separate databases share the key file.
		f, e := os.CreateTemp(filepath.Dir(path), ".signplex-key-*")
		if e != nil {
			return nil, e
		}
		defer os.Remove(f.Name())
		if e = protectKey(f.Name()); e == nil {
			_, e = f.Write(key)
		}
		if e == nil {
			e = f.Sync()
		}
		closeErr := f.Close()
		if e != nil {
			return nil, e
		}
		if closeErr != nil {
			return nil, closeErr
		}
		if e = os.Link(f.Name(), path); errors.Is(e, os.ErrExist) {
			return Open(path, false)
		} else if e != nil {
			return nil, fmt.Errorf("不能发布主密钥文件: %w", e)
		}
		err = nil
	}
	if err != nil || len(key) != 32 {
		return nil, fmt.Errorf("无法读取有效主密钥，请恢复原密钥文件 %s", path)
	}
	block, err := aes.NewCipher(mac(key, []byte("signplex/aes/v1")))
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	return &Vault{aead, mac(key, []byte("signplex/hmac/v1"))}, nil
}

func (v *Vault) Check() []byte { return mac(v.macKey, []byte("signplex/key-check/v1")) }
func (v *Vault) SealProxy(id, endpoint string) []byte {
	return v.Seal("proxy", id, endpoint)
}
func (v *Vault) ProxyURL(id string, box []byte) (string, error) {
	return v.Token("proxy", id, box)
}
func (v *Vault) Fingerprint(site, token string) []byte {
	return mac(v.macKey, []byte(site+"\x00"+token))
}
func (v *Vault) Seal(site, account, token string) []byte {
	return v.aead.Seal([]byte{1}, nil, []byte(token), []byte(site+"\x00"+account))
}
func (v *Vault) Token(site, account string, box []byte) (string, error) {
	if len(box) < 1+v.aead.Overhead() || box[0] != 1 {
		return "", errors.New("凭据封装无效")
	}
	p, err := v.aead.Open(nil, nil, box[1:], []byte(site+"\x00"+account))
	if err != nil {
		return "", errors.New("凭据解密失败，请恢复匹配的主密钥和数据库")
	}
	return string(p), nil
}
