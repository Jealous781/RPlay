package webrtc

import "testing"

func TestClientCongestionEstimator(t *testing.T) {
	t.Run("disabled estimator is a no-op", func(t *testing.T) {
		e := newClientCongestionEstimator(false)
		e.ObserveRTCPLoss(64)
		loss, changed := e.Step(10)
		if loss != 0 || changed {
			t.Fatalf("got loss=%v changed=%v, want 0, false", loss, changed)
		}
	})

	t.Run("ignores single mild blip then ramps on sustained loss and decays", func(t *testing.T) {
		e := newClientCongestionEstimator(true)

		// Single mild ~2% loss does not trigger yet (needs 2 consecutive ticks or >=4% burst).
		e.ObserveRTCPLoss(5) // 5/256 ~= 1.95%
		if loss, changed := e.Step(12); loss != 0 || changed {
			t.Fatalf("single mild sample triggered early: loss=%v changed=%v", loss, changed)
		}

		// Second consecutive loss triggers adaptive congestion reporting.
		e.ObserveRTCPLoss(8) // 8/256 ~= 3.125%
		loss, changed := e.Step(12)
		if !changed || loss < congestionMinReport {
			t.Fatalf("expected ramp on second congested sample, got loss=%v changed=%v", loss, changed)
		}

		// Clean intervals decay smoothly back to zero.
		for i := 0; i < 10; i++ {
			loss, _ = e.Step(12)
		}
		if loss != 0 {
			t.Fatalf("expected decay to 0 after clean windows, got %v", loss)
		}
	})

	t.Run("reacts to REMB deficit and HEVC DataChannel drops", func(t *testing.T) {
		e := newClientCongestionEstimator(true)
		e.ObserveREMB(5_000_000) // 5 Mbps while console sends 15 Mbps (67% deficit)
		loss, changed := e.Step(15)
		if !changed || loss < 0.05 {
			t.Fatalf("expected immediate ramp on severe REMB deficit, got loss=%v changed=%v", loss, changed)
		}

		e.ResetWindow()
		for i := 0; i < 9; i++ {
			e.ObserveDCFrame(true, 0)
		}
		e.ObserveDCFrame(false, videoDCMaxBuffered+1) // 10% drop rate
		loss, changed = e.Step(10)
		if !changed || loss < 0.05 {
			t.Fatalf("expected ramp on 10%% DC drop, got loss=%v changed=%v", loss, changed)
		}
	})
}
