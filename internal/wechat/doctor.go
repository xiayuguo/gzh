package wechat

import (
	"context"
	"errors"
	"net/url"
	"time"
)

// ProbeResult reports the status of a single read-only capability check.
type ProbeResult struct {
	Name   string `json:"name"`
	API    string `json:"api"`
	Status string `json:"status"` // "ok" | "unauthorized" | "error"
	Code   string `json:"code,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// DoctorReport summarizes credentials, egress config, and read-only API permissions.
type DoctorReport struct {
	AppID        string        `json:"appId"`
	APIBase      string        `json:"apiBase"`
	TokenRelay   bool          `json:"tokenRelay"`
	TokenOK      bool          `json:"tokenOk"`
	TokenError   string        `json:"tokenError,omitempty"`
	Capabilities []ProbeResult `json:"capabilities"`
}

// Quota calls /cgi-bin/openapi/quota/get for a specific API path (e.g. "/cgi-bin/draft/add").
func (c *Client) Quota(ctx context.Context, cgiPath string) (map[string]any, error) {
	if cgiPath == "" {
		return nil, newErr("INVALID_PARAMS", "需要指定 cgi_path，例如 /cgi-bin/draft/add。", boolPtr(true))
	}
	return c.callJSON(ctx, "/cgi-bin/openapi/quota/get", map[string]any{"cgi_path": cgiPath}, nil)
}

func classifyProbe(name, api string, err error) ProbeResult {
	if err == nil {
		return ProbeResult{Name: name, API: api, Status: "ok"}
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		status := "error"
		if apiErr.Code == "48001" {
			status = "unauthorized"
		}
		return ProbeResult{Name: name, API: api, Status: status, Code: apiErr.Code, Detail: apiErr.Message}
	}
	return ProbeResult{Name: name, API: api, Status: "error", Detail: err.Error()}
}

// Doctor runs non-destructive read-only checks against the account's credentials and permissions.
func (c *Client) Doctor(ctx context.Context) *DoctorReport {
	report := &DoctorReport{
		AppID:      c.appID,
		TokenRelay: c.tokenURL != "",
	}
	if endpoint, err := url.Parse(c.apiBase); err == nil && endpoint.Host != "" {
		origin := url.URL{Scheme: endpoint.Scheme, Host: endpoint.Host}
		report.APIBase = origin.String()
	}
	if _, err := c.token(ctx); err != nil {
		report.TokenOK = false
		report.TokenError = err.Error()
		return report
	}
	report.TokenOK = true

	yesterday := time.Now().AddDate(0, 0, -1).Format("2006-01-02")

	_, errDraft := c.List(ctx, 0, 1)
	_, errMat := c.MaterialCount(ctx)
	_, errPub := c.PublishList(ctx, 0, 1, true)
	_, errStats := c.Stats(ctx, "user-summary", yesterday, yesterday)
	_, errQuota := c.Quota(ctx, "/cgi-bin/draft/add")

	report.Capabilities = []ProbeResult{
		classifyProbe("draft", "/cgi-bin/draft/batchget", errDraft),
		classifyProbe("material", "/cgi-bin/material/get_materialcount", errMat),
		classifyProbe("publish", "/cgi-bin/freepublish/batchget", errPub),
		classifyProbe("stats", "/datacube/getusersummary", errStats),
		classifyProbe("quota", "/cgi-bin/openapi/quota/get", errQuota),
	}
	return report
}
