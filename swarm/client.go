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
	Ip string
	Hostname string
	IsManager bool
}

type ServiceMapping struct {
	Prefix      string
	Service     string
	ManagerOnly bool
}

type Client interface {
	ListActiveNodes(serviceNames ...string) ([]SwarmNode, error)
	ListLocalServiceMappings() ([]ServiceMapping, error)
}

type swarmClient struct {
	api *dockerclient.Client
	requiredServices []string
}

func NewClient() (Client, error) {
	cli, err := dockerclient.NewClientWithOpts(dockerclient.FromEnv, dockerclient.WithAPIVersionNegotiation())
	if err != nil { return nil, err }
	var requiredServices []string
	for _, service := range strings.Split(os.Getenv(requiredServicesEnv), ",") {
		if service = strings.TrimSpace(service); service != "" { requiredServices = append(requiredServices, service) }
	}
	return swarmClient{api: cli, requiredServices: requiredServices}, nil
}

func (client swarmClient) ListLocalServiceMappings() ([]ServiceMapping, error) {
	services, err := client.api.ServiceList(context.Background(), types.ServiceListOptions{})
	if err != nil { return nil, err }

	var mappings []ServiceMapping
	for _, service := range services {
		labels := service.Spec.Annotations.Labels
		prefix := strings.ToLower(strings.TrimSpace(labels["swarmdns.service"]))
		if prefix == "" { continue }
		managerOnly := strings.EqualFold(strings.TrimSpace(labels["swarmdns.managersonly"]), "true")
		mappings = append(mappings, ServiceMapping{
			Prefix: prefix,
			Service: service.Spec.Annotations.Name,
			ManagerOnly: managerOnly,
		})
	}
	return mappings, nil
}

func (client swarmClient) ListActiveNodes(serviceNames ...string) ([]SwarmNode, error) {
	ctx := context.Background()
	apiNodes, err := client.api.NodeList(ctx, types.NodeListOptions{})
	if err != nil { return nil, err }

	var required []string
	if len(serviceNames) == 0 {
		required = append(required, client.requiredServices...)
	} else {
		required = append(required, serviceNames...)
	}
	runningServicesByNode := make(map[string]map[string]bool)
	if len(required) > 0 {
		services, err := client.api.ServiceList(ctx, types.ServiceListOptions{})
		if err != nil { return nil, err }
		serviceIDs := make(map[string]string, len(services))
		for _, service := range services { serviceIDs[service.ID] = service.Spec.Annotations.Name }
		tasks, err := client.api.TaskList(ctx, types.TaskListOptions{})
		if err != nil { return nil, err }
		for _, task := range tasks {
			if task.DesiredState != swarm.TaskStateRunning || task.Status.State != swarm.TaskStateRunning { continue }
			serviceName := serviceIDs[task.ServiceID]
			if serviceName == "" { continue }
			if runningServicesByNode[task.NodeID] == nil { runningServicesByNode[task.NodeID] = make(map[string]bool) }
			runningServicesByNode[task.NodeID][serviceName] = true
		}
	}

	var nodes []SwarmNode
	for _, node := range apiNodes {
		if node.Status.State != swarm.NodeStateReady { continue }
		activeServices := runningServicesByNode[node.ID]
		allServicesActive := true
		for _, service := range required {
			if !activeServices[service] { allServicesActive = false; break }
		}
		if !allServicesActive { continue }

		var ip string
		if publicIP, ok := node.Spec.Annotations.Labels["public-ip"]; ok {
			ip = publicIP
		} else if node.Status.Addr == "0.0.0.0" {
			if node.ManagerStatus == nil { continue }
			ip = getIPFromAddr(node.ManagerStatus.Addr)
		} else { ip = node.Status.Addr }
		nodes = append(nodes, SwarmNode{Ip: ip, Hostname: getHostname(node), IsManager: node.ManagerStatus != nil})
	}
	return nodes, nil
}

func getHostname(node swarm.Node) string {
	hostname := node.Spec.Annotations.Labels["hostname"]
	if hostname == "" { hostname = node.Description.Hostname }
	return hostname
}

func getIPFromAddr(addr string) string {
	ipAndPort := strings.Split(addr, ":")
	return ipAndPort[0]
}
