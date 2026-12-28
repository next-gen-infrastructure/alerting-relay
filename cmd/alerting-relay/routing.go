package main

import (
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Route is one node of the routing tree, modelled on Alertmanager's: a
// route applies when all its matchers match the alert's labels; the first
// matching child (in order) takes over, otherwise the route itself decides.
// Channel and GrafanaURL are inherited from the parent when unset.
type Route struct {
	Matchers   []Matcher `yaml:"matchers"`
	Channel    string    `yaml:"channel"`
	GrafanaURL string    `yaml:"grafana_url"`
	Routes     []*Route  `yaml:"routes"`
}

// routingFile is the top-level layout of ROUTING_CONFIG.
type routingFile struct {
	Route       *Route `yaml:"route"`        // Alertmanager alerts
	ArgoCDRoute *Route `yaml:"argocd_route"` // Argo CD events; optional, falls back to Route
}

// Matcher is one Alertmanager-style label matcher: =, !=, =~ or !~.
// A missing label compares as "", exactly like Alertmanager.
type Matcher struct {
	Name  string
	Value string
	Neg   bool
	Re    *regexp.Regexp // nil for plain (in)equality
}

var matcherPattern = regexp.MustCompile(`^\s*([a-zA-Z_][a-zA-Z0-9_]*)\s*(=~|!~|!=|=)\s*(.*?)\s*$`)

func parseMatcher(s string) (Matcher, error) {
	m := matcherPattern.FindStringSubmatch(s)
	if m == nil {
		return Matcher{}, fmt.Errorf("invalid matcher %q (want label=\"value\", !=, =~ or !~)", s)
	}
	value := m[3]
	if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
		value = value[1 : len(value)-1]
	}
	mt := Matcher{Name: m[1], Value: value, Neg: m[2] == "!=" || m[2] == "!~"}
	if m[2] == "=~" || m[2] == "!~" {
		re, err := regexp.Compile("^(?:" + value + ")$") // anchored, like Alertmanager
		if err != nil {
			return Matcher{}, fmt.Errorf("matcher %q: %w", s, err)
		}
		mt.Re = re
	}
	return mt, nil
}

// UnmarshalYAML lets a matcher be written as a plain string: cluster="prod".
func (m *Matcher) UnmarshalYAML(n *yaml.Node) error {
	var s string
	if err := n.Decode(&s); err != nil {
		return err
	}
	parsed, err := parseMatcher(s)
	if err != nil {
		return err
	}
	*m = parsed
	return nil
}

func (m Matcher) matches(labels map[string]string) bool {
	v := labels[m.Name]
	var ok bool
	if m.Re != nil {
		ok = m.Re.MatchString(v)
	} else {
		ok = v == m.Value
	}
	return ok != m.Neg
}

func (r *Route) matches(labels map[string]string) bool {
	for _, m := range r.Matchers {
		if !m.matches(labels) {
			return false
		}
	}
	return true
}

// match walks the tree from r (assumed matching) and returns the channel and
// Grafana URL of the deepest matching route, inheriting unset values.
func (r *Route) match(labels map[string]string, channel, grafana string) (string, string) {
	if r.Channel != "" {
		channel = r.Channel
	}
	if r.GrafanaURL != "" {
		grafana = r.GrafanaURL
	}
	for _, c := range r.Routes {
		if c.matches(labels) {
			return c.match(labels, channel, grafana)
		}
	}
	return channel, grafana
}

// walk calls fn for every route in the tree.
func (r *Route) walk(fn func(*Route)) {
	fn(r)
	for _, c := range r.Routes {
		c.walk(fn)
	}
}

func loadRouting(path string) (alerts, argocd *Route, err error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	var f routingFile
	dec := yaml.NewDecoder(strings.NewReader(string(b)))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil {
		return nil, nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if f.Route == nil {
		return nil, nil, fmt.Errorf("%s: missing top-level \"route\"", path)
	}
	return f.Route, f.ArgoCDRoute, nil
}

// routeFromChannels converts the deprecated SLACK_CHANNELS map into a route
// tree with the same behaviour: severity critical/high/warning goes to
// "alerting", everything else to "notifications"; the "default" entry only
// catches alerts with no cluster label.
func routeFromChannels(channels map[string]ClusterChannels) *Route {
	root := &Route{}
	names := make([]string, 0, len(channels))
	for name := range channels {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		cc := channels[name]
		value := name
		if name == "default" {
			value = "" // no cluster label
		}
		cluster, _ := parseMatcher(fmt.Sprintf("cluster=%q", value))
		sev, _ := parseMatcher(`severity=~"critical|high|warning"`)
		r := &Route{Matchers: []Matcher{cluster}, Channel: cc.Notifications, GrafanaURL: cc.GrafanaURL}
		if cc.Alerting != "" {
			r.Routes = []*Route{{Matchers: []Matcher{sev}, Channel: cc.Alerting}}
		}
		root.Routes = append(root.Routes, r)
	}
	return root
}
