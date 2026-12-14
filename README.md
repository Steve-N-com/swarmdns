# SwarmDNS

A tiny dockerized DNS service for Docker swarm mode. It returns the IP(s) of all active swarm nodes or of specific swarm nodes where specific services are running.

That makes it easy to host an arbitrary number of swarm services on a subdomain. Just add an `NS` record for the chosen subdomain for _every manager node_ in the swarm.

As the service works on manager nodes only, you should have more than one manager node for fail-safe operation.

## Quickstart

```bash
$ docker service create --name swarmdns \
                        -p 53:53/udp \
                        --mount type=bind,source=/var/run/docker.sock,target=/var/run/docker.sock,readonly \
                        --constraint "node.role == manager" \
                        stevencom/swarmdns \
                        --domain swarm.example.com
```

Alternatively, deploy the service stack definition supplied in this repository:

```bash
docker stack deploy --compose-file docker-compose.yml swarmdns
```

### Testing

With a cluster of 3 nodes:

```bash
$ docker node ls
ID                            HOSTNAME            STATUS              AVAILABILITY        MANAGER STATUS
4mqk9wohilllRkj7zppwie18h     swarm3              Ready               Active              Reachable
hhv80nx8r2jadchRohk4h3pfx *   swarm2              Ready               Active              Reachable
xx4zcnjnr80yletg4pnx00b4n     swarm1              Ready               Active              Leader
```

Here's the output:

```bash
$ dig +short foo.swarm.example.com @<IP OF ANY SWARM NODE>
192.168.1.230
192.168.1.231
192.168.1.232
$ dig +short bar.swarm.example.com @<IP OF ANY SWARM NODE>
192.168.1.231
192.168.1.232
192.168.1.230
```

## How it works

SwarmDNS will answer requests for `A` records only, and only for names in the domains specified at the commandline. It will always return the IP addresses of __all active nodes__ in the swarm, in random order. (The `AVAILABILITY` column in `docker node ls` shows which nodes are currently `Active`.)

The list of active nodes is refreshed once a minute. The TTL of the returned records is also set to 60 seconds.

### Options

#### Command line

##### Domain

The domains to return results for need to be specified using the `--domain` flag (e.g. `-domain swarm.example.com`).

##### Log

When given the `--log` flag, every matching request will be logged to STDOUT. Example:

    Request:   172.17.0.1      foo.swarm.example.com.
    Request:   172.17.0.1      bar.swarm.example.com.

##### Rate limit

When using `--rate-limit xxx`, the number of simultaneous requests being worked on is limited to `xxx`. That means additional requests being sent in parallel will be delayed.

#### Environment variables

##### Required services

Set the `SWARMDNS_REQUIRED_SERVICES` environment variable to a comma-separated list of Docker Swarm service names to require on each returned node. A node is included only when it has at least one task for every configured service with both desired state and current state `running`. For example:

    SWARMDNS_REQUIRED_SERVICES=web,api

Whitespace around service names is ignored. If the variable is unset or contains no service names, SwarmDNS keeps the default behaviour and includes all ready nodes.

##### Local services

Set the `SWARMDNS_LOCAL_SERVICES` environment variable to a comma-separated list of `prefix=service` mappings. For example, `api=api-service,web=web-service` makes `api.swarm.example.com` resolve only to nodes running `api-service`, and `web.swarm.example.com` resolve only to nodes running `web-service`. The service must have a task whose desired and current states are both `running`.

Append the optional `:manager` flag to a mapping (for example, `api=api-service:manager`) to use that mapping only when the service has a running task on a manager node. In that case, only manager nodes running the service are returned. If the service is running only on worker nodes, SwarmDNS falls back to the normal manager-node behaviour for that prefix. Unconfigured prefixes and the bare domain also keep the normal manager-node behaviour. Only one prefix label immediately before the configured domain is considered.

#### Docker service labels

##### Local services

The same mappings can be configured directly on Docker Swarm services using service labels, instead of (or alongside) `SWARMDNS_LOCAL_SERVICES`. Set `swarmdns.service=<prefix>` on a service; the service's own name is used as the target service. Set `swarmdns.managersonly=true` to enable the optional manager-only behaviour:

```bash
docker service create --name api-service \
  --label swarmdns.service=api \
  --label swarmdns.managersonly=true \
  nginx
```

This makes `api.swarm.example.com` resolve to manager nodes running `api-service`. If no manager is running a task for it, the normal manager-node response is used. Service labels are reread on each 60-second refresh. If an environment mapping and a service-label mapping use the same prefix, the service-label mapping takes precedence.

## Development

### Prerequisites

* Docker
* Docker-Compose

### Building

Just run `docker-compose build`. It builds a docker image `stevencom/swarmdns` by default.

### Testing

(Only works if your host is a swarm manager node.)

```bash
$ docker-compose up -d
$ dig foo.swarm.example.com @localhost
```

## Credits

This is a fork of [djmaze-swarmdns](https://github.com/djmaze/swarmdns), which is a fork of [WildDNS](https://github.com/djmaze/wilddns). The code structure was originally adopted from [microdns](https://github.com/fffaraz/microdns). Thanks!
