package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
)

type aiSettings struct {
	BaseURL          string `json:"base_url"`
	Model            string `json:"model"`
	APIKeyConfigured bool   `json:"api_key_configured"`
}

type aiSettingsInput struct {
	BaseURL      string `json:"base_url"`
	Model        string `json:"model"`
	APIKey       string `json:"api_key"`
	DeleteAPIKey bool   `json:"delete_api_key"`
}

func aiKeyCipher(secret string) cipher.AEAD {
	key, err := base64.StdEncoding.DecodeString(secret)
	if err != nil || len(key) != 32 {
		return nil
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil
	}
	return aead
}

func keyAccountData(accountID int64, hostname string) []byte {
	host := strings.TrimSuffix(strings.ToLower(hostname), ".")
	return []byte("recipe-import:" + strconv.FormatInt(accountID, 10) + ":" + host)
}

func (r *SQLiteRepository) getAISettings(accountID int64) (aiSettings, []byte, error) {
	var settings aiSettings
	var key []byte
	err := r.db.QueryRow(`SELECT base_url, model, encrypted_key FROM account_ai_settings WHERE account_id = ?`, accountID).
		Scan(&settings.BaseURL, &settings.Model, &key)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	settings.APIKeyConfigured = len(key) != 0
	return settings, key, err
}

func (r *SQLiteRepository) saveAISettings(accountID int64, input aiSettingsInput, key []byte) (aiSettings, error) {
	var settings aiSettings
	err := r.db.QueryRow(`INSERT INTO account_ai_settings (account_id, base_url, model, encrypted_key)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(account_id) DO UPDATE SET base_url = excluded.base_url, model = excluded.model,
		encrypted_key = CASE WHEN ? THEN NULL ELSE coalesce(excluded.encrypted_key, account_ai_settings.encrypted_key) END
		RETURNING base_url, model, encrypted_key IS NOT NULL`,
		accountID, input.BaseURL, input.Model, key, input.DeleteAPIKey).
		Scan(&settings.BaseURL, &settings.Model, &settings.APIKeyConfigured)
	return settings, err
}

func decodeImportRequest(w http.ResponseWriter, r *http.Request, limit int64, target any) bool {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "request is too large")
		} else {
			writeError(w, http.StatusBadRequest, "could not read request")
		}
		return false
	}
	if err := json.Unmarshal(data, target); err != nil || bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		writeError(w, http.StatusBadRequest, "invalid JSON request")
		return false
	}
	return true
}

func (api *API) handleAISettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	accountID, ok := api.authenticatedAccountID(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		settings, _, err := api.store.getAISettings(accountID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not read AI settings")
			return
		}
		writeJSON(w, http.StatusOK, settings)
	case http.MethodDelete:
		if _, err := api.store.db.Exec(`DELETE FROM account_ai_settings WHERE account_id = ?`, accountID); err != nil {
			writeError(w, http.StatusInternalServerError, "could not delete AI settings")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case http.MethodPut:
		api.saveAISettings(w, r, accountID)
	}
}

func (api *API) saveAISettings(w http.ResponseWriter, r *http.Request, accountID int64) {
	var input aiSettingsInput
	if !decodeImportRequest(w, r, 16<<10, &input) {
		return
	}
	hostname, err := validateAISettings(&input)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var encrypted []byte
	if input.APIKey != "" {
		if !secureAIKeyRequest(r) {
			writeError(w, http.StatusBadRequest, "saving an API key requires HTTPS")
			return
		}
		if api.aiCipher == nil {
			writeError(w, http.StatusServiceUnavailable, "API key storage is unavailable. Contact the server administrator.")
			return
		}
		nonce := make([]byte, api.aiCipher.NonceSize())
		if _, err := rand.Read(nonce); err != nil {
			writeError(w, http.StatusInternalServerError, "could not encrypt API key")
			return
		}
		encrypted = api.aiCipher.Seal(nonce, nonce, []byte(input.APIKey), keyAccountData(accountID, hostname))
	}
	settings, err := api.store.saveAISettings(accountID, input, encrypted)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not save AI settings")
		return
	}
	writeJSON(w, http.StatusOK, settings)
}

// Allow the local Vite development proxy to use HTTP. Production connections
// reach the Go TLS listener directly without trusting forwarded headers.
func secureAIKeyRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	remoteHost, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	remote, err := netip.ParseAddr(remoteHost)
	if err != nil || !remote.Unmap().IsLoopback() {
		return false
	}
	host := r.Host
	if hostname, _, err := net.SplitHostPort(host); err == nil {
		host = hostname
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	address, err := netip.ParseAddr(strings.Trim(host, "[]"))
	return err == nil && address.Unmap().IsLoopback()
}

func validateAISettings(input *aiSettingsInput) (string, error) {
	u, err := importURL(input.BaseURL)
	if err != nil || u.Scheme != "https" || u.RawQuery != "" || u.ForceQuery || len(input.BaseURL) > 2048 {
		return "", errors.New("enter a public HTTPS provider base URL without a query string")
	}
	input.BaseURL = strings.TrimRight(u.String(), "/")
	input.Model = strings.TrimSpace(input.Model)
	if input.Model == "" || len(input.Model) > 200 {
		return "", errors.New("enter a model name up to 200 bytes")
	}
	input.APIKey = strings.TrimSpace(input.APIKey)
	if len(input.APIKey) > 4096 || strings.ContainsAny(input.APIKey, "\r\n\x00") || input.DeleteAPIKey && input.APIKey != "" {
		return "", errors.New("invalid API key update")
	}
	return u.Hostname(), nil
}
