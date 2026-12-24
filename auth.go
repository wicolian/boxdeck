package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const sessionAge = 30 * 24 * time.Hour

// Hash first so comparisons have fixed width, including different-length credentials.
// Both comparisons execute even when the username is wrong.
func credentialsEqual(user, password, wantUser, wantPassword string) bool {
	u, p, wu, wp := sha256.Sum256([]byte(user)), sha256.Sum256([]byte(password)), sha256.Sum256([]byte(wantUser)), sha256.Sum256([]byte(wantPassword))
	return subtle.ConstantTimeCompare(u[:], wu[:])&subtle.ConstantTimeCompare(p[:], wp[:]) == 1
}
func loadSecret(path string) ([]byte, error) {
	if b, err := os.ReadFile(path); err == nil {
		if len(b) != 32 {
			return nil, fmt.Errorf("session secret must contain 32 bytes")
		}
		if err = os.Chmod(path, 0600); err != nil {
			return nil, err
		}
		return b, nil
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if os.IsExist(err) {
		return loadSecret(path)
	}
	if err != nil {
		return nil, err
	}
	_, err = f.Write(b)
	closeErr := f.Close()
	if err != nil {
		return nil, err
	}
	return b, closeErr
}
func (a *app) sign(value string) string {
	h := hmac.New(sha256.New, a.secret)
	h.Write([]byte(value))
	return hex.EncodeToString(h.Sum(nil))
}
func (a *app) cookieValue(expiry time.Time) string {
	// QueryEscape preserves ordinary usernames and safely encodes cookie delimiters.
	value := url.QueryEscape(a.cfg.User) + "." + strconv.FormatInt(expiry.Unix(), 10)
	return value + "." + a.sign(value)
}
func (a *app) authed(r *http.Request) bool {
	if hasDisplayCookie(r) {
		return false
	}
	if u, p, ok := r.BasicAuth(); ok && credentialsEqual(u, p, a.cfg.User, a.cfg.Password) {
		return true
	}
	if a.tokenAuthed(r) {
		return true
	}
	return a.ownerCookie(r)
}

// Reject an unrecognized credential even if the same request also
// carries a valid cookie. Scoped Shortcut tokens have their own gate.
func (a *app) unknownDeckCredential(r *http.Request) bool {
	if n := len(r.Header.Values("Authorization")); n != 1 {
		return n != 0
	}
	if token, ok := bearerToken(r); ok {
		return !tokenMatches(a.cfg.Tokens, token) && !a.readOnlyBearer(r)
	}
	if user, password, ok := r.BasicAuth(); ok {
		return !credentialsEqual(user, password, a.cfg.User, a.cfg.Password)
	}
	return true
}

func (a *app) ownerCookie(r *http.Request) bool {
	if hasDisplayCookie(r) {
		return false
	}
	if id, _ := r.Context().Value(webSession{}).(string); id != "" {
		return true
	}
	c, err := r.Cookie("boxdeck")
	if err != nil {
		return false
	}
	sigAt := strings.LastIndex(c.Value, ".")
	if sigAt < 0 {
		return false
	}
	value, sig := c.Value[:sigAt], c.Value[sigAt+1:]
	expiryAt := strings.LastIndex(value, ".")
	if expiryAt < 0 {
		return false
	}
	user, err := url.QueryUnescape(value[:expiryAt])
	if err != nil {
		return false
	}
	expiry, err := strconv.ParseInt(value[expiryAt+1:], 10, 64)
	if err != nil || expiry <= time.Now().Unix() || expiry > time.Now().Add(sessionAge+time.Minute).Unix() {
		return false
	}
	got, err := hex.DecodeString(sig)
	if err != nil {
		return false
	}
	want, _ := hex.DecodeString(a.sign(value))
	return subtle.ConstantTimeCompare(got, want) == 1 && credentialsEqual(user, "", a.cfg.User, "")
}
func safeNext(next string) string {
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.ContainsAny(next, "\\\r\n") {
		return "/"
	}
	u, err := url.Parse(next)
	if err != nil || u.IsAbs() || u.Host != "" || strings.HasPrefix(u.Path, "//") || strings.ContainsAny(u.Path, "\\\r\n") || u.Path == "/login" || u.Path == "/logout" {
		return "/"
	}
	return next
}
func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return r.Header.Get("Sec-Fetch-Site") != "cross-site"
	}
	u, err := url.Parse(origin)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && strings.EqualFold(u.Host, r.Host)
}
func jsonReply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = jsonEncode(w, v)
}
func (a *app) unauthorized(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/cdp" || strings.HasPrefix(r.URL.Path, "/cdp/") {
		jsonReply(w, 401, map[string]string{"error": "Sign in to continue", "login": "/login"})
		return
	}
	http.Redirect(w, r, "/login?next="+url.QueryEscape(safeNext(r.URL.RequestURI())), 302)
}
func (a *app) login(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	nonce := rand.Text()
	w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; font-src 'self'; script-src 'nonce-"+nonce+"'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'")
	next := safeNext(r.URL.Query().Get("next"))
	message := ""
	if r.Method == http.MethodPost {
		if !sameOrigin(r) {
			http.Error(w, "Open the deck and sign in again", 403)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 8192)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "Check the form and try again", 400)
			return
		}
		next = safeNext(r.Form.Get("next"))
		if credentialsEqual(r.Form.Get("user"), r.Form.Get("password"), a.cfg.User, a.cfg.Password) {
			expiry := time.Now().Add(sessionAge)
			http.SetCookie(w, &http.Cookie{Name: "boxdeck", Value: a.cookieValue(expiry), Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: r.TLS != nil, Expires: expiry, MaxAge: int(sessionAge.Seconds())})
			http.Redirect(w, r, next, 303)
			return
		}
		message = "Check the password and try again"
		w.WriteHeader(401)
	} else if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "Use the sign-in form", 405)
		return
	}
	_ = loginTemplate.Execute(w, map[string]any{"Next": next, "Error": message, "Nonce": nonce})
}

