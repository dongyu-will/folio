package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo"
)

func TestCompareSemver(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"0.2.1", "0.2.1", 0},
		{"v0.2.1", "0.2.1", 0},
		{"V1.2.0", "1.2", 0},
		{"1.0.0+build.1", "1.0.0+build.99", 0},
		{"0.2.1", "0.2.2", -1},
		{"0.2.2", "0.2.10", -1},
		{"0.2.9", "0.10.0", -1},
		{"0.9.9", "1.0.0", -1},
		{"2.0.0", "1.9.9", 1},
		{"v0.3.0", "v0.2.1", 1},
		// SemVer 2.0.0 prerelease precedence chain
		{"1.0.0-alpha", "1.0.0-alpha.1", -1},
		{"1.0.0-alpha.1", "1.0.0-alpha.beta", -1},
		{"1.0.0-alpha.beta", "1.0.0-beta", -1},
		{"1.0.0-beta", "1.0.0-beta.2", -1},
		{"1.0.0-beta.2", "1.0.0-beta.11", -1},
		{"1.0.0-beta.11", "1.0.0-rc.1", -1},
		{"1.0.0-rc.1", "1.0.0", -1},
		{"1.0.0-rc.1", "1.0.0-rc.1", 0},
	}

	for _, tc := range cases {
		if got := compareSemver(tc.a, tc.b); got != tc.want {
			t.Errorf("compareSemver(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
		if got := compareSemver(tc.b, tc.a); got != -tc.want {
			t.Errorf("compareSemver(%q, %q) = %d, want %d (symmetry)", tc.b, tc.a, got, -tc.want)
		}
	}
}

func TestCurrentAppVersionFallback(t *testing.T) {
	if got := currentAppVersion(); got != folioFallbackVersion {
		t.Fatalf("currentAppVersion() = %q, want %q", got, folioFallbackVersion)
	}
}

func TestCheckGitHubRelease(t *testing.T) {
	t.Run("newer release with apk and sha256sums", func(t *testing.T) {
		var gotAccept, gotUA string
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAccept = r.Header.Get("Accept")
			gotUA = r.Header.Get("User-Agent")
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name":   "v0.3.0",
				"body":       "## 0.3.0\n- 新增自动更新\n",
				"html_url":   "https://github.com/dongyu-will/folio/releases/tag/v0.3.0",
				"draft":      false,
				"prerelease": false,
				"assets": []map[string]any{
					{
						"name":                 "Folio-0.3.0-android.apk",
						"size":                 123456,
						"browser_download_url": "https://github.com/dongyu-will/folio/releases/download/v0.3.0/Folio-0.3.0-android.apk",
					},
					{
						"name":                 "SHA256SUMS",
						"size":                 256,
						"browser_download_url": "https://github.com/dongyu-will/folio/releases/download/v0.3.0/SHA256SUMS",
					},
				},
			})
		}))
		defer srv.Close()

		info, err := checkGitHubRelease(context.Background(), srv.Client(), srv.URL, "0.2.1")
		if err != nil {
			t.Fatalf("checkGitHubRelease() unexpected error: %v", err)
		}
		if info == nil {
			t.Fatal("checkGitHubRelease() = nil, want updateInfo")
		}
		if gotAccept != "application/vnd.github+json" {
			t.Errorf("Accept header = %q, want application/vnd.github+json", gotAccept)
		}
		if gotUA != "Folio/0.2.1" {
			t.Errorf("User-Agent header = %q, want Folio/0.2.1", gotUA)
		}
		if info.Version != "0.3.0" {
			t.Errorf("Version = %q, want 0.3.0", info.Version)
		}
		if info.Notes != "## 0.3.0\n- 新增自动更新" {
			t.Errorf("Notes = %q", info.Notes)
		}
		if info.ReleaseURL != "https://github.com/dongyu-will/folio/releases/tag/v0.3.0" {
			t.Errorf("ReleaseURL = %q", info.ReleaseURL)
		}
		if info.APKName != "Folio-0.3.0-android.apk" || info.APKSize != 123456 {
			t.Errorf("APK metadata = (%q, %d)", info.APKName, info.APKSize)
		}
		if info.APKURL != "https://github.com/dongyu-will/folio/releases/download/v0.3.0/Folio-0.3.0-android.apk" {
			t.Errorf("APKURL = %q", info.APKURL)
		}
		if info.SHA256SumsURL != "https://github.com/dongyu-will/folio/releases/download/v0.3.0/SHA256SUMS" {
			t.Errorf("SHA256SumsURL = %q", info.SHA256SumsURL)
		}
		if info.UsingMyGo {
			t.Error("UsingMyGo = true, want false")
		}
	})

	t.Run("already up to date", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v0.2.1",
				"html_url": "https://github.com/dongyu-will/folio/releases/tag/v0.2.1",
			})
		}))
		defer srv.Close()

		info, err := checkGitHubRelease(context.Background(), srv.Client(), srv.URL, "0.2.1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if info != nil {
			t.Fatalf("got %+v, want nil when up to date", info)
		}
	})

	t.Run("http 404 returns errNoPublishedRelease", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.NotFound(w, r)
		}))
		defer srv.Close()

		info, err := checkGitHubRelease(context.Background(), srv.Client(), srv.URL, "0.2.1")
		if info != nil {
			t.Fatalf("got %+v, want nil", info)
		}
		if !errors.Is(err, errNoPublishedRelease) {
			t.Fatalf("err = %v, want errNoPublishedRelease", err)
		}
	})

	t.Run("non-HTTPS asset and api URLs rejected", func(t *testing.T) {
		if _, err := checkGitHubRelease(context.Background(), http.DefaultClient, "http://api.github.com/repos/dongyu-will/folio/releases/latest", "0.2.1"); err == nil {
			t.Fatal("expected error for plain http apiURL, got nil")
		}

		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v0.3.0",
				"html_url": "http://insecure.example/releases/v0.3.0",
				"assets": []map[string]any{
					{
						"name":                 "Folio-0.3.0.apk",
						"size":                 1024,
						"browser_download_url": "http://insecure.example/Folio-0.3.0.apk",
					},
					{
						"name":                 "SHA256SUMS",
						"size":                 100,
						"browser_download_url": "http://insecure.example/SHA256SUMS",
					},
				},
			})
		}))
		defer srv.Close()

		info, err := checkGitHubRelease(context.Background(), srv.Client(), srv.URL, "0.2.1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if info == nil {
			t.Fatal("expected updateInfo for newer release")
		}
		if info.APKURL != "" || info.APKName != "" {
			t.Errorf("non-HTTPS APK asset must be rejected, got URL=%q Name=%q", info.APKURL, info.APKName)
		}
		if info.SHA256SumsURL != "" {
			t.Errorf("non-HTTPS SHA256SUMS asset must be rejected, got %q", info.SHA256SumsURL)
		}
		if info.ReleaseURL != folioReleasesURL {
			t.Errorf("non-HTTPS html_url should fall back to %q, got %q", folioReleasesURL, info.ReleaseURL)
		}
	})

	t.Run("draft and prerelease skipped", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			draft      bool
			prerelease bool
		}{
			{"draft", true, false},
			{"prerelease", false, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"tag_name":   "v0.9.0",
						"draft":      tc.draft,
						"prerelease": tc.prerelease,
					})
				}))
				defer srv.Close()

				info, err := checkGitHubRelease(context.Background(), srv.Client(), srv.URL, "0.2.1")
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if info != nil {
					t.Fatalf("got %+v, want nil for %s release", info, tc.name)
				}
			})
		}
	})

	t.Run("prefers matching arch over generic apk", func(t *testing.T) {
		archTag := runtime.GOARCH
		if archTag == "amd64" {
			archTag = "x86_64"
		}
		wantName := fmt.Sprintf("Folio-0.3.0-android-%s.apk", archTag)
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v0.3.0",
				"assets": []map[string]any{
					{
						"name":                 "Folio-0.3.0-android-universal.apk",
						"size":                 200,
						"browser_download_url": "https://github.com/dongyu-will/folio/releases/download/v0.3.0/Folio-0.3.0-android-universal.apk",
					},
					{
						"name":                 wantName,
						"size":                 150,
						"browser_download_url": "https://github.com/dongyu-will/folio/releases/download/v0.3.0/" + wantName,
					},
				},
			})
		}))
		defer srv.Close()

		info, err := checkGitHubRelease(context.Background(), srv.Client(), srv.URL, "0.2.1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if info == nil || info.APKName != wantName {
			t.Fatalf("APKName = %v, want %q", info, wantName)
		}
	})
}

func TestParseSHA256Sums(t *testing.T) {
	const (
		hashA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		hashB = "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"
		hashC = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	)
	content := strings.Join([]string{
		"# checksums",
		"",
		"not-a-valid-hash  Folio-0.3.0.apk",
		hashA + "  Folio-0.3.0-darwin.tar.gz",
		hashB + " *./Folio-0.3.0-android.apk",
		hashC + "  dist/Folio-0.3.0-arm64.apk",
	}, "\r\n")

	if got, ok := parseSHA256Sums(content, "Folio-0.3.0-darwin.tar.gz"); !ok || got != hashA {
		t.Errorf("parseSHA256Sums(darwin) = (%q, %v), want (%q, true)", got, ok, hashA)
	}
	if got, ok := parseSHA256Sums(content, "Folio-0.3.0-android.apk"); !ok || got != strings.ToLower(hashB) {
		t.Errorf("parseSHA256Sums(android) = (%q, %v), want (%q, true)", got, ok, strings.ToLower(hashB))
	}
	if got, ok := parseSHA256Sums(content, "Folio-0.3.0-arm64.apk"); !ok || got != hashC {
		t.Errorf("parseSHA256Sums(arm64 basename fallback) = (%q, %v), want (%q, true)", got, ok, hashC)
	}
	if got, ok := parseSHA256Sums(content, "Folio-0.3.0.apk"); ok || got != "" {
		t.Errorf("parseSHA256Sums(invalid hash entry) = (%q, %v), want (\"\", false)", got, ok)
	}
	if got, ok := parseSHA256Sums(content, "missing.apk"); ok || got != "" {
		t.Errorf("parseSHA256Sums(missing) = (%q, %v), want (\"\", false)", got, ok)
	}
}

