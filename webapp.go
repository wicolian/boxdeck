package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// An additional loopback listener keeps native clients, TV and the original API independent.
func (a *app) webListener() (net.Listener, http.Handler, error) {
	dir := os.Getenv("BOXDECK_APP_DIR")
	if dir == "" {
		return nil, nil, nil
	}
	origin, err := url.Parse(os.Getenv("BOXDECK_APP_ORIGIN"))
	if err != nil || origin.Hostname() == "" || origin.User != nil || origin.String() != origin.Scheme+"://"+origin.Host || !(origin.Scheme == "https" || origin.Scheme == "http" && (origin.Hostname() == "127.0.0.1" || origin.Hostname() == "localhost")) {
		return nil, nil, errors.New("set BOXDECK_APP_ORIGIN to the exact HTTPS origin, or HTTP on localhost")
	}
	if !filepath.IsAbs(dir) {
		return nil, nil, errors.New("BOXDECK_APP_DIR must be an absolute build directory")
	}
	if stat, err := os.Stat(filepath.Join(dir, "index.html")); err != nil || !stat.Mode().IsRegular() {
		return nil, nil, errors.New("missing app index.html")
	}
	port := os.Getenv("BOXDECK_T3_PORT")
	if port == "" {
		port = "3773"
	}
	backend := &url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", port)}
	listen := os.Getenv("BOXDECK_APP_PORT")
	if listen == "" {
		listen = "8110"
	}
	l, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", listen))
	if err != nil {
		return nil, nil, err
	}
	return l, webHandler(dir, origin, backend, a), nil
}

// Only webHandler can grant this identity, after a fresh upstream session check.
type webSession struct{}

func webSessionID(r *http.Request) string {
	id, _ := r.Context().Value(webSession{}).(string)
	return id
}

func webHandler(dir string, origin, backend *url.URL, deck http.Handler) http.Handler {
	transport := &http.Transport{MaxIdleConnsPerHost: 16, IdleConnTimeout: 90 * time.Second}
	client := &http.Client{Transport: transport, Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	proxy := &httputil.ReverseProxy{Transport: transport, Rewrite: func(pr *httputil.ProxyRequest) {
		pr.SetURL(backend)
		pr.Out.Host = origin.Host
		for key := range pr.Out.Header {
			name := strings.ToLower(key)
			if strings.HasPrefix(name, "x-forwarded-") || strings.HasPrefix(name, "tailscale-") || strings.HasPrefix(name, "cf-") || name == "x-real-ip" || name == "forwarded" {
				pr.Out.Header.Del(key)
			}
		}
		pr.SetXForwarded()
		pr.Out.Header.Set("X-Forwarded-Proto", origin.Scheme)
		pr.Out.Header.Set("X-Forwarded-Host", origin.Host)
	}}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		if r.Host != origin.Host || r.URL.IsAbs() {
			http.Error(w, "Wrong host", 421)
			return
		}
		upgrade := r.Header.Get("Upgrade") != ""
		read := r.Method == "GET" || r.Method == "HEAD"
		origins := r.Header.Values("Origin")
		if len(origins) > 1 || (len(origins) > 0 && origins[0] != origin.String()) || (upgrade || !read) && len(origins) != 1 {
			http.Error(w, "Wrong origin", 403)
			return
		}
		p := r.URL.Path
		if strings.ContainsAny(p, "\\\x00") || path.Clean(p) != strings.TrimSuffix(p, "/") && p != "/" {
			http.NotFound(w, r)
			return
		}
		// Run the display gate before forwarding or replacing request credentials.
		if hasDisplayCookie(r) || p == "/tv" || strings.HasPrefix(p, "/tv/") {
			deck.ServeHTTP(w, r)
			return
		}
		for _, prefix := range []string{"/api", "/ws", "/.well-known", "/oauth", "/mcp"} {
			if p == prefix || strings.HasPrefix(p, prefix+"/") {
				proxy.ServeHTTP(w, r)
				return
			}
		}
		if upgrade {
			http.Error(w, "Upgrade not supported", 403)
			return
		}
		if strings.HasPrefix(p, "/boxdeck/") {
			w.Header().Set("Cache-Control", "no-store")
			route := strings.TrimPrefix(p, "/boxdeck")
			if !webAPI(route, r.Method) {
				http.NotFound(w, r)
				return
			}
			if len(r.Header.Values("Authorization")) > 1 || r.Header.Get("Authorization") != "" ||
				(r.Header.Get("Sec-Fetch-Site") != "" && r.Header.Get("Sec-Fetch-Site") != "same-origin") {
				http.Error(w, "Browser session required", 403)
				return
			}
			if _, err := r.Cookie("boxdeck_tv"); err == nil {
				http.Error(w, "Browser session required", http.StatusUnauthorized)
				return
			}
			id, status := checkWebSession(client, backend, origin, r)
			if status != 200 {
				http.Error(w, http.StatusText(status), status)
				return
			}
			if !read && os.Getenv("BOXDECK_DEMO") == "1" && !strings.HasPrefix(route, "/api/jarvis/") {
				http.Error(w, "Machine actions are disabled in demo mode", 403)
				return
			}
			local := r.Clone(context.WithValue(r.Context(), webSession{}, id))
			if route == "/api/proc/kill" {
				// The legacy API accepts a bare PID. The web client must always identify the process instance.
				raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
				var stop struct {
					PID    int    `json:"pid"`
					Start  uint64 `json:"startTicks"`
					Signal string `json:"signal"`
				}
				decoder := json.NewDecoder(bytes.NewReader(raw))
				decoder.DisallowUnknownFields()
				if err != nil || decoder.Decode(&stop) != nil || stop.Start == 0 || killGuard(stop.PID, os.Getpid()) != nil || decoder.Decode(new(any)) != io.EOF {
					http.Error(w, "Select a current local process", 400)
					return
				}
				local.Body = io.NopCloser(bytes.NewReader(raw))
			}
			local.URL.Path = route
			local.URL.RawPath = ""
			local.RequestURI = local.URL.RequestURI()
			local.Header = make(http.Header)
			for _, key := range []string{"Content-Type", "Accept", "Accept-Encoding", "Origin", "X-Jarvis-Device", "X-Jarvis-Stream", "X-Jarvis-Offset", "If-None-Match"} {
				if v := r.Header.Get(key); v != "" {
					local.Header.Set(key, v)
				}
			}
			deck.ServeHTTP(w, local)
			return
		}
		if !read {
			http.Error(w, "Method not allowed", 405)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		name := "index.html"
		if strings.HasPrefix(p, "/assets/") || strings.HasPrefix(p, "/mind/") && p != "/mind/" || strings.HasPrefix(p, "/icons/") || strings.Contains(path.Base(p), ".") && strings.Count(p, "/") == 1 {
			name = strings.TrimPrefix(p, "/")
			if strings.HasSuffix(name, ".map") {
				http.NotFound(w, r)
				return
			}
		}
		// Open the current build anew on each request so an atomic symlink swap is visible.
		root, err := os.OpenRoot(dir)
		if err != nil {
			http.Error(w, "App unavailable", 503)
			return
		}
		defer root.Close()
		f, err := root.Open(filepath.FromSlash(name))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			http.NotFound(w, r)
			return
		}
		http.ServeContent(w, r, name, info.ModTime(), f)
	})
}

