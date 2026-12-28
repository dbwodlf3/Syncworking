package desktop

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/dbwodlf3/Syncworking/internal/process"
)

// Prefer the single GPU with the most free memory. Adding the memory of two
// GPUs would make a request look possible even when it fits on neither.
func parseSessionGPU(text string, now time.Time) handoff.GPUReading {
	var best handoff.GPUReading
	for line := range strings.Lines(text) {
		fields := strings.Split(strings.TrimSpace(line), ",")
		if len(fields) != 3 {
			continue
		}
		free, a := strconv.ParseUint(strings.TrimSpace(fields[0]), 10, 32)
		total, b := strconv.ParseUint(strings.TrimSpace(fields[1]), 10, 32)
		used, c := strconv.Atoi(strings.TrimSpace(fields[2]))
		if a != nil || b != nil || c != nil || total == 0 || used < 0 || used > 100 || free > total {
			continue
		}
		if best.TotalMiB == 0 || free > best.FreeMiB {
			best = handoff.GPUReading{FreeMiB: free, TotalMiB: total, IdlePercent: 100 - used, SampledAt: now.UTC()}
		}
	}
	return best
}

func (p *sessionPool) gpuReading(ctx context.Context, shares []string, refresh bool) handoff.GPUReading {
	p.mu.Lock()
	if !refresh && time.Since(p.gpuAt) < time.Minute {
		g := p.gpu
		p.mu.Unlock()
		return g
	}
	p.mu.Unlock()
	exe := "/usr/bin/nvidia-smi"
	if runtime.GOOS == "windows" {
		exe = filepath.Join(os.Getenv("SystemRoot"), "System32", "nvidia-smi.exe")
	}
	now := time.Now()
	var gpu handoff.GPUReading
	if file, ok := process.LocalFile(exe, shares); ok && filepath.IsAbs(file) {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, file, "--query-gpu=memory.free,memory.total,utilization.gpu", "--format=csv,noheader,nounits")
		cmd.Dir = filepath.Dir(file)
		process.HideWindow(cmd)
		if out, err := cmd.Output(); err == nil {
			gpu = parseSessionGPU(string(out), now)
		}
	}
	p.mu.Lock()
	p.gpuAt, p.gpu = now, gpu
	p.mu.Unlock()
	return gpu
}
