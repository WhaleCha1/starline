package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"net/http"
	"strings"
	"time"

	"starline/internal/profile"
	"starline/internal/store"
)

// Keep addresses inside the daemon. A provider URL in YAML updates one group,
// never the entire profile. Only an unambiguous index entry can opt in here.
func (s *Server) prepareSubscriptions(ctx context.Context, items []profile.ImportedProfile) {
	var defaults *AutomationConfig
	for i := range items {
		p := &items[i]
		if p.SubscriptionURL == "" || validateSubscriptionURL(p.SubscriptionURL) != nil {
			p.SubscriptionURL, p.UpdateIntervalMin = "", nil
			continue
		}
		if p.UpdateIntervalMin == nil {
			if defaults == nil {
				cfg, _ := LoadAutomationConfig(ctx, s.store)
				defaults = &cfg
			}
			p.UpdateIntervalMin = &defaults.DefaultUpdateIntervalMin
		}
	}
}

// Only unique, byte-identical local profiles are eligible for in-place linking.
// Compare decrypted URLs because Windows encrypts identical text differently.
func (s *Server) matchSubscriptions(ctx context.Context, items []profile.ImportedProfile, out []migrationCandidate) error {
	if s.store == nil {
		return nil
	}
	urls := map[[32]byte][]int{}
	bodies := map[[32]byte][]int{}
	for i, p := range items {
		if p.SubscriptionURL == "" {
			continue
		}
		url := sha256.Sum256([]byte(p.SubscriptionURL))
		body := sha256.Sum256(p.ContentYAML)
		urls[url] = append(urls[url], i)
		bodies[body] = append(bodies[body], i)
	}
	if len(urls) == 0 {
		return nil
	}
	seen := make([]int, len(items))
	err := s.store.VisitMigrationSources(ctx, func(id, kind string, data []byte) {
		plain, err := s.decryptBytes(data)
		if err != nil || len(plain) == 0 {
			return
		}
		key := sha256.Sum256(plain)
		if kind == store.ProfileKindRemote {
			for _, i := range urls[key] {
				out[i].ExistingSubscriptionID = id
			}
		} else {
			for _, i := range bodies[key] {
				seen[i]++
				out[i].MatchingProfileID = id
			}
		}
	})
	for i := range out {
		if seen[i] != 1 || out[i].ExistingSubscriptionID != "" {
			out[i].MatchingProfileID = ""
		}
	}
	return err
}

func duplicateSubscription(w http.ResponseWriter, id string) {
	writeJSON(w, http.StatusConflict, map[string]string{"code": "duplicate_subscription", "error": "subscription already exists", "profile_id": id})
}

// Import the cached YAML without contacting the provider. The first scheduled
// refresh happens one interval after confirmation, never during preview/link.
func (s *Server) importSubscription(w http.ResponseWriter, r *http.Request, started time.Time, req ImportClashRequest, p profile.ImportedProfile, linkID string, warnings []string, hasScripts bool) {
	if p.SubscriptionURL == "" || p.UpdateIntervalMin == nil {
		writeError(w, http.StatusBadRequest, "no supported subscription source for this profile")
		return
	}
	ctx := r.Context()
	encrypted, err := s.encryptBytes([]byte(p.SubscriptionURL))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot protect subscription source")
		return
	}
	s.apply.Lock()
	defer s.apply.Unlock()
	matches := make([]migrationCandidate, 1)
	if err := s.matchSubscriptions(ctx, []profile.ImportedProfile{p}, matches); err != nil {
		writeError(w, http.StatusInternalServerError, "cannot check existing subscriptions")
		return
	}
	if id := matches[0].ExistingSubscriptionID; id != "" {
		duplicateSubscription(w, id)
		return
	}
	var rec store.ProfileRecord
	if linkID != "" {
		if linkID != matches[0].MatchingProfileID {
			writeError(w, http.StatusConflict, "existing profile changed; preview again")
			return
		}
		rec, err = s.store.GetProfile(ctx, linkID)
		if err != nil || !s.matchesLocalProfile(rec, p.ContentYAML) {
			writeError(w, http.StatusConflict, "existing profile changed; preview again")
			return
		}
	} else {
		rec.ID, rec.Name, rec.Warnings = newProfileID(), strings.TrimSpace(req.Name), warnings
		if rec.Name == "" {
			rec.Name = p.Name
		}
		rec.ContentYAMLEnc, err = s.encryptBytes(p.ContentYAML)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "cannot protect profile content")
			return
		}
	}
	rec.Kind, rec.URLEnc, rec.UpdateIntervalMin = store.ProfileKindRemote, encrypted, *p.UpdateIntervalMin
	rec.UpdatedAt = time.Now().UTC()
	rec.LastUpdatedAt = rec.UpdatedAt
	rec.ETag, rec.LastError = "", ""
	if err := s.store.UpsertProfile(ctx, rec); err != nil {
		writeError(w, http.StatusInternalServerError, "cannot save subscription")
		return
	}
	action := "profile.migrate_subscription"
	if linkID != "" {
		action = "profile.link_subscription"
	}
	s.finishProfileImport(w, r, started, req, rec, action, warnings, hasScripts)
}

func (s *Server) matchesLocalProfile(rec store.ProfileRecord, body []byte) bool {
	if rec.Kind != store.ProfileKindLocal && rec.Kind != store.ProfileKindClashImport {
		return false
	}
	plain, err := s.decryptBytes(rec.ContentYAMLEnc)
	return err == nil && bytes.Equal(plain, body)
}
