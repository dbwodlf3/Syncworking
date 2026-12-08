package hostload

import "testing"

func TestIdlePercentNeedsTwoValidCounters(t *testing.T) {
	before := cpuTimes{idle: 60, total: 100}
	for _, tc := range []struct {
		after cpuTimes
		want  int // negative means unknown
	}{{cpuTimes{80, 140}, 50}, {cpuTimes{60, 200}, 0}, {cpuTimes{100, 140}, 100},
		{cpuTimes{70, 100}, -1}, {cpuTimes{59, 110}, -1}, {cpuTimes{85, 110}, -1}} {
		got := idlePercent(before, tc.after)
		if tc.want < 0 && got != nil || tc.want >= 0 && (got == nil || *got != tc.want) {
			t.Fatalf("counters %+v => %+v: got %v, want %d", before, tc.after, got, tc.want)
		}
	}
	if idlePercent(cpuTimes{}, before) != nil {
		t.Fatal("reported CPU load without a baseline")
	}
}