func webAPI(p, method string) bool {
	if rest, ok := strings.CutPrefix(p, reviewsPath+"/"); ok {
		if rest == "order" {
			return method == http.MethodPost
		}
		id, action, nested := strings.Cut(rest, "/")
		if !reviewLeaf.MatchString(id) {
			return false
		}
		if !nested {
			return method == http.MethodGet
		}
		return method == http.MethodPost && slices.Contains([]string{"approve", "skip", "resume", "next"}, action)
	}
	if rest, ok := strings.CutPrefix(p, "/api/apps/"); ok {
		if rest == "reload" {
			return method == http.MethodPost
		}
		id, action, _ := strings.Cut(rest, "/")
		if id == "" {
			return false
		}
		if action == "log" {
			return method == http.MethodGet
		}
		return method == http.MethodPost && slices.Contains([]string{"start", "stop", "restart"}, action)
	}
	switch method {
	case http.MethodGet:
		switch p {
		case reviewsPath, cleanupPrefix + "preview", cleanupPrefix + "history", cleanupPrefix + "auto",
			"/api/mind", machinePath, "/api/mind/live", "/api/mind/thread", "/api/limits",
			"/api/events", "/api/history", "/api/cost", "/api/ontology/search", "/api/boxes",
			"/api/ui/procs", "/api/ports", "/api/docker", "/api/net", "/api/net/peers",
			"/api/apps", "/api/jarvis/devices":
			return true
		}
		for _, prefix := range []string{machinePath + "/", "/api/jarvis/say/"} {
			if id, ok := strings.CutPrefix(p, prefix); ok {
				return id != "" && !strings.Contains(id, "/")
			}
		}
	case http.MethodPut:
		return p == cleanupPrefix+"auto"
	case http.MethodPost:
		switch p {
		case cleanupPrefix + "run", "/api/jarvis/listen", "/api/jarvis/ask", "/api/jarvis/confirm",
			"/api/jarvis/devices", "/api/proc/kill":
			return true
		}
	}
	return false
}

// Match the entire standard client grant. A legacy scopes list, bearer or partial grant is insufficient.
func checkWebSession(client *http.Client, backend, origin *url.URL, r *http.Request) (string, int) {
	cookie := r.Header.Get("Cookie")
	if cookie == "" {
		return "", 401
	}
	req, err := http.NewRequestWithContext(r.Context(), "GET", backend.String()+"/api/auth/session", nil)
	if err != nil {
		return "", 503
	}
	req.Host = origin.Host
	req.Header.Set("Cookie", cookie)
	req.Header.Set("X-Forwarded-Proto", origin.Scheme)
	req.Header.Set("X-Forwarded-Host", origin.Host)
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	req.Header.Set("X-Forwarded-For", ip)
	res, err := client.Do(req)
	if err != nil {
		return "", 503
	}
	defer res.Body.Close()
	var session struct {
		Authenticated            bool
		SessionMethod, SessionID string
		Permissions              []string
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 32768)).Decode(&session) != nil {
		return "", 503
	}
	if !session.Authenticated {
		return "", 401
	}
	if session.SessionMethod != "browser-session-cookie" || session.SessionID == "" {
		return "", 403
	}
	for _, permission := range []string{"orchestration:read", "orchestration:operate", "settings:write", "providers:manage", "environment:maintain", "preview:operate", "diagnostics:read", "terminal:read", "terminal:operate", "source-control:write", "filesystem:read", "filesystem:write", "relay:read", "access:read", "access:write", "relay:write"} {
		if !slices.Contains(session.Permissions, permission) {
			return "", 403
		}
	}
	return session.SessionID, 200
}
