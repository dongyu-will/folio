package main

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runReleaseGate(t *testing.T, extraEnv map[string]string, args ...string) (string, error) {
	t.Helper()
	cmdArgs := append([]string{filepath.Join("scripts", "release_gates.py")}, args...)
	cmd := exec.Command("python3", cmdArgs...)
	env := append([]string{}, os.Environ()...)
	for k, v := range extraEnv {
		env = append(env, k+"="+v)
	}
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func writeExecutable(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func readKeyValueFile(t *testing.T, path string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	res := map[string]string{}
	for line := range strings.SplitSeq(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			t.Fatalf("unexpected line in %s: %q", path, line)
		}
		res[k] = v
	}
	return res
}

func TestReleaseWorkflowReferencesAllGates(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatalf("read release.yml: %v", err)
	}
	content := string(raw)
	for _, want := range []string{
		"scripts/release_gates.py check-macos-signing",
		"scripts/release_gates.py verify-macos-artifacts",
		"scripts/release_gates.py check-android-signing",
		"scripts/release_gates.py verify-android-apk",
		"scripts/release_gates.py verify-publish-artifacts",
		"scripts/release_gates.py publish-release",
		"secrets.ANDROID_RELEASE_CERT_SHA256 || vars.ANDROID_RELEASE_CERT_SHA256",
	} {
		if !strings.Contains(content, want) {
			t.Errorf(".github/workflows/release.yml missing expected gate reference %q", want)
		}
	}

	genSumsIdx := strings.Index(content, "- name: Generate SHA256SUMS")
	verifyPublishIdx := strings.Index(content, "- name: Verify required release artifacts")
	if genSumsIdx < 0 || verifyPublishIdx < 0 {
		t.Fatalf("missing expected publish steps: Generate SHA256SUMS=%d, Verify required release artifacts=%d", genSumsIdx, verifyPublishIdx)
	}
	if genSumsIdx > verifyPublishIdx {
		t.Errorf("expected Generate SHA256SUMS (idx %d) before Verify required release artifacts (idx %d)", genSumsIdx, verifyPublishIdx)
	}

	for _, stepName := range []string{
		"- name: Verify macOS release artifacts",
		"- name: Verify required release artifacts",
	} {
		idx := strings.Index(content, stepName)
		if idx < 0 {
			t.Fatalf("missing step %q in release.yml", stepName)
		}
		block := content[idx:]
		if next := strings.Index(block[len(stepName):], "\n      - "); next >= 0 {
			block = block[:len(stepName)+next]
		}
		if !strings.Contains(block, "TAG: ${{ needs.prepare.outputs.tag }}") {
			t.Errorf("step %q missing TAG env wiring in release.yml:\n%s", stepName, block)
		}
	}
}

func TestReleaseWorkflowWindowsPDFHelperDotNet10(t *testing.T) {
	workflowRaw, err := os.ReadFile(filepath.Join(".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatalf("read release.yml: %v", err)
	}
	workflow := string(workflowRaw)

	_, afterWin, ok := strings.Cut(workflow, "  build-windows:\n")
	if !ok {
		t.Fatalf(".github/workflows/release.yml missing build-windows job")
	}
	winJob, _, ok := strings.Cut(afterWin, "\n  build-android:\n")
	if !ok {
		t.Fatalf(".github/workflows/release.yml missing build-android job boundary after build-windows")
	}

	for _, want := range []string{
		`dotnet-version: "10.0.x"`,
		`hashFiles('go.sum', 'scripts/build-windows-pdf.ps1', 'scripts/render-pdf-win.cs')`,
		`name: Build bundled WinRT PDF helper`,
		`pwsh -File scripts/build-windows-pdf.ps1`,
	} {
		if !strings.Contains(winJob, want) {
			t.Errorf("build-windows job in .github/workflows/release.yml missing %q", want)
		}
	}
	for _, forbid := range []string{
		`dotnet-version: "8.0.x"`,
		`continue-on-error: true`,
		`(optional fallback exists)`,
	} {
		if strings.Contains(winJob, forbid) {
			t.Errorf("build-windows job in .github/workflows/release.yml must not contain %q", forbid)
		}
	}

	scriptRaw, err := os.ReadFile(filepath.Join("scripts", "build-windows-pdf.ps1"))
	if err != nil {
		t.Fatalf("read build-windows-pdf.ps1: %v", err)
	}
	script := string(scriptRaw)

	for _, want := range []string{
		`<TargetFramework>net10.0-windows10.0.19041.0</TargetFramework>`,
		`<PublishSingleFile>true</PublishSingleFile>`,
		`<SelfContained>false</SelfContained>`,
		`$LASTEXITCODE`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("scripts/build-windows-pdf.ps1 missing %q", want)
		}
	}
	if strings.Contains(script, `net8.0-windows10.0.19041.0`) {
		t.Errorf("scripts/build-windows-pdf.ps1 must not target net8.0-windows10.0.19041.0")
	}
}

func TestReleaseGatesMissingKeysOnTagAndPublicRelease(t *testing.T) {
	t.Run("macOS tag/public release fails closed without private key", func(t *testing.T) {
		out, err := runReleaseGate(t, map[string]string{
			"MANUAL_DRAFT":             "false",
			"MYGO_UPDATER_PRIVATE_KEY": "",
		}, "check-macos-signing")
		if err == nil {
			t.Fatalf("expected error, got success: %s", out)
		}
		if !strings.Contains(out, "MYGO_UPDATER_PRIVATE_KEY") {
			t.Fatalf("expected error mentioning MYGO_UPDATER_PRIVATE_KEY, got: %s", out)
		}
	})

	t.Run("Android tag/public release fails closed without keystore secrets or expected digest", func(t *testing.T) {
		out, err := runReleaseGate(t, map[string]string{
			"MANUAL_DRAFT":                   "false",
			"ANDROID_KEYSTORE_BASE64":        "",
			"MYGO_ANDROID_KEYSTORE_PASSWORD": "",
			"MYGO_ANDROID_KEY_PASSWORD":      "",
			"ANDROID_RELEASE_CERT_SHA256":    "",
		}, "check-android-signing")
		if err == nil {
			t.Fatalf("expected error, got success: %s", out)
		}
		for _, name := range []string{
			"ANDROID_KEYSTORE_BASE64",
			"MYGO_ANDROID_KEYSTORE_PASSWORD",
			"MYGO_ANDROID_KEY_PASSWORD",
			"ANDROID_RELEASE_CERT_SHA256",
		} {
			if !strings.Contains(out, name) {
				t.Errorf("expected error mentioning %s, got: %s", name, out)
			}
		}
	})

	t.Run("Android tag/public release fails closed when ANDROID_RELEASE_CERT_SHA256 is missing", func(t *testing.T) {
		out, err := runReleaseGate(t, map[string]string{
			"MANUAL_DRAFT":                   "false",
			"ANDROID_KEYSTORE_BASE64":        "ZHVtbXk=",
			"MYGO_ANDROID_KEYSTORE_PASSWORD": "pw",
			"MYGO_ANDROID_KEY_PASSWORD":      "pw",
			"ANDROID_RELEASE_CERT_SHA256":    "",
		}, "check-android-signing")
		if err == nil {
			t.Fatalf("expected error, got success: %s", out)
		}
		if !strings.Contains(out, "ANDROID_RELEASE_CERT_SHA256") {
			t.Fatalf("expected error mentioning ANDROID_RELEASE_CERT_SHA256, got: %s", out)
		}
	})
}

