// Package snap implements the request signatures of Bank Indonesia's
// national open API payment standard (SNAP, Standar Nasional Open API
// Pembayaran), which Indonesian payment providers are moving their virtual
// account, direct debit and e-wallet APIs to. Adapters use it when they
// call a provider's SNAP endpoints.
//
// SNAP has two signatures:
//   - Asymmetric, for the B2B access token: SHA256withRSA over
//     client_key + "|" + X-TIMESTAMP, signed with the partner's private key.
//   - Symmetric, for transaction calls: HMAC-SHA512 with the client secret
//     over METHOD:PATH:ACCESS_TOKEN:lowercase(hex(sha256(minified body))):X-TIMESTAMP.
//
// Providers sign their notifications asymmetrically over
// METHOD:PATH:lowercase(hex(sha256(minified body))):X-TIMESTAMP.
package snap

import (
	"bytes"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Header names SNAP requests carry.
const (
	HeaderTimestamp  = "X-TIMESTAMP"
	HeaderClientKey  = "X-CLIENT-KEY"
	HeaderSignature  = "X-SIGNATURE"
	HeaderPartnerID  = "X-PARTNER-ID"
	HeaderExternalID = "X-EXTERNAL-ID" // unique per request per day: SNAP's idempotency key
	HeaderChannelID  = "CHANNEL-ID"
)

// Timestamp formats t as SNAP requires: ISO 8601 with seconds and offset,
// e.g. 2026-12-05T10:00:00+07:00.
func Timestamp(t time.Time) string {
	return t.Format("2006-01-02T15:04:05-07:00")
}

// bodyHash is lowercase hex of SHA-256 over the minified JSON body; an empty
// body hashes as the empty string.
func bodyHash(body []byte) (string, error) {
	var min bytes.Buffer
	if len(bytes.TrimSpace(body)) > 0 {
		if err := json.Compact(&min, body); err != nil {
			return "", fmt.Errorf("snap: body is not JSON: %w", err)
		}
	}
	sum := sha256.Sum256(min.Bytes())
	return hex.EncodeToString(sum[:]), nil
}

// TransactionStringToSign builds the string a transaction call signs.
func TransactionStringToSign(method, path, accessToken string, body []byte, timestamp string) (string, error) {
	h, err := bodyHash(body)
	if err != nil {
		return "", err
	}
	return strings.ToUpper(method) + ":" + path + ":" + accessToken + ":" + h + ":" + timestamp, nil
}

// TransactionSignature is the X-SIGNATURE of a transaction call.
func TransactionSignature(clientSecret, method, path, accessToken string, body []byte, timestamp string) (string, error) {
	s, err := TransactionStringToSign(method, path, accessToken, body, timestamp)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha512.New, []byte(clientSecret))
	mac.Write([]byte(s))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil)), nil
}

// AccessTokenSignature is the X-SIGNATURE of the B2B access token request.
func AccessTokenSignature(key *rsa.PrivateKey, clientKey, timestamp string) (string, error) {
	return signRSA(key, clientKey+"|"+timestamp)
}

// VerifyAccessTokenSignature checks an access token signature, as a provider
// does; useful in tests and mocks.
func VerifyAccessTokenSignature(pub *rsa.PublicKey, clientKey, timestamp, signature string) error {
	return verifyRSA(pub, clientKey+"|"+timestamp, signature)
}

// NotificationStringToSign builds the string a provider signs on a
// notification it sends.
func NotificationStringToSign(method, path string, body []byte, timestamp string) (string, error) {
	h, err := bodyHash(body)
	if err != nil {
		return "", err
	}
	return strings.ToUpper(method) + ":" + path + ":" + h + ":" + timestamp, nil
}

// VerifyNotification checks a provider notification's X-SIGNATURE with the
// provider's public key.
func VerifyNotification(pub *rsa.PublicKey, method, path string, body []byte, timestamp, signature string) error {
	s, err := NotificationStringToSign(method, path, body, timestamp)
	if err != nil {
		return err
	}
	return verifyRSA(pub, s, signature)
}

// SignNotification signs as a provider would; for tests and mocks.
func SignNotification(key *rsa.PrivateKey, method, path string, body []byte, timestamp string) (string, error) {
	s, err := NotificationStringToSign(method, path, body, timestamp)
	if err != nil {
		return "", err
	}
	return signRSA(key, s)
}

func signRSA(key *rsa.PrivateKey, s string) (string, error) {
	sum := sha256.Sum256([]byte(s))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(sig), nil
}

var ErrBadSignature = errors.New("snap: signature does not verify")

func verifyRSA(pub *rsa.PublicKey, s, signature string) error {
	sig, err := base64.StdEncoding.DecodeString(signature)
	if err != nil {
		return ErrBadSignature
	}
	sum := sha256.Sum256([]byte(s))
	if rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sig) != nil {
		return ErrBadSignature
	}
	return nil
}

// ParsePrivateKey reads a PEM RSA private key (PKCS#1 or PKCS#8), as
// merchants download them from provider dashboards.
func ParsePrivateKey(pemData string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(pemData))
	if block == nil {
		return nil, errors.New("snap: private key is not PEM")
	}
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return k, nil
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("snap: private key: %w", err)
	}
	rk, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("snap: private key is not RSA")
	}
	return rk, nil
}

// ParsePublicKey reads a PEM RSA public key (PKIX or PKCS#1).
func ParsePublicKey(pemData string) (*rsa.PublicKey, error) {
	block, _ := pem.Decode([]byte(pemData))
	if block == nil {
		return nil, errors.New("snap: public key is not PEM")
	}
	if k, err := x509.ParsePKCS1PublicKey(block.Bytes); err == nil {
		return k, nil
	}
	k, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("snap: public key: %w", err)
	}
	rk, ok := k.(*rsa.PublicKey)
	if !ok {
		return nil, errors.New("snap: public key is not RSA")
	}
	return rk, nil
}
