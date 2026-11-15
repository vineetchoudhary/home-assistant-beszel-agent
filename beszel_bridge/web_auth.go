package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

const sessionCookie = "beszel_bridge_session"
const webSessionLifetime = 12 * time.Hour

type loginAttempt struct {
	count int
	until time.Time
}

type webAccess struct {
	username string
	password [32]byte
	mu       sync.Mutex
	sessions map[[32]byte]time.Time
	attempts map[string]loginAttempt
	now      func() time.Time
}

func loadWebAccess() (*webAccess, error) {
	mode := os.Getenv("BESZEL_BRIDGE_WEB_MODE")
	if mode == "" || mode == "ingress" {
		return nil, nil
	}
	if mode != "standalone" {
		return nil, errors.New("BESZEL_BRIDGE_WEB_MODE must be ingress or standalone")
	}
	username := os.Getenv("BESZEL_BRIDGE_WEB_USERNAME")
	if username == "" {
		username = "admin"
	}
	if len(username) > 128 {
		return nil, errors.New("web username is too long")
	}
	password, filename := os.Getenv("BESZEL_BRIDGE_WEB_PASSWORD"), os.Getenv("BESZEL_BRIDGE_WEB_PASSWORD_FILE")
	if password != "" && filename != "" {
		return nil, errors.New("set only one of BESZEL_BRIDGE_WEB_PASSWORD and BESZEL_BRIDGE_WEB_PASSWORD_FILE")
	}
	if filename != "" {
		file, err := os.Open(filename)
		if err != nil {
			return nil, errors.New("cannot read the configured web password file")
		}
		data, err := io.ReadAll(io.LimitReader(file, 2048))
		_ = file.Close()
		if err != nil {
			return nil, errors.New("cannot read the configured web password file")
		}
		password = strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
	}
	if len(password) < 12 || len(password) > 1024 {
		return nil, errors.New("standalone mode requires a web password of 12 to 1024 bytes through BESZEL_BRIDGE_WEB_PASSWORD_FILE or BESZEL_BRIDGE_WEB_PASSWORD")
	}
	return &webAccess{username: username, password: sha256.Sum256([]byte(password)), sessions: map[[32]byte]time.Time{}, attempts: map[string]loginAttempt{}, now: time.Now}, nil
}

func (a *webAccess) authenticated(r *http.Request) bool {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil || len(cookie.Value) != 64 {
		return false
	}
	key := sha256.Sum256([]byte(cookie.Value))
	a.mu.Lock()
	defer a.mu.Unlock()
	expires, exists := a.sessions[key]
	if exists && !a.now().Before(expires) {
		delete(a.sessions, key)
		return false
	}
	return exists
}

func browserJSONRequest(r *http.Request) bool {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || !strings.EqualFold(u.Host, r.Host) {
			return false
		}
	}
	return true
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, value string, age int) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: value, Path: "/", MaxAge: age, HttpOnly: true, Secure: r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"), SameSite: http.SameSiteStrictMode})
}

func (a *webAccess) serveAuthentication(w http.ResponseWriter, r *http.Request, csrf string) bool {
	switch r.URL.Path {
	case "/api/auth":
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return true
		}
		writeJSON(w, map[string]any{"mode": "standalone", "authenticated": a.authenticated(r)})
		return true
	case "/api/login":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return true
		}
		if !browserJSONRequest(r) || r.Header.Get("X-CSRF-Token") != "login" {
			writeError(w, &actionError{403, "request_rejected", "Reload the sign-in page before trying again."})
			return true
		}
		var request struct {
			Username string `json:"username"`
			Password string `json:"password"`
		}
		r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
		if err := decodeRequest(w, r, &request); err != nil {
			writeError(w, err)
			return true
		}
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			host = "unknown"
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		now := a.now()
		for key, attempt := range a.attempts {
			if !now.Before(attempt.until) {
				delete(a.attempts, key)
			}
		}
		if len(a.attempts) >= 1024 {
			if _, exists := a.attempts[host]; !exists {
				host = "overflow"
			}
		}
		attempt := a.attempts[host]
		if attempt.count >= 10 && now.Before(attempt.until) {
			w.Header().Set("Retry-After", "60")
			writeError(w, &actionError{429, "login_limited", "Too many sign-in attempts. Try again in one minute."})
			return true
		}
		password := sha256.Sum256([]byte(request.Password))
		user := sha256.Sum256([]byte(request.Username))
		wantUser := sha256.Sum256([]byte(a.username))
		if subtle.ConstantTimeCompare(password[:], a.password[:])&subtle.ConstantTimeCompare(user[:], wantUser[:]) != 1 {
			attempt.count++
			if attempt.until.IsZero() {
				attempt.until = now.Add(time.Minute)
			}
			a.attempts[host] = attempt
			writeError(w, &actionError{401, "invalid_login", "Username or password is incorrect."})
			return true
		}
		secret := make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			writeError(w, errors.New("cannot create a web session"))
			return true
		}
		for key, expires := range a.sessions {
			if !now.Before(expires) {
				delete(a.sessions, key)
			}
		}
		if len(a.sessions) >= 64 {
			var oldest [32]byte
			var earliest time.Time
			for key, expires := range a.sessions {
				if earliest.IsZero() || expires.Before(earliest) {
					oldest, earliest = key, expires
				}
			}
			delete(a.sessions, oldest)
		}
		value := hex.EncodeToString(secret)
		a.sessions[sha256.Sum256([]byte(value))] = now.Add(webSessionLifetime)
		delete(a.attempts, host)
		setSessionCookie(w, r, value, int(webSessionLifetime.Seconds()))
		writeJSON(w, map[string]bool{"ok": true})
		return true
	case "/api/logout":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return true
		}
		if !a.authenticated(r) || !browserJSONRequest(r) || subtle.ConstantTimeCompare([]byte(r.Header.Get("X-CSRF-Token")), []byte(csrf)) != 1 {
			writeError(w, &actionError{403, "request_rejected", "Reload the interface before signing out."})
			return true
		}
		if cookie, err := r.Cookie(sessionCookie); err == nil {
			a.mu.Lock()
			delete(a.sessions, sha256.Sum256([]byte(cookie.Value)))
			a.mu.Unlock()
		}
		setSessionCookie(w, r, "", -1)
		writeJSON(w, map[string]bool{"ok": true})
		return true
	}
	return false
}
