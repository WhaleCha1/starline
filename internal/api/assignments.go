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
	"starline/internal/assignment"
	"starline/internal/compiler"
	"starline/internal/events"
	"starline/internal/mihomo"
	"starline/internal/redact"
	"starline/internal/store"
	"starline/internal/website"
)

type assignmentChange struct {
	Kind         string `json:"kind,omitempty"`
	Target       string `json:"target,omitempty"`
	Host         string `json:"host"`
	Group        string `json:"group"`
	UndoChangeID string `json:"undo_change_id,omitempty"`
	Remove       bool   `json:"remove,omitempty"`
	Revision     string `json:"revision,omitempty"`
}

type assignmentState struct {
	profile  store.ProfileRecord
	override store.ProfileOverrideRecord
	global   []string
	rules    []store.Assignment
}

// The caller holds the same coordinator lock as activation and subscription refresh.
func (s *Server) assignmentSnapshot(ctx context.Context) (assignmentState, error) {
	var state assignmentState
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
	state.rules, err = assignment.Load(ctx, s.store, id)
	return state, err
}

// Bind the preview to the exact operation and its inputs. Hash encrypted blobs
// directly instead of allocating a base64 copy of a large subscription.
func (st assignmentState) revision(req assignmentChange, port int) string {
	req.Revision = ""
	h := sha256.New()
	enc := json.NewEncoder(h)
	p := st.profile
	_ = enc.Encode([]any{p.ID, p.Name, p.UpdatedAt, sha256.Sum256(p.ContentYAMLEnc), sha256.Sum256(p.URLEnc),
		computeOverrideETag(st.override), st.global, st.rules, port, req, assignment.ServiceHosts(req.Target)})
	return hex.EncodeToString(h.Sum(nil))
}

func (s *Server) handleAssignments(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeError(w, 503, "store not configured")
		return
	}
	ctx := r.Context()
	s.apply.Lock()
	st, err := s.assignmentSnapshot(ctx)
	s.apply.Unlock()
	if err != nil {
		writeError(w, 500, "cannot load routing assignments")
		return
	}
	groups := []string{}
	legacy := r.URL.Path == "/api/websites"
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
	var conns []mihomo.Connection
	if mc := s.mihomoClient(); st.profile.ID != "" && mc != nil && (!legacy || len(st.rules) > 0) {
		probe, cancel := context.WithTimeout(ctx, 2*time.Second)
		snap, err := mc.Connections(probe)
		cancel()
		if err == nil {
			conns = snap.Connections
		}
	}
	rules, processes := assignmentEvidence(st.rules, conns, st.profile.UpdatedAt)
	out := map[string]any{"profile_id": st.profile.ID, "profile_name": st.profile.Name, "groups": groups}
	if legacy {
		rules = slices.DeleteFunc(rules, func(v assignmentView) bool { return v.Kind != "website" })
	} else {
		out["services"] = assignment.Catalog
		out["processes"] = processes
	}
	out["rules"] = rules
	writeJSON(w, 200, out)
}

func (req *assignmentChange) normalize(legacy bool) bool {
	if legacy {
		if req.Kind != "" || req.Target != "" {
			return false
		}
		req.Kind, req.Target = "website", req.Host
	} else if req.Host != "" {
		return false
	}
	switch req.Kind {
	case "website":
		return website.ValidHost(req.Target)
	case "process":
		req.Target = website.NormalizeProcess(req.Target)
		return req.Target != ""
	case "service":
		// Old catalog entries may still need to be removed or undone.
		if req.Remove || req.UndoChangeID != "" {
			return req.Target != "" && len(req.Target) <= 64
		}
		return assignment.ServiceHosts(req.Target) != nil
	}
	return false
}

