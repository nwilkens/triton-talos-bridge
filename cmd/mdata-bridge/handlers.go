package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/siderolabs/talos/pkg/machinery/client"

	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
)

func successResult(cmd Command, data interface{}) Result {
	return Result{
		ID:        cmd.ID,
		Status:    "success",
		Data:      data,
		Timestamp: time.Now().UTC(),
	}
}

func errorResult(cmd Command, err error) Result {
	return Result{
		ID:        cmd.ID,
		Status:    "error",
		Error:     err.Error(),
		Timestamp: time.Now().UTC(),
	}
}

func handleVersion(ctx context.Context, c *client.Client, cmd Command) Result {
	resp, err := c.Version(ctx)
	if err != nil {
		return errorResult(cmd, err)
	}

	type versionData struct {
		Tag       string `json:"tag"`
		SHA       string `json:"sha"`
		Built     string `json:"built"`
		GoVersion string `json:"go_version"`
		OS        string `json:"os"`
		Arch      string `json:"arch"`
	}

	var data []versionData

	for _, msg := range resp.GetMessages() {
		v := msg.GetVersion()
		data = append(data, versionData{
			Tag:       v.GetTag(),
			SHA:       v.GetSha(),
			Built:     v.GetBuilt(),
			GoVersion: v.GetGoVersion(),
			OS:        v.GetOs(),
			Arch:      v.GetArch(),
		})
	}

	return successResult(cmd, data)
}

func handleApplyConfig(ctx context.Context, c *client.Client, cmd Command) Result {
	var params struct {
		Config string `json:"config"` // base64-encoded machine config
		Mode   string `json:"mode"`   // auto, no-reboot, staged, try
	}

	if err := json.Unmarshal(cmd.Params, &params); err != nil {
		return errorResult(cmd, err)
	}

	configData, err := base64.StdEncoding.DecodeString(params.Config)
	if err != nil {
		slog.Error("failed to decode config", "error", err)
		return errorResult(cmd, err)
	}

	mode := machineapi.ApplyConfigurationRequest_AUTO
	switch params.Mode {
	case "no-reboot":
		mode = machineapi.ApplyConfigurationRequest_NO_REBOOT
	case "staged":
		mode = machineapi.ApplyConfigurationRequest_STAGED
	case "try":
		mode = machineapi.ApplyConfigurationRequest_TRY
	}

	resp, err := c.ApplyConfiguration(ctx, &machineapi.ApplyConfigurationRequest{
		Data: configData,
		Mode: mode,
	})
	if err != nil {
		return errorResult(cmd, err)
	}

	type applyData struct {
		Warnings    []string `json:"warnings,omitempty"`
		ModeDetails string   `json:"mode_details"`
	}

	var data []applyData

	for _, msg := range resp.GetMessages() {
		data = append(data, applyData{
			Warnings:    msg.GetWarnings(),
			ModeDetails: msg.GetModeDetails(),
		})
	}

	return successResult(cmd, data)
}

func handleBootstrap(ctx context.Context, c *client.Client, cmd Command) Result {
	var params struct {
		RecoverEtcd    bool   `json:"recover_etcd,omitempty"`
		RecoverSkipHash bool  `json:"recover_skip_hash,omitempty"`
	}

	if cmd.Params != nil {
		if err := json.Unmarshal(cmd.Params, &params); err != nil {
			return errorResult(cmd, err)
		}
	}

	err := c.Bootstrap(ctx, &machineapi.BootstrapRequest{
		RecoverEtcd:          params.RecoverEtcd,
		RecoverSkipHashCheck: params.RecoverSkipHash,
	})
	if err != nil {
		return errorResult(cmd, err)
	}

	return successResult(cmd, map[string]string{"message": "bootstrap initiated"})
}

