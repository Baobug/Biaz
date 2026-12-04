package traffic

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/md5" // Android's legacy subject filename format, not an integrity check.
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"math/big"
	"time"

	"baiz/internal/localtime"
)

// RenewalLead leaves sessions and runs that started on the previous certificate enough time to finish.
const RenewalLead = 24 * time.Hour

type Authority struct {
	Certificate *x509.Certificate `json:"-"`
	Key         *ecdsa.PrivateKey `json:"-"`
}

func NewAuthority(name string) (*Authority, error) {
	key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		return nil, e
	}
	serial, e := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if e != nil {
		return nil, e
	}
	template := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: name}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(7 * 24 * time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature}
	raw, e := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if e != nil {
		return nil, e
	}
	cert, e := x509.ParseCertificate(raw)
	return &Authority{cert, key}, e
}
func (a *Authority) Validate() error {
	if err := a.ValidateForRenewal(); err != nil {
		return err
	}
	if end := a.Certificate.NotAfter; time.Now().After(end) {
		return fmt.Errorf("CA 已过期，到期时间为 %s", localtime.Display(end.Format(time.RFC3339)))
	}
	return nil
}

// ValidateForRenewal permits an expired CA if its keys, signature and other
// validity checks still pass.
func (a *Authority) ValidateForRenewal() error {
	if a == nil || a.Certificate == nil {
		return fmt.Errorf("CA 证书缺失")
	}
	if a.Key == nil {
		return fmt.Errorf("CA 私钥缺失")
	}
	cert := a.Certificate
	switch {
	case !cert.IsCA || !cert.BasicConstraintsValid:
		return fmt.Errorf("证书的 CA 基本约束无效")
	case time.Now().Before(cert.NotBefore):
		return fmt.Errorf("CA 尚未生效，生效时间为 %s", localtime.Display(cert.NotBefore.Format(time.RFC3339)))
	case cert.NotAfter.Before(cert.NotBefore):
		return fmt.Errorf("CA 有效期无效")
	}
	public, ok := cert.PublicKey.(*ecdsa.PublicKey)
	if !ok || !public.Equal(&a.Key.PublicKey) {
		return fmt.Errorf("CA 密钥不匹配")
	}
	return cert.CheckSignatureFrom(cert)
}
func (a *Authority) RenewalDue() bool {
	return a != nil && a.Certificate != nil && time.Until(a.Certificate.NotAfter) < RenewalLead
}
func (a *Authority) PEM() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: a.Certificate.Raw})
}
func (a *Authority) Fingerprint() string {
	hash := sha256.Sum256(a.Certificate.Raw)
	return hex.EncodeToString(hash[:])
}
func (a *Authority) SubjectHash() string {
	hash := md5.Sum(a.Certificate.RawSubject)
	return fmt.Sprintf("%08x", binary.LittleEndian.Uint32(hash[:4]))
}
