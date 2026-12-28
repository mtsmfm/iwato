package native

import (
	"context"
	"errors"
	"os"
	"path"
)

// NetdID is the container that new connections go to.
func (r *Runtime) NetdID() string {
	id, _ := r.current()
	return id
}

// Collect removes the versions of iwato-init that nothing uses. It removes none
// while a running sandbox does not tell its own.
func (r *Runtime) Collect(ctx context.Context) error {
	boxes, err := r.containers(ctx, roleBox)
	if err != nil {
		return err
	}
	var used []string
	for _, c := range boxes {
		if !c.State.Running {
			continue
		}
		l, err := r.Terminals(ctx, c.label(nameLabel))
		if err != nil {
			return err
		}
		used = append(used, path.Base(path.Dir(l.Path)))
	}
	return r.runtime().Collect(ctx, r.Run, used)
}

// RemoveAll removes everything that this package made for this Iwato. The
// sandboxes' persisted paths are not its own.
func (r *Runtime) RemoveAll(ctx context.Context) error {
	r.changing.Lock()
	defer r.changing.Unlock()
	var errs []error
	for _, role := range []string{roleBox, roleNetd, roleAdopt} {
		all, err := r.containers(ctx, role)
		errs = append(errs, err)
		for _, c := range all {
			errs = append(errs, r.remove(ctx, c.ID))
			if role == roleBox {
				r.closeBridges(c.label(nameLabel))
			}
		}
	}
	r.mu.Lock()
	r.netd, r.old = "", nil
	r.mu.Unlock()
	r.retired = false
	for _, v := range []string{r.runtimeVolume(), r.channelVolume(), r.stateVolume()} {
		var found struct{ Labels map[string]string }
		if ok, err := r.inspect(ctx, "volume", v, &found); err != nil || !ok || found.Labels[ownerLabel] != r.Owner {
			errs = append(errs, err)
			continue
		}
		_, err := r.Run.Run(ctx, nil, "volume", "remove", v)
		errs = append(errs, err)
	}
	var network struct{}
	ok, err := r.inspect(ctx, "network", r.network(), &network)
	if ok {
		_, err = r.Run.Run(ctx, nil, "network", "remove", r.network())
	}
	errs = append(errs, err)
	if err := os.Remove(r.keyFile()); !errors.Is(err, os.ErrNotExist) {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}
