package artifacts

import (
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"

	"github.com/bitomia/realm/agent/auth"
	"github.com/bitomia/realm/common/config"
)

var (
	rawArtifactsPath *string
)

func Initialize(cfg *config.ArtifactsRepository, router *http.ServeMux) error {
	if cfg == nil {
		return nil
	}

	if router == nil {
		return fmt.Errorf("router cannot be nil on artifacts.Initialize")
	}

	if cfg.RawArtifactsPath != nil {
		absBase, err := filepath.Abs(*cfg.RawArtifactsPath)
		if err != nil {
			return fmt.Errorf("artifacts raw repository initialization failed: %w", err)
		}
		absBase += string(filepath.Separator)
		rawArtifactsPath = &absBase

		if cfg.AuthRequired {
			router.Handle("GET /artifacts/raw/{name}", auth.WithAuth(GetRawArtifactHandler))
			router.Handle("GET /artifacts/raw", auth.WithAuth(ListRawArtifactsHandler))
		} else {
			router.HandleFunc("GET /artifacts/raw/{name}", GetRawArtifactHandler)
			router.HandleFunc("GET /artifacts/raw", ListRawArtifactsHandler)
		}

		slog.Info("Artifacts raw repository enabled", "path", absBase, "auth_required", cfg.AuthRequired)
	}

	return nil
}