func (s *Server) handleAssignmentChange(commit bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		var req assignmentChange
		if s.store == nil {
			writeError(w, 503, "store not configured")
			return
		}
		if err := decodeJSONBody(w, r, 8192, &req, true); err != nil || !req.normalize(strings.HasPrefix(r.URL.Path, "/api/websites/")) ||
			(req.Remove && req.UndoChangeID != "") || ((req.Remove || req.UndoChangeID != "") && req.Group != "") ||
			(!req.Remove && req.UndoChangeID == "" && !compiler.ValidWebsiteGroup(req.Group)) || (commit && req.Revision == "") {
			writeError(w, 400, "invalid assignment, target, group or preview revision")
			return
		}
		ctx := r.Context()
		s.apply.Lock()
		defer s.apply.Unlock()
		st, err := s.assignmentSnapshot(ctx)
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
		index := slices.IndexFunc(st.rules, func(a store.Assignment) bool { return a.Kind == req.Kind && a.Target == req.Target })
		old := store.Assignment{Hosts: []string{}}
		if index >= 0 {
			old = st.rules[index]
		}
		next := store.Assignment{Kind: req.Kind, Target: req.Target, Group: req.Group, Hosts: []string{}, PreviousHosts: []string{}}
		switch {
		case req.UndoChangeID != "":
			if old.ChangeID != req.UndoChangeID {
				writeError(w, 409, "assignment is no longer current")
				return
			}
			next.Group, next.Hosts = old.PreviousGroup, old.PreviousHosts
		case req.Remove:
			if index < 0 {
				writeError(w, 409, "assignment no longer exists")
				return
			}
		default:
			switch req.Kind {
			case "website":
				next.Hosts = []string{req.Target}
			case "service":
				next.Hosts = assignment.ServiceHosts(req.Target)
			}
			if old.Group == next.Group && slices.Equal(old.Hosts, next.Hosts) {
				writeError(w, 422, "target already uses this group")
				return
			}
			next.PreviousGroup, next.PreviousHosts = old.Group, old.Hosts
		}
		if index >= 0 {
			st.rules = slices.Delete(st.rules, index, index+1)
		}
		if next.Group != "" {
			st.rules = append(st.rules, next)
		}
		hosts, processes, err := assignment.Targets(st.rules)
		if err != nil {
			writeError(w, 422, err.Error())
			return
		}
		compiled, err := s.compileProfileWithOptions(p, st.override, compiler.Options{GlobalPrependRules: st.global, Websites: hosts, Processes: processes})
		if err != nil {
			writeError(w, 422, redact.Text(err.Error()))
			return
		}
		if !commit {
			shared := req.Kind == "process" && website.SharedProcess(req.Target)
			warnings := redactWarnings(compiled.Warnings)
			if shared && next.Group != "" {
				warnings = append(warnings, "Shared executable: unrelated tabs or applications using the same name may also be routed.")
			}
			writeJSON(w, 200, map[string]any{"profile_id": p.ID, "profile_name": p.Name, "host": req.Host, "kind": req.Kind, "target": req.Target,
				"hosts": next.Hosts, "previous_hosts": old.Hosts, "shared_process": shared, "group": next.Group,
				"previous_group": old.Group, "revision": revision, "warnings": warnings})
			return
		}
		if !req.Remove && req.UndoChangeID == "" {
			next.ChangeID = strings.Replace(newProfileID(), "prof-", "route-", 1)
		}
		res, err := s.apply.ApplyYAMLLocked(ctx, apply.StagedRequest{
			ProfileID: p.ID, YAML: compiled.YAML, ConfigDir: s.resolveConfigDir(), Kernel: s.kernel,
			Commit: func(ctx context.Context) error {
				next.ChangedAt = time.Now().UTC()
				return assignment.Save(ctx, s.store, p.ID, next)
			},
			OnApplied: func(ctx context.Context, res apply.Result) {
				if res.Reloaded {
					s.refreshCollectorsFromKernel(ctx)
				}
				s.invalidateProfileMeta(p.ID)
				s.publishEvent(events.TypeProfileChanged, map[string]any{"profile_id": p.ID, "action": req.Kind, "reloaded": res.Reloaded})
			},
		})
		if err != nil {
			msg := redact.Text(err.Error())
			s.writeAudit(ctx, r, req.Kind+".apply", p.ID, nil, nil, "err", started, msg)
			writeError(w, 422, msg)
			return
		}
		// A stopped managed kernel can stage active.yaml without a live reload.
		live := res.Reloaded && s.mihomoClient() != nil
		s.writeAudit(ctx, r, req.Kind+".apply", p.ID, nil, map[string]any{"change_id": next.ChangeID, "reloaded": live, "removed": next.Group == "", "undo": req.UndoChangeID != ""}, "ok", started, "")
		writeJSON(w, 200, map[string]any{"reloaded": live, "change_id": next.ChangeID})
	}
}
