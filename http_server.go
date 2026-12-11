package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

const sessionCookieName = "rollrock_session"
const sessionLifetime = 8 * time.Hour
const maximumJSONBody = 128 << 10

type ServerOptions struct {
	BootstrapCode      string
	AllowedHost        string
	Clock              func() time.Time
	PasswordIterations int
}

type authSession struct {
	UserID    string
	Epoch     uint64
	CSRF      string
	CreatedAt time.Time
	ExpiresAt time.Time
}

type localHTTPServer struct {
	engine   *Engine
	auth     *AuthStore
	assets   fs.FS
	options  ServerOptions
	mu       sync.Mutex
	sessions map[[32]byte]authSession
}

func NewHTTPServer(engine *Engine, auth *AuthStore, assets fs.FS, opts ServerOptions) (http.Handler, error) {
	if engine == nil || auth == nil || assets == nil {
		return nil, errors.New("engine, account storage and web assets are required")
	}
	host, port, err := net.SplitHostPort(opts.AllowedHost)
	if err != nil {
		return nil, errors.New("AllowedHost must be an exact loopback host and port")
	}
	ip := net.ParseIP(host)
	if !strings.EqualFold(host, "localhost") && (ip == nil || !ip.IsLoopback()) {
		return nil, errors.New("AllowedHost must be loopback")
	}
	portNumber, err := strconv.Atoi(port)
	if err != nil || portNumber < 1 || portNumber > 65535 {
		return nil, errors.New("AllowedHost has an invalid port")
	}
	if !auth.Initialized() && opts.BootstrapCode == "" {
		return nil, errors.New("an uninitialized account store requires a runtime bootstrap code")
	}
	if opts.Clock == nil {
		opts.Clock = time.Now
	}
	return &localHTTPServer{engine: engine, auth: auth, assets: assets, options: opts, sessions: make(map[[32]byte]authSession)}, nil
}

func (s *localHTTPServer) now() time.Time { return s.options.Clock().UTC() }

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}

func writeHTTPError(w http.ResponseWriter, err error) {
	detail := DomainError{Code: "unavailable", Message: "The local service is unavailable. Check local storage and retry."}
	var pointer *DomainError
	var value DomainError
	if errors.As(err, &pointer) {
		detail = *pointer
	} else if errors.As(err, &value) {
		detail = value
	}
	status := http.StatusServiceUnavailable
	switch detail.Code {
	case "validation":
		status = http.StatusBadRequest
	case "unauthorized":
		status = http.StatusUnauthorized
	case "forbidden":
		status = http.StatusForbidden
	case "not_found":
		status = http.StatusNotFound
	case "conflict":
		status = http.StatusConflict
	case "method_not_allowed":
		status = http.StatusMethodNotAllowed
	case "unsupported_media_type":
		status = http.StatusUnsupportedMediaType
	}
	writeJSON(w, status, map[string]any{"error": detail})
}

func (s *localHTTPServer) requestBoundary(r *http.Request) error {
	if !strings.EqualFold(r.Host, s.options.AllowedHost) || r.URL.IsAbs() || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return authProblem("forbidden", "Use the local application address shown by the server.")
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			return nil
		}
		return authProblem("forbidden", "A matching local Origin is required.")
	}
	parsed, err := url.Parse(origin)
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if err != nil || parsed.Scheme != scheme || !strings.EqualFold(parsed.Host, s.options.AllowedHost) || parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return authProblem("forbidden", "The request origin must match this local application.")
	}
	return nil
}

func (s *localHTTPServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
	w.Header().Set("Cache-Control", "no-store")
	if err := s.requestBoundary(r); err != nil {
		writeHTTPError(w, err)
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/api/") {
		s.serveAsset(w, r)
		return
	}
	s.serveAPI(w, r)
}

func requireMethod(w http.ResponseWriter, r *http.Request, methods ...string) bool {
	for _, method := range methods {
		if r.Method == method {
			return true
		}
	}
	w.Header().Set("Allow", strings.Join(methods, ", "))
	writeHTTPError(w, authProblem("method_not_allowed", "This endpoint does not support that HTTP method."))
	return false
}

func decodeJSON(w http.ResponseWriter, r *http.Request, destination any) error {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return authProblem("unsupported_media_type", "Send an application/json request body.")
	}
	r.Body = http.MaxBytesReader(w, r.Body, maximumJSONBody)
	data, err := io.ReadAll(r.Body)
	if err != nil || len(bytes.TrimSpace(data)) == 0 || bytes.TrimSpace(data)[0] != '{' {
		return authProblem("validation", "Send one JSON object within the request size limit.")
	}
	checker := json.NewDecoder(bytes.NewReader(data))
	checker.UseNumber()
	if err := checkJSONValue(checker, 0); err != nil {
		return authProblem("validation", "JSON must be valid and contain no duplicate fields.")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return authProblem("validation", "The JSON body is invalid, too large, or contains unsupported fields.")
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return authProblem("validation", "Send one JSON object per request.")
	}
	return nil
}

