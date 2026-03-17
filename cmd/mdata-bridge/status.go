package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/siderolabs/talos/pkg/machinery/client"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// NodeStatus is the periodic status report written to triton:k8s:status.
type NodeStatus struct {
	Phase    string        `json:"phase"`
	Ready    bool          `json:"ready"`
	Version  string        `json:"version,omitempty"`
	Services []ServiceStatus `json:"services,omitempty"`
	Updated  time.Time     `json:"updated"`
}

// ServiceStatus represents the status of a single Talos service.
type ServiceStatus struct {
	ID      string `json:"id"`
	State   string `json:"state"`
	Healthy bool   `json:"healthy"`
}

func (b *Bridge) reportStatus(ctx context.Context) {
	status := b.collectStatus(ctx)

	data, err := json.Marshal(status)
	if err != nil {
		slog.Error("failed to marshal status", "error", err)
		return
	}

	if err := b.mdata.Put(statusKey, string(data)); err != nil {
		slog.Warn("failed to write status", "error", err)
	}
}

func (b *Bridge) collectStatus(ctx context.Context) NodeStatus {
	status := NodeStatus{
		Phase:   "unknown",
		Updated: time.Now().UTC(),
	}

	c, err := client.New(ctx,
		client.WithUnixSocket(b.socketPath),
		client.WithGRPCDialOptions(
			grpc.WithTransportCredentials(insecure.NewCredentials()),
		),
	)
	if err != nil {
		slog.Warn("status: failed to connect to Talos", "error", err)
		status.Phase = "unreachable"

		return status
	}
	defer c.Close()

	// Get version
	verResp, err := c.Version(ctx)
	if err != nil {
		slog.Warn("status: failed to get version", "error", err)
	} else {
		for _, msg := range verResp.GetMessages() {
			status.Version = msg.GetVersion().GetTag()
		}
	}

	// Get services
	svcResp, err := c.ServiceList(ctx)
	if err != nil {
		slog.Warn("status: failed to list services", "error", err)
		status.Phase = "degraded"

		return status
	}

	allHealthy := true

	for _, msg := range svcResp.GetMessages() {
		for _, svc := range msg.GetServices() {
			healthy := false
			if h := svc.GetHealth(); h != nil {
				healthy = h.GetHealthy()
			}

			status.Services = append(status.Services, ServiceStatus{
				ID:      svc.GetId(),
				State:   svc.GetState(),
				Healthy: healthy,
			})

			if svc.GetState() != "Running" || !healthy {
				allHealthy = false
			}
		}
	}

	if allHealthy {
		status.Phase = "running"
		status.Ready = true
	} else {
		status.Phase = "degraded"
	}

	return status
}
