package main

import (
	"fmt"
	"slices"

	"ayinos/cmd/internal/registry"
)

// loadRegistry projects the declared skills onto each Envoy's runtime IAM.
func loadRegistry(dir string) (registry.Catalog, error) {
	r, err := registry.Read(dir)
	if err != nil {
		return r, err
	}
	for i := range r.Envoys {
		e := &r.Envoys[i]
		cap := e.IAM
		active := make([]string, 0, len(e.Persona.PreferredSkills))
		for _, id := range e.Persona.PreferredSkills {
			s, ok := r.Skills[id]
			if !ok {
				return r, fmt.Errorf("envoys/%s.yaml: unknown skill %s", e.Persona.ID, id)
			}
			if s.Lifecycle != "active" {
				e.Skipped = append(e.Skipped, registry.SkillSkip{ID: id, Reason: "lifecycle_" + s.Lifecycle})
				continue
			}
			for _, tool := range s.Tools {
				if !slices.Contains(cap.Tools, tool) {
					return r, fmt.Errorf("envoys/%s.yaml: skill %s exceeds IAM tools", e.Persona.ID, id)
				}
			}
			if *s.Floor > *cap.Rank {
				e.Skipped = append(e.Skipped, registry.SkillSkip{ID: id, Reason: "egress_floor_exceeds_max_egress_rank"})
				continue
			}
			active = append(active, id)
		}
		e.Persona.PreferredSkills = active
	}
	return r, nil
}
