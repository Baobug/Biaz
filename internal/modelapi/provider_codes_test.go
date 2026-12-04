package modelapi

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

type billingFixtureTransport struct {
	body  string
	calls int
}

func (f *billingFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	f.calls++
	return &http.Response{StatusCode: 429, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(f.body)), Request: r}, nil
}

func TestBigmodelBillingAndRateCodesHaveDifferentRetryPolicy(t *testing.T) {
	for _, test := range []struct {
		host, code, want string
		attempts         int
	}{
		{"https://open.bigmodel.cn/api/paas/v4", "1113", "billing_error", 1},
		{"https://open.bigmodel.cn/api/paas/v4", "1302", "rate_limit_exceeded", 3},
		{"https://open.bigmodel.cn/api/paas/v4", "1308", "quota_exceeded", 1},
		{"https://another-provider.invalid/v1", "1113", "rate_limit_exceeded", 3},
	} {
		t.Run(test.want+test.code+test.host, func(t *testing.T) {
			transport := &billingFixtureTransport{body: fmt.Sprintf(`{"error":{"code":%q,"message":"untrusted echoed secret"}}`, test.code)}
			_, failure := bridgeResponse(context.Background(), New(Config{BaseURL: test.host, Format: Chat, Client: &http.Client{Transport: transport}}), map[string]any{"input": "local fixture"}, "responses", "local")
			if failure == nil || failure.Code != test.want || transport.calls != test.attempts || strings.Contains(failure.Message, "untrusted") {
				t.Fatal(failure, transport.calls)
			}
			if test.want == "billing_error" && !strings.Contains(failure.Message, "欠费") {
				t.Fatal(failure)
			}
		})
	}
}
