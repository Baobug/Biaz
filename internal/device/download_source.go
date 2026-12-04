package device

import (
	"baiz/internal/downloads"
	"context"
)

func (m *Manager) downloadContext(ctx context.Context) (context.Context, error) {
	if _, ok := downloads.FromContext(ctx); ok || m.options.DownloadPolicy == nil {
		return ctx, nil
	}
	p, err := m.options.DownloadPolicy()
	if err != nil {
		return ctx, err
	}
	return downloads.WithPolicy(ctx, p), nil
}
