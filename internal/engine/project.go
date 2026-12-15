package engine

import (
	"sort"
	"strings"
)

// The labels docker compose puts on what it creates. Compose keeps no
// other state: a project is whatever carries its labels.
const (
	LabelProject   = "com.docker.compose.project"
	LabelService   = "com.docker.compose.service"
	LabelDependsOn = "com.docker.compose.depends_on"
	LabelOneOff    = "com.docker.compose.oneoff"
	LabelDir       = "com.docker.compose.project.working_dir"
	LabelVolume    = "com.docker.compose.volume"
)

// Project is a compose project: the containers sharing its label.
type Project struct {
	Name       string
	Containers []*Container // in the snapshot's order
}

// ProjectOf is the compose project a container belongs to, or "".
func ProjectOf(c *Container) string { return c.Labels[LabelProject] }

// Projects groups containers by compose project, sorted by name. Those in
// none are left out.
func Projects(cs []*Container) []*Project {
	by := map[string]*Project{}
	var out []*Project
	for _, c := range cs {
		name := ProjectOf(c)
		if name == "" {
			continue
		}
		p := by[name]
		if p == nil {
			p = &Project{Name: name}
			by[name] = p
			out = append(out, p)
		}
		p.Containers = append(p.Containers, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// FindProject returns the project called name, or nil.
func (s *Snapshot) FindProject(name string) *Project {
	if s == nil || name == "" {
		return nil
	}
	for _, p := range Projects(s.Containers) {
		if p.Name == name {
			return p
		}
	}
	return nil
}

// Dir is the directory the project's compose file was run from.
func (p *Project) Dir() string {
	for _, c := range p.Containers {
		if d := c.Labels[LabelDir]; d != "" {
			return d
		}
	}
	return ""
}

// Totals sums the project's usage.
func (p *Project) Totals() (cpu float64, mem uint64, running int) {
	return (&Snapshot{Containers: p.Containers}).Totals()
}

// Dependency is one entry of a service's depends_on.
type Dependency struct {
	Service   string
	Condition string // service_started, service_healthy, service_completed_successfully
}

// DependsOn reads a container's depends_on label:
// "db:service_healthy:false,cache:service_started:true".
func DependsOn(c *Container) []Dependency {
	var out []Dependency
	for _, part := range strings.Split(c.Labels[LabelDependsOn], ",") {
		f := strings.Split(part, ":")
		if f[0] == "" {
			continue
		}
		d := Dependency{Service: f[0]}
		if len(f) > 1 {
			d.Condition = f[1]
		}
		out = append(out, d)
	}
	return out
}

// StartOrder is the project's containers with each after those it depends
// on, as compose starts them; stopping goes the other way. Services in a
// cycle, which compose refuses to create, keep their place.
func (p *Project) StartOrder() []*Container {
	service := map[string][]*Container{}
	for _, c := range p.Containers {
		s := c.Labels[LabelService]
		service[s] = append(service[s], c)
	}
	var out []*Container
	seen := map[*Container]bool{}
	var visit func(c *Container)
	visit = func(c *Container) {
		if seen[c] {
			return
		}
		seen[c] = true
		for _, d := range DependsOn(c) {
			for _, on := range service[d.Service] {
				visit(on)
			}
		}
		out = append(out, c)
	}
	for _, c := range p.Containers {
		visit(c)
	}
	return out
}

// Dependents are the project's containers that depend on c.
func (p *Project) Dependents(c *Container) []*Container {
	s := c.Labels[LabelService]
	var out []*Container
	if p == nil || s == "" {
		return nil
	}
	for _, o := range p.Containers {
		for _, d := range DependsOn(o) {
			if d.Service == s {
				out = append(out, o)
				break
			}
		}
	}
	return out
}
