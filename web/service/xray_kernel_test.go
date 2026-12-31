package service

import (
	"archive/zip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mockGitHubReleaseServer(t *testing.T, upstream, custom []githubRelease, customStatus int) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/XTLS/Xray-core/releases":
			_ = json.NewEncoder(w).Encode(upstream)
		case "/repos/rrkai/Xray-core/releases":
			if customStatus != 0 && customStatus != http.StatusOK {
				http.Error(w, "custom failure", customStatus)
				return
			}
			_ = json.NewEncoder(w).Encode(custom)
		default:
			http.NotFound(w, r)
		}
	}))
	oldAPI := githubAPIBaseURL
	githubAPIBaseURL = server.URL
	t.Cleanup(func() {
		githubAPIBaseURL = oldAPI
		server.Close()
	})
	return server
}

func testUpstreamReleases() []githubRelease {
	return []githubRelease{
		{TagName: "v26.12.31", HTMLURL: "https://github.com/XTLS/Xray-core/releases/tag/v26.12.31", Body: "upstream latest notes", PublishedAt: "2026-12-31T00:00:00Z"},
		{TagName: "v26.6.27", HTMLURL: "https://github.com/XTLS/Xray-core/releases/tag/v26.6.27"},
		{TagName: "v26.3.27", HTMLURL: "https://github.com/XTLS/Xray-core/releases/tag/v26.3.27"},
	}
}

func testCustomReleases() []githubRelease {
	return []githubRelease{
		{TagName: "Xray-Go-v26.100", HTMLURL: "https://github.com/rrkai/Xray-core/releases/tag/Xray-Go-v26.100", Prerelease: true},
		{TagName: "Xray-Rs-v26.99", HTMLURL: "https://github.com/rrkai/Xray-core/releases/tag/Xray-Rs-v26.99", Body: "rust notes", PublishedAt: "2026-12-31T01:00:00Z"},
		{TagName: "Xray-Go-v26.99", HTMLURL: "https://github.com/rrkai/Xray-core/releases/tag/Xray-Go-v26.99", Body: "go notes", PublishedAt: "2026-12-31T00:30:00Z"},
		{TagName: "Xray-Rs-v26.98", HTMLURL: "https://github.com/rrkai/Xray-core/releases/tag/Xray-Rs-v26.98"},
		{TagName: "Xray-Go-v26.98", HTMLURL: "https://github.com/rrkai/Xray-core/releases/tag/Xray-Go-v26.98"},
	}
}

func TestGetXrayVersionsCatalog(t *testing.T) {
	mockGitHubReleaseServer(t, testUpstreamReleases(), testCustomReleases(), http.StatusOK)
	versions, err := (&ServerService{}).GetXrayVersions()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"Xray-Rs v26.99",
		"Xray-Go v26.99",
		"原版v26.12.31",
		"原版v26.6.27",
		"原版v26.3.27",
	}
	if strings.Join(versions, "|") != strings.Join(want, "|") {
		t.Fatalf("versions = %v, want %v", versions, want)
	}
}

func TestGetXrayVersionsFallbackCustom(t *testing.T) {
	mockGitHubReleaseServer(t, testUpstreamReleases(), nil, http.StatusInternalServerError)
	versions, err := (&ServerService{}).GetXrayVersions()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"Xray-Rs v26.99",
		"Xray-Go v26.99",
		"原版v26.12.31",
		"原版v26.6.27",
		"原版v26.3.27",
	}
	if strings.Join(versions, "|") != strings.Join(want, "|") {
		t.Fatalf("fallback versions = %v, want %v", versions, want)
	}
}

func TestParseXrayInstallTarget(t *testing.T) {
	cases := []struct {
		input   string
		kind    xrayKernelKind
		version string
		display string
		tag     string
		repo    string
	}{
		{"原版v26.6.27", xrayKindUpstream, "v26.6.27", "原版v26.6.27", "v26.6.27", upstreamXrayRepo},
		{"v26.3.27", xrayKindUpstream, "v26.3.27", "原版v26.3.27", "v26.3.27", upstreamXrayRepo},
		{"Xray-Rs v26.99", xrayKindRs, "v26.99", "Xray-Rs v26.99", "Xray-Rs-v26.99", customXrayRepo},
		{"Xray-Rs-v26.99", xrayKindRs, "v26.99", "Xray-Rs v26.99", "Xray-Rs-v26.99", customXrayRepo},
		{"Xray-Go v26.99", xrayKindGo, "v26.99", "Xray-Go v26.99", "Xray-Go-v26.99", customXrayRepo},
	}
	for _, tc := range cases {
		target, err := parseXrayInstallTarget(tc.input)
		if err != nil {
			t.Fatalf("parse %q: %v", tc.input, err)
		}
		if target.kind != tc.kind || target.version != tc.version || target.display != tc.display || target.tag != tc.tag || target.repo != tc.repo {
			t.Fatalf("parse %q = %+v, want %+v", tc.input, target, tc)
		}
	}
	for _, input := range []string{"", "   ", "原版", "Xray-Rs", "Xray-Rs v", "Xray-Go-../evil", "../etc/passwd", "latest"} {
		if _, err := parseXrayInstallTarget(input); err == nil {
			t.Fatalf("parse %q should fail", input)
		}
	}
	target, err := parseXrayInstallTarget("Xray-Rs v26.99")
	if err != nil {
		t.Fatal(err)
	}
	if got := target.downloadURL("Xray-linux-64.zip"); !strings.HasSuffix(got, "/rrkai/Xray-core/releases/download/Xray-Rs-v26.99/Xray-linux-64.zip") {
		t.Fatalf("custom download url = %q", got)
	}
	upstream, err := parseXrayInstallTarget("原版v26.6.27")
	if err != nil {
		t.Fatal(err)
	}
	if got := upstream.downloadURL("Xray-linux-64.zip"); !strings.HasSuffix(got, "/XTLS/Xray-core/releases/download/v26.6.27/Xray-linux-64.zip") {
		t.Fatalf("upstream download url = %q", got)
	}
}

