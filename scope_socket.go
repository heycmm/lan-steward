package main

import (
	"net"
	"net/http"
	"strings"
)

const scopeSocket = consoleSocket + ".rules"

// Only the authenticated admin proxy uses this listener. An ordinary
// loopback request cannot claim its identity with request headers.
func isScopeSocket(r *http.Request) bool {
	addr, ok := r.Context().Value(http.LocalAddrContextKey).(*net.UnixAddr)
	return ok && addr != nil && addr.Net == "unix" && addr.Name == scopeSocket
}

func restrictScopeSocket(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isScopeSocket(r) {
			id, ok := strings.CutPrefix(r.URL.Path, "/api/rule-scope/")
			if !ok || id == "" || id == "." || id == ".." || strings.Contains(id, "/") || r.Method != http.MethodGet && r.Method != http.MethodPost {
				http.NotFound(w, r)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