func TestDownloadAPKToFile(t *testing.T) {
	payload := bytes.Repeat([]byte("FOLIO-APK-CONTENT-"), 4096)
	sum := sha256.Sum256(payload)
	validHash := hex.EncodeToString(sum[:])

	t.Run("valid sha256 and progress callback", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/vnd.android.package-archive")
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			_, _ = w.Write(payload)
		}))
		defer srv.Close()

		dir := t.TempDir()
		dest := filepath.Join(dir, "folio-0.3.0.apk")

		var calls int
		var lastDownloaded, lastTotal int64
		err := downloadAPKToFile(context.Background(), srv.Client(), srv.URL+"/folio.apk", dest, validHash, func(downloaded, total int64) {
			calls++
			if downloaded < lastDownloaded {
				t.Errorf("progress went backwards: %d < %d", downloaded, lastDownloaded)
			}
			lastDownloaded = downloaded
			lastTotal = total
		})
		if err != nil {
			t.Fatalf("downloadAPKToFile() error = %v", err)
		}
		if calls < 2 {
			t.Errorf("progress called %d times, want >= 2", calls)
		}
		if lastDownloaded != int64(len(payload)) || lastTotal != int64(len(payload)) {
			t.Errorf("final progress = (%d, %d), want (%d, %d)", lastDownloaded, lastTotal, len(payload), len(payload))
		}
		gotBytes, err := os.ReadFile(dest)
		if err != nil {
			t.Fatalf("ReadFile(dest): %v", err)
		}
		if !bytes.Equal(gotBytes, payload) {
			t.Fatal("downloaded file content mismatch")
		}
		entries, _ := os.ReadDir(dir)
		if len(entries) != 1 || entries[0].Name() != "folio-0.3.0.apk" {
			t.Errorf("unexpected files in dir: %v", entries)
		}
	})

	t.Run("corrupted sha256 fails and removes temp file", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(payload)
		}))
		defer srv.Close()

		dir := t.TempDir()
		dest := filepath.Join(dir, "folio-0.3.0.apk")
		wrongHash := strings.Repeat("0", 64)

		err := downloadAPKToFile(context.Background(), srv.Client(), srv.URL+"/folio.apk", dest, wrongHash, nil)
		if err == nil {
			t.Fatal("expected SHA-256 mismatch error, got nil")
		}
		if !strings.Contains(err.Error(), "SHA-256") {
			t.Errorf("error = %q, want SHA-256 mention", err.Error())
		}
		if _, statErr := os.Stat(dest); !os.IsNotExist(statErr) {
			t.Errorf("dest file should not exist after checksum failure, statErr=%v", statErr)
		}
		entries, _ := os.ReadDir(dir)
		if len(entries) != 0 {
			t.Errorf("temp file leaked after checksum failure: %v", entries)
		}
	})

	t.Run("non-HTTPS URL rejected", func(t *testing.T) {
		dir := t.TempDir()
		dest := filepath.Join(dir, "folio.apk")
		err := downloadAPKToFile(context.Background(), http.DefaultClient, "http://example.com/folio.apk", dest, "", nil)
		if err == nil {
			t.Fatal("expected error for non-HTTPS URL, got nil")
		}
		entries, _ := os.ReadDir(dir)
		if len(entries) != 0 {
			t.Errorf("unexpected files created: %v", entries)
		}
	})

	t.Run("HTTPS redirect to HTTP rejected", func(t *testing.T) {
		plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(payload)
		}))
		defer plain.Close()

		tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, plain.URL+"/evil.apk", http.StatusFound)
		}))
		defer tlsSrv.Close()

		dir := t.TempDir()
		dest := filepath.Join(dir, "folio.apk")
		err := downloadAPKToFile(context.Background(), tlsSrv.Client(), tlsSrv.URL+"/redirect", dest, validHash, nil)
		if err == nil {
			t.Fatal("expected error on HTTPS->HTTP downgrade redirect, got nil")
		}
		entries, _ := os.ReadDir(dir)
		if len(entries) != 0 {
			t.Errorf("unexpected files created on rejected redirect: %v", entries)
		}
	})

	t.Run("enforces max APK size limit and cleans temp file", func(t *testing.T) {
		prevMax := maxUpdateAPKBytes
		maxUpdateAPKBytes = 1024
		t.Cleanup(func() { maxUpdateAPKBytes = prevMax })

		// Stream more than maxUpdateAPKBytes without setting Content-Length.
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/octet-stream")
			flusher, _ := w.(http.Flusher)
			chunk := bytes.Repeat([]byte("x"), 512)
			for range 4 {
				_, _ = w.Write(chunk)
				if flusher != nil {
					flusher.Flush()
				}
			}
		}))
		defer srv.Close()

		dir := t.TempDir()
		dest := filepath.Join(dir, "oversized.apk")
		err := downloadAPKToFile(context.Background(), srv.Client(), srv.URL+"/big.apk", dest, validHash, nil)
		if err == nil {
			t.Fatal("expected oversized download error, got nil")
		}
		entries, _ := os.ReadDir(dir)
		if len(entries) != 0 {
			t.Errorf("temp file leaked after size-cap failure: %v", entries)
		}
	})
}

func TestInstallAndroidAPKFlow(t *testing.T) {
	apkBytes := []byte("PK\x03\x04dummy-apk-payload-for-folio-0.3.0")
	sum := sha256.Sum256(apkBytes)
	apkHash := hex.EncodeToString(sum[:])

	var apkDownloads atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/SHA256SUMS":
			_, _ = fmt.Fprintf(w, "%s  Folio-0.3.0.apk\n", apkHash)
		case "/Folio-0.3.0.apk":
			apkDownloads.Add(1)
			_, _ = w.Write(apkBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cacheDir := t.TempDir()
	// Seed a stale APK that should be cleaned up.
	staleAPK := filepath.Join(cacheDir, "Folio-0.2.0.apk")
	if err := os.WriteFile(staleAPK, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	info := &updateInfo{
		Version:       "0.3.0",
		APKName:       "../../Folio-0.3.0.apk", // unsafe path should be sanitized to basename
		APKURL:        srv.URL + "/Folio-0.3.0.apk",
		SHA256SumsURL: srv.URL + "/SHA256SUMS",
	}

	getDir := func(context.Context) (androidUpdateCacheInfo, error) {
		return androidUpdateCacheInfo{Dir: cacheDir, UsableSpace: 256 << 20}, nil
	}

	var installedPath string
	res, err := installAndroidAPK(
		context.Background(),
		srv.Client(),
		info,
		getDir,
		func(_ context.Context, p string) (updateInstallResult, error) {
			installedPath = p
			return updateInstallResult{PermissionRequired: true}, nil
		},
		nil,
	)
	if err != nil {
		t.Fatalf("first installAndroidAPK() error = %v", err)
	}
	if !res.PermissionRequired {
		t.Fatal("expected PermissionRequired == true")
	}
	wantPath := filepath.Join(cacheDir, "Folio-0.3.0.apk")
	if res.PendingPath != wantPath {
		t.Fatalf("res.PendingPath = %q, want %q", res.PendingPath, wantPath)
	}
	if installedPath != wantPath {
		t.Fatalf("installer path = %q, want %q", installedPath, wantPath)
	}
	if _, err := os.Stat(staleAPK); !os.IsNotExist(err) {
		t.Fatalf("stale APK should have been cleaned up, stat err = %v", err)
	}
	if apkDownloads.Load() != 1 {
		t.Fatalf("apkDownloads = %d, want 1", apkDownloads.Load())
	}

	// Second attempt after user grants permission reuses the verified cached APK.
	var progressCalled bool
	res2, err := installAndroidAPK(
		context.Background(),
		srv.Client(),
		info,
		getDir,
		func(_ context.Context, p string) (updateInstallResult, error) {
			if p != wantPath {
				t.Errorf("second installer path = %q, want %q", p, wantPath)
			}
			return updateInstallResult{}, nil
		},
		func(downloaded, total int64) {
			progressCalled = downloaded == int64(len(apkBytes)) && total == int64(len(apkBytes))
		},
	)
	if err != nil {
		t.Fatalf("second installAndroidAPK() error = %v", err)
	}
	if res2.PermissionRequired || res2.RelaunchRequired || res2.FallbackURL != "" || res2.PendingPath != wantPath {
		t.Fatalf("unexpected second install result: %+v", res2)
	}
	if apkDownloads.Load() != 1 {
		t.Fatalf("expected verified cached APK reuse without re-downloading, downloads=%d", apkDownloads.Load())
	}
	if !progressCalled {
		t.Error("expected progress callback on cached APK reuse")
	}
}

func TestInstallAppUpdateFallback(t *testing.T) {
	res, err := installAppUpdate(context.Background(), &updateInfo{
		Version:    "0.3.0",
		ReleaseURL: "https://github.com/dongyu-will/folio/releases/tag/v0.3.0",
	}, nil)
	if err != nil {
		t.Fatalf("installAppUpdate() error = %v", err)
	}
	if res.FallbackURL != "https://github.com/dongyu-will/folio/releases/tag/v0.3.0" {
		t.Fatalf("FallbackURL = %q", res.FallbackURL)
	}

	res2, err := installAppUpdate(context.Background(), &updateInfo{
		Version:    "0.3.0",
		ReleaseURL: "http://evil.example/release",
	}, nil)
	if err != nil {
		t.Fatalf("installAppUpdate() error = %v", err)
	}
	if res2.FallbackURL != folioReleasesURL {
		t.Fatalf("FallbackURL for non-HTTPS ReleaseURL = %q, want %q", res2.FallbackURL, folioReleasesURL)
	}
}

func TestLoadCertPoolWithExtraDir(t *testing.T) {
	if pool := loadCertPoolWithExtraDir(filepath.Join(t.TempDir(), "missing")); pool != nil {
		t.Fatal("expected nil pool for missing cert dir")
	}

	emptyDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(emptyDir, "junk.txt"), []byte("not a cert"), 0o644); err != nil {
		t.Fatal(err)
	}
	if pool := loadCertPoolWithExtraDir(emptyDir); pool != nil {
		t.Fatal("expected nil pool when no valid certificates exist")
	}

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	pemBytes := pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: srv.Certificate().Raw,
	})
	pemDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(pemDir, "9a5ba575.0"), append([]byte("Android Conscrypt PEM\n"), pemBytes...), 0o644); err != nil {
		t.Fatal(err)
	}

	pool := loadCertPoolWithExtraDir(pemDir)
	if pool == nil {
		t.Fatal("expected non-nil cert pool for valid PEM cert dir")
	}
	client := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				MinVersion: tls.VersionTLS12,
				RootCAs:    pool,
			},
		},
	}
	resp, err := client.Get(srv.URL)
	if err != nil {
		t.Fatalf("TLS request using loaded extra CA pool failed: %v", err)
	}
	_ = resp.Body.Close()

	derDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(derDir, "root.der"), srv.Certificate().Raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if derPool := loadCertPoolWithExtraDir(derDir); derPool == nil {
		t.Fatal("expected non-nil cert pool for valid DER cert dir")
	}
}

