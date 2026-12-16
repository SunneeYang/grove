package views_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
	"unsafe"

	"grove/cmd/grove-mobile/views"
	"grove/internal/app"
	"grove/internal/core/model"
	"grove/internal/mobile"
	"grove/internal/remote/runtime"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// encodeKeepStateLike mirrors mygo/internal/keepstate.Encode: it walks ALL exported and
// unexported fields, unwrapping ui.Signal[T] values via Peek(), to prove what would land in
// restoration.state on disk.
func encodeKeepStateLike(v any) ([]byte, error) {
	seen := map[uintptr]bool{}
	var walk func(rv reflect.Value, depth int) any
	walk = func(rv reflect.Value, depth int) any {
		if !rv.IsValid() || depth > 32 {
			return nil
		}
		if rv.Kind() == reflect.Pointer {
			if rv.IsNil() {
				return nil
			}
			ptr := rv.Pointer()
			if seen[ptr] {
				return nil
			}
			seen[ptr] = true
			// Unwrap *ui.Signal[T] via Peek() just like MyGo keepstate does.
			if m := rv.MethodByName("Peek"); m.IsValid() && m.Type().NumIn() == 0 && m.Type().NumOut() == 1 {
				out := m.Call(nil)[0]
				return walk(out, depth+1)
			}
			return walk(rv.Elem(), depth+1)
		}
		switch rv.Kind() {
		case reflect.Struct:
			m := map[string]any{}
			rt := rv.Type()
			for i := 0; i < rv.NumField(); i++ {
				f := rv.Field(i)
				if !f.CanInterface() && f.CanAddr() {
					f = reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem()
				}
				m[rt.Field(i).Name] = walk(f, depth+1)
			}
			return m
		case reflect.Map:
			if rv.IsNil() {
				return nil
			}
			m := map[string]any{}
			iter := rv.MapRange()
			for iter.Next() {
				m[fmt.Sprint(iter.Key())] = walk(iter.Value(), depth+1)
			}
			return m
		case reflect.Slice, reflect.Array:
			out := make([]any, rv.Len())
			for i := 0; i < rv.Len(); i++ {
				out[i] = walk(rv.Index(i), depth+1)
			}
			return out
		case reflect.String:
			return rv.String()
		case reflect.Bool:
			return rv.Bool()
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			return rv.Int()
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			return rv.Uint()
		case reflect.Float32, reflect.Float64:
			return rv.Float()
		default:
			return nil
		}
	}
	return json.Marshal(walk(reflect.ValueOf(v), 0))
}

func TestP1_1_RestorableStateNeverLeaksSecretsInvitesOrTargets(t *testing.T) {
	st := views.NewUIState(true)
	secretPass := "ghp_SUPER_SECRET_TOKEN_98765"
	secretInvite := "grove-pair://192.168.1.9:9443?fp=AABBCCDD&s=INVITE_SECRET_54321"
	secretHost := "SecretHostNameXYZ"
	secretRoot := "/private/secret/root"
	secretPath := "/Users/dev/secret-target-repo"
	secretFile := "secrets/private.key"

	// Populate safe persisted fields
	st.Tab.Set(views.TabChanges)
	st.PreferredMaster.Set(305)
	st.SaveDraft(app.RepoKey{HostID: "mac-1", Path: "/Users/dev/grove"}, "Valid commit draft")

	// Populate sensitive/transient fields that MUST NEVER enter restoration.state
	st.AskPassInput.Set(secretPass)
	st.PairURIInput.Set(secretInvite)
	st.HostNameInput.Set(secretHost)
	st.HostRootsInput.Set(secretRoot)
	st.SheetFilePath = secretFile
	st.SheetWorktreePath = "/Users/dev/secret-wt"
	st.SheetBranchName = "secret-branch"
	st.LastPromptID = 777
	st.LastInvitationID = 888
	st.ActivePromptID.Set(777)
	st.ActiveInvitationID.Set(888)
	st.OpenSheet(views.SheetDiscardConfirm, mobile.Target{
		Key:     app.RepoKey{HostID: "mac-secret", Path: secretPath},
		Branch:  "main",
		Version: 99,
	})

	raw, err := encodeKeepStateLike(st.Restorable())
	if err != nil {
		t.Fatalf("encode Restorable: %v", err)
	}

	for _, forbidden := range []string{
		secretPass, secretInvite, "INVITE_SECRET_54321",
		secretHost, secretRoot, secretPath, secretFile,
		"mac-secret", "secret-wt", "secret-branch",
		"AskPassInput", "PairURIInput", "CapturedTarget", "LastPromptID", "LastInvitationID",
	} {
		if bytes.Contains(raw, []byte(forbidden)) {
			t.Fatalf("RestorableState leaked forbidden token %q in serialized JSON: %s", forbidden, string(raw))
		}
	}
	if !bytes.Contains(raw, []byte("Valid commit draft")) {
		t.Fatalf("expected safe commit draft in RestorableState JSON, got: %s", string(raw))
	}

	// Verify Prompt disappearing immediately clears AskPassInput.
	s := makeFixtureState()
	s.Prompt = &mobile.Prompt{ID: 101, HostID: "mac-1", HostName: "MacBook Pro", Action: "Push", Text: "Password:", Secret: true}
	st.SyncFromState(s)
	st.AskPassInput.Set("ephemeral-secret")
	s.Prompt = nil
	st.SyncFromState(s)
	if got := st.AskPassInput.Peek(); got != "" {
		t.Fatalf("AskPassInput must clear immediately when Prompt disappears, got %q", got)
	}

	// Verify OnSuspend clears AskPassInput & PairURIInput.
	st.AskPassInput.Set("suspend-secret")
	st.PairURIInput.Set(secretInvite)
	st.OnSuspend()
	if st.AskPassInput.Peek() != "" || st.PairURIInput.Peek() != "" {
		t.Fatalf("OnSuspend must clear sensitive inputs: askpass=%q pair=%q", st.AskPassInput.Peek(), st.PairURIInput.Peek())
	}
}

func TestP1_2_CrossHostSwitchHidesStaleContentAndBlocksMisWrites(t *testing.T) {
	// Selecting repo on host B (dev-linux, which has a same-name repo "grove") from Workspace Drawer
	// calls Select(B), hides A's pane until B settles, then writes ONLY to B!
	t.Run("populated-host-selects-B-and-writes-only-to-B", func(t *testing.T) {
		s0 := makeFixtureState()
		sig := ui.NewSignalFunc(s0, nil)
		st := views.NewUIState(true)
		st.Tab.Set(views.TabChanges)

		var selectCalls []app.RepoKey
		var stageAllTargets []mobile.Target
		act := mobile.Actions{
			Select: func(k app.RepoKey) error { selectCalls = append(selectCalls, k); return nil },
			StageAll: func(tgt mobile.Target, _ bool) {
				stageAllTargets = append(stageAllTargets, tgt)
			},
		}

		tt := ui.NewTester(func() {
			views.Root(sig.Get, act, st, views.PlatformHooks{})
		}, 838, 945)
		tt.Frame()

		// Open Workspace Drawer, filter to dev-linux, and tap its grove repo.
		if err := tt.Click("Open workspace"); err != nil {
			t.Fatalf("open workspace drawer: %v", err)
		}
		tt.Frame()
		if err := tt.Click("Filter by host dev-linux"); err != nil {
			t.Fatalf("filter dev-linux: %v", err)
		}
		tt.Frame()
		if err := tt.Click("grove main"); err != nil {
			t.Fatalf("select dev-linux grove: %v", err)
		}
		tt.Frame()

		if len(selectCalls) != 1 || selectCalls[0].HostID != "lin-1" {
			t.Fatalf("expected Select for lin-1 (dev-linux), got %+v", selectCalls)
		}
		// Switch to TabChanges while Select is still pending: mac-1's stale changes MUST be hidden!
		st.Tab.Set(views.TabChanges)
		tt.Frame()
		if _, found := tt.Find("Stage All (5)"); found {
			t.Fatal("mac-1 stale changes must be hidden while dev-linux Select is pending")
		}

		// Now dev-linux snapshot settles.
		sB := s0
		sB.Target = mobile.Target{Key: selectCalls[0], Branch: "main", Head: "bbb2222", Version: 20}
		sB.Repo = model.RepoSummary{Name: "grove", Path: selectCalls[0].Path, Branch: "main"}
		sB.Changes = []mobile.Change{
			{Path: "linux.go", Unstaged: &model.FileChange{Path: "linux.go", Status: "M", Additions: 3}},
		}
		sig.Set(sB)
		tt.Frame()

		if err := tt.Click("Stage All (1)"); err != nil {
			t.Fatalf("click dev-linux Stage All (1): %v", err)
		}
		tt.Frame()
		if len(stageAllTargets) != 1 || stageAllTargets[0].Key.HostID != "lin-1" {
			t.Fatalf("StageAll must target lin-1 (dev-linux), got %+v", stageAllTargets)
		}
	})
}

