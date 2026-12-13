package views

import (
	"math"
	"testing"

	"grove/internal/app"
	"grove/internal/core/model"
	"grove/internal/mobile"

	"github.com/egoist/mygo/ui"
)

func TestMobileGraphMetrics_UniformPitchAcrossMixedLaneRows(t *testing.T) {
	mixed := []model.CommitItem{
		{Hash: "694afe2000000001", ShortHash: "694afe2", Subject: "Merge A", Graph: &model.CommitGraphRow{Lane: 1, ActiveLanes: 5, IsMerge: true}},
		{Hash: "0bdbdb8000000002", ShortHash: "0bdbdb8", Subject: "Merge B", Graph: &model.CommitGraphRow{Lane: 1, ActiveLanes: 6, IsMerge: true}},
	}

	// Compact: graphW caps at 64, so 6 lanes must compress pitch uniformly to 48/5 = 9.6 for all rows.
	w, pitch := mobileGraphMetrics(mixed, false)
	if w != 64 || math.Abs(float64(pitch-9.6)) > 1e-4 {
		t.Fatalf("compact mixed 5/6 lanes: got (w=%v, pitch=%v), want (64, 9.6)", w, pitch)
	}

	// Unfolded: graphW caps at 42, so 6 lanes hits the 6dp pitch floor uniformly.
	w, pitch = mobileGraphMetrics(mixed, true)
	if w != 42 || pitch != 6 {
		t.Fatalf("unfolded mixed 5/6 lanes: got (w=%v, pitch=%v), want (42, 6)", w, pitch)
	}

	// Smoke-render the mixed-lane graph through the real view in both layouts.
	state := mobile.State{
		Target: mobile.Target{Key: app.RepoKey{HostID: "h1", Path: "/repo/grove"}, Branch: "main"},
		Graph:  mixed,
	}
	sig := ui.NewSignalFunc(state, nil)
	for _, size := range [][2]float32{{390, 844}, {838, 945}} {
		st := NewUIState(true)
		st.Tab.Set(TabHistory)
		tt := ui.NewTester(func() {
			Root(sig.Get, mobile.Actions{}, st, PlatformHooks{})
		}, size[0], size[1])
		tt.Frame()
		if _, ok := tt.Find("Merge A"); !ok {
			t.Fatalf("viewport %v: missing Merge A row", size)
		}
		if _, ok := tt.Find("Merge B"); !ok {
			t.Fatalf("viewport %v: missing Merge B row", size)
		}
	}
}
