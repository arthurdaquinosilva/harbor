package engine

import (
	"context"
	"fmt"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
)

// Kind is what an operation acts on.
type Kind string

// The kinds of things an engine keeps.
const (
	KindContainer Kind = "container"
	KindImage     Kind = "image"
	KindVolume    Kind = "volume"
	KindNetwork   Kind = "network"
	KindCache     Kind = "build cache"
)

// Verb is what an operation does.
type Verb string

// What harbor can do. Containers take all of them, other things only
// Remove.
const (
	Start   Verb = "start"
	Stop    Verb = "stop"
	Restart Verb = "restart"
	Pause   Verb = "pause"
	Unpause Verb = "unpause"
	Kill    Verb = "kill"
	Remove  Verb = "remove"
	Update  Verb = "update" // a container's limits
)

// Op is one change harbor asks the engine to make. None is ever forced:
// when something came into use after harbor looked, the engine refuses (or
// for a network, the client), so an operation does what its preview said
// or nothing.
type Op struct {
	Verb Verb
	Kind Kind
	ID   string // what the API takes: an ID, an image's tag, a volume's name
	Name string // what to call it
	// AnonVolumes, when removing a container, removes the volumes docker
	// made for it without a name.
	AnonVolumes bool
	// Limits are the ones Update sets.
	Limits docker.Limits
}

// Do implements Source.
func (l *Live) Do(ctx context.Context, op Op) (int64, error) {
	if op.Kind == KindContainer && op.Verb == Update {
		return 0, l.UpdateLimits(ctx, op.ID, op.Limits)
	}
	if op.Kind == KindContainer && op.Verb != Remove {
		return 0, l.Action(ctx, op.ID, string(op.Verb))
	}
	if op.Verb != Remove {
		return 0, fmt.Errorf("cannot %s a %s", op.Verb, op.Kind)
	}
	switch op.Kind {
	case KindContainer:
		return 0, l.RemoveContainer(ctx, op.ID, op.AnonVolumes)
	case KindImage:
		return 0, l.RemoveImage(ctx, op.ID)
	case KindVolume:
		return 0, l.RemoveVolume(ctx, op.ID)
	case KindNetwork:
		return 0, l.RemoveNetwork(ctx, op.ID)
	case KindCache:
		return l.PruneBuildCache(ctx)
	}
	return 0, fmt.Errorf("cannot remove a %s", op.Kind)
}
