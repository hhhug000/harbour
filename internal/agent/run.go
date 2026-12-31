package agent

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
)

// Host ports come from a range below Linux's ephemeral ports. They are chosen
// here, not by Docker, because Docker would pick a new one on every restart.
const (
	portMin   = 20000
	portCount = 10000
)

// start runs the new version beside the old one and waits until it is healthy.
func (j *job) start(ctx context.Context) (string, int, error) {
	spec := j.Start
	node, dep, slot := labelNode+"="+j.NodeID, labelDeployment+"="+j.DeploymentID, labelSlot+"="+strconv.Itoa(j.Slot)
	if err := j.removeAll(ctx, labelManaged, node, dep, slot); err != nil { // from an interrupted attempt
		return "", 0, err
	}
	if err := j.ensureImage(ctx, spec.Image, spec.Registry); err != nil {
		return "", 0, err
	}
	if spec.ContainerPort == 0 {
		var err error
		if spec.ContainerPort, err = j.exposedPort(ctx, spec.Image); err != nil {
			return "", 0, err
		}
	}
	netName := "harbour-app-" + j.AppID
	_, err := j.docker.NetworkCreate(ctx, netName, client.NetworkCreateOptions{Driver: "bridge", Labels: map[string]string{labelManaged: "", labelApp: j.AppID}})
	if err != nil && !strings.Contains(err.Error(), "already exists") {
		return "", 0, fmt.Errorf("create network: %w", err)
	}
	id, port, err := j.createAndStart(ctx, netName)
	if err != nil {
		return "", 0, err
	}
	j.log("system", "Started, waiting for an answer on port %d", spec.ContainerPort)
	if err := j.waitHealthy(ctx, id, port); err != nil {
		j.tailLogs(id)
		j.remove(id)
		return "", 0, err
	}
	j.log("system", "Healthy")
	return id, port, nil
}

// exposedPort returns the port that the image says it listens on: the one its
// Dockerfile names, or else the lowest.
func (j *job) exposedPort(ctx context.Context, image string) (int, error) {
	res, err := j.docker.ImageInspect(ctx, image)
	if err != nil {
		return 0, err
	}
	lowest := 0
	if res.Config != nil {
		if n, err := strconv.Atoi(res.Config.Labels[labelPort]); err == nil && n > 0 && n < 65536 {
			return n, nil
		}
		for exposed := range res.Config.ExposedPorts {
			number, protocol, _ := strings.Cut(exposed, "/")
			if n, err := strconv.Atoi(number); err == nil && n > 0 && protocol != "udp" && (lowest == 0 || n < lowest) {
				lowest = n
			}
		}
	}
	if lowest == 0 {
		return 80, nil
	}
	return lowest, nil
}

func (j *job) createAndStart(ctx context.Context, netName string) (string, int, error) {
	spec := j.Start
	limits, err := j.limits(ctx, spec.MemoryMB, spec.CPUMillis)
	if err != nil {
		return "", 0, err
	}
	limits.PidsLimit = &spec.PIDs
	inner, err := network.ParsePort(fmt.Sprintf("%d/tcp", spec.ContainerPort))
	if err != nil {
		return "", 0, err
	}
	env := []string{"PORT=" + strconv.Itoa(spec.ContainerPort)}
	for k, v := range spec.Env {
		env = append(env, k+"="+v)
	}
	for range 20 {
		port := portMin + rand.IntN(portCount)
		created, err := j.docker.ContainerCreate(ctx, client.ContainerCreateOptions{
			Name: fmt.Sprintf("harbour-%.8s-%.8s-%.4s-%d", j.AppID, j.DeploymentID, j.NodeID, j.Slot+1),
			Config: &container.Config{
				Image: spec.Image, Env: env, ExposedPorts: network.PortSet{inner: struct{}{}},
				Labels: map[string]string{labelManaged: "", labelNode: j.NodeID, labelApp: j.AppID, labelDeployment: j.DeploymentID, labelSlot: strconv.Itoa(j.Slot)},
			},
			HostConfig: &container.HostConfig{
				NetworkMode:   container.NetworkMode(netName),
				PortBindings:  network.PortMap{inner: {{HostIP: j.advertise, HostPort: strconv.Itoa(port)}}},
				RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyUnlessStopped},
				SecurityOpt:   []string{"no-new-privileges:true"},
				Resources:     limits,
				LogConfig:     container.LogConfig{Type: "json-file", Config: map[string]string{"max-size": fmt.Sprintf("%dm", max(1, spec.LogMB/3)), "max-file": "3"}},
			},
		})
		if err != nil {
			return "", 0, fmt.Errorf("create container: %w", err)
		}
		_, err = j.docker.ContainerStart(ctx, created.ID, client.ContainerStartOptions{})
		if err == nil {
			return created.ID, port, nil
		}
		j.remove(created.ID)
		if msg := err.Error(); !strings.Contains(msg, "already allocated") && !strings.Contains(msg, "already in use") {
			return "", 0, fmt.Errorf("start container: %w", err)
		}
	}
	return "", 0, errors.New("could not find a free port")
}

