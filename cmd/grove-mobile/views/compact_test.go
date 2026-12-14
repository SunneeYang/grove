package views_test

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"

	"grove/cmd/grove-mobile/views"
	"grove/internal/core/diff"
	"grove/internal/mobile"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestMobileJPEGOrientation(t *testing.T) {
	repo := t.TempDir()
	service := diff.NewService(nil, nil, nil)
	colors := color.Palette{color.RGBA{R: 255, A: 255}, color.RGBA{G: 255, A: 255}, color.RGBA{B: 255, A: 255}, color.White}
	img := image.NewRGBA(image.Rect(0, 0, 2000, 1000))
	for i, c := range colors {
		x, y := i%2*1000, i/2*500
		draw.Draw(img, image.Rect(x, y, x+1000, y+500), image.NewUniform(c), image.Point{}, draw.Src)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name          string
		orientation   byte
		full, compact image.Point
		quadrants     [4]int
	}{
		{"portrait", 6, image.Pt(1000, 2000), image.Pt(640, 1280), [4]int{2, 0, 3, 1}},
		{"mirrored", 2, image.Pt(2000, 1000), image.Pt(1280, 640), [4]int{1, 0, 3, 2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Insert an APP1 segment containing one big-endian TIFF orientation entry.
			data := []byte{
				0xff, 0xd8, 0xff, 0xe1, 0, 34, 'E', 'x', 'i', 'f', 0, 0,
				'M', 'M', 0, 42, 0, 0, 0, 8, 0, 1,
				1, 0x12, 0, 3, 0, 0, 0, 1, 0, tc.orientation, 0, 0, 0, 0, 0, 0,
			}
			data = append(data, buf.Bytes()[2:]...)
			if err := os.WriteFile(filepath.Join(repo, "photo.jpg"), data, 0o644); err != nil {
				t.Fatal(err)
			}
			for _, maxDim := range []int{0, 1280} {
				got, err := service.GetFileDiff(t.Context(), repo, "photo.jpg", diff.DiffOptions{
					KnownStatus: "?", MaxImageDim: maxDim, SkipPixelDiff: true,
				})
				if err != nil {
					t.Fatal(err)
				}
				if got.Image == nil || got.Image.New == nil {
					t.Fatalf("MaxImageDim=%d: missing image", maxDim)
				}
				bitmap, ok := views.DecodeMobileImage(got.Image.New).(*ui.Bitmap)
				if !ok {
					t.Fatalf("MaxImageDim=%d: expected bitmap", maxDim)
				}
				want := tc.full
				if maxDim != 0 {
					want = tc.compact
				}
				if size := image.Pt(bitmap.Size()); size != want {
					t.Fatalf("MaxImageDim=%d: decoded size %v, want %v", maxDim, size, want)
				}
				tt := ui.NewTester(func() {
					ui.Image(bitmap).Fit(ui.FillBox).Style(s.Width(80), s.Height(80))
				}, 80, 80)
				tt.Frame()
				render := tt.Image()
				for i, index := range tc.quadrants {
					c := render.RGBAAt(20+i%2*40, 20+i/2*40)
					if colors.Index(c) != index {
						t.Errorf("MaxImageDim=%d: quadrant %d = %v, want %v", maxDim, i, c, colors[index])
					}
				}
			}
		})
	}
}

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

	for _, label := range []string{"Changes Only", "Table options"} {
		r, ok := tt.Find(label)
		if !ok || r.X < 0 || r.X+r.W > 390 || r.H < views.MinTouchTarget {
			t.Fatalf("table action %q outside phone viewport or too short: %+v", label, r)
		}
	}
	if !st.TableChangedOnly.Peek() {
		t.Fatal("expected TableChangedOnly to default to true")
	}

	// Tapping "Changes Only" off when AllTableRows==false triggers ShowFile with AllTableRows=true.
	if err := tt.Click("Changes Only"); err != nil {
		t.Fatalf("click Changes Only off: %v", err)
	}
	tt.Frame()
	if st.TableChangedOnly.Peek() {
		t.Fatal("expected TableChangedOnly=false after toggling off")
	}
	if len(calls) != 1 || !calls[0].AllTableRows {
		t.Fatalf("expected 1 ShowFile call with AllTableRows=true, got %+v", calls)
	}

	// Tapping "Changes Only" back on filters in memory and does NOT re-call ShowFile.
	if err := tt.Click("Changes Only"); err != nil {
		t.Fatalf("click Changes Only back on: %v", err)
	}
	tt.Frame()
	if !st.TableChangedOnly.Peek() {
		t.Fatal("expected TableChangedOnly=true after toggling back on")
	}
	if len(calls) != 1 {
		t.Fatalf("toggling Changes Only back on must not re-call ShowFile, got %d calls", len(calls))
	}

	// Tapping "Changes Only" off again when AllTableRows is already true does NOT re-call ShowFile.
	if err := tt.Click("Changes Only"); err != nil {
		t.Fatalf("click Changes Only off again: %v", err)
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
	if err := tt.Click("View diff config/hosts.csv"); err != nil {
		t.Fatalf("click hosts.csv: %v", err)
	}
	tt.Frame()
	if len(calls) != 1 || calls[0].AllTableRows {
		t.Fatalf("default open must pass AllTableRows=false, got %+v", calls)
	}

	// Persisted TableChangedOnly=false requests AllTableRows=true immediately.
	st.TableChangedOnly.Set(false)
	tt.Frame()
	if err := tt.Click("View diff config/hosts.csv"); err != nil {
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
	if err := tt.Click("Toggle staged view"); err != nil {
		t.Fatalf("click Toggle staged view: %v", err)
	}
	tt.Frame()
	if len(calls) != 1 || calls[0].file.Path != "internal/remote/client.go" || !calls[0].opts.Force {
		t.Fatalf("same-file staged switch should preserve Force=true, got %+v", calls)
	}

	// Navigating to the next file resets Force=false while preserving other options.
	if err := tt.Click("Next file"); err != nil {
		t.Fatalf("click Next file: %v", err)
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

	if err := tt2.Click("View diff assets/icon/grove.png"); err != nil {
		t.Fatalf("click grove.png: %v", err)
	}
	tt2.Frame()
	if len(listCalls) != 1 || listCalls[0].file.Path != "assets/icon/grove.png" || listCalls[0].opts.Force {
		t.Fatalf("selecting another file from changes list must reset Force=false, got %+v", listCalls)
	}
}
