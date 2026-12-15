package internal_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func readWorkflowFile(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join("..", ".github", "workflows", name)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read workflow %s: %v", path, err)
	}
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}

func TestCIWorkflowCoversReleaseTestsAndAndroidSDK(t *testing.T) {
	ci := readWorkflowFile(t, "ci.yml")
	goLinux := extractJobBlock(t, ci, "go-linux")

	if !strings.Contains(goLinux, "./cmd/grove-release/...") {
		t.Fatalf("ci.yml go-linux job must test ./cmd/grove-release/...")
	}
	for _, want := range []string{
		"actions/setup-java@",
		"keytool",
		"aapt2",
		"apksigner",
		"android.jar",
		"sdkmanager",
	} {
		if !strings.Contains(goLinux, want) {
			t.Errorf("ci.yml go-linux job missing %q required for real Android SDK release tests", want)
		}
	}
}

func TestMobileWorkflowJobSeparationAndZeroSecretsOnCheck(t *testing.T) {
	wf := readWorkflowFile(t, "mobile-build.yml")

	checkJob := extractJobBlock(t, wf, "android-apk-check")
	for _, forbidden := range []string{
		"secrets.",
		"ANDROID_KEYSTORE",
		"GROVE_UPDATE_PRIVATE_KEY",
		"ANDROID_CERT_SHA256",
		"BuildMode=release",
	} {
		if strings.Contains(checkJob, forbidden) {
			t.Errorf("android-apk-check must not reference %q", forbidden)
		}
	}

	iosJob := extractJobBlock(t, wf, "ios-simulator")
	if strings.Contains(iosJob, "secrets.") {
		t.Errorf("ios-simulator must not reference secrets")
	}
}

func TestMobileWorkflowAndroidReleaseContract(t *testing.T) {
	wf := readWorkflowFile(t, "mobile-build.yml")
	releaseJob := extractJobBlock(t, wf, "android-release")

	if env := extractScalarField(releaseJob, "environment"); env != "release-signing" {
		t.Fatalf("android-release environment = %q, want %q", env, "release-signing")
	}

	ifExpr := extractScalarField(releaseJob, "if")
	for _, clause := range []string{
		"github.event_name == 'release'",
		"github.event.action == 'published'",
		"github.ref_type == 'tag'",
		"startsWith(github.ref_name, 'v')",
		"!github.event.release.draft",
	} {
		if !strings.Contains(ifExpr, clause) {
			t.Errorf("android-release if expression missing %q: %s", clause, ifExpr)
		}
	}

	steps := extractSteps(t, releaseJob)
	provenanceIdx := -1
	firstSecretIdx := -1
	var buildStep *workflowStep
	for i := range steps {
		s := &steps[i]
		if s.Name == "Verify release tag provenance on main" {
			provenanceIdx = i
		}
		if firstSecretIdx == -1 && strings.Contains(s.Raw, "secrets.") {
			firstSecretIdx = i
		}
		if s.ID == "build" {
			buildStep = s
		}
	}
	if provenanceIdx < 0 {
		t.Fatal("android-release missing provenance verification step")
	}
	if firstSecretIdx < 0 || provenanceIdx >= firstSecretIdx {
		t.Fatalf("provenance step (index %d) must run before first secret-bearing step (index %d)", provenanceIdx, firstSecretIdx)
	}
	if buildStep == nil {
		t.Fatal("android-release missing build step (id: build)")
	}
	for _, want := range []string{
		"-X grove/internal/buildinfo.BuildMode=release",
		"-X grove/internal/buildinfo.Version=${VERSION}",
		"-X grove/internal/buildinfo.UpdatePublicKey=${GROVE_UPDATE_PUBLIC_KEY}",
		"versionCode='${EXPECTED_VERSION_CODE}'",
	} {
		if !strings.Contains(buildStep.Run, want) {
			t.Errorf("android-release build step missing %q", want)
		}
	}
}

