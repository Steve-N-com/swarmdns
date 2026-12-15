package main

import (
	_ "embed"
	"flag"
	"fmt"
	"log"
	"math/rand"
	"net"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Steve-N-com/swarmdns/swarm"
	"github.com/miekg/dns"
)

//go:embed VERSION
var version string

type arrayFlags []string
func (i *arrayFlags) String() string { return "my string representation" }
func (i *arrayFlags) Set(value string) error { *i = append(*i, value); return nil }

const NodeRefreshInterval = 60
const TTL = NodeRefreshInterval

var logger *log.Logger
var client swarm.Client
var logflag bool
var rateLimit int64
var nodes []swarm.SwarmNode
var mutex = &sync.Mutex{}
var swarmDomains arrayFlags
var requiredServices string
var returnWorkers bool
type localServiceMapping struct {
	Service         string
	ManagerOnly     bool
	RequiredServices []string
}

var localServices map[string]localServiceMapping
var nodesByService map[string][]swarm.SwarmNode

func main() {
	log.Printf("SwarmDNS %s", strings.TrimSpace(version))

	var err error
	var handler dns.HandlerFunc
	flag.Var(&swarmDomains, "domain", "[required] Domain to resolve addresses for (can be specified multiple times)")
	flag.StringVar(&requiredServices, "required-services", "", "Comma-separated Docker Swarm services that must be running on each returned node")
	flag.BoolVar(&returnWorkers, "return-workers", false, "Return worker nodes as well as manager nodes")
	flag.BoolVar(&logflag, "log", false, "Log requests to stdout")
	flag.Int64Var(&rateLimit, "rate-limit", 0, "Number of simultaneous requests being worked on")
	flag.Parse()
	if len(swarmDomains) == 0 {
		flag.Usage()
		fmt.Fprintf(os.Stderr, "No domains given. Aborting.")
		os.Exit(1)
	}
	logger = log.New(os.Stderr, "", 0)
	logger.Printf("Using domains: %v", swarmDomains)
	requiredServiceNames := parseRequiredServices(requiredServices)
	if len(requiredServiceNames) > 0 {
		logger.Printf("Required services: %v", requiredServiceNames)
	}
	localServices = make(map[string]localServiceMapping)
	nodesByService = make(map[string][]swarm.SwarmNode)
	if rateLimit > 0 { logger.Printf("Limiting the number of simultaneous requests to %d", rateLimit) }
	client, err = swarm.NewClient(requiredServiceNames...)
	if err != nil { panic(err) }
	refreshNodes()
	ticker := time.NewTicker(time.Second * NodeRefreshInterval)
	go func() { for range ticker.C { refreshNodes() } }()
	if rateLimit > 0 {
		limit := make(chan struct{}, rateLimit)
		handler = dns.HandlerFunc(func(w dns.ResponseWriter, r *dns.Msg) {
			limit <- struct{}{}
			defer func() { <-limit }()
			handleRequest(w, r)
		})
	} else { handler = dns.HandlerFunc(handleRequest) }
	go func() {
		srv := &dns.Server{Addr: ":53", Net: "udp", Handler: handler}
		if err := srv.ListenAndServe(); err != nil { logger.Fatalf("Failed to set udp listener %s\n", err.Error()) }
	}()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	for {
		select {
		case received := <-sig:
			logger.Fatalf("Signal (%d) received, stopping\n", received)
			ticker.Stop()
		}
	}
}

func parseRequiredServices(value string) []string {
	var services []string
	for _, service := range strings.Split(value, ",") {
		if service = strings.TrimSpace(service); service != "" {
			services = append(services, service)
		}
	}
	return services
}

func matchingDomain(domain string) *string {
	normalizedDomain := strings.ToLower(domain)
	for _, name := range swarmDomains {
		if normalizedDomain == name+"." || strings.HasSuffix(normalizedDomain, "."+name+".") { return &name }
	}
	return nil
}

func handleRequest(w dns.ResponseWriter, r *dns.Msg) {
	m := new(dns.Msg)
	m.SetReply(r)
	m.Authoritative = true
	if len(r.Question) == 0 { w.WriteMsg(m); return }
	domain := r.Question[0].Name
	swarmDomain := matchingDomain(domain)
	if swarmDomain != nil && r.Question[0].Qtype == dns.TypeA {
		if logflag {
			ip, _, _ := net.SplitHostPort(w.RemoteAddr().String())
			logger.Printf("Request: %15s %s", ip, domain)
		}
		mutex.Lock()
		mapping, mapped := localServiceForDomain(domain, *swarmDomain)
		selectedNodes := append([]swarm.SwarmNode(nil), nodes...)
		if mapped {
			selectedNodes = selectNodesForService(mapping, nodes, nodesByService[mapping.Service], returnWorkers)
		} else if !returnWorkers {
			selectedNodes = managerNodesOnly(selectedNodes)
		}
		mutex.Unlock()
		m.Answer = answerForNodes(domain, selectedNodes, true)
	} else { m.Answer = []dns.RR{} }
	_ = w.WriteMsg(m)
}