func checkJSONValue(decoder *json.Decoder, depth int) error {
	if depth > 64 {
		return errors.New("JSON nesting limit exceeded")
	}
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delimiter, compound := token.(json.Delim)
	if !compound {
		return nil
	}
	switch delimiter {
	case '{':
		seen := map[string]bool{}
		for decoder.More() {
			keyToken, err := decoder.Token()
			if err != nil {
				return err
			}
			key, ok := keyToken.(string)
			if !ok || seen[key] {
				return errors.New("duplicate JSON field")
			}
			seen[key] = true
			if err := checkJSONValue(decoder, depth+1); err != nil {
				return err
			}
		}
	case '[':
		for decoder.More() {
			if err := checkJSONValue(decoder, depth+1); err != nil {
				return err
			}
		}
	default:
		return errors.New("unexpected JSON delimiter")
	}
	_, err = decoder.Token()
	return err
}

func (s *localHTTPServer) currentSession(r *http.Request) (AuthUser, authSession, error) {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil || len(cookie.Value) > 128 {
		return AuthUser{}, authSession{}, authProblem("unauthorized", "Sign in to continue.")
	}
	key := sha256.Sum256([]byte(cookie.Value))
	s.mu.Lock()
	session, found := s.sessions[key]
	if found && !s.now().Before(session.ExpiresAt) {
		delete(s.sessions, key)
		found = false
	}
	s.mu.Unlock()
	if !found {
		return AuthUser{}, authSession{}, authProblem("unauthorized", "Your session has expired. Sign in again.")
	}
	user, epoch, err := s.auth.lookup(session.UserID)
	if err != nil {
		return AuthUser{}, authSession{}, err
	}
	if epoch != session.Epoch {
		s.mu.Lock()
		delete(s.sessions, key)
		s.mu.Unlock()
		return AuthUser{}, authSession{}, authProblem("unauthorized", "Your account changed. Sign in again.")
	}
	return user, session, nil
}

func (s *localHTTPServer) startSession(w http.ResponseWriter, r *http.Request, user AuthUser) (string, error) {
	token, err := secureRandomToken(32)
	if err != nil {
		return "", authProblem("unavailable", "Secure random generation is unavailable.")
	}
	csrf, err := secureRandomToken(32)
	if err != nil {
		return "", authProblem("unavailable", "Secure random generation is unavailable.")
	}
	fresh, epoch, err := s.auth.lookup(user.ID)
	if err != nil {
		return "", err
	}
	if fresh != user {
		return "", authProblem("conflict", "Account changed during sign-in. Try again.")
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if cookie, err := r.Cookie(sessionCookieName); err == nil {
		delete(s.sessions, sha256.Sum256([]byte(cookie.Value)))
	}
	for key, session := range s.sessions {
		if !now.Before(session.ExpiresAt) {
			delete(s.sessions, key)
		}
	}
	if len(s.sessions) >= 1024 {
		return "", authProblem("unavailable", "The local session limit was reached. Try again later.")
	}
	s.sessions[sha256.Sum256([]byte(token))] = authSession{UserID: user.ID, Epoch: epoch, CSRF: csrf, CreatedAt: now, ExpiresAt: now.Add(sessionLifetime)}
	http.SetCookie(w, &http.Cookie{Name: sessionCookieName, Value: token, Path: "/", HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode, MaxAge: int(sessionLifetime.Seconds()), Expires: now.Add(sessionLifetime)})
	return csrf, nil
}

func userActor(user AuthUser) Actor {
	return Actor{ID: user.ID, Role: user.Role, LocationID: user.LocationID}
}

func (s *localHTTPServer) serveAPI(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api/status":
		if requireMethod(w, r, http.MethodGet) {
			s.status(w, r)
		}
		return
	case "/api/health":
		if requireMethod(w, r, http.MethodGet) {
			view, err := s.engine.View(Actor{ID: "local-health", Role: "admin"})
			if err != nil {
				writeHTTPError(w, err)
			} else {
				writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "revision": view.Revision})
			}
		}
		return
	case "/api/setup", "/api/login":
		if requireMethod(w, r, http.MethodPost) {
			s.signIn(w, r)
		}
		return
	}
	user, session, err := s.currentSession(r)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && !equalSecret(r.Header.Get("X-CSRF-Token"), session.CSRF) {
		writeHTTPError(w, authProblem("forbidden", "A valid session CSRF token is required. Refresh the application."))
		return
	}
	switch r.URL.Path {
	case "/api/logout":
		if requireMethod(w, r, http.MethodPost) {
			var body struct{}
			if err := decodeJSON(w, r, &body); err != nil {
				writeHTTPError(w, err)
				return
			}
			cookie, _ := r.Cookie(sessionCookieName)
			s.mu.Lock()
			delete(s.sessions, sha256.Sum256([]byte(cookie.Value)))
			s.mu.Unlock()
			http.SetCookie(w, &http.Cookie{Name: sessionCookieName, Value: "", Path: "/", HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode, MaxAge: -1, Expires: time.Unix(1, 0)})
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		}
	case "/api/state":
		if requireMethod(w, r, http.MethodGet) {
			view, err := s.engine.View(userActor(user))
			if err != nil {
				writeHTTPError(w, err)
			} else {
				writeJSON(w, http.StatusOK, view)
			}
		}
	case "/api/commands":
		if requireMethod(w, r, http.MethodPost) {
			var command Command
			if err := decodeJSON(w, r, &command); err != nil {
				writeHTTPError(w, err)
				return
			}
			result, err := s.engine.Execute(userActor(user), command)
			if err != nil {
				writeHTTPError(w, err)
			} else {
				writeJSON(w, http.StatusOK, result)
			}
		}
	case "/api/export":
		if requireMethod(w, r, http.MethodGet) {
			s.export(w, r, user)
		}
	case "/api/users":
		if requireMethod(w, r, http.MethodGet, http.MethodPost) {
			s.users(w, r, user)
		}
	default:
		if strings.HasPrefix(r.URL.Path, "/api/users/") && !strings.Contains(strings.TrimPrefix(r.URL.Path, "/api/users/"), "/") {
			if requireMethod(w, r, http.MethodPatch) {
				s.updateUser(w, r, user)
			}
		} else {
			writeHTTPError(w, authProblem("not_found", "Endpoint not found."))
		}
	}
}