func TestP1_3_KeyByKeyTypingRetainsFocusAcrossTypingAndSnapshots(t *testing.T) {
	// 1. Commit message TextArea at BOTH Compact (390x844) and Unfolded (838x945)
	for _, vp := range []struct {
		name string
		w, h float32
	}{
		{"compact-390x844", 390, 844},
		{"unfolded-838x945", 838, 945},
	} {
		t.Run("commit-textarea-"+vp.name, func(t *testing.T) {
			s0 := makeFixtureState()
			sig := ui.NewSignalFunc(s0, nil)
			st := views.NewUIState(true)
			st.Tab.Set(views.TabChanges)

			var committedMsg string
			act := mobile.Actions{
				Commit: func(_ mobile.Target, msg string, _, _ bool) { committedMsg = msg },
			}
			tt := ui.NewTester(func() {
				views.Root(sig.Get, act, st, views.PlatformHooks{})
			}, vp.w, vp.h)
			tt.Frame()

			if vp.w < views.UnfoldedBreakpoint {
				if err := tt.Click("Commit…"); err != nil {
					t.Fatalf("open commit sheet: %v", err)
				}
				tt.Frame()
			}
			if err := tt.Click("Commit message"); err != nil {
				t.Fatalf("focus commit textarea: %v", err)
			}
			tt.Frame()

			tt.Type("a")
			tt.Frame()
			tt.Type("b")
			tt.Frame()
			// Push a new snapshot mid-typing (must NOT steal focus!)
			sig.Set(s0)
			tt.Frame()
			tt.Type("c")
			tt.Frame()

			if got := st.DraftText.Peek(); got != "abc" {
				t.Fatalf("expected DraftText \"abc\" after key-by-key typing + snapshot refresh, got %q", got)
			}
			if err := tt.Click("Commit feat/reconnect · MacBook Pro"); err != nil {
				t.Fatalf("click commit submit: %v", err)
			}
			tt.Frame()
			if committedMsg != "abc" {
				t.Fatalf("committed message = %q, want \"abc\"", committedMsg)
			}
		})
	}

	// 2. AskPass, Pair URI, Invitation HostName, and Repo Search retain focus across snapshot pushes!
	t.Run("askpass-pair-invitation-search-survive-snapshot-refresh", func(t *testing.T) {
		s0 := makeFixtureState()
		s0.Prompt = &mobile.Prompt{ID: 55, HostID: "mac-1", HostName: "MacBook Pro", Action: "Push", Text: "Token:", Secret: true}
		sig := ui.NewSignalFunc(s0, nil)
		st := views.NewUIState(true)

		var answered string
		act := mobile.Actions{
			Answer: func(_ uint64, val string, cancel bool) {
				if !cancel {
					answered = val
				}
			},
		}
		tt := ui.NewTester(func() {
			views.Root(sig.Get, act, st, views.PlatformHooks{})
		}, 390, 844)
		tt.Frame()

		// AskPass input
		if err := tt.Click("Remote credentials"); err != nil {
			t.Fatalf("focus AskPass input: %v", err)
		}
		tt.Frame()
		tt.Type("ab")
		tt.Frame()
		sig.Set(s0) // same-value new snapshot!
		tt.Frame()
		tt.Type("c")
		tt.Frame()
		if got := st.AskPassInput.Peek(); got != "abc" {
			t.Fatalf("AskPassInput lost focus on snapshot refresh: got %q, want \"abc\"", got)
		}
		if err := tt.Click("Submit Credentials"); err != nil {
			t.Fatalf("submit AskPass: %v", err)
		}
		tt.Frame()
		if answered != "abc" || st.AskPassInput.Peek() != "" {
			t.Fatalf("AskPass submit = %q, remaining = %q", answered, st.AskPassInput.Peek())
		}

		// Clear prompt, test Invitation HostName input
		s1 := s0
		s1.Prompt = nil
		s1.Invitation = &mobile.Invitation{ID: 66, Address: "10.0.0.5:7443", Fingerprint: "AA11BB22"}
		sig.Set(s1)
		tt.Frame()
		if err := tt.Click("Host name"); err != nil {
			t.Fatalf("focus HostNameInput: %v", err)
		}
		tt.Frame()
		tt.Type("Dev")
		tt.Frame()
		sig.Set(s1)
		tt.Frame()
		tt.Type("Box")
		tt.Frame()
		if got := st.HostNameInput.Peek(); got != "DevBox" {
			t.Fatalf("HostNameInput lost focus on snapshot refresh: got %q, want \"DevBox\"", got)
		}

		// Clear invitation, test PairURIInput
		s2 := s1
		s2.Invitation = nil
		sig.Set(s2)
		tt.Frame()
		st.OpenSheet(views.SheetPair, s2.Target)
		tt.Frame()
		if err := tt.Click("Pairing invite"); err != nil {
			t.Fatalf("focus PairURIInput: %v", err)
		}
		tt.Frame()
		tt.Type("grove-pair://a")
		tt.Frame()
		sig.Set(s2)
		tt.Frame()
		tt.Type("b")
		tt.Frame()
		if got := st.PairURIInput.Peek(); got != "grove-pair://ab" {
			t.Fatalf("PairURIInput lost focus on snapshot refresh: got %q, want \"grove-pair://ab\"", got)
		}
		st.CloseSheet()
		tt.Frame()

		// Test Workspace Drawer RepoSearch TextInput across typing + snapshot push
		st.DrawerOpen.Set(true)
		tt.Frame()
		if err := tt.Click("Search repositories"); err != nil {
			t.Fatalf("focus RepoSearch: %v", err)
		}
		tt.Frame()
		tt.Type("gr")
		tt.Frame()
		sig.Set(s2)
		tt.Frame()
		tt.Type("i")
		tt.Frame()
		if got := st.RepoSearch.Peek(); got != "gri" {
			t.Fatalf("RepoSearch lost focus on snapshot refresh: got %q, want \"gri\"", got)
		}
	})
}

func TestP1_4_BiometricDelayedCallbackRejectedAfterCancelCloseSwitchSuspendOrDuplicate(t *testing.T) {
	s0 := makeFixtureState()
	s0.File = mobile.File{Path: "internal/remote/session.go"}
	s0.Diff = makeCodeDiff()

	t.Run("cancel-then-delayed-success-does-not-discard", func(t *testing.T) {
		sig := ui.NewSignalFunc(s0, nil)
		st := views.NewUIState(true)
		st.Tab.Set(views.TabChanges)
		st.BiometricForDanger.Set(true)

		var pendingDone func(error)
		var authCalls, cancelCalls, discardCalls int
		act := mobile.Actions{
			Discard: func(mobile.Target, string) { discardCalls++ },
		}
		hooks := views.PlatformHooks{
			AuthenticateBiometric: func(_ string, done func(error)) {
				authCalls++
				pendingDone = done
			},
			CancelBiometric: func() { cancelCalls++ },
		}
		tt := ui.NewTester(func() {
			views.Root(sig.Get, act, st, hooks)
		}, 390, 844)
		tt.Frame()

		if err := tt.Click("File actions"); err != nil {
			t.Fatalf("open file menu: %v", err)
		}
		tt.Frame()
		if err := tt.Click("Discard Unstaged Changes…"); err != nil {
			t.Fatalf("open discard confirm: %v", err)
		}
		tt.Frame()
		if err := tt.Click("Discard · MacBook Pro"); err != nil {
			t.Fatalf("click confirm discard: %v", err)
		}
		tt.Frame()
		if authCalls != 1 || pendingDone == nil {
			t.Fatalf("expected 1 biometric request, got %d", authCalls)
		}

		// User clicks Cancel before biometric resolves
		if err := tt.Click("Cancel"); err != nil {
			t.Fatalf("click cancel: %v", err)
		}
		tt.Frame()
		if cancelCalls == 0 {
			t.Fatal("CancelBiometric should be called when user cancels confirm sheet")
		}

		// Now delayed biometric callback resolves with nil error — MUST BE REJECTED!
		pendingDone(nil)
		tt.Frame()
		if discardCalls != 0 {
			t.Fatalf("delayed biometric callback executed Discard after Cancel (%d calls)", discardCalls)
		}
	})

	t.Run("target-switch-or-suspend-rejects-delayed-biometric", func(t *testing.T) {
		sig := ui.NewSignalFunc(s0, nil)
		st := views.NewUIState(true)
		st.BiometricForDanger.Set(true)

		var pendingDone func(error)
		var discardCalls int
		act := mobile.Actions{
			Discard: func(mobile.Target, string) { discardCalls++ },
		}
		hooks := views.PlatformHooks{
			AuthenticateBiometric: func(_ string, done func(error)) { pendingDone = done },
		}
		tt := ui.NewTester(func() {
			views.Root(sig.Get, act, st, hooks)
		}, 390, 844)
		tt.Frame()

		st.SheetFilePath = "internal/remote/session.go"
		st.OpenSheet(views.SheetDiscardConfirm, s0.Target)
		tt.Frame()
		if err := tt.Click("Discard · MacBook Pro"); err != nil {
			t.Fatalf("click confirm: %v", err)
		}
		tt.Frame()

		// Switch target before biometric resolves
		sOther := s0
		sOther.Target = mobile.Target{Key: app.RepoKey{HostID: "dev-linux", Path: "/home/dev/grove"}, Version: 99}
		sig.Set(sOther)
		tt.Frame()

		// Even if SheetFilePath is mutated and delayed auth succeeds, Discard MUST NOT run!
		st.SheetFilePath = "other.go"
		pendingDone(nil)
		tt.Frame()
		if discardCalls != 0 {
			t.Fatalf("delayed biometric callback executed Discard after target switch (%d calls)", discardCalls)
		}

		// Also verify OnSuspend invalidates pending confirmation
		sig.Set(s0)
		tt.Frame()
		st.SheetFilePath = "internal/remote/session.go"
		st.OpenSheet(views.SheetDiscardConfirm, s0.Target)
		tt.Frame()
		if err := tt.Click("Discard · MacBook Pro"); err != nil {
			t.Fatalf("click confirm before suspend: %v", err)
		}
		tt.Frame()
		st.OnSuspend()
		tt.Frame()
		pendingDone(nil)
		tt.Frame()
		if discardCalls != 0 {
			t.Fatalf("delayed biometric callback executed Discard after OnSuspend (%d calls)", discardCalls)
		}
	})

	t.Run("remove-worktree-captures-immutable-path-and-rejects-duplicate-callback", func(t *testing.T) {
		sig := ui.NewSignalFunc(s0, nil)
		st := views.NewUIState(true)
		st.BiometricForDanger.Set(true)

		var pendingDone func(error)
		var removedPaths []string
		var removedTargets []mobile.Target
		act := mobile.Actions{
			RemoveWorktree: func(tgt mobile.Target, p string) {
				removedTargets = append(removedTargets, tgt)
				removedPaths = append(removedPaths, p)
			},
		}
		hooks := views.PlatformHooks{
			AuthenticateBiometric: func(_ string, done func(error)) { pendingDone = done },
		}
		tt := ui.NewTester(func() {
			views.Root(sig.Get, act, st, hooks)
		}, 390, 844)
		tt.Frame()

		st.SheetWorktreePath = "/Users/dev/grove-wt-fix"
		st.SheetBranchName = "fix/scroll"
		st.OpenSheet(views.SheetRemoveWorktreeConfirm, s0.Target)
		tt.Frame()
		if err := tt.Click("Remove · MacBook Pro"); err != nil {
			t.Fatalf("click confirm remove worktree: %v", err)
		}
		tt.Frame()

		// Mutate SheetWorktreePath while biometric is in-flight; callback must still use immutable original path!
		st.SheetWorktreePath = "/Users/dev/WRONG-WORKTREE"
		pendingDone(nil)
		// Calling pendingDone a second time must be a no-op (one-time token)!
		pendingDone(nil)
		tt.Frame()

		if len(removedPaths) != 1 || removedPaths[0] != "/Users/dev/grove-wt-fix" || removedTargets[0] != s0.Target {
			t.Fatalf("expected single immutable RemoveWorktree, got paths=%v targets=%+v", removedPaths, removedTargets)
		}
	})
}

