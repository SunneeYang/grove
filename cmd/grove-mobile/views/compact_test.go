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
