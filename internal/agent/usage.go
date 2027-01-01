package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/hhhug000/harbour/internal/agentapi"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

type cpuReading struct {
	total uint64 // nanoseconds
	at    time.Time
}

// reportUsage tells the control plane what this node's containers use.
func (a *Agent) reportUsage(ctx context.Context) {
	node, previous := "", map[string]cpuReading{}
	for ctx.Err() == nil {
		callCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		report, now, err := a.measure(callCtx, node, previous)
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("cannot measure usage", "error", err)
			}
		} else {
			previous = now
			var reply agentapi.UsageReply
			report.Idle = !a.shooting.Load()
			if _, err := a.call(callCtx, "/agent/v1/usage", report, &reply); err == nil { // Run reports connection problems
				node = reply.NodeID
				if reply.Screenshot != nil && a.shooting.CompareAndSwap(false, true) {
					a.shots <- *reply.Screenshot
				}
			}
		}
		cancel()
		sleep(ctx, agentapi.UsageInterval)
	}
}

func (a *Agent) measure(ctx context.Context, node string, previous map[string]cpuReading) (agentapi.UsageReport, map[string]cpuReading, error) {
	info, err := a.docker.Info(ctx, client.InfoOptions{})
	if err != nil {
		return agentapi.UsageReport{}, nil, err
	}
	r := agentapi.UsageReport{CPUs: info.Info.NCPU, MemoryMB: info.Info.MemTotal >> 20, Containers: []agentapi.Usage{}}
	now := map[string]cpuReading{}
	if node == "" { // not introduced yet
		return r, now, nil
	}
	list, err := a.docker.ContainerList(ctx, client.ContainerListOptions{
		Filters: client.Filters{}.Add("label", labelManaged, labelApp, labelNode+"="+node)})
	if err != nil {
		return r, nil, err
	}
	for _, c := range list.Items {
		res, err := a.docker.ContainerStats(ctx, c.ID, client.ContainerStatsOptions{})
		if err != nil {
			continue // removed meanwhile
		}
		var s container.StatsResponse
		err = json.NewDecoder(res.Body).Decode(&s)
		res.Body.Close()
		if err != nil || s.MemoryStats.Usage == 0 { // just stopped
			continue
		}
		reading := cpuReading{s.CPUStats.CPUUsage.TotalUsage, s.Read}
		now[c.ID] = reading
		before, known := previous[c.ID]
		elapsed := reading.at.Sub(before.at)
		if !known || elapsed <= 0 || reading.total < before.total { // new, or restarted
			continue
		}
		memory := s.MemoryStats.Usage
		cache, ok := s.MemoryStats.Stats["inactive_file"] // cgroup v2
		if !ok {
			cache = s.MemoryStats.Stats["total_inactive_file"]
		}
		if cache < memory { // the kernel takes this back when it is needed
			memory -= cache
		}
		r.Containers = append(r.Containers, agentapi.Usage{
			ContainerID: c.ID, MemoryBytes: memory, CPUMillis: float64(reading.total-before.total) / float64(elapsed) * 1000,
		})
	}
	return r, now, nil
}
