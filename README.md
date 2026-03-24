# triton-talos-bridge

A Talos system extension that bridges Triton's mdata protocol to the Talos gRPC API, enabling CloudAPI to manage Kubernetes lifecycle operations on Talos VMs without direct network access to the nodes.

## Problem

Triton CloudAPI needs to bootstrap, upgrade, and manage Talos-based Kubernetes clusters. But CloudAPI may not have gRPC network access to Talos nodes. We need a communication channel that CloudAPI *can* reach.

## Solution

Triton's `mdata` protocol provides a host-to-guest communication channel over a virtual serial port (`/dev/ttyS1`). CloudAPI can read/write VM metadata keys through the hypervisor. The bridge runs inside the Talos VM, polls mdata for commands, translates them to local Talos gRPC calls, and writes results back.

```
CloudAPI ──► mdata SET/GET ──► SmartOS hypervisor ──► serial /dev/ttyS1 ──► mdata-bridge ──► Talos apid gRPC (mTLS)
```

## Prerequisites

The mdata-bridge extension connects to the local apid service via mTLS. This
requires a talosconfig file to be present on the node at
`/var/etc/talos/talosconfig`. Deliver it via a `machine.files` patch in the
machine configuration:

```yaml
machine:
  files:
    - content: |
        context: local
        contexts:
          local:
            endpoints:
              - 127.0.0.1
            ca: <base64-encoded CA cert>
            crt: <base64-encoded client cert>
            key: <base64-encoded client key>
      permissions: 0o600
      path: /var/etc/talos/talosconfig
      op: create
```

Generate the talosconfig during cluster provisioning (e.g. `talosctl gen config`
produces the client credentials).

## Deployment Flow

The intended end-to-end flow for automated Kubernetes on Triton:

1. **CloudAPI** (or a backend k8s-api service) generates control plane and worker machine configs with certs
2. **Provisions instances** via `vmadm create` with machine config in `customer_metadata["cloud-init:user-data"]` (nocloud), including a `machine.files` patch that delivers the talosconfig
3. **Uses mdata-bridge** for post-boot operations: bootstrapping etcd, upgrades, health checks, kubeconfig retrieval
4. **CloudAPI acts as the bridge** between external consumers and the Kubernetes API, similar to how VMAPI mediates VM operations — no direct network access to nodes required

## Command Protocol

Commands use per-key addressing with UUIDv7 IDs for natural chronological ordering:

| Key Pattern | Purpose |
|---|---|
| `triton:k8s:cmd:<uuidv7>` | Command (written by CloudAPI) |
| `triton:k8s:result:<uuidv7>` | Result (written by bridge) |
| `triton:k8s:status` | Periodic node status heartbeat |

**Command JSON:**
```json
{
  "id": "019534a1-7e29-7000-8000-deadbeef1234",
  "operation": "bootstrap",
  "params": {},
  "timestamp": "2026-03-17T00:00:00Z"
}
```

**Result JSON:**
```json
{
  "id": "019534a1-7e29-7000-8000-deadbeef1234",
  "status": "success",
  "data": { "message": "bootstrap initiated" },
  "timestamp": "2026-03-17T00:00:01Z"
}
```

Multiple commands can be queued simultaneously — they won't overwrite each other. The bridge processes them in timestamp order (UUIDv7 sorts lexicographically by time). Consumed command keys are deleted after processing.

### Supported Operations

| Operation | Description |
|---|---|
| `version` | Get Talos version info |
| `apply-config` | Apply/update machine configuration |
| `bootstrap` | Bootstrap etcd on first control plane node |
| `health` | List services and health status |
| `upgrade` | Upgrade Talos to a new version |
| `reset` | Reset the node |
| `reboot` | Reboot the node |
| `shutdown` | Shutdown the node |
| `kubeconfig` | Retrieve kubeconfig (base64-encoded) |
| `etcd-members` | List etcd cluster members |

## Building

### Prerequisites

- Go 1.25+
- Docker

### Build and Test

```bash
make test      # run unit tests
make build     # cross-compile for linux/amd64
make extension # build the OCI extension image
make push      # push to ghcr.io
```

### Build the Talos Image

The GitHub Actions workflow builds the full Talos nocloud image on every push to `main`. To download:

```bash
# Latest from CI
gh run download --repo nwilkens/triton-talos-bridge -n nocloud-amd64

# Or from a tagged release
gh release download v0.1.0 --repo nwilkens/triton-talos-bridge
```

To build manually on a Linux amd64 host:

```bash
docker run --rm --privileged --net=host \
  -v /dev:/dev -v $PWD/_out:/out \
  ghcr.io/siderolabs/imager:v1.12.5 nocloud \
  --system-extension-image ghcr.io/nwilkens/mdata-bridge:v0.1.0
```

Note: The imager requires real Linux (not Docker Desktop on macOS) for amd64 images due to `mount_setattr` requirements.

## Testing with vmadm

### 1. Import the Image

On a SmartOS/Triton compute node, import the nocloud image:

```bash
# Decompress if needed
zstd -d nocloud-amd64.raw.zst

# Convert raw to ZFS volume and import as an image
# (exact steps depend on your Triton image pipeline)
```

### 2. Create a Talos VM

```bash
vmadm create <<EOF
{
  "brand": "bhyve",
  "ram": 2048,
  "vcpus": 2,
  "disks": [
    {
      "image_uuid": "<talos-image-uuid>",
      "boot": true,
      "model": "virtio",
      "size": 10240
    }
  ],
  "nics": [
    {
      "nic_tag": "admin",
      "model": "virtio",
      "ip": "dhcp"
    }
  ],
  "customer_metadata": {
    "cloud-init:user-data": "<base64-encoded-talos-machine-config>"
  }
}
EOF
```

