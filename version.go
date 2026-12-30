package main

import "regexp"

// git archive stamps the actual source commit even without a .git directory.
// Unmarked builds must never borrow a revision from the rules or the console.
var buildRevision = "$Format:%H$"
var commitID = regexp.MustCompile(`^[0-9a-f]{40}$`)

func gatewayRevision() string {
	if commitID.MatchString(buildRevision) {
		return buildRevision
	}
	return ""
}

type runtimeVersion struct {
	GatewayRevision string `json:"gateway_revision"`
	GatewayStatus   string `json:"gateway_status"`
	ServerTime      int64  `json:"server_time"`
	SampleAge       *int64 `json:"sample_age_seconds,omitempty"`
}

// Use the same health decision as /api/quotas, including native iKuai
// confirmation. Only these aggregate fields leave the gateway.
func versionFor(q quotaView) runtimeVersion {
	v := runtimeVersion{GatewayRevision: gatewayRevision(), GatewayStatus: "unhealthy", ServerTime: q.ServerTime}
	switch {
	case q.Mode == "preview":
		v.GatewayStatus = "preview"
	case q.Standby && q.Healthy:
		v.GatewayStatus = "standby"
	case q.Healthy:
		v.GatewayStatus = "healthy"
	case q.Meter == "off" && q.Error == "" && q.LastSample == 0:
		v.GatewayStatus = "unmetered"
		for _, a := range q.Policies {
			if a.Native != nil {
				v.GatewayStatus = "unhealthy"
				break
			}
		}
	}
	if q.Mode != "preview" && q.LastSample > 0 && q.LastSample <= q.ServerTime {
		age := q.ServerTime - q.LastSample
		v.SampleAge = &age
	}
	return v
}