func handleHealth(ctx context.Context, c *client.Client, cmd Command) Result {
	resp, err := c.ServiceList(ctx)
	if err != nil {
		return errorResult(cmd, err)
	}

	type serviceInfo struct {
		ID     string `json:"id"`
		State  string `json:"state"`
		Health string `json:"health"`
	}

	var services []serviceInfo

	for _, msg := range resp.GetMessages() {
		for _, svc := range msg.GetServices() {
			health := "unknown"
			if h := svc.GetHealth(); h != nil {
				if h.GetHealthy() {
					health = "healthy"
				} else {
					health = "unhealthy: " + h.GetLastMessage()
				}
			}

			services = append(services, serviceInfo{
				ID:     svc.GetId(),
				State:  svc.GetState(),
				Health: health,
			})
		}
	}

	return successResult(cmd, map[string]interface{}{
		"services": services,
	})
}

func handleUpgrade(ctx context.Context, c *client.Client, cmd Command) Result {
	var params struct {
		Image string `json:"image"`
		Stage bool   `json:"stage,omitempty"`
		Force bool   `json:"force,omitempty"`
	}

	if err := json.Unmarshal(cmd.Params, &params); err != nil {
		return errorResult(cmd, err)
	}

	resp, err := c.Upgrade(ctx, params.Image, params.Stage, params.Force)
	if err != nil {
		return errorResult(cmd, err)
	}

	type upgradeData struct {
		Ack     string `json:"ack"`
		ActorID string `json:"actor_id"`
	}

	var data []upgradeData

	for _, msg := range resp.GetMessages() {
		data = append(data, upgradeData{
			Ack:     msg.GetAck(),
			ActorID: msg.GetActorId(),
		})
	}

	return successResult(cmd, data)
}

func handleReset(ctx context.Context, c *client.Client, cmd Command) Result {
	var params struct {
		Graceful bool `json:"graceful"`
		Reboot   bool `json:"reboot"`
	}

	if cmd.Params != nil {
		if err := json.Unmarshal(cmd.Params, &params); err != nil {
			return errorResult(cmd, err)
		}
	}

	err := c.Reset(ctx, params.Graceful, params.Reboot)
	if err != nil {
		return errorResult(cmd, err)
	}

	return successResult(cmd, map[string]string{"message": "reset initiated"})
}

func handleReboot(ctx context.Context, c *client.Client, cmd Command) Result {
	err := c.Reboot(ctx)
	if err != nil {
		return errorResult(cmd, err)
	}

	return successResult(cmd, map[string]string{"message": "reboot initiated"})
}

func handleShutdown(ctx context.Context, c *client.Client, cmd Command) Result {
	err := c.Shutdown(ctx)
	if err != nil {
		return errorResult(cmd, err)
	}

	return successResult(cmd, map[string]string{"message": "shutdown initiated"})
}

func handleKubeconfig(ctx context.Context, c *client.Client, cmd Command) Result {
	kubeconfig, err := c.Kubeconfig(ctx)
	if err != nil {
		return errorResult(cmd, err)
	}

	return successResult(cmd, map[string]string{
		"kubeconfig": base64.StdEncoding.EncodeToString(kubeconfig),
	})
}

func handleEtcdMembers(ctx context.Context, c *client.Client, cmd Command) Result {
	resp, err := c.EtcdMemberList(ctx, &machineapi.EtcdMemberListRequest{})
	if err != nil {
		return errorResult(cmd, err)
	}

	type memberInfo struct {
		ID         uint64   `json:"id"`
		Hostname   string   `json:"hostname"`
		PeerURLs   []string `json:"peer_urls"`
		ClientURLs []string `json:"client_urls"`
		IsLearner  bool     `json:"is_learner"`
	}

	var members []memberInfo

	for _, msg := range resp.GetMessages() {
		for _, m := range msg.GetMembers() {
			members = append(members, memberInfo{
				ID:         m.GetId(),
				Hostname:   m.GetHostname(),
				PeerURLs:   m.GetPeerUrls(),
				ClientURLs: m.GetClientUrls(),
				IsLearner:  m.GetIsLearner(),
			})
		}
	}

	return successResult(cmd, map[string]interface{}{
		"members": members,
	})
}
