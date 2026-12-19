// Package docker runs mesh instances as pairs of containers.
package docker

import (
	"context"
	"errors"
	"fmt"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	"tryxds/internal/mesh"
	"tryxds/internal/xds"
)

// label marks every container this package creates, and only those get removed.
const label = "tryxds.instance"

// composeProject is the project name in compose.yaml.
const composeProject = "tryxds"

type Runner struct {
	Client           *client.Client
	AppImage         string
	EnvoyImage       string
	Network          string
	ControlPlaneHost string
}

// EnsureEnvoyImage pulls the Envoy image if it is missing.
func (r *Runner) EnsureEnvoyImage(ctx context.Context) error {
	if _, err := r.Client.ImageInspect(ctx, r.EnvoyImage); err == nil {
		return nil
	}
	pull, err := r.Client.ImagePull(ctx, r.EnvoyImage, client.ImagePullOptions{})
	if err != nil {
		return err
	}
	return pull.Wait(ctx)
}

// Start runs the app, then its sidecar in the app's network namespace so the two
// share localhost, and returns the instance with its address filled in.
func (r *Runner) Start(ctx context.Context, i mesh.Instance) (mesh.Instance, error) {
	name := "tryxds-" + i.ID
	labels := map[string]string{
		label: i.ID,
		// Group containers by service in Docker tools. Without these, apps inherit
		// the labels Compose put on the image and all show up as "controlplane".
		"com.docker.compose.project": composeProject,
		"com.docker.compose.service": i.Service,
	}

	appID, err := r.run(ctx, client.ContainerCreateOptions{
		Name: name,
		Config: &container.Config{
			Image:      r.AppImage,
			Entrypoint: []string{"/meshedapp"},
			User:       "65532",
			Env:        []string{"INSTANCE=" + i.ID, "SERVICE=" + i.Service, "DC=" + i.DC, "VERSION=" + i.Version},
			Labels:     labels,
		},
		HostConfig: &container.HostConfig{},
		NetworkingConfig: &network.NetworkingConfig{
			EndpointsConfig: map[string]*network.EndpointSettings{r.Network: {}},
		},
	})
	if err != nil {
		return i, fmt.Errorf("start app %s: %w", i.ID, err)
	}

	_, err = r.run(ctx, client.ContainerCreateOptions{
		Name: name + "-envoy",
		Config: &container.Config{
			Image:  r.EnvoyImage,
			Cmd:    []string{"--config-yaml", xds.Bootstrap(i, r.ControlPlaneHost), "--concurrency", "1", "--log-level", "warning"},
			Labels: labels,
		},
		HostConfig: &container.HostConfig{NetworkMode: container.NetworkMode("container:" + appID)},
	})
	if err != nil {
		return i, fmt.Errorf("start sidecar %s: %w", i.ID, err)
	}

	info, err := r.Client.ContainerInspect(ctx, appID, client.ContainerInspectOptions{})
	if err != nil {
		return i, err
	}
	endpoint := info.Container.NetworkSettings.Networks[r.Network]
	if endpoint == nil || !endpoint.IPAddress.IsValid() {
		return i, fmt.Errorf("instance %s has no address on network %s", i.ID, r.Network)
	}
	i.IP = endpoint.IPAddress.String()
	return i, nil
}

func (r *Runner) run(ctx context.Context, opts client.ContainerCreateOptions) (string, error) {
	created, err := r.Client.ContainerCreate(ctx, opts)
	if err != nil {
		return "", err
	}
	_, err = r.Client.ContainerStart(ctx, created.ID, client.ContainerStartOptions{})
	return created.ID, err
}

// Remove removes the containers of one instance.
func (r *Runner) Remove(ctx context.Context, id string) error {
	return r.remove(ctx, label+"="+id)
}

// RemoveAll removes every instance container, including ones from earlier runs.
func (r *Runner) RemoveAll(ctx context.Context) error {
	return r.remove(ctx, label)
}

func (r *Runner) remove(ctx context.Context, label string) error {
	list, err := r.Client.ContainerList(ctx, client.ContainerListOptions{
		All:     true,
		Filters: client.Filters{}.Add("label", label),
	})
	if err != nil {
		return err
	}
	var errs []error
	for _, c := range list.Items {
		_, err := r.Client.ContainerRemove(ctx, c.ID, client.ContainerRemoveOptions{Force: true})
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}