func TestAndroidProxyFunc(t *testing.T) {
	for _, k := range proxyEnvVars {
		t.Setenv(k, "")
	}

	t.Run("consults native proxy when base returns nil", func(t *testing.T) {
		var nativeCalls atomic.Int32
		proxyFn := newAndroidProxyFunc(
			func(*http.Request) (*url.URL, error) { return nil, nil },
			func(context.Context) (*url.URL, error) {
				nativeCalls.Add(1)
				return parseProxyURL("http://127.0.0.1:7890")
			},
		)

		req, _ := http.NewRequest(http.MethodGet, "https://github.com/dongyu-will/folio", nil)
		got, err := proxyFn(req)
		if err != nil {
			t.Fatalf("proxyFn() error = %v", err)
		}
		if got == nil || got.String() != "http://127.0.0.1:7890" {
			t.Fatalf("proxyFn() = %v, want http://127.0.0.1:7890", got)
		}
		if nativeCalls.Load() != 1 {
			t.Fatalf("nativeCalls = %d, want 1", nativeCalls.Load())
		}

		// Loopback target must bypass native proxy.
		localReq, _ := http.NewRequest(http.MethodGet, "https://127.0.0.1:8443/update-android.json", nil)
		localProxy, err := proxyFn(localReq)
		if err != nil || localProxy != nil {
			t.Fatalf("loopback proxy = (%v, %v), want (nil, nil)", localProxy, err)
		}
		if nativeCalls.Load() != 1 {
			t.Fatalf("loopback request should not call native proxy, calls=%d", nativeCalls.Load())
		}
	})

	t.Run("supports bracketed IPv6 proxy and respects base proxy", func(t *testing.T) {
		baseURL, _ := url.Parse("http://proxy.internal:8080")
		var nativeCalls atomic.Int32
		proxyWithBase := newAndroidProxyFunc(
			func(*http.Request) (*url.URL, error) { return baseURL, nil },
			func(context.Context) (*url.URL, error) {
				nativeCalls.Add(1)
				return parseProxyURL("http://[::1]:7890")
			},
		)
		req, _ := http.NewRequest(http.MethodGet, "https://github.com", nil)
		got, err := proxyWithBase(req)
		if err != nil || got == nil || got.String() != "http://proxy.internal:8080" {
			t.Fatalf("proxyWithBase() = (%v, %v)", got, err)
		}
		if nativeCalls.Load() != 0 {
			t.Fatalf("native proxy should not run when base proxy matched, calls=%d", nativeCalls.Load())
		}

		ipv6Proxy, err := parseProxyURL("http://[::1]:7890")
		if err != nil || ipv6Proxy == nil || ipv6Proxy.Host != "[::1]:7890" {
			t.Fatalf("parseProxyURL(ipv6) = (%v, %v)", ipv6Proxy, err)
		}
		if p, err := parseProxyURL(""); err != nil || p != nil {
			t.Fatalf("parseProxyURL(empty) = (%v, %v), want (nil, nil)", p, err)
		}
	})

	t.Run("skips native proxy when explicit NO_PROXY env is set", func(t *testing.T) {
		t.Setenv("NO_PROXY", "*")
		var nativeCalls atomic.Int32
		proxyFn := newAndroidProxyFunc(
			func(*http.Request) (*url.URL, error) { return nil, nil },
			func(context.Context) (*url.URL, error) {
				nativeCalls.Add(1)
				return parseProxyURL("http://127.0.0.1:7890")
			},
		)
		req, _ := http.NewRequest(http.MethodGet, "https://github.com", nil)
		got, err := proxyFn(req)
		if err != nil || got != nil {
			t.Fatalf("proxyFn() with NO_PROXY = (%v, %v), want (nil, nil)", got, err)
		}
		if nativeCalls.Load() != 0 {
			t.Fatalf("expected 0 nativeCalls when NO_PROXY set, got %d", nativeCalls.Load())
		}
	})

	t.Run("caches proxy lookup within TTL and fails open on error", func(t *testing.T) {
		var calls atomic.Int32
		lookup := newCachedProxyLookup(50*time.Millisecond, func(context.Context) (*url.URL, error) {
			calls.Add(1)
			return parseProxyURL("http://127.0.0.1:1080")
		})
		for i := range 3 {
			u, err := lookup(context.Background())
			if err != nil || u == nil || u.String() != "http://127.0.0.1:1080" {
				t.Fatalf("call %d: (%v, %v)", i, u, err)
			}
		}
		if calls.Load() != 1 {
			t.Fatalf("cached lookup calls = %d, want 1", calls.Load())
		}

		failOpen := newAndroidProxyFunc(nil, func(context.Context) (*url.URL, error) {
			return nil, errors.New("native unavailable")
		})
		req, _ := http.NewRequest(http.MethodGet, "https://github.com", nil)
		if got, err := failOpen(req); err != nil || got != nil {
			t.Fatalf("failOpen = (%v, %v), want (nil, nil)", got, err)
		}
	})
}

func TestScoreAPKAsset(t *testing.T) {
	cases := []struct {
		name string
		arch string
		want int
	}{
		{"folio-0.3.0-android-arm64.apk", "arm64", 3},
		{"folio-0.3.0-android-arm64-v8a.apk", "arm64", 3},
		{"folio-0.3.0-android-aarch64.apk", "arm64", 3},
		{"folio-0.3.0-android-armeabi-v7a.apk", "arm", 3},
		{"folio-0.3.0-android-armv7.apk", "arm", 3},
		{"folio-0.3.0-android-x86_64.apk", "amd64", 3},
		{"folio-0.3.0-android-amd64.apk", "amd64", 3},
		{"folio-0.3.0-android-x86.apk", "386", 3},
		{"folio-0.3.0-android-386.apk", "386", 3},
		{"folio-0.3.0-android-universal.apk", "arm64", 2},
		{"folio-0.3.0-android.apk", "arm64", 2},
		{"folio-0.386.0-android.apk", "arm64", 2},
		// Explicitly mismatched CPU architectures must be rejected (-1).
		{"folio-0.3.0-android-x86_64.apk", "arm64", -1},
		{"folio-0.3.0-android-amd64.apk", "arm64", -1},
		{"folio-0.3.0-android-armeabi-v7a.apk", "arm64", -1},
		{"folio-0.3.0-android-armv7.apk", "arm64", -1},
		{"folio-0.3.0-android-x86.apk", "arm64", -1},
		{"folio-0.3.0-android-arm64.apk", "amd64", -1},
		{"folio-0.3.0-android-arm64.apk", "arm", -1},
	}
	for _, tc := range cases {
		if got := scoreAPKAsset(tc.name, tc.arch); got != tc.want {
			t.Errorf("scoreAPKAsset(%q, %q) = %d, want %d", tc.name, tc.arch, got, tc.want)
		}
	}

	// selectReleaseAssets must reject when only mismatched-ABI APKs exist.
	apk, _ := selectReleaseAssets([]githubReleaseAsset{
		{
			Name:               "folio-0.3.0-android-x86_64.apk",
			Size:               1000,
			BrowserDownloadURL: "https://github.com/dongyu-will/folio/releases/download/v0.3.0/folio-0.3.0-android-x86_64.apk",
		},
		{
			Name:               "folio-0.3.0-android-armeabi-v7a.apk",
			Size:               900,
			BrowserDownloadURL: "https://github.com/dongyu-will/folio/releases/download/v0.3.0/folio-0.3.0-android-armeabi-v7a.apk",
		},
	}, "arm64")
	if apk != nil {
		t.Fatalf("selectReleaseAssets() selected mismatched ABI %+v, want nil", apk)
	}
}

