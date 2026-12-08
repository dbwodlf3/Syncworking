// Package hostload samples aggregate CPU and available physical memory for
// workers that advertise resources to a shared project.
package hostload

import "time"

type Snapshot struct {
	SampledAt          time.Time `json:"sampled_at"`
	CPUIdlePercent     *int      `json:"cpu_idle_percent,omitempty"`
	AvailableMemoryMiB *uint64   `json:"available_memory_mib,omitempty"`
}

type Minimums struct {
	CPUIdlePercent     int    `json:"cpu_idle_percent,omitempty" jsonschema:"Minimum measured idle CPU percentage from 0 to 100."`
	AvailableMemoryMiB uint64 `json:"available_memory_mib,omitempty" jsonschema:"Minimum measured available physical memory in MiB."`
}

func (n *Minimums) Valid() bool {
	return n == nil || (n.CPUIdlePercent >= 0 && n.CPUIdlePercent <= 100)
}

func (r *Snapshot) Meets(need *Minimums, now time.Time, maxAge time.Duration) bool {
	if need == nil || *need == (Minimums{}) {
		return true
	}
	if r == nil || r.SampledAt.Before(now.Add(-maxAge)) || r.SampledAt.After(now.Add(maxAge)) {
		return false
	}
	cpuOK := need.CPUIdlePercent == 0 || (r.CPUIdlePercent != nil && *r.CPUIdlePercent >= need.CPUIdlePercent && *r.CPUIdlePercent <= 100)
	memoryOK := need.AvailableMemoryMiB == 0 || (r.AvailableMemoryMiB != nil && *r.AvailableMemoryMiB >= need.AvailableMemoryMiB)
	return cpuOK && memoryOK
}

type cpuTimes struct{ idle, total uint64 }

type Sampler struct {
	at       time.Time
	previous cpuTimes
	snapshot *Snapshot
}

// Read is called by the receiver's single scheduling loop. The first interval
// has no CPU percentage. Missing measurements stay unknown, including on
// platforms without a sampler.
func (s *Sampler) Read(now time.Time) *Snapshot {
	if !s.at.IsZero() && now.Sub(s.at) < 5*time.Second {
		return s.snapshot
	}
	cpu, memory := readHost()
	snapshot := &Snapshot{SampledAt: now.UTC(), AvailableMemoryMiB: memory, CPUIdlePercent: idlePercent(s.previous, cpu)}
	if snapshot.CPUIdlePercent == nil && memory == nil {
		snapshot = nil
	}
	s.previous, s.at, s.snapshot = cpu, now, snapshot
	return snapshot
}

func idlePercent(before, after cpuTimes) *int {
	if before.total == 0 || after.total <= before.total || after.idle < before.idle {
		return nil
	}
	idle, total := after.idle-before.idle, after.total-before.total
	if idle > total {
		return nil
	}
	pct := int(float64(idle)*100/float64(total) + 0.5)
	return &pct
}