func TestReleaseGatesSecretlessManualDraftAndSignedDraft(t *testing.T) {
	tmp := t.TempDir()

	t.Run("secretless manual draft enters rehearsal mode for macOS and Android", func(t *testing.T) {
		macOutFile := filepath.Join(tmp, "mac.out")
		out, err := runReleaseGate(t, map[string]string{
			"MANUAL_DRAFT":             "true",
			"MYGO_UPDATER_PRIVATE_KEY": "",
			"GITHUB_OUTPUT":            macOutFile,
		}, "check-macos-signing")
		if err != nil {
			t.Fatalf("check-macos-signing failed: %v\n%s", err, out)
		}
		if got := readKeyValueFile(t, macOutFile)["mode"]; got != "rehearsal" {
			t.Fatalf("macOS mode = %q, want rehearsal", got)
		}

		andOutFile := filepath.Join(tmp, "android.out")
		out, err = runReleaseGate(t, map[string]string{
			"MANUAL_DRAFT":                   "true",
			"ANDROID_KEYSTORE_BASE64":        "",
			"MYGO_ANDROID_KEYSTORE_PASSWORD": "",
			"MYGO_ANDROID_KEY_PASSWORD":      "",
			"ANDROID_RELEASE_CERT_SHA256":    "",
			"GITHUB_OUTPUT":                  andOutFile,
		}, "check-android-signing")
		if err != nil {
			t.Fatalf("check-android-signing failed: %v\n%s", err, out)
		}
		if got := readKeyValueFile(t, andOutFile)["mode"]; got != "rehearsal" {
			t.Fatalf("Android mode = %q, want rehearsal", got)
		}
	})

	t.Run("manual draft with partial Android signing secrets fails closed", func(t *testing.T) {
		out, err := runReleaseGate(t, map[string]string{
			"MANUAL_DRAFT":                   "true",
			"ANDROID_KEYSTORE_BASE64":        "ZHVtbXk=",
			"MYGO_ANDROID_KEYSTORE_PASSWORD": "",
			"MYGO_ANDROID_KEY_PASSWORD":      "",
			"ANDROID_RELEASE_CERT_SHA256":    "",
		}, "check-android-signing")
		if err == nil {
			t.Fatalf("expected partial secrets to fail closed, got: %s", out)
		}
	})

	t.Run("manual draft with all secrets configured stays in signed mode", func(t *testing.T) {
		validDigest := strings.Repeat("ab", 32)
		macOutFile := filepath.Join(tmp, "mac-signed.out")
		out, err := runReleaseGate(t, map[string]string{
			"MANUAL_DRAFT":             "true",
			"MYGO_UPDATER_PRIVATE_KEY": "secret-key",
			"GITHUB_OUTPUT":            macOutFile,
		}, "check-macos-signing")
		if err != nil {
			t.Fatalf("signed macOS draft failed: %v\n%s", err, out)
		}
		if got := readKeyValueFile(t, macOutFile)["mode"]; got != "signed" {
			t.Fatalf("macOS mode = %q, want signed", got)
		}

		andOutFile := filepath.Join(tmp, "android-signed.out")
		out, err = runReleaseGate(t, map[string]string{
			"MANUAL_DRAFT":                   "true",
			"ANDROID_KEYSTORE_BASE64":        "ZHVtbXk=",
			"MYGO_ANDROID_KEYSTORE_PASSWORD": "pw",
			"MYGO_ANDROID_KEY_PASSWORD":      "pw",
			"ANDROID_RELEASE_CERT_SHA256":    validDigest,
			"GITHUB_OUTPUT":                  andOutFile,
		}, "check-android-signing")
		if err != nil {
			t.Fatalf("signed Android draft failed: %v\n%s", err, out)
		}
		if got := readKeyValueFile(t, andOutFile)["mode"]; got != "signed" {
			t.Fatalf("Android mode = %q, want signed", got)
		}
	})

	t.Run("rehearsal artifact verification forbids update feeds and accepts installers", func(t *testing.T) {
		macDir := filepath.Join(tmp, "rehearsal-macos")
		writeFile(t, filepath.Join(macDir, "Folio-0.4.0.dmg"), []byte("dmg"))
		out, err := runReleaseGate(t, map[string]string{
			"VERSION":      "0.4.0",
			"SIGNING_MODE": "rehearsal",
		}, "verify-macos-artifacts", "--dir", macDir)
		if err != nil {
			t.Fatalf("rehearsal macOS artifact check failed: %v\n%s", err, out)
		}

		writeFile(t, filepath.Join(macDir, "update-darwin-arm64.json"), []byte(`{"version":"0.4.0"}`))
		out, err = runReleaseGate(t, map[string]string{
			"VERSION":      "0.4.0",
			"SIGNING_MODE": "rehearsal",
		}, "verify-macos-artifacts", "--dir", macDir)
		if err == nil {
			t.Fatalf("expected rehearsal macOS check to reject update manifest, got: %s", out)
		}

		distDir := filepath.Join(tmp, "rehearsal-dist")
		writeFile(t, filepath.Join(distDir, "Folio-0.4.0.dmg"), []byte("dmg"))
		writeFile(t, filepath.Join(distDir, "folio-0.4.0-android-arm64.apk"), []byte("apk"))
		out, err = runReleaseGate(t, map[string]string{
			"VERSION":      "0.4.0",
			"IS_REHEARSAL": "true",
		}, "verify-publish-artifacts", "--dir", distDir)
		if err != nil {
			t.Fatalf("rehearsal publish artifact check failed: %v\n%s", err, out)
		}

		writeFile(t, filepath.Join(distDir, "update-android.json"), []byte(`{"version":"0.4.0"}`))
		out, err = runReleaseGate(t, map[string]string{
			"VERSION":      "0.4.0",
			"IS_REHEARSAL": "true",
		}, "verify-publish-artifacts", "--dir", distDir)
		if err == nil {
			t.Fatalf("expected rehearsal publish check to reject update manifest, got: %s", out)
		}
	})
}

