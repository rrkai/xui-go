package service

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/alireza0/x-ui/config"
	"github.com/alireza0/x-ui/logger"
	"github.com/alireza0/x-ui/util/common"
	"github.com/alireza0/x-ui/xray"
)

const (
	upstreamXrayRepo    = "XTLS/Xray-core"
	customXrayRepo      = "rrkai/Xray-core"
	upstreamLabelPrefix = "原版"
)

var (
	githubAPIBaseURL      = "https://api.github.com"
	githubDownloadBaseURL = "https://github.com"
)

var fixedUpstreamXrayVersions = []string{"v26.6.27", "v26.3.27"}

var fallbackCustomXrayVersions = []string{xray.DefaultVersion, "Xray-Go v26.99"}

var (
	xrayVersionPattern     = regexp.MustCompile(`^v[0-9][0-9A-Za-z.\-]*$`)
	legacyGoVersionPattern = regexp.MustCompile(`^Go([0-9][0-9A-Za-z.\-]*)$`)
	numericVersionPattern  = regexp.MustCompile(`^[0-9][0-9A-Za-z.\-]*$`)
)

type xrayKernelKind string

const (
	xrayKindUpstream xrayKernelKind = "upstream"
	xrayKindGo       xrayKernelKind = "go"
	xrayKindRs       xrayKernelKind = "rs"
)

type githubRelease struct {
	TagName     string `json:"tag_name"`
	Name        string `json:"name"`
	HTMLURL     string `json:"html_url"`
	Body        string `json:"body"`
	PublishedAt string `json:"published_at"`
	Draft       bool   `json:"draft"`
	Prerelease  bool   `json:"prerelease"`
}

type customXrayRelease struct {
	Kind        xrayKernelKind
	Version     string
	Display     string
	Tag         string
	URL         string
	Notes       string
	PublishedAt string
}

func trimReleaseNotes(body string) string {
	notes := strings.TrimSpace(strings.ReplaceAll(body, "\r\n", "\n"))
	if len(notes) > 20000 {
		notes = notes[:20000]
	}
	return notes
}

func parseVersion(version string) ([]int, bool) {
	if !xrayVersionPattern.MatchString(version) {
		return nil, false
	}
	core := strings.TrimPrefix(version, "v")
	if i := strings.IndexAny(core, "-+"); i >= 0 {
		core = core[:i]
	}
	parts := strings.Split(core, ".")
	nums := make([]int, 0, len(parts))
	for _, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil {
			return nil, false
		}
		nums = append(nums, n)
	}
	return nums, true
}

func compareVersionTags(a, b string) (int, bool) {
	pa, okA := parseVersion(a)
	pb, okB := parseVersion(b)
	if !okA || !okB {
		return 0, false
	}
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x = pa[i]
		}
		if i < len(pb) {
			y = pb[i]
		}
		if x != y {
			if x > y {
				return 1, true
			}
			return -1, true
		}
	}
	return 0, true
}

func isNewerXrayVersion(latest, current string) bool {
	if cmp, ok := compareVersionTags(latest, current); ok {
		return cmp > 0
	}
	return strings.TrimPrefix(latest, "v") != strings.TrimPrefix(current, "v")
}

func upstreamXrayLabel(tag string) string {
	return upstreamLabelPrefix + strings.TrimSpace(tag)
}

func isFixedUpstreamXrayVersion(tag string) bool {
	for _, fixed := range fixedUpstreamXrayVersions {
		if strings.EqualFold(tag, fixed) {
			return true
		}
	}
	return false
}

func fetchGitHubReleases(repo string, perPage int) ([]githubRelease, error) {
	client := &http.Client{Timeout: 8 * time.Second}
	endpoint := fmt.Sprintf("%s/repos/%s/releases?per_page=%d", strings.TrimRight(githubAPIBaseURL, "/"), repo, perPage)
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "xui-go-panel")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, common.NewErrorf("fetch %s releases: HTTP %d", repo, resp.StatusCode)
	}
	var releases []githubRelease
	if err := json.NewDecoder(resp.Body).Decode(&releases); err != nil {
		return nil, err
	}
	return releases, nil
}

