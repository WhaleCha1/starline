package api

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"time"

	"starline/internal/profile"
	"starline/internal/redact"
	"starline/internal/store"
)

type migrationCandidate struct {
	Subscription bool   `json:"subscription,omitempty"`
	HasOverride  bool   `json:"has_override,omitempty"`
	RouteCount   int    `json:"route_count,omitempty"`
	Selection    string `json:"selection"`
	Name         string `json:"name"`
	Current      bool   `json:"current"`
	HasScripts   bool   `json:"has_scripts"`
}

type migrationPreview struct {
	Portable              bool                 `json:"portable,omitempty"`
	Profiles              []migrationCandidate `json:"profiles"`
	HasUnsupportedScripts bool                 `json:"has_unsupported_scripts"`
}

// A directory is mutable between requests. Bind the selection to the source,
// identity and exact bytes, not a list position or a path supplied by the client.
// This is a freshness check, not authorization. Both requests use normal auth.
func migrationSelection(source string, p profile.ImportedProfile) string {
	h := sha256.New()
	fmt.Fprintf(h, "%q %q %q\n", source, p.SourceFile, p.Name)
	h.Write(p.ContentYAML)
	return hex.EncodeToString(h.Sum(nil))
}

func migrationName(p profile.ImportedProfile, index int) string {
	name := strings.TrimSpace(p.Name)
	// Profile indexes may embed a private URL or a full local path in a label.
	if name == "" || len(name) > 256 || strings.ContainsAny(name, "/\\\r\n") || redact.Text(name) != name {
		return fmt.Sprintf("Profile %d", index+1)
	}
	return name
}

func readMigrationSource(w http.ResponseWriter, path string) (profile.ImportedBundle, bool) {
	path = strings.TrimSpace(path)
	if !validMigrationPath(path) {
		writeError(w, http.StatusBadRequest, "expected an absolute local migration path")
		return profile.ImportedBundle{}, false
	}
	bundle, err := profile.InspectMigrationSource(path)
	if err != nil {
		// Filesystem and parser errors can contain local paths or YAML content.
		writeError(w, http.StatusBadRequest, "cannot read migration source; select a compatible local YAML file or a smaller configuration directory")
		return profile.ImportedBundle{}, false
	}
	return bundle, true
}

func (s *Server) handleMigrationPreview(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if err := decodeJSONBody(w, r, 16<<10, &req, true); err != nil {
		writeError(w, http.StatusBadRequest, "invalid migration preview request")
		return
	}
	if s.tryPortableMigration(w, r, ImportClashRequest{Path: req.Path}, "", time.Time{}) {
		return
	}
	bundle, ok := readMigrationSource(w, req.Path)
	if !ok {
		return
	}
	resp := migrationPreview{
		Profiles:              make([]migrationCandidate, 0, len(bundle.Profiles)),
		HasUnsupportedScripts: bundle.HasUnsupportedScripts,
	}
	for i, p := range bundle.Profiles {
		resp.Profiles = append(resp.Profiles, migrationCandidate{
			Selection:  migrationSelection(bundle.SourcePath, p),
			Name:       migrationName(p, i),
			Current:    p.Current,
			HasScripts: p.HasScripts,
		})
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleMigrationImport(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "store not configured")
		return
	}
	var req struct {
		ImportClashRequest
		Selection string `json:"selection"`
	}
	if err := decodeJSONBody(w, r, 16<<10, &req, true); err != nil || strings.TrimSpace(req.Selection) == "" {
		writeError(w, http.StatusBadRequest, "a migration selection is required")
		return
	}
	if s.tryPortableMigration(w, r, req.ImportClashRequest, req.Selection, started) {
		return
	}
	bundle, ok := readMigrationSource(w, req.Path)
	if !ok {
		return
	}
	for i, p := range bundle.Profiles {
		if migrationSelection(bundle.SourcePath, p) != req.Selection {
			continue
		}
		p.Name = migrationName(p, i)
		// Don't persist filenames, parser errors or warnings about unrelated profiles.
		warnings := []string{}
		hasScripts := p.HasScripts || len(bundle.ScriptFiles) > 0
		if hasScripts {
			warnings = append(warnings, "Unsupported scripts in the migration source were not executed.")
		}
		s.saveImportedProfile(w, r, started, req.ImportClashRequest, p, store.ProfileKindLocal, warnings, hasScripts)
		return
	}
	writeError(w, http.StatusConflict, "migration selection has changed; preview the source again")
}