func TestReleaseGatesExistingPublishedTagIsolation(t *testing.T) {
	tmp := t.TempDir()
	distDir := filepath.Join(tmp, "dist")
	writeFile(t, filepath.Join(distDir, "Folio-0.4.0.dmg"), []byte("dmg"))
	writeFile(t, filepath.Join(distDir, "Folio-0.4.0-darwin-arm64.tar.gz"), []byte("tar"))
	writeFile(t, filepath.Join(distDir, "folio-0.4.0-android-arm64.apk"), []byte("apk"))
	writeFile(t, filepath.Join(distDir, "update-darwin-arm64.json"), []byte(`{"version":"0.4.0"}`))
	writeFile(t, filepath.Join(distDir, "update-android.json"), []byte(`{"version":"0.4.0"}`))

	logFile := filepath.Join(tmp, "gh.log")
	stubGH := filepath.Join(tmp, "gh")
	writeExecutable(t, stubGH, `#!/usr/bin/env bash
set -euo pipefail
echo "$*" >> "$GH_LOG_FILE"
if [ "$1" = "release" ] && [ "$2" = "view" ]; then
  if [ "${GH_RELEASE_EXISTS:-false}" = "true" ]; then
    printf '{"isDraft":%s}\n' "${GH_RELEASE_IS_DRAFT:-false}"
    exit 0
  fi
  exit 1
fi
exit 0
`)

	t.Run("secretless rehearsal never invokes gh even when requested tag already exists as published release", func(t *testing.T) {
		_ = os.Remove(logFile)
		out, err := runReleaseGate(t, map[string]string{
			"TAG":                 "v0.4.0",
			"PRERELEASE":          "false",
			"KEEP_DRAFT":          "true",
			"IS_REHEARSAL":        "true",
			"GH_BIN":              stubGH,
			"GH_LOG_FILE":         logFile,
			"GH_RELEASE_EXISTS":   "true",
			"GH_RELEASE_IS_DRAFT": "false",
		}, "publish-release", "--dir", distDir)
		if err != nil {
			t.Fatalf("rehearsal publish-release failed: %v\n%s", err, out)
		}
		if _, err := os.Stat(logFile); !os.IsNotExist(err) {
			raw, _ := os.ReadFile(logFile)
			t.Fatalf("expected rehearsal never to call gh, but saw calls:\n%s", string(raw))
		}
	})

	t.Run("signed manual draft refuses to overwrite existing published tag", func(t *testing.T) {
		_ = os.Remove(logFile)
		out, err := runReleaseGate(t, map[string]string{
			"TAG":                 "v0.4.0",
			"PRERELEASE":          "false",
			"KEEP_DRAFT":          "true",
			"IS_REHEARSAL":        "false",
			"GH_BIN":              stubGH,
			"GH_LOG_FILE":         logFile,
			"GH_RELEASE_EXISTS":   "true",
			"GH_RELEASE_IS_DRAFT": "false",
		}, "publish-release", "--dir", distDir)
		if err == nil {
			t.Fatalf("expected signed draft against published tag to fail closed, got: %s", out)
		}
		if !strings.Contains(out, "Refusing to overwrite existing published release v0.4.0") {
			t.Fatalf("unexpected error output: %s", out)
		}
		raw, _ := os.ReadFile(logFile)
		if strings.Contains(string(raw), "release upload") || strings.Contains(string(raw), "release edit") {
			t.Fatalf("published release must not be mutated; gh calls:\n%s", string(raw))
		}
	})

	t.Run("signed public release uploads payloads before update manifests and publishes", func(t *testing.T) {
		_ = os.Remove(logFile)
		out, err := runReleaseGate(t, map[string]string{
			"TAG":               "v0.4.0",
			"PRERELEASE":        "false",
			"KEEP_DRAFT":        "false",
			"IS_REHEARSAL":      "false",
			"GH_BIN":            stubGH,
			"GH_LOG_FILE":       logFile,
			"GH_RELEASE_EXISTS": "false",
		}, "publish-release", "--dir", distDir)
		if err != nil {
			t.Fatalf("signed public publish-release failed: %v\n%s", err, out)
		}
		raw, err := os.ReadFile(logFile)
		if err != nil {
			t.Fatalf("read gh log: %v", err)
		}
		lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
		if len(lines) != 5 {
			t.Fatalf("expected 5 gh calls (view, create, upload payloads, upload manifests, edit), got %d:\n%s", len(lines), string(raw))
		}
		if !strings.Contains(lines[2], "folio-0.4.0-android-arm64.apk") || strings.Contains(lines[2], "update-android.json") {
			t.Errorf("expected payload upload first without manifests, got: %s", lines[2])
		}
		if !strings.Contains(lines[3], "update-android.json") || !strings.Contains(lines[3], "update-darwin-arm64.json") {
			t.Errorf("expected manifest upload second, got: %s", lines[3])
		}
		if !strings.Contains(lines[4], "release edit v0.4.0 --draft=false") {
			t.Errorf("expected final publish edit, got: %s", lines[4])
		}
	})
}