func TestP1_5_HistoryExitClearsDetailAndSwitchCommitCallsDetailDirectly(t *testing.T) {
	s0 := makeFixtureState()
	c1 := s0.Graph[0]
	c2 := s0.Graph[1]
	s0.Commit = &c1
	s0.File = mobile.File{Path: "internal/remote/session.go", Commit: c1.Hash}
	s0.Diff = makeCodeDiff()
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	st.Tab.Set(views.TabHistory)

	var calls []string
	act := mobile.Actions{
		ShowFile: func(_ mobile.Target, f mobile.File, _ mobile.Options) {
			calls = append(calls, "ShowFile:"+f.Path+":"+f.Commit)
		},
		Detail: func(_ mobile.Target, hash string) {
			calls = append(calls, "Detail:"+hash)
		},
	}

	tt := ui.NewTester(func() {
		views.Root(sig.Get, act, st, views.PlatformHooks{})
	}, 838, 945)
	tt.Frame()

	// 1. Clicking another commit while viewing a history file calls ONLY Detail(hash2) — NEVER ShowFile first!
	if err := tt.Click("Commit " + c2.ShortHash + " " + c2.Subject); err != nil {
		t.Fatalf("click second commit: %v", err)
	}
	tt.Frame()
	if len(calls) != 1 || calls[0] != "Detail:"+c2.Hash {
		t.Fatalf("switching commit must call Detail directly without ShowFile, got %v", calls)
	}

	// 2. Returning from history file diff to same commit detail calls ONLY ShowFile(File{})!
	calls = nil
	if err := tt.Click("Back to commit"); err != nil {
		t.Fatalf("click Back to commit: %v", err)
	}
	tt.Frame()
	if len(calls) != 1 || calls[0] != "ShowFile::" {
		t.Fatalf("back from history file diff must call ShowFile(File{}), got %v", calls)
	}

	// 3. Leaving TabHistory to TabChanges while viewing a history file clears the history file!
	calls = nil
	if err := tt.Click("Changes"); err != nil {
		t.Fatalf("switch to TabChanges: %v", err)
	}
	tt.Frame()
	if len(calls) != 1 || calls[0] != "ShowFile::" {
		t.Fatalf("leaving TabHistory with open history file must call ShowFile(File{}), got %v", calls)
	}
}

type fakeScanner struct {
	destroys *int
}

func (f *fakeScanner) Render() ui.Element { return ui.Box().Label("Camera preview") }
func (f *fakeScanner) Destroy()           { *f.destroys++ }

func TestP2_6_CameraMutualExclusionDestroyAndStaleScanRejection(t *testing.T) {
	s0 := makeFixtureState()
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	st.OpenSheet(views.SheetHosts, s0.Target)

	var starts, destroys int
	var capturedOnCode func(string)
	var previews []string

	act := mobile.Actions{
		Preview: func(u string) { previews = append(previews, u) },
	}
	hooks := views.PlatformHooks{
		StartQRScanner: func(onCode func(string)) (views.QRScanner, error) {
			starts++
			capturedOnCode = onCode
			return &fakeScanner{destroys: &destroys}, nil
		},
	}

	tt := ui.NewTester(func() {
		views.Root(sig.Get, act, st, hooks)
	}, 390, 844)
	tt.Frame()

	// Open Pair sheet -> camera starts once
	if err := tt.Click("Pair a Computer"); err != nil {
		t.Fatalf("open pair sheet: %v", err)
	}
	tt.Frame()
	if starts != 1 || destroys != 0 || capturedOnCode == nil {
		t.Fatalf("after opening Pair sheet: starts=%d destroys=%d", starts, destroys)
	}

	// Deliver valid QR code -> scanner immediately destroyed, Pair sheet closed, Preview called once
	validURI := "grove-pair://10.0.0.2:7443?fp=AA11BB22&s=tok123"
	capturedOnCode(validURI)
	tt.Frame()
	if destroys != 1 || st.SheetOpen.Peek() || len(previews) != 1 || previews[0] != validURI {
		t.Fatalf("after scan: destroys=%d sheetOpen=%v previews=%v", destroys, st.SheetOpen.Peek(), previews)
	}

	// Invitation arrives -> renders confirmation overlay, MUST NOT restart camera!
	sInv := s0
	sInv.Invitation = &mobile.Invitation{ID: 99, Address: "10.0.0.2:7443", Fingerprint: "AA11BB22"}
	sig.Set(sInv)
	tt.Frame()
	if starts != 1 {
		t.Fatalf("camera restarted during Invitation confirmation! starts=%d want 1", starts)
	}

	// Stale callback from destroyed camera MUST be rejected!
	capturedOnCode("grove-pair://10.0.0.2:7443?fp=STALE&s=bad")
	tt.Frame()
	if len(previews) != 1 {
		t.Fatalf("stale camera scan was not rejected: previews=%v", previews)
	}

	// Re-open Pair sheet after invitation clears -> OnSuspend MUST destroy camera and close Pair sheet
	sInv.Invitation = nil
	sig.Set(sInv)
	tt.Frame()
	st.OpenSheet(views.SheetPair, sInv.Target)
	tt.Frame()
	if starts != 2 || destroys != 1 {
		t.Fatalf("second Pair open: starts=%d destroys=%d", starts, destroys)
	}
	st.OnSuspend()
	tt.Frame()
	if destroys != 2 || st.SheetOpen.Peek() {
		t.Fatalf("OnSuspend must destroy camera and close Pair sheet: destroys=%d open=%v", destroys, st.SheetOpen.Peek())
	}
}

func TestP2_8_CrossRepoLongPressWaitsForTargetSnapshotAndPullFF(t *testing.T) {
	s0 := makeFixtureState()
	keyB := app.RepoKey{HostID: "lin-1", Path: "/srv/grove"}
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	st.Tab.Set(views.TabHistory)

	var selects []app.RepoKey
	var fetches []mobile.Target
	var pulls []mobile.Target
	act := mobile.Actions{
		Select: func(k app.RepoKey) error { selects = append(selects, k); return nil },
		Fetch:  func(tgt mobile.Target) { fetches = append(fetches, tgt) },
		PullFF: func(tgt mobile.Target) { pulls = append(pulls, tgt) },
	}

	tt := ui.NewTester(func() {
		views.Root(sig.Get, act, st, views.PlatformHooks{})
	}, 838, 945)
	tt.Frame()

	// 1. Open RepoActions for non-current repo B and click Fetch
	st.SheetRepoKey = keyB
	st.SheetHostID = keyB.HostID
	st.OpenSheet(views.SheetRepoActions, s0.Target)
	tt.Frame()
	if err := tt.Click("Open and Fetch"); err != nil {
		t.Fatalf("click Fetch for B: %v", err)
	}
	tt.Frame()
	if len(selects) != 1 || selects[0] != keyB {
		t.Fatalf("expected Select(B), got %+v", selects)
	}
	if len(fetches) != 0 {
		t.Fatalf("Fetch must wait for B snapshot, fired early: %+v", fetches)
	}

	// Publish B settled snapshot -> Fetch(B) fires automatically!
	sB := s0
	sB.Target = mobile.Target{Key: keyB, Branch: "main", Head: "b111111", Version: 31}
	sB.Repo = model.RepoSummary{Name: "grove", Path: keyB.Path, Branch: "main", Behind: 2}
	sB.Changes = nil
	sig.Set(sB)
	tt.Frame()
	if len(fetches) != 1 || fetches[0] != sB.Target {
		t.Fatalf("expected Fetch(B) after B settled, got %+v", fetches)
	}

	// 2. From B, open RepoActions for A and click Refs -> switches to TabRefs after A settles!
	keyA := s0.Target.Key
	st.SheetRepoKey = keyA
	st.SheetHostID = keyA.HostID
	st.OpenSheet(views.SheetRepoActions, sB.Target)
	tt.Frame()
	if err := tt.Click("Branches, Stashes and Worktrees"); err != nil {
		t.Fatalf("click open refs for A: %v", err)
	}
	tt.Frame()
	if st.Tab.Peek() == views.TabRefs {
		t.Fatal("TabRefs must wait until A settles")
	}
	sA := s0
	sA.Target.Version = 42
	sig.Set(sA)
	tt.Frame()
	if st.Tab.Peek() != views.TabRefs {
		t.Fatalf("expected TabRefs after A settled, got %v", st.Tab.Peek())
	}

	// 3. Open RepoActions for B (behind=2, clean) and click Pull FF -> opens SheetPullConfirm bound to B!
	st.SheetRepoKey = keyB
	st.SheetHostID = keyB.HostID
	st.OpenSheet(views.SheetRepoActions, sA.Target)
	tt.Frame()
	if err := tt.Click("Open and Fast-Forward"); err != nil {
		t.Fatalf("click Pull FF for B: %v", err)
	}
	tt.Frame()
	sB2 := sB
	sB2.Target.Version = 50
	sig.Set(sB2)
	tt.Frame()
	if !st.SheetOpen.Peek() || st.Sheet.Peek() != views.SheetPullConfirm || st.CapturedTarget != sB2.Target {
		t.Fatalf("expected SheetPullConfirm bound to B, got open=%v sheet=%v target=%+v", st.SheetOpen.Peek(), st.Sheet.Peek(), st.CapturedTarget)
	}
	if err := tt.Click("Pull · dev-linux"); err != nil {
		t.Fatalf("confirm Pull FF: %v", err)
	}
	tt.Frame()
	if len(pulls) != 1 || pulls[0] != sB2.Target {
		t.Fatalf("expected PullFF(B), got %+v", pulls)
	}
}

func TestP2_9_CommitResetsAmendPerOpenAndLateCommitPreservesNewDraft(t *testing.T) {
	sA := makeFixtureState()
	sig := ui.NewSignalFunc(sA, nil)
	st := views.NewUIState(true)
	st.Tab.Set(views.TabChanges)

	var lastAmend bool
	act := mobile.Actions{
		Commit: func(_ mobile.Target, _ string, amend, _ bool) { lastAmend = amend },
	}
	tt := ui.NewTester(func() {
		views.Root(sig.Get, act, st, views.PlatformHooks{})
	}, 390, 844)
	tt.Frame()

	// 1. Open Commit on worktree A, enable Amend, close without committing.
	st.OpenSheet(views.SheetCommit, sA.Target)
	tt.Frame()
	st.CommitAmend.Set(true)
	tt.Frame()
	st.CloseSheet()
	tt.Frame()

	// Switch to worktree B and open Commit -> Amend & Push MUST be reset to false!
	sB := sA
	sB.Target = mobile.Target{Key: app.RepoKey{HostID: "mac-1", Path: "/Users/dev/grove-wt-fix"}, Branch: "fix/scroll", Version: 12}
	sig.Set(sB)
	tt.Frame()
	if err := tt.Click("Commit…"); err != nil {
		t.Fatalf("open commit on B: %v", err)
	}
	tt.Frame()
	if st.CommitAmend.Peek() || st.CommitPush.Peek() {
		t.Fatalf("Amend/Push leaked across worktrees: amend=%v push=%v", st.CommitAmend.Peek(), st.CommitPush.Peek())
	}

	// 2. Type "draft1" and submit; while in flight, edit draft to "new draft";
	// late Committed receipt for "draft1" MUST NOT wipe "new draft"!
	if err := tt.Click("Commit message"); err != nil {
		t.Fatalf("focus commit textarea: %v", err)
	}
	tt.Frame()
	tt.Type("draft1")
	tt.Frame()
	if err := tt.Click("Commit fix/scroll · MacBook Pro"); err != nil {
		t.Fatalf("submit draft1: %v", err)
	}
	tt.Frame()
	if lastAmend {
		t.Fatal("expected amend=false on fresh commit")
	}

	// Edit draft while commit is in-flight
	st.SaveDraft(sB.Target.Key, "new draft")
	tt.Frame()

	// Late commit completion arrives for sB.Target
	sBCommitted := sB
	cp := sB.Target
	sBCommitted.Committed = &cp
	sig.Set(sBCommitted)
	tt.Frame()

	if got := st.DraftFor(sB.Target.Key); got != "new draft" {
		t.Fatalf("late commit receipt wiped newly edited draft! got %q, want \"new draft\"", got)
	}
}

