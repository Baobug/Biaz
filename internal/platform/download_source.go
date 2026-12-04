package platform

import (
	"baiz/internal/downloads"
	"context"
	"database/sql"
	"net/http"
	"os"
	"strings"
)

type DownloadSourceSettings struct {
	Mode      downloads.Mode `json:"mode"`
	UpdatedAt string         `json:"updated_at,omitempty"`
}

func (s *Store) DownloadSourceSettings() (DownloadSourceSettings, error) {
	out := DownloadSourceSettings{Mode: downloads.Mirror}
	// Preserve an existing explicit official-only environment until the user
	// saves a selection. A saved UI value always takes precedence after that.
	switch strings.ToLower(strings.TrimSpace(os.Getenv("BAIZ_GITHUB_MIRROR"))) {
	case "off", "official", "direct":
		out.Mode = downloads.Official
	}
	err := s.transaction(func(tx *sql.Tx) error {
		v, err := get[DownloadSourceSettings](tx, "system_settings", "download-source")
		if err == errNotFound {
			return nil
		}
		if err != nil {
			return err
		}
		if downloads.Valid(v.Mode) {
			out = v
		}
		return nil
	})
	return out, err
}

func (s *Store) SetDownloadSource(mode downloads.Mode) (DownloadSourceSettings, error) {
	if !downloads.Valid(mode) {
		return DownloadSourceSettings{}, bad("下载源只能选择国内镜像源或官方源")
	}
	v := DownloadSourceSettings{Mode: mode, UpdatedAt: now()}
	err := s.transaction(func(tx *sql.Tx) error { return save(tx, "system_settings", "download-source", v) })
	return v, err
}

func (s *Store) downloadPolicy() (downloads.Policy, error) {
	v, err := s.DownloadSourceSettings()
	return downloads.Policy{Mode: v.Mode}, err
}

// Pin one policy at the operation boundary so changing Settings never changes
// the source of an already-running install halfway through it.
func (rt *RuntimeIntegration) downloadContext(ctx context.Context) (context.Context, error) {
	if _, ok := downloads.FromContext(ctx); ok || rt.store == nil {
		return ctx, nil
	}
	p, err := rt.store.downloadPolicy()
	if err != nil {
		return ctx, err
	}
	return downloads.WithPolicy(ctx, p), nil
}

func (s *Store) registerDownloadSource(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/settings/download-source", func(w http.ResponseWriter, r *http.Request) {
		v, err := s.DownloadSourceSettings()
		respond(w, 200, v, err)
	})
	mux.HandleFunc("PUT /api/settings/download-source", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Mode downloads.Mode `json:"mode"`
		}
		if !jsonBody(w, r, &body) {
			return
		}
		v, err := s.SetDownloadSource(body.Mode)
		respond(w, 200, v, err)
	})
}