func latestStableRelease(releases []githubRelease) *githubRelease {
	for i := range releases {
		release := &releases[i]
		if release.Draft || release.Prerelease {
			continue
		}
		if strings.TrimSpace(release.TagName) == "" {
			continue
		}
		return release
	}
	return nil
}

func parseCustomXrayTag(tag string) (kind xrayKernelKind, name, version, display string, ok bool) {
	tag = strings.TrimSpace(tag)
	switch {
	case strings.HasPrefix(tag, "Xray-Rs-"):
		kind, name = xrayKindRs, "Xray-Rs"
		version = strings.TrimPrefix(tag, "Xray-Rs-")
	case strings.HasPrefix(tag, "Xray-Go-"):
		kind, name = xrayKindGo, "Xray-Go"
		version = strings.TrimPrefix(tag, "Xray-Go-")
	default:
		return "", "", "", "", false
	}
	if !xrayVersionPattern.MatchString(version) {
		return "", "", "", "", false
	}
	return kind, name, version, name + " " + version, true
}

func findLatestCustomRelease(releases []githubRelease, kind xrayKernelKind) *customXrayRelease {
	for i := range releases {
		release := &releases[i]
		if release.Draft || release.Prerelease {
			continue
		}
		relKind, _, version, display, ok := parseCustomXrayTag(release.TagName)
		if !ok || relKind != kind {
			continue
		}
		return &customXrayRelease{
			Kind:        kind,
			Version:     version,
			Display:     display,
			Tag:         strings.TrimSpace(release.TagName),
			URL:         release.HTMLURL,
			Notes:       trimReleaseNotes(release.Body),
			PublishedAt: release.PublishedAt,
		}
	}
	return nil
}

// GetXrayVersions returns the selectable kernels: latest custom Rust and Go
// releases from rrkai/Xray-core, the latest upstream release, and the two
// pinned upstream versions. Fixed upstream versions are always available even
// when GitHub metadata cannot be fetched.
func (s *ServerService) GetXrayVersions() ([]string, error) {
	var (
		upstreamReleases []githubRelease
		customReleases   []githubRelease
		upstreamErr      error
		customErr        error
		wg               sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		upstreamReleases, upstreamErr = fetchGitHubReleases(upstreamXrayRepo, 10)
	}()
	go func() {
		defer wg.Done()
		customReleases, customErr = fetchGitHubReleases(customXrayRepo, 30)
	}()
	wg.Wait()

	versions := make([]string, 0, 6)
	seen := make(map[string]bool)
	add := func(version string) {
		version = strings.TrimSpace(version)
		if version == "" || seen[version] {
			return
		}
		seen[version] = true
		versions = append(versions, version)
	}

	if customErr != nil {
		logger.Warning("fetch custom xray versions failed, using fallback:", customErr)
		for _, version := range fallbackCustomXrayVersions {
			add(version)
		}
	} else {
		rsRelease := findLatestCustomRelease(customReleases, xrayKindRs)
		goRelease := findLatestCustomRelease(customReleases, xrayKindGo)
		if rsRelease != nil {
			add(rsRelease.Display)
		} else {
			add(fallbackCustomXrayVersions[0])
		}
		if goRelease != nil {
			add(goRelease.Display)
		} else {
			add(fallbackCustomXrayVersions[1])
		}
	}

	if upstreamErr != nil {
		logger.Warning("fetch upstream xray versions failed:", upstreamErr)
	} else if release := latestStableRelease(upstreamReleases); release != nil {
		tag := strings.TrimSpace(release.TagName)
		if xrayVersionPattern.MatchString(tag) {
			add(upstreamXrayLabel(tag))
		}
	}
	for _, tag := range fixedUpstreamXrayVersions {
		add(upstreamXrayLabel(tag))
	}
	return versions, nil
}

type xrayInstallTarget struct {
	kind    xrayKernelKind
	version string
	display string
	tag     string
	repo    string
}

