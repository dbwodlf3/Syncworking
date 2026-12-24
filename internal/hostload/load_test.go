package hostload

import (
	"slices"
	"testing"
	"time"
)

func snapshot(cpus, idle int, available, total uint64) *Snapshot {
	return &Snapshot{LogicalCPUs: cpus, CPUIdlePercent: &idle, AvailableMemoryMiB: &available, TotalMemoryMiB: total}
}

func TestSamplerAveragesTheLastMinute(t *testing.T) {
	var cpu cpuTimes
	free := uint64(2048)
	s := Sampler{host: func() (cpuTimes, memory) { return cpu, memory{free, 8192} }}
	now := time.Now()
	advance := func(interval time.Duration, idlePercent uint64) {
		now = now.Add(interval)
		ticks := uint64(interval / time.Second * 100)
		cpu.total += ticks
		cpu.idle += ticks * idlePercent / 100
	}
	cpu = cpuTimes{idle: 1000, total: 2000}
	if first := s.Read(now); first == nil || first.CPUIdlePercent != nil || *first.AvailableMemoryMiB != 2048 || first.TotalMemoryMiB != 8192 || first.LogicalCPUs == 0 {
		t.Fatalf("first sample: %+v", first)
	}
	// An old idle hour must not hide that the PC is busy now.
	advance(time.Hour, 100)
	s.Read(now)
	for range 11 {
		advance(5*time.Second, 0)
		s.Read(now)
	}
	advance(5*time.Second, 60)
	if got := s.Read(now); *got.CPUIdlePercent != 60 {
		t.Fatalf("last interval: %d%% idle", *got.CPUIdlePercent)
	}
	if got := s.Recent(now); *got.CPUIdlePercent != 5 || *got.AvailableMemoryMiB != 2048 {
		t.Fatalf("last minute: %d%% idle", *got.CPUIdlePercent)
	}
	advance(time.Second, 0)
	free = 1024
	if got := s.Read(now); *got.CPUIdlePercent != 60 || *got.AvailableMemoryMiB != 2048 {
		t.Fatalf("measured again after a second: %d%% idle, %d MiB free", *got.CPUIdlePercent, *got.AvailableMemoryMiB)
	}
	if got := s.Recent(now); *got.CPUIdlePercent != 5 || *got.AvailableMemoryMiB != 1024 {
		t.Fatalf("a second later: %d%% idle, %d MiB free", *got.CPUIdlePercent, *got.AvailableMemoryMiB)
	}
}

func TestShortage(t *testing.T) {
	for _, tc := range []struct {
		load *Snapshot
		want []string
	}{
		{nil, nil},
		{&Snapshot{}, nil},
		{snapshot(8, 50, 1500, 8<<10), []string{"memory"}},
		{snapshot(8, 50, 1600, 8<<10), nil},
		{snapshot(16, 50, 2400, 16<<10), []string{"memory"}},
		{snapshot(24, 50, 5<<10, 64<<10), nil},
		{snapshot(24, 9, 3<<10, 64<<10), []string{"cpu", "memory"}},
		{snapshot(24, 10, 32<<10, 0), nil},
		{snapshot(8, 24, 32<<10, 0), []string{"cpu"}},
		{snapshot(8, 25, 32<<10, 0), nil},
		{snapshot(2, 60, 32<<10, 0), nil},
		{snapshot(2, 40, 32<<10, 0), []string{"cpu"}},
		{snapshot(0, 40, 32<<10, 0), nil},
	} {
		if got := tc.load.Short(); got == nil || !slices.Equal(got, tc.want) {
			t.Errorf("%+v is short of %q, want %q", tc.load, got, tc.want)
		}
	}
}

func TestCompareRoomForWork(t *testing.T) {
	// From the least to the most room. One idle PC with little memory is a worse
	// choice than a busier one with enough.
	order := []*Snapshot{snapshot(32, 100, 512, 32<<10), nil, snapshot(8, 90, 6<<10, 16<<10), snapshot(24, 60, 8<<10, 32<<10), snapshot(24, 60, 9<<10, 64<<10)}
	for i, a := range order {
		for j, b := range order {
			if got := a.Compare(b); got < 0 != (i < j) || got > 0 != (i > j) {
				t.Errorf("compare %d with %d: %d", i, j, got)
			}
		}
	}
}