func TestReleaseGatesAndroidSignerPinningMock(t *testing.T) {
	tmp := t.TempDir()
	apkPath := filepath.Join(tmp, "folio-0.4.0-android-arm64.apk")
	writeFile(t, apkPath, []byte("mock-apk"))

	expectedDigest := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	expectedColon := "01:23:45:67:89:AB:CD:EF:01:23:45:67:89:AB:CD:EF:01:23:45:67:89:AB:CD:EF:01:23:45:67:89:AB:CD:EF"
	wrongDigest := "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

	makeMockApksigner := func(name, output string) string {
		bin := filepath.Join(tmp, name)
		writeExecutable(t, bin, "#!/usr/bin/env bash\ncat <<'EOF'\n"+output+"\nEOF\n")
		return bin
	}

	expectedBin := makeMockApksigner("apksigner-expected",
		"Signer #1 certificate DN: CN=Folio Release, O=Folio\n"+
			"Signer #1 certificate SHA-256 digest: "+expectedDigest)
	wrongNonDebugBin := makeMockApksigner("apksigner-wrong",
		"Signer #1 certificate DN: CN=Other Non-Debug, O=Other\n"+
			"Signer #1 certificate SHA-256 digest: "+wrongDigest)
	debugBin := makeMockApksigner("apksigner-debug",
		"Signer #1 certificate DN: C=US, O=Android, CN=Android Debug\n"+
			"Signer #1 certificate SHA-256 digest: "+expectedDigest)
	multiSignerBin := makeMockApksigner("apksigner-multi",
		"Signer #1 certificate DN: CN=Folio Release, O=Folio\n"+
			"Signer #1 certificate SHA-256 digest: "+expectedDigest+"\n"+
			"Signer #2 certificate DN: CN=Unexpected Extra, O=Extra\n"+
			"Signer #2 certificate SHA-256 digest: "+wrongDigest)

	v3ExpectedBin := makeMockApksigner("apksigner-v3-expected",
		"V3.0 Signer: certificate DN: CN=Folio Release, O=Folio\n"+
			"V3.0 Signer: certificate SHA-256 digest: "+expectedDigest)
	v3WrongNonDebugBin := makeMockApksigner("apksigner-v3-wrong",
		"V3.0 Signer: certificate DN: CN=Other Non-Debug, O=Other\n"+
			"V3.0 Signer: certificate SHA-256 digest: "+wrongDigest)
	v3DebugBin := makeMockApksigner("apksigner-v3-debug",
		"V3.0 Signer: certificate DN: C=US, O=Android, CN=Android Debug\n"+
			"V3.0 Signer: certificate SHA-256 digest: "+expectedDigest)
	v3MissingDNBin := makeMockApksigner("apksigner-v3-missing-dn",
		"V3.0 Signer: certificate SHA-256 digest: "+expectedDigest)
	v3MissingDigestBin := makeMockApksigner("apksigner-v3-missing-digest",
		"V3.0 Signer: certificate DN: CN=Folio Release, O=Folio")
	v3EmptyOutputBin := makeMockApksigner("apksigner-v3-empty",
		"WARNING: no signer certificate lines present")
	v3MalformedDigestBin := makeMockApksigner("apksigner-v3-malformed-digest",
		"V3.0 Signer: certificate DN: CN=Folio Release, O=Folio\n"+
			"V3.0 Signer: certificate SHA-256 digest: not-a-sha256")
	v3ExtraSignerBin := makeMockApksigner("apksigner-v3-extra",
		"V3.0 Signer: certificate DN: CN=Folio Release, O=Folio\n"+
			"V3.0 Signer: certificate SHA-256 digest: "+expectedDigest+"\n"+
			"V3.1 Signer: certificate DN: CN=Unexpected Rotated, O=Other\n"+
			"V3.1 Signer: certificate SHA-256 digest: "+wrongDigest)
	v3MixedExtraSignerBin := makeMockApksigner("apksigner-v3-mixed-extra",
		"V3.0 Signer: certificate DN: CN=Folio Release, O=Folio\n"+
			"V3.0 Signer: certificate SHA-256 digest: "+expectedDigest+"\n"+
			"Signer #1 certificate DN: CN=Unexpected Legacy, O=Other\n"+
			"Signer #1 certificate SHA-256 digest: "+wrongDigest)
	v3InconsistentSignerBin := makeMockApksigner("apksigner-v3-inconsistent",
		"V3.0 Signer: certificate DN: CN=Folio Release, O=Folio\n"+
			"Signer #1 certificate SHA-256 digest: "+expectedDigest)
	v3DuplicateSignerBin := makeMockApksigner("apksigner-v3-duplicate",
		"V3.0 Signer: certificate DN: CN=Folio Release, O=Folio\n"+
			"V3.0 Signer: certificate SHA-256 digest: "+expectedDigest+"\n"+
			"V3.0 Signer: certificate SHA-256 digest: "+wrongDigest)

	cases := []struct {
		name       string
		bin        string
		mode       string
		expected   string
		wantPass   bool
		wantSubstr string
	}{
		{
			name:     "expected signer passes (plain hex)",
			bin:      expectedBin,
			mode:     "signed",
			expected: expectedDigest,
			wantPass: true,
		},
		{
			name:     "expected signer passes (colon-separated uppercase)",
			bin:      expectedBin,
			mode:     "signed",
			expected: expectedColon,
			wantPass: true,
		},
		{
			name:       "wrong non-debug signer rejected",
			bin:        wrongNonDebugBin,
			mode:       "signed",
			expected:   expectedDigest,
			wantPass:   false,
			wantSubstr: "mismatch",
		},
		{
			name:       "debug signer rejected even if digest matches",
			bin:        debugBin,
			mode:       "signed",
			expected:   expectedDigest,
			wantPass:   false,
			wantSubstr: "debug-signed",
		},
		{
			name:       "missing expected digest rejected",
			bin:        expectedBin,
			mode:       "signed",
			expected:   "",
			wantPass:   false,
			wantSubstr: "Missing required ANDROID_RELEASE_CERT_SHA256",
		},
		{
			name:       "malformed expected digest rejected",
			bin:        expectedBin,
			mode:       "signed",
			expected:   "not-a-valid-sha256",
			wantPass:   false,
			wantSubstr: "Malformed ANDROID_RELEASE_CERT_SHA256",
		},
		{
			name:       "unexpected extra signer rejected",
			bin:        multiSignerBin,
			mode:       "signed",
			expected:   expectedDigest,
			wantPass:   false,
			wantSubstr: "Expected exactly 1 release signer",
		},
		{
			name:     "debug signer allowed in rehearsal mode",
			bin:      debugBin,
			mode:     "rehearsal",
			expected: "",
			wantPass: true,
		},
		{
			name:     "V3.0 Signer expected signer passes (plain hex)",
			bin:      v3ExpectedBin,
			mode:     "signed",
			expected: expectedDigest,
			wantPass: true,
		},
		{
			name:     "V3.0 Signer expected signer passes (colon-separated uppercase)",
			bin:      v3ExpectedBin,
			mode:     "signed",
			expected: expectedColon,
			wantPass: true,
		},
		{
			name:       "V3.0 Signer wrong non-debug signer rejected",
			bin:        v3WrongNonDebugBin,
			mode:       "signed",
			expected:   expectedDigest,
			wantPass:   false,
			wantSubstr: "mismatch",
		},
		{
			name:       "V3.0 Signer debug signer rejected even if digest matches",
			bin:        v3DebugBin,
			mode:       "signed",
			expected:   expectedDigest,
			wantPass:   false,
			wantSubstr: "debug-signed",
		},
		{
			name:       "V3.0 Signer missing expected pin rejected",
			bin:        v3ExpectedBin,
			mode:       "signed",
			expected:   "",
			wantPass:   false,
			wantSubstr: "Missing required ANDROID_RELEASE_CERT_SHA256",
		},
		{
			name:       "V3.0 Signer malformed expected pin rejected",
			bin:        v3ExpectedBin,
			mode:       "signed",
			expected:   "not-a-valid-sha256",
			wantPass:   false,
			wantSubstr: "Malformed ANDROID_RELEASE_CERT_SHA256",
		},
		{
			name:       "V3.0 Signer missing certificate DN rejected",
			bin:        v3MissingDNBin,
			mode:       "signed",
			expected:   expectedDigest,
			wantPass:   false,
			wantSubstr: "did not include a signer certificate DN",
		},
		{
			name:       "V3.0 Signer missing SHA-256 digest rejected",
			bin:        v3MissingDigestBin,
			mode:       "signed",
			expected:   expectedDigest,
			wantPass:   false,
			wantSubstr: "did not include a signer SHA-256 digest",
		},
		{
			name:       "V3.0 Signer unverifiable output without signer lines rejected",
			bin:        v3EmptyOutputBin,
			mode:       "signed",
			expected:   expectedDigest,
			wantPass:   false,
			wantSubstr: "did not include a signer certificate DN",
		},
		{
			name:       "V3.0 Signer malformed output digest rejected",
			bin:        v3MalformedDigestBin,
			mode:       "signed",
			expected:   expectedDigest,
			wantPass:   false,
			wantSubstr: "Malformed apksigner V3.0 Signer SHA-256 digest",
		},
		{
			name:       "V3.0 Signer unexpected additional V3.1 signer rejected",
			bin:        v3ExtraSignerBin,
			mode:       "signed",
			expected:   expectedDigest,
			wantPass:   false,
			wantSubstr: "Expected exactly 1 release signer",
		},
		{
			name:       "V3.0 Signer unexpected additional Signer #1 rejected",
			bin:        v3MixedExtraSignerBin,
			mode:       "signed",
			expected:   expectedDigest,
			wantPass:   false,
			wantSubstr: "Expected exactly 1 release signer",
		},
		{
			name:       "V3.0 Signer inconsistent DN and digest signer prefixes rejected",
			bin:        v3InconsistentSignerBin,
			mode:       "signed",
			expected:   expectedDigest,
			wantPass:   false,
			wantSubstr: "Inconsistent signer entries",
		},
		{
			name:       "V3.0 Signer duplicate SHA-256 digest rejected",
			bin:        v3DuplicateSignerBin,
			mode:       "signed",
			expected:   expectedDigest,
			wantPass:   false,
			wantSubstr: "Duplicate V3.0 Signer SHA-256 digest",
		},
		{
			name:     "V3.0 Signer debug signer allowed in rehearsal mode",
			bin:      v3DebugBin,
			mode:     "rehearsal",
			expected: "",
			wantPass: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := runReleaseGate(t, map[string]string{
				"SIGNING_MODE":                tc.mode,
				"ANDROID_RELEASE_CERT_SHA256": tc.expected,
				"APKSIGNER_BIN":               tc.bin,
			}, "verify-android-apk", "--apk", apkPath)
			if tc.wantPass && err != nil {
				t.Fatalf("expected pass, got error: %v\n%s", err, out)
			}
			if !tc.wantPass && err == nil {
				t.Fatalf("expected failure, got pass:\n%s", out)
			}
			if tc.wantSubstr != "" && !strings.Contains(out, tc.wantSubstr) {
				t.Fatalf("expected output containing %q, got:\n%s", tc.wantSubstr, out)
			}
		})
	}
}