func parseXrayInstallTarget(raw string) (*xrayInstallTarget, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, common.NewError("invalid xray version: empty")
	}
	s := raw
	if strings.HasPrefix(s, upstreamLabelPrefix) {
		s = strings.TrimSpace(strings.TrimPrefix(s, upstreamLabelPrefix))
	}

	for _, item := range []struct {
		name string
		kind xrayKernelKind
	}{
		{"Xray-Rs", xrayKindRs},
		{"Xray-Go", xrayKindGo},
	} {
		if !strings.HasPrefix(s, item.name) {
			continue
		}
		rest := strings.TrimSpace(strings.TrimPrefix(s, item.name))
		rest = strings.TrimSpace(strings.TrimPrefix(rest, "-"))
		if !xrayVersionPattern.MatchString(rest) {
			return nil, common.NewError("invalid xray version: " + raw)
		}
		return &xrayInstallTarget{
			kind:    item.kind,
			version: rest,
			display: item.name + " " + rest,
			tag:     item.name + "-" + rest,
			repo:    customXrayRepo,
		}, nil
	}

	if !xrayVersionPattern.MatchString(s) {
		return nil, common.NewError("invalid xray version: " + raw)
	}
	return &xrayInstallTarget{
		kind:    xrayKindUpstream,
		version: s,
		display: upstreamXrayLabel(s),
		tag:     s,
		repo:    upstreamXrayRepo,
	}, nil
}

func xrayReleaseAssetName() string {
	osName := runtime.GOOS
	arch := runtime.GOARCH
	switch osName {
	case "darwin":
		osName = "macos"
	}
	switch arch {
	case "amd64":
		arch = "64"
	case "arm64":
		arch = "arm64-v8a"
	case "armv7":
		arch = "arm32-v7a"
	case "armv6":
		arch = "arm32-v6"
	case "armv5":
		arch = "arm32-v5"
	case "386":
		arch = "32"
	case "s390x":
		arch = "s390x"
	}
	return fmt.Sprintf("Xray-%s-%s.zip", osName, arch)
}

func (t *xrayInstallTarget) downloadURL(asset string) string {
	return fmt.Sprintf("%s/%s/releases/download/%s/%s",
		strings.TrimRight(githubDownloadBaseURL, "/"), t.repo, t.tag, asset)
}

func xrayRuntimeBinaryPath() string {
	if runtime.GOOS == "windows" {
		return filepath.Join(config.GetBinFolderPath(), "xray-windows-amd64.exe")
	}
	return xray.GetBinaryPath()
}

func downloadURLToFile(url, dest string) error {
	client := &http.Client{Timeout: 2 * time.Minute}
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return common.NewErrorf("download xray failed: HTTP %d", resp.StatusCode)
	}
	file, err := os.Create(dest)
	if err != nil {
		return err
	}
	if _, err := io.Copy(file, resp.Body); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

func extractXrayBinary(zipPath, destPath string) error {
	reader, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer reader.Close()

	want := "xray"
	if runtime.GOOS == "windows" {
		want = "xray.exe"
	}
	var entry *zip.File
	for _, file := range reader.File {
		name := strings.TrimPrefix(file.Name, "./")
		if name == want || filepath.Base(name) == want {
			entry = file
			break
		}
	}
	if entry == nil {
		return common.NewErrorf("xray binary %s not found in archive", want)
	}
	rc, err := entry.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	if err := os.MkdirAll(filepath.Dir(destPath), 0755); err != nil {
		return err
	}
	_ = os.Remove(destPath)
	out, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, rc); err != nil {
		out.Close()
		os.Remove(destPath)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(destPath)
		return err
	}
	return os.Chmod(destPath, 0755)
}

func copyBinaryFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, 0755); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		if runtime.GOOS == "windows" {
			if removeErr := os.Remove(dst); removeErr == nil || os.IsNotExist(removeErr) {
				if retryErr := os.Rename(tmp, dst); retryErr == nil {
					return nil
				}
			}
		}
		os.Remove(tmp)
		return err
	}
	return nil
}

// UpdateXray downloads the selected kernel from the matching repository,
// replaces the active binary and restarts Xray. The previous binary is restored
// if the new one fails to start.
func (s *ServerService) UpdateXray(version string) error {
	target, err := parseXrayInstallTarget(version)
	if err != nil {
		return err
	}
	if err := s.installXrayTarget(target); err != nil {
		return err
	}
	invalidateXrayUpdateCheckCache()
	return nil
}

