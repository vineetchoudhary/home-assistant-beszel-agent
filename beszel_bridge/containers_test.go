package main

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
)

const containerSystem = "sys000000000001"

type testContainer struct {
	id, name string
	age      time.Duration // Since the Hub last saw it.
}

func containerRecords(now time.Time, containers ...testContainer) collectionResult {
	result := collectionResult{Complete: true}
	for _, container := range containers {
		raw, _ := json.Marshal(map[string]any{"id": container.id, "system": containerSystem, "name": container.name, "status": "Up 2 hours", "memory": 128, "updated": now.Add(-container.age).UnixMilli()})
		result.Rows = append(result.Rows, obj(raw))
	}
	return result
}

// containerLab runs container inventories through tracking and publication.
type containerLab struct {
	t   *testing.T
	s   *service
	p   *recordingPublisher
	now time.Time
}

func newContainerLab(t *testing.T) *containerLab {
	t.Helper()
	lab := &containerLab{t: t, now: time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC)}
	lab.s, lab.p = telemetryService(t, newTelemetry(testConfig(), System{ID: containerSystem}, lab.now))
	lab.s.now = func() time.Time { return lab.now }
	return lab
}

func (l *containerLab) sync(containers ...testContainer) *telemetry {
	l.t.Helper()
	system := System{ID: containerSystem, Name: "Server", Status: "up"}
	b := newTelemetry(l.s.cfg.forSystem(system.ID), system, l.now)
	records, identities := l.s.state.trackContainers(system.ID, containerRecords(l.now, containers...), b.cfg.excludedComponents, l.now)
	b.containers = identities
	names := []map[string]any{}
	for _, container := range containers {
		if container.age == 0 {
			names = append(names, map[string]any{"n": container.name, "b": []int{100, 200}})
		}
	}
	raw, _ := json.Marshal(map[string]any{"system": system.ID, "type": "1m", "created": l.now.Format(time.RFC3339Nano), "stats": names})
	b.containerMetrics(records, collectionResult{Complete: true, Rows: []rawObject{obj(raw)}})
	global := l.s.cfg
	l.s.cfg = b.cfg
	defer func() { l.s.cfg = global }()
	if err := l.s.publishTelemetry(system, b); err != nil {
		l.t.Fatal(err)
	}
	return b
}

// restart reloads the manifest from disk, as after an app update.
func (l *containerLab) restart() {
	l.t.Helper()
	state, err := loadState(l.s.dir)
	if err != nil {
		l.t.Fatal(err)
	}
	l.s.state, l.s.published, l.s.messages = state, map[string]string{}, nil
}

func (l *containerLab) identities() []string {
	found := map[string]bool{}
	for _, entity := range l.s.state.Topics {
		found[strings.TrimPrefix(entity.Component, "containers:")] = true
	}
	return slices.Sorted(maps.Keys(found))
}

func (l *containerLab) requireIdentities(why string, want ...string) {
	l.t.Helper()
	sort.Strings(want)
	if got := l.identities(); !slices.Equal(got, want) {
		l.t.Fatalf("%s: got %q, want %q", why, got, want)
	}
}

func TestRecreatedContainerKeepsItsEntities(t *testing.T) {
	l := newContainerLab(t)
	l.sync(testContainer{id: "aaaaaaaaaaaa", name: "plex"})
	l.requireIdentities("new container", "name:plex")
	discovered := maps.Clone(l.s.state.Topics)
	root := l.s.state.hostRoot(containerSystem) + "/" + metricKey("containers", "name:plex", "status")

	// An image update. The Hub lists the replaced container for ten more minutes.
	l.now = l.now.Add(time.Minute)
	l.p.messages = nil
	b := l.sync(testContainer{"aaaaaaaaaaaa", "plex", time.Minute}, testContainer{id: "bbbbbbbbbbbb", name: "plex"})
	if !reflect.DeepEqual(l.s.state.Topics, discovered) {
		t.Fatal("recreating a container changed its entities")
	}
	for _, message := range l.p.messages {
		if strings.HasSuffix(message.topic, "/config") {
			t.Fatal("recreating a container changed its discovery", message.topic)
		}
	}
	var attributes map[string]any
	if err := json.Unmarshal([]byte(l.p.last(root+"/attributes")), &attributes); err != nil || attributes["container_id"] != "bbbbbbbbbbbb" {
		t.Fatal("entity does not describe the current container", attributes, err)
	}
	// The replaced record must not make the name ambiguous for traffic rates.
	if r := requireValue(t, b, "containers", "name:plex", "receive", "200"); !r.Source.Equal(l.now) {
		t.Fatal("traffic of the new container is not current")
	}
	l.restart()
	l.now = l.now.Add(6 * time.Minute)
	l.sync(testContainer{id: "cccccccccccc", name: "plex"})
	l.requireIdentities("second update after a restart", "name:plex")
}

