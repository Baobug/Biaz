package platform

import (
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"time"

	"baiz/internal/localtime"
	"baiz/internal/traffic"
)

type taskAuthorityRecord struct {
	ID          string `json:"id"`
	ProjectID   string `json:"project_id"`
	TaskID      string `json:"task_id"`
	PEM         []byte `json:"pem"`
	SealedKey   []byte `json:"sealed_key"`
	Fingerprint string `json:"fingerprint"`
	ExpiresAt   string `json:"expires_at"`
}

func (s *Store) taskAuthority(t Task) (*traffic.Authority, error) {
	if t.DeviceSerial != "" {
		return s.deviceAuthority(t.DeviceSerial)
	}
	var authority *traffic.Authority
	e := s.transaction(func(tx *sql.Tx) error {
		key := "traffic_ca:" + t.ID
		record, e := get[taskAuthorityRecord](tx, "traffic_ca", key)
		if e == errNotFound {
			authority, e = s.issueAuthority(tx, "traffic_ca", taskAuthorityRecord{ID: key, ProjectID: t.ProjectID, TaskID: t.ID}, "Baiz task "+t.ID, t.ProjectID)
			return e
		}
		if e != nil {
			return e
		}
		if record.ProjectID != t.ProjectID {
			return fmt.Errorf("任务 CA 范围不匹配")
		}
		n := s.aead.NonceSize()
		if len(record.SealedKey) < n {
			return fmt.Errorf("任务 CA 记录损坏")
		}
		private, e := s.aead.Open(nil, record.SealedKey[:n], record.SealedKey[n:], []byte(key+":"+t.ProjectID))
		if e != nil {
			return e
		}
		parsed, e := x509.ParsePKCS8PrivateKey(private)
		if e != nil {
			return e
		}
		pk, ok := parsed.(*ecdsa.PrivateKey)
		if !ok {
			return fmt.Errorf("任务 CA 密钥类型无效")
		}
		block, _ := pem.Decode(record.PEM)
		if block == nil {
			return fmt.Errorf("任务 CA 编码无效")
		}
		cert, e := x509.ParseCertificate(block.Bytes)
		if e != nil {
			return e
		}
		authority = &traffic.Authority{Certificate: cert, Key: pk}
		if err := authority.ValidateForRenewal(); err != nil {
			return fmt.Errorf("任务 %s 的采集证书校验失败：%w", t.ID, err)
		}
		if authority.RenewalDue() {
			authority, e = s.issueAuthority(tx, "traffic_ca", record, "Baiz task "+t.ID, t.ProjectID)
			return e
		}
		return nil
	})
	return authority, e
}

// A registered device owns its CA identity across projects and task leases.
// Private material remains encrypted under the workspace key, never in API/UI.
func (s *Store) deviceAuthority(serial string) (*traffic.Authority, error) {
	if !validDeviceSerial(serial) {
		return nil, bad("设备序列号无效")
	}
	key := deviceAuthorityID(serial)
	var authority *traffic.Authority
	err := s.transaction(func(tx *sql.Tx) error {
		record, e := get[taskAuthorityRecord](tx, "device_ca", key)
		if e == errNotFound {
			authority, e = s.issueAuthority(tx, "device_ca", taskAuthorityRecord{ID: key}, "Baiz device "+serial, serial)
			return e
		}
		if e != nil {
			return e
		}
		n := s.aead.NonceSize()
		if len(record.SealedKey) < n {
			return fmt.Errorf("设备CA记录损坏")
		}
		private, e := s.aead.Open(nil, record.SealedKey[:n], record.SealedKey[n:], []byte(key+":"+serial))
		if e != nil {
			return e
		}
		parsed, e := x509.ParsePKCS8PrivateKey(private)
		if e != nil {
			return e
		}
		pk, ok := parsed.(*ecdsa.PrivateKey)
		if !ok {
			return fmt.Errorf("设备CA密钥类型无效")
		}
		block, _ := pem.Decode(record.PEM)
		if block == nil {
			return fmt.Errorf("设备CA编码无效")
		}
		cert, e := x509.ParseCertificate(block.Bytes)
		if e != nil {
			return e
		}
		authority = &traffic.Authority{Certificate: cert, Key: pk}
		if err := authority.ValidateForRenewal(); err != nil {
			return fmt.Errorf("设备 %s 的采集证书校验失败：%w", serial, err)
		}
		if authority.RenewalDue() {
			authority, e = s.issueAuthority(tx, "device_ca", record, "Baiz device "+serial, serial)
			return e
		}
		return nil
	})
	return authority, err
}

// issueAuthority replaces the stored certificate with a fresh key pair sealed under the workspace key.
func (s *Store) issueAuthority(tx *sql.Tx, kind string, record taskAuthorityRecord, subject, scope string) (*traffic.Authority, error) {
	authority, e := traffic.NewAuthority(subject)
	if e != nil {
		return nil, e
	}
	private, e := x509.MarshalPKCS8PrivateKey(authority.Key)
	if e != nil {
		return nil, e
	}
	nonce := make([]byte, s.aead.NonceSize())
	if _, e = rand.Read(nonce); e != nil {
		return nil, e
	}
	record.PEM, record.Fingerprint, record.ExpiresAt = authority.PEM(), authority.Fingerprint(), authority.Certificate.NotAfter.UTC().Format(time.RFC3339)
	record.SealedKey = s.aead.Seal(nonce, nonce, private, []byte(record.ID+":"+scope))
	return authority, save(tx, kind, record.ID, record)
}

func deviceAuthorityID(serial string) string {
	h := sha256.Sum256([]byte(serial))
	return "device_ca:" + hex.EncodeToString(h[:16])
}

func certificateRenewalDue(expiresAt string) bool {
	end, err := time.Parse(time.RFC3339, expiresAt)
	return err == nil && time.Until(end) < traffic.RenewalLead
}

// An older failure has no certificate fingerprint. Show current device metadata
// separately in the response, without rewriting or reclassifying that failure.
func (s *Store) presentTask(task *Task) {
	presentClosure(task)
	const legacyError = "流量采集准备失败：任务 CA 缺失、无效或过期"
	if task.DeviceSerial == "" || !((task.Login != nil && task.Login.Error == legacyError) ||
		(task.Discovery != nil && task.Discovery.Error == legacyError)) {
		return
	}
	var expiry string
	err := s.db.QueryRow("SELECT json_extract(body, '$.expires_at') FROM records WHERE kind='device_ca' AND id=?", deviceAuthorityID(task.DeviceSerial)).Scan(&expiry)
	if err != nil {
		return
	}
	end, err := time.Parse(time.RFC3339, expiry)
	if err != nil || !time.Now().After(end) {
		return
	}
	detail := fmt.Sprintf("。当前设备 %s 登记的采集 CA 已于 %s 到期。", task.DeviceSerial, localtime.Display(expiry))
	if task.Login != nil && task.Login.Error == legacyError {
		task.Login.Error += detail
	}
	if task.Discovery != nil && task.Discovery.Error == legacyError {
		task.Discovery.Error += detail
	}
}
