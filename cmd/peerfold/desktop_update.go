package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const releasesAPI = "https://api.github.com/repos/ispengya/peerfold/releases?per_page=100"
const releasesDownloads = "https://github.com/ispengya/peerfold/releases/latest/download/"

type desktopUpdate struct {
	Current, Latest, Notes, DownloadURL string
	Available, Pending                  bool
}

type githubRelease struct {
	Tag        string `json:"tag_name"`
	Body       string `json:"body"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
	Assets     []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
		Size int64  `json:"size"`
	} `json:"assets"`
}

var stableVersion = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

func versionNumbers(s string) ([3]uint64, bool) {
	var result [3]uint64
	parts := stableVersion.FindStringSubmatch(strings.TrimPrefix(s, "v"))
	if parts == nil {
		return result, false
	}
	for i := range result {
		n, err := strconv.ParseUint(parts[i+1], 10, 64)
		if err != nil {
			return result, false
		}
		result[i] = n
	}
	return result, true
}

func newerVersion(a, b [3]uint64) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

func checkDesktopUpdate(client *http.Client, endpoint, current, system, arch string) (desktopUpdate, error) {
	result := desktopUpdate{Current: current}
	base, _, prerelease := strings.Cut(current, "-")
	installed, ok := versionNumbers(base)
	if !ok {
		return result, errors.New("当前为开发构建，请从发布页下载安装包")
	}
	suffix := ""
	switch {
	case system == "windows" && arch == "amd64":
		suffix = "windows-amd64-setup.exe"
	case system == "darwin" && arch == "arm64":
		suffix = "darwin-arm64.dmg"
	default:
		return result, errors.New("此平台暂无桌面更新包，请查看发布页")
	}
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return result, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Peerfold-Update-Check")
	response, err := client.Do(req)
	if err != nil {
		return result, errors.New("暂时无法检查更新，请检查网络后重试")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		if response.StatusCode == 403 || response.StatusCode == 429 {
			return result, errors.New("GitHub 请求受限，请稍后再检查更新")
		}
		return result, fmt.Errorf("检查更新失败（HTTP %d），请稍后重试", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, (2<<20)+1))
	if err != nil || len(data) > 2<<20 {
		return result, errors.New("更新信息读取失败，请稍后重试")
	}
	var releases []githubRelease
	if json.Unmarshal(data, &releases) != nil {
		return result, errors.New("更新信息格式有误，请稍后重试")
	}
	var latest *githubRelease
	var latestNumbers [3]uint64
	for i := range releases {
		r := &releases[i]
		numbers, valid := versionNumbers(r.Tag)
		if !valid || r.Draft || r.Prerelease || !strings.HasPrefix(r.Tag, "v") {
			continue
		}
		if latest == nil || newerVersion(numbers, latestNumbers) {
			latest, latestNumbers = r, numbers
		}
	}
	if latest == nil {
		return result, errors.New("尚未找到正式版本，请稍后重试")
	}
	result.Latest = strings.TrimPrefix(latest.Tag, "v")
	if !newerVersion(latestNumbers, installed) && !(prerelease && latestNumbers == installed) {
		return result, nil
	}
	result.Notes = latest.Body
	name := "peerfold-desktop-" + result.Latest + "-" + suffix
	expected := "https://github.com/ispengya/peerfold/releases/download/" + latest.Tag + "/" + name
	for _, asset := range latest.Assets {
		if asset.Name == name && asset.URL == expected && asset.Size > 0 {
			result.Available, result.DownloadURL = true, expected
			return result, nil
		}
	}
	result.Pending = true
	return result, nil
}

// The public release asset endpoint does not consume the anonymous REST API
// quota shared by all users behind one network exit. Keep API discovery only
// for releases that predate the platform manifests or are still uploading.
func checkDesktopUpdateSources(client *http.Client, downloads, api, current, system, arch string) (desktopUpdate, error) {
	result := desktopUpdate{Current: current}
	base, _, prerelease := strings.Cut(current, "-")
	installed, valid := versionNumbers(base)
	if !valid {
		return result, errors.New("当前为开发构建，请从发布页下载安装包")
	}
	platform, packageSuffix, installerSuffix := "", "", ""
	switch {
	case system == "darwin" && arch == "arm64":
		platform, packageSuffix, installerSuffix = "darwin-aarch64", "darwin-arm64.app.tar.gz", "darwin-arm64.dmg"
	case system == "windows" && arch == "amd64":
		platform, packageSuffix, installerSuffix = "windows-x86_64", "windows-amd64-setup.exe", "windows-amd64-setup.exe"
	default:
		return result, errors.New("此平台暂无桌面更新包，请查看发布页")
	}
	req, err := http.NewRequest(http.MethodGet, strings.TrimRight(downloads, "/")+"/update-"+platform+".json", nil)
	if err != nil {
		return result, err
	}
	req.Header.Set("User-Agent", "Peerfold-Update-Check")
	response, err := client.Do(req)
	if err != nil {
		return result, errors.New("暂时无法检查更新，请检查网络后重试")
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		// GitHub redirects latest/download to the tagged asset even when
		// this platform hasn't finished building. That redirect identifies
		// the release, but is never evidence of a downloadable update.
		u := response.Request.URL
		basePath, isLatest := strings.CutSuffix(req.URL.Path, "/latest/download/update-"+platform+".json")
		tag, ok := strings.CutPrefix(u.Path, basePath+"/download/")
		tag, assetOK := strings.CutSuffix(tag, "/update-"+platform+".json")
		numbers, stable := versionNumbers(tag)
		if isLatest && u.Scheme == req.URL.Scheme && u.Host == req.URL.Host && ok && assetOK && strings.HasPrefix(tag, "v") && stable {
			result.Latest = strings.TrimPrefix(tag, "v")
			result.Pending = newerVersion(numbers, installed) || prerelease && numbers == installed
			return result, nil
		}
		return checkDesktopUpdate(client, api, current, system, arch)
	}
	if response.StatusCode != http.StatusOK {
		return result, fmt.Errorf("更新文件暂时无法访问（HTTP %d），请稍后重试", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, (2<<20)+1))
	if err != nil || len(data) > 2<<20 {
		return result, errors.New("更新信息读取失败，请稍后重试")
	}
	var manifest struct {
		Version   string `json:"version"`
		Notes     string `json:"notes"`
		Platforms map[string]struct {
			URL       string `json:"url"`
			Signature string `json:"signature"`
		} `json:"platforms"`
	}
	if json.Unmarshal(data, &manifest) != nil {
		return result, errors.New("更新信息格式有误，请稍后重试")
	}
	numbers, valid := versionNumbers(manifest.Version)
	asset, exists := manifest.Platforms[platform]
	prefix := "https://github.com/ispengya/peerfold/releases/download/v" + manifest.Version + "/peerfold-desktop-" + manifest.Version + "-"
	if !valid || strings.HasPrefix(manifest.Version, "v") || !exists || strings.TrimSpace(asset.Signature) == "" || asset.URL != prefix+packageSuffix {
		return result, errors.New("更新文件的版本、平台或下载地址不匹配，请稍后重试")
	}
	result.Latest = manifest.Version
	if newerVersion(numbers, installed) || (prerelease && numbers == installed) {
		result.Available, result.Notes, result.DownloadURL = true, manifest.Notes, prefix+installerSuffix
	}
	return result, nil
}

func desktopCheckUpdate() (desktopUpdate, error) {
	return checkDesktopUpdateSources(&http.Client{Timeout: 12 * time.Second}, releasesDownloads, releasesAPI, version, runtime.GOOS, runtime.GOARCH)
}