func (s *ServerService) installXrayTarget(target *xrayInstallTarget) error {
	asset := xrayReleaseAssetName()
	downloadURL := target.downloadURL(asset)
	tmpZip, err := os.CreateTemp("", "xui-xray-*.zip")
	if err != nil {
		return err
	}
	zipPath := tmpZip.Name()
	if err := tmpZip.Close(); err != nil {
		os.Remove(zipPath)
		return err
	}
	defer os.Remove(zipPath)
	if err := downloadURLToFile(downloadURL, zipPath); err != nil {
		return err
	}

	binaryPath := xrayRuntimeBinaryPath()
	newBinaryPath := binaryPath + ".new"
	defer os.Remove(newBinaryPath)
	if err := extractXrayBinary(zipPath, newBinaryPath); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		if version := xray.ReadBinaryVersion(newBinaryPath); version == "Unknown" {
			return common.NewError("downloaded xray binary could not be executed")
		}
	}

	// Hold the Xray lifecycle lock across stop, replace and restart so a
	// concurrent restart cannot spawn a competing process on the API port.
	lock.Lock()
	defer lock.Unlock()

	if err := s.xrayService.stopXrayLocked(); err != nil {
		logger.Warning("failed to stop xray before update:", err)
	}
	restarted := false
	backupPath := binaryPath + ".bak"
	hadCurrent := false
	defer func() {
		os.Remove(backupPath)
		if restarted {
			return
		}
		if err := s.xrayService.restartXrayLocked(true); err != nil {
			logger.Error("failed to restart xray after update error:", err)
		}
	}()

	if _, err := os.Stat(binaryPath); err == nil {
		if err := copyBinaryFile(binaryPath, backupPath); err != nil {
			return common.NewError("failed to back up current xray binary:", err)
		}
		hadCurrent = true
	}
	if err := copyBinaryFile(newBinaryPath, binaryPath); err != nil {
		return err
	}
	if err := s.xrayService.restartXrayLocked(true); err != nil {
		logger.Error("start xray failed:", err)
		restarted = true
		if hadCurrent {
			if restoreErr := copyBinaryFile(backupPath, binaryPath); restoreErr != nil {
				logger.Error("failed to restore previous xray binary:", restoreErr)
			} else if startErr := s.xrayService.restartXrayLocked(true); startErr != nil {
				logger.Error("failed to restart previous xray binary:", startErr)
			}
		}
		return err
	}
	restarted = true
	logger.Info("xray kernel updated to:", target.display)
	return nil
}

type XrayUpdateInfo struct {
	Current     string `json:"current"`
	Latest      string `json:"latest"`
	HasUpdate   bool   `json:"hasUpdate"`
	Checkable   bool   `json:"checkable"`
	Fixed       bool   `json:"fixed"`
	Kind        string `json:"kind"`
	Target      string `json:"target"`
	URL         string `json:"url"`
	Notes       string `json:"notes"`
	PublishedAt string `json:"publishedAt"`
}

type activeXrayKernel struct {
	kind       xrayKernelKind
	versionTag string
	display    string
}

func parseActiveXrayKernel(raw string) (*activeXrayKernel, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "Unknown" {
		return nil, false
	}
	fields := strings.Fields(raw)
	if len(fields) >= 2 && (fields[0] == "Xray-Rs" || fields[0] == "Xray-Go") {
		version := fields[1]
		if !xrayVersionPattern.MatchString(version) {
			return nil, false
		}
		kind := xrayKindRs
		if fields[0] == "Xray-Go" {
			kind = xrayKindGo
		}
		return &activeXrayKernel{
			kind:       kind,
			versionTag: version,
			display:    fields[0] + " " + version,
		}, true
	}
	if matches := legacyGoVersionPattern.FindStringSubmatch(raw); len(matches) == 2 {
		version := "v" + matches[1]
		if !xrayVersionPattern.MatchString(version) {
			return nil, false
		}
		return &activeXrayKernel{
			kind:       xrayKindGo,
			versionTag: version,
			display:    raw,
		}, true
	}
	if xrayVersionPattern.MatchString(raw) {
		return &activeXrayKernel{
			kind:       xrayKindUpstream,
			versionTag: raw,
			display:    upstreamXrayLabel(raw),
		}, true
	}
	if numericVersionPattern.MatchString(raw) {
		tag := "v" + raw
		if xrayVersionPattern.MatchString(tag) {
			return &activeXrayKernel{
				kind:       xrayKindUpstream,
				versionTag: tag,
				display:    upstreamXrayLabel(tag),
			}, true
		}
	}
	return nil, false
}

