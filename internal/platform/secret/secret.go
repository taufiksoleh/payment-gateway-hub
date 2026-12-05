// Package secret encrypts data at rest: gateway credentials, customer
// contact details and saved payment method tokens.
package secret

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// version marks ciphertexts that name their key, so keys can be rotated.
// Ciphertexts written before rotation existed have no header and are tried
// with every key.
const version = 0x01

// Cipher is AES-256-GCM over a keyring: it encrypts with the current key and
// decrypts with any key, current or retired. Ciphertexts are
// version || key id (4 bytes) || nonce || sealed data.
type Cipher struct {
	keys []key // keys[0] is current
}

type key struct {
	id   [4]byte
	aead cipher.AEAD
	raw  []byte
}

// NewCipher takes the current 32-byte key, then any retired keys still needed
// to read older data.
func NewCipher(current []byte, retired ...[]byte) (*Cipher, error) {
	c := &Cipher{}
	for i, raw := range append([][]byte{current}, retired...) {
		if len(raw) != 32 {
			return nil, fmt.Errorf("secret: key %d must be 32 bytes, got %d", i, len(raw))
		}
		block, err := aes.NewCipher(raw)
		if err != nil {
			return nil, err
		}
		aead, err := cipher.NewGCM(block)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(raw)
		k := key{aead: aead, raw: bytes.Clone(raw)}
		copy(k.id[:], sum[:4])
		c.keys = append(c.keys, k)
	}
	return c, nil
}

// NewCipherFromBase64 takes keys from `openssl rand -base64 32`; retired keys
// are a comma-separated list, possibly empty.
func NewCipherFromBase64(current, retired string) (*Cipher, error) {
	cur, err := base64.StdEncoding.DecodeString(strings.TrimSpace(current))
	if err != nil {
		return nil, fmt.Errorf("secret: key is not valid base64: %w", err)
	}
	var old [][]byte
	for _, s := range strings.Split(retired, ",") {
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		k, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			return nil, fmt.Errorf("secret: retired key is not valid base64: %w", err)
		}
		old = append(old, k)
	}
	return NewCipher(cur, old...)
}

// KeyID names the current key, for logs.
func (c *Cipher) KeyID() string { return hex.EncodeToString(c.keys[0].id[:]) }

func (c *Cipher) Encrypt(plaintext []byte) ([]byte, error) {
	k := c.keys[0]
	nonce := make([]byte, k.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	out := append([]byte{version}, k.id[:]...)
	out = append(out, nonce...)
	return k.aead.Seal(out, nonce, plaintext, nil), nil
}

func (c *Cipher) Decrypt(data []byte) ([]byte, error) {
	if len(data) > 5 && data[0] == version {
		for _, k := range c.keys {
			if bytes.Equal(data[1:5], k.id[:]) {
				if plain, err := open(k, data[5:]); err == nil {
					return plain, nil
				}
			}
		}
	}
	for _, k := range c.keys { // written before keys were named
		if plain, err := open(k, data); err == nil {
			return plain, nil
		}
	}
	return nil, errors.New("secret: no key decrypts this data")
}

// IsCurrent reports whether data was encrypted with the current key, so a
// rotation job knows what to rewrite.
func (c *Cipher) IsCurrent(data []byte) bool {
	return len(data) > 5 && data[0] == version && bytes.Equal(data[1:5], c.keys[0].id[:])
}

func open(k key, data []byte) ([]byte, error) {
	n := k.aead.NonceSize()
	if len(data) < n {
		return nil, errors.New("secret: ciphertext too short")
	}
	return k.aead.Open(nil, data[:n], data[n:], nil)
}

// textPrefix marks encrypted text columns; text without it is legacy
// plaintext, read as it is.
const textPrefix = "enc:"

// EncryptString encrypts text for a TEXT column. Empty stays empty.
func (c *Cipher) EncryptString(s string) (string, error) {
	if s == "" {
		return "", nil
	}
	b, err := c.Encrypt([]byte(s))
	if err != nil {
		return "", err
	}
	return textPrefix + base64.RawStdEncoding.EncodeToString(b), nil
}

// DecryptString reverses EncryptString, passing legacy plaintext through.
func (c *Cipher) DecryptString(s string) (string, error) {
	if !strings.HasPrefix(s, textPrefix) {
		return s, nil
	}
	b, err := base64.RawStdEncoding.DecodeString(s[len(textPrefix):])
	if err != nil {
		return "", fmt.Errorf("secret: bad encrypted text: %w", err)
	}
	plain, err := c.Decrypt(b)
	return string(plain), err
}

// StringIsCurrent reports whether an encrypted text column uses the current
// key; empty and plaintext values are not.
func (c *Cipher) StringIsCurrent(s string) bool {
	if !strings.HasPrefix(s, textPrefix) {
		return s == ""
	}
	b, err := base64.RawStdEncoding.DecodeString(s[len(textPrefix):])
	return err == nil && c.IsCurrent(b)
}

// Index returns a keyed hash of a normalized value, so encrypted columns can
// still be looked up by exact match (a blind index). Empty stays empty.
func (c *Cipher) Index(value string) string {
	if value == "" {
		return ""
	}
	mac := hmac.New(sha256.New, append([]byte("blind-index:"), c.keys[0].raw...))
	mac.Write([]byte(value))
	return hex.EncodeToString(mac.Sum(nil))
}
