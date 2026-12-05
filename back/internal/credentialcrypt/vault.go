// Package credentialcrypt 为平台托管的模型凭证提供带上下文认证的信封加密。
package credentialcrypt

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	KeyBytes       = 32       // KEK 与每次加密生成的 DEK 均为 256 位。
	MaxSecretBytes = 4096     // 外部模型凭证的最大明文字节数。
	MaxVersionSize = 64       // 密钥版本标识的最大 ASCII 字节数。
	MaxKeyringJSON = 16 << 10 // 密钥环 JSON 配置的最大字节数。
)

var (
	// ErrConfig 表示 KEK 集合、密钥版本或输入明文不符合加密组件约束。
	ErrConfig = errors.New("凭证加密配置无效")
	// ErrEnvelope 表示密文损坏、密钥版本缺失或调用绑定与密文 AAD 不匹配。
	ErrEnvelope = errors.New("凭证密文或授权上下文无效")
)

// Binding 是凭证密文的稳定业务归属；所有字段都参与认证附加数据。
type Binding struct {
	SpaceID      string // 凭证所属空间 UUID。
	EndpointID   string // 平台批准的模型端点 UUID。
	CredentialID string // 凭证记录 UUID；轮换密钥时保持不变。
}

// Envelope 是可存入 PostgreSQL 的密文包，不含 API Key 或明文 DEK。
type Envelope struct {
	KeyVersion      string `json:"key_version"`       // 用于解包 DEK 的 KEK 版本。
	WrappedDEKNonce []byte `json:"wrapped_dek_nonce"` // KEK-GCM 随机 Nonce。
	WrappedDEK      []byte `json:"wrapped_dek"`       // 由 KEK 加密并认证的 DEK。
	DataNonce       []byte `json:"data_nonce"`        // DEK-GCM 随机 Nonce。
	Ciphertext      []byte `json:"ciphertext"`        // 由 DEK 加密并认证的模型 API Key。
}

// Vault 持有受信配置提供的 KEK 集合；调用者负责限制其生命周期和访问权限。
type Vault struct {
	mu      sync.RWMutex      // 保护 KEK 轮换/关闭和并发加解密期间的密钥生命周期。
	current string            // 新凭证默认使用的 KEK 版本。
	keys    map[string][]byte // 已配置版本的 KEK 副本。
}

// New 校验并复制 KEK 集合；currentVersion 必须存在，所有 KEK 必须恰为 32 字节。
// keys 的键为稳定版本号，值为随机生成的 KEK；返回错误时不会构造可用 Vault。
func New(currentVersion string, keys map[string][]byte) (*Vault, error) {
	if !validVersion(currentVersion) || len(keys) == 0 || len(keys) > 16 {
		return nil, ErrConfig
	}
	if _, ok := keys[currentVersion]; !ok {
		return nil, ErrConfig
	}
	for version, key := range keys {
		if !validVersion(version) || len(key) != KeyBytes {
			return nil, ErrConfig
		}
	}
	cloned := make(map[string][]byte, len(keys))
	for version, key := range keys {
		cloned[version] = append([]byte(nil), key...)
	}
	return &Vault{current: currentVersion, keys: cloned}, nil
}

// ParseKeyring 解析部署环境提供的版本号到 Base64 KEK 映射，并完成长度与当前版本校验。
// encodedJSON 格式为 `{"v1":"标准 Base64 的 32 字节 KEK"}`；错误不回显原配置或密钥。
func ParseKeyring(currentVersion, encodedJSON string) (*Vault, error) {
	keyring := []byte(encodedJSON)
	defer wipe(keyring)
	return ParseKeyringBytes(currentVersion, keyring)
}