func TestParseActiveXrayKernel(t *testing.T) {
	cases := []struct {
		raw     string
		ok      bool
		kind    xrayKernelKind
		version string
		display string
	}{
		{"Xray-Rs v26.99", true, xrayKindRs, "v26.99", "Xray-Rs v26.99"},
		{"Xray-Go v26.98", true, xrayKindGo, "v26.98", "Xray-Go v26.98"},
		{"Go26.6.27-1", true, xrayKindGo, "v26.6.27-1", "Go26.6.27-1"},
		{"26.6.27", true, xrayKindUpstream, "v26.6.27", "原版v26.6.27"},
		{"v26.3.27", true, xrayKindUpstream, "v26.3.27", "原版v26.3.27"},
		{"Unknown", false, "", "", ""},
		{"", false, "", "", ""},
	}
	for _, tc := range cases {
		got, ok := parseActiveXrayKernel(tc.raw)
		if ok != tc.ok {
			t.Fatalf("parse %q ok = %v, want %v", tc.raw, ok, tc.ok)
		}
		if !ok {
			continue
		}
		if got.kind != tc.kind || got.versionTag != tc.version || got.display != tc.display {
			t.Fatalf("parse %q = %+v, want kind=%s version=%s display=%s", tc.raw, got, tc.kind, tc.version, tc.display)
		}
	}
}

func TestFetchXrayUpdateInfoCustomGoLegacy(t *testing.T) {
	mockGitHubReleaseServer(t, testUpstreamReleases(), testCustomReleases(), http.StatusOK)
	info, err := fetchXrayUpdateInfo("Go26.6.27-1")
	if err != nil {
		t.Fatal(err)
	}
	if !info.HasUpdate || !info.Checkable || info.Fixed || info.Kind != "go" {
		t.Fatalf("unexpected update info: %+v", info)
	}
	if info.Current != "Go26.6.27-1" || info.Latest != "Xray-Go v26.99" || info.Target != "Xray-Go v26.99" {
		t.Fatalf("unexpected versions: %+v", info)
	}
	if info.Notes != "go notes" || info.URL == "" || info.PublishedAt == "" {
		t.Fatalf("unexpected release metadata: %+v", info)
	}
}

func TestFetchXrayUpdateInfoCustomRust(t *testing.T) {
	mockGitHubReleaseServer(t, testUpstreamReleases(), testCustomReleases(), http.StatusOK)
	info, err := fetchXrayUpdateInfo("Xray-Rs v26.99")
	if err != nil {
		t.Fatal(err)
	}
	if info.HasUpdate || !info.Checkable || info.Kind != "rs" || info.Latest != "Xray-Rs v26.99" {
		t.Fatalf("up-to-date Rust kernel should not update: %+v", info)
	}
	old, err := fetchXrayUpdateInfo("Xray-Rs v26.98")
	if err != nil {
		t.Fatal(err)
	}
	if !old.HasUpdate || old.Latest != "Xray-Rs v26.99" {
		t.Fatalf("older Rust kernel should update: %+v", old)
	}
}

func TestFetchXrayUpdateInfoFixedUpstreamSkipsCheck(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		http.Error(w, "must not be called", http.StatusInternalServerError)
	}))
	oldAPI := githubAPIBaseURL
	githubAPIBaseURL = server.URL
	defer func() {
		githubAPIBaseURL = oldAPI
		server.Close()
	}()
	for _, current := range []string{"26.6.27", "v26.3.27"} {
		info, err := fetchXrayUpdateInfo(current)
		if err != nil {
			t.Fatalf("fixed %q should not error: %v", current, err)
		}
		if info.HasUpdate || info.Checkable || !info.Fixed || info.Kind != "upstream" {
			t.Fatalf("fixed %q update info = %+v", current, info)
		}
	}
	if calls != 0 {
		t.Fatalf("fixed upstream versions must not trigger network checks, got %d calls", calls)
	}
}

func TestFetchXrayUpdateInfoUpstreamLatest(t *testing.T) {
	mockGitHubReleaseServer(t, testUpstreamReleases(), testCustomReleases(), http.StatusOK)
	info, err := fetchXrayUpdateInfo("26.4.25")
	if err != nil {
		t.Fatal(err)
	}
	if !info.HasUpdate || !info.Checkable || info.Fixed || info.Kind != "upstream" || info.Latest != "原版v26.12.31" {
		t.Fatalf("old upstream should update: %+v", info)
	}
	latest, err := fetchXrayUpdateInfo("26.12.31")
	if err != nil {
		t.Fatal(err)
	}
	if latest.HasUpdate || latest.Latest != "原版v26.12.31" {
		t.Fatalf("latest upstream should be up to date: %+v", latest)
	}
}

func TestExtractXrayBinary(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "xray.zip")
	file, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	for _, name := range []string{"xray", "xray.exe"} {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte("fake-binary")); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	destPath := filepath.Join(dir, "bin", "xray")
	if err := extractXrayBinary(zipPath, destPath); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(destPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "fake-binary" {
		t.Fatalf("extracted content = %q", data)
	}
}

func TestDownloadURLToFile(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("zip-bytes"))
	}))
	defer server.Close()
	dest := filepath.Join(t.TempDir(), "xray.zip")
	if err := downloadURLToFile(server.URL+"/xray.zip", dest); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "zip-bytes" {
		t.Fatalf("downloaded content = %q", data)
	}
}
