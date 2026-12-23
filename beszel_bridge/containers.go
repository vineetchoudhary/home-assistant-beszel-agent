package main

import (
	"slices"
	"sort"
	"strings"
	"time"
)

// Home Assistant restores a removed entity's ID, name, area and enable state if
// its unique ID returns within 30 days.
const containerMemory = 30 * 24 * time.Hour

const containerNamePrefix = "name:"

// containerOwner is the container that last supplied a container identity.
type containerOwner struct {
	Name    string    `json:"name,omitempty"`
	ID      string    `json:"id"`
	Missing time.Time `json:"missing,omitzero"`
}

// adoptContainers tracks the identities of an older manifest, which are Docker
// IDs. Their entities keep those identities.
func (s *State) adoptContainers() {
	for _, entity := range s.Topics {
		identity, isContainer := strings.CutPrefix(entity.Component, "containers:")
		if !isContainer || identity == "" || entity.Definition == nil {
			continue
		}
		key := entity.System + "/" + identity
		owner, tracked := s.Containers[key]
		if tracked && owner.Name != "" {
			continue
		}
		if !tracked {
			owner.ID = identity
		}
		if label := componentDescriptionFor("containers", entity.Component, entity.Definition.Name, nil); label.namePriority > 0 {
			owner.Name = label.Name
		}
		s.Containers[key] = owner
	}
}

// trackContainers gives every container an identity that survives its
// replacement. The Hub keys container records by Docker ID, which changes with
// each image update, while the name normally stays.
//
// It returns the current records and their identities by record ID. The Hub
// keeps the record of a replaced container for ten minutes. All containers in
// one Hub update share its time, so an older record with the same name has been
// replaced and is left out.
func (s *State) trackContainers(system string, result collectionResult, excluded []string, now time.Time) (collectionResult, map[string]string) {
	newest := map[string]time.Time{}
	for _, row := range result.Rows {
		if name, updated := row.text("name"), recordTime(row, "updated"); updated.After(newest[name]) {
			newest[name] = updated
		}
	}
	rows, named := []rawObject{}, map[string]int{}
	for _, row := range result.Rows {
		name, updated := row.text("name"), recordTime(row, "updated")
		if name != "" && !updated.IsZero() && updated.Before(newest[name]) {
			continue
		}
		rows = append(rows, row)
		named[name]++
	}
	result.Rows = rows

	owners, order := map[string]containerOwner{}, []string{}
	for key, owner := range s.Containers {
		if identity, found := strings.CutPrefix(key, system+"/"); found {
			owners[identity] = owner
			order = append(order, identity)
		}
	}
	// Prefer an identity in use over one whose container disappeared earlier.
	sort.Slice(order, func(i, j int) bool {
		a, b := owners[order[i]].Missing, owners[order[j]].Missing
		if a.IsZero() != b.IsZero() {
			return a.IsZero()
		}
		if !a.Equal(b) {
			return a.After(b)
		}
		return order[i] < order[j]
	})
	identities, claimed := map[string]string{}, map[string]bool{}
	claim := func(accept func(id, name string, owner containerOwner) bool) {
		for _, row := range rows {
			id, name := row.text("id"), row.text("name")
			if identities[id] != "" {
				continue
			}
			for _, identity := range order {
				if !claimed[identity] && accept(id, name, owners[identity]) {
					identities[id], claimed[identity] = identity, true
					break
				}
			}
		}
	}
	// The same container, then its replacement, then the same one renamed. Names
	// that several containers share cannot tell which one was replaced.
	claim(func(id, name string, owner containerOwner) bool { return owner.ID == id && owner.Name == name })
	claim(func(_, name string, owner containerOwner) bool {
		return name != "" && named[name] == 1 && owner.Name == name
	})
	claim(func(id, _ string, owner containerOwner) bool { return owner.ID == id })
	for _, row := range rows {
		id, name := row.text("id"), row.text("name")
		if identities[id] == "" {
			identity := containerNamePrefix + name
			owner, tracked := owners[identity]
			// Component exclusions saved by earlier versions name the Docker ID.
			if name == "" || named[name] != 1 || claimed[identity] || (tracked && owner.Name != name) || slices.Contains(excluded, "containers:"+id) {
				identity = id
			}
			if claimed[identity] {
				identity = id + "/" + name
			}
			identities[id], claimed[identity] = identity, true
		}
		s.Containers[system+"/"+identities[id]] = containerOwner{Name: name, ID: id}
	}
	if result.Complete {
		discovered := map[string]bool{}
		for _, entity := range s.Topics {
			if entity.System == system {
				discovered[entity.Component] = true
			}
		}
		for identity, owner := range owners {
			if component := "containers:" + identity; !claimed[identity] {
				s.missContainer(system+"/"+identity, owner, discovered[component] || slices.Contains(excluded, component), now)
			}
		}
	}
	return result, identities
}

// missContainer notes an identity without a container. The name recreates most
// identities. Others are remembered for as long as Home Assistant remembers
// their entities.
func (s *State) missContainer(key string, owner containerOwner, keep bool, now time.Time) {
	if owner.Missing.IsZero() {
		owner.Missing = now
	}
	if !keep && (owner.recreatable(key) || now.Sub(owner.Missing) >= containerMemory) {
		delete(s.Containers, key)
		return
	}
	s.Containers[key] = owner
}

func (o containerOwner) recreatable(key string) bool {
	_, identity, _ := strings.Cut(key, "/")
	return identity == containerNamePrefix+o.Name
}
