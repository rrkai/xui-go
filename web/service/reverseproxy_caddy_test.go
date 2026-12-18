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

func TestBuildCaddyfileUpstreamHost(t *testing.T) {
	build := func(site ReverseProxySite) string {
		site.Domain = "app.example.com"
		site.Kind = "proxy"
		site.Enabled = true
		out, err := buildCaddyfile(&ReverseProxyState{Sites: []ReverseProxySite{site}})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	httpOut := build(ReverseProxySite{Upstream: "http://1.2.3.4:80", UpstreamHost: "origin.example.com", PreserveHost: true})
	if !strings.Contains(httpOut, "\t\theader_up Host origin.example.com\n") {
		t.Errorf("origin host missing:\n%s", httpOut)
	}
	if strings.Contains(httpOut, "header_up Host {host}") || strings.Contains(httpOut, "header_up Host {upstream_hostport}") {
		t.Errorf("origin host should override default host rules:\n%s", httpOut)
	}
	if strings.Contains(httpOut, "transport http") || strings.Contains(httpOut, "tls_server_name") {
		t.Errorf("http upstream should not get TLS options:\n%s", httpOut)
	}

	httpsOut := build(ReverseProxySite{Upstream: "https://1.2.3.4:443", UpstreamHost: "origin.example.com", SkipVerify: true})
	want := "\treverse_proxy https://1.2.3.4:443 {\n" +
		"\t\theader_up Host origin.example.com\n" +
		"\t\ttransport http {\n" +
		"\t\t\ttls_server_name origin.example.com\n" +
		"\t\t\ttls_insecure_skip_verify\n" +
		"\t\t}\n" +
		"\t}\n"
	if !strings.Contains(httpsOut, want) {
		t.Errorf("https origin host block mismatch, want:\n%s\ngot:\n%s", want, httpsOut)
	}
	if strings.Count(httpsOut, "transport http {") != 1 {
		t.Errorf("expected one transport block:\n%s", httpsOut)
	}
}

func TestValidateReverseProxySiteUpstreamHost(t *testing.T) {
	site := ReverseProxySite{
		Domain:       "a.example.com",
		Kind:         "proxy",
		Upstream:     "http://1.2.3.4:80",
		UpstreamHost: " Origin.Example.COM ",
	}
	if err := validateReverseProxySite(&site); err != nil {
		t.Fatal(err)
	}
	if site.UpstreamHost != "origin.example.com" {
		t.Fatalf("upstreamHost = %q, want origin.example.com", site.UpstreamHost)
	}

	for _, host := range []string{"1.2.3.4", "bad host", "origin.example.com:443", "https://origin.example.com", "bad_host.example.com"} {
		site := ReverseProxySite{
			Domain:       "a.example.com",
			Kind:         "proxy",
			Upstream:     "http://1.2.3.4:80",
			UpstreamHost: host,
		}
		if err := validateReverseProxySite(&site); err == nil {
			t.Errorf("expected validation error for upstreamHost %q", host)
		}
	}

	static := ReverseProxySite{
		Domain:       "a.example.com",
		Kind:         "static",
		Root:         t.TempDir(),
		UpstreamHost: "origin.example.com",
	}
	if err := validateReverseProxySite(&static); err != nil {
		t.Fatal(err)
	}
	if static.UpstreamHost != "" {
		t.Errorf("static site should drop upstreamHost, got %q", static.UpstreamHost)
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
