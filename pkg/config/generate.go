package config

import (
	"bytes"
	"fmt"
	"sort"

	"gopkg.in/yaml.v3"
)

// ResolveSnapshot turns the lean registry plus the org snapshot into the
// CIStatusConfig that consumers (chai-bot tasks, rosa-eng-dashboard) read.
// A stopgap entry shadows an org team of the same name until it is deleted.
func ResolveSnapshot(lean *LeanCIStatusConfig, snap *OrgSnapshot) (*CIStatusConfig, error) {
	cfg := &CIStatusConfig{
		SippyURL:             lean.SippyURL,
		ComponentProwFilters: lean.ComponentProwFilters,
	}

	teams := map[string]*JiraTeam{}
	for i, lc := range lean.Categories {
		if lc.Team == "" {
			return nil, fmt.Errorf("category[%d] %s: missing team", i, lc.ID)
		}
		cacheKey := lc.Team + "/" + lc.Pod
		jt, ok := teams[cacheKey]
		if !ok {
			var err error
			jt, err = resolveTeam(lean, snap, lc.Team, lc.Pod)
			if err != nil {
				return nil, fmt.Errorf("category %s: %w", lc.ID, err)
			}
			teams[cacheKey] = jt
		}

		resolved := *jt
		if lc.SlackChannel != "" {
			resolved.SlackChannel = lc.SlackChannel
		}
		if lc.SlackAlias != "" {
			resolved.SlackAlias = lc.SlackAlias
		}

		cat := StatusCategory{
			ID:         lc.ID,
			Name:       lc.Name,
			Scope:      lc.Scope,
			Components: lc.Components,
			ProwFilter: lc.ProwFilter,
			Team:       &resolved,
			Labels:     lc.Labels,
		}
		cat.Gating = lc.Gating
		for _, lj := range lc.Jobs {
			cat.Jobs = append(cat.Jobs, StatusJob{
				Name:      lj.Name,
				ProwJob:   lj.ProwJob,
				Gating:    lj.Gating,
				Informing: lj.Informing,
				Labels:    lj.Labels,
			})
		}
		cfg.Categories = append(cfg.Categories, cat)
	}
	return cfg, nil
}

// resolveTeam resolves a lean `team:` (+ optional `pod:`) reference to team
// identity. Stopgaps shadow org teams of the same name until deleted. With a
// pod selector, the pod's Jira team provides ID and name while the team file
// provides the slack channel (single-file teams carry no per-pod channels).
func resolveTeam(lean *LeanCIStatusConfig, snap *OrgSnapshot, name, pod string) (*JiraTeam, error) {
	if s, ok := lean.Stopgaps[name]; ok {
		if pod != "" {
			return nil, fmt.Errorf("stopgap %q carries no pods (delete the stopgap and reference the org pod directly)", name)
		}
		return &JiraTeam{
			ID:           s.JiraTeamID,
			Name:         s.DisplayName,
			SlackChannel: s.SlackChannel,
			SlackAlias:   s.SlackAlias,
		}, nil
	}
	t, ok := snap.Teams[name]
	if !ok {
		return nil, fmt.Errorf("team %q not in org snapshot or stopgaps (run `make configs-snapshot` if the org repo changed)", name)
	}
	if pod != "" {
		p, ok := t.Pods[pod]
		if !ok {
			return nil, fmt.Errorf("team %q has no pod %q (pods: %v; run `make configs-snapshot` if the org repo changed)", name, pod, sortedKeys(t.Pods))
		}
		return &JiraTeam{
			ID:           p.JiraTeamID,
			Name:         p.DisplayName,
			SlackChannel: t.SlackChannel,
		}, nil
	}
	return &JiraTeam{
		ID:           t.JiraTeamID,
		Name:         t.DisplayName,
		SlackChannel: t.SlackChannel,
	}, nil
}

func sortedKeys(m map[string]OrgPod) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// MarshalCIStatus renders a resolved registry deterministically. Both
// configgen and the lint test use this, so their output always matches.
func MarshalCIStatus(cfg *CIStatusConfig) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(cfg); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// MarshalOrgSnapshot renders a snapshot deterministically (map keys and
// lists are sorted before reaching here; only GeneratedAt varies).
func MarshalOrgSnapshot(snap *OrgSnapshot) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(snap); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