### 3. Send Commands via mdata

From the hypervisor (global zone), write commands to VM metadata:

```bash
VM_UUID=<uuid>

# Check version (simplest smoke test)
vmadm update $VM_UUID -f - <<EOF
{
  "set_customer_metadata": {
    "triton:k8s:cmd:019534a1-0000-7000-8000-000000000001": "{\"id\":\"019534a1-0000-7000-8000-000000000001\",\"operation\":\"version\",\"params\":{},\"timestamp\":\"2026-03-17T00:00:00Z\"}"
  }
}
EOF

# Wait a few seconds for the bridge to poll, then read the result
vmadm get $VM_UUID | json customer_metadata.triton:k8s:result:019534a1-0000-7000-8000-000000000001
```

### 4. Full Bootstrap Flow

```bash
# Step 1: VM boots with machine config from cloud-init:user-data (automatic)

# Step 2: Check health — wait for machined to be ready
# (poll triton:k8s:status until phase is "running")
vmadm get $VM_UUID | json customer_metadata.triton:k8s:status

# Step 3: Bootstrap etcd on the first control plane node
vmadm update $VM_UUID -f - <<EOF
{
  "set_customer_metadata": {
    "triton:k8s:cmd:019534a1-0000-7000-8000-000000000002": "{\"id\":\"019534a1-0000-7000-8000-000000000002\",\"operation\":\"bootstrap\",\"params\":{},\"timestamp\":\"2026-03-17T00:00:01Z\"}"
  }
}
EOF

# Step 4: Retrieve kubeconfig
vmadm update $VM_UUID -f - <<EOF
{
  "set_customer_metadata": {
    "triton:k8s:cmd:019534a1-0000-7000-8000-000000000003": "{\"id\":\"019534a1-0000-7000-8000-000000000003\",\"operation\":\"kubeconfig\",\"params\":{},\"timestamp\":\"2026-03-17T00:00:02Z\"}"
  }
}
EOF

# Read kubeconfig result (base64-encoded in data.kubeconfig)
vmadm get $VM_UUID | json customer_metadata.triton:k8s:result:019534a1-0000-7000-8000-000000000003
```

### 5. Apply Config Update

```bash
# base64-encode the new machine config
CONFIG_B64=$(base64 -w0 < machine-config.yaml)

vmadm update $VM_UUID -f - <<EOF
{
  "set_customer_metadata": {
    "triton:k8s:cmd:019534a1-0000-7000-8000-000000000004": "{\"id\":\"019534a1-0000-7000-8000-000000000004\",\"operation\":\"apply-config\",\"params\":{\"config\":\"${CONFIG_B64}\",\"mode\":\"auto\"},\"timestamp\":\"2026-03-17T00:00:03Z\"}"
  }
}
EOF
```

## Architecture

```
triton-talos-bridge/
├── cmd/mdata-bridge/       # Bridge daemon
│   ├── main.go             # Entry point, signal handling
│   ├── bridge.go           # Poll loop, command dispatch
│   ├── handlers.go         # Per-operation gRPC handlers
│   └── status.go           # Periodic status reporter
├── pkg/mdata/              # Pure Go mdata V2 protocol client
│   ├── protocol.go         # V2 framing (CRC32, base64, request IDs)
│   ├── client.go           # GET/PUT/LIST/DELETE operations
│   ├── transport.go        # SerialTransport type definition
│   ├── serial.go           # Linux serial port setup (termios)
│   └── client_test.go      # Protocol unit tests
├── extension/              # Talos system extension packaging
│   ├── manifest.yaml       # Extension metadata (v1alpha1)
│   └── mdata-bridge.yaml   # Service spec (depends on apid)
├── Dockerfile              # Multi-stage: Go build + extension image
├── Makefile
└── .github/workflows/
    └── build.yaml          # CI: build extension + Talos nocloud image
```

## Design Decisions

- **mdata as transport**: Only the hypervisor/CloudAPI can read/write mdata keys, so commands are implicitly authorized — no authentication layer needed.
- **Per-command keying**: Each command gets its own mdata key (`triton:k8s:cmd:<uuidv7>`). This prevents race conditions when multiple commands are issued before the bridge polls.
- **UUIDv7 for ordering**: UUIDv7 embeds a timestamp in the high bits, so lexicographic sort gives chronological processing order.
- **Polling**: The bridge polls `mdata LIST` every 3 seconds. mdata is serial-based and fast — this adds minimal latency while keeping the implementation simple.
- **Initial config via nocloud**: The bridge does not handle initial machine config delivery. That continues to use `cloud-init:user-data` in customer_metadata, which Talos's nocloud platform reads at boot. The bridge handles only post-boot operations.
- **CloudAPI as k8s proxy**: CloudAPI mediates all access to the Kubernetes API, similar to how VMAPI mediates VM operations. External consumers never need direct network access to nodes.

## Development

### Adding a New Operation

1. Add a handler function in `cmd/mdata-bridge/handlers.go`
2. Add the case to the switch in `executeCommand()` in `bridge.go`
3. The handler receives a Talos `*client.Client` and the `Command` struct, returns a `Result`

### Testing the mdata Protocol

The `pkg/mdata/` package has unit tests that verify V2 protocol encoding/decoding (CRC32 framing, base64 payloads) without requiring a serial port:

```bash
go test -v ./pkg/mdata/...
```

### Serial Port Notes

- The mdata serial port is `/dev/ttyS1` inside bhyve VMs on SmartOS
- On the host side, the hypervisor connects to `<zoneroot>/root/tmp/vm.ttyb`
- The V2 protocol uses CRC32 integrity checks and request ID matching
- Baud rate (9600) is irrelevant for virtual serial but matches the upstream mdata-client convention
