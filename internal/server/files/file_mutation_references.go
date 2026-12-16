package files

// 文件重命名后检查网站与证书对旧路径的引用。
import (
	"context"
	"path/filepath"
	"strings"

	fileops "host-hive/internal/system/files"
	"host-hive/pkg/types"
)

func pathReferencesOld(candidate, oldPath string) bool {
	return filepath.IsAbs(candidate) && fileops.PathWithin(filepath.Clean(candidate), oldPath)
}

// affectedFileReferences reports persisted references only; it deliberately
// never updates website, certificate, or ACME settings after a filesystem rename.
func (s *Handler) affectedFileReferences(ctx context.Context, nodeID, oldPath string) ([]types.FileReference, []types.FileReference) {
	websites := make([]types.FileReference, 0)
	certificates := make([]types.FileReference, 0)
	if s.store == nil {
		return websites, certificates
	}
	siteRecords, err := s.store.ListWebsites(ctx, nodeID)
	if err != nil {
		if s.logger != nil {
			s.logger.Warn("list website references after file rename failed", "error", err)
		}
	} else {
		for _, site := range siteRecords {
			for _, candidate := range []struct{ field, path string }{
				{"target", site.Target}, {"log_path", site.LogPath},
				{"ssl.cert_path", site.SSL.CertPath}, {"ssl.key_path", site.SSL.KeyPath},
			} {
				if pathReferencesOld(candidate.path, oldPath) {
					websites = append(websites, types.FileReference{ID: site.ID, Name: site.Domain, Field: candidate.field, Path: candidate.path})
				}
			}
			if site.CustomConfig != "" && strings.Contains(site.CustomConfig, oldPath) {
				websites = append(websites, types.FileReference{ID: site.ID, Name: site.Domain, Field: "custom_config", Path: oldPath})
			}
		}
	}
	certRecords, err := s.store.ListSSLCertificates(ctx, nodeID)
	if err != nil {
		if s.logger != nil {
			s.logger.Warn("list certificate references after file rename failed", "error", err)
		}
		return websites, certificates
	}
	for _, cert := range certRecords {
		for _, candidate := range []struct{ field, path string }{{"webroot", cert.Webroot}, {"cert_dir", cert.CertDir}} {
			if pathReferencesOld(candidate.path, oldPath) {
				certificates = append(certificates, types.FileReference{ID: cert.ID, Name: cert.Domain, Field: candidate.field, Path: candidate.path})
			}
		}
		for _, file := range cert.Files {
			if pathReferencesOld(file.Path, oldPath) {
				certificates = append(certificates, types.FileReference{ID: cert.ID, Name: cert.Domain, Field: "files", Path: file.Path})
			}
		}
	}
	return websites, certificates
}