func (s *localHTTPServer) status(w http.ResponseWriter, r *http.Request) {
	response := map[string]any{"initialized": s.auth.Initialized(), "authenticated": false}
	user, session, err := s.currentSession(r)
	if err == nil {
		view, viewErr := s.engine.View(userActor(user))
		if viewErr != nil {
			writeHTTPError(w, viewErr)
			return
		}
		response["authenticated"], response["user"], response["csrfToken"], response["revision"] = true, user, session.CSRF, view.Revision
	} else {
		var detail DomainError
		if errors.As(err, &detail) && detail.Code == "unavailable" {
			writeHTTPError(w, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *localHTTPServer) signIn(w http.ResponseWriter, r *http.Request) {
	var user AuthUser
	var err error
	if r.URL.Path == "/api/setup" {
		var body struct {
			Code          string `json:"code"`
			Password      string `json:"password"`
			BootstrapCode string `json:"bootstrapCode"`
		}
		if err = decodeJSON(w, r, &body); err == nil {
			if s.auth.Initialized() {
				err = authProblem("conflict", "This project already has an administrator.")
			} else if !equalSecret(body.BootstrapCode, s.options.BootstrapCode) {
				err = authProblem("forbidden", "The one-use setup code is invalid.")
			} else {
				user, err = s.auth.bootstrap(body.Code, body.Password, s.now())
			}
		}
	} else {
		var body struct {
			Code     string `json:"code"`
			Password string `json:"password"`
		}
		if err = decodeJSON(w, r, &body); err == nil {
			user, err = s.auth.authenticate(body.Code, body.Password, s.now())
		}
	}
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	csrf, err := s.startSession(w, r, user)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": user, "csrfToken": csrf})
}

func (s *localHTTPServer) validateLocation(user AuthUser, role, location string) error {
	if !validRole(role) || (role != "cashier" && role != "viewer" && location != "") {
		return authProblem("validation", "Choose a valid role and location scope.")
	}
	if location == "" {
		if role == "cashier" {
			return authProblem("validation", "A cashier requires an active store.")
		}
		return nil
	}
	view, err := s.engine.View(userActor(user))
	if err != nil {
		return err
	}
	for _, entry := range view.Locations {
		if entry.ID == location && entry.Active && (role != "cashier" || entry.Kind == "store") {
			return nil
		}
	}
	return authProblem("validation", "Select an active location; cashiers must use a store.")
}

func (s *localHTTPServer) users(w http.ResponseWriter, r *http.Request, actor AuthUser) {
	if actor.Role != "admin" {
		writeHTTPError(w, authProblem("forbidden", "Administrator access is required."))
		return
	}
	if r.Method == http.MethodGet {
		users, audit, err := s.auth.list(actor.ID)
		if err != nil {
			writeHTTPError(w, err)
		} else {
			writeJSON(w, http.StatusOK, map[string]any{"users": users, "audit": audit})
		}
		return
	}
	var body struct {
		Code       string `json:"code"`
		Password   string `json:"password"`
		Role       string `json:"role"`
		LocationID string `json:"locationId"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeHTTPError(w, err)
		return
	}
	if err := s.validateLocation(actor, body.Role, body.LocationID); err != nil {
		writeHTTPError(w, err)
		return
	}
	user, err := s.auth.create(actor.ID, body.Code, body.Password, body.Role, body.LocationID, s.now())
	if err != nil {
		writeHTTPError(w, err)
	} else {
		writeJSON(w, http.StatusCreated, map[string]any{"user": user})
	}
}

func (s *localHTTPServer) updateUser(w http.ResponseWriter, r *http.Request, actor AuthUser) {
	if actor.Role != "admin" {
		writeHTTPError(w, authProblem("forbidden", "Administrator access is required."))
		return
	}
	var body struct {
		Role       string  `json:"role"`
		LocationID string  `json:"locationId"`
		Enabled    *bool   `json:"enabled"`
		Password   *string `json:"password"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeHTTPError(w, err)
		return
	}
	if body.Enabled == nil {
		writeHTTPError(w, authProblem("validation", "Specify whether the account is enabled."))
		return
	}
	if err := s.validateLocation(actor, body.Role, body.LocationID); err != nil {
		writeHTTPError(w, err)
		return
	}
	user, err := s.auth.update(actor.ID, strings.TrimPrefix(r.URL.Path, "/api/users/"), body.Role, body.LocationID, *body.Enabled, body.Password, s.now())
	if err != nil {
		writeHTTPError(w, err)
	} else {
		writeJSON(w, http.StatusOK, map[string]any{"user": user})
	}
}

func safeCSVCell(cell string) string {
	// Integer report values, including negative movement deltas, stay numeric.
	if _, err := strconv.ParseInt(cell, 10, 64); err == nil {
		return cell
	}
	trimmed := strings.TrimLeft(cell, " \t\r\n\v\f")
	if trimmed != "" && strings.ContainsRune("=+-@", rune(trimmed[0])) {
		return "'" + cell
	}
	if strings.HasPrefix(cell, "\t") || strings.HasPrefix(cell, "\r") || strings.HasPrefix(cell, "\n") {
		return "'" + cell
	}
	return cell
}

func (s *localHTTPServer) export(w http.ResponseWriter, r *http.Request, user AuthUser) {
	name := r.URL.Query().Get("report")
	switch name {
	case "stock", "sales", "purchases", "movements", "audit":
	default:
		writeHTTPError(w, authProblem("validation", "Choose a supported report."))
		return
	}
	headers, rows, err := s.engine.Report(userActor(user), name)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="rollrock-%s.csv"`, name))
	writer := csv.NewWriter(w)
	all := append([][]string{headers}, rows...)
	for _, row := range all {
		clean := make([]string, len(row))
		for i, cell := range row {
			clean[i] = safeCSVCell(cell)
		}
		if writer.Write(clean) != nil {
			return
		}
	}
	writer.Flush()
}

func (s *localHTTPServer) serveAsset(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet, http.MethodHead) {
		return
	}
	for _, segment := range strings.Split(r.URL.Path, "/") {
		if strings.HasPrefix(segment, ".") || strings.Contains(segment, "\\") || strings.ContainsRune(segment, 0) {
			writeHTTPError(w, authProblem("not_found", "Asset not found."))
			return
		}
	}
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if name == "" || name == "." {
		name = "index.html"
	}
	if !fs.ValidPath(name) || strings.HasPrefix(name, ".") {
		writeHTTPError(w, authProblem("not_found", "Asset not found."))
		return
	}
	data, err := fs.ReadFile(s.assets, name)
	if err != nil && !strings.Contains(path.Base(name), ".") {
		name = "index.html"
		data, err = fs.ReadFile(s.assets, name)
	}
	if err != nil {
		writeHTTPError(w, authProblem("not_found", "Asset not found."))
		return
	}
	contentType := mime.TypeByExtension(path.Ext(name))
	if contentType == "" {
		contentType = http.DetectContentType(data)
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	if r.Method == http.MethodGet {
		w.Write(data)
	}
}
