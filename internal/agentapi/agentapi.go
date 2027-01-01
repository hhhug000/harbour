// Package agentapi defines the messages between the control plane, the agents
// and the router.
package agentapi

import "time"

const (
	PollTimeout   = 25 * time.Second // how long the control plane holds a poll open
	LeaseDuration = 60 * time.Second // a step is retried if its agent is silent this long
	UsageInterval = 5 * time.Second  // between two usage reports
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
	DeploymentID string  `json:"deploymentId"` // the version to run
	Slot         int     `json:"slot"`         // which copy of the app
	Build        *Build  `json:"build,omitempty"`
	Start        *Start  `json:"start,omitempty"`
	Soak         *Soak   `json:"soak,omitempty"`
	Resize       *Resize `json:"resize,omitempty"`
	Retire       *Retire `json:"clean,omitempty"` // agents that only know "retire" would remove too much
}

type Credentials struct {
	Server   string `json:"server"`
	Username string `json:"username"`
	Password string `json:"password"`
}

type Build struct {
	Image          string            `json:"image"`
	Dockerfile     string            `json:"dockerfile"`
	Env            map[string]string `json:"env"`  // offered to the build as the secret "env"
	Port           int               `json:"port"` // recorded on the image, unless 0
	Registry       Credentials       `json:"registry"`
	MemoryMB       int64             `json:"memoryMb"`
	CPUMillis      int64             `json:"cpuMillis"`
	PIDs           int64             `json:"pids"`
	TimeoutSeconds int               `json:"timeoutSeconds"`
}

type Start struct {
	Image          string            `json:"image"` // repository@digest
	Registry       Credentials       `json:"registry"`
	Env            map[string]string `json:"env"`
	ContainerPort  int               `json:"containerPort"` // 0: the one the image exposes
	MemoryMB       int64             `json:"memoryMb"`
	CPUMillis      int64             `json:"cpuMillis"`
	PIDs           int64             `json:"pids"`
	LogMB          int               `json:"logMb"`
	HealthPath     string            `json:"healthPath"` // empty: any answer to / will do
	TimeoutSeconds int               `json:"timeoutSeconds"`
}

// Soak watches a running container for a while.
type Soak struct {
	ContainerID string `json:"containerId"`
	HostPort    int    `json:"hostPort"`
	HealthPath  string `json:"healthPath"`
	Seconds     int    `json:"seconds"`
}

// Resize changes the limits of a running container.
type Resize struct {
	ContainerID string `json:"containerId"`
	MemoryMB    int64  `json:"memoryMb"`
	CPUMillis   int64  `json:"cpuMillis"`
}

// Retire removes this app's containers on the node, except the listed ones.
type Retire struct {
	Keep         []string `json:"keep"` // container IDs
	DrainSeconds int      `json:"drainSeconds"`
}

// UsageReport says what the containers of a node use, and what it has.
type UsageReport struct {
	CPUs       int     `json:"cpus"`
	MemoryMB   int64   `json:"memoryMb"`
	Containers []Usage `json:"containers"`
	Idle       bool    `json:"idle"` // ready to take a screenshot
}

type Usage struct {
	ContainerID string  `json:"containerId"`
	CPUMillis   float64 `json:"cpuMillis"` // since the previous report
	MemoryBytes uint64  `json:"memoryBytes"`
}

// UsageReply tells an agent which node it is: several agents may share a
// Docker daemon, and each reports only its own containers.
type UsageReply struct {
	NodeID     string             `json:"nodeId"`
	Screenshot *ScreenshotRequest `json:"screenshot,omitempty"`
}

// ScreenshotRequest asks for a picture of an app's front page.
type ScreenshotRequest struct {
	NodeID       string `json:"nodeId"`
	AppID        string `json:"appId"`
	DeploymentID string `json:"deploymentId"`
	ContainerID  string `json:"containerId"`
	URL          string `json:"url"` // its public address
}

// MaxScreenshot is the largest picture in bytes.
const MaxScreenshot = 1 << 20

type Screenshot struct {
	AppID        string `json:"appId"`
	DeploymentID string `json:"deploymentId"`
	Image        []byte `json:"image"` // JPEG; empty if there is no page to show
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

// LogRequest asks an agent to stream the output of one app's containers.
type LogRequest struct {
	ID     string    `json:"id"`
	NodeID string    `json:"nodeId"`
	AppID  string    `json:"appId"`
	Tail   int       `json:"tail"`
	Since  time.Time `json:"since"` // set when an interrupted stream resumes
}

// LogBatch carries new lines. Agents also send empty ones to show that a
// quiet stream is alive.
type LogBatch struct {
	Lines   []AppLogLine `json:"lines"`
	Skipped int          `json:"skipped"` // lines dropped because the app writes too fast
}

type AppLogLine struct {
	At           time.Time `json:"at"`
	Stream       string    `json:"stream"` // stdout or stderr
	DeploymentID string    `json:"deploymentId"`
	Slot         int       `json:"slot"`
	Line         string    `json:"line"`
}

// Routes tells the router where to send each host name.
type Routes struct {
	Version        string              `json:"version"`
	Hosts          map[string][]string `json:"hosts"`          // upstream base URLs
	Dashboard      string              `json:"dashboard"`      // host name of the control plane
	TrustedProxies []string            `json:"trustedProxies"` // empty: as set in the router's stack
}
