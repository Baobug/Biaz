package device

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// Verify a device-owned CA without mounting, replacing or removing anything.
func (l *Lab) CertificateInstalled(ctx context.Context, c *CertificateLease, certificate []byte) (bool, error) {
	if !validLease(c) {
		return false, nil
	}
	sum := sha256.Sum256(certificate)
	if hex.EncodeToString(sum[:]) != c.FileSHA256 {
		return false, nil
	}
	if c.SharedMountOwner != "" {
		if err := l.checkSharedCertificateMount(ctx, c); err != nil {
			return false, err
		}
		files, err := l.certificateFiles(ctx)
		return files[c.Filename] == c.FileSHA256, err
	}
	mounts, err := l.Command(ctx, "shell", "cat", "/proc/self/mountinfo")
	if err != nil {
		return false, err
	}
	m := certificateMount(string(mounts))
	if m == nil {
		return false, nil
	}
	if c.MountID != "" && m[0] != c.MountID || !strings.HasSuffix(m[3], strings.TrimPrefix(c.Directory, "/data")+"/roots") {
		return false, nil
	}
	owner, err := l.Command(ctx, "shell", "cat", systemCAStore+"/.baiz-owner")
	if err != nil || strings.TrimSpace(string(owner)) != c.Owner {
		return false, err
	}
	files, err := l.certificateFiles(ctx)
	if err != nil {
		return false, err
	}
	return files[c.Filename] == c.FileSHA256, nil
}
