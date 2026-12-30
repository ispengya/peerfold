package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func updateRelease(tag, platform string) map[string]any {
	name := "peerfold-desktop-" + strings.TrimPrefix(tag, "v") + "-" + platform
	return map[string]any{"tag_name": tag, "body": "修复 Windows 闪窗", "assets": []map[string]any{{
		"name": name, "size": 1024, "browser_download_url": "https://github.com/ispengya/peerfold/releases/download/" + tag + "/" + name,
	}}}
}

func TestDesktopUpdateSelection(t *testing.T) {
	for _, tc := range []struct {
		name, current, system, arch   string
		releases                      []map[string]any
		latest                        string
		available, pending, wantError bool
	}{
		{"numeric ordering", "0.2.9", "windows", "amd64", []map[string]any{updateRelease("v0.2.8", "windows-amd64-setup.exe"), updateRelease("v0.2.10", "windows-amd64-setup.exe")}, "0.2.10", true, false, false},
		{"already current", "0.2.10", "windows", "amd64", []map[string]any{updateRelease("v0.2.10", "windows-amd64-setup.exe")}, "0.2.10", false, false, false},
		{"no downgrade", "0.3.0", "windows", "amd64", []map[string]any{updateRelease("v0.2.10", "windows-amd64-setup.exe")}, "0.2.10", false, false, false},
		{"mac asset", "v0.2.1", "darwin", "arm64", []map[string]any{updateRelease("v0.2.2", "darwin-arm64.dmg")}, "0.2.2", true, false, false},
		{"wait for Windows", "0.2.1", "windows", "amd64", []map[string]any{updateRelease("v0.2.2", "darwin-arm64.dmg"), updateRelease("v0.2.1", "windows-amd64-setup.exe")}, "0.2.2", false, true, false},
		{"stable replaces prerelease", "0.2.2-rc.1", "windows", "amd64", []map[string]any{updateRelease("v0.2.2", "windows-amd64-setup.exe")}, "0.2.2", true, false, false},
		{"skip prerelease tags", "0.2.1", "windows", "amd64", []map[string]any{updateRelease("v0.4.0-rc.1", "windows-amd64-setup.exe"), updateRelease("v0.2.2", "windows-amd64-setup.exe")}, "0.2.2", true, false, false},
		{"invalid tag", "0.2.1", "windows", "amd64", []map[string]any{updateRelease("v01.2.3", "windows-amd64-setup.exe")}, "", false, false, true},
		{"dev build", "desktop-dev", "windows", "amd64", nil, "", false, false, true},
		{"unsupported platform", "0.2.1", "windows", "arm64", nil, "", false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("User-Agent") != "Peerfold-Update-Check" || r.Header.Get("Authorization") != "" {
					t.Error("unexpected update headers")
				}
				_ = json.NewEncoder(w).Encode(tc.releases)
			}))
			defer srv.Close()
			got, err := checkDesktopUpdate(srv.Client(), srv.URL, tc.current, tc.system, tc.arch)
			if (err != nil) != tc.wantError || got.Latest != tc.latest || got.Available != tc.available || got.Pending != tc.pending {
				t.Fatalf("got %+v, %v", got, err)
			}
			if got.Available && (got.DownloadURL == "" || got.Notes == "") {
				t.Fatalf("missing release details: %+v", got)
			}
			if !got.Available && got.DownloadURL != "" {
				t.Fatal("unavailable update returned download URL")
			}
		})
	}
}

func TestDesktopUpdateRejectsUnusableAssets(t *testing.T) {
	for _, scenario := range []string{"draft", "prerelease", "foreign URL", "empty asset", "tag path mismatch"} {
		t.Run(scenario, func(t *testing.T) {
			r := updateRelease("v0.2.2", "windows-amd64-setup.exe")
			a := r["assets"].([]map[string]any)[0]
			switch scenario {
			case "draft":
				r["draft"] = true
			case "prerelease":
				r["prerelease"] = true
			case "foreign URL":
				a["browser_download_url"] = "https://evil.test/setup.exe"
			case "empty asset":
				a["size"] = 0
			case "tag path mismatch":
				a["browser_download_url"] = strings.Replace(a["browser_download_url"].(string), "/v0.2.2/", "/v0.2.3/", 1)
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode([]any{r}) }))
			defer srv.Close()
			got, _ := checkDesktopUpdate(srv.Client(), srv.URL, "0.2.1", "windows", "amd64")
			if got.Available || got.DownloadURL != "" {
				t.Fatalf("unsafe update: %+v", got)
			}
		})
	}
}

func TestDesktopUpdateNetworkFailures(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"rate limited", 403, "{}"}, {"server error", 502, "bad gateway"}, {"invalid JSON", 200, "broken"}, {"oversize", 200, strings.Repeat(" ", (2<<20)+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			if _, err := checkDesktopUpdate(srv.Client(), srv.URL, "0.2.1", "windows", "amd64"); err == nil {
				t.Fatal("expected update failure")
			}
		})
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { time.Sleep(30 * time.Millisecond) }))
	defer srv.Close()
	if _, err := checkDesktopUpdate(&http.Client{Timeout: time.Millisecond}, srv.URL, "0.2.1", "windows", "amd64"); err == nil {
		t.Fatal("timeout ignored")
	}
}

