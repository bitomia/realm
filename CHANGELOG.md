## 0.3.0

- Client generates now a plan file with the planned state of the cluster
- New 'exec' driver to run scripts on completion
- New 'plan' command added to generate the plan
- New 'start' command added to power-on nodes and apply the plan
- New 'stop' command added to stop loads and power-off nodes
- New 'update' command added to update the loads, timeout and registries of the available nodes
- Agent: Now holds full state including loads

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
