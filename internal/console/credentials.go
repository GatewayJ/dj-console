package console

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"os"

	"juicefs-console/internal/volumename"
)

func (s *server) credentialCipher() (cipher.AEAD, error) {
	key, e := os.ReadFile(s.stateConfig.KeyFile)
	if e != nil {
		return nil, errors.New("无法读取部署配置中的凭证加密密钥文件")
	}
	if len(key) != 32 {
		return nil, errors.New("凭证加密密钥文件需要包含 32 个字节")
	}
	block, e := aes.NewCipher(key)
	if e != nil {
		return nil, e
	}
	return cipher.NewGCMWithRandomNonce(block)
}

// Bind the displayed password to the requested volume. Opening the form does not create resources.
func (s *server) previewMountPassword(name string) (string, string, error) {
	if !s.createDefaults.OffersIndependentAccounts() || !volumename.Valid(name) {
		return "", "", errors.New("请选择独立账号并填写有效的卷名")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.profiles[name].Name != "" {
		return "", "", errors.New("该卷由部署配置管理")
	}
	password := rand.Text() + rand.Text()
	if saved, ok := s.records.Connections[name]; ok {
		if !saved.Profile.Independent {
			return "", "", errors.New("该卷已登记并使用其他账号模式")
		}
		p, err := s.lookupLocked(name)
		if err != nil {
			return "", "", err
		}
		password = p.Auth.Password
	}
	ticket := s.cipher.Seal(nil, nil, []byte(password), []byte("mount-password:"+name))
	return password, base64.RawURLEncoding.EncodeToString(ticket), nil
}

func (s *server) passwordForCreate(name, ticket string) (string, error) {
	if ticket == "" {
		return rand.Text() + rand.Text(), nil
	}
	data, err := base64.RawURLEncoding.DecodeString(ticket)
	if err == nil {
		if pw, err := s.cipher.Open(nil, nil, data, []byte("mount-password:"+name)); err == nil {
			return string(pw), nil
		}
	}
	return "", errors.New("挂载密码预览已失效，请重新打开创建表单")
}