func TestDesktopUpdateManifestDoesNotNeedGitHubAPI(t *testing.T) {
	for _, tc := range []struct{ system, arch, platform, suffix, installer string }{
		{"darwin", "arm64", "darwin-aarch64", "darwin-arm64.app.tar.gz", "darwin-arm64.dmg"},
		{"windows", "amd64", "windows-x86_64", "windows-amd64-setup.exe", "windows-amd64-setup.exe"},
	} {
		t.Run(tc.system, func(t *testing.T) {
			apiCalls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api" {
					apiCalls++
					w.WriteHeader(http.StatusForbidden)
					return
				}
				if r.URL.Path != "/update-"+tc.platform+".json" {
					t.Error(r.URL.Path)
				}
				json.NewEncoder(w).Encode(map[string]any{
					"version": "0.2.8", "notes": "挂载优化", "platforms": map[string]any{tc.platform: map[string]string{
						"url":       "https://github.com/ispengya/peerfold/releases/download/v0.2.8/peerfold-desktop-0.2.8-" + tc.suffix,
						"signature": "test-signature",
					}},
				})
			}))
			defer srv.Close()
			for _, current := range []string{"0.2.5", "0.2.8", "0.3.0", "0.2.8-rc.1"} {
				got, err := checkDesktopUpdateSources(srv.Client(), srv.URL, srv.URL+"/api", current, tc.system, tc.arch)
				want := current == "0.2.5" || current == "0.2.8-rc.1"
				if err != nil || got.Available != want || got.Latest != "0.2.8" || apiCalls != 0 {
					t.Fatalf("%s: %+v %v api=%d", current, got, err, apiCalls)
				}
				if want && !strings.HasSuffix(got.DownloadURL, tc.installer) {
					t.Fatal(got.DownloadURL)
				}
			}
		})
	}
}

func TestDesktopUpdateManifestValidationAndLegacyFallback(t *testing.T) {
	for _, scenario := range []string{"legacy", "foreign URL", "missing signature", "wrong platform", "bad version", "invalid JSON", "oversize"} {
		t.Run(scenario, func(t *testing.T) {
			apiCalls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api" {
					apiCalls++
					json.NewEncoder(w).Encode([]any{updateRelease("v0.2.8", "darwin-arm64.dmg")})
					return
				}
				if scenario == "legacy" {
					w.WriteHeader(404)
					return
				}
				if scenario == "invalid JSON" {
					w.Write([]byte("broken"))
					return
				}
				if scenario == "oversize" {
					w.Write([]byte(strings.Repeat(" ", (2<<20)+1)))
					return
				}
				v, platform := "0.2.8", "darwin-aarch64"
				asset := map[string]string{"url": "https://github.com/ispengya/peerfold/releases/download/v0.2.8/peerfold-desktop-0.2.8-darwin-arm64.app.tar.gz", "signature": "test"}
				switch scenario {
				case "foreign URL":
					asset["url"] = "https://evil.test/update.tar.gz"
				case "missing signature":
					asset["signature"] = ""
				case "wrong platform":
					platform = "windows-x86_64"
				case "bad version":
					v = "0.2.8-rc.1"
				}
				json.NewEncoder(w).Encode(map[string]any{"version": v, "platforms": map[string]any{platform: asset}})
			}))
			defer srv.Close()
			got, err := checkDesktopUpdateSources(srv.Client(), srv.URL, srv.URL+"/api", "0.2.5", "darwin", "arm64")
			if scenario == "legacy" {
				if err != nil || !got.Available || apiCalls != 1 {
					t.Fatalf("%+v %v api=%d", got, err, apiCalls)
				}
			} else if err == nil || got.Available || apiCalls != 0 {
				t.Fatalf("%+v %v api=%d", got, err, apiCalls)
			}
		})
	}
}

func TestDesktopMissingPlatformManifestUsesTaggedRedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest/download/update-darwin-aarch64.json":
			http.Redirect(w, r, "/releases/download/v0.2.13/update-darwin-aarch64.json", 302)
		case "/releases/download/v0.2.13/update-darwin-aarch64.json":
			http.NotFound(w, r)
		default:
			t.Errorf("unexpected API request %s", r.URL.Path)
			w.WriteHeader(429)
		}
	}))
	defer srv.Close()
	for _, current := range []string{"0.2.12", "0.2.13", "0.2.14"} {
		got, err := checkDesktopUpdateSources(srv.Client(), srv.URL+"/releases/latest/download/", srv.URL+"/api", current, "darwin", "arm64")
		if err != nil || got.Latest != "0.2.13" || got.Pending != (current == "0.2.12") || got.Available || got.DownloadURL != "" {
			t.Fatal(got, err)
		}
	}
}
