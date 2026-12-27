package api

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"starline/internal/apply"
	"starline/internal/compiler"
	"starline/internal/events"
	"starline/internal/mihomo"
	"starline/internal/redact"
	"starline/internal/store"
	"starline/internal/website"
)

type websiteChange struct {
	Host         string `json:"host"`
	Group        string `json:"group"`
	UndoChangeID string `json:"undo_change_id,omitempty"`
	Remove       bool   `json:"remove,omitempty"`
	Revision     string `json:"revision,omitempty"`
}

type websiteState struct {
	profile  store.ProfileRecord
	override store.ProfileOverrideRecord
	global   []string
	rules    map[string]store.WebsiteRule
}

// The caller holds the same coordinator lock as activation and subscription refresh.
func (s *Server) websiteSnapshot(ctx context.Context) (websiteState, error) {
	var state websiteState
	id, err := s.store.GetActiveProfileID(ctx)
	if err != nil || id == "" {
		return state, err
	}
	state.profile, err = s.store.GetProfile(ctx, id)
	if err != nil {
		return state, err
	}
	state.override, err = s.store.GetProfileOverride(ctx, id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return state, err
	}
	state.global, err = s.store.GetGlobalRules(ctx)
	if err != nil {
		return state, err
	}
	state.rules, err = s.store.WebsiteRules(ctx, id)
	return state, err
}

// Bind the preview to the exact operation and its inputs. Hash encrypted blobs
// directly instead of allocating a base64 copy of a large subscription.
func (st websiteState) revision(req websiteChange, port int) string {
	req.Revision = ""
	h := sha256.New()
	enc := json.NewEncoder(h)
	p := st.profile
	_ = enc.Encode([]any{p.ID, p.Name, p.UpdatedAt, sha256.Sum256(p.ContentYAMLEnc), sha256.Sum256(p.URLEnc),
		computeOverrideETag(st.override), st.global, st.rules, port, req})
	return hex.EncodeToString(h.Sum(nil))
}

type websiteView struct {
	store.WebsiteRule
	Status string `json:"status"`
}

// Verify the winning rule and the outermost policy of a new, live connection.
// Reused sessions, unknown start times and incomplete metadata are not evidence.
func websiteEvidence(rules map[string]store.WebsiteRule, conns []mihomo.Connection, activated time.Time) map[string]string {
	evidence := make(map[string]string)
	for _, c := range conns {
		host := strings.TrimSuffix(strings.ToLower(c.Metadata.Host), ".")
		rule, ok := rules[host]
		if !ok || len(c.Chains) == 0 || c.Rule == "" {
			continue
		}
		started, err := time.Parse(time.RFC3339Nano, c.Start)
		if err != nil || !started.After(rule.ChangedAt) || !started.After(activated) {
			continue
		}
		if strings.EqualFold(c.Rule, "Domain") && c.Payload == "" {
			continue
		}
		if !strings.EqualFold(c.Rule, "Domain") || !strings.EqualFold(strings.TrimSuffix(c.Payload, "."), host) || c.Chains[len(c.Chains)-1] != rule.Group {
			evidence[host] = "mismatch"
		} else if evidence[host] == "" {
			evidence[host] = "verified"
		}
	}
	return evidence
}

func (s *Server) handleWebsites(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeError(w, 503, "store not configured")
		return
	}
	ctx := r.Context()
	s.apply.Lock()
	st, err := s.websiteSnapshot(ctx)
	s.apply.Unlock()
	if err != nil {
		writeError(w, 500, "cannot load website rules")
		return
	}
	groups := []string{}
	rules := make([]websiteView, 0, len(st.rules))
	if st.profile.ID != "" {
		// Discover groups independently of stale assignments so they can be repaired.
		compiled, err := s.compileProfileWithOptions(st.profile, st.override, compiler.Options{GlobalPrependRules: st.global, InspectRules: true})
		if err != nil {
			writeError(w, 422, redact.Text(err.Error()))
			return
		}
		for _, g := range compiled.RuleTargets.GroupNames {
			if compiler.ValidWebsiteGroup(g) {
				groups = append(groups, g)
			}
		}
	}
	var evidence map[string]string
	if mc := s.mihomoClient(); len(st.rules) > 0 && mc != nil {
		probe, cancel := context.WithTimeout(ctx, 2*time.Second)
		snap, err := mc.Connections(probe)
		cancel()
		if err == nil {
			evidence = websiteEvidence(st.rules, snap.Connections, st.profile.UpdatedAt)
		}
	}
	for host, rule := range st.rules {
		status := evidence[host]
		if status == "" {
			status = "pending"
		}
		rules = append(rules, websiteView{rule, status})
	}
	slices.SortFunc(rules, func(a, b websiteView) int { return strings.Compare(a.Host, b.Host) })
	writeJSON(w, 200, map[string]any{"profile_id": st.profile.ID, "profile_name": st.profile.Name, "groups": groups, "rules": rules})
}

