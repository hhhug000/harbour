package rollout

import (
	"slices"
	"testing"
	"time"

	"github.com/hhhug000/harbour/internal/agentapi"
	"github.com/hhhug000/harbour/internal/settings"
)

func TestDecide(t *testing.T) {
	policy := settings.Scaling{Enabled: true, CPUPercent: 75, MemoryPercent: 80}
	base, most := size{1, 512, 1000}, size{3, 1024, 2000}
	for _, c := range []struct {
		name        string
		now         size
		busy, quiet *load
		full        bool // no server has room
		off         bool
		want        size
	}{
		{name: "nothing known", now: base, want: base},
		{name: "normal", now: base, busy: &load{CPU: 500, Memory: 300}, quiet: &load{CPU: 500, Memory: 300, Peak: 300}, want: base},
		{name: "cpu adds a copy", now: base, busy: &load{CPU: 900}, want: size{2, 512, 1000}},
		{name: "cpu without room raises the limit", now: base, busy: &load{CPU: 900}, full: true, want: size{1, 512, 2000}},
		{name: "cpu at most copies raises the limit", now: size{3, 512, 1000}, busy: &load{CPU: 2900}, want: size{3, 512, 2000}},
		{name: "cpu at every maximum", now: size{3, 512, 2000}, busy: &load{CPU: 5900}, want: size{3, 512, 2000}},
		{name: "memory raises the limit", now: base, busy: &load{Memory: 500}, want: size{1, 1024, 1000}},
		{name: "memory at the highest limit adds a copy", now: size{1, 1024, 1000}, busy: &load{Memory: 1000}, want: size{2, 1024, 1000}},
		{name: "memory without room", now: base, busy: &load{Memory: 500}, full: true, want: base},
		{name: "switched off", now: base, busy: &load{CPU: 1000}, off: true, want: base},
		{name: "idle lowers cpu first", now: size{2, 512, 2000}, quiet: &load{}, want: size{2, 512, 1000}},
		{name: "idle removes a copy", now: size{2, 512, 1000}, quiet: &load{CPU: 100}, want: base},
		{name: "one copy fewer would be too busy", now: size{2, 512, 1000}, quiet: &load{CPU: 600}, want: size{2, 512, 1000}},
		{name: "one copy fewer would be short of memory", now: size{2, 512, 1000}, quiet: &load{CPU: 10, Memory: 300, Peak: 300}, want: size{2, 512, 1000}},
		{name: "idle lowers memory", now: size{1, 1024, 1000}, quiet: &load{Memory: 100, Peak: 100}, want: base},
		{name: "a memory peak keeps the limit", now: size{1, 1024, 1000}, quiet: &load{Memory: 100, Peak: 400}, want: size{1, 1024, 1000}},
		{name: "too many copies, even when switched off", now: size{4, 512, 1000}, off: true, want: size{3, 512, 1000}},
	} {
		p := policy
		p.Enabled = !c.off
		got, reason := decide(situation{now: c.now, base: base, max: most, busy: c.busy, quiet: c.quiet,
			roomForCopy: !c.full, roomForLimits: func(int64) bool { return !c.full }}, p)
		if got != c.want || (reason != "") != (got != c.now) {
			t.Errorf("%s: got %+v (%q), want %+v", c.name, got, reason, c.want)
		}
	}
}

func TestPlace(t *testing.T) {
	list := []candidate{
		{ID: "a", Position: 1, Online: true, Memory: 1000, Load: 2},
		{ID: "b", Position: 2, Online: true, Memory: 1000, Reserved: 900, Load: 1},
		{ID: "c", Position: 3, Online: true, Memory: 1000, Load: 1},
		{ID: "d", Position: 4, Memory: 1000},
	}
	check := func(what string, got []string, want ...string) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %v, want %v", what, got, want)
		}
	}
	check("the emptiest server with room", place(list, nil, 1, 200, false), "c")
	check("spread, then share", place(list, nil, 3, 200, false), "c", "a", "c")
	check("another server first", place(list, map[string]int{"c": 1}, 1, 200, true), "a")
	check("no room", place(list, nil, 1, 2000, true))
	check("a deployment goes somewhere anyway", place(list, nil, 1, 2000, false), "b")
	list[0].Own = 1
	check("stay where it runs", place(list, nil, 1, 200, false), "a")
	check("only an offline server", place(list[3:], nil, 1, 200, false), "d")
}

func TestUsageAverage(t *testing.T) {
	var u usage
	start := time.Now()
	for i := range 13 { // one minute
		u.add("n", start.Add(time.Duration(i)*agentapi.UsageInterval), []agentapi.Usage{{ContainerID: "c", CPUMillis: float64(i * 10), MemoryBytes: 1 << 20}})
	}
	end := start.Add(time.Minute)
	if avg, peak, ok := u.average("n", "c", start.Add(30*time.Second), end); !ok || avg.cpu != 90 || peak != 1 {
		t.Errorf("got %+v, %v, %v", avg, peak, ok)
	}
	if _, _, ok := u.average("n", "c", start.Add(-time.Minute), end); ok {
		t.Error("averaged over a time without samples")
	}
	if _, _, ok := u.average("n", "c", start, end.Add(time.Minute)); ok {
		t.Error("used samples that are too old")
	}
	if _, _, ok := u.average("other", "c", start, end); ok {
		t.Error("mixed up servers")
	}
}

func TestAttention(t *testing.T) {
	var a attention
	start := time.Now()
	at := func(seconds int, ok bool, want int) {
		t.Helper()
		a.check(start.Add(time.Duration(seconds)*time.Second), ok)
		if got := int(a.since.Sub(start).Seconds() + 0.5); got != want {
			t.Errorf("at %d s: watching since %d, want %d", seconds, got, want)
		}
	}
	at(0, true, 0)
	at(5, true, 0)
	at(10, true, 0)
	at(130, true, 130) // the machine slept
	at(135, true, 130)
	at(140, false, 140) // the database was away
	at(145, true, 140)
}

func TestBounds(t *testing.T) {
	n := func(v int) *int { return &v }
	for _, c := range []struct {
		name      string
		z         settings.Scaling
		multi     bool
		low, high *int
		servers   int
		lo, hi    int
	}{
		{"one per server", settings.Scaling{MinCopies: 1}, true, nil, nil, 5, 1, 5},
		{"no server yet", settings.Scaling{MinCopies: 1}, true, nil, nil, 0, 1, 1},
		{"a fixed limit", settings.Scaling{MinCopies: 1, MaxCopies: 4}, true, nil, nil, 2, 1, 4},
		{"more wanted than there are servers", settings.Scaling{MinCopies: 2}, true, nil, nil, 1, 2, 2},
		{"a project's own limits", settings.Scaling{MinCopies: 2}, true, nil, n(1), 5, 1, 1},
		{"a project's own minimum", settings.Scaling{MinCopies: 1}, true, n(3), nil, 2, 3, 3},
		{"only one allowed", settings.Scaling{MinCopies: 2, MaxCopies: 9}, false, n(3), nil, 5, 1, 1},
	} {
		if lo, hi := bounds(c.z, c.multi, c.low, c.high, c.servers); lo != c.lo || hi != c.hi {
			t.Errorf("%s: %d to %d, want %d to %d", c.name, lo, hi, c.lo, c.hi)
		}
	}
}
