package docker

import (
	"strings"
	"time"
)

// The types below hold the fields harbor uses from the Engine API's
// answers, under the API's own names; encoding/json ignores the rest.

// Info is GET /info: the engine and the machine it runs on. On a Mac that
// machine is a Linux VM, so NCPU and MemTotal describe the VM.
type Info struct {
	ID                string
	Name              string // the daemon host's hostname: "colima", "docker-desktop", "orbstack"
	ServerVersion     string
	OperatingSystem   string // "Ubuntu 24.04.1 LTS", "Docker Desktop"
	OSType            string // "linux"
	Architecture      string // "aarch64", "x86_64"
	KernelVersion     string
	NCPU              int
	MemTotal          uint64
	Driver            string // storage driver: "overlay2", "overlayfs"
	CgroupDriver      string // "systemd", "cgroupfs"
	CgroupVersion     string // "1" or "2"
	DockerRootDir     string
	Containers        int
	ContainersRunning int
	ContainersPaused  int
	ContainersStopped int
	Images            int
	SecurityOptions   []string
	Warnings          []string
}

// Version is GET /version.
type Version struct {
	Version    string
	APIVersion string `json:"ApiVersion"`
	Os, Arch   string
	Platform   struct{ Name string }
	Components []struct{ Name, Version string }
}

// Engine names the engine behind the API: "Podman" when Podman serves its
// Docker-compatible API, "Docker" otherwise.
func (v Version) Engine() string {
	for _, c := range v.Components {
		if strings.Contains(c.Name, "Podman") {
			return "Podman"
		}
	}
	return "Docker"
}

// Port is one port of a container summary: PrivatePort inside the
// container, PublicPort on the host (0 when not published).
type Port struct {
	IP          string
	PrivatePort uint16
	PublicPort  uint16
	Type        string
}

// MountPoint is a volume or bind mount of a container.
type MountPoint struct {
	Type        string // "volume", "bind", "tmpfs"
	Name        string // the volume's name, for volumes
	Source      string // where it lives on the engine's machine
	Destination string // where it appears inside the container
	Driver      string
	RW          bool
}

// Container is one entry of GET /containers/json?all=1.
type Container struct {
	ID      string `json:"Id"`
	Names   []string
	Image   string
	ImageID string
	Command string
	Created int64
	State   string // created, running, paused, restarting, removing, exited, dead
	Status  string // "Up 3 minutes", "Exited (3) 5 seconds ago"
	Ports   []Port
	Labels  map[string]string
	Mounts  []MountPoint
}

// Name is the container's name without the leading slash.
func (c Container) Name() string {
	if len(c.Names) == 0 {
		return ShortID(c.ID)
	}
	return strings.TrimPrefix(c.Names[0], "/")
}