func TestMobileWorkflowEventMatrix(t *testing.T) {
	wf := readWorkflowFile(t, "mobile-build.yml")

	checkIf := extractScalarField(extractJobBlock(t, wf, "android-apk-check"), "if")
	releaseIf := extractScalarField(extractJobBlock(t, wf, "android-release"), "if")
	if checkIf == "" || releaseIf == "" {
		t.Fatalf("missing job if expressions: check=%q release=%q", checkIf, releaseIf)
	}

	cases := []struct {
		name        string
		ctx         ghaContext
		wantCheck   bool
		wantRelease bool
	}{
		{
			name:        "pull_request",
			ctx:         ghaContext{eventName: "pull_request", refType: "branch", refName: "feature/test"},
			wantCheck:   true,
			wantRelease: false,
		},
		{
			name:        "push to main",
			ctx:         ghaContext{eventName: "push", refType: "branch", refName: "main"},
			wantCheck:   true,
			wantRelease: false,
		},
		{
			name:        "workflow_dispatch on arbitrary tag",
			ctx:         ghaContext{eventName: "workflow_dispatch", refType: "tag", refName: "v9.9.9"},
			wantCheck:   true,
			wantRelease: false,
		},
		{
			name:        "draft release",
			ctx:         ghaContext{eventName: "release", action: "published", draft: true, refType: "tag", refName: "v0.8.0"},
			wantCheck:   false,
			wantRelease: false,
		},
		{
			name:        "published release with non-v tag",
			ctx:         ghaContext{eventName: "release", action: "published", draft: false, refType: "tag", refName: "beta-1"},
			wantCheck:   false,
			wantRelease: false,
		},
		{
			name:        "published release with non-published action",
			ctx:         ghaContext{eventName: "release", action: "created", draft: false, refType: "tag", refName: "v0.8.0"},
			wantCheck:   false,
			wantRelease: false,
		},
		{
			name:        "published release on branch ref_type",
			ctx:         ghaContext{eventName: "release", action: "published", draft: false, refType: "branch", refName: "v0.8.0"},
			wantCheck:   false,
			wantRelease: false,
		},
		{
			name:        "approved published v-tag release",
			ctx:         ghaContext{eventName: "release", action: "published", draft: false, refType: "tag", refName: "v0.8.0"},
			wantCheck:   false,
			wantRelease: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotCheck, err := evalGHAExpr(checkIf, tc.ctx)
			if err != nil {
				t.Fatalf("eval android-apk-check if (%s): %v", checkIf, err)
			}
			if gotCheck != tc.wantCheck {
				t.Errorf("android-apk-check = %v, want %v", gotCheck, tc.wantCheck)
			}
			gotRelease, err := evalGHAExpr(releaseIf, tc.ctx)
			if err != nil {
				t.Fatalf("eval android-release if (%s): %v", releaseIf, err)
			}
			if gotRelease != tc.wantRelease {
				t.Errorf("android-release = %v, want %v", gotRelease, tc.wantRelease)
			}
		})
	}
}

func TestMobileWorkflowSecretIsolation(t *testing.T) {
	wf := readWorkflowFile(t, "mobile-build.yml")
	releaseJob := extractJobBlock(t, wf, "android-release")
	steps := extractSteps(t, releaseJob)

	var buildStep, signStep *workflowStep
	for i := range steps {
		switch steps[i].ID {
		case "build":
			buildStep = &steps[i]
		case "sign":
			signStep = &steps[i]
		default:
			if strings.Contains(steps[i].Raw, "secrets.") {
				t.Errorf("unexpected secrets reference in step %q", steps[i].Name)
			}
		}
	}
	if buildStep == nil || signStep == nil {
		t.Fatalf("expected both build and sign steps in android-release (build=%v, sign=%v)", buildStep != nil, signStep != nil)
	}

	if strings.Contains(buildStep.Raw, "GROVE_UPDATE_PRIVATE_KEY") {
		t.Error("build step must not reference GROVE_UPDATE_PRIVATE_KEY")
	}
	for _, want := range []string{"ANDROID_KEYSTORE_BASE64", "ANDROID_KEYSTORE_PASSWORD", "ANDROID_KEY_ALIAS", "ANDROID_CERT_SHA256", "GROVE_UPDATE_PUBLIC_KEY"} {
		if !strings.Contains(buildStep.Raw, want) {
			t.Errorf("build step missing expected secret/env %q", want)
		}
	}

	for _, forbidden := range []string{"ANDROID_KEYSTORE", "ANDROID_KEY_PASSWORD", "ANDROID_KEY_ALIAS"} {
		if strings.Contains(signStep.Raw, forbidden) {
			t.Errorf("sign step must not reference %q", forbidden)
		}
	}
	for _, want := range []string{"GROVE_UPDATE_PRIVATE_KEY", "GROVE_UPDATE_PUBLIC_KEY", "ANDROID_CERT_SHA256"} {
		if !strings.Contains(signStep.Raw, want) {
			t.Errorf("sign step missing expected secret/env %q", want)
		}
	}
}

