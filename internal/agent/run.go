package agent

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/netip"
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
	node, dep := labelNode+"="+j.NodeID, labelDeployment+"="+j.DeploymentID
	if err := j.removeAll(ctx, labelManaged, node, dep); err != nil { // from an interrupted attempt
		return "", 0, err
	}
	if err := j.ensureImage(ctx, spec.Image, spec.Registry); err != nil {
		return "", 0, err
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
	j.log("system", "Started on port %d, waiting for %s", port, spec.HealthPath)
	if err := j.waitHealthy(ctx, id, port); err != nil {
		j.tailLogs(id)
		j.remove(id)
		return "", 0, err
	}
	j.log("system", "Healthy")
	return id, port, nil
}

func (j *job) createAndStart(ctx context.Context, netName string) (string, int, error) {
	spec := j.Start
	memory := spec.MemoryMB << 20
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
			Name: fmt.Sprintf("harbour-%.8s-%.8s-%.4s", j.AppID, j.DeploymentID, j.NodeID),
			Config: &container.Config{
				Image: spec.Image, Env: env, ExposedPorts: network.PortSet{inner: struct{}{}},
				Labels: map[string]string{labelManaged: "", labelNode: j.NodeID, labelApp: j.AppID, labelDeployment: j.DeploymentID},
			},
			HostConfig: &container.HostConfig{
				NetworkMode:   container.NetworkMode(netName),
				PortBindings:  network.PortMap{inner: {{HostIP: j.advertise, HostPort: strconv.Itoa(port)}}},
				RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyUnlessStopped},
				SecurityOpt:   []string{"no-new-privileges:true"},
				Resources:     container.Resources{Memory: memory, MemorySwap: memory, NanoCPUs: spec.CPUMillis * 1e6, PidsLimit: &spec.PIDs},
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

var probe = &http.Client{
	Timeout:       5 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (j *job) healthy(ctx context.Context, port int, path string) error {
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
	if res.StatusCode >= 400 {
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
		if c.Labels[labelDeployment] != j.Retire.KeepDeploymentID {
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
	if j.Retire.KeepDeploymentID == "" {
		j.docker.NetworkRemove(ctx, "harbour-app-"+j.AppID, client.NetworkRemoveOptions{}) // likewise
	}
	return nil
}