// ShortID is the 12-character form docker prints.
func ShortID(id string) string {
	id = strings.TrimPrefix(id, "sha256:")
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// Health is a container's healthcheck state.
type Health struct {
	Status        string // starting, healthy, unhealthy
	FailingStreak int
	Log           []struct {
		Start, End time.Time
		ExitCode   int
		Output     string
	}
}

// State is a container's lifecycle state, from inspect.
type State struct {
	Status     string
	Running    bool
	Paused     bool
	Restarting bool
	OOMKilled  bool // the kernel's OOM killer ended the last run
	Dead       bool
	Pid        int // the main process's PID on the engine's machine
	ExitCode   int
	Error      string
	StartedAt  time.Time
	FinishedAt time.Time
	Health     *Health
}

// PortBinding is where a published port listens on the host.
type PortBinding struct {
	HostIP   string `json:"HostIp"`
	HostPort string
}

// HostConfig holds the limits and wiring docker run set up.
type HostConfig struct {
	Memory            int64 // memory.max in bytes, 0 for none
	MemorySwap        int64
	MemoryReservation int64
	NanoCPUs          int64 `json:"NanoCpus"` // --cpus, in billionths of a CPU
	CPUQuota          int64 `json:"CpuQuota"` // --cpu-quota, µs per CPUPeriod
	CPUPeriod         int64 `json:"CpuPeriod"`
	CPUShares         int64 `json:"CpuShares"`
	CpusetCpus        string
	PidsLimit         *int64
	RestartPolicy     struct {
		Name              string // "", "no", "always", "unless-stopped", "on-failure"
		MaximumRetryCount int
	}
	PortBindings   map[string][]PortBinding
	NetworkMode    string
	Privileged     bool
	ReadonlyRootfs bool
	AutoRemove     bool
	Binds          []string
	LogConfig      struct{ Type string }
}

// CPULimit is the container's CPU limit in cores, or 0 for none. --cpus
// and --cpu-quota both end up as the cgroup's cpu.max quota/period.
func (h HostConfig) CPULimit() float64 {
	if h.NanoCPUs > 0 {
		return float64(h.NanoCPUs) / 1e9
	}
	if h.CPUQuota > 0 {
		period := h.CPUPeriod
		if period == 0 {
			period = 100000 // the kernel's default cfs period, 100 ms
		}
		return float64(h.CPUQuota) / float64(period)
	}
	return 0
}

// Config is the container's configuration from its image and docker run.
type Config struct {
	Hostname     string
	User         string
	Env          []string
	Cmd          []string
	Entrypoint   []string
	Image        string
	WorkingDir   string
	Tty          bool
	Labels       map[string]string
	ExposedPorts map[string]struct{}
	StopSignal   string
	Healthcheck  *Healthcheck
}

// Healthcheck is the command that decides whether a container is healthy,
// from its image or docker run. Zero values mean Docker's defaults.
type Healthcheck struct {
	Test          []string // ["CMD", …], ["CMD-SHELL", "…"], or ["NONE"]
	Interval      time.Duration
	Timeout       time.Duration
	StartPeriod   time.Duration
	StartInterval time.Duration
	Retries       int
}

// EndpointSettings is a container's address on one network.
type EndpointSettings struct {
	IPAddress   string
	Gateway     string
	MacAddress  string
	IPPrefixLen int
	Aliases     []string
}

// ContainerJSON is GET /containers/{id}/json, docker inspect.
type ContainerJSON struct {
	ID              string `json:"Id"`
	Name            string
	Created         time.Time
	Path            string
	Args            []string
	State           State
	Image           string
	RestartCount    int
	Driver          string
	Platform        string
	HostConfig      HostConfig
	Config          Config
	Mounts          []MountPoint
	NetworkSettings struct {
		Networks map[string]EndpointSettings
		Ports    map[string][]PortBinding
	}
	GraphDriver struct {
		Name string
		Data map[string]string
	}
	SizeRw     int64
	SizeRootFs int64
}

// Stats is one reading of GET /containers/{id}/stats?stream=false: the
// cgroup's cumulative counters at time Read.
type Stats struct {
	Read     time.Time
	CPUStats struct {
		CPUUsage struct {
			TotalUsage        uint64 `json:"total_usage"` // CPU time in ns, all CPUs
			UsageInKernelmode uint64 `json:"usage_in_kernelmode"`
			UsageInUsermode   uint64 `json:"usage_in_usermode"`
		} `json:"cpu_usage"`
		SystemUsage    uint64 `json:"system_cpu_usage"`
		OnlineCPUs     int    `json:"online_cpus"`
		ThrottlingData struct {
			Periods          uint64 `json:"periods"`
			ThrottledPeriods uint64 `json:"throttled_periods"`
			ThrottledTime    uint64 `json:"throttled_time"` // ns
		} `json:"throttling_data"`
	} `json:"cpu_stats"`
	MemoryStats struct {
		Usage    uint64            `json:"usage"`
		MaxUsage uint64            `json:"max_usage"` // cgroup v1 only
		Limit    uint64            `json:"limit"`
		Stats    map[string]uint64 `json:"stats"`
		Failcnt  uint64            `json:"failcnt"` // cgroup v1 only
	} `json:"memory_stats"`
	Networks map[string]struct {
		RxBytes   uint64 `json:"rx_bytes"`
		RxPackets uint64 `json:"rx_packets"`
		RxErrors  uint64 `json:"rx_errors"`
		RxDropped uint64 `json:"rx_dropped"`
		TxBytes   uint64 `json:"tx_bytes"`
		TxPackets uint64 `json:"tx_packets"`
		TxErrors  uint64 `json:"tx_errors"`
		TxDropped uint64 `json:"tx_dropped"`
	} `json:"networks"`
	PidsStats struct {
		Current uint64 `json:"current"`
		Limit   uint64 `json:"limit"`
	} `json:"pids_stats"`
	BlkioStats struct {
		IOServiceBytesRecursive []struct {
			Op    string `json:"op"`
			Value uint64 `json:"value"`
		} `json:"io_service_bytes_recursive"`
	} `json:"blkio_stats"`
}

// MemUsed is the cgroup's memory charge minus its inactive file cache, as
// the docker CLI computes it. The keys differ between cgroup v2
// (inactive_file) and v1 (total_inactive_file).
func (s Stats) MemUsed() uint64 {
	m := s.MemoryStats
	cache, ok := m.Stats["inactive_file"]
	if !ok {
		cache = m.Stats["total_inactive_file"]
	}
	if cache > m.Usage {
		return 0
	}
	return m.Usage - cache
}

// Event is one entry of GET /events.
type Event struct {
	Type   string // container, image, volume, network, daemon…
	Action string // create, start, die, oom, kill, restart, health_status: unhealthy…
	Actor  struct {
		ID         string
		Attributes map[string]string
	}
	Time     int64 `json:"time"`
	TimeNano int64 `json:"timeNano"`
}

// When is the event's time.
func (e Event) When() time.Time {
	if e.TimeNano != 0 {
		return time.Unix(0, e.TimeNano)
	}
	return time.Unix(e.Time, 0)
}

// Image is one entry of GET /images/json.
type Image struct {
	ID          string `json:"Id"`
	ParentID    string `json:"ParentId"`
	RepoTags    []string
	RepoDigests []string
	Created     int64
	Size        int64
	SharedSize  int64
	Containers  int64
	Labels      map[string]string
}

// Name is the image's first tag, or its short ID when untagged.
func (i Image) Name() string {
	for _, t := range i.RepoTags {
		if t != "<none>:<none>" && !strings.Contains(t, "@") {
			return t
		}
	}
	// Pulled by digest, or its tag moved to a newer image: name it by
	// repository and a short digest.
	for _, d := range append(i.RepoTags, i.RepoDigests...) {
		if repo, digest, ok := strings.Cut(d, "@"); ok {
			return repo + "@" + ShortID(digest)
		}
	}
	return "<none> " + ShortID(i.ID)
}

// HistoryItem is one step of GET /images/{id}/history: the instruction
// that built a layer, newest first, and the bytes it added.
type HistoryItem struct {
	ID        string `json:"Id"`
	Created   int64
	CreatedBy string
	Tags      []string
	Size      int64
	Comment   string
}

// ImageJSON is GET /images/{id}/json.
type ImageJSON struct {
	ID           string `json:"Id"`
	RepoTags     []string
	Created      time.Time
	Architecture string
	Os           string
	Size         int64
	Config       Config
	RootFS       struct {
		Type   string
		Layers []string
	}
	GraphDriver struct {
		Name string
		Data map[string]string
	}
}

// Volume is one volume of GET /system/df, with its size when known.
type Volume struct {
	Name       string
	Driver     string
	Mountpoint string
	CreatedAt  string
	Labels     map[string]string
	Scope      string
	UsageData  *struct {
		Size     int64 // -1 when not computed
		RefCount int64 // containers using it
	}
}

// DiskUsage is GET /system/df: what Docker keeps on the engine's disk.
type DiskUsage struct {
	LayersSize int64
	Images     []Image
	Containers []struct {
		ID         string `json:"Id"`
		Names      []string
		SizeRw     int64
		SizeRootFs int64
		State      string
	}
	Volumes    []Volume
	BuildCache []struct {
		Size   int64
		InUse  bool
		Shared bool
	}
}

// ExecConfig is the body of POST /containers/{id}/exec.
type ExecConfig struct {
	AttachStdin  bool
	AttachStdout bool
	AttachStderr bool
	Tty          bool
	Cmd          []string
	Env          []string `json:",omitempty"`
	ConsoleSize  *[2]uint `json:",omitempty"` // [height, width]
}

// ExecInspect is GET /exec/{id}/json.
type ExecInspect struct {
	Running  bool
	ExitCode int
	Pid      int
}