func TestUpgradedManifestKeepsItsContainerEntities(t *testing.T) {
	l := newContainerLab(t)
	// Earlier versions identified containers by Docker ID and tracked no owners.
	b := newTelemetry(l.s.cfg, System{ID: containerSystem, Name: "Server", Status: "up"}, l.now)
	b.containerMetrics(containerRecords(l.now, testContainer{id: "aaaaaaaaaaaa", name: "plex"}), collectionResult{Complete: true})
	if err := l.s.publishTelemetry(b.system, b); err != nil {
		t.Fatal(err)
	}
	before := maps.Clone(l.s.state.Topics)
	l.restart()
	l.sync(testContainer{id: "aaaaaaaaaaaa", name: "plex"}, testContainer{id: "dddddddddddd", name: "web"})
	l.requireIdentities("upgrade", "aaaaaaaaaaaa", "name:web")
	for topic := range before {
		if _, kept := l.s.state.Topics[topic]; !kept {
			t.Fatal("upgrade replaced an existing entity", topic)
		}
	}
	l.now = l.now.Add(time.Minute)
	l.sync(testContainer{id: "bbbbbbbbbbbb", name: "plex"}, testContainer{id: "dddddddddddd", name: "web"})
	l.requireIdentities("image update after the upgrade", "aaaaaaaaaaaa", "name:web")

	// Also when the image update happened while the Bridge was being upgraded.
	offline := newContainerLab(t)
	offline.s.state.Topics = before
	if err := offline.s.state.save(offline.s.dir); err != nil {
		t.Fatal(err)
	}
	offline.restart()
	offline.sync(testContainer{id: "cccccccccccc", name: "plex"})
	offline.requireIdentities("image update during the upgrade", "aaaaaaaaaaaa")

	// A stopped container's discovery is removed after the grace period. Home
	// Assistant restores the entity if the same ID returns within 30 days.
	stop := func(pause time.Duration) {
		t.Helper()
		l.sync(testContainer{id: "dddddddddddd", name: "web"})
		l.now = l.now.Add(6 * time.Minute)
		l.sync(testContainer{id: "dddddddddddd", name: "web"})
		l.requireIdentities("stopped container", "name:web")
		l.now = l.now.Add(pause)
		l.sync(testContainer{id: "dddddddddddd", name: "web"})
		l.restart()
	}
	stop(24 * time.Hour)
	l.sync(testContainer{id: "eeeeeeeeeeee", name: "plex"}, testContainer{id: "dddddddddddd", name: "web"})
	l.requireIdentities("started again the next day", "aaaaaaaaaaaa", "name:web")
	stop(containerMemory)
	l.sync(testContainer{id: "ffffffffffff", name: "plex"}, testContainer{id: "dddddddddddd", name: "web"})
	l.requireIdentities("started again after Home Assistant forgot it", "name:plex", "name:web")
	// Identities that the name recreates need no memory of their own.
	l.sync()
	l.now = l.now.Add(6 * time.Minute)
	l.sync()
	l.sync()
	if len(l.s.state.Containers) != 0 {
		t.Fatal("manifest keeps containers that can be recognized without it", l.s.state.Containers)
	}
}

