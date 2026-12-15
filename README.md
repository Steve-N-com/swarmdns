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

SwarmDNS will answer requests for `A` records only, and only for names in the domains specified at the commandline. By default, it returns the IP addresses of active manager nodes, in random order. Use `--return-workers` to include all active swarm nodes, including workers. The `AVAILABILITY` column in `docker node ls` shows which nodes are currently `Active`.

The list of active nodes is refreshed once a minute. The TTL of the returned records is also set to 60 seconds.

### Options

#### Command line

##### Domain

The domains to return results for need to be specified using the `--domain` flag (e.g. `-domain swarm.example.com`). The flag can be specified multiple times.

##### Return workers

By default, SwarmDNS returns only manager-node IP addresses. Use `--return-workers` to include all ready swarm nodes, including workers. When combined with `--required-services`, the option returns every ready node (manager or worker) that has all required services running.

For example:

```bash
swarmdns --domain swarm.example.com --return-workers
swarmdns --domain swarm.example.com --required-services web,api --return-workers
```

##### Required services

Use `--required-services` to provide a comma-separated list of Docker Swarm service names that must be running on each returned node. A node is included only when it has at least one task for every configured service with both desired state and current state `running`.

For example:

```bash
swarmdns --domain swarm.example.com --required-services web,api
```

Whitespace around service names is ignored. If the option is omitted or contains no service names, SwarmDNS keeps the default behaviour and includes all ready nodes.

##### Log

When given the `--log` flag, every matching request will be logged to STDOUT. Example:

    Request:   172.17.0.1      foo.swarm.example.com.
    Request:   172.17.0.1      bar.swarm.example.com.

##### Rate limit

When using `--rate-limit xxx`, the number of simultaneous requests being worked on is limited to `xxx`. That means additional requests being sent in parallel will be delayed.

#### Docker service labels

##### Local services

Configure per-service DNS mappings using Docker Swarm service labels. Set `swarmdns.service=<prefix>` on a service; the service's own name is used as the target service. Set `swarmdns.managersonly=true` to enable the optional manager-only behaviour. The optional `swarmdns.requiredservices` label accepts a comma-separated list of additional Docker Swarm service names that must also have running tasks on each node returned for this mapping:

```bash
docker service create --name api-service \
  --label swarmdns.service=api \
  --label swarmdns.managersonly=true \
  --label swarmdns.requiredservices=database,cache \
  nginx
```

This makes `api.swarm.example.com` resolve to nodes running `api-service`, `database`, and `cache`. All listed services must have at least one task on a node with both desired state and current state `running`. If no manager is running a task for a manager-only mapping, the normal manager-node response is used. Without the `swarmdns.managersonly` label, the mapping returns all ready nodes running the service, including workers. If the service has no running tasks, SwarmDNS falls back to the normal manager-node response. Unconfigured prefixes and the bare domain also keep the normal manager-node behaviour. Only one prefix label immediately before the configured domain is considered.

Service labels are reread on each 60-second refresh. The `SWARMDNS_REQUIRED_SERVICES` and `SWARMDNS_LOCAL_SERVICES` environment variables are no longer used.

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