func findRealAndroidBuildTools() (apksignerBin, aapt2Bin, androidJar string) {
	if p, err := exec.LookPath("apksigner"); err == nil {
		apksignerBin = p
	}
	roots := []string{os.Getenv("ANDROID_HOME"), os.Getenv("ANDROID_SDK_ROOT"), "/opt/android-sdk"}
	for _, root := range roots {
		if root == "" {
			continue
		}
		if apksignerBin == "" {
			matches, _ := filepath.Glob(filepath.Join(root, "build-tools", "*", "apksigner"))
			if len(matches) > 0 {
				apksignerBin = matches[len(matches)-1]
			}
		}
		if androidJar == "" {
			jars, _ := filepath.Glob(filepath.Join(root, "platforms", "android-*", "android.jar"))
			if len(jars) > 0 {
				androidJar = jars[len(jars)-1]
			}
		}
	}
	if apksignerBin != "" {
		candidate := filepath.Join(filepath.Dir(apksignerBin), "aapt2")
		if _, err := os.Stat(candidate); err == nil {
			aapt2Bin = candidate
		}
	}
	if aapt2Bin == "" {
		if p, err := exec.LookPath("aapt2"); err == nil {
			aapt2Bin = p
		}
	}
	return apksignerBin, aapt2Bin, androidJar
}

func createMinimalUnsignedAPK(t *testing.T, aapt2Bin, androidJar, dir, outPath string) {
	t.Helper()
	manifestPath := filepath.Join(dir, "AndroidManifest.xml")
	manifestXML := `<?xml version="1.0" encoding="utf-8"?>
<manifest xmlns:android="http://schemas.android.com/apk/res/android"
    package="app.folio.test"
    android:versionCode="1"
    android:versionName="0.4.0">
    <uses-sdk android:minSdkVersion="26" android:targetSdkVersion="35" />
    <application android:label="FolioTest" />
</manifest>
`
	writeFile(t, manifestPath, []byte(manifestXML))
	cmd := exec.Command(
		aapt2Bin,
		"link",
		"--manifest", manifestPath,
		"-I", androidJar,
		"-o", outPath,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("aapt2 link failed: %v\n%s", err, string(out))
	}
}