func TestContainerIdentityRules(t *testing.T) {
	now := time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC)
	type inventory []testContainer
	for name, test := range map[string]struct {
		before, after inventory
		want          map[string]string
	}{
		"rename keeps the entity":                    {inventory{{id: "a", name: "plex"}}, inventory{{id: "a", name: "media"}}, map[string]string{"a": "name:plex"}},
		"renamed old container leaves its name":      {inventory{{id: "a", name: "plex"}}, inventory{{id: "a", name: "plex-old"}, {id: "b", name: "plex"}}, map[string]string{"a": "name:plex-old", "b": "name:plex"}},
		"swapped names follow the names":             {inventory{{id: "a", name: "blue"}, {id: "b", name: "green"}}, inventory{{id: "a", name: "green"}, {id: "b", name: "blue"}}, map[string]string{"a": "name:green", "b": "name:blue"}},
		"containers sharing a name stay apart":       {nil, inventory{{id: "a", name: "web"}, {id: "b", name: "web"}}, map[string]string{"a": "a", "b": "b"}},
		"a second container does not take the first": {inventory{{id: "b", name: "web"}}, inventory{{id: "a", name: "web"}, {id: "b", name: "web"}}, map[string]string{"a": "a", "b": "name:web"}},
		"unnamed containers use their ID":            {nil, inventory{{id: "a"}, {id: "b"}}, map[string]string{"a": "a", "b": "b"}},
		"replaced record is left out":                {nil, inventory{{"a", "plex", time.Minute}, {id: "b", name: "plex"}}, map[string]string{"b": "name:plex"}},
		"stopped container keeps its old record":     {nil, inventory{{"a", "plex", 5 * time.Minute}, {id: "b", name: "web"}}, map[string]string{"a": "name:plex", "b": "name:web"}},
	} {
		t.Run(name, func(t *testing.T) {
			state, _ := loadState(t.TempDir())
			if test.before != nil {
				state.trackContainers(containerSystem, containerRecords(now, test.before...), nil, now)
			}
			for poll := 0; poll < 3; poll++ {
				records, got := state.trackContainers(containerSystem, containerRecords(now, test.after...), nil, now)
				if !maps.Equal(got, test.want) || len(records.Rows) != len(test.want) {
					t.Fatalf("poll %d: got %v, want %v", poll, got, test.want)
				}
			}
		})
	}
	// A record whose time cannot be read is not proof of a replacement.
	state, _ := loadState(t.TempDir())
	records := containerRecords(now, testContainer{id: "a", name: "web"}, testContainer{id: "b", name: "web"})
	records.Rows[0]["updated"] = json.RawMessage(`"changed"`)
	if kept, identities := state.trackContainers(containerSystem, records, nil, now); len(kept.Rows) != 2 || identities["a"] == identities["b"] {
		t.Fatal("malformed record was treated as replaced", identities)
	}
	// A partial inventory neither forgets a container nor starts its expiry.
	state, _ = loadState(t.TempDir())
	state.Containers[containerSystem+"/legacy"] = containerOwner{Name: "plex", ID: "legacy"}
	state.trackContainers(containerSystem, collectionResult{}, nil, now)
	if owner := state.Containers[containerSystem+"/legacy"]; owner.Name != "plex" || !owner.Missing.IsZero() {
		t.Fatal("incomplete inventory changed a container's owner", owner)
	}
}

func TestContainerSelectionSurvivesRecreation(t *testing.T) {
	// The interface saves the identity it shows, earlier versions the Docker ID.
	for name, excluded := range map[string]string{"identity": "containers:name:plex", "Docker ID": "containers:aaaaaaaaaaaa"} {
		t.Run(name, func(t *testing.T) {
			l := newContainerLab(t)
			l.s.cfg.SystemRules = map[string]systemRule{containerSystem: {ExcludedComponents: []string{excluded}}}
			if err := l.s.cfg.validate(); err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{"aaaaaaaaaaaa", "bbbbbbbbbbbb", "cccccccccccc"} {
				l.sync(testContainer{id: id, name: "plex"}, testContainer{id: "dddddddddddd", name: "web"})
				l.requireIdentities("excluded container "+id, "name:web")
				l.now = l.now.Add(time.Minute)
				l.restart()
			}
		})
	}
	for pattern, want := range map[string][]string{
		"n*":     {"name:plex", "name:web"}, // Not the internal identity prefix.
		"p*":     {"name:web"},
		"dddd*":  {"name:plex"},
		"name:*": {"name:plex", "name:web"},
	} {
		l := newContainerLab(t)
		l.s.cfg.ComponentFilters = map[string]componentFilter{"containers": {Exclude: []string{pattern}}}
		l.sync(testContainer{id: "aaaaaaaaaaaa", name: "plex"}, testContainer{id: "dddddddddddd", name: "web"})
		l.requireIdentities("exclude pattern "+pattern, want...)
	}
}

