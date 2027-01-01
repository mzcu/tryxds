// Command controlplane starts the mesh, configures its sidecars over xDS, and
// serves the web UI.
package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/moby/moby/client"

	"tryxds/internal/api"
	"tryxds/internal/apps"
	"tryxds/internal/docker"
	"tryxds/internal/fleet"
	"tryxds/internal/incident"
	"tryxds/internal/mesh"
	"tryxds/internal/telemetry"
	"tryxds/internal/traffic"
	"tryxds/internal/xds"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		slog.Error("control plane failed", "err", err)
		os.Exit(1)
	}
}

// run returns nil once stopped is done, or an error if something failed before that.
func run(stopped context.Context) error {
	cli, err := client.New(client.FromEnv)
	if err != nil {
		return err
	}
	runner := &docker.Runner{
		Client:           cli,
		AppImage:         env("APP_IMAGE", "tryxds:latest"),
		EnvoyImage:       env("ENVOY_IMAGE", "envoyproxy/envoy:distroless-v1.40.2"),
		Network:          env("NETWORK", "tryxds"),
		ControlPlaneHost: env("CONTROL_PLANE_HOST", "controlplane"),
	}

	configs := xds.NewServer()
	work := apps.NewConfigurer()
	store := mesh.NewStore(func(st mesh.State) {
		configs.Publish(st)
		work.Publish(st)
	})
	collector := telemetry.NewCollector(func() []mesh.Instance { return store.State().Instances })

	ctx, cancel := context.WithCancelCause(stopped)
	defer cancel(nil)
	instances := fleet.New(ctx, runner, store)
	incidents := incident.NewRunner(ctx, store)
	ui := &http.Server{Addr: ":8090", Handler: api.New(instances, store, incidents, collector, configs.History, env("UI_DIR", "ui/dist"))}

	// Instances outlive a control plane that was killed, so clear those first.
	if err := runner.RemoveAll(ctx); err != nil {
		return fmt.Errorf("remove old instances: %w", err)
	}
	defer func() {
		slog.Info("removing instances")
		cleanup, done := context.WithTimeout(context.Background(), 45*time.Second)
		defer done()
		if err := instances.Close(cleanup); err != nil {
			slog.Error("remove instances", "err", err)
		}
	}()

	go work.Run(ctx)
	go func() { cancel(fmt.Errorf("xds: %w", configs.Serve(ctx))) }()
	go func() { cancel(fmt.Errorf("ui: %w", ui.ListenAndServe())) }()

	slog.Info("preparing sidecar image", "image", runner.EnvoyImage)
	err = runner.EnsureEnvoyImage(ctx)
	if err == nil {
		err = instances.StartInitial()
	}
	if stopped.Err() != nil {
		return nil
	}
	if err != nil {
		return errors.Join(err, context.Cause(ctx))
	}
	slog.Info("mesh is up, UI at http://localhost:8090")

	go collector.Run(ctx)
	go traffic.Run(ctx, store.State, incidents.Record)

	<-ctx.Done()
	if stopped.Err() != nil {
		return nil
	}
	return context.Cause(ctx)
}

func env(name, fallback string) string {
	return cmp.Or(os.Getenv(name), fallback)
}