func generateKeystoreAndSignAPK(t *testing.T, keytoolBin, apksignerBin, aapt2Bin, androidJar, dir, name, dname string) (apkPath string, sha256Hex string) {
	t.Helper()
	ksPath := filepath.Join(dir, name+".jks")
	cmd := exec.Command(
		keytoolBin,
		"-genkeypair",
		"-v",
		"-keystore", ksPath,
		"-storepass", "changeit",
		"-keypass", "changeit",
		"-alias", "release",
		"-keyalg", "RSA",
		"-keysize", "2048",
		"-validity", "10",
		"-dname", dname,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("keytool genkeypair %s failed: %v\n%s", name, err, string(out))
	}

	unsignedAPK := filepath.Join(dir, name+"-unsigned.apk")
	createMinimalUnsignedAPK(t, aapt2Bin, androidJar, dir, unsignedAPK)
	apkPath = filepath.Join(dir, name+".apk")

	signCmd := exec.Command(
		apksignerBin,
		"sign",
		"--ks", ksPath,
		"--ks-pass", "pass:changeit",
		"--key-pass", "pass:changeit",
		"--ks-key-alias", "release",
		"--out", apkPath,
		unsignedAPK,
	)
	if out, err := signCmd.CombinedOutput(); err != nil {
		t.Fatalf("apksigner sign %s failed: %v\n%s", name, err, string(out))
	}

	certPath := filepath.Join(dir, name+".der")
	exportCmd := exec.Command(
		keytoolBin,
		"-exportcert",
		"-keystore", ksPath,
		"-storepass", "changeit",
		"-alias", "release",
		"-file", certPath,
	)
	if out, err := exportCmd.CombinedOutput(); err != nil {
		t.Fatalf("keytool exportcert %s failed: %v\n%s", name, err, string(out))
	}
	certDER, err := os.ReadFile(certPath)
	if err != nil {
		t.Fatalf("read exported cert %s: %v", certPath, err)
	}
	if _, err := x509.ParseCertificate(certDER); err != nil {
		t.Fatalf("parse exported cert %s: %v", certPath, err)
	}
	sum := sha256.Sum256(certDER)
	return apkPath, hex.EncodeToString(sum[:])
}

func TestReleaseGatesAndroidSignerPinningRealApksigner(t *testing.T) {
	keytoolBin, err := exec.LookPath("keytool")
	if err != nil {
		t.Skip("keytool not available")
	}
	apksignerBin, aapt2Bin, androidJar := findRealAndroidBuildTools()
	if apksignerBin == "" || aapt2Bin == "" || androidJar == "" {
		t.Skip("Android SDK build-tools (apksigner/aapt2/android.jar) not available")
	}

	tmp := t.TempDir()
	trustedAPK, trustedSHA := generateKeystoreAndSignAPK(t, keytoolBin, apksignerBin, aapt2Bin, androidJar, tmp, "trusted", "CN=Folio Release, O=Folio")
	otherAPK, otherSHA := generateKeystoreAndSignAPK(t, keytoolBin, apksignerBin, aapt2Bin, androidJar, tmp, "other-non-debug", "CN=Independent Signer, O=Other")
	debugAPK, _ := generateKeystoreAndSignAPK(t, keytoolBin, apksignerBin, aapt2Bin, androidJar, tmp, "debug", "CN=Android Debug, O=Android, C=US")

	if trustedSHA == otherSHA {
		t.Fatalf("expected independent certificates to produce distinct digests")
	}

	// Format trustedSHA as colon-separated uppercase to test normalization too.
	var colonParts []string
	for i := 0; i < len(trustedSHA); i += 2 {
		colonParts = append(colonParts, strings.ToUpper(trustedSHA[i:i+2]))
	}
	trustedColon := strings.Join(colonParts, ":")

	t.Run("real expected signer passes", func(t *testing.T) {
		out, err := runReleaseGate(t, map[string]string{
			"SIGNING_MODE":                "signed",
			"ANDROID_RELEASE_CERT_SHA256": trustedColon,
			"APKSIGNER_BIN":               apksignerBin,
		}, "verify-android-apk", "--apk", trustedAPK)
		if err != nil {
			t.Fatalf("expected trusted APK to pass: %v\n%s", err, out)
		}
	})

	t.Run("real independent non-debug signer rejected", func(t *testing.T) {
		out, err := runReleaseGate(t, map[string]string{
			"SIGNING_MODE":                "signed",
			"ANDROID_RELEASE_CERT_SHA256": trustedSHA,
			"APKSIGNER_BIN":               apksignerBin,
		}, "verify-android-apk", "--apk", otherAPK)
		if err == nil {
			t.Fatalf("expected independent non-debug APK to be rejected, got:\n%s", out)
		}
	})

	t.Run("real debug signer rejected in signed mode", func(t *testing.T) {
		out, err := runReleaseGate(t, map[string]string{
			"SIGNING_MODE":                "signed",
			"ANDROID_RELEASE_CERT_SHA256": trustedSHA,
			"APKSIGNER_BIN":               apksignerBin,
		}, "verify-android-apk", "--apk", debugAPK)
		if err == nil {
			t.Fatalf("expected debug APK to be rejected, got:\n%s", out)
		}
	})

	t.Run("real debug signer allowed in rehearsal mode", func(t *testing.T) {
		out, err := runReleaseGate(t, map[string]string{
			"SIGNING_MODE":  "rehearsal",
			"APKSIGNER_BIN": apksignerBin,
		}, "verify-android-apk", "--apk", debugAPK)
		if err != nil {
			t.Fatalf("expected debug APK to pass in rehearsal mode: %v\n%s", err, out)
		}
	})

	// Also verify signed publish artifact gate with valid manifests.
	t.Run("signed publish artifacts gate passes with complete valid bundle", func(t *testing.T) {
		distDir := filepath.Join(tmp, "signed-dist")
		tarBytes := []byte("tar-archive-payload")
		apkBytes := []byte("apk-binary-payload")
		apkSum := sha256.Sum256(apkBytes)
		apkSHA := hex.EncodeToString(apkSum[:])
		apkName := "folio-0.4.0-android-arm64.apk"
		apkURL := "https://github.com/dongyu-will/folio/releases/download/v0.4.0/" + apkName

		writeFile(t, filepath.Join(distDir, "Folio-0.4.0-darwin-arm64.tar.gz"), tarBytes)
		writeFile(t, filepath.Join(distDir, apkName), apkBytes)
		darwinManifest, _ := json.Marshal(map[string]any{
			"version":    "0.4.0",
			"url":        "https://github.com/dongyu-will/folio/releases/download/v0.4.0/Folio-0.4.0-darwin-arm64.tar.gz",
			"size":       len(tarBytes),
			"signature":  "legacy-sig-base64",
			"signature2": "sig2-base64",
		})
		androidManifest, _ := json.Marshal(map[string]any{
			"version": "0.4.0",
			"apkUrl":  apkURL,
			"apkName": apkName,
			"apkSize": len(apkBytes),
			"sha256":  apkSHA,
			"apks": map[string]any{
				"arm64": map[string]any{
					"url":    apkURL,
					"name":   apkName,
					"size":   len(apkBytes),
					"sha256": apkSHA,
				},
			},
		})
		writeFile(t, filepath.Join(distDir, "update-darwin-arm64.json"), darwinManifest)
		writeFile(t, filepath.Join(distDir, "update-android.json"), androidManifest)
		writeFile(t, filepath.Join(distDir, "SHA256SUMS"), []byte(apkSHA+"  "+apkName+"\n"))

		out, err := runReleaseGate(t, map[string]string{
			"VERSION":      "0.4.0",
			"TAG":          "v0.4.0",
			"IS_REHEARSAL": "false",
		}, "verify-publish-artifacts", "--dir", distDir)
		if err != nil {
			t.Fatalf("signed publish artifacts check failed: %v\n%s", err, out)
		}
	})
}

