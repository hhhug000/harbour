package rollout

import (
	"fmt"

	"github.com/hhhug000/harbour/internal/settings"
)

// load is what the running copies of an app use, on average.
type load struct {
	CPU    float64 // thousandths of a core, all copies together
	Memory float64 // MB, the copy that uses most
	Peak   float64 // MB, the highest moment of any copy
}

// size is how an app runs: its number of copies and the limits of each.
type size struct {
	Copies    int   `json:"copies"`
	MemoryMB  int64 `json:"memoryMb"`
	CPUMillis int64 `json:"cpuMillis"`
}

type situation struct {
	now, base size  // base has the fewest copies and the lowest limits
	max       size  // and max the most
	busy      *load // over the time before scaling up; nil when unknown
	quiet     *load // over the time before scaling down
	// room says whether a server can take another copy, or every copy these limits.
	roomForCopy   bool
	roomForLimits func(memoryMB int64) bool
}

// After scaling down, use must stay this far below the point of scaling up
// again, or an app would go back and forth.
const calm = 0.6

func percent(used, limit float64) int { return int(used/limit*100 + 0.5) }

// decide returns the size an app should have next, one change at a time, and
// why. The reason is empty when nothing should change.
func decide(s situation, p settings.Scaling) (size, string) {
	next := s.now
	switch {
	case s.now.Copies > s.max.Copies:
		next.Copies = s.max.Copies
		return next, fmt.Sprintf("At most %d allowed", s.max.Copies)
	case s.now.Copies < s.base.Copies && s.roomForCopy:
		next.Copies++
		return next, fmt.Sprintf("At least %d wanted", s.base.Copies)
	case !p.Enabled:
		return next, ""
	}
	more := s.now.Copies < s.max.Copies && s.roomForCopy
	if b := s.busy; b != nil {
		cpuLimit := float64(s.now.CPUMillis) * float64(s.now.Copies)
		raisedMemory := min(s.now.MemoryMB*2, s.max.MemoryMB)
		raisedCPU := min(s.now.CPUMillis*2, s.max.CPUMillis)
		// Another copy does not make the others use less memory, so raise the
		// limit first. It does take work off them, so for CPU add a copy first.
		if pc := percent(b.Memory, float64(s.now.MemoryMB)); pc >= p.MemoryPercent {
			reason := fmt.Sprintf("Memory at %d%%", pc)
			if raisedMemory > s.now.MemoryMB && s.roomForLimits(raisedMemory) {
				next.MemoryMB = raisedMemory
				return next, reason
			}
			if more {
				next.Copies++
				return next, reason
			}
		}
		if pc := percent(b.CPU, cpuLimit); pc >= p.CPUPercent {
			reason := fmt.Sprintf("CPU at %d%%", pc)
			if more {
				next.Copies++
				return next, reason
			}
			if raisedCPU > s.now.CPUMillis {
				next.CPUMillis = raisedCPU
				return next, reason
			}
		}
	}
	if q := s.quiet; q != nil {
		cpuOK := func(z size) bool {
			return q.CPU <= calm*float64(p.CPUPercent)/100*float64(z.CPUMillis)*float64(z.Copies)
		}
		memoryOK := func(used float64, z size) bool {
			return used <= calm*float64(p.MemoryPercent)/100*float64(z.MemoryMB)
		}
		reason := fmt.Sprintf("CPU at %d%%", percent(q.CPU, float64(s.now.CPUMillis)*float64(s.now.Copies)))
		if lower := max(s.now.CPUMillis/2, s.base.CPUMillis); lower < s.now.CPUMillis {
			if z := (size{s.now.Copies, s.now.MemoryMB, lower}); cpuOK(z) {
				return z, reason
			}
		}
		if s.now.Copies > s.base.Copies {
			// The copies that stay also take over memory in use.
			z := size{s.now.Copies - 1, s.now.MemoryMB, s.now.CPUMillis}
			if cpuOK(z) && percent(q.Memory*float64(s.now.Copies)/float64(z.Copies), float64(z.MemoryMB)) < p.MemoryPercent {
				return z, reason
			}
		}
		if lower := max(s.now.MemoryMB/2, s.base.MemoryMB); lower < s.now.MemoryMB {
			if z := (size{s.now.Copies, lower, s.now.CPUMillis}); memoryOK(q.Peak, z) {
				return z, fmt.Sprintf("Memory at %d%%", percent(q.Memory, float64(s.now.MemoryMB)))
			}
		}
	}
	return next, ""
}
