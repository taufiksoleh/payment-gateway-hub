package secret

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// UnwrapWithVault decrypts a data key with HashiCorp Vault's transit engine
// (POST /v1/transit/decrypt/<keyName>), so the key itself never sits in the
// environment: only its Vault ciphertext ("vault:v1:...") does. Create one
// with `vault write -field=ciphertext transit/encrypt/<keyName>
// plaintext=$(openssl rand -base64 32)`.
func UnwrapWithVault(ctx context.Context, client *http.Client, addr, token, keyName, ciphertext string) ([]byte, error) {
	body, err := json.Marshal(map[string]string{"ciphertext": strings.TrimSpace(ciphertext)})
	if err != nil {
		return nil, err
	}
	url := strings.TrimRight(addr, "/") + "/v1/transit/decrypt/" + keyName
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Vault-Token", token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("vault: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("vault: http %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var out struct {
		Data struct {
			Plaintext string `json:"plaintext"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("vault: unreadable answer: %w", err)
	}
	// Transit plaintext is base64 of what was encrypted, which for a key
	// made with `openssl rand -base64 32` is itself base64 of 32 bytes.
	inner, err := base64.StdEncoding.DecodeString(out.Data.Plaintext)
	if err != nil {
		return nil, fmt.Errorf("vault: plaintext is not base64: %w", err)
	}
	if len(inner) == 32 {
		return inner, nil
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(inner)))
	if err != nil || len(key) != 32 {
		return nil, fmt.Errorf("vault: decrypted value is not a 32-byte key")
	}
	return key, nil
}