func TestReleaseGatesManifestAndChecksumValidation(t *testing.T) {
	const (
		ver       = "0.4.0"
		tag       = "v0.4.0"
		tarName   = "Folio-0.4.0-darwin-arm64.tar.gz"
		dmgName   = "Folio-0.4.0.dmg"
		apkName   = "folio-0.4.0-android-arm64.apk"
		tarURL    = "https://github.com/dongyu-will/folio/releases/download/v0.4.0/" + tarName
		apkURL    = "https://github.com/dongyu-will/folio/releases/download/v0.4.0/" + apkName
		wrongHash = "0000000000000000000000000000000000000000000000000000000000000000"
	)
	tarBytes := []byte("macos-update-tarball-bytes")
	apkBytes := []byte("android-release-apk-bytes")
	apkSum := sha256.Sum256(apkBytes)
	apkSHA := hex.EncodeToString(apkSum[:])

	newDarwinManifest := func() map[string]any {
		return map[string]any{
			"version":    ver,
			"url":        tarURL,
			"size":       len(tarBytes),
			"signature":  "legacy-sig",
			"signature2": "v2-sig-base64",
		}
	}

	newAndroidManifest := func() map[string]any {
		return map[string]any{
			"version": ver,
			"apkUrl":  apkURL,
			"apkName": apkName,
			"apkSize": len(apkBytes),
			"sha256":  apkSHA,
			"apks": map[string]any{
				"arm64": map[string]any{
					"url":    apkURL,
					"name":   apkName,
					"size":   len(apkBytes),
					"sha256": apkSHA,
				},
			},
		}
	}

	marshalJSON := func(t *testing.T, v any) []byte {
		t.Helper()
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		return b
	}

	t.Run("verify-macos-artifacts cases", func(t *testing.T) {
		cases := []struct {
			name       string
			tag        string
			mutate     func(m map[string]any)
			wantPass   bool
			wantSubstr string
		}{
			{
				name:     "valid manifest with TAG passes",
				tag:      tag,
				wantPass: true,
			},
			{
				name:     "valid manifest without TAG passes",
				tag:      "",
				wantPass: true,
			},
			{
				name: "missing signature2 rejected even when legacy signature exists",
				tag:  tag,
				mutate: func(m map[string]any) {
					delete(m, "signature2")
				},
				wantPass:   false,
				wantSubstr: "signature2",
			},
			{
				name: "empty signature2 rejected",
				tag:  tag,
				mutate: func(m map[string]any) {
					m["signature2"] = "   "
				},
				wantPass:   false,
				wantSubstr: "signature2",
			},
			{
				name: "missing size rejected",
				tag:  tag,
				mutate: func(m map[string]any) {
					delete(m, "size")
				},
				wantPass:   false,
				wantSubstr: "'size'",
			},
			{
				name: "mismatched size rejected",
				tag:  tag,
				mutate: func(m map[string]any) {
					m["size"] = len(tarBytes) + 1
				},
				wantPass:   false,
				wantSubstr: "mismatch",
			},
			{
				name: "bool size rejected",
				tag:  tag,
				mutate: func(m map[string]any) {
					m["size"] = true
				},
				wantPass:   false,
				wantSubstr: "positive integer",
			},
			{
				name: "non-HTTPS url rejected",
				tag:  tag,
				mutate: func(m map[string]any) {
					m["url"] = "http://github.com/dongyu-will/folio/releases/download/v0.4.0/" + tarName
				},
				wantPass:   false,
				wantSubstr: "https://",
			},
			{
				name:       "TAG path mismatch rejected",
				tag:        "v0.5.0",
				wantPass:   false,
				wantSubstr: "release tag",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				dir := t.TempDir()
				writeFile(t, filepath.Join(dir, dmgName), []byte("dmg-bytes"))
				writeFile(t, filepath.Join(dir, tarName), tarBytes)
				m := newDarwinManifest()
				if tc.mutate != nil {
					tc.mutate(m)
				}
				writeFile(t, filepath.Join(dir, "update-darwin-arm64.json"), marshalJSON(t, m))

				env := map[string]string{
					"VERSION":      ver,
					"SIGNING_MODE": "signed",
					"TAG":          tc.tag,
				}
				out, err := runReleaseGate(t, env, "verify-macos-artifacts", "--dir", dir)
				if tc.wantPass && err != nil {
					t.Fatalf("expected pass, got error: %v\n%s", err, out)
				}
				if !tc.wantPass && err == nil {
					t.Fatalf("expected failure, got pass:\n%s", out)
				}
				if tc.wantSubstr != "" && !strings.Contains(out, tc.wantSubstr) {
					t.Fatalf("expected output containing %q, got:\n%s", tc.wantSubstr, out)
				}
			})
		}
	})

	t.Run("verify-publish-artifacts cases", func(t *testing.T) {
		cases := []struct {
			name        string
			tag         string
			mutateMac   func(m map[string]any)
			mutateAnd   func(m map[string]any)
			sumsContent *string // nil = default two-space format; empty = write empty file
			omitSums    bool
			wantPass    bool
			wantSubstr  string
		}{
			{
				name:     "valid bundle with two-space SHA256SUMS and TAG passes",
				tag:      tag,
				wantPass: true,
			},
			{
				name: "valid bundle with asterisk SHA256SUMS and no TAG passes",
				tag:  "",
				sumsContent: func() *string {
					s := "# checksums\n" + apkSHA + " *" + apkName + "\r\n"
					return &s
				}(),
				wantPass: true,
			},
			{
				name: "missing macOS signature2 rejected",
				tag:  tag,
				mutateMac: func(m map[string]any) {
					delete(m, "signature2")
				},
				wantPass:   false,
				wantSubstr: "signature2",
			},
			{
				name: "mismatched macOS size rejected",
				tag:  tag,
				mutateMac: func(m map[string]any) {
					m["size"] = len(tarBytes) - 1
				},
				wantPass:   false,
				wantSubstr: "'size' mismatch",
			},
			{
				name: "non-HTTPS macOS url rejected",
				tag:  tag,
				mutateMac: func(m map[string]any) {
					m["url"] = "http://github.com/dongyu-will/folio/releases/download/v0.4.0/" + tarName
				},
				wantPass:   false,
				wantSubstr: "https://",
			},
			{
				name:       "macOS TAG mismatch rejected",
				tag:        "v9.9.9",
				wantPass:   false,
				wantSubstr: "release tag",
			},
			{
				name: "Android non-HTTPS apkUrl rejected",
				tag:  tag,
				mutateAnd: func(m map[string]any) {
					m["apkUrl"] = "http://github.com/dongyu-will/folio/releases/download/v0.4.0/" + apkName
				},
				wantPass:   false,
				wantSubstr: "https://",
			},
			{
				name: "Android apkUrl filename mismatch rejected",
				tag:  tag,
				mutateAnd: func(m map[string]any) {
					m["apkUrl"] = "https://github.com/dongyu-will/folio/releases/download/v0.4.0/other.apk"
				},
				wantPass:   false,
				wantSubstr: "filename mismatch",
			},
			{
				name: "Android non-HTTPS apks.arm64.url rejected",
				tag:  tag,
				mutateAnd: func(m map[string]any) {
					m["apks"].(map[string]any)["arm64"].(map[string]any)["url"] = "http://github.com/dongyu-will/folio/releases/download/v0.4.0/" + apkName
				},
				wantPass:   false,
				wantSubstr: "https://",
			},
			{
				name: "Android apks.arm64.url TAG mismatch rejected",
				tag:  tag,
				mutateAnd: func(m map[string]any) {
					m["apks"].(map[string]any)["arm64"].(map[string]any)["url"] = "https://github.com/dongyu-will/folio/releases/download/v0.3.9/" + apkName
				},
				wantPass:   false,
				wantSubstr: "release tag",
			},
			{
				name: "Android bool apkSize rejected",
				tag:  tag,
				mutateAnd: func(m map[string]any) {
					m["apkSize"] = true
				},
				wantPass:   false,
				wantSubstr: "positive integer",
			},
			{
				name: "Android wrong apks.arm64.size rejected",
				tag:  tag,
				mutateAnd: func(m map[string]any) {
					m["apks"].(map[string]any)["arm64"].(map[string]any)["size"] = len(apkBytes) + 10
				},
				wantPass:   false,
				wantSubstr: "'apks.arm64.size' mismatch",
			},
			{
				name: "Android wrong top-level sha256 rejected",
				tag:  tag,
				mutateAnd: func(m map[string]any) {
					m["sha256"] = wrongHash
				},
				wantPass:   false,
				wantSubstr: "'sha256' mismatch",
			},
			{
				name: "Android malformed apks.arm64.sha256 rejected",
				tag:  tag,
				mutateAnd: func(m map[string]any) {
					m["apks"].(map[string]any)["arm64"].(map[string]any)["sha256"] = "not-a-hex-digest"
				},
				wantPass:   false,
				wantSubstr: "64-char hex",
			},
			{
				name:       "missing SHA256SUMS rejected",
				tag:        tag,
				omitSums:   true,
				wantPass:   false,
				wantSubstr: "Missing or empty",
			},
			{
				name: "empty SHA256SUMS rejected",
				tag:  tag,
				sumsContent: func() *string {
					s := ""
					return &s
				}(),
				wantPass:   false,
				wantSubstr: "Missing or empty",
			},
			{
				name: "SHA256SUMS missing APK entry rejected",
				tag:  tag,
				sumsContent: func() *string {
					s := wrongHash + "  " + tarName + "\n"
					return &s
				}(),
				wantPass:   false,
				wantSubstr: "missing valid SHA-256 entry",
			},
			{
				name: "SHA256SUMS mismatched APK digest rejected",
				tag:  tag,
				sumsContent: func() *string {
					s := wrongHash + "  " + apkName + "\n"
					return &s
				}(),
				wantPass:   false,
				wantSubstr: "SHA-256 mismatch",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				distDir := t.TempDir()
				writeFile(t, filepath.Join(distDir, tarName), tarBytes)
				writeFile(t, filepath.Join(distDir, apkName), apkBytes)

				mac := newDarwinManifest()
				if tc.mutateMac != nil {
					tc.mutateMac(mac)
				}
				writeFile(t, filepath.Join(distDir, "update-darwin-arm64.json"), marshalJSON(t, mac))

				and := newAndroidManifest()
				if tc.mutateAnd != nil {
					tc.mutateAnd(and)
				}
				writeFile(t, filepath.Join(distDir, "update-android.json"), marshalJSON(t, and))

				if !tc.omitSums {
					sums := apkSHA + "  " + apkName + "\n"
					if tc.sumsContent != nil {
						sums = *tc.sumsContent
					}
					writeFile(t, filepath.Join(distDir, "SHA256SUMS"), []byte(sums))
				}

				out, err := runReleaseGate(t, map[string]string{
					"VERSION":      ver,
					"TAG":          tc.tag,
					"IS_REHEARSAL": "false",
				}, "verify-publish-artifacts", "--dir", distDir)
				if tc.wantPass && err != nil {
					t.Fatalf("expected pass, got error: %v\n%s", err, out)
				}
				if !tc.wantPass && err == nil {
					t.Fatalf("expected failure, got pass:\n%s", out)
				}
				if tc.wantSubstr != "" && !strings.Contains(out, tc.wantSubstr) {
					t.Fatalf("expected output containing %q, got:\n%s", tc.wantSubstr, out)
				}
			})
		}
	})
}
