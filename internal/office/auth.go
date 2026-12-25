package office

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	cookieName   = "office_owner"
	sessionHours = 12
)

func (a *App) signature(payload string) string {
	h := hmac.New(sha256.New, a.key[:])
	_, _ = h.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

func (a *App) tokenValid(token string, now time.Time) bool {
	payload, signature, ok := strings.Cut(token, ".")
	if !ok || !hmac.Equal([]byte(a.signature(payload)), []byte(signature)) {
		return false
	}
	expiry, _, ok := strings.Cut(payload, "~")
	timestamp, err := strconv.ParseInt(expiry, 10, 64)
	return ok && err == nil && timestamp > now.Unix()
}

func (a *App) RequireOwner(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			if !sameOrigin(r) {
				respondError(w, &apiError{http.StatusForbidden, "origin_forbidden", "请求来源与当前站点不一致。"})
				return
			}
		}
		cookie, err := r.Cookie(cookieName)
		if err != nil || !a.tokenValid(cookie.Value, time.Now()) {
			respondError(w, &apiError{http.StatusUnauthorized, "unauthorized", "请先登录工作台。"})
			return
		}
		next(w, r)
	}
}

func (a *App) login(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if err := decode(w, r, &req); err != nil {
		respondError(w, err)
		return
	}
	provided := sha256.Sum256([]byte(req.Password))
	if subtle.ConstantTimeCompare(a.password[:], provided[:]) != 1 {
		respondError(w, &apiError{http.StatusUnauthorized, "invalid_credentials", "登录口令不正确。"})
		return
	}
	nonce, err := randomID()
	if err != nil {
		respondError(w, err)
		return
	}
	expires := time.Now().Add(sessionHours * time.Hour)
	payload := strconv.FormatInt(expires.Unix(), 10) + "~" + nonce
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: payload + "." + a.signature(payload), Path: "/",
		HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode,
		MaxAge: sessionHours * 60 * 60, Expires: expires,
	})
	a.session(w, r)
}

func (a *App) session(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"authenticated": true})
}

func (a *App) logout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode,
	})
	writeJSON(w, http.StatusOK, map[string]bool{"authenticated": false})
}