func TestRenamedContainerFollowsFiltersForItsNewName(t *testing.T) {
	for name, test := range map[string]struct {
		filter        componentFilter
		before, after []string
	}{
		"leaves an exclusion": {componentFilter{Exclude: []string{"plex"}}, nil, []string{"name:plex"}},
		"enters an exclusion": {componentFilter{Exclude: []string{"media"}}, []string{"name:plex"}, nil},
		"leaves an inclusion": {componentFilter{Include: []string{"plex"}}, []string{"name:plex"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			l := newContainerLab(t)
			l.s.cfg.ComponentFilters = map[string]componentFilter{"containers": test.filter}
			l.sync(testContainer{id: "aaaaaaaaaaaa", name: "plex"})
			l.requireIdentities("before the rename", append([]string{}, test.before...)...)
			for poll := 0; poll < 2; poll++ {
				l.now = l.now.Add(time.Minute)
				l.sync(testContainer{id: "aaaaaaaaaaaa", name: "media"})
				l.requireIdentities("after the rename", append([]string{}, test.after...)...)
			}
		})
	}
}

func TestRemovingDiscoveryRemembersOnlyDockerIDIdentities(t *testing.T) {
	dir := t.TempDir()
	state, _ := loadState(dir)
	_ = state.initialize(HubInfo{Key: "ssh-ed25519 stable"}, "homeassistant", "tcp://broker:1883")
	state.Containers = map[string]containerOwner{
		containerSystem + "/aaaaaaaaaaaa": {Name: "plex", ID: "bbbbbbbbbbbb"},
		containerSystem + "/name:web":     {Name: "web", ID: "cccccccccccc"},
	}
	if err := state.removeManifest(dir); err != nil {
		t.Fatal(err)
	}
	kept, err := loadState(dir)
	if err != nil || kept.Namespace != "" || kept.Broker != "" || len(kept.Topics) != 0 || len(kept.Containers) != 1 {
		t.Fatal("removed discovery left more than the identities it alone knows", kept, err)
	}
	if err := kept.initialize(HubInfo{Key: "ssh-ed25519 another"}, "other", "tcp://other:1883"); err != nil {
		t.Fatal("remembered containers block another connection", err)
	}
	if _, identities := kept.trackContainers(containerSystem, containerRecords(time.Now(), testContainer{id: "dddddddddddd", name: "plex"}), nil, time.Now()); identities["dddddddddddd"] != "aaaaaaaaaaaa" {
		t.Fatal("resumed Bridge gave the container another identity", identities)
	}
	// Containers of a system that left the Hub expire as well.
	lab := newContainerLab(t)
	lab.s.state.Containers = map[string]containerOwner{containerSystem + "/aaaaaaaaaaaa": {Name: "plex", ID: "aaaaaaaaaaaa"}}
	for _, step := range []struct {
		after time.Duration
		want  int
	}{{0, 1}, {24 * time.Hour, 1}, {containerMemory, 0}} {
		lab.now = lab.now.Add(step.after)
		if err := lab.s.reconcile(map[string]bool{}, lab.now, true); err != nil {
			t.Fatal(err)
		}
		if len(lab.s.state.Containers) != step.want {
			t.Fatalf("removed system keeps %d containers, want %d", len(lab.s.state.Containers), step.want)
		}
	}
}