func managerNodesOnly(source []swarm.SwarmNode) []swarm.SwarmNode {
	var managers []swarm.SwarmNode
	for _, node := range source {
		if node.IsManager {
			managers = append(managers, node)
		}
	}
	return managers
}

// selectNodesForService returns the exact node set used to construct DNS answers.
// A service with no eligible nodes falls back to the default node set and its
// --return-workers policy, so refresh logs describe the same effective result.
func selectNodesForService(mapping localServiceMapping, defaultNodes, serviceNodes []swarm.SwarmNode, includeDefaultWorkers bool) []swarm.SwarmNode {
	fallback := append([]swarm.SwarmNode(nil), defaultNodes...)
	if !includeDefaultWorkers {
		fallback = managerNodesOnly(fallback)
	}

	if mapping.ManagerOnly {
		managers := managerNodesOnly(serviceNodes)
		if len(managers) > 0 {
			return managers
		}
		return fallback
	}
	if len(serviceNodes) > 0 {
		return append([]swarm.SwarmNode(nil), serviceNodes...)
	}
	return fallback
}

func logRefreshedServiceNodes(service string, serviceNodes []swarm.SwarmNode) {
	if len(serviceNodes) == 0 {
		logger.Printf("Refreshed nodes for service %q: <no eligible nodes>", service)
		return
	}
	logger.Printf("Refreshed nodes for service %q: %v", service, serviceNodes)
}

func answerForNodes(domain string, selectedNodes []swarm.SwarmNode, includeWorkers bool) []dns.RR {
	var records []dns.RR
	for _, node := range selectedNodes {
		if includeWorkers || node.IsManager {
			rr := new(dns.A)
			rr.Hdr = dns.RR_Header{Name: domain, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: uint32(TTL)}
			rr.A = net.ParseIP(node.Ip)
			records = append(records, rr)
		}
	}
	return shuffleRRs(records)
}

func shuffleRRs(src []dns.RR) []dns.RR {
	dest := make([]dns.RR, len(src))
	perm := rand.Perm(len(src))
	for i, index := range perm {
		dest[i] = src[index]
	}
	return dest
}

func refreshNodes() {
	refreshedNodes, err := client.ListActiveNodes()
	if err != nil { panic(err) }

	labelMappings, err := client.ListLocalServiceMappings()
	if err != nil { panic(err) }
	refreshedLocalServices := make(map[string]localServiceMapping, len(labelMappings))
	refreshedByService := make(map[string][]swarm.SwarmNode)
	for _, mapping := range labelMappings {
		refreshedLocalServices[mapping.Prefix] = localServiceMapping{
			Service: mapping.Service,
			ManagerOnly: mapping.ManagerOnly,
			RequiredServices: mapping.RequiredServices,
		}
	}
	for _, mapping := range refreshedLocalServices {
		service := mapping.Service
		if _, exists := refreshedByService[service]; exists { continue }
		required := append([]string{service}, mapping.RequiredServices...)
		serviceNodes, serviceErr := client.ListActiveNodes(required...)
		if serviceErr != nil { panic(serviceErr) }
		refreshedByService[service] = serviceNodes
		loggedServiceNodes := selectNodesForService(mapping, refreshedNodes, serviceNodes, returnWorkers)
		logRefreshedServiceNodes(service, loggedServiceNodes)
	}
	mutex.Lock()
	localServices = refreshedLocalServices
	nodes = refreshedNodes
	nodesByService = refreshedByService
	logger.Printf("Refreshed nodes: %v", nodes)
	mutex.Unlock()
}

func localServiceForDomain(domain, baseDomain string) (localServiceMapping, bool) {
	name := strings.TrimSuffix(strings.ToLower(domain), ".")
	base := strings.TrimSuffix(strings.ToLower(baseDomain), ".")
	if !strings.HasSuffix(name, "."+base) { return localServiceMapping{}, false }
	prefix := strings.TrimSuffix(name, "."+base)
	mapping, ok := localServices[prefix]
	return mapping, ok
}
