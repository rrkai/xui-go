package service

import (
	"strings"
	"testing"
)

func TestBuildCaddyfileAdvancedProxySite(t *testing.T) {
	st := &ReverseProxyState{
		Sites: []ReverseProxySite{{
			Domain:          "app.example.com",
			Kind:            "proxy",
			Upstream:        "http://127.0.0.1:8080",
			Path:            "/app",
			StripPath:       true,
			Compress:        true,
			RequestHeaders:  "X-Real-IP: {remote_host}\nX-App: demo",
			ResponseHeaders: "Access-Control-Allow-Origin: *\nX-Frame-Options: SAMEORIGIN",
			Enabled:         true,
		}},
	}

	out, err := buildCaddyfile(st)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"app.example.com {",
		"encode zstd gzip",
		`header Access-Control-Allow-Origin "*"`,
		`header X-Frame-Options "SAMEORIGIN"`,
		`handle_path "/app/*" {`,
		"reverse_proxy http://127.0.0.1:8080 {",
		"header_up Host {upstream_hostport}",
		`header_up X-Real-IP "{remote_host}"`,
		`header_up X-App "demo"`,
		"respond 404",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestBuildCaddyfileStaticPath(t *testing.T) {
	st := &ReverseProxyState{
		Sites: []ReverseProxySite{{
			Domain:          "static.example.com",
			Kind:            "static",
			Root:            "/var/www/site",
			Path:            "/files",
			Compress:        true,
			ResponseHeaders: "Cache-Control: public",
			Enabled:         true,
		}},
	}

	out, err := buildCaddyfile(st)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`handle "/files/*" {`,
		`root * "/var/www/site"`,
		"file_server",
		`header Cache-Control "public"`,
		"respond 404",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestBuildCaddyfileHostHeader(t *testing.T) {
	build := func(preserve bool) string {
		out, err := buildCaddyfile(&ReverseProxyState{Sites: []ReverseProxySite{{
			Domain:       "app.example.com",
			Kind:         "proxy",
			Upstream:     "http://127.0.0.1:8080",
			PreserveHost: preserve,
			Enabled:      true,
		}}})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if out := build(false); !strings.Contains(out, "header_up Host {upstream_hostport}") {
		t.Errorf("default host rewrite missing:\n%s", out)
	}
	if out := build(true); !strings.Contains(out, "header_up Host {host}") {
		t.Errorf("preserve host missing:\n%s", out)
	}
}

func TestValidateReverseProxySiteAdvancedFields(t *testing.T) {
	site := ReverseProxySite{
		Domain:         "app.example.com",
		Kind:           "proxy",
		Upstream:       "http://127.0.0.1:8080",
		Path:           "/app/",
		RequestHeaders: "X-Test: 1",
	}
	if err := validateReverseProxySite(&site); err != nil {
		t.Fatal(err)
	}
	if site.Path != "/app" {
		t.Fatalf("path = %q, want /app", site.Path)
	}

	cases := []struct {
		name string
		site ReverseProxySite
	}{
		{"host header", ReverseProxySite{Domain: "app.example.com", Kind: "proxy", Upstream: "http://127.0.0.1:8080", RequestHeaders: "Host: other"}},
		{"bad header", ReverseProxySite{Domain: "app.example.com", Kind: "proxy", Upstream: "http://127.0.0.1:8080", ResponseHeaders: "not a header"}},
		{"path traversal", ReverseProxySite{Domain: "app.example.com", Kind: "proxy", Upstream: "http://127.0.0.1:8080", Path: "/app/../x"}},
		{"path wildcard", ReverseProxySite{Domain: "app.example.com", Kind: "proxy", Upstream: "http://127.0.0.1:8080", Path: "/app/*"}},
		{"skip verify on http", ReverseProxySite{Domain: "app.example.com", Kind: "proxy", Upstream: "http://127.0.0.1:8080", SkipVerify: true}},
		{"upstream path", ReverseProxySite{Domain: "app.example.com", Kind: "proxy", Upstream: "http://127.0.0.1:8080/base"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			site := tc.site
			if err := validateReverseProxySite(&site); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}
