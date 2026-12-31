package agent

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hhhug000/harbour/internal/agentapi"
	"github.com/moby/moby/api/pkg/authconfig"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/jsonstream"
	"github.com/moby/moby/api/types/registry"
	"github.com/moby/moby/client"
)

const builderImage = "moby/buildkit:v0.35.2"

func encodeAuth(c agentapi.Credentials) (string, error) {
	if c.Username == "" {
		return "", nil
	}
	return authconfig.Encode(registry.AuthConfig{Username: c.Username, Password: c.Password, ServerAddress: c.Server})
}

// ensureImage pulls ref unless it is already here.
func (j *job) ensureImage(ctx context.Context, ref string, creds agentapi.Credentials) error {
	if _, err := j.docker.ImageInspect(ctx, ref); err == nil {
		return nil
	}
	auth, err := encodeAuth(creds)
	if err != nil {
		return err
	}
	j.log("system", "Pulling %s", ref)
	res, err := j.docker.ImagePull(ctx, ref, client.ImagePullOptions{RegistryAuth: auth})
	if err != nil {
		return fmt.Errorf("pull: %w", err)
	}
	defer res.Close()
	if err := res.Wait(ctx); err != nil {
		return fmt.Errorf("pull: %w", err)
	}
	return nil
}

func (j *job) remove(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := j.docker.ContainerRemove(ctx, id, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true}); err != nil {
		j.log("system", "Could not remove container %.12s: %v", id, err)
	}
}

// removeAll deletes this node's containers that match every label.
func (j *job) removeAll(ctx context.Context, labels ...string) error {
	list, err := j.docker.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: client.Filters{}.Add("label", labels...)})
	if err != nil {
		return err
	}
	for _, c := range list.Items {
		j.remove(c.ID)
	}
	return nil
}

// build runs BuildKit in a throwaway container. The builder gets the source
// and the project's variables: this agent holds the registry credentials and pushes.
func (j *job) build(parent context.Context) (string, error) {
	spec := j.Build
	ctx, cancel := context.WithTimeoutCause(parent, time.Duration(spec.TimeoutSeconds)*time.Second,
		fmt.Errorf("build took longer than %d minutes", spec.TimeoutSeconds/60))
	defer cancel()
	digest, err := j.runBuild(ctx)
	if err != nil && parent.Err() == nil && ctx.Err() != nil {
		return "", context.Cause(ctx)
	}
	return digest, err
}

func (j *job) runBuild(ctx context.Context) (string, error) {
	spec := j.Build
	stepLabel := labelBuilder + "=" + j.StepID
	if err := j.removeAll(ctx, stepLabel); err != nil { // from an interrupted attempt
		return "", err
	}
	if err := j.ensureImage(ctx, builderImage, agentapi.Credentials{}); err != nil {
		return "", err
	}
	memory := spec.MemoryMB << 20
	cmd := []string{
		"build", "--progress=plain", "--frontend=dockerfile.v0",
		"--local=context=/work/src", "--local=dockerfile=/work/src", "--opt=filename=" + spec.Dockerfile,
		"--secret=id=env,src=/work/env",
		"--output=type=docker,name=" + spec.Image + ",dest=/work/image.tar",
	}
	if spec.Port != 0 {
		cmd = append(cmd, fmt.Sprintf("--opt=label:%s=%d", labelPort, spec.Port))
	}
	created, err := j.docker.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: &container.Config{
			Image:      builderImage,
			Entrypoint: []string{"buildctl-daemonless.sh"},
			Cmd:        cmd,
			Labels:     map[string]string{labelBuilder: j.StepID, labelNode: j.NodeID},
		},
		HostConfig: &container.HostConfig{
			Privileged: true, // needed by BuildKit; build steps themselves are unprivileged
			Resources:  container.Resources{Memory: memory, MemorySwap: memory, NanoCPUs: spec.CPUMillis * 1e6, PidsLimit: &spec.PIDs},
		},
	})
	if err != nil {
		return "", fmt.Errorf("create builder: %w", err)
	}
	defer j.remove(created.ID)

	if err := j.copySource(ctx, created.ID); err != nil {
		return "", fmt.Errorf("copy source: %w", err)
	}
	if _, err := j.docker.ContainerStart(ctx, created.ID, client.ContainerStartOptions{}); err != nil {
		return "", fmt.Errorf("start builder: %w", err)
	}
	if err := j.follow(ctx, created.ID); err != nil {
		return "", err
	}
	state, err := j.docker.ContainerInspect(ctx, created.ID, client.ContainerInspectOptions{})
	if err != nil {
		return "", err
	}
	if s := state.Container.State; s.OOMKilled {
		return "", fmt.Errorf("build ran out of memory (limit %d MB)", spec.MemoryMB)
	} else if s.ExitCode != 0 {
		return "", errors.New("build failed; see the log above")
	}
	if err := j.loadImage(ctx, created.ID); err != nil {
		return "", fmt.Errorf("load image: %w", err)
	}
	return j.push(ctx, spec)
}