func fetchXrayUpdateInfo(currentRaw string) (*XrayUpdateInfo, error) {
	current, ok := parseActiveXrayKernel(currentRaw)
	if !ok {
		return &XrayUpdateInfo{Current: currentRaw}, nil
	}
	info := &XrayUpdateInfo{
		Current:   currentRaw,
		Kind:      string(current.kind),
		Checkable: true,
	}
	if current.kind == xrayKindUpstream && isFixedUpstreamXrayVersion(current.versionTag) {
		info.Fixed = true
		info.Checkable = false
		info.Latest = current.display
		return info, nil
	}

	switch current.kind {
	case xrayKindUpstream:
		releases, err := fetchGitHubReleases(upstreamXrayRepo, 10)
		if err != nil {
			return nil, err
		}
		release := latestStableRelease(releases)
		if release == nil {
			return nil, common.NewError("xray update check: no upstream release")
		}
		tag := strings.TrimSpace(release.TagName)
		if !xrayVersionPattern.MatchString(tag) {
			return nil, common.NewError("xray update check: invalid upstream tag")
		}
		info.Latest = upstreamXrayLabel(tag)
		info.Target = info.Latest
		info.URL = release.HTMLURL
		info.Notes = trimReleaseNotes(release.Body)
		info.PublishedAt = release.PublishedAt
		info.HasUpdate = isNewerXrayVersion(tag, current.versionTag)
	case xrayKindGo, xrayKindRs:
		releases, err := fetchGitHubReleases(customXrayRepo, 30)
		if err != nil {
			return nil, err
		}
		release := findLatestCustomRelease(releases, current.kind)
		if release == nil {
			return nil, common.NewErrorf("xray update check: no %s release", current.kind)
		}
		info.Latest = release.Display
		info.Target = release.Display
		info.URL = release.URL
		info.Notes = release.Notes
		info.PublishedAt = release.PublishedAt
		info.HasUpdate = isNewerXrayVersion(release.Version, current.versionTag)
	}
	return info, nil
}

var (
	xrayUpdateCheckMu    sync.Mutex
	xrayUpdateCheckAt    time.Time
	xrayUpdateCheckInfo  *XrayUpdateInfo
	xrayUpdateCheckError error
)

func invalidateXrayUpdateCheckCache() {
	xrayUpdateCheckMu.Lock()
	xrayUpdateCheckAt = time.Time{}
	xrayUpdateCheckInfo = nil
	xrayUpdateCheckError = nil
	xrayUpdateCheckMu.Unlock()
}

// CheckXrayUpdate compares the active kernel with the latest release of the
// same kind. Fixed upstream versions are not checked at all.
func (s *ServerService) CheckXrayUpdate() (*XrayUpdateInfo, error) {
	xrayUpdateCheckMu.Lock()
	defer xrayUpdateCheckMu.Unlock()
	ttl := time.Hour
	if xrayUpdateCheckError != nil {
		ttl = 10 * time.Minute
	}
	if !xrayUpdateCheckAt.IsZero() && time.Since(xrayUpdateCheckAt) < ttl {
		return xrayUpdateCheckInfo, xrayUpdateCheckError
	}
	xrayUpdateCheckAt = time.Now()
	current := xray.ReadBinaryVersion(xrayRuntimeBinaryPath())
	xrayUpdateCheckInfo, xrayUpdateCheckError = fetchXrayUpdateInfo(current)
	return xrayUpdateCheckInfo, xrayUpdateCheckError
}