func TestCheckAndroidManifestAndFallback(t *testing.T) {
	prevBackoff := updateMetadataRetryBackoff
	updateMetadataRetryBackoff = 5 * time.Millisecond
	t.Cleanup(func() { updateMetadataRetryBackoff = prevBackoff })

	const (
		arm64Hash = "1111111111111111111111111111111111111111111111111111111111111111"
		univHash  = "2222222222222222222222222222222222222222222222222222222222222222"
		topHash   = "3333333333333333333333333333333333333333333333333333333333333333"
	)

	t.Run("selects exact arch from apks without touching GitHub API", func(t *testing.T) {
		var manifestHits, apiHits atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/update-android.json":
				manifestHits.Add(1)
				_ = json.NewEncoder(w).Encode(androidManifest{
					Version:    "0.3.0",
					Notes:      "  Android 0.3.0 release  ",
					ReleaseURL: "https://github.com/dongyu-will/folio/releases/tag/v0.3.0",
					APKURL:     "https://github.com/dongyu-will/folio/releases/download/v0.3.0/folio-0.3.0-top.apk",
					APKName:    "folio-0.3.0-top.apk",
					APKSize:    500,
					SHA256:     topHash,
					APKs: map[string]androidManifestAPK{
						"arm64": {
							URL:    "https://github.com/dongyu-will/folio/releases/download/v0.3.0/folio-0.3.0-android-arm64.apk",
							Name:   "folio-0.3.0-android-arm64.apk",
							Size:   20987787,
							SHA256: strings.ToUpper(arm64Hash),
						},
						"universal": {
							URL:    "https://github.com/dongyu-will/folio/releases/download/v0.3.0/folio-0.3.0-android-universal.apk",
							Name:   "folio-0.3.0-android-universal.apk",
							Size:   60107932,
							SHA256: univHash,
						},
					},
				})
			case "/releases/latest":
				apiHits.Add(1)
				http.Error(w, "should not be called", http.StatusInternalServerError)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		info, err := checkAndroidUpdate(context.Background(), srv.Client(), srv.URL+"/update-android.json", srv.URL+"/releases/latest", "0.2.1", "arm64")
		if err != nil {
			t.Fatalf("checkAndroidUpdate() error = %v", err)
		}
		if info == nil {
			t.Fatal("checkAndroidUpdate() = nil, want updateInfo")
		}
		if manifestHits.Load() != 1 || apiHits.Load() != 0 {
			t.Fatalf("hits manifest=%d api=%d, want 1 and 0", manifestHits.Load(), apiHits.Load())
		}
		if info.Version != "0.3.0" || info.Notes != "Android 0.3.0 release" {
			t.Errorf("version/notes = (%q, %q)", info.Version, info.Notes)
		}
		if info.APKName != "folio-0.3.0-android-arm64.apk" || info.APKSize != 20987787 || info.SHA256 != arm64Hash {
			t.Errorf("arm64 selection = (%q, %d, %q)", info.APKName, info.APKSize, info.SHA256)
		}

		// Unknown arch falls back to "universal" inside apks.
		infoUniv, err := checkAndroidUpdate(context.Background(), srv.Client(), srv.URL+"/update-android.json", srv.URL+"/releases/latest", "0.2.1", "amd64")
		if err != nil || infoUniv == nil {
			t.Fatalf("universal fallback = (%+v, %v)", infoUniv, err)
		}
		if infoUniv.APKName != "folio-0.3.0-android-universal.apk" || infoUniv.SHA256 != univHash {
			t.Errorf("universal selection = (%q, %q)", infoUniv.APKName, infoUniv.SHA256)
		}

		// Already up-to-date returns (nil, nil) without calling GitHub API.
		infoSame, err := checkAndroidUpdate(context.Background(), srv.Client(), srv.URL+"/update-android.json", srv.URL+"/releases/latest", "0.3.0", "arm64")
		if err != nil || infoSame != nil {
			t.Fatalf("up-to-date = (%+v, %v), want (nil, nil)", infoSame, err)
		}
		if apiHits.Load() != 0 {
			t.Fatalf("GitHub API should not be called when manifest succeeds, apiHits=%d", apiHits.Load())
		}
	})

	t.Run("top-level apkUrl fallback and HTTPS enforcement", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/top.json":
				_ = json.NewEncoder(w).Encode(androidManifest{
					Version:    "0.3.0",
					ReleaseURL: "http://insecure.example/tag",
					APKURL:     "https://github.com/dongyu-will/folio/releases/download/v0.3.0/folio-0.3.0-android-arm64.apk",
					APKName:    "folio-0.3.0-android-arm64.apk",
					APKSize:    1234,
					SHA256:     topHash,
				})
			case "/insecure.json":
				_ = json.NewEncoder(w).Encode(androidManifest{
					Version: "0.3.0",
					APKURL:  "http://insecure.example/folio-0.3.0.apk",
					APKs: map[string]androidManifestAPK{
						"arm64": {URL: "http://insecure.example/folio-arm64.apk", Name: "folio-arm64.apk"},
					},
				})
			case "/badsha.json":
				_ = json.NewEncoder(w).Encode(androidManifest{
					Version: "0.3.0",
					APKURL:  "https://github.com/dongyu-will/folio/releases/download/v0.3.0/folio-0.3.0.apk",
					SHA256:  "not-a-sha256",
				})
			}
		}))
		defer srv.Close()

		info, err := checkAndroidManifest(context.Background(), srv.Client(), srv.URL+"/top.json", "0.2.1", "arm64")
		if err != nil || info == nil {
			t.Fatalf("top.json = (%+v, %v)", info, err)
		}
		if info.ReleaseURL != folioReleasesURL {
			t.Errorf("non-HTTPS releaseUrl should fall back to %q, got %q", folioReleasesURL, info.ReleaseURL)
		}
		if info.APKName != "folio-0.3.0-android-arm64.apk" || info.SHA256 != topHash {
			t.Errorf("top-level APK = (%q, %q)", info.APKName, info.SHA256)
		}

		// Top-level arm64 APK must be rejected on amd64.
		infoMismatch, err := checkAndroidManifest(context.Background(), srv.Client(), srv.URL+"/top.json", "0.2.1", "amd64")
		if err != nil || infoMismatch == nil {
			t.Fatalf("top.json mismatch = (%+v, %v)", infoMismatch, err)
		}
		if infoMismatch.APKURL != "" {
			t.Errorf("expected mismatched top-level APK to be rejected, got %q", infoMismatch.APKURL)
		}

		// Non-HTTPS URLs rejected.
		infoInsecure, err := checkAndroidManifest(context.Background(), srv.Client(), srv.URL+"/insecure.json", "0.2.1", "arm64")
		if err != nil || infoInsecure == nil {
			t.Fatalf("insecure.json = (%+v, %v)", infoInsecure, err)
		}
		if infoInsecure.APKURL != "" {
			t.Errorf("expected non-HTTPS APK URLs to be rejected, got %q", infoInsecure.APKURL)
		}

		// Malformed SHA-256 rejected with error.
		if _, err := checkAndroidManifest(context.Background(), srv.Client(), srv.URL+"/badsha.json", "0.2.1", "arm64"); err == nil {
			t.Fatal("expected error for malformed SHA-256 in manifest")
		}
	})

	t.Run("404 manifest falls back to GitHub Releases API", func(t *testing.T) {
		var manifestHits, apiHits atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/update-android.json":
				manifestHits.Add(1)
				http.NotFound(w, r)
			case "/releases/latest":
				apiHits.Add(1)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"tag_name": "v0.3.1",
					"body":     "Fallback from GitHub API",
					"html_url": "https://github.com/dongyu-will/folio/releases/tag/v0.3.1",
					"assets": []map[string]any{
						{
							"name":                 "folio-0.3.1-android-arm64.apk",
							"size":                 4096,
							"browser_download_url": "https://github.com/dongyu-will/folio/releases/download/v0.3.1/folio-0.3.1-android-arm64.apk",
						},
					},
				})
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		info, err := checkAndroidUpdate(context.Background(), srv.Client(), srv.URL+"/update-android.json", srv.URL+"/releases/latest", "0.2.1", "arm64")
		if err != nil || info == nil {
			t.Fatalf("fallback checkAndroidUpdate() = (%+v, %v)", info, err)
		}
		if manifestHits.Load() != 1 || apiHits.Load() != 1 {
			t.Fatalf("hits manifest=%d api=%d, want 1 and 1", manifestHits.Load(), apiHits.Load())
		}
		if info.Version != "0.3.1" || info.APKName != "folio-0.3.1-android-arm64.apk" {
			t.Errorf("fallback info = %+v", info)
		}

		// Both 404 -> errNoPublishedRelease.
		_, err = checkAndroidUpdate(context.Background(), srv.Client(), srv.URL+"/missing-manifest", srv.URL+"/missing-api", "0.2.1", "arm64")
		if !errors.Is(err, errNoPublishedRelease) {
			t.Fatalf("both 404 err = %v, want errNoPublishedRelease", err)
		}
	})
}

