package swarm

import (
	"os"
	"strings"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/swarm"
	dockerclient "github.com/docker/docker/client"
	"golang.org/x/net/context"
)

const requiredServicesEnv = "SWARMDNS_REQUIRED_SERVICES"

type SwarmNode struct {
	Ip        string
	Hostname  string
	IsManager bool
}

type Client interface {
	ListActiveNodes(serviceNames ...string) ([]SwarmNode, error)
}

type swarmClient struct {
	api              *dockerclient.Client
	requiredServices []string
}

func NewClient() (Client, error) {
	cli, err := dockerclient.NewClientWithOpts(
		dockerclient.FromEnv,
		dockerclient.WithAPIVersionNegotiation(),
	)
	if err != nil {
		return nil, err
	}

	var requiredServices []string
	for _, service := range strings.Split(os.Getenv(requiredServicesEnv), ",") {
		if service = strings.TrimSpace(service); service != "" {
			requiredServices = append(requiredServices, service)
		}
	}

	return swarmClient{api: cli, requiredServices: requiredServices}, nil
}

func (client swarmClient) ListActiveNodes(serviceNames ...string) ([]SwarmNode, error) {
	ctx := context.Background()
	var listOptions types.NodeListOptions
	apiNodes, err := client.api.NodeList(ctx, listOptions)
	if err != nil {
		return nil, err
	}

	// Only query services and tasks when filtering has been configured, preserving
	// the original node-listing behaviour otherwise.
	runningServicesByNode := make(map[string]map[string]bool)
	if len(client.requiredServices) > 0 || len(serviceNames) > 0 {
		services, err := client.api.ServiceList(ctx, types.ServiceListOptions{})
		if err != nil {
			return nil, err
		}
		serviceIDs := make(map[string]string, len(services))
		for _, service := range services {
			serviceIDs[service.ID] = service.Spec.Annotations.Name
		}

		tasks, err := client.api.TaskList(ctx, types.TaskListOptions{})
		if err != nil {
			return nil, err
		}
		for _, task := range tasks {
			if task.DesiredState != swarm.TaskStateRunning || task.Status.State != swarm.TaskStateRunning {
				continue
			}
			serviceName := serviceIDs[task.ServiceID]
			if serviceName == "" {
				continue
			}
			if runningServicesByNode[task.NodeID] == nil {
				runningServicesByNode[task.NodeID] = make(map[string]bool)
			}
			runningServicesByNode[task.NodeID][serviceName] = true
		}
	}

	var nodes []SwarmNode
	var ip string
	for _, node := range apiNodes {
		if node.Status.State != swarm.NodeStateReady {
			continue
		}
		if len(client.requiredServices) > 0 || len(serviceNames) > 0 {
			activeServices := runningServicesByNode[node.ID]
			allServicesActive := true
			for _, service := range client.requiredServices {
				if !activeServices[service] {
					allServicesActive = false
					break
				}
			}
			if !allServicesActive {
				continue
			}
		}

		if publicIp, ok := node.Spec.Annotations.Labels["public-ip"]; ok {
			ip = publicIp
		} else if node.Status.Addr == "0.0.0.0" {
			ip = getIPFromAddr(node.ManagerStatus.Addr)
		} else {
			ip = node.Status.Addr
		}

		nodes = append(nodes, SwarmNode{Ip: ip, Hostname: getHostname(node), IsManager: node.ManagerStatus != nil})
	}

	return nodes, nil
}

func getHostname(node swarm.Node) string {
	hostname := node.Spec.Annotations.Labels["hostname"]
	if hostname == "" {
		hostname = node.Description.Hostname
	}
	return hostname
}

func getIPFromAddr(addr string) string {
	ipAndPort := strings.Split(addr, ":")
	return ipAndPort[0]
}
