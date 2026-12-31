package rollout

import (
	"context"
	"sync"
	"time"

	"github.com/hhhug000/harbour/internal/agentapi"
)

// sample is what one container used at one moment.
type sample struct {
	at     time.Time
	cpu    float64 // thousandths of a core
	memory float64 // MB
}

// usage remembers recent samples in memory. After a restart it fills up again,
// and until then nothing is scaled.
type usage struct {
	mu      sync.Mutex
	samples map[string][]sample
}

const keepSamples = time.Hour + time.Minute

func usageKey(nodeID, containerID string) string { return nodeID + "/" + containerID }

func (u *usage) add(nodeID string, now time.Time, list []agentapi.Usage) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.samples == nil {
		u.samples = map[string][]sample{}
	}
	for _, s := range list {
		k := usageKey(nodeID, s.ContainerID)
		u.samples[k] = append(u.samples[k], sample{now, s.CPUMillis, float64(s.MemoryBytes) / (1 << 20)})
	}
	for k, list := range u.samples {
		if now.Sub(list[len(list)-1].at) > 2*time.Minute {
			delete(u.samples, k)
			continue
		}
		i := 0
		for now.Sub(list[i].at) > keepSamples {
			i++
		}
		u.samples[k] = list[i:]
	}
}

// average looks at the samples since a moment. ok is false unless they cover
// that whole time.
func (u *usage) average(nodeID, containerID string, since, now time.Time) (avg sample, peakMemory float64, ok bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	const gap = 4 * agentapi.UsageInterval
	last, n := since, 0.0
	for _, s := range u.samples[usageKey(nodeID, containerID)] {
		if s.at.Before(since) {
			continue
		}
		if s.at.Sub(last) > gap {
			return avg, 0, false
		}
		last = s.at
		avg.cpu += s.cpu
		avg.memory += s.memory
		peakMemory = max(peakMemory, s.memory)
		n++
	}
	if n == 0 || now.Sub(last) > gap {
		return avg, 0, false
	}
	avg.cpu /= n
	avg.memory /= n
	return avg, peakMemory, true
}

// latest returns the newest sample, if it is recent.
func (u *usage) latest(nodeID, containerID string) (sample, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	list := u.samples[usageKey(nodeID, containerID)]
	if len(list) == 0 || time.Since(list[len(list)-1].at) > 30*time.Second {
		return sample{}, false
	}
	return list[len(list)-1], true
}

// Record stores an agent's report.
func (e *Engine) Record(ctx context.Context, nodeID string, r agentapi.UsageReport) error {
	e.usage.add(nodeID, time.Now(), r.Containers)
	if r.CPUs <= 0 || r.MemoryMB <= 0 {
		return nil
	}
	_, err := e.Pool.Exec(ctx, `UPDATE nodes SET cpus = $2, memory_mb = $3 WHERE id = $1 AND (cpus, memory_mb) IS DISTINCT FROM ($2, $3)`,
		nodeID, r.CPUs, r.MemoryMB)
	return err
}