func TestP2_10_HistoryScrollPreservedAcrossResizeAndSystemBack(t *testing.T) {
	s0 := makeFixtureState()
	// Build 102 commits so History list overflows well past 800dp.
	graph := make([]model.CommitItem, 102)
	for i := range graph {
		graph[i] = model.CommitItem{
			Hash:      fmt.Sprintf("%040x", i+1),
			ShortHash: fmt.Sprintf("%07x", i+1),
			Subject:   fmt.Sprintf("Commit #%03d: update module", i+1),
			Author:    "dev",
			Date:      time.Now().Add(-time.Duration(i) * time.Hour),
			Graph:     &model.CommitGraphRow{Lane: 0, Color: 0, ActiveLanes: 1},
		}
	}
	s0.Graph = graph
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	st.Tab.Set(views.TabHistory)

	var lastShowFile *mobile.File
	var lastDetailHash *string
	act := mobile.Actions{
		ShowFile: func(_ mobile.Target, f mobile.File, _ mobile.Options) {
			cp := f
			lastShowFile = &cp
		},
		Detail: func(_ mobile.Target, h string) {
			cp := h
			lastDetailHash = &cp
		},
	}

	tt := ui.NewTester(func() {
		views.Root(sig.Get, act, st, views.PlatformHooks{})
	}, 390, 844)
	tt.Frame()

	// Scroll History list down 800dp at Compact 390x844
	tt.Scroll(ui.Point{X: 180, Y: 400}, 0, 800)
	tt.Frame()
	if st.GraphScroll.Y() < 200 {
		t.Fatalf("expected History list scrolled > 200dp, got Y=%v", st.GraphScroll.Y())
	}
	if _, visible := tt.Find("Commit " + graph[1].ShortHash + " " + graph[1].Subject); visible {
		t.Fatal("commit #2 should be scrolled off-screen after 800dp scroll")
	}

	// Resize to Unfolded 838x945 -> scroll position MUST be preserved (commit #2 still off-screen!)
	tt.Resize(838, 945)
	tt.Frame()
	if st.GraphScroll.Y() < 200 {
		t.Fatalf("History scroll reset after resize to 838x945: Y=%v", st.GraphScroll.Y())
	}
	if _, visible := tt.Find("Commit " + graph[1].ShortHash + " " + graph[1].Subject); visible {
		t.Fatal("commit #2 jumped back into view after resizing to 838x945")
	}

	// Resize back to Compact 390x844 -> still preserved!
	tt.Resize(390, 844)
	tt.Frame()
	if st.GraphScroll.Y() < 200 {
		t.Fatalf("History scroll reset after resizing back to 390x844: Y=%v", st.GraphScroll.Y())
	}

	// System Back key tests:
	// 1) Compact Commit Detail -> KeyBack calls Detail(target, "")
	sDetail := s0
	c0 := graph[0]
	sDetail.Commit = &c0
	sig.Set(sDetail)
	tt.Frame()
	tt.Key(0, ui.KeyBack)
	tt.Frame()
	if lastDetailHash == nil || *lastDetailHash != "" {
		t.Fatalf("KeyBack on Compact Commit Detail must call Detail(\"\"), got %v", lastDetailHash)
	}

	// 2) Compact Diff -> KeyBack calls ShowFile(File{})
	sFile := s0
	sFile.File = mobile.File{Path: "internal/remote/session.go"}
	sFile.Diff = makeCodeDiff()
	st.Tab.Set(views.TabChanges)
	sig.Set(sFile)
	tt.Frame()
	tt.Key(0, ui.KeyBack)
	tt.Frame()
	if lastShowFile == nil || lastShowFile.Path != "" {
		t.Fatalf("KeyBack on Compact Diff must call ShowFile(File{}), got %+v", lastShowFile)
	}

	// 3) Unfolded FocusDiff -> KeyBack exits FocusDiff
	tt.Resize(838, 945)
	st.FocusDiff.Set(true)
	tt.Frame()
	tt.Key(0, ui.KeyBack)
	tt.Frame()
	if st.FocusDiff.Peek() {
		t.Fatal("KeyBack in Unfolded FocusDiff must exit FocusDiff")
	}

	// 4) Open modal sheet -> KeyBack closes sheet
	st.OpenSheet(views.SheetSync, sFile.Target)
	tt.Frame()
	tt.Key(0, ui.KeyBack)
	tt.Frame()
	if st.SheetOpen.Peek() {
		t.Fatal("KeyBack with open modal sheet must close sheet")
	}
}

func TestP2_11_PartialOnlyShowsBothStageAllAndUnstageAll(t *testing.T) {
	s0 := makeFixtureState()
	// Keep ONLY the partial-staged file (zero staged-only, zero unstaged-only).
	s0.Changes = []mobile.Change{
		{
			Path:          "internal/remote/client.go",
			Staged:        &model.FileChange{Path: "internal/remote/client.go", Status: "M", Additions: 10, Deletions: 2},
			Unstaged:      &model.FileChange{Path: "internal/remote/client.go", Status: "M", Additions: 5, Deletions: 1},
			StagedHunks:   1,
			UnstagedHunks: 1,
		},
	}
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	st.Tab.Set(views.TabChanges)

	var calls []bool
	act := mobile.Actions{
		StageAll: func(_ mobile.Target, unstage bool) { calls = append(calls, unstage) },
	}
	tt := ui.NewTester(func() {
		views.Root(sig.Get, act, st, views.PlatformHooks{})
	}, 390, 844)
	tt.Frame()

	if _, ok := tt.Find("Stage All (1)"); !ok {
		t.Fatal("partial-only state must expose Stage All (1)")
	}
	if _, ok := tt.Find("Unstage All (1)"); !ok {
		t.Fatal("partial-only state must expose Unstage All (1)")
	}
	if err := tt.Click("Stage All (1)"); err != nil {
		t.Fatalf("click Stage All (1): %v", err)
	}
	if err := tt.Click("Unstage All (1)"); err != nil {
		t.Fatalf("click Unstage All (1): %v", err)
	}
	tt.Frame()
	if len(calls) != 2 || calls[0] != false || calls[1] != true {
		t.Fatalf("StageAll calls = %v, want [false true]", calls)
	}
}

func TestAndroidIME_SetInsetsMidTypingPreservesFocusAndScrollAvoidance(t *testing.T) {
	// 1. Commit sheet at 390x916: typing "test" -> repeated SetInsets (IME animation) -> typing " mobile"
	t.Run("commit-sheet-ime-insets-and-scroll", func(t *testing.T) {
		s0 := makeFixtureState()
		sig := ui.NewSignalFunc(s0, nil)
		st := views.NewUIState(true)
		st.Tab.Set(views.TabChanges)

		var committedMsg string
		act := mobile.Actions{
			Commit: func(_ mobile.Target, msg string, _, _ bool) { committedMsg = msg },
		}
		tt := ui.NewTester(func() {
			views.Root(sig.Get, act, st, views.PlatformHooks{})
		}, 390, 916)
		tt.SetInsets(44, 0, 24, 0)
		tt.Frame()

		if err := tt.Click("Commit…"); err != nil {
			t.Fatalf("open commit sheet: %v", err)
		}
		tt.Frame()
		if err := tt.Click("Commit message"); err != nil {
			t.Fatalf("focus commit textarea: %v", err)
		}
		tt.Frame()

		tt.Type("test")
		tt.Frame()
		// Simulate Android IME animating in & adjusting height mid-typing
		tt.SetInsets(44, 0, 160, 0)
		tt.SetInsets(44, 0, 320, 0)
		tt.SetInsets(44, 0, 300, 0)
		tt.Type(" mobile")
		tt.Frame()

		if got := st.DraftText.Peek(); got != "test mobile" {
			t.Fatalf("IME SetInsets dropped focus/chars in Commit sheet: got %q, want \"test mobile\"", got)
		}

		// Sheet must sit clear above the 300dp IME keyboard (bottom edge <= 916 - 300 = 616).
		dlg, ok := tt.Find("Commit Changes")
		if !ok {
			t.Fatal("commit dialog not found")
		}
		if dlg.Y+dlg.H > 617 {
			t.Fatalf("commit dialog overlaps IME keyboard: rect=%+v, want bottom <= 616", dlg)
		}
		// Scroll down inside the sheet so submit button is reachable even while IME is open.
		tt.Scroll(ui.Point{X: dlg.X + dlg.W/2, Y: dlg.Y + dlg.H/2}, 0, 400)
		tt.Frame()
		if err := tt.Click("Commit feat/reconnect · MacBook Pro"); err != nil {
			t.Fatalf("click commit submit while IME open: %v", err)
		}
		tt.Frame()
		if committedMsg != "test mobile" {
			t.Fatalf("committedMsg = %q, want \"test mobile\"", committedMsg)
		}
	})

	// 2. Invitation overlay (HostName), Pair sheet (PairURI), AskPass overlay, and RepoSearch
	t.Run("invitation-pair-askpass-search-survive-ime-insets", func(t *testing.T) {
		s0 := makeFixtureState()
		s0.Invitation = &mobile.Invitation{
			ID:          77,
			Address:     "10.0.2.2:29418",
			Fingerprint: "sha256:c1a2b3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90",
		}
		sig := ui.NewSignalFunc(s0, nil)
		st := views.NewUIState(true)

		var pairedName string
		var answeredSecret string
		act := mobile.Actions{
			Pair: func(_ uint64, name string, _ []string) { pairedName = name },
			Answer: func(_ uint64, val string, cancel bool) {
				if !cancel {
					answeredSecret = val
				}
			},
		}
		tt := ui.NewTester(func() {
			views.Root(sig.Get, act, st, views.PlatformHooks{})
		}, 390, 916)
		tt.SetInsets(44, 0, 24, 0)
		tt.Frame()

		// Invitation overlay: verify real sha256: prefix is NOT grouped as "SHA2 · 56..."
		if _, bad := tt.Find("SHA2 · 56C1"); bad {
			t.Fatal("Invitation overlay grouped sha256: prefix into fingerprint")
		}
		if err := tt.Click("Host name"); err != nil {
			t.Fatalf("focus HostNameInput: %v", err)
		}
		tt.Frame()
		tt.Type("Grov")
		tt.Frame()
		tt.SetInsets(44, 0, 180, 0)
		tt.SetInsets(44, 0, 320, 0)
		tt.Type("eMac")
		tt.Frame()
		if got := st.HostNameInput.Peek(); got != "GroveMac" {
			t.Fatalf("HostNameInput lost focus on IME SetInsets: got %q, want \"GroveMac\"", got)
		}
		invDlg, ok := tt.Find("Verify Computer Fingerprint")
		if !ok || invDlg.Y+invDlg.H > 597 {
			t.Fatalf("invitation dialog overlaps 320dp IME: rect=%+v (ok=%v), want bottom <= 596", invDlg, ok)
		}
		// Scroll inside invitation dialog to reach confirm button above IME
		tt.Scroll(ui.Point{X: invDlg.X + invDlg.W/2, Y: invDlg.Y + invDlg.H/2}, 0, 400)
		tt.Frame()
		if err := tt.Click("Confirm Pairing"); err != nil {
			t.Fatalf("click Confirm Pairing with IME open: %v", err)
		}
		tt.Frame()
		if pairedName != "GroveMac" {
			t.Fatalf("pairedName = %q, want \"GroveMac\"", pairedName)
		}

		// AskPass overlay under repeated SetInsets
		s1 := s0
		s1.Invitation = nil
		s1.Prompt = &mobile.Prompt{ID: 88, HostID: "mac-1", HostName: "MacBook Pro", Action: "Push", Text: "Password:", Secret: true}
		sig.Set(s1)
		tt.SetInsets(44, 0, 24, 0)
		tt.Frame()
		if err := tt.Click("Remote credentials"); err != nil {
			t.Fatalf("focus AskPass: %v", err)
		}
		tt.Frame()
		tt.Type("tok")
		tt.Frame()
		tt.SetInsets(44, 0, 200, 0)
		tt.SetInsets(44, 0, 320, 0)
		tt.Type("en123")
		tt.Frame()
		if got := st.AskPassInput.Peek(); got != "token123" {
			t.Fatalf("AskPassInput lost focus on IME SetInsets: got %q, want \"token123\"", got)
		}
		askDlg, ok := tt.Find("Remote Credentials")
		if !ok || askDlg.Y+askDlg.H > 597 {
			t.Fatalf("AskPass dialog overlaps 320dp IME: rect=%+v (ok=%v)", askDlg, ok)
		}
		tt.Scroll(ui.Point{X: askDlg.X + askDlg.W/2, Y: askDlg.Y + askDlg.H/2}, 0, 300)
		tt.Frame()
		if err := tt.Click("Submit Credentials"); err != nil {
			t.Fatalf("submit AskPass with IME open: %v", err)
		}
		tt.Frame()
		if answeredSecret != "token123" {
			t.Fatalf("answeredSecret = %q, want \"token123\"", answeredSecret)
		}

		// Pair sheet PairURIInput under repeated SetInsets
		s2 := s1
		s2.Prompt = nil
		sig.Set(s2)
		tt.SetInsets(44, 0, 24, 0)
		tt.Frame()
		st.OpenSheet(views.SheetPair, s2.Target)
		tt.Frame()
		if err := tt.Click("Pairing invite"); err != nil {
			t.Fatalf("focus PairURIInput: %v", err)
		}
		tt.Frame()
		tt.Type("grove-pair://10.")
		tt.Frame()
		tt.SetInsets(44, 0, 320, 0)
		tt.Type("0.0.1:7443")
		tt.Frame()
		if got := st.PairURIInput.Peek(); got != "grove-pair://10.0.0.1:7443" {
			t.Fatalf("PairURIInput lost focus on IME SetInsets: got %q", got)
		}
		st.CloseSheet()
		tt.SetInsets(44, 0, 24, 0)
		tt.Frame()

		// Workspace Drawer RepoSearch under repeated SetInsets
		st.DrawerOpen.Set(true)
		tt.Frame()
		if err := tt.Click("Search repositories"); err != nil {
			t.Fatalf("focus RepoSearch: %v", err)
		}
		tt.Frame()
		tt.Type("gr")
		tt.Frame()
		tt.SetInsets(44, 0, 320, 0)
		tt.SetInsets(44, 0, 280, 0)
		tt.Type("ove")
		tt.Frame()
		if got := st.RepoSearch.Peek(); got != "grove" {
			t.Fatalf("RepoSearch lost focus on IME SetInsets: got %q, want \"grove\"", got)
		}
	})
}