var loginTemplate = template.Must(template.New("login").Parse(`<!doctype html>
<html lang="en">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1,interactive-widget=resizes-content">
<meta name="theme-color" content="#02050c">
<title>Sign in / boxdeck</title>
<style>
@font-face{font-family:Geist;src:url('/assets/mind/vendor/geist.woff2') format('woff2');font-weight:100 900;font-display:swap}
*{box-sizing:border-box}
html{background:#02050c;color:#eaf4ff;color-scheme:dark;font:16px/1.4 Geist,system-ui,sans-serif}
body{margin:0;min-height:100dvh;display:flex;align-items:center;padding:32px 10vw;isolation:isolate}
body:before{content:"";position:fixed;inset:0;z-index:-1;background:linear-gradient(90deg,#00040b99,transparent 74%),url('/assets/mind/vendor/signin.webp') 60% center/cover no-repeat}
.login{width:min(100%,380px)}
h1{font-size:clamp(42px,4.7vw,68px);font-weight:550;letter-spacing:-.055em;margin:0 0 36px;line-height:1.07}
label{display:block;margin:20px 0 8px;font-size:15px;font-weight:500;color:#d6e7fb}
input,button{font:inherit;width:100%;height:54px;border-radius:13px;padding:0 16px}
input{background:rgba(8,17,32,.88);color:white;border:1px solid #425878;caret-color:#a2d5ff}
input:focus,button:focus-visible{outline:2px solid #92caff;outline-offset:2px}
button{background:linear-gradient(#f3f9ff,#bddcff);color:#051021;border:0;font-weight:600;cursor:pointer;margin-top:26px}
button:hover{background:white}
button:active{background:#aad3ff}
.error{font-size:15px;margin:16px 0 0;color:#ffc27a}
.error:empty{display:none}
@media(max-width:750px){
 body{padding:32px 7vw max(10dvh,32px);align-items:flex-end;justify-content:center}
 body:before{background:linear-gradient(180deg,transparent 8%,#02050c4d 25%,#02050c 53%),url('/assets/mind/vendor/signin.webp') 79% top/auto 58% no-repeat}
 h1{font-size:44px;margin-bottom:28px}
}
@media(max-height:590px){
 body{padding-block:18px;align-items:center}
 h1{font-size:32px;margin-bottom:12px}
 label{margin:12px 0 5px}
 input,button{height:46px}
 button{margin-top:18px}
 body:before{background:linear-gradient(#02050c9c,#02050cf5),url('/assets/mind/vendor/signin.webp') center/cover}
}
</style>
<main class="login">
<h1>boxdeck</h1>
<form method="post" action="/login">
<input type="hidden" name="next" value="{{.Next}}">
<label for="user">User</label>
<input id="user" name="user" autocomplete="username" required autofocus>
<label for="password">Password</label>
<input id="password" name="password" type="password" autocomplete="current-password" required>
<p class="error" role="alert">{{.Error}}</p>
<button type="submit">Sign in</button>
</form></main>
<script nonce="{{.Nonce}}">
const submit=document.querySelector('button');
document.querySelector('form').addEventListener('submit',()=>{submit.textContent='Signing in…'});
window.addEventListener('pageshow',()=>{submit.textContent='Sign in'});
</script>
</html>`))
