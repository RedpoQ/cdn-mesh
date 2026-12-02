package routeragent

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"cdnmesh/internal/model"
)

// UploadProbe is the result of one deliberately invalid upload. It answers the
// question a fresh deployment actually has: does this router reach the
// controller, and does the controller accept this token?
type UploadProbe struct {
	OK      bool   `json:"ok"`
	Status  int    `json:"status,omitempty"`
	Message string `json:"message"`
}

// CheckUpload posts a measurement the controller must reject. A rejection proves
// the endpoint, the Tunnel route, and the token all work; a success means the
// controller accepted an address that is not a Cloudflare edge, which would make
// every later check meaningless.
func CheckUpload(ctx context.Context, cfg Config) UploadProbe {
	if cfg.Endpoint == "" {
		return UploadProbe{Message: "endpoint is not configured"}
	}
	tokenData, err := os.ReadFile(cfg.TokenFile)
	if err != nil {
		return UploadProbe{Message: fmt.Sprintf("cannot read token file %s: %v", cfg.TokenFile, err)}
	}
	token := strings.TrimSpace(string(tokenData))
	if token == "" {
		return UploadProbe{Message: fmt.Sprintf("token file %s is empty", cfg.TokenFile)}
	}
	vpsID := "unknown"
	if len(cfg.VPSIDs) > 0 {
		vpsID = cfg.VPSIDs[0]
	}
	requestID, err := newRequestID()
	if err != nil {
		return UploadProbe{Message: "cannot build a request id"}
	}
	probe := model.Measurement{
		NetworkID: cfg.NetworkID, VPSID: vpsID,
		// TEST-NET-1 is never a Cloudflare edge, so a working controller rejects it.
		CandidateIP: "192.0.2.1", Loss: 0, LatencyMS: 1, SpeedMbps: 1,
		ObservedAt: time.Now().UTC(), Source: "preflight", Validated: false, RequestID: requestID,
	}
	body, err := json.Marshal(probe)
	if err != nil {
		return UploadProbe{Message: "cannot encode the probe"}
	}
	timeout := 12 * time.Second
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, cfg.Endpoint, bytes.NewReader(body))
	if err != nil {
		return UploadProbe{Message: fmt.Sprintf("invalid endpoint URL: %v", err)}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{
		Transport: &http.Transport{
			Proxy:             nil,
			TLSClientConfig:   &tls.Config{MinVersion: tls.VersionTLS12},
			DisableKeepAlives: true,
		},
		Timeout: timeout,
	}
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		return UploadProbe{Message: fmt.Sprintf("cannot reach %s: %v", cfg.Endpoint, err)}
	}
	defer resp.Body.Close()
	reply, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	text := strings.TrimSpace(string(reply))
	if len(text) > 200 {
		text = text[:200]
	}
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return UploadProbe{Status: resp.StatusCode, Message: "controller accepted an invalid measurement: verify that the ingest endpoint validates candidates"}
	case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusForbidden:
		return UploadProbe{Status: resp.StatusCode, Message: fmt.Sprintf("token rejected for network %q (check the token file and the controller's upload token for this network)", cfg.NetworkID)}
	case resp.StatusCode == http.StatusBadRequest:
		return UploadProbe{OK: true, Status: resp.StatusCode, Message: "endpoint and token accepted the request and rejected the invalid candidate: " + text}
	case resp.StatusCode == http.StatusNotFound, resp.StatusCode == http.StatusBadGateway, resp.StatusCode == http.StatusServiceUnavailable:
		return UploadProbe{Status: resp.StatusCode, Message: "endpoint is not routed to the controller (check the Tunnel or reverse-proxy path)"}
	case resp.StatusCode == http.StatusConflict:
		return UploadProbe{OK: true, Status: resp.StatusCode, Message: "endpoint reached the controller (request id already seen)"}
	default:
		return UploadProbe{Status: resp.StatusCode, Message: fmt.Sprintf("unexpected status %d: %s", resp.StatusCode, text)}
	}
}