func TestMetadataRetryOnTransientErrors(t *testing.T) {
	prevBackoff := updateMetadataRetryBackoff
	updateMetadataRetryBackoff = 5 * time.Millisecond
	t.Cleanup(func() { updateMetadataRetryBackoff = prevBackoff })

	t.Run("retries once on HTTP 503", func(t *testing.T) {
		var attempts atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if attempts.Add(1) == 1 {
				http.Error(w, "temporary outage", http.StatusServiceUnavailable)
				return
			}
			_ = json.NewEncoder(w).Encode(androidManifest{
				Version: "0.3.0",
				APKURL:  "https://github.com/dongyu-will/folio/releases/download/v0.3.0/folio-0.3.0-android-arm64.apk",
			})
		}))
		defer srv.Close()

		info, err := checkAndroidManifest(context.Background(), srv.Client(), srv.URL, "0.2.1", "arm64")
		if err != nil || info == nil || info.Version != "0.3.0" {
			t.Fatalf("retry on 503 = (%+v, %v)", info, err)
		}
		if attempts.Load() != 2 {
			t.Fatalf("attempts = %d, want 2", attempts.Load())
		}
	})

	t.Run("retries once on transient connection drop", func(t *testing.T) {
		var attempts atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if attempts.Add(1) == 1 {
				if hj, ok := w.(http.Hijacker); ok {
					conn, _, err := hj.Hijack()
					if err == nil {
						_ = conn.Close()
						return
					}
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v0.3.2",
			})
		}))
		defer srv.Close()

		info, err := checkGitHubRelease(context.Background(), srv.Client(), srv.URL, "0.2.1")
		if err != nil || info == nil || info.Version != "0.3.2" {
			t.Fatalf("retry on drop = (%+v, %v)", info, err)
		}
		if attempts.Load() != 2 {
			t.Fatalf("attempts = %d, want 2", attempts.Load())
		}
	})

	t.Run("does not retry 404 or insecure redirect", func(t *testing.T) {
		var notFoundAttempts atomic.Int32
		srv404 := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			notFoundAttempts.Add(1)
			http.NotFound(w, r)
		}))
		defer srv404.Close()

		_, err := checkAndroidManifest(context.Background(), srv404.Client(), srv404.URL, "0.2.1", "arm64")
		if !errors.Is(err, errNoPublishedRelease) {
			t.Fatalf("404 err = %v, want errNoPublishedRelease", err)
		}
		if notFoundAttempts.Load() != 1 {
			t.Fatalf("404 attempts = %d, want 1", notFoundAttempts.Load())
		}

		plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"version":"0.9.0"}`))
		}))
		defer plain.Close()

		var redirectAttempts atomic.Int32
		srvRedir := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			redirectAttempts.Add(1)
			http.Redirect(w, r, plain.URL+"/manifest.json", http.StatusFound)
		}))
		defer srvRedir.Close()

		_, err = checkAndroidManifest(context.Background(), srvRedir.Client(), srvRedir.URL, "0.2.1", "arm64")
		if !errors.Is(err, errInsecureRedirect) {
			t.Fatalf("redirect err = %v, want errInsecureRedirect", err)
		}
		if redirectAttempts.Load() != 1 {
			t.Fatalf("insecure redirect attempts = %d, want 1", redirectAttempts.Load())
		}
	})
}

func TestDownloadAPKStallTimeoutAndCancel(t *testing.T) {
	prevStall := downloadStallTimeout
	downloadStallTimeout = 80 * time.Millisecond
	t.Cleanup(func() { downloadStallTimeout = prevStall })

	t.Run("stalled download fails cleanly and cleans temp file", func(t *testing.T) {
		releaseServer := make(chan struct{})
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/octet-stream")
			flusher, _ := w.(http.Flusher)
			_, _ = w.Write([]byte("partial-apk-chunk"))
			if flusher != nil {
				flusher.Flush()
			}
			select {
			case <-r.Context().Done():
			case <-releaseServer:
			}
		}))
		defer func() {
			close(releaseServer)
			srv.Close()
		}()

		dir := t.TempDir()
		dest := filepath.Join(dir, "stalled.apk")
		start := time.Now()
		err := downloadAPKToFile(context.Background(), srv.Client(), srv.URL+"/stalled.apk", dest, strings.Repeat("a", 64), nil)
		elapsed := time.Since(start)
		if !errors.Is(err, errDownloadStalled) {
			t.Fatalf("stalled download err = %v, want errDownloadStalled", err)
		}
		if elapsed > 2*time.Second {
			t.Errorf("stall timeout took too long: %v", elapsed)
		}
		entries, _ := os.ReadDir(dir)
		if len(entries) != 0 {
			t.Errorf("temp file leaked after stall timeout: %v", entries)
		}
	})

	t.Run("active trickling download completes without false stall", func(t *testing.T) {
		chunks := [][]byte{
			[]byte("chunk-1-"),
			[]byte("chunk-2-"),
			[]byte("chunk-3-"),
			[]byte("chunk-4-"),
			[]byte("chunk-5"),
		}
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			flusher, _ := w.(http.Flusher)
			for _, ch := range chunks {
				_, _ = w.Write(ch)
				if flusher != nil {
					flusher.Flush()
				}
				time.Sleep(25 * time.Millisecond)
			}
		}))
		defer srv.Close()

		dir := t.TempDir()
		dest := filepath.Join(dir, "trickle.apk")
		trickleSum := sha256.Sum256([]byte("chunk-1-chunk-2-chunk-3-chunk-4-chunk-5"))
		if err := downloadAPKToFile(context.Background(), srv.Client(), srv.URL+"/trickle.apk", dest, hex.EncodeToString(trickleSum[:]), nil); err != nil {
			t.Fatalf("active trickling download failed: %v", err)
		}
		got, err := os.ReadFile(dest)
		if err != nil {
			t.Fatalf("ReadFile: %v", err)
		}
		if string(got) != "chunk-1-chunk-2-chunk-3-chunk-4-chunk-5" {
			t.Fatalf("downloaded bytes = %q", string(got))
		}
	})

	t.Run("context cancellation aborts download cleanly", func(t *testing.T) {
		started := make(chan struct{})
		releaseServer := make(chan struct{})
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			flusher, _ := w.(http.Flusher)
			_, _ = w.Write([]byte("start"))
			if flusher != nil {
				flusher.Flush()
			}
			close(started)
			select {
			case <-r.Context().Done():
			case <-releaseServer:
			}
		}))
		defer func() {
			close(releaseServer)
			srv.Close()
		}()

		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			<-started
			cancel()
		}()

		dir := t.TempDir()
		dest := filepath.Join(dir, "canceled.apk")
		err := downloadAPKToFile(ctx, srv.Client(), srv.URL+"/canceled.apk", dest, strings.Repeat("a", 64), nil)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled download err = %v, want context.Canceled", err)
		}
		entries, _ := os.ReadDir(dir)
		if len(entries) != 0 {
			t.Errorf("temp file leaked after cancel: %v", entries)
		}
	})
}

func TestPendingAndroidUpdateLifecycle(t *testing.T) {
	apkBytes := []byte("PK\x03\x04pending-apk-no-sha256sums-test-payload")
	sum := sha256.Sum256(apkBytes)
	apkHash := hex.EncodeToString(sum[:])

	var downloads atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downloads.Add(1)
		_, _ = w.Write(apkBytes)
	}))
	defer srv.Close()

	cacheDir := t.TempDir()
	getDir := func(context.Context) (androidUpdateCacheInfo, error) {
		return androidUpdateCacheInfo{Dir: cacheDir, UsableSpace: 256 << 20}, nil
	}
	getDirStr := func(context.Context) (string, error) { return cacheDir, nil }

	info := &updateInfo{
		Version:    "0.3.0",
		Notes:      "修复若干问题",
		ReleaseURL: "https://github.com/dongyu-will/folio/releases/tag/v0.3.0",
		APKName:    "folio-0.3.0-android-arm64.apk",
		APKURL:     srv.URL + "/folio-0.3.0-android-arm64.apk",
		SHA256:     apkHash,
	}

	// 1. First install downloads APK and persists pending.json BEFORE invoking installer.
	var pendingSeenBeforeInstaller bool
	res, err := installAndroidAPK(
		context.Background(),
		srv.Client(),
		info,
		getDir,
		func(_ context.Context, apkPath string) (updateInstallResult, error) {
			p, loadErr := loadPendingAndroidUpdate(cacheDir)
			if loadErr == nil && p != nil && p.Version == "0.3.0" && p.SHA256 == apkHash && p.Path == apkPath {
				pendingSeenBeforeInstaller = true
			}
			return updateInstallResult{PermissionRequired: true}, nil
		},
		nil,
	)
	if err != nil {
		t.Fatalf("first installAndroidAPK() error = %v", err)
	}
	if !res.PermissionRequired {
		t.Fatal("expected PermissionRequired == true")
	}
	if res.PendingPath != filepath.Join(cacheDir, "folio-0.3.0-android-arm64.apk") {
		t.Fatalf("expected res.PendingPath propagated, got %q", res.PendingPath)
	}
	if !pendingSeenBeforeInstaller {
		t.Fatal("expected pending.json with computed SHA-256 to be written BEFORE invoking installer")
	}
	if downloads.Load() != 1 {
		t.Fatalf("downloads = %d, want 1", downloads.Load())
	}

	// 2. Retrying install WITHOUT remote SHA256/SHA256SUMS reuses verified cached APK via pending.json.
	noRemoteHashInfo := *info
	noRemoteHashInfo.SHA256 = ""
	res2, err := installAndroidAPK(
		context.Background(),
		srv.Client(),
		&noRemoteHashInfo,
		getDir,
		func(_ context.Context, apkPath string) (updateInstallResult, error) {
			return updateInstallResult{DeferredUntilForeground: true}, nil
		},
		nil,
	)
	if err != nil {
		t.Fatalf("second installAndroidAPK() error = %v", err)
	}
	if !res2.DeferredUntilForeground {
		t.Fatal("expected DeferredUntilForeground == true")
	}
	if downloads.Load() != 1 {
		t.Fatalf("expected cache reuse via pending.json without re-downloading, downloads=%d", downloads.Load())
	}

	// 3. Simulated process restart: checkPendingAndroidUpdateWith returns valid info + permission status.
	pendingInfo, canInstall := checkPendingAndroidUpdateWith(
		context.Background(),
		getDirStr,
		func(context.Context) (bool, error) { return true, nil },
		"0.2.1",
	)
	if pendingInfo == nil || !canInstall {
		t.Fatalf("checkPendingAndroidUpdateWith() = (%+v, %v), want non-nil info and canInstall=true", pendingInfo, canInstall)
	}
	if pendingInfo.Version != "0.3.0" || pendingInfo.SHA256 != apkHash || pendingInfo.Notes != "修复若干问题" || !pendingInfo.canDirectInstall() {
		t.Fatalf("unexpected pendingInfo = %+v", pendingInfo)
	}
	if pendingInfo.PendingPath == "" {
		t.Fatal("expected PendingPath to be set")
	}

	// 4. Offline install directly from PendingPath (APKURL cleared) works with zero network hits!
	offlineInfo := *pendingInfo
	offlineInfo.APKURL = ""
	var offlineInstalledPath string
	resOffline, err := installAndroidAPK(
		context.Background(),
		srv.Client(),
		&offlineInfo,
		getDir,
		func(_ context.Context, p string) (updateInstallResult, error) {
			offlineInstalledPath = p
			return updateInstallResult{}, nil
		},
		nil,
	)
	if err != nil {
		t.Fatalf("offline installAndroidAPK() error = %v", err)
	}
	if resOffline.PermissionRequired || resOffline.DeferredUntilForeground || resOffline.FallbackURL != "" {
		t.Fatalf("unexpected offline result: %+v", resOffline)
	}
	if offlineInstalledPath != pendingInfo.PendingPath {
		t.Fatalf("offline installer path = %q, want %q", offlineInstalledPath, pendingInfo.PendingPath)
	}
	if downloads.Load() != 1 {
		t.Fatalf("offline pending install must not re-download, downloads=%d", downloads.Load())
	}

	// 5. After upgrading to 0.3.0, checkPendingAndroidUpdateWith cleans up pending.json and APK.
	staleInfo, staleCanInstall := checkPendingAndroidUpdateWith(
		context.Background(),
		getDirStr,
		func(context.Context) (bool, error) { return true, nil },
		"0.3.0",
	)
	if staleInfo != nil || staleCanInstall {
		t.Fatalf("expected (nil, false) after upgrade, got (%+v, %v)", staleInfo, staleCanInstall)
	}
	entries, _ := os.ReadDir(cacheDir)
	if len(entries) != 0 {
		t.Fatalf("expected cacheDir to be cleaned after upgrade, remaining=%v", entries)
	}

	// 6. Corrupted APK digest triggers cleanup and returns (nil, false).
	corruptAPK := filepath.Join(cacheDir, "folio-0.4.0.apk")
	if err := os.WriteFile(corruptAPK, []byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := savePendingAndroidUpdate(cacheDir, pendingAndroidUpdate{
		Version: "0.4.0",
		Path:    corruptAPK,
		SHA256:  apkHash,
	}); err != nil {
		t.Fatal(err)
	}
	if gotInfo, gotCan := checkPendingAndroidUpdateWith(context.Background(), getDirStr, nil, "0.3.0"); gotInfo != nil || gotCan {
		t.Fatalf("corrupt pending APK should return (nil, false), got (%+v, %v)", gotInfo, gotCan)
	}
	entries, _ = os.ReadDir(cacheDir)
	if len(entries) != 0 {
		t.Fatalf("corrupt pending files should be cleaned, remaining=%v", entries)
	}

	// 7. Path traversal outside cacheDir is rejected and external file is NOT deleted.
	outsideDir := t.TempDir()
	outsideAPK := filepath.Join(outsideDir, "outside.apk")
	if err := os.WriteFile(outsideAPK, apkBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := savePendingAndroidUpdate(cacheDir, pendingAndroidUpdate{
		Version: "0.5.0",
		Path:    outsideAPK,
		SHA256:  apkHash,
	}); err != nil {
		t.Fatal(err)
	}
	if gotInfo, gotCan := checkPendingAndroidUpdateWith(context.Background(), getDirStr, nil, "0.3.0"); gotInfo != nil || gotCan {
		t.Fatalf("outside pending APK should return (nil, false), got (%+v, %v)", gotInfo, gotCan)
	}
	if _, err := os.Stat(outsideAPK); err != nil {
		t.Fatalf("outside file must not be deleted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cacheDir, pendingAndroidUpdateFile)); !os.IsNotExist(err) {
		t.Fatalf("invalid pending.json should be removed, err=%v", err)
	}
}

func TestSettingsLastUpdateCheckUnixPersistence(t *testing.T) {
	store := notebook.NewStore(t.TempDir())
	want := notebook.Settings{
		Appearance:          "dark",
		LastUpdateCheckUnix: 1763560000,
	}
	if err := store.SaveSettings(want); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}
	got, err := store.ReadSettings()
	if err != nil {
		t.Fatalf("ReadSettings: %v", err)
	}
	if got.LastUpdateCheckUnix != want.LastUpdateCheckUnix {
		t.Fatalf("LastUpdateCheckUnix = %d, want %d", got.LastUpdateCheckUnix, want.LastUpdateCheckUnix)
	}
}

func TestAndroidAPKFailClosedSHA256(t *testing.T) {
	apkBytes := []byte("PK\x03\x04fail-closed-test")
	var apkHits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/SHA256SUMS":
			_, _ = fmt.Fprintf(w, "%s  other.apk\n", strings.Repeat("b", 64))
		case "/folio.apk":
			apkHits.Add(1)
			_, _ = w.Write(apkBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// 1. downloadAPKToFileWithDigest rejects empty and malformed SHA-256 without hitting network.
	dir := t.TempDir()
	dest := filepath.Join(dir, "folio.apk")
	if _, _, err := downloadAPKToFileWithDigest(context.Background(), srv.Client(), srv.URL+"/folio.apk", dest, "", nil); !errors.Is(err, errMissingAPKSHA256) {
		t.Fatalf("empty sha256 err = %v, want errMissingAPKSHA256", err)
	}
	if _, _, err := downloadAPKToFileWithDigest(context.Background(), srv.Client(), srv.URL+"/folio.apk", dest, "not-hex", nil); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("malformed sha256 err = %v, want invalid SHA-256 error", err)
	}
	if apkHits.Load() != 0 {
		t.Fatalf("expected 0 APK downloads on invalid/missing digest, got %d", apkHits.Load())
	}

	// 2. installAndroidAPK rejects missing SHA256/SHA256SUMS and omitted APKName while keeping existing cached APK intact.
	cacheDir := t.TempDir()
	existingAPK := filepath.Join(cacheDir, "folio-0.3.0.apk")
	if err := os.WriteFile(existingAPK, []byte("cached-good"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := savePendingAndroidUpdate(cacheDir, pendingAndroidUpdate{
		Version: "0.3.0",
		Path:    existingAPK,
		SHA256:  sha256HexBytes([]byte("cached-good")),
	}); err != nil {
		t.Fatal(err)
	}
	getCache := func(context.Context) (androidUpdateCacheInfo, error) {
		return androidUpdateCacheInfo{Dir: cacheDir, UsableSpace: 256 << 20}, nil
	}
	for _, tc := range []struct {
		name string
		info *updateInfo
	}{
		{
			name: "missing-digest-and-sums",
			info: &updateInfo{Version: "0.4.0", APKName: "folio.apk", APKURL: srv.URL + "/folio.apk"},
		},
		{
			name: "sums-omits-apk-name",
			info: &updateInfo{Version: "0.4.0", APKName: "folio.apk", APKURL: srv.URL + "/folio.apk", SHA256SumsURL: srv.URL + "/SHA256SUMS"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := installAndroidAPK(context.Background(), srv.Client(), tc.info, getCache, func(context.Context, string) (updateInstallResult, error) {
				t.Fatal("installer must not be invoked without verified SHA-256")
				return updateInstallResult{}, nil
			}, nil)
			if !errors.Is(err, errMissingAPKSHA256) {
				t.Fatalf("%s err = %v, want errMissingAPKSHA256", tc.name, err)
			}
			if _, statErr := os.Stat(existingAPK); statErr != nil {
				t.Fatalf("existing cached APK must be preserved on fail-closed error: %v", statErr)
			}
			if _, statErr := os.Stat(filepath.Join(cacheDir, pendingAndroidUpdateFile)); statErr != nil {
				t.Fatalf("existing pending.json must be preserved on fail-closed error: %v", statErr)
			}
		})
	}
	if apkHits.Load() != 0 {
		t.Fatalf("expected 0 APK downloads across fail-closed install checks, got %d", apkHits.Load())
	}
	if got := summarizeUpdateError(errMissingAPKSHA256); !strings.Contains(got, "缺少安装包校验信息") {
		t.Fatalf("unexpected friendly error for missing SHA-256: %q", got)
	}
}

func sha256HexBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestAndroidAPKStoragePreflight(t *testing.T) {
	apkBytes := bytes.Repeat([]byte("A"), 2048)
	apkHash := sha256HexBytes(apkBytes)

	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/known.apk":
			w.Header().Set("Content-Length", strconv.Itoa(len(apkBytes)))
			_, _ = w.Write(apkBytes)
		case "/chunked.apk":
			flusher, _ := w.(http.Flusher)
			for range 4 {
				_, _ = w.Write(bytes.Repeat([]byte("C"), 1024))
				if flusher != nil {
					flusher.Flush()
				}
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	seedStaleCache := func(t *testing.T, dir string) []string {
		t.Helper()
		staleAPK := filepath.Join(dir, "folio-0.3.0.apk")
		staleTmp := filepath.Join(dir, ".folio-update-stale.tmp")
		stalePendingTmp := filepath.Join(dir, ".pending-stale.tmp")
		for _, p := range []string{staleAPK, staleTmp, stalePendingTmp} {
			if err := os.WriteFile(p, []byte("stale-cache-bytes"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := savePendingAndroidUpdate(dir, pendingAndroidUpdate{
			Version: "0.3.0",
			Path:    staleAPK,
			SHA256:  sha256HexBytes([]byte("stale-cache-bytes")),
		}); err != nil {
			t.Fatal(err)
		}
		return []string{
			staleAPK,
			staleTmp,
			stalePendingTmp,
			filepath.Join(dir, pendingAndroidUpdateFile),
		}
	}
	assertStalePruned := func(t *testing.T, paths []string) {
		t.Helper()
		for _, p := range paths {
			if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("expected stale cache file %s to be pruned before preflight, stat err = %v", p, err)
			}
		}
	}

	cases := []struct {
		name        string
		usableSpace int64
		apkSize     int64
		urlPath     string
		wantHits    int32
	}{
		{"zero-usable-space", 0, 0, "/known.apk", 0},
		{"below-64mib-reserve", androidUpdateStorageReserveBytes - 1, 0, "/known.apk", 0},
		{"known-apk-size-exceeds-space", androidUpdateStorageReserveBytes + 1024, 2048, "/known.apk", 0},
		{"content-length-exceeds-space", androidUpdateStorageReserveBytes + 1024, 0, "/known.apk", 1},
		{"chunked-stream-exceeds-reserve", androidUpdateStorageReserveBytes + 1024, 0, "/chunked.apk", 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hits.Store(0)
			cacheDir := t.TempDir()
			stalePaths := seedStaleCache(t, cacheDir)
			info := &updateInfo{
				Version: "0.4.0",
				APKName: "folio-0.4.0.apk",
				APKURL:  srv.URL + tc.urlPath,
				APKSize: tc.apkSize,
				SHA256:  apkHash,
			}
			var cacheCalls atomic.Int32
			getCache := func(context.Context) (androidUpdateCacheInfo, error) {
				cacheCalls.Add(1)
				return androidUpdateCacheInfo{Dir: cacheDir, UsableSpace: tc.usableSpace}, nil
			}
			_, err := installAndroidAPK(context.Background(), srv.Client(), info, getCache, func(context.Context, string) (updateInstallResult, error) {
				t.Fatal("installer must not be invoked when storage preflight fails")
				return updateInstallResult{}, nil
			}, nil)
			if !errors.Is(err, errInsufficientUpdateStorage) {
				t.Fatalf("%s err = %v, want errInsufficientUpdateStorage", tc.name, err)
			}
			if hits.Load() != tc.wantHits {
				t.Fatalf("%s network hits = %d, want %d", tc.name, hits.Load(), tc.wantHits)
			}
			if cacheCalls.Load() != 2 {
				t.Fatalf("%s getCacheInfo calls = %d, want 2 after stale cleanup", tc.name, cacheCalls.Load())
			}
			assertStalePruned(t, stalePaths)
		})
	}
	if got := summarizeUpdateError(errInsufficientUpdateStorage); got != "设备存储空间不足，请清理空间后重试" {
		t.Fatalf("unexpected friendly error for storage preflight: %q", got)
	}
}

func TestAndroidAPKStoragePreflightReclaimsStaleCache(t *testing.T) {
	apkBytes := bytes.Repeat([]byte("N"), 2048)
	apkHash := sha256HexBytes(apkBytes)

	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Length", strconv.Itoa(len(apkBytes)))
		_, _ = w.Write(apkBytes)
	}))
	defer srv.Close()

	t.Run("reclaiming-stale-files-unblocks-download", func(t *testing.T) {
		hits.Store(0)
		cacheDir := t.TempDir()
		staleAPK := filepath.Join(cacheDir, "folio-0.3.0.apk")
		staleTmp := filepath.Join(cacheDir, ".folio-update-old.tmp")
		stalePendingTmp := filepath.Join(cacheDir, ".pending-old.tmp")
		for _, p := range []string{staleAPK, staleTmp, stalePendingTmp} {
			if err := os.WriteFile(p, bytes.Repeat([]byte("S"), 4096), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := savePendingAndroidUpdate(cacheDir, pendingAndroidUpdate{
			Version: "0.3.0",
			Path:    staleAPK,
			SHA256:  sha256HexBytes(bytes.Repeat([]byte("S"), 4096)),
		}); err != nil {
			t.Fatal(err)
		}

		var cacheCalls atomic.Int32
		getCache := func(context.Context) (androidUpdateCacheInfo, error) {
			cacheCalls.Add(1)
			// Simulate low free space while stale files remain on disk, and reclaimed
			// space once clearPendingAndroidUpdateDir removes them.
			for _, p := range []string{staleAPK, staleTmp, stalePendingTmp, filepath.Join(cacheDir, pendingAndroidUpdateFile)} {
				if _, err := os.Stat(p); err == nil {
					return androidUpdateCacheInfo{
						Dir:         cacheDir,
						UsableSpace: androidUpdateStorageReserveBytes + 512,
					}, nil
				}
			}
			return androidUpdateCacheInfo{
				Dir:         cacheDir,
				UsableSpace: androidUpdateStorageReserveBytes + 64<<10,
			}, nil
		}

		var installedPath string
		info := &updateInfo{
			Version: "0.4.0",
			APKName: "folio-0.4.0.apk",
			APKURL:  srv.URL + "/folio-0.4.0.apk",
			APKSize: int64(len(apkBytes)),
			SHA256:  apkHash,
		}
		res, err := installAndroidAPK(context.Background(), srv.Client(), info, getCache, func(_ context.Context, apkPath string) (updateInstallResult, error) {
			installedPath = apkPath
			return updateInstallResult{}, nil
		}, nil)
		if err != nil {
			t.Fatalf("installAndroidAPK failed after reclaiming stale cache: %v", err)
		}
		if cacheCalls.Load() != 2 {
			t.Fatalf("expected 2 getCacheInfo calls, got %d", cacheCalls.Load())
		}
		if hits.Load() != 1 {
			t.Fatalf("expected 1 APK download hit, got %d", hits.Load())
		}
		wantPath := filepath.Join(cacheDir, "folio-0.4.0.apk")
		if installedPath != wantPath || res.PendingPath != wantPath {
			t.Fatalf("installedPath=%q pendingPath=%q, want %q", installedPath, res.PendingPath, wantPath)
		}
		for _, p := range []string{staleAPK, staleTmp, stalePendingTmp} {
			if _, statErr := os.Stat(p); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("expected stale file %s removed, stat err = %v", p, statErr)
			}
		}
	})

	t.Run("refresh-cache-info-error-returns-cleanly", func(t *testing.T) {
		hits.Store(0)
		cacheDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(cacheDir, "folio-0.3.0.apk"), []byte("stale"), 0o644); err != nil {
			t.Fatal(err)
		}
		refreshErr := errors.New("statfs failed after cleanup")
		var cacheCalls atomic.Int32
		getCache := func(context.Context) (androidUpdateCacheInfo, error) {
			if cacheCalls.Add(1) == 1 {
				return androidUpdateCacheInfo{Dir: cacheDir, UsableSpace: androidUpdateStorageReserveBytes + 512}, nil
			}
			return androidUpdateCacheInfo{}, refreshErr
		}
		info := &updateInfo{
			Version: "0.4.0",
			APKName: "folio-0.4.0.apk",
			APKURL:  srv.URL + "/folio-0.4.0.apk",
			APKSize: int64(len(apkBytes)),
			SHA256:  apkHash,
		}
		_, err := installAndroidAPK(context.Background(), srv.Client(), info, getCache, func(context.Context, string) (updateInstallResult, error) {
			t.Fatal("installer must not run when refreshed getCacheInfo fails")
			return updateInstallResult{}, nil
		}, nil)
		if !errors.Is(err, refreshErr) {
			t.Fatalf("err = %v, want %v", err, refreshErr)
		}
		if hits.Load() != 0 {
			t.Fatalf("expected 0 network hits when refreshed getCacheInfo fails, got %d", hits.Load())
		}
	})
}

func TestInstallAndroidAPKPropagatesPendingPathOnInstallerError(t *testing.T) {
	apkBytes := []byte("PK\x03\x04installer-err-test")
	apkHash := sha256HexBytes(apkBytes)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(apkBytes)
	}))
	defer srv.Close()

	cacheDir := t.TempDir()
	info := &updateInfo{
		Version: "0.4.0",
		APKName: "folio-0.4.0.apk",
		APKURL:  srv.URL + "/folio-0.4.0.apk",
		SHA256:  apkHash,
	}
	res, err := installAndroidAPK(
		context.Background(),
		srv.Client(),
		info,
		func(context.Context) (androidUpdateCacheInfo, error) {
			return androidUpdateCacheInfo{Dir: cacheDir, UsableSpace: 256 << 20}, nil
		},
		func(context.Context, string) (updateInstallResult, error) {
			return updateInstallResult{}, errors.New("系统未找到可用的 APK 安装程序")
		},
		nil,
	)
	if err == nil {
		t.Fatal("expected installer error")
	}
	wantPath := filepath.Join(cacheDir, "folio-0.4.0.apk")
	if res.PendingPath != wantPath {
		t.Fatalf("expected PendingPath=%q propagated even on installer error, got %q", wantPath, res.PendingPath)
	}
}

func TestAndroidKotlinBridgeContracts(t *testing.T) {
	pluginRaw, err := os.ReadFile(filepath.Join("internal", "androidopen", "android", "OpenNotesPlugin.kt"))
	if err != nil {
		t.Fatalf("read OpenNotesPlugin.kt: %v", err)
	}
	pluginSrc := string(pluginRaw)
	if !strings.Contains(pluginSrc, `"usableSpace"`) || !strings.Contains(pluginSrc, "dir.usableSpace") {
		t.Fatal("OpenNotesPlugin.kt updateCacheDir must return dir.usableSpace")
	}
	if !strings.Contains(pluginSrc, "emitInstallError") || !strings.Contains(pluginSrc, `put("status", "error")`) {
		t.Fatal("OpenNotesPlugin.kt resumeDeferredInstall must emit installState error events")
	}

	coverRaw, err := os.ReadFile(filepath.Join("internal", "androidopen", "android", "LaunchCover.kt"))
	if err != nil {
		t.Fatalf("read LaunchCover.kt: %v", err)
	}
	coverSrc := string(coverRaw)
	actIdx := strings.Index(coverSrc, "PluginHost.emit(PLUGIN_ID, EVENT_ACTIVITY_RESUMED)")
	guardIdx := strings.Index(coverSrc, "if (!surfaceLost)")
	surfIdx := strings.Index(coverSrc, "PluginHost.emit(PLUGIN_ID, EVENT_SURFACE_RESUMED)")
	if actIdx < 0 || guardIdx < 0 || surfIdx < 0 {
		t.Fatalf("missing expected LaunchCover resume emit markers (act=%d guard=%d surf=%d)", actIdx, guardIdx, surfIdx)
	}
	if !(actIdx < guardIdx && guardIdx < surfIdx) {
		t.Fatalf("expected EVENT_ACTIVITY_RESUMED before !surfaceLost guard and EVENT_SURFACE_RESUMED after it (act=%d guard=%d surf=%d)", actIdx, guardIdx, surfIdx)
	}
}

func TestNormalizeReleaseURL(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"https://github.com/dongyu-will/folio/releases/tag/v0.5.0", "https://github.com/dongyu-will/folio/releases/tag/v0.5.0"},
		{"  https://github.com/dongyu-will/folio/releases/tag/v0.5.0 \n", "https://github.com/dongyu-will/folio/releases/tag/v0.5.0"},
		{"http://github.com/dongyu-will/folio/releases/tag/v0.5.0", folioReleasesURL},
		{"", folioReleasesURL},
		{"   ", folioReleasesURL},
		{"https://", folioReleasesURL},
		{"://bad-url", folioReleasesURL},
	}
	for _, tc := range cases {
		if got := normalizeReleaseURL(tc.raw); got != tc.want {
			t.Errorf("normalizeReleaseURL(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestCompareSemverToken(t *testing.T) {
	cases := []struct {
		x, y string
		want int
	}{
		{"1", "1", 0},
		{"alpha", "alpha", 0},
		{"2", "10", -1},
		{"10", "2", 1},
		{"1", "alpha", -1},
		{"alpha", "1", 1},
		{"alpha", "beta", -1},
		{"beta", "alpha", 1},
	}
	for _, tc := range cases {
		if got := compareSemverToken(tc.x, tc.y); got != tc.want {
			t.Errorf("compareSemverToken(%q, %q) = %d, want %d", tc.x, tc.y, got, tc.want)
		}
	}
}

func TestFetchUpdateMetadata(t *testing.T) {
	t.Run("rejects non-HTTPS URL", func(t *testing.T) {
		if _, err := fetchUpdateMetadata(context.Background(), http.DefaultClient, "http://example.com/meta.json", updateMetadataFetchOptions{
			reqErrLabel: "检查更新失败",
			bodyLabel:   "更新清单",
		}); err == nil {
			t.Fatal("expected error for non-HTTPS URL, got nil")
		}
	})

	t.Run("enforces 2 MiB metadata cap and propagates status checks", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/exact":
				_, _ = w.Write(bytes.Repeat([]byte("a"), maxUpdateMetadataBytes))
			case "/oversized":
				_, _ = w.Write(bytes.Repeat([]byte("a"), maxUpdateMetadataBytes+1))
			case "/ratelimit403":
				w.Header().Set("X-RateLimit-Remaining", "0")
				w.WriteHeader(http.StatusForbidden)
			case "/ratelimit429":
				w.WriteHeader(http.StatusTooManyRequests)
			case "/bad500":
				w.WriteHeader(http.StatusInternalServerError)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		prevBackoff := updateMetadataRetryBackoff
		updateMetadataRetryBackoff = time.Millisecond
		t.Cleanup(func() { updateMetadataRetryBackoff = prevBackoff })

		data, err := fetchUpdateMetadata(context.Background(), srv.Client(), srv.URL+"/exact", updateMetadataFetchOptions{
			reqErrLabel: "下载校验文件失败",
			bodyLabel:   "校验文件",
		})
		if err != nil {
			t.Fatalf("exact cap unexpected error: %v", err)
		}
		if len(data) != maxUpdateMetadataBytes {
			t.Fatalf("len(data) = %d, want %d", len(data), maxUpdateMetadataBytes)
		}

		if _, err := fetchSHA256Sums(context.Background(), srv.Client(), srv.URL+"/oversized"); err == nil || err.Error() != "校验文件超过最大大小限制" {
			t.Fatalf("oversized fetchSHA256Sums err = %v, want 校验文件超过最大大小限制", err)
		}
		if _, err := fetchSHA256Sums(context.Background(), srv.Client(), srv.URL+"/bad500"); err == nil || err.Error() != "下载校验文件失败：HTTP 500" {
			t.Fatalf("500 fetchSHA256Sums err = %v, want 下载校验文件失败：HTTP 500", err)
		}
		if _, err := checkGitHubRelease(context.Background(), srv.Client(), srv.URL+"/ratelimit403", "0.2.1"); err == nil || !strings.Contains(err.Error(), "GitHub API 请求频率受限（HTTP 403）") {
			t.Fatalf("403 rate limit err = %v", err)
		}
		if _, err := checkGitHubRelease(context.Background(), srv.Client(), srv.URL+"/ratelimit429", "0.2.1"); err == nil || !strings.Contains(err.Error(), "GitHub API 请求频率受限（HTTP 429）") {
			t.Fatalf("429 rate limit err = %v", err)
		}
	})
}

func TestCallAndroidPlugin(t *testing.T) {
	origCall := androidPluginCall
	t.Cleanup(func() { androidPluginCall = origCall })

	var nextJSON string
	var nextErr error
	var lastMethod string
	var lastArgs any
	androidPluginCall = func(_ context.Context, method string, args, reply any) error {
		lastMethod = method
		lastArgs = args
		if nextErr != nil {
			return nextErr
		}
		return json.Unmarshal([]byte(nextJSON), reply)
	}

	t.Run("androidUpdateCacheInfoFn success and errors", func(t *testing.T) {
		nextErr = nil
		nextJSON = `{"dir":"/cache/updates","usableSpace":1048576}`
		info, err := androidUpdateCacheInfoFn(context.Background())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if lastMethod != "updateCacheDir" || info.Dir != "/cache/updates" || info.UsableSpace != 1048576 {
			t.Fatalf("got method=%q info=%+v", lastMethod, info)
		}

		nextJSON = `{"error":"permission denied"}`
		if _, err := androidUpdateCacheInfoFn(context.Background()); err == nil || err.Error() != "permission denied" {
			t.Fatalf("reply.Error = %v, want permission denied", err)
		}

		nextErr = errors.New("bridge down")
		if _, err := androidUpdateCacheInfoFn(context.Background()); err == nil || !errors.Is(err, nextErr) || !strings.Contains(err.Error(), "无法获取更新缓存目录：") {
			t.Fatalf("wrapped call err = %v, want wrapped bridge down", err)
		}
	})

	t.Run("androidInstallAPK statuses and errors", func(t *testing.T) {
		nextErr = nil
		nextJSON = `{"status":"permission_required"}`
		res, err := androidInstallAPK(context.Background(), "/cache/app.apk")
		if err != nil || !res.PermissionRequired {
			t.Fatalf("installAPK = (%+v, %v), want PermissionRequired", res, err)
		}
		if lastMethod != "installAPK" {
			t.Fatalf("lastMethod = %q, want installAPK", lastMethod)
		}
		if m, ok := lastArgs.(map[string]any); !ok || m["path"] != "/cache/app.apk" {
			t.Fatalf("lastArgs = %#v, want path=/cache/app.apk", lastArgs)
		}

		nextJSON = `{"error":"installer unavailable"}`
		if _, err := androidInstallAPK(context.Background(), "/cache/app.apk"); err == nil || err.Error() != "installer unavailable" {
			t.Fatalf("reply.Error = %v, want installer unavailable", err)
		}

		nextErr = errors.New("rpc timeout")
		if _, err := androidInstallAPK(context.Background(), "/cache/app.apk"); err == nil || !errors.Is(err, nextErr) || !strings.Contains(err.Error(), "无法启动系统安装器：") {
			t.Fatalf("wrapped call err = %v, want wrapped rpc timeout", err)
		}
	})

	t.Run("unwrapped transport error when errPrefix is empty", func(t *testing.T) {
		nextErr = errors.New("native error")
		var reply struct {
			androidPluginReply
		}
		err := callAndroidPlugin(context.Background(), "systemProxy", nil, &reply, "")
		if !errors.Is(err, nextErr) || err.Error() != "native error" {
			t.Fatalf("callAndroidPlugin err = %v, want native error", err)
		}
	})
}

func TestCheckAppUpdateDarwinMyGoErrorDoesNotFallback(t *testing.T) {
	t.Run("darwin with mygo enabled returns mygo error without GitHub fallback", func(t *testing.T) {
		wantErr := errors.New(`mygo: checking for updates: Get "https://github.com/dongyu-will/folio/releases/latest/download/update-darwin-arm64.json": HTTP 503`)
		githubCalls := 0
		androidCalls := 0

		info, err := checkAppUpdateWith(
			context.Background(),
			"darwin",
			func() bool { return true },
			func(context.Context) (*mygo.Update, error) {
				return nil, wantErr
			},
			func(context.Context) (*updateInfo, error) {
				androidCalls++
				return &updateInfo{Version: "9.9.9"}, nil
			},
			func(context.Context) (*updateInfo, error) {
				githubCalls++
				return &updateInfo{Version: "0.9.0", ReleaseURL: folioReleasesURL}, nil
			},
		)
		if info != nil {
			t.Fatalf("expected nil updateInfo on mygo error, got %+v", info)
		}
		if !errors.Is(err, wantErr) {
			t.Fatalf("err = %v, want %v", err, wantErr)
		}
		if githubCalls != 0 {
			t.Fatalf("expected checkGitHubRelease not to be called, got %d calls", githubCalls)
		}
		if androidCalls != 0 {
			t.Fatalf("expected checkAndroidUpdate not to be called, got %d calls", androidCalls)
		}
	})

	t.Run("darwin with mygo enabled returns ctx error on cancellation", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		githubCalls := 0

		info, err := checkAppUpdateWith(
			ctx,
			"darwin",
			func() bool { return true },
			func(context.Context) (*mygo.Update, error) {
				return nil, errors.New("wrapped cancel")
			},
			func(context.Context) (*updateInfo, error) {
				t.Fatal("androidCheck must not be called on darwin")
				return nil, nil
			},
			func(context.Context) (*updateInfo, error) {
				githubCalls++
				return nil, nil
			},
		)
		if info != nil {
			t.Fatalf("expected nil updateInfo, got %+v", info)
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if githubCalls != 0 {
			t.Fatalf("expected 0 github fallback calls, got %d", githubCalls)
		}
	})

	t.Run("darwin with mygo enabled returns signed update and up-to-date nil", func(t *testing.T) {
		githubCalls := 0
		info, err := checkAppUpdateWith(
			context.Background(),
			"darwin",
			func() bool { return true },
			func(context.Context) (*mygo.Update, error) {
				return &mygo.Update{Version: "v0.5.0", Notes: "  Signed release  "}, nil
			},
			func(context.Context) (*updateInfo, error) { return nil, nil },
			func(context.Context) (*updateInfo, error) {
				githubCalls++
				return nil, nil
			},
		)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if info == nil || !info.UsingMyGo || info.Version != "0.5.0" || info.Notes != "Signed release" || info.mygoUpdate == nil {
			t.Fatalf("unexpected updateInfo: %+v", info)
		}
		if githubCalls != 0 {
			t.Fatalf("expected 0 github calls, got %d", githubCalls)
		}

		upToDate, err := checkAppUpdateWith(
			context.Background(),
			"darwin",
			func() bool { return true },
			func(context.Context) (*mygo.Update, error) { return nil, nil },
			func(context.Context) (*updateInfo, error) { return nil, nil },
			func(context.Context) (*updateInfo, error) {
				githubCalls++
				return &updateInfo{Version: "0.5.0"}, nil
			},
		)
		if err != nil || upToDate != nil || githubCalls != 0 {
			t.Fatalf("up-to-date check got (%+v, %v, githubCalls=%d), want (nil, nil, 0)", upToDate, err, githubCalls)
		}
	})

	t.Run("darwin dev build with mygo disabled falls through to GitHub release check", func(t *testing.T) {
		mygoCalls := 0
		githubCalls := 0
		want := &updateInfo{Version: "0.5.0", ReleaseURL: folioReleasesURL}

		info, err := checkAppUpdateWith(
			context.Background(),
			"darwin",
			func() bool { return false },
			func(context.Context) (*mygo.Update, error) {
				mygoCalls++
				return nil, errors.New("should not be called")
			},
			func(context.Context) (*updateInfo, error) {
				t.Fatal("androidCheck must not be called on darwin")
				return nil, nil
			},
			func(context.Context) (*updateInfo, error) {
				githubCalls++
				return want, nil
			},
		)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if info != want || mygoCalls != 0 || githubCalls != 1 {
			t.Fatalf("got info=%+v mygoCalls=%d githubCalls=%d", info, mygoCalls, githubCalls)
		}
	})

	t.Run("android and windows dispatch remain unchanged", func(t *testing.T) {
		androidCalls := 0
		githubCalls := 0
		wantAndroid := &updateInfo{Version: "0.5.0", APKName: "folio-0.5.0-android-arm64.apk"}
		info, err := checkAppUpdateWith(
			context.Background(),
			"android",
			func() bool { return true },
			func(context.Context) (*mygo.Update, error) {
				t.Fatal("mygoCheck must not be called on android")
				return nil, nil
			},
			func(context.Context) (*updateInfo, error) {
				androidCalls++
				return wantAndroid, nil
			},
			func(context.Context) (*updateInfo, error) {
				githubCalls++
				return nil, nil
			},
		)
		if err != nil || info != wantAndroid || androidCalls != 1 || githubCalls != 0 {
			t.Fatalf("android dispatch got (%+v, %v, android=%d, github=%d)", info, err, androidCalls, githubCalls)
		}

		wantWin := &updateInfo{Version: "0.5.0", ReleaseURL: folioReleasesURL}
		info, err = checkAppUpdateWith(
			context.Background(),
			"windows",
			func() bool { return true },
			func(context.Context) (*mygo.Update, error) {
				t.Fatal("mygoCheck must not be called on windows")
				return nil, nil
			},
			func(context.Context) (*updateInfo, error) {
				t.Fatal("androidCheck must not be called on windows")
				return nil, nil
			},
			func(context.Context) (*updateInfo, error) {
				githubCalls++
				return wantWin, nil
			},
		)
		if err != nil || info != wantWin || githubCalls != 1 {
			t.Fatalf("windows dispatch got (%+v, %v, github=%d)", info, err, githubCalls)
		}
	})
}
