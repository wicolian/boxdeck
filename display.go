package main

import (
	"net/http"
	"strings"
)

const displayCookie = "boxdeck_display"

func hasDisplayCookie(r *http.Request) bool {
	_, err := r.Cookie(displayCookie)
	return err == nil
}

func displayProvider(account string) string {
	switch {
	case strings.HasPrefix(strings.ToLower(account), "claude"):
		return "Claude"
	case strings.HasPrefix(strings.ToLower(account), "codex"):
		return "Codex"
	default:
		return "Agent"
	}
}
