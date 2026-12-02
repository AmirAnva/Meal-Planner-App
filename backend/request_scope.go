package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"math"
	"net/http"
	"time"
)

const guestSessionCookie = "meal_planner_guest"

type accountScopeKey struct{}

func scopedAccountID(r *http.Request) int64 {
	return r.Context().Value(accountScopeKey{}).(int64)
}

func (api *API) withAccountScope(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if cookie, err := r.Cookie(accountSessionCookie); err == nil && cookie.Value != "" {
			accountID, err := api.store.GetAccountIDBySession(hashSessionToken(cookie.Value))
			switch {
			case err == nil:
				next(w, r.WithContext(context.WithValue(r.Context(), accountScopeKey{}, accountID)))
				return
			case !errors.Is(err, ErrSessionNotFound):
				writeError(w, http.StatusInternalServerError, "could not authenticate account")
				return
			case r.URL.Path != "/api/guest-session":
				writeError(w, http.StatusUnauthorized, "session expired; sign in again")
				return
			}
			http.SetCookie(w, &http.Cookie{
				Name: accountSessionCookie, Path: "/api", MaxAge: -1,
				HttpOnly: true, Secure: api.secureAccountRequest(r), SameSite: http.SameSiteStrictMode,
			})
		}

		accountID, err := api.guestAccountID(r)
		if errors.Is(err, sql.ErrNoRows) {
			switch {
			case r.URL.Path == "/api/guest-session":
				accountID, err = api.startGuestSession(w, r)
			case r.Method == http.MethodGet || r.Method == http.MethodHead:
				accountID, err = math.MinInt64, nil // Reserved empty scope for anonymous reads.
			default:
				writeError(w, http.StatusUnauthorized, "start a guest session or sign in before making changes")
				return
			}
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not resolve guest session")
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), accountScopeKey{}, accountID)))
	}
}

func (api *API) guestAccountID(r *http.Request) (int64, error) {
	cookie, err := r.Cookie(guestSessionCookie)
	if err != nil || cookie.Value == "" {
		return 0, sql.ErrNoRows
	}
	var guestID int64
	err = api.store.db.QueryRow(`SELECT guest_id FROM guest_sessions WHERE token_hash=? AND expires_at>?`, hashSessionToken(cookie.Value), time.Now().Unix()).Scan(&guestID)
	return -guestID, err
}

func (api *API) startGuestSession(w http.ResponseWriter, r *http.Request) (int64, error) {
	var tokenBytes [32]byte
	if _, err := rand.Read(tokenBytes[:]); err != nil {
		return 0, err
	}
	token := base64.RawURLEncoding.EncodeToString(tokenBytes[:])
	expires := time.Now().AddDate(1, 0, 0)
	var guestID int64
	err := api.store.db.QueryRow(`INSERT INTO guest_sessions(token_hash,expires_at) VALUES(?,?) RETURNING guest_id`, hashSessionToken(token), expires.Unix()).Scan(&guestID)
	if err != nil {
		return 0, err
	}
	http.SetCookie(w, &http.Cookie{
		Name: guestSessionCookie, Value: token, Path: "/api", Expires: expires,
		HttpOnly: true, Secure: api.secureAccountRequest(r), SameSite: http.SameSiteStrictMode,
	})
	return -guestID, nil
}
