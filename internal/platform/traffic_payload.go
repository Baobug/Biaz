package platform

import (
	"strings"

	"baiz/internal/traffic"
)

func trafficPayloadKind(x traffic.Exchange) string {
	if x.Source == "device_packet" {
		return "raw_packet"
	}
	if x.Source == "device_hook" {
		return "hook_observation"
	}
	if x.State == "opaque" {
		return "tls_ciphertext"
	}
	parsed := (x.Scheme == "http" || x.Scheme == "https") && x.Method != "CONNECT" && x.Method != "TCP" && x.Method != "PACKET" && strings.HasPrefix(x.Request.Protocol, "HTTP/")
	if parsed && x.State == "completed" {
		return "http_plaintext"
	}
	if parsed {
		return "http_incomplete"
	}
	if x.State == "failed" || x.State == "interrupted" || x.State == "decryption_pending" || x.State == "blocked" {
		return "capture_failure"
	}
	return "diagnostic"
}
func legacyPayloadKind(x TrafficEntry) string {
	if x.Source == "device_packet" {
		return "raw_packet"
	}
	if x.Source == "device_hook" {
		return "hook_observation"
	}
	if x.State == "opaque" {
		return "tls_ciphertext"
	}
	if (x.Source == "" || x.Source == "agent" || x.Source == "device") && (x.Scheme == "http" || x.Scheme == "https") && x.State == "completed" && x.Method != "CONNECT" && x.Method != "TCP" && x.Method != "PACKET" {
		return "http_plaintext"
	}
	if x.State == "failed" || x.State == "interrupted" || x.State == "blocked" || x.State == "decryption_pending" {
		return "capture_failure"
	}
	return "diagnostic"
}

// Older metadata is classified without rewriting encrypted payloads or history.
func trafficPayloadSQL() string {
	return `COALESCE(NULLIF(json_extract(metadata,'$.payload_kind'),''),CASE WHEN COALESCE(json_extract(metadata,'$.source'),'agent') IN ('device_packet','device_hook') THEN 'diagnostic' WHEN state='opaque' THEN 'tls_ciphertext' WHEN COALESCE(json_extract(metadata,'$.source'),'agent') IN ('','agent','device') AND state='completed' AND method NOT IN ('CONNECT','TCP','PACKET') AND json_extract(metadata,'$.scheme') IN ('http','https') THEN 'http_plaintext' WHEN state IN ('failed','interrupted','blocked','decryption_pending') THEN 'capture_failure' ELSE 'diagnostic' END)`
}