func (s *Server) handleWebsiteChange(commit bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		var req websiteChange
		if s.store == nil {
			writeError(w, 503, "store not configured")
			return
		}
		if err := decodeJSONBody(w, r, 8192, &req, true); err != nil || !website.ValidHost(req.Host) ||
			(req.Remove && req.UndoChangeID != "") || ((req.Remove || req.UndoChangeID != "") && req.Group != "") ||
			(!req.Remove && req.UndoChangeID == "" && !compiler.ValidWebsiteGroup(req.Group)) || (commit && req.Revision == "") {
			writeError(w, 400, "invalid website change, host, group or preview revision")
			return
		}
		ctx := r.Context()
		s.apply.Lock()
		defer s.apply.Unlock()
		st, err := s.websiteSnapshot(ctx)
		if err != nil {
			writeError(w, 500, "cannot load active configuration")
			return
		}
		p := st.profile
		if p.ID == "" {
			writeError(w, 409, "activate a profile first")
			return
		}
		port := 0
		if s.kernel != nil {
			port = s.kernel.MixedPort()
		}
		revision := st.revision(req, port)
		if commit && revision != req.Revision {
			writeError(w, 409, "configuration changed; preview again")
			return
		}
		old := st.rules[req.Host]
		next := store.WebsiteRule{Host: req.Host, Group: req.Group}
		switch {
		case req.UndoChangeID != "":
			if old.ChangeID != req.UndoChangeID {
				writeError(w, 409, "website change is no longer current")
				return
			}
			next.Group = old.PreviousGroup
		case req.Remove:
			if old.Group == "" {
				writeError(w, 409, "website rule no longer exists")
				return
			}
		default:
			if old.Group == next.Group {
				writeError(w, 422, "website already uses this group")
				return
			}
			next.PreviousGroup = old.Group
		}
		targets := store.WebsiteTargets(st.rules)
		if next.Group == "" {
			delete(targets, req.Host)
		} else {
			targets[req.Host] = next.Group
		}
		compiled, err := s.compileProfileWithOptions(p, st.override, compiler.Options{GlobalPrependRules: st.global, Websites: targets})
		if err != nil {
			writeError(w, 422, redact.Text(err.Error()))
			return
		}
		if !commit {
			writeJSON(w, 200, map[string]any{"profile_id": p.ID, "profile_name": p.Name, "host": req.Host, "group": next.Group,
				"previous_group": old.Group, "revision": revision, "warnings": redactWarnings(compiled.Warnings)})
			return
		}
		if !req.Remove && req.UndoChangeID == "" {
			next.ChangeID = strings.Replace(newProfileID(), "prof-", "web-", 1)
		}
		res, err := s.apply.ApplyYAMLLocked(ctx, apply.StagedRequest{
			ProfileID: p.ID, YAML: compiled.YAML, ConfigDir: s.resolveConfigDir(), Kernel: s.kernel,
			Commit: func(ctx context.Context) error {
				next.ChangedAt = time.Now().UTC()
				return s.store.SaveWebsiteRule(ctx, p.ID, next)
			},
			OnApplied: func(ctx context.Context, res apply.Result) {
				if res.Reloaded {
					s.refreshCollectorsFromKernel(ctx)
				}
				s.invalidateProfileMeta(p.ID)
				s.publishEvent(events.TypeProfileChanged, map[string]any{"profile_id": p.ID, "action": "website", "reloaded": res.Reloaded})
			},
		})
		if err != nil {
			msg := redact.Text(err.Error())
			s.writeAudit(ctx, r, "website.apply", p.ID, nil, nil, "err", started, msg)
			writeError(w, 422, msg)
			return
		}
		// A stopped managed kernel can stage active.yaml without a live reload.
		live := res.Reloaded && s.mihomoClient() != nil
		s.writeAudit(ctx, r, "website.apply", p.ID, nil, map[string]any{"change_id": next.ChangeID, "reloaded": live, "removed": next.Group == "", "undo": req.UndoChangeID != ""}, "ok", started, "")
		writeJSON(w, 200, map[string]any{"reloaded": live, "change_id": next.ChangeID})
	}
}