// shellEnv renders variables for a shell to read.
func shellEnv(env map[string]string) string {
	var b strings.Builder
	for _, name := range slices.Sorted(maps.Keys(env)) {
		fmt.Fprintf(&b, "%s='%s'\n", name, strings.ReplaceAll(env[name], "'", `'\''`))
	}
	return b.String()
}

// copySource streams the context from the control plane into the builder.
func (j *job) copySource(ctx context.Context, id string) error {
	res, err := j.request(ctx, http.MethodGet, fmt.Sprintf("/agent/v1/steps/%s/source?attempt=%d", j.StepID, j.Attempt), nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	gz, err := gzip.NewReader(res.Body)
	if err != nil {
		return err
	}
	pr, pw := io.Pipe()
	go func() { // prefix every entry: the archive endpoint needs an existing root
		tw := tar.NewWriter(pw)
		err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: "work/src/", Mode: 0o755})
		if err == nil { // a mounted secret, so it does not end up in the image
			env := shellEnv(j.Build.Env)
			if err = tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "work/env", Mode: 0o600, Size: int64(len(env))}); err == nil {
				_, err = io.WriteString(tw, env)
			}
		}
		for tr := tar.NewReader(gz); err == nil; {
			var h *tar.Header
			if h, err = tr.Next(); err != nil {
				break
			}
			h.Name = "work/src/" + h.Name
			if err = tw.WriteHeader(h); err == nil {
				_, err = io.Copy(tw, tr)
			}
		}
		if err == io.EOF {
			err = tw.Close()
		}
		pw.CloseWithError(err)
	}()
	defer pr.Close()
	_, err = j.docker.CopyToContainer(ctx, id, client.CopyToContainerOptions{DestinationPath: "/", Content: pr})
	return err
}

// follow copies a container's output to the deployment log until it exits.
func (j *job) follow(ctx context.Context, id string) error {
	logs, err := j.docker.ContainerLogs(ctx, id, client.ContainerLogsOptions{ShowStdout: true, ShowStderr: true, Follow: true})
	if err != nil {
		return err
	}
	defer logs.Close()
	pr, pw := io.Pipe()
	go func() {
		_, err := stdcopy.StdCopy(pw, pw, logs)
		pw.CloseWithError(err)
	}()
	defer pr.Close()
	r := bufio.NewReaderSize(pr, 64<<10)
	for {
		line, _, err := r.ReadLine()
		if len(line) > 0 {
			j.log("stdout", "%s", strings.ToValidUTF8(strings.ReplaceAll(string(line), "\x00", ""), "?"))
		}
		if err != nil {
			break
		}
	}
	wait := j.docker.ContainerWait(ctx, id, client.ContainerWaitOptions{Condition: container.WaitConditionNotRunning})
	select {
	case <-wait.Result:
		return nil
	case err := <-wait.Error:
		return err
	}
}

func (j *job) loadImage(ctx context.Context, id string) error {
	out, err := j.docker.CopyFromContainer(ctx, id, client.CopyFromContainerOptions{SourcePath: "/work/image.tar"})
	if err != nil {
		return err
	}
	defer out.Content.Close()
	tr := tar.NewReader(out.Content)
	if _, err := tr.Next(); err != nil {
		return err
	}
	res, err := j.docker.ImageLoad(ctx, tr)
	if err != nil {
		return err
	}
	defer res.Close()
	for dec := json.NewDecoder(res); ; {
		var m jsonstream.Message
		if err := dec.Decode(&m); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		} else if m.Error != nil {
			return errors.New(m.Error.Message)
		}
	}
}

var pushedDigest = regexp.MustCompile(`: digest: (sha256:[0-9a-f]{64}) size: `)

func (j *job) push(ctx context.Context, spec *agentapi.Build) (string, error) {
	auth, err := encodeAuth(spec.Registry)
	if err != nil {
		return "", err
	}
	j.log("system", "Pushing %s", spec.Image)
	res, err := j.docker.ImagePush(ctx, spec.Image, client.ImagePushOptions{RegistryAuth: auth})
	if err != nil {
		return "", fmt.Errorf("push: %w", err)
	}
	defer res.Close()
	var digest string
	for m, err := range res.JSONMessages(ctx) {
		if err != nil {
			return "", fmt.Errorf("push: %w", err)
		}
		if m.Error != nil {
			return "", fmt.Errorf("push: %s", m.Error.Message)
		}
		// The containerd image store reports the digest in a status line, the
		// older store in a structured field.
		if found := pushedDigest.FindStringSubmatch(m.Status); found != nil {
			digest = found[1]
		}
		if m.Aux != nil {
			var aux struct{ Digest string }
			if json.Unmarshal(*m.Aux, &aux) == nil && aux.Digest != "" {
				digest = aux.Digest
			}
		}
	}
	if digest == "" {
		return "", errors.New("push: the registry returned no digest")
	}
	j.log("system", "Pushed %s", digest)
	// Servers pull by digest; the builder's own tag would only pile up.
	j.docker.ImageRemove(ctx, spec.Image, client.ImageRemoveOptions{PruneChildren: true})
	return digest, nil
}
