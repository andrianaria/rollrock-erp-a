package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

type httpTestClient struct {
	t        *testing.T
	handler  http.Handler
	cookie   *http.Cookie
	csrf     string
	password string
	user     AuthUser
}

func httpTestRequestID(t *testing.T) string {
	t.Helper()
	return "req-" + authTestSecret(t)
}

func newHTTPTestServer(t *testing.T) (*httpTestClient, *AuthStore, *Engine, *time.Time, string) {
	t.Helper()
	store := authTestStore(t)
	engine := NewMemoryEngine()
	t.Cleanup(func() { engine.Close() })
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	bootstrap := authTestSecret(t)
	assets := fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("<!doctype html><title>Roll&Rock</title>")}, "app.js": &fstest.MapFile{Data: []byte("'use strict';")}}
	handler, err := NewHTTPServer(engine, store, assets, ServerOptions{BootstrapCode: bootstrap, AllowedHost: "127.0.0.1:8080", Clock: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	return &httpTestClient{t: t, handler: handler, password: authTestSecret(t)}, store, engine, &now, bootstrap
}

func (client *httpTestClient) request(method, endpoint string, body any) *httptest.ResponseRecorder {
	client.t.Helper()
	var data []byte
	var err error
	if body != nil {
		data, err = json.Marshal(body)
		if err != nil {
			client.t.Fatal(err)
		}
	}
	r := httptest.NewRequest(method, endpoint, bytes.NewReader(data))
	r.Host = "127.0.0.1:8080"
	if method != http.MethodGet && method != http.MethodHead {
		r.Header.Set("Origin", "http://127.0.0.1:8080")
		r.Header.Set("Content-Type", "application/json")
	}
	if client.cookie != nil {
		r.AddCookie(client.cookie)
	}
	if client.csrf != "" {
		r.Header.Set("X-CSRF-Token", client.csrf)
	}
	w := httptest.NewRecorder()
	client.handler.ServeHTTP(w, r)
	return w
}

func (client *httpTestClient) acceptSignIn(w *httptest.ResponseRecorder) {
	client.t.Helper()
	if w.Code != http.StatusOK {
		client.t.Fatalf("sign-in status %d: %s", w.Code, w.Body.String())
	}
	var response struct {
		User AuthUser `json:"user"`
		CSRF string   `json:"csrfToken"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		client.t.Fatal(err)
	}
	client.user, client.csrf = response.User, response.CSRF
	for _, cookie := range w.Result().Cookies() {
		if cookie.Name == sessionCookieName {
			client.cookie = cookie
		}
	}
	if client.cookie == nil || client.csrf == "" || !client.cookie.HttpOnly || client.cookie.SameSite != http.SameSiteStrictMode || client.cookie.Path != "/" {
		client.t.Fatal("sign-in did not issue a protected session and CSRF token")
	}
}

func (client *httpTestClient) setup(bootstrap string) {
	client.t.Helper()
	w := client.request(http.MethodPost, "/api/setup", map[string]any{"code": "owner-local", "password": client.password, "bootstrapCode": bootstrap})
	client.acceptSignIn(w)
}

func (client *httpTestClient) command(action string, payload any, expected uint64) Result {
	client.t.Helper()
	w := client.request(http.MethodPost, "/api/commands", map[string]any{"requestId": httpTestRequestID(client.t), "action": action, "expectedVersion": expected, "payload": payload})
	if w.Code != http.StatusOK {
		client.t.Fatalf("%s status %d: %s", action, w.Code, w.Body.String())
	}
	var result Result
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		client.t.Fatal(err)
	}
	return result
}

func (client *httpTestClient) state() View {
	client.t.Helper()
	w := client.request(http.MethodGet, "/api/state", nil)
	if w.Code != http.StatusOK {
		client.t.Fatalf("state status %d: %s", w.Code, w.Body.String())
	}
	var state View
	if err := json.Unmarshal(w.Body.Bytes(), &state); err != nil {
		client.t.Fatal(err)
	}
	return state
}

func TestHTTPLoopbackOriginAndCSPBoundaries(t *testing.T) {
	client, _, _, _, _ := newHTTPTestServer(t)
	for _, test := range []struct {
		name, method, host, origin, fetchSite string
	}{{"foreign-host", "GET", "foreign.invalid", "", ""}, {"foreign-origin", "POST", "127.0.0.1:8080", "https://foreign.invalid", ""}, {"missing-origin", "POST", "127.0.0.1:8080", "", ""}, {"null-origin", "POST", "127.0.0.1:8080", "null", ""}, {"origin-path", "POST", "127.0.0.1:8080", "http://127.0.0.1:8080/path", ""}, {"cross-site-fetch", "GET", "127.0.0.1:8080", "", "cross-site"}} {
		t.Run(test.name, func(t *testing.T) {
			r := httptest.NewRequest(test.method, "/api/status", strings.NewReader("{}"))
			r.Host = test.host
			r.Header.Set("Origin", test.origin)
			r.Header.Set("Sec-Fetch-Site", test.fetchSite)
			w := httptest.NewRecorder()
			client.handler.ServeHTTP(w, r)
			if w.Code != http.StatusForbidden || w.Header().Get("Access-Control-Allow-Origin") != "" {
				t.Fatal("request crossed loopback/origin boundary", w.Code)
			}
		})
	}
	w := client.request(http.MethodGet, "/", nil)
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") || !strings.Contains(w.Header().Get("Content-Security-Policy"), "script-src 'self'") || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("static response lacks local defensive policy")
	}
	for _, endpoint := range []string{"/../auth.json", "/%2e%2e/auth.json", "/.hidden", "/missing.js"} {
		if got := client.request(http.MethodGet, endpoint, nil).Code; got != http.StatusNotFound {
			t.Fatalf("unsafe/missing asset %s returned %d", endpoint, got)
		}
	}
	if got := client.request(http.MethodGet, "/app.js", nil); got.Code != 200 || !strings.Contains(got.Header().Get("Content-Type"), "javascript") {
		t.Fatal("script MIME type is incorrect")
	}
	if got := client.request(http.MethodGet, "/api/state", nil).Code; got != http.StatusUnauthorized {
		t.Fatal("anonymous business state was exposed")
	}
}

func TestHTTPSetupSessionCSRFLogoutAndExpiry(t *testing.T) {
	client, _, _, now, bootstrap := newHTTPTestServer(t)
	if got := client.request(http.MethodPost, "/api/setup", map[string]any{"code": "owner-local", "password": client.password, "bootstrapCode": authTestSecret(t)}).Code; got != http.StatusForbidden {
		t.Fatal("wrong setup code succeeded")
	}
	client.setup(bootstrap)
	firstCookie, firstCSRF := client.cookie.Value, client.csrf
	if got := client.request(http.MethodPost, "/api/setup", map[string]any{"code": "owner-other", "password": authTestSecret(t), "bootstrapCode": bootstrap}).Code; got != http.StatusConflict {
		t.Fatal("one-use bootstrap code was reused")
	}
	status := client.request(http.MethodGet, "/api/status", nil)
	if status.Code != 200 || !strings.Contains(status.Body.String(), `"authenticated":true`) || strings.Contains(status.Body.String(), "digest") || strings.Contains(status.Body.String(), client.password) {
		t.Fatal("status leaked password material or lost session")
	}
	client.csrf = ""
	if got := client.request(http.MethodPost, "/api/logout", map[string]any{}).Code; got != http.StatusForbidden {
		t.Fatal("missing CSRF token allowed a mutation")
	}
	client.csrf = authTestSecret(t)
	if got := client.request(http.MethodPost, "/api/logout", map[string]any{}).Code; got != http.StatusForbidden {
		t.Fatal("wrong CSRF token allowed a mutation")
	}
	client.csrf = firstCSRF
	if got := client.request(http.MethodPost, "/api/logout", map[string]any{}); got.Code != 200 || got.Result().Cookies()[0].MaxAge != -1 {
		t.Fatal("logout did not clear session cookie")
	}
	if got := client.request(http.MethodGet, "/api/state", nil).Code; got != http.StatusUnauthorized {
		t.Fatal("logout did not revoke the server session")
	}
	client.acceptSignIn(client.request(http.MethodPost, "/api/login", map[string]any{"code": "owner-local", "password": client.password}))
	if client.cookie.Value == firstCookie || client.csrf == firstCSRF {
		t.Fatal("session or CSRF token reused across sign-ins")
	}
	*now = now.Add(sessionLifetime + time.Second)
	if got := client.request(http.MethodGet, "/api/state", nil).Code; got != http.StatusUnauthorized {
		t.Fatal("expired session remained active")
	}
}

func TestHTTPStrictJSONAndBodyLimits(t *testing.T) {
	client, _, _, _, bootstrap := newHTTPTestServer(t)
	client.setup(bootstrap)
	for _, body := range []string{`null`, `[]`, `{} {}`, `{"code":"first","code":"second"}`, `{"unsupported":true}`, `{"payload":{"x":1,"x":2}}`, strings.Repeat(" ", maximumJSONBody+1)} {
		r := httptest.NewRequest(http.MethodPost, "/api/logout", strings.NewReader(body))
		r.Host = "127.0.0.1:8080"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", "http://127.0.0.1:8080")
		r.Header.Set("X-CSRF-Token", client.csrf)
		r.AddCookie(client.cookie)
		w := httptest.NewRecorder()
		client.handler.ServeHTTP(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("malformed/unsupported JSON accepted: status %d", w.Code)
		}
	}
	r := httptest.NewRequest(http.MethodPost, "/api/logout", strings.NewReader("{}"))
	r.Host = "127.0.0.1:8080"
	r.Header.Set("Origin", "http://127.0.0.1:8080")
	r.Header.Set("Content-Type", "text/plain")
	r.Header.Set("X-CSRF-Token", client.csrf)
	r.AddCookie(client.cookie)
	w := httptest.NewRecorder()
	client.handler.ServeHTTP(w, r)
	if w.Code != http.StatusUnsupportedMediaType {
		t.Fatal("non-JSON mutation was accepted")
	}
	commandID := httpTestRequestID(t)
	body := `{"requestId":"` + commandID + `","requestId":"` + commandID + `","action":"demo.seed","payload":{}}`
	r = httptest.NewRequest(http.MethodPost, "/api/commands", strings.NewReader(body))
	r.Host = "127.0.0.1:8080"
	r.Header.Set("Origin", "http://127.0.0.1:8080")
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-CSRF-Token", client.csrf)
	r.AddCookie(client.cookie)
	w = httptest.NewRecorder()
	client.handler.ServeHTTP(w, r)
	if w.Code != 400 || client.state().Revision != 0 {
		t.Fatal("duplicate valid command field was accepted or changed business state")
	}
}

func TestHTTPRoleScopeAccountChangesAndCSV(t *testing.T) {
	owner, _, _, _, bootstrap := newHTTPTestServer(t)
	owner.setup(bootstrap)
	storeOne := owner.command("location.create", map[string]any{"code": "STORE-A", "name": "Store A", "kind": "store"}, 0).EntityID
	storeTwo := owner.command("location.create", map[string]any{"code": "STORE-B", "name": "Store B", "kind": "store"}, 0).EntityID
	product := owner.command("product.create", map[string]any{"sku": "ITEM-A", "name": "=DEMO()", "unit": "unit", "price": 1200, "cost": 400, "reorderPoint": 2}, 0).EntityID
	owner.command("stock.adjust", map[string]any{"locationId": storeOne, "productId": product, "quantity": 20, "reason": "Opening count"}, 0)
	owner.command("stock.adjust", map[string]any{"locationId": storeTwo, "productId": product, "quantity": 10, "reason": "Opening count"}, 0)
	cashierPassword := authTestSecret(t)
	if got := owner.request(http.MethodPost, "/api/users", map[string]any{"code": "cashier-local", "password": cashierPassword, "role": "cashier", "locationId": "missing-store"}).Code; got != 400 {
		t.Fatal("cashier accepted a nonexistent store")
	}
	created := owner.request(http.MethodPost, "/api/users", map[string]any{"code": "cashier-local", "password": cashierPassword, "role": "cashier", "locationId": storeOne})
	if created.Code != http.StatusCreated {
		t.Fatalf("cashier creation failed: %s", created.Body.String())
	}
	cashier := &httpTestClient{t: t, handler: owner.handler, password: cashierPassword}
	cashier.acceptSignIn(cashier.request(http.MethodPost, "/api/login", map[string]any{"code": "cashier-local", "password": cashierPassword}))
	if got := cashier.request(http.MethodGet, "/api/users", nil).Code; got != 403 {
		t.Fatal("cashier accessed account administration")
	}
	if got := cashier.request(http.MethodPost, "/api/commands", map[string]any{"requestId": httpTestRequestID(t), "action": "stock.adjust", "payload": map[string]any{"locationId": storeOne, "productId": product, "quantity": 1, "reason": "Count"}}); got.Code != 403 {
		t.Fatalf("cashier inventory-adjust permission: expected403, got%d: %s", got.Code, got.Body.String())
	}
	if got := cashier.request(http.MethodPost, "/api/commands", map[string]any{"requestId": httpTestRequestID(t), "action": "sale.post", "payload": map[string]any{"locationId": storeTwo, "paymentMethod": "cash", "lines": []map[string]any{{"productId": product, "quantity": 1, "unitDiscount": 0}}}}); got.Code != 403 {
		t.Fatalf("cashier cross-store sale permission: expected403, got%d: %s", got.Code, got.Body.String())
	}
	cashier.command("sale.post", map[string]any{"locationId": storeOne, "paymentMethod": "cash", "lines": []map[string]any{{"productId": product, "quantity": 2, "unitDiscount": 0}}}, 0)
	view := cashier.state()
	if len(view.Locations) != 1 || view.Locations[0].ID != storeOne || len(view.Sales) != 1 || view.Sales[0].LocationID != storeOne {
		t.Fatal("cashier state crossed store scope")
	}
	if len(view.Purchases) != 0 || view.Summary.PurchaseTotal != 0 || view.Summary.StockValue != 0 {
		t.Fatal("cashier state exposed purchase costs")
	}
	if got := cashier.request(http.MethodGet, "/api/export?report=purchases", nil).Code; got != 403 {
		t.Fatal("cashier exported purchases")
	}
	exported := owner.request(http.MethodGet, "/api/export?report=stock", nil)
	if exported.Code != 200 || !strings.HasPrefix(exported.Header().Get("Content-Type"), "text/csv") {
		t.Fatal("stock export failed")
	}
	rows, err := csv.NewReader(strings.NewReader(exported.Body.String())).ReadAll()
	if err != nil || len(rows) < 2 {
		t.Fatal("CSV is unreadable", err)
	}
	if strings.Contains(exported.Body.String(), ",=DEMO()") {
		t.Fatal("CSV formula cell was not escaped")
	}
	updated := owner.request(http.MethodPatch, "/api/users/"+cashier.user.ID, map[string]any{"role": "viewer", "locationId": storeOne, "enabled": true})
	if updated.Code != 200 {
		t.Fatalf("account update failed: %s", updated.Body.String())
	}
	if got := cashier.request(http.MethodGet, "/api/state", nil).Code; got != 401 {
		t.Fatal("role change did not invalidate an existing session")
	}
	cashier.acceptSignIn(cashier.request(http.MethodPost, "/api/login", map[string]any{"code": "cashier-local", "password": cashierPassword}))
	if cashier.user.Role != "viewer" {
		t.Fatal("sign-in did not load the fresh role")
	}
	if got := cashier.request(http.MethodPost, "/api/commands", map[string]any{"requestId": httpTestRequestID(t), "action": "demo.seed", "payload": map[string]any{}}); got.Code != 403 {
		t.Fatalf("viewer mutation permission: expected403, got%d: %s", got.Code, got.Body.String())
	}
	if got := owner.request(http.MethodPatch, "/api/users/"+owner.user.ID, map[string]any{"role": "viewer", "locationId": "", "enabled": true}).Code; got != 409 {
		t.Fatal("HTTP allowed last-admin demotion")
	}
	if got := owner.request(http.MethodPatch, "/api/users/"+cashier.user.ID, map[string]any{"role": "viewer", "locationId": storeOne, "enabled": false}).Code; got != 200 {
		t.Fatal("account disable failed")
	}
	if got := cashier.request(http.MethodGet, "/api/state", nil).Code; got != 401 {
		t.Fatal("disabled account retained a session")
	}
}

func TestHTTPCSVInjectionAndIntegerPreservation(t *testing.T) {
	for _, text := range []string{"=SUM(1,2)", "+SUM(1,2)", "-SUM(1,2)", "@SUM(1,2)", " \t=SUM(1,2)", "\ttext", "\rtext", "\ntext"} {
		if escaped := safeCSVCell(text); !strings.HasPrefix(escaped, "'") {
			t.Fatal("formula/control prefix was not protected")
		}
	}
	for _, text := range []string{"0", "-17", strconv.FormatInt(math.MaxInt64, 10), "Ordinary label"} {
		if safeCSVCell(text) != text {
			t.Fatal("safe integer/text value was modified")
		}
	}
}

func TestHTTPCommandIDsAcceptURLSafeRandomSuffixesAndReplay(t *testing.T) {
	client, _, _, _, bootstrap := newHTTPTestServer(t)
	client.setup(bootstrap)
	for index, prefix := range []string{"-", "_"} {
		command := map[string]any{
			"requestId": "req-" + prefix + authTestSecret(t),
			"action":    "location.create",
			"payload":   map[string]any{"code": "SITE-" + strconv.Itoa(index), "name": "Test store", "kind": "store"},
		}
		first := client.request(http.MethodPost, "/api/commands", command)
		if first.Code != http.StatusOK {
			t.Fatalf("URL-safe random suffix rejected: %d %s", first.Code, first.Body.String())
		}
		replayed := client.request(http.MethodPost, "/api/commands", command)
		var result Result
		if err := json.Unmarshal(replayed.Body.Bytes(), &result); err != nil || replayed.Code != http.StatusOK || !result.Replay {
			t.Fatal("valid stable command ID did not preserve idempotent replay", err)
		}
	}
}

func TestHTTPRestartDropsSessionsAndConstructorRejectsNonLoopback(t *testing.T) {
	client, store, engine, _, bootstrap := newHTTPTestServer(t)
	client.setup(bootstrap)
	assets := fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("<!doctype html>")}}
	for _, host := range []string{"0.0.0.0:8080", "192.0.2.1:8080", "foreign.invalid:8080", "127.0.0.1", "127.0.0.1:0"} {
		if _, err := NewHTTPServer(engine, store, assets, ServerOptions{AllowedHost: host}); err == nil {
			t.Fatalf("non-loopback/invalid host accepted: %s", host)
		}
	}
	restarted, err := NewHTTPServer(engine, store, assets, ServerOptions{AllowedHost: "127.0.0.1:8080"})
	if err != nil {
		t.Fatal("initialized restart must not need bootstrap code", err)
	}
	client.handler = restarted
	if got := client.request(http.MethodGet, "/api/state", nil).Code; got != 401 {
		t.Fatal("session survived a server restart")
	}
	w := client.request(http.MethodGet, "/api/health", nil)
	if w.Code != 200 {
		t.Fatal("local health failed")
	}
	_, err = io.ReadAll(w.Result().Body)
	if err != nil {
		t.Fatal(err)
	}
}