// limits never asks for more CPU than the server has: Docker refuses that.
func (a *Agent) limits(ctx context.Context, memoryMB, cpuMillis int64) (container.Resources, error) {
	info, err := a.docker.Info(ctx, client.InfoOptions{})
	if err != nil {
		return container.Resources{}, fmt.Errorf("docker info: %w", err)
	}
	return container.Resources{
		Memory: memoryMB << 20, MemorySwap: memoryMB << 20, NanoCPUs: min(cpuMillis*1e6, int64(info.Info.NCPU)*1e9),
	}, nil
}

// resize changes the limits of a container without restarting it.
func (j *job) resize(ctx context.Context) error {
	limits, err := j.limits(ctx, j.Resize.MemoryMB, j.Resize.CPUMillis)
	if err != nil {
		return err
	}
	if _, err := j.docker.ContainerUpdate(ctx, j.Resize.ContainerID, client.ContainerUpdateOptions{Resources: &limits}); err != nil {
		return fmt.Errorf("change limits: %w", err)
	}
	return nil
}

var probe = &http.Client{
	Timeout:       5 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// healthy checks an app. Without a path, any answer but a server error will
// do: an API may have nothing at /.
func (j *job) healthy(ctx context.Context, port int, path string) error {
	worst := 400
	if path == "" {
		path, worst = "/", 500
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+netip.AddrPortFrom(j.advertise, uint16(port)).String()+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "harbour-healthcheck")
	res, err := probe.Do(req)
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode >= worst {
		return fmt.Errorf("%s answered %s", path, res.Status)
	}
	return nil
}

func (j *job) waitHealthy(ctx context.Context, id string, port int) error {
	deadline := time.Now().Add(time.Duration(j.Start.TimeoutSeconds) * time.Second)
	for {
		err := j.healthy(ctx, port, j.Start.HealthPath)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		state, inspectErr := j.docker.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
		if inspectErr != nil {
			return inspectErr
		}
		if s := state.Container.State; s.OOMKilled {
			return fmt.Errorf("the app ran out of memory (limit %d MB)", j.Start.MemoryMB)
		} else if state.Container.RestartCount > 0 || !s.Running {
			return fmt.Errorf("the app exited with code %d", s.ExitCode)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("not healthy after %d seconds: %w", j.Start.TimeoutSeconds, err)
		}
		sleep(ctx, 500*time.Millisecond)
	}
}

func (j *job) tailLogs(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// Stopping first lets follow finish.
	zero := 0
	j.docker.ContainerStop(ctx, id, client.ContainerStopOptions{Timeout: &zero})
	j.log("system", "Output of the failed container:")
	j.follow(ctx, id)
}

// soak fails after three failed checks in a row.
func (j *job) soak(ctx context.Context) error {
	spec, failures := j.Soak, 0
	j.log("system", "Canary is live; watching it for %d seconds", spec.Seconds)
	for end := time.Now().Add(time.Duration(spec.Seconds) * time.Second); time.Now().Before(end); {
		if err := j.healthy(ctx, spec.HostPort, spec.HealthPath); err == nil {
			failures = 0
		} else if failures++; failures == 3 {
			return fmt.Errorf("canary became unhealthy: %w", err)
		}
		sleep(ctx, min(2*time.Second, time.Until(end)))
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return nil
}

func (j *job) retire(ctx context.Context) error {
	list, err := j.docker.ContainerList(ctx, client.ContainerListOptions{All: true,
		Filters: client.Filters{}.Add("label", labelManaged, labelNode+"="+j.NodeID, labelApp+"="+j.AppID)})
	if err != nil {
		return err
	}
	var old []container.Summary
	for _, c := range list.Items {
		if !slices.Contains(j.Retire.Keep, c.ID) {
			old = append(old, c)
		}
	}
	if len(old) > 0 {
		sleep(ctx, time.Duration(j.Retire.DrainSeconds)*time.Second) // let open requests finish
	}
	for _, c := range old {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		grace := 10
		if _, err := j.docker.ContainerStop(ctx, c.ID, client.ContainerStopOptions{Timeout: &grace}); err != nil {
			return fmt.Errorf("stop container: %w", err)
		}
		if _, err := j.docker.ContainerRemove(ctx, c.ID, client.ContainerRemoveOptions{RemoveVolumes: true, Force: true}); err != nil {
			return fmt.Errorf("remove container: %w", err)
		}
		j.docker.ImageRemove(ctx, c.ImageID, client.ImageRemoveOptions{}) // refused while in use
		j.log("system", "Removed old container %.12s", c.ID)
	}
	if len(j.Retire.Keep) == 0 {
		j.docker.NetworkRemove(ctx, "harbour-app-"+j.AppID, client.NetworkRemoveOptions{}) // likewise
	}
	return nil
}
