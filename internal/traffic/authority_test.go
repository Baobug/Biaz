package traffic

import (
	"strings"
	"testing"
	"time"
)

func TestAuthorityValidationDiagnostics(t *testing.T) {
	valid, err := NewAuthority("test CA")
	if err != nil {
		t.Fatal(err)
	}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		edit func(*Authority)
		want string
	}{
		{"missing certificate", func(a *Authority) { a.Certificate = nil }, "CA 证书缺失"},
		{"missing key", func(a *Authority) { a.Key = nil }, "CA 私钥缺失"},
		{"invalid constraints", func(a *Authority) { a.Certificate.BasicConstraintsValid = false }, "CA 基本约束无效"},
		{"expired", func(a *Authority) {
			a.Certificate.NotBefore = time.Unix(-3600, 0)
			a.Certificate.NotAfter = time.Unix(0, 0)
		}, "已过期，到期时间为 1970-01-01 08:00:00 北京时间"},
		{"inverted validity", func(a *Authority) {
			a.Certificate.NotAfter = a.Certificate.NotBefore.Add(-time.Hour)
		}, "CA 有效期无效"},
		{"not yet valid", func(a *Authority) {
			a.Certificate.NotBefore = time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)
		}, "尚未生效，生效时间为 2100-01-01 08:00:00 北京时间"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cert := *valid.Certificate
			a := Authority{Certificate: &cert, Key: valid.Key}
			tc.edit(&a)
			if err := a.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q, got %v", tc.want, err)
			}
		})
	}
}

func TestAuthorityRenewalDue(t *testing.T) {
	a, err := NewAuthority("test CA")
	if err != nil {
		t.Fatal(err)
	}
	due := func(notAfter time.Time) bool {
		cert := *a.Certificate
		cert.NotAfter = notAfter
		b := Authority{Certificate: &cert, Key: a.Key}
		return b.RenewalDue()
	}
	if due(time.Now().Add(RenewalLead + time.Hour)) {
		t.Fatal("CA outside the renewal lead reported due")
	}
	if !due(time.Now().Add(RenewalLead - time.Minute)) {
		t.Fatal("CA inside the renewal lead not reported due")
	}
	if !due(time.Now().Add(-time.Hour)) {
		t.Fatal("expired CA not reported due")
	}
	var missing *Authority
	if missing.RenewalDue() {
		t.Fatal("nil authority reported due")
	}
}
