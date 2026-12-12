package views_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"
	"unsafe"

	"grove/cmd/grove-mobile/views"
	"grove/internal/app"
	"grove/internal/core/model"
	"grove/internal/mobile"
	"grove/internal/remote/runtime"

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
	st.SaveDraft(app.RepoKey{HostID: "mac-1", Path: "/Users/dev/grove"}, "合法的提交草稿")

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
	if !bytes.Contains(raw, []byte("合法的提交草稿")) {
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
	// Subcase A: Switching to empty host B (0 repos) from Hosts tab on 838x945
	// MUST hide host A's stale Changes pane so "全部暂存" cannot write to host A!
	t.Run("empty-host-hides-stale-writes", func(t *testing.T) {
		s0 := makeFixtureState()
		// Add an empty online host B with 0 repos
		s0.Hosts = append(s0.Hosts, runtime.HostSnapshot{
			Meta:   app.HostMeta{ID: "empty-b", Name: "Empty-B", OS: "linux", Kind: "peer", Address: "10.0.0.99:7443"},
			Status: app.HostOnline,
			Repos:  nil,
		})
		sig := ui.NewSignalFunc(s0, nil)
		st := views.NewUIState(true)
		st.Tab.Set(views.TabHosts)

		var stageAllTargets []mobile.Target
		act := mobile.Actions{
			StageAll: func(tgt mobile.Target, _ bool) { stageAllTargets = append(stageAllTargets, tgt) },
		}

		tt := ui.NewTester(func() {
			views.Root(sig.Get, act, st, views.PlatformHooks{})
		}, 838, 945)
		tt.Frame()

		if err := tt.Click("主机 Empty-B"); err != nil {
			t.Fatalf("select host Empty-B: %v", err)
		}
		tt.Frame()
		if err := tt.Click("查看此主机仓库"); err != nil {
			t.Fatalf("click 查看此主机仓库: %v", err)
		}
		tt.Frame()

		if _, found := tt.Find("全部暂存 (2)"); found {
			t.Fatal("stale host A's 全部暂存 button must be hidden when scoped to empty host B")
		}
		if _, found := tt.Find("提交…"); found {
			t.Fatal("stale host A's commit dock must be hidden when scoped to empty host B")
		}
		if len(stageAllTargets) != 0 {
			t.Fatalf("unexpected StageAll calls: %+v", stageAllTargets)
		}
	})

	// Subcase B: Switching to host B (dev-linux, which has a same-name repo "grove")
	// calls Select(B), hides A's pane until B settles, then writes ONLY to B!
	t.Run("populated-host-selects-B-and-writes-only-to-B", func(t *testing.T) {
		s0 := makeFixtureState()
		sig := ui.NewSignalFunc(s0, nil)
		st := views.NewUIState(true)
		st.Tab.Set(views.TabHosts)

		var selectCalls []app.RepoKey
		var stageAllTargets []mobile.Target
		act := mobile.Actions{
			Select: func(k app.RepoKey) { selectCalls = append(selectCalls, k) },
			StageAll: func(tgt mobile.Target, _ bool) {
				stageAllTargets = append(stageAllTargets, tgt)
			},
		}

		tt := ui.NewTester(func() {
			views.Root(sig.Get, act, st, views.PlatformHooks{})
		}, 838, 945)
		tt.Frame()

		if err := tt.Click("主机 dev-linux"); err != nil {
			t.Fatalf("select dev-linux: %v", err)
		}
		tt.Frame()
		if err := tt.Click("查看此主机仓库"); err != nil {
			t.Fatalf("click 查看此主机仓库: %v", err)
		}
		tt.Frame()

		if len(selectCalls) != 1 || selectCalls[0].HostID != "lin-1" {
			t.Fatalf("expected Select for lin-1 (dev-linux), got %+v", selectCalls)
		}
		// Before dev-linux snapshot arrives, mac-1's stale changes MUST be hidden!
		if _, found := tt.Find("全部暂存 (2)"); found {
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

		if err := tt.Click("全部暂存 (1)"); err != nil {
			t.Fatalf("click dev-linux 全部暂存 (1): %v", err)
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

			if err := tt.Click("提交…"); err != nil {
				t.Fatalf("open commit sheet: %v", err)
			}
			tt.Frame()
			if err := tt.Click("提交说明"); err != nil {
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
			if err := tt.Click("仅提交到 MacBook Pro"); err != nil {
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
		if err := tt.Click("远端凭据"); err != nil {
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
		if err := tt.Click("提交凭据"); err != nil {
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
		if err := tt.Click("主机显示名称"); err != nil {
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
		if err := tt.Click("配对邀请串"); err != nil {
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

		// Test RepoSearch inline TextInput across typing + snapshot push
		st.Tab.Set(views.TabRepos)
		st.RepoSearchOpen.Set(true)
		tt.Frame()
		if err := tt.Click("搜索仓库关键词"); err != nil {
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

		if err := tt.Click("文件操作"); err != nil {
			t.Fatalf("open file menu: %v", err)
		}
		tt.Frame()
		if err := tt.Click("丢弃未暂存改动…"); err != nil {
			t.Fatalf("open discard confirm: %v", err)
		}
		tt.Frame()
		if err := tt.Click("确认丢弃 · MacBook Pro"); err != nil {
			t.Fatalf("click confirm discard: %v", err)
		}
		tt.Frame()
		if authCalls != 1 || pendingDone == nil {
			t.Fatalf("expected 1 biometric request, got %d", authCalls)
		}

		// User clicks Cancel before biometric resolves
		if err := tt.Click("取消"); err != nil {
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
		if err := tt.Click("确认丢弃 · MacBook Pro"); err != nil {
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
		if err := tt.Click("确认丢弃 · MacBook Pro"); err != nil {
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
		if err := tt.Click("确认移除 · MacBook Pro"); err != nil {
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
	if err := tt.Click("提交 " + c2.ShortHash + " " + c2.Subject); err != nil {
		t.Fatalf("click second commit: %v", err)
	}
	tt.Frame()
	if len(calls) != 1 || calls[0] != "Detail:"+c2.Hash {
		t.Fatalf("switching commit must call Detail directly without ShowFile, got %v", calls)
	}

	// 2. Returning from history file diff to same commit detail calls ONLY ShowFile(File{})!
	calls = nil
	if err := tt.Click("返回提交"); err != nil {
		t.Fatalf("click 返回提交: %v", err)
	}
	tt.Frame()
	if len(calls) != 1 || calls[0] != "ShowFile::" {
		t.Fatalf("back from history file diff must call ShowFile(File{}), got %v", calls)
	}

	// 3. Leaving TabHistory to TabChanges calls Detail(target, "") to restore CanWrite!
	calls = nil
	if err := tt.Click("改动"); err != nil {
		t.Fatalf("switch to TabChanges: %v", err)
	}
	tt.Frame()
	if len(calls) != 1 || calls[0] != "Detail:" {
		t.Fatalf("leaving TabHistory must call Detail(target, \"\"), got %v", calls)
	}
}

type fakeScanner struct {
	destroys *int
}

func (f *fakeScanner) Render() ui.Element { return ui.Box().Label("相机预览") }
func (f *fakeScanner) Destroy()           { *f.destroys++ }

func TestP2_6_CameraMutualExclusionDestroyAndStaleScanRejection(t *testing.T) {
	s0 := makeFixtureState()
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	st.Tab.Set(views.TabHosts)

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
	if err := tt.Click("扫码配对新电脑"); err != nil {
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
	st.Tab.Set(views.TabRepos)

	var selects []app.RepoKey
	var fetches []mobile.Target
	var pulls []mobile.Target
	act := mobile.Actions{
		Select: func(k app.RepoKey) { selects = append(selects, k) },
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
	if err := tt.Click("打开并获取远端状态 · Fetch"); err != nil {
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

	// 2. From B, open RepoActions for A and click Branches -> must NOT bind B's target!
	keyA := s0.Target.Key
	st.SheetRepoKey = keyA
	st.SheetHostID = keyA.HostID
	st.OpenSheet(views.SheetRepoActions, sB.Target)
	tt.Frame()
	if err := tt.Click("管理分支与工作树…"); err != nil {
		t.Fatalf("click manage branches for A: %v", err)
	}
	tt.Frame()
	if st.SheetOpen.Peek() {
		t.Fatal("Branches sheet must NOT open prematurely with stale target B")
	}
	// Publish A settled snapshot -> Branches sheet opens bound to A's real target!
	sA := s0
	sA.Target.Version = 42
	sig.Set(sA)
	tt.Frame()
	if !st.SheetOpen.Peek() || st.Sheet.Peek() != views.SheetBranches || st.CapturedTarget != sA.Target {
		t.Fatalf("expected SheetBranches bound to A, got open=%v sheet=%v target=%+v", st.SheetOpen.Peek(), st.Sheet.Peek(), st.CapturedTarget)
	}
	st.CloseSheet()
	tt.Frame()

	// 3. Open RepoActions for B (behind=2, clean) and click Pull FF -> opens SheetPullConfirm bound to B!
	st.SheetRepoKey = keyB
	st.SheetHostID = keyB.HostID
	st.OpenSheet(views.SheetRepoActions, sA.Target)
	tt.Frame()
	if err := tt.Click("打开并仅快进拉取 · Pull FF"); err != nil {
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
	if err := tt.Click("确认拉取 · dev-linux"); err != nil {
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
	if err := tt.Click("提交…"); err != nil {
		t.Fatalf("open commit on B: %v", err)
	}
	tt.Frame()
	if st.CommitAmend.Peek() || st.CommitPush.Peek() {
		t.Fatalf("Amend/Push leaked across worktrees: amend=%v push=%v", st.CommitAmend.Peek(), st.CommitPush.Peek())
	}

	// 2. Type "draft1" and submit; while in flight, edit draft to "new draft";
	// late Committed receipt for "draft1" MUST NOT wipe "new draft"!
	if err := tt.Click("提交说明"); err != nil {
		t.Fatalf("focus commit textarea: %v", err)
	}
	tt.Frame()
	tt.Type("draft1")
	tt.Frame()
	if err := tt.Click("仅提交到 MacBook Pro"); err != nil {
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
	if _, visible := tt.Find("提交 " + graph[1].ShortHash + " " + graph[1].Subject); visible {
		t.Fatal("commit #2 should be scrolled off-screen after 800dp scroll")
	}

	// Resize to Unfolded 838x945 -> scroll position MUST be preserved (commit #2 still off-screen!)
	tt.Resize(838, 945)
	tt.Frame()
	if st.GraphScroll.Y() < 200 {
		t.Fatalf("History scroll reset after resize to 838x945: Y=%v", st.GraphScroll.Y())
	}
	if _, visible := tt.Find("提交 " + graph[1].ShortHash + " " + graph[1].Subject); visible {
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

	if _, ok := tt.Find("全部暂存 (1)"); !ok {
		t.Fatal("partial-only state must expose 全部暂存 (1)")
	}
	if _, ok := tt.Find("全部取消 (1)"); !ok {
		t.Fatal("partial-only state must expose 全部取消 (1)")
	}
	if err := tt.Click("全部暂存 (1)"); err != nil {
		t.Fatalf("click 全部暂存 (1): %v", err)
	}
	if err := tt.Click("全部取消 (1)"); err != nil {
		t.Fatalf("click 全部取消 (1): %v", err)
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

		if err := tt.Click("提交…"); err != nil {
			t.Fatalf("open commit sheet: %v", err)
		}
		tt.Frame()
		if err := tt.Click("提交说明"); err != nil {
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
		dlg, ok := tt.Find("提交改动")
		if !ok {
			t.Fatal("commit dialog not found")
		}
		if dlg.Y+dlg.H > 617 {
			t.Fatalf("commit dialog overlaps IME keyboard: rect=%+v, want bottom <= 616", dlg)
		}
		// Scroll down inside the sheet so submit button is reachable even while IME is open.
		tt.Scroll(ui.Point{X: dlg.X + dlg.W/2, Y: dlg.Y + dlg.H/2}, 0, 400)
		tt.Frame()
		if err := tt.Click("仅提交到 MacBook Pro"); err != nil {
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
		if err := tt.Click("主机显示名称"); err != nil {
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
		invDlg, ok := tt.Find("核对电脑指纹")
		if !ok || invDlg.Y+invDlg.H > 597 {
			t.Fatalf("invitation dialog overlaps 320dp IME: rect=%+v (ok=%v), want bottom <= 596", invDlg, ok)
		}
		// Scroll inside invitation dialog to reach confirm button above IME
		tt.Scroll(ui.Point{X: invDlg.X + invDlg.W/2, Y: invDlg.Y + invDlg.H/2}, 0, 400)
		tt.Frame()
		if err := tt.Click("确认配对"); err != nil {
			t.Fatalf("click 确认配对 with IME open: %v", err)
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
		if err := tt.Click("远端凭据"); err != nil {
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
		askDlg, ok := tt.Find("远端凭据请求")
		if !ok || askDlg.Y+askDlg.H > 597 {
			t.Fatalf("AskPass dialog overlaps 320dp IME: rect=%+v (ok=%v)", askDlg, ok)
		}
		tt.Scroll(ui.Point{X: askDlg.X + askDlg.W/2, Y: askDlg.Y + askDlg.H/2}, 0, 300)
		tt.Frame()
		if err := tt.Click("提交凭据"); err != nil {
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
		if err := tt.Click("配对邀请串"); err != nil {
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

		// Repo inline search under repeated SetInsets (Root height shrinks while width stays 390)
		st.Tab.Set(views.TabRepos)
		st.RepoSearchOpen.Set(true)
		tt.Frame()
		if err := tt.Click("搜索仓库关键词"); err != nil {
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

func TestP1_5_HistoryExitViaHostDrawerSameRepoReselectAndDelayedDetailSnapshot(t *testing.T) {
	// Subtest A: Host drawer ("全部主机" & "管理与配对主机") from History detail clears Detail!
	t.Run("host-drawer-clears-history-detail", func(t *testing.T) {
		s0 := makeFixtureState()
		c0 := s0.Graph[0]
		s0.Commit = &c0
		s0.CanWrite = false
		sig := ui.NewSignalFunc(s0, nil)
		st := views.NewUIState(true)
		st.Tab.Set(views.TabHistory)

		var detailCalls []string
		act := mobile.Actions{
			Detail: func(_ mobile.Target, hash string) { detailCalls = append(detailCalls, hash) },
		}
		tt := ui.NewTester(func() {
			views.Root(sig.Get, act, st, views.PlatformHooks{})
		}, 838, 945)
		tt.Frame()

		if err := tt.Click("切换主机: MacBook Pro"); err != nil {
			t.Fatalf("open host switch sheet: %v", err)
		}
		tt.Frame()
		if err := tt.Click("全部主机"); err != nil {
			t.Fatalf("click 全部主机: %v", err)
		}
		tt.Frame()
		if st.Tab.Peek() != views.TabRepos {
			t.Fatalf("expected TabRepos, got %v", st.Tab.Peek())
		}
		if len(detailCalls) != 1 || detailCalls[0] != "" {
			t.Fatalf("host drawer 全部主机 must call Detail(target, \"\"), got %v", detailCalls)
		}

		// Also test "管理与配对主机" from History detail
		detailCalls = nil
		st.Tab.Set(views.TabHistory)
		tt.Frame()
		if err := tt.Click("切换主机: MacBook Pro"); err != nil {
			t.Fatalf("open host switch sheet 2: %v", err)
		}
		tt.Frame()
		if err := tt.Click("管理与配对主机"); err != nil {
			t.Fatalf("click 管理与配对主机: %v", err)
		}
		tt.Frame()
		if st.Tab.Peek() != views.TabHosts || len(detailCalls) != 1 || detailCalls[0] != "" {
			t.Fatalf("管理与配对主机 must clear Detail, tab=%v calls=%v", st.Tab.Peek(), detailCalls)
		}
	})

	// Subtest B: Compact 390x844 re-selecting current repo when Commit != nil clears Detail!
	t.Run("same-repo-reselect-clears-history-detail", func(t *testing.T) {
		s0 := makeFixtureState()
		c0 := s0.Graph[0]
		s0.Commit = &c0
		s0.CanWrite = false
		sig := ui.NewSignalFunc(s0, nil)
		st := views.NewUIState(true)
		st.Tab.Set(views.TabRepos)

		var detailCalls []string
		act := mobile.Actions{
			Detail: func(_ mobile.Target, hash string) { detailCalls = append(detailCalls, hash) },
		}
		tt := ui.NewTester(func() {
			views.Root(sig.Get, act, st, views.PlatformHooks{})
		}, 390, 844)
		tt.Frame()

		if err := tt.Click("grove feat/reconnect"); err != nil {
			t.Fatalf("reselect current repo: %v", err)
		}
		tt.Frame()
		if st.Tab.Peek() != views.TabChanges || len(detailCalls) != 1 || detailCalls[0] != "" {
			t.Fatalf("reselecting current repo must clear stale Detail: tab=%v calls=%v", st.Tab.Peek(), detailCalls)
		}
	})

	// Subtest C: Fast exit before async Detail snapshot arrives compensates with fresh Target.Version,
	// without loosening Target validation; re-entering History cancels stale exit intent!
	t.Run("fast-exit-compensates-on-fresh-snapshot-and-cancels-on-reenter", func(t *testing.T) {
		s0 := makeFixtureState()
		c0 := s0.Graph[0]
		sig := ui.NewSignalFunc(s0, nil)
		st := views.NewUIState(true)
		st.Tab.Set(views.TabHistory)

		type dcall struct {
			ver  uint64
			hash string
		}
		var calls []dcall
		act := mobile.Actions{
			Detail: func(tgt mobile.Target, hash string) {
				calls = append(calls, dcall{ver: tgt.Version, hash: hash})
			},
		}
		tt := ui.NewTester(func() {
			views.Root(sig.Get, act, st, views.PlatformHooks{})
		}, 838, 945)
		tt.Frame()

		// 1. Tap commit (calls Detail(v7, c0.Hash)), do NOT deliver controller snapshot yet!
		if err := tt.Click("提交 " + c0.ShortHash + " " + c0.Subject); err != nil {
			t.Fatalf("click commit: %v", err)
		}
		tt.Frame()
		// 2. Immediately tap "改动" before v8 arrives (first Detail(v7, "") would be rejected by controller as stale).
		if err := tt.Click("改动"); err != nil {
			t.Fatalf("fast click 改动: %v", err)
		}
		tt.Frame()

		// 3. Delayed controller snapshot v8 arrives with Commit=&c0, CanWrite=false.
		// UI MUST compensate by calling Detail(v8, "")!
		sLate := s0
		sLate.Target.Version = s0.Target.Version + 1
		sLate.Commit = &c0
		sLate.CanWrite = false
		sig.Set(sLate)
		tt.Frame()

		last := calls[len(calls)-1]
		if last.ver != sLate.Target.Version || last.hash != "" {
			t.Fatalf("expected compensating Detail(v%d, \"\"), got calls=%+v", sLate.Target.Version, calls)
		}

		// 4. Controller clears Commit and delivers v9 (CanWrite=true) -> exit intent settled.
		sCleared := s0
		sCleared.Target.Version = sLate.Target.Version + 1
		sCleared.Commit = nil
		sCleared.CanWrite = true
		sig.Set(sCleared)
		tt.Frame()

		// 5. Verify re-entering History cancels any pending exit intent!
		calls = nil
		st.Tab.Set(views.TabHistory)
		tt.Frame()
		if err := tt.Click("提交 " + c0.ShortHash + " " + c0.Subject); err != nil {
			t.Fatalf("click commit 2: %v", err)
		}
		tt.Frame()
		if err := tt.Click("改动"); err != nil {
			t.Fatalf("fast click 改动 2: %v", err)
		}
		tt.Frame()
		if err := tt.Click("历史"); err != nil {
			t.Fatalf("re-enter 历史: %v", err)
		}
		tt.Frame()
		beforeCount := len(calls)
		sLate2 := sCleared
		sLate2.Target.Version++
		sLate2.Commit = &c0
		sLate2.CanWrite = false
		sig.Set(sLate2)
		tt.Frame()
		if len(calls) != beforeCount {
			t.Fatalf("re-entering History must cancel stale exit intent, got extra calls: %+v", calls[beforeCount:])
		}
	})
}

func TestP2_10_FoldedOldDiffNeverHijacksHostsOrReposTabsAndWritableDiffShowsHost(t *testing.T) {
	s0 := makeFixtureState()
	s0.File = mobile.File{Path: "internal/remote/session.go"}
	s0.Diff = makeCodeDiff()
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	st.HostScope.Set("") // All Hosts
	st.Tab.Set(views.TabChanges)

	var stageCalls int
	var showFileCalls int
	act := mobile.Actions{
		Stage:    func(mobile.Target, string, bool) { stageCalls++ },
		ShowFile: func(mobile.Target, mobile.File, mobile.Options) { showFileCalls++ },
	}

	// Start Unfolded 838x945 viewing working-copy Diff in TabChanges, then switch to TabHosts and fold to 390x844!
	tt := ui.NewTester(func() {
		views.Root(sig.Get, act, st, views.PlatformHooks{})
	}, 838, 945)
	tt.Frame()

	if err := tt.Click("主机"); err != nil {
		t.Fatalf("switch to TabHosts: %v", err)
	}
	tt.Frame()
	tt.Resize(390, 844)
	tt.Frame()

	// Hosts tab MUST remain visible with bottom tab bar; old diff and "+ 暂存文件" MUST NOT hijack!
	if _, ok := tt.Find("扫码配对新电脑"); !ok {
		t.Fatal("folding on TabHosts hijacked Hosts screen with old diff")
	}
	if _, ok := tt.Find("底部导航栏"); !ok {
		t.Fatal("folding on TabHosts hid bottom tab bar")
	}
	if _, leaked := tt.Find("+ 暂存文件"); leaked {
		t.Fatal("old diff '+ 暂存文件' write button leaked onto TabHosts after fold")
	}
	if _, leaked := tt.Find("返回改动"); leaked {
		t.Fatal("old diff '返回改动' button leaked onto TabHosts after fold")
	}
	// System KeyBack on TabHosts must NOT close the cached TabChanges file
	tt.Key(0, ui.KeyBack)
	tt.Frame()
	if showFileCalls != 0 {
		t.Fatalf("KeyBack on TabHosts must not close cached TabChanges file, got %d ShowFile calls", showFileCalls)
	}

	// Switching to TabRepos at 390x844 must ALSO keep Repos tab & bottom bar intact!
	if err := tt.Click("仓库"); err != nil {
		t.Fatalf("switch to TabRepos: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("底部导航栏"); !ok {
		t.Fatal("TabRepos hid bottom tab bar due to cached File")
	}
	if _, leaked := tt.Find("+ 暂存文件"); leaked {
		t.Fatal("old diff write button leaked onto TabRepos")
	}

	// Switching back to TabChanges at 390x844 restores cached Diff WITH explicit owning host attribution!
	if err := tt.Click("改动"); err != nil {
		t.Fatalf("switch back to TabChanges: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("+ 暂存文件"); !ok {
		t.Fatal("returning to TabChanges should show cached working-copy Diff")
	}
	if _, ok := tt.Find("切换主机: MacBook Pro"); !ok {
		t.Fatal("writable Diff toolbar must display actual owning host MacBook Pro, never 全部主机")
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
	notice := "已提交 1234567890abcdef1234567890abcdef12345678"
	s1 := s0
	s1.Notice = notice
	s1.Error = "远端同步错误保留显示"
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

	// 3. Ordinary snapshot refresh still carrying the same old Notice MUST NOT re-show it (even on Hosts tab)!
	s2 := s1
	s2.Target.Version++
	st.Tab.Set(views.TabHosts)
	sig.Set(s2)
	tt.Frame()
	if _, ok := tt.Find(notice); ok {
		t.Fatal("ordinary snapshot refresh re-showed already-dismissed Notice")
	}

	// 4. LocalToast also appears briefly and auto-dismisses.
	st.LocalToast.Set("已复制远端路径")
	tt.Frame()
	if _, ok := tt.Find("已复制远端路径"); !ok {
		t.Fatal("LocalToast did not appear")
	}
	tt.Advance(views.ToastDuration + 200*time.Millisecond)
	tt.Frame()
	if _, ok := tt.Find("已复制远端路径"); ok {
		t.Fatal("LocalToast did not auto-dismiss after ToastDuration")
	}
}

func TestReposEmptyStatesByHostConnectivityAndFilter(t *testing.T) {
	// 1. Unpaired (0 hosts) -> "尚未配对任何电脑"
	t.Run("unpaired", func(t *testing.T) {
		sig := ui.NewSignalFunc(mobile.State{}, nil)
		st := views.NewUIState(true)
		st.Tab.Set(views.TabRepos)
		tt := ui.NewTester(func() {
			views.Root(sig.Get, mobile.Actions{}, st, views.PlatformHooks{})
		}, 390, 844)
		tt.Frame()
		if _, ok := tt.Find("尚未配对任何电脑"); !ok {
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
		st.Tab.Set(views.TabRepos)

		var reconnected []string
		act := mobile.Actions{
			Reconnect: func(id string) { reconnected = append(reconnected, id) },
		}
		tt := ui.NewTester(func() {
			views.Root(sig.Get, act, st, views.PlatformHooks{})
		}, 390, 916)
		tt.Frame()

		if _, wrong := tt.Find("没有匹配的仓库"); wrong {
			t.Fatal("offline cold start must not show filter-mismatch '没有匹配的仓库'")
		}
		if _, ok := tt.Find("已配对主机暂未连接"); !ok {
			t.Fatal("expected offline host hint '已配对主机暂未连接'")
		}
		if err := tt.Click("重新连接"); err != nil {
			t.Fatalf("click 重新连接: %v", err)
		}
		tt.Frame()
		if len(reconnected) != 1 || reconnected[0] != "mac-1" {
			t.Fatalf("expected Reconnect(mac-1), got %v", reconnected)
		}
		if err := tt.Click("前往主机查看"); err != nil {
			t.Fatalf("click 前往主机查看: %v", err)
		}
		tt.Frame()
		if st.Tab.Peek() != views.TabHosts {
			t.Fatalf("expected switch to TabHosts, got %v", st.Tab.Peek())
		}

		// Scoped offline host shows specific host name
		st.Tab.Set(views.TabRepos)
		st.HostScope.Set("mac-1")
		tt.Frame()
		if _, ok := tt.Find("MacBook Pro 暂未连接"); !ok {
			t.Fatal("expected scoped offline host title 'MacBook Pro 暂未连接'")
		}
	})

	// 3. Online host with 0 discovered repos -> "未发现共享仓库"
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
		st.Tab.Set(views.TabRepos)
		tt := ui.NewTester(func() {
			views.Root(sig.Get, mobile.Actions{}, st, views.PlatformHooks{})
		}, 390, 844)
		tt.Frame()

		if _, wrong := tt.Find("没有匹配的仓库"); wrong {
			t.Fatal("online host with 0 repos must not show filter-mismatch '没有匹配的仓库'")
		}
		if _, ok := tt.Find("未发现共享仓库"); !ok {
			t.Fatal("expected '未发现共享仓库' for online host with 0 repos")
		}
	})

	// 4. Repos exist, but search/filter excludes all -> "没有匹配的仓库"
	t.Run("filter-or-search-no-match", func(t *testing.T) {
		s0 := makeFixtureState()
		sig := ui.NewSignalFunc(s0, nil)
		st := views.NewUIState(true)
		st.Tab.Set(views.TabRepos)
		st.RepoSearchOpen.Set(true)
		st.RepoSearch.Set("no-such-repo-xyz")
		tt := ui.NewTester(func() {
			views.Root(sig.Get, mobile.Actions{}, st, views.PlatformHooks{})
		}, 390, 844)
		tt.Frame()

		if _, ok := tt.Find("没有匹配的仓库"); !ok {
			t.Fatal("expected '没有匹配的仓库' when repos exist but search matches none")
		}
	})
}
