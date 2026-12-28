package main

import (
	"log/slog"
	"testing"

	"alerting-relay/internal/slack"
)

func TestParseLevel(t *testing.T) {
	cases := map[string]slog.Level{
		"debug":   slog.LevelDebug,
		"INFO":    slog.LevelInfo,
		"warn":    slog.LevelWarn,
		"warning": slog.LevelWarn,
		"error":   slog.LevelError,
		"":        slog.LevelInfo,
		"bogus":   slog.LevelInfo,
	}
	for in, want := range cases {
		if got := parseLevel(in); got != want {
			t.Errorf("parseLevel(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestResolveChannel(t *testing.T) {
	channels := map[string]ClusterChannels{
		"dev": {Alerting: "C-DEV-ALERTS", Notifications: "C-DEV-NOTIFS"},
	}
	route := routeFromChannels(channels)

	if ch, ok := resolveChannel(route, map[string]string{"cluster": "dev", "severity": "critical"}); !ok || ch != "C-DEV-ALERTS" {
		t.Fatalf("expected dev critical -> alerting channel, got %q, ok=%v", ch, ok)
	}
	if ch, ok := resolveChannel(route, map[string]string{"cluster": "dev", "severity": "high"}); !ok || ch != "C-DEV-ALERTS" {
		t.Fatalf("expected dev high -> alerting channel, got %q, ok=%v", ch, ok)
	}
	if ch, ok := resolveChannel(route, map[string]string{"cluster": "dev", "severity": "warning"}); !ok || ch != "C-DEV-ALERTS" {
		t.Fatalf("expected dev warning -> alerting channel, got %q, ok=%v", ch, ok)
	}
	if ch, ok := resolveChannel(route, map[string]string{"cluster": "dev"}); !ok || ch != "C-DEV-NOTIFS" {
		t.Fatalf("expected dev with no severity -> notifications channel, got %q, ok=%v", ch, ok)
	}
	if _, ok := resolveChannel(route, map[string]string{"cluster": "staging", "severity": "critical"}); ok {
		t.Fatalf("expected unknown cluster to have no channel")
	}

	channels["default"] = ClusterChannels{Alerting: "C-DEFAULT-ALERTS", Notifications: "C-DEFAULT-NOTIFS"}
	route = routeFromChannels(channels)
	if ch, ok := resolveChannel(route, map[string]string{"severity": "critical"}); !ok || ch != "C-DEFAULT-ALERTS" {
		t.Fatalf("expected no cluster label -> default alerting channel, got %q, ok=%v", ch, ok)
	}
	if ch, ok := resolveChannel(route, map[string]string{"cluster": "", "severity": "info"}); !ok || ch != "C-DEFAULT-NOTIFS" {
		t.Fatalf("expected empty cluster label -> default notifications channel, got %q, ok=%v", ch, ok)
	}
	if _, ok := resolveChannel(route, map[string]string{"cluster": "staging"}); ok {
		t.Fatalf("expected unknown cluster not to fall back to default")
	}
}

func TestResolveChannelsByNameOrID(t *testing.T) {
	index := channelIndex([]slack.Channel{
		{Name: "dev-alerts", ID: "C111"},
		{Name: "dev-notifs", ID: "C222"},
	})

	root := &Route{Channel: "dev-alerts", Routes: []*Route{ // one by name
		{Channel: "C222"},        // already an ID
		{Channel: "#dev-alerts"}, // name with a "#" prefix
	}}
	if err := resolveChannels(index, root); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if root.Channel != "C111" || root.Routes[0].Channel != "C222" || root.Routes[1].Channel != "C111" {
		t.Fatalf("expected all channels resolved to IDs, got %q %q %q", root.Channel, root.Routes[0].Channel, root.Routes[1].Channel)
	}
}

func TestResolveChannelsErrorsOnUnknownChannel(t *testing.T) {
	root := &Route{Routes: []*Route{{Channel: "does-not-exist"}}}
	if err := resolveChannels(channelIndex(nil), root); err == nil {
		t.Fatalf("expected error for a channel not found by name or ID")
	}
}

func TestResolveTeamsByHandleOrID(t *testing.T) {
	index := teamIndex([]slack.UserGroup{
		{Handle: "@platform-team", ID: "S111"},
	})

	resolved := resolveTeams(map[string]string{
		"platform":  "platform-team",  // by handle (without leading @)
		"devops":    "@platform-team", // by handle with a leading @
		"insurance": "S999",           // unknown, dropped with a warning
	}, index)

	if resolved["platform"] != "S111" {
		t.Fatalf("expected platform resolved to S111, got %#v", resolved)
	}
	if resolved["devops"] != "S111" {
		t.Fatalf("expected '@'-prefixed handle resolved to S111, got %#v", resolved)
	}
	if _, ok := resolved["insurance"]; ok {
		t.Fatalf("expected unresolved team to be dropped, got %#v", resolved)
	}
}

func TestResolveGrafanaURL(t *testing.T) {
	channels := routeFromChannels(map[string]ClusterChannels{
		"dev":  {GrafanaURL: "https://grafana-dev.example.com"},
		"prod": {},
	})

	if got := resolveGrafanaURL(channels, "https://grafana.example.com", map[string]string{"cluster": "dev"}); got != "https://grafana-dev.example.com" {
		t.Fatalf("expected per-cluster override, got %q", got)
	}
	if got := resolveGrafanaURL(channels, "https://grafana.example.com", map[string]string{"cluster": "prod"}); got != "https://grafana.example.com" {
		t.Fatalf("expected default when cluster has no override, got %q", got)
	}
	if got := resolveGrafanaURL(channels, "https://grafana.example.com", map[string]string{"cluster": "unknown"}); got != "https://grafana.example.com" {
		t.Fatalf("expected default for unknown cluster, got %q", got)
	}
}