func TestMobileWorkflowProvenanceGuardExecution(t *testing.T) {
	bashPath, err := exec.LookPath("bash")
	if err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("bash not available on Windows host: %v", err)
		}
		t.Fatalf("bash required to execute provenance guard: %v", err)
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatalf("git required to execute provenance guard: %v", err)
	}

	wf := readWorkflowFile(t, "mobile-build.yml")
	steps := extractSteps(t, extractJobBlock(t, wf, "android-release"))

	var guardScript string
	for _, s := range steps {
		if s.Name == "Verify release tag provenance on main" {
			guardScript = s.Run
			break
		}
	}
	if !strings.Contains(guardScript, "git merge-base --is-ancestor HEAD origin/main") {
		t.Fatalf("extracted provenance guard script missing ancestry check:\n%s", guardScript)
	}

	root := t.TempDir()
	originDir := filepath.Join(root, "origin.git")
	seedDir := filepath.Join(root, "seed")
	cloneDir := filepath.Join(root, "clone")

	runGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Grove Test",
			"GIT_AUTHOR_EMAIL=test@grove.dev",
			"GIT_COMMITTER_NAME=Grove Test",
			"GIT_COMMITTER_EMAIL=test@grove.dev",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s (in %s) failed: %v\n%s", strings.Join(args, " "), dir, err, string(out))
		}
	}

	if err := os.MkdirAll(originDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(seedDir, 0o755); err != nil {
		t.Fatal(err)
	}

	runGit(originDir, "init", "--bare", "--initial-branch=main")
	runGit(seedDir, "init", "--initial-branch=main")
	runGit(seedDir, "config", "commit.gpgsign", "false")
	runGit(seedDir, "config", "tag.gpgsign", "false")
	runGit(seedDir, "remote", "add", "origin", originDir)

	if err := os.WriteFile(filepath.Join(seedDir, "app.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(seedDir, "add", "app.txt")
	runGit(seedDir, "commit", "-m", "initial main commit")
	runGit(seedDir, "tag", "v0.8.0")

	// Advance main so v0.8.0 is a strict ancestor of origin/main.
	if err := os.WriteFile(filepath.Join(seedDir, "app.txt"), []byte("v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(seedDir, "commit", "-am", "second main commit")
	runGit(seedDir, "push", "origin", "main", "refs/tags/v0.8.0")

	// Create an unmerged side-branch commit tagged v0.8.1-side.
	runGit(seedDir, "checkout", "-b", "side", "v0.8.0")
	if err := os.WriteFile(filepath.Join(seedDir, "side.txt"), []byte("unmerged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(seedDir, "add", "side.txt")
	runGit(seedDir, "commit", "-m", "unmerged side commit")
	runGit(seedDir, "tag", "v0.8.1-side")
	runGit(seedDir, "push", "origin", "refs/tags/v0.8.1-side")

	runGit(root, "clone", originDir, cloneDir)

	runGuard := func(ref string) (string, error) {
		runGit(cloneDir, "checkout", "--detach", ref)
		cmd := exec.Command(bashPath, "-s")
		cmd.Dir = cloneDir
		cmd.Stdin = strings.NewReader(guardScript)
		cmd.Env = append(os.Environ(), "GITHUB_REF_NAME="+ref)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	if out, err := runGuard("v0.8.0"); err != nil {
		t.Fatalf("expected provenance guard to PASS for tag on origin/main ancestor, got err=%v\n%s", err, out)
	}
	if out, err := runGuard("v0.8.1-side"); err == nil {
		t.Fatalf("expected provenance guard to FAIL CLOSED for unmerged side-branch tag, got exit 0\n%s", out)
	} else if !strings.Contains(out, "not reachable from origin/main") {
		t.Errorf("expected refusal message mentioning origin/main, got:\n%s", out)
	}
}

func TestMobileWorkflowAndroidMetadataVersionCodeAlignment(t *testing.T) {
	wf := readWorkflowFile(t, "mobile-build.yml")
	steps := extractSteps(t, extractJobBlock(t, wf, "android-release"))

	var buildStep, signStep *workflowStep
	for i := range steps {
		switch steps[i].ID {
		case "build":
			buildStep = &steps[i]
		case "sign":
			signStep = &steps[i]
		}
	}
	if buildStep == nil || signStep == nil {
		t.Fatalf("expected both build and sign steps in android-release (build=%v, sign=%v)", buildStep != nil, signStep != nil)
	}

	vcSetIdx := strings.Index(buildStep.Run, ".android.versionCode = $vc")
	mygoBuildIdx := strings.Index(buildStep.Run, "./bin/mygo build")
	if vcSetIdx < 0 || mygoBuildIdx < 0 || vcSetIdx >= mygoBuildIdx {
		t.Fatalf("build step must set .android.versionCode before invoking ./bin/mygo build")
	}
	for _, want := range []string{
		`--argjson vc "${EXPECTED_VERSION_CODE}"`,
		`versionCode='${EXPECTED_VERSION_CODE}'`,
		`echo "version_code=${EXPECTED_VERSION_CODE}" >> "${GITHUB_OUTPUT}"`,
	} {
		if !strings.Contains(buildStep.Run, want) {
			t.Errorf("build step missing %q", want)
		}
	}
	if !strings.Contains(signStep.Raw, "VERSION_CODE: ${{ steps.build.outputs.version_code }}") {
		t.Error("sign step missing VERSION_CODE env wired from steps.build.outputs.version_code")
	}
	if !strings.Contains(signStep.Run, `--expected-version-code "${VERSION_CODE}"`) {
		t.Error(`sign step missing --expected-version-code "${VERSION_CODE}" in grove-release package invocation`)
	}

	if runtime.GOOS == "windows" {
		return
	}
	bashPath, err := exec.LookPath("bash")
	if err != nil {
		t.Fatalf("bash required to execute android-release build step: %v", err)
	}
	if _, err := exec.LookPath("jq"); err != nil {
		t.Fatalf("jq required to execute android-release build step: %v", err)
	}

	origMygoJSON, err := os.ReadFile(filepath.Join("..", "cmd", "grove-mobile", "mygo.json"))
	if err != nil {
		t.Fatalf("read cmd/grove-mobile/mygo.json: %v", err)
	}

	root := t.TempDir()
	workDir := filepath.Join(root, "work")
	runnerTemp := filepath.Join(root, "runner-temp")
	stubBin := filepath.Join(root, "stub-bin")
	emptySDK := filepath.Join(root, "empty-sdk")
	capturedJSON := filepath.Join(root, "captured-mygo.json")
	ghOutput := filepath.Join(root, "github-output")

	for _, dir := range []string{
		filepath.Join(workDir, "cmd", "grove-mobile"),
		filepath.Join(workDir, "bin"),
		runnerTemp,
		stubBin,
		emptySDK,
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mygoJSONPath := filepath.Join(workDir, "cmd", "grove-mobile", "mygo.json")
	if err := os.WriteFile(mygoJSONPath, origMygoJSON, 0o644); err != nil {
		t.Fatal(err)
	}

	writeExec := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// Stub ./bin/mygo captures the temporary mygo.json rewritten by the workflow
	// and emits a dummy APK so apksigner/aapt2 badging checks execute end-to-end.
	writeExec(filepath.Join(workDir, "bin", "mygo"), `#!/bin/sh
set -eu
cp cmd/grove-mobile/mygo.json "$CAPTURED_MYGO_JSON"
mkdir -p dist/mobile/android
: > dist/mobile/android/grove-mobile-arm64.apk
`)
	certDigest := strings.Repeat("ab", 32)
	writeExec(filepath.Join(stubBin, "apksigner"), `#!/bin/sh
printf '%s certificate SHA-256 digest: %s\n' "${STUB_SIGNER_PREFIX:-Signer #1}" "$STUB_CERT_SHA256"
printf 'Source Stamp Signer: certificate SHA-256 digest: %s\n' "1122334455667788990011223344556677889900112233445566778899001122"
`)
	// Stub aapt2 reads .android.versionCode from the rewritten mygo.json and
	// falls back to 800 (pinned mygo@v1.0.0-beta.12's unstripped +metadata bug).
	writeExec(filepath.Join(stubBin, "aapt2"), `#!/bin/sh
set -eu
vc="${STUB_FORCE_VERSION_CODE:-}"
if [ -z "$vc" ]; then
  vc="$(jq -r '.android.versionCode // empty' "$CAPTURED_MYGO_JSON")"
fi
if [ -z "$vc" ]; then
  vc=800
fi
printf "package: name='dev.grove.mobile' versionCode='%s' versionName='0.8.1+build.7'\n" "$vc"
printf "native-code: 'arm64-v8a'\n"
`)

	runBuild := func(forceVersionCode, signerPrefix string) (string, error) {
		_ = os.Remove(capturedJSON)
		if err := os.WriteFile(ghOutput, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(bashPath, "-s")
		cmd.Dir = workDir
		cmd.Stdin = strings.NewReader(buildStep.Run)
		cmd.Env = append(os.Environ(),
			"PATH="+stubBin+string(os.PathListSeparator)+os.Getenv("PATH"),
			"RUNNER_TEMP="+runnerTemp,
			"GITHUB_OUTPUT="+ghOutput,
			"GITHUB_REF_NAME=v0.8.1+build.7",
			"ANDROID_KEYSTORE_BASE64=ZHVtbXk=",
			"MYGO_ANDROID_KEYSTORE_PASSWORD=storepass",
			"MYGO_ANDROID_KEY_PASSWORD=keypass",
			"ANDROID_KEY_ALIAS=grove",
			"ANDROID_CERT_SHA256="+certDigest,
			"GROVE_UPDATE_PUBLIC_KEY=test-pub-key",
			"ANDROID_SDK_ROOT="+emptySDK,
			"ANDROID_HOME="+emptySDK,
			"CAPTURED_MYGO_JSON="+capturedJSON,
			"STUB_CERT_SHA256="+certDigest,
			"STUB_SIGNER_PREFIX="+signerPrefix,
			"STUB_FORCE_VERSION_CODE="+forceVersionCode,
		)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	if out, err := runBuild("", "Signer #1"); err != nil {
		t.Fatalf("android-release build step failed for v0.8.1+build.7: %v\n%s", err, out)
	}
	if out, err := runBuild("", "V3.0 Signer:"); err != nil {
		t.Fatalf("android-release build step failed for apksigner 37+ V3.0 output: %v\n%s", err, out)
	}

	rawCaptured, err := os.ReadFile(capturedJSON)
	if err != nil {
		t.Fatalf("read captured mygo.json: %v", err)
	}
	var cfg struct {
		Android struct {
			VersionCode *int   `json:"versionCode"`
			Keystore    string `json:"keystore"`
			KeyAlias    string `json:"keyAlias"`
		} `json:"android"`
	}
	if err := json.Unmarshal(rawCaptured, &cfg); err != nil {
		t.Fatalf("captured mygo.json invalid JSON (or non-integer android.versionCode): %v\n%s", err, string(rawCaptured))
	}
	if cfg.Android.VersionCode == nil || *cfg.Android.VersionCode != 801 {
		t.Fatalf("temporary mygo.json android.versionCode = %v, want 801", cfg.Android.VersionCode)
	}
	if cfg.Android.Keystore == "" || cfg.Android.KeyAlias != "grove" {
		t.Errorf("temporary mygo.json signing fields = (%q, %q), want non-empty keystore and alias %q", cfg.Android.Keystore, cfg.Android.KeyAlias, "grove")
	}

	restoredJSON, err := os.ReadFile(mygoJSONPath)
	if err != nil {
		t.Fatalf("read restored mygo.json: %v", err)
	}
	if string(restoredJSON) != string(origMygoJSON) {
		t.Errorf("build step EXIT trap did not restore original cmd/grove-mobile/mygo.json")
	}

	outBytes, err := os.ReadFile(ghOutput)
	if err != nil {
		t.Fatalf("read GITHUB_OUTPUT: %v", err)
	}
	ghOut := string(outBytes)
	for _, line := range []string{
		"version=0.8.1+build.7\n",
		"version_code=801\n",
		"apk_path=dist/mobile/android/grove-mobile-arm64.apk\n",
	} {
		if !strings.Contains(ghOut, line) {
			t.Errorf("GITHUB_OUTPUT missing %q:\n%s", strings.TrimSpace(line), ghOut)
		}
	}

	if out, err := runBuild("800", "Signer #1"); err == nil {
		t.Fatalf("expected badging check to reject versionCode='800' for v0.8.1+build.7, got exit 0\n%s", out)
	} else if !strings.Contains(out, "expected versionCode='801' in APK badging") {
		t.Errorf("expected badging error naming versionCode='801', got:\n%s", out)
	}
}

// --- Minimal YAML workflow block extractors (stdlib-only) ---

type workflowStep struct {
	Name string
	ID   string
	Run  string
	Raw  string
}

func indentOf(line string) int {
	return len(line) - len(strings.TrimLeft(line, " "))
}

func isBlankOrComment(line string) bool {
	trimmed := strings.TrimSpace(line)
	return trimmed == "" || strings.HasPrefix(trimmed, "#")
}

func extractJobBlock(t *testing.T, yamlText, jobName string) string {
	t.Helper()
	lines := strings.Split(yamlText, "\n")

	inJobs := false
	jobIndent := -1
	start := -1
	end := len(lines)

	for i, line := range lines {
		if isBlankOrComment(line) {
			continue
		}
		ind := indentOf(line)
		trimmed := strings.TrimSpace(line)
		if !inJobs {
			if ind == 0 && trimmed == "jobs:" {
				inJobs = true
			}
			continue
		}
		if ind == 0 {
			if start >= 0 {
				end = i
			}
			break
		}
		if jobIndent < 0 {
			jobIndent = ind
		}
		if ind == jobIndent {
			if start >= 0 {
				end = i
				break
			}
			if trimmed == jobName+":" {
				start = i + 1
			}
		}
	}
	if start < 0 {
		t.Fatalf("job %q not found in workflow", jobName)
	}
	return strings.Join(lines[start:end], "\n")
}

func extractSteps(t *testing.T, jobBlock string) []workflowStep {
	t.Helper()
	lines := strings.Split(jobBlock, "\n")

	stepsIndent := -1
	itemIndent := -1
	var rawBlocks [][]string
	var cur []string

	for _, line := range lines {
		if stepsIndent < 0 {
			if !isBlankOrComment(line) && strings.TrimSpace(line) == "steps:" {
				stepsIndent = indentOf(line)
			}
			continue
		}
		if isBlankOrComment(line) {
			if cur != nil {
				cur = append(cur, line)
			}
			continue
		}
		ind := indentOf(line)
		if ind <= stepsIndent {
			break
		}
		trimmed := strings.TrimSpace(line)
		if itemIndent < 0 && strings.HasPrefix(trimmed, "- ") {
			itemIndent = ind
		}
		if ind == itemIndent && strings.HasPrefix(trimmed, "- ") {
			if cur != nil {
				rawBlocks = append(rawBlocks, cur)
			}
			cur = []string{line}
			continue
		}
		if cur != nil {
			cur = append(cur, line)
		}
	}
	if cur != nil {
		rawBlocks = append(rawBlocks, cur)
	}
	if len(rawBlocks) == 0 {
		t.Fatal("no steps found in job block")
	}

	steps := make([]workflowStep, 0, len(rawBlocks))
	for _, blk := range rawBlocks {
		raw := strings.Join(blk, "\n")
		// Replace the leading "- " marker on line 0 with spaces so all step fields share one indent.
		norm := append([]string(nil), blk...)
		norm[0] = strings.Repeat(" ", itemIndent+2) + strings.TrimPrefix(strings.TrimSpace(norm[0]), "- ")
		normText := strings.Join(norm, "\n")
		steps = append(steps, workflowStep{
			Name: extractScalarField(normText, "name"),
			ID:   extractScalarField(normText, "id"),
			Run:  extractScalarField(normText, "run"),
			Raw:  raw,
		})
	}
	return steps
}

func extractScalarField(block, key string) string {
	lines := strings.Split(block, "\n")
	baseIndent := -1
	for _, line := range lines {
		if !isBlankOrComment(line) {
			baseIndent = indentOf(line)
			break
		}
	}
	if baseIndent < 0 {
		return ""
	}

	prefix := key + ":"
	for i, line := range lines {
		if isBlankOrComment(line) || indentOf(line) != baseIndent {
			continue
		}
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, prefix) {
			continue
		}
		rest := strings.TrimSpace(strings.TrimPrefix(trimmed, prefix))
		switch rest {
		case ">", ">-", "|", "|-":
			var body []string
			minInd := -1
			for j := i + 1; j < len(lines); j++ {
				if strings.TrimSpace(lines[j]) == "" {
					body = append(body, "")
					continue
				}
				ind := indentOf(lines[j])
				if ind <= baseIndent {
					break
				}
				if minInd < 0 || ind < minInd {
					minInd = ind
				}
				body = append(body, lines[j])
			}
			for len(body) > 0 && strings.TrimSpace(body[len(body)-1]) == "" {
				body = body[:len(body)-1]
			}
			for k, b := range body {
				if len(b) >= minInd && minInd > 0 {
					body[k] = b[minInd:]
				}
			}
			if strings.HasPrefix(rest, ">") {
				var parts []string
				for _, b := range body {
					if s := strings.TrimSpace(b); s != "" {
						parts = append(parts, s)
					}
				}
				return strings.Join(parts, " ")
			}
			return strings.Join(body, "\n")
		default:
			if len(rest) >= 2 && ((rest[0] == '\'' && rest[len(rest)-1] == '\'') || (rest[0] == '"' && rest[len(rest)-1] == '"')) {
				return rest[1 : len(rest)-1]
			}
			return rest
		}
	}
	return ""
}

// --- Minimal GitHub Actions if-expression evaluator ---

type ghaContext struct {
	eventName string
	action    string
	draft     bool
	refType   string
	refName   string
}

type ghaVal struct {
	isBool bool
	b      bool
	s      string
}

func (v ghaVal) truthy() bool {
	if v.isBool {
		return v.b
	}
	return v.s != ""
}

type ghaParser struct {
	tokens []string
	pos    int
	ctx    ghaContext
}

func evalGHAExpr(expr string, ctx ghaContext) (bool, error) {
	tokens, err := tokenizeGHAExpr(expr)
	if err != nil {
		return false, err
	}
	p := &ghaParser{tokens: tokens, ctx: ctx}
	v, err := p.parseOr()
	if err != nil {
		return false, err
	}
	if p.pos != len(p.tokens) {
		return false, fmt.Errorf("unexpected trailing token %q", p.tokens[p.pos])
	}
	return v.truthy(), nil
}

func tokenizeGHAExpr(s string) ([]string, error) {
	var out []string
	for i := 0; i < len(s); {
		c := s[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			i++
			continue
		}
		if i+1 < len(s) {
			two := s[i : i+2]
			if two == "&&" || two == "||" || two == "==" || two == "!=" {
				out = append(out, two)
				i += 2
				continue
			}
		}
		if c == '!' || c == '(' || c == ')' || c == ',' {
			out = append(out, string(c))
			i++
			continue
		}
		if c == '\'' {
			j := i + 1
			for j < len(s) && s[j] != '\'' {
				j++
			}
			if j >= len(s) {
				return nil, fmt.Errorf("unterminated string literal in %q", s)
			}
			out = append(out, s[i:j+1])
			i = j + 1
			continue
		}
		j := i
		for j < len(s) {
			ch := s[j]
			if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '.' || ch == '-' {
				j++
				continue
			}
			break
		}
		if j == i {
			return nil, fmt.Errorf("unexpected character %q in %q", c, s)
		}
		out = append(out, s[i:j])
		i = j
	}
	return out, nil
}

func (p *ghaParser) peek() string {
	if p.pos >= len(p.tokens) {
		return ""
	}
	return p.tokens[p.pos]
}

func (p *ghaParser) next() string {
	tok := p.peek()
	if p.pos < len(p.tokens) {
		p.pos++
	}
	return tok
}

func (p *ghaParser) parseOr() (ghaVal, error) {
	left, err := p.parseAnd()
	if err != nil {
		return ghaVal{}, err
	}
	for p.peek() == "||" {
		p.next()
		right, err := p.parseAnd()
		if err != nil {
			return ghaVal{}, err
		}
		left = ghaVal{isBool: true, b: left.truthy() || right.truthy()}
	}
	return left, nil
}

func (p *ghaParser) parseAnd() (ghaVal, error) {
	left, err := p.parseNot()
	if err != nil {
		return ghaVal{}, err
	}
	for p.peek() == "&&" {
		p.next()
		right, err := p.parseNot()
		if err != nil {
			return ghaVal{}, err
		}
		left = ghaVal{isBool: true, b: left.truthy() && right.truthy()}
	}
	return left, nil
}

func (p *ghaParser) parseNot() (ghaVal, error) {
	if p.peek() == "!" {
		p.next()
		v, err := p.parseNot()
		if err != nil {
			return ghaVal{}, err
		}
		return ghaVal{isBool: true, b: !v.truthy()}, nil
	}
	return p.parseCmp()
}

func (p *ghaParser) parseCmp() (ghaVal, error) {
	left, err := p.parsePrimary()
	if err != nil {
		return ghaVal{}, err
	}
	op := p.peek()
	if op == "==" || op == "!=" {
		p.next()
		right, err := p.parsePrimary()
		if err != nil {
			return ghaVal{}, err
		}
		var eq bool
		if left.isBool && right.isBool {
			eq = left.b == right.b
		} else {
			eq = left.s == right.s
		}
		if op == "!=" {
			eq = !eq
		}
		return ghaVal{isBool: true, b: eq}, nil
	}
	return left, nil
}

func (p *ghaParser) parsePrimary() (ghaVal, error) {
	tok := p.next()
	switch {
	case tok == "":
		return ghaVal{}, fmt.Errorf("unexpected end of expression")
	case tok == "(":
		v, err := p.parseOr()
		if err != nil {
			return ghaVal{}, err
		}
		if p.next() != ")" {
			return ghaVal{}, fmt.Errorf("expected closing ')'")
		}
		return v, nil
	case tok == "startsWith":
		if p.next() != "(" {
			return ghaVal{}, fmt.Errorf("expected '(' after startsWith")
		}
		haystack, err := p.parseOr()
		if err != nil {
			return ghaVal{}, err
		}
		if p.next() != "," {
			return ghaVal{}, fmt.Errorf("expected ',' in startsWith")
		}
		needle, err := p.parseOr()
		if err != nil {
			return ghaVal{}, err
		}
		if p.next() != ")" {
			return ghaVal{}, fmt.Errorf("expected ')' after startsWith")
		}
		return ghaVal{isBool: true, b: strings.HasPrefix(haystack.s, needle.s)}, nil
	case len(tok) >= 2 && tok[0] == '\'' && tok[len(tok)-1] == '\'':
		return ghaVal{s: tok[1 : len(tok)-1]}, nil
	case tok == "true":
		return ghaVal{isBool: true, b: true}, nil
	case tok == "false":
		return ghaVal{isBool: true, b: false}, nil
	case tok == "github.event_name":
		return ghaVal{s: p.ctx.eventName}, nil
	case tok == "github.event.action":
		return ghaVal{s: p.ctx.action}, nil
	case tok == "github.event.release.draft":
		return ghaVal{isBool: true, b: p.ctx.draft}, nil
	case tok == "github.ref_type":
		return ghaVal{s: p.ctx.refType}, nil
	case tok == "github.ref_name":
		return ghaVal{s: p.ctx.refName}, nil
	default:
		return ghaVal{}, fmt.Errorf("unsupported token %q", tok)
	}
}
