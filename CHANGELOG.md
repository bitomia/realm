## 0.3.0

Features:

- New `plan` command to generate a state file (`realm.state` by default) with the planned state of the cluster.
- New `start` command to power-on nodes, apply the plan and start the loads.
- New `stop` command to stop loads and power-off nodes.
- New `update` command to roll out changes on loads, timeouts, registries, descriptions and tags to a running cluster.
- New `serve` command to serve the cluster through an HTTP API.
- New `exec` job driver to run shell commands to completion, with an optional timeout.
- Loads can now depend on jobs using `depends_on`.
- Process driver: new `interactive` option to start processes in the session of the logged in user (Windows only).
- Config: support for JSON files.
- Config: new `description` and `tags` fields for nodes, loads and jobs.
- Client: `loads state` now shows the container IP addresses.
- Agent: now holds full state including loads.
- Agent: container discovery is now optional, the agent starts even if its DNS server is not available.
- Agent: updated to containerd v2.
- OpenTelemetry support is now optional at build time with the `otel` build tag. Release builds include it.

Fixes:

- Security: path traversal names are now rejected on raw artifacts.
- Windows node driver not powering off.
- Process driver leaving defunct processes after stop or kill.
- Container driver not deleting the network on a failed container start.
- Assigned container subnets overlapping with host networks.
- mDNS not working when Avahi is present.

## 0.2.8

- Agent: can now listen on a unix socket. New `listen_socket_group` option sets the group owning the socket.
- Agent: support for opentelemetry added
- Client and agent: log level now as top-level `log_level` configuration parameter.
- Client: added unix socket support.
- Fix: containerd logs not bridged to the agent log.
- Fix: power and restart client modes not working.
- Fix: wake on lan packet now broadcast on every interface.
- Fix: invalid poweroff payload in the python client.
- Fix: clarified power state reporting on the vm driver.
- Documentation moved to a dedicated website.

## 0.2.7

- Agent: registry configuration has been moved from the agent configuration to the node configuration. This prevents constant reloading of the agent and now can be configured remotely from control
- Fix: nodes not reporting as ready at bootup