// ParseKeyringBytes 解析部署密钥文件或环境值中的 JSON 密钥环，并在 Vault 复制密钥后清零临时 KEK 字节。
func ParseKeyringBytes(currentVersion string, encodedJSON []byte) (*Vault, error) {
	if len(encodedJSON) == 0 || len(encodedJSON) > MaxKeyringJSON {
		return nil, ErrConfig
	}
	decoder := json.NewDecoder(bytes.NewReader(encodedJSON))
	start, err := decoder.Token()
	if err != nil || start != json.Delim('{') {
		return nil, ErrConfig
	}
	var keys map[string][]byte
	keys = make(map[string][]byte)
	for decoder.More() {
		field, err := decoder.Token()
		version, ok := field.(string)
		if err != nil || !ok || !validVersion(version) || len(keys) >= 16 {
			wipeKeyring(keys)
			return nil, ErrConfig
		}
		if _, duplicate := keys[version]; duplicate {
			wipeKeyring(keys)
			return nil, ErrConfig
		}
		var key []byte
		if err := decoder.Decode(&key); err != nil || len(key) != KeyBytes {
			wipe(key)
			wipeKeyring(keys)
			return nil, ErrConfig
		}
		keys[version] = key
	}
	end, endErr := decoder.Token()
	if endErr != nil || end != json.Delim('}') || decoder.Decode(new(any)) != io.EOF || len(keys) == 0 {
		wipeKeyring(keys)
		return nil, ErrConfig
	}
	for _, key := range keys {
		if len(key) != KeyBytes {
			wipeKeyring(keys)
			return nil, ErrConfig
		}
	}
	vault, err := New(currentVersion, keys)
	wipeKeyring(keys)
	if err != nil {
		return nil, ErrConfig
	}
	return vault, nil
}

