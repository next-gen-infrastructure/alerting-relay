package main

import (
	"os"
	"path/filepath"
	"testing"
)

const testRouting = `
route:
  channel: "#catch-all"
  routes:
    - matchers: [cluster="prod"]
      grafana_url: https://grafana.prod
      channel: "#prod-notifications"
      routes:
        - matchers: [namespace=~"payments|billing", severity=~"critical|high|warning"]
          channel: "#pay-alerts"
        - matchers: [namespace=~"payments|billing"]
          channel: "#pay-notifications"
        - matchers: [severity=~"critical|high|warning"]
          channel: "#prod-alerts"
    - matchers: [namespace!="kube-system"]
      channel: "#others"
`

func TestRouting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "routing.yaml")
	if err := os.WriteFile(path, []byte(testRouting), 0o600); err != nil {
		t.Fatal(err)
	}
	root, _, err := loadRouting(path)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		labels  map[string]string
		want    string
		grafana string
	}{
		{map[string]string{"cluster": "prod", "namespace": "payments", "severity": "critical"}, "#pay-alerts", "https://grafana.prod"},
		{map[string]string{"cluster": "prod", "namespace": "billing", "severity": "info"}, "#pay-notifications", "https://grafana.prod"},
		{map[string]string{"cluster": "prod", "namespace": "web", "severity": "warning"}, "#prod-alerts", "https://grafana.prod"},
		{map[string]string{"cluster": "prod", "namespace": "web"}, "#prod-notifications", "https://grafana.prod"}, // inherits parent
		{map[string]string{"cluster": "dev", "namespace": "web"}, "#others", ""},
		{map[string]string{"cluster": "dev", "namespace": "kube-system"}, "#catch-all", ""}, // != excludes it
		{map[string]string{}, "#others", ""}, // missing label == ""
	}
	for _, c := range cases {
		got, ok := resolveChannel(root, c.labels)
		if !ok || got != c.want {
			t.Errorf("%v -> %q ok=%v, want %q", c.labels, got, ok, c.want)
		}
		if g := resolveGrafanaURL(root, "", c.labels); g != c.grafana {
			t.Errorf("%v grafana %q, want %q", c.labels, g, c.grafana)
		}
	}
}

func TestParseMatcherErrors(t *testing.T) {
	for _, s := range []string{`cluster`, `cluster~"x"`, `a=~"("`, `1a="x"`} {
		if _, err := parseMatcher(s); err == nil {
			t.Errorf("expected error for %q", s)
		}
	}
}

func TestLoadRoutingRejectsUnknownField(t *testing.T) {
	path := filepath.Join(t.TempDir(), "r.yaml")
	if err := os.WriteFile(path, []byte("route:\n  chanel: x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadRouting(path); err == nil {
		t.Fatal("expected error for typo'd field")
	}
}

func TestArgoCDRoute(t *testing.T) {
	path := filepath.Join(t.TempDir(), "r.yaml")
	y := "route:\n  channel: \"#alerts\"\nargocd_route:\n  channel: \"#deploys\"\n  routes:\n    - matchers: [cluster=\"prod\", app=~\"pay-.*\"]\n      channel: \"#deploys-pay\"\n"
	if err := os.WriteFile(path, []byte(y), 0o600); err != nil {
		t.Fatal(err)
	}
	alerts, argo, err := loadRouting(path)
	if err != nil || argo == nil {
		t.Fatalf("err=%v argo=%v", err, argo)
	}
	if ch, _ := resolveChannel(argo, map[string]string{"cluster": "prod", "app": "pay-api"}); ch != "#deploys-pay" {
		t.Errorf("got %q", ch)
	}
	if ch, _ := resolveChannel(argo, map[string]string{"cluster": "dev", "app": "x"}); ch != "#deploys" {
		t.Errorf("got %q", ch)
	}
	if ch, _ := resolveChannel(alerts, map[string]string{"cluster": "prod"}); ch != "#alerts" {
		t.Errorf("got %q", ch)
	}
}
