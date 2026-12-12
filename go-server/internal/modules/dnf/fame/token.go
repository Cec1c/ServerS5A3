package fame

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const DefaultTokenTTL = 30 * time.Minute

var (
	ErrTokenInvalid = errors.New("登录凭证无效，请重新打开名望排行")
	ErrTokenExpired = errors.New("登录凭证已过期，请关闭窗口后重新打开名望排行")
)

type TokenPayload struct {
	AccountID     string `json:"a"`
	CharacterID   string `json:"c"`
	CharacterName string `json:"n,omitempty"`
	IssuedAt      int64  `json:"i"`
	ExpiresAt     int64  `json:"e"`
}

type TokenSigner struct {
	secret []byte
	ttl    time.Duration
}

// NewTokenSigner constructs an HMAC-SHA256 signer. When rawSecret is empty,
// it generates a fresh 32-byte cryptographically random secret for the process.
func NewTokenSigner(rawSecret string, ttl time.Duration) (*TokenSigner, error) {
	if ttl <= 0 {
		ttl = DefaultTokenTTL
	}
	var key []byte
	trimmed := strings.TrimSpace(rawSecret)
	if trimmed != "" {
		sum := sha256.Sum256([]byte("dnf90-fame-web-v1:" + trimmed))
		key = sum[:]
	} else {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
	}
	return &TokenSigner{secret: key, ttl: ttl}, nil
}

func (s *TokenSigner) Sign(accountID, characterID, characterName string, now time.Time) (string, error) {
	if s == nil || len(s.secret) == 0 {
		return "", ErrTokenInvalid
	}
	accountID = strings.TrimSpace(accountID)
	characterID = strings.TrimSpace(characterID)
	if accountID == "" || characterID == "" {
		return "", ErrTokenInvalid
	}
	if now.IsZero() {
		now = time.Now()
	}
	payload := TokenPayload{
		AccountID:     accountID,
		CharacterID:   characterID,
		CharacterName: strings.TrimSpace(characterName),
		IssuedAt:      now.Unix(),
		ExpiresAt:     now.Add(s.ttl).Unix(),
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, s.secret)
	_, _ = mac.Write([]byte(encoded))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return encoded + "." + sig, nil
}

func (s *TokenSigner) Verify(token string, now time.Time) (TokenPayload, error) {
	if s == nil || len(s.secret) == 0 {
		return TokenPayload{}, ErrTokenInvalid
	}
	token = strings.TrimSpace(token)
	dot := strings.IndexByte(token, '.')
	if dot <= 0 || dot >= len(token)-1 || strings.IndexByte(token[dot+1:], '.') >= 0 {
		return TokenPayload{}, ErrTokenInvalid
	}
	encoded := token[:dot]
	sigPart := token[dot+1:]
	gotSig, err := base64.RawURLEncoding.DecodeString(sigPart)
	if err != nil || len(gotSig) != sha256.Size {
		return TokenPayload{}, ErrTokenInvalid
	}
	mac := hmac.New(sha256.New, s.secret)
	_, _ = mac.Write([]byte(encoded))
	wantSig := mac.Sum(nil)
	if !hmac.Equal(gotSig, wantSig) {
		return TokenPayload{}, ErrTokenInvalid
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return TokenPayload{}, ErrTokenInvalid
	}
	var payload TokenPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return TokenPayload{}, ErrTokenInvalid
	}
	payload.AccountID = strings.TrimSpace(payload.AccountID)
	payload.CharacterID = strings.TrimSpace(payload.CharacterID)
	if payload.AccountID == "" || payload.CharacterID == "" || payload.ExpiresAt <= 0 {
		return TokenPayload{}, ErrTokenInvalid
	}
	if now.IsZero() {
		now = time.Now()
	}
	if now.Unix() > payload.ExpiresAt {
		return TokenPayload{}, ErrTokenExpired
	}
	return payload, nil
}
