// Package hostload samples aggregate CPU and available memory for workers that
// advertise resources to a shared project.
package hostload

import (
	"cmp"
	"slices"
	"sync"
	"time"
)

type Snapshot struct {
	SampledAt          time.Time `json:"sampled_at"`
	CPUIdlePercent     *int      `json:"cpu_idle_percent,omitempty"`
	AvailableMemoryMiB *uint64   `json:"available_memory_mib,omitempty"`
	LogicalCPUs        int       `json:"logical_cpus,omitempty"`
	TotalMemoryMiB     uint64    `json:"total_memory_mib,omitempty"`
}

type Minimums struct {
	CPUIdlePercent     int    `json:"cpu_idle_percent,omitempty" jsonschema:"Minimum measured idle CPU percentage from 0 to 100."`
	AvailableMemoryMiB uint64 `json:"available_memory_mib,omitempty" jsonschema:"Minimum measured available memory in MiB."`
}

func (n *Minimums) Valid() bool {
	return n == nil || (n.CPUIdlePercent >= 0 && n.CPUIdlePercent <= 100)
}

// Meets compares the sample with the time of the offer that carries it. Both
// come from the clock of the measured PC.
func (r *Snapshot) Meets(need *Minimums, offered time.Time, maxAge time.Duration) bool {
	if need == nil || *need == (Minimums{}) {
		return true
	}
	if r == nil || r.SampledAt.Before(offered.Add(-maxAge)) || r.SampledAt.After(offered.Add(maxAge)) {
		return false
	}
	cpuOK := need.CPUIdlePercent == 0 || (r.CPUIdlePercent != nil && *r.CPUIdlePercent >= need.CPUIdlePercent && *r.CPUIdlePercent <= 100)
	memoryOK := need.AvailableMemoryMiB == 0 || (r.AvailableMemoryMiB != nil && *r.AvailableMemoryMiB >= need.AvailableMemoryMiB)
	return cpuOK && memoryOK
}

// Short names what the PC is running out of: "cpu", "memory" or both. Unknown
// measurements are no shortage.
func (r *Snapshot) Short() []string {
	short := []string{}
	if r == nil {
		return short
	}
	// Two logical CPUs are too few for a build, but a small PC has no more.
	if r.CPUIdlePercent != nil && (*r.CPUIdlePercent < 10 || r.FreeCPUs() < min(2, float64(r.LogicalCPUs)/2)) {
		short = append(short, "cpu")
	}
	// 15 % of the memory, but 1.5 GiB on a small PC and 4 on a large one.
	if r.AvailableMemoryMiB != nil && r.TotalMemoryMiB != 0 && *r.AvailableMemoryMiB < min(max(r.TotalMemoryMiB*15/100, 1536), 4<<10) {
		short = append(short, "memory")
	}
	return short
}

// FreeCPUs is the idle share of all logical CPUs, or zero when unknown.
func (r *Snapshot) FreeCPUs() float64 {
	if r == nil || r.CPUIdlePercent == nil {
		return 0
	}
	return float64(r.LogicalCPUs**r.CPUIdlePercent) / 100
}

// Compare orders PCs by what they can take on: a positive result means that r
// has more to spare than other. PCs without measurements come after those with
// room, and before those that are short of something.
func (r *Snapshot) Compare(other *Snapshot) int {
	free := func(s *Snapshot) uint64 {
		if s == nil || s.AvailableMemoryMiB == nil {
			return 0
		}
		return *s.AvailableMemoryMiB
	}
	return cmp.Or(
		cmp.Compare(len(other.Short()), len(r.Short())),
		cmp.Compare(r.FreeCPUs(), other.FreeCPUs()),
		cmp.Compare(free(r), free(other)),
	)
}

type cpuTimes struct{ idle, total uint64 }

// memory is in MiB. The total is zero when it cannot be measured.
type memory struct{ available, total uint64 }

type reading struct {
	at time.Time
	cpuTimes
}

const (
	sampleInterval = 5 * time.Second
	recentTime     = time.Minute
)

// Sampler measures the CPU load at most every five seconds, whoever asks.
type Sampler struct {
	mu       sync.Mutex
	recent   []reading // The last minute, the oldest first.
	snapshot *Snapshot
	host     func() (cpuTimes, memory) // For tests. readHost when nil.
}

// Read returns the load since the previous sample. The first interval has no
// CPU percentage. Missing measurements stay unknown, including on platforms
// without a sampler.
func (s *Sampler) Read(now time.Time) *Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.read(now)
}

// Recent returns the average CPU load of the last minute with the current
// memory. A short burst says little about the room for a long job.
func (s *Sampler) Recent(now time.Time) *Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	latest := s.read(now)
	if latest == nil {
		return nil
	}
	average := *latest
	average.CPUIdlePercent = idlePercent(s.recent[0].cpuTimes, s.recent[len(s.recent)-1].cpuTimes)
	// A command that has just started can have taken much since the last sample.
	if _, ram := s.measure(); ram.total != 0 {
		average.AvailableMemoryMiB, average.TotalMemoryMiB = &ram.available, ram.total
	}
	return &average
}

func (s *Sampler) measure() (cpuTimes, memory) {
	if s.host != nil {
		return s.host()
	}
	return readHost()
}

func (s *Sampler) read(now time.Time) *Snapshot {
	var previous reading
	if len(s.recent) > 0 {
		previous = s.recent[len(s.recent)-1]
		if now.Sub(previous.at) < sampleInterval {
			return s.snapshot
		}
	}
	cpu, ram := s.measure()
	s.recent = slices.DeleteFunc(s.recent, func(r reading) bool { return now.Sub(r.at) > recentTime })
	s.recent = append(s.recent, reading{now, cpu})
	s.snapshot = nil
	if idle := idlePercent(previous.cpuTimes, cpu); idle != nil || ram.total != 0 {
		s.snapshot = &Snapshot{SampledAt: now.UTC(), CPUIdlePercent: idle, LogicalCPUs: LogicalCPUs(), TotalMemoryMiB: ram.total}
		if ram.total != 0 {
			s.snapshot.AvailableMemoryMiB = &ram.available
		}
	}
	return s.snapshot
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
