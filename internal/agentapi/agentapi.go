// Package agentapi defines the messages between the control plane, the agents
// and the router.
package agentapi

import "time"

const (
	PollTimeout   = 25 * time.Second // how long the control plane holds a poll open
	LeaseDuration = 60 * time.Second // a step is retried if its agent is silent this long
)

type PollRequest struct {
	AdvertiseAddr string `json:"advertiseAddr"`
}

// Task is one deployment step. Exactly one of the specs is set.
type Task struct {
	StepID       string  `json:"stepId"`
	Attempt      int     `json:"attempt"`
	NodeID       string  `json:"nodeId"`
	AppID        string  `json:"appId"`
	DeploymentID string  `json:"deploymentId"`
	Build        *Build  `json:"build,omitempty"`
	Start        *Start  `json:"start,omitempty"`
	Soak         *Soak   `json:"soak,omitempty"`
	Retire       *Retire `json:"retire,omitempty"`
}

type Credentials struct {
	Server   string `json:"server"`
	Username string `json:"username"`
	Password string `json:"password"`
}

type Build struct {
	Image          string      `json:"image"`
	Dockerfile     string      `json:"dockerfile"`
	Registry       Credentials `json:"registry"`
	MemoryMB       int64       `json:"memoryMb"`
	CPUMillis      int64       `json:"cpuMillis"`
	PIDs           int64       `json:"pids"`
	TimeoutSeconds int         `json:"timeoutSeconds"`
}

type Start struct {
	Image          string            `json:"image"` // repository@digest
	Registry       Credentials       `json:"registry"`
	Env            map[string]string `json:"env"`
	ContainerPort  int               `json:"containerPort"`
	MemoryMB       int64             `json:"memoryMb"`
	CPUMillis      int64             `json:"cpuMillis"`
	HealthPath     string            `json:"healthPath"`
	TimeoutSeconds int               `json:"timeoutSeconds"`
}

// Soak watches a running container for a while.
type Soak struct {
	ContainerID string `json:"containerId"`
	HostPort    int    `json:"hostPort"`
	HealthPath  string `json:"healthPath"`
	Seconds     int    `json:"seconds"`
}

// Retire removes this app's containers on the node, except one deployment's.
type Retire struct {
	KeepDeploymentID string `json:"keepDeploymentId"`
	DrainSeconds     int    `json:"drainSeconds"`
}

type Result struct {
	Attempt     int    `json:"attempt"`
	Error       string `json:"error,omitempty"` // empty means success
	Digest      string `json:"digest,omitempty"`
	ContainerID string `json:"containerId,omitempty"`
	HostPort    int    `json:"hostPort,omitempty"`
}

type LogLine struct {
	Stream string `json:"stream"` // stdout, stderr or system
	Line   string `json:"line"`
}

// Progress extends the step's lease and carries new log lines.
type Progress struct {
	Attempt int       `json:"attempt"`
	Lines   []LogLine `json:"lines"`
}

type ProgressReply struct {
	Cancel bool `json:"cancel"`
}

// Routes maps host names to upstream base URLs.
type Routes struct {
	Version string              `json:"version"`
	Hosts   map[string][]string `json:"hosts"`
}
