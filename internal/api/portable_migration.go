package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"starline/internal/profile"
	"starline/internal/store"
	"starline/internal/yamlguard"
)

const portableImportAction = "profile.migrate_portable"

func validMigrationPath(path string) bool {
	return filepath.IsAbs(path) && !isMaliciousImportPath(path) && !strings.HasPrefix(strings.ReplaceAll(path, `\`, "/"), "//")
}

func portableFile(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}

// Discovery checks only package markers. No database is opened until preview.
func (s *Server) handleMigrationSources(w http.ResponseWriter, r *http.Request) {
	candidates := []profile.ClashCandidate{}
	if !s.portable {
		add := func(dir string) {
			if validMigrationPath(dir) && portableFile(filepath.Join(dir, "portable.flag")) && portableFile(filepath.Join(dir, "data", "starline.db")) {
				candidates = append(candidates, profile.ClashCandidate{Label: "Starline Portable", Path: dir})
			}
		}
		if local := os.Getenv("LOCALAPPDATA"); local != "" {
			add(filepath.Join(local, "StarlinePortable"))
		}
		if home, err := os.UserHomeDir(); err == nil {
			for _, folder := range []string{"Desktop", "Downloads"} {
				parent := filepath.Join(home, folder)
				entries, _ := os.ReadDir(parent)
				for _, entry := range entries {
					if entry.IsDir() && strings.HasPrefix(strings.ToLower(entry.Name()), "starline") {
						add(filepath.Join(parent, entry.Name()))
					}
				}
			}
		}
	}
	candidates = append(candidates, profile.DetectClashCandidates()...)
	writeJSON(w, http.StatusOK, map[string]any{"candidates": candidates})
}

// Bind the selection to encrypted content, metadata and all profile-scoped rules.
// Hash large encrypted blobs directly to avoid making a base64 copy of each one.
func portableCandidate(path string, p store.PortableProfile, i int) migrationCandidate {
	h := sha256.New()
	body, url := sha256.Sum256(p.Profile.ContentYAMLEnc), sha256.Sum256(p.Profile.URLEnc)
	p.Profile.ContentYAMLEnc, p.Profile.URLEnc = body[:], url[:]
	enc := json.NewEncoder(h)
	_ = enc.Encode(path)
	_ = enc.Encode(p)
	return migrationCandidate{
		Selection:    hex.EncodeToString(h.Sum(nil)),
		Name:         migrationName(profile.ImportedProfile{Name: p.Profile.Name}, i),
		Current:      p.Profile.Active,
		Subscription: p.Profile.Kind == store.ProfileKindRemote,
		HasOverride:  p.Override != nil,
		RouteCount:   len(p.Websites) + len(p.Assignments),
	}
}

func portableDatabase(root string) (string, bool) {
	dir := filepath.Join(root, "data")
	for p := dir; p != filepath.Dir(p); p = filepath.Dir(p) {
		info, err := os.Lstat(p)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return "", false
		}
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil || !validMigrationPath(resolved) {
		return "", false
	}
	db := filepath.Join(resolved, "data", "starline.db")
	realDB, err := filepath.EvalSymlinks(db)
	return db, err == nil && strings.EqualFold(db, realDB) && portableFile(db)
}

// Only accept a marked portable installation, never an arbitrary SQLite file.
func (s *Server) tryPortableMigration(w http.ResponseWriter, r *http.Request, req ImportClashRequest, selection string, started time.Time) bool {
	root := strings.TrimSpace(req.Path)
	if !validMigrationPath(root) || !portableFile(filepath.Join(root, "portable.flag")) {
		return false
	}
	// EvalSymlinks expands Windows 8.3 names (including RUNNER~1). Check
	// links separately and use the canonical path for both requests.
	db, ok := portableDatabase(root)
	if s.portable || !ok || strings.EqualFold(filepath.Clean(s.dataDir), filepath.Dir(db)) {
		writeError(w, http.StatusBadRequest, "select a separate Starline portable folder from the installed edition")
		return true
	}
	items, err := store.ReadPortableProfiles(r.Context(), db)
	if errors.Is(err, store.ErrPortableBusy) {
		writeError(w, http.StatusLocked, "exit Starline Portable before migrating")
		return true
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "cannot read this portable database")
		return true
	}
	preview := migrationPreview{Portable: true, Profiles: make([]migrationCandidate, 0, len(items))}
	for i, p := range items {
		c := portableCandidate(db, p, i)
		if selection == "" {
			preview.Profiles = append(preview.Profiles, c)
			continue
		}
		if selection != c.Selection {
			continue
		}
		rec := &p.Profile
		if !s.validPortableProfile(*rec) {
			writeError(w, http.StatusUnprocessableEntity, "cannot read this profile; use the original Windows account and verify the source profile")
			return true
		}
		rec.ID, rec.Active, rec.Name = newProfileID(), false, c.Name
		if name := strings.TrimSpace(req.Name); name != "" {
			rec.Name = name
		}
		rec.LastError, rec.Warnings = "", nil
		s.apply.Lock()
		defer s.apply.Unlock()
		if err := s.store.ImportPortableProfile(r.Context(), p); err != nil {
			writeError(w, http.StatusInternalServerError, "could not save the portable profile and its rules")
			return true
		}
		s.finishProfileImport(w, r, started, req, *rec, portableImportAction, []string{}, false)
		return true
	}
	if selection != "" {
		writeError(w, http.StatusConflict, "migration selection has changed; preview the source again")
	} else {
		writeJSON(w, http.StatusOK, preview)
	}
	return true
}

func (s *Server) validPortableProfile(p store.ProfileRecord) bool {
	if p.Kind == store.ProfileKindRemote {
		raw, err := s.decryptBytes(p.URLEnc)
		if err != nil || validateSubscriptionURL(string(raw)) != nil || p.UpdateIntervalMin < 0 {
			return false
		}
	} else if len(p.URLEnc) != 0 || (p.Kind != store.ProfileKindLocal && p.Kind != store.ProfileKindClashImport) {
		return false
	}
	if len(p.ContentYAMLEnc) == 0 {
		return p.Kind == store.ProfileKindRemote
	}
	body, err := s.decryptBytes(p.ContentYAMLEnc)
	if err != nil || len(body) == 0 {
		return false
	}
	_, err = yamlguard.ParseNodeSafe(body, yamlguard.Options{})
	return err == nil
}
