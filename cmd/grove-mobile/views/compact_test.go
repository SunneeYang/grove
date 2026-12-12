package views_test

import (
	"testing"

	"grove/cmd/grove-mobile/views"
	"grove/internal/mobile"

	"github.com/egoist/mygo/ui"
)

func TestTableChangedOnlyToggleFetchesAllRowsOnDemand(t *testing.T) {
	s0 := makeFixtureState()
	s0.File = mobile.File{Path: "config/hosts.csv"}
	s0.Diff = makeTableDiff()
	s0.Options = mobile.Options{} // AllTableRows=false (compact)
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	st.Tab.Set(views.TabChanges)

	var calls []mobile.Options
	act := mobile.Actions{
		ShowFile: func(_ mobile.Target, _ mobile.File, opts mobile.Options) {
			calls = append(calls, opts)
			next := sig.Peek()
			next.Options = opts
			sig.Set(next)
		},
	}

	tt := ui.NewTester(func() {
		views.Root(sig.Get, act, st, views.PlatformHooks{})
	}, 390, 844)
	tt.Frame()

	if !st.TableChangedOnly.Peek() {
		t.Fatal("expected TableChangedOnly to default to true")
	}

	// Tapping "仅看变化" off when AllTableRows==false triggers ShowFile with AllTableRows=true.
	if err := tt.Click("仅看变化"); err != nil {
		t.Fatalf("click 仅看变化 off: %v", err)
	}
	tt.Frame()
	if st.TableChangedOnly.Peek() {
		t.Fatal("expected TableChangedOnly=false after toggling off")
	}
	if len(calls) != 1 || !calls[0].AllTableRows {
		t.Fatalf("expected 1 ShowFile call with AllTableRows=true, got %+v", calls)
	}

	// Tapping "仅看变化" back on filters in memory and does NOT re-call ShowFile.
	if err := tt.Click("仅看变化"); err != nil {
		t.Fatalf("click 仅看变化 back on: %v", err)
	}
	tt.Frame()
	if !st.TableChangedOnly.Peek() {
		t.Fatal("expected TableChangedOnly=true after toggling back on")
	}
	if len(calls) != 1 {
		t.Fatalf("toggling 仅看变化 back on must not re-call ShowFile, got %d calls", len(calls))
	}

	// Tapping "仅看变化" off again when AllTableRows is already true does NOT re-call ShowFile.
	if err := tt.Click("仅看变化"); err != nil {
		t.Fatalf("click 仅看变化 off again: %v", err)
	}
	tt.Frame()
	if len(calls) != 1 {
		t.Fatalf("re-toggling off with AllTableRows=true must not re-call ShowFile, got %d calls", len(calls))
	}
}

func TestOpenFileHonorsPersistedTableChangedOnly(t *testing.T) {
	s0 := makeFixtureState()
	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	st.Tab.Set(views.TabChanges)

	var calls []mobile.Options
	act := mobile.Actions{
		ShowFile: func(_ mobile.Target, _ mobile.File, opts mobile.Options) {
			calls = append(calls, opts)
		},
	}

	tt := ui.NewTester(func() {
		views.Root(sig.Get, act, st, views.PlatformHooks{})
	}, 390, 844)
	tt.Frame()

	// Default TableChangedOnly=true keeps AllTableRows=false.
	if err := tt.Click("查看差异 config/hosts.csv"); err != nil {
		t.Fatalf("click hosts.csv: %v", err)
	}
	tt.Frame()
	if len(calls) != 1 || calls[0].AllTableRows {
		t.Fatalf("default open must pass AllTableRows=false, got %+v", calls)
	}

	// Persisted TableChangedOnly=false requests AllTableRows=true immediately.
	st.TableChangedOnly.Set(false)
	tt.Frame()
	if err := tt.Click("查看差异 config/hosts.csv"); err != nil {
		t.Fatalf("click hosts.csv with TableChangedOnly=false: %v", err)
	}
	tt.Frame()
	if len(calls) != 2 || !calls[1].AllTableRows {
		t.Fatalf("open with TableChangedOnly=false must pass AllTableRows=true, got %+v", calls)
	}
}

func TestForceResetsWhenNavigatingToAnotherFileAndStaysOnSameFile(t *testing.T) {
	type showCall struct {
		file mobile.File
		opts mobile.Options
	}

	// 1. Same-file staged/unstaged switch keeps Force=true; next/prev file navigation resets Force=false.
	s0 := makeFixtureState()
	s0.File = mobile.File{Path: "internal/remote/client.go", Staged: false}
	s0.Diff = makeCodeDiff()
	s0.Diff.Path = "internal/remote/client.go"
	s0.Options = mobile.Options{Force: true, IgnoreWhitespace: true}

	sig := ui.NewSignalFunc(s0, nil)
	st := views.NewUIState(true)
	st.Tab.Set(views.TabChanges)

	var calls []showCall
	act := mobile.Actions{
		ShowFile: func(_ mobile.Target, f mobile.File, opts mobile.Options) {
			calls = append(calls, showCall{file: f, opts: opts})
			next := sig.Peek()
			next.File = f
			next.Options = opts
			sig.Set(next)
		},
	}

	tt := ui.NewTester(func() {
		views.Root(sig.Get, act, st, views.PlatformHooks{})
	}, 390, 844)
	tt.Frame()

	// Switching staged/unstaged on the same path preserves Force=true.
	if err := tt.Click("切换暂存视图"); err != nil {
		t.Fatalf("click 切换暂存视图: %v", err)
	}
	tt.Frame()
	if len(calls) != 1 || calls[0].file.Path != "internal/remote/client.go" || !calls[0].opts.Force {
		t.Fatalf("same-file staged switch should preserve Force=true, got %+v", calls)
	}

	// Navigating to the next file resets Force=false while preserving other options.
	if err := tt.Click("下一个文件"); err != nil {
		t.Fatalf("click 下一个文件: %v", err)
	}
	tt.Frame()
	if len(calls) != 2 || calls[1].file.Path != "internal/remote/session.go" || calls[1].opts.Force || !calls[1].opts.IgnoreWhitespace {
		t.Fatalf("next file should reset Force=false and keep IgnoreWhitespace=true, got %+v", calls)
	}

	// 2. Clicking a different file in the changes list while Force=true resets Force=false.
	s1 := makeFixtureState()
	s1.File = mobile.File{} // closed previous forced file, Options.Force still true
	s1.Options = mobile.Options{Force: true}
	sig2 := ui.NewSignalFunc(s1, nil)
	st2 := views.NewUIState(true)
	st2.Tab.Set(views.TabChanges)

	var listCalls []showCall
	act2 := mobile.Actions{
		ShowFile: func(_ mobile.Target, f mobile.File, opts mobile.Options) {
			listCalls = append(listCalls, showCall{file: f, opts: opts})
		},
	}
	tt2 := ui.NewTester(func() {
		views.Root(sig2.Get, act2, st2, views.PlatformHooks{})
	}, 390, 844)
	tt2.Frame()

	if err := tt2.Click("查看差异 assets/icon/grove.png"); err != nil {
		t.Fatalf("click grove.png: %v", err)
	}
	tt2.Frame()
	if len(listCalls) != 1 || listCalls[0].file.Path != "assets/icon/grove.png" || listCalls[0].opts.Force {
		t.Fatalf("selecting another file from changes list must reset Force=false, got %+v", listCalls)
	}
}
