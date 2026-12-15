package gtasks

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

var errBadKey = errors.New("DT_GOOGLE_TASKS_ENCRYPTION_KEY must be 32 random bytes in base64 (openssl rand -base64 32)")

// sealer encrypts refresh tokens with AES-256-GCM. The user id is the
// additional data: a sealed token copied to another user's row does not open.
type sealer struct {
	aead     cipher.AEAD
	stateKey []byte // signs the OAuth state, derived from the same key
}

func newSealer(encoded string) (*sealer, error) {
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil || len(key) != 32 {
		return nil, errBadKey
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("donetick google tasks oauth state"))
	return &sealer{aead: aead, stateKey: mac.Sum(nil)}, nil
}

func additionalData(userID int) []byte {
	return []byte(fmt.Sprintf("gtasks:user:%d", userID))
}

// seal returns nonce || ciphertext.
func (s *sealer) seal(userID int, plaintext string) ([]byte, error) {
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return s.aead.Seal(nonce, nonce, []byte(plaintext), additionalData(userID)), nil
}

func (s *sealer) open(userID int, sealed []byte) (string, error) {
	size := s.aead.NonceSize()
	if len(sealed) <= size {
		return "", errors.New("sealed token too short")
	}
	plain, err := s.aead.Open(nil, sealed[:size], sealed[size:], additionalData(userID))
	if err != nil {
		return "", errors.New("the stored Google token does not open with this key")
	}
	return string(plain), nil
}

// sign and verify protect the OAuth state.
func (s *sealer) sign(payload string) string {
	mac := hmac.New(sha256.New, s.stateKey)
	mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *sealer) verify(payload, signature string) bool {
	return hmac.Equal([]byte(s.sign(payload)), []byte(signature))
}
