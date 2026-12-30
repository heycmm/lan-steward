package main

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"regexp"
	"time"
)

// The console can be deployed independently of the gateway.
var buildRevision = "$Format:%H$"
var commitID = regexp.MustCompile(`^[0-9a-f]{40}$`)

type runtimeVersion struct {
	ConsoleRevision string `json:"console_revision"`
	GatewayRevision string `json:"gateway_revision"`
	GatewayStatus   string `json:"gateway_status"`
	ServerTime      int64  `json:"server_time,omitempty"`
	SampleAge       *int64 `json:"sample_age_seconds,omitempty"`
}

// A missing or older gateway must not hide the running console's identity.
// Only forward the fixed schema, never an error body or other gateway data.
func (s *consoleServer) version(w http.ResponseWriter, r *http.Request) {
	info := s.gatewayVersion(r)
	if commitID.MatchString(buildRevision) {
		info.ConsoleRevision = buildRevision
	}
	authJSON(w, http.StatusOK, info)
}

func (s *consoleServer) gatewayVersion(r *http.Request) runtimeVersion {
	unavailable := runtimeVersion{GatewayStatus: "unavailable"}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	res, err := s.transport.RoundTrip(s.internalRequest(r.WithContext(ctx), nil))
	if err != nil {
		return unavailable
	}
	defer res.Body.Close()
	// Older gateways have a POST /api/{method} wildcard and answer GET with 405.
	if res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusMethodNotAllowed {
		return runtimeVersion{GatewayStatus: "unsupported"}
	}
	kind, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if res.StatusCode != http.StatusOK || kind != "application/json" {
		return unavailable
	}
	const limit = 1024
	body, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	var info runtimeVersion
	if err != nil || len(body) > limit || json.Unmarshal(body, &info) != nil ||
		info.GatewayRevision != "" && !commitID.MatchString(info.GatewayRevision) ||
		info.ServerTime < 0 || info.ServerTime > 253402300799 ||
		info.SampleAge != nil && *info.SampleAge < 0 {
		return unavailable
	}
	info.ConsoleRevision = ""
	switch info.GatewayStatus {
	case "healthy", "unhealthy", "standby", "unmetered", "preview":
		return info
	}
	return unavailable
}