func TestFormatFingerprint_StripsSHA256PrefixAndMatchesDesktop64Hex(t *testing.T) {
	raw64 := "c1a2b3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90"
	want := "C1A2 · B3D4 · E5F6 · 0718 · 293A · 4B5C · 6D7E · 8F90 · A1B2 · C3D4 · E5F6 · 0718 · 293A · 4B5C · 6D7E · 8F90"
	for _, in := range []string{
		"sha256:" + raw64,
		"SHA256:" + raw64,
		"  sha256:" + raw64 + "  ",
		raw64,
	} {
		got := views.FormatFingerprint(in)
		if got != want {
			t.Fatalf("FormatFingerprint(%q) =\n%q\nwant:\n%q", in, got, want)
		}
	}
}

func TestP2_10_FoldedOldDiffNeverHijacksRefsOrHistoryTabsAndWritableDiffShowsHost(t *testing.T) {
	s0 := makeFixtureState()
	s0.File = mobile.File{Path: "internal/remote/session.go"}
	s0.Diff = makeCodeDiff()
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	st.HostScope.Set("")
	st.Tab.Set(views.TabChanges)

	var stageCalls int
	var showFileCalls int
	act := mobile.Actions{
		Stage:    func(mobile.Target, string, bool) { stageCalls++ },
		ShowFile: func(mobile.Target, mobile.File, mobile.Options) { showFileCalls++ },
	}

	// Start Unfolded 838x945 viewing working-copy Diff in TabChanges, then switch to TabRefs and fold to 390x844!
	tt := ui.NewTester(func() {
		views.Root(sig.Get, act, st, views.PlatformHooks{})
	}, 838, 945)
	tt.Frame()

	if err := tt.Click("Branches"); err != nil {
		t.Fatalf("switch to TabRefs: %v", err)
	}
	tt.Frame()
	tt.Resize(390, 844)
	tt.Frame()

	// Refs tab MUST remain visible with bottom tab bar; old diff and "+ Stage File" MUST NOT hijack!
	if _, ok := tt.Find("Bottom navigation"); !ok {
		t.Fatal("folding on TabRefs hid bottom tab bar")
	}
	if _, leaked := tt.Find("+ Stage File"); leaked {
		t.Fatal("old diff '+ Stage File' write button leaked onto TabRefs after fold")
	}
	if _, leaked := tt.Find("Back to changes"); leaked {
		t.Fatal("old diff 'Back to changes' button leaked onto TabRefs after fold")
	}
	// System KeyBack on TabRefs must NOT close the cached TabChanges file
	tt.Key(0, ui.KeyBack)
	tt.Frame()
	if showFileCalls != 0 {
		t.Fatalf("KeyBack on TabRefs must not close cached TabChanges file, got %d ShowFile calls", showFileCalls)
	}

	// Switching to TabHistory at 390x844 must ALSO keep History tab & bottom bar intact!
	if err := tt.Click("History"); err != nil {
		t.Fatalf("switch to TabHistory: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("Bottom navigation"); !ok {
		t.Fatal("TabHistory hid bottom tab bar due to cached working-copy File")
	}
	if _, leaked := tt.Find("+ Stage File"); leaked {
		t.Fatal("old diff write button leaked onto TabHistory")
	}

	// Switching back to TabChanges at 390x844 restores cached Diff WITH explicit owning host attribution!
	if err := tt.Click("Changes"); err != nil {
		t.Fatalf("switch back to TabChanges: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("+ Stage File"); !ok {
		t.Fatal("returning to TabChanges should show cached working-copy Diff")
	}
	if _, ok := tt.Find("MacBook Pro · grove · feat/reconnect"); !ok {
		t.Fatal("writable Diff file header must explicitly stamp owning host MacBook Pro")
	}
	if stageCalls != 0 {
		t.Fatalf("unexpected Stage calls: %d", stageCalls)
	}
}

func TestToastAutoDismissAndDoesNotReshowOnSnapshotRefresh(t *testing.T) {
	s0 := makeFixtureState()
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	st.Tab.Set(views.TabChanges)

	tt := ui.NewTester(func() {
		views.Root(sig.Get, mobile.Actions{}, st, views.PlatformHooks{})
	}, 390, 916)
	tt.Frame()

	// 1. Controller publishes commit Notice + real Error simultaneously.
	notice := "Committed 1234567890abcdef1234567890abcdef12345678"
	s1 := s0
	s1.Notice = notice
	s1.Error = "Keep remote sync errors visible"
	sig.Set(s1)
	tt.Frame()

	if _, ok := tt.Find(notice); !ok {
		t.Fatal("new Notice toast should appear immediately")
	}
	if _, ok := tt.Find(s1.Error); !ok {
		t.Fatal("real Error banner should be visible")
	}

	// 2. Advance past ToastDuration -> Notice auto-dismisses, while real Error banner remains!
	tt.Advance(views.ToastDuration + 200*time.Millisecond)
	tt.Frame()
	if _, ok := tt.Find(notice); ok {
		t.Fatal("Notice toast did not auto-dismiss after ToastDuration")
	}
	if _, ok := tt.Find(s1.Error); !ok {
		t.Fatal("real Error banner must remain visible after Notice toast dismisses")
	}

	// 3. Ordinary snapshot refresh still carrying the same old Notice MUST NOT re-show it (even on Refs tab)!
	s2 := s1
	s2.Target.Version++
	st.Tab.Set(views.TabRefs)
	sig.Set(s2)
	tt.Frame()
	if _, ok := tt.Find(notice); ok {
		t.Fatal("ordinary snapshot refresh re-showed already-dismissed Notice")
	}

	// 4. LocalToast also appears briefly and auto-dismisses.
	st.LocalToast.Set("Remote path copied")
	tt.Frame()
	if _, ok := tt.Find("Remote path copied"); !ok {
		t.Fatal("LocalToast did not appear")
	}
	tt.Advance(views.ToastDuration + 200*time.Millisecond)
	tt.Frame()
	if _, ok := tt.Find("Remote path copied"); ok {
		t.Fatal("LocalToast did not auto-dismiss after ToastDuration")
	}
}

func TestReposEmptyStatesByHostConnectivityAndFilter(t *testing.T) {
	// 1. Unpaired (0 hosts) -> "No paired computers"
	t.Run("unpaired", func(t *testing.T) {
		sig := ui.NewSignalFunc(mobile.State{}, nil)
		st := views.NewUIState(true)
		st.DrawerOpen.Set(true)
		tt := ui.NewTester(func() {
			views.Root(sig.Get, mobile.Actions{}, st, views.PlatformHooks{})
		}, 390, 844)
		tt.Frame()
		if _, ok := tt.Find("No paired computers"); !ok {
			t.Fatal("expected unpaired empty state")
		}
	})

	// 2. Paired but offline cold start (0/1 online, no filter/search) -> offline hint + Hosts & Reconnect actions
	t.Run("paired-offline-cold-start", func(t *testing.T) {
		sOffline := mobile.State{
			Hosts: []runtime.HostSnapshot{
				{
					Meta:   app.HostMeta{ID: "mac-1", Name: "MacBook Pro", OS: "darwin", Kind: "peer"},
					Status: app.HostOffline,
				},
			},
		}
		sig := ui.NewSignalFunc(sOffline, nil)
		st := views.NewUIState(true)
		st.DrawerOpen.Set(true)

		var reconnected []string
		act := mobile.Actions{
			Reconnect: func(id string) { reconnected = append(reconnected, id) },
		}
		tt := ui.NewTester(func() {
			views.Root(sig.Get, act, st, views.PlatformHooks{})
		}, 390, 916)
		tt.Frame()

		if _, wrong := tt.Find("No matching repositories"); wrong {
			t.Fatal("offline cold start must not show filter-mismatch 'No matching repositories'")
		}
		if _, ok := tt.Find("Paired hosts are offline"); !ok {
			t.Fatal("expected offline host hint 'Paired hosts are offline'")
		}
		if err := tt.Click("Reconnect"); err != nil {
			t.Fatalf("click Reconnect: %v", err)
		}
		tt.Frame()
		if len(reconnected) != 1 || reconnected[0] != "mac-1" {
			t.Fatalf("expected Reconnect(mac-1), got %v", reconnected)
		}
		if err := tt.Click("Manage Hosts"); err != nil {
			t.Fatalf("click Manage Hosts: %v", err)
		}
		tt.Frame()
		if st.Sheet.Peek() != views.SheetHosts {
			t.Fatalf("expected SheetHosts to open, got %v", st.Sheet.Peek())
		}

		// Scoped offline host shows specific host name inside Drawer
		st.CloseAllSheets()
		st.DrawerOpen.Set(true)
		st.HostScope.Set("mac-1")
		tt.Frame()
		if _, ok := tt.Find("MacBook Pro is offline"); !ok {
			t.Fatal("expected scoped offline host title 'MacBook Pro is offline'")
		}
	})

	// 3. Online host with 0 discovered repos -> "No shared repositories found"
	t.Run("online-no-repos", func(t *testing.T) {
		sOnlineEmpty := mobile.State{
			Hosts: []runtime.HostSnapshot{
				{
					Meta:   app.HostMeta{ID: "mac-1", Name: "MacBook Pro", OS: "darwin", Kind: "peer"},
					Status: app.HostOnline,
					Repos:  nil,
				},
			},
		}
		sig := ui.NewSignalFunc(sOnlineEmpty, nil)
		st := views.NewUIState(true)
		st.DrawerOpen.Set(true)
		tt := ui.NewTester(func() {
			views.Root(sig.Get, mobile.Actions{}, st, views.PlatformHooks{})
		}, 390, 844)
		tt.Frame()

		if _, wrong := tt.Find("No matching repositories"); wrong {
			t.Fatal("online host with 0 repos must not show filter-mismatch 'No matching repositories'")
		}
		if _, ok := tt.Find("No shared repositories found"); !ok {
			t.Fatal("expected 'No shared repositories found' for online host with 0 repos")
		}
	})

	// 4. Repos exist, but search/filter excludes all -> "No matching repositories"
	t.Run("filter-or-search-no-match", func(t *testing.T) {
		s0 := makeFixtureState()
		sig := ui.NewSignalFunc(s0, nil)
		st := views.NewUIState(true)
		st.DrawerOpen.Set(true)
		st.RepoSearch.Set("no-such-repo-xyz")
		tt := ui.NewTester(func() {
			views.Root(sig.Get, mobile.Actions{}, st, views.PlatformHooks{})
		}, 390, 844)
		tt.Frame()

		if _, ok := tt.Find("No matching repositories"); !ok {
			t.Fatal("expected 'No matching repositories' when repos exist but search matches none")
		}
	})
}

func TestRelayedHostSheetShowsRelaySubtitleAndHidesRemove(t *testing.T) {
	relayID := runtime.RelayHostID("mac-1", "dev")
	s0 := mobile.State{
		Hosts: []runtime.HostSnapshot{
			{
				Meta:   app.HostMeta{ID: "mac-1", Name: "Work Mac", OS: "darwin", Kind: app.HostKindPeer, Address: "100.64.0.10:29418"},
				Status: app.HostOnline,
			},
			{
				Meta: app.HostMeta{
					ID:              relayID,
					Name:            "Linux Dev",
					OS:              "linux",
					Kind:            app.HostKindSSH,
					Address:         "via Work Mac",
					RelayParentID:   "mac-1",
					RelayParentName: "Work Mac",
				},
				Status: app.HostOnline,
			},
		},
	}
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	st.OpenSheet(views.SheetHosts, mobile.Target{})
	tt := ui.NewTester(func() {
		views.Root(sig.Get, mobile.Actions{}, st, views.PlatformHooks{})
	}, 390, 844)
	tt.Frame()

	if !tt.HasText("Via Work Mac") {
		t.Fatal("expected relayed host subtitle 'Via Work Mac' in hosts sheet")
	}
	if err := tt.Click("Linux Dev"); err != nil {
		t.Fatalf("open relayed host detail: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Relayed via Work Mac") {
		t.Fatal("expected single-hop relay hint in host detail sheet")
	}
	if tt.HasText("Remove Computer") {
		t.Fatal("relayed host detail must not expose Remove Host action")
	}
}

func TestRelayedLastRepoColdStartWaitsForParentMac(t *testing.T) {
	relayID := runtime.RelayHostID("mac-1", "dev")
	savedRelay := app.RepoKey{HostID: relayID, Path: "/srv/linux-app"}
	otherMacRepo := app.RepoKey{HostID: "mac-2", Path: "/Users/mac2/other"}

	// Frame 1: mac-2 is already online with repos, while mac-1 (parent of saved relay repo) is still connecting.
	// UI must wait inside the startup grace window instead of immediately picking mac-2's fallback repo.
	sCold := mobile.State{
		Hosts: []runtime.HostSnapshot{
			{
				Meta:   app.HostMeta{ID: "mac-1", Name: "Work Mac", OS: "darwin", Kind: app.HostKindPeer},
				Status: app.HostConnecting,
			},
			{
				Meta:   app.HostMeta{ID: "mac-2", Name: "Home Mac", OS: "darwin", Kind: app.HostKindPeer},
				Status: app.HostOnline,
				Repos:  []model.RepoSummary{{Path: otherMacRepo.Path, Name: "other"}},
			},
		},
	}
	sig := ui.NewSignalFunc(sCold, nil)
	st := views.NewUIState(true)
	st.LastRepoKey.Set(savedRelay)

	var selected []app.RepoKey
	var diskSaves []app.RepoKey
	st.OnSaveLastRepo = func(k app.RepoKey) error {
		diskSaves = append(diskSaves, k)
		return nil
	}
	act := mobile.Actions{
		Select: func(k app.RepoKey) error { selected = append(selected, k); return nil },
	}
	tt := ui.NewTester(func() {
		views.Root(sig.Get, act, st, views.PlatformHooks{})
	}, 390, 844)
	tt.Frame()

	if len(selected) != 0 {
		t.Fatalf("cold start picked fallback %+v while relay parent mac-1 was still connecting", selected)
	}
	if st.LastRepoKey.Peek() != savedRelay || len(diskSaves) != 0 {
		t.Fatalf("cold start clobbered saved relay LastRepoKey: sig=%+v disk=%+v", st.LastRepoKey.Peek(), diskSaves)
	}

	// Frame 2: mac-1 comes online and discovers relay:mac-1:dev with the saved repo -> auto-selects savedRelay!
	sReady := mobile.State{
		Hosts: []runtime.HostSnapshot{
			{
				Meta:   app.HostMeta{ID: "mac-1", Name: "Work Mac", OS: "darwin", Kind: app.HostKindPeer},
				Status: app.HostOnline,
			},
			{
				Meta: app.HostMeta{
					ID:              relayID,
					Name:            "Linux Dev",
					OS:              "linux",
					Kind:            app.HostKindSSH,
					RelayParentID:   "mac-1",
					RelayParentName: "Work Mac",
				},
				Status: app.HostOnline,
				Repos:  []model.RepoSummary{{Path: savedRelay.Path, Name: "linux-app"}},
			},
			sCold.Hosts[1],
		},
	}
	sig.Set(sReady)
	tt.Frame()

	if len(selected) != 1 || selected[0] != savedRelay {
		t.Fatalf("expected auto-select of %+v once relay parent connected, got %+v", savedRelay, selected)
	}
}

func TestRemovedHostClearsScopePendingTargetAndStaleSheets(t *testing.T) {
	relayID := runtime.RelayHostID("mac-1", "dev")
	devKey := app.RepoKey{HostID: relayID, Path: "/srv/linux-app"}
	macHost := runtime.HostSnapshot{
		Meta:   app.HostMeta{ID: "mac-1", Name: "Work Mac", OS: "darwin", Kind: app.HostKindPeer},
		Status: app.HostOnline,
		Repos:  []model.RepoSummary{{Path: "/Users/mac/app", Name: "mac-app"}},
	}
	devHost := runtime.HostSnapshot{
		Meta: app.HostMeta{
			ID:              relayID,
			Name:            "Linux Dev",
			OS:              "linux",
			Kind:            app.HostKindSSH,
			RelayParentID:   "mac-1",
			RelayParentName: "Work Mac",
		},
		Status: app.HostOnline,
		Repos:  []model.RepoSummary{{Path: devKey.Path, Name: "linux-app"}},
	}

	s0 := mobile.State{
		Hosts:  []runtime.HostSnapshot{macHost, devHost},
		Target: mobile.Target{Key: devKey, Branch: "main"},
		Repo:   devHost.Repos[0],
	}
	st := views.NewUIState(true)
	st.HostScope.Set(relayID)
	st.PendingTarget.Set(devKey)
	st.OpenSheet(views.SheetHosts, s0.Target)
	st.SheetHostID = relayID
	st.PushSheet(views.SheetHostDetail, s0.Target)
	st.SyncFromState(s0)

	// Mac disables dev -> dev vanishes from Hosts and Controller clears Target.
	sRemoved := mobile.State{Hosts: []runtime.HostSnapshot{macHost}}
	st.SyncFromState(sRemoved)

	if st.HostScope.Peek() != "" {
		t.Fatalf("HostScope remained on removed host %q", st.HostScope.Peek())
	}
	if st.PendingTarget.Peek() != (app.RepoKey{}) {
		t.Fatalf("PendingTarget remained on removed host %+v", st.PendingTarget.Peek())
	}
	if !st.SheetOpen.Peek() || st.Sheet.Peek() != views.SheetHosts {
		t.Fatalf("expected SheetHostDetail to pop back to SheetHosts, got open=%v sheet=%v", st.SheetOpen.Peek(), st.Sheet.Peek())
	}

	// Target-bound sheet (SheetCommit) closes cleanly when Target is cleared on removal.
	st.OpenSheet(views.SheetCommit, s0.Target)
	st.SyncFromState(sRemoved)
	if st.SheetOpen.Peek() {
		t.Fatalf("target-bound sheet stayed open after host removal: %v", st.Sheet.Peek())
	}
}

func TestDrawerDeduplicatesOutsideLinkedWorktree(t *testing.T) {
	mainPath := "/srv/linux-app"
	wtPath := "/tmp/outside/feat-wt"
	sDup := mobile.State{
		Hosts: []runtime.HostSnapshot{{
			Meta:   app.HostMeta{ID: "mac-1", Name: "Work Mac", OS: "darwin", Kind: app.HostKindPeer},
			Status: app.HostOnline,
			Repos: []model.RepoSummary{
				{
					Name: "linux-app",
					Path: mainPath,
					Worktrees: []model.WorktreeInfo{
						{Path: mainPath, Branch: "main", IsMain: true},
						{Path: wtPath, Branch: "feat/out", IsMain: false},
					},
				},
				{
					// Duplicate top-level entry for the same linked worktree path.
					Name: "feat-wt",
					Path: wtPath,
					Worktrees: []model.WorktreeInfo{
						{Path: mainPath, Branch: "main", IsMain: true},
						{Path: wtPath, Branch: "feat/out", IsMain: false},
					},
				},
			},
		}},
	}
	sig := ui.NewSignalFunc(sDup, nil)
	st := views.NewUIState(true)
	st.DrawerOpen.Set(true)
	tt := ui.NewTester(func() {
		views.Root(sig.Get, mobile.Actions{}, st, views.PlatformHooks{})
	}, 390, 844)
	tt.Frame()

	// "全部" chip badge must show 2 (main + 1 linked worktree), NOT 3!
	if !tt.HasText("feat/out") || !tt.HasText("linux-app") {
		t.Fatal("expected main repo and linked worktree in drawer")
	}
	if tt.HasText("feat-wt") {
		t.Fatal("outside linked worktree leaked as duplicate top-level repo row")
	}
}

func TestMobileSplitDiffHorizontalScrollSyncAndBounds(t *testing.T) {
	runDiff := func(winW float32, split bool, diff *model.FileDiff) *ui.Tester {
		s0 := makeFixtureState()
		s0.File = mobile.File{Path: diff.Path}
		s0.Diff = diff
		sig := ui.NewSignalFunc(s0, nil)
		st := views.NewUIState(true)
		st.Tab.Set(views.TabChanges)
		st.SplitMode.Set(split)
		tt := ui.NewTester(func() {
			views.Root(sig.Get, mobile.Actions{}, st, views.PlatformHooks{})
		}, winW, 900)
		tt.Frame()
		tt.Frame()
		return tt
	}
	runSplit := func(winW float32, diff *model.FileDiff) *ui.Tester {
		return runDiff(winW, true, diff)
	}

	t.Run("multi-hunk split blocks sync together", func(t *testing.T) {
		h1L := "H1L_" + strings.Repeat("abcdefghij", 14) + "_E1"
		h1R := "H1R_" + strings.Repeat("0123456789", 14) + "_E1"
		h2L := "H2L_" + strings.Repeat("klmnopqrst", 14) + "_E2"
		h2R := "H2R_" + strings.Repeat("9876543210", 14) + "_E2"
		diff := &model.FileDiff{
			Path: "pkg/multi.go",
			Hunks: []model.DiffHunk{
				{Header: "@@ -1,1 +1,1 @@", OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1, Lines: []model.DiffLine{
					{Kind: model.DiffDeletion, OldLine: 1, Text: h1L},
					{Kind: model.DiffAddition, NewLine: 1, Text: h1R},
				}},
				{Header: "@@ -20,1 +20,1 @@", OldStart: 20, OldCount: 1, NewStart: 20, NewCount: 1, Lines: []model.DiffLine{
					{Kind: model.DiffDeletion, OldLine: 20, Text: h2L},
					{Kind: model.DiffAddition, NewLine: 20, Text: h2R},
				}},
			},
		}
		tt := runSplit(838, diff) // 561dp diff canvas
		b1L, ok1 := tt.Find(h1L)
		b1R, ok2 := tt.Find(h1R)
		b2L, ok3 := tt.Find(h2L)
		b2R, ok4 := tt.Find(h2R)
		if !ok1 || !ok2 || !ok3 || !ok4 {
			t.Fatalf("missing split lines: %v %v %v %v", ok1, ok2, ok3, ok4)
		}
		tt.Scroll(ui.Point{X: b1L.X + 40, Y: b1L.Center().Y}, 240, 0)
		tt.Frame()
		tt.Frame()
		a1L, _ := tt.Find(h1L)
		a1R, _ := tt.Find(h1R)
		a2L, _ := tt.Find(h2L)
		a2R, _ := tt.Find(h2R)
		dx := b1L.X - a1L.X
		if dx < 200 {
			t.Fatalf("hunk 1 left did not scroll: %v -> %v", b1L.X, a1L.X)
		}
		for _, pair := range []struct {
			name string
			got  float32
		}{
			{"h1R", b1R.X - a1R.X},
			{"h2L", b2L.X - a2L.X},
			{"h2R", b2R.X - a2R.X},
		} {
			if pair.got < dx-2 || pair.got > dx+2 {
				t.Fatalf("%s delta = %v, want synced ~%v", pair.name, pair.got, dx)
			}
		}
	})

	t.Run("asymmetric lines reach tail without snap-back", func(t *testing.T) {
		longL := strings.Repeat("a", 200) + "_TAIL"
		shortR := "short_right!"
		diff := &model.FileDiff{
			Path: "pkg/asym.go",
			Hunks: []model.DiffHunk{{
				Header: "@@ -1,1 +1,1 @@", OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1,
				Lines: []model.DiffLine{
					{Kind: model.DiffDeletion, OldLine: 1, Text: longL},
					{Kind: model.DiffAddition, NewLine: 1, Text: shortR},
				},
			}},
		}
		tt := runSplit(838, diff)
		bL, okL := tt.Find(longL)
		bR, okR := tt.Find(shortR)
		if !okL || !okR {
			t.Fatalf("missing lines: okL=%v okR=%v", okL, okR)
		}
		tt.Scroll(ui.Point{X: bL.X + 40, Y: bL.Center().Y}, 4000, 0)
		tt.Frame()
		tt.Frame()
		aL, _ := tt.Find(longL)
		aR, _ := tt.Find(shortR)
		// Left tail must stay inside the left pane (before the right pane's line-number start).
		rightPaneStart := bR.X - 48
		if aL.X+aL.W > rightPaneStart+1 {
			t.Fatalf("left tail clipped / snapped back: aL=%+v rightPaneStart=%v", aL, rightPaneStart)
		}
		if (bL.X - aL.X) < 1000 {
			t.Fatalf("left scrolled only %v, expected >1000 without snap-back", bL.X-aL.X)
		}
		if (bR.X - aR.X) < (bL.X-aL.X)-2 {
			t.Fatalf("right stopped behind left: left=%v right=%v", bL.X-aL.X, bR.X-aR.X)
		}
	})

	t.Run("short lines on 800dp canvas do not scroll", func(t *testing.T) {
		diff := &model.FileDiff{
			Path: "pkg/short.go",
			Hunks: []model.DiffHunk{{
				Header: "@@ -1,1 +1,1 @@", OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1,
				Lines: []model.DiffLine{
					{Kind: model.DiffDeletion, OldLine: 1, Text: "old"},
					{Kind: model.DiffAddition, NewLine: 1, Text: "new"},
				},
			}},
		}
		tt := runSplit(1080, diff) // ~803dp diff canvas
		bL, ok := tt.Find("old")
		if !ok {
			t.Fatal("missing short line")
		}
		tt.Scroll(ui.Point{X: bL.X + 20, Y: bL.Center().Y}, 300, 0)
		tt.Frame()
		if aL, _ := tt.Find("old"); aL.X != bL.X {
			t.Fatalf("short split line spuriously scrolled: %v -> %v", bL.X, aL.X)
		}
	})

	t.Run("emoji dual-hunk stays synced on reverse short-side scroll", func(t *testing.T) {
		h1L := strings.Repeat("🚀", 90) + "END1"
		h1R := "short_right1"
		h2L := strings.Repeat("🚀", 90) + "END2"
		h2R := "short_right2"
		diff := &model.FileDiff{
			Path: "pkg/emoji.go",
			Hunks: []model.DiffHunk{
				{Header: "@@ -1,1 +1,1 @@", OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1, Lines: []model.DiffLine{
					{Kind: model.DiffDeletion, OldLine: 1, Text: h1L},
					{Kind: model.DiffAddition, NewLine: 1, Text: h1R},
				}},
				{Header: "@@ -20,1 +20,1 @@", OldStart: 20, OldCount: 1, NewStart: 20, NewCount: 1, Lines: []model.DiffLine{
					{Kind: model.DiffDeletion, OldLine: 20, Text: h2L},
					{Kind: model.DiffAddition, NewLine: 20, Text: h2R},
				}},
			},
		}
		tt := runSplit(838, diff)
		b1L, _ := tt.Find(h1L)
		b1R, _ := tt.Find(h1R)
		b2L, _ := tt.Find(h2L)
		b2R, _ := tt.Find(h2R)
		tt.Scroll(ui.Point{X: b1L.X + 40, Y: b1L.Center().Y}, 20000, 0)
		tt.Frame()
		tt.Frame()
		a1L, _ := tt.Find(h1L)
		a1R, _ := tt.Find(h1R)
		a2L, _ := tt.Find(h2L)
		a2R, _ := tt.Find(h2R)
		maxDx := b1L.X - a1L.X
		t.Logf("emoji max deltas: h1L=%.1f h1R=%.1f h2L=%.1f h2R=%.1f", maxDx, b1R.X-a1R.X, b2L.X-a2L.X, b2R.X-a2R.X)
		for _, pair := range []struct {
			name string
			got  float32
		}{{"h1R", b1R.X - a1R.X}, {"h2L", b2L.X - a2L.X}, {"h2R", b2R.X - a2R.X}} {
			if pair.got < maxDx-1 || pair.got > maxDx+1 {
				t.Fatalf("%s drifted at max scroll: got %.1f want %.1f", pair.name, pair.got, maxDx)
			}
		}
		// Reverse scroll on the short right side must move back 50 without snapping the long side far left.
		tt.Scroll(ui.Point{X: b1R.X + 20, Y: b1R.Center().Y}, -50, 0)
		tt.Frame()
		tt.Frame()
		r1L, _ := tt.Find(h1L)
		r1R, _ := tt.Find(h1R)
		r2L, _ := tt.Find(h2L)
		r2R, _ := tt.Find(h2R)
		want := maxDx - 50
		t.Logf("emoji reverse-50 deltas: h1L=%.1f h1R=%.1f h2L=%.1f h2R=%.1f want=%.1f", b1L.X-r1L.X, b1R.X-r1R.X, b2L.X-r2L.X, b2R.X-r2R.X, want)
		for _, pair := range []struct {
			name string
			got  float32
		}{{"h1L", b1L.X - r1L.X}, {"h1R", b1R.X - r1R.X}, {"h2L", b2L.X - r2L.X}, {"h2R", b2R.X - r2R.X}} {
			if pair.got < want-1 || pair.got > want+1 {
				t.Fatalf("%s snapped on reverse scroll: got %.1f want %.1f", pair.name, pair.got, want)
			}
		}
	})

	t.Run("box-drawing line stops without blank overscroll", func(t *testing.T) {
		boxLine := strings.Repeat("─", 120) + "END"
		diff := &model.FileDiff{
			Path: "pkg/box.go",
			Hunks: []model.DiffHunk{{
				Header: "@@ -1,1 +1,1 @@", OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1,
				Lines: []model.DiffLine{
					{Kind: model.DiffDeletion, OldLine: 1, Text: boxLine},
					{Kind: model.DiffAddition, NewLine: 1, Text: "ok"},
				},
			}},
		}
		tt := runSplit(838, diff)
		bL, _ := tt.Find(boxLine)
		bR, _ := tt.Find("ok")
		tt.Scroll(ui.Point{X: bL.X + 40, Y: bL.Center().Y}, 20000, 0)
		tt.Frame()
		tt.Frame()
		aL, _ := tt.Find(boxLine)
		rightPaneStart := bR.X - 48
		t.Logf("box-drawing split: bL.X=%.1f aL.X=%.1f aL.W=%.1f aLRight=%.1f rightPaneStart=%.1f", bL.X, aL.X, aL.W, aL.X+aL.W, rightPaneStart)
		if aL.X+aL.W > rightPaneStart+1 {
			t.Fatalf("box-drawing tail clipped: aL=%+v rightPaneStart=%v", aL, rightPaneStart)
		}
		if aL.X+aL.W < rightPaneStart-40 {
			t.Fatalf("box-drawing line overscrolled blank: aL=%+v rightPaneStart=%v", aL, rightPaneStart)
		}
	})

	t.Run("unified pure tabs do not overscroll and tabbed tail stays reachable", func(t *testing.T) {
		pureTabs := strings.Repeat("\t", 50)
		ttPure := runDiff(360, false, &model.FileDiff{
			Path: "pkg/tabs.go",
			Hunks: []model.DiffHunk{{
				Header: "@@ -1,1 +1,1 @@", OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1,
				Lines: []model.DiffLine{{Kind: model.DiffAddition, NewLine: 1, Text: pureTabs}},
			}},
		})
		bP, ok := ttPure.Find(pureTabs)
		if !ok {
			t.Fatal("missing pure-tab line")
		}
		ttPure.Scroll(ui.Point{X: 180, Y: bP.Center().Y}, 5000, 0)
		ttPure.Frame()
		aP, _ := ttPure.Find(pureTabs)
		t.Logf("pure tabs unified: X %.1f -> %.1f", bP.X, aP.X)
		if aP.X != bP.X {
			t.Fatalf("pure whitespace tabs scrolled: %.1f -> %.1f", bP.X, aP.X)
		}

		tabEnd := strings.Repeat("\t", 50) + "END"
		ttEnd := runDiff(360, false, &model.FileDiff{
			Path: "pkg/tabs_end.go",
			Hunks: []model.DiffHunk{{
				Header: "@@ -1,1 +1,1 @@", OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1,
				Lines: []model.DiffLine{{Kind: model.DiffAddition, NewLine: 1, Text: tabEnd}},
			}},
		})
		bE, ok := ttEnd.Find(tabEnd)
		if !ok {
			t.Fatal("missing tab+END line")
		}
		ttEnd.Scroll(ui.Point{X: 180, Y: bE.Center().Y}, 10000, 0)
		ttEnd.Frame()
		aE, _ := ttEnd.Find(tabEnd)
		t.Logf("tabs+END unified: bE.X=%.1f aE.X=%.1f aE.W=%.1f aERight=%.1f", bE.X, aE.X, aE.W, aE.X+aE.W)
		if aE.X >= bE.X-500 || aE.X+aE.W > 361 || aE.X+aE.W < 300 {
			t.Fatalf("tabs+END unified scroll out of bounds: bE=%+v aE=%+v", bE, aE)
		}
	})

	t.Run("alternating cross-pane scroll on consecutive frames keeps latest input", func(t *testing.T) {
		h1L := "H1L_" + strings.Repeat("abcdefghij", 14) + "_E1"
		h1R := "H1R_" + strings.Repeat("0123456789", 14) + "_E1"
		diff := &model.FileDiff{
			Path: "pkg/alt.go",
			Hunks: []model.DiffHunk{{
				Header: "@@ -1,1 +1,1 @@", OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1,
				Lines: []model.DiffLine{
					{Kind: model.DiffDeletion, OldLine: 1, Text: h1L},
					{Kind: model.DiffAddition, NewLine: 1, Text: h1R},
				},
			}},
		}
		tt := runSplit(838, diff)
		bL, _ := tt.Find(h1L)
		bR, _ := tt.Find(h1R)
		ptL := ui.Point{X: bL.X + 40, Y: bL.Center().Y}
		ptR := ui.Point{X: bR.X + 40, Y: bR.Center().Y}
		tt.Scroll(ptL, 200, 0)
		tt.Frame()
		tt.Frame()
		tt.Scroll(ptL, 120, 0)
		tt.Scroll(ptR, -60, 0)
		tt.Frame()
		tt.Frame()
		aL, _ := tt.Find(h1L)
		aR, _ := tt.Find(h1R)
		dL, dR := bL.X-aL.X, bR.X-aR.X
		t.Logf("alternating scroll: dL=%.1f dR=%.1f want=260", dL, dR)
		if dL < 258 || dL > 262 || dR < 258 || dR > 262 {
			t.Fatalf("alternating consecutive-frame scroll lost latest input: dL=%.1f dR=%.1f want ~260", dL, dR)
		}
	})

	t.Run("vertical-dominant diagonal scroll routes to vertical ScrollView", func(t *testing.T) {
		pad := strings.Repeat("x", 160)
		lines := make([]model.DiffLine, 0, 160)
		for i := range 80 {
			lines = append(lines,
				model.DiffLine{Kind: model.DiffDeletion, OldLine: i + 1, Text: fmt.Sprintf("L%02d_%s_END", i, pad)},
				model.DiffLine{Kind: model.DiffAddition, NewLine: i + 1, Text: fmt.Sprintf("R%02d_%s_END", i, pad)},
			)
		}
		diff := &model.FileDiff{
			Path: "pkg/tall.go",
			Hunks: []model.DiffHunk{{
				Header: "@@ -1,80 +1,80 @@", OldStart: 1, OldCount: 80, NewStart: 1, NewCount: 80,
				Lines: lines,
			}},
		}
		for _, tc := range []struct {
			name  string
			winW  float32
			split bool
		}{
			{"unified_360", 360, false},
			{"split_838", 838, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				tt := runDiff(tc.winW, tc.split, diff)
				anchor := lines[2].Text // row below the first pair so it remains inside viewport after scrolling 100dp
				b0, ok := tt.Find(anchor)
				if !ok {
					t.Fatalf("missing anchor line %q", anchor)
				}
				pt := ui.Point{X: b0.X + 40, Y: b0.Center().Y + 80}
				// At top (Y=0), upward diagonal jitter must not leak DX into inner ScrollX.
				tt.Scroll(pt, 2, -50)
				tt.Frame()
				atTop, _ := tt.Find(anchor)
				if atTop.X != b0.X || atTop.Y != b0.Y {
					t.Fatalf("top diagonal jitter leaked scroll: b0=%+v after=%+v", b0, atTop)
				}
				// Vertical-dominant (2, 50) must move Y by 50 and X by 0.
				tt.Scroll(pt, 2, 50)
				tt.Frame()
				a1, _ := tt.Find(anchor)
				dx1, dy1 := b0.X-a1.X, b0.Y-a1.Y
				t.Logf("%s diag(2,50): dX=%.1f dY=%.1f", tc.name, dx1, dy1)
				if dx1 != 0 || dy1 < 49.5 || dy1 > 50.5 {
					t.Fatalf("%s diag(2,50) = (%.1f, %.1f), want (0, 50)", tc.name, dx1, dy1)
				}
				// Pure vertical (0, 50) still moves Y by another 50.
				tt.Scroll(pt, 0, 50)
				tt.Frame()
				a2, _ := tt.Find(anchor)
				dx2, dy2 := b0.X-a2.X, b0.Y-a2.Y
				t.Logf("%s vert(0,50): dX=%.1f dY=%.1f", tc.name, dx2, dy2)
				if dx2 != 0 || dy2 < 99.5 || dy2 > 100.5 {
					t.Fatalf("%s vert(0,50) total = (%.1f, %.1f), want (0, 100)", tc.name, dx2, dy2)
				}
				// Horizontal-dominant (50, 2) still scrolls horizontally.
				tt.Scroll(pt, 50, 2)
				tt.Frame()
				a3, _ := tt.Find(anchor)
				dx3 := b0.X - a3.X
				t.Logf("%s horiz(50,2): dX=%.1f", tc.name, dx3)
				if dx3 < 45 {
					t.Fatalf("%s horiz(50,2) dX=%.1f, want >=45", tc.name, dx3)
				}
				// Shift+wheel still scrolls horizontally.
				tt.SendScroll(pt, ui.ScrollEvent{DY: 40, Mods: ui.Shift, Precise: true})
				tt.Frame()
				a4, _ := tt.Find(anchor)
				dx4 := b0.X - a4.X
				t.Logf("%s shift+wheel(40): dX=%.1f", tc.name, dx4)
				if dx4 < dx3+35 {
					t.Fatalf("%s shift+wheel(40) dX=%.1f, want >=%.1f", tc.name, dx4, dx3+35)
				}
			})
		}
		// Same-frame mixing of precise pure-vertical and vertical-dominant diagonal events must share pendingY,
		// while non-precise wheel events stay on the engine's native path.
		for _, pair := range []struct {
			name string
			a, b ui.ScrollEvent
		}{
			{"diag_then_vert", ui.ScrollEvent{DX: 2, DY: 30, Precise: true}, ui.ScrollEvent{DX: 0, DY: 20, Precise: true}},
			{"vert_then_diag", ui.ScrollEvent{DX: 0, DY: 30, Precise: true}, ui.ScrollEvent{DX: 2, DY: 20, Precise: true}},
		} {
			t.Run(pair.name, func(t *testing.T) {
				scroll := ui.NewScrollState()
				var handler func(ui.ScrollEvent) bool
				tt := ui.NewTester(func() {
					ui.ScrollView().TrackScroll(scroll).Style(s.Width(300), s.Height(200)).Children(func() {
						ui.Box().Style(s.Width(300), s.Height(1000))
					})
					handler = views.VerticalDominantScrollHandler(scroll)
				}, 300, 200)
				if handler(ui.ScrollEvent{DX: 0, DY: 20, Precise: false}) {
					t.Fatal("non-precise pure vertical wheel should remain unhandled")
				}
				if !handler(pair.a) || !handler(pair.b) {
					t.Fatalf("expected both precise events handled: %+v, %+v", pair.a, pair.b)
				}
				tt.Frame()
				if got := scroll.Y(); got < 49.5 || got > 50.5 {
					t.Fatalf("%s same-frame Y = %.1f, want 50", pair.name, got)
				}
			})
		}
	})
}
