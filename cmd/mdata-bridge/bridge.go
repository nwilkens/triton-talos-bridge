package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/nwilkens/triton-talos-bridge/pkg/mdata"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
)

const (
	cmdKeyPrefix        = "triton:k8s:cmd:"
	resultKeyPrefix     = "triton:k8s:result:"
	statusKey           = "triton:k8s:status"
	defaultPollInterval = 3 * time.Second
	defaultStatusInterval = 30 * time.Second
)

// Command represents a command received via mdata.
type Command struct {
	ID        string          `json:"id"`
	Operation string          `json:"operation"`
	Params    json.RawMessage `json:"params,omitempty"`
	Timestamp time.Time       `json:"timestamp"`
}

// Result represents the outcome of a command execution.
type Result struct {
	ID        string      `json:"id"`
	Status    string      `json:"status"`
	Data      interface{} `json:"data,omitempty"`
	Error     string      `json:"error,omitempty"`
	Timestamp time.Time   `json:"timestamp"`
}

// Bridge polls mdata for commands and dispatches them to Talos gRPC.
type Bridge struct {
	mdata          *mdata.Client
	socketPath     string
	pollInterval   time.Duration
	statusInterval time.Duration
	processed      map[string]bool // track processed command IDs
}

// Run starts the bridge poll loop and status reporter.
func (b *Bridge) Run(ctx context.Context) error {
	b.processed = make(map[string]bool)

	slog.Info("starting command poll loop")

	// Self-test: verify mdata PUT/GET/DELETE work before entering main loop
	b.mdataSelfTest()

	pollTicker := time.NewTicker(b.pollInterval)
	defer pollTicker.Stop()

	statusTicker := time.NewTicker(b.statusInterval)
	defer statusTicker.Stop()

	// Report initial status
	b.reportStatus(ctx)

	for {
		select {
		case <-ctx.Done():
			slog.Info("bridge shutting down")
			return nil
		case <-pollTicker.C:
			if err := b.pollCommands(ctx); err != nil {
				slog.Error("poll error", "error", err)
			}
		case <-statusTicker.C:
			b.reportStatus(ctx)
		}
	}
}

// pollCommands checks mdata for pending commands and processes them.
func (b *Bridge) pollCommands(ctx context.Context) error {
	keys, err := b.mdata.List()
	if err != nil {
		return err
	}

	// Filter and sort command keys (UUIDv7 gives chronological ordering)
	var cmdKeys []string
	for _, k := range keys {
		if strings.HasPrefix(k, cmdKeyPrefix) {
			cmdKeys = append(cmdKeys, k)
		}
	}

	if len(cmdKeys) == 0 {
		return nil
	}

	sort.Strings(cmdKeys)

	slog.Info("found pending commands", "count", len(cmdKeys))

	for _, key := range cmdKeys {
		if err := ctx.Err(); err != nil {
			return err
		}

		cmdID := strings.TrimPrefix(key, cmdKeyPrefix)

		// Skip already-processed commands (in case DELETE hasn't propagated)
		if b.processed[cmdID] {
			continue
		}

		if err := b.processCommand(ctx, key, cmdID); err != nil {
			slog.Error("command processing failed", "id", cmdID, "error", err)
		}
	}

	return nil
}

// processCommand reads a single command, executes it, writes the result, and cleans up.
func (b *Bridge) processCommand(ctx context.Context, key, cmdID string) error {
	raw, err := b.mdata.Get(key)
	if err != nil {
		if errors.Is(err, mdata.ErrNotFound) {
			return nil // command was already consumed
		}

		return err
	}

	var cmd Command
	if err := json.Unmarshal([]byte(raw), &cmd); err != nil {
		result := Result{
			ID:        cmdID,
			Status:    "error",
			Error:     "invalid command JSON: " + err.Error(),
			Timestamp: time.Now().UTC(),
		}

		return b.writeResult(cmdID, result)
	}

	// Use the command's own ID if present, otherwise use the key-derived ID
	if cmd.ID == "" {
		cmd.ID = cmdID
	}

	slog.Info("executing command", "id", cmd.ID, "operation", cmd.Operation)

	result := b.executeCommand(ctx, cmd)

	if err := b.writeResult(cmd.ID, result); err != nil {
		return err
	}

	// Delete the consumed command key
	if err := b.mdata.Delete(key); err != nil {
		slog.Warn("failed to delete command key", "key", key, "error", err)
	}

	b.processed[cmd.ID] = true

	// Prune processed map if it gets large
	if len(b.processed) > 1000 {
		b.pruneProcessed()
	}

	return nil
}

