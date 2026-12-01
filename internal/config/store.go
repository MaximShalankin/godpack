package config

import "sync"

// Store is the single owner of the live config snapshot.
// Readers take a deep-cloned Snapshot(); writers go through Replace or the
// file-level Update. Once call sites migrate to Store (Р3.1б), ad-hoc
// loadConfig re-reads and the per-subsystem reload globals
// (automationCfg / interpLive / liveConfigReload) are retired (Р3.1в).
type Store struct {
	mu  sync.RWMutex
	cfg *Config
}

// NewStore creates a Store around an initial snapshot (may be nil until
// the first successful load).
func NewStore(initial *Config) *Store {
	return &Store{cfg: initial}
}

// Snapshot returns a deep clone of the current config. Mutating the
// returned value never affects the store or other snapshots — the clone
// copies all maps and slices (SessionInfo pointers included).
func (s *Store) Snapshot() *Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.cfg == nil {
		return nil
	}
	return cloneConfig(s.cfg)
}

// Replace swaps the current snapshot (after a successful save or reload).
func (s *Store) Replace(cfg *Config) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg = cfg
}

// cloneConfig builds a fully independent copy: struct fields by value,
// Sessions as a new map with new SessionInfo values, Backends as a new
// map of new maps, PeakWindows with copied slices, Automations as a
// copied slice, Feed.Record re-allocated.
func cloneConfig(c *Config) *Config {
	if c == nil {
		return nil
	}
	out := *c

	if c.Sessions != nil {
		out.Sessions = make(map[string]*SessionInfo, len(c.Sessions))
		for k, v := range c.Sessions {
			if v == nil {
				out.Sessions[k] = nil
				continue
			}
			si := *v
			out.Sessions[k] = &si
		}
	}

	if c.Backends != nil {
		out.Backends = make(map[string]map[string]string, len(c.Backends))
		for k, v := range c.Backends {
			nv := make(map[string]string, len(v))
			for ek, ev := range v {
				nv[ek] = ev
			}
			out.Backends[k] = nv
		}
	}

	if c.BackendModels != nil {
		out.BackendModels = make(map[string]map[string]map[string]string, len(c.BackendModels))
		for b, mm := range c.BackendModels {
			nb := make(map[string]map[string]string, len(mm))
			for alias, env := range mm {
				na := make(map[string]string, len(env))
				for k, v := range env {
					na[k] = v
				}
				nb[alias] = na
			}
			out.BackendModels[b] = nb
		}
	}

	if c.PeakWindows != nil {
		out.PeakWindows = make(map[string][]PeakWindow, len(c.PeakWindows))
		for k, v := range c.PeakWindows {
			nv := make([]PeakWindow, len(v))
			copy(nv, v)
			out.PeakWindows[k] = nv
		}
	}

	if len(c.Automations) > 0 {
		out.Automations = make([]Automation, len(c.Automations))
		copy(out.Automations, c.Automations)
		// Trigger/Action are value fields, but their slice fields need copies.
		for i := range out.Automations {
			a := &out.Automations[i]
			if len(a.Trigger.Days) > 0 {
				d := make([]string, len(a.Trigger.Days))
				copy(d, a.Trigger.Days)
				a.Trigger.Days = d
			}
			if len(a.Trigger.Kinds) > 0 {
				k := make([]string, len(a.Trigger.Kinds))
				copy(k, a.Trigger.Kinds)
				a.Trigger.Kinds = k
			}
			if len(a.Action.AllowedTools) > 0 {
				t := make([]string, len(a.Action.AllowedTools))
				copy(t, a.Action.AllowedTools)
				a.Action.AllowedTools = t
			}
			if len(a.Action.Import) > 0 {
				imp := make([]string, len(a.Action.Import))
				copy(imp, a.Action.Import)
				a.Action.Import = imp
			}
			// instance-поля: указатели не должны разделяться
			// между снапшотами.
			if a.Action.MaxTokens != nil {
				v := *a.Action.MaxTokens
				a.Action.MaxTokens = &v
			}
			if a.Action.KeepOnFailure != nil {
				v := *a.Action.KeepOnFailure
				a.Action.KeepOnFailure = &v
			}
			if a.Action.RetentionDays != nil {
				v := *a.Action.RetentionDays
				a.Action.RetentionDays = &v
			}
			if a.Action.MaxAgeHours != nil {
				v := *a.Action.MaxAgeHours
				a.Action.MaxAgeHours = &v
			}
			if a.Action.MaxReuseRuns != nil {
				v := *a.Action.MaxReuseRuns
				a.Action.MaxReuseRuns = &v
			}
			if a.Action.ResetForce != nil {
				v := *a.Action.ResetForce
				a.Action.ResetForce = &v
			}
		}
	}

	if c.Feed.Record != nil {
		r := *c.Feed.Record
		out.Feed.Record = &r
	}

	if c.Interpreter.Triggers != nil {
		t := make(map[string]bool, len(c.Interpreter.Triggers))
		for k, v := range c.Interpreter.Triggers {
			t[k] = v
		}
		out.Interpreter.Triggers = t
	}

	if c.Addons != nil {
		out.Addons = make(map[string]AddonConfig, len(c.Addons))
		for k, v := range c.Addons {
			if v.Settings != nil {
				v.Settings = cloneAnyMap(v.Settings)
			}
			out.Addons[k] = v
		}
	}

	if c.Pins.Enabled != nil {
		e := *c.Pins.Enabled
		out.Pins.Enabled = &e
	}
	if len(c.Pins.Wires) > 0 {
		out.Pins.Wires = make([]WireConfig, len(c.Pins.Wires))
		copy(out.Pins.Wires, c.Pins.Wires)
		for i := range out.Pins.Wires {
			w := &out.Pins.Wires[i]
			if w.Enabled != nil {
				e := *w.Enabled
				w.Enabled = &e
			}
			w.Match = cloneAnyMap(w.Match)
			w.Payload = cloneAnyMap(w.Payload)
		}
	}

	if len(c.Instance.HeavyExclude) > 0 {
		out.Instance.HeavyExclude = append([]string(nil), c.Instance.HeavyExclude...)
	}

	if c.Permissions.Projects != nil {
		out.Permissions.Projects = make(map[string]ProjectPermissions, len(c.Permissions.Projects))
		for name, p := range c.Permissions.Projects {
			p.Pins.Deny = append([]string(nil), p.Pins.Deny...)
			p.Pins.Dangerous = append([]string(nil), p.Pins.Dangerous...)
			if p.Sessions != nil {
				sessions := make(map[string]SessionPermissions, len(p.Sessions))
				for sname, sp := range p.Sessions {
					sp.Pins.Deny = append([]string(nil), sp.Pins.Deny...)
					sp.Pins.Dangerous = append([]string(nil), sp.Pins.Dangerous...)
					sessions[sname] = sp
				}
				p.Sessions = sessions
			}
			out.Permissions.Projects[name] = p
		}
	}

	return &out
}

// cloneAnyMap — рекурсивная копия map[string]any: config-значения могут
// содержать вложенные map/slice (настройки аддонов, match/payload проводов).
func cloneAnyMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = cloneAny(v)
	}
	return out
}

func cloneAny(v any) any {
	switch x := v.(type) {
	case map[string]any:
		return cloneAnyMap(x)
	case []any:
		out := make([]any, len(x))
		for i := range x {
			out[i] = cloneAny(x[i])
		}
		return out
	default:
		return v
	}
}