// CurrentVersion 返回新凭证将使用的 KEK 版本，不返回任何密钥材料。
func (v *Vault) CurrentVersion() string {
	if v == nil {
		return ""
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.current
}

// Close 覆写 Vault 持有的 KEK 缓冲区并清空密钥表；关闭后加解密操作均失败。
func (v *Vault) Close() {
	if v == nil {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	for version, key := range v.keys {
		wipe(key)
		delete(v.keys, version)
	}
	v.current = ""
}

// Seal 为一个模型 API Key 生成随机 DEK，并分别加密数据密钥和凭证明文。
// binding 必须包含空间、批准端点和凭证 ID；返回值只含版本、Nonce 与密文。
func (v *Vault) Seal(binding Binding, secret []byte) (Envelope, error) {
	if v == nil || !validBinding(binding) || len(secret) == 0 || len(secret) > MaxSecretBytes {
		return Envelope{}, ErrConfig
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	key, ok := v.keys[v.current]
	if !ok {
		return Envelope{}, ErrConfig
	}
	dek := make([]byte, KeyBytes)
	if _, err := io.ReadFull(rand.Reader, dek); err != nil {
		return Envelope{}, ErrConfig
	}
	defer wipe(dek)

	// 1. 使用 DEK 对凭证加密；AAD 绑定空间、端点和凭证身份，阻止跨范围搬移密文。
	dataNonce, ciphertext, err := encrypt(dek, secret, dataAAD(binding))
	if err != nil {
		return Envelope{}, ErrConfig
	}
	// 2. 使用当前 KEK 加密随机 DEK；版本和同一业务上下文也参与认证。
	wrappedNonce, wrappedDEK, err := encrypt(key, dek, wrapAAD(binding, v.current))
	if err != nil {
		return Envelope{}, ErrConfig
	}
	return Envelope{KeyVersion: v.current, WrappedDEKNonce: wrappedNonce, WrappedDEK: wrappedDEK,
		DataNonce: dataNonce, Ciphertext: ciphertext}, nil
}

// Open 验证 KEK 版本和业务上下文，再解密凭证；任何认证失败统一返回 ErrEnvelope。
// 返回的明文字节由调用方负责尽快使用并清零，不得写日志或序列化到响应。
func (v *Vault) Open(binding Binding, envelope Envelope) ([]byte, error) {
	if v == nil || !validBinding(binding) || !validEnvelope(envelope) {
		return nil, ErrEnvelope
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	if v.keys == nil {
		return nil, ErrEnvelope
	}
	key, ok := v.keys[envelope.KeyVersion]
	if !ok {
		return nil, ErrEnvelope
	}
	// 1. 先认证并解包 DEK，错误时不尝试以其他 KEK 或上下文回退。
	dek, err := decrypt(key, envelope.WrappedDEKNonce, envelope.WrappedDEK, wrapAAD(binding, envelope.KeyVersion))
	if err != nil || len(dek) != KeyBytes {
		wipe(dek)
		return nil, ErrEnvelope
	}
	defer wipe(dek)
	// 2. 仅按原绑定解密 API Key；AAD 校验失败不泄漏其具体原因。
	secret, err := decrypt(dek, envelope.DataNonce, envelope.Ciphertext, dataAAD(binding))
	if err != nil || len(secret) == 0 || len(secret) > MaxSecretBytes {
		wipe(secret)
		return nil, ErrEnvelope
	}
	return secret, nil
}

// Rewrap 使用新 KEK 重新包装同一个 DEK，不解密或重加密 API Key 密文。
// targetVersion 必须属于此 Vault 的密钥集合；数据密文和数据 Nonce 保持不变。
func (v *Vault) Rewrap(binding Binding, envelope Envelope, targetVersion string) (Envelope, error) {
	if v == nil || !validBinding(binding) || !validEnvelope(envelope) || !validVersion(targetVersion) {
		return Envelope{}, ErrEnvelope
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	if v.keys == nil {
		return Envelope{}, ErrEnvelope
	}
	oldKey, oldOK := v.keys[envelope.KeyVersion]
	newKey, newOK := v.keys[targetVersion]
	if !oldOK || !newOK {
		return Envelope{}, ErrEnvelope
	}
	// 1. 只有凭证上下文与旧包认证通过后，才可转换其密钥包装。
	dek, err := decrypt(oldKey, envelope.WrappedDEKNonce, envelope.WrappedDEK, wrapAAD(binding, envelope.KeyVersion))
	if err != nil || len(dek) != KeyBytes {
		wipe(dek)
		return Envelope{}, ErrEnvelope
	}
	defer wipe(dek)
	// 2. 新包装写入目标版本；原凭证密文保持原样，便于原子更新数据库密钥列。
	nonce, wrapped, err := encrypt(newKey, dek, wrapAAD(binding, targetVersion))
	if err != nil {
		return Envelope{}, ErrConfig
	}
	return Envelope{KeyVersion: targetVersion, WrappedDEKNonce: nonce, WrappedDEK: wrapped,
		DataNonce: append([]byte(nil), envelope.DataNonce...), Ciphertext: append([]byte(nil), envelope.Ciphertext...)}, nil
}

func encrypt(key, plaintext, aad []byte) ([]byte, []byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, nil, err
	}
	return nonce, aead.Seal(nil, nonce, plaintext, aad), nil
}

func decrypt(key, nonce, ciphertext, aad []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, ErrEnvelope
	}
	aead, err := cipher.NewGCM(block)
	if err != nil || len(nonce) != aead.NonceSize() || len(ciphertext) < aead.Overhead() {
		return nil, ErrEnvelope
	}
	plaintext, err := aead.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return nil, ErrEnvelope
	}
	return plaintext, nil
}

func dataAAD(binding Binding) []byte {
	return marshalAAD("credential-data-v1", binding.SpaceID, binding.EndpointID, binding.CredentialID)
}

func wrapAAD(binding Binding, version string) []byte {
	return marshalAAD("credential-dek-v1", binding.SpaceID, binding.EndpointID, binding.CredentialID, version)
}

func marshalAAD(values ...string) []byte {
	var encoded []byte
	for _, value := range values {
		encoded = binary.AppendUvarint(encoded, uint64(len(value)))
		encoded = append(encoded, value...)
	}
	return encoded
}

func validBinding(binding Binding) bool {
	for _, value := range []string{binding.SpaceID, binding.EndpointID, binding.CredentialID} {
		if value == "" || len(value) > 128 || strings.TrimSpace(value) != value || !utf8.ValidString(value) {
			return false
		}
		for _, char := range value {
			if char < 0x20 || char == 0x7f {
				return false
			}
		}
	}
	return true
}

func validEnvelope(envelope Envelope) bool {
	return validVersion(envelope.KeyVersion) && len(envelope.WrappedDEKNonce) == 12 &&
		len(envelope.WrappedDEK) == KeyBytes+16 && len(envelope.DataNonce) == 12 &&
		len(envelope.Ciphertext) >= 17 && len(envelope.Ciphertext) <= MaxSecretBytes+16
}

func validVersion(version string) bool {
	if version == "" || len(version) > MaxVersionSize {
		return false
	}
	for _, char := range version {
		if !((char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') ||
			(char >= '0' && char <= '9') || char == '-' || char == '_' || char == '.') {
			return false
		}
	}
	return true
}

func wipe(secret []byte) {
	for i := range secret {
		secret[i] = 0
	}
}

func wipeKeyring(keys map[string][]byte) {
	for _, key := range keys {
		wipe(key)
	}
}

// Erase 将调用方取得的明文凭证缓冲区覆写为零值；调用方仍须尽量缩短其生命周期。
func Erase(secret []byte) { wipe(secret) }