// executeCommand dispatches a command to the appropriate handler.
func (b *Bridge) executeCommand(ctx context.Context, cmd Command) Result {
	talosClient, err := b.newTalosClient(ctx)
	if err != nil {
		return Result{
			ID:        cmd.ID,
			Status:    "error",
			Error:     "failed to connect to Talos: " + err.Error(),
			Timestamp: time.Now().UTC(),
		}
	}
	defer talosClient.Close()

	var result Result

	switch cmd.Operation {
	case "version":
		result = handleVersion(ctx, talosClient, cmd)
	case "apply-config":
		result = handleApplyConfig(ctx, talosClient, cmd)
	case "bootstrap":
		result = handleBootstrap(ctx, talosClient, cmd)
	case "health":
		result = handleHealth(ctx, talosClient, cmd)
	case "upgrade":
		result = handleUpgrade(ctx, talosClient, cmd)
	case "reset":
		result = handleReset(ctx, talosClient, cmd)
	case "reboot":
		result = handleReboot(ctx, talosClient, cmd)
	case "shutdown":
		result = handleShutdown(ctx, talosClient, cmd)
	case "kubeconfig":
		result = handleKubeconfig(ctx, talosClient, cmd)
	case "etcd-members":
		result = handleEtcdMembers(ctx, talosClient, cmd)
	default:
		result = Result{
			ID:        cmd.ID,
			Status:    "error",
			Error:     "unknown operation: " + cmd.Operation,
			Timestamp: time.Now().UTC(),
		}
	}

	return result
}

func (b *Bridge) writeResult(cmdID string, result Result) error {
	data, err := json.Marshal(result)
	if err != nil {
		return err
	}

	resultKey := resultKeyPrefix + cmdID

	return b.mdata.Put(resultKey, string(data))
}

// roleInjector returns a gRPC unary interceptor that sets the talos-role
// metadata header on every outgoing request. Machined's MetadataOnly
// injector reads this header to determine the caller's roles.
func roleInjector(roles string) grpc.UnaryClientInterceptor {
	return func(ctx context.Context, method string, req, reply interface{},
		cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption,
	) error {
		ctx = metadata.AppendToOutgoingContext(ctx, "talos-role", roles)
		return invoker(ctx, method, req, reply, cc, opts...)
	}
}

// streamRoleInjector returns a gRPC stream interceptor that sets the
// talos-role metadata header on every outgoing stream.
func streamRoleInjector(roles string) grpc.StreamClientInterceptor {
	return func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn,
		method string, streamer grpc.Streamer, opts ...grpc.CallOption,
	) (grpc.ClientStream, error) {
		ctx = metadata.AppendToOutgoingContext(ctx, "talos-role", roles)
		return streamer(ctx, desc, cc, method, opts...)
	}
}

func (b *Bridge) newTalosClient(ctx context.Context) (*client.Client, error) {
	return client.New(ctx,
		client.WithUnixSocket(b.socketPath),
		client.WithGRPCDialOptions(
			grpc.WithTransportCredentials(insecure.NewCredentials()),
			grpc.WithUnaryInterceptor(roleInjector("os:admin")),
			grpc.WithStreamInterceptor(streamRoleInjector("os:admin")),
		),
	)
}

func (b *Bridge) pruneProcessed() {
	// Keep only the most recent 500 entries by clearing older ones.
	// Since we use UUIDv7 IDs, we can sort and keep the newest.
	ids := make([]string, 0, len(b.processed))
	for id := range b.processed {
		ids = append(ids, id)
	}

	sort.Strings(ids)

	b.processed = make(map[string]bool)

	for _, id := range ids[len(ids)-500:] {
		b.processed[id] = true
	}
}

// newCommandID generates a UUIDv7 for command ordering.
func newCommandID() string {
	return uuid.Must(uuid.NewV7()).String()
}

// mdataSelfTest exercises PUT/GET/DELETE to verify the mdata protocol works.
func (b *Bridge) mdataSelfTest() {
	const testKey = "triton:k8s:selftest"
	const testValue = "mdata-bridge-ok"

	slog.Info("mdata: self-test starting")

	// Test PUT
	if err := b.mdata.Put(testKey, testValue); err != nil {
		slog.Error("mdata: self-test PUT failed", "error", err)
		return
	}
	slog.Info("mdata: self-test PUT ok")

	// Test GET
	got, err := b.mdata.Get(testKey)
	if err != nil {
		slog.Error("mdata: self-test GET failed", "error", err)
		return
	}
	if got != testValue {
		slog.Error("mdata: self-test GET mismatch", "expected", testValue, "got", got)
		return
	}
	slog.Info("mdata: self-test GET ok")

	// Test DELETE (cleanup)
	if err := b.mdata.Delete(testKey); err != nil {
		slog.Warn("mdata: self-test DELETE failed", "error", err)
		return
	}
	slog.Info("mdata: self-test DELETE ok")

	slog.Info("mdata: self-test passed — PUT/GET/DELETE all working")
}
